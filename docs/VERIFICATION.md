# Verification record

## v1 source verification (2026-12-27)

Environment: Go 1.27.5, Linux amd64, Python 3.12, Node.js 24. Toolchain
downloaded from Go's official distribution and verified against its published
SHA-256 checksum.

| Check | Result |
| --- | --- |
| gofmt, go vet ./... | Passed |
| go test -count=1 -cover ./... | Passed; 91.7% statement coverage in internal/gateway (27 top-level tests, plus subtests) |
| go test -race -count=1 ./... | Passed, including concurrent route admission and reload/watch lifecycle |
| Linux gateway and demo CLI | Built and executed against real loopback HTTP services |
| Trusted inbound HTTPS | Passed using an ephemeral self-signed test certificate explicitly trusted by the client, without disabling certificate validation |
| Binary smoke | Passed: config validation, 401 auth, forwarding, echo, 413 body limit, 504 timeout, 429 quota, metrics, admin assets, invalid-reload retention and valid-reload switch |
| Reliability, identity and observability | Tests cover round-robin, health exclusion/recovery, no health redirect following, circuit generations and half-open lease, key rotation, route isolation, trusted-proxy chain, readiness and histogram accounting |
| Windows amd64 release builds | Cross-compiled successfully locally; native Windows source and CLI smoke additionally executed on hosted CI |
| Dashboard JS syntax and HTTP delivery | Passed; later Chromium capture verified visual rendering, live polling, and circuit-open state against actual local v1.0.0 binaries (see SCREENSHOTS.md) |
| Benchmarks | 6,000 synthetic measured requests succeeded; see BENCHMARK.md for workload and limitations |
| Release archive creation and checksums | Build/package script tested, ZIP CRCs and SHA256SUMS verified |

## Hosted CI evidence

The initial Windows check failed on source checkout line endings; the LF
attributes fix was applied and the next run passed. Subsequent tested
milestones include:

- [Run 2](https://github.com/Nithinraj070/gatekeeper-gateway/actions/runs/52006774264): Linux, native Windows, and container checks after LF correction.
- [Run 3](https://github.com/Nithinraj070/gatekeeper-gateway/actions/runs/52006946343): upstream pools, TLS smoke, native Windows and two-container load balancing.
- [Run 4](https://github.com/Nithinraj070/gatekeeper-gateway/actions/runs/52007277817): client trust policy and upstream telemetry.
- [Run 5](https://github.com/Nithinraj070/gatekeeper-gateway/actions/runs/52007583428): Linux and native Windows binary smoke including policy reload, and container load balancing; all three job conclusions successful.

These are verified milestone runs, not a guarantee for future changes.
The CI badge and Actions history show the status of the latest commit.

No third-party Go modules are required. Tested behavior is not a claim of
exhaustive security, protocol interoperability, or production performance.
The test environment uses synthetic data, not external or production systems.

Reproduce local checks:

```sh
go vet ./...
go test -count=1 -cover ./...
go test -race -count=1 ./...
go build -o bin/gatekeeper ./cmd/gatekeeper
go build -o bin/demo ./cmd/demo
python3 scripts/smoke.py --gateway bin/gatekeeper --demo bin/demo
python3 scripts/smoke.py --gateway bin/gatekeeper --demo bin/demo --tls
python3 scripts/package.py --version 1.0.0
(cd dist && sha256sum -c SHA256SUMS.txt)
```

TLS smoke requires OpenSSL for a disposable certificate. Docker runtime was
verified by hosted CI, not installed on the local build machine.
