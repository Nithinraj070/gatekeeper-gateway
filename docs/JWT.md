# JWT access-token authentication

Gatekeeper v1.1 can protect an HTTP route with a signed access token from an
existing identity provider. It is a resource-server gateway, not a login
server: it does not issue tokens, create users or exchange OAuth authorization
codes. APIs should still authorize actions and records in their own code.

## Configure a provider

1. Configure an API/resource audience at your identity provider. Select access
   tokens signed with RS256 (RSA-SHA256).
2. Copy the exact issuer, resource audience and trusted HTTPS JSON Web Key Set
   (JWKS) URL from your provider's documentation or discovery metadata. Do not
   use a URL supplied by a token or caller. Do not use the OAuth client ID as
   the audience unless it is specifically the intended API resource.
3. Copy [configs/jwt-example.json](../configs/jwt-example.json), replace the
   placeholders, and point the upstream at your own API. Configure the scopes
   assigned by your provider, for example `orders:read`.
4. Validate and start Gatekeeper:

   ```bash
   gatekeeper -config configs/jwt-example.json -check
   gatekeeper -config configs/jwt-example.json
   ```

   Use `.\\gatekeeper.exe` on Windows or `./gatekeeper` on Linux. Validation
   checks config structure only; the first request that needs a key triggers
   retrieval. The example intentionally uses placeholder identity-provider
   URLs; it is not a working public issuer.

5. Obtain an access token through your provider's normal authorized flow.
   Send it in the standard Authorization header (keep it private):

   ```bash
   curl -H "Authorization: Bearer $ACCESS_TOKEN" http://127.0.0.1:8080/orders/hello
   ```

   In Windows PowerShell, use `curl.exe` and `$env:ACCESS_TOKEN`.
   The stock API-key demo continues to work without an identity provider.

## Route policy

| Field | Required | Meaning |
| --- | --- | --- |
| issuer | Yes | Exact HTTPS issuer claim, including any trailing slash |
| audience | Yes | Required audience value (a signed string or array may contain it) |
| jwks_url | Yes | Administrator-configured HTTPS key endpoint, no query, fragment or userinfo |
| token_type | No | `at+jwt` by default; `JWT` only for providers that use this generic type for access tokens |
| required_scopes | No | All listed case-sensitive, space-separated scope claim values must be granted (max 32) |
| jwks_cache_ttl | No | 5m default, 30s–1h |

The gateway requires one Bearer Authorization header; a valid RS256 signature
under a configured issuer's RSA key, `kid`, allowed header type, exact issuer,
required audience, expiration, nonempty subject, and valid optional `nbf` and
`iat` timestamps. Tokens are limited to 8 KiB. Ambiguous JSON members, token
supplied key URLs/embedded keys, critical extensions and unsigned or alternate
algorithms are refused. RSA signing keys must be 2048–4096 bits with exponent
65537, and any declared key usage must permit signature verification.

Use `at+jwt` wherever available. If the provider uses generic `JWT`, ensure the
issuer and audience designate access tokens for this API and cannot overlap
with its login/ID-token policy. Gatekeeper does not claim complete RFC 9068
profile compliance or support encrypted tokens, symmetric keys, ES256, or
provider-specific role arrays. The supported permission model is the standard
space-separated `scope` string.

A route is either JWT protected, API-key protected, or intentionally public.
JWT and API keys are mutually exclusive; a JWT failure never falls back to an
API key. The original Authorization header remains available to a trusted
upstream for independent validation. The gateway does not create identity
headers or log token claims or values.

## Rotation and outages

- Public keys are cached per configured JWKS URL and TTL (within a policy
  generation). The first verification fetches the key set. A new unknown
  `kid` or an expired cache triggers refresh, throttled to one simultaneous
  request and no more than once per five seconds after a refresh finishes.
  A recently refreshed unknown key returns 401; another refresh in progress
  or a failed refresh without a usable key returns 503.
- The endpoint is fetched directly, with normal TLS certificate validation,
  no redirects, a five-second overall timeout, a 256 KiB response cap, and
  at most 64 keys. Configure its certificate trust through the operating
  system. Never disable certificate checks.
- A successful refresh atomically replaces the entire set, removing keys no
  longer advertised. A known cached key may remain usable until its absolute
  cache expiry during an outage. Expired cached keys are not trusted.
  Use a new `kid` for a new signing key; publish an overlap period at least
  as long as the TTL before withdrawing the old key. Revocation is not
  instantaneous. JWTs themselves remain valid until their expiration.
- Config reload creates a new cache. The existing readiness endpoint checks
  upstream availability, not identity-provider health; monitor 503 responses
  and the identity provider separately. Keep the listener TLS-protected
  outside loopback.

| Request outcome | Status |
| --- | --- |
| No token, invalid signature/claims/type, unknown key | 401 + Bearer challenge |
| Valid but missing required scope | 403 |
| Key service unavailable and no usable key | 503 + retry hint |
| Valid and allowed | Proxied to the upstream |

## Verification

Run without any real provider or secret:

```bash
go test -v ./internal/gateway -run 'Test(JWT|JWKS)'
```

The integration fixtures create ephemeral RSA keys and local HTTPS key servers,
then request a real gateway and HTTP backend. Tests cover signatures, issuer,
audience, expiration, future timestamps, subject, scope policy, header and
claim ambiguity, duplicate Authorization headers, token size, algorithm
confusion, fetch single-flight, no redirects, key rotation/removal, stale-key
refusal, and recovery after an outage. The Linux binary smoke test also uses temporary OpenSSL keys and a certificate-trusted loopback JWKS server; run `python3 scripts/jwt_smoke.py --gateway bin/gatekeeper --demo bin/demo` after building both binaries. The normal API-key, TLS, race and
container tests continue to run. See the CI badge in the README.

Design references: [RFC 8725 JWT Best Current Practices](https://www.rfc-editor.org/rfc/rfc8725.html),
[RFC 7517 JSON Web Key](https://www.rfc-editor.org/rfc/rfc7517.html),
and the [golang-jwt v5 library](https://github.com/golang-jwt/jwt).
