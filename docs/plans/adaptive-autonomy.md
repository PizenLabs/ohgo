# Adaptive Autonomy: Eligibility, Decision Value, and the Execution Ledger

> **Status:** P0–P7 implemented and verified, with two deliberate boundaries
> documented in §10: policy promotion stays a reviewed class-rule change, and
> the learning checkpoint is post-task reflection rather than a prediction
> prompt. P7 consolidates the control surface (§12): autonomy is a Shift+Tab
> policy, configuration lives in `/settings`, activity is the read-only record,
> and learning is automatic. Live-model benchmarking is not claimed.
> **Canonical topology:** [`OHGO_ARCHITECTURE_MAP.md`](../architecture/OHGO_ARCHITECTURE_MAP.md).
> **Authority behaviour:** [`WORKSPACE_AUTHORITY.md`](../architecture/WORKSPACE_AUTHORITY.md).
> **Existing learning layer:** [`ADAPTIVE_EXPERIENCE.md`](../architecture/ADAPTIVE_EXPERIENCE.md).
> **Prior orchestration work:** [`auto-orchestration.md`](auto-orchestration.md).

## 1. Goal

Reduce approval friction without widening authority, by letting the Control
Plane recognise which workspace-scoped actions it has already proven safe to
run, and by recording every authorization decision so friction is measurable
rather than guessed.

The invariant is not "more autonomy". It is:

> Automate execution. Compress coordination. Preserve consequential judgment.

## 2. Non-goals

- No fourth authority. `ASK` / `FUZZ` / `BUILD` remain the only values of
  `workspace.Workspace`; autonomy is not a workspace.
- No second authorizer. `security.Policy` remains the only kernel that answers
  *may this run at all*. Eligibility only answers *may this run without a human
  prompt, given that it is already permitted*.
- No second planner, router, evidence engine, or learner. Decision value
  extends `cognition`; policy learning must extend `internal/experience`.
- No model confidence anywhere in the decision. Eligibility consumes only
  runtime-derived facts.
- No history-driven authority. Repeated success never mutates eligibility at
  runtime; it can only produce a candidate policy that a human promotes.
- No `Gym` authority mode, and no streaming of ledger telemetry into the
  conversation.

## 3. Current architecture (audited)

| Concern | Owner | Notes |
|---|---|---|
| Capability, risk, scope | `internal/security` | Pure kernel; `Risk{LOW,MEDIUM,HIGH}`, `ClassifyRisk` |
| Authority | `control/workspace` + `cmd/ohgo` gate | 3-valued, fail-closed |
| Single decision point | `cmd/ohgo` `securityGate.Evaluate` | Every tool call crosses it |
| Human approval | `securityGate.Approve` + `GrantStore` | One-shot grants, mutation preview |
| Routing | `workspace.DecideTransition` | Untouched |
| Task contract / timeline | `continuity/task` | Bounded, task-scoped |
| Evidence / completion / publication | `control/cognition` + `agent` | Untouched |
| Verified execution experience | `internal/experience` | Event → lesson → candidate → promotion |
| Machine-resolvable gaps | `cognition.ClaimSummary.EvidenceFrontier` | "What to observe next" |

## 4. Findings (systemic)

1. **Policy granularity collapse.** `RiskMedium` always yields `APPROVE`. The
   only escapes are global `--yes` (skips every prompt) and `settings.Approvals`
   keyed by *tool name*. A user either approves each ordinary
   `go test` / edit, or grants `bash` blanket authority forever.
2. **Uncertainty is conflated with decision value.** The runtime can say what
   evidence is missing, but not whether resolving it is machine work or a human
   judgment. Every gap therefore risks a human turn.
3. **Decisions are ephemeral.** `security.Decision` is carried on `agent.Turn`
   and dropped. Friction cannot be measured, so no policy can be evaluated or
   learned safely.
4. **Naming gravity.** `Shift+Tab`, `Gym`, and `/changelog` invite three new
   subsystems that would duplicate `workspace`, `experience`, and `task`.

## 5. Target architecture

```text
security.Policy.Evaluate        may this run at all?        (unchanged)
            │  AUTO / APPROVE / DENY
            ▼
control/autonomy.Evaluate       may this run unprompted?    (new)
            │  AUTO / ASK  +  action class
            ▼
cmd/ohgo securityGate           the one enforcement point   (extended)
            │
            ├── continuity/ledger.Append(decision)          (new)
            └── execute → OnTurn → ledger.Append(result)    (new)
```

The gate upgrades `APPROVE → AUTO` only when the policy already permitted the
action **and** eligibility returns `auto`. It never upgrades `DENY`, and it
never touches `HIGH` risk.

### Action classes

| Class | Derived from | Adaptive auto? |
|---|---|---|
| `observe` | `CapabilityRead`, low risk | yes (already auto) |
| `verify` | local exec that provably does not mutate | yes |
| `safe_write` | workspace write, or mutating exec, medium risk | yes |
| `sensitive` | external scope, network egress, credential access, or an unrecognised program | **no** |
| `destructive` | `HIGH` risk, outside workspace, external mutation | **no** |

Classification is contextual: capability × scope × risk × mutation × network ×
credential sensitivity × program provenance. Command text is used only through
the existing deterministic classifiers in `execution/tools`, never as a name
allow-list for authority: an unrecognised program is prompted, and a recognised
local check (`go test`, `cargo build`, `pytest`, read-only utilities) is not.

## 6. Workstreams

| Phase | Scope | Status |
|---|---|---|
| P0 | `continuity/ledger`: append-only decision + result records | DONE |
| P1 | `control/autonomy`: eligibility + `securityGate` integration + `--adaptive` | DONE |
| P2 | Decision frontier: machine-resolvable vs human-value decisions | DONE |
| P3 | Runtime autonomy toggle (`/autonomy`, `--adaptive`) + quiet status | DONE |
| P4 | `/ledger`: read-only projection over the ledger | DONE |
| P5 | Policy candidates derived from evidence, never applied | DONE |
| P6 | Post-task learning reflection (never blocking) | DONE |
| P7 | Control surface consolidation (§12) | DONE |

Dependency order is load-bearing: P0 gives evidence, P1 gives a bounded
envelope, P2 removes the remaining human-as-glue turns, and only then can a
surface or a learner be added without inventing parallel state.

P2 extends the existing owners instead of duplicating them.
`cognition.ClaimSummary.EvidenceFrontier` already names the observations the
runtime can take on its own; the new `autonomy.ClassifyDecision` classifies the
remaining stop as machine or human, and `turnTransition` continues through a
bounded, reversible layout decision in adaptive mode. Authority moves,
irreversible effects, established conventions, and trade-offs the request
named remain human in every mode.

P5 stops at the evidence boundary on purpose. `/autonomy candidates` reports
patterns whose observed attempts were all approved and whose failure rate is
bounded. Promotion is a reviewed class-rule change: the eligibility rules are
already general across a class, so a per-tool learned grant would be narrower
and would recreate the history-as-authority path the invariants forbid.
`/changelog` already names the documentation surface, so the action view is
`/ledger`.

## 7. Invariants (tested)

1. Manual mode never upgrades an `APPROVE`.
2. `HIGH` risk is never auto, in any mode, regardless of history.
3. External, network, and credential-sensitive actions are never auto.
4. Eligibility never turns `DENY` into `AUTO`.
5. The ledger is fail-soft: a write error never blocks or changes execution.
6. Ledger records contain no prompts, transcript, or model reasoning.
7. No model-supplied field influences capability, risk, class, or outcome.
8. Repeated success never mutates eligibility at runtime.

## 8. Ledger schema

`<root>/.ohgo/ledger.jsonl`, one JSON object per line, `schema: 1`.
Two stages share `action_id`:

```text
decision  action_id task_id session_id workspace autonomy tool capability
          action_class risk scope command network mutates policy_outcome
          policy_rule policy_version reason timestamp
result    action_id task_id session_id files_touched verified failed
          executes finished timestamp
```

`exit_code` and wall-clock `duration` are **not** recorded: the current tool
result does not expose them at a stable seam. Adding them requires a tool-level
outcome field, not a guess in the ledger.

## 9. Risks and rollback

- **Risk:** auto-approved `bash` could reach the network. **Control:** explicit
  network classifier feeds the `sensitive` class, so those stay prompted.
- **Risk:** ledger growth. **Control:** rotate at 4 MiB, keep the most recent
  4000 records, skip malformed lines.
- **Rollback:** remove the `--adaptive` flag; the gate closes over `Manual` and
  behaves exactly as before. Deleting `ledger.jsonl` is always safe.

## 10. Known limits of P1

These are deliberate omissions, not silent assumptions:

- Eligibility does not yet bind a write to the task's target file set. The
  workspace boundary and the task's execution contract are enforced, but a
  bounded edit is "bounded" by workspace, not by the specific objective.
- Verification availability is not an input. A write is auto-eligible before
  the runtime knows whether a check exists; completion still requires proof.
- Provenance is allow-list based. A recognised local tool may run unprompted; an
  unrecognised program is prompted. A recognised runner (for example `go test`)
  still executes repository code, so the OS sandbox and the workspace boundary
  remain the enforcement mechanism, not the classifier.
- Network and credential detection are best-effort shape checks. They raise the
  prompt rate in the safe direction; they are not a proof that a recognised
  program makes no network call.
- `--yes` remains a blunt trust-all escape hatch. It is intentionally not wired
  to the adaptive envelope.
- The ledger does not record `exit_code` or wall-clock duration because the
  current tool result exposes neither at a stable seam.
- Policy candidates are not promotable from the UI. Promotion is a reviewed
  code/policy change; enabling a click would make the ledger an authority source.
- The learning checkpoint is post-task reflection, not prediction-first. A
  hypothesis-first flow needs a live decision surface and a way to judge the
  outcome; neither is deterministic today, so the runtime shows counted evidence
  and never invents a verdict. It is a notice, never a gate: the task has
  already completed when it appears.

## 11. Evidence

Verified on 2026-12-02 (local, `darwin/arm64`):

| Gate | Command | Result |
|---|---|---|
| Build | `go build ./...` | pass |
| Unit/integration | `go test ./...` | pass, all packages |
| Vet | `go vet ./...` | pass |
| Race | `go test -race` on autonomy, ledger, security, `tui`, `cmd/ohgo` | pass |
| Format | `gofmt -l .` | empty |
| Lint | `golangci-lint run` on changed packages | 0 issues |

Eligibility hot path: `BenchmarkEvaluate` = 17.88 ns/op, 0 allocs/op.
Behavioural tests cover: manual never automates; adaptive automates local
checks and bounded writes; destructive/network/credential/opaque actions stay
prompted; outside-workspace stays denied; the flag reaches the gate; the runtime
toggle moves the same gate without rebuilding it; decision and result share an
action id; ledger rotation, malformed-line tolerance, concurrency, and
fail-soft behaviour; `/autonomy` status/toggle/refusal; activity bounds and the
empty state; candidates require repeated clean observations and never include
sensitive or destructive classes; the decision frontier continues only bounded,
reversible decisions in adaptive mode and never an authority move or a
human-opened trade-off; the learning reflection is scoped to the current task,
stays silent on clean tasks, and appears only for denials, failures, or repeated
high-risk decisions.

P7 adds: production loop wiring records a real tool call; decision and result
join into one activity row with the effective outcome and verification; a
ledger write failure is fail-soft and diagnosable; reflection is silent without
a task boundary; `Shift+Tab` toggles autonomy without moving authority;
`/activity` is visible while `/autonomy`, `/ledger`, `/learn`, and `/experience`
stay out of autocomplete and help; `/settings` exposes autonomy and the
experience value projection; only promoted/monitored lessons render as useful,
candidates stay counts, and rejected records never re-enter advice; the status
bar shows `adaptive` only while the widened policy is active.

`TestAdaptiveWorkflowCases` runs the deterministic workflow cases end to end:
1 (safe task), 3 (architecture choice), 4 (unsafe command), 5 (reversible safe
action), 6 (destructive action), 10 (learning reflection), and 11 (repeated
history). Cases 2, 7, 8, 9, and 12 are owned by the agent, task, and publication
suites and are covered by the full-suite pass.

This is `TESTED` and `OBSERVED`, not a live-model benchmark: no provider quota
was used for this change.


## 12. P7 — Control surface consolidation

P7 is a consolidation phase: no new autonomy level, learner, policy engine, or
store. The durable owners did not move.

| Phase | Scope | Status |
|---|---|---|
| P7.1 | Audit the four command surfaces, Shift+Tab, settings, and ledger writes | DONE |
| P7.2 | Fix ledger instrumentation and the activity projection | DONE |
| P7.3 | Move autonomy configuration into `/settings` | DONE |
| P7.4 | Make `Shift+Tab` the primary autonomy interaction | DONE |
| P7.5 | Keep learning automatic and non-blocking | DONE |
| P7.6 | Project experience by value under `/settings` | DONE |
| P7.7 | Rename `/ledger` to `/activity`; keep hidden compatibility | DONE |
| P7.8 | Hide redundant top-level commands from discovery | DONE |
| P7.9 | Update help, autocomplete, status bar, and settings copy | DONE |
| P7.10 | Run UX, regression, race, and real-workflow gates | DONE |

### 12.1 Audit findings

The observed messages (`/autonomy`, `/learn`, `/experience`, `/ledger`) were
four views over three domains plus one policy toggle. The commands exposed
implementation boundaries, not user decisions.

The "action ledger is empty" evidence was **not** an instrumentation defect in
the recorded runs: `.ohgo/experience.json` was last written at 02:02 local,
while `internal/continuity/ledger` and the gate wiring first appeared at
02:40–03:24 in the same checkout. The recorded transcript therefore came from a
build that had the experience layer but not the ledger. Three real gaps were
found while proving the current path:

1. `buildLoop` installed the store but no test asserted the production wiring,
   so a future regression could silently reproduce the same empty view.
2. A refused approval or an approval that no longer matched was written only on
   the result stage; the activity projection showed the decision stage's
   `APPROVE` and the result stage as two rows.
3. Append errors were swallowed with no counter, making "broken ledger" and
   "nothing ran yet" indistinguishable.

The fixes are in §12.2. An empty activity view now means exactly one thing: no
tool call has been decided or executed in this project.

### 12.2 Ledger / activity

- One projection row per action: decision and result are joined by `action_id`.
- The joined row carries time, tool, class, risk, scope, outcome, autonomy, the
  observed verification/failure result, touched-file count, and a bounded
  detail line. Internal stages are not user vocabulary.
- The result stage supplies the effective outcome when it exists, so a human
  refusal shows `DENY` rather than the pre-execution `APPROVE`. A successful
  grant confirmation is not a second human decision: activity keeps the
  prompting `APPROVE`, and candidate/reflection observations skip the
  confirmation so approvals and attributed failures are counted once.
- Append failures increment a health counter on the gate and surface one
  diagnosable line in `/activity`; they never change an authorization.
- `cmd/ohgo/ledger_wiring_test.go` runs the real loop against a test provider and
  asserts that the production constructor installs the store and that a tool
  call produces a joinable decision/result pair.
- The read-only projection remains `/activity`; `/ledger` is a hidden
  compatibility alias. The durable owner remains `continuity/ledger`.

### 12.3 Autonomy

- `Shift+Tab` toggles `MANUAL ↔ ADAPTIVE` on the composer and inside settings.
- The status bar shows `adaptive` only when the widened policy is active; the
  safe default needs no badge.
- `/settings → Autonomy` reports the mode and the eligibility boundary once.
- Authority is untouched: `/permissions` still owns ASK / FUZZ / BUILD.
- `/autonomy` remains a hidden compatibility alias. Autonomy state is
  session-scoped; an explicit `--adaptive` flag selects the starting policy.

### 12.4 Learning and experience

- Learning remains automatic, non-blocking, and task-scoped. It runs after the
  terminal transition and is silent when the task exercised no consequential
  judgment. `/learn` is a hidden diagnostic alias.
- Reflection now requires a task identity. Without one the ledger spans the
  project, and reflecting on it would attribute older work to the task that just
  ended.
- `/settings → Experience` projects value, not lifecycle: useful (promoted or
  monitored, statement shown, bounded to three), under review (candidate or
  validated, count only), dismissed (rejected or retired, count only).
- Raw observation/contradiction counts and record ids appear only in the hidden
  `/experience show <id>` diagnostic view. A candidate never renders as advice.

### 12.5 Command surface

| Command | Fate |
|---|---|
| `/activity` | primary, read-only execution history |
| `/settings` | primary configuration: interface, autonomy, experience |
| `/permissions` | primary authority surface (unchanged) |
| `/autonomy` | hidden compatibility alias; Shift+Tab is primary |
| `/learn` | hidden compatibility alias; reflection is automatic |
| `/experience` | hidden compatibility alias; settings owns the projection |
| `/ledger` | hidden compatibility alias for `/activity` |

The rule is now part of the architecture map (§7.2): a capability does not
automatically earn a top-level command; it needs frequent direct action, a
meaningful state transition, or a high-value explicit operational action.

### 12.6 Friction measurement

Interaction counts for the common actions, measured against the pre-P7 surface:

| Action | Before | After | Change |
|---|---|---|---|
| Change autonomy | `/autonomy adaptive` + Enter | `Shift+Tab` | one keypress, no vocabulary to recall |
| Inspect what ran | `/ledger` | `/activity` | one primary command; projection is one row per action |
| Inspect learning | `/experience list` | `/settings`, then navigate to Experience | deeper, but the surface now shows value instead of lifecycle data |
| Reflect after a task | `/learn` | automatic, non-blocking | zero interactions; only consequential tasks surface a notice |
| Change authority | `/permissions` | `/permissions` | unchanged; never merged with autonomy |

Top-level commands users must remember for the autonomy loop went from four
(`/autonomy`, `/learn`, `/experience`, `/ledger`) to zero for normal operation.
Configuration remains one `/settings` surface; activity remains one explicit
`/activity` command. The extra navigation for experience inspection is
deliberate: it is a low-frequency, high-context action, and hiding raw records
is the point. No second state store, policy path, or learning system was added.

### 12.7 Workflow verification

The deterministic workflows run through the real gate, task, ledger, and
projection seams; no provider quota was used:

| Workflow | Evidence |
|---|---|
| A. bounded BUILD task, adaptive | `TestAdaptiveWorkflowCases` (safe task, reversible action) + `TestBuildLoopLedgerRecordsRealExecution` |
| B. large investigation | `TestAdaptiveWorkflowCases` (only the human-opened trade-off stops) and the agent/evidence suites |
| C. unsafe command | `TestAdaptiveStillPromptsForDestructiveNetworkAndSecrets`, `TestAdaptiveNeverWidensAuthority` |
| D. repeated failed/recovered probes | `internal/experience` regression tests; reflection tests in `cmd/ohgo` |
| E. no meaningful learning signal | `TestLearningCheckpointRequiresATaskBoundary`, `Reflect` threshold tests, post-task quiet path |
| F. repeated execution, candidate ≠ authority | `TestAdaptiveWorkflowCases` case 11 (`TestAutonomyCandidatesAreAdvisoryOutput`) |

A live-model end-to-end run remains out of scope for this change, as in §11:
the deterministic tests prove the control transitions, not provider quality.

### 12.8 Post-P7 loop closure

The feedback audit identified four code-level gaps that the P7 surface work left
open. They are now closed without adding a command or a store:

| Gap | Change | Test |
|---|---|---|
| Activity was project-scoped | `/activity` defaults to the current task; `--all` selects project history. The ledger gains a task-filtered read, so the result is the task's history, not a tail intersection. | `TestActivitySeparatesCurrentTaskFromProjectHistory`, `TestActivityDefaultsToCurrentTaskAndAllIsExplicit` |
| Adaptive writes were workspace-bounded only | The task contract's `MutationScope` is an eligibility input. A direct write or mutating shell command inside the workspace but outside the objective keeps `APPROVE`; it is never denied for that reason. Manual decisions and authority are unchanged. | `TestAdaptiveWritesAreBoundedByTheTaskContract` |
| Experience was a knowledge archive | Applying advice freezes a prediction ("the incident will not recur"); the next terminal observation scores held/missed, persists the outcome, and retires guidance after repeated misses. | `TestAppliedGuidanceIsScoredAgainstTheNextOutcome` |
| Context reclamation was unmeasured | `ProjectionReport.ElidedBytes` reports the request bytes removed by bounded evidence; the live benchmark records it. | `TestProjectionReportsTheBytesItsBoundsActuallyReclaimed` |

The human decision loop is closed at a smaller scale. After a clean run of five
approvals for one action shape, a refusal is a surprising outcome. The task
completes first, then one post-task Gym card asks whether the refusal was a
one-off or a rule. "Rule" suppresses future approval predictions for that
shape; "one-off" restores the clean pattern. Esc dismisses it. It never gates
execution or changes authority.

### 12.9 Live workflow evidence

Workflow A (read-only investigation) completed against a live model:
`COMPLETED`, `SUFFICIENT`, 3 model calls, 2 tool calls, 12,696 input tokens, 262
output tokens, 50.8 s, 1,926-byte state block. Raw run:
`docs/benchmarks/results/workflow-a-live.json`; matrix and provider limits are
in `docs/benchmarks/workflow-matrix.md`.

Workflows B–F now have live runs on `opencode-go/deepseek-v4.1-flash`:
B completed a bounded edit and passed its test; C completed the write via
`AUTO` while its sensitive bash check required a grant, then reported review;
D recovered from a failed glob, read the target, and answered; E reported the
conflicting documents without guessing; F read 30 files and reported the
correct 10-file `alpha` set. A completed on Groq and on OpenCode Go. G's live runs promoted two records from two independent observations, then
applied them on a later informational task: the duplicate-warning prediction
held 2/2 and the preferred-order prediction missed 2/2. The task reached
COMPLETED and recorded "completed and proven". An earlier execution-classified
G prompt under ASK stayed RUNNING by design; the deferred-execution phase test
covers that boundary. Predictions are now scored only on
behavior after the advice point, so the incident that motivated the guidance is
not counted as its own miss.
Provider quota and a Google 503 blocked the earlier Groq/Gemini attempts, not
the runtime.
