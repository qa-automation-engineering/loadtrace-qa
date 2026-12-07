# Changelog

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
