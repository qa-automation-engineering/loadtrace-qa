# LLM evaluation

LoadTrace checks three things in one run: whether answers match your approved rules, how long they take, and how many tokens they use. The LLM under test generates the answers. LoadTrace evaluates them using deterministic checks. It does not call another model to judge them.

## Try it locally

Run from the root of a clean clone. Go with the repository toolchain and Node.js 24 are sufficient. This fixture uses loopback only.

```sh
mkdir -p bin
go build -o bin/loadtrace ./cmd/loadtrace
node scripts/llm-acceptance.mjs
```

Open `test-output/llm-eval/currency/report.html`. The two versions have the same number of correct answers, but the candidate returns USD instead of RUB for `invoice.currency` with HTTP 200. The same critical rule fails in the confirmation run. In block mode the CLI returns 2. See `first-text/report.html` and `tokens/report.html` for the separate performance regressions. Use a fresh directory via `LLM_EVIDENCE` when repeating the example.

## Connect a test deployment

1. Choose an authorized test endpoint that accepts OpenAI-compatible Chat Completions requests. Set `LOADTRACE_LLM_URL` to its full URL. Loopback HTTP works by default. Explicitly enable `--allow-remote` for an authorized HTTPS test deployment. LoadTrace blocks HTTP redirects and does not use a proxy. Provide a short-lived credential through `LOADTRACE_LLM_TOKEN` if needed.
2. Version your own JSONL cases and policy. Give each case and check a stable ID. A case contains `id`, `category`, `input`, `output_format`, and `checks`. The expected values and rules stay with LoadTrace. The application receives only the input text and the model settings.
3. Run the trusted revision and keep its artifact in a trusted, access-controlled location:

```sh
bin/loadtrace llm-eval --policy policy.json --cases cases.jsonl \
  --target-id staging --model model-id --revision trusted-app-revision \
  --mode baseline --out trusted
sha256sum trusted/baseline.json
```

4. Obtain the expected SHA-256 and revision from the trusted producer independently of the PR. Run the candidate with the same corpus and conditions. Change the endpoint or deployment revision to address the approved candidate. Set `allow_model_change` only if comparing model IDs is intentional.

```sh
bin/loadtrace llm-eval --policy policy.json --cases cases.jsonl \
  --target-id staging --model model-id --revision candidate-app-revision \
  --baseline trusted/baseline.json --baseline-sha256 "$TRUSTED_SHA256" \
  --baseline-revision trusted-app-revision --mode observe --out candidate
```

5. Add the invocation to a trusted CI workflow. Feed its job summary with `candidate/summary.md` and archive the output directory. Review several nonblocking runs before using `--mode block --strict-insufficient` as a required PR check. Enforce that status using the repository's merge rules. Keep the workflow, test URL, credentials, corpus and baseline under maintainer control. Reserve public fork PRs for the loopback fixture with no credentials. Never feed unreviewed PR code, URLs, corpus or policy to a job holding private tokens.
6. To roll back the merge requirement, switch the workflow to observe mode or remove its required status. The LLM CLI stores reports in the requested output directory. The regular API runner and its SQLite data use their original interfaces.

In observe mode, a valid run exits 0 and still reports its verdict. In block mode, confirmed regression exits 2. With `--strict-insufficient`, insufficient data exits 3. Invalid setup or an execution failure exits 1. Baseline mode returns 0 only after producing a valid measurement artifact with adequate coverage.

## Check rules and measurements

- **JSON** means one valid UTF-8 JSON document with no duplicate keys or surrounding text. JSON Pointer paths support keys and array positions. Missing values differ from null. Equality preserves types and exact numeric precision. A string containing a number is still a string.
- **Rules** are `equals`, `one_of`, `range` (inclusive by default or exclusive at both ends), and `schema`. The local schema subset supports `type`, `enum`, `properties`, `required`, `items`, and boolean `additionalProperties`. References and unsupported keywords fail preflight. Use the root path for text and opt in to edge whitespace trimming in the rule. All checks in a case must pass.
- **Responses** use one choice, visible text, and a final `finish_reason: stop`. Streaming requires SSE `data:` events separated by blank lines and a terminal `[DONE]`. Role, whitespace-only and usage events do not set time to first text (TTFT). An incomplete response or HTTP failure cannot count as a checked answer. TTFT is unavailable for plain JSON.
- **Latency and load** use monotonic elapsed time. The scheduler spaces starts at the configured requests per second, limits concurrency and counts dropped starts separately. Coverage is checked across all attempts and case IDs. Historical performance budgets compare matched cases and rounds, with a 10% achieved-rate tolerance. A blocking p95 budget needs at least 100 successful measurements per applicable run. To raise the floor, use `min_latency_samples`. Historical quality limits apply overall and per category.
- **Usage** comes from provider-reported input and output tokens. Missing usage stays unknown. Where configured, the price card estimates cost using per-million input and output rates. It assumes one rate per direction; tiered or cache-specific tariffs require separate metering. Cost is omitted for incomplete accounting.
- **Confirmation** reruns a suspected breach once under the same conditions. A new critical rule failure compares the corresponding case and round and must recur on the same case and rule. New failures are listed by category. Incomparable and insufficient evidence are explicit.
- **Bounds** include 500 cases, 5,000 attempts per run, at most 64 concurrent requests, one confirmation, a 300-second scheduling window and an upper bound of two million requested output tokens across candidate and confirmation. Response bodies are limited to 1 MiB. Keep quotas on the approved provider endpoint as well.
- **Artifacts** include sanitized JSON for candidate, baseline and confirmation, an aggregate JSON, Markdown and local HTML. Use non-sensitive IDs. Payloads, credentials and the actual endpoint are omitted. Use the report command with the original trusted baseline and the same policy and corpus. The checksums protect against silently substituting different inputs.

## Pilot on a local model

See [measured evidence](llm-pilot.md). The tiny local model pilot and the deterministic CI fixture are separate experiments. The former exercises a real model API. The latter is designed to prove specific pass, regression and insufficient-data outcomes.
