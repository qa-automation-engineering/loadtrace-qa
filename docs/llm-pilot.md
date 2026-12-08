# Local model pilot

The experiment used llama.cpp b7520 with a CPU-only SmolLM2-135M-Instruct Q4_K_M model, using revision `09816acd5d99df7be770d85ea30822623dab342c` from `bartowski/SmolLM2-135M-Instruct-GGUF`. Settings were two CPU threads, 1024 context tokens, two simultaneous engine slots, seed 42, temperature 0, streaming, and two requested starts per second. The three synthetic cases, repeated three times in each run, are in `examples/llm-eval/pilot-cases.jsonl`. Settings are in `examples/llm-eval/pilot-policy.json`.

| Run | Correct / checked | Usage samples | p50 / p95 full (ms) | p50 / p95 first text (ms) | Mean tokens |
| --- | ---: | ---: | ---: | ---: | ---: |
| 1 | 0/9 | 9/9 | 301.4 / 847.6 | 20.1 / 282.1 | 73.7 |
| 2 | 0/9 | 9/9 | 308.0 / 349.9 | 16.5 / 45.8 | 73.7 |
| 3 | 0/9 | 9/9 | 312.9 / 329.5 | 18.0 / 19.7 | 73.7 |

All 27 requests completed. All 27 failed the exact-answer policy and had reported usage. The 90% correctness budget flagged a regression in observe mode against the absolute threshold on every run. The pilot measures this fixture, model, and strict policy together. The nine samples per run are descriptive. Performance is not a production estimate or sufficient for a blocking p95 decision.

Start the model on loopback and run:

```sh
llama-server -m smollm2.gguf --host 127.0.0.1 --port 19608   --threads 2 --ctx-size 1024 --parallel 2 --alias smollm2
# In another terminal, with a fresh output directory:
bin/loadtrace llm-eval --policy examples/llm-eval/pilot-policy.json   --cases examples/llm-eval/pilot-cases.jsonl   --endpoint http://127.0.0.1:19608/v1/chat/completions   --target-id local-llama --model smollm2 --revision llama.b7520   --mode observe --out pilot-reproduction
```

Input SHA-256 (model GGUF): `2e8040ceae7815abe0dcb3540b9995eaa1fa0d2ca9e797d0a635ae4433c68c2d`.

Input SHA-256 (llama.cpp b7520 Ubuntu x64 archive): `f8e64dbc5cfa8b680e83a89b9b4dc940cd09ceaaf8bd4fcfec313fd8a62a2840`.
