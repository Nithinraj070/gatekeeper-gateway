<div align="center">

<img src="docs/assets/gatekeeper-mark.svg" alt="Gatekeeper shield" width="88">

# Gatekeeper Gateway

**Protect your APIs. Control traffic. See what happens.**

A self-hosted HTTP(S) API gateway written in Go. Put one policy-enforcement
layer in front of your backend services, with no operational cloud dependency
and one pinned JWT verification dependency.

[![Release](https://img.shields.io/github/v/release/Nithinraj070/gatekeeper-gateway?style=flat-square&color=16836c)](https://github.com/Nithinraj070/gatekeeper-gateway/releases/latest)
[![CI](https://github.com/Nithinraj070/gatekeeper-gateway/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Nithinraj070/gatekeeper-gateway/actions/workflows/ci.yml)
[![MIT License](https://img.shields.io/badge/license-MIT-16836c?style=flat-square)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.27%20tested-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![Platforms](https://img.shields.io/badge/platforms-Windows%20%7C%20Linux-425a70?style=flat-square)](https://github.com/Nithinraj070/gatekeeper-gateway/releases/latest)

[**Download**](https://github.com/Nithinraj070/gatekeeper-gateway/releases/latest) · [Run the demo](#run-the-demo) · [Features](#what-gatekeeper-does) · [Architecture](#architecture) · [Verification](#tested-not-just-claimed)

</div>

---

<p align="center">
  <img src="docs/assets/dashboard-live.png" alt="Gatekeeper live dashboard showing actual API traffic, denied requests, and available upstreams" width="100%">
</p>

<p align="center"><sub>Actual v1.0.0 dashboard, captured after sending real HTTP requests to disposable local demo services. No mock counters or fabricated traffic.</sub></p>

## Why Gatekeeper?

When an API starts receiving traffic, its backend shouldn't have to implement the
same routing, authentication, rate limits and failure handling in every service.
Gatekeeper centralizes these policies in a single Go binary, while keeping
the upstream application responsible for its own business logic.

- **Control access:** check API keys or signed access tokens, client networks and permitted HTTP methods before requests reach your services.
- **Contain failures:** distribute requests across healthy upstreams, cap concurrency, enforce timeouts and avoid already-failing endpoints.
- **Know what's happening:** follow request IDs, structured logs, route availability, latency histograms and a live local dashboard.
- **Stay in control:** configure it with JSON, run it locally or in Docker, and replace valid route policies without interrupting in-flight requests.

Gatekeeper is a focused, tested single-process gateway, not a replacement for a
full enterprise service mesh or a certified security appliance.

## What Gatekeeper does

| Capability | What's implemented |
| :--- | :--- |
| Routing | Longest-prefix, segment-aware routes; optional prefix stripping; fixed HTTP(S) upstreams |
| Authentication | Environment-backed API keys or RS256 JWT access tokens, HTTPS JWKS key rotation, route scopes, method and client CIDR policies |
| Rate limiting | Global and per-route token buckets, bounded client maps, HTTP 429 with retry hints |
| Load balancing | Round-robin pools of up to 16 upstreams per route |
| Resilience | Health probes, circuit breakers, per-route and global concurrency caps, body limits, deadlines |
| TLS & identity | Optional inbound TLS 1.2+, validated outbound certificates, explicit trusted-proxy CIDRs |
| Safe reload | Invalid config stays rejected; in-flight requests keep their original policy generation |
| Observability | Generated request IDs, JSON logs, Prometheus metrics, liveness/readiness endpoints and embedded dashboard |

### See a real upstream failure
<p align="center">
  <img src="docs/assets/dashboard-circuit-open.png" alt="Actual dashboard after the orders upstream times out: orders has zero of one available upstreams, while catalog remains two of two available" width="100%">
</p>

The synthetic orders endpoint exceeded its deadline, opening its configured
circuit breaker. The dashboard shows **0/1 orders upstreams available** and eight
5xx responses, while the catalog pool remains **2/2 available**. These screenshots
come from the same running gateway, before and after a real failure.
[Reproduce the capture](docs/SCREENSHOTS.md).

## Run the demo

### Download a ready-to-run binary

| Platform | Release package |
| :--- | :--- |
| Windows x64 | [Download ZIP](https://github.com/Nithinraj070/gatekeeper-gateway/releases/download/v1.1.0/gatekeeper-1.1.0-windows-amd64.zip) |
| Linux x64 | [Download ZIP](https://github.com/Nithinraj070/gatekeeper-gateway/releases/download/v1.1.0/gatekeeper-1.1.0-linux-amd64.zip) |

[View release notes and SHA-256 checksums](https://github.com/Nithinraj070/gatekeeper-gateway/releases/tag/v1.1.0).
No Go installation or additional runtime is required for the prebuilt demo.

The stock ZIP starts one demo route. It exercises authentication, rate limits and timeouts; the two-route screenshots above use the separate [capture scenario](docs/SCREENSHOTS.md).

Extract the ZIP and open two terminals in the extracted folder.

### Windows (PowerShell)

Terminal 1: start the example backend.

```powershell
.\demo.exe
```

Terminal 2: start Gatekeeper.

```powershell
$env:GATEKEEPER_DEMO_KEY = "local-demo-key-not-for-production"
.\gatekeeper.exe -config configs/gatekeeper.json
```

<details>
<summary><b>Linux</b></summary>

Terminal 1:

```bash
chmod +x demo gatekeeper
./demo
```

Terminal 2:

```bash
export GATEKEEPER_DEMO_KEY="local-demo-key-not-for-production"
./gatekeeper -config configs/gatekeeper.json
```

</details>

Open the local dashboard: **http://127.0.0.1:9090/**

Use a third terminal to send real requests (use `curl.exe` on Windows):

```bash
# Missing key: 401 Unauthorized
curl -i http://127.0.0.1:8080/api/hello

# Correct key: 200 OK
curl -i -H "X-Api-Key: local-demo-key-not-for-production" http://127.0.0.1:8080/api/hello

# Slow upstream: 504 Gateway Timeout
curl -i -H "X-Api-Key: local-demo-key-not-for-production" http://127.0.0.1:8080/api/slow
```

Watch the dashboard counters update. Send several authenticated calls in quick
succession to reach the token bucket limit and see a 429 response. Wait for tokens
to refill before repeating a timed-out request.

> The example key is publicly documented and is **only** for this loopback demo.
> Use unique high-entropy secrets and TLS for real deployments.

### Run from source or Docker

<details>
<summary><b>From source (Go 1.27.x recommended)</b></summary>

```bash
git clone https://github.com/Nithinraj070/gatekeeper-gateway.git
cd gatekeeper-gateway
go run ./cmd/demo
```

In another terminal, set `GATEKEEPER_DEMO_KEY` as shown above and run:

```bash
go run ./cmd/gatekeeper -config configs/gatekeeper.json -check
go run ./cmd/gatekeeper -config configs/gatekeeper.json
```

</details>

<details>
<summary><b>Docker Compose: two upstream instances</b></summary>

Clone the source, set `GATEKEEPER_DEMO_KEY` in your shell and run:

```bash
docker compose up --build
```

The gateway exposes port 8080 on host loopback only. The two demo backends stay
on a private Compose network; successful responses show which instance handled
each request. Admin endpoints are intentionally not exposed from the container.

</details>

## Architecture

```mermaid
flowchart LR
    C["Client"] --> E["Edge rate limit"]
    E --> R["Route match"]
    R --> A["Method / IP / key policy"]
    A --> L["Route quota + admission"]
    L --> P["Deadline-bound proxy"]
    P --> S{"Eligible upstream pool"}
    S --> U1["Service A"]
    S --> U2["Service B"]
    H["Health probes + circuit state"] -.-> S
    P -.-> O["Request logs + metrics"]
    O --> D["Local admin dashboard"]
```

Policy decisions happen before forwarding. Each selected upstream has its own
health and circuit state; a failed request is not blindly replayed to another
backend. The optional local watcher atomically switches validated policy
generations and retires the old generation after active requests finish.

[Read the engineering decisions](docs/ARCHITECTURE.md).

## Configure a route

Gatekeeper uses a strict JSON config file. The following example protects an
API served by two local instances:

```json
{
  "listen": "127.0.0.1:8080",
  "admin_listen": "127.0.0.1:9090",
  "routes": [
    {
      "name": "catalog",
      "prefix": "/api",
      "upstreams": [
        "http://127.0.0.1:8081",
        "http://127.0.0.1:8082"
      ],
      "strip_prefix": true,
      "api_key_env": "GATEKEEPER_DEMO_KEY",
      "methods": ["GET", "POST"],
      "timeout": "2s",
      "rate": {"per_second": 5, "burst": 10},
      "health": {"path": "/healthz", "interval": "2s", "timeout": "500ms"},
      "breaker": {"failure_threshold": 3, "cooldown": "5s"}
    }
  ]
}
```

Validate a configuration before running (assuming the executable is on your PATH):

```bash
gatekeeper -config configs/gatekeeper.json -check
```

Enable opt-in safe policy reload with `-reload-interval 2s`.

- [Full configuration reference](docs/CONFIGURATION.md)
- [Single, dual-upstream and Docker examples](configs/)
- [Security and deployment boundaries](docs/SECURITY.md)

### Protect a real API with JWT

Configure a trusted HTTPS issuer, audience and JWKS endpoint. Gatekeeper
verifies RS256 access tokens, enforces required scopes, and refreshes signing
keys without a restart. API-key routes remain unchanged.

```json
"jwt": {
  "issuer": "https://issuer.example.com/",
  "audience": "https://api.example.com",
  "jwks_url": "https://issuer.example.com/.well-known/jwks.json",
  "required_scopes": ["orders:read"]
}
```

[JWT setup, security boundaries, rotation and tested refusal paths](docs/JWT.md).

## Tested, not just claimed

**v1.1 JWT tests:** real RSA signatures and HTTPS JWKS fixtures, invalid-token and scope refusal, signing-key rotation, expired-cache outage and recovery. Run `go test -v ./internal/gateway -run 'Test(JWT|JWKS)'`. See [verification](docs/JWT.md#verification).

**v1.0.0 verification (historical baseline)**

| Check | Result |
| :--- | :--- |
| Go tests | 27 top-level tests plus subtests |
| Gateway package statement coverage | 91.7% |
| Race detector | Passed |
| Native Windows and Linux integration | Passed |
| HTTP and certificate-validated HTTPS | Passed |
| Two-backend Docker load balancing | Passed |
| Linux and Windows ZIP packages | Generated and checksum-verified |
| Browser dashboard | Real Chromium render, live polling and both route states verified |

[CI run](https://github.com/Nithinraj070/gatekeeper-gateway/actions/runs/52007962193) ·
[Release validation](https://github.com/Nithinraj070/gatekeeper-gateway/actions/runs/52008252996) ·
[Full verification record](docs/VERIFICATION.md)

### Local performance baseline

In three alternating loopback trials, 1,000 direct and 1,000 gateway requests
per trial completed successfully using 16 concurrent clients.

| Through the gateway | Median of three trials |
| :--- | ---: |
| Throughput | 1,254.7 requests/s |
| p50 request latency | 9.181 ms |
| p95 request latency | 24.564 ms |

Those measurements include application, client and network overhead on one
machine. They are **not** a production capacity or universal latency claim.
[See results, methodology and reproduction commands](docs/BENCHMARK.md).

### Run the checks yourself

```bash
go vet ./...
go test ./...
go test -race ./...
go build -o bin/gatekeeper ./cmd/gatekeeper
go build -o bin/demo ./cmd/demo
python3 scripts/smoke.py --gateway bin/gatekeeper --demo bin/demo
```

On Windows, add `.exe` to the binary paths. The smoke test starts disposable
services on loopback and sends synthetic requests only.

## Boundaries & roadmap

Gatekeeper is useful today for configured HTTP(S) APIs, local integration
testing and learning gateway internals. It intentionally does not support
WebSocket upgrades, CONNECT tunneling, a distributed rate-limit store, OAuth login or token issuance,
or a full web application firewall. Admin is loopback-only; upstream services
must still enforce application authorization. The project has not undergone
an independent security audit.

Future work: distributed coordination, authenticated remote administration,
state-preserving reload and additional load-balancing policies.

## Contributing

Read the [roadmap and compatibility policy](docs/ROADMAP.md) for planned improvements and supported interfaces.

Start with the [architecture](docs/ARCHITECTURE.md), [configuration](docs/CONFIGURATION.md)
and [contribution guide](CONTRIBUTING.md). Bug reports with reproducible examples,
tests and documentation improvements are welcome.

Licensed under the [MIT License](LICENSE). See [third-party notices](THIRD_PARTY_NOTICES.md)
for the Go runtime and JWT library. Unrelated to the OPA Gatekeeper project.

<div align="center">
<sub>Built to make gateway decisions visible, bounded and testable.</sub>
</div>
