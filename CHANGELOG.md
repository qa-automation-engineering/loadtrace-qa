# Changelog

## 1.0.1

- Use a shared timeline for latency, request throughput, and errors.
- Select a second to inspect the sample count, percentile rank, and up to ten slowest measured requests.
- Verify the dashboard with a real k6 run and publish a screenshot from the browser test.

## 1.0.0

- Provide a single entry point for API load testing, pull-request performance checks, and LLM evaluation.
- Publish a digest-pinned image with API, PostgreSQL and LLM evidence, release checksums, and a verification guide.
- Verify API and LLM acceptance scenarios on the image pulled from the registry.

## 0.4.0

- Add an opt-in LLM evaluation CLI for OpenAI-compatible test endpoints, with deterministic response checks, SSE timing and token usage.
- Add trusted baseline checks, per-category quality decisions and a confirming run for suspected regressions.
- Provide sanitized Markdown, JSON and offline HTML results, a reproducible loopback acceptance suite and a CPU-only model pilot.

## 0.3.0

- Combine per-operation p95, p99 and error budgets with trusted historical measurements in one pull-request check.
- Report budget and history coverage independently. Confirm the same operation, metric and rule before blocking.
- Save an offline HTML report and replayable evidence.
- Add a PostgreSQL-backed Spring PetClinic acceptance fixture and a protected-base policy workflow example.
- Unversioned and schema-1 configurations retain the v0.2.0 behaviour.

## 0.2.0

- Compare API performance in pull requests with trusted historical runs from the base branch.
- Confirm per-operation p95 or error-rate regressions with a second run before blocking.
- Download sanitized evidence and replay the decision locally.
- Includes a GitHub Actions setup guide and reproducible WireMock pilot.

## 0.1.0

- k6-powered bounded runs, SQLite history, WebSocket dashboard and CLI.
- OpenAPI, Swagger, HAR and Postman import with editable, content-addressed scenarios.
- Four instrumented degradation and control pairs.
- Evidence-linked findings, optional provider review and HTML, Markdown and PDF export.
- Threshold checks, baseline comparison and composite GitHub Action.
