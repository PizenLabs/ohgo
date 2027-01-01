# Workspace Authority: Intent-Aware Transitions

> **Status:** implemented.
> **Scope:** ASK / BUILD / FUZZ authority, turn routing, cooperation, boundaries.
> **Canonical topology:** [`OHGO_ARCHITECTURE_MAP.md`](OHGO_ARCHITECTURE_MAP.md).
> **Permanent rules:** [`AGENTS.md`](../../AGENTS.md) and the architecture
> constraints enforced by `internal/architecture`.
> **Runtime behaviour:** [`ARCHITECTURE.md`](ARCHITECTURE.md).

This document describes the authority model that is actually implemented. It
replaces the earlier target-only statements about cross-workspace behaviour
with the behaviour the runtime enforces today.

---

## 1. Three authorities over one runtime

ASK, BUILD, and FUZZ are not three agents and not three execution engines.
They are three authority modes over one shared runtime:

```text
                    OHGO RUNTIME
                         │
             ┌───────────┼───────────┐
             │           │           │
            ASK        BUILD       FUZZ
          READ ONLY   MUTATION    INVESTIGATION
                      AUTHORITY    AUTHORITY
```

Shared by all three: the provider transport, streaming, the agent loop, the
tool primitives, session infrastructure, model resolution, and the lifecycle.
Separate per workspace: the capability policy, allowed operations, mutation
permission, the mode contract shown to the model, and the transition rules.

| Workspace | Purpose     | Authority               |
| --------- | ----------- | ----------------------- |
| ASK       | Understand  | read / search / inspect |
| FUZZ      | Discover    | read + execute, no mutation |
| BUILD     | Change      | read + execute + mutation |

There are exactly three. Plan, review, debug, test, and research are activities
performed inside one of them, never a fourth workspace.

---

## 2. The invariant

> **Information may flow between workspaces. Authority may not escalate
> implicitly.**

The deepest form of the rule:

> The agent may choose how to answer a request; it may never choose to grant
> itself a stronger authority.

Writes through the loop are exactly where this is enforced, never in a prompt.

### 2.1 Origin, contract, and role

Three facts are deliberately separate:

```text
Origin        immutable   the authority the master task was created under
Contract      persistent  origin + the capabilities a human has authorized
Live role     ephemeral   the authority boundary for the current phase
Gate          enforced    the per-call operation admission
```

`workspace.ExecutionContract` is the task's persisted authority evidence:

```text
ExecutionContract
  Origin   ask | fuzz | build
  Execute  bool
  Mutate   bool
```

- `Origin` is captured when a new task is created and never reconstructed from
  the current role. `origin=build, current=ask` is a valid, meaningful state.
- `Execute` and `Mutate` only widen through a human authorization: an accepted
  transition, or an explicit `/ask`, `/fuzz`, or `/build` command.
- A narrowing move changes the live role only. It does not erase the grant.
- The contract is never an admission path. `workspace.Admit` and the security
  gate remain the only per-call authority.
- A legacy checkpoint that predates the field derives a conservative contract
  from the role it was last running under; no origin can be recovered from a
  file that never stored one.
- A genuinely new objective does not inherit the open task's contract. The turn
  boundary decides whether the prompt is a continuation; prediction may consult
  the task grant only for an owned continuation, and a new task is created
  under the live role.

### 2.1.1 Resuming an open task

A session's active workspace is persisted per session and defaults to BUILD. It
is the authority for the *session*, not a grant for an open task that outlived
it. When a prompt is owned by an open task, the turn boundary restores the
task's authority before the model is asked:

```text
Task.ExecutionContract + Task.activeRole
        │  Task.TurnRole()
        ▼
workspace owner (SwitchWorkspace)  →  live gate, session snapshot, model
        │
        ▼
Controller.Begin  (refuses a role the contract never authorized)
```

- `Task.TurnRole` returns the role the task last ran under when the contract
  authorizes that role's capability, otherwise the strongest role the contract
  actually grants. It never widens the contract and never invents an origin.
- Both directions are restored. A FUZZ task resumed in a BUILD session runs as
  FUZZ; a BUILD task resumed in a FUZZ session runs as BUILD. Session defaults,
  restored workspaces, model changes, and older checkpoints are not grants.
- The restore is recorded on the same task as a resume event, not as a handoff:
  the task did not change roles, only the ambient session had drifted.
- Two human decisions win over the restore: an explicit per-turn workspace
  choice in the selector, and a pending approved handoff (whose target is the
  authority the approving turn runs under, and whose approval widens the
  contract when `Begin` applies it).
- `Controller.Begin` refuses a live role outside the task's contract with
  `ErrAuthorityConflict`. A host that skips the restore fails loudly instead of
  persisting the escalation for the next resume to restore.
- A checkpoint whose recorded role the contract never authorized (written
  before this rule existed) is repaired on load to the granted authority and
  reported as `RECONSTRUCTED`. The repair never widens the contract.

### 2.2 Headless hosts

`ohgo run` and the plain line REPL attach the same durable task controller as
the full-screen UI (`newHeadlessTaskHost` in `cmd/ohgo/taskcontinuity.go`). A
turn begins a task, folds observations into its evidence, records the terminal
lifecycle, and persists the contract and proof in `progress.json`; a different
objective detaches the previous task as resumable at the controller boundary.
The plain REPL reports the current task through `/task` and detaches it on
`/new`. The bare `runHeadlessTurn` helper remains stateless for embedders and
tests.

Each host also keeps one session authority. In the stateless embedder helper,
the in-memory `ExecutionContract` is captured from the role the session started
under before any automatic phase change, so a BUILD session that hands off to
FUZZ for investigation does not lose the mutation grant it started with: the
subsequent write hands back to BUILD automatically. A human switch (`/fuzz`,
`/build`, `/ask`) widens the contract through the same `Authorize` rule; an
automatic move never does, because the policy only permits a BUILD ↔ FUZZ move
the contract already covers. The persisted task is the durable version of the
same invariant, never a second authority path:

- the live gate still admits every call;
- the contract only widens through a human decision;
- durable hosts restore the contract from the task checkpoint; the stateless
  helper starts a new session contract because it has nowhere to restore one.

---

## 3. Intent

Intent is the semantic capability a request asks for. It is not grammar: a
question can carry execution intent and an imperative can be informational.

| Intent        | Examples                                                         | Handler semantics |
| ------------- | ---------------------------------------------------------------- | ----------------- |
| `READ`        | what is…, why does…, how does…, explain, describe, summarize, compare, what changed… | ASK |
| `EXECUTE`     | implement, fix, modify, refactor, redesign, rework, create, delete, apply, run, change… | BUILD |
| `INVESTIGATE` | reproduce, investigate, trace, explore, diagnose, troubleshoot, stress, probe, try to break, find edge cases, find why/where, analyze how/why, benchmark, test failure modes… | FUZZ |

Intent and completion are different axes. A standalone `INVESTIGATE` request
routes to FUZZ because the work may execute probes, but its completion contract
is informational: the deliverable is a grounded answer, and a successful
command is evidence rather than task completion. Classifying the same request
as an execution objective would let the first successful process satisfy the
contract and withdraw the tool surface while the model is still investigating.
The projector keeps an investigation's executable surface open after a
repository overview for the same reason: one observed fact is not the probe the
user asked for. A staged conditional mutation remains `ObjectiveMutation` under
this rule; only its current phase is informational.

Classification is deterministic and small (`workspace.Classify`): no model, no
embeddings, no intent model. It strips politeness wrappers (including discourse
openers such as “ok,”, “proceed to”, and “go ahead”), splits the request into
its clauses, reads each clause's head, matches a fixed phrase set, and recognises
a mid-clause investigative verb plus “dangerous bugs” as investigative signals.
A bare known build command such as `make` is a shell command, not prose: in ASK
it requires BUILD authority instead of becoming an unexecutable READ turn.

**A question about an operation is not a request for it.** Before a clause can
supply execution or mutation evidence, it must be a clause the user *asked for*.
A clause is *asked* when it continues a question: the request opens with an
interrogative head (`does`, `is`, `why`, `how`, `do`, `whether`, `if`, …), or a
non-imperative clause carries a complement opener ("I want to ask if …"). A
question continues through coordinated and alternative clauses until a new main
clause begins at a comma boundary, so "if the tests fail, fix them" keeps its
imperative while "does this run, or do I run it myself?" stays a question.

The distinction is the difference between vocabulary and effect:

```text
"Does this automatically update GitHub, or do I have to run it manually?"  → READ
"Update this repository on GitHub."                                        → EXECUTE
```

`update`, `run`, `build`, `commit`, and `GitHub` are not authority signals on
their own. A verb only requests an effect in a clause that is not a question.
The same rule governs `workspace.RequestsMutation` (the completion contract) and
the grounding action extractor, so a question is never given a mutation
objective that completion would then demand evidence for.

Rework verbs (`redesign`, `rework`, `revamp`, `restyle`, `redo`, `overhaul`,
`modernize`, `redraw`, `reimplement`, `rearchitect`) head a repository change,
not a description. A follow-up such as “redesign it” after an informational
design turn is therefore a new mutation objective, not another read of the
design. It is a new task under the ordinary new-intent rule; the finished design
task is archived rather than reinterpreted, and completion requires an observed
change and a later check. The classifier never turns a question about a rework
(“should the site be redesigned?”) into the change itself.

Sizing and fit reports become mutation objectives through the same change-frame
rule. A rendered-size outcome (“the game screen is a bit small”, “the content is
being cut off”, “expand the game screen”) pairs with a sizing verb or a passive
requirement frame (“it needs to be expanded and adjusted”, “the screen should
be enlarged”) to classify as a layout mutation with a rendered observation
obligation. The vocabulary names rendered surfaces in singular or plural, the
overflow shorthand (“overflow-x”), and the Han sizing vocabulary (matching as
contiguous text, because Han scripts do not separate words). An anaphoric
sizing clause after a description (“the content is clipped; widen it”) names
the change without turning the semicolon into a universal clause boundary, so
optional guidance (“use them if relevant”) keeps its existing grounding. The
vocabulary alone stays advisory: “the screen looks small in the screenshot”,
“let me know if it’s worth fixing”, and “should the header be expanded?” are
READ, the explanatory idiom “expand on that” is not a resize, and non-English
sizing verbs route as mutation with the existing target grounding rules. A
bare deictic follow-up after such a request (`this project`) resolves to the
mutation contract, so it cannot become a read-only survey whose answer plan
closes the tool surface before the edit.

A flat behavioral failure report is also a mutation objective. A sentence that
names the observed malfunction rather than an imperative verb (“the game hangs
when I hook an old boot”, “the game won’t hang when I hook an old boot instead
of a fish”, “the app stops responding when I open the dialog”) classifies as a
defect repair with a diagnosis obligation and a test-strength outcome, while
the same report inside a question or a read-headed clause (“why does the game
hang”, “explain why it hangs”) stays informational. A bare deictic follow-up
(`in this project`) resolves to that mutation contract instead of reopening a
read-only survey.

A layout mutation's completion is not satisfied by any passing behavioral
check. The contract records the rendered outcomes the request names (`grow`,
`shrink`, `fit`), and the browser geometry evidence must prove each one: a
width/height size assertion (a bound, or measured growth or reduction against
the pre-change observation) for a sizing outcome, and a measured containment
relation for `fit`. The changed intrinsic-size element itself (a canvas, image,
video, iframe, or svg with explicit dimensions) must be measured in the passing
check, with its rendered aspect ratio matching its intrinsic dimensions and its
box inside the viewport; measuring only a surrounding container is not coverage,
and a stretched or horizontally cropped element stays in review. The projection
keeps the task in verification until these measured proofs exist, and an
incomplete structural observation leaves the rendered change as limited
verification rather than proven.

**Ambiguity resolves downward.** A request the classifier cannot place becomes
`READ`, the lowest-authority interpretation, so a misclassification can only
reduce authority. When a request asks to both probe and change ("reproduce and
fix"), the investigative signal wins, because FUZZ is the lower authority.

The list of low-confidence examples the spec calls ambiguous — "Take a look at
this.", "Can you handle this?", "Check this.", "Make this better." — all
classify as `READ`.

A later clause with an explicit, unambiguous read head can strengthen a leading
READ signal. "Check this project and analyze what this project is about?" opens
with the ambiguous verb `check`, so its first clause alone is only a moderate
READ; the later `analyze` clause is the objective's verb and makes the
prediction strong. Strength is still a level, not a score, and a later noun
phrase is deliberately not enough. A later mutation clause still wins as the
objective, so "check this project and create the missing files" remains EXECUTE.

The same later-read rule must not contest an investigative opener. "Investigate
this project and analyze what this project is about?" asks for an investigation
whose deliverable is an explanation; `analyze` describes that answer rather
than opening a rival READ objective. Treating it as a rival made the prediction
both READ and ambiguous, which left an automatic BUILD session in BUILD and
never reached FUZZ. A leading investigative objective therefore owns the turn,
and a later explanatory clause does not downgrade it. The complement still
matters for a single verb: "analyze how this subsystem is connected" and "find
where this behavior comes from" are investigations, while "analyze what this
project is about" remains READ.

A leading investigation is also the current phase of a composite objective.
"Investigate and fix the checkout failure" requires a confirmed switch to FUZZ
when the session is ASK, stays in BUILD when the session already holds BUILD
authority, and hands the later mutation to the authority that permits it; the
leading investigation is not weakened by the later mutation. The reverse order,
"fix it and then try to break it", remains ambiguous because the change is the
leading objective and the investigation may be its verification.

`Classify` returns the intent alone. `ClassifyPrediction` returns it with an
**evidence level**, because routing may want to know how well the request was
placed without inventing a probability:

| Strength    | Meaning                                                              |
| ----------- | -------------------------------------------------------------------- |
| `strong`    | a leading objective matched, and any later clause is read as the next phase rather than as a rival |
| `moderate`  | only a corroborating phrase matched, uncontested                     |
| `ambiguous` | nothing matched (the `READ` fallback), or the signals are contested without a clear leading objective |

A level is not a score. The classifier has no calibrated probability, so
nothing may render one (§9).

---

## 3.9 Automatic handoff budget and plan gate

An automatic BUILD ↔ FUZZ handoff is recorded with a reason code, an expected
exit condition, and a progress-sensitive evidence mark. Two consecutive
automatic handoffs with no new progress are allowed; a third is refused and the
durable task is paused as resumable (`PAUSED`) rather than failed. Repository
changes, verification outcomes, executed observations, and candidate movement
reset the streak; repeated reads do not.

A plan recorded under ASK is approved by the human authority move to BUILD. If
the repository base commit has diverged when BUILD initiates, the plan is
marked stale and the host asks for confirmation before proceeding; the plan
stays advisory either way and never widens authority.

## 4. Transition policy

Capability, not intent-handler equality, decides whether the current workspace
can serve a request. `workspace.AnalyzeRequestWithContext` maps the request to
one of four capabilities using the open task objective, plan state, and bounded
prior-user context; `workspace.AnalyzeRequest` is the context-free form. Plan
operations are classified as `execute_plan`, `edit_plan`, `reference_plan`, or
`discuss_plan`; only execution is a mutation. Verification of an approved plan
keeps BUILD authority instead of bouncing to FUZZ solely on a strong keyword.
Unicode letters are preserved during normalization and common non-English
mutation verbs route as mutation. A plan edit (`change step 2 of the plan`) is a
read-class plan operation that belongs in ASK; from BUILD/FUZZ it raises the
human ASK confirmation instead of asking BUILD to mutate the repository. The
TUI, REPL, and headless paths share this context-aware router seam.

| Capability | Meaning | ASK | FUZZ | BUILD |
| --- | --- | --- | --- | --- |
| `READ` | inspect, search, reason, explain | yes | yes | yes |
| `EXECUTE` | run a process or check | no | yes | yes |
| `INVESTIGATE` | reproduce, probe, experiment | no | yes | yes |
| `MUTATE` | change repository source | no | no | yes |

A staged request (`investigate first; if confirmed, implement the fix`) starts
in `INVESTIGATE`, even when a later clause names a mutation. The mutation
remains in the contract for the branch, but it does not classify the current
turn as a mutation objective.

`workspace.DecideTransition` owns the policy. It is pure and returns one of:

- `stay` — the current workspace can serve the request;
- `automatic` — a cooperative BUILD ↔ FUZZ handoff;
- `confirm` — a human authority-boundary decision.

```text
ACTIVE   REQUEST                         CONTRACT            DECISION
────────────────────────────────────────────────────────────────────────────
ASK      READ / analysis                 any                 stay ASK
ASK      greeting / continuation         any                 stay ASK
ASK      EXECUTE / MUTATE                any                 confirm BUILD
ASK      INVESTIGATE                     any                 confirm FUZZ

BUILD    READ (any)                      any                 stay BUILD
BUILD    EXECUTE / MUTATE                any                 stay BUILD
BUILD    INVESTIGATE (strong/staged)     any                 automatic FUZZ
BUILD    INVESTIGATE (weak/moderate)     any                 stay BUILD

FUZZ     READ (any)                      any                 stay FUZZ
FUZZ     EXECUTE (non-mutating)          any                 stay FUZZ
FUZZ     INVESTIGATE                     any                 stay FUZZ
FUZZ     MUTATE                          mutate authorized   automatic BUILD
FUZZ     MUTATE                          no mutation grant   confirm BUILD
```

The thresholds are deliberate:

- READ needs only the read capability, which BUILD and FUZZ already hold. A
  read or explanation stays under the current execution workspace with
  read-only grounding instead of forcing a transition into ASK; ASK is entered
  only by an explicit `/ask` (or the initial session choice);
- crossing **out of ASK** always requires a human decision, even when the task's
  contract was widened earlier: the ASK boundary is protected, not bypassed by
  a grant;
- BUILD → FUZZ requires a strong investigation signal;
- FUZZ → BUILD is automatic only when the task contract already authorizes
  mutation. A standalone FUZZ task, or a FUZZ phase of a task that was never
  authorized to mutate, asks for BUILD;
- every automatic decision has BUILD and FUZZ as both endpoints. ASK is never
  crossed automatically in either direction.

An automatic or confirmed target is applied only through
`harness.SwitchWorkspace`, which moves the live gate, resolves the target role's
model, and records the transition on the same task. A rejected BUILD/FUZZ → ASK
decision keeps the capable current workspace and runs the turn there. A rejected
ASK → BUILD/FUZZ decision **keeps ASK and continues the turn read-only**: the
prompt is not cancelled or restored, the turn is pinned to ASK, and the agent
answers or proposes a diff in text. Every execution or mutation call in that
turn is returned to the model as a structured `policy_guard` refusal and rendered
as `guarded`, not as an execution failure. No second escalation prompt can appear
inside the same turn.

The automatic handoff predicate is exactly
`workspace.CanAutoTransition(from, to, contract)`: neither endpoint is ASK and
`RequiredCapabilities(to)` is covered by the task's persisted
`ExecutionContract`. `ExecutionContract` stores the immutable `Origin` plus the
authorized `Execute`/`Mutate` capabilities; `AuthorizedCapabilities` derives the
full vocabulary (read is implicit). The same predicate is consulted at the turn
boundary and at the tool boundary, so a BUILD-origin task cycles BUILD → FUZZ →
BUILD without a prompt, while a standalone FUZZ task asks once before mutation is
first granted.

FUZZ is a phase inside an authorized task, not a second mutation grant. When the
task contract already holds `Mutate`, an implementation call under FUZZ is the
contract being used: the handoff runs before admission and moves the live gate to
BUILD, which is the only workspace allowed to write. When the contract does not
hold `Mutate`, the same call gets no handoff; admission returns `guarded`, which
is terminal for that attempt and never a trigger for an upshift. The working tree
is protected in both cases: FUZZ never writes, and the guard is not a prompt
bypass.

The kept-ASK lock is per-turn. It is cleared at the turn boundary (including a
stale completion from a cancelled turn), so the next request is routed normally:
a new mutation asks again, while a continuation the open task owns may restore
the task's persisted role. The status chrome continues to show ASK, so the user
sees the authority in force when the next request is evaluated.

`AnalyzeRequest` treats a command line whose own syntax only observes the
repository (`cat`, `ls`, `grep`, `git status`, `git diff`, `git check-ignore`, …)
as READ, not EXECUTE. That prevents a BUILD/FUZZ handoff offer for work an
inspection already covers. The classification is routing evidence only: the
`bash` tool is still held in ASK by admission, and the native read, ls, glob, and
grep tools perform the inspection.

`workspace.RouteTurn` and its context-aware counterpart
`workspace.RouteRequirement` are the capability guard, not the transition
policy:

```text
ASK   READ                           allowed
ASK   EXECUTE / MUTATE               refused -> BUILD
ASK   INVESTIGATE                    refused -> FUZZ
FUZZ  READ / EXECUTE / INVESTIGATE   allowed
FUZZ  MUTATE                         refused -> BUILD
BUILD READ / EXECUTE / INVESTIGATE   allowed
BUILD MUTATE                         allowed
```

The guard prevents an authority from performing work outside its contract. It
does not force a workspace move when the authority already holds the
capability.

Admission distinguishes three refusal outcomes, and the UI must not collapse
them:

| Outcome | Meaning | Model-facing | TUI |
| --- | --- | --- | --- |
| `guarded` | the live workspace withholds execution or mutation | `policy_guard: workspace=…` directive; no execution | neutral/amber `◈`, protective copy |
| `declined` | the human refused an `APPROVE` call | refusal text, no execution | neutral `◇` |
| `failed` | a permitted call ran and failed | error result | `✗` |

`security.OutcomeGuarded` is terminal like `DENY`, but it is not an execution
failure: nothing ran, so completion does not owe a repair and the transcript
must not render it as one. `DENY` remains for an unknown capability, an
out-of-scope target, or an unresolved authority. The learning checkpoint counts
guarded calls separately (`X decisions · Y guarded · Z failed`).

A **task-local continuation** (`continue`, `verify the fix`, `run the
verification`, …) is not a new capability request. It runs under the active
authority so the open task can finish its persisted contract; the task layer
resolves ownership before workspace prediction or routing. This grants nothing:
the gate still admits each tool, so a continuation under ASK cannot execute
merely because verification was named.

Ownership and routing are different facts. An exact repeat of the task's
objective, or a role change on that objective, is still a continuation of the
same task identity, but the prompt states a capability requirement. It therefore
goes through `workspace.DecideTransition` like a new request: a resumed BUILD
task whose objective is a strong investigation hands off to FUZZ automatically,
and a FUZZ mutation objective hands off to BUILD. Only continuation wording that
carries no capability signal — `continue`, a verification of the task's own
result, or an already-decided handoff — bypasses prediction. A task follow-up
(`fix it`) is predicted for the same reason. This keeps a resumed session from
silently staying in BUILD merely because the task was already open.

Natural verification wording (`check whether the fix worked`, `did it work?`,
`are the tests passing?`) follows the same rule when an execution or mutation
task owns the result. The predicate needs both a check cue and a reference to
existing work; `check the authentication flow` remains a new request. A short
follow-up that refers to the task's own object (`fix it`, `implement the fix and
verify it`) also attaches to the open task. A prompt that names a new subject
(`fix the checkout bug and run tests`) remains a new objective. A terminal task
owns no continuation: repeating `verify the fix` after `PROVEN` reports the
finished state instead of archiving the proof and starting a duplicate task.

### Implementation refinement

An open BUILD mutation objective is an evolving unit of work. Once a turn has
applied a change but has not proven it, the next user message often names only
the delta ("I want to use green and black", "make it green", "make it wider")
and carries no verb the classifier can place. That is a continuation of the
open implementation, not a new informational objective: the delta inherits the
persisted contract and the mutation authority the contract requires. Without
this, the READ fallback rebuilt an informational contract, and the projection
withheld the only tools that could apply the refinement even though the live
workspace was BUILD.

The inheritance is bounded. It applies only when the open contract is a
mutation objective under BUILD and the delta carries no capability signal of
its own. An explicit mutation prompt is a new mutation objective: it stays
under BUILD and keeps the write surface, but it does not impersonate the open
objective. A request that states a read or investigation capability, or an
explicit whole-repository no-mutation limit, remains a new turn and is routed
by the ordinary policy. A whole-change prohibition followed by a request to
understand is a strong READ signal: it stays under the capable BUILD workspace
with read-only grounding, and it never continues the mutation. The task still
owns its evidence and completion requirements; the delta does not create a new
proof or relax a verification requirement.

> **Continuation authority preservation.** A continuation that refines an
> active implementation inherits the current authority. Only a new objective
> that explicitly requires a different capability class moves it.

A rework request such as `redesign it` is still a refinement when the open
contract already owns the object; it remains a new mutation objective when the
open task is informational. The task layer decides attachment from the open
contract and the delta, never from similarity alone.

### Conditional objectives and phase completion

A contract records `ConditionalMutation` when the request stages an
investigation/understanding phase before a conditional future change. `Kind`
remains `ObjectiveMutation` so the change is grounded and judged as a
completion objective when the branch is reached; the marker says the current
phase is not yet that change. The marker does not grant authority: the later
branch still crosses the transition policy, and a FUZZ phase without mutation
authorization asks before BUILD.

A task contract can require a change while the current turn runs under ASK or
FUZZ. The turn cannot perform the change, but it can still produce the
understanding or investigation the task needs first. The projection shape is
built from the phase contract as well, so the model is never asked for evidence
the active authority cannot acquire; an execute-class tool is withheld when the
authority forbids execution. A staged conditional mutation defers its literal
target-state requirement to the change branch, because the investigation phase
must not be reported as a failed read of a target it has not been authorized to
change. Completion therefore judges the phase the active authority can actually
perform:

- a mutation objective under ASK or FUZZ, or an execution objective under ASK,
  is evaluated as an informational phase;
- a substantive, grounded answer completes the phase but **does not** complete
  the task. The task remains `RUNNING` (`ACTIVE`), keeps its identity,
  contract, and evidence, and records no completion proof;
- the next turn under the required authority continues the same task and may
  complete it;
- the phase boundary is not a pass. An empty or deferred answer, an
  unrecovered tool failure, a grounding failure, or an observed mutation
  outside authority still enters review.

A conditional mutation under BUILD follows the same phase rule before the
branch is entered. With no observed change and no prior durable change, the
turn is judged as the investigation answer, not as a failed mutation. Once a
change is observed (or a prior change exists), the full mutation contract
applies: targets, behavioural checks, and a successful verification after the
change.

An execution during the investigation phase runs behind a read-only
authorization, so it is investigation evidence, not a potential mutation that
owes a later verification. Only a definite change, or a write-capable execution
the runtime cannot bound, creates that verification debt. The host journal
bounds it: it pins the source-workspace identity (generated build outputs
excluded) at the successful check and again at run end, so an equal identity
proves a later write-capable probe or rebuild changed no source file, while a
different identity reopens the obligation even when the changed path was
expected.

Phase completion narrows the completion requirement; it does not erase an
explicit request constraint. For a staged conditional objective, `without
changing anything` and `without modifying source code` are scoped to the
investigation phase. That phase runs under ASK or FUZZ, whose gate already
prevented mutation; the wording is not carried as a global `no_mutation` veto
on the later BUILD branch. An unconditional `do not modify anything` remains a
task-global constraint. `do not create a new task` is a continuity instruction,
not a repository `no_creation` limit.

This is why a FUZZ or BUILD investigation of a request that also says "if
confirmed, implement the fix" is not reported as "the request asked for a
repository change but no change was observed": the investigation phase is
complete, and the mutation remains a later, explicitly authorized phase.

---

## 5. Capability guard and turn state

There is no second "handler authority" behind the active workspace. The turn
runs under the live workspace, and `RouteTurn` either admits the request because
the workspace holds the capability or refuses it:

```text
active workspace   — the session's authority; only a switch moves it
turn intent        — the classified request (ephemeral)
turn capability    — READ / EXECUTE / INVESTIGATE / MUTATE
admitted authority — the active workspace for this turn
```

BUILD answering a read request remains BUILD; it does not impersonate ASK. If
the transition policy prefers ASK for a clear human-facing question, it asks
first, and the accepted switch changes the live workspace. If the user declines,
BUILD answers the question because reading is within BUILD's authority.

A turn is a boundary: the next turn is routed from the workspace in force at
that point. No transient handler state is carried back.

### Capability preflight

Authority is a permission, not a guarantee. BUILD may mutate, but only if a
capability that mutates was built. The two facts are separate and the runtime
checks both, in this order:

```text
intent contract   → required capabilities   (contract.RequiredCapabilities)
constructed tools → available operations    (agent.AvailableOperations)
live authority    → permitted operations    (workspace.Workspace.Permits)
approved plan     → executable mutation requirement
                  → ready | capability_unavailable | authority_denied | contract_conflict
```

`workspace.PreflightTurn` answers this before the first model turn. When a
mandatory capability is absent the turn is refused with **zero model turns**: no
provider request, no tool call, no prose explaining the limit. The task is
recorded as BLOCKED with the class `CAPABILITY_UNAVAILABLE`, which is distinct
from a model failure, a verification failure, or a review. A task contract that
says informational while its grounding or an approved plan requires repository
mutation is a `CONTRACT_CONFLICT` and is refused before the model can see a
read-only `mutation=forbidden` surface.

The projection enforces the same invariant on every later request
(`cognition.CapabilityGap` → `agent.ProjectionReport.MissingCapabilities`). A
projection that reports a missing mandatory capability is not sent; the loop
returns `agent.ErrCapabilityUnavailable` before the provider call. That is what
makes "the model discovers it cannot act" unreachable rather than merely
unlikely.

Requirements are derived from the contract, never from the model and never from
a fixed list per workspace:

| Contract | Required capabilities |
| --- | --- |
| informational | read |
| execution | read, command execution |
| mutation | read, the mutation operation the request names (create/modify/delete), command execution when a check is required |
| conditional mutation | read (the investigation phase it starts with) |

Reading is required but not blocking: an answer can be produced from the
conversation, and a repository-scoped answer with no observation is already a
review verdict the evidence layer reports. Mutation and execution are blocking
because without them the requested work cannot happen at all.

Authority and capability are reported separately. A request the live workspace
forbids is `AUTHORITY_DENIED` (`RouteTurn` refuses it, or `PhaseContract`
projects it to its informational phase); a request no constructed capability can
perform is `CAPABILITY_UNAVAILABLE`. Neither is collapsed into `NEEDS_REVIEW`.

---

## 6. Escalation and cooperation

The human boundary is asymmetric:

- **ASK never escalates implicitly.** An executable or investigative request
  under ASK is a confirmation, never a silent move. Declining leaves the
  request unrun because ASK cannot perform it.
- **BUILD ↔ FUZZ cooperate automatically.** BUILD may hand an investigative
  request to FUZZ; FUZZ may hand a repository-change request to BUILD. The
  control plane selects the target, and the owner applies it before the turn.
- **FUZZ still cannot mutate.** The FUZZ → BUILD handoff happens first; the
  per-call gate remains the safety boundary. A finding from FUZZ never grants
  mutation authority inside FUZZ, and a FUZZ session the task contract never
  authorized to mutate must ask before BUILD.
- **BUILD retains mutation authority**, but it is not obliged to mutate an
  investigation it can answer.

The only ways authority changes are:

1. an explicit user switch — `/ask`, `/fuzz`, `/build`, the authority selector
   (`/permissions`, `/mode`), the `--workspace` flag, or a resumed session's
   snapshot;
2. an accepted human-boundary decision;
3. an automatic BUILD ↔ FUZZ decision from `workspace.DecideTransition`,
   whether the request text or a grounded tool call produced it, when the task
   contract already authorizes the target capability.

The agent may propose intent through its request text or through a tool it
calls, but it cannot move authority. The control plane owns the decision, and
only `harness.SwitchWorkspace` performs it.

### Tool-boundary handoff

A staged task changes phase while it runs, and the model's own action is the
signal: a finding artifact is investigation, a change artifact or a call that
actually mutates is mutation. `workspace.ToolCallTransition` classifies the
invocation through `OperationForTool` and applies the ordinary
`DecideTransition` policy before the call executes:

- a finding artifact under BUILD → automatic FUZZ;
- a change or verification artifact, or a call that mutates this invocation
  under FUZZ → automatic BUILD;
- a plan artifact under FUZZ would cross ASK, so it is not automatic and the
  artifact tool refuses it with the allowed kind.

A tool's declared action class is a capability, not a property of the current
call. A shell can mutate, but `ls` does not; the per-invocation classification
is what keeps an inspection in FUZZ instead of escalating it to BUILD. The
shell classifier also treats `cd`/`pushd`/`popd` and read-only `sed`/`sort`
invocations as local inspection, so read-only status checks do not inflate the
sensitive/high-risk approval rate; `sed -i`, `sort -o`, interpreters, and
build/test runners keep their existing classifications and the OS boundary
still decides what may write.

The loop consults the host hook after semantic grounding, so an action the
user's request did not authorize cannot use a handoff to reach a stronger
authority. The host applies the target through `harness.SwitchWorkspace`,
records it on the same task, and the loop re-authorizes the same call under the
new live gate. The trigger differs from a turn-boundary handoff; the decision,
the owner, and the continuity record are the same.

---

## 7. Where authority is enforced

Enforcement is structural, below the UI and above execution:

```text
cmd/ohgo
  workspace.DecideTransition  pure policy: stay | automatic | confirm
    └── TUI/REPL applies the decision
          └── harness.SwitchWorkspace          the single authority move
                └── authorityGate.Set()        live authority for the turn
  task.Controller.RecordAutomaticSwitch /
  RecordWorkspaceSwitch                        continuity record, same task

agent.Loop.execute
  Config.Authorize(call, tool)  the production admission path
    └── securityGate.Evaluate → workspace.Authority.Admit
          └── Workspace.Permits(Operation)
```

- `workspace.Permits` / `workspace.Admit` is the capability decision. An
  unrecognised operation is denied. The loop's production authorizer is
  `Config.Authorize` (`securityGate`); `Config.Admit`/`Config.Approve` remain
  only as the legacy fallback when no authorizer is installed.
- `authorityGate` is the only mutable authority. Because the loop's admission
  hook and the subagent spawner both read the gate at call time, a switch
  applies to anything the turn delegates.
- The `artifact` tool resolves its producer from the live gate on every call,
  not from the workspace active when the tool set was built. A BUILD ↔ FUZZ
  switch therefore changes which kind the existing tool can author; a captured
  origin would attribute a FUZZ finding to BUILD and refuse it.
- A `verification` artifact is a reference to a check the runtime observed, not
  a claim the model may author. The host wires the tool to
  `Loop.VerificationObserved`, which is true only after a successful check that
  follows the last definite change. The tool refuses an unbacked verification
  with the check to run, so a durable "verified" record cannot contradict the
  completion evidence. Recording a `change` before the check is still allowed;
  only the verification claim is gated.
- A refused route never reaches the model: `harness.RouteTurn` is consulted in
  `repl`, in `tui.Program.runTurn`, and in `runOnce` before `Loop.Run`.

### Filesystem scope of a shell command

The workspace is also the task's filesystem scope, not only its mutation scope.
Every dedicated read capability resolves its path argument through the same
containment rule, so `read`, `grep`, `glob`, and the structural tools cannot
reach a sibling, a parent, `$HOME`, or `/`.

A shell command is the one capability whose targets are text, so it is analysed
separately and enforced in three places from one rule
(`tools.OutsideWorkspaceRead`):

- the `bash` tool refuses an outside read target before the process starts;
- `securityGate.Evaluate` denies the same invocation at the authorization
  boundary, so a caller that skips the tool's own guard still cannot grant it;
- the `!` shell escape applies the identical check, so the human path and the
  agent path cannot disagree.

Inline interpreter payloads (`node -e`, `python -c`) are part of the analysis,
but leading `//` and `/*` tokens are source comments or regex literals, not host
paths, and never count as a read of `/`.

The analysis is a target parse, not a string filter: it resolves literal paths
against the command's effective working directory, recognises the utilities
whose positional arguments are files, treats `cd`/`pushd` out of the workspace
as the escape it is, and recurses into `sh -c` payloads. Existing absolute or
`$HOME`-relative literals are refused wherever they appear, which covers a
shell loop whose body the segment parser cannot model. Writes keep their
separate rule: a persistent write outside the workspace and outside the
temporary execution area is refused, while build staging in `TMPDIR` is
ordinary execution. Reads share the staging exemption conditionally: the
operating system's temporary tree is a sandbox for a workspace that lives
elsewhere, but when the workspace itself is rooted there, that tree is its
neighborhood and a sibling directory is a sibling project.

Consequence for the model: an authority denial is final for that target.
Re-issuing the same read through `bash`, `grep`, `find`, or `sed` is refused by
the same boundary, so a refusal cannot become an exploration strategy. A
legitimate cross-workspace task is expressed by opening a session in that
workspace, not by reaching out of this one.

#### Opt-in BUILD write containment

The static target rules above are syntax analysis: they cannot decide what an
opaque interpreter or build tool writes. Read-only authority already has an OS
boundary; writable (BUILD) commands have one only when the user opts in with
the `sandboxIsolation` setting in `settings.json` (default `false`):

```json
{ "sandboxIsolation": true }
```

`cmd/ohgo` copies the setting to `tools.BashTool.SandboxIsolation`, and both the
foreground and background execution paths pass `WriteContainment` to
`sandbox.Command` when the call runs under writable authority. A call under
read-only authority keeps `ReadOnly` regardless of the setting; write
containment never weakens the read-only boundary.

| Platform | Mechanism | Enforcement |
| --- | --- | --- |
| macOS | `sandbox-exec` (SBPL) | `(allow default)` with `(deny file-write*)`, then re-allows `file-write*` under the workspace root and the documented allowances |
| Linux | `bubblewrap` | read-only bind of `/`, then writable binds only for the workspace root and the documented allowances |
| other | none | fails closed with `ErrUnsupported`; the shell command is refused, not run unguarded |

The writable set is deliberately minimal and explicit: the workspace root, the
OS temporary directory, `/tmp`, the user cache directory, and absolute
`GOCACHE`/`GOMODCACHE` paths. Builds keep their temporary and cache writes, but
a write anywhere else (including a sibling project or `$HOME`) fails in the
kernel even when the command is an interpreter one-liner whose target the
static parser cannot see.

Limits, stated as limits:

- it confines **writes**, not reads or network access;
- an interpreter one-liner remains able to write inside the allowed roots,
  including the temporary/cache allowances, so the boundary is the root set
  rather than "the repository only";
- the static `OutsideWorkspaceMutation` / `OutsideWorkspaceRead` checks still
  run first and refuse targets they can name;
- on a platform that cannot enforce it, the command is refused with
  `ErrUnsupported`; there is no unguarded fallback;
- with the setting absent or `false`, BUILD shell behaviour is unchanged.

Prompts are not the boundary. `prompt.WorkspaceContract` tells the model what
its mode means, but deleting it cannot grant a capability: the gate denies the
call regardless.

---

## 8. Session state

The session keeps the active workspace durably; the turn intent is transient
and derived.

```text
session
├── workspace            active authority, persisted (session.SetAuthority)
├── effective model      resolved per workspace role, persisted
└── turn
    ├── intent           classified per request
    ├── capability       READ / EXECUTE / INVESTIGATE / MUTATE
    └── admitted gate    active gate value for the turn
```

The durable task keeps the other half of the authority history:
`Task.ExecutionContract.Origin` and the capabilities a human authorized.
`progress.json` carries it across a resume. The session's live workspace remains
the gate; the task contract is evidence used by the transition policy, not a
second admission path.

`SwitchWorkspace` persists the active workspace, the effective model, and moves
the gate together. An automatic handoff has the same durable effect: the one-shot
path records the target workspace and the model it will actually call before the
loop runs, so a later resume starts from the authority that executed rather than
the default it started with. `RouteTurn` never persists anything.

---

## 9. Truthful state

The UI is a projection, never a router. It consumes the control-plane decision
and renders the facts without conflating them:

```text
activeWorkspace     the session's authority boundary  (persistent)
turn.intent         the classified request            (ephemeral)
turn.capability     what the request needs            (ephemeral)
transitionDecision  stay / automatic / confirm        (ephemeral)
```

A transition is visible because the owner publishes the new workspace and a
notice. A turn refused by the capability guard publishes no workspace change:
it reports the authority it needs and the command that grants it (`this request
needs BUILD authority; switch with /build and resend it`). The refusal happens
before the model is called, so no artificial turn is simulated.

The plain REPL applies automatic BUILD ↔ FUZZ decisions and prints the move.
Read requests stay under the current capable workspace; widening authority
prints the required target and waits for an explicit `/ask`, `/fuzz`, or
`/build`, because the plain REPL has no confirmation surface.

### Canonical lifecycle

```text
idle
  ↓  user: "fix the bug"          (activeWorkspace = ASK)
request analysed: MUTATE, strong
decision: confirm BUILD
  ↓
human accepts
  ↓
SwitchWorkspace -> BUILD        (same session, same task if one is open)
  ↓
turn runs under BUILD
  ↓
idle: BUILD
```

```text
idle
  ↓  user: "reproduce the failure" (activeWorkspace = BUILD)
request analysed: INVESTIGATE, strong
decision: automatic FUZZ
  ↓
SwitchWorkspace -> FUZZ          (same session/task, recorded handoff)
  ↓
turn runs under FUZZ             (execute, no mutation)
  ↓
idle: FUZZ
```

```text
idle
  ↓  user: "fix the checkout bug" (activeWorkspace = ASK)
request analysed: MUTATE
decision: confirm BUILD
  ↓
human keeps ASK (Esc / Keep ASK)
  ↓
turn stays ASK, pinned read-only; composer cleared
  ↓
model answers or proposes a diff; execution calls return policy_guard
  ↓
idle: ASK
```

> The UI must never represent an automatic handoff as an implicit silent
> authority change: the target, reason, and new workspace are published.

A staged task that changes phase mid-turn follows the same shape, triggered by
its tool call instead of a new request:

```text
BUILD, investigating
  ↓  model: artifact(kind=finding)
ToolCallTransition: INVESTIGATE / FUZZ
decision: automatic FUZZ
  ↓
SwitchWorkspace -> FUZZ          (same session/task, recorded handoff)
  ↓
artifact executes under FUZZ
  ↓
model: write checkout.go
ToolCallTransition: MUTATE / BUILD
decision: automatic BUILD
  ↓
SwitchWorkspace -> BUILD
  ↓
write executes under BUILD
```

The model sees the same kind of target/reason notice, and the task timeline
records both moves as APPLIED handoffs on one task identity.

---

## 10. Decisions and the decision surface

The control plane produces one `workspace.TransitionDecision` per request:

```text
request text
  -> workspace.AnalyzeRequest      capability + evidence + staged phase
  -> workspace.DecideTransition    stay | automatic | confirm
  -> TUI apply / render             owner seam or confirmation dialog
  -> SwitchWorkspace                the one authority move
  -> RouteTurn -> Loop.Run          unchanged enforcement
```

```text
tool call
  -> semantic grounding            never widen an unrequested action
  -> workspace.ToolCallTransition  capability the call itself needs
  -> workspace.DecideTransition    automatic only on BUILD <-> FUZZ
  -> SwitchWorkspace               the same owner, same task record
  -> re-authorize the same call    under the new live gate
```

`AnalyzeRequest` and `DecideTransition` are pure. `WorkspaceHooks.Predict` is
side-effect-free by contract, unlike `PrepareTurn`, which installs the turn's
handler. Only an automatic decision or an accepted confirmation reaches
`harness.SwitchWorkspace` — the same owner `/ask`, `/fuzz`, and `/build` use.

### Automatic: BUILD ↔ FUZZ

The TUI applies an automatic decision before starting the turn:

```text
BUILD -> FUZZ   "investigation / reproduction"
FUZZ  -> BUILD  "repository change"
```

The switch is recorded on the existing task handoff as `APPLIED`, with
`ApprovedBy = control-plane` and the measured workspace state. The next turn
consumes that record and continues the same task identity. An unrelated new
objective does not inherit the old contract merely because the switch was
automatic; the ordinary new-intent boundary detaches the old task.

### Confirm: an authority boundary

A confirmation uses the existing typed transition dialog:

```text
Switch to BUILD?

This request needs a repository change; BUILD is the only mutation authority.

[ Keep ASK ]   [ BUILD ]
Enter to confirm · Esc keeps ASK
```

The highlight opens on **keep current**, and left/right move it without wrapping,
so a stray Enter never changes authority. **Enter** confirms; **Esc** declines.
Declining a widening confirmation from ASK keeps ASK and runs the turn under
read-only authority, so the model can answer or propose diffs without mutation.
Declining a widening confirmation from a standalone FUZZ task restores the
request without running it, because the current authority cannot perform it.
**Ctrl+C** abandons the pending turn and keeps the typed prompt. Each choice
carries its workspace's own semantic accent; no percentage is ever shown.

While the dialog is open the composer is hidden and key handling is captured, so
no turn — and therefore no provider request, tool, or mutation — can start. The
decision is cleared on accept, reject, cancel, turn completion, cancellation,
history replacement, an explicit workspace change, or a clear.

The plain REPL has no confirmation surface. BUILD ↔ FUZZ moves automatically,
and read requests stay under the current capable workspace. Widening authority
prints the required target and asks for an explicit `/ask`, `/fuzz`, or `/build`;
the user resends the request. It never runs a human-boundary request under the
wrong authority.

### What an approval approves

A widening confirmation is a decision about the request that triggered it, and
the record says so. When that request states its own executable objective, the
handoff carries it as `ApprovedObjective` alongside the task objective it
started under:

```text
ASK   "what is this project?"                     informational task
user  "ok, convert this project to Next.js"       mutation objective
      -> handoff { from: ask, to: build,
                   objective:         "what is this project?",
                   approvedObjective: "ok, convert this project to Next.js" }
human approves
BUILD turn runs the approved objective's contract
```

The applied transition re-scopes the task to the objective the approving turn
carries. Identity, carried context, and observed evidence survive — they
describe the repository, not the question — while the completion contract and
its declared requirements belong to the approved objective.

Adoption is decided by the approval's lifecycle, not by comparing prose. The
recorded objective is the approving request's own text; the turn's contract may
be derived from a prepared form of it, because a long prompt is compressed before
the model sees it. What is authoritative is that a human approved moving
authority for the turn that follows the decision — that turn's contract is the
one to run. A handoff that recorded no new objective preserves the task's
objective and still requires an exact match, so an unrelated prompt conflicts
with the open task instead of inheriting it.

A request that states no executable objective (a question, an acknowledgement,
`do it`) approves nothing new and leaves the task's objective in force.

Without this, a BUILD turn runs the previous informational contract: the task
shape permits reading only, the model is offered no mutation or execution
capability, and an execution request is answered with a manual plan. The
capability preflight is not a substitute for this rule — the runtime did have the
capability; the contract selected for the turn did not ask for it.

## 11. Tests

The invariants are behavioural: they assert that a call never executes, not
that a classifier returned a string.

| Invariant | Test |
| --------- | ---- |
| A — ASK cannot escalate to BUILD | `cmd/ohgo.TestAskRefusesExecutionWithoutCallingTheModel` |
| B — ASK cannot escalate to FUZZ | `cmd/ohgo.TestAskRefusesInvestigation` |
| C — BUILD may read and investigate | `cmd/ohgo.TestBuildExecutesExplicitMutation`, `workspace.TestRouteTurnTransitionMatrix` |
| D — BUILD analysis does not force mutation | `tui.TestBuildAnalysisConfirmsAskBoundary` |
| E — a FUZZ finding does not authorize mutation | `cmd/ohgo.TestFuzzFindingDoesNotAuthorizeMutation` |
| F — mutation requires BUILD; a standalone FUZZ task confirms | `cmd/ohgo.TestFuzzMutationNeedsBuildAuthority`, `workspace.TestDecideTransitionMatrix` |
| A BUILD-authorized task may use BUILD ↔ FUZZ without a prompt | `workspace.TestFuzzMutationRequiresTaskMutationAuthority`, `cmd/ohgo.TestTurnTransitionUsesTaskMutationAuthority` |
| Origin is persistent, not the current role | `task.TestTaskOriginSurvivesAutomaticRoleChangeAndResume` |
| Only a human authorization widens the contract | `task.TestApprovedWideningKeepsOriginAndAddsAuthority`, `task.TestExplicitNarrowingPreservesGrantedAuthority`, `task.TestExplicitFuzzChoiceDoesNotGrantMutation` |
| A widened ASK task still confirms leaving ASK | `workspace.TestWidenedAskTaskStillConfirmsLeavingAsk` |
| Legacy checkpoints derive a conservative contract | `task.TestLegacyCheckpointDerivesContractFromTheRestoredRole` |
| G — routing never changes authority | `workspace.TestRouteTurnNeverChangesTheActiveWorkspace`, `cmd/ohgo.TestRouteTurnKeepsBuildAuthority` |
| H — authority is runtime-enforced, not prompt-enforced | `cmd/ohgo.TestAuthorityIsEnforcedWithoutPromptInstructions` |
| Classifier contract | `workspace.TestClassifyReadsCapabilityNotGrammar`, `TestClassifyFallsBackToTheLowerAuthority` |
| Investigation survives an explanatory clause | `workspace.TestInvestigativeObjectiveSurvivesAnExplanatoryClause`, `cmd/ohgo.TestTurnTransitionRoutesInvestigativeAnalysisToFuzz`, `tui.TestInvestigativeRequestAutomaticallyStartsInFuzz` |
| Explanation does not widen to investigation | `workspace.TestExplanatoryRequestsStayAsk` |
| Composite investigation keeps BUILD when it starts there | `workspace.TestLeadingInvestigationWithLaterMutationStaysInBuild` |
| Explicit BUILD choice is not reclassified | `tui.TestAmbiguousWorkspaceChoiceRunsOnlyAfterHumanSelection`, `tui.TestExplicitBuildChoiceRunsInvestigationWithoutDowngrade` |
| UI consults the router | `tui.TestRunTurnRefusesBlockedIntentBeforeTheModel`, `tui.TestRunTurnProjectsTheSelectedWorkspace` |
| UI never moves the workspace | `tui.TestRunTurnProjectsTheSelectedWorkspace`, `tui.TestRenderShowsTheSelectedWorkspaceDuringSupportingReads` |
| Transient proposal state is cleared | `tui.TestStaleProposalCannotSurviveALifecycleEvent`, `tui.TestNewSessionDropsStandingProposal` |
| A resumed task's repeated objective is routed | `tui.TestRepeatedInvestigationObjectiveRoutesOpenBuildTaskToFuzz` |
| Task continuation keeps the active authority | `workspace.TestRouteTurnKeepsTaskContinuationInTheActiveWorkspace`, `workspace.TestVerificationContinuationIsAboutExistingWork`, `cmd/ohgo.TestTurnTransitionDoesNotAskWorkspaceForTaskContinuation`, `tui.TestVerificationContinuationRunsUnderBuildAndProves`, `tui.TestVerificationQuestionContinuationKeepsTaskIdentityAndProves`, `tui.TestOpenFuzzTaskContinueStaysInFuzz`, `tui.TestLifecycleUnderstandInvestigateImplementThenVerify` |
| An implementation refinement keeps BUILD mutation | `tui.TestContinuationAuthorityPreservationKeepsBuildMutationAuthority`, `tui.TestTaskTurnDecisionNamesImplementationRefinement` |
| An explicit mutation remains BUILD without inheriting the task | `tui.TestExplicitMutationRefinementStaysBuildWithANewContract` |
| An explicit no-mutation request does not inherit the implementation | `tui.TestImplementationRefinementStopsAtAnExplicitNoMutationRequest`, `workspace.TestWholeChangeProhibitionWithReadRequestNarrowsToAsk`, `workspace.TestBuildIntentContractRecognizesAContractedNoMutationLimit`, `contract.TestNoMutationRequestedRecognizesWholeChangeLimits`, `cognition.TestBuildShapeHonorsAContractedNoMutationLimit` |
| Investigation yields from an open implementation | `tui.TestImplementationRefinementYieldsToInvestigation` |
| Lower authority completes a phase, not the task | `workspace.TestPhaseContractDefersObjectivesTheAuthorityCannotPerform`, `tui.TestFuzzInvestigationPhaseOfMutationTaskStaysActive`, `tui.TestFuzzInvestigationPhaseContinuesIntoBuildSameTask`, `tui.TestFuzzInvestigationPhaseRejectsADeferredPlan`, `tui.TestLifecycleUnderstandInvestigateImplementThenVerify` |
| Continuation grants no authority | `tui.TestVerificationContinuationUnderAskCannotExecute` |
| Failed verification stays unproven | `tui.TestFailingVerificationContinuationDoesNotProve` |
| Proven objectives terminate | `tui.TestProvenTaskRejectsRedundantContinuation` |
| Effective authority is bounded | `workspace.TestRouteKeepsSelectedWorkspaceAndRefusesOnlyEscalation`, `cmd/ohgo.TestRefusedRouteLeavesAuthorityUntouched` |
| Cross-workspace scenario | `cmd/ohgo.TestCrossWorkspaceSessionKeepsAuthority` |
| Classifier evidence levels | `workspace.TestClassifyPredictionReportsStrength`, `TestClassifyPredictionMarksContestedPredictionsAmbiguous` |
| Policy matrix | `workspace.TestDecideTransitionMatrix`, `workspace.TestTransitionDecisionIsDataOnly` |
| Automatic only on the execution side | `workspace.TestDecideTransitionMatrix`, `cmd/ohgo.TestWideningFromAskIsOnlyAHandoff` |
| Prediction moves nothing | `cmd/ohgo.TestTurnTransitionPredictsWithoutMovingAuthority` |
| Acceptance uses the owner | `tui.TestAcceptedProposalSwitchesThroughTheOwner`, `cmd/ohgo.TestAcceptedTransitionUsesTheAuthoritativeSwitch` |
| Rejection cannot escalate | `tui.TestRejectedWorkspaceMoveCancelsTheTurn`, `TestEscRejectsWithoutSwitching`, `cmd/ohgo.TestRejectedTransitionLeavesAuthorityUntouched` |
| No execution while pending | `tui.TestProposalBlocksTheTurnUntilDecided`, `TestAcceptedSwitchFailureDoesNotRunTheTurn` |
| Same session across a switch | `cmd/ohgo.TestTransitionKeepsTheSameSession` |
| Ephemeral proposal state | `tui.TestStaleProposalCannotSurviveALifecycleEvent`, `TestProposalNavigationClampsAtTheEnds` |
| No fabricated confidence | `cmd/ohgo.TestTurnTransitionCarriesNoProbability`, `tui.TestTransitionPromptRendersTheDecision` |
| Automatic BUILD <-> FUZZ cooperation | `tui.TestHandoffThroughTurnEntrypointPreservesTaskAndAuthority`, `TestBuildToFuzzTransitionPreservesImplementationContext`, `TestRepeatedHandoffsPreserveContextsAndWorkspace` |
| Tool-boundary phase handoff | `workspace.TestToolCallTransitionRoutesCapabilityBoundary`, `workspace.TestToolCallTransitionKeepsReadOnlyShellInFuzz`, `agent.TestWorkspaceHandoffRunsBeforeAdmission`, `agent.TestWorkspaceHandoffCannotGroundAnUngroundedMutation`, `tui.TestToolBoundaryHandoffRoundTripKeepsOneTask` |
| ASK boundary confirmation | `tui.TestBuildStrongQuestionConfirmsAskBoundary`, `TestBuildAnalysisConfirmsAskBoundary`, `TestAskMutationRequiresBuildConfirmation`, `cmd/ohgo.TestWideningFromAskIsOnlyAHandoff` |
| Later read clause strengthens READ | `workspace.TestProjectAnalysisPromptRoutesToAsk`, `workspace.TestAmbiguousReadVerbStaysInACapableWorkspace` |
| Staged conditional workflow | `workspace.TestConditionalWorkflowRequiresAStagedInvestigation`, `tui.TestConditionalWorkflowStartsInvestigatingThenContinuesIntoBuild` |
| Conditional completion is phase-aware | `agent.TestConditionalMutationCompletesInvestigationWithoutAChange`, `tui.TestBuildConditionalInvestigationStaysActiveWithoutMutation` |
| A failed check resolves after correction | `agent.TestEvaluateCompletionResolvesAFailedVerificationAfterCorrection` |
| A verification artifact needs an observed check | `agent.TestLoopTracksVerificationAfterTheLastDefiniteChange`, `tools.TestArtifactVerificationRequiresAnObservedCheck`, `cmd/ohgo.TestArtifactToolFollowsTheLiveWorkspace` |
| Model specialization survives a switch | `cmd/ohgo.TestSwitchWorkspaceRebindsTheRoleModel` |
| Capability preflight blocks before the model runs | `workspace.TestPreflightBlocksMutationWithoutMutationCapability`, `workspace.TestPreflightBlocksExecutionWithoutExecutionCapability`, `tui.TestBuildMutationIsBlockedBeforeTheModelWithoutMutationCapability`, `agent.TestMissingCapabilityStopsBeforeTheModelTurn` |
| Capability and authority are different verdicts | `workspace.TestPreflightDistinguishesAuthorityFromCapability` |
| A performable objective still reaches the model | `tui.TestBuildMutationReachesTheModelWhenTheCapabilityExists`, `agent.TestReadyProjectionStillReachesTheModel`, `workspace.TestPreflightReadyWhenTheSurfaceCanPerformTheObjective` |
| Requirements are minimal and contract-derived | `contract.TestMutationContractRequiresReadMutateAndExecute`, `contract.TestInformationalContractRequiresReadOnly`, `contract.TestUndirectedMutationIsSatisfiedByEitherWriteOrPatch`, `contract.TestReadRequirementDoesNotBlock`, `contract.TestUnmetCapabilitiesReportsTheBlockingGap` |
| A deferred phase is not a capability gap | `workspace.TestPreflightAcceptsDeferredPhaseUnderLowerAuthority` |
| A withheld proposal is a capability rejection, not a failure | `agent.TestWithheldToolProposalIsACapabilityRejection` |
| An approval covers the turn it was granted for | `task.TestApprovedHandoffAdoptsTheApprovedObjective`, `task.TestApprovedHandoffAdoptsTheContractOfTheTurnThatFollowsIt`, `task.TestHandoffWithoutAnApprovedObjectiveDoesNotAdoptAnotherObjective`, `tui.TestHumanApprovedHandoffRunsTheApprovedObjective`, `tui.TestHumanApprovalCoversTheTurnThatFollowsIt`, `tui.TestApprovedTransitionObjectiveOnlyTakesExecutableRequests`, `tui.TestPendingHandoffWithoutApprovedObjectiveKeepsTheTaskContract` |
| A rework follow-up is a mutation objective | `workspace.TestClassifyTreatsReworkAsRepositoryChange`, `cognition.TestBuildShapeAllowsMutationForAReworkObjectiveInBuild`, `tui.TestRedesignFollowUpStartsANewMutationTaskAndCannotProveFromDesignWork` |
| A question about a rework stays informational | `workspace.TestClassifyKeepsReworkQuestionsInformational` |
| A rework under ASK is refused before the model | `tui.TestRedesignUnderAskIsRefusedBeforeTheModel` |
| A change artifact is not an observed mutation | `agent.TestChangeArtifactIsNotAnObservedMutation` |
| Completed todos are not objective proof | `task.TestCompletedTodosDoNotProveAMutationObjective` |
| A new task starts with an empty plan | `task.TestNewTaskDoesNotInheritThePreviousTodoPlan`, `tools.TestTodoResetClearsTheSessionPlan` |
| Resuming a task clears the previous plan | `task.TestResumeTaskClearsThePreviousSessionPlan` |

Run the full suite:

```sh
go build ./...
go vet ./...
gofmt -l .
go test ./...
go test -race ./...
```

---

## 12. Non-goals

This model deliberately does **not** introduce:

- a general intent engine, planner, or multi-agent router;
- a second execution engine or an agent clone;
- per-request model switching beyond the existing workspace role binding;
- automatic escalation across ASK (only BUILD <-> FUZZ cooperate automatically);
- a calibrated confidence score (evidence levels only);
- an interactive transition prompt in the plain REPL;
- a new session, task file, or persistence layer for a workspace move.

The design is a small classifier, an explicit transition policy, and a runtime
gate. It optimises for predictable behaviour, not maximum autonomy.
