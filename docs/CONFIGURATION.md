# Gatekeeper configuration

All top-level keys are optional except a nonempty routes list. Unknown keys, duplicate keys (including nested objects), noncanonical key
spelling, and excessive nesting are rejected on current main. Use the exact
lowercase snake_case keys shown here. Defaults: public 127.0.0.1:8080, admin 127.0.0.1:9090, 1 MiB body,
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
| jwt | Optional RS256 bearer-token policy; mutually exclusive with API keys. See [JWT guide](JWT.md). |
| methods | Allowed subset of GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS; all listed if omitted |
| timeout | Deadline for upstream operation, default 10s; 100ms–120s |
| rate | Token bucket per source IP, {per_second, burst}; omitted or both zero disables route bucket |

Example configurations are in [configs](../configs/), including `ha-demo.json` for
two demo instances on ports 8081 and 8082. Start the second with
`go run ./cmd/demo -listen 127.0.0.1:8082 -name demo-b` and the first with
`-name demo-a`, then run Gatekeeper against the HA configuration.

Use `upstreams` (array of 1–16 absolute HTTP(S) URLs) instead of `upstream`
when balancing multiple endpoints. `health` is optional: set an absolute
read-only health path, interval (1s–5m), timeout and healthy/unhealthy thresholds.
Endpoints are not eligible until they satisfy the first health checks; redirects
are not followed. `breaker` is optional: failure_threshold (1–100) and cooldown
(100ms–5m). A 5xx/transport failure counts, including an upstream body read failure after headers have been sent; after cooldown one half-open probe is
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


See [Security and deployment boundaries](SECURITY.md) and the [example configurations](../configs/).
