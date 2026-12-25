# Phase 10 validation and product-readiness gate

Phase 10 runs the same fixture, contract, tools, authority, budget, and
timeout under two runtime modes: CONTROL (`-projection off`) and COGNITIVE
(`-projection state`). A model condition is included only after it passes the
reachability smoke test; infrastructure failures are excluded from quality
comparisons rather than recorded as model failures.

## Matrix conditions

The canonical matrix covers twenty scenarios:

```
A-pure-read, B-read-build, C-explicit-boundary, D-mutation-after-investigation,
E-embedded-mutation, F-negative-control, G-debugging, H-refactoring, I-fuzzing,
J-external-knowledge, K1-irrelevant-large-file, K2-missing-file,
K3-failed-verification, K4-unexpected-mutation, K5-partial-execution,
K6-large-source-context, K7-stop-after-proof, P10-C1-read-file,
P10-C2-read-then-update, P10-F-package-name
```

The runner is `bench/phase10/run.py`. Configured conditions (2026-12-25):

| Class | Model ref | Scenarios |
|---|---|---|
| local/small | `ollama/qwen2.5:1.5b` | simple subset |
| gateway/primary | `opencode-go/muse-ember-1.1` | all 20 |
| remote/fast-primary | `gemini/gemini-3.5-flash-lite` | all 20 |
| remote/free-model | `openrouter/nvidia/nemotron-3.5-super-vl:free` | all 20 |
| remote/free-router | `openrouter/openrouter/free` | simple subset |

Model IDs that returned 404/401 on probe (`gemini-2.5-flash-lite`, `groq/*`,
`openai/*` with an OpenRouter key, `nvidia/nemotron-3-ultra-550b-a55b:free`)
are excluded. Credentials remain provider-specific: `OPENROUTER_API_KEY` never
satisfies `OPENAI_API_KEY`, and a wrong-provider key is an infrastructure
exclusion, not a quality result.

## Smoke test and pruning

```sh
python3 bench/phase10/run.py --smoke --out-dir docs/benchmarks/results
```

The smoke probe runs `P10-C1-read-file` through the same harness and writes
`phase10-smoke.json`. A model is pruned only when its result is tagged as
infrastructure; a task-level `NEEDS_REVIEW` or `FAILED` remains usable model
behaviour. The matrix run reads that file and removes pruned refs unless
`--no-smoke-prune` is passed.

## Infrastructure classification

Two tags keep environment failures out of the comparison matrix:

- `infra_excluded` — authentication/credential rejection, unknown or retired
  model (HTTP 400/401/403/404/410), provider rejection, or an exhausted 429.
- `dial_timeout_paused` — the provider never became reachable (dial timeout,
  DNS failure, connection refused, TLS handshake timeout, harness timeout).

Tagged results are excluded from `aggregate` runs, token sums, and
control/cognitive pairs; the artifact records their counts under `infra`. A
provider failure before any model work is reported as `FAILED_INFRASTRUCTURE`
at the run boundary and pauses (never terminates) the durable task.

## Transaction stale-state contract

- A shadow verification receipt is bound to its transaction.
- Concurrent host drift makes `tx commit` conflict (exit 3). The receipt is
  marked `STALE`; a later arbitrary host check cannot clear it, and completion
  is withheld with the `STALE` reason until the transaction is re-verified in
  its shadow or aborted.
- Commit, abort, and conflict retire every non-staged observation made against
  the shadow (reads, commands, verification receipts). Compaction and resume
  (evidence schema v14) cannot resurrect them.
- Staged mutation evidence stays active across a conflict and is retired only
  by a successful commit or abort.

## agent-tx scope boundary

`agent-tx` is an optional adapter for the external `tx` CLI, frozen at the
`tx run --json` receipt contract `schema_version: 1`. Ohgo does not implement a
universal adapter for other coding agents, does not vendor `tx`, and keeps the
native shell path as a first-class product path. The `/settings` Agent-TX row
writes only `agentTx.enabled` in `~/.ohgo/settings.json`, shows `enabled`,
`disabled`, `env override`, or `fallback`, and refuses to toggle while an
active transaction is open.

## PRODUCT_READY criteria

The product-readiness label may be promoted from
`PRODUCT_READY_WITH_KNOWN_LIMITATIONS` to `PRODUCT_READY` only when all three
hold on a clean build commit:

1. **Zero false `PROVEN`**: no stale or aborted evidence satisfies completion
   across the full matrix and the failure-injection suite.
2. **Twenty-plus turn continuity**: a 20+ turn sequence on a large repository
   (`fzf` or equivalent) survives compaction with active symbols and
   `last_verify_hash` intact and `repair_epoch`/`needs_review` flags not leaked
   or lost between prompts.
3. **Both execution paths green**: native-only and `ohgo` + `agent-tx` pass;
   infrastructure exclusions are recorded separately and do not count as model
   failures.

Failure-injection coverage defending these gates:

- concurrent host mutation while a transaction is open (`STALE` receipt);
- compaction + resume through evidence schema v14 (no resurrected aborted or
  conflicted evidence);
- provider 429, dial timeout, 401, and malformed tool calls (fail-fast,
  backoff, `FAILED_INFRASTRUCTURE`, task state preserved);
- mid-session model switch (authority, tool gate, and accumulated evidence
  unchanged).
