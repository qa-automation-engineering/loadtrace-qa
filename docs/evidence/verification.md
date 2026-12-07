# Verification record

The attached measurements were generated with the built-in Node and SQLite service and real k6 2.4.0 requests on Linux x86-64. The workspace reported nine logical CPUs and about 10 GiB of memory. Shared-host timing can vary. The observed p99 is a property of the specific run and its offered workload.

| Requirement | Local evidence | Status |
|---|---|---|
| Four formats, invalid inputs and exact percentile fixture | Go tests in internal/lab/lab_test.go | Passed |
| Real execution of dependent requests and bearer token isolation | scripts/linked.mjs | Passed on an isolated local endpoint |
| Demo fault versus control | paired-runs.json | Three pairs per case |
| Pool saturation hypothesis | pool-demo.gif and browser-report.html | Occupancy, peak queue and wait time were recorded and cited |
| Stream and recovery | scripts/browser.mjs | Browser connection interrupted and re-established, p99 matched API, saved run reopened after reload |
| Run admission and cancellation | scripts/acceptance.mjs | Idempotent submission and cancellation in queued and running states |
| Download and inspect reports | browser-report.html, browser-report.md, browser-report.pdf | Browser downloads and PDF rendering checked |
| CI and release workflow definitions | .github/workflows | Local source includes workflow definitions. Execution on GitHub still required |
| Clean Docker startup and published image | Dockerfile and compose.yaml | Environment denied Unix socket creation for Docker daemon. Container verification pending |
| External model adapters | internal/lab/review.go | Configurable. Live OpenAI, Claude and Ollama processing unverified |
| Collector | cmd/collector | Numeric log reduction tested. Real Docker socket integration pending |

Pool control p99 ranged from 137 to 186 ms. The degraded pool ran at roughly 3.0 s p99, with substantial timeouts under this offered load. The N+1 case executed 33 reads per request versus one. The memory case retained 17,825,792 bytes, while the control reported zero retained bytes. These last two cases establish the instrumented mechanism. The sampled HTTP p99 did not improve consistently with their control, so they do not establish end-user latency gains at this scale.

The GIF and browser-report files refer to the same run ID. The paired dataset contains a separate set of local runs and includes both sides of each pairing.
