# README screenshot evidence

Captured on December 27, 2026 with the released v1.0.0 source and binaries
from commit `191490b6cfc108c83fa4c877133cb7eea20fe4e9`. A real local Gatekeeper
process proxied synthetic HTTP requests to two disposable demo backends.
Chromium 151.0.7922.34 displayed the embedded dashboard at a 1360 × 900 viewport;
the full-page screenshots preserve the whole table. No dashboard HTML,
JavaScript, metric values or images were altered.

| Capture | Completed requests | 2xx | 4xx | 5xx | Catalog upstreams | Orders upstreams |
| --- | ---: | ---: | ---: | ---: | --- | --- |
| [Live](assets/dashboard-live.png) | 63 | 44 | 19 | 0 | 2/2 | 1/1 |
| [Circuit open](assets/dashboard-circuit-open.png) | 81 | 54 | 19 | 8 | 2/2 | 0/1 |

The capture script checked the HTTP status codes, confirmed both catalog
instances handled requests, observed the dashboard's live counters, verified
that a real 504 deadline failure opened the orders circuit, and checked that
the following seven orders requests returned 503. Catalog continued returning
200. Process liveness remained 200 while route readiness returned 503. No page
JavaScript errors were observed during the captures.

All routes, payloads, keys and requests are synthetic and loopback-only. The
two screenshots illustrate behavior; request rate, uptime and latency values
are from this particular run and are not performance guarantees.

## Reproduce

This is optional documentation tooling, separate from Gatekeeper's runtime.
Install Python Playwright and its browser if needed:

```sh
python -m pip install playwright
python -m playwright install chromium
```

Build the binaries, then run:

```sh
go build -o bin/gatekeeper ./cmd/gatekeeper
go build -o bin/demo ./cmd/demo
python scripts/capture_readme.py --gateway bin/gatekeeper --demo bin/demo
```

On Windows use the corresponding `.exe` paths. To use an already installed
Chromium binary, pass `--chromium /path/to/chromium`. The script starts temporary
services on available loopback ports, creates fresh metrics, verifies both
states, and shuts the services down. It writes the screenshots to
`docs/assets/` by default and prints the observed stats as JSON.
