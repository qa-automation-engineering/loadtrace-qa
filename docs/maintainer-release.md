# Release verification

The release is identified by its Git tag, Git commit and registry digest. Run the verification workflow on the candidate commit. The tag workflow first tests the locally built image, then pushes the image to GHCR, removes registry credentials from the runner and verifies that the exact digest pulls and runs anonymously. GitHub Release creation comes after that check. If a freshly created GHCR package is private, set the intended package public in GitHub before rerunning the failed release job.

On an independent host, repeat the released quick start using the attached Compose file and the value in image.txt as LOADTRACE_IMAGE. Compare the release checksums with the attached artifacts. Confirm that the exported report lists the generated run ID and matches the live snapshot. The workflow retains raw observations and sample results.

Suggested repository topics: load-testing, performance-testing, k6, observability, qa-automation, self-hosted, developer-tools.

## Good first issues

1. Add a content-negotiated OpenAPI import fixture. Acceptance requires a minimal document, expected normalized request, and explicit handling of the unsupported response case.
2. Show CSV download for latency windows. Acceptance requires documented columns, UTC timestamps, escaped fields and tests for an empty run.
3. Improve low-width readability of the telemetry table. Acceptance requires keyboard navigation and a browser test at 360 px.
4. Add an end-user guide for selecting a stable baseline. Acceptance requires examples of matching and nonmatching profiles without drawing causal conclusions from p99 alone.
5. Add a Windows PowerShell smoke script for the released image. Acceptance requires running it with Docker Desktop, checking readiness, a report download and zero leftover test containers.
6. Document how to instrument a service with the numeric /observe contract. Acceptance requires one small sample and a test of the timestamp and missing-metrics behavior.

## Launch copy

**Show HN title:** Show HN: LoadTrace QA – evidence-linked diagnosis for local k6 runs

**Body:** I built LoadTrace QA to connect a latency spike with observations from the target. The built-in demo drives a service with a constrained connection pool, then repeats the workload against a control. The dashboard links the diagnosis to pool occupancy, queue depth and wait time. It exports a reproducible report and supports passing a threshold check into CI. The default runs locally with no model key. I'd like feedback on which OpenAPI and HAR fixtures a tool like this should support first.

**Хабр и QA-сообщества:** Сделал открытый стенд LoadTrace QA для экспериментов с k6. В демо можно воспроизвести насыщение пула, сравнить его с контрольным прогоном и проверить вывод по журналу измерений. Интересно узнать, какие ограничения импорта OpenAPI и HAR чаще всего мешают использовать такие инструменты на ваших стендах.
