# Security and deployment boundaries

This repository is an early gateway implementation intended for local evaluation
and controlled integration tests. Do not use it as the sole security barrier
for a public service.

## Threats addressed

| Threat | Mitigation | Remaining risk |
|---|---|---|
| Arbitrary forwarding destinations | Administrator-configured HTTP(S) upstreams, absolute-form requests and CONNECT rejected; environment proxy ignored | A malicious administrator or compromised config can choose harmful destinations |
| Spoofed network identity | Client socket IP by default; optional explicit trusted proxy chain; sanitized forwarding headers | Incorrect trusted proxy configuration, shared IPs, distributed abuse |
| Unauthorized route access | Environment secret or RS256 JWT access-token verification; exact issuer, audience, expiry and optional scopes | Token or key theft, application/record-level authorization, issuer/key compromise, cached revocation delay |
| Unbounded request state | Body/concurrency limits, bounded per-client buckets, server/header/deadline limits | Upstream response volume, resource contention, real DDoS, memory overhead |
| Secret exposure in gateway logs | Route labels and status only, no URLs, bodies, headers, or upstream error text | Upstream/application logs and response content are outside control |
| Path ambiguity | Conservative path validation and segment-aware matching | Upstream-specific interpretation still needs integration tests |

## Operating assumptions

- Keep the public listener loopback during development. For external deployment use the optional certificate-backed TLS listener or an
  edge that terminates TLS securely, restrict access to the gateway and upstreams, and
  handle infrastructure-level denial of service.
- Admin endpoints are unauthenticated but bound to loopback only. A loopback Host check rejects common DNS-rebinding attempts; this is not authentication. Local users
  or processes can access them. Do not use a tunnel or reverse proxy to expose
  them without independent authentication.
- Treat upstream configuration, environment secrets and executable images as
  trusted. Never store real keys in Git.
- Trust only the exact network ranges of proxies under your control that append
  a verified source IP to X-Forwarded-For. Untrusted socket peers cannot override
  identity headers. The gateway discards farther-left claims once it reaches the
  first untrusted hop; malformed nearest trusted-chain hops are rejected.
- Treat the optional configuration watcher as a trusted administrative channel.
  Only trusted service operators should be able to write the file. Valid policy
  replacements reset quotas/metrics and require fresh active health probes.
- JWT routes require a trusted HTTPS issuer and manually configured JWKS URL.
  No token-supplied key URL or embedded key is used. Keep audiences distinct
  from client IDs used for login tokens, and prefer explicit access-token type
  `at+jwt`. Key removal takes effect on successful refresh or cache expiration;
  this is not token introspection or immediate per-token revocation.
- Rate limiting is process-local; do not assume a limit applies across replicas.
- If exposing upstream application credentials, use TLS to trusted upstreams and
  do not let them echo those credentials. The gateway strips its own X-Api-Key,
  not unrelated application Authorization or Cookie headers.
- Review access control for overlapping routes and especially for backends that
  normalize HTTP paths differently. Upstream Host, redirects, cookies, and
  application authorization are outside this gateway's policy scope.
- Active health checks use independent read-only GET requests to configured paths; never configure a mutating health endpoint. The optional circuit breaker only affects subsequent admission, not retries of the current request.
- This project does not inspect payloads for malicious content or provide
  complete HTTP protocol translation. Upgrade tunneling is intentionally absent.
- After timeouts, an upstream may already have performed side effects. A 504
  is not proof of failure/no write; never retry side-effecting requests blindly.

[JWT security and operational behavior](JWT.md) describes token validation and refusal cases.

## Reporting security issues

For this early release, avoid posting exploit details or sensitive data in
public issues. Contact the repository maintainer using GitHub's private security
advisory reporting option if enabled, or ask for an appropriate private channel.
No security audit or certification is claimed.
