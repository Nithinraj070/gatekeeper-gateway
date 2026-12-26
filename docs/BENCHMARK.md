# Local benchmark

## Setup

A synthetic loopback test started the real Gatekeeper and demo binaries as
separate processes on Linux x86_64 with Go 1.27.5 and Python 3.12. Three trials
each sent 1,000 small GET requests with 16 concurrent client workers, both
directly and through the API-key protected gateway. Every request returned 200.
The order alternated between trials; a warm-up ran before measurement.

Each client request used a new HTTP connection; the gateway could reuse upstream
connections. Measurements include client scheduling, local networking, gateway,
and upstream handling. They are not isolated gateway overhead.

## Recorded results (2026-12-27)

| Trial | Direct requests/s | Gateway requests/s | Direct p95 (ms) | Gateway p95 (ms) |
| --- | ---: | ---: | ---: | ---: |
| 1 | 1584.1 | 1254.7 | 19.739 | 24.564 |
| 2 | 1552.5 | 1295.9 | 18.487 | 24.785 |
| 3 | 1247.2 | 1201.1 | 26.311 | 24.231 |
| Median of trial statistics | 1552.5 | 1254.7 | 19.739 | 24.564 |

Median of trial p50 values: direct 7.534 ms, proxied 9.181 ms. These are
medians of three trial statistics, not percentiles from a pooled distribution.
No errors occurred in the 6,000 measured requests (3,000 direct and 3,000 proxied).

This is a small synthetic baseline from one shared execution machine. It does
not establish production capacity, sustained behavior, WAN latency, TLS
performance, or resilience against network saturation. It is included so
contributors can rerun the same workload and measure future changes.

## Reproduce

```sh
go build -trimpath -o bin/gatekeeper ./cmd/gatekeeper
go build -trimpath -o bin/demo ./cmd/demo
python3 scripts/benchmark.py --gateway bin/gatekeeper --demo bin/demo --requests 1000 --workers 16 --trials 3
```

The benchmark starts only disposable loopback services. It does not send
traffic to public or production endpoints. Test different numbers on your own
hardware rather than comparing results across different environments as if
they were equivalent.
