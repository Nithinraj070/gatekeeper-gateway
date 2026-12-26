#!/usr/bin/env python3
"""Bounded, synthetic loopback benchmark; does not target external hosts."""
import argparse
from concurrent.futures import ThreadPoolExecutor
import http.client
import json
from pathlib import Path
import platform
import secrets
import statistics
import subprocess
import tempfile
import time
from urllib.parse import urlsplit

from smoke import port,wait_ready

def exercise(url,path,count,workers,key=None):
    address=urlsplit(url)
    def one(_):
        t=time.perf_counter()
        conn=http.client.HTTPConnection(address.hostname,address.port,timeout=5)
        try:
            conn.request("GET",path,headers={"X-Api-Key":key} if key else {})
            response=conn.getresponse()
            response.read()
            return response.status,(time.perf_counter()-t)*1000
        finally:conn.close()
    with ThreadPoolExecutor(max_workers=workers) as pool:
        start=time.perf_counter()
        samples=list(pool.map(one,range(count)))
        seconds=time.perf_counter()-start
    times=sorted(x[1] for x in samples)
    if any(status!=200 for status,_ in samples):
        raise RuntimeError(f"non-200 response in benchmark: {set(s for s,_ in samples)}")
    return {"requests":count,"seconds":round(seconds,3),"rps":round(count/seconds,1),
            "p50_ms":round(times[(count-1)//2],3),"p95_ms":round(times[int(.95*(count-1))],3)}

def main():
    parser=argparse.ArgumentParser()
    parser.add_argument("--gateway",required=True)
    parser.add_argument("--demo",required=True)
    parser.add_argument("--requests",type=int,default=1000)
    parser.add_argument("--workers",type=int,default=16)
    parser.add_argument("--trials",type=int,default=3)
    args=parser.parse_args()
    if not 1<=args.requests<=2000 or not 1<=args.workers<=64 or not 1<=args.trials<=5:
        parser.error("requests must be 1-2000; workers 1-64; trials 1-5")
    import os
    ports=set()
    while len(ports)<3:ports.add(port())
    public_port,admin_port,demo_port=sorted(ports)
    public=f"http://127.0.0.1:{public_port}"
    admin=f"http://127.0.0.1:{admin_port}"
    demo=f"http://127.0.0.1:{demo_port}"
    key=secrets.token_hex(32)
    config={"listen":f"127.0.0.1:{public_port}","admin_listen":f"127.0.0.1:{admin_port}",
            "edge_rate":{"per_second":10000,"burst":10000},"max_in_flight":64,
            "routes":[{"name":"bench","prefix":"/api","upstream":demo,"strip_prefix":True,"api_key_env":"DEMO_BENCH_KEY"}]}
    procs=[]
    with tempfile.TemporaryDirectory() as tmp:
        root=Path(tmp)
        cfg=root/"bench.json";cfg.write_text(json.dumps(config),encoding="utf-8")
        with (root/"demo.log").open("wb") as dl,(root/"gateway.log").open("wb") as gl:
            try:
                procs.append(subprocess.Popen([str(Path(args.demo).resolve()),"-listen",f"127.0.0.1:{demo_port}"],stdout=dl,stderr=dl))
                wait_ready(demo,"/hello",procs)
                procs.append(subprocess.Popen([str(Path(args.gateway).resolve()),"-config",str(cfg)],env={**os.environ,"DEMO_BENCH_KEY":key},stdout=gl,stderr=gl))
                wait_ready(admin,"/healthz",procs)
                exercise(demo,"/hello",32,args.workers)
                exercise(public,"/api/hello",32,args.workers,key)
                results=[]
                for i in range(args.trials):
                    if i%2==0:
                        direct=exercise(demo,"/hello",args.requests,args.workers)
                        proxied=exercise(public,"/api/hello",args.requests,args.workers,key)
                    else:
                        proxied=exercise(public,"/api/hello",args.requests,args.workers,key)
                        direct=exercise(demo,"/hello",args.requests,args.workers)
                    results.append({"direct":direct,"proxied":proxied})
                median={kind:{metric:round(statistics.median([trial[kind][metric] for trial in results]),3)
                              for metric in ("rps","p50_ms","p95_ms")} for kind in ("direct","proxied")}
                print(json.dumps({"platform":platform.system()+" "+platform.machine(),"workers":args.workers,"trials":results,"median_of_trial_stats":median,
                                  "note":"Local loopback, new client connection per request, alternating order; upstream proxy can reuse connections. Not a production capacity claim."},indent=2))
            finally:
                for process in reversed(procs):
                    if process.poll() is None:
                        process.terminate()
                        try:process.wait(timeout=10)
                        except subprocess.TimeoutExpired:process.kill();process.wait()
if __name__=="__main__":
    main()
