# Task Continuity

> **Scope:** the durable, role-independent task context introduced by Phase 1,
> the controlled role handoff introduced by Phase 2, and the progression,
> lineage, recovery, and evidence-backed completion introduced by Phase 3.
> **Canonical topology:** [`OHGO_ARCHITECTURE_MAP.md`](OHGO_ARCHITECTURE_MAP.md).
> **Permanent rules:** [`OHGO_ARCHITECTURE_RULES.md`](../migration/OHGO_ARCHITECTURE_RULES.md).
> **State ownership:** [`STATE_AND_PERSISTENCE.md`](STATE_AND_PERSISTENCE.md).

A task is what the user is trying to accomplish. It is not a conversation, a
turn, a tool call, or the active role. `internal/continuity/task` owns task
identity, lifecycle, shared context, evidence, facts, hypotheses, questions, and
the per-role execution contexts associated with one task.

```text
One Objective. Continuous Context. Multiple Execution Authorities.
One Verifiable Outcome.
```

Task continuity records state. It never executes, grants authority, changes a
workspace, completes a task, or promotes model output into verified fact.

---

## 1. Ownership

| Fact | Source of truth | Persisted by | Projected by |
| --- | --- | --- | --- |
| Task identity and lifecycle | `task.Task` | `progress.json` | `task.md`, TUI task block |
| Measured per-task token usage | `task.Task.Usage` | `progress.json` | TUI task block, `/task` history |
| Completion contract and pre-run snapshot | `task.Task.Contract` / `.Snapshot` | `progress.json` | `task.md`, TUI task block |
| Task execution authority (origin + authorized capabilities) | `task.Task.ExecutionContract` | `progress.json` (`executionContract`) | `task.md` Meta, transition policy input |
| Turn authority (role a continuation runs under) | `task.Task.TurnRole` | never (derived from `executionContract` + `activeRole`) | turn boundary, live gate, TUI chrome |
| Verified facts, hypotheses, evidence, questions | `task.Task.Context` | `progress.json` (`context`) | `task.ContextFor` |
| Role-specific execution context | `task.Task.Context.Roles` | `progress.json` (`context.roles`) | `task.ContextFor` |
| ASK-authored plan and deviations | `task.Task.Plan` | `progress.json` (`plan`) | `task.ContextFor` (BUILD only), timeline |
| Role handoff and its disposition | `task.Task.Handoff` | `progress.json` (`handoff`) | `task.ContextFor`, TUI transition card |
| Task progression timeline | `task.Task.Timeline` | `progress.json` (`timeline`) | `task.ContextFor`, `/task timeline` |
| Completion proof | `task.Task.Completion` | `progress.json` (`completion`) | `task.ObjectiveState`, `/task status` |
| Review-boundary target hashes | `task.Task.SourceHashes` | `progress.json` (`sourceHashes`) | `/task resume` source revalidation, recovery notice |
| Recovery classification | `task.Store.Load` | never (derived) | task block, `/task status` |
| Continuation checkpoint | durable evidence + task contract | never (derived) | context resume directive |
| Transition policy | `workspace.DecideTransition` | never (derived) | TUI decision card |
| Detached tasks | `task.Store` archive | `.ohgo/tasks/<id>.json` | `/task list`, `/task history`, `/task show`, `/task resume` |
| Completion verdict | `agent.Evaluate*Completion` | `task.Status` + proof | TUI verdict |

The task checkpoint is **project-local**, not session-local:

```text
<project>/.ohgo/progress.json   authoritative task checkpoint
<project>/.ohgo/task.md         lossy human/model projection (never authority)
<project>/.ohgo/tasks/<id>.json detached task archive
```

A session is one conversation (`sessions.db`). A task is one objective that may
survive a session, an interruption, a restart, and a role change. A role change
never by itself recreates the task: the same objective continues. An automatic
BUILD ↔ FUZZ handoff is recorded as an applied control-plane transition, so the
same task and evidence continue. A new session keeps the task durably
resumable but starts with no active task: startup moves any live project
checkpoint into the detached archive instead of projecting it as the new
session's current task. A submitted prompt with the same normalized objective
and contract may attach the matching resumable task; a different or ambiguous
prompt starts fresh, and older work remains available through `/task list` and
`/task resume`. A turn that ends `NEEDS_REVIEW` or `PAUSED` parks its task at
that boundary: the durable checkpoint is not the session's active task, so the
next unrelated prompt starts fresh and cannot inherit the review directive.
The task remains resumable and is listed. A resumable task whose lifecycle is
`NEEDS_REVIEW` is not silently reattached by repeating its objective: the
review ended that attempt without progress, so the repeat starts a new task and
says so, while the reviewed task stays explicitly resumable. A correction is
different: the parked task is the result the user is reacting to, so a
corrective continuation (`fix it`, `still broken`, an implementation
refinement, a repeated execution) attaches to it before any archived task is
considered. The parked identity is session-local; after a restart, an exact
repeat or continuation still requires `/task resume`. A continuation word with
no live and no parked task attaches only when exactly one resumable task
matches. With several matching candidates the turn is refused with an
explanation of why it did not run automatically and a picker whose default row
starts a new task with the pending prompt; the other rows name each matching
task, and choosing one resumes it and runs the prompt. The user neither types
`/new` nor re-enters the prompt, and Esc restores the prompt to the composer.
A prompt that is a complete action objective on its own — an execution
objective, or a mutation objective that names a bounded target — starts a new
task instead of being trapped by stale resumable tasks that share follow-up
wording; those tasks stay resumable and `/task list` and `/task resume` remain
available. A trailing urgency or courtesy word (`fix it now`, `continue
please`) is not part of the continuation vocabulary: it is trimmed before the
match, so the same request cannot become a new task merely because the user
added "now".
`/retry` is explicit and resumes the review or pause task parked by the
preceding turn. `/new` marks a hard boundary for the first prompt in its new
session, so even an exact repeat starts a new task without deleting older work.
The task layer resolves ownership before workspace prediction or routing. A
terminal task owns no continuation: a repeated verification prompt reports the
finished state instead of replacing the proof with a duplicate task. A terminal
task is archived through
the same detach path before the new objective starts, so its objective,
evidence, proof, and timeline remain inspectable through `/task history`
rather than being overwritten by the replacement checkpoint.

### 1.1 Continuation semantics

The distinctions are explicit; no single prompt word decides more than one of
them.

| Situation | What happens |
| --- | --- |
| `/new` | the live task is detached (archived, resumable), and the first prompt in the new session starts a fresh task even if its wording matches an older objective; history remains available |
| a prompt that names a new subject | the live task is detached (archived, resumable) and a new task starts under the live role; no objective, evidence, proof, role, or budget is inherited. A substantive quantified UI addition ("add 3 social icons to the contact section") is a mutation with a bounded rendered scope, not an unclassified delta, so a paused task cannot absorb it as an implementation refinement |
| explicit continuation (`continue`, `carry on`) on a non-terminal live task | the same task and objective continue; its persisted authority is restored (2.1) and its evidence, budget, and timeline are reused. A bare continuation does not silently re-enter a task parked at a closed boundary (`projection.answer_boundary`, an accepted-plan closure, or the failed-action circuit breaker); it names `/task resume <id>` instead. Explicit `/task resume` clears stale boundary evidence, re-validates the recorded target hashes against the live workspace, reports drift, and re-arms the allowed tool surface for the active phase. A verification review remains continuable |
| verification wording on an execution or mutation task (`check whether the fix worked`) | the same task continues at its verification boundary; an informational task does not acquire a result it never had |
| a short follow-up to the task's own object (`fix it`, `implement the fix`) | the same task continues; the follow-up does not replace the task's completion contract with a targetless one. The previous change is superseded by a rework boundary, so a new change is required before completion |
| a user report that contradicts a recorded verification (`it does not move`, `still broken`, `the layout is not centered`) | the same task records an explicit `VerificationConflict`; the next action is behavioral investigation, and duplicate BUILD mutation is withheld until a behavioral check answers it. The report also opens a rework boundary, so resolving the conflict does not make the old change complete the request |
| a corrective continuation after `NEEDS_REVIEW` or `PAUSED` | the task parked at that boundary owns the prompt when the wording names its result; an unrelated objective still starts fresh. The correction preserves the task identity, contract, snapshot, and evidence, and records the rework boundary above |
| a bare depth request on an open informational task (`more info`, `tell me more`, `go deeper`) | the same task continues with its evidence and subject; the request adds depth instead of archiving the task and starting an empty one that repeats the investigation. A request that names a subject (`more info about the auth flow`) is a new objective |
| the same objective submitted again while the task is open | the same task continues only when the prompt states the objective or the role changed; otherwise it is routed as a new request |
| the same objective submitted again after the task finished | a new invocation: the terminal task is archived with its proof and a new task identity starts |
| exact same normalized objective and contract with no live task, task not in review | the matching resumable task attaches because of the submitted intent; an ambiguous or merely related prompt does not |
| exact same objective with no live task and a `NEEDS_REVIEW` archive | a new task starts; a review parked by the current session names the reviewed task, while a cross-session archive stays resumable through `/task list` without startup notice noise. Retrying an archived review remains `/task resume` or `/retry` |
| continuation wording with no live task, no parked task, and exactly one resumable task | the one resumable task attaches; with several candidates the turn is refused with an explanation and a picker that directly starts a new task with the pending prompt or resumes a chosen match, never a guess and never a targetless stub task |
| an execution or bounded mutation request with several resumable tasks sharing follow-up wording | a new task starts from the prompt's own contract; the matching resumable tasks stay available through `/task list` and `/task resume` |
| a turn ending `NEEDS_REVIEW` or `PAUSED` | the task is parked: no active task owns the next prompt, but the durable task remains resumable and listed |

The session's workspace is the authority for the session. It is never evidence
that an open task may run under it; 2.1 restores the task's contract before the
model is asked. A merely related prompt does not re-attach archived work. The
parked task is the exception, because it is the boundary the user just saw; a
prompt that names a new subject still starts a new task. Outside that boundary,
the only implicit archived-task match is the same normalized objective with the
same contract kind; a `NEEDS_REVIEW` result is excluded because repeating a
reviewed objective is a retry decision, and vague continuation wording still
requires `/task resume`.

### 1.2 Rework boundaries

A review or pause is not completion. When a correction asks for new work on the
result, the task layer records a `cognition.ReworkBoundary` in the durable
evidence ledger:

- the change recorded before the boundary answered an earlier request and no
  longer completes the current one;
- a change (or, for an execution objective, a live runtime observation or
  completed command) after the boundary supersedes it and restores the ordinary
  mutation/verification flow;
- the boundary is state, not authority: the task's persisted contract still
  gates every call, and a read-only contract cannot gain mutation from a
  correction.

The correction also strengthens the task's completion boundary with the
strongest observation it names. A rendered-layout correction therefore requires
a behavioral (live rendered) observation, not a static build or source check;
a state report that names no modality keeps the task's existing boundary. A
bare rework with no named observation adds no requirement beyond the task's own
contract. The rework boundary is persisted with the evidence state, so a
restart cannot resurrect the superseded change as completion evidence.

An implementation delta belongs to the objective already in progress. When the
open contract is a mutation objective under BUILD and the next prompt carries no
capability signal of its own ("use green and black", "make it green", "make the
buttons bigger"), the task layer attaches the turn to the same contract and
projection shape. The delta cannot relax the verification requirement, and it
never grants BUILD to a task that is reading or investigating. An explicit
mutation prompt is a new mutation objective: it keeps BUILD and the write
surface, but does not inherit the open contract. A read question, an
investigation request, or an explicit whole-repository no-mutation limit also
remains a new objective and is routed by the ordinary authority policy. This
keeps a change and the check that follows it in one trajectory instead of
rebuilding an informational contract from the refinement's surface wording.

**One writer:** `task.Store` writes the live checkpoint and the archive. The
controller derives the checkpoint's context copy from the in-memory task, so a
caller cannot persist a second, divergent representation.

---

## 2. Canonical task state

`Task` carries the stable identity, original objective, lifecycle status,
constraints, coarse phase, execution guidance (todos), next action, creation and
update times, the completion contract, and `SharedContext`. It also carries
`ActiveRole`, the execution role it last ran under; that is continuity
metadata, and only §2.1 turns it into the restore target, always bounded by
the persisted contract. `ExecutionContract` records the authority the task was
created under and the capabilities a human authorized: the origin never
changes, and the capability flags only widen. It is evidence for the transition
policy and the turn-boundary restore, never a second gate.

`SharedContext` is additive to the checkpoint and carries its own schema
version. It contains:

- **Facts** — statements supported by current evidence.
- **Hypotheses** — proposals and their dispositions.
- **Evidence** — task-linked references to observations.
- **Roles** — ASK, FUZZ, and BUILD execution contexts.
- **Questions** — outstanding and answered questions.

The lifecycle vocabulary (`PENDING`, `RUNNING`, `PAUSED`, `NEEDS_REVIEW`,
`COMPLETED`, `FAILED`, `CANCELLED`) is unchanged. Context never sets a status:
a passing test, a recorded fact, or a confirmed hypothesis does not complete the
objective. Completion remains the `agent` evaluator's evidence-backed verdict.

Operator-facing resolution is derived, never model-authored: `RESOLVED` for a
proven completion, `PARTIAL_WITH_GAPS` for a completed-limited result or a
review whose work exists but a check is skipped/unverified or an environment
blocker/quarantined side artifact remains, and `UNRESOLVED` for a closed answer
boundary or real blocker. `Task.Resolution()` and `RunConclusion.Resolution()`
are the single classifiers; a bare `continue` is refused only for a deadlocked
closed boundary, not for ordinary verification gaps.

Every review boundary also carries a structured pause handoff as a 3-tuple:
`verified_artifacts` (the changed paths and passing checks the run actually
observed), `missing_proof_reason` (classified as `flake` for a timing-sensitive
observation whose live target state changed between failed attempts,
`capability_gap` when the runtime lacked a required runner or capability
(for example no browser or a blocked environment), `contract_issue` for a
prerequisite, authority, or requirement gap, or `incomplete_call` for a
streamed tool call whose arguments never completed), and
`minimal_resume_selector` (the smallest command that resumes the parked task).
`agent.ClassifyPause` is the single classifier, derived from the durable
conclusion and the observed turns rather than prose; the review footer card and
`RunConclusion.Pause` project it, and the experience layer tags the same cause
on the evidence-gap incident so timing flakes are counted apart from true
contract gaps.

A timing flake at the verification boundary is not hard-locked immediately: the
projection first enters a scoped quarantine (see `ARCHITECTURE.md`,
"Exploration and verification each have a semantic turn budget") that withholds the
side-effecting mutation surface while offering read-only probes for a bounded
budget. The 3-tuple handoff is emitted when that budget is spent and the stall
escalates to the review boundary, so the recorded pause still names the same
`flake` cause, the artifacts observed before and during the window, and the
minimal resume selector.

When a review-boundary target drifts outside ohgo, the operator can restore
the automatic mutation-failure snapshot with `/restore` (explicit confirmation;
a pre-restore backup of the overwritten state is retained). Restoring does not
rewrite task state: `/task resume` remains the step that re-validates the
review hashes and re-arms the allowed tool surface.

`Task.Timeline` is a bounded, additive index of meaningful events. Each event
carries a sequence number, time, kind, role, resulting status, a bounded
summary, and references. It never stores a tool payload, a conversation
message, or a second copy of a fact. When the bound is reached, the creation
event and the newest events are retained and the sequence gap reports how many
were dropped. `Task.Completion` is the durable proof for a COMPLETED task:
the evaluator verdict, the observed check summaries, the evidence references,
and whether an informational answer was produced.

### 2.1 Turn authority

A task's subject is not its authority. `Task.ExecutionContract` records the
authority the task was created under and the capabilities a human has granted;
`Task.ActiveRole` records the role it last ran under. `Task.TurnRole` combines
them into the role a continuation must run under:

```text
TurnRole = ActiveRole          when the contract authorizes that role
         = strongest role the contract grants   otherwise
         = unresolved                            when neither exists
```

The turn boundary applies that role through the workspace owner before the
model is asked, so the live gate, the recorded role, the session snapshot, and
the model-visible authority are one fact. A new session's default BUILD, a
restored session's workspace, a different model, and permission to read are not
grants for an open task, and a granted capability is not lost because the
session came back narrower. An explicit per-turn workspace choice and a pending
approved handoff are human decisions and take precedence; the handoff's
approval widens the contract when `Begin` applies it.

`Controller.Begin` refuses a live role the contract never authorized
(`ErrAuthorityConflict`) rather than recording it, and `Store.Load` repairs a
checkpoint whose recorded role contradicts its contract, reporting the repair
as `RECONSTRUCTED`. Both directions of the rule are enforced: an informational
FUZZ task cannot resume as BUILD, and an interrupted BUILD task is not silently
downgraded to FUZZ.

---

## 3. Epistemic invariants

### Facts

A fact is created only by `RecordFact` or by confirming a hypothesis. Both
require at least one **current**, usable evidence record:

- `validity = current`
- `outcome = observed` or `supporting`
- `kind` is one of tool, command, runtime, test, benchmark, source, artifact,
  reproduction, external, or human

A model assertion, a repeated assertion in another role, a hypothesis, and an
inconclusive result cannot satisfy that requirement. A fact whose only support
is invalidated becomes `invalidated`; it is retained, not deleted.

Recording is a host/control-plane API. Phase 1 exposes no model tool that
creates evidence, promotes a fact, confirms a hypothesis, or edits role context.
A capability could propose a hypothesis in a later phase, but it cannot certify
its own claim.

### Hypotheses

A hypothesis starts `active`. It may become `confirmed`, `rejected`,
`superseded`, or `invalidated`. Confirmation requires evidence and records the
confirming role and time. It also creates a fact that names its source
hypothesis, so confirmed knowledge is structurally distinguishable from a
direct observation.

Rejection keeps the reason and the resolving role. Supersession keeps both
records. Contradictory evidence never rewrites a fact: the evidence names the
claim it contradicts, and assembly marks the fact `DISPUTED`.

### Evidence

Evidence stores an identity, owning task, kind, originating role, source,
optional artifact reference, bounded summary, outcome, validity, optional
digest, contradiction targets, and timestamp. It is a reference, not a copied
tool payload. `DedupKey` collapses a repeated observation of the same result.

Outcomes:

| Outcome | Meaning | Can support a fact? |
| --- | --- | --- |
| `observed` | direct observation | yes |
| `supporting` | evidence offered for a claim | yes |
| `contradicting` | evidence against a named claim | no |
| `inconclusive` | incomplete or unusable result | no |

Validity is separate: a current result can later be `superseded` or `invalid`
without rewriting what was observed.

A passing test proves that the recorded test passed under its recorded
conditions. It does not prove the user's objective was achieved. Verification
evidence also carries a class: `STATIC` for a build, static analysis, or source
assertion, `TEST` for a test run, `BEHAVIORAL` for a live HTTP/browser
observation, `MOTION` for a sampled animation timeline or a verified static
element (animation absence), `LOOP` for a measured
motion cycle, `COVERAGE` for a measured cycle whose sampled phases also filled
the viewport, and `PERFORMANCE` for timing or resource cost. The completion
contract records the class the request's stated outcome requires, and the
durable evidence record carries the class the check observed. Only a class at
least that strong satisfies the requirement; `PERFORMANCE` is a separate
property with no producing capability, so a contract that requires it ends in
review rather than accepting motion or geometry evidence. The answer gate and
completion use the same class-aware audit. Verification evidence also carries
a target identity: browser selectors, a URL path, or a command, together with
the claim's thresholds. A stated
rendered or runtime defect must be observed failing on one target before the
first change and observed recovering on that same target after it; a stronger
check on a healthy sibling cannot substitute. A changed tolerance or geometry bound is a different
proposition, not a recovery. A named component the request excludes cannot be
the recovery either; its target identity is a negative constraint. A visual fix
with a reference must enumerate animated candidates, scope the arbitration to
the structural role of the first reference-bound candidate, observe every
candidate in that scope on the defect check before the first change, and bind
the unique failing candidate id to that reference. No failing candidate means no defect was
reproduced; multiple failing candidates are ambiguous. A recovery that names
no candidate, or a candidate that does not match the observed target and any
named subject, is a review boundary. A
test/command defect is bound
the same way when the run actually observed a failing check; a green suite is
not treated as a reproduction because it may mean the defect is untested. Multiple distinct targets failing before the change is
reported as ambiguous. An additive behavioral request ("add smooth motion
effects") carries the same causal shape even though nothing is broken: the same
target must be observed lacking the requested behavior before the first change
and exhibiting it afterwards. A passing check alone cannot distinguish the
addition from an effect that already existed, so it is a review boundary. The
runtime withholds the mutation surface until that baseline exists; a baseline
observed after the change is too late to attribute the addition. The durable projection records the target and whether
the record is a diagnosis or a baseline, so a resumed task cannot lose the
causal link. A live runtime record separately
proves a runtime execution objective, but it does not turn a static assertion
into a behavioral check. A rendered-text browser check proves the content the
page rendered, not motion or performance.

A user report that observed behavior contradicts a recorded verification is
recorded as a contradiction against the verification-backed fact. The
controller also records an open `VerificationConflict` in the cognition
evidence, so the projection asks for behavioral verification and withholds
mutation. A behavioral check resolves the conflict as `PASS` or `FAIL` and
invalidates only the contradiction record; the original verification remains
in history. If the user report is confirmed by a failure, the ordinary repair
surface reopens. A provider failure during that work remains a resumable
review with the completed turns and evidence intact.

`cognition.EvidenceState` remains the observation owner; task evidence is the
durable, task-linked reference index. Phase 1 does not copy the payload from one
into the other. At a checkpoint boundary the controller projects each material
observation into task evidence with a bounded summary, provenance, and a
`cognition:<item>` artifact reference; the value itself stays in the evidence
state. Transient output is skipped.

A successful verification observation also creates an evidence-backed fact that
states the recorded check passed under its recorded conditions. It never says
the objective is achieved. A diagnostic, a derived inference, and a conflicting
observation are recorded as `inconclusive` and can never support a fact.
Mutations and command runs are evidence and role progress, not facts.

There is deliberately no runtime signal for a model-authored hypothesis, an open
question, or a role strategy: Phase 1 has no model-facing context tool, and
deriving them from prose would manufacture context. The host may record them
through the controller API when it has a trustworthy source; the gap is
documented rather than filled with an inference.

---

## 4. Role execution context

Each role owns one `RoleContext` inside the shared task:

| Role | Context fields |
| --- | --- |
| ASK | reasoning continuity, references to read-only facts |
| FUZZ | investigation strategy, references to exploratory hypotheses, reproduction progress, experiment/benchmark references |
| BUILD | implementation plan, mutation scope, verification progress, patch references |

Role contexts are isolated: updating one role never overwrites another. They
reference shared facts and hypotheses by ID instead of duplicating them. Only the
active role's context is assembled into the model briefing.

At each checkpoint the host populates the executing role's context from material
observations: ASK gets inspected read references and read-only artifact
references; FUZZ gets command, reproduction, verification, external, and
diagnostic progress plus experiment references; BUILD gets mutation and
verification progress, observed mutation scope, patch references, and its open
todo labels as its plan. A todo is a model proposal, so it is plan context, never
a fact. Semantic reasoning, strategy, and hypotheses still require a host write;
they are not inferred from model prose.

A todo *phase* is an optional label for a group of tasks. It is deliberately
unrelated to the runtime's ASK/FUZZ/BUILD phase, which is authority state owned
by the control plane and never restated by the model. The todo tool owns its
grouping: an omitted phase uses the single existing group, the unique group that
contains the named task, or a default group on `init`. Multiple groups still
require an explicit choice, and none of this can grant authority or completion.

A new task starts with an empty session plan. The todo tool is a session-scoped
owner, so the controller asks it to clear at the new-task boundary before the
new checkpoint can snapshot it; the previous task keeps its own todo snapshot in
its archive. Resuming a different task clears the plan that belonged to the
task being left behind; the resumed task keeps its own checkpoint snapshot. This
keeps a finished plan from being read as, or imported into, the next objective's
progress.

**A role context is not authority.** A BUILD plan or mutation scope in the
record does not permit a write; a FUZZ strategy does not grant execution; an ASK
fact does not grant a read. The workspace gate and the security gate remain the
only authority paths. Storing role context never moves authority; Phase 2 adds a
separate, host-approved handoff record for that (section 8).

---

## 5. Context assembly

`task.ContextFor(task, role, lastAction)` is deterministic for the same
authoritative task state, role, and last action. It assembles, in priority
order:

1. objective and lifecycle status;
2. a resume directive derived from durable evidence when the turn continues a
   paused, reviewable, or already-changed task;
3. a continuity warning when context is missing, repaired, or unavailable;
4. the active authority label;
5. the current handoff (roles, disposition, carried counts) when one exists;
6. constraints, todos, current step, next action, and last action;
7. active verified facts (with evidence references and disputes);
8. hypotheses and dispositions;
9. open questions;
10. the active role's execution context;
11. current evidence references;
12. legacy unclassified notes, explicitly labelled as unverified.

Bounds are fixed: 6000 characters and 1500 estimated tokens, reusing
`internal/tokens`. Selection is by relevance under the budget, not by a fixed
recency window: disputed facts and facts the active role references come first,
then the remaining active facts in record order, so an older verified fact is
not dropped merely because a newer one exists. Evidence is current-only;
invalid and superseded records cannot displace the records that still apply.
The active role's section has a reserved share, so a full shared-knowledge
briefing cannot push it out. A section that exceeds the budget reports the
number of omitted items instead of pretending to be complete.

The resume directive is derived at the turn boundary, not persisted as a second
copy. It names the newest durable change and whether a usable check followed
it. When the change is still unverified, the directive tells the continuation
to resume at post-change verification and not to repeat the change or completed
discovery. A review reason is included only while the change it describes is
still unverified; a resolved review is history, not current orientation. The
same directive is why a continuation cannot silently become a fresh planning
cycle merely because the model starts a new run.

The review boundary also persists a bounded claim list. When a review came from
the deterministic answer audits, `NeedsReview` stores the machine-readable
issues (code, category, claim, requirement, action — at most
`MaxReviewIssues`) beside the flat reason. General answer-level issues have no
category and stay in the reason. The task context projects the list as one
repair line per claim through the same formatter the model's correction
directive uses, so a resumed turn repairs the named claims instead of
re-auditing the answer from scratch. The newest review owns the list.

Role context never includes another role's plan, scope, strategy, or notes.

Assembly exposes incomplete continuity rather than fabricating it:

- no resolved role → `Authority: unresolved`;
- no checkpoint while `task.md` exists → a continuity warning;
- unreadable checkpoint → a continuity warning and no structured context;
- repaired records → a warning naming the repair count;
- unsupported context version → the task loads, the context is refused, and the
  reason is reported.

The model cannot change authoritative state by generating a context
representation. It receives text; only an explicit controller write changes the
checkpoint.

### 5.1 Compaction

Compaction is a context *projection*, not a new task state. It never writes the
checkpoint, never changes authority, and never changes completion. The
authoritative sources stay exactly as they were:

```text
Tier 0  live authority            workspace policy / security gate
Tier 1  durable task state        task.ContextFor blocks + cognition evidence
Tier 2  recent working set        the trailing valid cut of the conversation
Tier 3  addressable history       recall archive, referenced by id
```

The agent loop measures the projected next request, not just the conversation:
stored messages, system blocks, tool definitions, the durable projection, the
expected output, and a safety margin. The resulting `NORMAL`/`MONITOR`/
`PREPARE`/`COMPACT`/`CRITICAL` band decides whether to rewrite. The
`MaxContextTokens` cap (default 131,072 tokens, overridable in settings) bounds
the derived threshold so a million-token model still compacts accepted
evidence on a bounded working set instead of carrying the full transcript. The
compaction projection includes the accepted `EvidenceState` summaries even when
the task checkpoint supplies its own orientation blocks, so compacted history
keeps status, provenance, and coordinates instead of replaying raw diffs and
grep payloads. The trigger is
`agent.CompactWith`, which applies these levels in order:

1. deterministic deduplication of repeated observations and size-bound tool
   payloads, archiving the originals;
2. a state-first rebuild from `agent.ContextProjection` (control-plane
   authority, objective, completion, and durable orientation blocks) plus a
   bounded recent suffix;
3. semantic summarization only when no valid projection exists.

A projection is validated before use; a candidate that changes authority,
objective, or completion is refused and the previous context is retained. The
semantic summary is narrative only: it is never a state source, so a hypothesis
cannot become a fact and a failed check cannot become a pass through
compaction. No summary-of-summary chain exists — each rewrite reconstructs from
authoritative state.

The loop bounds overflow rewrites per run. If the rebuilt request is still
projected over the window after the configured attempts, it returns
`agent.ErrContextOverflow` instead of sending an impossible request or claiming
completion. Proactive evidence compaction below the window does not consume
that overflow allowance, so a long turn can compact accepted evidence more
than once. After a run, hosts rebase persisted history from `Loop.Context()`
(the host-projected conversation after any rewrite) rather than replaying the
pre-run request; otherwise the next turn would resurrect the summarized
context.

Three guards keep a rewrite from being attempted where it cannot help. A turn
with no compactable prefix (`selectCut` finds no earlier turn) sends the
request unchanged when it fits, instead of reporting a failed compaction for an
empty history. A rewrite that runs but cannot shrink the history
(`agent.ErrCompactionIneffective`) is likewise not fatal while the request
still fits: the pressure is then the fixed per-request cost, not the
conversation, so the request is sent and the next turn re-decides. Only an
actual window overflow is fatal. And when the fixed per-request cost — system
prompt, tool schemas, durable task state — plus the output reserve cannot fit
the window at all, the loop returns `agent.ErrStaticOverhead` with the measured
components and the window, because no history rewrite can remove bytes that
are sent on every request. A local provider whose window is caller-allocated may first
raise that window through the host's `AdaptWindow` seam (Ollama `num_ctx`),
within the model's ceiling; a hosted model's window is the provider's, so the
seam declines. Replaced tool output is archived under stable ids (`E1`, `E2`, …)
and the model may retrieve one with the read-only `recall` tool.

`/compact` runs the same path manually: the Program supplies the authoritative
projection, `MeasureRequest` supplies the pressure, and `agent.CompactWith`
performs the rebuild. While it runs, the one activity line says
"compacting context"; the terminal notice reports measured before/after
estimated tokens and names only the categories the structured outcome actually
preserved. The internal pressure band is not shown. Semantic summarization is
the fallback only when no valid projection exists; that outcome is labeled
"reduced continuity" rather than claiming durable state was preserved. A
failure leaves the task state and working conversation unchanged.

---

## 6. Persistence and compatibility

`ProgressVersion` is **16**. Version 2 added the persisted completion contract,
pre-run target snapshot, and review reason; version 3 is a **downgrade
barrier**, not a shape change; version 4 adds `executionContract` (origin and
human-authorized capabilities) and is also a downgrade barrier, because a
version-3 reader would erase it on its next write and silently turn a
BUILD-authorized task into an ASK-only one; version 5 adds the contract's
required observation class and the class each verification record observed, and
is a downgrade barrier because a version-4 reader would ignore both and could
certify a static build as proof that a page moves or loops; version 6 adds the
`COVERAGE` class (a complete cycle whose sampled phases also filled the viewport)
and is a downgrade barrier because a version-5 reader would treat the unknown
observation as empty. Version 7 adds target identity to verification and
diagnosis evidence and the contract's diagnosis requirement; a version-6 reader
would ignore and erase them, so it is a downgrade barrier. A version-7 reader
reconciles a version-4 through version-6 contract from its persisted objective
on load, treats an unclassified verification as static, and treats a legacy
record with no target as unable to prove a same-target recovery. Version 8
adds the reference artifact and enumerated candidate id to the durable binding
and completion proof; a version-7 reader would drop both on its next write, so
it is a downgrade barrier. Version 9 adds the `VISUAL` observation and class;
a version-8 reader would read the unknown class as static, so an appearance
requirement could be satisfied by a build. A version-9 reader reconciles an
older contract from its persisted objective; an appearance request that only
asking for the result stays advisory, while an explicit visual-verification
request adds the required class. Versions 10–12 add the bounded ASK plan,
plan-execution state, handoff evidence, and plan revision identity; each is a
downgrade barrier. Version 13 adds the contract's `plannedFiles`, so a version-12
reader cannot silently erase the progress coordinates that keep a multi-file
plan in `StageAct` until implementation is complete. Version 14 adds the
verification tier vocabulary. Version 15 adds the minimal `RuntimeCheckpoint`
(changed files, executed verification commands, active resource leases, open
proof gaps); a version-14 reader would erase it on its next write, so the
downgrade barrier is required. Version 16 adds `RunConclusion.FinalEvidence`
(HTTP statuses, exit codes, structured console errors, the actual diff
summary, and detected oracle-fit diffs with their detection basis captured
before a conclusion); a version-15 reader would erase it on its next write,
so the barrier moves again. Structured context is an additive,
self-versioned subdocument (`ContextVersion = 2`, adding the bounded predecessor finding), and `activeRole`, `handoff`,
`timeline`, and `completion` are additive optional fields.

A version-4 reader derives a conservative contract from the restored role for a
version-1–3 checkpoint. That migration preserves the authority the task was
running under, but it cannot recover an origin the file never stored; the
derived origin is therefore legacy provenance, not a claim about the original
grant.

A version-6 reader also repairs a version-4 or version-5 contract: the stated
outcome's required observation is re-derived from the persisted objective and
appended without removing the recorded checks. That can strengthen a `LOOP`
requirement to `COVERAGE` for a gap request; it never weakens one. A
verification record with no class is read as the conservative static class, so
it cannot satisfy a modality the older checkpoint never recorded.

The exact read/write boundary:

| Writer / reader | Result |
| --- | --- |
| New binary reads a version-1 or version-2 checkpoint | Supported. Missing fields are zero values; a completed task with no proof reports `COMPLETED_UNPROVEN`. |
| New binary reads a version-2 checkpoint that carries timeline and proof | Supported; both are restored. |
| Version-2 binary reads a version-3 checkpoint | Refused with `ErrCheckpointVersion`. It never reaches a rewrite. |
| Version-3 binary reads a version-4 checkpoint | Refused with `ErrCheckpointVersion`; it cannot erase the execution contract. |
| Version-4 binary reads a version-5 checkpoint | Refused with `ErrCheckpointVersion`; it cannot ignore the required observation and certify a weaker check as proof. |
| Version-5 binary reads a version-6 checkpoint | Refused with `ErrCheckpointVersion`; it cannot treat the unknown `COVERAGE` observation as empty and certify any check. |
| Version-6 binary reads a version-7 checkpoint | Refused with `ErrCheckpointVersion`; it cannot erase the target identity and diagnosis that bind a repair to the component observed failing. |
| Version-7 binary reads a version-8 checkpoint | Refused with `ErrCheckpointVersion`; it cannot erase the reference artifact and enumerated candidate id that bind a repair to the user's reference. |
| Version-14 binary reads a version-15 checkpoint | Refused with `ErrCheckpointVersion`; it cannot erase the minimal runtime checkpoint (active leases and open proof gaps). |
| Version-15 binary reads a version-16 checkpoint | Refused with `ErrCheckpointVersion`; it cannot erase the final evidence pass attached to the durable conclusion. |
| Version-2 binary writes a checkpoint | Only possible for a version-2 file; it cannot load a version-3 file, so it cannot erase the Phase 3 fields. |
| New binary reads a checkpoint written by a version-2 binary | Supported. If that write happened before Phase 3, the timeline and proof are absent and the completion reports `COMPLETED_UNPROVEN`. |
| New binary reads a version-1–3 checkpoint | Supported; the execution contract is derived conservatively from the restored role. |
| New binary reads a version-4 through version-6 checkpoint | Supported; the observation requirement is repaired (and strengthened to `COVERAGE` when the objective names a gap in a moving row), the diagnosis requirement is derived from a stated defect, and an unclassified verification is treated as static. |

Compatibility is therefore **read-old, refuse-newer**: an older reader may read
older checkpoints, but it must refuse a newer checkpoint rather than silently
rewriting it. `encoding/json` does not preserve unknown fields, so a version
bump is the only reliable protection available in this architecture; there is
no sidecar and no preservation framework.

Further persistence rules:

- a newer reader refuses a `context.version` it does not understand, keeps the
  task, and reports the problem;
- missing context means "not recorded", not "corrupt";
- a malformed context is sanitized on load: invalid records are dropped or
  marked invalidated, valid records are retained, and the repair count is
  surfaced;
- duplicate role contexts are detected across the whole collection, not just
  against the previous record;
- a dangling supersession pointer is cleared, and a repaired confirmed
  hypothesis whose support vanished receives the same invalidation resolution
  as the live path;
- the sanitized context is validated before it is returned; a context that
  still cannot validate is dropped with a warning rather than left in a state
  that would make every later write fail;
- an invalid context is rejected before write, and writes remain atomic
  (temp-then-rename);
- the checkpoint is written first and the projection second. The checkpoint is
  the commit point, so a returned write error means the authoritative transition
  did not land and the controller restores the prior in-memory task. A failed
  checkpoint also leaves `task.md` at its prior state, so the human artifact
  cannot announce a status or proof the checkpoint never committed. A projection
  failure after a committed checkpoint is not a rollback signal; the next
  checkpoint rewrites the projection from the authoritative task.
  `Controller.CompleteWithEvidence` uses the same rollback, which is what makes
  a failed completion resumable instead of falsely published.

`task.md` remains a projection. It does not carry the structured context,
timeline, or proof, so `progress.json` outranks it always. Detached tasks
archive the full task and progress, including context, evidence state, audit,
timeline, and completion proof.

---

## 7. Phase boundary

Implemented in Phase 1:

- stable task identity independent of session and role, including a role change
  on the same objective;
- shared, authoritative task context;
- verified facts and hypotheses with explicit lifecycles;
- task-linked evidence with contradictions and invalidation;
- host projection of material runtime observations into task evidence,
  verification facts, and role-specific progress;
- isolated ASK/FUZZ/BUILD execution contexts;
- persistence and recovery;
- deterministic, bounded, role-scoped context assembly.

Implemented in Phase 2 (handoff):

- a controlled widening transition from ASK or FUZZ to the role the request
  needs, approved by the human through the existing decision surface;
- a durable, bounded handoff record in `progress.json` that preserves identity,
  shared references, source-role progress, and measured workspace state;
- role restoration in both directions, including BUILD → FUZZ and repeated
  transitions;
- interrupted and failed transitions that leave the last valid role and task
  state recoverable and report the outcome truthfully.

Implemented in Phase 3 (progression and outcome):

- a bounded durable timeline of creation, checkpoints, findings,
  hypothesis/evidence dispositions, role transitions and approvals, detach and
  resume, verification, completion, and failure;
- evidence and artifact lineage derived from the authoritative records, with
  proposed, executed, observed, verified, uncertain, invalidated, and
  superseded states kept distinct;
- recovery classification that distinguishes an intact checkpoint, a
  reconstruction with named missing information, a state requiring a human
  decision, and an unrecoverable load;
- an evidence-backed completion proof and an objective-state projection
  (`ACTIVE`, `INTERRUPTED`, `NEEDS_REVIEW`, `BLOCKED`, `PROVEN`,
  `COMPLETED_LIMITED_VERIFICATION`, `COMPLETED_UNPROVEN`, `CANCELLED`);
- read-only `/task status`, `/task timeline`, and `/task lineage` views and a
  bounded progression section in the task briefing.

Not implemented:

- automatic role switching, parallel role instances, or agent cloning;
- a general workflow orchestration framework or a second approval system;
- cross-role execution orchestration;
- model-facing tools that create evidence, promote a claim, edit role context,
  or request a handoff; the host classifies the request and the human decides;
- a new task database, knowledge graph, memory subsystem, or completion rule;
- a general project-management dashboard, event-sourcing framework, or second
  verification engine.

### Workstream status

| Phase | Status | Acceptance evidence |
| --- | --- | --- |
| Phase 1 — shared task context | Complete | identity, role-scoped context, projection, restart tests |
| Phase 2 — bidirectional role transition | Complete | handoff proposal/approval/application, crash reconciliation, recovery tests |
| Phase 3 — timeline, recovery, verifiable outcome | Complete | bounded timeline, derived lineage, recovery classification, atomic completion proof, production mutation test |

The Phase 3 correction pass resolved the final audit's blocker and high
findings: completion is atomic with its checkpoint, execution objectives require
a projected execution observation, downgrade writes are refused by the version
barrier, and the real production mutation path is covered end to end.

### Final domain distinctions

| Concept | Owner and responsibility |
| --- | --- |
| Task | `internal/continuity/task`; durable project-scoped unit of work |
| Session | `internal/continuity/session`; conversation and interaction continuity |
| Role | `internal/control/workspace`; current execution authority |
| Contract | `internal/control/contract`; objective, target, and completion requirements |
| Context | `task.SharedContext`; role-scoped working information |
| Evidence | `cognition` observations projected as `task.EvidenceRecord`; what supports or challenges a claim |
| Timeline | `task.Timeline`; bounded lifecycle and audit index |
| Lineage | derived by `task.Lineage`; relationships between claims, evidence, and artifacts |
| Recovery | derived by `task.recoveryReport`; classification of restored integrity |
| Completion proof | `task.CompletionProof`; durable evidence that the contract's deterministic requirements were satisfied |

### Verification and acceptance evidence

The final pass executed, in this repository:

```text
gofmt -l .        # empty
go build ./...
go vet ./...
golangci-lint run ./...   # 0 issues
go test -count=1 ./...
go test -race ./internal/continuity/task/ ./internal/tui/
```

The production acceptance test is
`internal/tui/phase3_acceptance_test.go::TestPhase3ProductionMutationCompletionThroughRuntime`.
It drives the real turn entrypoint with the real write and bash tools against a
temporary Go module, observes the mutation and verification through the
projection, asserts `PROVEN` only after the whole path succeeds, and restores
the task with the same identity and a valid proof. The controller-level
regressions live in `internal/continuity/task/phase3_corrections_test.go`.

---

## 8. Handoff (Phase 2)

### 8.0 Plan and handoff extensions (checkpoint version 12)

`Task.Plan` is bounded ASK-authored metadata produced by a structured plan
artifact. The artifact tool requires the structured plan object for kind=plan
(goal plus a file-map entry or verification check); an incomplete plan is
refused so BUILD receives a usable file map and verification contract rather
than a bare title. The ASK contract limits inspection to what the file map and
verification need and asks the model to stop surveying after recording the
plan. At the informational answer boundary the ASK plan artifact or FUZZ finding
artifact remains offered for one boundary turn until a successful workspace
artifact record exists, so evidence closure does not hide the requested plan or
finding step. A human authority move to BUILD approves the plan, including the
pending-handoff path applied at the next turn boundary, and converts the task's
persisted completion contract to an executable mutation contract derived from
the plan goal. An informational planning contract therefore cannot leave BUILD
read-only after approval. BUILD receives the plan as bounded context, with an
explicit execute-the-plan directive; the plan itself never grants authority or
completes the objective. A plan-execution prompt ("ok, let's do this with the
plan laid out", "use the plan", "ok, let's do it", "do it" with an owned plan)
is routed as `execute_plan`: from ASK it raises the human BUILD confirmation,
and from FUZZ it moves to BUILD through the ordinary policy instead of leaving
the prompt in a read-only workspace. Plan reference, discussion, and editing
are distinct read intents; "use the plan as reference only, don't build yet",
"explain the plan", and "change step 2 of the plan" never become repository
mutations. Approving execution records the plan's `ExecutionObjective` and
converts the task contract to the executable plan contract; the planned task's
objective is preserved instead of being re-scoped to the deictic sentence. A
base-commit divergence marks the plan `stale` and requires a second confirmation
before the BUILD move proceeds. File changes outside the plan's file map and
invariant drops mark the plan `drifted`, enter `NEEDS_REVIEW`, name the deviation
in the review reason, and block completion until settled. The verification
contract is rendered in its own bounded block with an explicit truncation
marker; it is not silently cut with the goal and file map. Plan events
(`plan_approved`, `plan_drifted`, `plan_superseded`, `plan_revised`,
`plan_stale`) belong to `Task.Timeline`, not `ledger.jsonl`.

The artifact capability resolves the live session at call time, so the
onboarding wizard's loop still has `artifact` before its session row exists and
`/sessions` switches cannot redirect a plan into the previous session.

A completed ASK planning task remains terminal; an explicit plan-execution
prompt creates the next BUILD task with a copy of the recorded plan, its
execution objective, and the executable mutation contract. The predecessor
stays archived, and an unrelated next objective does not inherit the plan.

A plan revision keeps the existing plan ID and increments `Plan.Revision`; an
identical-ID artifact replaces the plan content, resets status to draft, clears
`ExecutionObjective`/approval time and deviations, and resets the executable
plan completion contract to a draft-plan informational contract. The human
BUILD execution grant stays in `ExecutionContract`; re-approval is required
before execution. The artifact tool accepts an optional `id` for plan revisions;
omitting it creates a new plan identity that supersedes the old one. Plan
operation prompts (`execute_plan`, `edit_plan`, `reference_plan`,
`discuss_plan`) attach to the open plan task instead of detaching it. A plan
edit reopens the plan through `ReopenPlanForEdit` before the model runs and
routes non-ASK workspaces through the human ASK confirmation. The ASK context
exposes the draft/approved plan with its ID and revision so an edit can target
the same identity.

Recovery parity: when an approved human handoff is reconciled after restart and
the restored live role already equals its BUILD target, `ReconcileRecoveredHandoff`
approves the plan and installs the same executable contract as
`applyApprovedHandoff`. Recovery still marks the handoff consumed and never
starts a turn.

A bare deictic follow-up such as `this project` resolves against the immediately
preceding user request when that request carried actionable mutation or
execution work. The resolved contract keeps the prior actionable objective;
the same current text with its own question or action is never replaced. This
prevents a follow-up from becoming an informational read-only task after the
model asked for the referent. Contract conflicts between an approved executable
plan and an informational task contract are rejected at capability preflight
before a model request is sent.

A completed FUZZ investigation whose recorded verdict is `BUG` carries its
bounded conclusion finding into the immediate mutation follow-up (`ok, fix it`)
as `Context.Carryover`. The carryover names the source task, role, verdict, and
finding, is rendered as a `Carried FUZZ findings` block only to BUILD, and
survives checkpoint restore. The new task keeps its own identity, evidence
ledger, and completion contract; the carryover is target context, never proof
or authority, and unrelated prompt text does not receive it.

A bare mutation follow-up (`ok, fix it`, `fix it`) names no outcome of its own,
so its contract requires at least a test-strength verification observation. A
static parse, build, or file-existence check cannot prove it and leaves the
task in `NEEDS_REVIEW` instead of reporting it verified. The floor applies when
a new task is created; a correction of an existing reviewed task preserves that
task's own contract and evidence.

`Task.Handoff` additionally carries a reason code (`repro_needed`,
`root_cause_found`, `verify_patch`), an expected-exit condition, the evidence
mark used by the automatic-handoff bounce budget, handoff-safe source progress
notes, and artifact references. Two consecutive automatic BUILD ↔ FUZZ handoffs
without new progress are allowed; a third is refused with `ErrHandoffBudget`,
the task is paused as resumable, and the authority does not move. The evidence
mark is progress-sensitive: repository changes, verification outcomes, executed
observations, and target-candidate movement reset the streak; repeated file
reads and unchanged observations do not.

`/task prune [keep]` explicitly removes terminal archives beyond the retained
newest count. It never removes non-terminal resumable tasks.

### 8.1 Ownership

A role transition spans four existing owners and adds no package:

| Concern | Owner |
| --- | --- |
| Whether authority may move and where | `workspace.DecideTransition` (policy) |
| The durable transition record | `task.Handoff` in `progress.json` |
| The human decision and its presentation | `internal/tui` decision surface |
| The actual authority move | `harness.SwitchWorkspace` (the existing seam) |

`workspace.DecideTransition` classifies each request as `stay`, an automatic
BUILD ↔ FUZZ handoff, or a human confirmation for widening authority. Read
requests stay under the current capable workspace with read-only grounding. It
never changes authority by being computed; the TUI applies the automatic target
or presents the confirmation. The plain REPL applies automatic BUILD ↔ FUZZ
moves and asks for an explicit command before widening authority.

All three entrypoints share the same durable `task.Controller`: the TUI host,
the plain REPL, and `ohgo run` begin, observe, complete/review, and detach tasks
through it. The headless host in `cmd/ohgo/taskcontinuity.go` keeps the task
state project-local and feeds the controller context into compaction, so the
UI is only a presentation layer rather than the owner of task lifecycle. A
review that carries a runtime-authored terminal conclusion is recorded through
the same `ReviewUnresolved` transition on both hosts, so the plain REPL and
`ohgo run` cannot lose the reason a run stopped.

### 8.2 State model

```text
PROPOSED ──approve──> APPROVED ──turn Begin──> APPLIED
    │                    │
    │                    └──switch refused / live role mismatch──> FAILED
    └──decline──> REJECTED

PROPOSED found on load after a restart ──> INTERRUPTED (never approved)

APPROVED found on load after a restart ──> decided by the live workspace:
    restored role == target ──> APPLIED (no switch, no turn, consumed)
    restored role == source ──> INTERRUPTED (the switch did not happen)
    restored role == neither ──> INTERRUPTED with a recovery discrepancy
```

- `PROPOSED` is recorded before the decision. Authority has not moved. It can
  never be applied by recovery: only an explicit human approval can.
- `APPROVED` records the human's authorization. It proves neither that authority
  moved nor that it did not. The data layer therefore leaves an approved record
  undecided; the application boundary reconciles it against the authority that
  was actually restored.
- `APPLIED` is written after authority moved. It is the only status that changes
  `Task.ActiveRole`. An applied record is consumed by the next turn that attaches
  through it, so it continues that turn once and then stops acting as a
  continuation signal. A reconciled applied record is marked consumed at
  recovery, so recovery never resumes a turn by itself.
- `REJECTED`, `FAILED`, and `INTERRUPTED` are terminal for that record and never
  change the recorded role.
- `APPLIED` is terminal for that record; a later transition creates a new one.

`Begin` remains a fallback application boundary: it applies an approved handoff
only when the handoff objective matches the task and the approved target equals
the live role. Otherwise it records `FAILED` and continues under the live role.

Recovery ownership is deliberately split. `Load` knows the record but not the
restored authority, so it decides only what the durable status alone proves
(`PROPOSED`). The startup boundary knows both and calls
`Controller.ReconcileRecoveredHandoff`, which records the disposition and never
performs a switch. A restored role that matches neither endpoint is reported as
a discrepancy and the task's recorded role is left untouched.

### 8.3 What a handoff carries

The record snapshots references, never payloads:

- active verified facts;
- active and confirmed hypotheses;
- open questions;
- current evidence records;
- task constraints;
- artifact references from every role (patch, reproduction, benchmark), with
  their IDs rendered to the target;
- bounded source-role progress notes (the source role's private plan, scope,
  strategy, and reasoning remain isolated to that role);
- the source role, target role, objective, reason, and a concise summary;
- the measured workspace state (branch and status) when the host has it.

The source role is the live authority at the moment the transition is recorded,
not the task's stored role. Continuity metadata can lag a recovered switch, and
using it as the source would refuse or mislabel a valid transition.

Each list is bounded (`maxHandoffRefs`, the role-note bound), and repair prunes a
reference whose record no longer exists. The target role receives its own role
context plus a `handoff from <source>` progress note. The source role's context
is never rewritten, so returning to it restores its plan, scope, strategy, and
progress.

A structured FUZZ finding is projected into the shared context at the turn
boundary: the artifact remains in the session store, and the task records an
**active hypothesis** with the bounded target, status, observed result,
reproduction, and evidence summary. BUILD therefore consumes the finding as a
claim to verify, never as a fact; confirmation still requires current supporting
evidence. The artifact reference is also recorded in the producing role's
context. The artifact tool itself only buffers the record — the task has one
writer at the turn boundary.

### 8.4 Authority and workspace

- A handoff is a request, never a grant. No fact, reference, or record enables a
  tool; `workspace.Admit` and the security gate are unchanged.
- The accepted target is re-derived from policy at decision time and must match
  the pending proposal, so a stale or corrupted prompt cannot move authority
  somewhere the policy never allowed. The re-derivation uses the task's
  `ExecutionContract`, not only the live role.
- The only authority move is `SwitchWorkspace`, which parses the target, updates
  the live gate, the effective role model, and the session snapshot together.
- Applying an approved handoff or recording an explicit human workspace command
  widens `Task.ExecutionContract` to the target capability. A narrowing command
  changes only the live role; the origin and the human's grant remain.
- Recovery never switches authority by itself. It compares an approved record
  with the authority that was restored: a matching target is recorded as
  applied, a matching source stays unapplied, and any third role is reported as
  a discrepancy without rewriting the task role. The authority an open task
  actually runs under is restored later, at its turn boundary, from the task's
  own contract (2.1).
- A source that is missing from `task.md` is reconstructed from the persisted
  contract, so a recovered task and its handoff satisfy the same validation and
  persistence rules as a normally loaded task; an objective conflict drops the
  handoff with a diagnostic and leaves the task writable.
- Switching authority does not read, rewrite, stage, or discard project files.
  Dirty work is preserved by construction; the handoff records the measured
  workspace summary so the user can see what was there.
- Experimental artifacts stay distinguishable by their reference kind
  (`cognition:command:*` for FUZZ, `cognition:mutation:*` for BUILD); the handoff
  never reclassifies one as the other.
- FUZZ cannot mutate through a handoff, and ASK remains read-only.

### 8.5 Presentation and recovery

The handoff reuses the existing in-chat workspace-transition decision card, the
same permission surface that already asks a human to confirm a transition; no
new popup, picker, or workflow surface is introduced. It shows the current and
target roles, the objective, the counts of carried records, the measured
workspace state, and that approval is required. The conservative choice keeps
the current role; Enter confirms only after a deliberate move.

On restart, recovery reconciles an approved record with the authority that was
actually restored. The record is applied only when the live role is the approved
target; it stops being a continuation signal at that point, so recovery cannot
resume a turn by itself. When the live role is the source, the transition is
reported as not applied and the source role is preserved. When the live role is
neither endpoint, the record is reported as a recovery discrepancy and the task's
recorded role is left untouched. A proposal that was never approved is always
interrupted, never applied. The task remains writable and resumable in every
case, and notices name only facts the restored state establishes.

### 8.6 Explicit limits

- `Task.Handoff` retains only the most recent transition record. The durable
  timeline retains the disposition of every transition, so history is
  traceable without a second handoff store.
- Explicit `/ask`, `/fuzz`, and `/build` commands are direct human authority
  changes. They need no proposal or second approval, but they are recorded as an
  applied handoff so the next turn stays attached to the same task. The record
  is consumed by that turn; later turns use the ordinary continuation policy.
- The handoff request is host-classified from the user's request. There is no
  model-facing handoff tool, and the model cannot approve or apply one.
- The workspace summary is diagnostic, not a rollback or merge mechanism; the
  existing recovery service remains the only edit-history authority. A dirty
  tree is preserved by the switch, and the handoff reports the measured state;
  it does not attempt to reconcile unrelated concurrent edits.

---

## 9. Progression, Lineage, Recovery, and Proven Completion (Phase 3)

### 9.1 Ownership

Phase 3 adds no package, store, manager, or orchestration layer. It extends the
existing task record and derives every view from state that already has an
owner.

| Concern | Owner |
| --- | --- |
| Meaningful event history | `task.Task.Timeline` in `progress.json` |
| Conclusion/observation lineage | derived by `task.Lineage` / `task.TraceLineage` from `Task.Context` |
| Recovery classification | derived by `task.Store.Load`, exposed as `Controller.Recovery` |
| Completion proof | `task.Task.Completion`, produced by `Controller.CompleteWithEvidence` |
| Completion verdict | `agent.ClassifyRun` / `agent.EvaluateTaskCompletion` (unchanged) |
| Presentation | existing task block and `/task` command surface |

The timeline is an index, never a second source of truth. A fact, hypothesis,
or evidence record remains authoritative for its own statement, status, and
references; the timeline only names the transition and the record id. Historical
events are append-only and are never rewritten by a later state change.

### 9.2 Timeline

Bounded by `MaxTimelineEvents`; each event carries `Seq`, `At`, `Kind`, `Role`,
`Status`, a summary of at most 320 bytes, and at most 16 references. Events are
recorded at the existing mutation boundaries:

- task creation, resume, checkpoints, pause, review, completion, failure,
  cancellation, and detach;
- evidence and verification observations, facts, hypotheses, questions, and
  their confirmation, rejection, supersession, invalidation, and attached
  evidence;
- handoff proposal, approval, rejection, failure, application, explicit
  workspace commands, and recovery dispositions.

A repeated checkpoint of the same action, a repeated pause, or a repeated review
does not append a duplicate event. Task-context mutations use the caller's
clock, so the log is deterministic under an injected clock.

When the bound is reached, the first retained event is the anchor and is never
dropped. Within the rest, observation events (evidence, verification, finding,
fact, hypothesis, question) are elided before lifecycle boundaries, so a long
investigation cannot push pause, review, completion, or handoff out of the
record. `TimelineDropped` counts the sequence gaps: it derives the number from
the retained sequence numbers themselves, so it stays accurate even when the
creation event was repaired away or an earlier truncation already removed it.

### 9.3 Lineage

`Lineage` returns facts, hypotheses, and evidence in record order, each with a
stage: `PROPOSED`, `EXECUTED`, `OBSERVED`, `VERIFIED`, `CONTRADICTED`,
`UNCERTAIN`, `INVALIDATED`, or `SUPERSEDED`. `TraceLineage` follows a record in
both directions: a fact or hypothesis to its supporting evidence and the fact a
hypothesis produced, an evidence record to the facts and hypotheses that cite it
and the claims it contradicts. Artifacts remain references; a `cognition:`
reference is checked against the durable observation state and reported as
missing when it no longer resolves. A path or external artifact is preserved
verbatim because this package cannot prove a filesystem path still exists.

### 9.4 Recovery

`Store.Load` classifies what it actually restored:

- `INTACT` — the checkpoint and projection were readable, no record needed
  repair, the completion proof (when present) is valid, and a non-terminal task
  has a contract;
- `RECONSTRUCTED` — a projection or checkpoint was missing/unreadable, or a
  record (context, handoff, timeline, or completion proof) was repaired or
  dropped; the report names what was absent;
- `NEEDS_HUMAN` — the task is valid but cannot progress without an explicit
  decision (for example, a non-terminal task with no completion contract);
- `BLOCKED` — nothing consistent could be recovered.

`INTACT` guarantees only structural recovery: both files parsed, the schema is
supported, the optional records sanitized with zero repairs, and a non-terminal
task has a contract. It does **not** claim that a `cognition:` artifact still
exists, that a filesystem path exists, that the workspace still matches the
checkpoint, or that an in-flight tool operation can be replayed. Tool calls are
not journaled; the session store remains their owner.

Archives derive the same vocabulary. `LoadArchived` and `ListArchived` sanitize
through the same rules and attach a `RecoveryReport` to each snapshot;
`ResumeTask` preserves that classification instead of overwriting it with
`INTACT`. A corrupt archive file is skipped from the resumable list and recorded
as an `ArchiveProblem` with its path and reason, so a lost task is observable
rather than silently indistinguishable from one that never existed.

The classification is derived on every load and never persisted. The report also
counts outstanding todos. Recovery never invents progress, never marks an
interrupted task complete, and never changes authority.

A load also reconciles transient state that contradicts the lifecycle. A
completion proof on a non-terminal task is discarded, because a live turn cannot
be `PROVEN`. A stored informational contract for an objective that the current
deterministic classifier identifies as an explicit service execution
(`use npx live-server…`, `serve…`, `start the development server…`) is
re-derived from the same user text before the resumed turn is routed. A
persisted execution contract is also upgraded to `ExecutionRuntime` when the
current classifier reads the same objective as running the project itself; an
older checkpoint had no way to express that distinction, so its command-only
proof would otherwise keep reporting `PROVEN`. Upgrading the mode makes that
proof stop resolving and the task reports `COMPLETED_UNPROVEN` instead. This is
narrow on purpose: the objective text did not change, only an older projection
of its evidence boundary. A host-supplied narrowing or a genuinely different
objective is never rewritten, and authority still gates every call.

### 9.5 Objective state and proven completion

`Task.ObjectiveState` projects the lifecycle and proof into `ACTIVE`,
`INTERRUPTED`, `NEEDS_REVIEW`, `BLOCKED`, `PROVEN`,
`COMPLETED_LIMITED_VERIFICATION`, `COMPLETED_UNPROVEN`, or `CANCELLED`. It is a
projection, not a second lifecycle.

`Controller.CompleteWithEvidence` accepts the host evaluator's verdict
(`agent.ClassifyRun` / `agent.EvaluateTaskCompletion` remains the semantic
authority) and records a proof only when the durable task carries the
observations the objective requires. Each contract kind has an explicit
requirement:

| Kind | Durable requirement | What `PROVEN` means |
| --- | --- | --- |
| `informational` | a non-empty finalized answer that passed the claim/evidence audit | an answer was produced and unsupported claims were removed or bounded; independent semantic correctness is not claimed |
| `execution` (`ExecutionCommand`) | a current, attributable execution observation, or the contract's required verification | a process or check reached a successful terminal state |
| `execution` (`ExecutionRuntime`) | a current live-runtime observation: the service reached readiness, a check passed while it was alive, and it did not exit | the project runtime was observed running, not merely a command that finished |
| `mutation` | an observed definite change **and** a current verification that followed it and covers the contract's declared check kind, scope, and observation class — or, when the workspace has no supported check and the contract requires no measurable observation class, a recorded `Limitation` | the named change was made; it was checked afterwards with the required observation, or `COMPLETED_LIMITED_VERIFICATION` states which non-blocking observation (unavailable check, unmeasurable timing, unrequested appearance) the runtime could not produce |
| unsupported | refused | no claim |

A required observation class is not a plain check. When the contract names one
and no check of that class followed the change, the workspace's lack of a
supported check command is not a `Limitation`: the run stays in review, and
sufficiency asks for the class the outcome requires. A `PERFORMANCE`
requirement has no producing capability: it is not a mandatory modality, so the
control plane stages the answer immediately and completion records a
`COMPLETED_LIMITED_VERIFICATION` naming the unmeasured quality. The claim audit
still refuses an answer that presents the timing as measured.

The four evidence notions stay distinct: `Answered` is answer production,
`Executed` is a successful terminal execution, `Observed` is a definite change,
and `Verified` is a check that passed under recorded conditions. `PROVEN`
requires the contract's combination of them; it never means independent
semantic correctness.

#### Proof status versus fix status

`agent.Completion.Proof` records the evidence the run actually established,
independently of whether the completion gate accepted the result:

| Tier | Evidence |
| --- | --- |
| `IMPLEMENTED` | a definite change or a successful execution |
| `BEHAVIOR_VERIFIED` | a successful check after the result, or a live runtime observation |
| `VISUAL_VERIFIED` | a rendered-appearance observation after the result |

`Tier` is evidence, not an answer lifecycle. Whether the model's prose was
committed is `Proof.Answer` (`COMMITTED`, `REJECTED`, `SUPERSEDED`,
`NARRATION`, or `UNCLASSIFIED`), and `Proof.Published` is its convenience
projection. An informational objective has `Tier: NONE` because it requested no
change; its proof is the answer lifecycle, not a change tier. A host must not
read a published answer as a stronger implementation tier.

A plain appearance request ("make the edge soft", "add a subtle fade") is not a
request for a screenshot. When the change exists and the behavior check passed
but no appearance was observed, completion returns
`COMPLETED_LIMITED_VERIFICATION` with `proof.missing: visual appearance`; it
does not turn a valid fix into `NEEDS_REVIEW`. A request that explicitly asks to
verify the appearance ("verify the appearance visually", "check it by eye")
adds `ObserveVisual` as a required class, and a behavioral check cannot satisfy
it. The `verify` tool's browser `appearance` assertion produces the `VISUAL`
class by reading the resolved mask/opacity the browser will paint and measuring
the left/right fade width, centre opacity, and symmetry. It deliberately does
not sample pixels; that stronger observation is not claimed by this class.

The answer side has the same boundary. A sentence that claims an observed
rendered appearance ("the edges look soft", "visually the fade is balanced",
"by eye the border is smooth") needs a `VISUAL` check after the last change; a
behavioral check proves the page ran, not how the surface looked. The review
names the claim and keeps the fix proof (`IMPLEMENTED` / `BEHAVIOR_VERIFIED`)
instead of erasing what the run did establish. A plain result description
("the cards now have a soft fade") is not an observation claim and stays the
limited-verification case above. An aesthetic judgement ("polished",
"beautiful", "professional") exceeds what resolved-style geometry can establish
even when the `VISUAL` check passed, so the answer must state the measured
property (fade width, symmetry, opacity) or qualify the judgement as
subjective. Implementation wording, predictions ("should look soft"), causal
statements ("the mask makes the edges look softer"), and restatements of the
request are not appearance claims.

`VISUAL` is one visual sub-class, not a complete visual oracle. It observes the
resolved compositing style; it does not observe layout overlap, clipped
shadows, z-index occlusion, image distortion, font rendering, or animation
frames. Those remain separate sub-classes (rendered geometry, pixel
observation, interaction/render observation), and a `VISUAL` pass must never be
reported as proof that every visual defect is absent. The answer-claim audit
binds a claim to the evidence class and to the aesthetic-versus-measured
boundary; it does not yet bind the claim to the specific measured value or
target selector, so a claim about the wrong element of the same target kind is
not caught by this pass.

Specific rules:

- a limited-verification proof still requires the observed change and the
  evidence that names it; `Limitation` records what the workspace could not
  observe, and it never stands in for the objective;
- an answer alone never proves an execution objective;
- an informational answer with an uncertified claim stays the one published
  answer; completion returns `NEEDS_REVIEW` with the exact claim and required
  evidence instead of deleting sentences or appending a runtime-authored
  limitation section. `PROVEN` for an informational task therefore means every
  material claim was certified by the run's observations, not that a file-count
  proxy was met. The turn footer may report measured structural coverage, but
  the absence of a disclaimer is not itself a defect. A broad account of a
  source project still needs its entry point plus one implementation file that
  entry leads to; a structural inventory is not a substitute for the source
  read;
- a successful command exit establishes execution only when its observation was
  projected into the task and associated with it;
- a malformed call never executed, so it is not an observation that can
  contradict a proof; completion ignores it for pending failures and
  outstanding work while the missing-evidence rules still decide the objective;
- a terminal FINAL investigation conclusion absorbs the failing diagnostic
  check it rests on: for informational and execution objectives, a failed
  reproduction is diagnosis evidence rather than an unrecovered post-change
  verification failure;
- a runtime execution objective (`run this project`, `run it`, `run the app`,
  `npm run dev`) accepts only a projected live-runtime record; a command record,
  however successful, is not the requested execution and leaves the task
  active so the next turn can run the runtime; a runtime proof whose evidence
  is superseded or invalidated stops reporting `PROVEN`;
- a verification that predates the last observed change is not accepted; the
  runtime's observation order is authoritative, with the durable record
  timestamp as the fallback for host-recorded evidence;
- a resumed turn may prove a change a prior run already recorded without
  repeating it, but only when the new check follows that change and covers the
  contract; a read-only resume or an unrelated check still cannot complete;
- the proof's `Verified` list contains only checks that followed the last
  change, not every current check;
- a model-authored todo list never gates publication or completion. The todo
  tool records a proposal, not an observed result, so neither an open item nor
  a fully completed list proves a mutation, execution, or investigation. The
  answer boundary closes every tool, including the plan tool; the answer and
  the durable task are decided by the objective, required evidence, authority,
  and verification. A stale item remains visible as context and may be
  reconciled later, but it cannot turn a supported result into `RUNNING` or a
  review footer. A completion that lacks the evidence its contract requires is
  still refused by that contract, independent of the plan; only the plan
  precondition was removed;
- a non-complete evaluation is refused;
- a task must be `RUNNING`: `PAUSED` and `NEEDS_REVIEW` resume through `Begin`
  first, so the boundary that reconciles the live workspace is not skipped.

#### Terminal conclusion at a review boundary

The lifecycle status and the semantic outcome are separate facts. A task that
cannot continue records `NEEDS_REVIEW` and, when the run produced a terminal
verdict, a `Task.Conclusion` with `UNRESOLVED` and a machine-readable reason.
The first such reason is `verification_not_established`: the verification
window closed without a check, so another turn in that run cannot establish it.
The conclusion is evidence, never authority; it does not complete or fail the
task, and it never replaces the review reason or the model-facing instruction.

A plain `NeedsReview` clears the conclusion, because a resumable review without
a terminal verdict must not inherit a stale outcome. Resuming, pausing,
completing, failing, or cancelling also clears it. The TUI publishes the
conclusion as one runtime-authored final explanation (labelled, and never sent
to the provider as conversation) when the model produced no committed answer,
so a stalled run ends with an outcome rather than only a footer. The review
footer classifies `tool_call_incomplete` with the same operator clarity: its
headline says the previous tool call was incomplete and nothing from it ran,
and its recovery line asks for complete arguments with large writes split into
smaller edits before `/task resume`, never the generic evidence-boundary text.

`NEEDS_REVIEW` is the lifecycle position (the task is resumable and no
completion is claimed), while `UNRESOLVED` is the semantic conclusion for this
run: the conclusion record carries a stable reason such as
`verification_not_established`, `progress_stalled`, `diagnosis_not_established`
(a targetless defect repair whose bounded observation window spent without a
reproduced hypothesis), `change_not_applied`, `capability_unavailable`,
`tool_surface_closed`, or `invocation_rejected`. A `tool_surface_closed`
conclusion records the deciding invariant or gate (`SurfaceClosedBy`), its
`SurfaceClosureReason`, and the last observed structural snapshot
`Generation`, so a runtime gate lock is distinguishable from a model that
never answered; a run whose invocations were rejected while tools stayed
offered records `invocation_rejected` instead. The
two are orthogonal, not two names for the same
state: a reviewed task may have no terminal conclusion (a plain review clarified
by the next turn) or carry one describing why this run could not establish its
objective. An ambiguous request whose contract names no verifiable target or
behavioural check records a non-blocking task-creation advisory
(`Task.SpecAdvisory`, projected as `spec_advisory`): the `acceptance_contract`
ledger entry is advisory, not a pending proof obligation, and tells the model
not to invent scope. Once an in-scope change is followed by a passing check
and no drift is observed, the task completes and the advisory clears; prompt
vagueness alone no longer produces `NEEDS_REVIEW`. The review boundary is
driven by objective post-execution evidence instead: failed or skipped
required checks (named explicitly in the reason), scope drift, staged symlink
`typechange` (which names the exact paths and the discard/restore
remediation), stale or unverified active `agent-tx` shadow state, and answer
audits. Pending shadow state is also rendered as its own canonical
`tx pending (<N> files, <M> typechanges)` badge in the footer/verified strip
and in headless terminal output, independent of the review flag; while it is
present, the redundant per-run `agent-tx: shadow (...)` label is suppressed and
the top header/status chrome carries only the compact `tx-active` marker
instead of repeating the counter. A pending transaction not owned by the
session's active pointer is marked `foreign` and additional pending shadows are
counted (`+N more`) rather than hidden; each pending id gets exact
`tx commit <id>` (apply) / `tx abort <id>` (discard) guidance on every terminal
footer kind and headless outcome, falling back to a safe note only when the
host supplied counts without an id.
Direct file mutations participate in the same candidate workspace as shell
mutations: under an enabled non-auto-apply boundary the first direct
write/edit/delete lazily begins the transaction and later commands execute in
that shadow, so direct edits never land on the host beside a staged change.
When a pending transaction on disk is not the session's active pointer, every
mutating tool refuses host or new-shadow mutation with each pending id, its
staged-file count, the `.agent-tx` store path, and commit/abort remedies; the
refusal also directs the model to ask the user before discarding staged work.
`tx commit` and `tx abort` control verbs remain exempt from that mutation gate
so the transaction can be resolved, but `tx abort`, `tx rollback`, and forced
`tx gc` are classified destructive: they require explicit human approval and
are never auto-approved by adaptive autonomy. The pending-task guard surfaces
every staged pending transaction in turn before starting the deferred task,
rather than continuing with additional shadows still unresolved. That blocking
guard is reserved for write/execute-capable turns and open-task mutation
continuations; read-only/explanation turns keep the concise pending/foreign
badge (and a one-line headless notice naming the pending id and counts) without
opening the modal or interrupting the turn. A session
boundary (`/new`, session
adoption, plain `/resume`, and headless startup) detaches the prior durable task
and clears session-scoped transaction pointers/dismissals while preserving the
task as resumable; a repeated objective does not auto-attach an archived
`NEEDS_REVIEW` or `BLOCKED_ENV` task, which stays available through explicit
`/task resume`. A shared subagent inherits the parent's transaction pointer and
does not reset parent tool run state. The
verification boundary itself has a strict turn budget (default 5, configurable
through `ProjectorOptions.VerificationTurns` / `verificationBoundaryTurns`);
todo bookkeeping turns do not consume it. A resumable pause or review keeps the
task's background jobs—including a preview server the browser is driving—alive
until a terminal transition or session detach, and the next-step text names an
already-open page URL and requires `act` then `assert` rather than another
`open`. A session detach stores the stopped jobs (id, command, listen port) on
the archived task, and a later session's resume directive names them as
inactive so the model restarts the server instead of reusing a dead port.
The task also persists a minimal `RuntimeCheckpoint` (checkpoint version 15):
the observed changed files, executed verification commands, active runtime
leases (a `{port}` background job or verify service), and the open proof gaps.
It is bounded metadata, not a transcript; the resume directive names held
leases and open gaps so a resumed or compacted run reuses the live target
instead of rebinding a port or repeating a check, and it stops listing a lease
once the job or task boundary releases it. Every pause handoff carries the
classified gap list, and a review boundary's evidence ledger separates three
states: `code_error` (a check or assertion executed and failed),
`missing_proof` (an observation or runtime proof was not established), and
`environment_blocked` (an infrastructure bottleneck such as an occupied port
or unavailable runner). The pause cause `environment_blocked` is reserved for
structured infrastructure blocks; a missing runner stays `capability_gap` and
a prose prerequisite note stays `contract_issue`.
Each projection also derives a diff-scoped proof plan from the change class
(UI/browser, API/contract, CLI/race/bench, performance baseline). The
`read_after_edit` obligation is scoped to the actual changed paths and is
satisfied by a post-edit read of those paths or a passing check that followed
the change; unchanged paths are never in scope. Structured console errors or a
non-2xx HTTP observation hold the task at verification, and a performance
baseline is reported as a limitation, not fabricated. A repair diff after a
failing check that adds a conditional or lookup table containing both the
failing check's input literal and its expected literal is an oracle fit: the
runtime holds it as `oracle_independence` instead of accepting the passing
check as proof, so a verifier-gamed change cannot complete the task. An
active fit stays active when a later rewrite moves the expected literal into a
broader branch or table, is recognized in an abbreviated diff carrying an
explicit omission marker, and retires only when the hardcoded pair is cleanly
removed. `FinalEvidence` is normalized on checkpoint load and review write:
at most 8 checks, 8 console errors, 16 diffs, and 4 oracle fits, each text
field bounded to 200 bytes, so repeated resumes cannot accumulate unbounded
records. The edit/repair phase
budget (`MaxRepairTurns`) is separate from the verification window: each
repair restores the verification window in full, and a spent repair budget
withholds mutation while a final verification pass keeps read and check
capabilities. A model with a small execution envelope enters capability-derived
degraded mode: broad repository-design depth and extra test reading are
skipped while mutation scope, verification, failure handling, and cleanup stay
unchanged.
An approved plan's file map is copied
into the completion contract as `PlannedFiles`, so verification waits until
every planned path has changed, and plan verification checks are derived from
the plan's explicit `verification_contract` rather than from verification-like
words in the plan goal.
Repeated failures naming the same pre-existing missing path outside the active
change close the boundary early with an actionable environment-blocker
remediation, and a task-specific repository check-script receipt (for example
`scripts/release.sh check`) satisfies verification for metadata-only
manifest/documentation changes while code or asset edits keep the strict
recognized-check requirement. A cumulative `tx exec` receipt that reports the
staged metadata paths and that task-specific check in one outcome is ordered as
mutation-then-verification, so the same receipt establishes metadata-only
verification instead of appearing stale. A metadata-only transaction with that receipt
whose full workspace check fails solely on a pre-existing out-of-scope blocker
records the distinct resumable `BLOCKED_ENV` status and clean summary rather
than `NEEDS_REVIEW` as a failed edit. When the stage has already blocked tool
execution, the handoff finalizes that report—what succeeded, the exact missing
paths, the pending transaction id, and its `tx commit`/`tx abort` commands—in
the footer without repeating unresolved boilerplate or telling the user to run
a check no tool can execute.

#### Phase completion under a lower authority

A turn may run under an authority that cannot perform the persisted contract
(for example, a FUZZ investigation of a mutation objective). A conditional
mutation under BUILD follows the same rule before its branch is entered:
`IntentContract.ConditionalMutation` records that the change is deferred, and
no observed change means the turn is judged as the investigation answer rather
than a failed mutation. Completion then evaluates the informational phase the
authority can perform. A completed phase keeps the task `RUNNING` (`ACTIVE`)
and records no proof: it is neither `NEEDS_REVIEW` nor `COMPLETED`. The
checkpoint still records the phase evidence, and the same task continues when
the human authorizes the required workspace or the branch is entered. A phase
answer that is empty, only announces further work, or fails grounding still
enters review.

Phase completion narrows the completion requirement; an explicit constraint
that survives the phase still applies. The projection shape is also built from
the phase contract, and a staged conditional mutation defers its literal
target-state requirement to the change branch. For a staged conditional
objective, wording such as "without modifying source code" applies to the
investigation phase, which runs under ASK or FUZZ authority. It is not carried
as a global `no_mutation` veto on the later BUILD branch. An unconditional "do
not modify anything" remains global. A task-continuity instruction such as "do
not create a new task" is not a repository `no_creation` constraint.

The proof stores the verdict, the `Answered`/`Executed`/`Observed` flags, the
bounded check summaries, the evidence ids, and the timestamp. It never stores
the assistant's answer or a tool payload.

Completion also resolves the current review boundary: the durable
`ReviewReason` and its `ReviewIssues` repair list are cleared, and an older
completed checkpoint is normalized on load. The historical reason remains in
the bounded timeline and in the review event, so it can still be audited
without being projected as current uncertainty. While a task is `RUNNING`,
`PAUSED`, or terminal, the reason is not rendered as a live warning; only
`NEEDS_REVIEW` owns that projection.

A later invalidation, supersession, or eviction of the proof's evidence does not
rewrite the lifecycle record; it downgrades the projection to
`COMPLETED_UNPROVEN`. A contradiction downgrades the proof only when it targets
a claim the proof depends on (a fact or confirmed hypothesis backed by the
proof's evidence, or an evidence id the proof names); an unrelated
contradiction does not. The current objective state always reflects the current
proof validity, while the historical timeline events remain unchanged.

The legacy `Controller.Complete` remains for compatibility and records
`COMPLETED_UNPROVEN`: it may not claim a proof it never saw.

If the completion checkpoint cannot be written, the in-memory task is restored
to its prior state: no proof, no completion event, and no `COMPLETED` status is
published, and the same task remains resumable. The TUI repeats that guard, so a
host hook cannot surface an uncommitted completion either.

A review boundary is not necessarily an unverified result. When the publication
gate refuses the final answer, the work may still be implemented and verified.
`Controller.ReviewWithProof` records that evidence on `Task.ReviewProof`, and
`Task.ReviewWorkSummary` projects it as `verified work ...; the answer was not
published`. The lifecycle stays `NEEDS_REVIEW` and `ObjectiveState` stays
`NEEDS_REVIEW`: the proof describes the work, not a completion claim and not an
answer lifecycle. `agent.Proof` keeps the two orthogonal (`Tier` for the work,
`Answer` for the prose). The newest review owns the field; a plain review or an
unresolved conclusion clears it, and completion clears it with the review
reason. It is persisted in both the task and its checkpoint, so a resume paints
the same terminal projection.

### 9.6 Observability

The existing task block shows a proven/unproven completion, a non-intact
recovery, and a continuity warning that did not block recovery. `/task status` and `/task show` add the objective state, the completion
summary, the recovery classification, continuity warnings, and outstanding work. `/task timeline [n]`
shows the bounded event log and `/task lineage [id]` traces a record to its
evidence. All three are read-only; no new dashboard or interaction model is
introduced.

### 9.7 Limits

- The timeline is bounded; old observations are dropped first, and the visible
  sequence gap reports the loss. It is an index, not an event-sourcing archive.
- Lineage is derived per call. It does not verify external artifacts or prove
  that a filesystem path still exists.
- `PROVEN` depends on the evaluator's verdict plus the task's recorded
  observation. It is not an independent semantic proof. An informational proof
  establishes that the published text passed the deterministic claim/evidence
  audit and that unsupported claims were removed or bounded; it does not
  establish independent semantic correctness. A proof written before the
  explicit `Answered`/`Executed`/`Observed` flags existed projects as
  `COMPLETED_UNPROVEN`; it is not silently upgraded.
- The durable boundary re-checks ordering, currentness, the contract kind, and
  the declared check kind and scope. Full target and behavioural-scope
  analysis remains the evaluator's job; a check that covers the declared scope
  can still be weaker than the change it is said to cover.
- In-flight tool operations are not journaled. Recovery classifies the durable
  checkpoint and the session store remains the owner of an interrupted call.
- Concurrent edits outside the task are still the recovery service's concern;
  the timeline reports the measured workspace state but does not reconcile it.
- There is no model-facing tool for completion, evidence, or handoff. The host
  evaluates and the human decides.
