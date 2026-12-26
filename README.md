# Gatekeeper Gateway

[![CI](https://github.com/Nithinraj070/gatekeeper-gateway/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Nithinraj070/gatekeeper-gateway/actions/workflows/ci.yml)

A focused, dependency-free Go HTTP API gateway with explicit route policies,
bounded resource usage and explainable request outcomes.

**Status:** v1.0.0 release for the defined single-process HTTP gateway scope. This is a working, tested gateway, not a certified production security appliance. It is unrelated to the OPA Gatekeeper project.

## What it does

- Segment-aware, longest-prefix routing to explicitly configured HTTP(S) upstreams.
- Optional removal of the matched prefix and support for upstream base paths.
- Round-robin upstream pools, optional active health probes and per-endpoint circuit breakers; subsequent requests avoid unavailable endpoints without gateway-level replay.
- Optional inbound TLS 1.2+ and multiple environment-backed API keys for rotation.
- Optional trusted proxy CIDRs and route-level client CIDR allowlists with spoof-resistant forwarding.
- Optional per-route concurrency caps in addition to the global admission limit.
- Per-route allowed methods and optional API-key authentication; secrets come from
  environment variables rather than configuration files.
- Global and per-route per-source-IP token buckets with bounded client state,
  burst control and HTTP 429 responses with Retry-After.
- Admission control, bounded request bodies, upstream deadlines and clear 502/504 errors.
- Request IDs and structured access logs: route, upstream index, method, status, duration, response
  bytes; no query, body, API key, or authorization values.
- Live local dashboard, liveness/readiness endpoints and Prometheus-compatible counters, per-upstream outcomes and latency histograms on a separate
  loopback listener.
- Configuration validation, optional atomic policy reload, graceful shutdown, sample service, Docker recipe,
  integration tests and cross-platform build workflow.

## Architecture

```mermaid
flowchart LR
  C[HTTP client] --> E[Edge token bucket]
  E --> R[Longest-prefix route]
  R --> A[Method and API-key check]
  A --> L[Route token bucket]
  L --> B[Concurrency and body limits]
  B --> P[Deadline-bound reverse proxy]
  P --> U[Configured upstream]
  P --> O[Request ID, logs, counters]
  O --> M[Loopback admin port]
```

## Downloads

See [GitHub Releases](https://github.com/Nithinraj070/gatekeeper-gateway/releases) for Linux and Windows amd64 ZIP archives and SHA256SUMS.txt. Extract the archive and follow QUICKSTART.txt; Go is not needed to run the prebuilt binaries.

## Quick start (local)

Install Go 1.27.x. The code targets Go 1.23 language features; the current test
matrix uses Go 1.27.5/1.27.x. No third-party Go modules are required.

Clone or extract this repository, then open two terminals at its root.

Terminal 1:

```sh
go run ./cmd/demo
```

Terminal 2 (macOS/Linux):

```sh
export GATEKEEPER_DEMO_KEY="local-demo-key-not-for-production"
go run ./cmd/gatekeeper -config configs/gatekeeper.json -check
go run ./cmd/gatekeeper -config configs/gatekeeper.json
```

Windows PowerShell, terminal 2:

```powershell
$env:GATEKEEPER_DEMO_KEY = "local-demo-key-not-for-production"
go run ./cmd/gatekeeper -config configs/gatekeeper.json -check
go run ./cmd/gatekeeper -config configs/gatekeeper.json
```

Run a request from a third terminal using the same synthetic demo key (for local testing only; never use it in production):

```sh
curl -i http://127.0.0.1:8080/api/hello
curl -i -H "X-Api-Key: local-demo-key-not-for-production" http://127.0.0.1:8080/api/hello
curl -i -H "X-Api-Key: local-demo-key-not-for-production" http://127.0.0.1:8080/api/slow
curl http://127.0.0.1:9090/metrics
```

For PowerShell use `curl.exe`. Open [the local dashboard](http://127.0.0.1:9090/) in your browser to see request counts update. Expected outcomes: 401, 200, 504 and
the metrics exposition. Send five quick authenticated requests to see the
burst limit (four immediately available tokens at the start; refill is time-based).

### Docker

From the repository root, set GATEKEEPER_DEMO_KEY in the shell to a local test key, then:

```sh
docker compose up --build
```

The gateway binds only to host loopback port 8080. Two demo upstreams are on the private Compose network; responses expose the demo instance name so round-robin balancing is visible. The admin listener and dashboard are deliberately not published. On a non-container local run, `/healthz` checks process liveness, `/readyz` checks route eligibility (not connectivity for unprobed endpoints), and `/metrics` exposes counters.
Docker is an additional packaging path; see verification status for local
container-test coverage.

## Configuration

All top-level keys are optional except a nonempty routes list. Unknown keys
are rejected. Defaults: public 127.0.0.1:8080, admin 127.0.0.1:9090, 1 MiB body,
64 concurrent upstream requests, 4096 client buckets per limiter, edge 100/s
with burst 200. Body size and concurrency have explicit bounded maxima; the
product may not exceed 512 MiB of raw input bytes.

| Route key | Meaning |
| --- | --- |
| name | Unique identifier used as a bounded metrics label |
| prefix | Unique absolute path prefix, matched on segment boundaries |
| upstream | Fixed HTTP or HTTPS URL, optionally with a base path |
| strip_prefix | Remove matched route prefix before forwarding |
| api_key_env | Optional environment variable containing a key (minimum 16 bytes; use 32 random bytes or more) |
| methods | Allowed subset of GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS; all listed if omitted |
| timeout | Deadline for upstream operation, default 10s; 100ms–120s |
| rate | Token bucket per source IP, {per_second, burst}; omitted or both zero disables route bucket |

Example configurations are in [configs](configs/), including `ha-demo.json` for
two demo instances on ports 8081 and 8082. Start the second with
`go run ./cmd/demo -listen 127.0.0.1:8082 -name demo-b` and the first with
`-name demo-a`, then run Gatekeeper against the HA configuration.

Use `upstreams` (array of 1–16 absolute HTTP(S) URLs) instead of `upstream`
when balancing multiple endpoints. `health` is optional: set an absolute
read-only health path, interval (1s–5m), timeout and healthy/unhealthy thresholds.
Endpoints are not eligible until they satisfy the first health checks; redirects
are not followed. `breaker` is optional: failure_threshold (1–100) and cooldown
(100ms–5m). A 5xx/transport failure counts; after cooldown one half-open probe is
admitted. No replay of an already selected request to another backend.

`api_key_envs` accepts up to 16 environment variable names instead of
`api_key_env`. Set old and new keys together, restart, move clients to the new key,
then remove the old variable and restart. Each protected route also accepts
`max_in_flight` up to the global limit. A route can optionally restrict the effective client IP using
`allowed_client_cidrs` (list of canonical CIDR ranges).

For HTTPS on the public listener, configure
`"tls": {"cert_file": "/path/cert.pem", "key_file": "/path/key.pem"}`.
Use a valid certificate from your deployment environment and never commit its
private key. Admin remains HTTP on loopback. Certificate/key validation is
included in `-check`.

Enable optional safe policy reload with `-reload-interval 2s`. Gatekeeper polls
the local JSON file, retains the last valid policy if a revision is invalid, and
swaps only after validation. In-flight requests keep their old policy. Listener
addresses and TLS certificate configuration require restart; counters, limiter
state and active health verification restart at reload. Newly checked pools may
briefly return 503 until their first successful probes.

 Routing rejects ambiguous
paths (dot segments, duplicate slashes, semicolons, double encoding, and
noncanonical escapes) and malformed query strings. It does not forward absolute
proxy-form requests, WebSocket upgrades, CONNECT or arbitrary schemes.

## Security model and limitations

Read [docs/SECURITY.md](docs/SECURITY.md) before deploying to a network beyond
your machine. Key points:

- Configuration is trusted administrator input; never expose configuration editing
  to untrusted users. Fixed upstreams avoid request-driven destination selection.
- Inbound traffic defaults to HTTP; optional TLS uses administrator-provided
  certificates. Do not expose API keys over cleartext networks.
- Source identity is the socket IP by default. You can explicitly configure
  `trusted_proxy_cidrs` for your own immediate proxies that append verified
  client addresses to X-Forwarded-For. The gateway walks from the nearest hop
  and reconstructs a single effective client IP. Never trust a broad or user-controlled
  network. Behind an unconfigured proxy, its clients share one limit bucket.
- Authentication uses one or more shared secrets per protected route, not OAuth,
  user management or authorization for upstream resources.
- No gateway-level request replay/failover retry. Go’s HTTP transport can retry
  certain idempotent requests on failed reused connections; application mutations
  still require explicit idempotency guarantees.
- Rate limits and metrics reset on restart; no distributed rate-limit store.
- Request bodies are buffered up to the configured limit before forwarding.
  Response streaming is best effort within the server deadline; once response
  headers have been sent, a timeout may truncate the body instead of returning 504.
- When the client-map limit is reached, unknown clients receive 429 rather than
  evicting active limited clients. This is bounded-state protection, not DDoS mitigation.
- The gateway trusts its configured upstreams and is not a WAF. Upstream
  applications still need their own validation, authentication as applicable,
  and permission checks.

## Development

```sh
go test ./...
go test -race ./...
go vet ./...
go build -o bin/gatekeeper ./cmd/gatekeeper
go build -o bin/demo ./cmd/demo
python3 scripts/smoke.py --gateway bin/gatekeeper --demo bin/demo
```

On Windows use `.exe` filenames for the two build outputs. The smoke test uses
only loopback ports and synthetic requests. See [docs/VERIFICATION.md](docs/VERIFICATION.md)
for the actual recorded checks and limitations.

## Benchmark

Run the bounded synthetic benchmark after building both binaries:

```sh
python3 scripts/benchmark.py --gateway bin/gatekeeper --demo bin/demo
```

The script starts disposable loopback services, compares direct and proxied requests and reports latency and throughput. It is not a production load test. See [recorded results](docs/BENCHMARK.md).

## Roadmap

- Benchmark representative workloads and document memory/latency tradeoffs.
- Authenticated remote administration and a production deployment profile.
- Distributed quotas and state-preserving configuration reload.
- Richer telemetry and configurable load-balancing strategies.

Contributions should include tests, documentation and a clearly defined threat
model. See [CONTRIBUTING.md](CONTRIBUTING.md) and the [architecture decisions](docs/ARCHITECTURE.md). MIT-licensed; see [third-party notices](THIRD_PARTY_NOTICES.md).
