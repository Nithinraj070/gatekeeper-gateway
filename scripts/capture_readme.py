#!/usr/bin/env python3
"""Capture real dashboard screenshots using disposable v1 demo processes.

Optional docs tool: Python Playwright plus Chromium; no runtime dependency.
Build the gateway and demo first, then see --help for capture arguments.
"""
import argparse
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile

from playwright.sync_api import expect as browser_expect, sync_playwright
from smoke import call, port, wait_ready


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--gateway", required=True)
    parser.add_argument("--demo", required=True)
    parser.add_argument("--chromium", help="Optional system Chromium executable")
    parser.add_argument("--output", default="docs/assets")
    args = parser.parse_args()
    output = Path(args.output).resolve()
    output.mkdir(parents=True, exist_ok=True)
    ports = set()
    while len(ports) < 4:
        ports.add(port())
    gateway_port, admin_port, demo_a_port, demo_b_port = sorted(ports)
    public = f"http://127.0.0.1:{gateway_port}"
    admin = f"http://127.0.0.1:{admin_port}"
    a = f"http://127.0.0.1:{demo_a_port}"
    b = f"http://127.0.0.1:{demo_b_port}"
    key = secrets.token_hex(32)
    env = {**os.environ, "GATEKEEPER_SCREENSHOT_KEY": key}
    config = {
        "listen": f"127.0.0.1:{gateway_port}",
        "admin_listen": f"127.0.0.1:{admin_port}",
        "edge_rate": {"per_second": 1000, "burst": 1000},
        "routes": [
            {"name": "catalog", "prefix": "/catalog", "upstreams": [a, b],
             "strip_prefix": True, "api_key_env": "GATEKEEPER_SCREENSHOT_KEY",
             "health": {"path": "/healthz", "interval": "1s", "timeout": "200ms",
                        "unhealthy_after": 1, "healthy_after": 1}},
            {"name": "orders", "prefix": "/orders", "upstream": b,
             "strip_prefix": True, "api_key_env": "GATEKEEPER_SCREENSHOT_KEY",
             "timeout": "300ms", "breaker": {"failure_threshold": 1, "cooldown": "30s"}},
            {"name": "public", "prefix": "/public", "upstream": a,
             "strip_prefix": True, "rate": {"per_second": 0.01, "burst": 4}},
        ],
    }
    procs = []
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        cfg = root / "config.json"
        cfg.write_text(json.dumps(config), encoding="utf-8")
        with (root / "demo.log").open("wb") as dl, (root / "gateway.log").open("wb") as gl:
            try:
                for address, label in ((demo_a_port, "demo-a"), (demo_b_port, "demo-b")):
                    procs.append(subprocess.Popen(
                        [str(Path(args.demo).resolve()), "-listen", f"127.0.0.1:{address}", "-name", label],
                        stdout=dl, stderr=dl))
                wait_ready(a, "/hello", procs)
                wait_ready(b, "/hello", procs)
                procs.append(subprocess.Popen(
                    [str(Path(args.gateway).resolve()), "-config", str(cfg)],
                    env=env, stdout=gl, stderr=gl))
                wait_ready(admin, "/readyz", procs)

                def expect(path, status, token=None):
                    got, body, _ = call(public, path, token)
                    if got != status:
                        raise AssertionError(f"{path}: expected {status}, received {got}")
                    return body

                with sync_playwright() as p:
                    browser = p.chromium.launch(executable_path=args.chromium)
                    page = browser.new_page(viewport={"width": 1360, "height": 900},
                                            device_scale_factor=1, color_scheme="dark")
                    errors = []
                    page.on("pageerror", lambda error: errors.append(str(error)))
                    page.goto(admin + "/", wait_until="networkidle")
                    browser_expect(page.locator("#health-text")).to_have_text("Gateway online", timeout=10000)
                    # A warm, healthy pool, real authentication refusals and rate limits.
                    instances = set()
                    for _ in range(24):
                        instances.add(json.loads(expect("/catalog/hello", 200, key))["instance"])
                    assert instances == {"demo-a", "demo-b"}
                    for _ in range(6):
                        expect("/catalog/hello", 401)
                    for _ in range(16):
                        expect("/orders/hello", 200, key)
                    for _ in range(4):
                        expect("/public/hello", 200)
                    for _ in range(10):
                        expect("/public/hello", 429)
                    for _ in range(3):
                        expect("/missing", 404)
                    browser_expect(page.locator("#total")).to_have_text("63", timeout=10000)
                    healthy = json.loads(call(admin, "/api/stats")[1])
                    assert all(r["available_upstreams"] == r["upstreams"] for r in healthy["routes"])
                    assert not errors, errors
                    page.screenshot(path=str(output / "dashboard-live.png"), full_page=True)

                    # Actual upstream deadline trips the orders circuit breaker.
                    expect("/orders/slow", 504, key)
                    for _ in range(7):
                        expect("/orders/hello", 503, key)
                    for _ in range(10):
                        expect("/catalog/hello", 200, key)
                    assert call(admin, "/readyz")[0] == 503
                    assert call(admin, "/healthz")[0] == 200
                    browser_expect(page.locator("#total")).to_have_text("81", timeout=10000)
                    browser_expect(page.locator("#routes tr").filter(has_text="orders").locator("td").nth(1)).to_have_text("0 / 1")
                    degraded = json.loads(call(admin, "/api/stats")[1])
                    assert not errors, errors
                    page.screenshot(path=str(output / "dashboard-circuit-open.png"), full_page=True)
                    browser.close()
                    print(json.dumps({"healthy": healthy, "circuit_open": degraded,
                                      "browser_errors": errors}, indent=2))
            finally:
                for process in reversed(procs):
                    if process.poll() is None:
                        process.terminate()
                        try:
                            process.wait(timeout=10)
                        except subprocess.TimeoutExpired:
                            process.kill()
                            process.wait()


if __name__ == "__main__":
    main()
