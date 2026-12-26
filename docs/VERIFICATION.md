# Verification record

## Local checks on the v0.1 candidate

Environment: Go 1.27.5, Linux amd64, Python 3.12, Node.js 24. Toolchain
downloaded from Go's official distribution and verified against its published
SHA-256 checksum.

| Check | Result |
| --- | --- |
| gofmt, go vet ./... | Passed |
| go test -count=1 -cover ./... | Passed; 92.3% statement coverage in internal/gateway (14 top-level tests plus test cases) |
| go test -race -count=1 ./... | Passed, including 100 concurrent requests competing for a 12-token burst |
| Linux gateway and demo builds | Passed |
| Binary smoke script | Passed against live loopback services: config check, 401 authentication, forwarding, echo, 413 body cap, 504 timeout, 429 rate cap, metrics, stats and dashboard asset delivery |
| Windows amd64 gateway and demo builds | Cross-compiled successfully; native Windows runtime not tested here |
| Dashboard JS syntax | Passed (node --check); HTTP delivery verified; visual browser render not independently verified because the cloud browser could not reach loopback |
| Docker and hosted GitHub Actions | Recipes included; container runtime not available locally; hosted run results are not assumed |

No third-party Go modules are required. A tested feature is not a claim of
exhaustive security, interoperability, or performance. The demonstration uses
synthetic data and test services, not external or production systems.

Reproduce local checks:

```sh
go vet ./...
go test -count=1 -cover ./...
go test -race -count=1 ./...
go build -o bin/gatekeeper ./cmd/gatekeeper
go build -o bin/demo ./cmd/demo
python3 scripts/smoke.py --gateway bin/gatekeeper --demo bin/demo
```
