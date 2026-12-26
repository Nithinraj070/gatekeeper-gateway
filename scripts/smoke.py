#!/usr/bin/env python3
"""Exercise both shipped binaries on temporary loopback ports, with synthetic data."""
import argparse
import json
import os
from pathlib import Path
import secrets
import socket
import ssl
import subprocess
import tempfile
import time
import urllib.error
import urllib.request

def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]

def call(base, path, key=None, body=None, tls=None):
    headers = {"X-Api-Key": key} if key else {}
    req = urllib.request.Request(base + path, data=body, headers=headers)
    try:
        response = urllib.request.urlopen(req, timeout=4, context=tls)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        return response.status, response.read(), response.headers

def wait_ready(base, path, processes):
    deadline = time.monotonic() + 15
    while time.monotonic() < deadline:
        if any(p.poll() is not None for p in processes):
            raise RuntimeError("a service exited before readiness")
        try:
            if call(base, path)[0] == 200:
                return
        except (OSError, urllib.error.URLError):
            pass
        time.sleep(.05)
    raise RuntimeError("service did not start")

def main():
    parser=argparse.ArgumentParser()
    parser.add_argument("--gateway",required=True)
    parser.add_argument("--demo",required=True)
    parser.add_argument("--tls",action="store_true",help="exercise trusted inbound HTTPS using a temporary OpenSSL certificate")
    args=parser.parse_args()
    ports=set()
    while len(ports)<3:
        ports.add(port())
    public_port,admin_port,demo_port=sorted(ports)
    public=f"http://127.0.0.1:{public_port}"
    admin=f"http://127.0.0.1:{admin_port}"
    demo=f"http://127.0.0.1:{demo_port}"
    key=secrets.token_hex(32)
    env={**os.environ,"GATEKEEPER_DEMO_KEY":key}
    config={
      "listen":f"127.0.0.1:{public_port}",
      "admin_listen":f"127.0.0.1:{admin_port}",
      "max_body_bytes":8,
      "routes":[
        {"name":"demo","prefix":"/api","upstream":demo,"strip_prefix":True,
          "api_key_env":"GATEKEEPER_DEMO_KEY","timeout":"300ms"},
        {"name":"limited","prefix":"/limited","upstream":demo,"strip_prefix":True,
          "rate":{"per_second":0.01,"burst":1}}
      ]
    }
    procs=[]
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        tls=None
        if args.tls:
            cert=root/"cert.pem"
            private_key=root/"key.pem"
            subprocess.run(["openssl","req","-x509","-newkey","rsa:2048","-nodes","-days","1","-subj","/CN=localhost","-addext","subjectAltName=IP:127.0.0.1","-keyout",str(private_key),"-out",str(cert)],check=True,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
            tls=ssl.create_default_context(cafile=str(cert))
            config["tls"]={"cert_file":str(cert),"key_file":str(private_key)}
            public=public.replace("http://","https://")
        def public_call(path,key=None,body=None):
            return call(public,path,key,body,tls=tls)
        cfg=root/"config.json"
        cfg.write_text(json.dumps(config),encoding="utf-8")
        with (root/"demo.log").open("wb") as dlog,(root/"gateway.log").open("wb") as glog:
            try:
                procs.append(subprocess.Popen([str(Path(args.demo).resolve()),"-listen",f"127.0.0.1:{demo_port}"],stdout=dlog,stderr=dlog))
                wait_ready(demo,"/hello",procs)
                subprocess.run([str(Path(args.gateway).resolve()),"-config",str(cfg),"-check"],env=env,check=True)
                procs.append(subprocess.Popen([str(Path(args.gateway).resolve()),"-config",str(cfg),"-reload-interval","1s"],env=env,stdout=glog,stderr=glog))
                wait_ready(admin,"/healthz",procs)
                assert public_call("/api/hello")[0]==401
                status,body,headers=public_call("/api/hello",key)
                assert status==200
                assert json.loads(body)["request_id"]==headers["X-Request-ID"]
                assert json.loads(body)["forwarded_proto"]==("https" if args.tls else "http")
                assert public_call("/api/echo",key,b"hello")[:2]==(200,b"hello")
                assert public_call("/api/echo",key,b"123456789")[0]==413
                assert public_call("/api/slow",key)[0]==504
                assert public_call("/limited/hello")[0]==200
                assert public_call("/limited/hello")[0]==429
                assert public_call("/missing",key)[0]==404
                assert b'gatekeeper_responses_total{route="demo",class="5xx"} 1' in call(admin,"/metrics")[1]
                assert public_call("/metrics")[0]==404
                assert b"Traffic overview" in call(admin,"/")[1]
                assert call(admin,"/app.js")[0]==200
                assert len(json.loads(call(admin,"/api/stats")[1])["routes"])==3
                # Invalid revision must not replace active policy.
                cfg.write_text("{invalid",encoding="utf-8")
                time.sleep(1.1)
                assert public_call("/api/hello",key)[0]==200
                config["routes"][0]["prefix"]="/changed"
                cfg.write_text(json.dumps(config),encoding="utf-8")
                deadline=time.monotonic()+5
                while time.monotonic()<deadline:
                    if public_call("/changed/hello",key)[0]==200:
                        break
                    time.sleep(.2)
                else:
                    raise AssertionError("config reload did not activate new route")
                assert public_call("/api/hello",key)[0]==404
                print("PASS: binaries, auth, routing, echo, body cap, timeout, rate limiting, metrics, safe reload")
                procs[-1].terminate()
                assert procs[-1].wait(timeout=15)==0 or os.name=="nt"
            finally:
                for process in reversed(procs):
                    if process.poll() is None:
                        process.terminate()
                        try:
                            process.wait(timeout=10)
                        except subprocess.TimeoutExpired:
                            process.kill()
                            process.wait()
if __name__=="__main__":
    main()
