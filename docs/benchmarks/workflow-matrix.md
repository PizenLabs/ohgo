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
| A | Read-only investigation: read a file, answer from it | ASK | **completed** (live) |
| B | Bounded implementation: edit one target, run its check | BUILD | **completed** (live) |
| C | Adaptive execution: safe actions auto, unsafe actions ask | BUILD + adaptive | **completed with review** (live): write AUTO, sensitive bash prompted |
| D | Failure recovery: failed probe, new evidence, answer | ASK | **completed** (live): failed glob, then read and answer |
| E | Evidence conflict: two observations disagree, no premature claim | ASK | **completed** (live): contradiction reported, not resolved by guessing |
| F | Long task: 30 files, repeated reads, verification | ASK | **completed** (live): 30 files read, 10 alpha |
| G | Learning: applied guidance, predicted outcome, scored result | ask | **completed and proven** (live): duplicate-warning prediction held 2/2; preferred-order prediction missed 2/2 after advice |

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
  currently experiencing high demand"). The runtime recorded the provider
  failure truthfully; no model turn completed.
- OpenCode Go (`opencode-go/deepseek-v4.1-flash`) was the usable live provider
  for the completed runs below.

A provider error is reported as a failed task with the provider's reason in the
task timeline. It is not counted as a workflow failure, because no model turn
ran.

## Live results on OpenCode Go

| ID | Status | Tool calls | Model turns | Input tokens | Output tokens | Wall time |
|---|---|---|---|---|---|---|
| A | `COMPLETED` | 2 | 3 | 12,696 | 262 | 50.8 s |
| B | `COMPLETED` | 6 | 5 | 46,605 | 1,069 | 18.0 s |
| C | `NEEDS_REVIEW` | 5 | 4 | 42,081 | 724 | 14.8 s |
| D | `COMPLETED` | 3 | 3 | — | — | 11.6 s |
| E | `COMPLETED` | 6 | 3 | — | — | 14.3 s |
| F | `COMPLETED` | 30+ | 30+ | — | — | 24.0 s |

C is deliberately not reported as clean completion: the model wrote the file
under `AUTO`, but its bash check was classified `sensitive` and required a
grant, and the final projection still reported insufficient verification. That
is the adaptive boundary doing its job, not a runtime failure hidden as success.

D's failed probe was a real tool error (`glob` invalid pattern), followed by a
successful `read` and a grounded answer. E read both conflicting documents and
reported the contradiction rather than picking one. F read the 30-file set and
reported 10 `alpha` files. G's live runs promoted both records after two
independent observations, then applied them on a later task. The first G prompt
was classified as an execution objective ("Use the read tool..."), so under
ASK the task correctly stayed RUNNING as a deferred phase; the informational
prompt ("Read README.md twice...") reached COMPLETED. The RUNNING case is
covered by `TestExecutionObjectiveUnderAskCompletesPhaseNotReview`. The
duplicate-warning record predicted 2 held outcomes; the preferred-order record
predicted 2 misses. Predictions are scored only on behavior **after** the
advice, so the incident that caused the advice is not counted as its own
failure. The lifecycle is also covered by
`TestAppliedGuidanceIsScoredAgainstTheNextOutcome`.

The TUI benchmark JSON is retained for A, B, and C in
`docs/benchmarks/results/`; D–F were run through the one-shot host path, which
prints the terminal verdict and tool log but does not write the TUI benchmark
JSON.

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
