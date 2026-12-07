#!/usr/bin/env bash
set -euo pipefail

action_error() {
    local code=$?
    trap - ERR
    printf 'verdict=execution_error\n' >> "$GITHUB_OUTPUT"
    printf '## LoadTrace QA · execution_error\n\nSee the action log.\n' >> "$GITHUB_STEP_SUMMARY"
    if [[ "$GATE_MODE" =~ ^(observe|block)$ && "$GATE_FAIL_EXECUTION" == false ]]; then
        exit 0
    fi
    exit "$code"
}
set -E
trap action_error ERR

[[ "$GATE_MODE" =~ ^(baseline|observe|block)$ ]]
[[ "$GATE_BASELINE_BRANCH" =~ ^[A-Za-z0-9._/-]+$ ]]
[[ "$GATE_BASELINE_SAMPLES" =~ ^([1-9]|10)$ ]]
[[ "$GATE_FAIL_INSUFFICIENT" =~ ^(true|false)$ && "$GATE_FAIL_EXECUTION" =~ ^(true|false)$ ]]
[[ -r "$GATE_CONFIG" && -r "$GATE_WORKLOAD" ]]
if [[ "$GATE_MODE" == baseline ]]; then
    if [[ ( "$GITHUB_EVENT_NAME" != push && "$GITHUB_EVENT_NAME" != workflow_dispatch ) || "$GITHUB_REF" != "refs/heads/$GATE_BASELINE_BRANCH" ]]; then
        echo "Baseline publication requires a push or manual workflow on the configured trusted branch." >&2
        exit 1
    fi
fi

scratch=$(mktemp -d "$RUNNER_TEMP/loadtrace-gate.XXXXXX")
mkdir -p "$scratch/history" "$scratch/evidence"
printf 'evidence=%s\n' "$scratch/evidence" >> "$GITHUB_OUTPUT"
(cd "$GITHUB_ACTION_PATH" && go build -o "$scratch/loadtrace" ./cmd/loadtrace)

if [[ "$GATE_MODE" == baseline ]]; then
    for ((i=1; i<=GATE_BASELINE_SAMPLES; i++)); do
        "$scratch/loadtrace" gate --config "$GATE_CONFIG" --workload "$GATE_WORKLOAD" \
            --mode baseline --output "$scratch/sample" --revision "$GITHUB_SHA"
        mv "$scratch/sample/baseline.json" "$scratch/evidence/baseline-$i.json"
    done
    printf 'verdict=baseline_recorded\n' >> "$GITHUB_OUTPUT"
    exit 0
elif ! jq -e '.schema == 2 and .history == "off"' "$GATE_CONFIG" >/dev/null; then
    [[ "$GATE_BASELINE_WORKFLOW" =~ ^[A-Za-z0-9._-]+\.ya?ml$ ]]
    # Resolve the workflow by exact file name to avoid a fuzzy run-list match.
    workflow=$(gh api "repos/$GITHUB_REPOSITORY/actions/workflows/$GATE_BASELINE_WORKFLOW" --jq .id)
    [[ "$workflow" =~ ^[0-9]+$ ]]
    source_revision=$(jq -r '.pull_request.base.sha // empty' "$GITHUB_EVENT_PATH")
    if [[ -z "$source_revision" ]]; then source_revision="$GITHUB_SHA"; fi
    [[ "$source_revision" =~ ^[0-9a-f]{40}$ ]]
    run_list=$(gh api -X GET "repos/$GITHUB_REPOSITORY/actions/workflows/$workflow/runs" \
      -f branch="$GATE_BASELINE_BRANCH" -f status=success -f per_page=60 \
      --jq '.workflow_runs[] | select(.event=="push" or .event=="workflow_dispatch") | [.id,.head_sha] | @tsv')
    collected=0
    while IFS=$'\t' read -r run sha; do
        [[ "$run" =~ ^[0-9]+$ && "$sha" =~ ^[0-9a-f]{40}$ ]] || continue
        # A stale image or a forged metadata file from a different revision
        # must not silently become part of the baseline.
        artifact=$(gh api "repos/$GITHUB_REPOSITORY/actions/runs/$run/artifacts?per_page=100" \
          --jq '[.artifacts[] | select(.name=="loadtrace-baseline" and .expired==false)] | length')
        [[ "$artifact" == 1 ]] || continue
        relation=$(gh api "repos/$GITHUB_REPOSITORY/compare/$sha...$source_revision" --jq .status)
        [[ "$relation" == ahead || "$relation" == identical ]] || continue
        downloaded="$scratch/run-$run"
        gh run download "$run" --repo "$GITHUB_REPOSITORY" --name loadtrace-baseline --dir "$downloaded"
        for sample in "$downloaded"/baseline*.json; do
            if [[ -f "$sample" && ! -L "$sample" ]] &&
               jq -e --arg sha "$sha" '.revision==$sha' "$sample" >/dev/null; then
                cp "$sample" "$scratch/history/$run-$collected.json"
                collected=$((collected + 1))
                if [[ $collected == 90 ]]; then break 2; fi
            fi
        done
    done <<< "$run_list"
fi

export LOADTRACE_ACTION_REVISION="${GITHUB_ACTION_REF:-}"
exit_code=0
"$scratch/loadtrace" gate --config "$GATE_CONFIG" --workload "$GATE_WORKLOAD" \
  --mode "$GATE_MODE" --history "$scratch/history" --output "$scratch/evidence" --revision "$GITHUB_SHA" \
  --fail-insufficient="$GATE_FAIL_INSUFFICIENT" --fail-execution="$GATE_FAIL_EXECUTION" || exit_code=$?
if [[ -f "$scratch/evidence/gate.json" ]]; then
    verdict=$(jq -er .status "$scratch/evidence/gate.json")
    printf 'verdict=%s\nreport=%s\n' "$verdict" "$scratch/evidence/summary.md" >> "$GITHUB_OUTPUT"
    tee -a "$GITHUB_STEP_SUMMARY" < "$scratch/evidence/summary.md"
elif [[ "$exit_code" != 0 ]]; then
    (exit "$exit_code")
fi
exit "$exit_code"
