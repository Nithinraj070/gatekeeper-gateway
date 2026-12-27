# Architecture and engineering decisions

## Request flow

1. Assign a cryptographically random request ID, determine effective identity
   from the socket (or a narrowly configured trusted proxy chain), and apply the shared per-IP
   edge token bucket before handling route authentication. Invalid requests
   still consume edge tokens.
2. Reject ambiguous paths, unsupported proxy-form targets and malformed queries.
   Select the longest matching path segment prefix. No arbitrary destination
   is constructed from request input.
3. Enforce the configured method set and optional client CIDRs, reject upgrades and compare the required
   X-Api-Key hash if configured. For an API-key or public route, spend the
   selected route's per-IP token now.
4. Acquire an optional route slot and global nonblocking concurrency slot.
   JWT routes acquire these slots before verifying a token so outbound key
   fetches and signature verification are bounded. A valid token and required
   scopes are checked before spending the route token. Then validate and buffer
   the bounded input body; oversized requests are rejected before upstream writes.
5. Select an eligible round-robin member, start a route deadline and forward to it through Go's
   standard-library ReverseProxy. Rebuild ordinary forwarding headers and
   remove gateway credentials. Keep normal application auth headers.
6. Record status and duration when a request finishes. A single process-local
   counter set, discrete latency bins and upstream outcomes drive the Prometheus exposition and embedded dashboard.

## Design choices

- **Fixed JSON configuration:** explicit routes reduce destination ambiguity and
  make tests reproducible. Optional local polling atomically replaces validated policy generations. Listener and TLS changes require restart.
- **Token bucket:** refill with elapsed time and cap at burst. A mutex serializes
  a limiter's state. The map has a hard client cap and only fully refilled idle
  buckets are evictable. If capacity is exhausted, unknown clients are refused.
- **Fail closed:** missing configured key prevents startup; invalid authentication
  never reaches upstream. Untrusted server TLS certificates are rejected.
- **No automatic retries:** HTTP failures are not evidence that a mutation did
  not take place. The gateway does not implement retries. Go’s standard transport may perform its documented idempotent connection retries.
- **Resource limits:** combined configured body allowance is bounded. The actual
  process will allocate more than raw body size (HTTP buffers, Go runtime, logs).
  Long-lived responses share admitted slots until complete.
- **Metrics:** atomic counters and bounded static route labels avoid high-cardinality
  metrics and retain no request content. Concurrent observations can be slightly
  out of phase; the dashboard shows approximate process-local totals, not a
  transactional analytics store.
- **Control plane:** separate loopback-only listener with no external assets,
  no config mutation, and a loopback Host check. This is isolation for local
  evaluation, not identity-based administrative authorization.
- **Deployment:** Linux binaries and HTTP behavior verified locally; Windows
  binaries cross-built. CI defines Linux/Windows checks and container builds.
  See the security and verification documents for precise boundaries.

## JWT authentication

Each JWT route has an immutable issuer, audience, token type and scope policy.
The configured HTTPS JWKS endpoint is the only public-key source. Routes with
the same endpoint and TTL share a bounded cache in that policy generation.
A single synchronous refresh is admitted at most once per five seconds after
completion; other requests can use fresh known keys or fail closed. On
expiration, the previous key set cannot authorize requests until a successful
refresh. API-key policy is separate and is never used as JWT fallback.
See [JWT setup and limitations](JWT.md).

## Pool and circuit isolation

Each static upstream has independent health counters, an optional passive circuit
breaker and a fixed reverse proxy. A lease records the breaker generation so that
late completions from an earlier state cannot clear a newly opened circuit. A
single half-open request is admitted after cooldown. Active health checks are
cancellable, never follow redirects, and start in the unverified/unavailable state.
When every endpoint is unavailable the gateway returns 503; it does not send the
same request to a second endpoint after a failure. An upstream response that
terminates prematurely counts as a failed upstream outcome, even when the
client has already received a 2xx status. The gateway cannot change a status
already sent; the client sees an interrupted body. Client cancellation alone
does not count against the upstream.

## Configuration generations

An optional bounded polling watcher hashes the local config file. A complete
valid revision creates a new Gateway and atomically replaces the current one.
Requests acquire a reference to the active generation and release it on return.
Retired generations are disposed only after their last active request completes;
health workers are cancelled and idle connections closed. Invalid configurations
leave the active generation intact. Metrics, limits and health state reset on
replacement; listener addresses and TLS certificate changes still require restart.

## Scope

This project deliberately supports configured HTTP(S) reverse proxying, not
universal protocol proxying. The intent is a small, understandable codebase
which shows how routing, admission control, authentication, deadlines and
observability fit together. A production installation requires threat modeling,
load testing, TLS termination and application-level authorization.
