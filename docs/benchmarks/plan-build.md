# Phase F: plan vs direct control

The Phase F harness lives in `bench/phase9` (`-suite planbuild`). It runs the
same fixture task, tools, authority, budget, and deterministic check twice:

- `direct` — BUILD receives the task prompt without a plan.
- `plan` — ASK first records a structured `artifact` plan, the human BUILD
  transition approves it, and BUILD receives the bounded plan context.

Both arms execute the same BUILD steps for a scripted run; the live mode lets
the configured model drive each phase. The check is the task's own `go test`
command executed in the resulting fixture. Metrics include provider input/output
tokens, estimated request tokens, wall-clock latency, pass rate for Checks, and
whether the plan was injected.

```sh
# Deterministic scripted control (offline)
go run ./bench/phase9 -suite planbuild

# Live model control; both arms use the same model and bounds
go run ./bench/phase9 -suite planbuild -live-model <provider/model> -out <result.json>
```

Scripted baseline (`go run ./bench/phase9 -suite planbuild`, 2026-12-30):

| Task | Arm | Check | Requests | Provider input | Provider output | Wall ms |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| F1-debug-add | direct | pass | 6 | 73,998 | 82 | 4,260 |
| F1-debug-add | plan | pass | 10 | 121,379 | 186 | 4,181 |
| F2-refactor-area | direct | pass | 10 | 124,691 | 204 | 3,628 |
| F2-refactor-area | plan | pass | 14 | 173,997 | 362 | 3,661 |

Summary: both arms passed Checks 2/2; the plan arm used 24 requests and
295,376 input tokens versus 16 requests and 198,689 input tokens for direct,
with comparable wall time on the scripted transport.

Live run (`openrouter/openrouter/free`, max-turns 12, max-tokens 2048, timeout
120s; raw result in `docs/benchmarks/results/plan-build-openrouter-free.json`):

| Task | Arm | Status | Check | Requests | Provider input | Provider output | Wall ms |
| --- | --- | --- | --- | ---: | ---: | ---: | ---: |
| F1-debug-add | direct | COMPLETED | pass | 7 | 143,367 | 939 | 27,677 |
| F1-debug-add | plan | COMPLETED | pass | 15 | 278,705 | 2,072 | 41,236 |
| F2-refactor-area | direct | FAILED | not run | 4 | 55,452 | 2,396 | 40,989 |
| F2-refactor-area | plan | COMPLETED | pass | 16 | 296,643 | 5,079 | 91,419 |

Live arm summary: direct passed Checks 1/2 (50%), plan passed Checks 2/2
(100%). The F2 direct failure was `OUTPUT_TRUNCATED` at the 2048-token
completion ceiling before a tool call or answer, not a failed check; this is a
small two-task sample and must not be read as a general quality claim. In both
completed plan runs the approved plan was injected into BUILD (`plan_injected:
true`), and the plan arm spent more tokens/requests because it includes the ASK
phase and plan context.
