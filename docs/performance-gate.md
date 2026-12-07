# Catch a performance regression in a pull request

The historical gate tests an approved staging target and attributes a result to a configured route template. It runs in **observe mode** unless the caller elects to block. Existing absolute p99 and error thresholds remain available on the original action inputs.

## Set up a team repository

1. Copy the [workflow](../examples/performance-gate/performance.yml) into `.github/workflows/performance.yml` and the [policy](../examples/performance-gate/gate.json) into `.loadtrace/gate.json`. Pin the LoadTrace action to the reviewed release commit in a production integration.
2. Copy the [example workload](../examples/performance-gate/orders.openapi.json) to `.loadtrace/orders.openapi.json`, or supply your own supported workload at that path. List its normalized operations as `step-N` in the same order as the LoadTrace import preview. Each operation label must match the imported method and route. Keep endpoint templates free of sensitive names. Establish an environment identifier that reflects class of runner, data set and target configuration. Change it when those change.
3. Implement `ci/start-performance-stack.sh` to start the candidate and a LoadTrace server on the runner. Configure the target alias via the trusted server settings (see [target configuration](../README.md#use-your-own-api)). Wait for both health endpoints before the script returns. Use an ephemeral environment and test data with no production credentials. Review modifications to the workflow and gate configuration as you would any required CI check.
4. On main, manually run the workflow once to record five independent samples. Each successful push on main then adds a sample. The consumer reads the exact configured workflow on the trusted branch. It checks the source commit is an ancestor of the PR base and the artifact's revision matches the producer run. Baseline records from PRs are excluded.
5. Observe results until the same unchanged workload consistently passes. Switch to `gate-mode: block` and set your branch rules to require the CI check. The shipped defaults let inconclusive runs pass and fail on execution errors. Set `fail-insufficient: 'true'` if missing coverage must hold the PR.

This workflow uses `pull_request`, read-only permissions and an isolated runner. For forks, keep the target on loopback or a disposable test network. Do not use privileged self-hosted runners, secrets, production endpoints, or `pull_request_target` to execute candidate code. Upload baseline and candidate artifacts separately. The action does not write PR comments.

## How the decision works

The comparable key includes environment ID, target ID, normalized scenario hash, runner-reported k6 version, workload profile, target rate, duration, seed and normalized operation mapping. The metrics schema is versioned. Discard baselines outside the per-operation achieved-rate tolerance, below the sample floor, or with dropped iterations. Up to the configured maximum of the newest compatible independent runs participate. Duplicate run IDs do not count.

Compare each operation's p95 and error percentage with the median and maximum of comparable measurements. For p95 the change must exceed both the relative and the absolute thresholds and be above the observed baseline maximum. For errors use an absolute threshold in percentage points and the observed maximum. This deliberately conservative rule expresses a CI policy, not statistical significance.

Repeat a candidate at most once if an operation first exceeds policy. Stop only when the same operation and metric exceed on confirmation and both runs are comparable to the same baseline set.

| Verdict | Meaning | Exit code in blocking mode |
|---|---|---:|
| passed | Comparable results, no policy breach | 0 |
| regression | Same endpoint and metric breach twice | 2 |
| insufficient_data | Missing comparable results, insufficient samples, dropped iterations, disagreeing repeat | 0 by default, 3 with fail-insufficient |
| execution_error | Failed test or invalid setup | 1 by default |

## Replay a regression

Download and extract `loadtrace-pr-evidence`. Run the same test service revision and environment with the same target alias and k6 version. Use the LoadTrace version pinned in CI. The evidence records the build revision when it is available. With the local runner started:

```sh
loadtrace gate --replay ./evidence --workload ./.loadtrace/orders.openapi.json --output ./replay
```

By default the evidence package contains the sanitized metric records, gate policy, candidate and confirmation summaries, build revision and scenario fingerprint. It does not contain telemetry bodies, auth material, or the real workload. Replay verifies the supplied workload hash. For an explicitly reviewed **public** fixture, set `include_public_workload: true` to bundle rebuilt literal GET/HEAD paths. Query strings, headers, request bodies and captures are rejected for bundling. With the sanitized fixture attached, omit `--workload`.

## Pilot

Run `LOADTRACE_K6=/path/to/k6 WIREMOCK_JAR=/path/to/wiremock-standalone-3.13.1.jar node scripts/gate-pilot.mjs` after building `bin/loadtrace`. The test uses a local WireMock GET endpoint and measures five baseline runs, unchanged code, a deliberate 120 ms delay, removal of the delay and a replay from the same package. It reports controlled results and replay time. Validate results and runner variability with real team traffic models before requiring the check.

## Combine a budget and historical detection

Set `"schema": 2` and set `history` and `budget` to `off`, `advisory` or `required`. A confirmed breach in any enabled control fails a blocking run. The required/advisory distinction applies to missing confidence: with `fail-insufficient: 'true'`, an inconclusive required control fails a blocking run, while an inconclusive advisory control is reported. Observe mode preserves the verdict and never blocks on a confirmed or inconclusive verdict in schema 2. Execution errors still follow the execution-error policy. Schema 1 and unversioned configurations keep the original behaviour.

In `budgets`, index each object by its declared operation label. Values are `p95_ms`, `p99_ms`, and `error_percent` (0–100). Unset metrics are not budgeted. Budgets are inclusive, and comparisons use unrounded values. Each p99 measurement requires at least 1,000 requests. The existing per-run minimum applies to p95 and errors. The error-rate denominator includes all measured requests with HTTP 4xx, 5xx and network failures counted as errors. Dropped iterations affect coverage. Small samples and coarse error-rate increments limit how much a result tells you about rare failures.

The budget can produce a verdict without a historical baseline. The history control still discloses an inconclusive verdict when enabled. The evidence includes `report.html`, `summary.md`, `gate.json` and the replay package. The HTML report opens locally. No data leaves the test environment during viewing.

## Protect mandatory checks

Use a workflow required by your branch rules and retain review ownership over the workflow and policy paths. Pin the tool action to an immutable SHA and test runner image to its registry digest. Load the policy and workload from the exact PR base SHA as in the [PetClinic workflow](../examples/petclinic/performance.yml). The candidate checkout is a separate directory. A protected workflow or ruleset enforces who can change the quality check. Merely making an editable check name required gives weaker assurance. Candidate code runs only on a temporary runner using disposable data and read-only workflow permissions. A controlled runner is still required for trusted signals.

For a new policy, review the candidate policy and run it in observation against representative data before merging the change. Establish a new baseline from the trusted branch when the workload or environment changes. During rollback, pin v0.2.0 and restore the old configuration or use its original absolute thresholds. Start a fresh v0.2.0 baseline if newer snapshots include fields the older binary does not recognize.
