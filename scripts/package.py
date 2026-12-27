#!/usr/bin/env python3
"""Build self-contained, checksummed Linux/Windows release ZIPs."""
import argparse
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import zipfile

ROOT=Path(__file__).resolve().parents[1]

def build_archive(target,version,out,goroot,temp):
    name=f"gatekeeper-{version}-{target}-amd64"
    directory=temp/name
    directory.mkdir()
    suffix=".exe" if target=="windows" else ""
    env={**os.environ,"GOOS":target,"GOARCH":"amd64","CGO_ENABLED":"0"}
    for cmd in ("gatekeeper","demo"):
        subprocess.run(["go","build","-trimpath","-ldflags",f"-s -w -X main.version={version}","-o",str(directory/(cmd+suffix)),f"./cmd/{cmd}"],cwd=ROOT,env=env,check=True)
    for file in ("README.md","LICENSE","THIRD_PARTY_NOTICES.md","CHANGELOG.md"):
        shutil.copy2(ROOT/file,directory/file)
    shutil.copytree(ROOT/"configs",directory/"configs")
    shutil.copytree(ROOT/"docs",directory/"docs")
    notices=directory/"third-party"
    notices.mkdir()
    shutil.copy2(ROOT/"third-party/golang-jwt-LICENSE.txt",notices/"golang-jwt-LICENSE.txt")
    for file in ("LICENSE","PATENTS"):
        source=goroot/file
        if source.is_file(): shutil.copy2(source,notices/("Go-"+file+".txt"))
    for module in ("crypto","net","sys","text"):
        for file in ("LICENSE","PATENTS"):
            source=goroot/"src/vendor/golang.org/x"/module/file
            if source.is_file():shutil.copy2(source,notices/(f"golang.org-x-{module}-{file}.txt"))
    (directory/"QUICKSTART.txt").write_text(
        "Gatekeeper local demo\n"
        "=====================\n"
        "Extract this archive. Open two terminals in this folder.\n"
        "These commands use a public synthetic key for loopback testing ONLY.\n\n"
        "Windows PowerShell, terminal 1: .\\demo.exe\n"
        "Windows PowerShell, terminal 2:\n"
        "  $env:GATEKEEPER_DEMO_KEY = 'local-demo-key-not-for-production'\n"
        "  .\\gatekeeper.exe -config configs/gatekeeper.json\n\n"
        "Linux, terminal 1: ./demo\n"
        "Linux, terminal 2:\n"
        "  export GATEKEEPER_DEMO_KEY=local-demo-key-not-for-production\n"
        "  ./gatekeeper -config configs/gatekeeper.json\n"
        "If a Linux extractor strips executable permissions, run chmod +x demo gatekeeper.\n\n"
        "Open http://127.0.0.1:9090/ for the dashboard.\n"
        "In another terminal run curl (curl.exe on Windows):\n"
        '  curl -H "X-Api-Key: local-demo-key-not-for-production" http://127.0.0.1:8080/api/hello\n'
        "Stop each process with Ctrl+C. See README.md and docs/SECURITY.md before network deployment.\n",
        encoding="utf-8")
    archive=out/(name+".zip")
    with zipfile.ZipFile(archive,"w",compression=zipfile.ZIP_DEFLATED,compresslevel=9) as z:
        for file in sorted(directory.rglob("*")):
            if file.is_file():z.write(file,Path(name)/file.relative_to(directory))
    with zipfile.ZipFile(archive) as z:
        if z.testzip() is not None:raise RuntimeError("archive CRC check failed")
    return archive

def main():
    parser=argparse.ArgumentParser()
    parser.add_argument("--version",required=True)
    parser.add_argument("--output",default="dist")
    options=parser.parse_args()
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9.-]+)?",options.version):
        parser.error("version must be a semantic version (without leading v)")
    out=Path(options.output).resolve()
    out.mkdir(parents=True,exist_ok=True)
    goroot=Path(subprocess.check_output(["go","env","GOROOT"],text=True).strip())
    with tempfile.TemporaryDirectory() as tmp:
        archives=[build_archive(target,options.version,out,goroot,Path(tmp)) for target in ("linux","windows")]
    lines=[]
    for archive in archives:
        with archive.open("rb") as f:
            digest=hashlib.file_digest(f,"sha256").hexdigest()
        lines.append(f"{digest}  {archive.name}")
        print(f"{archive.name}: {archive.stat().st_size} bytes, sha256={digest}")
    (out/"SHA256SUMS.txt").write_text("\n".join(lines)+"\n",encoding="ascii")

if __name__=="__main__":
    main()
