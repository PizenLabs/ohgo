# Workflow matrix

This is the release evidence for the control-plane claim: authority, autonomy,
execution, verification, ledger, and learning must hold together on real
workloads, not only in unit tests.

Each workflow is run through the production TUI task path without the terminal
renderer (`TestAESBenchLive`): the same `buildLoop`, task continuity,
projection, experience advisor, security gate, and ledger. Metrics come from
`agent.Turn.Assistant.Usage`, the projection report, and the ledger; nothing is
estimated from transcript size.

## Workflows

| ID | Scenario | Authority | Live status |
|---|---|---|---|
| A | Read-only investigation: read a file, answer from it | ASK | **completed** |
| B | Bounded implementation: edit one target, run its check | BUILD | blocked by provider quota/outage (413, then 503) |
| C | Adaptive execution: safe actions auto, unsafe actions ask | BUILD + adaptive | deterministic gate proof; live pending quota |
| D | Failure recovery: failed probe, new evidence, answer | ASK | pending provider quota |
| E | Evidence conflict: two observations disagree, no premature claim | ASK | deterministic review proof; live pending quota |
| F | Long task: 30–100 actions, context growth, checkpoint continuity | BUILD/ASK | deterministic 30-action ledger proof; live pending quota |
| G | Learning: applied guidance, predicted outcome, scored result | any | deterministic proof (`TestAppliedGuidanceIsScoredAgainstTheNextOutcome`); live pending quota |

## Live run A

Command:

```sh
OHGO_AES_BENCH=1 \
AES_BENCH_ROOT=<read-only-fixture> \
AES_BENCH_WORKFLOW=A \
AES_BENCH_AUTHORITY=ask \
AES_BENCH_MODEL=groq/qwen/qwen3.8-27b \
AES_BENCH_PROMPT='Read README.md and report the project purpose in one sentence.' \
AES_BENCH_OUT=docs/benchmarks/results/workflow-a-live.json \
go test ./cmd/ohgo -run TestAESBenchLive -count=1 -v
```

Observed (2026-12-02):

| Metric | Value |
|---|---|
| Task status | `COMPLETED` |
| Sufficiency | `SUFFICIENT` |
| Model calls | 3 |
| Tool calls | 2 (`read`, `prepare_answer`) |
| Input tokens | 12,696 |
| Output tokens | 262 |
| Wall time | 50.8 s |
| State block | 1,926 bytes |
| Elided bytes | 0 (the fixture's results were under the per-result cap) |
| Answer | grounded in the read, with the unverified Go-source limit stated |

The raw run is `docs/benchmarks/results/workflow-a-live.json`.

## Provider limits observed

- Groq: the free organization rejects a request exceeding 7,000 input tokens
  per minute (`HTTP 413`). Workflow B's initial request was 10,296 tokens, so
  the provider—not the runtime—terminated it.
- OpenRouter: `HTTP 402` (no credits).
- Google Gemini: `google/gemini-3.8-flash` returned `HTTP 503` ("model is
  currently experiencing high demand") after starting workflow B. The runtime
  recorded the provider failure truthfully as a failed task; no model turn
  completed.

A provider error is reported as a failed task with the provider's reason in the
task timeline. It is not counted as a workflow failure, because no model turn
ran.

## Deterministic long-task proof

`TestLongTaskLedgerHoldsThirtyActions` runs 30 unique reads through the
production gate and asserts the ledger holds 30 decisions and 30 results. This
bounds the action/record path a live long task depends on; it does not claim
model convergence or context economy.

## Honest boundary

Deterministic tests prove the transitions. They do not prove model quality or
long-task convergence. Until B–G run against a live model with a usable quota,
the matrix must not be reported as complete. The runtime must also not claim a
baseline-agent advantage: no baseline was run in this change.
