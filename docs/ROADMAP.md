# Roadmap and compatibility

Gatekeeper is a small, self-contained HTTP gateway. Its goal is reliable,
transparent traffic controls for services that do not need a full distributed
control plane. Releases are numbered with semantic versioning; a release tag
is immutable. Changes on main are development changes until tagged.

## Compatibility contract

- Documented JSON configuration keys, CLI flags and HTTP/metrics contracts are
  the supported interfaces. Changes to undocumented implementation details
  and internal Go packages are not compatibility guarantees.
- Prefer additive changes and safe defaults within a major release. When an
  input is ambiguous or unsafe, a security fix may reject it; describe the
  change and migration in the changelog.
- Never silently weaken authentication or TLS verification on upgrade.
- Current release artifacts target Linux and Windows x64. New
  platforms must pass native tests before being advertised as supported.
- Upgrade first in a test environment using the same routes, auth policies,
  request shapes and TLS setup as the real deployment. Retain the previous
  executable and config. Rolling back does not restore process-local counters
  or token buckets.

## Milestones

| Workstream | Acceptance criteria |
| --- | --- |
| Reliability and security | Regression tests for malformed configs, interrupted responses, concurrency and reload; private reporting path; repeatable race and fuzz checks. |
| Identity | Opt-in JWT validation against explicitly trusted issuers and keys, with audience, expiration and algorithm checks; no permissive fallback on failure. |
| Observability | Standard tracing and actionable dashboards; no request secrets in telemetry; bounded labels and trace sampling. |
| Multi-instance limits | Explicit consistency and failure behavior for shared quotas; tests with multiple gateways and unavailable storage. |

These are proposed milestones, not an assertion of completed features or a
delivery schedule. Keep v1's simple standalone mode usable. Evaluate dependencies
and security boundaries before changing the core design. Production deployment
still requires independent review and environment-specific validation.

See [security boundaries](SECURITY.md) and [contributing](../CONTRIBUTING.md).
