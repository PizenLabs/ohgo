# Browser Capability

> **Status:** implemented contract for the interactive browser capability.
> **Topology:** [`OHGO_ARCHITECTURE_MAP.md`](OHGO_ARCHITECTURE_MAP.md) remains
> authoritative for ownership; this document owns browser behaviour.

## Objective

Give FUZZ (and BUILD verification) a lightweight, persistent
headless-or-headed browser capability that can open a page, observe real DOM
state, interact with it, and verify an actual state transition — without
making Ohgo a browser agent and without charging non-browser users anything.

In an interactive session the live session runs headed, so the human can see
the real window. The footer names it (`BROWSER ● LIVE host:port`) and
`/browser` brings that existing window forward. This is visibility, not a
browser dashboard: the TUI owns no page control, DOM inspection, gallery, or
second authority path.

The tool is registered in every session because its absence made the
capability undiscoverable in a normal BUILD/FUZZ workflow. Registration
starts no process; Chromium launches on the first `open`. The default
target class is a loopback dev server, so the capability works out of the
box without opening the model to arbitrary public pages.

## Architectural Boundary

```text
OHGO CORE (control/execution meaning)
  capability contract · authority · budget · invocation lifecycle
  evidence semantics · verification · fault classification · recovery
        │  agent.Tool + InvocationCapabilityNamer (existing seams)
        ▼
BROWSER PROVIDER (mechanism, internal/execution/tools/browser_live_provider.go)
  Chromium process lifecycle · CDP wire · page target · DOM facts
  OS-input dispatch · screenshot bytes
```

Core owns meaning; the provider owns mechanism. No browser-specific
authority, workflow, budget, recovery, or verdict model exists. The
provider is an unexported type in the `tools` package — the execution
domain already owns concrete capabilities (architecture map §2), so no
new package, manifest entry, or dependency is introduced.

## Existing Ohgo Components Reused

| Concern | Reused seam |
|---|---|
| Tool contract | `agent.Tool`, `tools.Base`, `withAudit`, `argumentError` / `targetError` |
| CDP transport | `cdpClient`, `dialCDP`, `newCDPTarget`, `waitDevToolsPort` (dependency-free, built for `verify`) |
| Browser binary discovery | VerifyTool's env/candidate lookup, extracted to one package function |
| Process containment | `sandbox.Configure` / `sandbox.Kill`, bounded stderr |
| Host policy | `normalizeHost`, `hostAllowed`, `browserRoutable` from the GET browser |
| Authority | `security.Capability` taxonomy, `ClassifyRisk`, `securityGate`, `InvocationCapabilityNamer` + `CapabilityReporter` (the MCP execute/mutate precedent) |
| Fault taxonomy | `agent.ToolFailure*` classes + the failure ledger; no browser taxonomy. An admitted URL whose server is not ready is state-dependent `tool_transport_failed`, not permanent `tool_invalid_target`; the ledger re-arms it only after a state/readiness observation and bounds the re-arms. |
| Evidence | `agent.Result` (`Text`, `Details`, `Diagnosis`, `FailureClass`) |
| FUZZ routing | `workspace` authority (ASK ⊂ FUZZ ⊂ BUILD); FUZZ prompt contract |

## Components To Change

- `internal/security`: add `CapabilityExternalBrowserExecute`, mirroring
  `CapabilityExternalMCPExecute` exactly (known, external, guarded,
  execution authority — not repository-write authority).
- `cmd/ohgo/security.go`: map the new capability to `OpExec`; reuse the
  existing browser scope/summary arms.
- `cmd/ohgo/external.go`: register the live tool in every session (the GET
  browser stays behind its config block).
- `internal/config`: `BrowserSettings.BrowserPath`, `.AllowedHosts`
  (shared with the GET browser bounds); the live-specific `Interactive`
  gate was removed after an acceptance run showed the capability was
  undiscoverable.
- `internal/execution/tools/verify.go`: binary lookup extracted to
  `browserBinaryPath(override)` shared with the live tool (one lookup).
- `internal/prompt`: BUILD and FUZZ workspace contracts name `browser_live`
  for interaction/state transitions and draw the `verify` boundary.
- `internal/execution/tools/verify_cdp.go`: browser launch extracted to
  `startHeadlessBrowser` shared with the live provider (one launcher).

## Components To Add

- `internal/execution/tools/browser_live.go` — the `browser_live` tool:
  schema, operation dispatch, authority naming, evidence shaping.
- `internal/execution/tools/browser_live_provider.go` — Chromium/CDP
  session mechanics (unexported; no model-facing surface).
- Tests: `browser_live_test.go` (unit/fault), `browser_live_e2e_test.go`
  in `cmd/ohgo` (real FUZZ loop → real Chromium → local app).
- Security classification test coverage for the new capability.

## Provider Design

One lazily launched headless Chromium process per tool instance, one page
target, operations serialized by a mutex (the CDP client is single-flight
by design). Launch mirrors the verify probe: ephemeral
`--remote-debugging-port=0`, fresh temp profile, zero caches,
`--no-sandbox` only under the existing `OHGO_BROWSER_NO_SANDBOX=1` env.
The process is killed and the profile removed on `close`, TTL expiry, or
`CloseSessions`. A dead provider fails the in-flight operation as a
transport fault and is relaunched by the next `open` — recovery lives in
the existing failure ledger, not in a provider retry loop.

## Capability Contract

One tool, `browser_live`, one `operation` — the same shape as the GET
`browser` tool. No raw CDP, locator, or evaluate surface reaches the model.

| Operation | Meaning | Evidence level |
|---|---|---|
| `open` | launch/reuse session, navigate to `url` | L0 page facts |
| `observe` | page facts + facts for up to N `selectors` | L0/L1 |
| `act` | `click` / `press` / `release` / `type` / `fill` one `selector`; `click` presses and releases together, `press` holds the mouse button until a later `release` on the control (for hold-to-charge and drag controls), and every act returns before/after facts | L1 |
| `assert` | compare one selector's observed fact against an expectation; Go-side verdict | L1 |
| `capture` | PNG screenshot to a bounded temp file | L2 |
| `close` | terminate process, remove profile | — |

Act success means only that input was dispatched. `assert` is the sole
operation that can claim a behaviour verdict, and a failed assert is a
`ToolFailureVerification` diagnosis (the verify tool's shape), never a
tool success in disguise.

## Authority Model

Per-invocation capability (`InvocationCapabilityNamer` +
`CapabilityReporter`), decided by trusted runtime code from the operation:

- `open`/`observe`/`assert`/`capture`/`close` →
  `CapabilityExternalBrowserRead` (TierRead → ASK/FUZZ/BUILD read authority).
- `act` → `CapabilityExternalBrowserExecute` (TierExec → FUZZ/BUILD,
  approval-gated; ASK is workspace-guarded, never silently executed).

`CapabilityExternalBrowserMutate` stays reserved and fails closed; if a
future surface durably mutates third-party state as its primary purpose it
belongs there, not in `Execute`.

Host policy: http/https only. With no configured allowlist the tool drives
loopback dev servers only and pins the first host; a listed
`browser.allowedHosts` entry extends it to public pages, but a host that
resolves to a private or metadata address is always refused. The live
document URL is re-checked after every navigation (`confine`), so a
redirect or page script cannot move the session to a host the policy never
admitted. The tool is execution-class (`ActionExecute`, like `verify`), not
`ActionExternal`: the candidate surface offers it for a runtime/verification
task and withholds it under ASK, where no process may execute.

## Evidence Model

Proportional by construction: `observe` returns URL, title, bounded
visible text, and per-selector facts (exists, visible, text, value,
checked, disabled, attributes) — no DOM dump, no screenshot. `act`
returns before/after facts for its selector only. `capture` is the only
screenshot path and writes one `0600` PNG to the OS temp directory so the
file outlives the session and is available for human review; its path,
size, and dimensions are the evidence. Nothing is captured on any other
path.

A passing `assert` is the runtime's post-change check: it carries
`Verifies` plus `VerificationEvidence{Check: any, Class: BEHAVIORAL,
Target: browser/<selector>/state}`, so `SummarizeExecution` advances
`LastVerification` exactly as a `verify` plan does. Without that, the
BUILD → browser-verify loop cannot close and stalls with "a change was
observed but no successful check followed it". A failing `assert` carries
the same target as a `Diagnosis` and is never credited as verification.

A failing `assert` also carries the diagnosis a retry cannot produce. Its
text names the observed element's facts; when a text assertion observes an
existing node with empty text it names the empty-text hypothesis (the
message may be written to a child/sibling, or the handler may not have
run); and when the identical assertion fails again with no intervening
navigation or interaction, it reports the repeat count and states that
repeating the request cannot change the observed state. A pass, `open`,
`close`, or any `act` clears the streak. The count is diagnosis only: it
never changes the verdict, the failure class, or verification credit.

`capture` records `pixels_inspected: false` and says so in its text. The
tool reads screenshot bytes, not pixels: the file is human-review
evidence, and a machine-checked visual claim still needs element state or
a geometry/appearance check. The transcript does not present a capture as
a visual verdict.

An `assert` after a dispatched `act` is interaction evidence: its
verification target carries `Modality: "interaction"`. The same assertion
on a page that was only opened carries `Modality: "state"` (rendering). The
two identities are deliberately distinct so completion can require the
stronger one when the request asks how a control behaves. A pass consumes
the pending interaction; a failure keeps it, because the control may be
retried. A hold-based control can be proven in two steps: `act press`,
`assert` the held state, then `act release` and `assert` the resulting
state. Navigation or `close` clears a pending press, and a release without
a held press is a request-level invalid-argument rejection.

### Human Visibility

The live session is headed when the host has a window server and the
`browser.headed` setting does not say otherwise (`tools.HeadedBrowserAvailable`
decides the default in the interactive composition; library users and tests
stay headless). The provider now shares one launcher with `verify`, but only
the live session may omit `--headless`.

The tool publishes `LiveBrowserSession{Active, URL, Headed, PID}` after every
operation and whenever its liveness monitor retires an idle session: the
browser process exited, the idle TTL lapsed, or the target server stopped
accepting connections. Session shutdown (`tools.StopToolProcesses`, deferred by
the CLI/TUI entrypoints) closes the live session through `CloseSessions`, so a
normal exit kills the Chromium process and removes its `ohgo-livebrowser-*`
profile directory instead of leaking one per session. The TUI renders an active session as one footer item
and offers `/browser`; a stopped target server therefore hides a stale
`BROWSER ● LIVE host:port` row without waiting for another tool call.
`/browser view` calls `FocusWindow`, which activates the application bundle
containing the launched binary (`open -a` on macOS; no Automation permission is
needed). A binary outside a bundle reports that focus is unavailable; on a
non-macOS host it reports the same. `/browser stop` (or an explicit live-browser
stop prompt such as “stop browser live”) is a host control: it closes the
session through `StopSession` and clears the footer without routing to the
model. That keeps a provider failure or a paused mutation task from holding the
browser open or from resuming the task just to stop it. Commands never start a
browser, grant authority, or change evidence. A headless session is labelled
`headless` rather than pretending a window exists.

### Progress and Scope

A browser observation is durable evidence (`browser:<coordinate>`), so
re-observing an unchanged page is not novelty while a changed page state or a
new assertion result is. A dispatched `act` and a first-time assertion failure
also advance the projection; an identical repeated failure (the tool's
`repeat` count) does not. Without that distinction a valid
open→observe→act→verify investigation was parked as `progress_stalled` before
it could interact.

A helper file created and removed by the same run is a transient execution
artifact, not a durable out-of-scope mutation: when the edit journal captured
the run, its final diff does not name the path, and the path is absent,
`ClassifyMutations` does not report it. A path that remains, or one the
journal cannot rule out, is still a review boundary.

### Display

The transcript keeps the model-facing text as the evidence record and adds
one UI-only projection from the same `Details`: a standalone `browser_live`
row renders a bounded card naming the changed fields for `act`, the
observed/expected values plus `BEHAVIOR_VERIFIED` or
`INTERACTION_VERIFIED`/`NOT VERIFIED` for `assert`, and the file, pixel
dimensions, and `pixels not inspected` limitation for `capture`. The
invocation names the operation's target
(`browser_live assert text_contains #toast`). The projection is read-only and
absent after a resume (Details are not persisted), so it can only show less
than the result carried, never a different verdict.

Session freshness: the provider enables the CDP Network domain and sets
`cacheDisabled` at launch. A persistent session otherwise reuses a
stylesheet or script under Chromium's heuristic freshness rules, so a
re-open after a BUILD correction can run the pre-change code and report a
stale failure; the observed acceptance run hit exactly that until the
session was closed and reopened.

## Verification Model

Truth lives in Go, not in page script: the provider reports raw facts;
`assert` compares them (`exists`, `absent`, `text_equals`,
`text_contains`, `value_equals`, `attr_equals`, `checked`, and numeric
`number_lt/gt/lte/gte/equals` over parsed text/value). The result carries
observed vs expected plus `verdict: PASS|FAIL` in `Details`. A PASS is
behaviour evidence (`Diagnosis` unset, not an error); a FAIL is an error
result with `FailureClass=ToolFailureVerification` and a `Diagnosis`
binding the target — the same shape `verify` uses, so completion logic
already knows how to read it. Tool success and behaviour success are
different fields and are never collapsed.

Interaction is a distinct evidence property. A request that names how a
control behaves ("interact with important controls", "the menu opens",
"verify that it behaves correctly"), or an execution request that sequences a
control action with an explicit assertion ("click #start, assert #hud becomes
visible"), attaches `ObserveInteraction`; only an interaction observation
satisfies it: the browser tool's assertion after a dispatched `act`, or a
declared scripted `verify` check with `assertion: "interaction"` (the labeled
fallback described under Verification Model). A source-prose mention such as
"click handler" does not attach it. A passing geometry, appearance, motion, or
page-render check is behavioural
evidence but not interaction evidence, and completion reports the missing
state transition instead of certifying it. Persistence across a reload is a
second transition: `open` the same URL again after `act` to load a fresh
document, then `observe` or `assert` the restored state; a state observed only
before navigation is not persistence evidence.

When a page opened after the last change is already live, the verification
next-step reads that evidence and names the URL: it requires `browser_live act`
on a control and a following `assert`, explicitly forbidding another `open` or
a restarted server. A page opened before the last change is stale and is not
named as open. The redundant-open refusal in the tool enforces the same rule on
the call itself.

An optional scripted interaction path exists for cases the live browser tool
cannot complete within its bounded window (for example canvas or hold-to-wait
controls): `verify` accepts a `script` check with `assertion: "interaction"`,
a loopback `url` (or a declared service), and a deterministic Playwright/Node/
shell `command` that exits non-zero unless its explicit state-transition
assertion holds. `{url}`/`{port}` expand in the command and are exported as
`VERIFY_URL`/`VERIFY_PORT`. A passing script carries behavioral interaction
evidence with target family `script` and modality `interaction` — distinct from
`browser` so it is always labeled as script-authored evidence, never presented
as the runtime's own DOM observation. It satisfies `ObserveInteraction`; a
geometry, appearance, or plain script check still does not.

## Fault Classification

Existing taxonomy only:

| Fault | Class | Scope |
|---|---|---|
| malformed args / unknown operation / bad predicate / release without a held press / gesture while a press is held | `tool_invalid_arguments` (`argumentError`) | request; corrected retry eligible |
| selector not found / not visible / not editable for `act` | `tool_invalid_target` (`targetError`) | request; capability healthy, next corrected act runs |
| host/scheme refused | `tool_invalid_target` | request |
| admitted URL not serving yet / navigation failed | `tool_transport_failed`, state-dependent | environment; one intervening readiness/state observation re-arms the same open within a bounded retry budget. A navigation failure retires the session and removes its profile: the document is on Chromium's error page, and a fresh session that was never loaded would otherwise leave an unwatched Chromium process and a blank `BROWSER ● LIVE` footer behind. A foreground `bash` call that starts a server with `&` terminates it when that call returns, so use the background-job path or `verify`'s service block. The task boundary stops the task's background job groups only when the task is terminal or detached; a resumable pause/review keeps them alive so `/task resume` returns to a live server. Starting a duplicate background server (same server command or a port already accepting connections) is refused with the existing job/URL, and `wait {jobId, stop:true}` stops one owned server without `pkill`. |
| `open` the same URL again before any `act` or `assert` on the live document | `tool_invalid_arguments` | request; the refusal names the already-open URL and the required `act` then `assert` path. A re-open after an `act`/`assert` (reload persistence) or after session retirement proceeds. |
| `observe`/`act` after the provider retired the session | `tool_invalid_target` | request; the message names the retirement cause (target server stopped accepting connections, browser exited, idle TTL, or explicit close) and the background-job restart path instead of a generic "call open first". |
| assert expectation false | `tool_verification_failed` + Diagnosis | target app bug evidence |
| browser binary missing / process start failed | `tool_start_failed` | capability; fail fast, no retry loop |
| CDP disconnect mid-operation | `tool_transport_failed`, retryable within ledger bound | provider; next `open` relaunches |
| session operation bound / TTL exceeded | `tool_invalid_target` with explicit bound text | session; `open` starts a fresh one |

## FUZZ Integration

Registered through `externalTools` in every session. FUZZ prompt contract:
use `browser_live` only when runtime/UI state is the question (source
questions stay with read/grep/structure); start a local dev server with
`bash` and open its loopback URL; observe → act → observe → assert; a
dispatched click proves nothing without an assert; capture only when
visual evidence is materially stronger. FUZZ ↔ BUILD transitions are
unchanged: `act` needs execution authority FUZZ already holds, so no
transition is forced and no repository mutation is implied. The phase label
on the transcript is the authority that owns the turn; a BUILD turn that
verifies its own change in the browser stays BUILD rather than being
relabelled FUZZ. Verification inside BUILD is the existing contract, not a
browser-specific routing rule — the capability never changes authority.

Selection is part of the contract, not just the description. The tool's
action class is `ActionExecute` (matching `verify`), never `ActionExternal`:
the planner withholds an external-class tool unless the request explicitly
needs external knowledge. The first live acceptance run lost the capability
exactly that way — its withheld-tool plan read "browser_live: the task does
not require external knowledge" — so an execution-class tool plus the BUILD
contract naming the interaction case is the tested integration. The BUILD
and FUZZ workspace contracts both name `browser_live` for interaction and
state transitions, name the `verify` script check with
`assertion: "interaction"` as the labeled scripted fallback when the live
browser cannot complete the interaction, and state that ordinary `verify`
browser checks measure layout, appearance, and motion without clicking or
typing.

## Performance Constraints

Persistent process (no relaunch per call); one CDP round-trip per fact
batch; operation count, selector count, text chars, screenshot bytes, and
operation timeout all bounded in config with hard ceilings. Every result
carries `elapsed_ms`. The tool is registered everywhere but starts no
process until the first `open`, so a session that never verifies in a
browser pays only the tool description.

## Test Plan

1. Unit (tools pkg, fake CDP-free provider seam where possible; real
   Chromium gated by binary presence like the verify geometry tests):
   open/observe/act/assert happy path against an `httptest` app
   (click Attack: 40 → 30), assert kinds, capture PNG validity.
2. Truthfulness: click succeeds but state unchanged → `act` OK,
   `assert` FAIL with verification class.
3. Recovery: act on missing selector → request-level target error, then a
   corrected act succeeds in the same session; missing binary → start
   fault, single attempt.
4. Security: act classifies as `external.browser.execute`; ASK gate
   guards `act` and admits `observe`; FUZZ gate admits both (approval
   outcome for act).
5. Real E2E (`cmd/ohgo`): agent loop under FUZZ authority with a scripted
   model proposing open → observe → act → assert → capture → close
   against a local app; asserts terminal truthful results, bounded call
   count, budget charge, and authorization capabilities.
6. Boundedness: operation bound refuses beyond the configured count;
   screenshot occurs only on `capture`.
7. Target policy: a loopback dev server opens with zero configuration; a
   public address is refused before launch and the message names
   `browser.allowedHosts`; `confine` refuses an off-host navigation while
   admitting the pinned host and allowlisted hosts.
8. Recovery diagnosis: an assert on an existing empty-text node names the
   empty-text hypothesis; an identical repeat names its count; an
   interaction resets the streak. A capture result records
   `pixels_inspected: false` and does not present the file as a visual
   verdict.
9. Display: the projection renders an assert's observed/expected/repeat
   values, an act's changed fields ("no observable change" when identical),
   and ignores another tool's Details.
10. Human visibility: `SetSessionObserver` publishes an active URL on open
    and inactive on close or when the idle liveness monitor retires the
    session (browser exit, TTL expiry, stopped target server); the footer
    shows `BROWSER ● LIVE host` plus `/browser`; a headless session is
    labelled and `/browser` refuses to claim a window. `/browser stop` and an
    explicit live-browser stop prompt close the session locally without a model
    turn or task continuation.
11. Interaction evidence: an assert after an act targets modality
    `interaction`, an assert on a freshly opened page targets `state`, and
    `AssessBehavior` rejects a geometry-only proof for `ObserveInteraction`.
12. Progress/scope: a browser observation is novel evidence, a dispatched act
    and a first failure advance the projection, an identical repeat does not,
    and a created-then-removed helper is not a durable scope violation.

## Acceptance Criteria

- [x] `browser_live` is registered in every session and starts no process
  until `open`; default targets are loopback dev servers.
- [x] E2E proves FUZZ → gate → Chromium → local app → state transition.
- [x] Tool success ≠ behaviour success demonstrated by test.
- [x] Recoverable faults stay request-scoped; infra faults fail fast.
- [x] No new package, dependency, evidence type, or recovery system.
- [x] `go build/test/vet`, race, `gofmt -l`, `golangci-lint` green.

## Implementation Checklist

- [x] Architecture audit + this contract
- [x] Security capability + gate mapping
- [x] Config fields + registration
- [x] Provider (launch extraction, session, ops)
- [x] Tool contract + fault/evidence shaping
- [x] FUZZ prompt guidance
- [x] Unit, fault, security, E2E tests
- [x] Full verification matrix + docs sync

## Verification Evidence

Proof level: **BEHAVIOR_VERIFIED** for the loop → gate → provider →
Chromium → local-app path (scripted model). **BEHAVIOR_VERIFIED** for the
human-visible interaction loop in a real TUI with a real model: the footer
showed `BROWSER ● LIVE 127.0.0.1:8765`, `/browser` reported
`browser window focused`, the headed Chrome process had no `--headless`, and
the transcript showed open → observe → act → observe → `ASSERT PASS` with an
`INTERACTION_VERIFIED` card. **COMPLETED_LIMITED_VERIFICATION** for live-LLM
navigation judgement on the full redesign: two real TUI runs did not complete
the redesign (one provider failure, one timeout mid-implementation), and
neither model chose `browser_live` for the redesign. No visual claim beyond
captured PNG bytes/dimensions asserted by test (screenshot files are real
PNGs; screen capture was unavailable in this environment).

| Area | Result | Evidence |
|---|---|---|
| Architecture | PASS | No new package/dependency; provider unexported in execution domain; MAP §7 row added. `internal/architecture` rules green in full suite. |
| Registration / discovery | PASS | `TestLiveBrowserRegisteredByDefault`: the tool is offered in a session with no `browser` block; a first acceptance run showed an opt-in gate made the capability invisible, so the gate was removed. |
| Planner visibility | PASS | `TestLiveBrowserCapabilityClassification` pins execution-class with no `ActionExternal`; `TestCandidatesKeepExecutionClassBrowserForLocalVerification` proves a runtime/verification task keeps it in the candidate set. A second acceptance run showed the external class let the planner withhold it. |
| Target policy | PASS | `TestLiveBrowserDefaultsToLoopbackDevServer` (zero config), `TestLiveBrowserPublicTargetNeedsAllowlist` (refused before launch, message names the switch), `TestLiveBrowserConfinesOffHostNavigation` (pinned host admitted, off-host refused). |
| Capability contract | PASS | `TestLiveBrowserVerifiesStateTransition`, `TestLiveBrowserFillAndType` (real Chromium, ~0.65s each incl. launch). |
| Provider lifecycle | PASS | Persistent session across 6 ops in E2E (open 706ms incl. launch; later ops 0–37ms); `close` kills process and removes profile. |
| Authority | PASS | `TestLiveBrowserGateAuthorityByWorkspace`: ASK guard on act, FUZZ/BUILD admitted; `TestSecurityRequestClassifiesLiveBrowser`: execute/medium/no-mutation. |
| Evidence | PASS | Proportional by construction: observe/act/assert return facts only; screenshot only on `capture` (`TestLiveBrowserCaptureProducesPNG` validates PNG magic + dimensions). |
| State transition verification | PASS | Working page 40→30 assert PASS; broken page assert FAIL with `ToolFailureVerification` + Diagnosis while act dispatch succeeded (`TestLiveBrowserAssertFailureIsNotToolSuccess`). |
| Post-change credit | PASS | `TestLiveBrowserVerifiesStateTransition` asserts the passing assert carries `Verifies` + BEHAVIORAL evidence; `TestBrowserAssertionSatisfiesPostChangeVerification` proves `SummarizeExecution` advances `LastVerification` and sufficiency leaves the verify stage. Both break-checked. |
| Asset freshness | PASS | `TestLiveBrowserReloadSeesRebuiltAssets`: a cacheable subresource rewritten between two `open` calls in one session is observed at its new value; fails without `Network.setCacheDisabled`. |
| Fault classification | PASS | Argument/target/verification/start classes asserted in unit tests; existing `ToolFailure*` taxonomy only. |
| Recovery diagnosis | PASS | `TestLiveBrowserRepeatedAssertNamesTheStreak`: empty-text hypothesis named, identical repeat counted (`repeat=2`, "identical failure #2"), and an `act` resets the streak so the next failure is not reported as a repeat. |
| Visual evidence boundary | PASS | `TestLiveBrowserCaptureProducesPNG` pins `pixels_inspected: false` and the "not inspected" text; a capture is never presented as a visual verdict. |
| Evidence display | PASS | `TestBrowserEvidenceCardShowsObservedState` (assert observed/expected/repeat/verdict render), `TestBrowserEvidenceCardNamesTheTransition` (act delta and "no observable change"), `TestBrowserEvidenceIgnoresForeignTools` (projection gated by tool name), `TestBrowserCaptureCardStatesPixelsWereNotInspected`. |
| Human visibility | PASS | `TestLiveBrowserPublishesSessionVisibility` (open publishes the real URL, close clears it), `TestLiveBrowserSessionRetiresWhenTargetStops` (stopped target server hides the footer without another tool call), `TestProbeLiveTargetDetectsStoppedServer`, `TestLiveBrowserSessionIsVisibleInStatus` (`BROWSER ● LIVE host` + `/browser view`), `TestHeadlessBrowserSessionIsLabelled`, `TestBrowserCommandFocusesOnlyAHeadedSession` (focus only a headed session), `TestMacAppBundleResolution`. A real macOS probe launched headed Chrome (command line had no `--headless`), ran open→act→assert, and `FocusWindow` activated the app bundle. |
| Live acceptance | MIXED | Direct interaction task in a real TUI with a real model: `BROWSER ● LIVE 127.0.0.1:8765` + `/browser view`, `browser window focused`, headed Chrome (no `--headless`), open→observe→act→observe→`ASSERT PASS`, `INTERACTION_VERIFIED` card, truthful answer. The full redesign acceptance is **BLOCKED**: run 1 hit `PROVIDER_REQUEST_FAILED` before acting; run 2 timed out mid-implementation. Neither model chose `browser_live` for the redesign, which is model judgment (category B), not a capability or orchestration defect. |
| Interaction evidence | PASS | `TestLiveBrowserVerifiesStateTransition` (act→assert targets `interaction`), `TestLiveBrowserAssertBeforeActIsRenderingState` (open→assert targets `state`), `TestInteractionRequirementRejectsRenderingOnlyProof` (geometry cannot satisfy `ObserveInteraction`), `TestBuildIntentContractRequiresInteractionObservation` and `TestExecutionInteractionRequestRequiresInteractionObservation` (the request attaches it), `TestExecutionInteractionRequestWaitsForInteractionAssertion` (page open does not close an execution interaction request). |
| Progress and scope | PASS | `TestBrowserObservationIsNovelEvidence`, `TestBrowserInteractionProgressClassifiesOutcomes`, `TestRemovedTransientHelperIsNotADurableMutation`, `TestBuildIntentContractDoesNotTreatAcronymCompoundsAsPaths`. |
| Recovery | PASS | `TestLiveBrowserInvalidTargetDoesNotPoisonSession`: missing-selector fault, then corrected click + assert in same session. Missing binary fails fast once (`TestLiveBrowserMissingBinaryFailsFast`). |
| FUZZ integration | PASS | `TestFuzzLiveBrowserE2E`: FUZZ-authority loop, gate authorization per call (read×4, execute×1 for act, read capture/close), budget charged 5 external calls (close free). |
| FUZZ navigation | LIMITED | Scripted sequence is the rational open→observe→act→assert→capture→close; prompt contract added. The first live acceptance run instead reached for `verify` because `browser_live` was not registered; that cause is removed, but a fresh live-model run has not been recorded here. |
| Browser stability | PASS | Same session survived invalid target, fill/type, capture; relaunches after transport death by construction (session dropped on fault). |
| Performance | PASS | E2E timings logged: open 562–716ms (process launch), observe 1–5ms, act 25–37ms, assert 0–1ms, capture 31–37ms. No per-call relaunch. |
| No dead code | PASS | Removed during audit: dead `hasNum`, dead session `ctx`/`captures` fields; `golangci-lint` 0 issues on touched packages. |
| No duplicate abstractions | PASS | Reused CDP client/launcher/binary lookup (extracted once from verify), host guards, fault taxonomy, Diagnosis shape; one new capability mirroring `ExternalMCPExecute`. |
| Documentation | PASS | This file, MAP §7 row, README browser section, CHANGELOG Unreleased/Added. |
| Real E2E | PASS | `TestFuzzLiveBrowserE2E` (cmd/ohgo) against real headless Chrome + httptest app. |

Commands run after final code edit: `go build ./...`, `go vet ./...`,
`gofmt -l .` (empty), `golangci-lint run ./...` (0 issues),
`go test ./...` (full suite green), `go test -race ./...` (full suite green,
plus a targeted race run on `./internal/tui ./internal/execution/tools`),
targeted `TestLiveBrowser*` + `TestBrowserEvidence*` + `TestFuzzLiveBrowserE2E`
(green).

Remaining limitations: single page per tool instance (no multi-tab); no
viewport control, so responsive inspection uses the one default viewport;
live-LLM navigation choices still unverified by test (the FUZZ prompt
contract steers them, and the acceptance run's failure was registration,
not model choice); private-network staging hosts cannot be driven even when
allowlisted. The model cannot inspect screenshot pixels: a tool result is
text-only across the provider transports, so a purely aesthetic claim
cannot be machine-verified here and stays human-review or a capability
gap, never a PASS. Window focus is macOS-only; a Linux host with no
window manager keeps the labelled headless path. A headed run needs a
window server; `browser.headed: false` keeps CI and library use headless.

