#!/usr/bin/env python3
"""Verify the shipped gateway against real disposable RSA tokens and HTTPS JWKS.

Requires Python 3.12+ and OpenSSL. Linux only: Go uses SSL_CERT_FILE for
temporary CA trust. No internet, installed certificates or real secrets needed.
"""
import argparse
import base64
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import ssl
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request

from smoke import port, wait_ready


def openssl(*args, input_data=None):
    return subprocess.run(["openssl", *map(str, args)], input=input_data,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                          check=True).stdout


def b64(data):
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def keypair(root, kid):
    path = root / f"{kid}.pem"
    openssl("genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048",
            "-out", path)
    modulus = openssl("rsa", "-in", path, "-modulus", "-noout").strip().split(b"=")[1]
    return path, {"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256",
                  "n": b64(bytes.fromhex(modulus.decode())), "e": "AQAB"}


def token(key, kid, issuer, scopes, **overrides):
    now = int(time.time())
    payload = {"iss": issuer, "aud": "local-api", "sub": "synthetic-user",
               "scope": scopes, "iat": now - 1, "exp": now + 120, **overrides}
    header = {"alg": "RS256", "kid": kid, "typ": "at+jwt"}
    signing_input = ".".join(b64(json.dumps(part).encode()) for part in (header, payload))
    signature = openssl("dgst", "-sha256", "-sign", key, input_data=signing_input.encode())
    return signing_input + "." + b64(signature)


def call(url, bearer=None, api_key=None):
    headers = {}
    if bearer:
        headers["Authorization"] = "Bearer " + bearer
    if api_key:
        headers["X-Api-Key"] = api_key
    try:
        response = urllib.request.urlopen(urllib.request.Request(url, headers=headers), timeout=8)
    except urllib.error.HTTPError as exc:
        response = exc
    with response:
        return response.status, response.read()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--gateway", required=True)
    parser.add_argument("--demo", required=True)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        tls_key, tls_cert = root/"tls-key.pem", root/"tls-cert.pem"
        openssl("req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1",
                "-keyout", tls_key, "-out", tls_cert)
        old, old_jwk = keypair(root, "old")
        new, new_jwk = keypair(root, "new")
        state = {"keys": [old_jwk], "hits": 0}
        lock = threading.Lock()

        class Keys(BaseHTTPRequestHandler):
            def log_message(self, *_args):
                pass

            def do_GET(self):
                if self.path != "/jwks" or self.headers.get("Authorization"):
                    self.send_error(400)
                    return
                with lock:
                    state["hits"] += 1
                    body = json.dumps({"keys": state["keys"]}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

        with ThreadingHTTPServer(("127.0.0.1", 0), Keys) as identity:
            tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            tls.load_cert_chain(tls_cert, tls_key)
            identity.socket = tls.wrap_socket(identity.socket, server_side=True)
            thread = threading.Thread(target=identity.serve_forever, daemon=True)
            thread.start()
            issuer = f"https://127.0.0.1:{identity.server_port}"
            allocated = set()
            while len(allocated) < 3:
                allocated.add(port())
            public_port, admin_port, demo_port = sorted(allocated)
            public = f"http://127.0.0.1:{public_port}"
            admin = f"http://127.0.0.1:{admin_port}"
            upstream = f"http://127.0.0.1:{demo_port}"
            api_key = "local-synthetic-smoke-key-only"
            env = {**os.environ, "SSL_CERT_FILE": str(tls_cert),
                   "GATEKEEPER_TEST_KEY": api_key}
            cfg = root/"config.json"
            cfg.write_text(json.dumps({"listen": f"127.0.0.1:{public_port}",
                                       "admin_listen": f"127.0.0.1:{admin_port}",
                                       "routes": [
                {"name": "jwt", "prefix": "/api", "upstream": upstream, "strip_prefix": True,
                 "jwt": {"issuer": issuer, "audience": "local-api", "jwks_url": issuer+"/jwks",
                         "required_scopes": ["orders:read"], "jwks_cache_ttl": "30s"}},
                {"name": "key", "prefix": "/key", "upstream": upstream, "strip_prefix": True,
                 "api_key_env": "GATEKEEPER_TEST_KEY"}
            ]}), encoding="utf-8")
            processes = []
            try:
                subprocess.run([str(Path(args.gateway).resolve()), "-config", str(cfg), "-check"],
                               env=env, check=True)
                with (root/"demo.log").open("wb") as dlog, (root/"gateway.log").open("wb") as glog:
                    processes.append(subprocess.Popen([str(Path(args.demo).resolve()), "-listen", f"127.0.0.1:{demo_port}"],
                                                      stdout=dlog, stderr=dlog))
                    wait_ready(upstream, "/hello", processes)
                    processes.append(subprocess.Popen([str(Path(args.gateway).resolve()), "-config", str(cfg)],
                                                      env=env, stdout=glog, stderr=glog))
                    wait_ready(admin, "/healthz", processes)
                    valid = token(old, "old", issuer, "orders:read")
                    wrong_scope = token(old, "old", issuer, "orders:write")
                    wrong_aud = token(old, "old", issuer, "orders:read", aud="wrong")
                    expired = token(old, "old", issuer, "orders:read", exp=int(time.time())-10)
                    wrong_issuer = token(old, "old", issuer, "orders:read", iss="https://untrusted.example")
                    assert call(public+"/api/hello")[0] == 401
                    assert call(public+"/api/hello", valid)[0] == 200
                    assert call(public+"/api/hello", wrong_scope)[0] == 403
                    assert call(public+"/api/hello", wrong_aud)[0] == 401
                    assert call(public+"/api/hello", wrong_issuer)[0] == 401
                    assert call(public+"/api/hello", expired)[0] == 401
                    assert call(public+"/api/hello", api_key=api_key)[0] == 401
                    assert call(public+"/key/hello", valid)[0] == 401
                    assert call(public+"/key/hello", api_key=api_key)[0] == 200
                    with lock:
                        assert state["hits"] == 1
                        state["keys"] = [new_jwk]
                    rotated = token(new, "new", issuer, "orders:read")
                    # New kid may be rejected until the refresh floor passes.
                    deadline = time.monotonic() + 12
                    while time.monotonic() < deadline:
                        if call(public+"/api/hello", rotated)[0] == 200:
                            break
                        time.sleep(.5)
                    else:
                        raise AssertionError("rotated key did not become usable")
                    assert call(public+"/api/hello", valid)[0] == 401
                    with lock:
                        assert state["hits"] == 2
                    assert valid.encode() not in (root/"gateway.log").read_bytes()
                    print("PASS: actual gateway binary, HTTPS JWKS trust, signed JWT, scope, issuer/audience/expiry, API-key isolation and live key rotation")
            finally:
                for process in reversed(processes):
                    if process.poll() is None:
                        process.terminate()
                        try:
                            process.wait(timeout=10)
                        except subprocess.TimeoutExpired:
                            process.kill()
                            process.wait()
                identity.shutdown()
                thread.join(timeout=5)


if __name__ == "__main__":
    main()
