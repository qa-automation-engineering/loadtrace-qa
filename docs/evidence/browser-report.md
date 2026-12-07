# LoadTrace QA run report

## Run

- ID: 755ed0deda8c97330460f7386fc2c55c | State: completed | SLA: not_evaluated
- Queued (UTC): 2026-12-07 15:11:30
- Target: demo | Demo: pool | Revision:
- Profile: ramp | Peak: 35 iterations/s | Scheduled: 9s | Seed: 1
- Scenario: 09662f102701acac684304b486a8ed4213d45fe83d3970acb5aaf898c88d2b23
- Engine: k6 v2.4.0 (go1.26.0, linux/amd64)
- Wall time: 12.02s

## Measured HTTP results

- Sample: 255 completed HTTP requests | Throughput: 21.24 req/s | Dropped iterations: 17
- p50 1267.52 ms | p90 3000.73 ms | p95 3001.70 ms | p99 3017.16 ms
- Errors 39.61% | HTTP 4xx: 0 | HTTP 5xx: 64 | Network: 37
- Percentiles use nearest rank over measured HTTP durations. Throughput divides completions by elapsed runner time.

## Per-operation results

- step-1 | 255 requests | p99 3017.16 ms | errors 39.61%

## Connection pool saturation

- All 2 slots were occupied. Peak queue: 4. Longest measured wait: 161.5 ms.
- Evidence: obs-002
- Alternative: Long transactions can cause saturation even when pool capacity is appropriate.
- Verify: Repeat the same traffic profile against the fixed pool and compare wait time and p99.

## Target telemetry

- obs-001 15:11:31.526 | pool 1/2 | peak queue 0 | max wait 0.00 ms | SQL/request 0 | retained 0 B | event loop 10.23 ms
- CPU 0.16 s | process RSS 42999808 B | container memory 0 B | network RX 232013 B / TX 232013 B
- obs-002 15:11:32.536 | pool 2/2 | peak queue 4 | max wait 161.52 ms | SQL/request 0 | retained 0 B | event loop 14.86 ms
- CPU 0.20 s | process RSS 43524096 B | container memory 0 B | network RX 250554 B / TX 250554 B
- obs-003 15:11:33.538 | pool 2/2 | peak queue 18 | max wait 521.91 ms | SQL/request 0 | retained 0 B | event loop 29.75 ms
- CPU 0.25 s | process RSS 43786240 B | container memory 0 B | network RX 264780 B / TX 264780 B
- obs-004 15:11:34.529 | pool 2/2 | peak queue 34 | max wait 1022.04 ms | SQL/request 0 | retained 0 B | event loop 29.75 ms
- CPU 0.27 s | process RSS 44310528 B | container memory 0 B | network RX 279990 B / TX 279990 B
- obs-005 15:11:35.543 | pool 2/2 | peak queue 43 | max wait 1545.42 ms | SQL/request 0 | retained 0 B | event loop 29.75 ms
- CPU 0.32 s | process RSS 45359104 B | container memory 0 B | network RX 295596 B / TX 295596 B
- obs-006 15:11:36.526 | pool 2/2 | peak queue 48 | max wait 2022.53 ms | SQL/request 0 | retained 0 B | event loop 29.75 ms
- CPU 0.35 s | process RSS 46018560 B | container memory 0 B | network RX 314041 B / TX 314041 B
- obs-007 15:11:37.526 | pool 2/2 | peak queue 48 | max wait 2399.95 ms | SQL/request 0 | retained 0 B | event loop 29.75 ms
- CPU 0.38 s | process RSS 46411776 B | container memory 0 B | network RX 335156 B / TX 335156 B
- obs-008 15:11:38.528 | pool 2/2 | peak queue 48 | max wait 2754.47 ms | SQL/request 0 | retained 0 B | event loop 29.75 ms
- CPU 0.43 s | process RSS 46411776 B | container memory 0 B | network RX 357953 B / TX 357953 B
- obs-009 15:11:39.530 | pool 2/2 | peak queue 48 | max wait 2888.39 ms | SQL/request 0 | retained 0 B | event loop 29.75 ms
- CPU 0.45 s | process RSS 46804992 B | container memory 0 B | network RX 380605 B / TX 380605 B
- obs-010 15:11:40.530 | pool 2/2 | peak queue 48 | max wait 2888.39 ms | SQL/request 0 | retained 0 B | event loop 29.75 ms
- CPU 0.48 s | process RSS 46804992 B | container memory 0 B | network RX 392444 B / TX 392444 B
- obs-011 15:11:41.531 | pool 2/2 | peak queue 48 | max wait 2960.99 ms | SQL/request 0 | retained 0 B | event loop 80.02 ms
- CPU 0.52 s | process RSS 46804992 B | container memory 0 B | network RX 402915 B / TX 402915 B
- obs-012 15:11:42.530 | pool 2/2 | peak queue 48 | max wait 3048.08 ms | SQL/request 0 | retained 0 B | event loop 84.61 ms
- CPU 0.56 s | process RSS 46804992 B | container memory 0 B | network RX 416273 B / TX 416273 B
