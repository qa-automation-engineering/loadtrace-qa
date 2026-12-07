# Contributing

Open an issue describing the workload, expected behavior, actual behavior and a minimal redacted reproduction. For import changes, include a fixture and the expected canonical steps. For telemetry changes, include the degraded and control observations.

Before opening a pull request, run Go format, tests and vet, and run the TypeScript checks. Each change that claims a performance benefit should include load profile, target revision, sample size, unmodified baseline and candidate results. Use the same generator and target resources for each pair.

Keep Docker privileges minimal and add no credentials to fixtures. Include a short compatibility note for changes to API fields, scenario normalization or persisted data.
