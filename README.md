# LoadTrace QA

Run API load tests and check LLM responses for correctness, latency, and token use. Capture the evidence in a report or use it to enforce budgets in GitHub Actions.

[**Open interactive demo**](https://qa-automation-engineering.github.io/loadtrace-qa/) · [**Download the release**](https://github.com/qa-automation-engineering/loadtrace-qa/releases/latest) · [Run the API demo](#quick-start) · [Run the LLM demo](docs/llm-evaluation.md#try-it-locally) · [See the test results](docs/validation.md)

| Use LoadTrace to | What you get |
| --- | --- |
| Investigate a slow API | k6 workloads, a live dashboard, and offline reports with evidence from the target when telemetry is available |
| Check a pull request | Per-operation latency and error budgets, comparison with a trusted baseline, and a confirmation run before blocking |
| Evaluate an LLM application | Deterministic response checks, time to first text, full latency, and input/output tokens together |

**API demo.** With the same workload, fixing connection-pool contention reduced p99 from **3,001 ms to 122 ms** on the built-in SQLite demo. [Recorded report](docs/evidence/browser-report.html) · [CI run](https://github.com/qa-automation-engineering/loadtrace-qa/actions/runs/47861408963).

![Completed run with linked latency, throughput and error charts and the slowest requests in the selected second](https://github.com/qa-automation-engineering/loadtrace-qa/releases/latest/download/dashboard.png)

Select a point on any chart to highlight that second across all three charts and inspect up to ten slowest measured requests. [Recorded run from 1.0](docs/evidence/pool-demo.gif).

**LLM demo.** The application returns HTTP 200 and keeps its overall score at 96/120, yet changes an invoice currency from RUB to USD. LoadTrace identifies the failed rule and confirms it in a second run. Try the loopback example without an API key. [Walkthrough](docs/llm-evaluation.md) · [Local model pilot](docs/llm-pilot.md).

**First visit?** Open the demo to inspect a recorded test immediately. To generate your own measurements, use the local quick start below.

**Implementation:** Go service and CLI, TypeScript/React browser dashboard, k6 workloads, SQLite history and a GitHub Actions integration.

**Language choices:** Go implements the local API, CLI and workload orchestration; this fits a self-contained tool that coordinates external load-test processes. TypeScript/React handles interactive browser reports, k6 JavaScript scenarios define workloads, and SQLite stores test history. LoadTrace is a supporting performance tool, not a Java API automation framework.

## Quick start

Download `compose.yaml` and `image.txt` from the [release assets](https://github.com/qa-automation-engineering/loadtrace-qa/releases/latest) into the same directory. With Docker Compose on Linux or macOS, run:

```sh
export LOADTRACE_IMAGE="$(tr -d '\r\n' < image.txt)"
docker compose pull && docker compose up --no-build --wait
```

Open [localhost:8080](http://127.0.0.1:8080). Select **Connection pool · saturated** and start the run. Compare with the control using the same profile. Export HTML, Markdown or PDF when the run finishes.

```sh
docker compose exec app loadtrace run --demo pool-fixed --max-p99 800 --max-errors 0
docker compose down
```

The demo has four fault/control pairs for pool contention, retained memory, SQL query fan-out and event loop lag. Its queue and retention are bounded. The pool is a model of transaction slots and uses real SQLite reads. It is not a benchmark of any particular database server.

## Use your own API

Set `LOADTRACE_TARGETS` on the app container to a JSON object mapping names to operator-approved origins. Connect the app to a test network where the names resolve. Select the configured name in the UI and import the request document. Input server URLs do not determine the runner's destination. Only test services you control or have permission to exercise.

```json
{
  "staging": {
    "origin": "http://orders-staging:8080",
    "bearer_env": "ORDERS_TEST_TOKEN",
    "variables": {"tenant": "qa"}
  }
}
```

| Input | Supported behavior |
|---|---|
| Swagger 2.0 and OpenAPI 3.0/3.1 | JSON or YAML, local references, path and scalar query parameters, supported headers, Swagger JSON body or OpenAPI `application/json` body |
| HAR 1.2 | Ordered requests, method/path/query, selected headers and raw body. Supply a redacted capture for a single intended service |
| Postman 2.1 | Ordered requests in nested folders, literal URLs or a leading base URL variable, supported headers and raw body. Authentication blocks and scripts require explicit scenario configuration |
| Scenario JSON | Explicit request order, `{{variable}}` interpolation and scalar extraction from JSON responses |

Review the preview before submitting a workload. The importer keeps a limited set of safe request headers and rejects obvious credential-like query keys. Request paths and body examples are kept in the scenario. Strip private data from input files before importing. Body generation supports a documented subset of schema constraints. Provide explicit examples where schemas are ambiguous. Retry with a reduced document when a request uses unsupported parameter serialization or body encoding.

To pass a captured ID to a later request, add `"capture":{"order_id":"data.id"}` to the creating step and use `/orders/{{order_id}}` as the next path. Values in path references and query fields are percent-encoded. The bearer token is supplied through the configured environment key and never returned in API snapshots.

## CI

The repository includes a composite action. Run it on a runner with Go and jq after starting an instance reachable at `inputs.url`. Pass an approved target name and either the demo case or an imported scenario ID. The CLI returns 0 when a completed run meets thresholds, 2 when it breaches a threshold and 1 on execution or configuration error. The composite action exposes the report path once a run finishes, including threshold failures, so a subsequent upload step can use `if: always()`.

## Architecture and measurement

```mermaid
flowchart LR
    U["UI · CLI · CI"] --> S["Go service"]
    S --> K["k6 worker"]
    K --> T["Approved staging target"]
    K --> S
    S --> D["SQLite · reports"]
    T -. "instrumented demo evidence" .-> S
```

The [versioned HTTP API](docs/openapi.yaml) validates import documents, writes versioned scenarios, and manages one active run with a bounded queue. Workers report completion times rather than scheduled starts. The chart bins completed HTTP requests by UTC second. Global p50/p90/p95/p99 use nearest rank over measured request durations. Error share is (network errors + HTTP 4xx + HTTP 5xx) divided by completions. Dropped iterations are a separate signal that an arrival rate was missed. Overall throughput uses process elapsed seconds and includes worker startup and drain time.

| Workflow | LoadTrace QA | Standalone k6 | JMeter |
|---|---|---|---|
| Workload definition | Imports and editable request steps | JavaScript tests | Test plans |
| Inspection | Integrated live dashboard, comparison and static exports | CLI and supported outputs, including web dashboard | Listeners and HTML report |
| Service diagnosis | Evidence rules for instrumented cases, optional model review | Correlate output with target evidence | Correlate output with target evidence |

## Operations and privacy

The Compose file binds the application to loopback and keeps demo endpoints internal. In team deployments, keep it behind an authenticated reverse proxy with TLS and restrict who can import documents and submit runs. Route WebSocket upgrades to the same origin. The application does not mount a Docker control socket. For service telemetry, set `telemetry_origin` on a target. The separate endpoint must provide the numeric fields of the [observation contract](internal/lab/model.go) at `GET /observe`, with a recent UTC timestamp. Workloads without this endpoint retain request metrics and show explicit telemetry-unavailable status.

History is in the named volume mounted at `/data`. Take a consistent backup using SQLite's backup operation or stop the app before copying the database and associated WAL files. Restore with the app stopped. Export required evidence before any storage cleanup. Only the latest 50 runs are listed. Saved run IDs remain addressable until the operator removes the database or applies a retention policy.

The optional `loadtrace-collector` binary reads stats and a bounded tail of structured logs for one full container ID fixed at launch. Set `LOADTRACE_CONTAINER_ID` and give only the collector access to the Docker socket. Keep the collector on a restricted network and set its origin on the intended target. Docker socket access is privileged. Logs are reduced to counts of `pool_queue_full`, `slow_query` and `connection_timeout` event types. Logs do not travel to the app or the model. The collector expects Docker's multiplexed log format for non-TTY containers.

AI review is optional. Configure a model via `LOADTRACE_OPENAI_MODEL`, `LOADTRACE_CLAUDE_MODEL` or `LOADTRACE_OLLAMA_MODEL`. Configure the matching API key or `LOADTRACE_OLLAMA_ORIGIN`. The app shows numerical fields before sending them. Review is a hypothesis with checked evidence IDs. It never changes target configuration.

## Develop

Requirements: Go 1.26, Node 24 and k6 2.4.

```sh
npm ci && npm run typecheck && npm run build
go test ./... && go vet ./...
```

Run `node demo.mjs` and `go run ./cmd/loadtrace serve` in separate terminals. Run `node scripts/acceptance.mjs` against the local app for three pairs per mode. Run `node scripts/browser.mjs` for browser verification. Linux x64 uses pinned Chromium from the test dependencies. On other platforms, install Playwright Chromium with `npx playwright-core install chromium` or set `CHROMIUM` to an existing executable. Results are saved under `test-output/`.

The project is MIT licensed. Bundled k6 is independently licensed, with its license included in the image. See [Contributing](CONTRIBUTING.md) and [Security](SECURITY.md).
