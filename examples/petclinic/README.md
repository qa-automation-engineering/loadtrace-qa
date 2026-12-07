# PetClinic API acceptance with PostgreSQL

This fixture uses [Spring PetClinic REST v4.0.2](https://github.com/spring-petclinic/spring-petclinic-rest/tree/d8026bb5bcc58145b95a66a7f8e7694f0fae142f), licensed Apache-2.0, and PostgreSQL 16.8. The API data is upstream demo data. The fixture table is deterministic synthetic data. Healthy and regressed containers run the same application and return the same owner record. The regressed profile performs 32 extra SQL scans per selected request. That controlled change exercises the failure path, and PostgreSQL counters verify the extra database work.

## Start the pilot locally

Use Linux with Docker Compose, Node, Go and k6. From the repository root:

```bash
mkdir -p bin
go build -o bin/loadtrace ./cmd/loadtrace
GOBIN="$PWD/bin" go install go.k6.io/k6/v2@v2.4.0
export COMPOSE_PROJECT_NAME="loadtrace-petclinic-$$"
trap 'docker compose -f examples/petclinic/compose.yaml --profile pilot down --volumes --remove-orphans' EXIT
eval "$(PETCLINIC_PILOT=true bash examples/petclinic/start.sh)"
LOADTRACE_K6="$PWD/bin/k6" node scripts/petclinic-pilot.mjs
```

Open `test-output/petclinic/regressed/report.html` and inspect `pilot-results.json`. The output contains five baseline runs, three unchanged runs, the injected database regression with its repeat and scan counts, replay, recovery, an independent budget breach, and insufficient-history/runner-failure checks. The intentional 0.1 ms budget case demonstrates the result when a system already exceeds an explicitly chosen limit. Budget values in the example are fixture values.

## Install the gate from a clean GitHub repository

1. Copy the complete directory to `examples/petclinic/`. Copy `performance.yml` to `.github/workflows/performance.yml`. Push to the default branch `main`.
2. Run the workflow manually to collect five trusted runs. Check that the `loadtrace-baseline` artifact exists. The sample uses the release tag. Set `LOADTRACE_ACTION_SHA` to its exact commit and `LOADTRACE_IMAGE` to its published digest when using the check for merges.
3. Open an ordinary PR. Read the check summary and open `report.html` from the evidence zip. Keep the configured paths and project policy under review ownership.
4. Switch `LOADTRACE_GATE_MODE` to `block` after verifying stable results on your own workload. Set `LOADTRACE_FAIL_INSUFFICIENT` to `true` if missing coverage must hold the PR. Configure the repository's required-workflow or branch protection rules.

To demonstrate a blocking PR, add `LOADTRACE_EXTRA_QUERIES: "32"` to the healthy service environment on a test branch, leaving the reviewed policy unchanged. Remove the added entry for the corrective PR.
