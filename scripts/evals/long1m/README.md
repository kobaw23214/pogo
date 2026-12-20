# Long1M eval

Python 3.11, standard library only. `long1m-v1` is one sequential Studio
conversation. The harness seeds the files and grades 25 separate Q1–Q5 items,
row/error counts, acknowledgements and deletion.

From this directory:

```sh
python3 gen_long1m.py --calib-sample 65000 > calibration.txt
python3 gen_long1m.py --tpb 0.27 --out long1m-v1.json --plan
python3 gen_long1m.py --tpb 0.27 --plan-json > plan.json
python3 -m unittest
```

For tonight use `(measured sample input - known non-filler overhead) / sample
bytes` as `tpb`; 0.27 is a dry-run assumption. Calibration emits exactly BYTES,
without an added newline. Calibration, pastes and logs share one deterministic
ASCII ticket/log distribution. Defaults: base=22000, paste=90000, top-step=22000,
end=1060000, seed=1117. Without a plan flag or `--out`, workload JSON goes to stdout.
Generate once and reuse the identical file for all three runs. Keep workload JSON,
plan and answer checks outside the model workspace; only seed files go there.

## Limits and estimates

- Messages including instructions are capped at **65,000 bytes**, below the
  [64 KiB inbox limit](../../../web/inbox.go#L24). The harness sends text directly.
  Logical 90k pastes split into several sequential messages; logical 22k top
  pastes usually split into two. Every part needs a reply/model call.
- Reads cap output at [2,000 lines / 50 KiB](../../../tools/truncate.go#L10), with
  another [8,192-estimated-token allocator](../../../agent/tool_budget_plan.go#L38).
  Whole 25k-token logs cannot fit. Logs therefore contain whole records totaling
  **at most 30,000 bytes**, about 8.1k model tokens at 0.27. Plan JSON lists counts.
  Sizes avoid truncation, stored-result previews and recovery-handle paging.

The position column is an uncompacted reference coordinate, including clearing.
Separate scenarios simulate active contexts and summary calls. Clearing keeps
three newest eligible results, requires an 8k saving in Pogo's four-byte estimator,
and freezes removals. The expected new-policy drop removes rates, deletion, logs
1–2; logs 3–5 remain. A 200k run may compact before enough results can be cleared.
Allowances: 256/reply, 128/tool, 80/placeholder. Compaction resets simulated **total
context to 8k**, as requested; optimistic with 22k fixed overhead and a real retained
tail around 20k. Summary input approximates pre-compaction context and is charged
to the following message. Actual replies, summaries, tokenization and retries vary.

| policy, default tpb=0.27 | calls | input tokens | compactions |
| --- | ---: | ---: | ---: |
| new 851968/983040 | 98 | 42,187,977 | 1 |
| r68 100000/180000 | 103 | 10,851,753 | 6 |
| working_window=200000 | 103 | 10,851,753 | 6 |

**Use model `max_tokens: 16384` in tonight's two provider files.** The plan reserves
that output. The [Aliyun example](../providers/aliyun.json#L14) uses 65536, which
[Pogo sends without clamping](../../../llm/openai.go#L203); providers counting input
+ requested output have no overshoot margin above 983040 with that value.
For the third run add **`"working_window": 200000` to the model entry**, alongside
`context_window` and `max_tokens` ([schema](../../../config/file.go#L123)).
No existing provider file is edited by these scripts.

## Run and check

Example from `pogo/` with runner-supplied binary/provider paths:

```sh
go run ./cmd/assistant-eval -pogo "$POGO_BIN" -providers "$PROVIDERS" \
  -model glm-5.3 -workload scripts/evals/long1m/long1m-v1.json \
  -output scripts/evals/long1m/out/night/new-r1 -label new -keep -timeout 6h \
  -server-arg=-run-idle-timeout=30m -server-arg=-run-timeout=4h
```

The defaults are 45m for the harness, 2h/run, and 15m inactivity. Silent calls can
also hit provider defaults: headers 2m, stream inactivity 5m, whole request 30m.
Raise provider `response_header_timeout_seconds`, `stream_idle_timeout_seconds`
(e.g. to 900) and `timeout_seconds` as needed ([keys](../../../config/file.go#L99)).
The harness's [30s control/snapshot timeout](../../../cmd/assistant-eval/client.go#L24)
has **no flag**. Keep the workload's `-compact-idle=true`: its SSE watcher normally
arms asynchronous between-run compaction so the next inbox POST can queue. An
idle-path race can still hit the hard limit. SSE has no client/server write deadline.

From this directory:

```sh
python3 long1m_check.py --expect new=851968:983040 \
  --expect r68=100000:180000 --expect w200=100000:180000 \
  --json comparison.json out/night/new-r1 out/night/r68-r1 out/night/w200-r1
```

Labels match directory name, name before `-rN`, or report label. The checker reads
report/session/server artifacts and sibling `<run-name>.proxy.log`. JSON includes
per-call/per-turn inputs, sources, checkpoint grades/tools, reductions, rejections
and crossings. Cache rates are token weighted; percentiles use nearest rank.
Old logs recover usage from assistant call records and summary stats. Missing
proxy TTFT stays unknown; client timings are separately named.

**The harness does not save SSE payloads.** For full clearing evidence, attach
early while it runs: obtain localhost URL/token from `server.log`, identify its
single Studio session via `GET /api/sessions`, and capture:

```sh
curl --no-buffer --fail --silent --show-error \
  -H "Authorization: Bearer $POGO_TOKEN" \
  "$POGO_URL/api/sessions/$SESSION_ID/stream?from=0" > out/night/new-r1/events.sse
```

Keep capture running; `from=0` replays only the retained buffer. `events*.jsonl`
with flat Web events or `{event, data}` wrappers also works. Clearing is
`turn_start.context_edit.prompt_tokens`; compaction trigger size is
`compact_start/end.compact.prompt_tokens` plus `threshold`. Durable compaction
`before_tokens`/`after_tokens` count conversation only. Without events, the checker
uses the last normal request's `in`, which can precede reply growth. Repeated frozen
sets count once. `stats.composition.cleared` includes tool budgeting and cannot
establish every clearing; untimed server failures retain unknown sizes.
`forceClear` emits no dedicated event: same-turn successful retries are labelled
consistent with that path, not proof. Summary retries instead omit oldest turns,
up to three times; HTTP status, omitted turns and continuation are reported.
Verdicts apply to observed evidence; missing capture cannot certify absence.

## Verification

All 15 tests pass on Python 3.11.15, including three ratios, bounded top steps,
isolated facts/counts, synthetic failures/retries, question tools, percentiles,
old logs and midnight rollover. Supplied samples reproduce 133/122 requests,
6/7 compactions and 4,447,696/4,690,164 input tokens. The real harness parsed the
workload and compiled every regex via `-check-workspace` on an empty directory,
with `GOPROXY=off GOSUMDB=off`; this skips answers and proves parsing only.
No server, network, real model, full-window admission test or r68 binary was run.
Product/build/test configuration, samples and provider files were untouched;
no commit was made.

## eval-1m changes (2026-11-17, reviewed and edited after Codex)

- Filler is token-dense (random 144-character signatures from a JSON-safe alphabet with no quotes, backslash,
  <>&, -, /, @ or #): messages are capped at 65,000 bytes, so tokens per byte decide how many
  whole-context calls reach 1M. Calibrate --tpb on --calib-sample with one real call.
- Pass --paste-tokens floor(64900 * tpb) so each growth paste is exactly one full message, and
  --top-step 40000. Near-empty landing messages are skipped (checkpoints are approximate), and a block's
  sliver is absorbed instead of sent alone.
- The workload no longer sets server_args: both builds run with their own defaults, as live does.
- Tonight's provider file keeps the live max_tokens: 65536 (not 16,384), so any request above 983,040 has
  prompt + max_tokens above the window; whether the provider refuses it is part of what the gate measures.
- Without an event capture the checker infers clearing from usage: the prompt shrinking between two
  conversation requests with no compaction between them. Early only below threshold - 50,000 (one message).
