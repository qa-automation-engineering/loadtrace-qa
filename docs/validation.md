# Validation

The release workflow verifies the API and browser against a local image, then pulls the published image by digest and repeats the API and LLM acceptance scenarios. The release assets contain the resulting reports and SHA-256 checksums. The PostgreSQL-backed PetClinic workflow provides the API regression evidence for the released commit.

## Independent API compatibility sample

This earlier sample was measured with the v0.4.0 core, which v1.0.0 carries forward. It used locally hosted releases of ten independent products. LoadTrace executed one HTTP route per product with a six-second ramp and target rate of five requests per second, then exported HTML.

| Product | Version | Requests | p95, ms |
|---|---|---:|---:|
| Caddy | v2.11.9 | 25 | 1.88 |
| PocketBase | v0.40.6 | 26 | 2.22 |
| NATS Server | v2.15.3 | 25 | 0.71 |
| Meilisearch | v1.60.0 | 26 | 0.75 |
| Prometheus | v3.16.0 | 26 | 0.69 |
| Alertmanager | v0.35.1 | 25 | 1.04 |
| VictoriaMetrics | v1.158.0 | 25 | 1.31 |
| Gitea | v28.4.0 | 25 | 2.75 |
| Mailpit | v1.34.1 | 25 | 1.43 |
| CoreDNS | v1.15.0 | 26 | 4.14 |

All ten scenarios completed. Across 254 requests there were zero HTTP failures, network errors, or dropped iterations. These figures describe a short local compatibility test. The p95 values do not rank the products or estimate production performance.

## Run the checks from source

Use Go and Node.js as pinned in the repository. Run `go test ./...` for Go tests and `npm ci && npm run typecheck` for frontend type checks. The [LLM acceptance example](llm-evaluation.md#try-it-locally) exercises correctness, latency, usage, repeated regressions, and incomplete evidence. The [PetClinic guide](../examples/petclinic/README.md) describes the database-backed API regression run.
