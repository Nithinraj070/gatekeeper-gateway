# Gatekeeper Gateway

A focused, dependency-free Go HTTP API gateway with explicit route policies,
bounded resource usage and explainable request outcomes.

**Status:** v0.1.0 evaluation release. This is a working, tested prototype, not a production
security appliance. It is unrelated to the OPA Gatekeeper project.

## What it does

- Segment-aware, longest-prefix routing to explicitly configured HTTP(S) upstreams.
- Optional removal of the matched prefix and support for upstream base paths.
- Per-route allowed methods and optional API-key authentication; secrets come from
  environment variables rather than configuration files.
- Global and per-route per-source-IP token buckets with bounded client state,
  burst control and HTTP 429 responses with Retry-After.
- Admission control, bounded request bodies, upstream deadlines and clear 502/504 errors.
- Request IDs and structured access logs: route, method, status, duration, response
  bytes; no query, body, API key, or authorization values.
- Live local dashboard, health endpoint and Prometheus-compatible counters on a separate
  loopback listener.
- Configuration validation, graceful shutdown, sample service, Docker recipe,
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

The gateway binds only to host loopback port 8080. The demo upstream is on
the private Compose network. The admin listener and dashboard are deliberately not published.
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

Example configurations are in [configs](configs/). Routing rejects ambiguous
paths (dot segments, duplicate slashes, semicolons, double encoding, and
noncanonical escapes) and malformed query strings. It does not forward absolute
proxy-form requests, WebSocket upgrades, CONNECT or arbitrary schemes.

## Security model and limitations

Read [docs/SECURITY.md](docs/SECURITY.md) before deploying to a network beyond
your machine. Key points:

- Configuration is trusted administrator input; never expose configuration editing
  to untrusted users. Fixed upstreams avoid request-driven destination selection.
- Inbound traffic uses HTTP. For deployment, use a TLS-terminating edge proxy
  and private networking; do not expose API keys over cleartext networks.
- Source identity is the socket IP. Forwarded IP headers are not trusted.
  Behind another proxy, users may share a single limit bucket.
- Authentication is a single shared secret per protected route, not OAuth,
  user management or authorization for upstream resources.
- No automatic retries: side-effecting upstream requests must not be replayed
  without application-level idempotency.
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

## Roadmap

- Benchmark representative workloads and document memory/latency tradeoffs.
- TLS and authenticated admin access, with a production deployment profile.
- Multi-key rotation and policy configuration reload.
- Distributed quotas and richer telemetry.
- Optional upstream health/circuit breaker policies and per-route concurrency.

Contributions should include tests, documentation and a clearly defined threat
model. See [CONTRIBUTING.md](CONTRIBUTING.md) and the [architecture decisions](docs/ARCHITECTURE.md). MIT-licensed; see [third-party notices](THIRD_PARTY_NOTICES.md).
