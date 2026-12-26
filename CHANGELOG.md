# Changelog

## 0.3.0 (development)

- Atomic validated local policy reload, with in-flight requests retained on their original generation.
- CLI smoke tests cover invalid configuration recovery and a valid route switch, over HTTP and HTTPS.

## 0.2.0 (development)

- Round-robin upstream pools, opt-in active health checks and generation-safe passive circuit breakers.
- Multiple valid keys for controlled restart-based credential rotation.
- Optional inbound TLS, route-specific concurrency limits and upstream availability telemetry.
- Explicit trusted-proxy CIDRs, route client allowlists, readiness, per-upstream outcomes and latency histograms.
- Container demo now has two backend instances; CI verifies load balancing.

## 0.1.0 - 2026-12-27

- Initial configurable HTTP(S) reverse proxy and route policies.
- Environment-backed API keys, bounded client token buckets, method and body
  limits, concurrency admission and upstream deadlines.
- Request correlation, structured logs, Prometheus-compatible metrics and
  embedded loopback dashboard.
- Demo application, smoke tests, concurrent and refusal-path tests, CI,
  Docker configuration, MIT license, security and verification documentation.

Initial evaluation release. Production-grade security and distributed operation
are future work.
