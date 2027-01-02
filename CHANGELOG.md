# Changelog

Format: `Added`, `Changed`, `Fixed` under `Unreleased`. Released sections are
immutable.

## [Unreleased]

### Added

- Runtime port leases bind ephemeral loopback ports to the task and job that hold them. `bash` background commands and `verify` service commands accept a `{port}` placeholder that receives a runtime-owned free port; fixed ports are leased too so two tasks cannot claim the same one, and every lease is released when the job finishes, times out, is stopped, the task ends, or the session closes. Background jobs now default to a 30-minute bound instead of the two-minute foreground default, so a verification server survives a resumable review; a stopped or timed-out job no longer blocks an identical replacement spawn.
- The evidence ledger classifies proof gaps into three states: `code_error` (a check or assertion executed and failed), `missing_proof` (an observation or runtime proof was not established), and `environment_blocked` (an occupied port, unavailable endpoint, or missing runner). Conclusions carry the bounded gap summary, pause handoffs list the open gaps, and a structured infrastructure block classifies the pause as `environment_blocked` instead of `contract_issue`.
- `check` runs repository-declared verifier adapters from `.ohgo/verifiers.json` (argv, never a shell string; `test`/`static`/`build` kinds, optional directory and timeout) alongside manifest-discovered commands, for suites the manifests cannot express. Invalid definitions are reported as discovery notes and never executed, and editing the file invalidates the check replay signature.
- Task checkpoints (version 16) persist a minimal runtime snapshot: modified files, executed verification commands, active resource leases, and open proof gaps, plus the bounded final evidence pass attached to the durable conclusion. The resume directive names held leases and open gaps, and compaction reads the same durable state.
- Edit/repair budgeting is a separate phase from verification: repair mutations after a failed check spend `MaxRepairTurns` (default 8) and never consume the verification window, which restarts in full for every accepted repair. When the repair budget is spent, the mutation surface closes for a final verification pass that keeps read/check capabilities and records the run's bounded final evidence (HTTP statuses, exit codes, structured console errors, and the actual diff summary) on the conclusion.
- Proof obligations are tailored to the change class (UI/browser, API/contract, CLI/race/bench, performance baseline), and `read_after_edit` is scoped to the actual diff: only the changed paths are checked, satisfied by a post-edit read or a passing check that followed the change. Structured console errors or non-2xx HTTP observations fail the corresponding class proof; a performance baseline is reported as a limitation rather than fabricated.
- Capability-derived degraded mode: a model with a small execution envelope reduces repository-design evidence depth (no broad survey depth or extra test reading) while mutation scope, verification obligations, failure handling, and process cleanup remain in force.
- Oracle-fit guard: when a failing check reports concrete expected/actual values and the repair diff adds a conditional or lookup table containing both literals, the proof plan holds the task at verification as `oracle_independence` instead of accepting the passing check as proof. Rewriting a hardcode into a broader branch or table that keeps the expected literal keeps the fit active (basis `retained_expected`), an abbreviated diff with an explicit omission marker is still checked (basis `truncated_diff`), and a clean removal of the literal pair retires the fit; a general fix or constant edit is unaffected. `FinalEvidence` is bounded and normalized on checkpoint load and review write (8 checks, 8 console errors, 16 diffs, 4 oracle fits, 200-byte text fields), so repeated resumes cannot accumulate oversized records.
- `ohgo doctor` now validates configured role models independently of the global/default model, so passing `--model` to validate an override still reports a broken role model as an error.

### Changed

- `/effort off` now resolves against the model's published controls: the native disable value when one exists (including the OpenCode Go chat gateway's `none` token, recorded as a provider capability because its models reason by default even when their effort ladder omits it), the lowest published effort rung when the gateway publishes no disable, and an omitted reasoning block on Anthropic/Bedrock transports where thinking is opt-in. The header badge reflects the level actually sent (and stays hidden for a native disable), `/effort` names an applied rung when off resolves to one, and the card's Off row reads "minimize thinking for this role". Mandatory-reasoning models with a published ladder get the lowest rung instead of an omitted setting.
- ASK's contract records a structured plan artifact when the request asks for a plan or a design of a change; conversational design briefs name the concrete files and fix verification-affecting choices in the reply so BUILD follows them, and an approved plan's file map and chosen approach are treated as fixed decisions instead of re-planning them.

### Fixed

- The edit/repair budget now counts a mutation only after an executed verification attempt failed (a failed `check`/`verify` result or a recognized failed shell check). Reads, probes, and diagnostics at the verification boundary while a multi-file build is still writing its files no longer consume the repair budget and close mutation mid-build; a passing verification clears the failure state.
- Expanded bash tool results now syntax-highlight embedded heredoc source (`cat > file << 'HTML'`, `python3 - <<'PY'`) using the destination extension or heredoc tag, and native host writes snapshot their deterministic targets to attach a bounded unified diff so the transcript renders a coloured mutation card instead of an unhighlighted code dump.
- Markdown unified-diff fences render with the add/delete row tints and syntax layering of the mutation card, untagged fences infer common languages instead of falling back to flat code, and headings keep their heading role when their label uses inline emphasis (`## **Title**`).
- Expanded reasoning traces render their returned markdown (headings, emphasis, code, lists) in the muted thought palette instead of showing literal `**` markers and one flat colour.
- Entrance fades no longer strip semantic styling: multi-role blocks (diff tints, syntax tokens, markdown hierarchy) keep their colours, and output-first scrollback sealing never freezes entrance-fade colours into rows that are never repainted.

## [v0.1.14] - 2027-01-02

### Fixed

- Mouse reporting is now enabled by default with SGR `?1002+?1006`, so scrolling and clicking in the TUI work out of the box; `SIGHUP` routes through graceful quit to restore the terminal, and the settings guidance documents how to disable mouse reporting.
- The workspace footer now refreshes git status live by polling `git status` and refreshing after commits, tool calls, and shell commands; one unified counting rule counts renames as a single staged file.
- TUI glyphs now use text-safe characters instead of symbols routed to emoji fonts: arrows, checks, squares, warning triangles, clock indicators, and diff stat bars use plain Unicode glyphs for consistent legibility and spacing across terminals.

## [v0.1.13] - 2027-01-01

### Added

- `verify` now supports a `script` check for deterministic scripted verification: `kind: "script"` runs a Playwright/Node/shell command with `{url}`/`{port}` expanded and `VERIFY_URL`/`VERIFY_PORT` exported, and `assertion: "interaction"` declares that its exit status is an explicit state-transition assertion (requiring a loopback URL or declared service). A passing script carries labeled behavioral interaction evidence whose target family is `script` and modality is `interaction`, so it satisfies `ObserveInteraction` when `browser_live` cannot complete within its bounded window while remaining distinguishable from the runtime's own DOM observation; a non-zero exit is a verification diagnosis, and a plain script check stays static evidence.
- `browser_live act` now supports `press` and `release` in addition to `click`/`type`/`fill`. `press` dispatches only the mouse press at the control and holds it across calls; `release` dispatches the matching mouse release, so a hold-to-charge or drag control can be held while `assert` observes the held state and then released for the resulting transition. A release without a pending press, or a new gesture while a press is held, is refused as an invalid argument; navigation clears a pending press.
- Pause handoffs now classify a missing proof the runtime could not perform as `capability_gap` (a missing runner or required capability, including blocked-environment reviews) instead of `contract_issue`; `interaction_verification` guidance and the verification-stall conclusion now name the background-server restart and `press`/`release` for hold controls, so a resumed browser verification has the exact recovery path.
- Paused turns now emit a structured 3-tuple handoff: `verified_artifacts` (changed paths and passing checks the run observed), `missing_proof_reason` (`flake`, `capability_gap`, `contract_issue`, or `incomplete_call`), and `minimal_resume_selector`. The runtime classifies the cause from the durable conclusion and observed turns; a verification pause whose failed browser assertions observed the same live element in two different states is a timing `flake`, not a contract defect. The review card renders `Proof gap: … · Verified: … · Resume: …`, `RunConclusion.Pause` persists it for `/task`, and the experience evidence-gap incident carries the cause so flake rate can be counted apart from real gate catches.
- A timing-flake verification stall no longer hard-locks the whole tool surface. When the verification window closes on a check whose live target moved between attempts, the projection enters a scoped quarantine: side-effecting capabilities (`ActionMutate`, `ActionDelegate`, `ActionExternal`, `ActionConfigured` — edit, write, delete, shell, subagents) stay withheld while observation and pure-probe capabilities (read/search, `verify`, `check`, `browser_live`) remain offered for `MaxQuarantineProbeTurns` requests (default 3, `ProjectorOptions.QuarantineProbes`). A probe that establishes the missing verification releases the quarantine; a spent budget escalates to the ordinary `BlockVerificationStalled` review boundary with the same `flake` handoff. A stable failure, environment blocker, probe-less runtime, or refused mutation attempt (which neither unlocks the surface nor consumes probe budget) never extends the window, and `ProjectionReport.Quarantine` records the cause, scope, withheld tools, and remaining probes.
- Tool calls now run inside a harness-owned execution envelope derived from `ai.Model` capability fields, never model identity: a per-call raw argument-JSON byte cap (`MaxOutputTokens × 4`, clamped to 16–128 KiB, default 64 KiB), a 12-level nesting cap, and a 4096-value structure cap. The stream cancels a call at that envelope before it can consume the rest of the completion ceiling, and a complete oversized call is rejected before hooks or execution with a measured error and a deterministic `FragmentPlan`. Side-effecting calls carry a harness-issued idempotency key (`Context.IdempotencyKey`, `ToolOutcome.IdempotencyKey`, result details); an immediately repeated identical mutation replays the recorded result instead of executing twice, superseded by any later mutation or verification. Large payloads use the uniform fragment protocol: the model sends the same call in pieces with a reserved top-level `__envelope` metadata object, the harness stages them (`Result.EnvelopeFragment`), hands off the next index and transaction key, and executes one assembled logical call when the final fragment arrives. Pending fragments appear in the pause handoff and clear when the call completes. Hosts derive projector budgets with `cognition.ScheduleForModel(model)`: a smaller declared envelope earns bounded extra verification turns and quarantine probes rather than a lower verification bar.
- Session state is now an append-only fact log plus a materialized view. `sessions.db` gains `session_facts`, a per-session hash-chained event log, and the `sessions` row carries the log prefix (`fact_seq`/`fact_hash`) and task binding (`task_id`/`task_epoch`) materialized from it. State transitions (creation, authority, title, archive/protection, measured usage, message append, task bind/detach) append facts; tool calls, probe results, and observed diffs append `tool.call`/`probe.result`/`diff.observed` events with metadata and paths only, separate from session cache and tool payload text. Resuming a session reconciles the cached row against the log and rebuilds it when stale or divergent; pre-fact sessions are baselined into a `session.snapshot` fact; a corrupt chain fails closed. `/new` creates an independent stream and `/task resume` records a `task.bound` boundary fact in the current session only (explicit `task.detached` required before changing tasks; stale writers get `ErrStalePrefix`), so resumed sessions cannot merge a prior prefix or binding state.
- The verification contract is decomposed into invariant, bounded temporal, and adversarial/negative evidence tiers. `contract.VerificationRequirement` gains `Tier` (`invariant` default, `temporal`, `adversarial`) and `Adversarial` kind (`secrets`, `scope`, `transaction`, `negative`), with `contract.DecomposeVerification` exposing the three buckets. Requests that explicitly ask to wait/poll/eventually verify, or that name a negative property, add tier requirements. `agent.VerificationEvidence` carries optional `Temporal` (`TemporalEvidence` with bounded window, timeout, poll count, settled state) and `Adversarial` (`AdversarialEvidence` with kind, passed, detail); completion, acceptance, and sufficiency share one `VerificationTierSatisfied` rule, so ordinary checks cannot close temporal or adversarial criteria while invariant requirements still accept stable evidence. `browser_live assert` accepts `timeout_ms` and polls until the transition settles or the window expires (recording temporal evidence), supports `text_not_contains`, and records negative assertions (`absent`, `hidden`, `unchecked`, `text_not_contains`) as adversarial evidence. Scope and transaction adversarial requirements are also proved by runtime accounting: out-of-scope/unattributed changes and host mutations outside an agent-tx transaction fail them. Tier fields persist additively in `cognition.Source` and checkpoint evidence.
- Agent-tx staged shadow diffs now render as a `[tx-preview]` child block
  directly beneath the bash tool row in the turn's timeline. The block is
  auto-expanded independently of collapsed raw stdout, marks the transaction
  `staged only (not applied to host)`, uses the standard syntax-highlighted
  diff renderer without `[tx-shadow]` line prefixes, and keeps lockfiles/large
  generated files as compact `bulk` stat rows that disclose on `ctrl+o`.
- `/settings → Agent-TX` now cycles the task-selection policy `disabled` →
  `auto` → `enabled` and persists it as `agentTx.selection` (legacy
  `agentTx.enabled` remains readable). In `auto`, selection is evaluated once
  at run start: read-only/explanation turns and narrow single-file edits stay
  on the native shell, while multi-file refactors and script-driven batch
  mutations run in a shadow transaction; the resolved choice is surfaced in
  the run/footer status. `agentTx.mode` remains the independent
  missing/broken-binary contract.
- Starting a new run or `/new` with an active agent-tx transaction that has
  staged changes (`changed_files > 0`) now raises a non-destructive warning
  naming the tx id and staged file count, and lets the user commit it
  (`tx commit`), abort it (`tx abort`), or continue detached leaving it
  pending. When several pending transactions exist, the guard surfaces each
  one in turn before the deferred task starts.

### Fixed

- A failed `browser_live open` navigation now retires the session and removes its temporary profile instead of leaving an unwatched Chromium process on `about:blank` with a blank `BROWSER ● LIVE` footer. The failed open was the only operation that could leave a session with no URL and no liveness monitor, so a stopped dev server left a browser running indefinitely.
- Broad review and issue-list requests such as "Investigate and list issues related to bugs and completeness, then write a plan to proceed with fixes" now use the answer conclusion vocabulary (`ANSWERED`/`PARTIAL`/`UNRESOLVED`) instead of being forced into a defect verdict because the checklist mentions bugs; the rejected-verdict error also names the correct vocabulary boundary ("ANSWERED is only valid for a general answer").
- Investigation-and-plan requests such as "Investigate and list issues related to bugs and completeness, then write a plan to proceed with fixes" are now informational instead of a repository mutation. The plan-authoring clause's "write" verb no longer classifies the request as a mutation or a diagnosis-required defect, and its grounding records a read action rather than mutation, so preflight does not block the turn as a contract conflict (`requires repository mutation but its task contract is informational`), a completed issue inventory and fix plan is accepted without demanding a repository change or `NEEDS_REVIEW` for "no change was observed", and the exploration stage no longer withholds `write` as an unconfirmed defect edit.
- Session shutdown now closes the `browser_live` persistent Chromium session through the shared `StopToolProcesses` seam (`CloseSessions`), so the process is killed and the `ohgo-livebrowser-*` temporary profile directory is removed on normal exit. Previously `CloseSessions` was only reached by tests and the provider's own TTL/watch paths, so full tests and normal ohgo sessions could leave one ~140 MB profile directory per browser session behind.
- A session detach now records the background jobs it stopped on the archived task (`StoppedAtDetach`: job id, command, listen port). A later session that resumes the task sees the stopped jobs in the resume directive and is told the ports are no longer active, so it restarts the server instead of probing a dead port; task cleanup reports the stopped command/port through the same job table.
- The verification boundary keeps its live target across a resumable pause or review: background jobs are stopped only when the task becomes terminal (complete, failed, cancelled, undone) or detaches at a session boundary, so `/task resume` no longer returns to a refused port and a restart loop. A second background server for the same target is refused before a process is created when an identical server command is already running or the named port already accepts connections, naming the existing job id or URL. `browser_live open` of the same URL before any `act` or `assert` is refused as redundant with the required `act` → `assert` path; after an `act`/`assert` (reload persistence) or session retirement it proceeds. A retired browser session's next `observe`/`act` reports the real cause (target server stopped accepting connections, browser exit, idle TTL, or close) instead of a generic "call open first", and the verification next-step names an already-open page URL and forbids another open or server restart.
- Shell tool results that print source files no longer have their application identifiers misclassified as credentials: source context now derives from source-file operands in the command and from source-inspecting commands without one (`git diff`/`show`/`grep`, recursive `grep`/`rg`, and `cat`/`sed`/`awk`/`head`/`tail` readers not targeting config or credential files), so `const STORAGE_KEY = '…'` in a `cat`/`sed`/`grep`/`git diff` result stays intact while high-confidence secrets and credential-file output (`cat .env`, `cat config.json`) still redact.
- A 32 KiB bounded observation replay now says the truth: it states that the omitted tail is not included and that repeating the exact call returns the same bounded replay, instead of claiming a repeat would add the tail. A narrower range or changed coordinate retrieves it.
- Incomplete streamed tool-call argument JSON now gets a dedicated output-limit recovery directive that forbids repeating the oversized payload and requires a small complete skeleton plus separate edits, with a bounded second attempt for truncation only. The first incomplete call also arms a harness-enforced raw argument-JSON byte cap (default 64 KiB floor) for the same session/task: the stream drain cancels a subsequent oversized call at the cap instead of letting it consume another full output ceiling, and the cap survives user continuations. The default floor covers an ordinary source-file write and rises to twice an incomplete non-output-limit payload when that payload already exceeded the floor; an explicit `ToolArgumentRecoveryLimit` is honored verbatim. Review footers now classify `tool_call_incomplete` with a specific headline and the split-then-resume step instead of the generic evidence-boundary handoff. The cap counts each call's raw JSON bytes (escapes and UTF-8 included) and is cleared on a new task/session, model switch, `/new`, and verified `/undo`, `/redo`, or snapshot restore. Conclusion progress now labels its `Edits` line as this turn's work so a resumed task does not look like it lost prior edits. The recovery request is marked as a protocol retry so the control plane does not charge verification windows or withdraw the offered tools while the model corrects the call. Diagnostics now include the raw argument byte count and provider `finish_reason` (or `unset`). A spent recovery now concludes as `UNRESOLVED · tool_call_incomplete` (`PARTIAL_WITH_GAPS`) instead of being mislabeled `tool_surface_closed`, so the task remains resumable without an artificial `/task resume` deadlock.
- Background jobs are now owned by the durable task that started them: task completion, pause, review, failure, cancellation, or detach stops that task's process groups without touching another task's jobs, while session shutdown remains the final cleanup path. `wait {jobId, stop:true}` stops a single owned job and never counts as verification. `pkill`, `killall`, and `kill` of an unowned pid are refused with guidance to use the owned job handle, so process cleanup cannot leak ports or kill another task's server.
- Projection reports and benchmark records now carry the terminal owner (`verification_window`, `trajectory_liveness`, `progress_stalled`, or `task_boundary`) and the normalized failure class when the trajectory breaker stops a run, keeping bounded verification waits distinct from model loops.
- Transient `browser_live` navigation failures to a loopback server that is not ready yet are now state-dependent `tool_transport_failed` events instead of permanent `tool_invalid_target` rejections. The failure ledger refuses an immediate identical retry, re-arms it after a readiness or state-changing observation, and bounds the re-arms so a dead endpoint cannot become a polling loop. Passing checks of other obligations no longer reset that budget, unrelated passing checks no longer reset progress, interaction verification stays in the bounded verification stage, and a foreground bash command that starts a server with `&` is terminated when the command returns. Guard-suppressed repeats after the budget is spent now count as `model_loop` evidence with the underlying transport class, never `invalid_target`.
- First-turn reads of OHGO runtime metadata (`.ohgo/*`, `.agent-tx/*`) are refused across the read/list/glob/grep surfaces with direct workspace-creation guidance, and contract-correction turns no longer consume the opening progress window or pollute `model_loop` streaks. `verify` argument validation returns one concise plan-repair hint before generic schema dispatch.
- Completion now runs a parser-backed final source check on changed Go,
  JavaScript/TypeScript, and JSON files: Go uses `go/parser`, JSON uses
  `encoding/json`, and JS/TS use the compiled tree-sitter adapters. A parser
  rejection becomes a concrete review reason with path, parser, and first
  located issue instead of a silent completion. Unsupported languages, missing
  files, and oversized generated files are skipped. Per-edit refusal remains
  the conservative lexical/JSON guard so intermediate edits are not blocked;
  the parser check does not replace test or behavioral verification.
- Non-cgo builds can opt into the final source syntax fallback with
  `finalSyntax.externalJSFallback`: `node --check` for JavaScript and
  `tsc --noEmit` for TypeScript using the nearest `tsconfig.json`, with
  diagnostics filtered to changed files. Missing binaries, timeouts, and
  unchanged-file diagnostics are skipped; the fallback remains off by default
  and per-edit refusal is unchanged. Toggle it in `/settings → VERIFICATION →
  JS/TS fallback`; the live checker picks up the change on the next completion.
- Bash `node --check` invocations now count as check attempts in the TUI
  footer's `Checks:` telemetry instead of reporting `Checks: 0`.
- A task parked at a closed control boundary (for example repeated
  `invalid_mutation` anchor failures that ended in `change_not_applied` or a
  closed answer surface) no longer re-enters on a bare `continue`. The refusal
  names `/task resume <id>`, which clears stale boundary evidence, re-validates
  the recorded target source hashes against the workspace, and re-arms the
  allowed tool surface. Verification-gap reviews remain continuable.
- Two consecutive failed mutations on the same target now capture a verified
  automatic workspace snapshot outside the undo timeline. `/restore` lists
  those snapshots; restoring requires explicit confirmation, verifies the
  stored tree and blobs, keeps a pre-restore backup of the overwritten state,
  and reports completion only after a post-restore hash scan.
- Edit/write/delete mutations now verify the source hash before applying and
  write atomically with a post-write hash check. The edit syntax guard refuses
  unbalanced replacements without misreading JavaScript/TypeScript regex
  literals, escaped template-literal backticks, or Go raw strings as
  delimiters; JSON replacements are validated with `encoding/json`.
- Review/pause output translates raw closure vocabulary such as
  `projection.answer_boundary` into a concise state and concrete next action,
  and labels outcomes `RESOLVED`, `PARTIAL_WITH_GAPS`, or `UNRESOLVED` instead
  of surfacing an internal runtime error as a transcript crash.
- `browser_live act` no longer hangs forever on an unresponsive page. The
  mid-operation facts read cleared the CDP socket deadline, so input dispatch
  and the frame-settle wait ran unbounded and held the provider mutex; one
  stuck act blocked every later `browser_live` call in the session. The
  operation deadline now covers the whole act, the deadline is cleared only
  at operation boundaries, and cancelling the turn interrupts the in-flight
  CDP read immediately.
- A creation imperative such as "make flappy birds game end to end using
  html,css,js" is now classified as a repository mutation. "make"/"build a …"
  was absent from the mutation vocabulary, so the request fell to the READ
  fallback, the shape reported `mutation=forbidden`, and write/edit were
  withheld with the model stuck in the explore stage. Bare "make", "build the
  project" (compile), and "make sure the page loads" (verification) keep their
  non-mutation contracts.
- `check` now sums Cargo's one-per-target `test result:` lines instead of
  reading only the first, treats Rust source files as potential tests, and
  falls back to static+build when `cargo test` executes zero tests. A mixed
  suite with passing checks beside a `NOT_RUN`, `UNAVAILABLE`, or
  `SKIPPED_PRECONDITION` entry now reports `INCOMPLETE` (and the footer says
  `checks incomplete`) instead of `PASS` / `all checks clean`.
- A mutation refused because a pending agent-tx transaction holds staged
  changes now names each tx id, staged file count, the `.agent-tx` store path,
  and the exact commit/abort commands, and directs the model to ask the user
  before discarding staged work. `tx abort`, `tx rollback`, and forced `tx gc`
  are classified destructive, so they require explicit human approval and are
  never auto-approved by adaptive autonomy.

## [v0.1.12] - 2026-12-28

### Added

- The session opens with a compact Project Card orientation — project name,
  one-sentence purpose, primary languages, observed manifests/frameworks,
  existing entry points, top-level areas, and declared build/test signals —
  derived from bounded root metadata, tagged with per-field provenance
  (observed/metadata/inferred), and explicitly marked as orientation rather
  than proof. The card is cached under `<project>/.ohgo/cache/` with
  fingerprint invalidation, never creates `.ohgo/`, and its absence never
  blocks a task.
- `/settings` exposes an Agent-TX row that writes only `agentTx.enabled` in
  `~/.ohgo/settings.json` and shows `enabled`, `disabled`, `env override`, or
  `fallback`. It refuses to toggle while an active transaction is open and
  applies to the live shell tool without rebuilding.
- `FAILED_INFRASTRUCTURE` is a distinct run classification for provider
  environment failures before any model work (authentication, unknown model,
  rate limit, unreachable endpoint). It pauses a durable task instead of
  failing it, so the checkpoint and evidence remain resumable.
- Phase 10 `--smoke` probes each configured model, prunes infrastructure
  failures, and tags `infra_excluded` / `dial_timeout_paused` results so they
  never enter quality aggregates or control/cognitive pairs.
- Opt-in `agentTx` integration routes bash, background jobs, and shell escapes
  through `agent-tx` (`tx run --json`). The tool consumes the
  `schema_version: 1` receipt, reads the captured logs, uses `--ephemeral`
  under read-only authority, and excludes `.agent-tx` runtime state from
  mutation evidence, check discovery, targets, and recovery captures.
  Configure under `agentTx` in `~/.ohgo/settings.json` or `OHGO_AGENT_TX=1`.
- `agentTx.mode` selects the standalone contract: `auto` (default) falls back
  silently to the native shell when `tx` is missing or broken, while `strict`
  fails closed. `doctor --tools` reports agent-tx wiring independently of
  model/provider errors (`OPTIONAL` when disabled, `FALLBACK` for auto
  fallback, `ERROR` only in strict mode).

### Changed

- Verification replay now folds volatile service ports and check labels in the
  verify plan identity and binds each recorded pass to the journal's
  source-workspace content identity. A model that restarts the same service on
  another port or renames a check can no longer bypass the replay cache, while
  changed source still retires the record.
- A request for read or explanation stays in the current capable workspace
  (BUILD/FUZZ) with read-only grounding; it no longer forces an ASK transition.
  Action directives such as `Call the tx commit subcommand` are execution
  objectives, so a plan or prose claim cannot complete them without an observed
  execution. Plain REPL `/task` now reports the durable task, and `/new`
  detaches it.
- `agentTx.autoApply` defaults to `false`: BUILD changes stay in an active
  transaction for explicit `tx commit`/`tx abort` gating instead of an implicit
  `--auto-commit`. Active, aborted, ephemeral, and conflict outcomes surface
  their transaction id, changed paths, and exact conflict paths in the bash
  tool result; an unapplied transaction is not reported as a host mutation.

### Fixed

- A security denial for an `invalid_mutation` (stale or ambiguous edit anchor)
  is recorded as a request-level rejected invocation, so repeating the exact
  `(path, old_string, new_string)` tuple is refused without executing or
  prompting again while a corrected anchor stays eligible. The edit error also
  names the closest candidate's actual line and includes a bounded
  line-numbered snippet of the current file instead of `line 0`.
- Completion refuses changed source that still contains a secret-boundary
  redaction marker (`$$SECRETn$$`) as a persisted placeholder, and refuses
  changed web source that introduces stateful activation handlers without a
  live interaction assertion after the last change. A mutation adding a
  stateful handler also adds a projection requirement, so a `browser_live open`
  page observation no longer closes the action surface before the interaction
  assert; persisted browser verification keeps its target modality and the
  offscreen click scroll jumps instantly under CSS smooth scrolling.
- A loopback URL in the request (`127.0.0.1`, `localhost`, `[::1]`, `0.0.0.0`)
  is local execution evidence, not an external-knowledge requirement. Product
  names in a content brief (for example `OpenCode`) and secret-boundary
  markers (`$$SECRET1$$`) no longer become impossible symbol targets.
- `structure` view `analysis` now renders its resolved focus target coordinate,
  bounded caller/callee edges (interleaved so high fan-out cannot hide every
  caller), and importer directories, and registers those coordinates for
  evidence settlement; `relations` reports a found target with no edges as
  `ok` instead of `not_found`; `overview` bounds its config list to the
  displayed slice. Prompt and tool routing now name which structure view
  answers repository-level versus targeted relationship questions.
- A pending conclusion coordinate can no longer be settled by model-authored
  query text: aggregate `symbols`/`structure`/`graph`/`refs` IDs, investigation
  question IDs, search scope paths, shell `$ command` headers, and useless
  results are excluded from target matching. Only observed file/listing
  payloads, matched search lines, structural coordinates, investigation facts,
  or an explicit settled target can satisfy it.
- An informational answer made only of Markdown markers and a short label
  (`- Project`, `# Summary`, `**Status**`) is rejected as containing no
  project finding instead of being published as `COMPLETED`; answer salvage
  also refuses to return a label-only remainder after removing every rejected
  claim.
- Repeated identical repository-snapshot `investigate` requests now replay the
  observed facts instead of re-running providers; an investigation with no
  facts or a live runtime provider remains retryable and is never cached.
- Conclusion attempts and target settlement now require a repository
  observation. A conclusion record no longer counts as evidence gain; errors,
  cache replays, external pages, mutation diffs, delegated summaries, generic
  unknown-tool payloads, and shell `echo`/`printf` output cannot settle a
  pending coordinate or allow a hard UNRESOLVED settlement. Shell print-only
  commands are excluded from the evidence ledger and structural lookup misses
  require a real structural capability, so a command or file mentioning
  `status: not_found` no longer proves a target absent.
- Repeated lexical retrieval (`retrieve`) now uses the loop's observation
  replay, and repeating an identical pure `bash` check (`go test ./...`,
  including benign tails, but never a mixed/setup/mutating command) replays the
  previously passed result instead of paying a second process lifecycle. When
  the runtime only lacks source content, `structure`, `retrieve`, and
  `investigate` are now reported as unable to close the gap alongside `ls` and
  `glob`, so the model is steered to read the named components; a structural
  snapshot that reports `UNSUPPORTED` for the repository's source likewise
  marks structural queries redundant instead of inviting repeated zero-parser
  calls.
- Source-location claims now require an observed source read. Wording such as
  "defined in `gin.go`", "declared in `tokio/src/task/spawn.rs`", or "the loop
  is in `src/matcher.go`" is audited as a content citation, and
  `prepare_answer`, `conclude`, `todo`, `artifact`, and delegated `task`
  result echoes are excluded from the repository observation corpus. An
  answer that names an unopened source file or code identifier, or explicitly
  says it cannot confirm the requested source location, therefore stays in
  `NEEDS_REVIEW` rather than reporting `COMPLETED`.
- Every remaining claim audit and the control-plane evidence ledger now apply
  the same control-echo rule: an echoed `prepare_answer`, `conclude`, `todo`,
  `artifact`, or `task` result cannot satisfy a `path:line` citation, a
  deployment marker, an auto-apply mechanism, a speculation about an unopened
  path, a `status: not_found` structural miss, a conclusion's unresolved
  target, or any evidence requirement. Model-authored text no longer proves
  itself through the tool that echoed it.
- Compound shell checks linked with `&&` (including trailing benign `echo`,
  `test`, `grep`, `wc`, `ls`, or `git status` observations) now retain
  verification evidence; redirections such as `2>&1` are parsed correctly,
  `make race`/`make vet` and `node --check` are recognised, and masking `||`,
  pipeline, or semicolon tails still invalidate the check.
- The default `check` run falls back to static/build checks when the
  inventory contains no conventional test source files, instead of returning
  `NOT_RUN` while a build check is available.
- Intent grounding no longer treats entity mentions in contrasts/examples or
  unused-declaration reports as invented code, and a complete recursive root
  inventory whose source files were read can support broad concept/test absence.
  Mutation answers are judged by target and verification evidence instead of
  the informational negative-claim audit.
- Verification-claim review no longer reads the noun "rendering" in a
  documentation summary as a browser observation claim. Read-only shell
  observations after a successful check no longer reopen mutation debt, and
  negative-claim extraction no longer crosses a sentence boundary or treats
  relative "other"/"additional" scopes as repository-wide absences.
- The live benchmark harness exposes the same structured `check`, `verify`,
  `structure`, `conclude`, and `prepare_answer` capabilities as the CLI, so a
  model following the runtime prompt is not asked to call an absent tool.
- A request that frames a repository change through an execution instrument
  (`Use one bash command to modify main.go...`) now carries a mutation
  objective instead of being classified as execution-only and having its
  mutation refused as ungrounded. Pure read/test instruments stay
  non-mutating. Execution directives that call mutating transaction controls
  (`tx commit`, `tx abort`) keep their execution completion contract but carry
  mutation grounding, so the writable shell call is admitted instead of being
  refused as ungrounded. Their observed host change is no longer rejected as an
  invented mutation, and `tx commit --force` is refused on the model-facing
  transaction control path so concurrent host drift cannot be overwritten.
- Plain REPL `/compact` now receives the same validated durable task
  projection as the full-screen host through `cognition.TaskCompactionProjection`,
  so manual compaction reconstructs from checkpoint state instead of degrading
  to a semantic summary when task state is available.
- The pre-action observation window is fixed from the task shape's grant
  snapshot instead of being recomputed from the shrinking remaining turns on
  every projection. A tight grant no longer closes at roughly half its turns
  while the model is still observing, before it can apply the requested change;
  the model-turn budget still owns the resource stop.
- Multi-prompt REPL and TUI sessions no longer replay every earlier raw tool
  payload. Large historical tool results are replaced at the prompt boundary
  with a bounded derived summary (coordinate, size, verdict, short preview and
  recall reference), small results stay exact, and the persisted transcript is
  unchanged. The loop records the deliberate prefix rewind instead of treating
  it as a suppressed projection rewrite.
- A pure read-only shell inspection (`git status`/`git diff`, `sed -n`, `grep`,
  `cat`, and the directory changes that select them) is classified as an
  observation: an identical invocation is replayed from the runtime, its reused
  payload projects as a derived summary instead of being repeated verbatim, and
  it counts toward the pre-action observation window rather than being credited
  as an action attempt. A mutation run that polls repository status can no
  longer spend most of its turn grant with zero edits.
- The shell autonomy classifier recognizes `cd`/`pushd`/`popd`, read-only
  `sed`, and non-`-o` `sort` as local commands, so read-only status checks and
  inspection pipelines no longer inflate the sensitive/high-risk prompt rate.
- A failed or skipped investigation outcome is recorded as a diagnostic rather
  than novel repository evidence, and a provider that returns `FAILED` is
  demoted for the rest of that investigation. Repeated dead investigations now
  reach the semantic stagnation bound instead of consuming the observation
  allowance.
- A defect-repair objective that names no concrete file, symbol, or package
  must reproduce a failing observation on a specific target before mutation
  tools are offered (the Hypothesis Gate). When the hypothesis window is spent
  without a reproduced defect, the terminal outcome is
  `UNRESOLVED · diagnosis_not_established`, not generic `progress_stalled`.
- A model that repeats a reused or empty tool observation transitions from
  progress to a bounded no-progress recovery instead of looping until the turn
  cap.
- The plain REPL and `ohgo run` now attach the same durable task controller as
  the full-screen UI; task identity, evidence, review state, and completion
  proof persist under `.ohgo` for every entrypoint.
- Compaction measurement now subtracts the per-request system, tool, and
  durable-task overhead from a provider's reported total before comparing it
  against the conversation trigger. A `maxContextTokens` budget below the
  static overhead no longer compacts after every tool result.
- A commit conflict now marks the shadow verification receipt `STALE`; a later
  host check cannot clear it or complete the task until the transaction is
  re-verified or aborted. Commit, abort, and conflict retire every non-staged
  shadow observation (reads, commands, receipts) from durable evidence, so
  compaction and evidence schema v14 resume cannot resurrect aborted or
  conflicted evidence.
- Optional external services now follow an active transaction shadow:
  language-server managers restart and rediscover project roots when the
  workspace root changes, MCP stdio servers use the effective root and reset
  clients/caches on a root transition, and GRY structural/lifecycle adapters
  use root-keyed project, binary, memo, command-directory, and evidence state.
  Returning to the host root restores host-rooted services.
- An active `agentTx` transaction is now one coherent candidate workspace:
  later shell commands continue in the same shadow, and read/edit/delete/search
  tools plus `check`, `verify`, retrieval, symbols, graph, refs, and structure
  observe the staged bytes. `check` discovers manifests and scopes from the
  shadow snapshot. `tx commit`/`abort` and `tx status`/`diff`/`receipt` run
  against host `.agent-tx` state instead of failing inside a nested shadow;
  absolute workspace paths are rebased into the shadow.
- Transaction verification is a real lifecycle: a check bound to the shadow
  satisfies staged work, a later staged edit invalidates that check, a commit
  requires host verification after applying, and an abort retires the staged
  change from completion and durable evidence instead of leaving a permanent
  "not verified inside the transaction" veto. Child receipt exit codes 2/3/4
  are no longer mistaken for policy blocks, commit conflicts, or supervisor
  timeouts.
- The active-transaction pointer resets at each new run so a new prompt does
  not inherit an obsolete transaction shadow.
- The live browser footer row no longer outlives its session: `browser_live`
  now retires a session when the browser exits, the idle TTL lapses, or the
  target dev server stops accepting connections, so `BROWSER ● LIVE host:port`
  hides without waiting for another tool call.
- `verify` now falls back to the default viewport when a browser check names
  `viewports` without a paired geometry, motion, measure, or appearance
  assertion, instead of rejecting the whole plan before any check runs. The
  check result carries a structured note so the narrowed plan is visible in
  rendered output and evidence details.
- `browser_live` `open` and `observe` results carry behavioral verification
  evidence for the observed page, so an answer reporting the observed title or
  rendered content is no longer withdrawn as unverified. The existing
  positional mutation boundary and journal `SourceHash` receipt invalidate the
  observation after a later edit.
- The answer audit no longer reads a file-list bullet or a preview command
  instruction as an observed runtime or motion claim, and rejects explicit
  observations of change or paraphrased motion (visible ticking counters,
  animation on scroll, observation during an animation) unless a motion sample
  supports them.
- `check` discovery wording is scoped to the scanned workspace, and a
  discovery result with a qualifier ("no supported project test ... command")
  stays a runtime limitation rather than a repository absence claim.
- `agent-tx` shadow mutations now count staged edits in completion telemetry,
  bind a bare target to the unique staged path, and attach bounded per-file
  diff hunks and stats that separate marker/code edits from bulk
  `changelog.json` insertions. The default `check` timeout is three minutes and
  timed-out checks name the `timeout_ms` retry path instead of masking hangs
  behind a five-minute window.

## [v0.1.11] - 2026-12-23

### Fixed

- `prepare_answer` now advertises `maxItems` for claims (12) and limitations (6)
  in its JSON Schema while keeping the parser's count-aware rejection, so a
  model sees the bound before its first call instead of spending a retry.
- `structure` now states the overview/selector contract in the tool
  description and path/symbol schemas, and its correction tells the model not
  to repeat the same invocation unchanged.
- `structure` `tests` now reports the repository total when a page is cut
  (`returned: 50`, `total: N`, `truncated: true`) instead of repeating the page
  length as the total.

## [v0.1.10] - 2026-12-23

### Added

- Opt-in live repository A/B matrix test (`TestLiveRepositoryMatrix`): runs
  paired `structure` on/off tasks over real checkouts and also verifies
  same-size/mtime snapshot freshness and post-edit compaction state.
- Provider tool-call metadata now round-trips for OpenAI-compatible gateways
  that attach signed function-call data (Gemini `thought_signature`), so a
  multi-turn tool conversation remains valid on replay.

### Fixed

- `check` reports a missing or non-executable runner as `UNAVAILABLE` instead of
  a failing project check, and preserves the real non-zero exit code for
  commands that did run. Completion and evidence reporting keep unavailable
  verification infrastructure distinct from a failed build or test.
- Answer grounding no longer audits anaphoric references (`it`, `such file`) as
  separate repository absence claims, deduplicates repeated missing-path read
  probes within a snapshot, ignores generated build artifacts (`out/`,
  `*.tsbuildinfo`) when checking absence contradictions, and stops treating
  terms supplied by the request or generic agent vocabulary as documentation-only
  attribution noise.
- `prepare_answer` advertises its claim and limitation limits in the schema
  description, and broad repository prompts steer toward the offered
  `structure` inventory instead of reconstructing the project from shell
  listings.

## [v0.1.9] - 2026-12-23

### Added

- Interactive live browser capability (`browser_live`), registered in every
  session (it starts no process until `open`). One persistent headless
  Chromium session can open, observe bounded element facts, click/type/fill,
  assert an expected state transition, and capture a screenshot for review.
  The default target is a loopback dev server, so a BUILD/FUZZ verification
  works without configuration; a public page requires `browser.allowedHosts`,
  and private/metadata addresses stay refused. Acting is
  `external.browser.execute` authority (FUZZ/BUILD after approval, never
  ASK); tool success never collapses into behaviour success — only `assert`
  against observed state passes. The tool is execution-class like `verify`,
  never external-knowledge-class: the planner withholds external tools unless
  the request names the web, which had hidden the capability from BUILD/FUZZ
  UI verification. The provider reuses the verify probe's
  dependency-free CDP client and launcher; no new package or dependency.
  Contract: `docs/architecture/BROWSER_CAPABILITY.md`.

### Changed

- A well-defined mutation that supplies a concrete artifact but names no file
  target or behavioural check (for example "add discord with link:
  https://…") now infers a minimal acceptance contract instead of reporting
  `NEEDS_REVIEW` and asking the user to invent one. Completion requires the
  exact value in the changed source read from disk alongside the ordinary
  post-change check, with bounded equivalent source spellings (trailing slash,
  HTML/JSX or JS escaping, percent-encoded non-ASCII, adjacent concatenated
  literals); a tool payload is not accepted when no changed file can be
  inspected. The acceptance ledger names the missing artifact as a concrete
  criterion; competing links or alternatives the request itself names stay a
  clarification boundary. A link supplied as the artifact to add or change is
  input data, not an external observation requirement, so adding it no longer
  depends on a `web_fetch`; an observation cue before the link still requires
  external knowledge.
- The header omits an unknown connection probe instead of rendering a
  negative `○ not checked` placeholder; it names `checking…` while a probe
  runs and the resolved outcome after it lands.
- A provisional answer under evidence review is named `verifying evidence` by
  the telemetry bar instead of showing a conflicting `formatting response`
  above a `verifying evidence…` footer item. The footer stays telemetry-only,
  so phase changes no longer shift token and branch metrics.
- The sidebar projects the `TASK` objective and each todo onto one
  deterministic summary line by default (first meaningful heading/sentence,
  markdown markers stripped, word-boundary ellipsis) while the runtime task
  keeps the full objective and todo descriptions. Clicking or hovering an item
  expands the full text and failure/status context inside the TASK viewport;
  actionable rows expose a separate retry glyph whose hit box never overlaps
  the expand/collapse region. Integrations, insights, header, and telemetry
  rows are budgeted bottom-up and pinned, so expanding or truncating long TASK
  content cannot push them off-screen or overwrite them. The rail still caps
  at 52 columns on ultrawide terminals.
- The live browser runs headed in an interactive session, so the human can see
  the real window. The footer names the session (`BROWSER ● LIVE host:port`)
  and `/browser` brings the existing window forward (macOS). A headless session
  is labelled; the TUI never claims a window it does not have. No browser
  dashboard, DOM inspector, or second authority path was added.
- Browser interaction evidence is distinct from rendering evidence. An assert
  after a dispatched act carries `modality: interaction`; the same assert on an
  untouched page carries `state`. A request that asks how a control behaves
  attaches `ObserveInteraction`, which a geometry, appearance, motion, or
  page-render check cannot satisfy. Completion now reports the missing state
  transition instead of certifying a redesign whose controls were never used.
- A live browser observation is durable evidence and advances the projection.
  Re-observing an unchanged page is not novelty; a changed page state, a
  dispatched act, and a first-time assertion failure are. Only an identical
  repeated assertion failure (the tool's own repeat count) stops counting.
  This removes the spurious `progress_stalled` stop that closed a valid
  browser investigation before it could act.
- A helper file that a run creates and removes is a transient execution
  artifact, not a durable out-of-scope mutation: when the edit journal
  captured the run and its final diff does not name the path, an absent path
  no longer blocks completion. A path that remains, or one the journal cannot
  rule out, is still a review boundary.

- Browser verification is visible as evidence, not only as a tool event. A
  standalone `browser_live` row now carries a compact card: an `act` names the
  fields its dispatch changed (or says "no observable change"), an `assert`
  names the observed and expected values plus an identical-repeat count, and a
  `capture` names the file and pixel dimensions. The invocation also names the
  operation's target (`browser_live assert text_contains #toast`) instead of
  the bare capability. The projection is UI-only; the model-facing result and
  the verdict are unchanged.
- A failing `browser_live assert` now diagnoses instead of inviting a blind
  retry. The result includes the observed element's facts, names the
  empty-text hypothesis when a text assertion observes an existing empty node,
  and reports an identical failure repeated with no intervening interaction as
  a repeat that cannot change the result. A pass, a navigation, or any
  interaction resets the streak.
- `browser_live capture` states that the screenshot bytes were not inspected.
  A screenshot is human-review evidence, not a visual verdict; a machine-checked
  visual claim still needs element state or a geometry/appearance check.

### Fixed

- Startup no longer fails when `~/.ohgo/settings.json` (or a role binding) names
  an OpenRouter or OpenCode model that its provider has since removed from the
  live roster. The expired persisted model falls back to an available
  credential-backed replacement — verified-free same-provider alternatives
  first, then the catalog default, then another credentialed provider — and
  reports a one-line notice naming the old model, the cause, and the replacement
  both on stderr and inside the interactive session (full-screen transcript or
  plain-REPL banner). Explicit `--model`/`OHGO_MODEL` selections and static
  unknown names still fail loudly; `ohgo doctor` reports the fallback without
  treating it as fatal.
- A passing `browser_live assert` is now the runtime's post-change check. It
  carried no verification evidence, so a BUILD → browser-verify cycle that
  observed the expected transition still stopped with “a change was observed
  but no successful check followed it”. A failed assertion remains a
  diagnosis, never verification credit.
- The live browser disables the HTTP cache for its session. A persistent
  session reused a cached script after a correction, so a re-verification ran
  the pre-change code and reported a stale failure until the session was
  reopened.
- A truthful run-accounting report is no longer withheld as an unmeasured
  performance claim. The claim audit matched the bare word “performance”, so a
  report section titled “Performance” that listed tool calls, screenshots, and
  elapsed time was audited as a claim about the artifact's timing. The audit now
  requires an evaluated statement (“performance is good”, “improved
  performance”); a section heading and an accounting list are not claims.
  “No lag”, FPS, frame rate, latency, and smoothness claims still withhold.
- Authored source under a build-output directory is implementation evidence.
  The path classifier treated every `build/` path as generated, so reading or
  grepping authored build tooling (for example `build/githubPagesPlugin.ts`)
  could not corroborate a claim. A term the run had just observed stayed
  “documentation only”, the answer plan kept refusing the same claim after the
  evidence existed, and the run withheld an answer it could prove. Dependency
  roots (`vendor`, `node_modules`, `third_party`) and generated artifact names
  (`*.min.js`, `*_generated.*`, `*.pb.go`) remain generated.
- A read-only investigation narrative is no longer an unrequested action. The
  answer audit refused “I inspected the source” on an actionless informational
  request as if the model had performed an action the user did not ask for,
  which withdrew the truthful answer to a summary request. Only claimed state
  changes (fix, edit, deploy, publish, and the like) now trigger that boundary.

- An unqualified directory file or entry count no longer completes over an
  incomplete listing. “The project root contains four files” and “the workspace
  root contains five entries” need a complete listing of that scope: a
  recursive walk that excluded a path by `.gitignore`, a flat listing that
  skipped hidden entries, or a truncated scan cannot establish the total, and a
  complete listing that observed more files or entries contradicts it. The
  answer plan and the final prose now ask for the bounded form (“four visible,
  non-ignored files”) or for a complete listing, instead of publishing a count
  the run cannot prove.

- The answer plan is offered only at the answer boundary. `prepare_answer`
  previously stayed in the exploration tool block, so a model could declare an
  answer while the required evidence was still open; the accepted ledger then
  competed with the evidence frontier and the model replanned instead of
  observing. The plan tool now enters the surface on the boundary request and
  is withdrawn once accepted, including on hosts without a projector.
- An accepted plan is the preflight's terminal state and no longer consumes
  the refusal window. Only refused plans count toward its bound, and an
  accepted plan takes effect even when earlier refusals spent the window, so a
  run cannot hold an accepted ledger while repeatedly re-auditing the same
  claims until the no-progress breaker parks it.

## [v0.1.8] - 2026-12-10

### Fixed

- A model-authored todo list no longer gates publication or completion. The
  answer boundary closes every tool, including the plan tool, and the durable
  task completes from its objective, observed evidence, and verification. A
  stale or unreconciled todo stays visible as context but cannot turn an
  evidence-supported result into `RUNNING` or `UNRESOLVED · progress_stalled`.
  This removes the rare run where creating a plan and answering in one turn
  made the task wait for bookkeeping the model never performed.
- `prepare_answer` now accepts the common provider wire shape where `claims`
  and `limitations` arrive as a JSON-encoded array string, decoding it with the
  same per-entry bounds. Schema-invalid plan calls are bounded separately from
  claim refusals; after that bound the preflight closes and the ordinary
  claim-audited answer proceeds instead of pausing on repeated invalid calls.
- The correction action allowance is a fixed evidence-repair window and no
  longer scales with the model-authored todo list, so plan size cannot change
  how much evidence repair a run may perform.
- The interface-selector limitation is now projection state. The projector
  records unresolved evidence facets in `ProjectionReport.UnresolvedFacets`,
  and the correction review, publication gate, and completion evaluator read
  that set instead of re-deriving the negative from individual tool turns. An
  honest `UNKNOWN` answer therefore stays complete after evidence elision,
  compaction, or a bounded projection. A host that does not project keeps the
  turn-derived fallback.
- An answer that explicitly reports a requested call-site, caller, reference,
  import, dependency, or impact facet as `UNKNOWN` now completes when the run
  established the interface-selector limitation and observed no positive item
  for that facet. The allowance is narrow: the sentence that names the facet
  must state the limitation, the structural negative must name an interface
  base for that subject, and a run that observed a real edge still requires it.
  Silence, a different subject, a non-interface miss, and an asserted edge keep
  the existing review boundary.
- An interface method selector no longer dead-ends as an absent symbol. The Go
  adapter did not index interface methods (no concrete receiver), so
  `refs symbol=Saver.Save` returned `not_found` even though the selector is real.
  `refs`, `symbols`, and the `structure` relations/impact views now report the
  base selector, its symbol, its kind, `base_found`, and its declaration
  coordinate. The coordinate satisfies the target facet, so the model is routed
  to the interface type instead of repeating the selector lookup. When the base is an interface, the target and
  relationship/flow facets become `UNRESOLVED` with the interface coordinate as
  the next observation, and a later observation of the interface type clears the
  limitation. A `not_found` with no base type keeps the old absent-symbol
  behavior.
- A relationship facet is no longer blocked forever when the structural
  capability reports its own blind spot. When `refs` and a
  relations/impact/analysis `structure` view both find the target, bind no edge,
  and report unresolved or ambiguous call sites, the facet becomes `UNRESOLVED`
  instead of `MISSING`: the projection says `(unresolved: relationship)`, the
  answer may state the relationship as `UNKNOWN`, and the claim audit still
  refuses an asserted edge. One mechanism's negative is not enough, because a
  structural view can bind sites the reference query cannot.
- A batch of tool calls that contains a mutation diff now opens by default, so
  the diff is visible without a keystroke; ordinary output stays compact and
  every call keeps its execution order. Expanding, collapsing, or reopening a
  batch no longer strips the diff's add/delete tints and syntax colours: the
  nested tree now budgets each diff row against its own gutter instead of
  re-prefixing and clamping already-styled rows.
- A refused `prepare_answer` plan no longer pauses the task as
  `UNRESOLVED · progress_stalled`. The generic no-progress breaker now counts
  the refusal as the explicit blocker it is, and once the plan's bounded
  attempts are spent the plan tool is withdrawn so the ordinary publication
  review can correct or remove the unsupported claim. A follow-up task in the
  same session no longer needs `/new` or `/task resume` merely because the
  claim preflight refused a plan.
- A line-count claim that names no file no longer borrows the next file in the
  same sentence. The plan refusal now names the one observed file with that
  total, or says the count is unscoped, so a small model can correct the claim
  in one retry instead of being told to fix a count that was already correct.
- Line-count and path-scoped audits now recognize `html`, `css`, `scss`,
  `sass`, `less`, `svg`, and `xml` coordinates. A static-site claim such as
  `index.html is 368 lines` binds to its own file instead of the next
  `script.js` path in the sentence.
- OpenCode Go models whose native API is OpenAI Responses now stream through
  the native Responses endpoint. The gateway's Chat Completions translation
  accepted a tool message but delivered an empty function output, so every
  read, grep, and shell result reached the model as nothing; a run could then
  stall as "no repository change was observed" while the transcript showed the
  results. A Responses-declared model keeps its own transport, while the chat
  route now sends the standard `content` field instead of the non-standard
  `output` field.

## [v0.1.7] - 2026-12-07

### Fixed

- OpenCode Go no longer forwards a named `tool_choice` that its Responses
  translation rejects with `Invalid value for 'tool_choice'`. A pinned tool is
  advertised alone and sent as `"required"`, preserving the control plane's
  forced plan/conclusion transition. Empty tool surfaces omit both `tools` and
  `tool_choice`, and malformed or unoffered names are never serialized.
- OpenCode Go tool continuations no longer fail upstream validation with
  `input/N/output: must be string`. Tool results for that gateway travel in
  the Responses-style `output` string (with an explicit empty `content`) and
  omit the optional name that translated Google models reject. Call ids stay
  paired across parallel calls, including empty results.
- Newly discovered gateway models infer thinking support from published
  reasoning metadata or their family name, so an explicit effort is sent
  instead of suppressed. The OpenAI-compatible stream also publishes
  `delta.thought`, visible reasoning-detail summaries, and inline
  `<think>...</think>` blocks as TUI thought events, including tags split
  across SSE deltas.
- Shell-only mutations now reach completion evidence in both the durable TUI
  and the stateless `ohgo run` path. A verify command check opens the journal;
  the headless projector folds the journal diff in before the verdict. Runtime
  paths under `.ohgo/` are excluded, and an explicit mutation outcome keeps its
  position instead of being moved back to an earlier journal boundary.
- A new quantified UI objective ("add 3 social icons to the contact section")
  is a bounded mutation, not an unknown READ delta. A paused or needs-review
  task is detached and a fresh task opens with its own write surface.
- A baseline on a static element is accepted even when `targets` enumerated
  only animated components; the enumeration is a discovery hint unless a
  reference or named topic narrows it.
- A negative instruction ("do not claim a continuous loop") no longer adds the
  loop observation it forbids. Only non-negated clauses define the required
  outcome.
- Mutation answers are reviewed in-run by the same deterministic claim audit
  the host runs at finalization, so an overstrong claim gets one bounded
  correction instead of ending the turn at a review boundary.
- Verification target identity now keys on the subject (family, modality,
  selector/URL/command, normalized viewport) and excludes sampling counts,
  tolerances, max-gap knobs, and timeouts. A stricter or adjusted post-change
  check on the same selector and viewport matches its baseline instead of
  forcing `NEEDS_REVIEW`.
- An executed check that failed is accepted as negative coverage for an honest
  limitation on the same selector/modality. Positive claims still require a
  successful post-change check.
- A trailing edit after the last passing check now earns one targeted
  re-verification continuation when budget and tool surface remain. A second
  edit or an ignored directive falls back to `NEEDS_REVIEW`.
- The answer-correction window now charges actions, not observations. Reads,
  searches, listings, target inventories, and plan reconciliation no longer
  consume `CorrectionToolCalls`, and an invocation rejected before execution
  (such as a malformed verify plan) is refunded. The default action allowance
  scales with the open plan (two per item plus headroom), so a three-item UI
  continuation can apply its edits and re-verify instead of closing with
  `Edits: 0`. The turn grant, the no-progress projection, and the explicit
  `CorrectionToolCalls` bound still close a model that only observes or only
  submits invalid requests.
- A model that stops acting and repeats a progress sentence is now stopped
  inside the first message. Four identical normalized status lines abort the
  stream before the rest of the text is generated, and three consecutive
  tool-free turns of similar filler (or four of any text) end the run at a
  `NEEDS_REVIEW` boundary with `repetition_stalled`, instead of spending minutes
  and hundreds of thousands of tokens. A bare "Applying … now" announcement is
  a plan, not an answer: it gets one canonical-call request, and a repeated
  announcement stops the run. A result sentence that opens with a runtime verb
  remains a normal answer.
- A successful change followed by its required check now completes even when
  the request also names a quality this runtime cannot measure (frame timing,
  latency, load cost). The unmeasured quality is recorded as the completion's
  limitation and shown in the verified footer instead of forcing
  `NEEDS_REVIEW` forever; an answer that claims the measurement happened is
  still withheld by the claim audit, and a request for a measurable modality
  (motion, loop, coverage, appearance) still needs that observation.
- Final-answer instructions now scope evidence to the current task. A check
  from an earlier task cannot be cited as this task's verification; the answer
  must repeat the check or state the claim as unverified.
- A targetless layout-alignment request (for example "the project row is
  stuck to the screen edge; adjust it symmetrically with the website") is now
  a behavioral geometry objective instead of an ambiguous mutation. The
  rendered alignment is the oracle, so a passing geometry check can complete
  the change without demanding a named file or a repository-wide test.
- Bounded evidence limitations that say what was not measured ("it did not
  measure animation timing, frame timing, or performance") are no longer
  treated as positive timing claims and withdrawn. Bulleted implementation
  reports ("- Added smooth motion effects") follow the same implementation
  exclusion as prose.
- A verify or other executing batch that opens the edit journal no longer
  repositions a later, explicitly attributed edit before a baseline. The tool
  outcome is authoritative for a path it observed; the journal is fallback
  evidence only for a path no outcome named. Persisted evidence with the old
  early journal item is reconstructed from the later explicit mutation, so a
  resumed task does not repeat the false "change was made before the target
  was observed" review.
- A leading implementation report such as "Changed the accent and added a
  smooth floating motion effect" is not audited as an unmeasured timing or
  performance claim. An observed runtime verb ("the animation runs smoothly")
  and explicit timing or resource wording still require their own measurement.
- An additive behavioral request ("add smooth motion effects") no longer
  completes on a post-change observation of behavior that already existed. The
  same target must be observed lacking the requested behavior before the first
  change and exhibiting it afterwards; otherwise the run stays
  `NEEDS_REVIEW`, and the mutation surface stays closed until that baseline
  exists. This applies to the run evaluator and the durable completion
  boundary alike. The baseline guidance names a static target and keeps the
  check tool offered after a recoverable URL or service error, so the run can
  retry instead of ending because the first check could not start.

### Changed

- `/model` can force-refresh provider rosters with `Ctrl+R` anywhere in the
  dialog or `r` on the provider/model lists. A successful live fetch now
  replaces that provider's cached roster authoritatively, so upstream-removed
  models disappear; a failed fetch preserves the previous rows and is counted
  in the footer status. The modal shows sync time and added/removed counts in
  place of the static "live catalog" label, and a pruned active or role-bound
  model is marked unavailable without rewriting configuration. A refresh
  re-runs the active Search / Filter query and clamps the cursor, so a newly
  discovered free model appears without clearing the query.
- OpenCode Go and Zen discovery reads the gateway's own `/models` endpoint and
  synthesizes a callable row for every upstream id, including ids absent from
  bundled metadata. Admission is provider-scoped: Zen stays paid-only, while
  Go keeps every callable model and routes `responses` and Google
  `generate-content` entries through its OpenAI-compatible chat bridge, so
  newly released free models such as SubQ Savant 1.4 Free appear after
  `Ctrl+R`. Rows priced at zero, or named with the gateway's `free` convention,
  are verified free. The TUI catalog is normalized once into an immutable
  atomic snapshot, stale providers revalidate after the first frame, and
  per-row lowercase search text is precomputed for instant filtering.
- A tool-less terminal turn now ends with a runtime-authored
  `UNRESOLVED` conclusion that states what completed, what is blocked, and the
  next concrete step. A missing-baseline stall keeps the check surface open for
  a bounded recovery window instead of claiming `verify` is offered while the
  loop withdraws it; after the window, the terminal conclusion names the
  missing baseline and the service-less retry.
- A stage-locked tool refusal now names the concrete recovery. When `verify`
  remains offered it says to retry without a service block and not to probe the
  endpoint with `bash`; closed surfaces ask for a visible completed/blocked/next
  report rather than another planning thought.
- A task that ends `NEEDS_REVIEW` or `PAUSED` is parked at the turn boundary.
  The next unrelated prompt starts a fresh task and never inherits the reviewed
  task's resume directive; the parked task stays resumable through `/task list`,
  `/task resume`, and `/retry`. A continuation word with no live task attaches
  only when exactly one resumable task matches.
- Workspace checkpoints are stamped with their durable task identity. `/undo`
  and `/redo` move one task boundary at a time, including every edit a task
  produced; manual workspace changes still block recovery and are never
  overwritten. Undoing a task marks it `UNDONE` and removes it from the
  resumable set.
- A turn that ends in review now renders a bounded handoff card instead of a
  single technical warning: a natural-language `⚠ Paused` headline, the
  observed read/check/edit snapshot, and a high-contrast next-action path
  (`/task resume <id>`, `/retry`, or `/new`). The technical reason remains in
  the footer's audit detail and `/task`; it is no longer printed to the user.
- Tool approvals now show the full invocation and a resolved `Action · …`
  instead of a vague capability description. Payloads longer than five display
  rows collapse behind a `+ N more lines · v expand` counter and toggle with
  `v` or Space without moving the answer cursor. The session-wide choice names
  the tool it remembers (`Allow 'check' for this session`), and the structured
  security projection stays out of the dialog.
- A finalizer refusal is now one bounded answer-only revision instead of an
  immediate `NEEDS_REVIEW`. The finalizer's findings name the claims, the tool
  surface stays closed, and the model gets to restate the answer from the
  evidence already observed. A repeated finding set still terminates, and the
  refused candidate is never published.
- "No test source was read" is no longer classified as a claim that tests are
  absent. A limitation about what this run did not inspect is distinct from a
  repository-wide negative conclusion, so a positive test inventory no longer
  contradicts a claim the answer never made.
- A final answer whose only rejection is a claim-strength mismatch against the
  accepted plan now gets one bounded answer-only revision. The revision keeps
  the tool surface closed, names the accepted wording, and does not spend the
  correction's evidence allowance; before this, an exhausted evidence window
  pushed an otherwise complete answer to `NEEDS_REVIEW` without giving the
  model a chance to restate the claim.
- A source observation that lists a `docs` directory is no longer classified as
  documentation attribution. Only reporting forms ("the docs say", "per the
  docs") attribute; a bare directory name in a listing is an observed fact, so
  a source-observed term such as `crates` cannot become a documentation-only
  claim.
- Repeating the objective of a task that a previous process ended in
  `NEEDS_REVIEW` now starts a new task and names the reviewed one, instead of
  silently resuming its ledger and failure history. The reviewed task stays
  resumable through `/task resume`. An open task in the same session keeps its
  ordinary continuation contract, so repeated turns on one live objective still
  preserve identity.
- AUTO reasoning resolves against the model that will receive each request,
  not the harness's last assignment. A model switch or tool-boundary handoff
  selects from the new model's own ladder, an explicit level the current model
  does not publish is omitted instead of forwarded, and `/status` reports the
  requested demand, supported ladder, resolved value, and the value the
  provider actually received. The model control plane now offers Auto as an
  effort choice and preserves an Auto role when only its model changes.

## [v0.1.6] - 2026-12-05

### Added

- `ohgo run --init` creates `.ohgo/project.yml` with deterministic defaults,
  then runs the prompt. This is the explicit non-interactive bootstrap for CI;
  plain `ohgo run` still refuses to create project state on its own.
- `ohgo doctor` compares the selected model with the provider's live model
  list and reports a warning when the bundled id is no longer served.

### Changed

- A selector verification now carries an action contract. When the runtime
  names an enumerated candidate, the guidance says to run the check or change
  the target, and a separate convergence window stops a survey loop before the
  verification budget is spent. A real check or change resets the window; a
  run that keeps observing ends `UNRESOLVED` with the verification conclusion.
- A wall-clock `--deadline` now bounds the in-flight provider request, not only
  the gap between turns. A provider that accepts the connection and never
  answers is cancelled at the deadline and the run reports `PAUSED`.
- `--no-tools` runs a tool-free conversation instead of failing construction
  with `agent: no tools registered`.
- Tracing an existing flow is classified as a read. `ohgo run` may narrow a
  read request to the read-only ASK workspace without a confirmation it cannot
  collect, so a one-shot read no longer fails on a workspace switch.
- `check` discovers a nested Go module when the workspace root has no Go
  manifest, so a service behind an ignored directory still gets a plan.
- `ohgo init` exits non-zero and writes nothing when the selected model has no
  credential, instead of leaving a setup that the first run cannot use.

### Fixed

- A refused answer plan withholds `prepare_answer` on every host, not only one
  with a task projector. In a recorded informational run the model resubmitted
  the identical unsupported 10-claim plan three turns in a row, the audit
  refused each copy, and the run ended `needs review` for no progress. The
  refusal now reopens the evidence surface before the plan can be re-audited,
  and the withheld-call refusal names that debt. Any successful
  observation-capable call pays it, including a shell read or `investigate`,
  instead of a hardcoded tool-name list.
- A refused answer plan could not be re-armed by `investigate` or a shell read:
  both capabilities were treated as plan bookkeeping or were missing from the
  debt predicate, so a shell-only model could never return to the plan tool.
  The predicate follows each tool's declared operations.
- A workspace with no source files can reach the answer boundary. The broad
  survey requirement asked for source content plus a followed dependency or the
  parsed structure, which an asset-only repository (one PNG, no adapters, zero
  symbols) can never produce; a recorded run surveyed the git tree and image
  metadata, then closed `needs review` because the requirement was
  unsatisfiable. When the workspace has no source code, a complete untruncated
  structural inventory now satisfies both the repository overview and the broad
  survey; a partial or scope-incomplete inventory still does not. The next-step
  guidance no longer tells the model to read an entry point or follow an import
  in such a workspace.
- A general project analysis no longer owes a test story. When the structural
  overview reported test files, every broad account was forced to query
  `structure view=tests` and then read one test; a recorded run spent four
  no-gain turns toggling its todo list and closed `needs review` on a step the
  request never asked for. The overview still advertises the semantic inventory
  in the evidence frontier, a request that asks about tests still requires the
  inventory and one test read, and unsupported test claims remain refused by
  the claim audit.
- An action rejected for lacking request grounding now says nothing ran and
  points at read-only inspection or the evidence already observed, instead of
  ending at the rule name.
- A stray trailing dot in a documentation filename made Go module downloads
  fail: `go install github.com/PizenLabs/ohgo/cmd/ohgo@latest` rejected the
  module zip with `trailing dot in path element`. The file is archived under a
  valid path, so the next tagged release installs through the module proxy.
- `ohgo doctor` now honors the global `--dir` flag. It previously diagnosed the
  process working directory, so a `--dir` report named the wrong workspace for
  its config, language, and tool findings.
- An opaque shell mutation's diff now updates its transcript block in place.
  The tool's own final report ran before the workspace journal was scanned, so
  the block had no diff and the post-run pass skipped the already-published
  call. The observed outcome is republished against the same call id; the
  transcript expands the existing block with the changed paths and unified
  diff.
- A refused `verify` service plan no longer consumes the verification window,
  and its refusal includes the same checks as a service-less retry plan. The
  endpoint was already accepting connections, so the plan observed nothing; the
  model can retry against the running URL without losing a verification turn.
- A review boundary no longer reports verified work as unchecked. The run
  classification (`agent.ClassifyRunOutcome`) now carries the evidence proof
  next to the verdict, and a terminal review stores it durably on
  `Task.ReviewProof`. When the implementation and its behavior check passed but
  the publication gate refused the answer, the footer renders
  `⚠ verified work · <reason>` and `/task status` shows
  `work: verified work ...`. The lifecycle stays `NEEDS_REVIEW` and no
  completion is claimed; a later review without work evidence clears the proof,
  and a resume paints the same projection. A model that overclaims now looks
  like a verified fix with a withheld answer, not an unchecked task.
- An opaque shell edit is now attributed to the call that made it, while the
  run is still in progress. The journal opens before the first batch that can
  change the workspace — including a write-capable execution whose command text
  proves nothing (`python3 - <<'PY'`, a formatter, a generator) — and the loop
  observes the workspace again after that batch. The changed paths, the mutation
  flag, and a unified diff land on the tool result, so the projection moves to
  verification instead of staying at the action boundary and the transcript
  shows what changed. The recorded runs wrote the stylesheet from a python
  heredoc, then were closed as "a change was not observed" / "was not performed"
  after the files had already been rewritten; the same runs left the user with
  no diff to review.
- A mutation's diff is visible when the call finishes. It used to render only
  after `ctrl+o`, which hid the artifact the transcript exists to show. A
  multi-file diff keeps its file sections, and only observation turns spend the
  pre-action window (a command is an action attempt, not an observation).
- A run that applies its change through a shell command is no longer closed at
  the action boundary as `no meaningful task progress`. The recorded color/
  motion run wrote its stylesheet from a python heredoc; the journal did not
  cover the batch, so the shell observations that confirmed the change counted
  as no progress and the task ended mid-plan ("no change … advanced the task")
  while the model was moving to its next item. At an action boundary a finished
  command is progress (a completed non-zero command is a usable negative
  observation), and the shape's pre-action window remains the bound for that
  phase.
- A turn that ran a command no longer spends the pre-action observation window.
  The recorded follow-up run was closed at 34 turns with "the requested change
  was not performed in 34 observation turns" after its stylesheet had already
  been rewritten by a python heredoc; only turns that did nothing but observe
  count now, and when a command did run the closure says the change was not
  observed instead of claiming it was never applied. The window still bounds a
  read-only survey, and the turn grant bounds execution-only loops.
- A verification check may name the served page as a path (`index.html`, not
  only `{url}/index.html`): the runtime joins it to the declared service origin.
  The recorded color/motion run wrote the page path, the browser path reported
  the missing scheme as `UNSUPPORTED`, and the model read that as "no browser is
  available" and stopped attempting page checks — so the required motion
  observation was never acquired and the verification window closed. A malformed
  browser target is now a request-level plan error that names the accepted forms
  (`{url}/path` or an absolute loopback URL), not a capability limitation.
- When a motion, loop, coverage, or appearance check is the remaining
  verification, the runtime's next action now names a selector from the
  candidates the run already enumerated instead of leaving the model to guess
  one.
- A `verify` plan that declares a service for an endpoint another process
  already serves is now a control refusal, not a capability failure. The
  recorded run served the page by hand, declared a service for the same port,
  and was refused as `tool_start_failed`; the failure ledger then refused the
  identical plan even after the model stopped the holder, and the verification
  window closed with the change unverified. The refusal names both recoveries
  (stop the process, or omit the service block and name the running URL in each
  check), the capability description states that a served page needs no service
  block, and the ownership probe runs again on the next call instead of the
  invocation being remembered as unavailable.
- A performance requirement the runtime cannot measure now becomes an
  answer-only boundary for a mutation or execution task. Observation and
  execution tools are withheld (an open plan stays reconcilable), so the model
  reports the limitation instead of exploring until the no-progress breaker
  ends the run in review.
- "Add smooth motion effects" is classified as a motion change, not as a
  demand to measure frame timing. Smoothness remains a performance requirement
  when it describes how a process runs ("scrolls smoothly", "runs smoothly").
- A check-discovery statement such as "no supported test/build command exists"
  is treated as a runtime capability limitation, not as a claim that the
  repository has no tests. A file inventory cannot prove what the checker can
  run, so the answer is no longer withheld for it.
- A single-line shell command entered as a prompt is now an execution
  objective, so the execution surface is offered instead of being withheld as
  an unrelated read. Its URL and file arguments no longer become repository
  targets, and a URL no longer turns the command into an external-knowledge
  request. The command still crosses the approval and security gates.
- A source read that shows an ORM operation (`Transaction`, `Create`, `Save`)
  now satisfies the matching dependency claim, so a correct transaction
  description is not refused twice by the answer-plan audit.
- The decommissioned Groq `deepseek-r1-distill-llama-70b` entry is removed from
  the bundled catalog.
- A bare file target (`update changelog.json`) now resolves to the unique
  observed file with that basename, so its pre-change state can be established
  and the completed change is attributed to it. Two files with the same
  basename stay unresolved rather than guessed.
- A passing `check` result is now recorded as verification evidence, so a
  successful test, build, or vet run after a change satisfies the contract's
  verification requirement instead of leaving the task in review.
- An answer that quotes a version-control command (`git show …`) is no longer
  classified as a runtime rendering claim, so a correct, verified answer is not
  withdrawn for a behavioral observation it never made.

## [v0.1.5] - 2026-12-03

### Added

- `Shift+Tab` toggles autonomy between `MANUAL` and `ADAPTIVE` on the composer
  and in `/settings`. The status bar shows `adaptive` only while the widened
  policy is active; authority remains owned by `/permissions`.
- `/activity` is the read-only execution history: one row per action, joining
  the authorization decision with its observed result, verification, and the
  autonomy mode that decided the prompt. A ledger write failure is fail-soft and
  surfaced as one diagnosable line.
- `/settings` now has Autonomy and Experience domains. Experience projects
  value, not lifecycle: useful (promoted/monitored), under review (candidate or
  validated, count only), and dismissed (rejected/retired, count only).
- `/activity` defaults to the current task and accepts `--all` for project
  history. An empty current-task view is distinct from an empty project view.
- Adaptive writes are bounded by the task contract's mutation scope. Workspace
  authority still permits the path; an unnamed artifact or mutating shell
  command now needs approval instead of running unprompted.
- Experience records now predict the next observation when applied and are
  scored by the next terminal outcome. A prediction is judged only on behavior
  after the advice point, so the incident that motivated the guidance is not
  counted as its own miss. Repeated misses retire the guidance; prediction
  accuracy appears in the useful-lesson projection.
- The human approval loop now closes into a bounded Gym question. After a
  clean approval run, a surprising refusal opens one post-task card asking
  whether it was a one-off or a rule. The answer changes only the next
  prediction; it never changes authority, execution, or a running task.
- Projection reports now expose `ElidedBytes`, making context reclamation
  measurable alongside the elided-result count.

### Changed

- `/autonomy`, `/learn`, `/experience`, and `/ledger` are hidden compatibility
  aliases. They stay runnable for scripts but no longer appear in autocomplete
  or `/help`. Learning remains automatic and non-blocking after a task reaches
  its terminal transition.
- A capability no longer automatically earns a top-level command; the rule is
  now part of `OHGO_ARCHITECTURE_MAP.md` §7.2.

### Fixed

- A layout request framed as a desired state ("I would like the main screen …
  to occupy its own dedicated space") is now a mutation objective. It
  previously classified as informational, so BUILD exposed only observation
  tools and the agent could see the regions but had no capability to change
  them. A request that merely discusses a layout stays informational.
- A settled turn whose durable task is waiting for review no longer reports
  `idle`. The resting header (and the output-first status row) names
  `⚠ needs review` until the task leaves `NEEDS_REVIEW`, so a review stop stays
  visible after the transcript scrolls and on a task with no open todos, where
  the task rail closes.
- The action ledger is now proven end to end: the production loop constructor
  installs the store, a real tool call records a joinable decision/result pair,
  and a human refusal shows the effective `DENY` in `/activity`. A successful
  grant confirmation is no longer counted as a second decision, so activity
  keeps the human `APPROVE` and candidate/reflection counts stay accurate.
- Learning reflection requires a task identity. Without one it stays silent
  instead of attributing an older task's denials or failures to the task that
  just ended.
- `ohgo run` no longer panics when installing the task-intent source before the
  security gate exists. The one-shot host now creates the gate first, matching
  the interactive path.

## [v0.1.4] - 2026-12-02

### Added

- `@` image references now reach the model as real image input. The turn
  resolver validates the bytes, supports PNG/JPEG/GIF/WebP, keeps gitignored
  screenshots selectable, and withholds the attachment with an explicit warning
  when the active model does not advertise image support. The full-screen turn,
  one-shot `run`, and plain REPL share the resolver.
- Headless and plain-REPL turns now resolve `@` file context the same way the
  full-screen UI does, instead of sending the bare token.

- A gap in a moving row now requires sampled **coverage**, not only a measured
  cycle. Browser motion checks accept `cover` and `items` selectors and fail
  when any sampled phase leaves a viewport-spanning hole; the completion
  contract, answer audit, durable proof, and schema all use the new `COVERAGE`
  class. A closed cycle with a visible gap no longer completes a "no gap"
  request. `progress.json` was version 6; version 7 adds target identity and
  the causal diagnosis proof described below.
- A stated defect now requires **causal completion**. A mutation that repairs
  an existing condition must carry a failing observation of a concrete target
  before the first change and a successful observation of that same target
  after it. A passing check on a healthy sibling cannot complete the repair,
  and two distinct targets failing before the change is an ambiguity that
  requires review rather than a licence to pick one. A check's thresholds
  (motion tolerance, coverage gap, geometry bounds) are part of the target
  identity, so widening a tolerance between the diagnosis and the recovery
  changes the proposition and cannot complete it. A request that explicitly
  excludes a component ("the ticker is already correct; do not change it")
  cannot be completed by a recovery whose target identity names that
  component, even when the failing and passing checks agree with each other.
- A `targets` capability enumerates animated components with stable candidate
  ids, selectors, labels, the animation that made them candidates, and source
  coordinates. A reference-bound visual fix must enumerate, then pass the
  chosen candidate id and the `@` reference to `verify`; completion checks the
  candidate against the enumeration, the target selector, the attached
  reference, and any component the request names. A broad enumeration is
  scoped to the structural role of the first reference-bound candidate: a
  closed-loop row request is not blocked by unrelated ambient elements. Every
  candidate in that scope must be diagnosed before the first change, and
  exactly one must fail; no failure means no defect was reproduced, and
  multiple failures are ambiguous. A recovery must match the diagnosis's full
  target identity, so widening a tolerance is a different proposition rather
  than a repaired target.
  `progress.json` is version 8 for the durable binding: a version-7 reader
  would drop the reference and candidate id on its next write.
- An early compaction threshold no longer aborts a run before the conversation
  has a valid cut point. The request proceeds while it still fits the window,
  and compaction runs once a later turn has history to compact.

### Fixed

- The system prompt no longer states that the runtime cannot decode images. It
  describes the actual contract: use an attached image as symptom evidence, and
  do not claim to have seen one that is absent.


### Added

- The completion contract carries the observation the user's stated outcome
  requires, not only the check kind and scope, for mutation and execution
  objectives alike. A continuity request needs a measured cycle; a
  rendered-layout or temporal-defect request needs a live observation; a stated
  value or failure-free outcome needs code to have run.
  Sufficiency keeps the run in verification until that observation follows the
  last change, so the model cannot answer early and leave completion to reject
  the run. A checkpoint written before the field existed is repaired from its
  persisted objective on load.
- `verify` browser checks can measure DOM bounding boxes, not only rendered
  text. A check may name up to six viewport widths and up to sixteen geometry
  assertions: same-edge alignment with another selector, whole-rect
  containment (`within`), and inclusive `min`/`max` bounds, each with a pixel
  tolerance. Every assertion runs at every viewport, the failing viewport and
  measured rects appear in the verdict, and all measurements are retained as
  structured evidence. Viewport emulation uses the DevTools protocol because
  the headless CLI refuses widths below 500 CSS pixels.
- The `structure` overview prints a `top_level:` summary: every allowlisted root
  manifest with its configuration role and every root directory with its
  whole-subtree file count. The file list is bounded, so a multi-crate or
  monorepo layout previously reached the model only as `files 10 of 127` and
  forced a separate listing. The summary is derived from the whole snapshot in
  the same call; `top_level_truncated` marks a root with more entries than it
  names.
- Broad project investigations now treat discovered tests as evidence to read,
  not only inventory to count. Once the semantic test inventory names tests
  (or the overview reports test files), the evidence frontier prioritizes the
  test-behavior gap and names the discovered test symbols and a concrete file.
  A semantic test inventory with test symbols keeps the survey open until at
  least one test file's assertions are observed; a complete inventory that
  observed zero test symbols stays closed. The overview's `test_files` count
  now reaches the claim summary without pretending the filtered test inventory
  is complete.
- Evidence classes survive the answer lifecycle. CamelCase source identifiers
  such as `NewPostgresConnection` and `NewRedisClient` corroborate the
  documented dependency name, so an observed source operation is not recast as
  a documentation-only claim. Documentation/manifest version conflicts are now
  detected deterministically from observed prose and manifests: the detector
  compares parseable majors, strips the read tool's line gutter, excludes
  `@types` packages and migration prose, and puts each finding first in the
  evidence frontier with both paths and versions. Findings are persisted so
  later source reads cannot evict the README or manifest that produced them,
  and they flow into provenance. The plan and final-answer audits require both
  observed sides whenever the answer names the dependency; an answer that
  repeats only the stale documented version is refused for correction. The
  answer-plan ledger and the state block require explicit observed-source,
  documented, structural, runtime, and inferred labels.
- Pre-prose answer plan (`prepare_answer`). At the informational answer
  boundary the runtime can require the model to declare the claims the final
  answer will make, plus the scope limitations it will state. The plan runs the
  same deterministic claim audit as publication. A refused plan names the
  missing observation and reopens the evidence surface without the plan tool;
  the model must record an observation before it can plan again, and the
  re-audit is not suppressed as a stale capability failure. An accepted
  plan unlocks the answer request. The accepted claims and limitations travel
  into that request as the composition ledger, and the final prose is checked
  against the ledger again, so a documented claim cannot silently become an
  unattributed world claim after the plan passes. The gate is bounded
  (`agent.MaxAnswerPlanAttempts`) and cannot publish or complete anything.
- The TUI buffers streamed candidate prose instead of painting it into the main
  transcript. While the publication decision is pending the telemetry line says
  `verifying evidence…`; a committed answer and the one labelled rejected draft
  reveal progressively at a bounded reading pace, while the full text remains
  the copy and answer contract from the first frame. The retained layout and
  the output-first row budget follow the reveal until it completes, so it
  cannot freeze after the entrance fade or overflow the repainted region. A
  narration or superseded candidate is discarded without a visible wipe.
- Manifest-backed stack adoption is grounded by the declaration itself. "The
  backend uses Redis" now needs a manifest or import, while "uses Redis for
  caching" still requires an observed source operation. An absence the answer
  itself reports as unproven is a limitation, not a repository-wide absence;
  the same holds for an absence explicitly attributed to documentation ("the
  README states there is no hosted service"), while the unattributed world
  claim remains subject to the inventory gate. PostgreSQL/Postgres spelling
  variants share one provenance term.
- Honest scope limits that name this run's inspected scope or evidence window
  are not reported as `unverified_negative_result`. A limitation such as "the
  internal source was not read in this pass" is a truthful boundary, not a
  claim that the evidence does not exist.
- `ohgo doctor --tools` renders a grouped breakdown of every registered tool,
  sourced from the live registry: functional group, approval safety
  (`read-only`, `mutating`, `shell`), active binding (`grep` → `rg (path)` or
  `native`; external/MCP capability), and a one-line purpose condensed from
  the tool's own description. `ohgo doctor --intelligence` (alias `--lsp`)
  shows compiled structural adapters, workspace language-to-LSP mappings with
  resolved binary paths and readiness, and unsupported source extensions.
  Both drill-downs compose with `--json` and are available through
  `/doctor --tools` and `/doctor --intelligence`. The compact default view
  prints a footer pointing at the targeted flags.

- `/effort [level|off|auto]` shows and changes the thinking effort for the
  workspace role the session is running under. Bare `/effort` opens a fixed
  choice card naming that role's live model and authoritative ladder; the
  current mode is pre-highlighted. An explicit level is validated against the
  live model and persists only that role's effort. `off` disables thinking for
  the role. `auto` persists a role mode and selects effort from the work before
  every provider request; an invocation flag yields to that later human choice
  for the rest of the session. The full-screen UI and the plain REPL share the
  same seam.

- Verification evidence classes and conflicts. A successful check now records
  `STATIC`, `TEST`, or `BEHAVIORAL`; a static build or source assertion can no
  longer certify a behavioral answer claim. A user report that contradicts a
  recorded verification becomes an explicit `VerificationConflict` that routes
  the next turn to behavioral investigation and withholds duplicate BUILD
  mutation until a behavioral observation answers it. A rendered-text browser
  check proves the content the page rendered, not motion or performance; those
  claims stay unverified unless an observation measures them. The answer gate
  and completion use the same claim audit, and provider failure after a
  mutation preserves the completed turns and evidence for resume.

- Claim-preserving answer lifecycle. A candidate is now an internal
  `agent.AnswerDraft` with sentence-sized claims, provenance, a version, and a
  `SUPERSEDES` link. Review marks only the refused claims `REPAIR_REQUIRED`;
  independently supported claims keep their state. A revision that drops them
  is reported as preservation loss, and the committed answer is composed from
  the strongest draft with only the refused claims removed. `ResponseAudit`
  records the draft lineage, preserved-claim count, and removed-claim count.
- The correction request names what must survive: the failed claims, their
  required evidence, the already supported claims, and the permitted actions
  (`VERIFY`, `ATTRIBUTE`, `WEAKEN`, `REMOVE`). It carries no remaining-call
  counter.
- Python structural coverage. The multi-language build registers
  `tree-sitter-python` over `.py`/`.pyi`: classes (including base classes),
  functions/methods, module variables, `import`/`from` resolution,
  `self.method()` call qualifiers, annotations, `test_*` declarations, and the
  `if __name__ == "__main__"` entrypoint guard. The portable build reports
  Python as unsupported, never as an empty file.
- Cross-language semantic discovery. `doctor` reports the language servers
  found on `PATH` (gopls, typescript-language-server, pyright/pylsp,
  rust-analyzer, jdtls, clangd, ruby-lsp, csharp-ls, kotlin-language-server).
  `investigate` selects the server for the request's language, or the
  workspace's dominant supported language, starts only that server, and reports
  a missing server as `UNAVAILABLE` with AST evidence still available. Each
  server loads its own project root (Go module, TypeScript workspace, Python
  project) instead of an unrelated monorepo root.
- Missing unnamed syntax tokens now mark a parse partial. Tree-sitter reports
  missing punctuation as an unnamed `MISSING` node; the previous named-only
  walk could report a malformed Python file as a clean parse.
- Test associations now include non-Go calls and references. A Python
  `test_*` function calling a helper is a static association, not an empty
  result caused by the Go-only association scan.

- Claim-level answer repair. `GroundingIssue` now carries the rejected claim,
  its sentence location, category, required evidence class, reference, and
  permitted action; the grounding, provenance, citation, entity, line-count,
  absence, and facet audits populate them. `ReviewInformationalRepairs` is a
  projection of the same audit, `ClaimRepairRequest` names at most five claims,
  and the loop renders only those instead of a full-answer correction reason.
- A per-answer-lifecycle tool budget (`CorrectionToolCalls`, default 4). The
  loop enforces it before tool execution across concurrent batches and fails
  closed with `ToolFailureCorrectionBudget`; reused observations do not consume
  it. A second repair pass does not reset the allowance. The runtime does not
  narrate a remaining-call counter: it states only that the repair window is
  open or closed, so the model reasons about the evidence instead of the
  control-plane budget.
- The pre-answer review now runs the documentation-only provenance audit when
  the host supplies the last projection summary, so a documented claim is
  attributed or verified before completion rather than after it.
- A repository-wide grep is implementation evidence for the files it matched.
  The evidence model classifies a grep by its matched file sections, not by the
  search root: an unscoped source hit now corroborates the term it matched,
  while a README-only section in the same result does not. This is what lets an
  evidence-first repair actually clear a documentation-only term instead of
  demanding the same search forever.
- The corrected answer is reviewed again before publication. A second repair
  pass is admitted only when the review names a different claim set; repeating
  the same claims terminates at `NEEDS_REVIEW`. The passes are bounded by
  `MaxAnswerCorrections`, so this is a convergence rule, not a retry loop.
- An answer the publication audit refuses is not committed. The response
  transaction records `REVIEW`, the turn is suppressed, and the host withdraws
  the provisional stream; completion still carries the exact claims into
  `NEEDS_REVIEW`. A committed answer and the displayed answer must be the same
  text.
- A conclusion verdict is labelled `conclusion:`, never `answer:`. ANSWERED is
  a judgement about the evidence, not the user's answer, and the result now
  names `status` and says that answer synthesis is a separate step.
- A conclusion target that names a basename the run already read completely
  ("main.go" after reading `backend/cmd/web/main.go`) is resolved against that
  observation instead of forcing an impossible reread. Path targets are
  canonicalised before they become obligations.
- A bounded negative report is not widened by the intensifier "at all".
  "No tests were found in the inspected scope" stays a report about the
  inspected evidence even when another clause says "at all".
- `conclude` is a terminal control observation, not repair evidence. It does
  not consume the correction tool allowance, so a model that repairs its
  claims and then concludes is not forced into another answer by a budget
  error.
- The TUI streams real provider deltas again. Assistant text is published as
  it arrives into a provisional transcript block, and a new
  `AssistantReconcile` event settles that block with the exact committed text.
  A dropped delta, a finalized rewrite, or a non-streaming transport therefore
  converges on one authoritative answer instead of a partial or duplicated
  block. Output-first mode keeps provisional text in the live viewport (a
  markdown-safe suffix when it is long) and never seals it to scrollback, so a
  withdrawn draft cannot persist as a competing answer.
- Assistant prose that is followed by a tool call is withdrawn at stream end,
  before the tool card opens. The call and its result remain; the prose was
  investigation the model replaced.
- A rejected answer candidate is suppressed, not published. The loop keeps it
  in the provider context so the correction request can see the claim, withholds
  its text from the transcript (`Suppressed`, or `SuppressText` when the same
  turn also produced real tool results), and the plain output, persistence, and
  next request project it away. A plan-only message ("let me inspect…") is withheld
  from the transcript and spends a correction pass on the answer.
- Answer finalization no longer deletes sentences or appends a runtime-authored
  "Evidence limitations" section. The model's one answer is preserved exactly;
  uncertified claims are carried as review issues, and completion still refuses
  to certify them. A sentence-level editor could mangle tables, lists, and
  fenced examples, and the appended limitation report was a second conclusion.
- Claim repair is evidence-first. The correction prompt tells the model to
  obtain the missing observation with the reopened tool surface before
  qualifying a claim, and rejects a generic coverage disclaimer as a repair.
- Coverage disclosure is presentation, not a completion veto. The turn footer
  may report measured structural coverage; a project-wide answer is no longer
  rejected merely for omitting a disclaimer.
- A broad account of a measured multi-file source project needs the entry point
  plus one implementation file it leads to; a structural inventory is not a
  substitute for the second read. A single-file project is exempt, and an
  unknown source total never invents a numeric floor.
- A control refusal that never ran (authorization, invalid selector,
  correction budget, capability unavailable, outside-workspace) is a
  rejection, not a pending capability failure. It no longer vetoes completion
  as an unrecovered tool error; the capability remains available and the
  evidence frontier still owns certification.
- Markdown headings have a visible hierarchy again (h1 underlined, h2 accent,
  h3 lightweight, h4-h6 receding), `~~~` fences render as code, and the
  output-first commit cut never splits a fenced block.
- `TranscriptTurn` no longer mutates the loop's assistant content when it
  strips tool-round prose; the completion authority reads the original turn.
- Assistant turns persist their measured provider usage in the session
  transcript. A benchmark can separate the initial investigation from the
  answer correction instead of reading only an aggregate session total; usage
  is audit data and does not change replay.
- A paged read of one file keeps its opening window instead of overwriting it.
  The merged value is bounded and not completeness evidence, but it preserves
  the document's identity definition.
- `ast.ParseState` gives every inventory row one explicit structural state:
  `PARSED`, `PARTIAL`, `PENDING`, `FAILED`, `UNSUPPORTED`, `STALE`, or
  `INVENTORY`. `SnapshotInfo.stale_files`, per-language `stale`, and structural
  `coverage.stale_files` make unobservable declarations visible instead of
  folding them into "parsed".
- `ast.Index.EnsureParsedScope` parses only the pending source beneath a file
  or directory. A targeted `structure` `files` view with `path` uses it, so a
  scoped inventory no longer pays for a whole-repository parse; everything
  outside the scope stays `PENDING` and is reported as such.
- `investigate` focus reports now include a bounded call-edge projection
  (direction, symbol, call-site path and line) and importer paths. A flow
  answer can trace observed calls instead of reporting only counts.
- Source grounding now credits shell content reads (`cat`, `sed`, `head`,
  `tail`, `nl`, `bat`) as the same observation as the `read` tool. A model that
  pages a file through `sed` no longer gets "the run never read it", and the
  requirement ledger counts the content it actually saw. A phrase such as
  "first ~90 lines" is treated as a read window, not an unsupported file total.
- Trust propagation across the pipeline: `investigate` facts and records now
  carry the structural snapshot identity and project stale/incomplete coverage
  onto `STALE`/`UNVERIFIED`/`CURRENT` freshness. Survey evidence is demoted by
  a truncated inventory or stale records, and stale/failed files are never
  chosen as survey samples.
- Execution safety for `check`: working directories are contained to the
  workspace, credential-shaped environment variables are removed before a
  check starts, `package.json` script bodies are disclosed and refused on
  destructive or privileged shapes, and a refused command reports no
  `Executes`/`Finished` evidence.
- A cross-phase pipeline test (`cmd/ohgo`) runs structure → survey → drift →
  investigate → check against one source state, then makes a subtree
  unreadable and verifies that stale state, survey gaps, and evidence freshness
  all change together and recover together.
- `check` now reports the exact argv, execution directory, scope, exit code,
  execution state, parsed counts, and strongest verification evidence, so a
  passing check cannot be widened into a claim it did not cover.
- `module-survey` makes a repository survey explicit: project and architecture
  analyses name every materialised module, select a representative production
  coordinate for modules degree-ranked sampling missed, and list modules with
  no production source as `Unexplored` instead of silently omitting them.
- Documentation drift: `structure` `analysis` intent `drift` (and the matching
  investigate/planner intent) reads bounded current documentation, extracts
  repository path claims outside fenced code, and compares them with the same
  inventory. Each finding carries the document line, the target, severity, and
  both evidence sides; an incomplete or truncated inventory produces
  `documented_path_unverified` instead of a missing-path claim.
- `check` discovers the repository's own test, static-analysis, and build
  commands from `go.mod`, `package.json`, `Cargo.toml`, Python config,
  Maven/Gradle, Bundler, .NET, Mix, or CMake. `mode=discover` executes nothing;
  `mode=run` executes only the requested kinds and returns status, exit code,
  parsed counts (passed/failed/skipped/not run), bounded output, and
  verification evidence. Go commands are path-scoped; commands are argv, never
  a shell.
- A deterministic terminal visualization engine:
  `internal/presentation/chart` owns a strongly typed dataset/spec, a
  rule-based planner, adaptive layout, an exact table, horizontal bars,
  single-series Braille and multi-series marker lines, independent-scale small
  multiples, and before/after change grids. Units, aggregations, missing
  values, capped points, provenance, and scale decisions survive to the
  renderer. The engine emits semantic spans, never ANSI or terminal geometry;
  the TUI maps them onto the existing palette.
- `/chart` renders measured session telemetry (token totals and transcript tool
  calls) as an ordinary transcript block without a model call or a token cost.
  `/chart <dataset.json>` presents a user-selected structured dataset through
  the same deterministic planner and renderer, with strict bounded parsing and
  explicit file provenance.
- `render_chart` lets the model select a registered source and form only. The
  host validates the source, plans the presentation, renders it in the TUI, and
  returns a one-line summary instead of the chart, so visualization cannot
  amplify context or become an authority bypass.
- `bench/structural` now renders its measured analysis timings through the same
  engine, with the exact table before the derived bar.
- NVIDIA NIM as a provider: `NVIDIA_API_KEY` against
  `https://integrate.api.nvidia.com/v1` through the shared Chat Completions
  transport. Eight bundled models (Nemotron 3 Ultra, Nemotron 3.5 Super VL,
  Kimi K3.1 Pro, MiniMax M3.1 Flash, Mistral Large 4, Muse Glimmer, Step 5
  Preview, Laguna XS 2.1) carry vendor-published context windows and output
  ceilings; NIM ids keep their `vendor/model` namespace, so a reference has
  two separators (`nvidia/meta/muse-glimmer-30b`). Trial access is
  credit-metered and NVIDIA publishes no per-token price, so these rows report
  pricing as unknown instead of verified-free.

### Changed

- `progress.json` is version 5. The contract's required observation class and
  each verification record's observed class are persisted, and the version is a
  downgrade barrier: a version-4 reader would ignore both and could certify a
  static build as proof that a page moves.
- `ohgo doctor` now classifies each check as `OK`, `FALLBACK`, `OPTIONAL`,
  `WARN`, or `ERROR`, groups the report by operational domain, and exits
  non-zero only for `ERROR`. Default lines are compact; `--verbose` expands
  adapter, server, and tool lists, and `--json` emits the same ordered
  diagnosis for machines. Workspace-aware recommendations name the install
  command for the host OS and available package manager, and only for
  accelerators the workspace would use: `ripgrep` when content search is on
  the native scanner, or a language server for a language detected in
  `workdir`. Binary resolution checks `PATH` first, then standard Homebrew,
  user-prefix, cargo, Go, and Windows install directories so a GUI or
  IDE-spawned process sees the same tools as an interactive shell.
- Lexical discovery and structural overview now share one repository-scope
  evaluator, including the nested-repository boundary. `grep`, `glob`, and a
  recursive `ls` report an exact pruned-path count plus a bounded sample with
  the decisive `.gitignore` rule and the `gitignore: false` override; a
  targeted ignored path is skipped with that explanation instead of returning
  a silent empty result. `grep` uses
  `ripgrep` as an optional fast path over the already-filtered candidate
  list: exit code 1 is a no-match observation, exit code 2 surfaces stderr,
  binary files are skipped, the existing output bounds still apply, and an
  absent or unstartable binary falls back to the native scanner.
- AUTO effort is now evaluated per provider request instead of once per user
  turn. The loop passes live remaining turns, model calls, context window, and
  measured context to the policy, so the last request in a run can lower
  effort and newly recorded task state can raise it. A role handoff changes
  the model under the same policy, and the next request remaps the demand onto
  the new model's ladder instead of carrying a raw level the model may reject.
- Reasoning demand now rises for unresolved-scope mutation requests, multiple
  required facets, runtime execution, multiple verification requirements, and
  broad objectives of eight or more words. The old forty-word objective
  threshold was almost unreachable from real request extraction.
- Header effort display accepts native endpoint level names rather than only
  the bundled vocabulary, so an AUTO selection such as `standard` is visible.
- Answer prose now carries one explicit runtime disposition
  (`agent.AnswerDisposition`) instead of three independent booleans. The
  publication gate classifies a turn as narration, superseded, terminal
  rejection, or committed before any host sees it; the TUI, plain output, and
  persistence project that decision instead of re-deriving it from empty text,
  event order, or stream completion. A terminal rejection names the
  control-plane reason verbatim, a non-streaming refusal still leaves one
  labelled artifact, and an unclassified or interrupted preview is withdrawn
  rather than promoted to an answer.
- `make build` now uses the host toolchain. With a C compiler it compiles the
  pinned tree-sitter grammars, so TypeScript, TSX, JavaScript, Java, C#, Rust,
  Kotlin, Ruby, Python, C, and C++ are structurally observable. `make build-portable`
  is the explicit `CGO_ENABLED=0` variant; `make build-multilang` is the
  explicit cgo variant.
- File discovery and the structural index now share one built-in exclusion
  list (`vendor`, `.venv`, `__pycache__`, `target`, `dist`, `.next`, caches,
  and other dependency/build output), so a path pruned by `glob`/`grep`/`ls`
  cannot be parsed into the graph and reported as repository structure.
- Relationship questions now acquire control-plane evidence facets before an
  answer boundary: target, structural relationship, interface boundary,
  implementation, and flow. The facets are derived from the task shape, force
  structural activation, reject lexical co-occurrence as relationship proof,
  and are reported as satisfied/total coverage in the runtime state block and
  projection audit. Broad architecture overviews remain overviews.
- `investigate` reports its provider-local confidence target as
  `provider_sufficient`; the control plane's evidence facets still decide task
  completion.
- The `structure` header's `adapters:` line now lists adapter identities
  (`tree-sitter-javascript`) instead of language aliases (`javascript`, `jsx`),
  matching `ohgo doctor`.
- The release publishes a multi-language artifact beside the portable one;
  `install.sh` prefers it, and `ohgo update` selects the artifact matching the
  running binary. A missing matching artifact fails the update instead of
  silently downgrading to the portable build.

### Fixed

- A carefully worded answer can no longer complete a behavioural objective on a
  weaker check. A static build could satisfy a "loop continuously" or "does not
  crash" contract when the prose avoided motion or performance wording; the
  contract's required observation class is now enforced by completion, the
  durable proof, and the execution frontier. Timing and performance are a
  separate unmeasurable class: the run ends in review with the limitation named
  instead of letting a motion or geometry sample imply it.
- A mutation or execution completion records whether the final turn delivered a
  committed answer (`CompletionProof.answered`). The field was informational-
  only, so a host or benchmark reading the durable task saw no answer even when
  the transcript carried one. It is still never evidence that the change
  happened; it only distinguishes a reported completion from a silent one.
- A shell command that discards uncommitted work is refused before it runs:
  `git checkout <tree> -- <path>`, `git checkout .`, `git checkout -f`,
  `git restore` (worktree), `git reset --hard`, `git clean -f`, and
  `git switch --discard-changes`. A real run ran
  `git checkout HEAD -- index.html styles.css` for a "clean baseline" and
  deleted the uncommitted fix it had been asked to complete. Branch creation and
  ordinary branch switches are unaffected.
- A passing motion check reports the measured cycle, not only a verdict:
  `1280x800 cycle 1147.2px = .projects__group width 1147.2px (5 samples,
  infinite)`. The answer can cite the advance and the repeated unit instead of
  asserting that something looped.
- Browser verification reports measured boxes. A `measure` selector list returns
  each element's width, height, and position in the check text without asserting
  anything, and a measure-only check is not verification evidence. Animations
  are paused at their start for the measurement, so a moving track reports the
  same box on every run. A real run guessed `min: 99999` three times, failing
  whole checks, just to read a width.
- `{url}` in a verify check is the service origin, not the readiness page.
  Appending a path is the common form, and the old expansion produced
  `/index.html/index.html` or `:8765index.html` before the model found a form
  that worked.
- Browser verification emulates `prefers-reduced-motion: no-preference`.
  Headless Chromium reports `reduce`, so a site that collapses animations under
  that preference looked motionless; a real run then edited product CSS to make
  the harness see an animation it already had.
- An animation change can be verified as motion and as a loop. A browser check
  accepts `motion: {selector, repeat}`: it samples the element's animation
  across one iteration through the Web Animations API and requires the cycle
  advance to equal the repeated unit's size. Passing checks are classified
  `MOTION` and `LOOP`, so a continuity claim rests on the measured seam rather
  than on a single rendered snapshot. The previous answer gate refused every
  motion or performance sentence because no class measured it, and therefore
  withdrew a correct, geometry-verified fix.
- A request that states an observable continuity outcome ("display
  continuously in a closed loop instead of creating a gap") is no longer
  ambiguous. The defect contrast and continuity clause are an oracle, so the
  contract asks for behavioural evidence instead of reporting that the request
  names no verifiable target.
- A screenshot or other raster image is refused with a directive that names the
  alternative, not a generic "binary file" or "over the context limit" error.
  The refusal states that the image was not read, forbids OCR, image
  conversion, and pixel inspection, and points at the `verify` browser geometry
  check. A real run spent five minutes on `sips`, raw PNG decoding, and Vision
  OCR trying to read a 2.1 MB screenshot, then never attempted the change.
- A provider tool-call normalization failure no longer consumes a semantic
  window (verification, pre-action observation, or investigation conclusion).
  The loop already spends its one recovery on that protocol error; charging it
  to the model shortened a budget the model never saw and could not avoid.
- "update gitignore" now names `.gitignore` as a concrete mutation target.
  Without the leading dot the extractor found no path, so the contract was
  ambiguous and a real edit plus a passing check still ended `NEEDS_REVIEW`.
- A targetless change to a configuration file no longer loops waiting for an
  `implementation_observation` that no read can satisfy. Once the change is
  observed, its pre-action requirement is spent and verification is the
  remaining gate; `.gitignore` reads are not source content, so the prior rule
  could only repeat the same read.
- `prepare_answer` is offered only when the host installed a plan audit. A
  mutation run used to see the tool, spend a turn on it, receive "no preflight
  audit is installed", and keep probing because the evidence surface never
  closed.
- A follow-up phrased as a desired behaviour ("I want it to display
  continuously in a closed loop") is now a mutation. The request has no
  imperative head, so the classifier fell back to READ, the contract became
  informational, and BUILD reported `mutation=forbidden`; the run could only
  answer instead of implementing the change. A first-person desire frame that
  names the object and its infinitive is a change request, while a question or
  a read-headed explanation about the same behaviour stays informational.
- A visual layout request such as "limit the scrolling row to align with the
  website layout" is now a mutation. The phrase vocabulary lacked the layout
  verbs, so the contract was informational, BUILD reported `mutation=forbidden`,
  and a change the user explicitly asked for could only be answered.
- A local layout request that mentions a "website" no longer requires external
  knowledge. The keyword turned a stylesheet change into an expectation of an
  external observation the runtime could not satisfy, which stalled the answer
  at `external_observation`.
- An `@` reference to a path with spaces is quoted on insert and parsed as one
  token. The unquoted form resolved only the first word (`@Screenshot`), warned
  about a missing file, and left the real attachment unattached. A quoted
  reference is attached context, not a mutation target, so an attached
  screenshot name cannot become a symbol the runtime must locate. Binary
  attachments are refused with a text-only limitation instead of being sent to
  the model as line-numbered noise.
- A launch follow-up such as "open it" or "please open it" now attaches to the
  open execution task. The bare `open` verb carried no execution signal, so the
  runtime detached the task, built an informational contract, and withdrew
  `bash` from the surface that had been asked to open a browser tab.
- A model that keeps proposing tools the projection withheld no longer ends at
  `needs_review` with no answer. After the bounded refusal count the runtime
  closes the surface and makes one answer-only request, so the observed
  evidence reaches the user; only a model that ignores that request is
  terminal.
- A bash probe of a host path now explains the workspace boundary and the
  supported alternative (`open <file>` / `xdg-open <file>`) instead of a bare
  `outside_workspace` denial, which previously led to repeated searches of `/`,
  `/usr/bin`, and `/Applications`.
- An existence claim is no longer reviewed as an unopened content citation. A
  sentence whose claim stops at presence (`contains`, `includes`, `lists`) is
  supported by a listing that named the cited path, which is the one fact a
  listing establishes. A role noun (`wrapper`, `module`) or a behavior verb in
  the same sentence keeps the citation a content claim that still requires the
  file to have been opened, and an existence claim about a path no listing
  named is still refused. The path tokens are removed before the wording is
  classified, so `install.sh` does not read as the verb "install".
- A relational coordinate such as `nodes.project` or `edges.source_id` is no
  longer reviewed as an invented identifier when the read schema declares the
  table and the column as separate tokens. The entity audit accepts a member
  named inside the container that opens immediately after its qualifier, so SQL
  DDL embedded in source supports the notation the answer uses. A column the
  same table does not declare is still refused.
- A correction that spends its tool allowance no longer publishes a completion
  confirmation in place of the answer. The model still sees its superseded
  draft so it can preserve supported claims, but the final request now states
  that the draft was withheld and requires the complete answer. The answer
  review also refuses a short answer that refers to an unpublished analysis,
  and the runtime state frames completion as a requirement rather than an
  accomplished fact. Previously a model could read `Completion: a non-empty
  answer was produced`, treat its withdrawn draft as delivered, and end with
  "the analysis above"; when the ledger could not deterministically salvage the
  richer draft, that confirmation became the committed answer.
- The answer-correction allowance now admits calls in the model's order. A
  correction batch previously dispatched concurrently, so whichever call
  reached the atomic counter last could consume the final slot while an earlier
  call in the same batch was refused; the executed evidence depended on
  scheduling. Correction batches run serially, preserving authority-first
  admission and making the admitted set and the refusals deterministic.
  Investigation batches keep their concurrency.
- An informational task can no longer be completed by a withheld answer.
  Completion, the durable task's `Answered` evidence, and a delegated child's
  result read the turn's `AnswerDisposition` through `Turn.AnswerText`; a
  narrated, superseded, or rejected candidate is not an answer even though its
  raw prose remains on the turn for audit and repair. Before this rule a run
  could be reported `COMPLETED` / `PROVEN` while the transcript showed only a
  withdrawn draft, and a refused answer's bounded claim issues were lost at the
  completion boundary.
- A slash-separated capability label in a comma-separated list (`test-impact
  selection/publishing`) is no longer treated as a runtime predicate about an
  earlier component in the list. It still needs a source observation carrying
  the capability, so an unverified label remains a review; a supported one no
  longer withdraws an otherwise grounded survey.
- `/effort auto` now actually re-enables demand. The previous runtime tracked a
  session-global "auto allowed" flag computed at launch; clearing a role level
  could therefore fall back to the global policy and disable thinking entirely,
  and a starting BUILD profile suppressed demand for ASK. Auto is now a
  persisted per-role mode with explicit precedence, and a runtime Auto choice
  wins over an invocation flag for that role.
- The `/effort` card now reads the active role's live model and ladder. A
  `--model` or resumed session override could previously show the configured
  role model's levels and offer choices the runtime would reject.
- A demand-selected level is cleared when the model or role changes, so the
  header cannot report a level the live model does not publish.
- A heuristic symbol target no longer blocks completion when the running build
  has no structural adapter for the repository's source languages. The portable
  (`CGO_ENABLED=0`) build compiles only the Go adapter, so in a web-only
  repository the withheld structural tool left `target_coordinates:*` as a
  permanent gap and a completed change ended as `NEEDS_REVIEW`. The projection
  now records the requirement as not applicable with the capability limitation,
  and completion accepts the projection's requirement-shaped entry; a
  multi-language build still resolves the target from an actual `not_found`
  lookup.
- Assistant text on Chat Completions is serialized as a string, not a
  content-parts array. The gateway fronting `opencode-go` rejected the array on
  a text-bearing assistant turn with `HTTP 422 messages[i].content`, so the
  first answer draft after a tool-only history failed its correction request and
  the task fell to `NEEDS_REVIEW`. Tool-call turns still omit content, and user
  turns keep their parts array.
- A verification window that closes now records a terminal `UNRESOLVED`
  conclusion (`verification_not_established`) on the `NEEDS_REVIEW` task, and
  the TUI publishes one runtime-authored final explanation before the footer
  when the model produced no answer. `NEEDS_REVIEW` no longer ends a turn with
  only a status line: the task keeps its resumable lifecycle while carrying the
  semantic outcome, and the conclusion is cleared on resume, completion,
  failure, cancellation, or a new review boundary.
- A serialized tool call whose tags carry a fabricated id after a colon
  (`<tool_calls:ID><tool_call:ID>name<arg_key:ID>key</arg_key:ID>
  <arg_value:ID>value</arg_value:ID></tool_call:ID></tool_calls:ID>`) is
  decoded into canonical calls instead of ending the run as
  `TOOL_NORMALIZATION_FAILED` with an XML error. The plural wrapper is matched
  before the bare family, so the inner `</tool_call:ID>` can no longer close
  the envelope early. The id is transport decoration and grants no authority;
  the call still crosses authorization, schema validation, and execution, and
  a malformed body remains one contained diagnostic.
- A run that is still implementing a change is no longer closed as `no
  meaningful task progress` after four observation turns at the verification
  boundary. `MaxVerifyObservationTurns` is now the sole bound there and restarts
  on each new change, so the recorded front-end run can read the files it is
  about to patch and apply the final edit instead of receiving `No tool is
  available in the current task stage`. The stop reason also reports that
  verification was not established, which is true for both repeated reads and
  repeated failing checks.
- A serialized tool call whose tag carries a provider decoration, such as
  `<tool_call_24b82c79>`, is recognized as the `<tool_call>` family. The
  envelope is consumed as one unsupported-envelope diagnostic instead of being
  persisted as assistant prose; no call is fabricated. The decoration cannot
  survive into a committed answer or a `verified` footer: completion reports
  protocol residue as `NEEDS_REVIEW`, and at a closed answer boundary the one
  bounded recovery asks for the prose answer from observed evidence instead of
  a canonical call the runtime no longer offers.
- An open task plan can no longer outlive the answer that ended the run. The
  answer boundary used to withdraw every tool, including `todo`, then tell the
  model to answer; the durable task then refused completion for the plan the
  model could no longer update, while the transcript still showed a clean
  verification. Plan tools now remain offered at the answer boundary, the
  runtime state names the open items and the reconciliation step, and a
  completion refused for outstanding work renders a review footer instead of a
  verified one.
- A line-count claim that names a brace-expanded component set now accepts a
  whole-file read under one of those components when its measured total matches.
  A repository analysis that says `internal/parser/{golang,...}` and annotates
  the Go extractor with the parser file's line count no longer enters
  `NEEDS_REVIEW` merely because the component set is not itself a file path.
  A bare count with no coordinate still requires its own observed measurement.
- A candidate superseded by the answer audit no longer survives as a visible
  transcript block. The runtime already classified it as internal repair
  context, but the live TUI path published its text as a lifecycle entry and
  the reducer converted the streamed preview into a committed-looking block.
  Supersession now withdraws the preview into a non-renderable audit tombstone,
  so only the authoritative committed answer reaches the transcript while the
  candidate's lineage remains in `SupersededBy` and `ResponseAudit`.
- Deterministic claim salvage now consumes the clause connector when the
  rejected claim was joined by a semicolon or comma. Removing
  `no tests or package configuration were found` after `; ` previously left the
  semicolon and glued the next heading into the committed answer
  (`…; ## Purpose`). The surviving clause now ends with the removed clause's
  terminal punctuation and paragraph break.
- Browser verification now checks extracted page text instead of serialized
  HTML. Styled text split across adjacent elements and whitespace/layout
  boundaries no longer produce false failures, while markup-only content such
  as scripts and document metadata cannot produce false passes.
- A shell command that ran to completion and returned a non-zero status is now
  a negative observation (`command_failed`), not `tool_runtime_failed`. The
  process started, produced output, and reported a result; treating a benign
  probe such as `git log` on an unborn branch as a failed capability entered the
  durable failure ledger, told the model "do not repeat bash", refused an
  identical retry, and vetoed completion. A recognised check that exits non-zero
  remains `verification_failed`. A proven empty namespace is an absence
  observation even when git exits 128.
- A mid-run turn that contains only hidden reasoning is no longer a silent end.
  It produced neither a tool call nor an answer, so it cannot advance the run or
  give the user a result. The loop spends one bounded `OutputRecoveryRequest`
  asking for a concrete call or answer, and a second reasoning-only turn becomes
  a recoverable `NO_MODEL_OUTPUT` review. The reasoning-only turn still never
  enters provider conversation history.
- A turn the provider cut off at the completion output ceiling is now
  `OUTPUT_TRUNCATED`, distinct from a model that produced nothing. The loop no
  longer substitutes a flat 8192-token budget when the caller resolved "use the
  model ceiling" (zero): a reasoning model could spend that entire budget on
  hidden reasoning and stop before emitting any action. When a turn truncates
  with no call and no visible text, the loop raises the per-run completion
  budget to the model's own ceiling for the one recovery, because repeating the
  identical request at the exhausted budget truncates identically. A second
  truncation is a non-terminal review that names the ceiling instead of
  blaming the model.
- Every stream consumer now drains `Events` with a context-aware, inactivity-
  bounded loop. The context summarizer previously called `Stream.Result()`
  without draining, so a summary longer than the event buffer deadlocked the
  run; a large tool result that made compaction necessary could leave the TUI
  busy indefinitely. `ai.DrainStreamHooks` selects on the context and a
  five-minute idle bound, so a silent provider ends in `PROVIDER_STALLED`
  rather than an unbounded wait. The summarizer cancels its request context on
  return, so a stalled response is aborted rather than leaked.
- A streamed tool call whose argument JSON ends mid-value is classified as
  `TOOL_CALL_INCOMPLETE`, not a generic stream failure. The call never executes,
  the run spends one bounded recovery request (large payloads are asked to be
  split), and if recovery is unavailable the task stays resumable instead of
  becoming FAILED. Earlier mutations remain authoritative. All providers share
  the same typed `ai.ToolCallArgumentError`; a length-terminated response is
  additionally marked as the output limit.
- The default completion budget is the resolved model's output ceiling again.
  `config.Default().MaxTokens` was 8192, so `resolveMaxTokens` never reached its
  documented model-ceiling path and large writes were truncated mid-call. Zero
  now means "use the model ceiling"; an explicit user value still wins and is
  clamped to the ceiling.
- `todo` no longer requires the model to restate a phase name. A phase is an
  optional planning group, not the runtime's ASK/FUZZ/BUILD mode: `init`
  creates `Tasks` when omitted, later operations infer a single existing group
  or the unique group containing the named task, and multiple groups still
  require an explicit choice. The schema names the distinction.
- A withheld tool refusal now tells the model the current evidence stage, the
  control-plane reason the tool was withheld, that no state changed, and which
  actions remain offered. The structured `Details` carry the same facts for
  audit. A capability transition no longer has to be rediscovered by probing.
- Subagents inherit the serialized-syntax, execution-intent, and incomplete-
  argument recovery directives plus the stream idle bound. A child that emitted
  a recoverable protocol failure previously had no recovery path even when its
  parent did.
- A provider request or stream failure after at least one completed turn is a
  review, not a terminal task failure. Earlier evidence and mutations stay
  resumable; a failure before any turn keeps the existing FAILED verdict.
- A Thought activity now reconciles at the answer boundary and at every run
  terminal path. The committed answer could previously become visible while its
  reasoning trace stayed open, so the TUI kept showing a growing
  `Thought · 6m 2s` spinner beside the final answer. Applying the answer
  disposition closes every open trace before the answer appears; completion and
  cancellation reconcile any remaining trace and terminalize a call that never
  reported an outcome. No timeout, text match, spinner reset, or renderer
  heuristic is involved, and a terminal run now owns zero live activities.
- Answer review no longer turns its internal candidate revisions into
  conversation. A streamed candidate is labelled `draft · answer review
  pending`; a candidate superseded by a bounded correction is withdrawn when
  the correction starts and never becomes a transcript artifact. Only the
  candidate that ends the review loop — accepted, or refused by the terminal
  review or publication audit — can appear. A terminal refusal keeps its text
  under `draft withdrawn · <reason>` as display-only history; withdrawn text is
  excluded from the answer projection, copy, and persistence, and committed
  answers are never retracted.
- The verified footer counts successful `check` and `verify` outcomes as
  checks. A passing `check` run no longer sits beside "no checks run", which
  made a verified turn contradict its own evidence.
- A package-qualified code reference is matched to the import path the source
  actually read. An answer naming `cart.domain.Product` is supported by a file
  that imports `.../cart/domain` and uses `domain.Product`; the literal dotted
  spelling is no longer required, so a source-verified declaration does not
  keep the correction loop alive. An invented package prefix is still rejected.
- An explicit disclaimer ("No claim is made about `X`") is no longer reviewed
  as an assertion of `X`. A model that withdraws an unsupported identifier
  could not previously terminate: the retraction itself kept the entity audit
  alive.
- A `wc -l <path>` measurement is accepted as the line count for that path,
  including when the command measured several files. A listing's byte size is
  still not a line count, and another file's measurement does not satisfy the
  claim.
- A negative claim now carries the offsets of the sentence it was read from.
  The review points the repair at the unsupported sentence, not the first
  occurrence of the subject word. A manifest declaration ("no test scripts
  declared") is a statement about the observed declaration list, not a
  repository absence, and a static test inventory reports "0 test files"
  rather than proving that tests do not exist.
- The claim-level repair directive now follows every request in the correction
  window, not only the first. A window can span several model turns; a later
  turn without the named claims followed an unrelated evidence frontier and
  spent the remaining allowance on the wrong coordinate.
- A spent answer-correction window now closes the tool surface and says the
  allowance is exhausted, instead of offering tools the loop will refuse. A
  correction also withholds the generic component frontier from the runtime
  state block: the review's named claims are the actionable list, and an
  unrelated inventory gap was spending the remaining repair on the wrong
  coordinate.
- A non-Go reference is resolved through the referring file's imports before
  the global-name rule. Two modules exporting the same name no longer make
  every consumer reference `AMBIGUOUS`; the import path proves the target, and
  a local declaration still wins. Qualified references (`console.log`,
  `<ui.Button />`) no longer fall back to an unrelated global declaration.
- TypeScript/TSX `typeof X` type queries are references, so a wrapper that
  derives its props from a component is visible to `refs` and `impact`.
- Filtering a call target in place no longer corrupts the shared name index for
  later queries. `refs` also stops reporting `complete: true` for a zero-result
  non-Go symbol when the static projection has unresolved sites.
- The `packages` view's directory-shaped package name for non-Go languages is
  accepted by `files package=`, `symbols package=`, and `tests package=`. The
  selector no longer returns not-found for the name the same view reports.
- Next.js entrypoint discovery covers App Router `route`, `template`,
  `default`, `loading`, `error`, `global-error`, and `not-found` modules, the
  whole Pages Router (including `pages/api`), and root/`src` middleware. The
  metadata inventory and parsed adapter share one convention list.
- Documentation drift no longer treats home-relative paths (`~/.tmux.conf`) or
  unknown machine-shaped directories (`home/hypr/...`) as repository path
  claims. Conventional repository roots, explicit relative paths, single
  file-like names, and Markdown links remain claims.
- A targeted structural analysis is not `complete` when its focus report
  carries a disclosed static gap, and an ambiguous focus names the candidate
  coordinates instead of repeating the qualified name.
- A concrete line count inside a parenthetical annotation is bound to the path
  that introduces the parenthesis. "`order_factory.go` (read in full, 97 lines)
  and `order.go` (read, 413 lines)" had the 97 count assigned to order.go by
  distance, vetoing a corrected answer that already named the right file.
- A behavior condition ("redirects to `/cart` when the cart is missing") is not
  a repository absence; a package directory does not refute a claim about a
  check inside it ("no productcatalog existence check" is not refuted by
  `backend/productcatalog/`); and an explicit open question ("stays open
  pending a read of …") is a limitation, not an unsupported claim.
- A path named to say it was not opened is a limitation, not a source citation.
  A paged source read keeps the document's opening window, so a chunked README
  no longer loses the definition that names the project.
- Common domain and architecture nouns (`customer`, `color`, `documents`,
  `ui`, `adapters`, `ports`, `domain`) are not documentation-only claims. The
  provenance audit is for a specific documented term, not the product's
  ordinary subject vocabulary.
- A type-qualified member (`StockReserver.Reserve`, `httpHandler.Checkout`) is
  supported by its interface block or receiver declaration in the observed
  source; runtime status tokens (`NOT_OBSERVED`, `PARTIAL`) are not code
  entities; and a directive list item ("files and lines you inspected") is not
  a required project entity.
- The documentation-only provenance audit compares against the full retained
  observation, not the capped answer vocabulary. A large source file has more
  than the 192-token output cap before the line that names its database driver,
  so `postgres` in `main.go` was reported as documentation-only and vetoed a
  source-verified answer. The runtime state block now also names the
  documentation-only terms before the answer, so the model can attribute them
  or read the source that carries them instead of learning the boundary from a
  rejected answer.
- A source citation backed by a grep-shaped observation (`path:line: content`)
  is credited when the cited line window contains an observed match. The model
  traced `OrderPaid` through `grep -rn`, cited the reported lines, and was told
  the file was never opened. A listing, a bare path, or a match outside the
  cited window still does not support the citation.
- A package-qualified identifier is supported by its declaration in the named
  package. The run read `backend/checkout/bounded_context.go` (`func New`) and
  the answer's `checkout.New` was reviewed as an unobserved identifier. An
  undeclared member of the same package is still reviewed.
- A run-bounded limitation is not an unavailable capability. "The Readme could
  not be read before the evidence window closed" reports the turn/evidence
  budget, not an inaccessible file. `I make no claim about test coverage`,
  `there is no static-vs-runtime comparison to report`, and `no runtime
  behavior to describe` are epistemic limits, not repository-absence
  conclusions. Path stems in the declined-read check now match whole tokens, so
  `authentication` is no longer attributed to an observed `auth` path.
- A negator that introduces a coordinated subject list now governs every item.
  "No tests, server, or binary were executed" was reviewed twice — as an
  external-state claim that the server ran, and as the repository conclusion
  "no tests", even when the inventory had already reported 110 test files. One
  negator now distributes over the list; a clause with its own predicate
  ("no tests were run, but the deployment was executed") and a discourse marker
  ("No, the server was executed") keep their claim. The unexecuted-test report
  is a run fact, not an absence conclusion.
- An answer-correction request now reports the same action surface it offers.
  The answer review reopened the loop's tool set but the projection still
  published the previous answer-only verdict ("no tool is available"), so the
  model spent the correction turn reconciling contradictory runtime state. The
  correction request carries `Correcting`, removes only the answer-boundary
  closure, keeps authority/scope/language/budget exclusions, and is not
  answer-eligible.
- A directory that becomes unreadable no longer keeps serving its last parsed
  declarations as current. The retained record is marked `STALE`, excluded from
  lookups, references, calls, entrypoints, tests, and every graph, and makes
  `structural_complete` false. Recovering the entry clears the state and
  re-parses it.
- A medium-width exact chart table no longer truncates numeric row labels.
  `20,000` was shortened to `20,00`, which still looked like a number but
  changed the datum; numeric labels now force the stacked exact-value form
  instead of shrinking.
- An answer that retracts an identifier is no longer audited as a claim that
  the withdrawn name exists. A rejected answer could not be repaired: the
  correction had to quote the wrong qualified name to retract it, so intent
  grounding rejected the fix for repeating the error it corrected. A sentence
  that withdraws a name is now outside the claim audit; an ordinary assertion
  of the same name is still reviewed.
- A documentation reference no longer narrows a project-wide account. "Facts
  documented by the README" names the README as the source of one claim, but
  the extracted path target made the request look targeted, so the runtime
  could answer a source-verified architecture question from the README, a
  directory listing, and a structural overview. The documentation-axis request
  keeps its `repository_survey` requirement, which needs an implementation
  observation before the answer boundary opens.
- A negated external event is no longer audited as an assertion that it
  happened. "No tests were run and no server/database was executed" was
  reviewed as "external state the run never observed"; the event check now
  requires the negator to attach to the event's own subject phrase, so
  "no tests were run, but the deployment was executed" is still a claim.
- A run observation is no longer audited as a repository absence. "No source
  files were read beyond the README" reports what this run inspected, not that
  the repository contains no source; the negated-quantity check now recognizes
  inspection predicates as run facts. "No tests exist in this repository"
  still needs coverage that can establish absence.
- A read observation stores the read tool's line-numbered display text. The
  provenance check now strips that gutter before reading a document's opening
  definition, so a README's own project name ("GoCommerce is an e-commerce
  application") is treated as identity instead of an unobserved implementation
  claim, and a gutter line number is no longer audited as a documented metric.
- A bare document target (`target_content:README`, `target_state:README`) now
  resolves to the observed documentation file with the same name (README.md,
  LICENSE.txt, CHANGELOG.rst). A root document wins over a nested one, and an
  ambiguous set stays unresolved. Previously the requirement could never be
  satisfied, so an investigation re-read the README until the run stalled.
- A dotfile request (`update .gitignore file`, `read backend/.env`) now names a
  literal path target. The path tokenizer dropped the leading dot, so the
  contract was ambiguous and the task could never prove the named file changed.
- A read-only probe after a successful check (`git status`, a network fetch)
  no longer reopens the verification obligation when the host edit journal
  observed the run. The journal pins the workspace identity at the check and at
  run end; equal identities prove nothing changed, and a different identity
  reopens the obligation even when the changed path was expected. Without a
  captured journal, a write-capable execution still owes a later check.
- Editing `.gitignore` no longer attributes every newly ignored path to the
  edit. The checkpoint diff compares the before and after captures under their
  own ignore rules, so a path that only became invisible is not reported as a
  file change, and a path-scoped `.gitignore` task is not a scope violation.
- Non-Go structural intelligence on a TypeScript/TSX project. A default
  `make build` produced the Go-only adapter set, so `structure` reported
  `adapters: go`, `parsed_files: 0/77`, and `structural: UNSUPPORTED` even
  though the tree-sitter adapters existed. The capability was never missing;
  the default build did not compile it. The portable build still reports those
  sources as `UNSUPPORTED`, and `ohgo doctor` now names the rebuild command.

## [v0.1.3] - 2026-11-19

### Added

- Native Amazon Bedrock support through ConverseStream, with the AWS binary
  event-stream decoder (prelude and message CRC validation), tool calls,
  signed reasoning replay, usage, and modeled exceptions. Authentication is an
  Amazon Bedrock API key; `AWS_REGION`/`AWS_DEFAULT_REGION` select the runtime
  endpoint. SigV4/IAM signing remains unsupported.
- xAI and Google Gemini provider rows and model facts. Both use the shared
  Chat Completions transport; Gemini uses its OpenAI compatibility endpoint.
- MODEL CONTROL's **+ Custom** provider for user-declared OpenAI-compatible
  endpoints, persisted atomically in global `~/.ohgo/settings.json`. The compact
  editor asks for a name, base URL, and optional `apiKeyEnv`; Enter probes
  asynchronously, discovered models are explicit selectable evidence, and only
  Ctrl+S writes configuration. Endpoint models use the normal model rows,
  references, role assignment, and catalog snapshot. Editing keeps the stable
  provider key, deletion removes the registry entries and clears dangling role
  references, and missing context/output facts use labeled automatic fallbacks.
  This covers LM Studio, vLLM, llama.cpp, LiteLLM, OneAPI, and internal proxies
  without a new provider implementation.
- An optional external structural-intelligence provider for `investigate`.
  `investigate.StructuralRouter` keeps the native structural engine as the
  default and fallback, and uses the `intelligence/gry` adapter only for
  information needs where an indexed repository graph is materially better
  (architecture, targeted locate/flow/debug, impact, and test verification).
  External observations are bounded, provenance-tagged (`SourceGRY`, never
  `VERIFIED`), budgeted, and explicitly classified as `SUCCESS`, `PARTIAL`,
  `STALE`, `AMBIGUOUS`, `UNRESOLVED`, `UNAVAILABLE`, `NOT_INDEXED`, or `FAILED`.
  gry remains optional: no startup path launches it, it cannot mutate,
  authorize, or complete a task, and its absence or failure falls back to the
  native engine. The boundary is documented in
  `docs/architecture/BOUNDARY_SPECIFICATION.md` and
  `docs/architecture/UNIFIED_INTELLIGENCE.md` §12.

### Changed

- The bottom status bar is now a priority projection of runtime state rather
  than a fixed sentence. Runtime telemetry (`⏱` duration, `↑` input, `↓`
  output, context consumption `%`, measured cost) is P0 and survives longest;
  repository identity and branch are P1, the turn/session marker is P2, and
  contextual key hints are P3. The layout measures the frame and selects whole
  items by priority instead of allowing the terminal to clip the row, so a long
  repository path or an unrelated shortcut can no longer obscure the context
  percentage in a split pane. Repository paths truncate from the left
  (`…/Golang/go-ecommerce:main`, then `…/go-ecommerce:main`), the context
  percentage owns its own slot and takes the warning/error role only at
  significant pressure, and action hints appear only when their binding works
  in the current state and fit whole.
- Every settled turn now closes with one terminal footer in a single slot:
  a deterministic `✓ verified · …` summary for a clean turn (tool-call and
  changed-file counts plus check status), a subdued `⚠ needs review: …` block
  for an evidence boundary, or `○ cancelled · turn interrupted by user` for an
  aborted turn. Clean and cancelled footers are strictly one row and truncate
  with an ellipsis; review reasons wrap in full at a two-space hanging indent
  and are never clipped mid-sentence. The footer is derived from the runtime's
  observed outcomes, never from the assistant's closing prose, and it never
  shares a turn with another footer.
- OpenRouter requests now send the canonical application identity:
  `HTTP-Referer`, `X-OpenRouter-Title: OHGO`, and
  `X-OpenRouter-Categories: cli-agent`, replacing the legacy `X-Title`. The
  same identity covers inference and model discovery. Attribution and
  agentic-harness eligibility are documented as independent states in
  `docs/architecture/OPENROUTER.md`.

### Fixed

- A decorated `<tool_call>` spelling whose body uses a grammar the runtime
  understands (JSON, the XML invoke form, or the equals-delimited
  `<function=name><parameter=key>` form) is decoded into the same canonical call
  as the registered tag. The earlier containment-only behavior turned a
  legitimate final plan reconciliation into `TOOL_NORMALIZATION_FAILED` with an
  open plan. The decoration is ignored and grants no authority; the call still
  crosses authorization, schema validation, and execution. A decorated body
  without a recognized grammar remains contained as a malformed or
  unsupported-envelope diagnostic and is never fabricated into a call.
- An OpenRouter 403 that failed the
  `Gate Free Endpoints by Agentic Harness` routing step is classified as an
  eligibility restriction and explained, while preserving the HTTP status,
  provider error code, and routing step. Other 403s keep their original
  meaning. The runtime never claims approval, substitutes a model, or switches
  from a free endpoint to a paid one.

- A source file paged through a successful shell content reader (`sed`, `cat`,
  `head`, `tail`, `nl`, `less`, `more`, or `bat`) counts as opened for citation
  grounding. A listing or a path mentioned in prose still does not count.
- "No contradiction to arbitrate" is treated as an epistemic limit, not a
  repository-wide absence. A run without Gry/runtime evidence can say the
  static-vs-runtime comparison was not assessable instead of being forced to
  claim no contradiction exists or to perform an unrelated file scan.
- A failed `recall` of an unknown or evicted compaction id is an observed
  archive absence, not an unrecovered tool failure. Reading the source directly
  after the miss can complete the task.
- A documented project identity is no longer reported as an unverified
  implementation claim. `DocumentationIdentityTerms` also reads the name an
  opening definition introduces (`GoCommerce is an e-commerce application`), so
  a README whose heading is only the repository slug (`# go-ecommerce`) no
  longer vetoes an honest survey for naming the project. Documentation remains
  the evidence class for project identity; the document's technical vocabulary
  stays attribution-bound.
- Long `⚠ needs review:` reasons no longer end in `...` after wrapping. The
  runtime keeps the full verifier reason, and the footer renders up to three
  distinct clauses word-wrapped at the content width with a two-space hanging
  indent, so provenance and failure details stay actionable at narrow widths.
- Release objectives are workspace-scoped even when they name one carrier
  file. "Update the version and changelog.json" no longer narrows the mutation
  scope to that literal path, so the version markers and notes the objective
  necessarily updates are not reported as unrelated. A named file that is
  absent at the repository root is resolved from the run's own observed change
  when exactly one changed path carries that basename.
- A search command that finds nothing (`grep`/`rg`/`git grep` exit code 1) is an
  absence observation, not a runtime failure. A completed task no longer ends
  `NEEDS_REVIEW` because a trailing probe confirmed a string was gone.

## [v0.1.2] - 2026-11-16

### Added

- Intelligent context compaction. The loop now measures the *projected* next
  request (messages, system blocks, tool definitions, durable task projection,
  expected output, safety margin) and classifies pressure as
  `NORMAL`/`MONITOR`/`PREPARE`/`COMPACT`/`CRITICAL`. `agent.CompactWith` applies
  deterministic deduplication and size bounds first, then rebuilds from the
  control plane's authoritative `ContextProjection` (authority, objective,
  completion, durable orientation blocks) plus a bounded recent suffix, and only
  falls back to a semantic summary when no valid projection exists. Replaced
  tool output is archived under stable ids and retrievable with the new
  read-only `recall` tool. Rewrites are bounded per run and a request that still
  cannot fit returns `ErrContextOverflow` instead of sending it or claiming
  completion. `/compact` runs the same pipeline manually with one activity-line
  lifecycle; its terminal result reports measured before/after estimated
  tokens and only the state/evidence categories the structured outcome
  preserved, with a degraded label when the semantic fallback ran.
- Unified investigation orchestration: `intelligence/investigate` executes the
  planner's plan as a closed loop (`PLAN → EXECUTE ONE STEP → OBSERVE →
  CORRELATE → REASSESS`). One shared evidence engine receives every provider's
  records, one meter bounds LSP/DAP requests, and each run reports selected and
  skipped providers with reasons, observed confidence/coverage, contradictions,
  and the stop reason. Provider adapters cover structural analysis, the shared
  Okapi BM25F workspace, live LSP declarations/references/call hierarchy, and an
  already-authorized stopped debug session. `planner.Reassess` never re-selects
  an executed provider and only reports "no provider" when the target is
  genuinely unmet. The new `investigate` tool is the model-facing entrypoint and
  returns bounded facts instead of raw payloads. Composition shares one
  retrieval workspace between `retrieve` and `investigate`, and starts `gopls`
  lazily when installed. `bench/intelligence` measures retrieval cold/warm/query
  cost and adaptive provider selection at 100–50,000 synthetic files.

### Changed

- The live telemetry bar now names the concrete action instead of a fixed
  phase. A running tool's argument payload maps deterministically to a
  present-participle description (`reading retry.go`, `running tests`,
  `resolving dependencies`); an open thought channel contributes its primary
  action (`inspecting the repository`). Phrases are lowercase and carry no
  trailing dots, while paths and code symbols keep their spelling. Phrases hold a 500ms display floor and
  coalesce bursts to the newest still-live action, so fast calls cannot flicker
  the row. The shimmer is now a 30 FPS `float64` wave with a radius-5 cosine
  falloff, bold intensity above 0.65, and TrueColor interpolation between the
  muted and primary text roles; terminals without TrueColor keep the plain
  styled phrase.

### Fixed

- `structure` separates the facts that fail independently: `scope_gaps` names
  the excluded source files instead of reporting only a count, and a view whose
  structural coverage is incomplete states `source_access: AVAILABLE`, so
  missing adapter coverage is never read as a denied read. A project whose
  extensions have no registry entry at all is classified `UNSUPPORTED` instead
  of `PARTIAL`, which had invited waiting for parsing that can never happen.

- A review that rejects an absence claim now names the observation that refutes
  it. `ls` and `glob` publish the paths they observed, and the claim audit
  reports "the answer says X is absent, but this run observed app/X.tsx" instead
  of "X is absent without evidence covering the claim". The audit also reports
  the specific subject ("portfolio file") rather than the bare noun a pattern
  matched ("file").

- A tool the control plane judged unable to close the current gap (an inventory
  listing when the answer still needs component source) is now reported in the
  runtime briefing instead of withdrawn from the request. The withdrawal rewrote
  the tool block, and a provider cache matches a prefix, so it invalidated every
  cached token behind the block: an observed broad-analysis session dropped from
  13,920 reused bytes to 527 on the request that changed the tools. The action
  surface now changes only for capability and authority verdicts.

- An unenumerable workspace root is now one environment blocker instead of a
  run of unrelated tool failures. `cognition.ProbeFacts` records the root
  enumeration error (`RepositoryFacts.RootError`) while keeping the markers it
  could still stat, the runtime block leads with the restriction, and the
  projection closes the task with the measured cause when the objective needs a
  listing. `glob` no longer answers `No files matched` for a directory it never
  read: the scan error is returned as `execution_failed`, and `ls` classifies an
  unreadable directory the same way instead of reporting a remote tool error.
  Previously a permission-denied root cost four turns and ended on "no
  meaningful task progress", naming neither the path nor the cause.
### Changed

- Context construction now protects the provider's prompt cache. Every request
  has three regions in order: the stable system prefix and tool definitions, the
  append-only conversation, and one trailing `ai.RuntimeStateMessage`. Per-turn
  state — referenced files, the task continuity briefing, a standing proposal
  decision, the projection's runtime state block, and one-shot recovery
  directives — travels in that suffix instead of a system block, so the bytes
  before it stay identical between turns. `Loop.freezePrefix` restores the form
  an already-sent message was first sent with, and the projector bounds each
  tool result by its own size rather than by a moving "recent results" window,
  which used to rewrite cached history on every request. Compaction remains the
  only deliberate prefix break and reports itself as an expected rewind.
  `agent.UsageLog` records one `CacheSample` per request; `ClassifyCache`
  separates an `EXPECTED` drop (system, tools, model, or rewind changed) from a
  `SUSPICIOUS` one (the prefix repeated and less was reused), and `/usage`
  renders the ratio, the uncached input, and the verdict. The Anthropic
  transport marks the final system block and the last stable conversation turn
  as cache breakpoints. Measured on the production provider path, cached input
  over a ten-request session rose from 4,992 to 14,824 tokens with no
  per-request regression.
- Compaction settings now include `keepRecentToolResults`,
  `expectedOutputTokens`, `safetyMarginPercent`, `monitorPercent`,
  `preparePercent`, and `maxAttempts`. State-first reconstruction never updates
  or replaces durable task state, so authority, objective, facts, hypotheses,
  verification results, and completion survive compaction unchanged.
- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Runtime DAP transport: added the dial-client mode Delve requires
  (`dlv dap --client-addr={addr}`). The launch request is sent without blocking,
  so adapters that answer launch only after `configurationDone` no longer
  deadlock the handshake. A real fixture reaches initialize + launch; the
  integration test skips on machines where developer mode is disabled and
  debugserver cannot run the debuggee.
- Retrieval benchmark: query-only cost is now measured separately from
  reconciliation (23 ms vs 225 ms at 20,000 documents). No BM25F change was
  made because the profile did not justify one.
- Retrieval warm load: persisted documents are decoded from a columnar
  envelope and posting lists are sorted once per load instead of once per
  document. Measured on the synthetic benchmark: 20,000 documents 12.3 s → 353
  ms; 50,000 files 13.4 s → 554 ms. The old per-document sort was quadratic in
  the number of documents sharing a term.

- Adaptive structural intelligence: `intelligence/structural` interprets the
  shared `ast.Index` snapshot as a typed, multi-resolution model instead of a
  flat inventory. It owns evidence states (`OBSERVED`, `PARTIALLY_OBSERVED`,
  `INFERRED`, `VERIFIED`, `UNKNOWN`) with weakest-link confidence, source-class
  classification, a strategy portfolio, an intent-aware planner with recorded
  cost/reason/stopping decisions, bounded graph intelligence (SCC, cycles,
  condensation, layering, degree and bounded betweenness centrality), a bounded
  modularity strategy (`modularity-label-propagation`), and a versioned analysis cache keyed by schema,
  analyzer, snapshot identity, and request. `structure` adds `analysis` and
  `expand` views plus `intent`, `level`, and `node` arguments; the engine is
  read-only and reuses the existing snapshot, impact resolver, and authorization
  boundaries. `ast` adds whole-snapshot `Inventory` and language-neutral
  `Dependencies` projections for in-process analysis. Canonical documentation:
  [`docs/architecture/STRUCTURAL_INTELLIGENCE.md`](docs/architecture/STRUCTURAL_INTELLIGENCE.md).

- Semantic intelligence: `intelligence/semantic` implements the LSP JSON-RPC
  client and a lazy, deduplicated, bounded server manager: capability
  negotiation, document synchronization, definition/references/document and
  workspace symbols, hover, call hierarchy, and diagnostics, with per-request
  timeout, cancellation, crash surfacing, and restart bounds. It never applies
  workspace edits: `workspace/applyEdit`, rename, and execute-command paths are
  refused so BUILD remains the only mutation authority. Verified against a fake
  protocol server and real `gopls`.

- Runtime intelligence: `intelligence/runtime` implements the Debug Adapter
  Protocol client and an authorized session manager with explicit states
  (`CREATED` … `TERMINATED`/`FAILED`), bounded sessions, breakpoints, threads,
  stack traces, scopes, variables, stepping, exceptions, and gated `evaluate`.
  Launch/attach/evaluate/terminate require an injected authorizer; cleanup
  disconnects, then kills the adapter process group so a hung adapter cannot
  orphan the debuggee. Reverse requests are refused.

- Retrieval: `intelligence/retrieval` implements Okapi BM25F over path,
  identifier, and comment fields with language-aware tokenization, exact
  identifier and path reranking, bounded postings, deterministic ranking,
  incremental per-file updates, deletion, and a versioned persisted index.
  `retrieve` exposes bounded ranked candidates to the model. A labeled corpus
  test measures MRR/Recall@5 against a path-search baseline; `bench/retrieval`
  reports cold/warm/refresh cost and query latency on a real repository.

- Unified evidence: `intelligence/evidence` owns the shared state vocabulary
  (structural now aliases it), content-addressed records with provider/source/
  scope/freshness provenance, deduplication, agreement grouping, and preserved
  contradictions. `VERIFIED` requires an explicit proof constructor, so a
  successful provider call cannot upgrade an observation.

- Intelligence planner: `intelligence/planner` selects a bounded,
  deterministic provider plan per intent with cost bands, expected confidence,
  stopping reasons, and explicit skip reasons (including "no authorized runtime
  session"). It is a pure decision layer: it starts no process and grants no
  authority.

- Shared wire framing: `intelligence/wire` owns the Content-Length JSON
  transport used by both LSP and DAP, with one size bound and one malformed
  frame contract.

- Structured verification runtime: the `verify` capability owns a service
  lifecycle (`STARTING`/`RUNNING`/`READY`/`FAILED`/`STOPPING`/`STOPPED`/
  `TIMED_OUT`), HTTP/TCP/output readiness, port discovery, bounded HTTP and
  command checks, an optional headless-browser check, and process-group cleanup
  on every exit path. Independent checks run with bounded concurrency; browser
  verification is optional and reports `VERIFICATION_INSUFFICIENT` when no
  headless browser exists.
- Structured normalization evidence: provider envelopes that fail to parse now
  carry `ToolNormalizationFailure` records (`INCOMPLETE`, `INVALID`,
  `UNSUPPORTED`) with a bounded raw fragment, protocol, provider, and
  recoverability. The raw fragment is audit-only and is never executed or
  published as an answer.
- Project structural runtime: `ast.Index` is now an incremental snapshot over
  files, packages, configs, tests, and entrypoints, with `CURRENT`/`UPDATING`/
  `STALE`/`INVALID` freshness, generation, snapshot identity, parse-failure
  disclosure, and a bounded `structure` read-only tool. Incremental refresh
  parses only changed Go files and re-resolves relationships from retained raw
  syntax. `graph`, `refs`, and `structure` now enter `cognition` as structural
  evidence carrying snapshot provenance and completeness.
- Adaptive multi-language structural runtime: Go keeps its native backend;
  pinned tree-sitter adapters add TypeScript/TSX, JavaScript/JSX, Java, C#,
  Rust, Kotlin, Ruby, C, and C++ over the same `ast.Index`. Canonical facts
  preserve language-specific kinds, visibility, containers, imports, explicit
  inheritance/implementation clauses, calls, tests, entries, and source
  coordinates. `structure` adds `languages` and `relations` views; `symbols`
  and `refs` expose language/native-kind/exported provenance. A no-cgo build
  keeps Go and reports the other extensions as unsupported.
- Adaptive activation: `TaskShape` derives `NONE`/`OVERVIEW`/`TARGETED`/
  `IMPACT` from existing shape signals, withholds structural tools at `NONE`,
  and lets overviews stay metadata-first. Targeted/impact queries parse pending
  supported files on demand; semantic escalation is explicitly unsupported.
- Structural evidence now carries language, adapter, resolution, structural
  completeness, project-scope completeness, and truncation in addition to
  snapshot id and generation (`EvidenceVersion` 4). Snapshots disclose
  per-language parsed/pending/failed counts, inventory completeness, structural
  completeness, and unsupported source extensions.
- Project-boundary scope: a nested repository is included in the same
  structural snapshot even when the enclosing repository's `.gitignore` hides
  its directory, and the nested repository's own ignore rules govern its
  contents. `structure` adds a metadata-only `scope` view, and snapshots report
  `nested_projects`, `excluded_roots`, file-level `excluded_source_files`, the
  decisive rule, shallow build markers, `test_files`, and independent
  scope/inventory/structural/result completeness.
- Evidence claim classes: `cognition` now classifies each observation as
  documentation, configuration/manifest, implementation source, or runtime, and
  retains bounded structural counts such as `test_files` (`EvidenceVersion` 5).
  The pre-answer runtime state block reports which classes the run supports, so
  the model sees the claim boundary before it writes instead of learning it
  only from a completion review.
- Evidence-to-claim completion: provenance now distinguishes documentation,
  configuration/manifest, inventory, source path, source content, source
  import, source use, structural evidence, and runtime (`EvidenceVersion` 6);
  the state block derives an actionable evidence frontier and dependency
  strength. Component identity is path-derived and shared with the answer
  audit, so source from one component cannot support another. Strong
  completeness claims require an observed component source scope; dependency
  wording follows the `DECLARED`/`IMPORTED`/`INITIALIZED`/`USED_IN_SOURCE`/
  `OBSERVED_AT_RUNTIME` ladder; unbounded concept absences stay review; and an
  identical read-only observation in a later turn is reused instead of
  re-executed.
- Source-citation audit: an answer that presents a repository file as evidence
  (`(lib/search.ts)`) must have opened it. A listing proves the path exists, not
  what it does, so a citation of an unread file is now a review
  (`unsupported_source_citation`) instead of an inspected-looking inference.
  Prose mentions, route tables, and non-source files are not citations.
- Dependency-wiring audit: a mechanism phrase attached to a declared dependency
  ("FlexSearch with a build-time prebuilt index") is now a review
  (`unsupported_wiring_claim`) unless source evidence of that dependency was
  observed. Dependency names are read from the manifests the run actually
  opened, not from a hardcoded ecosystem list; a version-only stack row, and a
  property in the next comma-separated item, stay declaration claims.

### Changed

- An observation reused from an earlier turn now replays the recorded payload
  instead of a first-line summary. The previous notice named the coordinate and
  withheld the evidence, so the model had to repeat the call to recover data it
  had already paid for; the replay is bounded at 32 KiB and states the cut.
- `structure` has one entrypoint authority. The overview and the `entrypoints`
  view derive from the same merged list and report `verified`/`discovered`
  totals, so a convention-discovered route module (`app/page.tsx`) can no
  longer be counted in one view and missing from the other. A framework route
  module stays a discovery even after parsing: the adapter matched its path,
  which is not proof that it executes.
- The structure header names what each axis covers (`scope: COMPLETE (path
  inclusion)`, `inventory: COMPLETE (file observation)`, and `graph_state`
  qualified by whether structural knowledge is complete). A snapshot whose
  source has no adapter can no longer read as a complete understanding of the
  repository.
- `ls` accepts `depth` and walks a bounded pre-order tree in one read-only
  call, honouring `.gitignore` and pruning dependency/build directories, with
  an explicit notice when the entry limit stopped the walk. This is the
  topology primitive a read-only session needs without shell access.
- Repository scoping is injected into the structural index from the shared
  `ignore.Matcher`, so `.gitignore` membership has one owner and `ast` stays a
  dependency-free intelligence leaf. A rule or scope fingerprint change
  refreshes membership without re-parsing unchanged source files. Structural
  scope treats a nested repository as a project boundary and evaluates that
  repository's own ignore rules inside it.
- `structure` overview no longer repeats `parsed_files`, `unsupported_source`,
  or the module line in both the header and the body. A repeated overview of
  the same snapshot is marked `repeated: true` so the model can recognize that
  it adds no new inventory facts.
- The completion recap now names what carried the answer instead of what the
  run opened first. Inspected files are ranked by whether the answer cites them,
  then by returned content, so a survey that read README and settings before the
  source that answered the question no longer cites only the README. When more
  files were read than the footer names, it reports the total ("Inspected 5
  files, including app/portfolio.tsx and README.md"), and a read that returned a
  window states its range ("truncated at 400 of 512 lines") instead of implying
  a whole-file reading.
- `graph` remains the Go package import graph; a non-Go selector is pointed at
  `structure`/`refs` instead of being folded into a false package edge. The
  structural snapshot remains in memory. `<project>/.ohgo/graph.db` is still
  reserved and unimplemented; no derived persistence was added.
- Configuration and manifest observations are no longer implementation
  evidence. A Makefile, Compose file, dependency manifest, README, directory
  listing, or structural inventory declares topology, dependencies, or
  metadata; a broad project survey now requires an observed source read before
  it can close. The state block names that missing class directly.

### Added

- Unified investigation orchestration: `intelligence/investigate` executes the
  planner's plan as a closed loop (`PLAN → EXECUTE ONE STEP → OBSERVE →
  CORRELATE → REASSESS`). One shared evidence engine receives every provider's
  records, one meter bounds LSP/DAP requests, and each run reports selected and
  skipped providers with reasons, observed confidence/coverage, contradictions,
  and the stop reason. Provider adapters cover structural analysis, the shared
  Okapi BM25F workspace, live LSP declarations/references/call hierarchy, and an
  already-authorized stopped debug session. `planner.Reassess` never re-selects
  an executed provider and only reports "no provider" when the target is
  genuinely unmet. The new `investigate` tool is the model-facing entrypoint and
  returns bounded facts instead of raw payloads. Composition shares one
  retrieval workspace between `retrieve` and `investigate`, and starts `gopls`
  lazily when installed. `bench/intelligence` measures retrieval cold/warm/query
  cost and adaptive provider selection at 100–50,000 synthetic files.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Runtime DAP transport: added the dial-client mode Delve requires
  (`dlv dap --client-addr={addr}`). The launch request is sent without blocking,
  so adapters that answer launch only after `configurationDone` no longer
  deadlock the handshake. A real fixture reaches initialize + launch; the
  integration test skips on machines where developer mode is disabled and
  debugserver cannot run the debuggee.
- Retrieval benchmark: query-only cost is now measured separately from
  reconciliation (23 ms vs 225 ms at 20,000 documents). No BM25F change was
  made because the profile did not justify one.
- Retrieval warm load: persisted documents are decoded from a columnar
  envelope and posting lists are sorted once per load instead of once per
  document. Measured on the synthetic benchmark: 20,000 documents 12.3 s → 353
  ms; 50,000 files 13.4 s → 554 ms. The old per-document sort was quadratic in
  the number of documents sharing a term.

- Capability preflight: `contract.IntentContract.RequiredCapabilities` derives
  the operations an objective needs (reading, the mutation operation the request
  names, command execution when the contract requires a check) and
  `workspace.PreflightTurn` compares them against the constructed tool set and
  the live authority before the first model turn. A missing mandatory capability
  is refused with zero provider requests, no tool call, and a task recorded as
  BLOCKED with the class `CAPABILITY_UNAVAILABLE`; it is not a model failure, a
  verification failure, or a review. `cognition.CapabilityGap` enforces the same
  invariant on every later request through
  `agent.ProjectionReport.MissingCapabilities`, and the loop returns
  `agent.ErrCapabilityUnavailable` before it sends the request. Reading is
  required but not blocking: an observation-free answer is still the evidence
  layer's review verdict.
- `RunVerdict.String()` names the run classification (`COMPLETED`,
  `NEEDS_REVIEW`, `PAUSED`, `FAILED`, `CANCELLED`, `CAPABILITY_UNAVAILABLE`) so
  the TUI, the headless verdict, and durable task records share one vocabulary.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- A negated status is not a completion claim. "Not production-ready" and "the
  frontend is not feature-complete" were audited as if the answer asserted the
  opposite; a negation that binds to the status word now exempts the sentence,
  while "production-ready service" remains a claim.
- An adjective-first status names its subject after the marker. "Feature-complete
  UI with mock data" was reviewed as an unnamed component even though the
  sentence names the UI; the post-marker noun is read when no subject precedes
  the status.
- "Stubs: api-gateway, cart-service, …" is a status list like "Stubs
  (health-check only): …". Every named service is a subject, so the ones the run
  never read are reviewed.
- A root-file absence is covered by a root listing. "no LICENSE file" (and "no
  README file") is a concrete claim about the repository root, but the claim
  subject kept its trailing "file", so the root-file vocabulary did not
  recognize it and a true absence was reviewed.
- A claim's scope is its own sentence. Session 324's "no LICENSE file" was
  promoted to a repository-wide claim by the word "repo" in the *next* sentence,
  and a parenthetical aside ("nested backend/.git (root repo ignores backend/)")
  was read as a scope marker. The scope window is now the claim's sentence with
  parentheticals removed, so neighbouring prose cannot widen a local claim.
- A dependency review quotes whole words. Session 322's review read
  "T API under /api/v1, …" because the 40-byte window around the mention
  started inside "REST"; the quote now widens to word boundaries, so it reads
  "REST API under /api/v1, …".
- A colon list of components followed by an em-dash explanation is still a
  list. "Stubs (health-check only): api-gateway, cart-service,
  delivery-service, notification-service — plain net/http /health + /ready"
  now names every service, so the three the run never read are reviewed
  instead of being dropped with the explanation's clause. The status label in
  the review also no longer ends in the opening parenthesis ("Stubs", not
  "Stubs (").
- A leading absence item introduces a concept list. "No JWT, RabbitMQ client
  code, gRPC server, or migrations" is now a concept-absence conclusion; a bare
  "no X" elsewhere in a sentence ("no Cache-Control", "no database") stays an
  inventory fact the bounded survey admits.
- A description of the project is not a component list. "go-ecommerce is a
  full-stack e-commerce platform, currently a work-in-progress scaffold" named
  `go-ecommerce`, `full-stack`, and `e-commerce` as review subjects — three
  coordinates no source path can satisfy. A status claim's subject now ends at
  the predicate's copula, a hyphenated token must have a component role
  (`product-service`, `api-gateway`; not a project name or a domain adjective),
  a route (`/admin`) is not a component, and every item of a colon list must be
  a component name rather than prose that happens to end in one.
- "Frontend auth is mock only (demo accounts: admin@ecommerce.com)" named `auth`
  or the email address as the review subject although a file under `src/`
  derives to the frontend. A surface noun (`frontend`, `backend`, `client`,
  `web`, `ui`, `storefront`) now owns the feature phrase it qualifies, and a
  colon inside a parenthetical no longer starts a component list.
- An implementation claim's plain verb form is now audited. "order-service also
  implements a checkout API (server-computed totals, idempotent order creation)"
  names a component and a capability; the capability list is read from the
  parenthetical as well as from a "with …" clause, and each named capability
  must appear in the observed source for that component. Reading only
  `cmd/order-service/main.go` no longer supports "idempotent order creation".
- "Auth is mock" is a status claim even without a completion adjective or a
  "mock data" noun. The mock vocabulary now includes the copula form, so the
  observed source must show a mock marker instead of only the component path.
- A list-item absence about an implementation mechanism is now a concept-absence
  conclusion: "No real JWT/auth", "no RabbitMQ client code", "no gRPC server
  wired up". A bare "no Cache-Control" or "no database" is an inventory fact a
  bounded survey demonstrated and remains admissible.
- A dependency-strength review says what the run did observe ("only a
  declaration", "only an initialized client", "no declaration, import,
  initialization, or source use") instead of printing the internal
  `NOT_OBSERVED` label.
- A status word's subject is read from the text before it. A colon after a
  status word introduces either a component list ("Fully implemented:
  product-service, order-service") or an explanation of the status ("It is an
  in-progress scaffold: the order-service now implements checkout, …"). Only
  the list form names subjects, so the explanation's verbs and adjectives are no
  longer reported as components ("checkout", "in-progress") in a review that no
  source path can satisfy.
- A test-absence review now names the contradiction it already holds: when an
  observed structure snapshot reported test files, "No Go tests exist" is
  answered with that count ("the observed inventory already reports 5 test
  file(s)") instead of asking for evidence the run already has. Without a count
  the general absence reason is unchanged.
- A kebab adjective is no longer extracted as a component subject. Session 307's
  "role-protected admin console" produced the review subject "role-protected",
  so the model was told to read a component no path can match; qualifier
  suffixes (`-protected`, `-based`, `-driven`, `-ready`, …) are skipped and the
  qualified noun is named instead.
- Root-scoped absence claims ("No README at repo root") are no longer promoted
  to repository-wide claims by the word "repo" inside "repo root". A complete
  root listing covers them; the repository-wide form still requires coverage
  that can establish it, so an unrelated mention of the root does not weaken a
  real global claim.
- `glob` expands `{ts,tsx}` alternation instead of treating the pattern as a
  literal. A shell-style pattern previously matched nothing and reported "no
  files matched", which reads as an empty tree and sends the model into a
  retry loop; expansion is bounded and nested groups are supported.
- A survey answer that bounds its negatives to what it inspected is no longer
  reviewed as a repository-wide absence claim. "No tests detected in inspected
  scope (test inventory not queried)" completes; "the project has no tests"
  still needs coverage. The bounded-scope and non-observation forms are
  recognised as claims, contractions are normalised, and the repository-wide
  veto now outranks the literal marker list instead of being bypassed by it.
- `structure` overview no longer reports declaration totals it never observed.
  Navigation counts (`symbols`, `references`, `calls`, `tests`) render
  `0 (source not parsed)` before parsing and `unobservable (no adapter)` when no
  adapter can parse the inventoried sources; `test_files` stays a number
  because it is classified from paths at inventory time. Previously a Go-only
  build over a TypeScript project printed `tests: 0 (test_files: 0)`, which an
  answer read as "the project has no tests" — an absence the inventory cannot
  establish, and a `needs_review` on an otherwise grounded survey.
- A structural snapshot no longer reports `PARTIAL` when no adapter in this
  build can parse its sources. The verdict is `UNSUPPORTED` with the decisive
  limitation (`no adapter for .ts, .tsx; 0 of 5 source files parsed`), and the
  header names the compiled `adapters:` so a symbol-free result is attributable
  to the code or to the build variant.
- A truncated `structure` result now names the slice it cut and the total it
  refers to (`result: TRUNCATED (files 10 of 14)`), and the overview exposes the
  same counts as `bounds`. Previously a 14-file repository reported
  `result: TRUNCATED` with `result_reason: file_limit` while the rendered text
  showed the complete file count and no file list, so the model could not tell
  what was cut and issued a redundant inventory query.
- `structure` overview applies its entrypoint bound to the merged entrypoint
  list, reports `entrypoints:` from that list instead of the symbol-only
  snapshot count, and no longer prints a slice as cut when a view displayed more
  entries than the snapshot counted.
- A semantic migration target is no longer read as a file path. `Target` now
  carries explicit `technology`, `repository`, `command`, and `resource` kinds
  alongside `path`/`symbol`/`package`, and `IntentContract.MutationScope` states
  whether a persistent change is bounded to named files/directories or the whole
  workspace. "Convert this project to Next.js" therefore produces a technology
  objective with workspace scope instead of a target named `Next.js`; completion
  no longer requires a changed path to contain the technology name.
- Shell mutations now carry provenance. The recovery edit journal exposes the
  workspace diff it already captured, and completion classifies each change as
  `EXPECTED`, `UNEXPECTED`, `UNATTRIBUTED`, or `OUTSIDE_WORKSPACE` from the run's
  journal, a tool's own `AffectedPaths`, or the security scope. A shell mutation
  whose command text names no paths is attributed to the current task instead of
  `<unattributed>`; with no journal evidence it still requires review. A
  deterministically named persistent write outside the workspace (and outside
  the temporary execution area) is refused before the process starts.
- An approved widening transition now runs the objective it approved. The handoff
  records the approving request's objective (`Handoff.ApprovedObjective`), the
  turn gate attaches only that objective, and `Controller.Begin` re-scopes the
  task's completion contract to it while keeping identity, carried context, and
  observed evidence. Previously ASK → BUILD ran the task's previous
  informational contract, so the BUILD turn was shaped as a read-only
  investigation: no write or command capability was offered, the model reported
  that it could not edit, and an execution request came back as a manual
  implementation plan.
- A capability the task surface withholds is now classified as
  `tool_capability_unavailable` instead of an unclassified candidate rejection,
  so a withheld proposal is diagnosable without parsing prose.
- A reasoning-only assistant turn is no longer replayed as conversation
  content. The retried empty answer stayed in the run's turns, and every host
  rebuilt its next request from them; the resulting assistant message had no
  sendable block and providers rejected it (`messages[13].content`, a text part
  with no `text`). `agent.ConversationMessages` is now the single projection for
  live history, persistence, and session replay, and `session.Replay` skips a
  stored display-only assistant row instead of failing the resume.
- The canonical message contract is enforced before any transport serializes a
  request (`ai.ValidateMessages` at `Registry.StreamFn` and in the agent loop,
  with per-message provenance). An empty text part, an assistant turn with only
  reasoning, or a tool call without id/name is reported as
  `agent.ErrInvalidProviderContext` with the message index, role, provenance,
  and issue kind, instead of reaching a provider as `{"type":"text"}`.
  Serializers no longer fabricate empty text parts: an empty tool result is the
  empty string, and a call-only assistant turn omits content.
- `/commit` no longer fails with "the COMMIT model ran out of output budget"
  for a reasoning-by-default model whose role effort is `off`. Omitting the
  effort selected the provider default and spent the whole completion on
  hidden reasoning; the role now sends the lowest published effort when the
  model cannot be disabled, and the single truncation retry raises the
  completion budget instead of repeating the same cap.
- A reused or refused tool outcome now publishes its start/finish pair in its
  own turn. A stale read that had actually run earlier can no longer be
  replayed after the final answer by the host's post-run fallback, which now
  publishes per completed turn.
- A substantive answer that shares one assistant message with a batch that
  cannot add evidence—every call is withheld by the task stage or repeats an
  observation already current in the run—is now the agent loop's terminal
  transition. Those continuation calls are dropped before dispatch, so a
  finished answer is no longer followed by refusal or reuse cards. A new
  offered capability keeps the normal path because the text may be narration
  before real work; a message that only announces an action keeps the bounded
  recovery, and policy-sensitive proposals remain visible.
- An invalid tool invocation no longer poisons capability health or blocks a
  recoverable task. Argument, selector, unknown-tool, unsupported-operation,
  authority, budget, and stale-evidence failures are request-level: the
  identical request is refused once with schema-grounded correction, a corrected
  request remains eligible, and only genuine capability failures enter provider
  health. A failed structural provider is reconciled against independent
  authorized providers (README, manifests, listings, source reads), a successful
  overview survives a later targeted failure, and completion only excuses a
  pending provider failure when the evidence contract is actually satisfied.
  This closes the session-224 failure mode where `structure backend` was
  reported as a `remote_tool_error` and blocked the project analysis.
- A project-analysis request that opens with an ambiguous read verb and adds a
  later explicit read clause (`check this project and analyze what this project
  is about?`) now carries a strong READ signal and reaches the ASK authority
  boundary instead of silently staying in BUILD.
- An investigative opener followed by an explanatory clause (`investigate this
  project and analyze what this project is about?`) now remains a strong
  INVESTIGATE request. The explanatory clause describes the investigation's
  deliverable instead of contesting it into an ambiguous READ, so an automatic
  BUILD session hands the turn to FUZZ before the model runs. `trace` and
  `explore`, and causal/relational inquiry such as `find why`, `find where`, and
  `analyze how`, are investigation signals; `analyze what` and other pure
  explanations remain READ. A leading investigation followed by a change
  ("investigate and fix the checkout failure") starts in FUZZ and hands off to
  BUILD after evidence exists.
- An automatic one-shot handoff now updates the session's persisted workspace
  and model snapshot. A turn that ran under FUZZ is no longer listed or resumed
  as BUILD because only the in-memory session recorded the move.
- A truncated metadata overview's `tests: 0` is no longer treated as proof that
  no tests exist. Only a complete, unscoped structural test inventory (or the
  narrow complete Go scan) can support a test-file absence claim, and the
  state block reports a partial inventory as `absence unproven`.
- A configuration-derived runtime claim is no longer promoted by a
  Makefile/Compose/README observation. The runtime state block reports
  `implementation=NOT_OBSERVED` and `runtime=NOT_OBSERVED`, and the completion
  audit still rejects an active behavior claim without source or runtime
  evidence.
- An implementation-status claim ("fully implemented", "stubs (health checks
  only)", "scaffolded") can no longer be supported by a README, manifest,
  Compose file, directory listing, or structural inventory. The answer audit
  requires a source observation for each named component and names the missing
  component in the review reason; reading one component does not support a
  claim about another.
- A behavior claim that names a port must be supported by a source observation
  containing that same port or by a live runtime address on that port. Reading
  one service's listener no longer supports a claim about a different service's
  port.
- Structural inventory no longer loses a nested repository to the enclosing
  repository's `.gitignore`. A root rule such as `backend/` no longer reports
  `go: 0` when `backend/` is a nested Go project; the boundary is included,
  disclosed, and its tests remain discoverable.
- A malformed call can no longer downgrade a proof the runtime already holds.
  A schema violation never executed, so it is neither work nor an observation
  about the project: completion ignores it for pending failures and outstanding
  work, and a late malformed continuation after a successful runtime
  verification still reports the objective as proven.
- A complete evidence lifecycle is an answer-only surface. The projection now
  marks `StageComplete` as answer-eligible in addition to withdrawing every
  tool, so a continuation call cannot be dispatched once the objective's
  evidence is complete even if a future narrowing leaves a capability behind.
- `verify` accepts the equivalent argument shapes models routinely emit instead
  of spending a turn on a harness contract error: a single literal for
  `checks[].contains` is the same assertion as a one-element list, and a
  service `cwd` may be an absolute path inside the workspace (an absolute path
  outside it is still refused as an escape).
- The recap attributes the outcome to the observation that proved it. A live
  runtime is narrated as "Ran <service> and verified <url> answered", not as
  the environment probes that ran while the model oriented itself; a sentence
  announcing an observation still to come is no longer quoted as a finding.
- Running the project is no longer reported `PROVEN` by a command that merely
  finished. `run this project`, `run it`, `run the app`, `start the dev
  server`, and package-manager `start`/`dev` scripts are runtime execution
  contracts: completion requires a live runtime observation (service reached
  readiness, a check passed while it was alive, and it stayed up). An
  environment probe such as `node -v && npm -v` leaves the task active with the
  runtime gap named instead of closing the tool surface, and an older
  checkpoint whose command-only proof supported a false `PROVEN` now reports
  `COMPLETED_UNPROVEN`.
- `run it` after a runtime or execution task is an execution follow-up, not a
  verification. It continues an open task instead of aborting with an objective
  conflict, and a finished task no longer answers “already proven” instead of
  running again. `is it running?` remains a verification question.
- Service requests now route to execution instead of ASK. `use npx live-server
  test this project`, `serve this project and verify it`, and `start the
  development server and check the page` are execution contracts, and a bare
  “test this project” accepts behavioural HTTP/browser evidence rather than
  requiring a code-test check.
- Execution protocol failures are classified at the stage they occurred:
  `NO_MODEL_OUTPUT`, `EXECUTION_INTENT_WITHOUT_TOOL`, and
  `TOOL_NORMALIZATION_FAILED`. Each gets at most one bounded recovery request;
  prose is never executed, malformed syntax is never dispatched, and a second
  failure ends in a review verdict rather than a retry loop.
- Stale checkpoints no longer present a contradictory runtime state. A
  non-terminal task drops an impossible completion proof, and an older
  informational projection of an explicit service-execution objective is
  re-derived from the same user text before the resumed turn is routed.
- Background jobs are no longer orphaned: session shutdown terminates every
  running job's process group, while normal turns still leave detached jobs
  available to `wait`.

## [v0.1.1] - 2026-11-12

### Added

- Unified investigation orchestration: `intelligence/investigate` executes the
  planner's plan as a closed loop (`PLAN → EXECUTE ONE STEP → OBSERVE →
  CORRELATE → REASSESS`). One shared evidence engine receives every provider's
  records, one meter bounds LSP/DAP requests, and each run reports selected and
  skipped providers with reasons, observed confidence/coverage, contradictions,
  and the stop reason. Provider adapters cover structural analysis, the shared
  Okapi BM25F workspace, live LSP declarations/references/call hierarchy, and an
  already-authorized stopped debug session. `planner.Reassess` never re-selects
  an executed provider and only reports "no provider" when the target is
  genuinely unmet. The new `investigate` tool is the model-facing entrypoint and
  returns bounded facts instead of raw payloads. Composition shares one
  retrieval workspace between `retrieve` and `investigate`, and starts `gopls`
  lazily when installed. `bench/intelligence` measures retrieval cold/warm/query
  cost and adaptive provider selection at 100–50,000 synthetic files.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Runtime DAP transport: added the dial-client mode Delve requires
  (`dlv dap --client-addr={addr}`). The launch request is sent without blocking,
  so adapters that answer launch only after `configurationDone` no longer
  deadlock the handshake. A real fixture reaches initialize + launch; the
  integration test skips on machines where developer mode is disabled and
  debugserver cannot run the debuggee.
- Retrieval benchmark: query-only cost is now measured separately from
  reconciliation (23 ms vs 225 ms at 20,000 documents). No BM25F change was
  made because the profile did not justify one.
- Retrieval warm load: persisted documents are decoded from a columnar
  envelope and posting lists are sorted once per load instead of once per
  document. Measured on the synthetic benchmark: 20,000 documents 12.3 s → 353
  ms; 50,000 files 13.4 s → 554 ms. The old per-document sort was quadratic in
  the number of documents sharing a term.

- Automatic appearance: `internal/tui/design` is now the single token source for
  a Dark and a Light palette, and `theme` is stored as a preference — `auto`,
  `dark`, or `light` — resolved once at startup. `auto` follows the host
  appearance on macOS, Linux, and Windows behind a bounded poll with a dark
  fallback, so a light terminal is legible without per-view overrides.
  `/theme` switches the appearance in place.
- Inline composer hints: the binding suggestion is painted at the input origin
  ahead of the caret while the composer is empty, so the prompt reads as
  embedded instead of displaced. Hints are grouped by interaction (onboarding,
  ASK, BUILD, FUZZ) and advance within the active group on submit and on
  authority change; the first keystroke replaces the hint without touching the
  buffer. The quickstart command grid and its per-project random tip are
  removed in favour of one framed panel with a static tip.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Split-pane task visibility: on narrow and medium terminals the task area is
  now pinned below the title bar for the whole open task instead of collapsing
  to a single row and releasing when the last todo is marked done. It renders
  the bounded projection block and a spacer, so scrolling moves only the
  transcript below it. The rail now closes on the terminal task transition,
  matching the wide sidebar, rather than on the last completed todo.
- Interrupted BUILD continuation: a resumed task now derives its execution
  stage from durable evidence, so a change applied before the interruption
  stays in post-change verification. The task briefing carries a resume
  directive naming the last observed change, the pending check, and the rule
  against re-planning or repeating completed discovery.
- Runaway continuation: the control plane now stops a run after
  `MaxConsecutiveNoProgress` completed turns that do not change the task
  boundary. During verification only a change or a check counts; elsewhere new
  evidence, a stage/requirement change, or an explicit blocker counts. The
  stop is reported as `NEEDS_REVIEW` with its semantic reason, not as a
  model-turn limit. The model-turn cap remains the last-resort resource bound.
- BUILD implementation continuity: after a change is applied but not yet
  verified, a refinement prompt such as “I want to use green and black” now
  inherits the open mutation contract instead of being rebuilt as a new
  informational task. The task identity, change evidence, and write surface
  continue under BUILD, and the refinement still owes the same post-change
  verification. Explicit mutation prompts keep BUILD and the write surface as
  new objectives. Read questions, investigation requests, and explicit
  no-mutation limits remain new objectives; a no-mutation request that also
  asks to understand offers the ASK boundary.
- Rework follow-ups: `redesign`, `rework`, `revamp`, `restyle`, `redo`,
  `overhaul`, `modernize`, `redraw`, `reimplement`, and `rearchitect` are
  repository-change heads. After a design turn, “redesign it” now derives a
  mutation contract in BUILD, offers the write surface, and cannot be proven
  from another plan or a recorded change artifact without an observed change
  and a later check.
- Task plan isolation: a new task starts with an empty session todo plan. The
  previous task keeps its todo snapshot in its archive, but its completed items
  no longer appear as the new task's progress or get imported into its
  checkpoint.
- Resumed investigation tasks: repeating a task's own objective no longer
  bypasses workspace prediction. A BUILD task handed back with a strong
  investigation request now moves to FUZZ instead of staying in BUILD until a
  new session is started.
- FUZZ scratch execution: a shell redirect to an absolute path outside the
  workspace is execution, not a repository mutation. Starting a local server
  that logs to a temporary file is no longer refused by semantic admission.
- Refused-proposal recovery: a model that stops with no visible text immediately
  after a refusal-only turn now gets one answer-only request from the evidence
  already gathered, rather than ending the task with an empty final message.
- Answer-only silence: when the already-closed answer surface returns only
  reasoning, the loop makes one bounded answer-only retry, with a
  runtime-authored request that no tool is available, instead of ending the run
  with an empty final assistant message after a completed investigation.
- Investigation evidence retention: trimming the durable evidence state now
  evicts transient command diagnostics before content-bearing file reads and
  directory listings. A long FUZZ run no longer loses the observations that
  satisfy `repository_overview` and `repository_survey`, which previously kept
  the answer boundary closed and the investigation reported as insufficient.
- LongCat serialized tool calls: `<longcat_tool_call>` envelopes in assistant
  text are now normalized at the provider boundary in both the JSON and
  key/value spellings. Previously the raw protocol reached the transcript as
  prose and the proposed calls were never authorized or executed.

### Changed

- Composer footer hierarchy: while a turn runs, the measured timer and session
  telemetry now hold the left edge and the queue/cancel/scroll keys pin to the
  right edge in the faint tier. Joined into one sentence, the keys trailed the
  metrics and read as more telemetry, so the footer competed with the
  transcript and left the right half of the row empty.

## [v0.1.0] - 2026-11-09

### Added

- Unified investigation orchestration: `intelligence/investigate` executes the
  planner's plan as a closed loop (`PLAN → EXECUTE ONE STEP → OBSERVE →
  CORRELATE → REASSESS`). One shared evidence engine receives every provider's
  records, one meter bounds LSP/DAP requests, and each run reports selected and
  skipped providers with reasons, observed confidence/coverage, contradictions,
  and the stop reason. Provider adapters cover structural analysis, the shared
  Okapi BM25F workspace, live LSP declarations/references/call hierarchy, and an
  already-authorized stopped debug session. `planner.Reassess` never re-selects
  an executed provider and only reports "no provider" when the target is
  genuinely unmet. The new `investigate` tool is the model-facing entrypoint and
  returns bounded facts instead of raw payloads. Composition shares one
  retrieval workspace between `retrieve` and `investigate`, and starts `gopls`
  lazily when installed. `bench/intelligence` measures retrieval cold/warm/query
  cost and adaptive provider selection at 100–50,000 synthetic files.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Runtime DAP transport: added the dial-client mode Delve requires
  (`dlv dap --client-addr={addr}`). The launch request is sent without blocking,
  so adapters that answer launch only after `configurationDone` no longer
  deadlock the handshake. A real fixture reaches initialize + launch; the
  integration test skips on machines where developer mode is disabled and
  debugserver cannot run the debuggee.
- Retrieval benchmark: query-only cost is now measured separately from
  reconciliation (23 ms vs 225 ms at 20,000 documents). No BM25F change was
  made because the profile did not justify one.
- Retrieval warm load: persisted documents are decoded from a columnar
  envelope and posting lists are sorted once per load instead of once per
  document. Measured on the synthetic benchmark: 20,000 documents 12.3 s → 353
  ms; 50,000 files 13.4 s → 554 ms. The old per-document sort was quadratic in
  the number of documents sharing a term.

- Adaptive execution experience: `internal/experience` extracts deterministic
  incidents from completed turns, derives bounded lessons and candidate path
  preferences, and applies only promoted experience. The projector may reorder
  already-offered tools and append bounded advisory hints; authority, evidence,
  completion, budgets, and task state are unchanged. `/experience` inspects or
  retires records, and `<project>/.ohgo/experience.json` is a versioned,
  bounded, cold-start-safe store.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Transcript markdown fences and wrapping: an indented fence under a list item
  stays a code block, wrapped bullet continuations are joined before wrapping,
  and an ordered marker is budgeted by its real width. A long continuation
  previously bypassed the wrap pass, reached the terminal as one oversized
  row, and was truncated at the right edge; nested examples also printed their
  fence delimiters literally instead of rendering as code.

## [v0.0.9] - 2026-11-08

### Added

- Unified investigation orchestration: `intelligence/investigate` executes the
  planner's plan as a closed loop (`PLAN → EXECUTE ONE STEP → OBSERVE →
  CORRELATE → REASSESS`). One shared evidence engine receives every provider's
  records, one meter bounds LSP/DAP requests, and each run reports selected and
  skipped providers with reasons, observed confidence/coverage, contradictions,
  and the stop reason. Provider adapters cover structural analysis, the shared
  Okapi BM25F workspace, live LSP declarations/references/call hierarchy, and an
  already-authorized stopped debug session. `planner.Reassess` never re-selects
  an executed provider and only reports "no provider" when the target is
  genuinely unmet. The new `investigate` tool is the model-facing entrypoint and
  returns bounded facts instead of raw payloads. Composition shares one
  retrieval workspace between `retrieve` and `investigate`, and starts `gopls`
  lazily when installed. `bench/intelligence` measures retrieval cold/warm/query
  cost and adaptive provider selection at 100–50,000 synthetic files.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Runtime DAP transport: added the dial-client mode Delve requires
  (`dlv dap --client-addr={addr}`). The launch request is sent without blocking,
  so adapters that answer launch only after `configurationDone` no longer
  deadlock the handshake. A real fixture reaches initialize + launch; the
  integration test skips on machines where developer mode is disabled and
  debugserver cannot run the debuggee.
- Retrieval benchmark: query-only cost is now measured separately from
  reconciliation (23 ms vs 225 ms at 20,000 documents). No BM25F change was
  made because the profile did not justify one.
- Retrieval warm load: persisted documents are decoded from a columnar
  envelope and posting lists are sorted once per load instead of once per
  document. Measured on the synthetic benchmark: 20,000 documents 12.3 s → 353
  ms; 50,000 files 13.4 s → 554 ms. The old per-document sort was quadratic in
  the number of documents sharing a term.

- Hybrid master-prompt offloading: prompts with at least 50 lines or 4000 runes
  are written to `<project>/.ohgo/scratch/prompt_<session>_<timestamp>.md` and
  their bytes are injected directly into the model payload. A durable history
  copy is written first, so Up/Down and Ctrl+P/N still recall the full prompt
  after scratch is removed. Scratch is cleaned on session close/switch, on
  SIGINT/SIGTERM/SIGHUP, and by a 24-hour startup sweep.
- Session protection: `t` in the Session Manager toggles a durable `Protected`
  tag, shown as a star in the status column and as `Protected · yes/no` in the
  details pane. Tagged sessions are never removed by automatic pruning while
  explicit deletion still works.
- Retention controls: `/settings` gains a CLEANUP section with auto-prune,
  keep-recent count, and a manual-clean action. The new `ohgo clean` command
  performs the same protected-aware pruning from the shell.
- Deterministic prompt optimization: `internal/promptopt` compresses oversized
  scratch prompts and sanitizes local session titles without a model call or a
  third-party dependency. Compression removes greetings, politeness, and
  markdown decoration while preserving fenced code, inline code, paths, and
  identifiers; local titles drop conversational noise, respect hard word/rune
  bounds at word boundaries, and never end on a dangling article or preposition.
- Local-first session titling: every session title is derived synchronously from
  the submitted prompt by `promptopt.SanitizeTitle` before any provider request.
  The background ASK-model titler, its timeout and backfill workers, and the
  "generating title…" placeholder are removed. Legacy untitled sessions are
  labeled locally when the Session Manager opens, so titles appear instantly
  with zero token cost.

## [v0.0.8] - 2026-11-05

### Added

- Unified investigation orchestration: `intelligence/investigate` executes the
  planner's plan as a closed loop (`PLAN → EXECUTE ONE STEP → OBSERVE →
  CORRELATE → REASSESS`). One shared evidence engine receives every provider's
  records, one meter bounds LSP/DAP requests, and each run reports selected and
  skipped providers with reasons, observed confidence/coverage, contradictions,
  and the stop reason. Provider adapters cover structural analysis, the shared
  Okapi BM25F workspace, live LSP declarations/references/call hierarchy, and an
  already-authorized stopped debug session. `planner.Reassess` never re-selects
  an executed provider and only reports "no provider" when the target is
  genuinely unmet. The new `investigate` tool is the model-facing entrypoint and
  returns bounded facts instead of raw payloads. Composition shares one
  retrieval workspace between `retrieve` and `investigate`, and starts `gopls`
  lazily when installed. `bench/intelligence` measures retrieval cold/warm/query
  cost and adaptive provider selection at 100–50,000 synthetic files.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Runtime DAP transport: added the dial-client mode Delve requires
  (`dlv dap --client-addr={addr}`). The launch request is sent without blocking,
  so adapters that answer launch only after `configurationDone` no longer
  deadlock the handshake. A real fixture reaches initialize + launch; the
  integration test skips on machines where developer mode is disabled and
  debugserver cannot run the debuggee.
- Retrieval benchmark: query-only cost is now measured separately from
  reconciliation (23 ms vs 225 ms at 20,000 documents). No BM25F change was
  made because the profile did not justify one.
- Retrieval warm load: persisted documents are decoded from a columnar
  envelope and posting lists are sorted once per load instead of once per
  document. Measured on the synthetic benchmark: 20,000 documents 12.3 s → 353
  ms; 50,000 files 13.4 s → 554 ms. The old per-document sort was quadratic in
  the number of documents sharing a term.

- Provider tool-call normalization: assistant text that carries a serialized
  `<invoke>` or `<tool_call>` envelope becomes a canonical tool call before the
  agent loop or transcript sees it. Every provider stream is normalized, native
  calls pass through unchanged, and malformed, incomplete, or oversized
  envelopes stay visible as ordinary text instead of being fabricated or
  silently dropped.
- Contextual task rail: a responsive right-hand rail shows the active task, its
  open todos, active integrations, and task insights only while an execution
  request has open todos. Idle, question-only, and completed or cancelled tasks
  keep the full-width transcript; a sticky row keeps the task anchored when the
  rail does not fit, and every section is row-bounded for steady frame cost.
- `/settings` preferences: the new preferences surface toggles the task rail in
  place and persists it as `taskRail` in `settings.json`, defaulting to enabled.
  It participates in the shared modal, keyboard, wheel, overlay, composer, and
  welcome ownership rules.
- Syntax-highlighted diffs: approvals and expanded tool blocks render tinted
  additions and removals so a mutation can be reviewed without leaving the
  transcript.
- Live reasoning and activity: throttled Braille spinners mark responding and
  live-reasoning phases, and one live activity row carries a measured duration
  plus streaming tool output.

### Changed

- Transcript presentation: tool runs stay contiguous across streamed text,
  markdown paragraph breaks survive, reasoning collapses behind a toggle, paths
  and URLs middle-truncate, and filesystem errors reduce to one-line summaries.
  Reasoning and tool identity survive session resume, and the recap footer comes
  from observed evidence and the answer's finding rather than the tool list.
- Evidence and grounding: pruned, truncated, or timed-out scans are incomplete
  evidence rather than proof of absence; glob output names gitignore-skipped
  paths, passive search failures are detected, and implementation language is
  derived from nested manifests the run actually read.
- Task closure and final answers: an answer-only surface withdraws every tool,
  unproductive turns are bounded, and a failure ledger with provenance
  attribution keeps the final answer truthful. A blocked task is reported as
  review rather than success.
- Provider stream ordering: OpenAI and Ollama keep text emitted after a native
  tool call in its logical position instead of merging it into the trailing
  block.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Closed-surface answers: post-answer tool calls are dropped instead of
  appearing as refusal cards, while policy refusals remain visible in the
  transcript and session.
- Informational completion: deferred-plan narration ("I will …") no longer
  completes an informational objective; the run needs an answer.
- File-count claims: exclusive counts are checked against the files the run
  actually observed.
- Tool-call leakage: serialized calls inside assistant prose no longer leak into
  visible content or bypass execution; diagnostics name malformed or incomplete
  envelopes rather than guessing.
- Session concurrency: session startup and sequence allocation are hardened for
  concurrent writers.

## [v0.0.6] - 2026-11-03

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- A quit now cancels an in-flight background update check: the observer is bound
  to the TUI program or plain-REPL lifetime, so leaving ohgo stops the request
  instead of leaving it running behind a surface that no longer exists.
- The background check and `/update` now share one update service: discovery and
  installation read and write the same cache, so a hint and an explicit update
  cannot disagree about which release is current.
- A cancelled update check is no longer persisted: quitting during a check no
  longer records a failed attempt that suppressed the next eligible check for a
  TTL.

## [v0.0.5] - 2026-11-03

### Added

- Unified investigation orchestration: `intelligence/investigate` executes the
  planner's plan as a closed loop (`PLAN → EXECUTE ONE STEP → OBSERVE →
  CORRELATE → REASSESS`). One shared evidence engine receives every provider's
  records, one meter bounds LSP/DAP requests, and each run reports selected and
  skipped providers with reasons, observed confidence/coverage, contradictions,
  and the stop reason. Provider adapters cover structural analysis, the shared
  Okapi BM25F workspace, live LSP declarations/references/call hierarchy, and an
  already-authorized stopped debug session. `planner.Reassess` never re-selects
  an executed provider and only reports "no provider" when the target is
  genuinely unmet. The new `investigate` tool is the model-facing entrypoint and
  returns bounded facts instead of raw payloads. Composition shares one
  retrieval workspace between `retrieve` and `investigate`, and starts `gopls`
  lazily when installed. `bench/intelligence` measures retrieval cold/warm/query
  cost and adaptive provider selection at 100–50,000 synthetic files.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Runtime DAP transport: added the dial-client mode Delve requires
  (`dlv dap --client-addr={addr}`). The launch request is sent without blocking,
  so adapters that answer launch only after `configurationDone` no longer
  deadlock the handshake. A real fixture reaches initialize + launch; the
  integration test skips on machines where developer mode is disabled and
  debugserver cannot run the debuggee.
- Retrieval benchmark: query-only cost is now measured separately from
  reconciliation (23 ms vs 225 ms at 20,000 documents). No BM25F change was
  made because the profile did not justify one.
- Retrieval warm load: persisted documents are decoded from a columnar
  envelope and posting lists are sorted once per load instead of once per
  document. Measured on the synthetic benchmark: 20,000 documents 12.3 s → 353
  ms; 50,000 files 13.4 s → 554 ms. The old per-document sort was quadratic in
  the number of documents sharing a term.

- Task continuity Phase 1: the durable task now owns structured, role-independent
  context (verified facts, hypotheses, evidence references, questions) and
  isolated ASK/FUZZ/BUILD execution contexts in `progress.json`. Context is
  assembled deterministically for the active role with existing character and
  token bounds; it survives restart, session continuation, and task resume, and
  it never grants authority. Model assertions remain hypotheses until current
  evidence confirms them, and contradictory evidence is retained without
  overwriting facts.
- Task continuity runtime population: material tool observations are folded into
  task evidence references at the turn boundary, successful checks become
  evidence-backed facts, and ASK/FUZZ/BUILD role contexts carry their own
  observed progress. A role change on the same objective keeps the task and its
  contexts instead of detaching it. Semantic hypotheses, questions, reasoning,
  and strategy remain host writes because the runtime has no trustworthy signal
  for them.

- Task continuity Phase 2: a widening role transition is now a controlled
  handoff. `workspace.ProposeHandoff` asks for the authority the request needs;
  the human approves through the existing in-chat transition decision; the
  existing `SwitchWorkspace` seam performs the only authority move. The task
  records a bounded handoff (roles, objective, truthfully measured workspace
  state, and references to the shared facts, hypotheses, questions, evidence,
  and artifacts) in `progress.json`. Applied handoffs keep one task identity
  and all role contexts in both directions; rejected, failed, and interrupted
  handoffs never change the recorded role. A restart reconciles an approved
  handoff against the authority that was actually restored: a matching target is
  recorded as applied without a second switch or a resumed turn, a matching
  source is reported as not applied, and any third role is reported as a
  recovery discrepancy without rewriting the recorded role. A transition's
  source is the live authority, so recovered stale task metadata cannot block a
  valid narrowing, and a checkpoint recovered without `task.md` reconstructs the
  objective from the contract so its handoff stays valid and writable.

- Task continuity Phase 3: progression, lineage, recovery, and evidence-backed
  completion. `progress.json` now carries a bounded timeline of meaningful task
  events (creation, checkpoints, findings, evidence and hypothesis
  dispositions, handoffs, verification, detach/resume, completion, failure)
  that references authoritative records instead of copying payloads, plus an
  evidence proof for COMPLETED tasks. `Task.ObjectiveState` distinguishes
  `ACTIVE`, `INTERRUPTED`, `NEEDS_REVIEW`, `BLOCKED`, `PROVEN`,
  `COMPLETED_UNPROVEN`, and `CANCELLED`. Completion is explicit per contract kind:
  an informational objective needs an answer, an execution objective needs a
  projected successful execution (an answer alone is refused), and a mutation
  objective needs an observed change plus a verification that followed it. A
  proof that is invalidated, superseded, evicted, or materially contradicted
  downgrades to `COMPLETED_UNPROVEN` without rewriting the lifecycle record.
  Load reports whether recovery was intact, reconstructed with named missing
  information, in need of a human decision, or blocked; detached archives carry
  the same classification and corrupt archive files are reported instead of
  silently skipped. `/task status`, `/task show`, `/task timeline`, and
  `/task lineage` expose the same read-only facts through the existing
  interaction surface.

### Changed

- `progress.json` is now schema version 3. The bump is a downgrade barrier, not
  a shape change: a newer binary still reads version 1 and 2 checkpoints, while
  an older binary refuses version 3 instead of silently rewriting it without
  the timeline and completion proof it cannot parse. The projection is written
  before the checkpoint, and the checkpoint write is the commit point.
- The task timeline elides observation events before lifecycle history and
  counts dropped events from the retained sequence numbers rather than assuming
  the first retained event is the creation event. Repeated pause and review
  boundaries are idempotent, and task-context mutations use the injected clock.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- A failed completion checkpoint can no longer be published as
  `COMPLETED`/`PROVEN`: the controller restores the prior task and the TUI
  refuses to surface an uncommitted completion. The same task stays resumable.
- A successful command is projected as an observation, so an execution
  objective can be backed by real execution evidence rather than only by a
  final answer. The durable boundary also carries a check's reported scope and
  refuses a verification that does not cover the contract's declared kind and
  scope.
- Recovery no longer reports `INTACT` after dropping or repairing a completion
  proof, archive sanitization reports its repairs, and resuming an archive
  preserves that classification.
- A contradiction now downgrades `PROVEN` when it targets a claim the proof
  depends on, and leaves an unrelated proof intact.
- Task context selection now uses the fixed budget with relevance ordering
  instead of recency-only caps: older verified facts survive, the active role's
  section is reserved, stale evidence cannot displace current evidence, and an
  overfull section reports how many items it omitted.
- Task-context repair now deduplicates role contexts across the whole
  collection, clears dangling supersession pointers, rewrites invalidated
  confirmations, and refuses to hand back a context that would make every later
  checkpoint fail validation.
- A dedup key can no longer silently reuse an earlier record for a different
  observation, and a fact confirmed from a hypothesis records the confirming
  role while the hypothesis keeps the proposing role.

## [v0.0.4] - 2026-11-02

### Added

- Unified investigation orchestration: `intelligence/investigate` executes the
  planner's plan as a closed loop (`PLAN → EXECUTE ONE STEP → OBSERVE →
  CORRELATE → REASSESS`). One shared evidence engine receives every provider's
  records, one meter bounds LSP/DAP requests, and each run reports selected and
  skipped providers with reasons, observed confidence/coverage, contradictions,
  and the stop reason. Provider adapters cover structural analysis, the shared
  Okapi BM25F workspace, live LSP declarations/references/call hierarchy, and an
  already-authorized stopped debug session. `planner.Reassess` never re-selects
  an executed provider and only reports "no provider" when the target is
  genuinely unmet. The new `investigate` tool is the model-facing entrypoint and
  returns bounded facts instead of raw payloads. Composition shares one
  retrieval workspace between `retrieve` and `investigate`, and starts `gopls`
  lazily when installed. `bench/intelligence` measures retrieval cold/warm/query
  cost and adaptive provider selection at 100–50,000 synthetic files.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Runtime DAP transport: added the dial-client mode Delve requires
  (`dlv dap --client-addr={addr}`). The launch request is sent without blocking,
  so adapters that answer launch only after `configurationDone` no longer
  deadlock the handshake. A real fixture reaches initialize + launch; the
  integration test skips on machines where developer mode is disabled and
  debugserver cannot run the debuggee.
- Retrieval benchmark: query-only cost is now measured separately from
  reconciliation (23 ms vs 225 ms at 20,000 documents). No BM25F change was
  made because the profile did not justify one.
- Retrieval warm load: persisted documents are decoded from a columnar
  envelope and posting lists are sorted once per load instead of once per
  document. Measured on the synthetic benchmark: 20,000 documents 12.3 s → 353
  ms; 50,000 files 13.4 s → 554 ms. The old per-document sort was quadratic in
  the number of documents sharing a term.

- `space` in the full-screen transcript returns to the live edge when the
  composer is idle and the view is scrolled up, so a reader inspecting earlier
  activity can jump back to the latest line with one key. The scrolled-up marker
  advertises it, and a non-empty draft keeps space literal.
- One-line install: `curl -fsSL https://raw.githubusercontent.com/PizenLabs/ohgo/main/install.sh | sh`
  resolves the latest stable release (or a pinned `OHGO_VERSION`), verifies
  the tarball against the published `sha256sums.txt`, smoke-tests the binary,
  and installs into `$HOME/.local/bin` by default. A mismatched checksum or
  version leaves an existing installation untouched.
- `/copy` in both interfaces: the default copies the most valuable part of the
  latest answer (its largest code block, else a unified diff from the answer or
  the turn's mutation tools, else the whole text) without fences; `-a`/`--all`
  keeps the explanation and every code block, and `-c`/`--context` copies the
  conversation context for transfer to another tool. The copy travels over the
  existing OSC 52 transport, and a terminal that cannot accept it is reported
  rather than claiming success.
- Evidence benchmark suite (`go run ./bench/phase9 -suite evidence`): the five
  runtime requirement tasks plus the authority regression matrix, measured with
  the real router, security gate, evidence projector, and completion evaluator.
  It records routed authority, the ASK route decision, withheld exploration,
  duplicate reads, tokens, and answer facts, and runs scripted or against a
  live provider (`-live-model`, including a local Ollama model).
- External-state claim review: an answer that turns local configuration into a
  remote fact ("the workflow ran today", "it was pushed", "the release is
  published") is `NEEDS_REVIEW` unless the run observed the remote surface
  through a knowledge call, an MCP capability, or a command that talked to a
  remote. A sentence that names the claim to report it as unverified is not a
  claim and completes.
- Evidence-aware stop: after a run's first observation turn, once a completed
  turn observes the repository without adding a new fact, the next request for
  an informational objective is offered no tools and the state block explains
  why. The decision is derived from the turn's evidence gain, never from a
  tool-call count, so a model that is still learning is never cut off.
- Questions about this repository's behaviour ("does this workflow run
  automatically?") now declare a `repository_overview` need, satisfied only by a
  content-bearing observation. A listing or an answer from memory is
  `NEEDS_REVIEW`, not `COMPLETED`.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Authority admission no longer escalates an informational question that
  contains execution or mutation vocabulary. "I want to ask if this
  automatically runs and updates on GitHub, or if I have to run it manually"
  classifies as READ and runs in ASK: a clause inside a question is not a
  request, and the same clause model governs the mutation contract and the
  grounding action extraction.
- "Investigate …", "diagnose …", and "troubleshoot …" now classify as
  INVESTIGATE (FUZZ) instead of falling back to READ.
- Hosting and product names ("GitHub") are no longer extracted as code symbol
  targets, so a request that mentions one no longer demands impossible
  index evidence. "Implement the fix for this failing test" is recognised as a
  behavioural objective whose success condition is the test suite.

## [v0.0.3] - 2026-10-29

### Added

- Unified investigation orchestration: `intelligence/investigate` executes the
  planner's plan as a closed loop (`PLAN → EXECUTE ONE STEP → OBSERVE →
  CORRELATE → REASSESS`). One shared evidence engine receives every provider's
  records, one meter bounds LSP/DAP requests, and each run reports selected and
  skipped providers with reasons, observed confidence/coverage, contradictions,
  and the stop reason. Provider adapters cover structural analysis, the shared
  Okapi BM25F workspace, live LSP declarations/references/call hierarchy, and an
  already-authorized stopped debug session. `planner.Reassess` never re-selects
  an executed provider and only reports "no provider" when the target is
  genuinely unmet. The new `investigate` tool is the model-facing entrypoint and
  returns bounded facts instead of raw payloads. Composition shares one
  retrieval workspace between `retrieve` and `investigate`, and starts `gopls`
  lazily when installed. `bench/intelligence` measures retrieval cold/warm/query
  cost and adaptive provider selection at 100–50,000 synthetic files.

### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- Runtime DAP transport: added the dial-client mode Delve requires
  (`dlv dap --client-addr={addr}`). The launch request is sent without blocking,
  so adapters that answer launch only after `configurationDone` no longer
  deadlock the handshake. A real fixture reaches initialize + launch; the
  integration test skips on machines where developer mode is disabled and
  debugserver cannot run the debuggee.
- Retrieval benchmark: query-only cost is now measured separately from
  reconciliation (23 ms vs 225 ms at 20,000 documents). No BM25F change was
  made because the profile did not justify one.
- Retrieval warm load: persisted documents are decoded from a columnar
  envelope and posting lists are sorted once per load instead of once per
  document. Measured on the synthetic benchmark: 20,000 documents 12.3 s → 353
  ms; 50,000 files 13.4 s → 554 ms. The old per-document sort was quadratic in
  the number of documents sharing a term.

- Explicit self-update: `ohgo update` (`--check` to observe only) resolves the
  published GitHub release, selects the tarball by the running `GOOS`/`GOARCH`,
  downloads to a temporary file beside the executable, requires the published
  SHA-256 entry, extracts only the `ohgo` entry with traversal/symlink/bomb
  guards, replaces the executable atomically, and keeps the previous binary
  until the new one reports the requested version. A failed verification
  restores the previous binary. Package-manager-owned installs are detected by
  receipt and refused with the owner's command; Windows and other unpublished
  platforms report unsupported. Normal invocations only read a 24-hour local
  cache (`~/.ohgo/update.json`) and may refresh it in the background; the hint
  is header chrome in the TUI and one line in the plain REPL, never transcript,
  never machine output. The TUI offers the same authority as `/update`; the
  hint reports availability only and never installs by itself. Disable
  automatic checks with `OHGO_UPDATE_CHECK=off` or
  `"update": { "enabled": false }`. Self-update is not exposed as an agent
  tool.

- Post-update lifecycle: a verified explicit update records a pending
  transition in `~/.ohgo/update-transition.json` and the TUI moves to a
  restart-required screen that exits only on Enter. The next interactive
  launch presents a centered, one-shot What's New card from release notes
  embedded in the binary (`internal/update/changelog.json`), acknowledged with Enter
  and never shown again. Merely finding a newer release, a manual binary
  replacement, a normal restart, or a rollback creates no notice. Non-
  interactive commands such as `ohgo version` and `ohgo update --check`
  never consume it.

- MCP capability layer: normalized `<server>:<capability>` identities with
  server provenance, `read`/`execute`/`interact`/`mutate`/`unknown`
  classifications mapped to `READ`/`EXECUTE`/`EXTERNAL_SIDE_EFFECT`, explicit
  trust metadata that never grants authority, streamable-HTTP transport beside
  stdio, discovery caching with explicit refresh, prompt templates as untrusted
  context, progress propagation, human-visible `/mcp` inspection, and
  configured-credential redaction in results, descriptions, and errors.
  Execute-class MCP tools use execution authority (ASK cannot run them; FUZZ
  and BUILD can after approval), while interaction/mutation stays at the BUILD
  boundary. See `docs/architecture/MCP.md`.

- MCP interoperability: discovery follows `nextCursor` to completion,
  `mcp_list` publishes the server's `initialize` instructions and a bounded
  input schema per tool (`summary` by default, `full` for property
  descriptions, `none` to omit), and each server accepts a `dir` working
  directory (defaulting to the workspace root). A compatible client now sees
  every tool a paginated server such as gry advertises and can build valid
  arguments from discovery alone.
- Intent grounding and semantic integrity: `workspace.BuildIntentContract` now
  attaches a deterministic `contract.IntentGrounding` (action, entities, scope,
  constraints, assumptions, ambiguities). The loop refuses a mutation the
  request did not ground before the security boundary; the completion evaluator
  reviews dropped entities, invented action narratives, narrowed or unresolved
  scope, and unsupported negative conclusions. Grounding persists with the
  existing task contract, is projected into the runtime state block, and never
  adds a model call. See `docs/architecture/INTENT_GROUNDING.md`; benchmark with
  `go run ./bench/intent`.

- Open-source project documentation: a reorganized `README.md` with the project
  mascot, feature map, usage, authority model, and architecture links, plus
  `CONTRIBUTING.md`, `SECURITY.md`, and `CODE_OF_CONDUCT.md`. `LICENSE` remains
  Apache-2.0; the issue and pull-request templates link the new policies.
- Phase 8 external knowledge foundation: a shared `knowledge` boundary for
  untrusted external data, provenance, evidence kinds, result bounds, and
  truthful failure classes.
- `search` tool over configured Brave/Tavily providers: bounded query, result
  page, snippets, response bytes, retries, provenance, and failure
  classification. Results are wrapped as untrusted data and carry no
  completion flags.
- `mcp_list`, `mcp_read`, and `mcp_call` over configured stdio MCP servers:
  discovery is separate from authorization, every tool has an explicit
  read/interact/mutate/unknown classification, unknown tools fail closed,
  arguments are schema- and structure-validated, responses are bounded, and
  cancellation kills the server process.
- `browser` tool: bounded GET read/navigation with explicit named sessions,
  exact host policy, redirect/navigation/byte/character/link/session limits,
  SSRF blocking, and no JavaScript, form, click, or mutation surface.
- Root budget dimensions `external_calls` and `external_bytes`; every external
  attempt and observed byte is charged to the same tree grant. Search, MCP, and
  browser results add bounded audit details and an explicit `external` marker in
  the TUI call summary. The pre-existing `web_fetch` now returns the same
  untrusted envelope with `WEB_FETCH` provenance.

- `refs` read-only tool: exact symbol references and statically provable direct
  callers/callees over the shared `ast.Index`, with `ok`, `ambiguous`,
  `not_found`, `truncated`, and `unsupported` states. Method dispatch, function
  values, dot imports, and unresolved targets are reported as unknown rather
  than guessed.
- `ast.Index` now builds a reference and direct-call projection in the same
  parse as symbol coordinates and package imports. `symbols`, `graph`, and
  `refs` share one `StructuralSource`; there is no second parser or index.
- Phase 5 adversarial coverage for retry after model/tool/verification
  failure, cancellation, deadline, exhaustion, sibling child contention, and
  failed-child retry. No budget semantics changed.

- `ohgo init` — first-run wizard writing `~/.ohgo/settings.json` (model +
  theme). Never overwrites without `--force`; prefers the catalog default
  when its credential is present, else the first credentialed provider.
- Credential chain: explicit key, `~/.ohgo/credentials.json` (0600, atomic),
  environment, parsed shell startup files (never executed; dynamic lines
  skipped and reported). Sources are labeled everywhere; values never printed.
- Providers: OpenRouter (live discovery + attribution headers), OpenCode Zen
  and Go (shared `OPENCODE_API_KEY`, per-protocol endpoints, bundled seeds +
  live discovery), Ollama local (keyless, live tags + `/api/show` caps) and
  Ollama Cloud (native chat transport, Bearer auth). 164 catalog rows.
- Commands (both interfaces): `/connect` guided setup with validation,
  `/disconnect`, `/usage` (usage, cost, and provider status inspector),
  `/status`, `/doctor` in-TUI, `/retry`, `/compact`, typo suggestions. `/copy`
  deliberately omitted (no reliable cross-terminal clipboard without new
  platform code).
- `ohgo doctor` now probes the active endpoint (reachable/authenticated) and
  `ohgo docs --dir` continues to generate the reference.
- `ohgo docs --dir` — man pages and markdown reference generated from the
  live command tree, so flags cannot drift from their documentation.
- `make release` — versioned static tarballs (linux/darwin × amd64/arm64)
  plus sha256sums; `install.sh` installs one by version.
- `bash` background jobs: `background: true` spawns a detached job and returns
  its id at once, with the timeout as a kill-after rather than a wait bound.
- `wait` tool: blocks until a background job produces output or finishes,
  returning only what arrived since the last wait. A wait with nothing to wait
  for returns immediately instead of hanging until timeout.
- Full-screen UI rebuild: multiline composer with cursor editing and history,
  scrollback viewport, prompt queue while busy, cancellable turns, selection
  overlays (`/sessions` resume, `/model` browser, `/jobs` inspector),
  markdown transcript, dark/light palettes (`/theme`, persisted).

- `ohgo doctor` — setup diagnostics covering workdir, config, catalog, model
  resolution, credentials, session store, and tool set. Each failure names its
  fix.
- `/model provider/id` in the plain REPL, resolving through the catalog like
  the full-screen UI. Unknown names point at `ohgo models`.
- Plain-REPL prompt history at `~/.ohgo/history` (`OHGO_HISTORY_FILE`
  overrides, empty disables), capped at 1000 lines.
- `Makefile` (`build test vet fmt race check bench install clean docker
  snapshot`) and a multi-stage `Dockerfile` producing a static binary.
- `ARCHITECTURE.md` — layer map, turn lifecycle, concurrency, error taxonomy,
  storage, transports, performance notes.
- `catalog/models.md` — extraction source and regen procedure.

### Changed

- Configured MCP capabilities are no longer hidden by task-shape narrowing on
  ordinary code questions. They remain external evidence and still pass the
  security boundary, but a human-configured server is not optional web
  knowledge; the action space keeps `mcp_list`/`mcp_read` available. Read-only
  subagents may also use those two tools.
- A clean JSON-RPC error from an optional method (for example a tools-only
  server rejecting `resources/list`) no longer kills the process, so discovery
  and the following call reuse one handshake. External-call budgets have a
  small floor so paginated discovery is not refused before it advertises a
  single tool.
- Completed turns close with a semantic recap (`▧ recap:`) instead of duration
  and token telemetry. The narrative is derived from the run's own evidence —
  changed paths, verification commands, inspected files, and the assistant's
  closing prose — and adapts to greetings, explanations, and executed work. It
  renders italic in the dim `Palette.Recap` token, directly above the composer,
  and never enters copy payloads or the session log.
- Turns are intent-routed: a deterministic classifier maps each request to
  READ / EXECUTE / INVESTIGATE, and an explicit transition table decides the
  authority. BUILD/FUZZ answer informational turns with ASK semantics and keep
  their own active workspace; ASK refuses execution requests and FUZZ refuses
  mutation requests until the user switches workspace explicitly. Delegation
  only ever narrows authority, the active workspace never moves implicitly, and
  the runtime gate — not the prompt — is the boundary.
- `/usage` is now a dedicated usage & provider inspector modal: token metrics,
  last-request cache reads/writes, lifetime and session cost, and the provider
  roster with credential status, all in the same framed card style as
  `/status`. The redundant `/providers` and `/sup` slash commands were removed;
  `$sup` and `Ctrl+S` remain the support surface's triggers.
- `ohgo --version` now prints the version (previously only `ohgo version`).
- `flagValue` also consults persistent flags, so resolution works on commands
  built but not yet executed.
- Empty-conversation UI now shows a deliberate welcome (identity, one
  invitation, at most three examples) as chrome, never as a transcript entry,
  so it cannot enter the session log; it hides once content exists and never
  reappears over a resumed transcript.
- Header and status line no longer duplicate identity, model, and runtime
  phase; the header owns them and the status line carries workspace context.
- The transcript region fills the viewport, keeping the composer pinned to the
  bottom; the composer hard-wraps long input instead of overflowing.
- Theme tokens are centralized (muted dark surfaces, a single mint accent) and
  applied consistently across light and dark palettes.
- Header brands the release ("ohgo v1.0.0") and the welcome frame titles
  itself the same way; the greeting ("Good evening, …") renders bold while
  the brand keeps the heading style.
- The empty-conversation welcome shows a block-character mascot in a right
  column beside the metadata text when the viewport can host it whole, and
  falls back to the text-only header on a narrower or shorter terminal.
- Completion is now evidence-bound on every production path. A checkless
  execution objective needs a finished successful process; an informational
  objective needs non-empty visible answer text. `ohgo run` prints a
  `COMPLETED` / `NEEDS_REVIEW` / `PAUSED` / `FAILED` / `CANCELLED` verdict and
  exits 0 / 2 / 3 / 1 / 130; the plain REPL prints the same verdict.
- Task checkpoints persist the completion contract, the pre-run target
  snapshot, and the review reason. A resumed `NEEDS_REVIEW` task is evaluated
  against that contract, and `/task [status|cancel|accept]` is the explicit
  human abandonment/replacement path.
- Background jobs report truthful evidence: the spawn reports `Executes`, not
  `Mutates` or `Finished`; `wait` reports non-zero and timed-out jobs as
  errors, reports a mutating job's mutation, and only a successful recognised
  check as verification.
- The TUI terminal task transition and cancellation share one atomic claim, so
  a cancel that wins cannot be followed by `COMPLETED`.


### Changed

- Retrieval postings now reference integer document slots instead of path
  strings: query-only p50 at 20,000 documents fell from 23 ms to 5 ms, and the
  per-posting string header and map lookup are gone. The AST inventory exposes
  the observed modification time, so retrieval no longer stats every file a
  second time after the inventory's freshness pass (refresh 243 ms → 183 ms).
- The DAP dial-client transport is validated with a real subprocess over
  loopback and composed into the investigation orchestrator: runtime records
  land in the shared evidence engine and consume the shared DAP meter.
- Real debugger validation: `TestRealDlvRuntimeEvidence` now passes against
  `dlv dap` when macOS developer mode is enabled. The fixture is built with
  `-gcflags=all=-N -l` and canonical paths so the known breakpoint verifies;
  the session stops, exposes threads/stack/scopes/variables through the runtime
  provider, continues to exit, and closes as `TERMINATED`.
- `bench/intelligence` reports median/p95 over repeated rounds and can measure
  memory per phase in a fresh process (`-phase ast|retrieval|investigation`).
  The 5k refresh "regression" was variance: median 48 ms, p95 52 ms. Memory at
  20k files decomposes to 94.5 MiB AST snapshot, +43.3 MiB retrieval index,
  +0.1 MiB investigation state.

### Fixed

- `/commit` failed with "the COMMIT model did not produce a valid proposal"
  after bounded retries when a small model omitted or malformed the scope (for
  example `.ohgo`), exceeded the subject/bullet budgets, emitted too many
  bullets, or used a common formatting variant. A deterministic final repair now
  derives a scope from the approved paths, fits overlong lines, caps the body,
  and normalizes the separator and `*` markers; the repaired text still goes
  through the full validator and still requires human approval.
- The focused subject rewrite preserved an invalid body because it checked only
  the subject. It now verifies the body before reattaching it.
- Plain REPL ignored `/model` (reported as unknown command); mid-session
  switching required a restart.
- The port plan still listed `todo` as remaining though ported, and
  `notebookEdit` as remaining though it does not exist in the source revision.
- An execution request such as `run ls` could complete after a clean model stop
  with nothing executed.
- An informational request could complete on an empty or whitespace-only final
  answer.
- `ohgo run` could exit `0` after an unverified change, a refusal, a budget
  stop, or a deadline stop.
- A resumed `NEEDS_REVIEW` task could be completed by evidence belonging to a
  different objective.
- `wait` reported a failed or timed-out background job as a successful
  observation.
- Cancellation could land between the TUI's `ctx.Err()` check and
  `task.Complete`, leaving a `COMPLETED` task after the user cancelled.
- A cancelled reverse graph query could return a truncated result instead of
  the context error.
