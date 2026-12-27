# Changelog

## 1.1.0

- Add opt-in RS256 JWT access-token authentication, with explicit issuer, audience, expiry, subject, token type and optional route-level OAuth scopes.
- Fetch keys only from the configured certificate-validated HTTPS JWKS endpoint; bounded cache, key rotation, fetch throttling and fail-closed expiry. No JWT-to-API-key fallback.
- Pin golang-jwt/jwt v5.4.0 and include its MIT license in binary archives and Docker images.
- Add live signed-token integration tests for refusal, rotation, key endpoint outage and recovery.

### Reliability hardening

- Reject duplicate JSON object keys, noncanonical field names and excessive nesting during config validation. Use documented lowercase keys.
- Count upstream body read failures as failed circuit-breaker outcomes, even if response headers were already sent.
- Add local failure/recovery regression coverage and configuration fuzzing.
- Document the compatibility policy and staged roadmap.

## 1.0.0

- Complete the defined v1 scope, with portable Linux/Windows release artifacts, checksums, license notices, reproducible smoke tests and a bounded benchmark.
- Scope remains a single-process HTTP gateway; distributed control plane, OAuth, WAF and other advanced production features are intentionally future work.

### Policy reload milestone

- Atomic validated local policy reload, with in-flight requests retained on their original generation.
- CLI smoke tests cover invalid configuration recovery and a valid route switch, over HTTP and HTTPS.

### Reliability and trust milestone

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
