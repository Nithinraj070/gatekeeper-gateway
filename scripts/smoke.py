#!/usr/bin/env python3
"""Exercise both shipped binaries on temporary loopback ports, with synthetic data."""
import argparse
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import tempfile
import time
import urllib.error
import urllib.request

def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]

def call(base, path, key=None, body=None):
    headers = {"X-Api-Key": key} if key else {}
    req = urllib.request.Request(base + path, data=body, headers=headers)
    try:
        response = urllib.request.urlopen(req, timeout=4)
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
        cfg=root/"config.json"
        cfg.write_text(json.dumps(config),encoding="utf-8")
        with (root/"demo.log").open("wb") as dlog,(root/"gateway.log").open("wb") as glog:
            try:
                procs.append(subprocess.Popen([str(Path(args.demo).resolve()),"-listen",f"127.0.0.1:{demo_port}"],stdout=dlog,stderr=dlog))
                wait_ready(demo,"/hello",procs)
                subprocess.run([str(Path(args.gateway).resolve()),"-config",str(cfg),"-check"],env=env,check=True)
                procs.append(subprocess.Popen([str(Path(args.gateway).resolve()),"-config",str(cfg)],env=env,stdout=glog,stderr=glog))
                wait_ready(admin,"/healthz",procs)
                assert call(public,"/api/hello")[0]==401
                status,body,headers=call(public,"/api/hello",key)
                assert status==200
                assert json.loads(body)["request_id"]==headers["X-Request-ID"]
                assert call(public,"/api/echo",key,b"hello")[:2]==(200,b"hello")
                assert call(public,"/api/echo",key,b"123456789")[0]==413
                assert call(public,"/api/slow",key)[0]==504
                assert call(public,"/limited/hello")[0]==200
                assert call(public,"/limited/hello")[0]==429
                assert call(public,"/missing",key)[0]==404
                assert b'gatekeeper_responses_total{route="demo",class="5xx"} 1' in call(admin,"/metrics")[1]
                assert call(public,"/metrics")[0]==404
                assert b"Traffic overview" in call(admin,"/")[1]
                assert call(admin,"/app.js")[0]==200
                assert len(json.loads(call(admin,"/api/stats")[1])["routes"])==3
                print("PASS: binaries, authentication, routing, echo, body limit, timeout, rate limit, metrics")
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
