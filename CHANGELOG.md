# Changelog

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
