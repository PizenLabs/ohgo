# Runtime Architecture

> **Scope:** runtime behaviour — repository intelligence, authority, the turn,
> completion, subagents, concurrency, errors, storage, startup, transports,
> CLI/harness, terminal workspace, credentials, external knowledge, and
> performance.
> **Canonical topology:** [`OHGO_ARCHITECTURE_MAP.md`](OHGO_ARCHITECTURE_MAP.md)
> is the single source for packages, domains, ownership, and dependency
> direction.
> **Permanent rules:** [`OHGO_ARCHITECTURE_RULES.md`](../migration/OHGO_ARCHITECTURE_RULES.md).
> **Narrower canonical contracts:** authority and transitions in
> [`WORKSPACE_AUTHORITY.md`](WORKSPACE_AUTHORITY.md); task continuity, handoff,
> and proven completion in [`TASK_CONTINUITY.md`](TASK_CONTINUITY.md); unified
> intelligence and the answer transaction in
> [`UNIFIED_INTELLIGENCE.md`](UNIFIED_INTELLIGENCE.md); persisted state and
> ownership in [`STATE_AND_PERSISTENCE.md`](STATE_AND_PERSISTENCE.md); the
> Ohgo–gry boundary in
> [`BOUNDARY_SPECIFICATION.md`](BOUNDARY_SPECIFICATION.md); grounding rules in
> [`INTENT_GROUNDING.md`](INTENT_GROUNDING.md); structural analysis and language
> coverage in [`STRUCTURAL_INTELLIGENCE.md`](STRUCTURAL_INTELLIGENCE.md) and
> [`STRUCTURAL_LANGUAGES.md`](STRUCTURAL_LANGUAGES.md); external and visual
> contracts in [`MCP.md`](MCP.md), [`BROWSER_CAPABILITY.md`](BROWSER_CAPABILITY.md),
> and [`VISUALIZATION.md`](VISUALIZATION.md).

This document explains how the current runtime behaves. It does not restate the
package map; when a package or dependency question arises, the map and the
executable governance in `internal/architecture` decide. A dependency cycle or
an upward edge is a bug, not a shortcut. Where a subject has a narrower
canonical contract above, this file summarizes the runtime integration and
links to that owner instead of redefining its rules.

## Repository intelligence

`symbols`, `graph`, `refs`, and `structure` are four read-only surfaces over one
`tools.StructuralSource` and one `ast.Index`. One parse pass per supported file
produces canonical declarations, package/namespace facts, imports, references,
calls, explicit inheritance/implementation clauses, test declarations, and
entrypoints; Go keeps its native `go/ast` backend and every other configured
language uses a pinned tree-sitter adapter. There is no second parser, index,
daemon, graph database, or evidence path. The unified providers, evidence
engine, planner, and answer transaction are canonical in
[`UNIFIED_INTELLIGENCE.md`](UNIFIED_INTELLIGENCE.md); the optional external
structural provider boundary is canonical in
[`BOUNDARY_SPECIFICATION.md`](BOUNDARY_SPECIFICATION.md).

- `symbols` returns exact declaration coordinates across Go, TypeScript/TSX,
  JavaScript/JSX, Java, C#, Rust, Kotlin, Ruby, Python, C, and C++. A language filter is
  a query convenience; the per-file language and native kind stay explicit.
- `graph` remains the Go package/import graph. It reports the snapshot's
  language coverage and points a non-Go selector at `structure`/`refs` instead
  of pretending the Go package graph covers another language.
- `refs` returns Go package-scope references and statically provable direct
  callers/callees, plus name-resolved non-Go call sites only when the target is
  unique. Method dispatch, function values, dot imports, reflection, unresolved
  names, and ambiguous names are counted as unknown or returned as
  `unsupported`; they are never guessed. Callers/callees traversal is bounded
  by depth, node, edge, and work limits, is cycle-safe, and is
  cancellation-aware.
- `structure` returns bounded project inventory — languages and coverage,
  files, directories/packages, configs, test declarations, entrypoints,
  explicit relations, and an impact composition of references, callers,
  importers, and tests. Its `overview` and `languages` views are metadata-first;
  targeted/impact views parse the pending supported files on demand. Semantic
  activation is an optional provider: the discovered language server for the
  request's language is started lazily, and a missing server is reported as
  `UNAVAILABLE` rather than as an absent declaration. Every view's header states four independent dimensions —
  `scope` (path inclusion), `inventory` (file observation), `structural`
  (parsed coverage) and `source_access` — because they fail independently: a
  build without an adapter for the project's language reports
  `structural: UNSUPPORTED` while files stay readable, and an excluded source
  file is named beside its count so a coverage gap is never mistaken for a
  denied read.
- `structure` also exposes the adaptive analysis layer as two views:
  `analysis` (intent-aware plan, multi-resolution summary, architecture and
  boundary evidence, coverage, issues, cache outcome) and `expand` (the direct
  children of one node). The engine behind them is
  `intelligence/structural`; the capability only renders what the planner
  selected. A project intent stays metadata-first, while architecture,
  locate, flow, impact, and isolation raise the activation floor and require
  edges or parsed declarations. Evidence states (`OBSERVED`,
  `PARTIALLY_OBSERVED`, `INFERRED`, `VERIFIED`, `UNKNOWN`) travel with the
  result; no analysis can promote an inferred fact or a path convention into
  proof. Planner tables, strategy versions, cache invalidation, and failure
  semantics are canonical in
  [`STRUCTURAL_INTELLIGENCE.md`](STRUCTURAL_INTELLIGENCE.md).

The index is an incremental in-process snapshot, not a stateless per-file
searcher. A normal refresh stats the tree, parses only added or changed source
files, retains raw relationship syntax so unchanged files are re-resolved
without a second parse, and republishes atomically with a monotonic generation,
deterministic snapshot id, explicit `CURRENT`/`UPDATING`/`STALE`/`INVALID`
freshness, parse-failure count, per-language coverage, structural completeness,
and the last update's resolution scope (`inventory_only`,
`targeted_parse`, `global_reresolve`, or `full_snapshot`).

Index coordinates are candidates, not verification. A `STALE` snapshot, a file
the index reports as modified, or an out-of-range/moved line range attaches a
coordinate-verification hint naming the candidate `file:line` and a live
read/grep before citing; a symbol found elsewhere in the file is reported as a
moved range rather than a current line observation. An external MCP
structural-index payload with no freshness envelope is verified against local
source when its workspace root is known; a line that no longer contains the
named symbol is marked stale with the same hint. Stale or untrusted external
coordinates cannot satisfy citation evidence, and a test fixture that merely
mentions a production coordinate is not an observation of that file.

Production uses adaptive activation: inventory and language mix are available
immediately, source parsing happens only when a targeted or impact query needs
it, and a broad project question does not build a full cross-reference graph.
The Control Plane derives `NONE` / `OVERVIEW` / `TARGETED` / `IMPACT` from the
existing task shape and withholds structural tools at `NONE`; the runtime
enforces the query's own activation and bounds. `.gitignore` membership comes
through an injected `Scope` seam: `intelligence/ast` stays dependency-free and
`intelligence/ignore` remains the only matcher. The index root remains the
working directory; the nearest `go.mod` above it is recorded as metadata and
never silently widens the walk. The snapshot is in memory only;
`<project>/.ohgo/graph.db` stays a reserved, deferred location.

Structural scope is project-boundary-aware. A directory carrying its own
`.git` entry is a nested repository. Structural discovery includes that
boundary even when the enclosing repository's `.gitignore` excludes the
directory, and evaluates the nested repository's own ignore files for its
contents; otherwise the common root rule `backend/` makes a whole nested Go
project disappear from every overview, package, test, and impact answer. An
included nested repository contributes to the one shared snapshot and is not a
second index; its boundary names the parent scope rule it overrides. Ignore
rules apply only to untracked paths, as Git applies them: a committed file
below a directory a bare rule names (`.gitignore` `lea` matching
`cmd/lea/main.go`) stays in the snapshot, the walk descends through that
directory, and untracked siblings below it remain excluded. The matcher reads
the tracked set once per load; a tree that is not a Git work tree keeps the
rule-only decision. Ordinary excluded directories remain out of scope, but are
published as `excluded_roots` with the decisive rule and shallow build markers,
and the `scope` view explains them without recursively walking or parsing their
contents.

Lexical discovery shares the same `Scope` seam. `grep`, `glob`, and a recursive
`ls` evaluate membership through `tools.ignoreScope`, including the nested
repository boundary, so text search and file discovery cannot disagree with the
structural snapshot about whether a path belongs to the workspace. The count
of pruned paths is exact, and a bounded sample names each path with its
decisive `.gitignore` rule and the `gitignore: false` override; a targeted path
that the scope excludes is skipped with that explanation instead of returning a
silent empty result. When
`ripgrep` is on `PATH`, `grep` sends it the already-filtered candidate list and
decodes its JSON event stream. Exit code 1 is a no-match observation, exit
code 2 is a genuine failure carrying stderr, binary files are discarded, and
the same per-file, file-window, line-length, timeout, and total-match bounds
apply. An absent or unstartable `rg` selects the native parallel scanner; no
search path requires CGO or a shell.

Completeness has four independent axes: `scope` (every source-bearing path
inspected or explicitly named as excluded, including file-level ignore rules),
`inventory` (every in-scope path readable), `structural` (every supported source
parsed, with unsupported source disclosed), and the query's own `result`
truncation. A `CURRENT` snapshot can be structurally or
scope-partial. A zero file or test count is not absence unless scope,
inventory, and structural completeness all hold and the result was not
truncated; a complete `structure tests` inventory is accepted as the
structural equivalent of a complete Go file scan for the narrow Go test-file
claim. These axes govern the answer, not only the tool result: an overview's
zero test count remains a metadata fact, and only a complete filtered test
inventory can support a test-file absence claim.

The answer side classifies each observation by what it can establish:
documentation, configuration/manifest, inventory, source path, source content,
source import, source use, structural evidence, or runtime. A Compose file,
Makefile, dependency manifest, README, directory listing, glob result, or
structural inventory never counts as implementation content; only source
content does, and only a live runtime observation proves execution. A source
path is not source content, an import is not a use, and a constructed client is
not an operation. A broad project account therefore cannot complete from
documentation plus metadata, and the pre-answer runtime state block reports the
classes the run actually supports, plus an actionable evidence frontier.

The claim classes are explicit: project identity, topology, configuration,
implementation status, dependency use, behavior, runtime state, structural
relationships, absence, and test inventory. `cognition.ClaimSummary.Coverage`
projects each class as `SUPPORTED`, `PARTIAL`, or `NOT_OBSERVED` from the same
ledger the answer audit reads; there is no second evidence store or planner
database. A runtime-state claim ("the service is running") needs a live runtime
observation, not configuration or source. A concrete test count needs a
complete current unscoped test inventory, not a README or metadata overview. A
structural relationship needs an observation that binds both endpoints.
Recovery is ordered as recovery → evidence update → answer audit → completion:
a corrected call may add evidence while the earlier request rejection remains
diagnostic history, and recovery never promotes a task to `PROVEN` by itself.

Component identity is derived from the path's project structure, never from an
arbitrary substring: a read of `product-service` cannot support a claim about
`order-service`, and a file called `api.go` inside `cart/` is not the API
gateway. Strong completeness wording ("fully implemented", "feature-complete",
"production-ready") additionally requires an observed, current, complete source
scope for the named component; one isolated file only supports a claim about
what that file implements. A capability list inside a status claim ("with CRUD,
Redis caching, graceful shutdown, and structured logging") additionally needs
source evidence for each asserted capability, and a mock/scaffold claim needs
the marker in the component's source. Dependency claims follow a separate
ladder: `DECLARED`, `IMPORTED`, `INITIALIZED`, `USED_IN_SOURCE`, and
`OBSERVED_AT_RUNTIME`. The completion audit applies the same boundaries, so an
unsupported runtime claim, an unobserved test count, an unbound structural
relationship, an absence claim without complete coverage, a concept absence
without a scoped proof, a documentation/configuration claim presented as
implementation, or a dependency declaration presented as use is
`NEEDS_REVIEW`. A behavioral claim also needs the matching verification class.
The completion contract records the class the user's stated outcome requires
(`TEST`, `BEHAVIORAL`, `VISUAL`, `MOTION`, `LOOP`, `COVERAGE`, or
`PERFORMANCE`); evidence
of a weaker class cannot satisfy it, and a carefully worded answer cannot bypass
a missing modality. `VISUAL` is independent of the motion ladder: a behavioral
or motion check proves the page ran, not how a surface looked, so only a
resolved-appearance observation satisfies it. A plain appearance request is
advisory and records a limited proof when the surface was not observed; an
explicit "verify visually" makes it required. A "no gap" outcome in a moving row
requires `COVERAGE`, not
only a closed cycle: the verifier samples the repeated cards at each phase and
fails when a viewport-spanning hole exceeds its tolerance.

The verification contract is decomposed into three evidence tiers
(`contract.DecomposeVerification`): **invariant** (a stable state independent of
time: file/diff integrity, schema shape, counters, persistent data, ordinary
build/test checks), **bounded temporal** (a property observed within a declared
polling or waiting window whose end state settled: `agent.TemporalEvidence`
carries start/end, timeout, poll count, and settled state; a single discrete
assertion is not temporal evidence), and **adversarial** (a negative property
proved by trying to violate it: no secret leakage, no scope creep, no mutation
outside a transaction). Requirements default to invariant for legacy
compatibility; requests that explicitly ask to wait, poll, or verify a bounded
eventuality, or that name a negative property, add a tier requirement. Evidence
carries `VerificationEvidence.Temporal` / `Adversarial`, persisted in
`cognition.Source` and matched by completion, acceptance, and sufficiency
through one `agent.VerificationTierSatisfied` rule: an ordinary check cannot
close a temporal or adversarial requirement, while an invariant requirement
accepts any valid stable evidence. `browser_live assert` with `timeout_ms` polls
until the state settles or the window expires and records the bounded window;
negative assertions (`absent`, `hidden`, `unchecked`, `text_not_contains`)
record adversarial evidence, optionally classified with `adversarial_kind`
(`secrets`, `scope`, `transaction`, or `negative`) so a negative check can bind
to the requirement it proves. Scope and transaction adversarial requirements are
also proved by runtime accounting: an out-of-scope or unattributed mutation, or
a host mutation outside an agent-tx transaction, fails them. Completion is also
causal, not merely existential: a request that repairs a stated rendered or
runtime defect must carry a failing observation of one target before the change
and a successful observation of that same target after it. Check evidence carries a target
identity derived from the subject under test: the observation family, the check
modality (motion, geometry, visual, page), the selector/URL/command, and the
normalized viewport set. Sampling counts, tolerances, max-gap knobs, and
timeouts are deliberately excluded from the key: they change how precisely the
same subject was observed, not which subject it is, so a stricter or adjusted
post-change check still matches its baseline. Distinct selectors, viewports,
modalities, or families still produce distinct identities. A passing check on a
healthy sibling is evidence for a different proposition. A negative target
constraint ("do not change the ticker") rejects a recovery on that component
even when its causal chain is internally consistent. A visual fix with an
attached reference must enumerate plausible animated components with `targets`,
then bind the chosen candidate id and reference in `verify`. The
reference-bound candidate selects the scope for a broad enumeration,
so unrelated animated elements do not become obligations. Every candidate in
that scope must be observed on the defect check before the first change;
exactly one must fail. No failure means no reproduced defect; multiple failures
are ambiguous. The recovery must match the subject identity, not its tuning
thresholds. Completion validates the unique candidate against the enumeration,
the observed selector, the reference artifact, and the component the request
names. Multiple distinct
targets failing before the change is an ambiguity and ends in `NEEDS_REVIEW`,
not a choice. A behavior claim that names a port must find that port in a
source observation for the named component, or in the command/address of a live
runtime observation; reading one service's listener does not prove another
service's port.

The Go backend is always available. The tree-sitter adapters are compiled only
with `cgo`; a no-cgo build keeps the Go path, reports other supported extensions
as unsupported, and never substitutes lexical exploration for structural
coverage. All four tools share the same freshness check, workspace path
containment, authority admission, tool-call budget, and child tool set. Their
evidence is advisory: it cannot mutate, execute, grant authority, or complete a
task. Structural results enter `cognition.EvidenceState` as structural
observations with snapshot, language, adapter, resolution, structural
completeness, project-scope completeness, and truncation provenance; test
associations are static, never coverage, and impact is static reachability,
never a behavioural claim. The per-language capability
and resolution table is
[`STRUCTURAL_LANGUAGES.md`](STRUCTURAL_LANGUAGES.md).

## Authority

The three workspaces are runtime authority boundaries, not UI modes. The
authoritative path is `workspace → capability policy → tool admission →
execution`:

- `workspace` owns the policy. `Ask` reads only; `Fuzz` reads and executes but
  cannot mutate; `Build` is the sole mutation authority. `Permits`/`Admit`
  decide, and `Authority` binds them to the agent loop.
- Production installs `Config.Authorize` (`securityGate`) as the **only**
  admission path. The loop evaluates every call through it before execution:
  GUARDED and DENY are terminal, APPROVE requires a fresh confirming
  evaluation, and AUTO executes directly. GUARDED is the workspace protecting
  a capability it does not hold; it is not an execution failure and is returned
  to the model as a `policy_guard` directive. The legacy `Admit`/`Approve` pair
  remains only for embedders that supply no authorizer; it is not the
  production path. A forbidden call is refused outright rather than offered to
  the user. The UI may display the workspace; it cannot grant capability.
- A tool may refine its capability per invocation through
  `agent.CapabilityReporter`; `bash` uses this to classify a shell command as a
  mutation (a redirect into the repository, a mutating program, a mutating git
  subcommand) so FUZZ cannot use the shell as a back door. A redirect to an
  absolute path outside the workspace is execution, not a source change: a local
  server may log to a temporary file without becoming a mutation.
- The execution plane enforces a deterministic workspace write boundary for
  shell commands independently of the model's spelling. A target the command
  itself names (a redirect, `rm`, `cp`/`mv` destination, `mkdir`, `chmod`,
  `sed -i`, `tee`, `dd of=`) is resolved against the command's tracked `cd`
  directory, including `..` and symlinks, and is refused before the process
  starts when it lands outside both the workspace and the operating system's
  temporary area. Temporary staging (`/tmp/nextapp`) remains execution, and a
  later copy into the workspace is the attributable mutation. This is a
  boundary for named targets, not a sandbox for arbitrary programs: command
  substitution, globs, and an interpreter whose own arguments are opaque remain
  residual risks. BUILD intentionally permits ordinary tool caches (npm, Go,
  cargo) to write outside the workspace; the journal diff attributes only the
  workspace changes those commands produce.
- The session records its workspace, project identity, and effective model.
  A resumed session restores its own snapshot rather than silently following a
  changed configuration.
- `$sup` is an ephemeral, context-light answer surface on the SUP model role: a
  dedicated path that sends a minimal system instruction plus the query through
  the shared provider transport, with no tools, no repository context, and no
  agent loop. Its conversation is never persisted and never enters the main
  history.
- Cross-workspace handoff is artifact-based: `workspace.Artifact` (plan,
  finding, change, verification) is validated and persisted per session; the
  `artifact` tool reads the live workspace on every call and enforces that a
  workspace only authors its own kind.
- `workspace.DecideTransition` owns the transition policy: stay, automatic
  BUILD ↔ FUZZ cooperation, or a human confirmation when ASK is crossed.
  `harness.SwitchWorkspace` remains the single authority move. `task.Handoff`
  records both human and control-plane transitions and their carried references
  in `progress.json`; it is recovery metadata, never a capability.
- The master task's persistent authority is `workspace.ExecutionContract`:
  an immutable origin plus the execution/mutation capabilities a human has
  authorized. It is stored in `progress.json` and consulted by
  `DecideTransition`; it is never an admission path. A BUILD-authorized task
  may use BUILD ↔ FUZZ freely, a standalone FUZZ task must confirm before
  mutation, and leaving ASK is always a human decision.

### Intent-aware turns

Authority is a runtime property, not a construction-time constant. Each turn is
classified deterministically (`workspace.Classify`) and analysed for capability
(`workspace.AnalyzeRequest`); `workspace.RouteTurn` is the capability guard,
`workspace.DecideTransition` is the transition policy, and the `authorityGate`
in `cmd/ohgo` is the single live authority that both loop admission and
subagents read at call time. Every automatic transition is limited to
BUILD ↔ FUZZ; crossing ASK is always a human decision, and removing the mode
prompt does not widen authority. A staged task also moves phase at the tool
boundary (`workspace.ToolCallTransition`), which re-authorizes the concrete call
under the new live gate before execution. Task origin and authorized
capabilities persist in `workspace.ExecutionContract`, so a resumed task never
substitutes the current role for its history.

The full matrix, state model, and invariants are in
[`WORKSPACE_AUTHORITY.md`](WORKSPACE_AUTHORITY.md). Semantic identity
(`workspace.Style`) is teal/violet/blue for ASK/FUZZ/BUILD; the hue is fixed
across themes while its depth adapts for contrast on dark and light terminals,
and it never participates in an authority decision.

### Intent grounding

Before a turn executes, `workspace.BuildIntentContract` attaches a deterministic
`contract.IntentGrounding` to the completion contract: action, named entities,
scope, expected outcome, constraints, assumptions, and ambiguities. It is built
from the user's text, never from model output, and grants nothing. The host
uses `RequestContract` and `AnalyzeRequestWithContext` to resolve a bare deictic
follow-up (`this project`) against an immediately preceding actionable request
and to classify plan operations (`execute_plan`, `edit_plan`, `reference_plan`,
`discuss_plan`); the current prompt remains authoritative whenever it states its
own action or question. TUI, REPL, and headless paths share this routing seam. The contract
is consumed at three seams: `agent.Loop` semantic admission refuses an
ungrounded mutating call before the security gate; `cognition` projects the
entities, ambiguity, and evidence-derived claim classes into the runtime state
block; and `agent.EvaluateTaskCompletion` calls `AssessGrounding` before
returning `COMPLETED`. Task persistence carries the grounding inside the
existing `IntentContract`. An execution instrument that frames a mutation
(`Use bash to modify main.go`) grounds the mutation in that clause; the same
instrument with a read or test infinitive remains non-mutating. An execution
directive that names a mutating transaction control action (`Call bash with
tx commit` or `tx abort`) keeps the execution completion contract but carries
mutation grounding so its writable tool call is admitted. The model-facing
control path refuses `tx commit --force`, so concurrent host drift cannot be
overwritten by a model override; conflict resolution remains a human action.
A complete recursive root inventory whose every listed file was read is a
complete source review: it can support broad architecture-absence statements
(no server, backend, or test file) without demanding another scan. Entity
mentions in contrasts or examples (`uses textContent, not innerHTML`,
`e.g. localStorage`) and unused-declaration reports are not invented-code
claims; mutation answers are judged by target and verification evidence
rather than the informational negative-claim audit. Turn routing is one shape
decision: `RepositoryFacts.ProjectName` gives a product/workspace fact question
repository scope without a structural facet, while lexical prose such as
`used by` or `what uses` is not a relationship facet. The structural
`InvestigationHint` is appended only for a non-conversational turn whose shape
needs relationship navigation, so the no-tools chat prompt and structural
routing guidance cannot contradict each other. The validation rules and
evidence facets are canonical in
[`INTENT_GROUNDING.md`](INTENT_GROUNDING.md); `$sup` is not invoked
automatically on the common path.

## The turn

One `Loop.Run` call is one turn:

1. Resolve the model once at startup (`resolveModel`: flag → settings →
   env → catalog default). Explicit flag/env names and static unknown models
   are errors, never silent fallbacks. A persisted settings model that a
   dynamic provider no longer lists was valid when saved and has since
   retired: startup reports the cause, falls back to a credential-backed
   replacement (same-provider verified-free alternatives first), and
   continues. The completion budget is the model's own ceiling, clamped,
   never a flat constant. Compaction runs first when the *projected* request
   (messages, system blocks, tool definitions, durable projection, expected
   output, and a safety margin) crosses the policy band.
2. Stream the assistant message; reassemble tool calls in emission order. The
   request context carries the run deadline, so a provider that accepts the
   connection and never answers is cancelled at the same wall-clock bound.
3. Approve each call (settings policy → hook → default deny; `--yes`
   skips), run approved calls with bounded concurrency, exclusive tools
   draining the batch on both sides.
4. Append results, repeat until the model stops calling tools or the
   wall-clock deadline (`--deadline`, default none) expires. Usage is added
   to the ledger per turn.

The caller owns the conversation: the REPL and the TUI accumulate history
across turns and rebase it from `Loop.Context()` after a run that compacted,
because re-appending to a pre-compaction list would resurrect summarised
context. `Loop.Context()` returns the host-projected conversation (including a
compaction rewrite) and drops narration, reasoning-only attempts, and withheld
drafts, so host history and the model context cannot diverge at the boundary.
Before building the next multi-turn request, the plain REPL, one-shot resume,
and TUI call `Loop.CompactHistoryToolResults`: oversized tool results from
earlier turns are replaced with bounded derived summaries (coordinate, size,
verdict, and a short preview), small results stay exact, and the original
payload is archived through the recall store when available. This is a
deliberate compaction rewind, not a per-request projection: the host owns the
transition, the persisted transcript remains the exact record, and the loop
does not restore the earlier bytes as a suppressed rewrite. It bounds
multi-prompt context growth without shrinking the current run's evidence.
Compaction itself is injected, never constructed in the loop. `agent.CompactWith`
prefers deterministic trimming and a state-first rebuild from
`agent.ContextProjection`; the semantic summarizer is the fallback, and `New`
refuses an enabled compaction with neither seam. The projection is supplied by
the control/continuity plane (`cognition.CompactionProjection`), validated
before use, includes the accepted `EvidenceState` summaries even when task
orientation blocks are present, and never includes model prose. Both the
full-screen host and the plain REPL build the manual `/compact` projection
through `cognition.TaskCompactionProjection` from the durable task state, so a
manual compaction does not degrade to a model summary while a checkpoint is
available. The default
compaction threshold is capped by `MaxContextTokens` (131,072 tokens) so a
large-window model compacts accepted evidence on a bounded working set instead
of replaying the full transcript until a percentage of its window fills it.
Replaced tool output is addressable through the `recall` tool. The full
contract is in [`TASK_CONTINUITY.md`](TASK_CONTINUITY.md) §5.1.

### Request shape and provider cache locality

The provider owns prompt caching; Ohgo owns nothing here. What Ohgo controls is
whether the next request repeats the bytes the previous one sent, because a
provider cache matches a **prefix**: the first changed byte invalidates every
cached token after it.

Every outbound request therefore has exactly three regions, in this order:

```text
stable prefix        system blocks (identity, environment, authority contract,
                     project card, project instructions, settings) + tool definitions
append-only history  user, assistant, and tool-result messages
runtime suffix       ONE ai.RuntimeStateMessage: the per-turn briefing
```

- **Nothing per-turn may enter the stable prefix.** `prompt.Build` renders it
  once per request from the same inputs; `Loop.system` returns it untouched and
  appends no context. Referenced files, the task continuity briefing, a standing
  proposal decision, and the projection's runtime state block are runtime
  context (`Loop.SetRuntimeContext`, `ProjectionResult.Runtime`), not system
  blocks: a volatile system block sits ahead of the whole conversation on every
  wire protocol, so it would make the provider re-read the history on every
  turn.
- **An `@` reference is resolved once, at the turn boundary.** The full-screen
  turn, one-shot run, and plain REPL share `tui.ResolveMentions`, so the
  composer's syntax and the request's attachments cannot drift. A text file
  becomes runtime context; a supported image is validated by its bytes and
  becomes an `ai.ImageContent` block on the user message. Image input is gated
  by `ai.Model.SupportsImages`: a text-only model receives the reference text
  and an explicit warning, never pixels it cannot observe. A reference that
  cannot be read or attached warns instead of contributing empty context.
- **The conversation is append-only within one session.** `Loop.freezePrefix`
  restores the bytes an already-sent message was first sent with and reports
  any projector rewrite it suppressed. A session identity change
  (`Loop.SetSessionID`) clears the prefix baseline and provider token floor.
  A user or assistant message that differs at an existing position — including
  a same-session edit, retry, or branch — is a new conversation baseline and is
  sent unchanged rather than overwritten by the old bytes. A tool result may be
  restored only when the projector actually elided that call on this request
  (`ProjectionReport.Elisions` or the request-vs-live rewrite); a host-mutated
  tool result is a new baseline too. Restoring the previous bytes over changed
  history would send the wrong request. A projection still bounds each result, but the bound is a function
  of the result alone (`ProjectorOptions.ExactKeepBytes`,
  `ProjectorOptions.StructuralKeepBytes`), never of the conversation's current
  length: aggregate growth is compaction's job, where reduction is a deliberate
  transition rather than a per-request side effect. Structural observations
  (grep, symbols, graph, refs, structure) keep their exact coordinates up to the
  structural bound and are then excerpted with the cut stated; a short summary
  is reserved for derived or transient evidence because discarding coordinates
  makes the model repeat the query.
- **The runtime suffix is a view, never state.** It is rebuilt per request, never
  persisted, appears exactly once, and is last so the model reads the current
  direction last. One-shot recovery directives (the answer request, protocol and
  execution-intent recovery) ride it too, so a stale "no tool is available" is
  never replayed into later history.
- **The tool block changes only for a capability or authority verdict.** The
  surface is part of the stable prefix, so removing one tool invalidates every
  cached token behind it. An *effectiveness* verdict — an inventory listing,
  a structure or retrieve ranking, or another investigate call cannot close a
  source-content gap, or a structural snapshot reports UNSUPPORTED for the
  repository's source languages — therefore stays in the
  request: `CandidateSet.Redundant` reports it, the runtime briefing states it
  next to the actions that can close the gap, and a call to one after an answer
  is continuation rather than evidence (`Loop.noEvidenceInBatch`). Withdrawing
  such a tool bought no behaviour and cost the whole prefix: a broad-analysis
  session that withdrew `glob`/`ls` on its fourth request reused 527 of 13,920
  bytes. With the verdict reported instead, the block is byte-identical for the
  exploration and the reused prefix grows to the closure request.
- **Compaction is the one deliberate prefix break.** It keeps the system prefix
  and tool definitions, rebuilds from durable state, and is reported as an
  expected rewind rather than a provider fault. Surface closure (answer, block,
  or complete) is the one deliberate change to the tool block, and it ends the
  run's exploration rather than continuing it. An answer-only request carries
  `tool_choice: none` with the empty surface: an omitted tool block is only a
  hint, and a model that answers it with a call spends the closing request on a
  refusal instead of prose. A forced answer also bypasses the pre-prose plan
  gate; the ordinary publication audit still owns what that prose may claim.
  A control call (`prepare_answer` or `conclude`) ends its batch: sibling
  calls emitted after it are continuation, not evidence, and are dropped from
  the live conversation and the stored turn before dispatch. The final two
  admitted turns are the answer window: a model that keeps surveying through
  the grant still receives prose-only requests, so a run cannot end with a
  tool result and no answer. A call emitted in that window is discarded, not
  executed; when it carries no prose the loop spends up to two same-turn
  retries for the answer, so a retry does not consume the turn grant. The
  publication review still governs the claims.
- **A provider's tool_choice dialect is discovered, not assumed.** The
  transports map the neutral choice to the provider's wire shape, but public
  models disagree on the accepted values: some accept only `auto`, others
  accept `auto`/`required`/`none` but no named function. A 400 that names
  `tool_choice` is a capability rejection, not a request failure. The loop
  removes the field in place and retries the same turn, preserving the
  guarantee the choice carried: a pinned capability remains the only offered
  tool, and an answer-only surface stays empty. The downgrade is latched for
  the run so later turns do not repeat the rejected shape. A rejection that
  does not name `tool_choice` retains the ordinary non-retryable contract. The
  same discovery applies to `reasoning_effort`: a catalog disable token may be
  absent from the upstream model's ladder, so a 400 naming that field retries
  with reasoning omitted and latches the omission for the run.

`agent.UsageLog` records one `CacheSample` per request — the provider's reported
input, output, reasoning, cache read/write, and the structural `RequestShape`
(system/tool/model stability, reused message count, suppressed rewrites, rewind).
`ClassifyCache` separates an **EXPECTED** drop (the request changed: system,
tools, model, or a rewind) from a **SUSPICIOUS** one (the request repeated the
previous prefix and still reused less, or a rewrite had to be suppressed). The
ledger is diagnosis only: it never controls construction, and provider cache
state is never authority. `/usage` renders the ratio, the uncached input, and the
verdict.

Transport detail: Anthropic carries `cache_control` on the final system block and
on the last stable conversation turn (its documented sliding-window pattern),
never on the volatile suffix; OpenAI-compatible and Ollama requests depend on the
provider's implicit prefix cache, so the guarantee they get is structural — the
prefix they receive is byte-stable between turns. The trace target is an initial
request with smaller, more useful context and a following request whose uncached
input is only the new bytes (observed: 30,518 input → 104 input with 31,296
cached tokens, ~99.7% reuse).

### Reasoning demand

Reasoning is a property of the work, not the role. Two requests under the same
authority can need radically different deliberation: "rename this variable"
needs none, while "refactor the task lifecycle without breaking continuity"
needs a deep plan. A fixed per-role effort makes ASK permanently shallow and
BUILD permanently expensive.

`cognition.AssessReasoningDemand` derives one of three internal levels —
`MINIMAL`, `MODERATE`, `HIGH` — from the completion contract and task state:
multiple targets or deliverables, named verification, a staged objective,
investigation capability, grounding breadth, material ambiguity, a terse
mutation whose scope is unresolved, a broad multi-clause objective, required
facets, runtime execution, and open todos/hypotheses/questions. These levels
are **not** provider values.

`cognition.ClampReasoningDemand` lowers the level to what the request can
afford: one remaining turn or model call is minimal; three or fewer cap high at
moderate; a context near its window drops one level, and 90% or more drops to
minimal. The clamp reads the live budget and measured request shape **before
every provider request**, not once per user turn. A high demand never implies
unlimited reasoning.

`cognition.ReasoningSetting` maps the demand onto the model's own facts:

```text
!ai.Model.Reasoning                 omit
MINIMAL + ReasoningDisable          send the native disable value
MINIMAL + published ladder          lowest rung (even when mandatory)
MINIMAL + no ladder / no disable    omit; never invent a level
MODERATE + published ladder         middle rung
HIGH + published ladder             highest rung
empty/unknown ladder                omit; never invent a level
```

`cognition.ResolveOff` resolves `/effort off` against the same facts: a
published native disable value is sent; a model with a published effort ladder
reasons by default, so the lowest rung is sent because omitting the field would
select the provider default, which can be the heaviest level; thinking is
opt-in on the Anthropic and Bedrock transports, where omitting the thinking
block is already a true disable; and a model with no published control omits
the setting rather than inventing one. A provider transport whose off token is
accepted even when the model ladder omits it (the OpenCode Go chat gateway
accepts `none`) carries that token on `ai.Model.ReasoningDisable` as a
provider capability, so off sends the native value rather than a rung.

The mapping is deterministic and uses only the catalog facts carried on
`ai.Model` (`ReasoningEfforts`, `ReasoningDisable`, `ReasoningMandatory`). The
composition root installs a `Loop` reasoning policy. The loop calls it before
each provider request with the remaining turns, model calls, context window,
and measured context. A run that starts with many calls can lower effort for
its last call, and a role handoff or newly recorded task state is seen by
the next request.

Effort precedence is per role:

1. an explicit role level or `off`;
2. the role's persisted `Auto` mode;
3. an invocation `--effort`/`--reasoning` flag;
4. the global reasoning policy;
5. otherwise demand.

An invocation flag yields to a runtime `/effort auto` for the active role for
the rest of the session, because the later human action is the more specific
decision. `/effort` validates an explicit level against the model the role
will call. `/effort off` minimizes thinking for that role: it uses the
provider's native disable value when one is published, the lowest published
rung when the model reasons by default, and omits the thinking block where
thinking is opt-in. `/effort auto` persists a role mode rather than clearing to
an ambiguous empty value, so a different role's profile or a new session cannot
silently turn demand off.
An automatic BUILD ↔ FUZZ handoff keeps the demand policy, not a raw level:
the next request remaps the same work onto the new model's ladder, so a level
that only the old model published is never sent.

A transport must omit an empty effort rather than manufacture `medium`. A model
whose reasoning is mandatory is never reported as disabled; it receives its
lowest published rung when one exists and omits the configuration otherwise.
The header renders a native endpoint level (for example `standard`) instead of
hiding it behind a fixed bundled vocabulary.

### Capability preflight

Before a turn is admitted, the control plane compares what the objective needs
against what this runtime can actually do:

```text
contract.RequiredCapabilities     read, and the operations the objective needs
agent.AvailableOperations(tools)  what the constructed tool set can perform
workspace.Workspace.Permits       what the live authority allows
```

`workspace.PreflightTurn` is the host-side verdict and
`cognition.CapabilityGap` the per-request one. Both are deterministic: no model
call, no repository probe, no second planner. A missing *mandatory* capability
(mutation, command execution) stops the turn before the provider is called and
is reported as `CAPABILITY_UNAVAILABLE` with a BLOCKED task — never as a model
failure, a verification failure, or a review. Reading is required but not
mandatory: an observation-free answer is already a review verdict the evidence
layer reports.

The contract's requirement is minimal on purpose: a documentation change does
not require command execution unless the contract itself requires a check, and
an undirected change is satisfied by either a create or an edit. Capabilities
are never derived from the workspace name (`BUILD implies write` is exactly the
inference this removes), and never from model output.

A capability answer is about the runtime, not the environment. `exec` being
available says the runtime can run commands; it says nothing about whether
`node`, `npm`, or a network exists. Environment facts stay the objective's own
work, discovered through the capability when the objective actually needs them,
and are not part of the preflight: probing every environment before every turn
would spend the tool calls the preflight exists to save.

### Provider stream normalization

`ai.Stream` is the canonical event boundary between a provider's wire
representation and the rest of ohgo. `Registry.StreamFn` is the production
adapter that crosses it: every provider stream is wrapped by
`ai.NormalizeStream` before the agent loop, authority gate, projection,
persistence, or TUI can observe it.

The rule is:

> Provider-specific model output is normalized into canonical `ai` events
> before it enters agent execution or rendering.

A transport failure that produced no model output is retried before that
normalization boundary. `agent.RetryPolicy` is the single policy: transient
statuses (408, 425, 429, 5xx) and network timeouts are retried with a bounded,
deadline-aware exponential backoff, honoring a provider's `Retry-After` up to
the cap. A request the provider rejected on its merits (400/401/403/404, a
context overflow, a cancellation) is never retried, and a retry re-issues the
identical request before any assistant message or tool call exists, so it
cannot duplicate a tool effect or spend an additional turn. Exhausting the
policy reports the provider failure; it never becomes completion. The loop
reports each `ProviderRequested`, `ProviderRetrying`, `ProviderFailed`, and
`ProviderRecovered` transition through `OnProviderActivity` before it sleeps,
so the UI names the measured status, attempt, and backoff instead of showing
"preparing workspace" through a hidden retry window.

Draining is mandatory for every stream consumer. `Stream.Result` alone blocks
while a producer fills the event channel, so a consumer that waits for the
final message without consuming `Events` deadlocks once a response exceeds the
buffer. `ai.DrainStreamHooks` is the one implementation: it selects on both the
event channel and the caller's context, so cancellation is observable even
when no event is ready, and it applies `ai.DefaultStreamIdleTimeout` (five
minutes of inactivity, not total generation time). A silent transport therefore
ends in `PROVIDER_STALLED`, a recoverable review verdict, instead of an
indefinite busy state. The context summarizer and every other production
consumer use the same drain path.

Streamed tool-call argument JSON is decoded once the call closes. A payload
that ends before the JSON value does is not a generic transport error and not
an execution failure: `ai.ToolCallArgumentError` records the tool, whether the
payload was incomplete or malformed, the raw accumulated size, the provider's
raw finish/stop reason when one arrived (or `unset`), and whether the provider
reported its output ceiling. No call from that turn is dispatched. The agent
loop spends a bounded recovery request asking for complete arguments; an
output-limit truncation uses a dedicated directive that forbids resending the
oversized payload and requires a small complete skeleton followed by separate
smaller edits, and gets one bounded second attempt.

An incomplete tool call also arms a harness-enforced raw argument-JSON byte
cap for the same session/task (`ToolArgumentRecoveryLimit`, default 64 KiB).
The default is a floor sized for an ordinary source-file write: when an
incomplete call was not an output-limit truncation and its observed payload
already exceeded the floor, the armed cap rises to twice that payload so a
complete retry is not cancelled below the bytes it had already produced. An
explicit `ToolArgumentRecoveryLimit` is honored verbatim. The cap persists
across `Run` calls within the task, so a user continuation cannot reset it and
repeat the same oversized write. On subsequent requests the stream drain
observes `EventToolCallDelta`; when a call crosses the cap it cancels the
provider stream before the rest of the completion is produced, and returns a
typed `LimitExceeded` argument error. That is a runtime bound, not model
advice: the recovery directive names the byte limit and requires a complete
call under it (skeleton first, then smaller edits). It gets a bounded attempt
and then stops, so a model that ignores the directive cannot consume another
full output ceiling or loop indefinitely. A small complete call under the cap
still executes normally.

The cap counts the raw argument JSON bytes of one call only (not a batch
total): JSON escaping and UTF-8 bytes count as they appear on the wire, the
same measure used by `ToolCallArgumentError.ArgumentBytes`. Its lifecycle is
explicit: a new session, a new task, `SetModel`, `SetSessionID`, `/new`, and
verified `/undo`, `/redo`, or snapshot restore clear it. Switching models or
sessions therefore does not carry a previous model's output-cap incident into
a fresh capacity or workspace state.

The retry request carries `ProjectionRequest.ProtocolRetry`: a failed stream
produced no completed turn, so the control plane must not charge the
verification/observation windows or render a closed surface while the model is
correcting the call. If recovery is unavailable or spent, the run reports
`TOOL_CALL_INCOMPLETE`, a non-terminal review carrying the
`tool_call_incomplete` conclusion (not a closed tool surface), so earlier
mutations and the task checkpoint remain authoritative.

### Execution envelope

The harness, not the model's output discipline, owns the per-call contract.
`agent.ExecutionEnvelope` is derived from declared `ai.Model` capability fields
(`EnvelopeForModel`: `MaxOutputTokens × 4` raw argument bytes, clamped to
16–128 KiB; default 64 KiB when unknown; 12-level nesting depth; 4096 JSON
values). It never branches on model id, provider name, or a per-model table,
and it is enforced whether or not a call previously failed:

- **Stream cap.** Every request drains with the tighter of the post-failure
  recovery guard and the model envelope (`effectiveArgumentLimit`), so an
  oversized payload is cancelled at the physical limit instead of spending the
  rest of the model's completion ceiling.
- **Complete-call validation.** After schema validation and before any hook,
  authorization, or execution, `ExecutionEnvelope.Validate` rejects a call
  over the byte, depth, or node bound as a `ToolFailureInvalidArgument`
  contract rejection: nothing runs, the projection treats it as an invocation
  correction, and the result carries the measured bound plus a deterministic
  `FragmentPlan` in `Details.envelope.plan`.
- **Idempotency keys.** Every side-effecting call (mutate, execute, delegate,
  external, configured) receives a harness-issued `IdempotencyKey` derived
  from the task/session scope, tool name, and canonical arguments. It is
  passed to the tool as `Context.IdempotencyKey`, reported on
  `ToolOutcome.IdempotencyKey`, and attached to map-shaped result details.
  Only the most recent completed mutation stays replayable within the task:
  an immediately repeated identical call replays the recorded result (with
  `Mutates: false`) instead of executing the effect twice; a later mutation or
  a verification attempt supersedes the record, so a deliberate new call after
  a check executes normally. The key is an identity, never an authority — a
  non-replayed call still crosses every gate.
- **Transaction fragmentation and handoff.** A complete call over the byte
  bound with one isolatable top-level string field yields a `FragmentPlan`
  (field, fragment byte budget, minimum count, transaction key). The model
  sends the same tool call once per fragment with the reserved top-level
  `__envelope` object `{field, index, key, final|total}` and that portion in
  the field; the harness strips the metadata before schema validation, stages
  each fragment (`Result.EnvelopeFragment`, no `Mutates`), returns the next
  index and transaction key as the handoff, and executes one logical call when
  the final fragment arrives. Fragments must be contiguous, carry consistent
  base arguments, and stay within `MaxEnvelopeFragments` (64) per transaction
  and `MaxPendingEnvelopes` (8) open transactions per task. A staged fragment
  is transaction progress, not repository evidence or a failed action; a pause
  carries pending fragments in the 3-tuple handoff (`write fragment 1/3 staged
  (12000 bytes)`) and removes them when the assembled call completes.
- **Model capability as scheduler input.** Hosts derive projector budgets with
  `cognition.ScheduleForModel(model)`: a model whose execution envelope is
  below the default receives bounded extra verification turns and quarantine
  probes. The capability fields are the input; the model id is ignored, and a
  smaller envelope never lowers a verification step or the proof bar.

Native tool calls and serialized tool calls inside assistant text are two
transport representations of the same logical intent. Both converge on
`ai.ToolCall`. A recognized serialized envelope is converted at the boundary;
it is not executed there. The resulting call still passes through grounding,
authorization, budget, execution, evidence, failure classification, and run
outcome exactly like a native call.

Recognition is an incremental, bounded state machine:

- Opening and closing markers may be split across arbitrary provider chunks;
  an ambiguous suffix is retained, never rendered, until it is resolved.
- Ordinary text continues streaming; only a possible marker prefix is held
  back, so normalization does not buffer the whole answer.
- Recognized protocols live behind a small registry in `provider/ai`. Another
  provider representation is a new descriptor there, never a TUI or execution
  change and never a model-id branch.
- A complete envelope is consumed only when its payload parses into canonical
  tool calls. A recognized envelope that is malformed, incomplete, oversized,
  duplicate, or otherwise ambiguous becomes a bounded diagnostic record, never
  assistant prose: the provider's serialization is not persisted as an answer
  and no call is fabricated. The message is marked as protocol residue, so
  completion reports `NEEDS_REVIEW` instead of success.
- A registered tag with a provider decoration is the same family. When the body
  uses a grammar the runtime understands (JSON, the XML invoke form, the
  equals-delimited `<function=name><parameter=key>` form, or the id-decorated
  key/value form), a decorated `<tool_call>` spelling is decoded with that
  grammar into the same canonical call; the decoration itself is ignored and
  grants no authority. The call still crosses authorization, schema validation,
  and execution like any native call. The id-decorated form suffixes every tag
  with the same fabricated id after a colon
  (`<tool_calls:ID><tool_call:ID>name<arg_key:ID>key</arg_key:ID>` +
  `<arg_value:ID>value</arg_value:ID></tool_call:ID></tool_calls:ID>`); the
  plural wrapper is a distinct marker so its close cannot be confused with an
  inner `</tool_call:ID>`. If the body cannot be decoded, the envelope is
  consumed as one malformed or unsupported-envelope diagnostic and is never
  fabricated into an executable call. At an answer boundary, where no evidence
  tool is offered, the one bounded recovery asks for the prose answer from
  observed evidence rather than a canonical call the surface no longer offers;
  the diagnostic is never committed as the answer.
- Every failed decision also becomes a structured
  `ToolNormalizationFailure` on the assembled message: `INCOMPLETE`, `INVALID`,
  or `UNSUPPORTED`, with the provider, protocol, a sanitized reason, a bounded
  raw fragment for audit, and recoverability. The raw fragment is never executed
  or shown as assistant text. The loop classifies a run whose envelope never
  resolves as `TOOL_NORMALIZATION_FAILED`, after at most one bounded recovery
  request that asks the model to re-emit the operation canonically. Malformed
  syntax therefore cannot reach authorization or execution, and the retry
  cannot become a loop.
- The model announcing an action in prose is a separate lifecycle state. If a
  turn contains an execution promise and no tool call, the loop spends one
  bounded recovery request asking for the actual call. If the next turn still
  has no call, it reports `EXECUTION_INTENT_WITHOUT_TOOL`; the prose is never
  interpreted as a command. A turn with neither text nor a call reports
  `NO_MODEL_OUTPUT`. A turn the provider stopped at the output ceiling before
  any call or visible text reports `OUTPUT_TRUNCATED`: the model was still
  writing when the budget ran out, so the one recovery raises the completion
  budget to the model's own ceiling instead of repeating the truncated request.
  All are review verdicts, never execution evidence.

### Outbound message contract

The canonical message model is validated before any transport serializes it.
`ai.ValidateMessages` is the provider-independent contract:
`ai.Registry.StreamFn` enforces it once at the production boundary, and the
agent loop enforces the same check with per-message provenance (`history`,
`user`, `assistant`, `tool_result`, `recovery`, `synthetic`) before opening a
stream.

- A text content part always carries a non-empty string. An empty part is a
  construction defect, not "no output": an empty tool result is encoded as an
  empty string content, never as a text part without text.
- A user turn has at least one sendable block.
- An assistant turn has non-empty text or a complete tool call (id and name).
  Reasoning alone is display content, never conversation content: a turn that
  produced only reasoning stays in the run's turns as an observation, and
  `agent.ConversationMessages` excludes it when a host rebuilds the next
  request. That single projection is shared by the live history, persistence,
  and session replay.
- A tool result names the call it answers.

A violation is `agent.ErrInvalidProviderContext` — an internal
construction/serialization failure reported before the provider call, naming
the message index, role, provenance, and issue kind. It is never translated
into an empty text part, dropped silently, weakened, or retried, and no adapter
fabricates content to make an invalid message sendable. Adapters emit a
canonical empty shape only where the wire protocol allows it (an assistant turn
with tool calls omits content; a tool result with no output is the empty
string).
- The registry recognizes the provider's observed spellings
  (`<dotsfunctioncall>`, `<dots_function_call>`, and their mixed closing
  markers) as one protocol family. A new spelling is a descriptor there, never
  a TUI or execution change.
- LongCat's `<longcat_tool_call>` envelope is registered in both documented
  payload shapes: a JSON function object and LongCat 2.5's bare tool name
  followed by `<longcat_arg_key>`/`<longcat_arg_value>` pairs. The template does
  not XML-escape string values, so the key/value form is parsed as a bounded
  token grammar rather than XML. A malformed or incomplete LongCat envelope
  follows the same diagnostic-and-residue rule as every other protocol.
- Recognition is family-based, not spelling-list based. An opening tag that
  names the dots/call family but is not a registered descriptor is consumed
  through its family closing tag, replaced by one bounded diagnostic, and
  marked as residue. Because the family prefix and the closing tag are subject
  to the same retained-suffix rule, this holds under arbitrary byte
  fragmentation, including one byte per chunk; an unterminated family opening
  is bounded rather than buffered without limit.
- Markdown quoting is content, not residue: protocol-looking text inside a
  fenced block, an inline code span, or after a backslash escape is preserved
  verbatim and is not executed. Raw provider bytes outside a quote are protocol
  and are never published. The distinction is lexical and deterministic; it
  does not depend on a second model call or on provider identity.
- Text/tool ordering is preserved, including multiple and interleaved calls.

The TUI receives only canonical assistant text and tool events. It does not
parse protocol markers, and `internal/architecture` fails the build if provider
tool syntax appears in production presentation code.

Reasoning is a distinct canonical channel, not prose the renderer mines for a
marker. `EventThinkingDelta` reaches the runtime through its own hook
(`ai.DrainStreamHooks`), becomes its own presentation block, and is collapsed
by default into a one-line badge (`+ Thought · 1.1s`). The badge's `+`/`-`
marker is the disclosure affordance: the shared presentation-only Ctrl+O chord
or a click expands it to `- Thought · 6.5s` and a `│`-guided, muted amber
italic body, bounded so one long trace cannot displace the answer. The completed
`AssistantMessage` keeps the same thinking block, so a resumed transcript
renders it without re-parsing provider output.

Reasoning is transient activity with the same convergence rule as a tool.
Applying the answer disposition reconciles every open trace before the answer
(or its withdrawal) becomes visible. `AssistantDone` and `TurnCancelled`
reconcile any trace still open and terminalize any call that never reported an
outcome, so a terminal run owns zero live activities. The renderer projects the
stored lifecycle; it never infers completion from elapsed time, spinner state,
prose, or the absence of deltas.

## Completion, task state, and exit status

Completion is a state transition, not the model's stop reason. The one
authoritative evaluator is `agent.EvaluateTaskCompletion`; every production
path that reports a task outcome calls it with the contract built from the
user's request before execution and the evidence the runtime observed.

- **Target semantics.** `contract.Target` distinguishes `technology`,
  `repository`, `command`, and `resource` from the filesystem kinds
  `path`/`symbol`/`package`. A technology target describes the desired result;
  it is never a path and completion never requires a changed filename to contain
  it. `IntentContract.MutationScope` is the separate dimension that says where a
  persistent change is allowed: `workspace` for a migration or behavioural
  objective, `paths` (files and directories) only when the request named a
  filesystem boundary.
- **Mutation provenance.** A shell command can change paths its own text never
  names. The host edit journal captures the workspace before the first batch
  that can change it — a mutating call, or a write-capable execution whose
  command text cannot prove otherwise — and observes the workspace again after
  that batch (`agent.WorkspaceObserver`), so an opaque interpreter's write is
  attributed to the call that ran it while the run is still in progress, with
  the changed paths and a unified diff on its tool result. A verify command
  check is an arbitrary process and therefore opens the journal; a browser,
  HTTP, or service-only verify plan is observation-only and does not. The
  journal carries the absolute run position of the first mutating call
  (`OutcomeIndex`), not a compacted turn index, so an earlier read-only batch
  cannot move a later change before a baseline. Runtime-owned paths under
  `.ohgo/` (and `.git/`) are filtered from attribution: a checkpoint or ledger
  write is not the requested repository change. `agent.MutationProvenance`
  carries the run's diff, the checkpoint identity, and the mutation position
  into completion. Each change is classified `EXPECTED`, `UNEXPECTED`,
  `UNATTRIBUTED`, or `OUTSIDE_WORKSPACE`. A tool's own `AffectedPaths` is direct
  evidence; the journal observation attributes the rest. An execution the
  journal did not cover leaves the change unattributed and `NEEDS_REVIEW`,
  never silently accepted. The tool's own final transcript report runs before
  the observation exists, so the observed outcome is republished against the
  same call id; the transcript updates that block with the diff instead of
  leaving the opaque write invisible until a later native edit. The same
  journal diff is folded into the durable evidence state, so a shell-only
  mutation can support the task's completion proof. An explicit tool mutation
  is authoritative for its path: the journal is fallback evidence for paths no
  outcome named, so a journal boundary opened by an earlier executing batch
  cannot move a later observed edit before a pre-change baseline. The diff
  compares two captures under the same workspace definition: a
  path that only became ignored (or visible) because the run edited
  `.gitignore` is not reported as an edit, because its content did not change.
  The journal also stamps each checkpoint with the durable task identity the
  run belongs to. Explicit `/undo` and `/redo` therefore move one task boundary
  at a time: a task that produced several checkpoints is restored from its first
  pre-state to its last post-state, and a redo stack entry remains grouped the
  same way. The recovery store's existing integrity scan still runs first, so a
  manual edit after the checkpoint blocks the operation without overwriting it.
  When an undo closes a review or completed task, the task is marked `UNDONE`
  and is no longer resumable; the workspace evidence must not be resurrected
  through a stale task checkpoint.
  Two consecutive failed mutation attempts on the same target capture an
  automatic workspace snapshot outside the undo timeline. `/restore` lists
  those snapshots and requires an explicit confirmation before overwriting
  drift; the restore verifies the stored tree and blobs, captures a
  pre-restore backup snapshot of the overwritten state, and reports completion
  only after a post-restore hash scan. It never rewrites conversation history
  or task state; a resumed review still needs `/task resume` to re-validate
  hashes and re-arm the surface. `/undo` and `/redo` remain timeline moves and
  may block when a restore has changed the live state away from their expected
  checkpoint.
  Per-edit refusal stays conservative and lexical (plus `encoding/json`
  validity): it must not block a valid intermediate edit with a parser that
  sees an incomplete file. Before a run settles, the host-supplied
  `CompletionInput.SourceSyntax` gate parses the changed Go files with
  `go/parser`, JSON with `encoding/json`, and JavaScript/TypeScript with the
  compiled tree-sitter adapters already owned by `internal/intelligence/ast`.
  A parser rejection is a concrete review reason naming the path, parser, and
  first located issue; unsupported languages, missing files, and oversized
  generated files are skipped rather than guessed. A build without the
  compiled JS/TS adapters may opt into the host fallback
  (`finalSyntax.externalJSFallback`): `node --check` for JavaScript and
  `tsc --noEmit` for TypeScript, using the project's nearest `tsconfig.json`.
  Missing binaries, checker timeouts, and diagnostics for unchanged files are
  skipped, never treated as source rejections. The flag is editable through
  `/settings → VERIFICATION → JS/TS fallback`; the checker reads the live
  setting, so a toggle affects the next completion without a restart. The gate
  is not a new verification class and does not satisfy a behavioral check by
  itself.
- **Evidence.** A mutation objective needs an observed target change and a
  successful verification after it. An additive behavioral request is a claim
  that the behavior was absent: the same target must be observed failing the
  requested observation before the first change and passing it afterwards,
  otherwise a pre-existing effect could be reported as the addition. The
  mutation surface stays closed until that baseline exists; a baseline taken
  after the change cannot establish attribution and the run is `NEEDS_REVIEW`.
  The baseline target need not appear in the `targets` enumeration: that list
  is a discovery hint over animated components, and only a reference-bound or
  explicitly narrowed scope filters the diagnosis. A negative instruction
  ("do not claim a continuous loop") is not a requested observation; only the
  non-negated clauses define the outcome the check must measure.
  The check tool stays offered for that baseline even after the no-progress
  window closes, because a URL or service error is recoverable; pure
  observation tools stay closed. The recovery is bounded: after
  `MaxBaselineRecoveryTurns` projections without the baseline action the
  terminal projection carries an `UNRESOLVED` conclusion naming what completed,
  the missing baseline, and the service-less `verify` retry. A tool-less turn
  therefore cannot end with only a hard-stop footer or an internal planning
  thought.
  An execution authorized read-only is not a
  potential mutation, so an investigation probe cannot create a verification
  debt. A captured host journal adds a stronger proof: it pins the workspace
  identity at the check and again at run end, so a write-capable probe after the
  check (`git status`, a network fetch) cannot reopen the obligation when both
  identities are equal, and an unclassified execution that changed an
  already-expected path still reopens it when they differ. The identity is the
  source receipt: captured source files, modes, and kinds, excluding generated
  build outputs (`out/`, `dist/`, `build/`, `.next/`, `*.tsbuildinfo`, and
  similar), so a rebuild output rewrite does not invalidate the checked source
  state. The loop stamps that receipt on the passing check's verification
  evidence so the bounded re-verification continuation compares the current
  source identity instead of re-asking for a check that already covers the
  source. Without a captured journal, a write-capable execution owes a later
  check because its effect cannot be proven. A checkless execution objective needs a process that
  reached a successful terminal state (`Executes` + `Finished`); a started
  background spawn is not evidence. A **runtime** execution objective (`run this project`,
  `run the app`, `npm run dev`, `start the dev server`) is stronger than that:
  the contract records `ExecutionRuntime`, and completion requires the runtime
  itself to be observed. A finished environment probe such as
  `node -v && npm -v` is real execution, but it is not the requested execution,
  so it cannot prove the objective. A service-execution signal requires a
  runtime object or an explicit service phrase; a one-shot check command inside
  an investigation (`run go test ./...`) is a probe, so it keeps the contract
  informational and preserves the conclusion requirement. The only accepted
  observation is the `Runtime` evidence a successful `verify` plan reports: the
  service reached readiness, at least one check passed against it while it was
  alive, and it did not exit mid-verification. An informational objective needs non-empty
  visible assistant text in the final turn that passes the claim/evidence
  audit; empty or whitespace text is
  `NEEDS_REVIEW`. The evidence-integrity, claim-scope, and claim-audit rules are
  canonical in [`INTENT_GROUNDING.md`](INTENT_GROUNDING.md) §4.5–§4.6, and the
  per-turn answer disposition and publication transaction are canonical in
  [`UNIFIED_INTELLIGENCE.md`](UNIFIED_INTELLIGENCE.md) §12.7. A request that
  explicitly required external knowledge also needs a successful external
  observation; a local answer does not satisfy it.
- **TUI task path.** `task.Begin` persists the contract, the pre-run target
  snapshot, and later the review reason; `NEEDS_REVIEW` is non-terminal.
  Continuation, rework, and `/task cancel`/`/task accept` semantics are canonical
  in [`TASK_CONTINUITY.md`](TASK_CONTINUITY.md) §1.1–§1.2 and
  [`WORKSPACE_AUTHORITY.md`](WORKSPACE_AUTHORITY.md).
- **Limited verification is a completed state, not a review.** A recorded
  `Limitation` with no `Verified` entries leaves the headless verdict
  `COMPLETED` and exit status `0` while `Task.ObjectiveState` reports
  `COMPLETED_LIMITED_VERIFICATION`; a failing check remains a review boundary.
  Contract details are canonical in [`TASK_CONTINUITY.md`](TASK_CONTINUITY.md)
  §9.5; the runtime projection is in
  [the sufficiency section](#evidence-sufficiency-and-the-exploration-stop).
- **Fix status and proof status are separate.** `agent.Proof` records what the
  runtime established (`IMPLEMENTED`, `BEHAVIOR_VERIFIED`, `VISUAL_VERIFIED`)
  while `Completion.State` records whether the objective is satisfied; an
  informational objective proves its answer through `Proof.Answer` rather than a
  change tier. The proof and visual-verification boundary is canonical in
  [`TASK_CONTINUITY.md`](TASK_CONTINUITY.md) §9.5.
- **Phase completion.** A turn under ASK/FUZZ may complete only the
  informational phase of a contract that needs BUILD, leaving the task
  `RUNNING` (`ACTIVE`) with no proof rather than `NEEDS_REVIEW`. Phase contracts
  and continuation are canonical in
  [`WORKSPACE_AUTHORITY.md`](WORKSPACE_AUTHORITY.md) and
  [`TASK_CONTINUITY.md`](TASK_CONTINUITY.md) §9.5.
- **Task context.** Structured role-independent context is persisted in the
  checkpoint, assembled for the active role only, and never grants authority or
  completes a task; see [`TASK_CONTINUITY.md`](TASK_CONTINUITY.md).
- **Headless paths.** `ohgo run` and the plain REPL use the same evaluator,
  print one verdict (`COMPLETED`, `NEEDS_REVIEW: reason`, `PAUSED: reason`,
  `FAILED: reason`, or `CANCELLED: reason`), and attach the same durable task
  controller as the full-screen UI. Task identity, evidence, review state, and
  completion proof persist under `.ohgo`; `/task` reports the current task in
  the plain REPL, and `/new` detaches it. The bare `runHeadlessTurn` helper
  remains stateless for embedders and tests. `ohgo run` exits `0` completed,
  `2` review, `3` paused, `1` failed, and `130` cancelled.
- **Background evidence.** A spawn reports `Executes` but not `Finished` and
  not `Mutates`. `wait` reports a finished job as `IsError` when it timed out
  or exited non-zero, reports a mutating job's mutation, and reports
  verification only for a successful recognised check. An un-awaited job is
  outside the completion boundary. A `verify` result is different: its service
  reached a declared readiness state, its checks ran, and cleanup completed, so
  it reports `Executes` + `Finished` + `Verifies` only when every non-optional
  check passed. A passing plan with a service also reports `Runtime` evidence
  (command, owned pid, observed address, passing-check count); a command-only
  plan does not, because no live process was observed. A service start failure,
  a failed check, a service that exits while checks run, or an unavailable
  optional browser never produces verification or runtime evidence.
- **Cancellation.** The TUI turn owns one atomic terminal claim shared by
  Ctrl+C and the post-run transition. A cancellation that wins turns the
  action into `PAUSE`; a completion claim that wins first is not rewritten.
  Graph traversal checks cancellation every 256 edge inspections and returns
  the context error, never a truncated success.

### Evidence sufficiency and the exploration stop

The projector (`control/cognition`) maintains what the runtime knows, not what
the model said. Two properties keep the loop honest and small:

- **Required knowledge is derived from the request.** A question about this
  repository's behaviour ("does this workflow run automatically?") declares a
  `repository_overview` need, satisfied only by a content-bearing observation: a
  file read, a search that returned content, or a structural query. A directory
  listing is structure, not an answer. The final projection's sufficiency
  verdict vetoes completion, so a model that answers without observing the
  repository is `NEEDS_REVIEW`, not `COMPLETED`. A general knowledge question
  declares no such need. The evidence state's byte bound evicts transient
  diagnostic command logs before content-bearing file reads and listings,
  because those observations are what the declared needs are satisfied by; a
  long investigation must not erase its own answer evidence while retaining
  dozens of shell transcripts. The newest observation satisfying each required
  evidence facet is retained alongside proof and conflict items, so later file
  reads cannot turn an established structural relationship back into `MISSING`.
- **Known workspace facts are surfaced before they are re-queried.** The cheap,
  model-free root probe already knows the project's markers, detected
  languages, root entry count, and a bounded list of text sources (root first);
  the runtime state block carries that bounded line so the model does not spend
  a tool call rediscovering its own environment. When the evidence holds no
  source content yet, the block's first guidance line names up to three unread
  probe files (`UNVERIFIED: no source content observed yet — read X, Y, or Z
  next`) before the status vocabulary, so a weak model acts on a concrete target
  instead of narrating `INSUFFICIENT`. The directive is an offer, never
  evidence: it appears only while a read tool is offered, names no file the
  evidence already holds, and the read still has to happen. The probe is
  orientation; completion still requires an observation.
- **A local model receives the same contract in less prose.** Tool descriptions
  are cut at the first sentence for a local model (bounded at 220 bytes); the
  parameter schema is byte-identical to the cloud surface, so no argument
  meaning changes. The budget measures the compact form the provider actually
  receives, keeping the window allocation and the request in sync. Measured
  static cost falls from 9.2k to 7.2k tokens for BUILD, 8.7k to 6.6k for FUZZ,
  and 5.6k to 4.0k for ASK.
- **An accepted answer plan closes the evidence surface by design.** A call
  emitted after `gate.answer_plan_accepted` is refused as `AnswerRequired`
  (capability unavailable) specifically to end the tool loop and elicit the
  final answer; it is not an `invocation_rejected` failure. Completion and
  repair accounting exclude this refusal from rejected/pending repair counts,
  and a non-compliant model that ignores the closure reports the accepted-plan
  gate rather than a misleading "did not submit a corrected action".
- **A model's terminal verdict does not outrank an open contract.** A FINAL
  `conclude`, like any control observation, is a proposal. If the control
  plane's evidence gap is non-empty, the loop keeps the evidence surface open
  for one corrective turn instead of forcing prose the completion review will
  withhold; the `conclude` result names the same gap and the next projection
  repeats the concrete next observation. Once a terminal conclusion opens the
  answer boundary, `conclude` leaves the offered surface; a stale repeat is
  refused as no-progress. A SAFE/BUG verdict recorded without observed
  execution or reproduction is a candidate finding (static, unverified) and
  completes with a stated limitation, not `PROVEN`.
- **A coordinate and a concept are different claims.** A slash compound is not
  a filesystem path by itself. A token with a file extension, a following path
  noun ("directory", "file"), a direct path verb/preposition, or backticks is a
  literal target and requires `target_state` (plus `target_content` when the
  request asks for contents or inspection). A compound such as
  `order/checkout flow` names a repository concept instead: it declares
  `repository_overview`, not a literal target, because the answer lives in
  whichever implementation files realize the flow. An explicit literal path is
  still satisfied only by that coordinate; a parent listing does not prove an
  inspected directory's contents. A well-known dotfile typed without its
  leading dot (`gitignore`) resolves to the file (`.gitignore`) instead of
  becoming an unbounded objective.
- **Breadth is semantic, not a phrase list.** A repository subject ("this
  project", "the codebase", "the system", including a modified form such as
  "this Go e-commerce project") combined with an
  understanding/overview/architecture concept declares a `repository_survey`
  need. A project with source code needs the entry point plus at least one
  implementation file it leads to: two implementation observations are the
  minimum relationship pair, and one read plus a structural inventory is a file
  count rather than a model of the code. A repository whose structural snapshot
  reports exactly one source file is fully observed by reading it. A project
  with no source code instead needs two content observations, because the
  answer describes documentation rather than implementation — or, when the
  workspace has no source files at all, a complete untruncated structural
  inventory: an asset-only repository has no declarations or edges, so its
  inventory is the parsed structure the survey asks for. A partial or
  scope-incomplete inventory never stands in for it. A test inventory is not
  part of every broad account: a test-file count advertises the semantic query
  in the evidence frontier, but the survey owes the suite only when the request
  asks about tests. The rule is not a
  depth target: after the entry pair, the model decides which relationships are
  material, and a structural query is evidence for those relationships rather
  than a substitute for the source read. A named
  coordinate, a specific artifact ("this project's license",
  the test suite, one file), or a named repository concept ("the checkout
  flow") stays targeted even when the sentence contains a broad verb. A
  documentation path introduced by a provenance phrase ("facts documented by
  the README", "according to the README") attributes one class of claims
  rather than naming the subject, so it does not narrow a project-wide account
  that names the repository itself. The
  classification is deterministic and derived from the objective and the
  contract's targets and concept entities, so unusual wording does not fall
  back to the single-observation policy and narrow questions are not forced
  into a repository-wide survey.
- **A path-scoped mutation already has its coordinate.** When a mutation names
  a concrete path, the path is the edit boundary; completion re-resolves every
  named symbol after the change, so the run does not also demand a separate
  `symbols` lookup before editing. A targetless mutation keeps the coordinate
  requirement. Once a targetless change is observed, its pre-action
  implementation observation is no longer required: the change cannot be
  undone, and verification is the remaining gate. Without that transition a
  configuration edit such as `.gitignore` could loop forever, because only
  source content satisfies the observation and the edited file is not source.
- **A conceptual mutation branch is bounded by its check.** A mutation that
  names no literal target but does name a repository concept and an explicit
  check ("investigate the checkout flow; if confirmed, fix it and run the
  tests") becomes a behavioural objective. It still requires an observed change
  and a successful check; the concept is a scope, not a synthetic path.
- **Failure is durable evidence, not a transient error string.** Every failed
  execution is recorded under `agent.CallSignature` with its target, failure
  class, and retryability. The taxonomy separates request-level rejection from
  capability health. Invalid arguments, an invalid selector, an invalid target
  (a directory where a file is required, a binary read as text, an unreadable
  path), an unknown tool, an unsupported operation, an authority denial, budget
  exhaustion, and stale evidence are request-level: the operation was never
  exercised with a valid request, so the capability remains available. The
  identical invocation is refused after one rejection, a corrected invocation
  has a different signature and is eligible immediately, and the rejection never
  trips a provider or task circuit breaker. A tool that ran and returned an
  error without a class is the same boundary: the loop records it as
  `tool_invocation_rejected`, because the only fact an unclassified result
  establishes is that this invocation produced no result. Capability classes
  keep their own policy: authentication, not-configured, and protocol failures
  are fatal; a retryable class (a transport failure, for example) gets one
  retry; a non-retryable capability class is refused on the identical repeat. A
  producer that knows the fault is transport, authentication, execution, or
  timeout must name it; guessing a capability outage from an unclassified error
  closed a live read capability after one hallucinated offset. A
  state-dependent failure (a target endpoint that is not serving yet) is
  separate from a permanent target rejection: the identical call is refused
  until an intervening state-changing or readiness observation re-arms it, and
  the re-arm budget is bounded so a dead endpoint cannot become a polling loop.
  A passing check against another obligation does not resolve that record or
  reset its budget; only a successful retry or the bounded state observation
  does. The ledger is persisted in `EvidenceState`, so a resumed turn cannot
  replay a spent failure. A definite workspace change invalidates non-fatal
  failures, because the same command observes a different state after the fix;
  a state-dependent record stays on its separate bounded re-arm path.
  A refusal is a control decision: nothing executes and completion does not
  count it as a failed call. This includes a tool's own authority refusal, such
  as the artifact tool rejecting a kind the live workspace cannot produce. A
  malformed call is the same boundary: the capability rejected the arguments
  before running anything, so it is neither work nor an observation about the
  project, and it cannot veto a proof real evidence already supports. A
  structured control capability such as `verify` validates its plan before
  generic schema dispatch and returns one concise repair hint. Workspace
  readers refuse `.ohgo/` and `.agent-tx/` at the policy layer with guidance to
  inspect the workspace or create/write project files directly; runtime state
  is already projected into context and is never project source.
- **A failed provider is not a failed task.** Sufficiency sees evidence, not
  the constructed action surface, so a capability block is reconciled against
  the providers the task actually offers. If every missing requirement still has
  an independent authorized provider, the block becomes ordinary `INSUFFICIENT`
  exploration with concrete `Next evidence` guidance; only a requirement with
  no remaining provider keeps the terminal capability verdict. The mapping is
  by semantic requirement and capability class, never by vendor or fixed tool
  name: documentation, manifests, root listings, and source reads all satisfy
  observation requirements, while external and execution requirements keep
  their own class. A successful overview is never rewritten by a later targeted
  failure; the failed call adds its own diagnostic and failure record.
- **Closure is one semantic state, not an empty tool slice.** A projection's
  `AnswerEligible` or `Terminal` verdict is the control plane's declaration that
  the action surface is closed. A complete evidence lifecycle (`StageComplete`)
  is answer-eligible for every objective kind, not only informational ones, so
  a continuation call cannot be dispatched after the proving observation. The
  loop owns the request shape, so it withdraws every tool itself; a projector
  cannot leave a callable tool on a surface it has already closed. A blocked
  capability (`BlockCapabilityFailure`) is terminal only after acquisition
  reconciliation finds no independent provider for every missing requirement;
  the first stale proposal without an answer then reports
  `agent.ErrTaskBlocked`, which classifies as `NEEDS_REVIEW`. A substantive
  answer is also terminal on a partially narrowed surface when the rest of the
  message cannot add evidence: every call is either a capability the stage
  withheld or an exact repetition of an observation already current in the run.
  The loop drops those continuation calls before dispatch, so a finished answer
  is not followed by refusal or reuse cards.
- **A satisfied objective survives a non-answering model.** `StageComplete` is
  reported as `ProjectionReport.ObjectiveComplete`, which is narrower than
  `AnswerEligible`: the latter also covers a surface closed by repeated
  refusals. When the objective is complete and the model still proposes a call
  the runtime refuses, there is no action left and the turns that satisfied the
  objective are authoritative. The run ends with those turns so completion can
  evaluate them; it does not report `ErrTaskBlocked`, which would erase a proven
  objective because the model failed to narrate it.
- **Exploration and verification each have a semantic turn budget.** Novelty is
  not progress toward a change: a search that keeps finding new files still has
  not changed the repository. Pre-action observation — `StageExplore` and
  `StageAct` for a mutation or execution — shares one window,
  `PreActionObservationAllowance`, derived from the turn grant snapshot: at
  most half of it, never below `PreActionObservationFloor`. The projector
  evaluates that allowance against the shape snapshot that created it, not
  against the running remainder it folds for each request; otherwise the
  shrinking remainder makes the threshold move while observations accrue and
  closes a tight grant before the model can apply the change. The model-turn
  budget still owns the final resource stop. `StageVerify` has its
  own constant window (`MaxVerifyObservationTurns`), which restarts whenever a
  new change is observed: it bounds waiting for the check, not iterating on it,
  and it is the sole bound at that boundary. The generic no-progress counter
  does not also count those turns, or four reads could close a run that is still
  implementing its change before the dedicated window ends. Reaching either
  window closes the surface with a report boundary rather than walking the turn
  grant. The default verification window is `MaxVerifyObservationTurns = 5`
  (configurable through `ProjectorOptions.VerificationTurns` and the settings
  field `verificationBoundaryTurns`; hosts scale these initial budgets from
  model capability with `cognition.ScheduleForModel`, never below the
  defaults); a new change or a recorded task artifact
  resets the wait. A batch that only updates todo bookkeeping does not consume
  the window. When the window closes on a timing flake — a failed check whose
  observation of a live target changed state between attempts, classified by
  `agent.ClassifyPause` — the projection enters a **scoped quarantine** instead
  of closing the whole tool surface: side-effecting capabilities (declared
  `ActionMutate`, `ActionDelegate`, `ActionExternal`, or `ActionConfigured`) are
  withheld, while observation, structural, and pure-probe execution
  capabilities (read/search, `verify`, `check`, the live browser probe) remain
  offered for `MaxQuarantineProbeTurns = 3` requests
  (`ProjectorOptions.QuarantineProbes`). The mutation in progress is the scope:
  the changed paths stay under verification and no terminal conclusion is
  recorded while the window is open. A probe that establishes the missing
  verification releases the quarantine (the stage leaves `verify`); a spent
  budget escalates to the ordinary `BlockVerificationStalled` review boundary
  and its terminal conclusion. A stable failure, an environment blocker, a
  refusal-only turn, or a runtime with no probe capability never gets a probe
  window; a refused mutation attempt during quarantine neither unlocks the
  surface nor consumes the probe budget, and the trajectory liveness breaker
  does not preempt the quarantine. An approved plan's `PlannedFiles` keep the stage in `StageAct`
  until every listed path has changed, so verification does not start while a
  multi-file plan is still being implemented. A filesystem walk is therefore bounded by task semantics,
  not only by a wall-clock limit, and a legitimate first pass over a
  multi-file project is not cut short before its change. A task-specific
  repository check-script receipt (for example `scripts/release.sh check`)
  satisfies verification only when every changed path is metadata
  (manifest/documentation and no asset); code or asset edits still require a
  standard recognized check.
- **A heuristic target has an acquisition budget.** A symbol or package the
  wording implies is a hypothesis. A definitive `not_found` from a structural
  lookup is a positive observation of absence, so the requirement is recorded
  as `not applicable` and stops blocking the projection and completion alike.
  The same outcome applies when the runtime has no structural adapter for any
  source language the repository contains (the portable build in a web-only
  repository): the lookup is unavailable, not pending, so the requirement is
  reported as a limitation instead of blocking a change the runtime observed.
  Searching a sibling project, the parent directory, or the filesystem for a
  name the repository never contained is not evidence; it is the extraction
  mistake being re-litigated one directory at a time.
- **An unavailable check is a limitation, not an incomplete objective.** When
  the run observed the change and the check capability reports `NOT_RUN` (no
  supported command was discovered), the objective is
  `COMPLETED_LIMITED_VERIFICATION`. The same state records a requested
  appearance that was not directly observed while the implementation and
  behavior check passed; the limitation names the missing observation. A
  failing check is different: it remains an observed failure and a review
  boundary. The distinction is read from the check's own result payload,
  never from model prose.
- **An unenumerable workspace is one environment blocker, not a series of tool
  failures.** The probe records a root enumeration failure
  (`RepositoryFacts.RootError`) — a macOS TCC denial reports `operation not
  permitted` for `readdir` while `stat` still succeeds, so markers stay real
  while the listing does not. The projection converts that into the same
  terminal boundary as a failed capability, after acquisition reconciliation and
  only for requirements that genuinely need a listing (`repository_overview`,
  `repository_survey`): a targeted read of a known path may still succeed. The
  runtime block leads with the restriction and the reason names the measured
  cause, so the model reports the environment instead of rediscovering it one
  failing call at a time. Discovery tools must never report absence for a read
  that never happened: `glob` returns an `execution_failed` result naming the
  cause rather than `No files matched`, and `ls` classifies an unreadable
  directory the same way. A different, verification-time environment blocker
  is recorded when failed checks name the same missing pre-existing path
  outside the current mutation scope (for example an untouched deleted symlink
  asset): rustc `include_str!`/`include_bytes!` failures normalize
  crate-source-relative `../assets/...` paths against the diagnostic source
  path, and only failures whose error diagnostics are solely missing-path
  errors qualify. After two attempts the projection closes the boundary with
  `BlockEnvironmentBlocker`, names the path and failed check, and tells the
  run to restore the prerequisite rather than repeat the full workspace check.
  When the active transaction's files are all metadata-only (manifests,
  lockfiles, changelog), a task-specific check passed inside that transaction,
  there is no typechange or out-of-scope edit, and the workspace check fails
  solely on this pre-existing blocker, the boundary emits `BLOCKED_ENV` with a
  clean summary naming the staged files, passed check, missing paths, and
  `tx commit`/`tx abort` commands. A path the current change itself touched is
  never classified as that pre-existing blocker.
- **A turn that only narrates keeps the surface.** A new offered capability keeps
  the normal path because the text may be narration before real work. A message
  that only announces an action keeps the bounded recovery, and a
  policy-sensitive proposal is still dispatched so its refusal remains visible.
  The loop can also force the boundary itself: after a refused-proposal
  recovery it asks the projection to close the surface (`ForceAnswer`), even
  for a shape such as an investigation that would otherwise keep probing. A
  refusal caused by the request-level failure ledger gets one bounded
  corrected-invocation window before that forced boundary, so malformed
  proposals cannot consume turns but a valid correction is never mistaken for a
  repeated outage.
- **An answer correction reopens the permitted surface.** When the answer-level
  review rejects a candidate answer, the next requests may gather the evidence
  the review named. The loop reopens the surface for the whole correction
  window (`ProjectionRequest.Correcting`; the constructed set when no projector
  is installed), and the projection reports the same surface: the
  answer-boundary closure is removed, while mutation authority, scope,
  language, external, and budget exclusions still apply. The request is not
  answer-eligible, so a call during it is evidence gathering rather than
  continuation after a finished answer. Without this synchronisation the model
  reads a stale "no tool is available" verdict next to a live tool block and
  spends the correction turn reconciling the contradiction. The claim-level
  repair directive is re-appended to every request in the window: the window
  can span several model turns, and a later turn that no longer sees the named
  claims follows an unrelated state-block frontier instead.
  When the allowance is spent (`ProjectionRequest.CorrectionBudget` is zero),
  the projection closes the surface again and states that the repair window is
  closed, so the next visible text is the candidate answer rather than a call
  the loop would refuse. The allowance is enforced, not narrated: the runtime
  block names the closed window but never the remaining call count, because a
  model told the counter reasons about the control plane instead of the
  evidence. The allowance counts actions, not observations: a read, search,
  listing, target inventory, or plan reconciliation is admitted without
  spending it, and an invocation rejected at the request boundary (a malformed
  verify plan, an invalid argument) is refunded because it observed nothing.
  Observation remains bounded by the turn grant and the no-progress projection,
  which resets on new evidence. A correction also withholds the generic evidence
  frontier: the review's named claims are the actionable list, and an unrelated
  component list spends a bounded repair on work the answer audit did not
  request.
- **Answer review is claim-preserving.** A candidate is an internal
  `AnswerDraft`, not an answer. The audit attaches each issue to the
  sentence-sized `AnswerClaim` it names; only that claim becomes
  `REPAIR_REQUIRED`, while every other claim keeps its provenance and text. A
  revision that drops an independently supported claim is measured against the
  strongest draft (`AnswerPreservationLost`). If preservation is lost, or the
  correction allowance is spent, the runtime composes the committed answer from
  the strongest draft with only the refused claims removed. A facet gap is a
  completion gap, not a false claim, so it never invalidates a sentence; when
  the run established that the facet is unobtainable and the answer names it as
  `UNKNOWN`, the gap is the completed limitation rather than a review. This is
  the invariant: a failed claim may be verified, attributed, weakened,
  replaced, or removed, but independently supported claims and their evidence
  must survive candidate revision. Epistemic abstention (an inability or
  uncertainty refusal such as "I can't determine this from general knowledge")
  is a distinct claim state, not a supported factual claim: repair preservation
  never retains it, so once workspace evidence resolves the query the repaired
  answer can replace the old refusal.
- **A finalizer refusal is a review, not a terminal verdict.** The finalizer's
  claim audit is the last publication gate, but its findings can be repaired by
  prose: a limitation worded as an absence, an unattributed documentation term,
  or a claim that needs bounding. The loop answers the refusal with one
  bounded, answer-only revision (`MaxAnswerRevisions`), naming the findings and
  keeping the tool surface closed; the refused candidate remains superseded and
  unpublished. The same set of findings terminates instead of looping. A
  statement about what this run did not read ("no test source was read") is a
  run limitation, not a repository absence, and a positive test inventory does
  not contradict it.
- **A change after the last passing check earns one re-verification.** When an
  otherwise publishable answer follows a repository change the last successful
  check did not cover, the loop withholds the answer once and appends the
  verification continuation. It asks for the check on the modified target, not
  another edit or a rewritten answer. If the check passes, the next answer is
  evaluated normally; if the model edits again or never re-checks, the nudge is
  spent and completion reports the outstanding verification as `NEEDS_REVIEW`.
  The continuation is installed by the host (`VerificationContinuationRequest`);
  an absent directive leaves completion's existing boundary in force.
- **A passing verification plan is not replayed against the same tree.** The
  verify, check, and bash capabilities report a stable plan identity. The
  verify identity folds volatile service ports and cosmetic check labels, and
  the loop binds every recorded pass to the journal's source-workspace content
  identity as well as the change sequence. When a plan already passed and the
  source identity is unchanged, the runtime answers from the recorded result
  instead of paying the service lifecycle again; a restarted port or renamed
  check cannot act as a cache buster, while changed source retires the record
  even when no mutation outcome reached the loop. The replay is a reused
  observation, never fresh verification evidence, and the completion evaluator
  still reads the pass at its original position.
  Any later change retires the record, so the check must run again. A shell
  plan qualifies only when every segment is a recognized check, a directory
  change, or a read-only benign tail: a mutation or arbitrary setup program
  before or after the check keeps the command executable every time. The same
  observation replay applies to lexical retrieval and a repository-snapshot
  `investigate` request; an investigation with no observed fact or backed by a
  live runtime provider is never cached as an answer. An informational answer
  consisting only of Markdown markers and a short label (`- Project`,
  `# Summary`) contains no finding: it is withheld for correction, and answer
  salvage returns no result when only such a shell remains.
- **A shell command that only prints is not a repository observation.** An
  `echo`/`printf`/`true` command (with no pipeline, redirect, substitution, or
  state-reading program) is model-authored output. It adds no evidence gain,
  cannot settle a conclusion coordinate, and does not count as an attempt to
  resolve a hard UNRESOLVED conclusion; execution objectives still use the
  deterministic process result, never that text as repository proof.
- **A pure read-only shell inspection is an observation, not an action.** The
  shell classifies a deterministic inspection invocation (repository
  `git status`/`git diff`/`git log`, `sed` without `-i`, `grep`/`cat`/`ls`, and
  the `cd`/`pushd`/`popd` directory changes that select them) through the same
  `ObservationReporter` seam the dedicated readers use. An identical invocation
  in the same run and workspace snapshot is answered from the loop's
  observation cache; each `Run` and session switch starts with an empty cache, a
  workspace change invalidates it, and the reused replay is recorded as a
  derived evidence item so the projection summarizes it instead of repeating
  the payload. A replay payload is retained up to 32 KiB; a cut replay states
  that the omitted tail is not included and that repeating the exact call
  returns the same bounded record, so only a narrower range or changed
  coordinate can retrieve the tail. A general execution that cannot be proven read-only stays exact
  in compaction and keeps the conservative verification-debt rule.
- **A targetless defect repair starts with a Hypothesis Gate.** A mutation
  objective that states a defect without naming a concrete path, symbol, or
  package must establish a reproduced failing observation on a specific target
  before mutation tools are offered; the acceptance ledger names the criterion
  and the runtime block states the reproduction step. When the bounded
  observation window is spent without that confirmation, the terminal outcome
  is `UNRESOLVED · diagnosis_not_established` (with the completed progress and
  next step) rather than generic `progress_stalled`.
- **Prose before a mutation is a plan, not a result.** Under a mutation intent,
  a tool-free turn that produced prose while no change was observed and a
  workspace-change capability is still offered is withheld as narration. One
  bounded continuation (`MutationContinuationRequest`) asks for the concrete
  edit or a specific technical blocker; after that bound the ordinary completion
  review owns the missing change. A read-only surface never spends the
  continuation, because no offered call could perform it.
- **An explicit scope caveat is not a success claim.** The answer audit skips a
  sentence the model labels as a limitation, caveat, or next step, and treats a
  negated behavior phrase ("no repeated unit was declared") as a limitation
  rather than an observation. The evidence class is unchanged: a positive
  claim outside such a label still needs the matching verification, and a false
  "tests passed" with no test run remains a review.
- **A claim-strength mismatch is a revision, not a new investigation.** When
  the accepted plan's conformance audit is the only finding, the plan already
  fixed the claim's evidence class and no observation is missing. The loop
  issues a prose-only revision (`MaxAnswerRevisions`): the tool surface stays
  closed, the execution gate has no calls left, and the directive carries the
  accepted wording from the repair line. It does not spend
  `CorrectionToolCalls`, and a repeated wording terminates instead of looping.
  An evidence correction after an accepted plan clears that ledger and keeps
  the reopened evidence surface open: acceptance contracts only the final
  composition, and closing the correction surface left the model told to
  repair evidence it had no tool to observe.
  A directory named `docs` in a source listing is an observed fact, not
  documentation attribution; only reporting forms such as "the docs say" make
  a claim documentation-derived. An explicit documentation path with a
  reporting verb (`docs/ARCHITECTURE.md lists ...`) is the same attribution,
  and the sentence splitter keeps file extensions such as `.md` inside their
  sentence. Uppercase graph edge labels (`INHERITS`, `IMPLEMENTS`, `DECORATES`)
  are not documentation-only prose terms: their lower-case verb forms in answer
  prose do not trigger an attribution repair.
- **A correction is proportional to its rejected claims.** The answer audit
  projects each repairable issue into the shared `GroundingIssue` contract
  (claim, location, category, required evidence, reference, permitted action).
  The loop's `AnswerRepairs` planner is a projection of the same audit, never a
  second check, and `ClaimRepairRequest` renders at most
  `MaxRepairInstructions` claims. The request also names the valid claims the
  revision must keep and the permitted actions (`VERIFY`, `ATTRIBUTE`,
  `WEAKEN`, `REMOVE`); it never exposes a remaining-call counter. The
  correction keeps the initial conversation and evidence; the directive asks
  first for the missing observation and forbids only a repeat whose result
  already contains the required evidence. A reused observation is answered
  from the loop's replay cache and does not consume the correction allowance.
  `CorrectionToolCalls` (default `DefaultCorrectionToolCalls`, 4) bounds
  actions before tool execution and survives concurrent batches; calls beyond
  it fail closed with `ToolFailureCorrectionBudget` and the model must answer
  with the evidence it has. The default is independent of the model-authored
  todo list: plan size is guidance, not evidence, and must not enlarge or
  shrink an evidence-repair allowance. The value is frozen when the window
  opens.
  Reads and request-level rejections do not consume the bound. The pre-answer
  review includes the documentation-only provenance audit when the host
  supplies the last projection summary, so a documented claim is repaired
  before completion rather than after it.
- **A paged read keeps the document's opening identity.** A later window of the
  same file no longer overwrites the opening window in the evidence ledger. The
  merged value is bounded and not completeness evidence, but it preserves the
  definition that names the project; without it a chunked README made the
  project's own name documentation-only.
- **An unproductive turn is counted from outcomes, never from the offered
  slice.** A refusal is a control decision, not work. If every call in a turn was
  refused, the turn could not change the runtime's state; this is true even when
  the projection still offered other tools. One recovery request is allowed so
  the model can see the structured refusal and choose another action; narration
  emitted alongside a rejected call is not a final answer. The exception is an
  `AnswerRequired` refusal: the runtime offered no tool at all, so the text is
  the candidate answer and the run stops. A second consecutive refusal-only turn
  with visible text ends the run and offers that text to completion. Without
  text, the runtime distinguishes the refusal source: if the refused calls named
  capabilities the projection actually offered, the surface is still open and
  the runtime closes it for one answer-only request instead of blocking. If the
  model stops with no text at all immediately after that refusal-only turn, the
  empty stop is not an answer either: the loop drops the empty assistant message
  and makes the same single answer-only request. The same request follows a
  model that keeps naming tools the projection withheld while other tools
  remain offered: the surface is closed and the answer is the only remaining
  output. A second refusal-only turn after that answer request is terminal and
  the run reports `agent.ErrTaskBlocked`; the model has now ignored the answer
  boundary itself. A turn with any non-refused outcome is work and resets the
  count. The presentation layer publishes the terminal verdict after
  the turn's outcomes and text, so the transcript ends at the decision instead of
  appearing to execute work after it.
- **Required external knowledge is real evidence.** An explicit external
  requirement declares an `external_observation` need, so local files cannot
  make the task answer-eligible. While it is the only missing requirement, the
  projector offers only external-capable tools; discovery is not an observation.
  If the constructed action space contains no external capability, the
  projection is terminally blocked and names that gap. Once the external
  capability produces a successful observation, normal sufficiency and the
  answer boundary apply. A link supplied as the artifact to add or change
  (`add discord with link: https://…`, with or without a named file target) is
  input data, not external knowledge, so it does not create an
  `external_observation` requirement; an observation cue before the link
  (`read https://… and add a link`) keeps the external requirement separate
  from the known artifact. A loopback URL (`127.0.0.1`, `localhost`, `[::1]`,
  `0.0.0.0`) names a server the workspace owns, so it is local execution
  evidence rather than external knowledge; requiring a web fetch for it
  withdrew local tools and forced discovery before a page could be built.
- **Durable execution state crosses a resume.** A run starts with no completed
  turns, but the task may already carry a change and a check from a prior run.
  `ExecutionFromEvidence` reconstructs the execution state from the durable
  evidence, so a resumed mutation whose change has no following check is in
  `verify`, not `act`. The projection therefore tells the continuation to run
  the check the contract requires instead of rediscovering the repository.
- **Verification is a stage, not a hint.** While a mutation has a change with
  no following check, the state block names the missing verification and its
  next evidence. A successful check advances the stage; a corrective change is
  also progress. New observations alone cannot close that obligation.
- **Acceptance criteria are a proof ledger, not prose.** `cognition.AcceptanceLedger`
  maps the task shape's completion conditions to current execution evidence:
  each criterion is satisfied with the observation that closed it, pending with
  the exact next proof, or unmeasurable with the limitation. The runtime state
  block renders this ledger after the contract, so the model sees which
  criterion existing evidence satisfies before choosing another action. A
  satisfied criterion is not re-proved; a pending verification criterion names
  the check; after a dispatched `browser_live act` without a passing assert it
  names the exact `browser_live assert` still owed instead of repeating the
  generic browser workflow. The ledger is briefing evidence only: completion
  still evaluates the immutable observations and remains the authority.
  `TaskShape.ContractAmbiguous` carries the contract's acceptance gap into the
  ledger as an advisory `acceptance_contract` criterion, not a pending proof
  obligation: an ambiguous request such as a feature request that names no
  target or check tells the model not to invent scope, while a verified
  in-scope change completes and clears the advisory. Prompt vagueness alone no
  longer enters `NEEDS_REVIEW`; failed or skipped checks, scope drift, and
  staged symlink `typechange` in an `agent-tx` shadow do. A well-defined
  mutation that supplies a concrete artifact but
  names no file target or behavioural check does not enter that gap:
  `workspace.BuildIntentContract` infers a minimal
  `IntentContract.Acceptance` condition (for example the exact link URL in
  "add discord with link: …") and clears `Ambiguous`. Completion requires that
  value in the changed source read from disk alongside the ordinary check after
  the change; a tool payload does not replace an uninspectable changed file.
  Matching accepts bounded equivalent source spellings (trailing slash, HTML/JSX
  entity or JS slash escaping, percent-encoded non-ASCII, adjacent concatenated
  literals), and the ledger names source presence as a concrete criterion,
  never as proof of rendered behavior; two competing links or alternatives the
  request itself names stay ambiguous, so clarification is reserved for a
  genuine choice.
- **Changed source passes two completion invariants before it can certify.**
  A changed source file that still contains a secret-boundary redaction marker
  (`$$SECRETn$$`) is a persisted placeholder, not a finished artifact, so
  completion returns `NEEDS_REVIEW` and names the file instead of publishing
  it. Changed web source whose added lines (or a newly created file) wire an
  activation handler (`addEventListener` for click/input/change/submit and
  similar, or an inline `on…` handler) introduces a stateful control:
  completion requires an interaction observation after the last change — the
  browser tool's post-act assertion, or a declared `verify` script check with
  `assertion: "interaction"` — because a geometry, content, appearance, or
  motion check proves what the page
  rendered, not that the control performed its state transition. An edit that
  leaves a pre-existing handler untouched, and observer-only handlers (scroll,
  pointer movement, `IntersectionObserver`), are not a stateful-control
  introduction. The same mutation adds an `interaction_verification`
  requirement in the evidence projection, so a passing `browser_live open`
  (page modality) or a plain script check satisfies ordinary verification but
  does not close the action surface before the click/assert transition (or its
  declared scripted assertion) is observed. Requirement
  derivation is repeated from durable mutation evidence after a resume, so
  `continue` cannot complete a browser task on a static syntax check alone.
  Browser assertions and scripted interaction checks persist as verification
  evidence with their target family and modality intact, and both the
  projection and completion read that durable record. An execution-only
  request that sequences a live interaction with an
  explicit assertion (for example "open … click #start, assert #hud becomes
  visible") attaches the same `ObserveInteraction` requirement: a successful
  page-open observation has page modality and cannot close the requested
  click/assert obligation.
  The page-open observation still carries behavioral evidence for a rendered
  content claim when no stateful control was introduced.
- **A verification PASS is classed by what it observed.** Every
  `agent.VerificationEvidence` carries `STATIC`, `TEST`, `BEHAVIORAL`,
  `VISUAL`, `MOTION`, `LOOP`, or `PERFORMANCE`. Builds, static analysis, and
  shell assertions are static; a test run is a test observation; a live service,
  HTTP probe, or browser check is behavioral. A `VISUAL` observation reads the
  resolved compositing the browser will paint (mask, opacity, surface) and
  measures the appearance; it is independent of motion, so a motion or
  behavioral check cannot satisfy it. A motion sample observes movement
  across a timeline; only a loop observation measured the cycle boundary, so
  only it establishes continuity. The classes are evidence, not confidence: a
  static check closes a build or source requirement, never a claim that the
  page moves, scrolls, or otherwise behaves. The contract records the required
  class, sufficiency keeps the run in `verify` until a check of that class
  follows the last change, and completion reads the same requirement, so a
  carefully worded answer cannot bypass a missing modality. A rendered-text
  browser check proves what the page rendered, not that an animation moved; a
  movement sample does not prove the seam closes; and timing or performance is
  its own class with no producing capability. A performance requirement is a
  non-blocking limitation, never a mandatory check: the change and any
  measurable check complete as `COMPLETED_LIMITED_VERIFICATION` with the
  unmeasured quality named, because no later turn could produce that
  observation. The claim audit still refuses an answer that presents the
  timing as measured, and no motion or geometry sample stands in for it.
- **A user contradiction is an explicit verification conflict, not a fresh
  discovery.** When the user reports observed behavior that disputes a
  current successful check, the task layer records a contradiction against the
  verification fact and `cognition.EvidenceState` carries an open
  `VerificationConflict`. Sufficiency moves to `verify` with the missing
  requirement `behavioral_verification`; direct and shell mutation tools are
  withheld while the conflict is open, so BUILD does not repeat the change
  whose result is disputed. A behavioral check resolves the conflict (PASS or
  FAIL) and retires only the contradiction record; the original verification
  remains in history. A failed behavioral check reopens the ordinary repair
  surface. A provider failure after a mutation remains a resumable review with
  the completed turns and evidence intact.
- **Consecutive turns without a task transition are a semantic stop.** Outside
  verification, a turn that adds new evidence, changes the stage or unmet
  requirements, applies a change, observes a successful check, or establishes
  an explicit blocker is progress. At the verification boundary, only a change
  or a successful check advances the task, and that wait is owned by
  `MaxVerifyObservationTurns`: the generic counter is reset there instead of
  closing the surface after four reads. In the other stages, after
  `cognition.MaxConsecutiveNoProgress` consecutive turns without one of those
  transitions, the projection becomes `BlockProgressStalled`, withdraws the
  action surface, and asks for a report. That is a control-plane verdict
  (`NEEDS_REVIEW`), not a resource stop and not the model-turn budget. A task
  that keeps changing state is never stopped by this counter. When the
  verification window itself closes, the projection also carries the terminal
  semantic outcome (`UNRESOLVED`, `verification_not_established`); the durable
  task records it with the review, and the TUI publishes it as one
  runtime-authored final explanation when the model produced no committed
  answer. The lifecycle stays `NEEDS_REVIEW` and resumable — the conclusion is
  the outcome of this run, not a failure of the task or its observed change.
  Projection reports carry the terminal owner (`verification_window`,
  `trajectory_liveness`, `progress_stalled`, or `task_boundary`) and the
  normalized failure class when the trajectory breaker owns the stop, so audit
  and benchmark data do not collapse a bounded wait into a model loop or a
  transport failure into an invalid target.
- **Model-agnostic trajectory liveness is a second control-plane outcome over the same evidence.** `cognition` normalizes each observed tool outcome into a model/provider-independent semantic strategy identity from structured fields — tool, operation/intent, target/path/selector, normalized command shape (volatile ports, endpoint values, and server-command program variation folded) — and folds it into the same projection state as the no-progress breaker. It never reads model id, provider name, or generated wording. A state-dependent environment failure and a first-occurrence contract rejection are correction feedback, not model-loop attempts; repeating the identical refused proposal still supplies the repeat evidence needed to confirm a genuine loop, including a state-dependent refusal after its bounded re-arm budget is spent. A passing check counts as progress only when it advances the contract boundary: unrelated passing checks cannot reset the verification window or the loop breaker while a different obligation remains unmet. Graduated intervention is `NORMAL → SUSPICIOUS → CONFIRMED_LOOP`: repeated strategy/failure or an A/B (or bounded cyclic) oscillation with no meaningful progress first emits concise runtime feedback while keeping the offered surface open, then the third repeated failure or confirmed oscillation/no-progress window closes the surface with the objective's evidence still intact. Meaningful progress resets suspicion: a verified check that advances the contract boundary, a new mutation fingerprint (the identical repeated mutation is not new work), genuinely novel evidence, a changed evidence requirement/stage, browser interaction progress, delegation lifecycle progression, or an effective strategy change. Failed checks and failed commands are not progress; verification remains the stage's own in-window boundary for ordinary waiting, and failed-action/capability/baseline classifications keep precedence. A failed check is recorded in the failure ledger so an identical repeat is refused, but it is not a capability outage (`FailureRecord.Blocks` is false for verification failures) and repeated failed checks are contained as liveness instead. Provider/infrastructure/authority refusals and answer-plan control feedback are excluded from model-loop classification, so a loop caused by an outage stays a capability/provider outcome. The projection report carries a compact `trajectory_liveness` record (status, repeated strategy/failure/oscillation flags, meaningful progress, attempts, last progress turn, bounded strategy/failure class, and stop reason) and `RenderAudit` prints it; a confirmed loop uses the existing `NEEDS_REVIEW`/`UNRESOLVED` path with the stable `model_loop` conclusion reason (or `progress_stalled` for non-repeated no-progress), never `COMPLETED` unless evidence actually satisfies the contract. Browser actions and delegated children use the same mechanism; the parent receives the child's truthful failure and its own repeated delegation is subject to the same bound.
- **Repeated status text is a loop, not progress.** A model can stop acting and
  restate the action it intends to take. The stream aborts as soon as one
  visible message repeats the same normalized status line four times (fenced
  code is exempt), so a runaway paragraph cannot spend minutes and hundreds of
  thousands of tokens. Across requests, three consecutive tool-free turns with
  substantially the same status text, or four consecutive tool-free turns of
  any text, end at the same review boundary. A bare progress announcement
  ("Applying the smooth-motion edits now and re-verifying on the same target")
  is classified as a deferred plan, not an answer: it earns the one
  canonical-call recovery and a repeated announcement stops with
  `REPETITIVE_OUTPUT`. The stop is `NEEDS_REVIEW` with the terminal conclusion
  `repetition_stalled`; the task remains resumable, no tool ran, and no
  completion is claimed. A substantive sentence that merely opens with a
  runtime verb ("Running the check confirmed…") is still an answer.
- **The stop is evidence-driven, not a call budget.** The action surface closes
  when sufficiency reaches `answer` or `complete`, when a required capability is
  blocked, or when consecutive turns no longer advance the task. A completed
  turn that observed the repository but added no new fact does not close the
  surface while the shape still declares missing evidence: the projector keeps
  the capabilities the current authority permits and appends a bounded
  escalation reason plus the existing `Next evidence` guidance, so the next
  request changes the coordinate or capability instead of repeating it. A turn
  that learned something — including a different window of the same file —
  keeps the full surface. Errors, refusals, and generic tool output are control
  signals, so a model that is correcting itself is never mistaken for one that
  is repeating itself. A deferred phase that still needs execution its
  authority permits is not at the answer boundary either; its next step may be
  a probe or a command. A change objective's next action is the change, but
  once the change is applied its next action is the check.
- **Observation before an action is proportional to the grant.** A change or an
  execution whose deliverable is an action may spend at most
  `cognition.PreActionObservationAllowance(shape)` projections observing: half
  the model turns available at the shape snapshot, never below
  `cognition.PreActionObservationFloor`. The projector uses that snapshot
  allowance rather than recomputing from the running remainder, because the
  latter shrinks as observations accrue and closes a tight grant at roughly
  half its turns before the action turn. The explore and act stages share that
  one window because they name different evidence states, not different
  budgets; a per-stage window let one phase silently double the other. The
  window is not a fixed small constant because how much reading a change needs
  is a property of the project — a page, its script and a 38 KB stylesheet are
  several reads before the first edit — and a constant small enough to be
  aggressive closes a legitimate first pass before the change is applied. A
  pure read-only shell inspection counts as an observation even though it ran a
  process, and a recognized check result (`verify`/`check`) is an observation of
  test state rather than a workspace action; only an execution that is the
  requested action or may have changed the workspace is exempt (an opaque
  interpreter or build keeps the exemption, and its closure says the change was
  "not observed" rather than "not performed"). The window is still finite: a model that only ever observes
  reaches `BlockProgressStalled` with the observation budget named as the
  reason. Repeated failed/skipped investigation results are diagnostics, not
  novel evidence, so they cannot reset the semantic stagnation counters; the
  investigation budget and the mutation/repair budget are separate. The
  repair budget counts a mutation only after an executed verification attempt
  has failed (including a recognized failed shell check); read, probe, and
  diagnostic turns while a multi-file build is still writing its files are
  implementation work, and a passing verification clears the failure state.

Budgets remain safety bounds, never the reason a run concludes. A weaker model
may therefore spend more turns reaching the same evidence; the stop follows the
evidence, not the model. The semantic no-progress bound exists so a model that
only repeats an already-known observation reaches review in a few turns instead
of spending the whole grant.

## Commit workflow (`/commit`)

`/commit` is a bounded transaction, not an agent turn. `internal/commit` owns
the control plane, the proposal contract, staging, and verification;
`internal/tui/commit.go` only projects the held request and the approved edit.
The COMMIT model has no tools, no shell, and no path to the index.

The pipeline is: discover repository state → classify every relevant path →
identify logical groups → protect unsafe or unrelated work → build bounded
semantic evidence → ask the model for text → validate it deterministically and
semantically → human review/edit → stage exactly the approved paths → commit →
verify Git's result.

Classification is deterministic and fail-closed. Every path is one of
`committable`, `protected`, `unrelated`, `ambiguous`, `blocked`, or
`insufficient_evidence`.
`.ohgo/`, ignored paths, credential names and private-key material, generated
or machine-local artifacts, operating-system files, nested repositories, and
submodules never enter the model diff. A deletion of a protected file is
committable because it includes no protected bytes; its content is still
redacted from the evidence. An unresolved conflict, or an in-progress merge,
rebase, cherry-pick, revert, or bisect, blocks the operation; a nested boundary
or submodule is excluded and reported. A staged protected path
is refused rather than reset behind the human's back. Staged changes are the
human's explicit selection and keep precedence; otherwise the dominant logical
group is selected and the remaining groups are excluded with a visible note.

A file, directory, and package are each **not** a commit. A commit is one
logical change, and one logical change may span many files. Grouping is a
connected-component decision over proven evidence, never a directory bucket:

- a bounded `StructuralEvidenceProvider` supplies module-local Go import edges;
  a future AST/graph runtime can replace it without changing `/commit` semantics;
- a declaration/reference relationship between changed files is symbol evidence;
- an exact or subsystem-backed test stem joins a test to its implementation;
- a document whose stem names the changed subsystem joins that implementation;
- a distinctive basename token that names the same subsystem joins files across
  directories;
- co-location alone is insufficient: two independent `components/*` changes, or
  two packages that merely share a parent directory, stay separate.

Grouping records why the files belong together. `unrelated`, `ambiguous`, and
`insufficient_evidence` are distinct: the control plane calls a path unrelated
only when it has established a different logical change; a change with no
semantic evidence (an empty or opaque blob) is surfaced as
`insufficient_evidence`, never manufactured into a one-file commit. A task
objective may select a named group but never overrides the working tree. Recent
commit subjects teach the type/scope and body conventions without copying a
message or granting invented references.

### Automatic plan (`/commit -a`)

`/commit -a` builds a complete `Plan` first, read-only, before asking the model
for anything. The plan covers the whole repository change universe and accounts
for every relevant path exactly once: logical groups, protected, blocked,
unrelated, ambiguous, and insufficient evidence. Group order is deterministic:
an imported group precedes its importer, then implementation before tests,
docs, and build/CI, with the group key as the final tie-break.

The host then walks the plan one commit at a time. Each group gets its own
bounded model invocation, its own deterministic validation, and the existing
proposal dialog. `Enter` authorizes exactly the displayed commit, never the
remaining plan; there is no "approve all". After a verified commit the host
re-reads the repository and rebuilds the remaining plan, because HEAD, the
index, and the worktree changed. A stale plan is refused (`ErrPlanStale`) rather
than staged; cancellation stops future proposals and leaves the remaining
changes untouched. Partial completion is a valid state, and a failure stops the
walk without hidden recovery. The plan is a proposal: Git remains authoritative.

### Coalesced plan (`/commit -c`, `/commit -a --compact`)

`--compact` runs one extra deterministic pass over the evidence-based groups;
it never calls the model and never changes which paths are committable. Two
fragments are joined: single-file groups with the same inferred type in one
directory (for example many posts under `src/data/posts/`), and support-only
groups whose change is one uniform cross-cutting operation such as a
repository-wide rename or deletion with the same extension. A merged group
lists every member file, gets one bounded model message for the combined
scope, and renumbers the plan (`Commit 1 / M`, `M <= N`). The default plan
keeps the atomic split; `--compact` is presentation of the same change
universe, and `.ohgo/`, protected, blocked, ambiguous, and unrelated paths stay
outside it.

A staged index is still special because committing it commits the whole index.
`/commit -a` refuses a partially staged path, or staged changes that span more
than one logical change, and asks the human to commit the index with `/commit`
or unstage it first. It never runs `git add -A` or `git add .`; execution uses
the existing explicit literal path list and rollback.

The model receives bounded evidence: selected scope, diffstat, the selected
diff (never excluded content), exclusions with reasons, group plan, branch and
upstream, bounded recent subjects, the canonical type vocabulary, and the
message limits. It returns only `type(scope): summary` or `type: summary` plus
an optional body; Conventional Commits makes the scope optional, and a
human edit may add or remove it. `Parse` owns syntax and length;
`Snapshot.ValidateProposal` owns meaning: the
type must belong to the repository vocabulary and match the shape of the whole
change set (docs-only, tests-only, build-only, implementation), removals and
additions must be supported by churn, file claims must name approved paths, and
agent-process narration is rejected. A rejection is repaired at most once with
the concrete code (`INVALID_TYPE`, `UNSUPPORTED_CLAIM`, ...), never by restarting
discovery. A reasoning model that exhausts its completion budget gets one
bounded retry with reasoning disabled; a partial message is never accepted.

Execution revalidates the exact bytes and the semantic alignment, compares a
content fingerprint of HEAD, index, and worktree, stages only the approved
paths, verifies the index paths and blob hashes, pins the index tree, commits
once, and verifies HEAD, tree, parents, and message. A stale workspace, staging
mismatch, commit failure, and post-commit mismatch are distinct failures. The UI
renders the verified result and any remaining changes; it is never the source of
truth for success.

## Execution experience (AES)

The runtime may learn **execution strategy** from completed turns, never
authority, evidence requirements, or completion. `internal/experience` consumes
the turn boundary's structured observation (completed `agent.Turn`s, contract,
projection report, durable `EvidenceState`, workspace label, prior task/review,
and evaluator outcome), extracts deterministic incidents and candidates, and
exposes an advisory seam to `cognition.Projector.Advisor` that may only append
bounded hints to the runtime state block and name already-offered tools. It
cannot add, remove, or reorder tools, grant authority, bypass the security gate,
change evidence/sufficiency, or mark a task complete. The full record model,
promotion rules, persistence, and inspection surfaces are canonical in
[`ADAPTIVE_EXPERIENCE.md`](ADAPTIVE_EXPERIENCE.md). Cold start is a no-op: an
empty store and a nil advisor preserve the previous behaviour exactly.

## Subagents

Delegation is the one capability that creates another agent, so isolation
is structural, not advisory (`internal/agent/subagent.go`,
`internal/execution/tools/task.go`):

- The child inherits stream, model, tools, budget, approval, compaction,
  summarizer, and the bounded protocol-recovery directives (serialized syntax,
  execution intent, incomplete tool arguments, stream idle bound). It drops
  `OnTurn`, `OnToolProgress`, `TransformContext`, steering. It refuses: no
  system prompt (inheriting the parent's is an identity leak), an empty task,
  a write tool under a read-only request.
- The `task` tool exposes typed modes: `general` keeps ordinary delegation,
  while `research`, `critique`, and `ideate` are read-only specialists with
  their own prompt contracts (`prompt.SubagentSystem`) and a filtered
  observation-only tool set. The mode cannot widen to writable. Specialized
  children route to the explicit `research` model role when it binds a model
  (falling back to the parent session model otherwise), so a cheaper or
  different researcher model can be assigned through the same role/profile
  configuration as every other model role. The mode is a prompt and model
  routing label, never an authority grant: the inherited gate and the child's
  tool set still decide what may run.
- The read-only tool set is the fail-safe allowlist `agent.ReadOnlyToolNames`.
  It covers observation capabilities (read, search, structural investigation,
  retrieval, web fetch/search, GET-only browser, and memory reads) and excludes
  every tool that can execute commands, mutate the workspace, call arbitrary
  MCP tools, or drive a mutable browser.
- The depth bound is baked into the tool set: a subagent at the cap is
  built without a task tool, so it cannot delegate however prompted. The
  default `--max-depth 1` adds no `task` tool at all, so delegation is disabled;
  a value above 1 enables it with that nesting cap.
- The task tool is omitted entirely when `maxDepth <= 1` or `--no-tools`.

## Background jobs

`bash` with `background: true` spawns a detached job and returns its id;
`wait` collects output incrementally by cursor, under one lock, returning
only what arrived since the last call. Timeouts are kill-after (the call
already returned). Caps: 8 running (refusal names the limit), 32 retained
(oldest completed evicted), 30 KB output per job with a truncation notice.
A background spawn is shared (`Exclusive` false); foreground runs stay
serialised. Both tools are built from one `BashTool` instance — two job
tables would let `bash` start jobs no `wait` could ever see.

A detached job survives the turn so `wait` can observe it, but it is scoped to
the durable task that started it. A resumable pause or review keeps the task's
running job process groups alive as its verification target, so `/task resume`
returns to a live server instead of restarting it on a new port. A terminal
transition (complete, failure, cancel, undo) or a session detach stops that
task's job process groups; another task's jobs stay alive. Session shutdown
terminates whatever remains, and unattached jobs (no task identity) belong to
the session. "Detached from the turn" is not "orphaned", and one task's cleanup
cannot kill another task's server.

A background spawn that would start a second server for the same target is
refused before a process is created: an identical server command (one that
names a listen port) already running in the same workspace, or a named port
that already accepts connections, returns the existing job id or URL and the
`wait {jobId, stop:true}` replacement path. This is a coordination guard, not
a new authority; arbitrary duplicate non-server commands remain allowed.

A session detach records the jobs it stopped on the archived task
(`StoppedAtDetach`): job id, command, and explicit listen port. A later session
that resumes the task sees them in the resume directive and is told the ports
are no longer active, so it restarts the server instead of probing a dead
endpoint. This is continuity metadata, never a claim that the process is still
running.

`wait` also owns the per-job stop control: `wait {jobId, stop:true}` signals
only the recorded process group, reports `stopped` rather than a command failure,
and never counts as verification. `pkill`, `killall`, and `kill` of a pid not
owned by the caller's task table are refused at the shell policy boundary, with
the refusal pointing at the owned job handle. The job timeout remains a bounded
lease, but task completion and the explicit stop no longer depend on waiting for
it.

A foreground `bash` call also owns its process group for the whole call. When
the shell exits, any descendant it left behind (`cmd &`) is killed so a
hand-started server cannot hold a port into the next turn; use
`background: true` for work that must outlive the call. A child that held the
output pipe until Go's `WaitDelay` closed it still yields the shell's own
success and exit code.

## Verification runtime

`verify` is one execution capability for a structured verification plan, not a
browser-specific hack. The model declares intent; the capability performs the
mechanical lifecycle:

```
service command
  → STARTING → RUNNING → READY (HTTP / TCP / output / process)
  → independent checks (HTTP, command, script, optional headless browser)
  → bounded evidence
  → STOPPING → STOPPED (process group killed on every path)
```

The service and every check run in owned process groups. Readiness is a
dependency: no check starts until it succeeds. Independent checks run with a
bounded concurrency cap and results keep plan order. A service that exits before
readiness, or never becomes ready, is `TOOL_START_FAILED` with captured output;
an HTTP/command assertion failure is `VERIFICATION_FAILED`; an unavailable
optional browser is `VERIFICATION_INSUFFICIENT`, never a fabricated pass.
Cleanup is deferred and idempotent, so cancellation, a failed check, or a failed
start cannot leave an orphaned server.

Readiness discovery reads the service's advertised URL first. A server can
buffer its startup line when its output is not a TTY (Python's `http.server`
does), so an explicit `readiness.url` remains the direct path and the port
named by the service command is the deterministic fallback. The fallback probes
loopback only; it never treats a port mention as ownership of a process the
plan did not start. A plan whose readiness endpoint was already accepting
connections before its service started, and whose service never advertises that
endpoint, is refused: the checks would observe a process this plan does not own,
and a stale server would become a false pass. That refusal is a control
decision about the plan, not a failed capability, so the ownership probe runs
again on the next call and the text names both recoveries (stop the process
holding the endpoint, or omit the service block and name the running URL in each
check). The refusal also prints the same checks as a service-less retry plan and
does not consume the verification window: the plan observed nothing, so the
model can apply the recovery without spending the budget for a check that ran.

A selector verification has a second, separate convergence bound. Once the
requirement is a selector observation and `targets` has enumerated a candidate,
the projection names the selector and says the next turn must run the check or
change the target. `MaxVerificationActionTurns` bounds how many non-action
turns may follow: a real check attempt or a change resets it, and the run is
reported `UNRESOLVED` with the ordinary verification conclusion when the model
keeps surveying. This is not the verification budget and does not extend it; it
distinguishes a model that cannot construct the action from a model that has
not yet tried. A control refusal does not spend the verification budget, but it
is a non-action turn in this window, so repeated refused plans remain bounded.

HTTP targets are loopback-only. A check URL may be a page path when the plan
declares a service: `index.html`, `/index.html`, and `{url}/index.html` all mean
that page of the service origin, because the runtime already knows it. A target
that is still not a loopback http(s) URL is a request-level plan error that
names the accepted forms; it is not reported as an unavailable browser, which
would tell the model to stop attempting page checks entirely. The browser check
is optional: it discovers a headless Chromium/Chrome binary (`OHGO_CHROMIUM`/
`OHGO_BROWSER` may override), runs it against the already-ready local URL, and
reports unsupported when none is available. Its `contains` assertions inspect extracted page text rather than
serialized markup, normalize whitespace, and treat adjacent element text as
separated words; attributes and head/script/style content cannot satisfy them.
The core plan never requires Chromium.

A browser check can also measure DOM boxes (`geometry`), sample an animation
or assert a static element (`motion`), read boxes without asserting (`measure`),
or observe the resolved surface (`appearance`). Motion defaults to
`motion.expect: present` and samples the animation timeline; `motion.expect:
absent` requires the selector to exist and have no active animation, so
verifying a removed or disabled animation is a passing check rather than a
failed sample attempt. A missing selector still fails an absence check and is
not evidence that the element became static. An appearance assertion reads the browser's computed
mask/opacity for the selector, measures the left and right fade widths and the
centre alpha, and compares the symmetry and transition band the plan declared.
It proves the compositing the browser will paint, not sampled pixels; that
stronger observation is not claimed. Appearance is its own `VISUAL` evidence
class, because a geometry or behavioral check proves the page ran, not how the
surface looked. A plan that also samples motion uses a separate browser check:
one check carries one evidence class.

A browser check may also assert DOM bounding boxes. `viewports` names up to six
CSS pixel sizes, and `geometry` names up to sixteen assertions evaluated at every
viewport: same-edge comparison with another selector, whole-rect containment
(`within`), and inclusive numeric `min`/`max` bounds, each with a pixel
tolerance. `viewports` only chooses viewport sizes: the plan must pair it with
`geometry`, `motion`, `measure`, or `appearance` on the same browser check. The
schema states that requirement and a viewports-only plan is rejected before a
service or browser starts with the pairing guidance, instead of costing a turn
to discover the accepted plan shape. The headless CLI refuses widths below 500
CSS pixels, so geometry
emulates the requested viewport through the DevTools protocol, then evaluates a
probe that waits for fonts and two animation frames. The verdict names the
the failing viewport and measured pixels, and every rect is retained in the check
evidence. The verification evidence also carries the evaluated assertions and
measured rects (`Layout`), and completion reads them to prove a requested layout
outcome: a passing containment check on another element is not an expansion
proof, and a changed intrinsic-size element must itself be measured with its
rendered aspect ratio matching its intrinsic dimensions. Text-only browser
checks keep the CLI path and need no viewport.

Plan arguments accept the equivalent shapes models routinely emit: a service
`cwd` may be workspace-relative or an absolute path inside the workspace (an
absolute path outside it is still an escape and is refused), and a single
literal for `checks[].contains` is the same assertion as a one-element list.
These are contract normalisations, not relaxations: the containment and
assertion semantics are unchanged, and a shape mistake no longer costs a turn
that teaches the model nothing about the project.

A `script` check runs a deterministic command (Playwright, Node, or shell)
through the same shell path as a command check. `{url}` and `{port}` expand in
the command and are exported as `VERIFY_URL` / `VERIFY_PORT`, and the command's
exit status is the assertion result. With `assertion: interaction` the passing
result carries behavioral interaction evidence with target family `script` and
modality `interaction`; the script's declared interaction assertion requires a
live target (a loopback `url` or a declared service), a non-zero exit is a
verification failure with a diagnosis, and the evidence is explicitly labeled
script-authored rather than the runtime's own DOM observation. This is the
optional scripted path for interactions the browser tool cannot complete within
its bounded window; geometry, appearance, and a plain script check still never
satisfy `ObserveInteraction`.

The result carries the same `Executes`/`Finished`/`Verifies` evidence every
other capability uses, plus compact structured details (service state, pid,
discovered URL, per-check status/bytes/duration). A passing plan with a service
additionally reports `agent.RuntimeEvidence`, and that observation is what a
runtime execution objective accepts. Attribution is outcome-based, not
command-name-based: the runtime does not need to know that `npm run dev` is
this project's entry point, only that something the model launched became ready
and answered a check while it stayed alive. The model sees a short summary, not
a transcript dump. Completion still decides PROVEN; readiness, a tool call, or a
zero exit code alone is not proof.

## Repository checks

`check` is the repository-wide verification capability, separate from the
service lifecycle `verify` owns. Discovery reads the shared structural
inventory and the manifests it already observed; it starts no process.

1. `mode=discover` (the default) returns the ecosystem, the exact argv commands,
   the directory each would run in, and every reason a command was omitted.
2. `mode=run` executes only the requested kinds, sequentially, with one
   bounded timeout each and a 64 KiB output tail per command. Without explicit
   kinds it runs the test tier; when no test command is discovered or the
   inventory contains no conventional test source file it falls back to the
   static-plus-build tier (for example `tsc --noEmit` plus the build) instead
   of reporting `NOT_RUN` while a supported check exists. Rust source files
   count as potential test files because tests can be inline; when `cargo test`
   executes zero tests the default run also falls back to static+build. A
   TypeScript project plans the compiler check alongside a `lint` script,
   because lint and typecheck observe different failures. A package script the
   installed tool rejects as a broken command (an invalid subcommand or project
   directory) is remembered for the workspace and skipped in later plans, with
   the skip disclosed, until the script body changes; the test kind is never
   cached as broken.
3. Commands are argv, never a shell. A script name from `package.json` is
   passed to the package manager as an argument, so manifest text cannot inject
   shell syntax.
4. Test counts are parsed from Go, pytest, Cargo, and common JS runner output.
   Cargo's one-line-per-target `test result:` output is summed across targets,
   so an empty first binary cannot hide the tests that ran later. `0 tests`
   becomes `NOT_RUN`, never `PASS`. A check that did not run is distinct from a
   check that passed: a mixed run with at least one passing check and any
   `NOT_RUN`, `UNAVAILABLE`, or `SKIPPED_PRECONDITION` entry reports
   `INCOMPLETE` and does not claim verification.
5. Go commands are scoped by `path` (`go test ./pkg/...`). Other ecosystems run
   at the manifest root and the result says the scope was not applied.
6. Safety boundaries: the working directory must resolve inside the workspace;
   the process environment is filtered of credential-shaped variables; a
   `package.json` script body is inspected before planning and refused on
   destructive or privileged shapes; the body is disclosed in discovery. A
   package manager may still run pre/post lifecycle scripts, so approval
   remains `TierExec`. This is not a sandbox: a check can write inside the
   workspace and read files under `HOME`.

A passing run reports `Verifies` with the strongest successful check
(`test` > `build` > `vet`/static) and the command scope; a failing run is an
observed failure with its exit code and bounded output, not an unavailable
observation. Discovery reports `TierRead`; execution reports `TierExec`.

Shell verification preserves compound `&&` chains: a check followed only by
benign observations (`echo`, `test`, `ls`, `grep`, `wc`, `git status`) keeps
its evidence, while `||`, pipelines, and `;` after the check mask failure and
invalidate it. Redirection tokens such as `2>&1` are not command separators.
`node --check` is a static/build check, and conventional `make test|race|check|
build|vet` targets are recognised from their target name.

## Concurrency

- Shared tools run in parallel; `Exclusive(args)` tools drain the batch
  before and after. Results are reassembled in model emission order, so the
  transcript always matches the assistant message.
- Tool → loop progress flows through `Context.OnProgress`; loop → UI through
  `Config.OnToolProgress` (`started → update → finished`). Every
  transcript-visible outcome gets the pair, including a reused or refused call
  that never reached execution; an `AnswerRequired` refusal is excluded
  because the transcript projection removes it. The final report carries the
  post-`AfterToolCall` result, so the UI never shows output the model will not
  receive. Progress callbacks run outside locks.
- UI state is owned by the update goroutine. Loop goroutines send `Event`
  values through a buffered channel that drops on full — a stalled command
  is worse than a missing preview line. Approvals carry per-request reply
  channels, so an answer reaches the exact tool that blocked.
- Turns never overlap: a submit while busy queues (cap 5, refusal past it)
  and drains in order from the turn's end message on the update goroutine.
  Ctrl+c never quits: it denies a blocking approval and cancels a running
  turn (clearing the abandoned queue, reporting interruption), closes an
  open overlay, clears a non-empty draft, and on an empty idle composer
  points at the deliberate exit chords. Ctrl+d on an empty composer quits.

## Errors, by kind

| Kind | Shape | Example |
| --- | --- | --- |
| Infrastructure | Go `error`, aborts the run | transport failure, cancelled context |
| Tool outcome | `agent.Result{IsError}`, model retries | bad path, failing command |
| Schema violation | error `Result`, never raised | missing required argument |
| Misconfiguration | fail at construction | compaction without a summarizer |
| Spent budget | `nil` error at a turn boundary; `context.DeadlineExceeded` when it cancels an in-flight request | wall-clock deadline expiry |

Protocol/lifecycle failures are classified before a generic verdict:
`NO_MODEL_OUTPUT`, `OUTPUT_TRUNCATED`, `EXECUTION_INTENT_WITHOUT_TOOL`, and
`TOOL_NORMALIZATION_FAILED` stop a run in which no requested action executed and
are reported as review (non-terminal), preserving the task identity. A turn that
contains only hidden reasoning is the `NO_MODEL_OUTPUT` shape: one bounded
recovery request asks for a concrete call or answer, and a second reasoning-only
turn is a recoverable review, never a silent finish with no result. A turn the
provider cut off at the completion ceiling is `OUTPUT_TRUNCATED`: the recovery
raises the per-run budget to the model's own ceiling because the configured cap
demonstrably produced no action, and a second truncation is truthful review. Tool
outcomes carry a provider-agnostic `FailureClass` such as `tool_start_failed`,
`tool_runtime_failed`, `tool_transport_failed`, `command_failed`, `tool_timeout`,
`tool_cancelled`, `tool_authorization_denied`, `tool_invalid_arguments`,
`tool_invalid_selector`, `tool_invalid_target`, `tool_invocation_rejected`,
`tool_capability_unavailable`, `verification_failed`, or
`verification_insufficient`, so the UI can say whether failure happened before
or after execution. A model claim, a tool emission, and a
zero exit code remain distinct from verification and proof.

A shell command that ran to completion and returned a non-zero status is
`command_failed`, a negative observation rather than a capability failure: the
process started, produced output, and reported a result. It stays an error for
the model, but it does not enter the failure ledger, does not refuse an identical
retry, and does not veto completion. A recognised check that exits non-zero is
`verification_failed` instead, because it contradicts the final state the proof
depends on. A proven empty namespace (`git log` on an unborn branch) is an
absence observation even when git exits non-zero.

An unavailable capability is its own terminal class. `agent.ErrCapabilityUnavailable`
is returned before any provider request when the objective needs an operation no
constructed capability can perform; it classifies as `RunBlocked`, the task
records `CAPABILITY_UNAVAILABLE`, and its `ObjectiveState` is `BLOCKED`. It is
not `NEEDS_REVIEW` (nothing happened to review), not `FAILED` (nothing failed),
and not a model failure. An operation the live authority forbids is
`AUTHORITY_DENIED`, decided by `RouteTurn` or by projecting the objective to its
informational phase.

A deadline is not a failure: reporting it as one would make callers discard
work they were entitled to keep.

## Storage

The session store keeps the **agent view** of the transcript, not the wire
shape, so a later run with a different model is not fed host-specific
extensions. An assistant turn's content is persisted as **ordered blocks**
(text, thinking, tool call) rather than a flattened text-plus-calls pair: the
order is what makes a resumed transcript render the same sequence the live
turn did, and reasoning survives the round trip. Legacy rows without ordered
blocks still replay through their stored text and calls. UI-only messages are
dropped at write time. Writes use one
connection and one transaction per append (WAL on), which is what keeps
`modernc.org/sqlite` from reporting "database is locked" under its default
pool. A store that will not open degrades to running without persistence;
a resume id that does not exist is fatal, because an empty session would
look like wiped history. The full machine, project, session, derived, and
runtime ownership contract is
[`STATE_AND_PERSISTENCE.md`](STATE_AND_PERSISTENCE.md).

## Startup and project creation authority

There is no implicit project creation. `startup.Discover` and `resolveOptions`
are read-only; no discovery, option-resolution, runtime, or TUI path creates
`<root>/.ohgo/` as a side effect. Explicit creation paths are the interactive
stdin gate (`startup.Ensure`), the TUI wizard (`cmd/ohgo/wizard.go`), and
`ohgo run --init` (`cmd/ohgo/run.go`); all collect or supply decisions first and
commit through `project.EnsureWith` (atomic, id preserving). A cancelled
interactive gate leaves the directory exactly as it was found.

- `startup.Ensure` fast-paths when `State == Initialized`; otherwise it enters
  `Initializing`, prompts for the Git decision, the `.ohgo/` ignore decision
  (skipped when already satisfied), the project worker name, and the project
  name, and only then commits `git init -b main` (if confirmed), the confirmed
  ignore rule, and `<root>/.ohgo/project.yml`. A new repository starts on
  `main`; an existing repository keeps its branch, and neither discovery nor
  the fast path rewrites `.gitignore`.
- `resolveOptions` resolves project identity with `project.Load` (read-only),
  never `project.Ensure`. Interactive `ohgo` runs the gate before constructing
  the runtime. `ohgo run` discovers read-only and refuses an uninitialized
  project; `--init` fills missing metadata with the same deterministic
  suggestions (project name from the directory, worker from settings or the OS
  account) and records the ignore rule.
- The worker identity and project name are project-local
  (`<root>/.ohgo/project.yml`); Project A can name Alice while Project B on the
  same machine names Bob. A machine-global `settings.json` `identity.name` only
  seeds the prompt and is never written by it. Existing project ids are never
  regenerated on a normal restart, and changing the name or worker never
  changes the id. The complete state ownership contract is
  [`STATE_AND_PERSISTENCE.md`](STATE_AND_PERSISTENCE.md).

## Transports

Five protocols, not one:

- **Anthropic Messages** finalises tool calls inline (`content_block_stop`,
  explicit `message_stop`).
- **OpenAI Chat Completions** finalises after `[DONE]`/EOF because argument
  fragments have no terminator.
- **OpenAI Responses** (`openai-responses`) streams `/responses` for catalog or
  gateway rows whose effective route is that native protocol; bundled OpenAI
  chat rows declare a Chat Completions `route` and use the transport above.
- **Ollama native** (`ollama-chat`: NDJSON `POST {base}/api/chat`, tool
  calls reassembled per message, `done_reason` mapped with load-as-error).
- **Bedrock Converse** (`bedrock-converse`: `POST
  {base}/model/{id}/converse-stream`, AWS binary event-stream framing with
  prelude and message CRCs, tool calls closed by `contentBlockStop`).

The accumulator strategies differ on purpose — unifying the first two drops
the first fragment of every call. One Chat Completions transport serves
groq, together, fireworks, deepseek, cerebras, mistral, xai, NVIDIA NIM,
Gemini's compatibility endpoint, plus OpenRouter (with attribution headers)
and the OpenCode gateways (zen/go); the per-provider work is a base URL, a
credential name, and (for the gateways) the `x-opencode-session` header named
in catalog metadata and filled from the loop's session identity. Bedrock has
its own transport because its Chat Completions route does not serve Claude
models; authentication is an Amazon Bedrock API key. A user-declared
OpenAI-compatible endpoint (`settings.endpoints`) reuses the Chat Completions
transport, so local servers and internal gateways need no provider
implementation. MODEL CONTROL's
`+ Custom` row is the only endpoint surface: it reads the global settings
authority, persists through `config.Save`, and refreshes the registry so the
catalog is derived, never a second store. The editor exposes name, base URL,
and an API-key environment variable; context/output ceilings default to labeled
conservative fallbacks. `ai.ProbeProvider` checks reachability, authentication,
and model discovery without spending a completion or writing configuration; it
backs `/connect` validation, `/usage`, `/status`, endpoint probing, and the TUI
probe view. A catalog row's effective wire API is its `route` when set, else
its `api`; gateway discovery selects `openai-responses` only when the provider
declares a supported native `responses` endpoint. Azure is not a bundled
provider, and a custom OpenAI-compatible endpoint covers it.

## CLI and harness (`cmd/ohgo`)

Root runs the interactive session; subcommands: `run` (`--init`), `sessions`
(+ `show`), `models [provider]`, `clean [--keep n]`, `doctor`
(`--tools`/`--intelligence`/`--verbose`/`--json`), `init`
(`--model`/`--theme`/`--force`), `docs --dir`, `update [--check]`, `version`,
and cobra's `completion`. Persistent flags: `-m/--model`, `--workspace`
(ask|fuzz|build), `--resume`, `-d/--dir`, `--no-tui`, `--plain`, `--no-tools`,
`-y/--yes`, `--adaptive`, `--reasoning`/`--effort`, `--max-depth`,
`--max-turns`, `--max-model-calls`, `--max-tool-calls`, `--max-children`,
`--max-background-jobs`, `--deadline`, `--mouse`, `--live`.

Both interactive paths share one backend (`harness.go`): the full-screen
UI and the plain REPL call the same code for `/model` (static then live
discovery), `/effort` (the active workspace role's level or Auto mode, shown as
a fixed choice card in the TUI and a report in the REPL, validated against that
role's live model), `/compact` (state-first manual compaction with a concise
outcome),
`/sessions`/`/resume`, `/jobs`, `/usage`,
`/status`, `/update` (the same `update.Service` authority as `ohgo update`),
`/doctor`, `/connect` (a Provider Manager modal browses the
credential roster, an API-key modal collects the credential — pasted or
detected — then a wizard: validated model list → saved key + settings),
`/disconnect`
(file/explicit keys only; env/shell keys say where to unset), `/activity`
(read-only execution history), `/settings` (autonomy, experience, interface),
and the hidden `/experience` compatibility alias for deep inspection.
Presentation
differs; decisions do not. Commands parse before anything reaches the
model; a bare `/` is a path. `$sup <question>` opens the ephemeral support
surface (a SUP-role interaction that is never persisted and never enters the
main history); a bare `$sup` opens it with input focus and starts no
provider call, and ESC closes it. Answers are concise by default; a follow-up
asking for "more info" or expanded detail answers at greater length while
staying direct. With an empty support composer, `yy` copies the current
support answer to the clipboard. The `$sup` trigger and the `Ctrl+S` chord are
the support surface's only entries. Prompt history (`~/.ohgo/history` plus
the project scope, bounded, commands excluded, `OHGO_HISTORY_FILE` overrides,
empty disables) is the durable recall source. It is written and flushed before
an oversized prompt is copied to `.ohgo/scratch`, so Up/Down and Ctrl+P/N keep
returning the full text after scratch is removed.

`ohgo init` is a pure-planned wizard (`planInit`) writing
`~/.ohgo/settings.json`; it never overwrites without `--force`. `ohgo
doctor` checks workdir, config, sessions, catalog, endpoints, model
resolution, credentials, tool set, structural adapters, grep, semantic
servers, runtime, and configured MCP servers, grouped by domain and classified
`OK`, `FALLBACK`, `OPTIONAL`, `WARN`, or `ERROR`. The default check reports MCP
configuration without connecting; `--mcp` probes enabled servers concurrently
under a bounded discovery timeout and reports healthy, disabled, misconfigured,
unavailable, unauthorized, unsupported, or failed states. Only `ERROR` sets a
non-zero exit status; `--verbose` expands the compact counts and `--json` emits
the same ordered report for machines. `--tools` projects the live tool
registry (group, safety, active backend, purpose), `--intelligence` (alias
`--lsp`) maps workspace languages to structural adapters and resolved
language-server binaries, including unsupported extensions, and `--mcp` adds
the structured MCP server drill-down. All compose with `--json`, and the same
option words reach the in-TUI/REPL doctor. Recommendations carry OS-specific
install commands for missing optional accelerators, scoped to languages
detected in the workdir. The structured reports are shared with the in-TUI
doctor. `ohgo docs --dir` generates man pages + markdown from the live cobra
tree.

## Terminal workspace (`tui`)

The visual contract — identity colours, semantic tokens, Dark/Light values,
appearance preference, system detection, and fallback behaviour — lives in
[`../ui/DESIGN_SYSTEM.md`](../ui/DESIGN_SYSTEM.md). This section describes the
execution architecture around it.

The workbench separates runtime truth from rendering: `State.Apply(Event)`
is the only transition (terminal-free, test-covered); `Render(State)` is
pure and performs no I/O; `Program` bridges the agent loop via buffered
event/approval channels plus Bubble Tea commands. In full-screen mode the
program owns turn output and persistence outright: it clears the loop's turn
and compaction hooks (`SetTurnHook(nil)`, notice-routed compact reports), so
no turn ever prints raw text over the alt-screen and no turn persists twice.
Derived display phases
(`DeriveRuntime`: idle, working, streaming, running tool, awaiting
approval, shutting down) are computed per render, never stored.

- `internal/tui/model.go`: the state machine — composer, viewport (scroll + sticky
  follow), queue, overlays, sessions (Session Manager) and providers (Connect
  Provider Manager and its API-key modal) plus the models/jobs/theme pickers and
  the two-tab Command & Help Center (Commands / Shortcuts), workspace,
  probe/doctor/usage wiring. The theme picker stores an appearance preference
  (`auto`, `dark`, or `light`) separately from the resolved palette; Auto is the
  default for new and unset settings. `internal/tui/appearance.go` resolves the
  host appearance on macOS, GNOME/KDE Linux, and Windows, returns unknown for
  SSH or unsupported hosts, and falls back deterministically to dark. An
  explicit preference never probes; Auto probes once at startup and on a
  bounded 10-second poll. Theme resolution lives in one program seam and updates
  only presentation state, so it never resets the session or the composer. Slash
  discovery state filters the authoritative
  `Commands` registry inline — never a second catalog.
- `internal/tui/composer.go`: multiline input (alt+enter / ctrl+j), cursor editing,
  prompt history with draft preservation. Up/down move the caret and only cross
  into history at the prompt's first/last display row; alt+up/down and
  ctrl+p/ctrl+n browse history from any row. The composer is capped at six
  display rows and follows the caret, so recalled or pasted multiline text
  never expands into a full-screen editor.
- `internal/tui/entries.go`: transcript entries rebuilt from replayed messages in
  canonical content order (text, reasoning, tool cards), with tool results
  paired by call id, orphans kept, and UI-only messages skipped. Stored
  assistant content is re-canonicalized here, at the history boundary, so a
  session written before stream normalization cannot leak provider protocol
  into the viewport; the renderer never sees that syntax.
- `internal/tui/markdown.go`: dependency-free chat prose (fences, code, headings with
  hierarchy, nested/ordered lists, quotes, rules, links, tables with
  terminal-width-aware columns and a stacked narrow fallback). One wrap
  ownership: plain cells are measured and folded first, ANSI applied after,
  so styling never inflates the budget and raw model ANSI is consumed at the
  boundary. Partial streaming constructs render provisionally (unclosed
  markers stay literal) and converge on completion; rendering is a pure
  function of the accumulated text, so chunk splits cannot diverge it.
  A unified-diff fence (` ```diff ` or a structural diff body without a tag)
  renders through the shared diff row styles with add/delete tints; an
  untagged fence with an unambiguous language shape infers its highlighter.
  The heading role outranks inline emphasis inside its label, so `## **Title**`
  stays a heading rather than collapsing to the inline emphasis colour.
- `internal/tui/toolcode.go`: expanded bash invocations and result bodies
  highlight embedded heredoc source. The scanner tracks `<<TAG`/`<<-TAG`
  state across lines, infers the body language from the redirect target's
  extension or the tag, and renders known code on the shared code surface.
  The bash tool snapshots deterministic host write targets outside agent-tx
  and attaches a bounded unified diff to the result, so the transcript renders
  a coloured mutation card for host heredoc/redirect writes.
- `internal/tui/sanitize.go`: the trust boundary for everything else. Tool results,
  prompts, notices, composer input, and chrome fields pass here: SGR colors
  survive, cursor-movement CSI, OSC hyperlinks, carriage returns (folded to
  newlines, or spaces inline), and stray controls do not. A cursor-aware
  variant keeps composer cursor mapping exact across sanitization.
- `internal/tui/mode.go`: terminal mode control — button-event SGR mouse
  reporting (`?1002` + `?1006`) by default and alternate scroll (DEC 1007) only
  as the explicit `select` fallback. Reporting is the default because native
  terminals, tmux, and SSH all forward it; `?1002` adds drag motion only while
  a button is held, and all-motion tracking (`?1003`) is never enabled.
  `ResolveMouse` treats absence as `report`; `--mouse select|report` and the
  `mouse` setting override it, and anything unrecognised degrades to `select` so
  a typo never costs drag-copy. `select` leaves drag-copy with the terminal;
  `report` activates the application-owned hit-test, expansion, and logical
  selection path. Both modes are bracketed on entry and restored on every exit
  path; `Run` also routes SIGHUP through a graceful Bubble Tea quit so the
  terminal state is restored before exit. Bubble Tea decodes a whole SGR report,
  but a report split across reads can degrade to an esc plus a printable
  `[<Cb;Cx;CyM` tail, to an `Alt+[` followed by the remainder, or to several
  reports concatenated into one rune batch; `terminal_input.go` is an explicit
  state machine at the input boundary that consumes CSI and OSC sequences,
  recovers SGR mouse reports, retains a partial sequence until its terminator
  arrives, and never returns protocol bytes as composer text. A lone ESC is
  deferred for one frame while reporting is on so a fragmented sequence can
  claim it; a real Escape still dispatches through the semantic key path.
- `internal/tui/document.go`: the canonical transcript block model. `Entry` is the
  domain block; `BlockID` is allocated when a block enters the document and is
  never derived from a screen row. Tools and reasoning share the same
  presentation-only expansion transition, selected by Ctrl+O or a click.
  `BlockCopyText` projects logical content, stripping SGR/OSC and padding.
- `internal/presentation/chart` + `internal/tui/chartview.go`: deterministic
  visualization. The engine owns the typed dataset, planner, adaptive layout,
  and renderers; it emits semantic spans, never ANSI or terminal geometry.
  `/chart` derives a dataset from the measured `UsageLog` totals and transcript
  tool calls at zero model-token cost; `/chart <dataset.json>` presents a
  user-selected strict `Dataset` through the same path. `render_chart` returns
  only a compact acknowledgement to the model; its `Details` payload is
  UI-only. A chart is an ordinary `EntryChart` block in the one
  `TranscriptLayout`, re-planned at the current width on resize. The exact
  table is authoritative; the chart is derived. Contract: [`VISUALIZATION.md`](VISUALIZATION.md).
- `internal/tui/transcript_layout.go`: the geometry authority. Each block is projected
  once per revision and width into cached visual rows; a Fenwick tree maps
  document rows to blocks in O(log n). Width/theme/tier changes reflow all
  blocks; streaming and expansion render only the dirty block. Regex never
  determines row count, wrapping, or hit-testing.
- Frame coalescing: one `Update` applies the event it received and every event
  already queued before the renderer paints, so a burst of stream deltas, tool
  progress, and metrics becomes one state transition and one layout pass. Bubble
  Tea's renderer then paints at its own 60 Hz cadence from the latest `View`, so
  runtime event rate and presentation frame rate are independent. The bound only
  prevents one producer from monopolising a frame; no event is dropped and the
  next event resumes the same path.
- Activity grouping: adjacent completed tool calls collapse into one
  hierarchical telemetry footer
  (`+ [Phase: BUILD → FUZZ] · N tools · Xms`, Ctrl+O to expand). The phase is
  the measured workspace-authority span captured when the run opens and when
  its last member finishes; an unknown workspace omits the segment. A batch
  that contains a call's artifact (a mutation diff, an agent-tx shadow
  preview, or a chart) opens by default, because the artifact is the outcome
  the transcript exists to show; ordinary output stays compact. An agent-tx
  preview is a child block under its bash call row, auto-expanded
  independently of the call's collapsed raw stdout, with per-file diff
  budgets and compact `bulk` stat rows for lockfiles/large generated files. The expanded tree uses `├─`/`└─` branches, and
  each node carries its own status glyph, invocation, measured duration, and
  compact outcome. The macro tree and an individual node body are separate
  presentation flags: clicking a node toggles only its bounded detail, while
  Ctrl+O still toggles the batch. A running member, or a trailing batch in a
  turn that may still grow, keeps individual rows. Every tool row reserves an invariant one-cell status slot,
  so the shared spinner can become a check in place without shifting the
  invocation. The footer and each live block use presentation-only dwell/fade
  floors: a fast call holds its executing frame for 150ms, and a newly spawned
  uniform block eases through the three-phase RGB entrance. A block with more
  than one SGR role (diff tints, syntax tokens, heading above body) keeps its
  semantic colours instead of being flattened to one entrance colour, and
  output-first sealing never applies the fade because scrollback rows are
  printed once and cannot be repainted. A terminal frame interpolates its
  status colour into the success/error role over the same window. None of these
  phases changes semantic status, timing, ordering, or runtime scheduling.
  Reasoning remains its own accordion block, rendered through the markdown
  engine in a muted thought palette (amber body, brighter amber headings and
  emphasis, semantic code colours); a tool batch never hides the provider's
  thinking channel behind a footer.
  `ProjectActivity` remains
  the single owner decision for concrete activity: a running tool or open
  reasoning trace presents its action and prose through its own entry.
  `internal/tui/telemetry_bar.go` owns the one live phase and turn-metrics
  surface: a fixed row immediately above the composer, reserved even while
  idle, so starting, handing off, and finishing a turn cannot move the
  composer. The
  bar's left group is the shared spinner, one space, and the shimmering
  contextual action. The phrase names what the runtime is actually doing:
  a running tool contributes its argument-derived present-participle progress
  (`reading retry.go`, `running tests`, `resolving dependencies`), an open
  thought channel contributes its primary action (`inspecting the repository`),
  and only a phase with no concrete evidence falls back to the semantic word
  (`preparing workspace`, `formatting response`). A provisional answer candidate under
  publication review is named `verifying evidence` rather than `formatting
  response`; the footer status row stays telemetry-only, so phase changes cannot
  shift its counters. A provider transport state
  overrides the fallback with the measured status and retry countdown
  (`rate limited · retry 2/6 in 20s`, `credential rejected · stopped`), so a
  429 is never presented as workspace preparation. Phrases are lowercase and
  carry no trailing dots: the live row already implies ongoing work. Phrases are latched for a
  500ms floor so fast calls cannot flicker the row; the queued update coalesces
  to the newest action still true when the floor expires. The middle is pure
  whitespace; the right group pins measured elapsed time and the compact
  downward output volume
  (`3.9s · ↓1.1k tokens`) to the frame edge. Width math runs on plain text
  before shimmer escapes are applied, so the right block cannot jitter.
  The shimmer is a 30 FPS float coordinate with a cosine falloff of radius
  five; intensity above 0.65 adds weight and the colour interpolates between
  the muted and primary text roles. A terminal without TrueColor keeps the
  plain styled phrase. Output-first mode paints the
  same bar immediately above its composer. The active runtime phase is
  absent from the header, and the workspace authority (`ASK`, `BUILD`, `FUZZ`)
  appears only at the prompt boundary. A tool finalizes into that same block,
  so no live copy survives next to its stable representation.
- Non-blocking composer: typing, editing, history recall, and slash dispatch
  stay live while a turn streams. A normal prompt entered during execution is
  queued; commands (`/status`, `/usage`, `/theme`, `/cancel`, …) run
  immediately. `/cancel` reaches the foreground operation in the same
  precedence as Ctrl+C, so a background turn never locks the prompt.
- Guarded Escape: during a running turn the first `Esc` arms a two-second
  confirmation and only the second `Esc` inside that window interrupts, using
  the same cancellation path as Ctrl+C and `/cancel`. The warning owns the
  hint/status row in the warning role, and expiry clears it silently. Ctrl+C
  and `/cancel` remain immediate single-step pathways because they are
  deliberate control chords rather than a reflex.
- `internal/tui/viewport.go`: explicit FOLLOWING/DETACHED state. Detached mode anchors on
  `(BlockID, row)`, so appended output, expansion above the window, and resize
  preserve the reading position. The marker consumes a row and `MaxOffset` is
  clamped exactly.
- `internal/tui/selection.go`: logical selection by block/row/column, cell-aware copy
  (Unicode, wrapping, cross-block, reversed drags), and ANSI-aware reverse-video
  highlighting. Copy projects plain text; no renderer artifact can enter it.
- `internal/tui/clipboard.go`: OSC 52 framing (plain, tmux DCS passthrough, screen
  chunking), Base64 encoding, and capability gating. No external clipboard
  process is spawned. Both the full-screen UI and the plain REPL resolve the
  transport through `ClipboardForEnv`, so the same terminal writes the same
  bytes in either interface.
- `internal/tui/copycommand.go`: `/copy` extraction. The smart default selects
  the latest answer's largest fenced body, a unified diff from the answer or the
  turn's mutation tools, or the whole text in that order; `-a` keeps the answer
  verbatim and `-c` renders the conversation context. The extraction functions
  are pure and never touch the transport, so a failed copy cannot look like a
  success.
- `internal/tui/mouse_selection.go`: screen cell → visible frame row → `BlockID` +
  local row + column. Click toggles presentation state; drag updates the
  selection; release copies through OSC 52. Never maps a mouse Y to a
  scrollback line.
- `internal/tui/width.go`: cell-width measurement, truncation, wrapping
  (ANSI-stripped, CJK/emoji-aware, hard-breaks unbroken runs, combining
  marks stay attached).
- `internal/tui/layout.go`: responsive tiers (wide ≥100, medium 70–99, narrow <70,
  mini <40×8), content width, conversation height, a fixed one-row telemetry
  slot above the composer, and the bounded composer (two framing rules + input
  rows + slash suggestion rows + state line, all counted so reserved and
  rendered rows agree). Suggestion rows carry a
  viewport budget (`Layout.SlashLines`): on short screens they yield first
  so the transcript keeps a row. An open picker releases the composer rows
  it hides, and the picker area fills them instead.
- `internal/tui/style.go`: two palettes (dark/light) behind one resolver plus
  semantic chrome (typo degrades to dark; text plus color, never color
  alone).
- `internal/tui/view.go`: adaptive header/conversation/composer/status, bounded
  approval dialog (full invocation, resolved action, five-row collapsed payload
  with `v`/Space expansion, and a tool-specific session grant; the cap derives
  from the computed chrome, not a constant, and the separator blank yields on
  viewports too short to hold it),
  pickers, mini-mode notice, overlap-free slicing. The header keeps connection
  status only while a probe is in flight (`checking…`) or after a result lands;
  an unknown connection is omitted, and compact widths drop the segment. The
  wide task rail projects each `TASK` objective and todo onto one deterministic
  summary line by default (first meaningful heading/sentence, markdown markers
  stripped, word-boundary ellipsis), while the runtime projection keeps the
  full objective and todo labels. Clicking or hovering the row or its
  disclosure marker expands the full text and failure/status context wrapped
  inside the TASK viewport; only the separate retry glyph on an actionable,
  failed, reviewed, paused, or stalled row triggers retry. Sidebar budgeting is
  bottom-up: the integrations and insights tail is pinned to its own fixed
  rows with reserved floors, so expanding or truncating long TASK content never
  displaces or clips lower sections. Its proportional split caps at 52 columns
  on ultrawide terminals so the conversation keeps the rest.
  The transcript and the
  picker each emit exactly their viewport rows — entry separators live
  inside the budget, and a zero-row transcript yields to modal pressure on
  tiny screens rather than overflowing. The interactive transcript is a
  projection of `TranscriptLayout` and `Viewport`; ordinary scroll, drag, and
  streaming frames slice cached rows instead of re-rendering the document.
  The composer is two neutral border rules around the input with an inline
  slash-suggestion list and a queued-prompts line. Only the lowercase mode word
  before the `›` pointer carries authority hue; the frame stays on the adaptive
  border token. The telemetry bar sits immediately above the composer only
  while a turn runs and carries the live intent only; an idle frame reserves
  no row, so the transcript meets the composer directly. The measured turn
  timer and session telemetry own the left edge of the hint/status row below
  the composer; the keys that act on the running turn pin to its right edge in
  the faint tier, so the footer reports instead of reading as one long
  telemetry sentence. The
  upper rule is a
  border block header naming the live session
  (`──────────── [Fix failing parser] ───`), with a discrete `★` when
  the session is retention-protected; the title is `promptopt`-sanitized and
  width-bounded so it can never break the frame. The empty composer can carry
  one adaptive next-step ghost: after a settled turn, `suggest.Engine` asks the
  SUP role's model for `DONE` or one `CONTINUE:` action over a thin
  goal/conclusion/workspace slice. The worker prompt states that no tools or
  workspace inspection are available and ends on a newline; a mandatory
  reasoning model gets a longer capability-scoped deadline, and pseudo tool
  residue degrades to no suggestion rather than a protocol error. The ghost survives typing (hidden, then
  restored on an emptied composer) until the next turn clears it; the right
  arrow accepts it, Tab remains local completion, and the contextual action
  rail yields while it is visible. A timeout, error, or `DONE` reverts to the
  ordinary hint with no notice. `?` on an empty composer opens the
  Command & Help Center from the registry; while composing it stays literal. Overlays take
  over (transcript + composer hidden) so streaming output never fights a
  moving cursor.
- `internal/tui/commands.go`: the shared `/` registry (`ParseCommand`, `HelpText`,
  typo suggestions); both UIs dispatch through it.
- `internal/tui/picker.go`: the generic list state machine (query + cursor,
  highlight, scroll, window rows from `WindowSizeMsg`; whitespace-AND
  search with `provider:` pins and verified-price `free` matching;
  value-preserving `SetItems` under a generation guard). The model picker
  resolves native `provider/id` through the catalog with caller-built
  detail (context/price/local/caps).
- Catalog freshness (`internal/provider/catalog/dynamic.go`, `snapshot`): a
  successful live fetch is authoritative for its provider. `SnapshotAll`
  serves that roster exactly and does not re-inject bundled rows upstream
  dropped; providers with no live roster fall back to bundled rows, flagged
  stale. `RefreshProviders` force-fetches every target, replaces successful
  rosters completely, and preserves a failed provider's rows while recording
  the error. Cached rosters carry `last_synced_at`, source
  (`live`/`cached`/`fallback`), and added/removed counts; the 24h disk cache
  lives in `~/.ohgo/cache`. Gateway discovery reads the provider's own
  `/models` endpoint, synthesizes a callable row for every returned id (no
  bundled row required), and marks a row free when upstream prices prompt and
  completion at zero or its id/name carries the gateway's free convention.
  Admission is provider-scoped: Zen is paid-only because its free tier is
  restricted to the OpenCode client, while Go keeps every callable model.
  A `responses` entry uses the native Responses transport at its declared
  endpoint; the chat route delivered an empty function output for such a model,
  so it is not used for that protocol. A Google `generate-content` entry is
  still bridged through the OpenAI-compatible chat route. Only entries
  declaring no reachable protocol (System One decisions, embeddings) are
  refused. The Responses transport and the chat bridge both narrow a pinned
  tool to one advertised capability and request `"required"`, because the Go
  gateway rejects a named `tool_choice`; empty surfaces carry neither field.
  Synthesized rows infer
  thinking support from published reasoning metadata or their family name so
  an explicit effort is not silently dropped. Pricing presence travels with
  each record so unknown is never presented as free. `/model` exposes `r`
  and `Ctrl+R`, re-runs the active query on refresh, and reports sync telemetry
  in the modal footer. The TUI catalog is one immutable generation behind an
  `atomic.Pointer`: the disk cache is normalized once at startup, stale
  providers revalidate through a first-frame command, and each row carries its
  lowercase `searchBlob` so typing filters precomputed text. Dynamic set:
  `ollama`, `ollama-cloud`, `openrouter`, `opencode-zen`, `opencode-go` (plain
  `ollama` is part of the provider count with no bundled rows — local models
  exist only on the user's machine).

## Secret Boundary

The Control Plane owns one deterministic secret boundary (`internal/security`,
policy in `SecretPolicy`); tools and the model do not decide visibility. Every
external or project-derived result crosses it **before** it can enter model
context, evidence, a transcript, or durable state:

```text
tool / MCP / browser / shell / delegation result
    → Control Plane normalization
    → SecretPolicy.ScanSecrets (detect, classify, redact)
    → sanitized text + findings (no values, no partial values)
    → model-visible message / evidence / session / ledger
```

- Detection is deterministic and multi-signal: path signals, sensitive key
  names, structured `.env`/JSON/YAML/TOML/INI/shell/source assignments,
  Authorization/Cookie headers, URL userinfo and sensitive query parameters,
  connection strings, private-key blocks, known token shapes, JWT, webhook
  URLs, netrc, and a source-scoped entropy heuristic. An opaque context never
  turns an ordinary UUID, commit hash, timestamp, URL, public key, or
  documentation placeholder into a secret.
- Redaction replaces only sensitive spans with deterministic markers
  (`$$SECRET1$$`, ...) so keys, line structure, filenames, and surrounding
  configuration stay useful. `SecretPolicy.Visibility` can tighten the result
  to `METADATA_ONLY`, `HUMAN_ONLY`, or `BLOCKED`; `PUBLIC` is never assigned to
  a detected secret. A scanner failure is fail-closed (`SCANNER_FAILURE`), never
  clean.
- The agent loop seals every tool outcome after the host post-hook, including
  nested details and delegated child results. System prompts, runtime
  briefings, compaction input/output, restored history, and the commit and
  suggestion model paths run through the same boundary. `RunSubagent` inherits
  the parent policy. Tool results keep deterministic `$$SECRETn$$` markers for
  audit and correlation, but assistant text/thinking and live text deltas are
  re-sanitized so markers never reach model-visible reasoning or answers;
  redacted spans become `[redacted]`. Prose status words in a credential phrase
  (`when its API key is present`, `available`, `configured`) are not secret
  values and are not redacted. Source comparisons (`key === value`, `key ==
  value`) are not key assignments and are never redacted as credential values.
  Generic source constants such as `const KEY = 'cache-name'` are application
  identifiers, not credentials; higher-confidence names (`API_KEY`, `SECRET_KEY`)
  and token shapes still redact. Shell commands derive the same source context
  from source-file operands (`sed`/`cat`/`grep` on `.js`, `.ts`, `.html`, `.css`,
  …) and from source-inspecting commands with no file operand (`git diff`,
  `git show`, recursive `grep`/`rg`, or reader commands such as `cat`/`sed`
  whose target is not a config or credential file), so inline tool results
  carrying source code are not masked as secrets, while a command naming a
  credential file keeps its sensitive context. Source inspection relaxes only generic constant
  identifiers; plain-identifier secret rules stay strict so a credential line
  in the same diff or search result still redacts.
- Structured findings carry path, kind, positions, confidence, and source only.
  The action ledger records detection/redaction/blocked status and unique
  kinds/paths/sources, never a secret value. A secret read does not create an
  approval prompt; explicit human authorization remains the existing authority
  boundary for operations that would genuinely need raw disclosure.
- Default configuration is safe without user action: `security.secrets.enabled`
  omitted means enabled, and `visibility` omitted means `REDACTED`. The setting
  lives in `internal/config`; invalid visibility resolves to `REDACTED`.

## Credentials and discovery

- Precedence is explicit → credential file (`~/.ohgo/credentials.json`,
  0600, atomic) → environment → parsed shell startup files. Shell files are
  read as text and never executed; dynamic lines are skipped and reported.
  `creds` owns the table; `ai.Registry` wraps it with base-URL overrides
  (`SetBaseURL` replaces the whole base, `/v1` included) and explicit keys
  (`SetAPIKey` beats the environment, which is what makes gateways and test
  servers usable).
- Sources are labeled everywhere (`environment (X)`); values never reach
  output, logs, transcripts, or errors (`Scrub` + a test scanning doctor
  output for the test key).
- Bundled catalog rows answer offline; ids the bundle never saw resolve
  through live discovery (bounded timeout, stale-cache fallback).
  Discovered rows face the same validation as bundled ones; context-less
  rows are skipped, minimal gateway ids merge with bundled facts or not at
  all.

## External knowledge

External knowledge is a capability family, not an escape from the control
plane. Search, MCP, and Browser specialize one boundary:

```text
CapabilityRequest → admission → root budget → bounded execution
                  → provenance/evidence → verification → completion
```

- `knowledge` owns the shared vocabulary: capability/operation classes,
  mandatory provenance, evidence kinds, explicit bounds, and truthful failure
  classes. It is data only; it never authorizes or completes.
- **Search** (`search`, `search`) uses configured Brave/Tavily providers over
  HTTPS. Query, result page, snippet, response bytes, timeout, and retries are
  bounded; retries are separately charged calls.
- **MCP** (`mcp`) is a bounded stdio or streamable-HTTP JSON-RPC client. A
  configured server is an external actor: discovery describes capabilities but
  grants nothing, the classification map is authoritative, missing/typo classes
  are `unknown` and fail closed, and every capability carries the stable
  `<server>:<capability>` identity. Tool arguments are schema- and
  structure-checked, responses are byte/item/text bounded, discovery is cached
  with an explicit refresh, and cancellation kills the process. See
  [`MCP.md`](MCP.md).
- **Browser** (`internal/execution/tools/browser.go`) is GET-only read/navigation. Sessions are
  named and explicit, with an exact host policy, navigation/redirect/byte/
  char/link/session limits, a deadline, and a bounded history. Loopback,
  private, link-local, and metadata addresses are blocked; HTTPS-to-HTTP
  redirects are refused. There is no JavaScript, form, click, or mutation
  surface.
- **Live browser** (`browser_live`, `internal/execution/tools/browser_live.go`)
  is execution-class rather than external knowledge: one persistent Chromium
  session (loopback default; public hosts require `browser.allowedHosts`) with
  `open`/`observe`/`act`/`assert`/`capture`/`close`; `act` is
  `external.browser.execute` (FUZZ/BUILD, never ASK), supports
  `click`/`press`/`release`/`type`/`fill`, and only a passing `assert` after a
  dispatched `act` establishes an interaction transition for this tool; a
  declared `verify` script check with `assertion: "interaction"` is the labeled
  scripted fallback documented under Verification runtime. `press` holds the
  mouse button across calls until `release`, so a hold-based control can be
  asserted while held. Session shutdown through `tools.StopToolProcesses`
  closes the persistent session and removes its temporary profile.
  `open`/`observe` carry behavioral `page` evidence for rendered-content
  claims, but not for an `interaction_verification` requirement. Clicks scroll
  the target into view with `behavior:"instant"`, so CSS smooth scrolling
  cannot leave the mouse dispatch at pre-scroll coordinates. Contract:
  [`BROWSER_CAPABILITY.md`](BROWSER_CAPABILITY.md).
- **Budget** adds `external_calls` and `external_bytes` to the existing
  root-owned grant. Per-request caps bound one response; the root grant bounds
  the tree. A refused admission consumes nothing.
- **Authority** adds distinct capabilities: `external.search`,
  `external.mcp.read`, `external.mcp.mutate`, `external.browser.read`, and a
  reserved `external.browser.mutate`. External reads are medium risk and
  approved; external mutation is high risk, requires the strongest workspace
  authority, and is recorded as `ExternalMutation` with `Mutates=false` so it
  cannot become repository completion evidence.
- **Evidence** is untrusted and clearly delimited: every content line is
  prefixed inside an `[EXTERNAL KNOWLEDGE — UNTRUSTED DATA]` envelope. A
  search hit, MCP response, or page never sets `Mutates`, `Executes`, or
  `Verifies`. Cancellation publishes no evidence; truncation is explicit with
  a reason.
- **Credentials** never enter model context: search stores an environment
  variable name, MCP passes only named variables and logs none, and browser
  results exclude cookies, headers, and URL credentials.

## Performance notes

- Search prunes before it scans: built-in excludes (`.git`, `node_modules`,
  build caches) are pruned before any pattern or gitignore work.
- `grep` has a literal fast path (plain byte scan) gated on every option
  that affects the result. When `ripgrep` is installed it performs the content
  scan over the scope-filtered file list; the native scanner remains the
  fallback and handles files beyond the 4 MiB window. `glob` ranks by mtime
  with a deadline that returns partial results rather than nothing.
- `bash` output streams through a throttled (150 ms) sink; the UI never
  pays per-line for a build emitting thousands of lines per second.
- Token counting is heuristic (bytes/4, round up) behind a `Tokenizer`
  interface, so a real BPE encoder drops in without touching call sites.

Run `make bench` for the current numbers; `make check` for the full gate
(build + vet + gofmt + tests). Releases publish portable static tarballs
(`CGO_ENABLED=0`, Go adapters only) and multi-language tarballs (native cgo
build, all tree-sitter adapters) for linux/darwin × amd64/arm64, installed via
`install.sh` or `make install` (`~/.local/bin` by default); `install.sh`
prefers the multi-language artifact and `ohgo update` keeps the running
variant. The complete versioned-document and upgrade-verification checklist is
[`docs/RELEASING.md`](../RELEASING.md).
