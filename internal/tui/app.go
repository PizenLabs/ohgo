package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/commit"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/recovery"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/exec"
	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/suggest"
	"github.com/PizenLabs/ohgo/internal/tokens"
	"github.com/charmbracelet/bubbles/cursor"
	tea "github.com/charmbracelet/bubbletea"
)

// Terminal-transition states for one turn. They are deliberately three-valued:
// a completed claim and a cancellation claim are both terminal, and neither can
// be rewritten by the other.
const (
	turnTerminalOpen int32 = iota
	turnTerminalCompleted
	turnTerminalCancelled
)

// Approval choices offered to the user.
//
// The conservative answer is listed last so the resting cursor lands on it:
// Move clamps at the ends, so from the default no navigation key can reach an
// affirmative answer without a deliberate move onto one. "Allow for entire
// session" is a remembered affirmative, but it still demands that deliberate
// move — it is never the resting place.
var approvalChoices = []string{"Yes", sessionApprovalChoice, "No"}

// approvalAnswer is one user decision, delivered back to a blocked tool.
type approvalAnswer struct {
	approved bool
	reason   string
}

// approvalRequest is a question the loop is blocked on.
//
// The request carries its own reply channel, which is what routes an answer to
// the specific tool that asked rather than to whichever one reads next.
type approvalRequest struct {
	toolName   string
	reason     string
	capability string
	risk       string
	summary    string
	action     string
	preview    agent.MutationPreview
	// mutating marks a state-changing call, so the dialog can accent a
	// destructive boundary differently from a read one.
	mutating bool
	answer   chan approvalAnswer
	// turnDone closes when the turn that asked is cancelled or ends. A queued
	// request from an ended turn is stale and never shown.
	turnDone <-chan struct{}
}

// teaEvent wraps a state-machine event for the Bubble Tea runtime.
type teaEvent struct{ event Event }

// approvalPrompt carries a pending approval question into Update.
type approvalPrompt struct{ request approvalRequest }

// turnFinishedMsg ends a turn command. It exists so queued prompts drain on
// the update goroutine: the turn runs off-goroutine, but only the update
// goroutine may mutate state. Draining from the turn goroutine would race the
// renderer; draining here serialises it.
type turnFinishedMsg struct {
	// suggestion is the sliced post-turn context, or nil when the turn
	// produced none. It is computed off the UI goroutine, where the turn
	// already has the committed answer and the tool outcomes.
	suggestion *suggest.Input
	// seq is the turn the context belongs to; a late reply for another turn is
	// dropped by the state reducer.
	seq int
	// executed reports the turn invoked at least one tool, which is what the
	// "auto" policy waits for.
	executed bool
}

// suggestionReadyMsg carries one settled post-turn suggestion back to the
// update goroutine. It is a message rather than a state event because the
// request lifecycle (cancellation, loss) belongs to the program.
type suggestionReadyMsg struct {
	seq        int
	suggestion suggest.Suggestion
	err        error
}

// tickMsg advances the spinner and the thinking shimmer.
type tickMsg time.Time

// spinnerInterval bounds the Braille spinner and the shimmer wave. 90ms keeps
// both readable without burning a core; stream deltas cannot spin a glyph
// faster than this.
const spinnerInterval = 90 * time.Millisecond

// frameInterval is the presentation clock. The 60 Hz cadence gives color
// transitions enough distinct frames to read as a fade; the spinner still
// advances only once per spinnerInterval.
const frameInterval = time.Second / 60

// renderFPS is the viewport paint ceiling. Token deltas can arrive hundreds of
// times a second, but the terminal only needs a coherent frame: the renderer
// keeps the latest View and paints at this rate, so stream bursts are folded
// into one repaint instead of racing the emulator with partial rows. 60 Hz
// keeps the short color ramps fluid without coupling paints to token arrival.
const renderFPS = 60

// Program drives the interactive session.
//
// It bridges two concurrency models: the agent loop calls back synchronously
// from a tool goroutine, while Bubble Tea wants message-passing. State events
// flow out through a buffered channel, and each approval carries its own reply
// channel so an answer always reaches the tool that blocked on it.
type Program struct {
	// loop runs the agent turns.
	loop *agent.Loop

	// state is the view state. It is owned by the Bubble Tea update
	// goroutine and is never touched from the loop goroutines.
	state State

	// started reports that Bubble Tea owns the state reducer. Chrome
	// publications from tool and turn goroutines then travel the event
	// channel instead of mutating state concurrently with Update.
	started atomic.Bool

	// events carries state-machine events from the loop into the UI.
	events chan Event
	// approvals carries approval questions from blocked tools.
	approvals chan approvalRequest

	// pending is the approval currently being shown. It is nil when no tool is
	// blocked, and it is only ever written from the update goroutine.
	pending *approvalRequest
	// approvalQueue holds further blocked questions in arrival order. Several
	// tool calls in one batch request approval concurrently; showing the latest
	// over the current one would strand the earlier call on an answer channel
	// no one reads. Owned by the update goroutine like pending.
	approvalQueue []approvalRequest

	// sessionAllowed records tools the user approved for the whole session
	// ("Allow for entire session"). It is written from the update goroutine
	// and read from blocked tool goroutines in ApprovalFunc, so every access
	// holds mu.
	sessionAllowed map[string]struct{}

	// done closes when Run returns. It bounds the approval bridge past
	// shutdown: a tool reaching approval after the UI is gone gets a denial
	// instead of waiting on an answer nobody will send. Never closed by hand;
	// closeDone owns it.
	done chan struct{}
	// doneOnce makes the shutdown release idempotent: Run defers it, and
	// tests drive shutdown without Run.
	doneOnce sync.Once

	// history is the running conversation. The Program owns it because
	// Loop.Run is a turn, not a session — see AGENTS.md invariant I18.
	// It is touched from turn goroutines and the update goroutine alike,
	// so every access goes through mu.
	history []agent.Message

	// termOut is where terminal mode changes are written. It is a field so a
	// test can observe the sequences without a terminal; production writes to
	// the process stdout.
	termOut io.Writer

	// mouseReporting records whether the terminal is asked for real mouse
	// events. The composition enables it unless the operator explicitly chose
	// select mode; embedded callers and tests default to off.
	mouseReporting bool
	// mouseInput holds a partial CSI sequence (including an SGR mouse report)
	// that arrived split across key reads. Bubble Tea's decoder can degrade a
	// fragmented sequence to an esc plus a KeyRunes tail; this buffer lets the
	// terminal-input boundary consume that tail instead of typing it into the
	// composer.
	mouseInput string
	// pendingEsc holds a lone ESC until the next input message proves whether
	// it begins a fragmented sequence. It is only deferred while mouse
	// reporting is on; a real Escape is dispatched by escFlushMsg or by the
	// next ordinary key.
	pendingEsc bool
	// escSeq invalidates a timer whose ESC has already been claimed or
	// dispatched.
	escSeq int
	// mouseEscSeen remembers that the immediately preceding key was ESC, so a
	// bare "[" or "[<..." tail is recognised as protocol even after the
	// deferred Escape timer has fired or in select mode where ESC dispatches
	// immediately.
	mouseEscSeen bool
	// osc tracks an unterminated OSC sequence (for example a terminal reply
	// to a colour query) so its payload is consumed instead of typed.
	osc bool
	// oscEsc remembers that an ESC inside an OSC sequence may be the first
	// byte of the ST terminator (ESC \).
	oscEsc bool
	// mouseEvents counts semantic reports recovered from printable runes.
	// mouseReports counts every semantic report applied, including the whole
	// ones Bubble Tea decoded itself. They are diagnostics for tests and trace
	// output, never rendered.
	mouseEvents  int
	mouseReports int
	// eventsApplied and viewsRendered are cadence diagnostics: one Update
	// can fold many runtime events into one state transition, while Bubble
	// Tea's renderer paints at its own cadence from the latest View.
	// They are never rendered.
	eventsApplied int
	viewsRendered int
	// lastSpinnerAt is the last instant the shared spinner advanced. The
	// presentation clock ticks every frameInterval; the spinner keeps its
	// slower 90ms cadence.
	lastSpinnerAt time.Time

	// live is the output-first presenter, set by RunLive and nil otherwise.
	// When it is set, View returns only the live region and transcript blocks
	// leave through the renderer as print lines — see live.go.
	live *livePainter

	// promptHistory is the durable prompt store, if one was supplied. It is
	// read when the program starts and appended to for every turn that
	// actually reaches the agent, never for a draft or a ghost suggestion.
	promptHistory PromptHistory
	// promptScratch owns ephemeral oversized-prompt files for this process.
	// Nil keeps large prompts entirely in memory, which is the safe default
	// for embedded hosts.
	promptScratch PromptScratch

	// transcriptIndex, viewport, and transcriptFrame are the retained
	// full-screen projection: document geometry, scroll position, and the
	// rows of the frame about to paint. They are UI-goroutine owned.
	transcriptIndex *TranscriptLayout
	viewport        ViewportTracker
	transcriptFrame *transcriptFrame

	// drag is the in-progress application-owned selection. It lives only
	// between a press inside the transcript and the matching release.
	drag *dragState
	// clipboard encodes logical text for the terminal. Nil disables copying
	// (dumb terminal or OHGO_CLIPBOARD=off); no external process is ever used.
	// Emission writes the encoded sequence synchronously to termOut, so
	// Copied means the bytes reached the terminal transport, not a queue.
	clipboard func(string) string
	// browserFocus brings the live headed browser window forward. Nil when no
	// live browser is registered; /browser then reports the limitation.
	browserFocus func() error
	// browserStop closes the live browser session and reports whether one was
	// active. Nil when the host has no live browser capability.
	browserStop func() bool
	// traceFn receives lightweight UI events when diagnostics are enabled.
	traceFn func(string)
	// lastFollowing and lastScrollSeq detect transitions for instrumentation.
	lastFollowing bool
	lastScrollSeq int

	// cancelTurn aborts the in-flight turn, if any. Set when a turn starts,
	// cleared when it ends, guarded by mu for the same reason as history.
	cancelTurn context.CancelFunc
	// turnCtx is the context cancelled with cancelTurn. ApprovalFunc selects on
	// its Done channel so a turn interruption releases a tool blocked on an
	// approval the UI will no longer answer. Guarded by mu.
	turnCtx context.Context
	// turnTerminal is the turn's terminal-transition linearization point.
	// Cancellation stores CANCELLED; the post-run transition claims OPEN with
	// a compare-and-swap before it persists COMPLETED. Whichever operation
	// wins, the other observes it: a cancel that lands before the claim turns
	// the action into PAUSE, and a claim that lands first is a completion the
	// cancellation arrived after.
	turnTerminal atomic.Int32
	// beforeTaskTransition is a deterministic test seam for the exact
	// window between "not cancelled" and the terminal claim. Production never
	// sets it.
	beforeTaskTransition func()
	// mu guards history and cancelTurn across the update and turn goroutines.
	mu sync.Mutex

	// sessionStart, sessionIn, and sessionOut are the live session's
	// progressive-disclosure telemetry: when the first turn began and the
	// measured input/output tokens accumulated since. They are guarded by mu
	// because the turn goroutine samples them while the update goroutine
	// resets them at a session boundary (/clear, resume). Zero sessionStart
	// means no turn has run; /usage remains the lifetime ledger and is
	// deliberately not consulted here.
	sessionStart time.Time
	sessionIn    int
	sessionOut   int

	// window is the context window used for the budget display.
	window int
	// verificationBoundaryTurns overrides the projector's default
	// verification-boundary turn cap when positive. Settled before a turn
	// begins.
	verificationBoundaryTurns int
	// sourceSyntax is the host-supplied parser-backed final source check.
	// The TUI does not construct capabilities; the composition installs the
	// checker through WithSourceSyntax.
	sourceSyntax func(root string, paths []string) []agent.SourceSyntaxIssue
	// (windowTokens below prefers the loop's live allocation, which a local
	// provider may raise after the constructor value was captured.)

	// store and session persist the transcript. Both nil means the program is
	// running without persistence, which is a valid mode for a throwaway or
	// embedded session.
	store   *session.Store
	session *session.Session
	// sessionTaskID is the task currently bound to the active session in that
	// session's fact log. It is presentation/runtime bookkeeping for emitting
	// bind/detach boundary facts exactly once per transition; the durable
	// binding lives in the session fact log. Guarded by mu.
	sessionTaskID string

	// setModel switches the loop's model. currentModel reads it back for the
	// status line. Both nil-safe: a program built without them reports
	// "model switching is unavailable" rather than panicking on /model.
	setModel     func(id string) error
	currentModel func() string
	// currentEffort reports the active thinking effort for the header badge.
	// Nil means unknown: the badge reflects Status.Effort and any variant
	// suffix in Status.Model rather than inventing a level.
	currentEffort func() string

	// listSessions, openSession, listModels and listJobs feed the selection
	// overlays. Each nil-safe: without a provider the command reports the
	// feature unavailable instead of failing. They are functions because the
	// program owns neither the session store, the catalog, nor the tool set.
	listSessions func() ([]SessionItem, error)
	openSession  func(id int64) (*session.Session, OpenedSession, error)
	// commitHooks own the dedicated /commit workflow. commitRequest is the
	// proposal awaiting a human answer; commitRunning is the one execution in
	// flight; commitProposing marks a read-only proposal generation; and
	// commitEditing is the composer-backed message editor. All are touched
	// only by the update goroutine.
	commitHooks     CommitHooks
	commitRequest   *commit.Request
	commitRunning   bool
	commitProposing bool
	commitEditing   bool
	// commitCancel aborts an in-flight proposal request with a cause, so the
	// failure can distinguish user cancellation from session shutdown and
	// supersession. Execution is never cancelled here: a Git commit that
	// already started must report its real outcome rather than pretend it was
	// abandoned.
	commitCancel context.CancelCauseFunc
	// commitSeq invalidates a proposal that was generated against a session
	// the user has since left, or a proposal the user cancelled.
	commitSeq int
	// commitPlan is the current automatic logical commit plan. commitAuto is
	// true for the whole /commit -a walk; commitAutoDone counts verified
	// commits; commitAutoTotal is the last published plan size.
	commitPlan         *commit.Plan
	commitAuto         bool
	commitCompact      bool
	commitAutoDone     int
	commitAutoTotal    int
	commitStaleRetries int
	commitPlanPropose  func(context.Context, *commit.Plan, string) (*commit.Request, error)
	// sessionActions are the Session Manager's write operations. Every field
	// is nil-safe: a missing hook reports the action unavailable rather than
	// pretending it succeeded.
	sessionActions SessionActions
	listModels     func() []string
	// listModelOptions is the enriched roster behind the /model picker:
	// native ids plus preformatted context/price/capability detail built by
	// the caller, which owns the catalog. Preferred over listModels when set.
	listModelOptions func() []ModelOption
	listJobs         func() []JobItem
	// listMentions lists workspace paths for the "@" trigger. Nil disables
	// file completion, leaving "@" a literal character. It is called once per
	// session, when the first "@" token appears.
	listMentions func() []string
	// readMention reads one workspace-relative file for "@" context
	// injection. Nil disables context resolution, leaving "@" a pure
	// completion affordance. It is called on the turn goroutine, once per
	// reference per submitted prompt.
	readMention func(path string) (string, error)
	// readMentionImage validates and returns one workspace-relative image for
	// "@" image input. Nil means image references are reported as unavailable,
	// never read as text. It is separate from readMention because observation
	// is a different capability from text context.
	readMentionImage func(path string) (ai.ImageContent, error)
	// mentionsLoaded records that the "@" roster was installed, so a session
	// that references files walks the workspace at most once.
	mentionsLoaded bool
	// completionRoot and completionResolver provide the pre-run target
	// evidence for a mutation request. Nil means the program was built without
	// semantic completion wiring; a targeted mutation then becomes reviewable
	// rather than being trusted. They are installed by the host, which owns
	// the workspace root and the existing symbol index.
	completionRoot string
	// workspaceDirtyPaths lists pre-existing working-tree changes measured at
	// startup for the runtime orientation block; never evidence or authority.
	workspaceDirtyPaths []string
	completionResolver  agent.StructuralResolver
	// lastJobs remembers the listed jobs so choosing one can show its
	// output. It is only touched from the update goroutine.
	lastJobs []JobItem
	// onThemeChanged persists a theme preference. Nil means session-only.
	onThemeChanged func(theme string)
	// detectAppearance reports the host appearance for the Auto preference.
	// Nil disables detection and makes Auto use the documented fallback.
	detectAppearance func() (theme string, ok bool)
	// lastAppearanceCheck throttles the Auto poll. It is updated when a probe
	// is dispatched, never during a render.
	lastAppearanceCheck time.Time
	// appearanceSeq invalidates a probe whose preference changed while it ran.
	appearanceSeq uint64
	// gitStatus reads the host's measured repository state for the workspace
	// footer. Nil leaves the startup snapshot as the only repository fact.
	// The host owns Git discovery and installs the reader before Run (or when
	// onboarding creates the repository).
	gitStatus func() GitStatus
	// gitSeq pairs an in-flight measurement with its request so a stale
	// result cannot overwrite newer chrome.
	gitSeq uint64
	// gitRefreshing reports that a measurement command is in flight.
	gitRefreshing bool
	// gitRefreshQueued records a refresh requested while one was in flight, so
	// a commit that finishes behind a running measurement is not lost.
	gitRefreshQueued bool
	// gitStatusStale marks repository state ohgo changed that the next frame
	// must re-read.
	gitStatusStale bool
	// lastGitPoll throttles the periodic poll. Update-goroutine-owned.
	lastGitPoll time.Time
	// onTaskRailChanged persists the task-rail preference. Nil means
	// session-only, which is also the safe default for embedded hosts.
	onTaskRailChanged func(enabled bool)
	// onAgentTxChanged persists and applies the legacy binary boundary.
	// agentTxState projects the current effective status when /settings opens.
	onAgentTxChanged func(enabled bool) (status string, locked bool, err error)
	agentTxState     func() (status string, locked bool)
	// onAgentTxPolicyChanged persists and applies the disabled/auto/enabled
	// task-selection policy. agentTxPolicyState projects policy plus runtime
	// status whenever /settings opens.
	onAgentTxPolicyChanged func(policy string) (nextPolicy, status string, locked bool, err error)
	agentTxPolicyState     func() (policy, status string, locked bool)
	// onAgentTxRunStart evaluates the per-run auto policy once before the loop
	// runs and returns the resolved choice label for the status/footer.
	onAgentTxRunStart func(workspace.IntentContract, string) string
	// agentTxGuard holds the pending uncommitted transaction warning seams.
	agentTxGuard AgentTxGuardHooks
	// pendingTxContinuation is the deferred turn or /new action resumed after
	// the human resolves the pending-transaction warning.
	pendingTxContinuation func() tea.Cmd
	// onCleanupChanged persists the retention preferences; onCleanupRun
	// executes the immediate manual pass. Both are host-owned seams.
	onCleanupChanged func(autoPrune bool, keepRecent int)
	onCleanupRun     func(keepRecent int, activeSessionID int64) (int, error)

	// usage accumulates token totals for /usage. Nil means unavailable.
	usage *agent.UsageLog
	// compactor summarises history for /compact. Nil means unavailable.
	compactor Compactor
	// doctor runs diagnostics for /doctor. Nil means unavailable.
	doctor DoctorFunc
	// providers lists credential status for the /usage inspector. Nil means
	// the provider roster renders as unknown.
	providers ProvidersFunc
	// probe checks the current endpoint when /usage opens. Nil skips probing.
	probe ProbeFunc
	// symbolStatus reports the optional code-index status for the /status
	// card's SYMBOL ENGINE section. Nil (the default) hides the section so
	// the card never invents an engine that is not wired.
	symbolStatus func() StatusEngine
	// mcp inspects the session's configured MCP servers. Zero value reports
	// MCP unavailable rather than opening a second registry.
	mcp MCPHooks
	// lsp is the optional language-server roster projected into the sidebar.
	// The TUI owns no server process; the host reports only what is attached.
	lsp LSPHooks
	// mcpBefore records each server's actual enabled state when the /mcp
	// manager opened, so Enter applies only rows the user changed and Esc can
	// discard the rest. Update-goroutine-owned.
	mcpBefore map[string]bool
	// deleter removes saved credentials for /disconnect. Nil means unavailable.
	deleter CredentialDeleter
	// connect drives the /connect setup flow. Zero value reports each step
	// unavailable rather than panicking.
	connect ConnectHooks
	// flow tracks an in-progress setup. Update-goroutine-owned, like pending.
	flow *connectFlow

	// catalog feeds the /model picker with live data. Snapshot answers
	// instantly from bundled plus cached rows; Refresh fetches in the
	// background and reports through a Bubble Tea command, never blocking
	// the event loop. Zero value degrades to the legacy listers below.
	catalog CatalogHooks
	// catalogCtx bounds an in-flight catalog refresh to the program's
	// lifetime. It is cancelled by closeDone, so quitting does not leave a
	// provider fetch running behind a dead UI.
	catalogCtx context.Context
	// catalogCancel releases catalogCtx. Nil-safe for a zero Program.
	catalogCancel context.CancelFunc
	// modelRefreshing records that a catalog refresh is in flight. It
	// survives the picker closing, so reopening /model reuses the running
	// refresh instead of fanning out another one.
	modelRefreshing bool
	// modelControl feeds and persists the /model control plane. Its zero
	// value means the plane is unavailable and /model falls back to the
	// picker; the program never owns durable configuration itself.
	modelControl ModelControlHooks
	// modelSeq is the latest catalog refresh generation. Older, slower
	// responses carry a trailing Seq and are dropped, never applied.
	modelSeq int
	// pickerRestore holds composer text to put back when a modal opened over
	// typing (slash-tab discovery: the picker or the Command & Help Center)
	// closes without choosing.
	pickerRestore string
	// pickerRestoreSet marks pickerRestore as deliberate: an empty restore
	// is still a restore, distinct from "no restore".
	pickerRestoreSet bool

	// support runs an ephemeral $sup query on the SUP role's model. Nil
	// means the surface is unavailable, in which case $sup is treated as an
	// ordinary prompt. Its conversation never reaches the store or history.
	// The onDelta callback streams answer chunks; it may be nil.
	support func(ctx context.Context, question string, onDelta func(string)) (string, error)

	// supportInfo reports the effective SUP model reference and effort for
	// display. Nil means unknown: the overlay says so rather than
	// fabricating it.
	supportInfo func() (model, effort string)

	// supportCancel aborts the in-flight support turn, if any. Guarded by
	// mu like cancelTurn.
	supportCancel context.CancelFunc

	// suggest requests one post-turn next-step suggestion from the SUP
	// worker. Nil means the feature is unavailable and the ordinary history
	// completion remains. It runs off the update goroutine and keeps no
	// conversation.
	suggest func(ctx context.Context, input suggest.Input) (suggest.Suggestion, error)
	// suggestionCancel aborts the in-flight suggestion request. It is
	// cancelled when the user submits a prompt, clears the session, or
	// invokes the support surface, so a background request never outlives the
	// user's direct action. Guarded by mu.
	suggestionCancel context.CancelFunc
	// onSuggestionModeChanged persists the adaptive-suggestion policy. Nil
	// keeps the setting session-only for tests and embedded hosts.
	onSuggestionModeChanged func(mode string)
	// onFinalSyntaxFallbackChanged persists the opt-in non-cgo JS/TS final
	// syntax fallback. Nil keeps the toggle session-only.
	onFinalSyntaxFallbackChanged func(enabled bool)

	// turnSeq issues turn identities. Guarded by mu: runTurn increments it
	// off the update goroutine while cancelTurnNow reads state on it.
	turnSeq int
	// turnWorkspaceLock pins the in-flight turn to the authority the human
	// chose, including a kept ASK decision that must stay read-only even when
	// the open task's persisted contract grants more. Empty means the turn is
	// not explicitly locked. Guarded by mu.
	turnWorkspaceLock workspace.Workspace
	// turnSuggestion and turnExecuted carry the settled turn's sliced context
	// from runTurn (off the UI goroutine) to the turnFinishedMsg handler, which
	// owns the decision to request. Guarded by mu.
	turnSuggestion *suggest.Input
	turnExecuted   bool

	// workspace hooks route /ask, /fuzz, /build through the CLI-owned
	// authority seam. The TUI never changes authority itself: it calls
	// Switch, which owns validation, the runtime, persistence, and chrome.
	workspace WorkspaceHooks

	// recovery is the host's workspace recovery authority. Nil means recovery
	// is unavailable, in which case /undo and /redo report that rather than
	// silently doing nothing. The program never builds a checkpoint itself:
	// the journal is handed to the loop per turn, and Undo/Redo are invoked
	// only from the explicit slash commands.
	recovery Recoverer

	// shell wires the "!" escape: the process runner and the mutation
	// classifier the ASK gate consults. Its zero value reports the feature
	// unavailable rather than shelling out to an unwired process.
	shell ShellHooks

	// shellCancel aborts the in-flight escape, guarded by mu.
	shellCancel context.CancelFunc
	// shellCancelSeq is the run identity shellCancel belongs to, so a
	// finishing run cannot clear a newer run's handle.
	shellCancelSeq int
	// shellSeq issues escape run identities. Guarded by mu.
	shellSeq int
	// pendingEscape is the command awaiting confirmation. It is owned by the
	// update goroutine, like pending.
	pendingEscape string

	// wizard is the onboarding dialog for uninitialized projects, set by
	// SetInitWizard. While non-nil it owns the keyboard and the middle of
	// the screen; header and footer keep rendering from state. It is
	// update-goroutine-owned, like pending and flow.
	wizard *InitWizardModel
	// wizardHooks commits or abandons the wizard's decisions. See
	// InitWizardHooks for the goroutine contract.
	wizardHooks InitWizardHooks

	// updateFn is the explicit update authority behind /update. Nil reports
	// the command unavailable: the TUI never owns release resolution,
	// download, verification, or installation itself.
	updateFn UpdateFunc
	// updateRunning guards against a second explicit update racing the first.
	// It is update-goroutine-owned, like pending and flow.
	updateRunning bool
	// ackPostUpdate persists the post-update acknowledgement. It is invoked
	// only after the What's New card was actually presented and the user
	// pressed Enter; a nil function is a test seam that still dismisses the
	// in-memory card. Update-goroutine-owned.
	ackPostUpdate func() error
	// openURL hands an external release page to the user's browser. Nil
	// reports the action unavailable rather than spawning a process the TUI
	// does not own. Update-goroutine-owned.
	openURL func(string) error

	// task is the durable task continuity layer, nil-safe. When set, runTurn
	// records lifecycle boundaries (turn start, interruption, completion,
	// failure) and the transcript projects the task state. It is bookkeeping
	// only: the loop remains the execution owner and the task layer grants no
	// authority (see TaskHooks).
	task TaskHooks
	// experience is the optional execution-experience layer. It is advisory
	// only: the advisor may reorder offered tools and add bounded hints, and
	// the turn boundary may record a structured observation. It never owns
	// authority, evidence, completion, or the task lifecycle.
	experience ExperienceHooks
	// autonomy is the optional policy and ledger inspection surface. It is
	// presentation only: the host owns the policy, and no UI action here can
	// change authority or promote a candidate.
	autonomy AutonomyHooks
	// reasoningSelect is the host's per-turn reasoning policy. Nil keeps the
	// role's configured reasoning; a selector returns the provider-native
	// setting the loop should use for this turn.
	reasoningSelect ReasoningSelector
	// lastTaskDecision records why the last turn attached, detached, or
	// started a task: NEW_SESSION, NEW_BOUNDARY, EXPLICIT_RESUME, NEW_INTENT,
	// TASK_DETACH, TASK_COMPLETE, or NO_TASK. It is diagnostics for /audit and
	// tests, never shown as a blocking prompt. Guarded by mu because runTurn
	// writes it off the update goroutine.
	lastTaskDecision string
	// freshTaskBoundarySession marks the first task intent in a session created
	// by /new. It prevents that intent from matching an older resumable task;
	// task state itself remains solely owned by the continuity controller.
	// Guarded by mu.
	freshTaskBoundarySession int64
	// ambiguousPrompt is the prompt held by the ambiguous-continuation picker
	// (PickerAmbiguousTask). Choosing a task resumes it and runs this prompt;
	// choosing the new-task row starts it fresh; Esc restores it to the
	// composer. Guarded by mu because runTurn stores it off the update
	// goroutine and the picker handler consumes it there.
	ambiguousPrompt string
	// lastParkedTaskID is the review or paused task parked at the last turn
	// boundary. /retry is an explicit continuation and may resume exactly this
	// task; an ordinary prompt never consumes it. Guarded by mu.
	lastParkedTaskID string
	// proposal is the human's decided proposal awaiting or serving its turn.
	// It is set when a proposal is resolved and consumed by the released turn
	// (plus explicit continuations of the same execution). A new intent clears
	// it; a session boundary drops it. Nil means no decision stands. Guarded
	// by mu: resolveProposal writes it on the update goroutine while runTurn
	// and submit read it off-goroutine.
	proposal *ProposalResolution
	// newSessionCreating guards picker Enter against double creation: the
	// picker closes before the session is made, so a second Enter finds no
	// picker and cannot create a second session. Update-goroutine-owned.
	newSessionCreating bool
}

// WorkspaceHooks route workspace commands through their owner.
//
// Current reports the workspace in force (e.g. "build"); Switch moves the
// session to the named workspace at a turn boundary. PrepareTurn derives the
// authority for one turn from its request text. All are nil-safe: a program
// built without them reports the feature unavailable.
type WorkspaceHooks struct {
	// Current names the workspace in force.
	Current func() string
	// Switch moves the session to the named workspace.
	Switch func(name string) error
	// SwitchWithReason is the control-plane handoff seam. It moves the session
	// through the same owner as Switch and records why the authority moved plus
	// the measured workspace state, when the caller has one. Nil falls back to
	// Switch; the transition still happens, with the generic explicit-switch
	// record.
	SwitchWithReason func(name, reason, workspaceState string) error
	// PrepareTurn validates a turn's request against the active authority and
	// reports a refusal before the model is called. It never changes authority.
	PrepareTurn func(text string) TurnAuthority
	// ExecutionContract reports the master task's persistent authority. It is
	// a read: the current role remains the live gate, and a contract cannot
	// admit a call. Nil derives the contract from the active role.
	ExecutionContract func() workspace.ExecutionContract
	// Predict classifies a turn's request and reports the safe workspace
	// transition its owner would propose, if any. It must not change
	// authority: the program calls it before deciding a turn, so a proposal
	// can never move the runtime by being computed. taskOwned reports that the
	// open task owns the prompt (a follow-up or role continuation), which lets
	// the host read the task's persistent execution authority; a new objective
	// must not inherit another task's grant. Nil disables transition proposals
	// entirely.
	Predict func(text string, taskOwned bool) (TurnTransition, bool)
	// Handoff is the owner's tool-boundary capability seam. Before a tool
	// call executes, it may move the session to a workspace that holds the
	// capability the call needs and report that authority moved. The program
	// installs it on the loop unchanged: policy and the live gate stay with
	// the owner, and the loop never grants a capability itself.
	Handoff func(call ai.ToolCall, tool agent.Tool, args map[string]any) (moved bool)
	// RestoreTaskAuthority realigns the live workspace with the open task's
	// persisted authority contract. A task-owned turn calls it before the
	// model is asked, because a new session, a restored workspace, or a
	// different model must not change what the task is allowed to do. It is
	// the owner's decision, not the program's: the program only asks, and a
	// nil hook leaves the live role as the task's only failing evidence.
	RestoreTaskAuthority func() error
	// RequestRequirement is the context-aware router seam. The host supplies
	// the open task, plan operation, and prior user register; nil falls back
	// to the package-level request analyzer with the task projection.
	RequestRequirement func(text, previousUser string) workspace.Requirement
	// RequestContract is the matching completion-contract seam. It resolves
	// active plan execution and bounded deictic follow-ups through the same
	// context as RequestRequirement.
	RequestContract func(text, previousUser string) workspace.IntentContract
}

// Proposal kinds carried by TurnTransition.
const (
	// TransitionKindWorkspace moves the session between authorities.
	TransitionKindWorkspace = "workspace"
	// TransitionKindAmbiguous requires an explicit workspace choice before the
	// request is admitted.
	TransitionKindAmbiguous = "ambiguous"
	// TransitionKindProposal is a request-derived decision about the execution
	// path. Authority does not move; the human resolves the decision through
	// the same permission surface a tool approval uses.
	TransitionKindProposal = "proposal"
	// TransitionKindHandoff moves the session to a stronger authority. It
	// always requires explicit approval: classification can request a handoff,
	// never grant one.
	TransitionKindHandoff = "handoff"
)

// TurnTransition is the UI projection of one pending decision: a workspace
// transition or a request-derived proposal.
//
// It is a request, not a decision: the program stores it for presentation and
// acts only after the user answers. The workspace fields project
// workspace.TransitionDecision; Proposal projects workspace.Proposal. Both are
// projections, never second policies, and Strength stays a level rather than a
// score (I12).
type TurnTransition struct {
	// Kind names the decision. Empty is treated as a workspace transition so
	// a producer that predates proposals keeps its meaning.
	Kind string
	// Current and Proposed are workspace labels, e.g. "BUILD" and "ASK".
	// They are meaningful for the workspace kind only.
	Current  string
	Proposed string
	// CurrentAccent and ProposedAccent are the semantic workspace accents from
	// the owner, so the dialog never hardcodes a colour.
	CurrentAccent  string
	ProposedAccent string
	// Proposal is the request-derived decision for the proposal kind.
	Proposal *workspace.Proposal
	// Handoff is the transition payload for the handoff kind. It is filled
	// from the durable task record before the decision is presented, so the
	// human sees exactly what will be carried.
	Handoff *HandoffView
	// Intent is the classified request, e.g. "READ".
	Intent string
	// Strength is the classifier's evidence level, e.g. "strong".
	Strength string
	// Question is the heading, e.g. "Switch to ASK?".
	Question string
	// Reason is the one-line explanation under the heading.
	Reason string
	// Model is the target role's model reference for an automatic handoff
	// signpost. Empty when the host could not resolve it.
	Model string
	// Automatic means the control plane already selected this execution
	// workspace handoff and the program may apply it without asking. The
	// policy decides it; the program only calls the owner seam.
	Automatic bool
}

// ProposalResolution is a human's decided proposal: trusted control-plane
// state, not conversational text.
//
// It is recorded when the human resolves a proposal and consumed by the turn
// that resolution releases (plus explicit continuations of the same
// execution). Because it lives outside the transcript and the model input, the
// model can neither invent it nor reinterpret its provenance.
type ProposalResolution struct {
	// Option is the chosen option identity.
	Option string
	// Label is the human-facing choice.
	Label string
	// Directive is the execution constraint the choice establishes. Empty
	// means the human delegated the decision.
	Directive string
	// Dimension is the unresolved axis the human resolved.
	Dimension workspace.ProposalDimension
	// Subject is the requested work the question named.
	Subject string
	// Question is the exact question the human answered.
	Question string
	// Request is the exact user text this decision answers.
	Request string
}

// TurnAuthority is the workspace owner's validation result for one turn.
type TurnAuthority struct {
	// Active is the session's persistent workspace label, e.g. "BUILD".
	Active string
	// Intent is the classified request, e.g. "READ".
	Intent string
	// Blocked reports the turn must not run.
	Blocked bool
	// Reason explains a block in user-facing terms.
	Reason string
}

// SetWorkspaceSwitcher installs the owner behind /ask, /fuzz, /build.
func (p *Program) SetWorkspaceSwitcher(hooks WorkspaceHooks) {
	p.workspace = hooks
	if p.loop != nil {
		// The loop holds the hook, not the policy: a capability request is
		// answered by the owner, which may move the live gate. Re-evaluating
		// the call afterwards is the loop's only responsibility.
		p.loop.SetWorkspaceHandoff(hooks.Handoff)
	}
}

// ShellHooks wire the "!" escape to the local shell and to the authority
// classifier.
//
// Both are functions because the TUI owns neither the process runner nor the
// capability policy: the CLI does. A zero value disables the escape, which the
// program reports rather than silently sending the line to the model.
type ShellHooks struct {
	// Run executes a command in the workspace and streams output chunks.
	Run func(ctx context.Context, command string, onChunk func(string)) (exec.EscapeResult, error)
	// Mutates reports whether a command provably changes the workspace. It
	// gates the ASK confirmation; nil means "assume mutating", so ASK always
	// asks rather than running a possible mutation unconfirmed.
	Mutates func(command string) bool
	// Authorize is the security decision for a human-initiated command. When
	// set it replaces the Mutates/Decide path: allowed=false refuses with the
	// reason, confirm=true asks the human, and allowed=true/confirm=false runs
	// directly. The escape therefore crosses the same boundary as a tool call
	// instead of executing beside it.
	Authorize func(command string) (allowed bool, confirm bool, reason string)
}

// SetShellEscape installs the shell escape behind the "!" prefix.
func (p *Program) SetShellEscape(hooks ShellHooks) {
	p.shell = hooks
}

// modelsRefreshedMsg carries an async catalog refresh into Update.
type modelsRefreshedMsg struct {
	// seq pairs the result with its refresh generation.
	seq int
	// snapshot is the merged roster to show.
	snapshot CatalogSnapshot
	// errMsg carries failure as text; empty means success.
	errMsg string
}

// NewModelsRefreshedMsg packages an async catalog result for the Bubble Tea
// runtime. Refresh hooks live outside tui (which owns no network), so they
// report through this constructor rather than the unexported message.
func NewModelsRefreshedMsg(seq int, snapshot CatalogSnapshot, errMsg string) tea.Msg {
	return modelsRefreshedMsg{seq: seq, snapshot: snapshot, errMsg: errMsg}
}

// CatalogHooks feeds the /model picker with live catalog data.
//
// Snapshot must be cheap and synchronous (bundled plus cached rows);
// Refresh runs off the update goroutine and delivers through the returned
// command. Both are nil-safe: without them the picker serves the legacy
// listers with no freshness claims.
type CatalogHooks struct {
	// Snapshot returns the instant roster with its origin and staleness.
	Snapshot func() CatalogSnapshot
	// Refresh fetches the live catalog for seq and reports back a
	// modelsRefreshedMsg. It must not touch Program state: the message
	// path owns that.
	Refresh func(ctx context.Context, seq int) tea.Cmd
	// Warm runs once after the first frame and revalidates a stale disk
	// catalog in the background. It returns nil when every provider is fresh,
	// so a warm start performs no network work. The result is ignored when no
	// surface is open; the backend still publishes the refreshed generation.
	Warm func(ctx context.Context, seq int) tea.Cmd
}

// SetCatalogHooks installs live catalog sourcing behind the /model picker.
func (p *Program) SetCatalogHooks(hooks CatalogHooks) {
	p.catalog = hooks
}

// ModelControlHooks feed and persist the /model control plane.
//
// They are functions because the program owns neither the catalog, the
// configuration authority, nor the runtime: the CLI does. Passing them in
// keeps the TUI free of durable configuration, which is the whole point of the
// split — an interactive change and a direct settings edit converge on the
// same authority because both go through it.
type ModelControlHooks struct {
	// Providers lists the provider pane, including the synthetic All row.
	Providers func() []ProviderRow
	// Roles returns the effective role assignments to display.
	Roles func() []RoleAssignment
	// ActiveRole names the role an Enter applies to by default (normally the
	// session's own role).
	ActiveRole func() string
	// Assign validates, persists through the configuration authority, and
	// applies an assignment to the runtime when it targets the active role.
	// It returns the applied assignment and the refreshed role roster, so the
	// UI never guesses what was accepted.
	Assign func(update RoleAssignment) (RoleAssignment, []RoleAssignment, error)
	// SetEffort validates and persists a thinking level for one role without
	// rebinding its model. It is the seam /effort writes through; an empty
	// level clears the role override and an Auto level selects demand. Nil
	// means /effort reports configuration unavailable.
	SetEffort func(role, effort string) (RoleAssignment, []RoleAssignment, error)
	// Effort reports the effective model, ladder, and effort mode for one
	// role's /effort card. The active role uses the live model, so the card
	// never offers a level the next request would reject. Optional; nil falls
	// back to the general Roles roster.
	Effort func(role string) RoleAssignment
	// EffectiveWindow reports the runtime context window after an apply, so
	// the status line does not keep a stale budget. Optional.
	EffectiveWindow func() int
	// SaveKey persists an API key for a provider through the credential
	// authority (the file store). Nil means saving is unavailable; the
	// prompt reports it rather than losing the typed key silently.
	SaveKey func(provider, key string) error
	// Endpoints returns the configured custom endpoints from the global
	// configuration authority. It is the only source for the Custom pane.
	Endpoints func() []EndpointOption
	// SaveEndpoint validates and atomically persists one endpoint in the
	// global configuration, then refreshes the registry so the model roster
	// is derived from the same authority. An empty Key creates a new endpoint.
	SaveEndpoint func(draft EndpointDraft) ([]EndpointOption, error)
	// DeleteEndpoint removes one endpoint from the global configuration and
	// the derived registry. It returns the remaining endpoints.
	DeleteEndpoint func(key string) ([]EndpointOption, error)
	// ProbeEndpoint checks an endpoint's reachability, credential, and model
	// discovery. It is evidence only: it never writes configuration.
	ProbeEndpoint func(ctx context.Context, draft EndpointDraft) EndpointProbeResult
}

// SetModelControl installs the model control plane behind /model. Without it,
// /model falls back to the legacy picker, so a caller that has not wired the
// plane keeps yesterday's behaviour rather than a broken surface.
func (p *Program) SetModelControl(hooks ModelControlHooks) {
	p.modelControl = hooks
}

// SetUsageLog installs the ledger behind /usage and the loop's per-request
// cache samples.
//
// Both halves are the same ledger on purpose: cache locality is a property of
// consecutive requests, so it has to be measured where the requests are built,
// not reconstructed from turn totals after the fact.
func (p *Program) SetUsageLog(log *agent.UsageLog) {
	p.usage = log
	if p.loop != nil {
		p.loop.SetUsageLog(log)
	}
	// The schedule is already installed by the harness, so a free model can
	// name itself before the first turn; a paid model waits for a measured
	// count rather than rendering a fabricated zero.
	p.publishSessionUsage()
}

// SetCompactor installs the production compaction backend behind /compact.
func (p *Program) SetCompactor(compact Compactor) {
	p.compactor = compact
}

// SetRecovery installs the workspace recovery authority behind /undo and
// /redo, and the journal the loop uses to checkpoint agent edits.
//
// It is one seam because the two halves must agree: the journal records into
// the same session timeline that the commands move through.
func (p *Program) SetRecovery(recoverer Recoverer) {
	p.recovery = recoverer
}

// SetCommitHooks installs the dedicated /commit workflow. Both hooks are
// required for the command to run; a nil pair reports it unavailable rather
// than inventing a fallback through the normal agent path.
func (p *Program) SetCommitHooks(hooks CommitHooks) {
	p.commitHooks = hooks
}

// SetDoctorFunc installs diagnostics behind /doctor.
func (p *Program) SetDoctorFunc(doctor DoctorFunc) {
	p.doctor = doctor
}

// SetProvidersFunc installs the credential roster behind the /usage
// inspector's provider status section.
func (p *Program) SetProvidersFunc(providers ProvidersFunc) {
	p.providers = providers
}

// SetProbeFunc installs the endpoint check that /usage runs when it opens.
func (p *Program) SetProbeFunc(probe ProbeFunc) {
	p.probe = probe
}

// SetSymbolStatusFunc installs the optional code-index status reporter behind
// the /status card's SYMBOL ENGINE section. Nil (the default) hides the
// section: an engine the runtime does not have is never claimed.
func (p *Program) SetSymbolStatusFunc(status func() StatusEngine) {
	p.symbolStatus = status
}

// SetMCPHooks installs the MCP inspector behind /mcp and publishes the cheap
// integration snapshot the sidebar renders. It never connects to a server.
func (p *Program) SetMCPHooks(hooks MCPHooks) {
	p.mcp = hooks
	p.syncIntegrations()
}

// SetCredentialDeleter installs removal behind /disconnect.
func (p *Program) SetCredentialDeleter(deleter CredentialDeleter) {
	p.deleter = deleter
}

// SetConnectHooks installs the guided setup behind /connect.
func (p *Program) SetConnectHooks(hooks ConnectHooks) {
	p.connect = hooks
}

// ProgramOption configures a Program at construction.
type ProgramOption func(*Program)

// PromptHistory is the durable store behind up-arrow recall and inline
// suggestions.
//
// The program only needs the loaded entries and an append hook, so a test can
// substitute a fake and a failed file never has to be simulated.
type PromptHistory interface {
	// Entries returns the persisted prompts, oldest first.
	Entries() []string
	// Add records a submitted prompt. It must not block the update
	// goroutine on file I/O.
	Add(prompt string)
}

// PromptScratch is the ephemeral store for oversized prompts.
//
// Offload compresses the prompt, writes it, and returns the bytes read back
// from the file, which the turn sends directly as its user payload. No tool
// call is involved: the file is an archival/lifecycle artifact, not a second
// retrieval step. The durable history copy remains the raw prompt.
// ReleaseSession removes the files belonging to one closed conversation;
// ReleaseAll is the process-shutdown path.
type PromptScratch interface {
	// ShouldOffload reports whether prompt crosses the hybrid thresholds.
	ShouldOffload(prompt string) bool
	Offload(sessionID int64, prompt string) (path, text string, offloaded bool, err error)
	ReleaseSession(sessionID int64) error
	ReleaseAll() error
}

// promptHistoryFlusher is implemented by stores that buffer appends. Shutdown
// flushes them so a prompt submitted immediately before quit is not lost.
type promptHistoryFlusher interface {
	Flush() error
}

// WithPromptHistory seeds recallable history from a durable store and records
// every submitted prompt back into it.
//
// Loading happens here, before the first frame, so the very first up arrow in
// a new session already reaches the previous session's prompts.
func WithPromptHistory(store PromptHistory) ProgramOption {
	return func(p *Program) {
		if store == nil {
			return
		}
		p.promptHistory = store
		p.state.Submitted = append(p.state.Submitted, store.Entries()...)
	}
}

// SetPromptScratch installs the ephemeral oversized-prompt store. Nil leaves
// every prompt in memory and disables scratch lifecycle cleanup.
func (p *Program) SetPromptScratch(scratch PromptScratch) {
	p.promptScratch = scratch
}

// WithMouseReporting makes the program request button-event SGR mouse
// reporting (?1002 + ?1006) from the terminal, so wheel ticks, clicks, and
// drag motion arrive as real mouse events in every terminal and multiplexer.
//
// The composition enables reporting by default; "select" is the explicit
// opt-out. Mouse reporting costs the terminal's native drag-selection, which
// then needs a modifier (usually Shift, or Option on macOS); select mode keeps
// terminal selection but depends on alternate scroll mode (1007), which not
// every terminal implements. See ResolveMouse and Run.
func WithMouseReporting() ProgramOption {
	return func(p *Program) { p.mouseReporting = true }
}

// WithVersion records the binary release for the chrome: the header brands
// as "ohgo v1.0.0" and the welcome frame titles itself the same way. Empty
// hides the label rather than rendering a placeholder.
func WithVersion(v string) ProgramOption {
	return func(p *Program) { p.state.Status.Version = strings.TrimSpace(v) }
}

// WithSourceSyntax installs the parser-backed final source check used when a
// turn settles. The composition supplies the implementation so the TUI does
// not construct execution capabilities itself.
func WithSourceSyntax(check func(root string, paths []string) []agent.SourceSyntaxIssue) ProgramOption {
	return func(p *Program) { p.sourceSyntax = check }
}

// NewProgram returns a program driving the given loop.
func NewProgram(loop *agent.Loop, model string, window int, opts ...ProgramOption) *Program {
	catalogCtx, catalogCancel := context.WithCancel(context.Background())
	p := &Program{
		loop:           loop,
		events:         make(chan Event, 256),
		approvals:      make(chan approvalRequest, 8),
		sessionAllowed: make(map[string]struct{}),
		done:           make(chan struct{}),
		window:         window,
		termOut:        os.Stdout,
		traceFn:        traceWriterFromEnv(),
		catalogCtx:     catalogCtx,
		catalogCancel:  catalogCancel,
	}
	// State first, options after: an option records into the state the
	// program actually runs (model, version), rather than a zero value
	// the constructor then overwrites.
	p.state = New()
	for _, opt := range opts {
		opt(p)
	}
	p.state.Status.Model = model
	if loop != nil {
		p.state.Status.Advisory = localStatusAdvisory(loop.Model())
	}
	p.state.Status.ContextWindow = window
	p.detectAppearance = DetectSystemAppearance
	// OSC 52 is the only clipboard transport. A dumb terminal or an explicit
	// opt-out disables it; the copy is then a no-op rather than a spawned
	// process or a false success.
	p.clipboard = ClipboardForEnv(os.Getenv("TERM"), os.Getenv("TMUX"), os.Getenv("OHGO_CLIPBOARD"))
	return p
}

// Init implements tea.Model.
func (p *Program) Init() tea.Cmd {
	cmds := []tea.Cmd{p.waitForEvent(), p.waitForApproval(), tick()}
	// Stale-while-revalidate: the cached snapshot is already usable, and this
	// command runs alongside the first frame instead of delaying it.
	if p.catalog.Warm != nil {
		ctx := p.catalogCtx
		if ctx == nil {
			ctx = context.Background()
		}
		seq := p.modelSeq + 1
		if cmd := p.catalog.Warm(ctx, seq); cmd != nil {
			p.modelSeq = seq
			p.modelRefreshing = true
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

// Update implements tea.Model.
//
// It is a thin shell around update so live mode folds one state change into
// one output decision: the rows that have just become history leave as print
// commands, and the live region is left for the renderer to paint. Folding
// inside the message handlers would emit several frames per keystroke.
func (p *Program) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	model, cmd := p.update(msg)
	if p.live != nil {
		if history := p.live.render(p.state); len(history) > 0 {
			cmd = tea.Batch(cmd, printTranscript(history))
		}
	}
	return model, cmd
}

func (p *Program) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.KeyMsg:
		return p.handleKey(m)

	case teaEvent:
		// Apply the event we were handed and every event already waiting.
		// One Update, one frame: a burst of stream deltas, tool progress, and
		// metric updates is folded into one state transition before the
		// renderer paints, instead of repainting once per fragment.
		p.apply(m.event)
		p.drainPendingEvents()
		return p, p.waitForEvent()

	case approvalPrompt:
		// A tool is now blocked. Record which one so the answer can be routed.
		// Concurrent tool calls in one batch can each block on approval, so a
		// question that arrives while another is displayed waits its turn.
		request := m.request
		if approvalStale(request) {
			return p, p.waitForApproval()
		}
		if p.pending != nil {
			p.approvalQueue = append(p.approvalQueue, request)
			return p, p.waitForApproval()
		}
		if p.answerRemembered(request) {
			return p, p.waitForApproval()
		}
		p.presentApproval(request)
		return p, p.waitForApproval()

	case tickMsg:
		at := time.Time(m)
		if at.IsZero() {
			at = time.Now()
		}
		// The frame clock drives color fades and dwell floors. It runs faster
		// than the spinner so presentation can ease independently of activity.
		p.state.Apply(FrameTick{At: at})
		// The commit activity shares the one spinner cadence. Advancing it
		// keeps the elapsed clocks and the label sweep moving without a
		// second timer.
		if p.state.Status.Busy || p.state.SupportBusy() || p.state.CommitActive() || p.state.CompactionActive() {
			if p.lastSpinnerAt.IsZero() || at.Sub(p.lastSpinnerAt) >= spinnerInterval {
				p.state.Status.Spinner = AdvanceSpinner(p.state.Status.Spinner, len(spinnerFrames))
				p.lastSpinnerAt = at
			}
		}
		cmds := []tea.Cmd{tick()}
		if refresh := p.gitTick(at); refresh != nil {
			cmds = append(cmds, refresh)
		}
		if probe := p.appearancePoll(at); probe != nil {
			cmds = append(cmds, probe)
		}
		if len(cmds) == 1 {
			return p, cmds[0]
		}
		return p, tea.Batch(cmds...)

	case gitStatusMsg:
		return p, p.onGitStatus(m)

	case appearanceProbeMsg:
		// A probe belongs to the preference that scheduled it. If the user
		// changed the choice while it ran, the result describes a question
		// nobody is asking anymore.
		if m.Seq != p.appearanceSeq || NormalizeThemePreference(p.state.ThemePreference) != ThemeAuto {
			return p, nil
		}
		theme, source := ThemeDark, ThemeSourceFallback
		if m.OK {
			theme, source = NormalizeTheme(m.Theme), ThemeSourceSystem
		}
		if theme == p.state.Theme && source == p.state.ThemeSource {
			return p, nil
		}
		p.apply(ThemeChanged{Name: theme, Preference: ThemeAuto, Source: source})
		return p, nil

	case escFlushMsg:
		// The deferred Escape was not claimed by a fragmented report. Dispatch
		// it now through the semantic path; a newer candidate has already
		// advanced escSeq and makes this stale.
		if m.seq != p.escSeq || !p.pendingEsc {
			return p, nil
		}
		p.pendingEsc = false
		return p.handleKeyCore(tea.KeyMsg{Type: tea.KeyEscape})

	case interruptConfirmExpiredMsg:
		// The second Esc never arrived. Clear the warning silently: no
		// notice belongs in the transcript for a window that simply timed out.
		p.state.expireInterruptConfirm(m.gen)
		return p, nil

	case turnFinishedMsg:
		// A completion from an older turn must not drain the current turn's
		// queue, request its suggestion, or clear the current turn's lock.
		// Compare against the identity allocated by beginTurn, not the state
		// sequence: a new turn can be allocated before its UserSubmitted event
		// reaches the reducer, and that window must not admit a late finish.
		p.mu.Lock()
		latest := p.turnSeq
		p.mu.Unlock()
		if m.seq != 0 && m.seq != latest {
			return p, nil
		}
		if m.seq != 0 {
			p.mu.Lock()
			p.turnWorkspaceLock = ""
			p.mu.Unlock()
		}
		// The turn the confirmation guarded is over. Disarm before draining so
		// a queued prompt cannot inherit a stale double-tap warning.
		p.state.resetInterruptConfirm()
		// Tools can commit or switch branches; the footer re-reads repository
		// state on the next frame rather than keeping the startup snapshot.
		p.gitStatusStale = true
		// A queued prompt starts the next execution phase, so the previous
		// turn's context is no longer the one an action would continue. Only
		// the last prompt of a burst earns a suggestion.
		var suggestionCmd tea.Cmd
		if len(p.state.Queued) == 0 {
			suggestionCmd = p.requestSuggestion(m)
		}
		model, queueCmd := p.drainQueue()
		return model, tea.Batch(suggestionCmd, queueCmd)

	case suggestionReadyMsg:
		p.trace(fmt.Sprintf("suggest.result seq=%d turn=%d busy=%v decision=%q command=%q err=%v",
			m.seq, p.state.TurnSeq, p.state.Status.Busy, m.suggestion.Decision, m.suggestion.Command, m.err))
		if m.err != nil {
			// A timeout, transport failure, or malformed reply reverts to the
			// ordinary suggestions. It is not an error the user must handle.
			return p, nil
		}
		if !m.suggestion.Active() {
			return p, nil
		}
		p.state.Apply(SuggestionProposed{Text: m.suggestion.Command, Seq: m.seq})
		return p, nil

	case cursor.BlinkMsg:
		// The wizard's inputs blink through the same message the
		// textinput runtime produces; anything else has no caret.
		if p.wizard != nil && !p.wizard.Done() && !p.wizard.Canceled() {
			updated, cmd := p.wizard.Update(msg)
			p.wizard = updated
			return p, cmd
		}
		return p, nil

	case modelsRefreshedMsg:
		return p.onModelsRefreshed(m)

	case updateFinishedMsg:
		return p.onUpdateFinished(m)

	case commitPlannedMsg:
		return p.onCommitPlanned(m)

	case commitProposedMsg:
		return p.onCommitProposed(m)

	case commitFinishedMsg:
		return p.onCommitFinished(m)

	case copyNoticeExpiredMsg:
		// A stale expiry never clears a newer confirmation: the generation
		// pins the visible status to the latest successful copy.
		p.state.clearCopyNotice(m.gen)
		return p, nil

	case tea.WindowSizeMsg:
		p.state.Apply(TerminalResized{Width: m.Width, Height: m.Height})
		p.trace(traceResize)
		p.syncDiffSize()
		return p, nil

	case tea.MouseMsg:
		// A whole report from the terminal proves the preceding ESC (if any)
		// belonged to protocol rather than the Escape key.
		p.pendingEsc = false
		p.escSeq++
		p.mouseEscSeen = false
		p.mouseInput = ""
		p.osc = false
		p.oscEsc = false
		p.mouseReports++
		if p.live != nil {
			// Output-first mode never requests a mouse mode, so the terminal
			// never sends these and the handler below is unreachable here.
			// Isolating it explicitly keeps the alt-screen path untouched
			// while making sure it cannot quietly become part of a boundary
			// that says the terminal owns the wheel.
			return p, nil
		}
		return p.handleMouse(m)
	}
	// Anything else may belong to the inspector's asynchronous fetches. It is
	// forwarded only while the inspector is open, so a stray message for a
	// closed model is dropped.
	if p.state.Diff != nil {
		return p.handleDiffMsg(msg)
	}
	return p, nil
}

// mouseScrollLines is one wheel tick in transcript rows: enough to feel
// like scrolling, small enough to keep context. Follow semantics come
// from ScrollMoved itself — scrolling up clears follow, scrolling back to
// the bottom restores it — so the wheel cannot break sticky-follow.
const mouseScrollLines = 3

// wheelScrolls reports whether the arrow keys must act as wheel ticks.
//
// Run serves the wheel through alternate scroll mode, which has the terminal
// send plain arrow keys the program cannot tell apart from pressed ones. The
// arrows are therefore given to the transcript only while the composer has
// nothing to do with them — no text to move a cursor within, and no overlay
// owning the keyboard. That is the state a reader is in, and the one where
// scrolling is what the user means. Typing keeps the arrows for editing.
func wheelScrolls(s State) bool {
	if s.Picker != nil || s.Plane != nil || s.ConnectKey != nil || s.Pending != nil || s.QuitConfirm != nil || s.Transition != nil || s.AgentTxGuard != nil || s.Gym != nil || s.UpdateRestart != nil || s.PostUpdate != nil || s.SupportPanel != nil || s.Permissions != nil || s.Diff != nil || s.HelpModal != nil || s.SettingsModal != nil || s.StatusModal != nil || s.UsageModal != nil || s.InfoModal != nil || s.InformationModal != nil {
		return false
	}
	return s.Input == ""
}

// composerMoveWidth is the wrap width the active composer renderer folds to.
// Both modes subtract the same authority prefix ("ask › " is wider than "› "),
// so cursor movement uses the width the visible rows used and up/down never hop
// rows that are not there.
func (p *Program) composerMoveWidth() int {
	layout := ComputeLayout(p.state)
	if p.live != nil {
		return liveComposerWidth(p.state, layout)
	}
	return composerTextWidthFor(p.state, layout)
}

// composerLineAbove moves the cursor one display row up, wrapping to the width
// the active renderer uses. It reports false on the top row so the key handler
// can fall back to history recall. A landing inside a chip label snaps to its
// edge so a pill is never split.
func (p *Program) composerLineAbove() (int, bool) {
	pos, ok := lineAboveWrapped(p.state.Input, p.state.Cursor, p.composerMoveWidth())
	if !ok {
		return pos, false
	}
	return snapPasteBoundary(p.state.Pastes, p.state.Input, pos), true
}

// composerLineBelow moves the cursor one display row down, reporting false on
// the bottom row.
func (p *Program) composerLineBelow() (int, bool) {
	pos, ok := lineBelowWrapped(p.state.Input, p.state.Cursor, p.composerMoveWidth())
	if !ok {
		return pos, false
	}
	return snapPasteBoundary(p.state.Pastes, p.state.Input, pos), true
}

// handleMouse routes pointer input. Wheel ticks scroll the region in focus
// (the picker selection while one is open, the transcript otherwise). When
// mouse reporting is enabled, press/motion/release belong to the application
// selection and hit-test paths; in the default selection mode the terminal
// keeps drag-copy and these events never arrive.
func (p *Program) handleMouse(m tea.MouseMsg) (tea.Model, tea.Cmd) {
	if p.wizard != nil {
		// Onboarding owns the keyboard and the canvas: a wheel tick must
		// not scroll a transcript that is not on screen.
		return p, nil
	}
	// Application-owned pointer interaction. Selection mode never receives
	// these events; reporting mode maps them through the current layout.
	if m.Button != tea.MouseButtonWheelUp && m.Button != tea.MouseButtonWheelDown {
		if consumed, cmd := p.handleSidebarMouse(m); consumed {
			return p, cmd
		}
		_, cmd := p.handleTranscriptMouse(m)
		return p, cmd
	}
	// The inspector owns the wheel while it is open: a tick moves the tree
	// selection or scrolls the hunk viewport, never the hidden transcript.
	if p.state.Diff != nil {
		keyType := tea.KeyDown
		if m.Button == tea.MouseButtonWheelUp {
			keyType = tea.KeyUp
		}
		return p.handleDiffKey(tea.KeyMsg{Type: keyType})
	}
	switch m.Button {
	case tea.MouseButtonWheelUp:
		if p.state.SupportPanel != nil {
			p.state.Apply(SupportScrolled{Delta: mouseScrollLines})
			return p, nil
		}
		if p.state.Plane != nil {
			p.state.Apply(PlaneMoved{Delta: -1})
			return p, nil
		}
		if p.state.HelpModal != nil {
			p.state.Apply(HelpCenterMoved{Delta: -1})
			return p, nil
		}
		if p.state.SettingsModal != nil {
			p.state.Apply(SettingsMoved{Delta: -1})
			return p, nil
		}
		if p.state.Picker != nil {
			p.state.Apply(PickerMoved{Delta: -1})
			return p, nil
		}
		if p.state.PostUpdate != nil {
			p.state.Apply(PostUpdateMoved{Delta: -1})
			return p, nil
		}
		if p.transcriptModalOpen() {
			return p, nil
		}
		p.state.Apply(ScrollMoved{Delta: mouseScrollLines})
		return p, nil
	case tea.MouseButtonWheelDown:
		if p.state.SupportPanel != nil {
			p.state.Apply(SupportScrolled{Delta: -mouseScrollLines})
			return p, nil
		}
		if p.state.Plane != nil {
			p.state.Apply(PlaneMoved{Delta: 1})
			return p, nil
		}
		if p.state.HelpModal != nil {
			p.state.Apply(HelpCenterMoved{Delta: 1})
			return p, nil
		}
		if p.state.SettingsModal != nil {
			p.state.Apply(SettingsMoved{Delta: 1})
			return p, nil
		}
		if p.state.Picker != nil {
			p.state.Apply(PickerMoved{Delta: 1})
			return p, nil
		}
		if p.state.PostUpdate != nil {
			p.state.Apply(PostUpdateMoved{Delta: 1})
			return p, nil
		}
		if p.transcriptModalOpen() {
			return p, nil
		}
		p.state.Apply(ScrollMoved{Delta: -mouseScrollLines})
		return p, nil
	}
	return p, nil
}

// onModelsRefreshed folds an async catalog result into the open picker.
//
// A result for a closed (or non-model) picker is dropped, as is any result
// whose generation trails the latest issued refresh: an older, slower
// response must never overwrite newer rows. A failure keeps the cached rows
// and records the reason on the picker.
func (p *Program) onModelsRefreshed(m modelsRefreshedMsg) (tea.Model, tea.Cmd) {
	if m.seq != p.modelSeq {
		return p, nil
	}
	// The refresh belongs to the program, not to one open picker. Clear the
	// in-flight marker even when the user closed the picker while it ran, or
	// the next /model would wait behind a refresh nobody is showing.
	p.modelRefreshing = false
	relevant := (p.state.Picker != nil && p.state.Picker.Kind == PickerModels) || p.state.Plane != nil
	if !relevant {
		return p, nil
	}
	// A refresh supplies catalog facts, not runtime authority: recompute the
	// active marker from what the loop is actually calling so replacing the
	// roster cannot erase the current-model highlight.
	missing := ""
	if p.currentModel != nil && len(m.snapshot.Options) > 0 {
		active := p.currentModel()
		options := append([]ModelOption(nil), m.snapshot.Options...)
		listed := false
		for i := range options {
			options[i].Active = options[i].ID == active
			if options[i].Active {
				listed = true
			}
		}
		m.snapshot.Options = options
		if active != "" && !listed {
			missing = active
		}
	}
	p.apply(ModelsRefreshed{Seq: m.seq, Snapshot: m.snapshot, Err: m.errMsg, MissingActive: missing})
	return p, nil
}

// apply folds an event into the state and reacts to the ones the program owns.
func (p *Program) apply(event Event) {
	p.eventsApplied++
	p.state.Apply(event)
	if _, ok := event.(ThemeChanged); ok {
		// Surfaces that retain resolved styles receive the new appearance
		// through the same transition. The main canvas and modals resolve
		// per frame; these two hold a model of their own.
		if p.state.Diff != nil {
			p.state.Diff.SetTheme(p.state.Theme)
		}
		if p.wizard != nil {
			p.wizard.SetTheme(p.state.Theme)
		}
	}
	// A prompt joins durable history only when it actually becomes a turn.
	// Drafts, ghost suggestions, queued lines that never run, and slash or
	// shell commands are not prompts and must not pollute recall.
	if submitted, ok := event.(UserSubmitted); ok && p.promptHistory != nil && !submitted.HistoryRecorded {
		p.promptHistory.Add(submitted.Text)
	}
	// Validation results pair with the pending setup flow here, on the update
	// goroutine, where the flow lives.
	if result, ok := event.(ValidationFinished); ok {
		p.onValidationFinished(result)
	}
	// A shell escape can commit, stage, or switch a branch. The footer must
	// re-read the repository on the next frame instead of waiting for the
	// background poll.
	if _, ok := event.(ShellFinished); ok {
		p.gitStatusStale = true
	}
}

// handleKey isolates terminal protocol before any surface owns the key.
//
// Mouse reports recovered from printable runes are applied here, not in the
// composer branch: a fragmented report must not reach a picker filter, a rename
// buffer, or an approval prompt either. A deferred Escape is dispatched before
// the key that disambiguated it, so ordering matches what the user pressed.
func (p *Program) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	decoded := p.decodeTerminalInput(msg)
	var cmds []tea.Cmd
	cmds = append(cmds, decoded.cmds...)
	if len(decoded.reports) > 0 {
		cmds = append(cmds, p.dispatchTerminalMouse(decoded.reports)...)
	}
	model := tea.Model(p)
	if decoded.flushEsc {
		model, cmd := p.handleKeyCore(tea.KeyMsg{Type: tea.KeyEscape})
		cmds = append(cmds, cmd)
		if decoded.done {
			return model, tea.Batch(cmds...)
		}
	}
	if decoded.done {
		return model, tea.Batch(cmds...)
	}
	model, cmd := p.handleKeyCore(decoded.msg)
	cmds = append(cmds, cmd)
	return model, tea.Batch(cmds...)
}

// dispatchTerminalMouse routes recovered reports through the same handler a
// whole report uses. Live mode never requests a mouse mode, so it consumes the
// bytes without inventing a viewport to hit-test.
func (p *Program) dispatchTerminalMouse(reports []tea.MouseMsg) []tea.Cmd {
	if len(reports) == 0 {
		return nil
	}
	p.mouseEvents += len(reports)
	p.mouseReports += len(reports)
	if p.live != nil {
		return nil
	}
	var cmds []tea.Cmd
	for _, report := range reports {
		_, cmd := p.handleMouse(report)
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return cmds
}

// handleKeyCore processes a semantic keypress after terminal protocol has been
// removed.
//
// The wizard owns the keyboard while open: onboarding must finish before
// any turn, command, or overlay can start underneath it. While an approval
// prompt is open, keys answer it rather than compose a line: a tool is
// blocked on that answer, so the prompt has to be modal.
func (p *Program) handleKeyCore(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// A completed update owns the screen until the user explicitly exits. The
	// running process is still the old binary, so ordinary interaction must
	// not resume around a change that only takes effect on the next launch.
	if p.state.UpdateRestart != nil {
		// Only Enter advances: the completion state names one explicit exit,
		// and a stray key must not look like the acknowledgement the user owes
		// this install.
		if msg.String() == "enter" {
			return p, p.quitNow()
		}
		return p, nil
	}
	// A pending post-update notice is consumed only by an explicit Enter. Esc
	// and stray keys neither dismiss it nor acknowledge it; Ctrl+C exits while
	// leaving the notice pending for the next interactive launch. Up/down move
	// the highlight through the notes and the release link, and "m" parks it
	// on the link so Enter can open the release page.
	if p.state.PostUpdate != nil {
		switch msg.String() {
		case "up", "k":
			p.state.Apply(PostUpdateMoved{Delta: -1})
			return p, nil
		case "down", "j":
			p.state.Apply(PostUpdateMoved{Delta: 1})
			return p, nil
		case "m", "M":
			p.state.Apply(PostUpdateLinkFocused{})
			return p, nil
		case "enter":
			if postUpdateLinkSelected(p.state.PostUpdate) {
				return p.openPostUpdateLink()
			}
			return p.acknowledgePostUpdate()
		case "ctrl+c":
			return p, p.quitNow()
		}
		return p, nil
	}
	if p.wizard != nil {
		return p.handleWizardKey(msg)
	}
	// A transition proposal owns the keyboard until it is decided: no turn may
	// start while it is open, so no provider request, tool, or mutation can run
	// before the human answers (I4-I6). Left/right select; Esc and Ctrl+C are
	// the conservative exits and never move authority.
	if p.state.Transition != nil {
		switch msg.String() {
		case "left", "h", "shift+tab":
			p.state.Apply(TransitionMoved{Delta: -1})
			return p, nil
		case "right", "l", "tab":
			p.state.Apply(TransitionMoved{Delta: 1})
			return p, nil
		case "enter":
			return p.resolveTransition(p.state.Transition.Selected())
		case "esc":
			// Esc resolves the proposal the way an approval's esc resolves a
			// tool: it declines the proposed action (the switch) and lets the
			// turn continue under the current workspace. Authority is never
			// gained by declining (I3).
			return p.resolveTransition(false)
		case "ctrl+c":
			// The reflex abort abandons the pending turn instead of running
			// it. The typed prompt stays in the composer, so nothing is lost.
			p.state.Apply(TransitionResolved{})
			return p, nil
		}
		return p, nil
	}
	// A pending uncommitted transaction owns the keyboard until the human
	// chooses commit, abort, or detach; no turn or /new may reset the active
	// pointer underneath the warning.
	if p.state.AgentTxGuard != nil {
		return p.handleAgentTxGuardKey(msg)
	}
	// A post-task learning question is a reflection surface, not a pending
	// execution: Esc dismisses it, and no tool is waiting on its answer.
	if p.state.Gym != nil {
		return p.handleGymKey(msg)
	}
	// Quit confirmation wins over a blocked tool: confirming /q must be able
	// to deny the tool and exit, while dismissing leaves the tool waiting.
	if p.state.QuitConfirm != nil {
		switch msg.String() {
		case "up", "k", "shift+tab", "left", "h":
			p.state.Apply(QuitConfirmMoved{Delta: -1})
			return p, nil
		case "down", "j", "tab", "right", "l":
			p.state.Apply(QuitConfirmMoved{Delta: 1})
			return p, nil
		case "enter":
			if isAffirmative(p.state.QuitConfirm.Selected()) {
				return p, p.quitNow()
			}
			p.state.Apply(QuitConfirmClosed{})
			return p, nil
		case "y", "Y":
			return p, p.quitNow()
		case "n", "N", "esc":
			p.state.Apply(QuitConfirmClosed{})
			return p, nil
		case "ctrl+c":
			// The reflex abort key must never quit: it dismisses the
			// confirmation and, when a turn is running, cancels the work
			// the same way an idle esc would.
			p.state.Apply(QuitConfirmClosed{})
			if p.state.Status.Busy {
				p.cancelTurnNow()
			}
			return p, nil
		}
		return p, nil
	}

	// The commit editor owns Enter and the conservative exits. Every other
	// key falls through to the ordinary composer, so editing feels like
	// typing a prompt rather than using a second text surface.
	if p.commitEditing && !p.otherOverlayOpen() {
		switch msg.String() {
		case "enter":
			return p.submitCommitEdit()
		case "esc", "ctrl+c":
			p.cancelCommitEdit()
			return p, nil
		}
	}

	// A proposal generation is an interruptible read-only operation. Esc and
	// Ctrl+C cancel it immediately; the sequence guard makes the later answer
	// harmless. An open overlay keeps its own keys.
	if p.commitProposing && !p.otherOverlayOpen() && (msg.String() == "esc" || msg.String() == "ctrl+c") {
		p.cancelCommitProposal()
		return p, nil
	}

	if p.state.Pending != nil {
		if p.state.Pending.Commit != nil {
			return p.handleCommitKey(msg)
		}
		if p.state.Pending.IsProposal() {
			return p.handleProposalKey(msg)
		}
		if msg.Type == tea.KeySpace {
			p.state.Apply(ApprovalToggled{})
			return p, nil
		}
		switch msg.String() {
		case "v":
			p.state.Apply(ApprovalToggled{})
			return p, nil
		case "up", "k", "shift+tab", "left", "h":
			p.state.Apply(ApprovalMoved{Delta: -1})
			return p, nil
		case "down", "j", "tab", "right", "l":
			p.state.Apply(ApprovalMoved{Delta: 1})
			return p, nil
		case "enter":
			return p.answerSelection(p.state.Pending.Selected())
		case "y", "Y":
			return p.answer(true, "")
		case "n", "N", "esc":
			return p.answer(false, "denied by user")
		case "ctrl+c":
			// The reflex abort key must not be swallowed by this switch: the
			// turn would stay parked on a question nobody can reach. A shell
			// confirmation has no turn to cancel, so it is denied instead.
			if p.pendingEscape != "" {
				return p.answer(false, "cancelled")
			}
			// Reuse the turn-cancel path, which denies the blocked tool
			// before cancelling, so aborting can never approve the work it
			// abandons.
			p.cancelTurnNow()
			return p, nil
		}
		return p, nil
	}

	if p.state.Diff != nil {
		return p.handleDiffKey(msg)
	}

	if p.state.Plane != nil {
		// The support overlay never stacks with the model control plane:
		// /model is unavailable until support closes.
		if p.state.SupportPanel != nil {
			return p, nil
		}
		return p.handlePlaneKey(msg)
	}

	if p.state.Permissions != nil {
		return p.handlePermissionsKey(msg)
	}

	if p.state.StatusModal != nil {
		return p.handleStatusKey(msg)
	}

	if p.state.UsageModal != nil {
		return p.handleUsageKey(msg)
	}

	if p.state.InfoModal != nil || p.state.InformationModal != nil {
		return p.handleInfoKey(msg)
	}
	if p.state.SessionModal != nil {
		return p.handleSessionManagerKey(msg)
	}

	if p.state.ConnectModal != nil {
		return p.handleConnectKey(msg)
	}

	if p.state.ConnectKey != nil {
		return p.handleConnectKeyEntry(msg)
	}

	if p.state.HelpModal != nil {
		return p.handleHelpCenterKey(msg)
	}

	if p.state.SettingsModal != nil {
		return p.handleSettingsKey(msg)
	}

	if p.state.Picker != nil {
		return p.handlePickerKey(msg)
	}

	// The support overlay owns interaction while open: printable input
	// goes to the support composer, and no workspace turn, slash command,
	// or overlay can start underneath it.
	if p.state.SupportPanel != nil {
		return p.handleSupportKey(msg)
	}

	// The "@" trigger needs its workspace roster before the palette can show
	// file rows. Install it once, lazily, so a session that never references
	// a file never walks the tree.
	p.ensureMentionRoster()

	// The inline palette owns its keys while visible: navigating, accepting,
	// or dismissing suggestions must not leak into history, line movement, or
	// submission. Enter and Tab both accept the highlighted row; the text is
	// spliced into the composer, so the same keys mean the same thing for
	// every trigger.
	if p.state.ConnectKey == nil && p.state.Pending == nil && p.state.QuitConfirm == nil &&
		paletteOwnsKeys(p.state) {
		switch msg.String() {
		case "up", "ctrl+p":
			p.state.Apply(PaletteMoved{Delta: -1})
			return p, nil
		case "down", "ctrl+n":
			p.state.Apply(PaletteMoved{Delta: 1})
			return p, nil
		case "esc":
			// Dismiss keeps the draft: the text stays, only the list hides
			// until the next keystroke.
			p.state.PaletteHide = true
			return p, nil
		case "enter", "tab":
			return p.acceptPalette()
		}
	}

	// A KeyRunes event is text, even when that text spells a key name. Bubble
	// Tea reports a paste or a fast keystroke burst as one KeyRunes message,
	// so switching on msg.String() first would consume "end" as the End key
	// and silently drop it from the prompt.
	if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
		p.insertComposerText(msg)
		return p, nil
	}

	switch msg.String() {
	case "shift+tab":
		// The frequent policy action: MANUAL <-> ADAPTIVE without a command.
		// Authority is untouched; /permissions still owns ASK, FUZZ, and BUILD.
		p.toggleAutonomy()
		return p, nil

	case "ctrl+o":
		// Expand or collapse the latest activity block. Presentation-only:
		// the toggle flips the block's Expanded flag and never re-runs
		// the tool, mutates its result, or touches approval state. A
		// modal overlay owns the keyboard while open, so this is a no-op
		// until it closes.
		id, ok := p.state.LatestExpandableBlockID()
		if !ok {
			return p, nil
		}
		idx := p.state.BlockIndex(id)
		expanding := true
		if idx >= 0 {
			expanding = !entryExpanded(p.state.Entries[idx])
		}
		if !p.state.ToggleBlock(id) {
			return p, nil
		}
		if p.live == nil {
			// Re-resolve geometry in this same update: the viewport anchors
			// on block identity, so expanding or collapsing a tree must move
			// YOffset before the next paint rather than after a visible pop.
			p.syncTranscript()
		}
		if p.live != nil && expanding {
			// Output-first owns sealed lines: a still-live block
			// re-renders in place on the next frame, but an
			// already-sealed one cannot be rewritten, so its bounded
			// expanded projection prints once below as new scrollback.
			// Collapsing flips state only — sealed lines stay where the
			// terminal put them.
			if idx >= 0 && idx < p.live.painted {
				if lines := expandedBlockLines(p.state, id); len(lines) > 0 {
					return p, printTranscript(lines)
				}
			}
		}
		return p, nil

	case "ctrl+s":
		// Ctrl+S opens $sup without going through the composer, so a prompt
		// already being written is never repurposed as a command. The draft
		// survives: the chord never clears the main input (see
		// openSupportChord). Raw mode disables IXON, so the chord arrives as
		// a key event rather than a terminal XOFF; a terminal that still
		// traps flow control needs `stty -ixon` to deliver it.
		p.openSupportChord()
		return p, nil

	case "ctrl+c":
		return p.interruptOrClear()

	case "esc":
		// Escape backs out of a running turn the way ctrl+c does, but never
		// quits: a stray keypress must not end the session. Because Esc is a
		// reflex key, one press only arms a short confirmation window; the
		// second press inside it performs the same interruption Ctrl+C and
		// /cancel do immediately. (An open support overlay routes to its own
		// handler before reaching here.)
		if p.state.Status.Busy {
			if p.state.InterruptConfirm {
				p.state.resetInterruptConfirm()
				p.cancelTurnNow()
				return p, nil
			}
			return p, p.armInterruptConfirm()
		}
		// A confirmation whose turn ended is stale; a new press is a fresh
		// first press rather than an inherited interrupt.
		p.state.resetInterruptConfirm()
		return p, nil

	case "enter":
		text := strings.TrimSpace(expandPastes(p.state.Pastes, p.state.Input))
		if text == "" {
			// An empty line still advances queued work: the queue waits for a
			// turn boundary, and this is one.
			return p.drainQueue()
		}
		if command, ok := ParseCommand(text); ok {
			return p, p.runCommand(command)
		}
		// A "!" line is a direct shell escape, not a model prompt: it runs
		// in the workspace under the active authority.
		if command, ok := exec.ParseEscape(text); ok {
			return p, p.submitEscape(command)
		}
		if p.interceptLiveBrowserStop(text) {
			return p, nil
		}
		if p.state.Status.Busy {
			p.queue(text)
			return p, nil
		}
		return p, p.submit(text)

	case "alt+enter", "ctrl+j":
		// The one way to write a newline: enter always submits, so multiline
		// prompts need an explicit chord.
		p.state.Apply(ComposerChanged{Text: insertAt(p.state.Input, p.state.Cursor, "\n"), Cursor: p.state.Cursor + 1})
		return p, nil

	case "backspace", "ctrl+h":
		if text, cursor, _, ok := pasteDeleteBefore(p.state.Pastes, p.state.Input, p.state.Cursor); ok {
			// A chip is one token: backspace removes the whole pill, and the
			// payload is pruned with it.
			p.state.Apply(ComposerChanged{Text: text, Cursor: cursor})
			return p, nil
		}
		text, cursor := deleteBefore(p.state.Input, p.state.Cursor)
		p.state.Apply(ComposerChanged{Text: text, Cursor: cursor})
		return p, nil

	case "delete", "ctrl+d":
		// Ctrl+d is EOF: with an empty composer and an idle runtime it ends
		// the session the way a REPL does. With any draft present it stays
		// delete-forward, so the chord can never silently discard typed text.
		if msg.String() == "ctrl+d" && p.state.Input == "" && !p.state.Status.Busy {
			return p, p.quitNow()
		}
		if text, cursor, _, ok := pasteDeleteAt(p.state.Pastes, p.state.Input, p.state.Cursor); ok {
			p.state.Apply(ComposerChanged{Text: text, Cursor: cursor})
			return p, nil
		}
		text, cursor := deleteAt(p.state.Input, p.state.Cursor)
		p.state.Apply(ComposerChanged{Text: text, Cursor: cursor})
		return p, nil

	case "left", "ctrl+b":
		p.state.Apply(ComposerChanged{Text: p.state.Input, Cursor: cursorLeftAtomic(p.state.Pastes, p.state.Input, p.state.Cursor)})
		return p, nil

	case "right", "ctrl+f":
		// Right arrow at the end of the input accepts the visible completion
		// (adaptive next step or history); ctrl+f stays a pure cursor
		// movement so the emacs-style binding never rewrites the line.
		if msg.String() == "right" && p.acceptInlineSuggestion() {
			return p, nil
		}
		p.state.Apply(ComposerChanged{Text: p.state.Input, Cursor: cursorRightAtomic(p.state.Pastes, p.state.Input, p.state.Cursor)})
		return p, nil

	case "home", "ctrl+a":
		// With an idle composer (the reader state), Home scrolls the
		// transcript to the top. Typing keeps it as the line-start chord.
		if msg.String() == "home" && wheelScrolls(p.state) {
			p.syncTranscript()
			scroll := p.state.scrollIntent
			if scroll == 0 {
				scroll = p.state.Scroll
			}
			if top := p.transcriptFrame.vp.MaxOffset; top > 0 && top > scroll {
				p.state.Apply(ScrollMoved{Delta: top - scroll})
				return p, nil
			}
		}
		p.state.Apply(ComposerChanged{Text: p.state.Input, Cursor: lineStartAtomic(p.state.Pastes, p.state.Input, p.state.Cursor)})
		return p, nil

	case "end", "ctrl+e":
		// The transcript names "end" in its scrolled-up marker, so while
		// scrolled up it re-engages the live edge; otherwise (and always
		// for ctrl+e) it moves the composer cursor to end of line.
		if msg.String() == "end" && !p.state.Follow {
			p.state.Apply(ScrollToBottom{})
			return p, nil
		}
		p.state.Apply(ComposerChanged{Text: p.state.Input, Cursor: lineEndAtomic(p.state.Pastes, p.state.Input, p.state.Cursor)})
		return p, nil

	case "ctrl+u":
		text, cursor := killToStartAtomic(p.state.Pastes, p.state.Input, p.state.Cursor)
		p.state.Apply(ComposerChanged{Text: text, Cursor: cursor})
		return p, nil

	case "ctrl+k":
		text, cursor := killToEndAtomic(p.state.Pastes, p.state.Input, p.state.Cursor)
		p.state.Apply(ComposerChanged{Text: text, Cursor: cursor})
		return p, nil

	case "ctrl+w":
		text, cursor := killWordBackAtomic(p.state.Pastes, p.state.Input, p.state.Cursor)
		p.state.Apply(ComposerChanged{Text: text, Cursor: cursor})
		return p, nil

	case "up":
		// In reporting mode the wheel arrives as a mouse event, so the arrow
		// keeps its ordinary editing and history meaning. Select mode still
		// receives wheel ticks as arrows through 1007, so it keeps the scroll
		// mapping while the composer is idle; ctrl+p remains history recall.
		if !p.mouseReporting && p.live == nil && wheelScrolls(p.state) {
			if len(p.state.Submitted) > 0 {
				p.state.Apply(HistoryMoved{Delta: 1})
				return p, nil
			}
			p.state.Apply(ScrollMoved{Delta: mouseScrollLines})
			return p, nil
		}
		// Inside the text, up moves a display row; on the top row it falls
		// back to history, so a multi-line draft never traps the cursor.
		if line, ok := p.composerLineAbove(); ok {
			p.state.Apply(ComposerChanged{Text: p.state.Input, Cursor: line})
		} else {
			p.state.Apply(HistoryMoved{Delta: 1})
		}
		return p, nil

	case "down":
		if !p.mouseReporting && p.live == nil && wheelScrolls(p.state) {
			p.state.Apply(ScrollMoved{Delta: -mouseScrollLines})
			return p, nil
		}
		if line, ok := p.composerLineBelow(); ok {
			p.state.Apply(ComposerChanged{Text: p.state.Input, Cursor: line})
		} else {
			p.state.Apply(HistoryMoved{Delta: -1})
		}
		return p, nil

	case "alt+up", "ctrl+p":
		// Explicit history chords never depend on the cursor's row: a
		// multiline draft keeps the arrows for editing, while these always
		// browse. On a fresh session there is nothing to recall, so ^p stays
		// the settings/discovery hub the shortcut bar advertises; the moment
		// history exists it returns to history recall, so the hint never lies.
		if msg.String() == "ctrl+p" && !p.state.SessionActive && len(p.state.Submitted) == 0 {
			p.openHelpCenter("")
			return p, nil
		}
		p.state.Apply(HistoryMoved{Delta: 1})
		return p, nil

	case "alt+down", "ctrl+n":
		// The newer counterpart to alt+up / ^p: reachable from any row, so a
		// multi-line draft never has to move the caret to the bottom first.
		p.state.Apply(HistoryMoved{Delta: -1})
		return p, nil

	case "pgup":
		p.state.Apply(ScrollMoved{Delta: p.pageStep()})
		return p, nil

	case "pgdown":
		p.state.Apply(ScrollMoved{Delta: -p.pageStep()})
		return p, nil

	case "tab":
		// Tab stays the local-completion key. It never accepts the adaptive
		// next-step ghost: that binding is the right arrow, so a kept promise
		// to reserve Tab for history/command completion survives.
		if p.state.intelligentSuggestion() != "" {
			return p, nil
		}
		// Tab accepts an inline history completion before it considers any
		// other meaning. A visible ghost is the most specific available
		// action, so it wins over command discovery; the palette path below
		// only runs when no suggestion is offered.
		if p.acceptInlineSuggestion() {
			return p, nil
		}
		// Tab on a leading slash discovers commands instead of inserting a
		// literal tab: a slash line is either a command or a typo, and the
		// palette shows which without spending a turn. The typed text is
		// saved and restored if the palette closes without choosing.
		if strings.HasPrefix(strings.TrimSpace(p.state.Input), "/") {
			filter := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p.state.Input), "/"))
			p.pickerRestore = p.state.Input
			p.pickerRestoreSet = true
			p.state.Apply(InputChanged{Text: ""})
			p.openHelpCenter(filter)
			return p, nil
		}
		return p, nil

	default:
		return p, nil
	}
}

// insertComposerText inserts a KeyRunes or KeySpace event verbatim. It owns
// paste collapse, the empty-composer help trigger, and the live-edge space
// behavior, because those rules apply to text regardless of whether the text
// arrives letter by letter or as one bracketed paste.
func (p *Program) insertComposerText(msg tea.KeyMsg) {
	text := string(msg.Runes)
	if msg.Type == tea.KeySpace {
		text = " "
	}
	// Space is the reader's jump to latest: while detached with an idle
	// composer, it re-engages the live edge instead of starting the next
	// prompt with a blank. Any draft keeps it literal, so prose is never
	// stolen. The scrolled-up marker advertises it.
	if msg.Type == tea.KeySpace && p.live == nil && !p.state.Follow && wheelScrolls(p.state) {
		p.state.Apply(ScrollToBottom{})
		return
	}
	// "?" on an empty composer opens contextual help from the authoritative
	// registry. While composing it stays literal: help must never steal a
	// question mark being typed.
	if text == "?" && strings.TrimSpace(p.state.Input) == "" && p.state.ConnectKey == nil {
		p.openHelpCenter("")
		return
	}
	// A large bracketed paste folds into one inline chip: the full payload is
	// retained for submission while the composer stays a single row. Short
	// pastes, and keystroke streams from terminals without bracketed paste,
	// stay literal.
	if shouldCollapsePaste(msg.Paste, text) {
		p.state.Apply(PasteCollapsed{Text: text, Lines: pasteLineCount(text)})
		return
	}
	// KeyRunes (typed or pasted, including bracketed pastes) is user text: it
	// inserts verbatim at the cursor. The application must not second-guess
	// prose that resembles protocol bytes.
	composed := insertAt(p.state.Input, p.state.Cursor, text)
	cursor := p.state.Cursor + len([]rune(text))
	p.state.Apply(ComposerChanged{Text: composed, Cursor: cursor})
	// The insertion may have just opened a trigger word (a typed or pasted
	// "@"), so install the roster before the next render.
	p.ensureMentionRoster()
}

// ensureMentionRoster installs the "@" workspace roster the first time the
// cursor enters an "@" token. It is idempotent: the walk runs at most once per
// session, and a nil lister leaves "@" literal.
func (p *Program) ensureMentionRoster() {
	if p.mentionsLoaded || p.listMentions == nil {
		return
	}
	trigger, _, _, _, ok := paletteToken(p.state.Input, p.state.Cursor)
	if !ok || trigger != paletteFile {
		return
	}
	p.mentionsLoaded = true
	p.state.Apply(PaletteFilesLoaded{Files: p.listMentions()})
}

// acceptInlineSuggestion replaces the live input with the inline history
// suggestion and reports whether one was accepted.
//
// The whole prompt is written, not just the visible tail: the tail is derived
// from the input at paint time, so a user who accepted before the next frame
// would otherwise keep only the prefix.
func (p *Program) acceptInlineSuggestion() bool {
	full := p.state.inlineSuggestion()
	if full == "" {
		return false
	}
	p.state.Apply(ComposerChanged{Text: full, Cursor: len([]rune(full))})
	return true
}

// acceptPalette resolves Enter or Tab on the inline palette: the highlighted
// row's token is spliced into the composer over the trigger word.
//
// A "/" word that is already an exact known command dispatches exactly like
// submitting it, so a second Enter still runs what the user has now seen. Every
// other case completes the highlighted row and hides the palette until the next
// keystroke, which re-opens it if the cursor is still inside a trigger word.
func (p *Program) acceptPalette() (tea.Model, tea.Cmd) {
	entries := paletteEntriesFor(p.state)
	if len(entries) == 0 {
		return p, nil
	}
	trigger, _, start, end, ok := paletteToken(p.state.Input, p.state.Cursor)
	if !ok {
		return p, nil
	}
	cur := ClampPaletteCursor(p.state.PaletteCursor, len(entries))
	if trigger == paletteCommand {
		if command, ok := ParseCommand(strings.TrimSpace(p.state.Input)); ok {
			// Only the parent row runs the command. A subcommand row
			// completes its form instead, so choosing "-a" cannot dispatch
			// the bare command and silently ignore the selection.
			if _, known := LookupCommand(command.Name); known && len(command.Args) == 0 &&
				entries[cur].Name == "/"+command.Name {
				return p, p.runCommand(command)
			}
		}
	}
	text, cursor := SpliceToken(p.state.Input, start, end, entries[cur].Insert)
	p.state.Apply(ComposerChanged{Text: text, Cursor: cursor})
	// Hide until the next keystroke: the spliced token still holds the cursor,
	// so without this the palette would immediately re-open over the row just
	// accepted.
	p.state.PaletteHide = true
	return p, nil
}

// pageStep scrolls by half the viewport, or a fixed step when the size is
// unknown (a test, or a terminal that never reported it).
func (p *Program) pageStep() int {
	if p.state.Height > 4 {
		return p.state.Height / 2
	}
	return 10
}

// supportPageStep scrolls the $sup response by half the dialog's content
// height, so one page keeps context. Unknown sizes fall back to the
// transcript step.
func (p *Program) supportPageStep() int {
	if p.state.Width > 0 && p.state.Height > 0 {
		rect := SupportModalRect(p.state.Width, p.state.Height)
		if contentH := rect.Height - 3; contentH > 4 {
			return contentH / 2
		}
	}
	return p.pageStep()
}

// runCommand dispatches a slash command.
//
// A command that ends the session returns tea.Quit; one that only changes state
// returns nil so the input stays editable. An unknown command is reported
// rather than silently forwarded to the model, which would burn tokens on a
// typo.
func (p *Program) runCommand(command Command) tea.Cmd {
	p.state.Apply(InputChanged{Text: ""})

	switch command.Name {
	case "quit", "exit":
		return p.quitNow()

	case "q":
		p.openQuitConfirm()
		return nil

	case "ask", "fuzz", "build":
		p.switchWorkspace(command.Name)
		if len(command.Args) > 0 {
			objective := strings.Join(command.Args, " ")
			if p.state.Status.Busy {
				p.queue(objective)
				return nil
			}
			return p.submit(objective)
		}
		return nil

	case "permissions", "mode":
		p.openPermissions()
		return nil

	case "help":
		p.openHelpCenter("")
		return nil

	case "clear":
		p.cancelSuggestion()
		p.state.Apply(Cleared{})
		if p.live != nil {
			// The scrollback keeps the lines that were there; the painter
			// must not try to reconcile its progress against them.
			p.live.forget()
		}
		p.mu.Lock()
		p.history = nil
		// A cleared session starts a fresh telemetry window: the helper bar
		// returns to shortcuts and the next turn's counts begin at zero.
		p.resetSessionTelemetryLocked()
		p.mu.Unlock()
		p.publishSessionUsage()
		return nil

	case "cancel":
		// /cancel is the keyboard-equivalent abort that works while a turn
		// runs, so the composer can stay interactive during execution. It
		// reaches whichever foreground operation is live, in the same
		// precedence ctrl+c uses.
		switch {
		case p.state.SupportBusy():
			p.cancelSupportNow("cancelled")
		case p.state.runningShell() != nil:
			p.cancelShellNow()
		case p.state.Status.Busy:
			p.cancelTurnNow()
		default:
			p.state.Apply(Notice{Text: "no running turn to cancel"})
		}
		return nil

	case "model":
		// No nested modals: /model stays unavailable until the support
		// panel closes, so one overlay never stacks on another.
		if p.state.SupportPanel != nil {
			p.state.Apply(Notice{Text: "close support first (Esc) before /model"})
			return nil
		}
		if len(command.Args) == 0 {
			if p.modelControl.Assign != nil {
				return p.openModelControl()
			}
			return p.openModelPicker()
		}
		p.applyModelSwitch(strings.Join(command.Args, ""))
		return nil

	case "effort":
		p.effortCommand(command.Args)
		return nil

	case "sessions", "resume":
		p.openSessionManager()
		return nil

	case "new":
		p.openNewSessionPicker(command.Args)
		return nil

	case "jobs":
		p.openJobsView()
		return nil

	case "task":
		p.taskCommand(command.Args)
		return nil

	case "activity":
		p.activityCommand(command.Args)
		return nil

	case "browser":
		p.browserCommand(command.Args...)
		return nil

	// Hidden compatibility commands. They stay runnable for existing scripts
	// and muscle memory, but the product surfaces are Shift+Tab (autonomy),
	// /settings (configuration and experience), and /activity (the record).
	case "experience":
		p.experienceCommand(command.Args)
		return nil

	case "autonomy":
		p.autonomyCommand(command.Args)
		return nil

	case "ledger":
		p.ledgerCommand(command.Args)
		return nil

	case "learn":
		p.learningCommand()
		return nil

	case "audit":
		if p.task.Audit == nil {
			p.state.Apply(Notice{Text: "context audit is unavailable in this session"})
			return nil
		}
		p.state.Apply(Notice{Text: p.task.Audit()})
		return nil

	case "theme":
		p.applyThemeCommand(command.Args)
		return nil

	case "settings":
		p.openSettings()
		return nil

	case "models":
		return p.openModelPicker()

	case "commands":
		p.openHelpCenter("")
		return nil

	case "status":
		p.openStatus()
		return nil

	case "update":
		// /update is the human's explicit authorization. Observation events
		// never reach this branch; they only change header chrome.
		return p.startUpdate()

	case "usage":
		p.openUsage()
		return nil

	case "chart":
		p.chartCommand(command.Args)
		return nil

	case "info", "about", "documentation", "docs", "changelog":
		p.openInfo()
		return nil

	case "doctor":
		p.runDoctor(command.Args)
		return nil

	case "mcp":
		return p.mcpCommand(command.Args)

	case "diff":
		return p.openDiff(command.Args)

	case "commit":
		return p.startCommit(command.Args)

	case "retry":
		return p.retryLast()

	case "copy":
		return p.copyCommand(command.Args)

	case "compact":
		return p.compactNow()

	case "undo":
		p.recoverWorkspace(recovery.OpUndo)
		return nil

	case "redo":
		p.recoverWorkspace(recovery.OpRedo)
		return nil

	case "restore":
		p.restoreCommand(command.Args)
		return nil

	case "connect":
		p.openConnectManager()
		return nil

	case "disconnect":
		p.disconnect(command.Args)
		return nil

	default:
		text := fmt.Sprintf("unknown command /%s — try /help", command.Name)
		if near, ok := SuggestCommand(command.Name); ok {
			text = fmt.Sprintf("unknown command /%s — did you mean /%s?", command.Name, near)
		}
		p.state.Apply(Notice{Text: text})
		return nil
	}
}

// handlePickerKey routes keys to the open selection overlay.
//
// Precedence is fixed (see the contract in picker.go): esc clears the query
// first and closes only when already empty; ctrl+c always closes; enter
// selects; arrows/pgup/pgdn/home/end navigate; left/right/ctrl+b/ctrl+f move
// the query cursor with backspace/delete editing; ctrl+r refreshes a stale
// model catalog; printable input — including space — inserts into the query.
// Nothing else reaches the composer while the overlay is open.
func (p *Program) handlePickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	picker := p.state.Picker
	// The theme and effort choosers are fixed-row cards, not searchable
	// catalogs: only navigation, selection, and dismissal are meaningful.
	// Inert keys never accumulate an invisible filter that Esc would clear
	// first.
	if picker != nil && (picker.Kind == PickerThemes || picker.Kind == PickerEfforts) {
		switch msg.String() {
		case "up", "k", "shift+tab":
			p.state.Apply(PickerMoved{Delta: -1})
		case "down", "j", "tab":
			p.state.Apply(PickerMoved{Delta: 1})
		case "enter":
			return p.choosePicker()
		case "esc", "ctrl+c", "q":
			p.closePicker()
		}
		return p, nil
	}
	switch msg.String() {
	case "esc":
		// The MCP manager has no search box and the /new creator's line is a
		// title rather than a query: Esc always closes both, discarding staged
		// changes or a typed name immediately.
		if picker != nil && (picker.Kind == PickerMCP || picker.Kind == PickerNewSession) {
			p.closePicker()
			return p, nil
		}
		if picker.Filter != "" {
			p.state.Apply(PickerFilterCleared{})
			return p, nil
		}
		p.closePicker()
		return p, nil
	case "ctrl+c":
		p.closePicker()
		return p, nil
	case "enter":
		return p.choosePicker()
	case "up", "ctrl+p", "shift+tab":
		p.state.Apply(PickerMoved{Delta: -1})
		return p, nil
	case "down", "ctrl+n", "tab":
		p.state.Apply(PickerMoved{Delta: 1})
		return p, nil
	case "pgup":
		p.state.Apply(PickerPaged{Delta: -1})
		return p, nil
	case "pgdown":
		p.state.Apply(PickerPaged{Delta: 1})
		return p, nil
	case "home", "ctrl+home":
		p.state.Apply(PickerTop{})
		return p, nil
	case "end", "ctrl+end":
		p.state.Apply(PickerBottom{})
		return p, nil
	case "left", "ctrl+b":
		p.state.Apply(PickerFilterCursorMoved{Delta: -1})
		return p, nil
	case "right", "ctrl+f":
		p.state.Apply(PickerFilterCursorMoved{Delta: 1})
		return p, nil
	case "ctrl+a":
		if picker != nil {
			p.state.Apply(PickerFilterCursorMoved{Delta: -len([]rune(picker.Filter))})
		}
		return p, nil
	case "ctrl+e":
		if picker != nil {
			p.state.Apply(PickerFilterCursorMoved{Delta: len([]rune(picker.Filter))})
		}
		return p, nil
	case " ", "space":
		// Space stages an MCP toggle; it is not a filter character here. Every
		// other picker keeps space in the query.
		if picker != nil && picker.Kind == PickerMCP {
			p.state.Apply(PickerToggled{})
			return p, nil
		}
		p.state.Apply(PickerTyped{Text: " "})
		return p, nil
	case "backspace", "ctrl+h":
		p.state.Apply(PickerFilterBackspace{})
		return p, nil
	case "delete", "ctrl+d":
		p.state.Apply(PickerFilterDelete{})
		return p, nil
	case "ctrl+r":
		// The MCP manager and the /new creator have no catalog to refresh;
		// Ctrl+R stays inert so opening or browsing them never starts
		// unrelated I/O.
		if picker != nil && (picker.Kind == PickerMCP || picker.Kind == PickerNewSession) {
			return p, nil
		}
		if cmd := p.refreshModelCatalog(); cmd != nil {
			return p, cmd
		}
		return p, nil
	default:
		// The MCP manager is keyboard-first and has no filter: printable input
		// must not accumulate an invisible query that Esc would clear instead
		// of closing.
		if picker != nil && picker.Kind == PickerMCP {
			return p, nil
		}
		// Space arrives as KeySpace, not KeyRunes: accept both, or
		// multiword search ("deepseek v4 free") silently loses its spaces.
		if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
			text := string(msg.Runes)
			if msg.Type == tea.KeySpace {
				text = " "
			}
			if text != "" {
				p.state.Apply(PickerTyped{Text: text})
			}
		}
		return p, nil
	}
}

// closePicker dismisses the overlay, restoring composer text saved when the
// picker opened over typing. Closing never selects, and never loses the
// saved draft.
func (p *Program) closePicker() {
	picker := p.state.Picker
	if picker != nil && picker.Kind == PickerMCP {
		// Esc discards staged changes: dropping the snapshot is what makes
		// "nothing was applied" true, even if a later picker reopens.
		p.mcpBefore = nil
	}
	p.state.Apply(PickerClosed{})
	if picker != nil && picker.Kind == PickerAmbiguousTask {
		// Cancelling the choice keeps the prompt editable in the composer.
		if text := p.takeAmbiguousPrompt(); text != "" {
			p.state.Apply(InputChanged{Text: text})
		}
	}
	if p.pickerRestoreSet {
		p.state.Apply(InputChanged{Text: p.pickerRestore})
		p.pickerRestore = ""
		p.pickerRestoreSet = false
	}
}

// choosePicker acts on the highlighted item, then closes the overlay.
func (p *Program) choosePicker() (tea.Model, tea.Cmd) {
	picker := p.state.Picker
	if picker == nil {
		return p, nil
	}
	item, ok := picker.Chosen()
	kind := picker.Kind
	if kind == PickerMCP {
		return p.applyMCPPicker(picker, item, ok)
	}
	// The /new creator reads its typed title from the still-open picker, then
	// closes it itself. Closing here first would discard the name.
	if kind == PickerNewSession {
		if !ok {
			p.closePicker()
			return p, nil
		}
		return p.chooseNewSession(item)
	}
	if kind == PickerAmbiguousTask {
		if !ok {
			p.closePicker()
			return p, nil
		}
		p.state.Apply(PickerClosed{})
		p.pickerRestore = ""
		p.pickerRestoreSet = false
		return p.chooseAmbiguousTask(item)
	}
	p.state.Apply(PickerClosed{})
	p.pickerRestore = ""
	p.pickerRestoreSet = false
	if !ok {
		return p, nil
	}

	switch kind {
	case PickerSessions:
		return p, p.resumeSession(item)
	case PickerModels:
		p.applyModelSwitch(item.Value)
		return p, nil
	case PickerJobs:
		p.state.Apply(Notice{Text: p.jobDetail(item.Value)})
		return p, nil
	case PickerThemes:
		p.applyTheme(item.Value)
		return p, nil
	case PickerEfforts:
		p.chooseEffort(item.Value)
		return p, nil
	case PickerTasks:
		return p.chooseTask(item)
	case PickerSnapshots:
		p.openRestoreConfirm(item.Value, item.Detail)
		return p, nil
	case PickerRestoreConfirm:
		if item.Value != "" && item.Value != restoreConfirmCancel {
			p.restoreSnapshot(item.Value)
		} else {
			p.state.Apply(Notice{Text: "restore cancelled; workspace unchanged"})
		}
		return p, nil
	case "connect-models":
		p.finishConnect(item)
		return p, nil
	default:
		return p, nil
	}
}

// applyMCPPicker commits the staged MCP changes and closes the manager.
//
// Space only stages state, so this is the one place a server change becomes
// real. Esc never reaches it, which is what makes cancel side-effect free.
func (p *Program) applyMCPPicker(picker *PickerState, item PickerItem, ok bool) (tea.Model, tea.Cmd) {
	if !ok {
		p.closePicker()
		return p, nil
	}
	if item.Value == MCPAddValue {
		p.closePicker()
		hint := MCPAddHintText("")
		if p.mcp.AddHint != nil {
			hint = p.mcp.AddHint()
		}
		p.state.Apply(Notice{Text: hint})
		return p, nil
	}
	changes := mcpPickerChanges(picker, p.mcpBefore)
	p.closePicker()
	if len(changes) == 0 {
		p.state.Apply(Notice{Text: "no MCP changes"})
		return p, nil
	}
	if p.mcp.Apply == nil {
		p.state.Apply(Notice{Text: "applying MCP changes is unavailable in this session"})
		return p, nil
	}
	return p, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		p.publish(Notice{Text: RenderMCPApplyResults(p.mcp.Apply(ctx, changes))})
		return nil
	}
}

// openNewSessionPicker opens the explicit /new creator.
//
// It reuses the generic picker state — no second list implementation — but the
// card renders as a modal and its line is a custom title rather than a search
// query. Esc cancels without touching session or task state; Enter creates
// exactly one session. A name argument creates directly with that title
// instead of opening the creator.
func (p *Program) openNewSessionPicker(args []string) {
	if name := strings.TrimSpace(strings.Join(args, " ")); name != "" {
		p.createNewSessionWithTitle(name)
		return
	}
	p.state.Apply(PickerOpened{
		Kind:  PickerNewSession,
		Title: "New Session",
		Items: []PickerItem{
			{Title: "Auto (Local Title)", Detail: "derived locally from the first prompt", Value: newSessionAutoValue},
			{Title: "Custom Name...", Detail: "type a name in the line below", Value: newSessionCustomValue},
		},
	})
}

// chooseNewSession acts on the /new creator selection.
//
// The custom row takes the title typed into the picker line; the auto row and
// an empty custom line both create an untitled session whose title is derived
// locally when the first prompt is submitted. The picker is closed here so a
// second Enter finds no picker and cannot create a second session.
func (p *Program) chooseNewSession(item PickerItem) (tea.Model, tea.Cmd) {
	title := ""
	if picker := p.state.Picker; picker != nil {
		title = picker.NewSessionCustomTitle()
	}
	p.state.Apply(PickerClosed{})
	p.pickerRestore = ""
	p.pickerRestoreSet = false
	switch item.Value {
	case newSessionAutoValue, newSessionCustomValue, "new":
	default:
		return p, nil
	}
	p.createNewSession(title)
	return p, nil
}

// createNewSessionWithTitle creates a session directly for "/new <name>".
func (p *Program) createNewSessionWithTitle(name string) {
	p.createNewSession(strings.Join(strings.Fields(name), " "))
}

// createNewSession creates and adopts exactly one session. A pending
// uncommitted transaction is surfaced first so /new never silently detaches
// staged work.
func (p *Program) createNewSession(title string) {
	if p.newSessionCreating {
		return
	}
	if p.openAgentTxGuard() {
		p.pendingTxContinuation = func() tea.Cmd {
			p.createNewSessionNow(title)
			return nil
		}
		return
	}
	p.createNewSessionNow(title)
}

// createNewSessionNow is the unguarded new-session transition used after the
// pending transaction warning has been resolved.
func (p *Program) createNewSessionNow(title string) {
	if p.newSessionCreating {
		return
	}
	p.newSessionCreating = true
	defer func() { p.newSessionCreating = false }()
	if p.sessionActions.New == nil {
		p.state.Apply(Notice{Text: "new session is unavailable"})
		return
	}
	p.cancelTurnForNewSession()
	sess, opened, err := p.sessionActions.New()
	if err != nil {
		p.state.Apply(Notice{Text: "new session: " + err.Error()})
		return
	}
	// /new starts a new task boundary from the host workspace: adoptSession
	// detaches the prior task binding and active transaction pointer, and the
	// first intent in the session cannot auto-attach an archived task.
	p.adoptSession(sess, opened)
	if sess != nil {
		p.mu.Lock()
		p.freshTaskBoundarySession = sess.ID
		p.mu.Unlock()
	}
	if title != "" && p.sessionActions.Rename != nil && sess != nil {
		if err := p.sessionActions.Rename(sess.ID, title); err == nil {
			sess.Title = title
			p.state.Apply(SessionTitleUpdated{ID: sess.ID, Title: title})
		}
	}
	p.PublishNotice("New task boundary. Previous tasks remain available through /task list.")
	p.recordTaskDecision("NEW_SESSION")
}

// cancelTurnForNewSession aborts the in-flight turn so its history and
// transcript cannot leak into the new session. It checks the cancellation
// handle directly rather than only the view's Busy flag: tests drive runTurn
// without the Update loop, so Busy may be stale while a turn is running.
func (p *Program) cancelTurnForNewSession() {
	p.mu.Lock()
	hasTurn := p.cancelTurn != nil
	p.mu.Unlock()
	if hasTurn || p.state.Status.Busy {
		p.cancelTurnNow()
	}
}

// detachTaskForNewSession preserves the active task as resumable without
// blocking the new session. It never deletes durable work: the controller
// archives the task and clears only the session binding.
func (p *Program) detachTaskForNewSession() {
	p.mu.Lock()
	p.lastParkedTaskID = ""
	p.mu.Unlock()
	if p.task.Detach == nil {
		return
	}
	projection := p.task.Detach()
	if projection.Err != "" {
		// A failed detach leaves the task attached. Clearing the header would
		// make the UI contradict the live session boundary.
		p.state.Apply(Notice{Text: "new session: " + projection.Err})
		return
	}
	if projection.ID != "" {
		// The detached task stays resumable through /task list; publishing it
		// into the new session's transcript left the prior task card visible
		// under the first prompt of the new boundary.
		p.recordTaskDecision("TASK_DETACH")
	}
	p.ClearTask()
}

// chooseTask resumes the task chosen from the /task resume picker.
func (p *Program) chooseTask(item PickerItem) (tea.Model, tea.Cmd) {
	if p.task.ResumeTask == nil {
		p.state.Apply(Notice{Text: "task resume is unavailable"})
		return p, nil
	}
	projection := p.task.ResumeTask(item.Value)
	if projection.Err != "" {
		p.state.Apply(Notice{Text: "task resume: " + projection.Err})
		return p, nil
	}
	p.clearParkedTask(projection.ID)
	p.recordTaskBinding(projection.ID)
	p.PublishTask(projection)
	p.restoreResumedAuthority()
	p.state.Apply(Notice{Text: "resumed task: " + projection.Objective})
	p.recordTaskDecision("EXPLICIT_RESUME")
	return p, nil
}

// chooseAmbiguousTask resolves the picker opened when several resumable tasks
// matched one continuation prompt.
//
// The pending prompt is consumed here: "Start a new task" runs it under the
// explicit new-task policy, and a task row resumes that task first and then
// runs the same prompt against it. The user never retypes the prompt or has
// to open a fresh session first. A failed resume restores the prompt instead
// of dropping it.
func (p *Program) chooseAmbiguousTask(item PickerItem) (tea.Model, tea.Cmd) {
	prompt := p.takeAmbiguousPrompt()
	if strings.TrimSpace(prompt) == "" {
		p.state.Apply(Notice{Text: "the matched prompt is no longer pending"})
		return p, nil
	}
	if item.Value == ambiguousNewTaskValue {
		p.state.Apply(Notice{Text: "starting a new task"})
		return p, p.startTurnNewTask(prompt)
	}
	if p.task.ResumeTask == nil {
		p.restoreAuthorityRequest(prompt)
		p.state.Apply(Notice{Text: "task resume is unavailable"})
		return p, nil
	}
	projection := p.task.ResumeTask(item.Value)
	if projection.Err != "" {
		p.restoreAuthorityRequest(prompt)
		p.state.Apply(Notice{Text: "task resume: " + projection.Err})
		return p, nil
	}
	p.clearParkedTask(projection.ID)
	p.recordTaskBinding(projection.ID)
	p.PublishTask(projection)
	p.restoreResumedAuthority()
	p.state.Apply(Notice{Text: "resumed task: " + projection.Objective})
	p.recordTaskDecision("EXPLICIT_RESUME")
	return p, p.startTurn(prompt)
}

// recordTaskDecision stores the internal classification for observability. It
// answers why a task was (or was not) resumed without exposing internals to
// the transcript.
func (p *Program) recordTaskDecision(decision string) {
	p.mu.Lock()
	p.lastTaskDecision = decision
	p.mu.Unlock()
}

// TaskDecision returns the last internal task classification.
func (p *Program) TaskDecision() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastTaskDecision
}

// jobDetail renders one background job for the transcript, preferring the
// listed snapshot's output tail over the bare picker line.
func (p *Program) jobDetail(id string) string {
	for _, job := range p.lastJobs {
		if job.ID != id {
			continue
		}
		status := fmt.Sprintf("exit %d", job.ExitCode)
		if job.Running {
			status = "running, " + job.Elapsed + " elapsed"
		}
		if strings.TrimSpace(job.Tail) == "" {
			return fmt.Sprintf("%s %s (%s, no output yet)", job.ID, job.Command, status)
		}
		return fmt.Sprintf("%s %s (%s)\n%s", job.ID, job.Command, status, job.Tail)
	}
	return id
}

// ctrlCExitHint is the deliberate-exit affordance shown when Ctrl+C has
// nothing left to abort. It names the two chords that actually quit so the
// user discovers them instead of losing a session to a reflex.
const ctrlCExitHint = "Press Ctrl+D or type /exit to quit"

// interruptOrClear handles ctrl+c at the composer.
//
// The reflex abort key is layered from safest to most destructive, so a
// single stray press can never discard a session:
//
//   - an open overlay closes and focus returns to the composer;
//   - a running turn (or tool) is interrupted and the runtime returns to idle;
//   - a non-empty composer is cleared to an empty prompt line;
//   - only an already-empty, idle composer explains the deliberate exit
//     chords instead of quitting.
func (p *Program) interruptOrClear() (tea.Model, tea.Cmd) {
	if p.state.QuitConfirm != nil {
		// An open quit confirmation owns the abort key: dismiss it rather
		// than quitting, cancelling a running turn the same way esc would.
		p.state.Apply(QuitConfirmClosed{})
		if p.state.Status.Busy {
			p.cancelTurnNow()
		}
		return p, nil
	}
	if p.state.Plane != nil {
		p.closePlane()
		return p, nil
	}
	if p.state.HelpModal != nil {
		p.closeHelpCenter()
		return p, nil
	}
	if p.state.SettingsModal != nil {
		p.closeSettings()
		return p, nil
	}
	if p.state.InfoModal != nil || p.state.InformationModal != nil {
		p.state.Apply(InfoModalClosed{})
		p.state.Apply(InformationModalClosed{})
		return p, nil
	}
	if p.state.Picker != nil {
		p.closePicker()
		return p, nil
	}
	// While the support overlay is open, ctrl+c cancels a running
	// support turn or closes an idle panel. It never quits the session
	// from behind the overlay and never touches the main turn.
	if p.state.SupportPanel != nil {
		if p.state.SupportBusy() {
			p.cancelSupportNow("cancelled")
			return p, nil
		}
		p.state.Apply(SupportClosed{})
		return p, nil
	}
	// A running "!" escape is foreground work: the abort key stops it before
	// reaching for typed text or the deliberate-exit hint. It is checked
	// before the turn so the most recent foreground action stops first.
	if p.state.runningShell() != nil {
		p.cancelShellNow()
		return p, nil
	}
	// A running turn wins over typed text: the interrupt must reach the
	// stream or tool, not just the buffer, so work can actually be stopped.
	if p.state.Status.Busy {
		p.cancelTurnNow()
		return p, nil
	}
	// The inline palette is chrome over the composer: ctrl+c dismisses it
	// the way esc does and keeps the draft rather than clearing it. A hidden
	// palette already reports no rows, so an empty result falls through.
	if paletteOwnsKeys(p.state) {
		p.state.PaletteHide = true
		return p, nil
	}
	if p.state.Input != "" {
		// Clear the prompt buffer — paste pills included, since setComposer
		// prunes chips whose labels vanish — leaving the cursor on an empty
		// prompt line. Ctrl+C means "abandon what I'm typing", not "quit".
		p.state.Apply(ComposerChanged{Text: "", Cursor: 0})
		return p, nil
	}
	// Nothing left to abort. Teach the deliberate exit chords instead of
	// quitting on a reflex; a repeated press must not stack the same hint.
	if !p.lastEntryIsNotice(ctrlCExitHint) {
		p.state.Apply(Notice{Text: ctrlCExitHint})
	}
	return p, nil
}

// lastEntryIsNotice reports whether the newest transcript entry is exactly
// the given notice, so a repeated keypress cannot stack identical hints.
func (p *Program) lastEntryIsNotice(text string) bool {
	n := len(p.state.Entries)
	if n == 0 {
		return false
	}
	last := p.state.Entries[n-1]
	return last.Kind == EntryNotice && last.Notice == text
}

// cancelSupportNow aborts the in-flight support turn, if any.
//
// Cancellation is a single semantic transition: the reducer makes repeated
// requests idempotent, so one Ctrl+C produces one terminal Cancelled state
// and never a stream of duplicates. The spinner stops with the transition
// itself, because the overlay derives it from the panel status rather than
// from the loop unwinding.
func (p *Program) cancelSupportNow(note string) {
	p.mu.Lock()
	cancel := p.supportCancel
	p.mu.Unlock()

	// Runs on the update goroutine, which owns the state: the read is
	// direct, like every other state read here.
	seq := 0
	if p.state.SupportPanel != nil {
		seq = p.state.SupportPanel.Seq
	}
	if seq == 0 {
		seq = p.state.SupportSeq
	}

	if cancel != nil {
		cancel()
	}
	text := note
	if text == "" {
		text = "cancelled"
	}
	p.state.Apply(SupportCancelledEvent{Seq: seq, Text: text})
}

// cancelTurnNow aborts the in-flight turn, if any.
//
// A tool blocked in its approval prompt is denied first: without that the
// turn would stay parked on a question nobody will answer, and the
// cancellation would take effect never. Queued prompts are dropped with it:
// they were typed against a turn the user just abandoned, and silently
// starting one afterwards would undo the cancellation.
//
// Cancellation is a single semantic transition: the reducer makes repeated
// requests idempotent, so one Ctrl+C produces one terminal Cancelled state
// and one user-visible line, never a stream of duplicates. The spinner stops
// with the transition itself, not when the loop unwinds, so the footer can
// never report working after the turn has terminated.
func (p *Program) cancelTurnNow() {
	// Any real interrupt consumes an armed Esc confirmation. Ctrl+C and
	// /cancel stay single-step, and a later Esc must start a fresh first press
	// rather than inheriting this turn's window.
	p.state.resetInterruptConfirm()

	// A commit proposal has its own lifetime. /commit is an independent
	// interactive command, so cancelling an unrelated turn must not abort it;
	// user cancellation, session changes, and quitting cancel it explicitly.
	// Claim the terminal transition before the context is cancelled. The
	// post-run path claims the same state with a CAS; a cancel that gets here
	// first therefore cannot be lost between its ctx check and Complete.
	p.turnTerminal.Store(turnTerminalCancelled)

	p.mu.Lock()
	cancel := p.cancelTurn
	p.mu.Unlock()

	if p.pending != nil || len(p.approvalQueue) > 0 {
		p.denyApprovals("cancelled")
	}
	if cancel != nil {
		cancel()
	}
	p.state.Apply(TurnCancelled{Seq: p.state.TurnSeq, At: time.Now()})
}

// queue holds a prompt typed while a turn runs. Past the cap it refuses with
// a notice rather than silently dropping words the user typed.
func (p *Program) queue(text string) tea.Cmd {
	if len(p.state.Queued) >= maxQueued {
		p.state.Apply(Notice{Text: "queue is full: wait for the turn to finish"})
		return nil
	}
	p.state.Apply(MessageQueued{Text: text})
	p.state.Apply(InputChanged{Text: ""})
	return nil
}

// switchWorkspace routes /ask, /fuzz, /build through the owner seam.
//
// The transition happens at a turn boundary: a running turn keeps the
// authority it started under, so one execution never spans two workspaces.
func (p *Program) switchWorkspace(name string) bool {
	if p.workspace.Switch == nil {
		p.state.Apply(Notice{Text: "workspace switching is unavailable"})
		return false
	}
	// A workspace switch underneath an open support panel would move the
	// authority a running SUP turn executes under. Refused until the
	// panel closes (Esc); the turn boundary rule stays intact.
	if p.state.SupportPanel != nil {
		p.state.Apply(Notice{Text: "close support first (Esc) before switching workspace"})
		return false
	}
	if p.state.Status.Busy {
		p.state.Apply(Notice{Text: "wait for the turn to finish before switching workspace"})
		return false
	}
	if p.workspace.Current != nil && strings.EqualFold(p.workspace.Current(), name) {
		return true
	}
	if err := p.workspace.Switch(name); err != nil {
		p.state.Apply(Notice{Text: "workspace: " + err.Error()})
		return false
	}
	return true
}

// It exists so a test can exercise the dispatch table without a Bubble Tea
// runtime; the returned command would be a no-op there anyway.
// applyModelSwitch resolves a model id through the loop and refreshes the
// status line from what the loop will actually call.
func (p *Program) applyModelSwitch(id string) {
	if p.setModel == nil {
		p.state.Apply(Notice{Text: "model switching is unavailable"})
		return
	}
	if err := p.setModel(id); err != nil {
		p.state.Apply(Notice{Text: "model: " + err.Error()})
		return
	}
	// The status line is read from state, so refreshing it here keeps the
	// footer in step with what the loop will actually call. Effort stays as
	// set: a bare id switch carries no level, so the existing badge (or a
	// variant suffix in the new id) stands.
	p.state.Status.Model = p.currentModel()
	if p.loop != nil {
		p.state.Status.Advisory = localStatusAdvisory(p.loop.Model())
	}
	// A small local model still runs; the note names the measured reliability
	// limit once per switch so the user can supervise rather than discover it
	// through a failed evidence contract.
	if p.loop != nil {
		if note := localCapabilityNote(p.loop.Model()); note != "" {
			p.state.Apply(Notice{Text: note})
		}
	}
	// The new model carries a new price schedule; the existing session counts
	// must be revalued or the footer keeps the old model's spend.
	p.publishSessionUsage()
}

// smallLocalModelBillions is the parameter count below which multi-step tool
// use on a local model is worth naming as a reliability limit.
const smallLocalModelBillions = 7

// localStatusAdvisory is the one-segment status-bar form of the local-model
// limit. It names the consequence, not the parameter count, so a narrow
// terminal keeps the useful half.
//
// The gate reads ParameterBillions, which a local runtime reports as the
// model's *total* size. An MoE's active parameter count is not published in a
// provider-agnostic field, so no note is inferred from expert ratios: a
// fabricated number would be worse than silence. The review footer's narrowing
// hint covers every local model regardless of size.
func localStatusAdvisory(model ai.Model) string {
	if !model.Local || model.ParameterBillions <= 0 || model.ParameterBillions >= smallLocalModelBillions {
		return ""
	}
	return fmt.Sprintf("local %.0fB: exploration may stall", model.ParameterBillions)
}

// localNarrowHint suggests the cheapest way to make an open-ended request
// tractable for a local model: name the files instead of asking it to plan a
// survey. It is advice for the human, appended to the review footer.
func localNarrowHint(model ai.Model) string {
	if !model.Local {
		return ""
	}
	return `Local model: name the files to read, e.g. "read index.html and styles.css, then summarize the project".`
}

// localCapabilityNote is the non-blocking advisory for a small local model.
//
// It reports the parameter count the local runtime published, never an
// inference from the model id, and it withholds no capability: the model still
// runs, and the runtime still stops a run that cannot meet its evidence
// contract.
func localCapabilityNote(model ai.Model) string {
	if !model.Local || model.ParameterBillions <= 0 || model.ParameterBillions >= smallLocalModelBillions {
		return ""
	}
	return fmt.Sprintf("%s is a %.1fB local model: multi-step tool use is less reliable. The runtime will stop a run that cannot meet its evidence contract; supervise or switch to a larger model.",
		model.Ref(), model.ParameterBillions)
}

// effortCommand reports or changes the active workspace role's thinking
// effort. Bare /effort opens the chooser; an explicit argument applies
// directly for scripted and muscle-memory use. The role is the session's own
// authority: /effort inside ASK edits ASK, never a role the session is not
// calling.
func (p *Program) effortCommand(args []string) {
	role := p.activeEffortRole()
	if role == "" {
		p.state.Apply(Notice{Text: "effort: the active workspace role is unknown"})
		return
	}
	if p.modelControl.SetEffort == nil {
		p.state.Apply(Notice{Text: "effort: role configuration is unavailable"})
		return
	}
	// A running turn reads the level for the request it already started.
	// Moving it mid-turn would make that turn inconsistent with itself, so
	// the change waits for the next boundary. A picker opened now would only
	// be refused when it was applied.
	if p.state.Status.Busy {
		p.state.Apply(Notice{Text: "wait for the turn to finish before changing effort"})
		return
	}
	if len(args) == 0 {
		p.openEffortPicker(role)
		return
	}
	if len(args) > 1 {
		p.state.Apply(Notice{Text: "usage: /effort <level|off|auto>"})
		return
	}
	p.applyEffort(role, args[0])
}

// openEffortPicker builds the active role's fixed effort card. The current
// mode is highlighted: an explicit level, Off, or Auto. Auto is first so the
// role can choose demand without knowing the spelling; it is active only when
// demand actually owns the role, never merely because no level is stored.
func (p *Program) openEffortPicker(role string) {
	assignment := p.effortAssignment(role)
	current := NormalizeEffort(p.state.Status.Effort)
	if current == "" && p.currentEffort != nil {
		current = NormalizeEffort(p.currentEffort())
	}
	configured := strings.ToLower(strings.TrimSpace(assignment.Effort))
	items := []PickerItem{
		{Title: "Auto", Detail: effortAutoDetail(configured, current, assignment.Auto, assignment.EffortMode), Value: EffortAuto, Active: assignment.Auto},
		{Title: "Off", Detail: "minimize thinking for this role", Value: EffortOff, Active: assignment.EffortMode == EffortModeOff},
	}
	seen := map[string]bool{EffortAuto: true, EffortOff: true}
	for _, candidate := range assignment.Efforts {
		level := strings.ToLower(strings.TrimSpace(candidate))
		if level == "" || seen[level] {
			continue
		}
		seen[level] = true
		items = append(items, PickerItem{Title: effortTitle(level), Value: level, Active: configured == level})
	}
	cursor := 0
	for i := range items {
		if items[i].Active {
			cursor = i
			break
		}
	}
	if cursor < 0 || cursor >= len(items) {
		cursor = 0
	}
	p.state.Apply(PickerOpened{
		Kind:   PickerEfforts,
		Title:  "Thinking effort",
		Cursor: cursor,
		Items:  items,
	})
}

// chooseEffort applies the picker's choice to the role the card was opened
// for. The picker is fixed-row and modal, so the active role cannot move while
// it is open.
func (p *Program) chooseEffort(level string) {
	role := p.activeEffortRole()
	if role == "" {
		p.state.Apply(Notice{Text: "effort: the active workspace role is unknown"})
		return
	}
	p.applyEffort(role, level)
}

// applyEffort persists and applies one level through the authority seam, then
// keeps the header badge and confirmation in step with what it accepted.
func (p *Program) applyEffort(role, effort string) {
	result, _, err := p.modelControl.SetEffort(role, effort)
	if err != nil {
		p.state.Apply(Notice{Text: "effort: " + sanitizeInline(err.Error())})
		return
	}
	if strings.EqualFold(result.Role, role) {
		p.state.Status.Effort = NormalizeEffort(result.Effort)
		if p.state.Status.Effort == "" && p.currentEffort != nil {
			p.state.Status.Effort = NormalizeEffort(p.currentEffort())
		}
	}
	p.state.Apply(Notice{Text: FormatEffortApplied(result, p.state.Status.Model)})
}

// effortAssignment resolves one role's row for the picker. A missing roster
// leaves only the universal Auto/Off choices: the UI never invents a ladder.
func (p *Program) effortAssignment(role string) RoleAssignment {
	if p.modelControl.Effort != nil {
		return p.modelControl.Effort(role)
	}
	assignment := RoleAssignment{Role: role}
	if p.modelControl.Roles != nil {
		if found, ok := roleAssignmentFor(p.modelControl.Roles(), role); ok {
			assignment = found
		}
	}
	return assignment
}

// activeEffortRole names the role /effort edits: the session's own workspace,
// or the published chrome workspace when the host did not name an active role.
func (p *Program) activeEffortRole() string {
	if p.modelControl.ActiveRole != nil {
		if role := strings.ToLower(strings.TrimSpace(p.modelControl.ActiveRole())); role != "" {
			return role
		}
	}
	return strings.ToLower(strings.TrimSpace(p.state.Status.Workspace))
}

// openModelPicker browses the available models instead of requiring an exact
// id. The snapshot answers instantly from bundled plus cached rows; a stale
// snapshot refreshes asynchronously without blocking the event loop, and the
// picker stays usable (scrollable, searchable) while loading. Without any
// lister it degrades to reporting the current model, which is what the
// command did before the picker existed.
func (p *Program) openModelPicker() tea.Cmd {
	snapshot, ok := p.modelSnapshot()
	if !ok {
		p.state.Apply(Notice{Text: "model: " + p.state.Status.Model})
		return nil
	}
	// An empty snapshot with a refresh hook is a cache miss, not a dead end:
	// open the picker in its existing loading state and hydrate it in the
	// background. Without a hook there is nothing to hydrate, so say so.
	loading := snapshot.Origin == "loading" || (len(snapshot.Options) == 0 && p.catalog.Refresh != nil)
	if len(snapshot.Options) == 0 && !loading {
		p.state.Apply(Notice{Text: "no models known"})
		return nil
	}
	active := ""
	if p.currentModel != nil {
		active = p.currentModel()
	}
	for i := range snapshot.Options {
		snapshot.Options[i].Active = snapshot.Options[i].ID == active
	}
	p.state.Apply(PickerOpened{
		Kind:    PickerModels,
		Title:   "models",
		Items:   optionsToItems(snapshot.Options),
		Loading: loading,
		Origin:  snapshot.Origin,
		Stale:   snapshot.Stale,
	})
	// The snapshot is the boot roster. Revalidate it in the background, after
	// the picker is already visible: refresh time must never determine
	// time-to-first-picker.
	return p.issueRefresh()
}

// openModelControl opens the persistent split-pane control plane behind
// /model. It builds the roster and role list from the caller's hooks and
// never persists anything itself: choosing a role routes through Assign,
// which owns validation, the configuration authority, and the runtime.
func (p *Program) openModelControl() tea.Cmd {
	snapshot, ok := p.modelSnapshot()
	if !ok {
		p.state.Apply(Notice{Text: "model: " + p.state.Status.Model})
		return nil
	}
	active := ""
	if p.currentModel != nil {
		active = p.currentModel()
	}
	listed := false
	for i := range snapshot.Options {
		snapshot.Options[i].Active = snapshot.Options[i].ID == active
		if snapshot.Options[i].Active {
			listed = true
		}
	}
	// An empty or partial roster is not proof the active model vanished: only
	// a non-stale snapshot may claim it is unavailable.
	activeMissing := ""
	if active != "" && len(snapshot.Options) > 0 && !listed && !snapshot.Stale {
		activeMissing = active
	}
	var providers []ProviderRow
	if p.modelControl.Providers != nil {
		providers = p.modelControl.Providers()
	}
	var roles []RoleAssignment
	if p.modelControl.Roles != nil {
		roles = p.modelControl.Roles()
	}
	var endpoints []EndpointOption
	if p.modelControl.Endpoints != nil {
		endpoints = p.modelControl.Endpoints()
	}
	activeRole := ""
	if p.modelControl.ActiveRole != nil {
		activeRole = p.modelControl.ActiveRole()
	}
	loading := snapshot.Origin == "loading" || (len(snapshot.Options) == 0 && p.catalog.Refresh != nil)
	p.state.Apply(ModelPlaneOpened{
		Providers:     providers,
		Models:        snapshot.Options,
		Roles:         roles,
		Endpoints:     endpoints,
		ActiveRole:    activeRole,
		Loading:       loading,
		Origin:        snapshot.Origin,
		Stale:         snapshot.Stale,
		SyncedAt:      snapshot.SyncedAt,
		Added:         snapshot.Added,
		Removed:       snapshot.Removed,
		Failed:        snapshot.Failed,
		ActiveMissing: activeMissing,
	})
	if p.state.Plane != nil {
		p.state.Plane.SetVisibleRows(planeRowsFor(p.state))
	}
	// Render from the cached snapshot first; revalidate it in the background.
	// The providers and roles above are local reads, so nothing on this path
	// waits for provider discovery or a remote catalog.
	return p.issueRefresh()
}

// closePlane dismisses the control plane without applying anything.
func (p *Program) closePlane() {
	p.state.Apply(ModelPlaneClosed{})
}

// handlePlaneKey routes keys to the open control plane.
//
// The interaction contract is a linear, transactional flow. MODEL mode runs
// model -> role -> effort -> apply; ROLES mode runs role -> model -> effort ->
// apply. Every step owns only transient state: nothing is persisted until the
// explicit Enter on the effort (or apply) step, and Esc backs out a step
// without touching configuration. Tab switches between the MODEL and ROLES
// modes. Search owns printable input, so no letter ever executes a command.
func (p *Program) handlePlaneKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	plane := p.state.Plane
	// Ctrl+R is the escape hatch from every modal state, including the
	// search box and the strict prompts below: refreshing rows never edits
	// the staged transaction, so it cannot half-apply anything.
	if msg.String() == "ctrl+r" {
		if cmd := p.refreshPlaneCatalog(); cmd != nil {
			return p, cmd
		}
		return p, nil
	}
	// The inline key prompt owns the keyboard while open: typing masks,
	// Enter saves through the credential seam, Esc abandons the input.
	if plane.Auth != nil {
		return p.handlePlaneAuthKey(msg)
	}
	// An open variant prompt owns the keyboard: nothing behind it moves
	// until a variant is confirmed or the prompt is abandoned.
	if plane.Variant != nil {
		return p.handleVariantKey(msg)
	}
	if plane.CustomDelete != nil {
		return p.handleCustomDeleteKey(msg)
	}
	if plane.CustomActive() && plane.Stage == PlaneStageBrowse {
		switch plane.CustomView {
		case CustomViewEditor:
			return p.handleCustomEditorKey(msg)
		case CustomViewDiscovery:
			return p.handleCustomDiscoveryKey(msg)
		default:
			return p.handleCustomBrowseKey(msg)
		}
	}
	switch plane.Stage {
	case PlaneStageBrowse:
		if plane.Mode == PlaneRoles {
			return p.handleRoleBrowseKey(msg)
		}
		return p.handleModelBrowseKey(msg)
	case PlaneStageModel:
		return p.handleModelBrowseKey(msg)
	default:
		return p.handlePlaneStageKey(msg)
	}
}

// handleModelBrowseKey drives the model list, shared by MODEL browsing and the
// roles-flow model step. Enter confirms the highlighted model and advances the
// flow; in roles mode it continues to effort, in model mode to role selection.
func (p *Program) handleModelBrowseKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	plane := p.state.Plane
	inFlow := plane.Stage == PlaneStageModel
	switch msg.String() {
	case "esc", "ctrl+c":
		if inFlow {
			p.state.Apply(PlaneStageCancelled{})
			return p, nil
		}
		// Leaving search keeps the query; a second Esc clears it; a third
		// closes. Closing never applies anything.
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFocusSet{Focus: PlaneFocusModels})
			return p, nil
		}
		if plane.Filter != "" {
			p.state.Apply(PlaneFilterCleared{})
			return p, nil
		}
		p.closePlane()
		return p, nil
	case "tab", "shift+tab":
		if inFlow {
			// Mid-flow, Tab is not a step; keep the user where they are.
			return p, nil
		}
		p.state.Apply(PlaneModeToggled{})
		return p, nil
	case "left":
		// The left arrow docks focus on the PROVIDERS pane; inside the
		// search box it moves the query cursor instead.
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFilterCursorMoved{Delta: -1})
			return p, nil
		}
		if !inFlow {
			p.state.Apply(PlaneFocusSet{Focus: PlaneFocusProviders})
		}
		return p, nil
	case "ctrl+b":
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFilterCursorMoved{Delta: -1})
			return p, nil
		}
		if !inFlow {
			p.state.Apply(PlaneFocusMoved{Delta: -1})
		}
		return p, nil
	case "right":
		// The right arrow docks focus on the MODELS list; inside the
		// search box it moves the query cursor instead.
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFilterCursorMoved{Delta: 1})
			return p, nil
		}
		if !inFlow {
			p.state.Apply(PlaneFocusSet{Focus: PlaneFocusModels})
		}
		return p, nil
	case "ctrl+f":
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFilterCursorMoved{Delta: 1})
			return p, nil
		}
		if !inFlow {
			p.state.Apply(PlaneFocusMoved{Delta: 1})
		}
		return p, nil
	case "up", "ctrl+p":
		p.state.Apply(PlaneMoved{Delta: -1})
		return p, nil
	case "down", "ctrl+n":
		p.state.Apply(PlaneMoved{Delta: 1})
		return p, nil
	case "pgup":
		p.state.Apply(PlanePaged{Delta: -1})
		return p, nil
	case "pgdown":
		p.state.Apply(PlanePaged{Delta: 1})
		return p, nil
	case "home", "ctrl+home":
		p.state.Apply(PlaneTop{})
		return p, nil
	case "end", "ctrl+end":
		p.state.Apply(PlaneBottom{})
		return p, nil
	case "ctrl+a":
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFilterCursorMoved{Delta: -len([]rune(plane.Filter))})
		}
		return p, nil
	case "ctrl+e":
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFilterCursorMoved{Delta: len([]rune(plane.Filter))})
			return p, nil
		}
		// Inline credential entry is a providers-pane action in browse
		// mode only. On the models list or the search box it stays a
		// no-op (search keeps its end-of-line behaviour above), so a
		// stray chord never opens a prompt over the wrong target.
		if !inFlow && plane.Focus == PlaneFocusProviders {
			p.state.Apply(PlaneAuthOpened{})
		}
		return p, nil
	case "backspace", "ctrl+h":
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFilterBackspace{})
		}
		return p, nil
	case "delete", "ctrl+d":
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFilterDelete{})
		}
		return p, nil
	case "enter":
		switch {
		case inFlow:
			p.choosePlaneModel()
		case plane.Focus == PlaneFocusProviders, plane.Focus == PlaneFocusSearch:
			// Start of the flow: move to the model list.
			p.state.Apply(PlaneFocusSet{Focus: PlaneFocusModels})
		default:
			p.stagePlaneModel()
		}
		return p, nil
	case "r":
		// r refreshes from the provider/model lists. In the search box it is
		// text: typing must never trigger network I/O.
		if plane.Focus == PlaneFocusProviders || plane.Focus == PlaneFocusModels {
			if cmd := p.refreshPlaneCatalog(); cmd != nil {
				return p, cmd
			}
			return p, nil
		}
		fallthrough
	default:
		if msg.Type != tea.KeyRunes && msg.Type != tea.KeySpace {
			return p, nil
		}
		text := string(msg.Runes)
		if msg.Type == tea.KeySpace {
			text = " "
		}
		if text == "" {
			return p, nil
		}
		// No shortcut is needed to search — typing is enough. A printable
		// outside the input focuses search first and lands in the query, so
		// it can never execute a command.
		if plane.Focus != PlaneFocusSearch {
			p.state.Apply(PlaneFocusSet{Focus: PlaneFocusSearch})
		}
		p.state.Apply(PlaneTyped{Text: text})
		return p, nil
	}
}

// handleCustomBrowseKey drives the Custom endpoint list and endpoint detail.
// It keeps the existing pane contract: arrows move, Enter opens or assigns,
// Esc backs out one level, and letters are actions because the right pane has
// no search box of its own.
func (p *Program) handleCustomBrowseKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	plane := p.state.Plane
	switch msg.String() {
	case "esc", "ctrl+c":
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFocusSet{Focus: PlaneFocusModels})
			return p, nil
		}
		if plane.CustomView == CustomViewEndpoint {
			p.state.Apply(PlaneEndpointBack{})
			return p, nil
		}
		if plane.Filter != "" {
			p.state.Apply(PlaneFilterCleared{})
			return p, nil
		}
		p.closePlane()
		return p, nil
	case "tab", "shift+tab":
		p.state.Apply(PlaneModeToggled{})
		return p, nil
	case "left", "ctrl+b":
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFilterCursorMoved{Delta: -1})
			return p, nil
		}
		p.state.Apply(PlaneFocusSet{Focus: PlaneFocusProviders})
		return p, nil
	case "right", "ctrl+f":
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFilterCursorMoved{Delta: 1})
			return p, nil
		}
		p.state.Apply(PlaneFocusSet{Focus: PlaneFocusModels})
		return p, nil
	case "up", "ctrl+p":
		p.state.Apply(PlaneMoved{Delta: -1})
		return p, nil
	case "down", "ctrl+n":
		p.state.Apply(PlaneMoved{Delta: 1})
		return p, nil
	case "pgup":
		p.state.Apply(PlanePaged{Delta: -1})
		return p, nil
	case "pgdown":
		p.state.Apply(PlanePaged{Delta: 1})
		return p, nil
	case "home", "ctrl+home":
		p.state.Apply(PlaneTop{})
		return p, nil
	case "end", "ctrl+end":
		p.state.Apply(PlaneBottom{})
		return p, nil
	case "enter":
		if plane.Focus == PlaneFocusProviders {
			if plane.CustomView == CustomViewEndpoints && len(plane.Endpoints) == 0 {
				p.state.Apply(PlaneEndpointAdded{})
				return p, nil
			}
			p.state.Apply(PlaneFocusSet{Focus: PlaneFocusModels})
			return p, nil
		}
		if plane.CustomView == CustomViewEndpoint {
			p.stagePlaneModel()
			return p, nil
		}
		if endpoint, ok := plane.SelectedEndpoint(); ok {
			p.state.Apply(PlaneEndpointOpened{Key: endpoint.Key})
		} else {
			p.state.Apply(PlaneEndpointAdded{})
		}
		return p, nil
	case "a":
		p.state.Apply(PlaneEndpointAdded{})
		return p, nil
	case "e":
		p.state.Apply(PlaneEndpointEdited{})
		return p, nil
	case "d":
		p.state.Apply(PlaneEndpointDeleteAsked{})
		return p, nil
	case "p":
		return p, p.probeCustomEndpoint()
	case "backspace", "ctrl+h":
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFilterBackspace{})
		}
		return p, nil
	case "delete", "ctrl+d":
		if plane.Focus == PlaneFocusSearch {
			p.state.Apply(PlaneFilterDelete{})
		}
		return p, nil
	default:
		if plane.Focus != PlaneFocusSearch {
			return p, nil
		}
		if msg.Type != tea.KeyRunes && msg.Type != tea.KeySpace {
			return p, nil
		}
		text := string(msg.Runes)
		if msg.Type == tea.KeySpace {
			text = " "
		}
		if text != "" {
			p.state.Apply(PlaneTyped{Text: text})
		}
		return p, nil
	}
}

// handleCustomEditorKey edits the compact endpoint form. Enter probes,
// Ctrl+S saves, m selects models, and Esc discards the draft.
func (p *Program) handleCustomEditorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "ctrl+c":
		p.state.Apply(PlaneEndpointBack{})
		return p, nil
	case "ctrl+s":
		p.saveCustomEndpoint()
		return p, nil
	case "enter":
		return p, p.probeCustomEndpoint()
	case "m":
		p.state.Apply(PlaneEndpointDiscoveryOpened{})
		return p, nil
	case "tab", "down", "ctrl+n":
		p.state.Apply(PlaneEndpointFieldMoved{Delta: 1})
		return p, nil
	case "shift+tab", "up", "ctrl+p":
		p.state.Apply(PlaneEndpointFieldMoved{Delta: -1})
		return p, nil
	case "left", "ctrl+b":
		p.state.Apply(PlaneEndpointCursorMoved{Delta: -1})
		return p, nil
	case "right", "ctrl+f":
		p.state.Apply(PlaneEndpointCursorMoved{Delta: 1})
		return p, nil
	case "home", "ctrl+a":
		if plane := p.state.Plane; plane != nil && plane.EndpointEditor != nil {
			value := plane.EndpointEditor.fieldValue(plane.EndpointEditor.Field)
			p.state.Apply(PlaneEndpointCursorMoved{Delta: -len([]rune(*value))})
		}
		return p, nil
	case "end", "ctrl+e":
		if plane := p.state.Plane; plane != nil && plane.EndpointEditor != nil {
			value := plane.EndpointEditor.fieldValue(plane.EndpointEditor.Field)
			p.state.Apply(PlaneEndpointCursorMoved{Delta: len([]rune(*value))})
		}
		return p, nil
	case "backspace", "ctrl+h":
		p.state.Apply(PlaneEndpointBackspace{})
		return p, nil
	case "delete", "ctrl+d":
		p.state.Apply(PlaneEndpointDelete{})
		return p, nil
	default:
		if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
			text := string(msg.Runes)
			if msg.Type == tea.KeySpace {
				text = " "
			}
			if text != "" {
				p.state.Apply(PlaneEndpointTyped{Text: text})
			}
		}
		return p, nil
	}
}

// handleCustomDiscoveryKey selects discovered models explicitly. Space
// toggles, a stages the selection in the unsaved draft, Esc cancels.
func (p *Program) handleCustomDiscoveryKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "ctrl+c":
		p.state.Apply(PlaneEndpointBack{})
		return p, nil
	case "up", "ctrl+p":
		p.state.Apply(PlaneEndpointDiscoveryMoved{Delta: -1})
		return p, nil
	case "down", "ctrl+n":
		p.state.Apply(PlaneEndpointDiscoveryMoved{Delta: 1})
		return p, nil
	case "pgup":
		p.state.Apply(PlaneEndpointDiscoveryMoved{Delta: -10})
		return p, nil
	case "pgdown":
		p.state.Apply(PlaneEndpointDiscoveryMoved{Delta: 10})
		return p, nil
	case "home":
		if plane := p.state.Plane; plane != nil && plane.Discovery != nil {
			plane.Discovery.Cursor = 0
		}
		return p, nil
	case "end":
		if plane := p.state.Plane; plane != nil && plane.Discovery != nil {
			plane.Discovery.Cursor = clampIndex(len(plane.Discovery.Items)-1, len(plane.Discovery.Items))
		}
		return p, nil
	case " ", "space", "enter":
		p.state.Apply(PlaneEndpointDiscoveryToggled{})
		return p, nil
	case "a":
		p.state.Apply(PlaneEndpointDiscoveryAdded{})
		return p, nil
	default:
		return p, nil
	}
}

// handleCustomDeleteKey answers the y/n endpoint deletion confirmation.
func (p *Program) handleCustomDeleteKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "y", "Y", "enter":
		plane := p.state.Plane
		if plane == nil || plane.CustomDelete == nil {
			return p, nil
		}
		key := plane.CustomDelete.Key
		p.deleteCustomEndpoint(key)
		return p, nil
	case "n", "N", "esc", "ctrl+c", "q":
		p.state.Apply(PlaneEndpointDeleteCancelled{})
	}
	return p, nil
}

// probeCustomEndpoint runs a probe in the background for the editor draft or
// the visible endpoint. The result is evidence only; nothing persists.
func (p *Program) probeCustomEndpoint() tea.Cmd {
	plane := p.state.Plane
	if plane == nil {
		return nil
	}
	if p.modelControl.ProbeEndpoint == nil {
		p.state.Apply(PlaneEndpointFailed{Notice: "probing is unavailable"})
		return nil
	}
	if plane.EndpointEditor != nil {
		seq := plane.EndpointEditor.ProbeSeq + 1
		draft := plane.EndpointEditor.Draft()
		p.state.Apply(PlaneEndpointProbeStarted{Seq: seq})
		return p.probeEndpointCommand(seq, draft)
	}
	endpoint := p.visibleEndpoint()
	if endpoint == nil {
		p.state.Apply(PlaneEndpointFailed{Notice: "select an endpoint first"})
		return nil
	}
	if plane.CustomView == CustomViewEndpoints {
		p.state.Apply(PlaneEndpointOpened{Key: endpoint.Key})
	}
	draft := EndpointDraft{
		Key:       endpoint.Key,
		Name:      endpoint.DisplayName(),
		BaseURL:   endpoint.BaseURL,
		APIKeyEnv: endpoint.APIKeyEnv,
		Models:    append([]string(nil), endpoint.Models...),
	}
	seq := plane.EndpointProbeSeq + 1
	p.state.Apply(PlaneEndpointProbing{Seq: seq})
	return p.probeEndpointDetailCommand(seq, endpoint.Key, draft)
}

// probeEndpointCommand runs the editor probe and reports its sequence and
// target. The target lets the state reject a result the user has edited past.
func (p *Program) probeEndpointCommand(seq int, draft EndpointDraft) tea.Cmd {
	probe := p.modelControl.ProbeEndpoint
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return teaEvent{event: PlaneEndpointProbeFinished{
			Seq:       seq,
			BaseURL:   draft.BaseURL,
			APIKeyEnv: draft.APIKeyEnv,
			Result:    probe(ctx, draft),
		}}
	}
}

// probeEndpointDetailCommand runs a detail-view probe.
func (p *Program) probeEndpointDetailCommand(seq int, key string, draft EndpointDraft) tea.Cmd {
	probe := p.modelControl.ProbeEndpoint
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return teaEvent{event: PlaneEndpointEvidence{Seq: seq, Key: key, Result: probe(ctx, draft)}}
	}
}

// visibleEndpoint returns the endpoint detail target, or the highlighted row.
func (p *Program) visibleEndpoint() *EndpointOption {
	plane := p.state.Plane
	if plane == nil {
		return nil
	}
	if plane.CustomView == CustomViewEndpoint {
		if endpoint, ok := plane.customEndpointModel(); ok {
			return &endpoint
		}
	}
	if endpoint, ok := plane.SelectedEndpoint(); ok {
		return &endpoint
	}
	return nil
}

// saveCustomEndpoint submits the editor draft through the configuration
// authority. A refusal keeps the editor open and the typed values intact.
func (p *Program) saveCustomEndpoint() {
	plane := p.state.Plane
	if plane == nil {
		return
	}
	draft, ok := plane.EndpointDraft()
	if !ok {
		return
	}
	if draft.Name == "" {
		p.state.Apply(PlaneEndpointFailed{Notice: "endpoint name is required"})
		return
	}
	if draft.BaseURL == "" {
		p.state.Apply(PlaneEndpointFailed{Notice: "base URL is required"})
		return
	}
	if p.modelControl.SaveEndpoint == nil {
		p.state.Apply(PlaneEndpointFailed{Notice: "endpoint saving is unavailable"})
		return
	}
	endpoints, err := p.modelControl.SaveEndpoint(draft)
	if err != nil {
		p.state.Apply(PlaneEndpointFailed{Notice: sanitizeInline(err.Error())})
		return
	}
	var providers []ProviderRow
	if p.modelControl.Providers != nil {
		providers = p.modelControl.Providers()
	}
	var roles []RoleAssignment
	if p.modelControl.Roles != nil {
		roles = p.modelControl.Roles()
	}
	notice := "saved endpoint " + draft.Name
	if len(draft.Models) == 0 {
		notice += " · probe to add models"
	}
	p.state.Apply(PlaneEndpointsChanged{Endpoints: endpoints, Providers: providers, Roles: roles, Notice: notice})
	p.refreshSnapshotFromAuthority()
}

// deleteCustomEndpoint removes one endpoint through the configuration
// authority, then refreshes the derived roster.
func (p *Program) deleteCustomEndpoint(key string) {
	if p.modelControl.DeleteEndpoint == nil {
		p.state.Apply(PlaneEndpointFailed{Notice: "endpoint deletion is unavailable"})
		return
	}
	endpoints, err := p.modelControl.DeleteEndpoint(key)
	if err != nil {
		p.state.Apply(PlaneEndpointFailed{Notice: sanitizeInline(err.Error())})
		return
	}
	var providers []ProviderRow
	if p.modelControl.Providers != nil {
		providers = p.modelControl.Providers()
	}
	var roles []RoleAssignment
	if p.modelControl.Roles != nil {
		roles = p.modelControl.Roles()
	}
	p.state.Apply(PlaneEndpointsChanged{Endpoints: endpoints, Providers: providers, Roles: roles, Notice: "deleted endpoint " + key})
	p.refreshSnapshotFromAuthority()
}

// refreshSnapshotFromAuthority reapplies the caller's instant catalog snapshot
// after a configuration change. It never triggers network discovery: the
// catalog is derived, and the derived value is already available.
func (p *Program) refreshSnapshotFromAuthority() {
	if p.catalog.Snapshot == nil {
		return
	}
	snapshot := p.catalog.Snapshot()
	p.state.Apply(ModelsRefreshed{Snapshot: snapshot})
}

// handleRoleBrowseKey drives the ROLES list. Enter begins the roles-first
// transaction for the highlighted role; Esc backs out to MODEL mode (a second
// Esc then closes), preserving the top-level navigation.
func (p *Program) handleRoleBrowseKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "ctrl+c":
		p.state.Apply(PlaneModeToggled{})
		return p, nil
	case "tab", "shift+tab":
		p.state.Apply(PlaneModeToggled{})
		return p, nil
	case "up", "ctrl+p":
		p.state.Apply(PlaneMoved{Delta: -1})
		return p, nil
	case "down", "ctrl+n":
		p.state.Apply(PlaneMoved{Delta: 1})
		return p, nil
	case "pgup":
		p.state.Apply(PlanePaged{Delta: -1})
		return p, nil
	case "pgdown":
		p.state.Apply(PlanePaged{Delta: 1})
		return p, nil
	case "home", "ctrl+home":
		p.state.Apply(PlaneTop{})
		return p, nil
	case "end", "ctrl+end":
		p.state.Apply(PlaneBottom{})
		return p, nil
	case "enter":
		p.state.Apply(PlaneRoleStaged{})
		return p, nil
	default:
		// Roles mode has no search box; typing stays a no-op rather than
		// yanking the mode away.
		return p, nil
	}
}

// handlePlaneStageKey drives the role, effort, and apply steps. Enter advances
// or applies; Esc backs out one step.
func (p *Program) handlePlaneStageKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	plane := p.state.Plane
	switch msg.String() {
	case "esc", "ctrl+c":
		p.state.Apply(PlaneStageCancelled{})
		return p, nil
	case "up", "ctrl+p", "left", "ctrl+b":
		p.state.Apply(PlaneMoved{Delta: -1})
		return p, nil
	case "down", "ctrl+n", "right", "ctrl+f":
		p.state.Apply(PlaneMoved{Delta: 1})
		return p, nil
	case "pgup":
		p.state.Apply(PlanePaged{Delta: -1})
		return p, nil
	case "pgdown":
		p.state.Apply(PlanePaged{Delta: 1})
		return p, nil
	case "home", "ctrl+home":
		p.state.Apply(PlaneTop{})
		return p, nil
	case "end", "ctrl+end":
		p.state.Apply(PlaneBottom{})
		return p, nil
	case "enter":
		if plane.Stage == PlaneStageRole {
			p.state.Apply(PlaneRoleChosen{})
			return p, nil
		}
		p.applyPlane()
		return p, nil
	default:
		return p, nil
	}
}

// stagePlaneModel begins the model-first transaction for the highlighted model.
// A model that needs a variant choice opens that prompt first; nothing is
// persisted either way.
func (p *Program) stagePlaneModel() {
	plane := p.state.Plane
	model, ok := plane.ChosenModel()
	if !ok {
		p.state.Apply(PlaneAssigned{Notice: "no model selected"})
		return
	}
	if plane.NeedsVariantChoice(model) {
		p.state.Apply(PlaneVariantOpened{})
		return
	}
	p.state.Apply(PlaneModelStaged{Model: model})
}

// choosePlaneModel confirms the highlighted model in the roles flow.
func (p *Program) choosePlaneModel() {
	plane := p.state.Plane
	model, ok := plane.ChosenModel()
	if !ok {
		p.state.Apply(PlaneAssigned{Notice: "no model selected"})
		return
	}
	if plane.NeedsVariantChoice(model) {
		p.state.Apply(PlaneVariantOpened{})
		return
	}
	p.state.Apply(PlaneModelChosen{})
}

// refreshPlaneCatalog issues a background refresh for an open plane, at most
// one at a time.
func (p *Program) refreshPlaneCatalog() tea.Cmd {
	if p.state.Plane == nil || p.state.Plane.Refreshing {
		return nil
	}
	return p.issueRefresh()
}

// handleVariantKey routes keys while the choose-a-variant prompt is open.
//
// The prompt is strictly modal: navigation moves the variant highlight,
// Enter confirms it through the normal assignment seam, Esc abandons it.
// Everything else — printable input, Tab, refresh — is ignored, so a choice
// can never half-apply and search text can never leak into it.
func (p *Program) handleVariantKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "ctrl+c":
		p.state.Apply(PlaneVariantClosed{})
		return p, nil
	case "enter":
		p.confirmPlaneVariant()
		return p, nil
	case "up", "ctrl+p":
		p.state.Apply(PlaneVariantMoved{Delta: -1})
		return p, nil
	case "down", "ctrl+n":
		p.state.Apply(PlaneVariantMoved{Delta: 1})
		return p, nil
	case "pgup":
		p.state.Apply(PlanePaged{Delta: -1})
		return p, nil
	case "pgdown":
		p.state.Apply(PlanePaged{Delta: 1})
		return p, nil
	case "home", "ctrl+home":
		p.state.Apply(PlaneTop{})
		return p, nil
	case "end", "ctrl+end":
		p.state.Apply(PlaneBottom{})
		return p, nil
	default:
		return p, nil
	}
}

// handlePlaneAuthKey routes keys while the inline API-key prompt is open.
//
// The prompt is strictly modal: printable input edits the masked key, Enter
// saves through the credential seam, Esc abandons the input. Nothing else
// moves behind it, so a keystroke can never half-assign a model while a key
// is being typed.
func (p *Program) handlePlaneAuthKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "ctrl+c":
		p.state.Apply(PlaneAuthClosed{})
		return p, nil
	case "enter":
		p.savePlaneKey()
		return p, nil
	case "backspace", "ctrl+h":
		p.state.Apply(PlaneAuthBackspace{})
		return p, nil
	case "delete", "ctrl+d":
		p.state.Apply(PlaneAuthDelete{})
		return p, nil
	case "left", "ctrl+b":
		p.state.Apply(PlaneAuthCursorMoved{Delta: -1})
		return p, nil
	case "right", "ctrl+f":
		p.state.Apply(PlaneAuthCursorMoved{Delta: 1})
		return p, nil
	case "home", "ctrl+a":
		if p.state.Plane != nil && p.state.Plane.Auth != nil {
			p.state.Apply(PlaneAuthCursorMoved{Delta: -len([]rune(p.state.Plane.Auth.Input))})
		}
		return p, nil
	case "end", "ctrl+e":
		if p.state.Plane != nil && p.state.Plane.Auth != nil {
			p.state.Apply(PlaneAuthCursorMoved{Delta: len([]rune(p.state.Plane.Auth.Input))})
		}
		return p, nil
	case "ctrl+u":
		p.state.Apply(PlaneAuthClearedToStart{})
		return p, nil
	case "ctrl+k":
		p.state.Apply(PlaneAuthClearedToEnd{})
		return p, nil
	case "ctrl+w":
		p.state.Apply(PlaneAuthWordBack{})
		return p, nil
	default:
		// Space arrives as KeySpace, not KeyRunes: accept both, or a pasted
		// key with spaces loses them. Only the masked bullets ever render.
		if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
			text := string(msg.Runes)
			if msg.Type == tea.KeySpace {
				text = " "
			}
			if text != "" {
				p.state.Apply(PlaneAuthTyped{Text: text})
			}
		}
		return p, nil
	}
}

// savePlaneKey persists the typed key through the caller's credential seam,
// then refreshes the provider pane so the credential glyph flips from
// unauthenticated to active immediately. An empty key or a missing seam is
// refused with the prompt left open, so the typed input is never lost to a
// no-op submit.
func (p *Program) savePlaneKey() {
	plane := p.state.Plane
	if plane == nil || plane.Auth == nil {
		return
	}
	provider := plane.Auth.Provider
	key := strings.TrimSpace(plane.Auth.Input)
	if key == "" {
		p.state.Apply(PlaneAuthFailed{Notice: "empty key: paste a key or press esc to cancel"})
		return
	}
	if p.modelControl.SaveKey == nil {
		p.state.Apply(PlaneAuthFailed{Notice: "credential saving is unavailable"})
		return
	}
	if err := p.modelControl.SaveKey(provider, key); err != nil {
		p.state.Apply(PlaneAuthFailed{Notice: sanitizeInline(err.Error())})
		return
	}
	var providers []ProviderRow
	if p.modelControl.Providers != nil {
		providers = p.modelControl.Providers()
	}
	p.state.Apply(PlaneAuthSaved{
		Providers: providers,
		Notice:    "✓ API key saved for " + provider,
	})
}

// applyPlane applies the pending transaction through the caller's Assign hook,
// then records the outcome. It only runs at the effort or apply step, so the
// model and role are already resolved and nothing half-built reaches the
// authority seam.
func (p *Program) applyPlane() {
	plane := p.state.Plane
	if plane == nil {
		return
	}
	// A running turn must stay consistent with itself: the loop reads its
	// model and effort when it builds each request, so switching mid-turn
	// could make one turn span two models. The change is refused at the busy
	// boundary and the user is told why, rather than silently applied.
	if p.state.Status.Busy {
		p.state.Apply(PlaneAssigned{Notice: "wait for the turn to finish before changing models"})
		return
	}
	update, ok := plane.PendingAssignment()
	if !ok {
		p.state.Apply(PlaneAssigned{Notice: "no model selected"})
		return
	}
	p.assignPlane(update)
}

// confirmPlaneVariant commits the chosen variant row and advances the flow
// through the same transaction: the variant id carries its suffix, its own
// ladder is resolved fresh, and nothing is persisted until Apply.
func (p *Program) confirmPlaneVariant() {
	plane := p.state.Plane
	if plane == nil || plane.Variant == nil {
		return
	}
	if p.state.Status.Busy {
		p.state.Apply(PlaneAssigned{Notice: "wait for the turn to finish before changing models"})
		return
	}
	model, ok := plane.ChosenVariant()
	if !ok {
		p.state.Apply(PlaneVariantClosed{})
		p.state.Apply(PlaneAssigned{Notice: "no variant selected"})
		return
	}
	p.state.Apply(PlaneVariantConfirmed{Model: model})
}

// assignPlane sends one staged assignment through the caller's Assign hook
// and records the outcome. Both the direct path and the variant-confirm path
// share it, so validation, persistence, and the status refresh cannot drift
// apart.
func (p *Program) assignPlane(update RoleAssignment) {
	if p.modelControl.Assign == nil {
		p.state.Apply(PlaneAssigned{Notice: "model configuration is unavailable"})
		return
	}
	result, roles, err := p.modelControl.Assign(update)
	if err != nil {
		p.state.Apply(PlaneAssigned{Roles: roles, Notice: sanitizeInline(err.Error())})
		return
	}
	notice := fmt.Sprintf("assigned %s to %s", describeAssignment(result), strings.ToUpper(result.Role))
	p.state.Apply(PlaneAssigned{Result: result, Roles: roles, Notice: notice})

	// Keep the status line in step with the runtime when the active role's
	// model changed. The window is refreshed from the runtime when the caller
	// supplies it, so the budget display is not left stale. The effort badge
	// follows the applied assignment; an empty level falls back to the live
	// reporter (e.g. the effective default) rather than keeping a level the
	// new model no longer carries.
	if p.modelControl.ActiveRole != nil && strings.EqualFold(result.Role, p.modelControl.ActiveRole()) {
		if p.currentModel != nil {
			p.state.Status.Model = p.currentModel()
		}
		p.state.Status.Effort = NormalizeEffort(result.Effort)
		if p.state.Status.Effort == "" && p.currentEffort != nil {
			p.state.Status.Effort = NormalizeEffort(p.currentEffort())
		}
		if p.modelControl.EffectiveWindow != nil {
			p.state.Status.ContextWindow = p.modelControl.EffectiveWindow()
		}
		if p.loop != nil {
			p.state.Status.Advisory = localStatusAdvisory(p.loop.Model())
		}
		p.publishSessionUsage()
	}
}

// describeAssignment names an applied model for a confirmation line.
func describeAssignment(result RoleAssignment) string {
	name := result.Name
	if name == "" {
		name = result.Model
	}
	if name == "" {
		name = "model"
	}
	if result.Effort != "" {
		return name + " @" + result.Effort
	}
	return name
}

// modelSnapshot resolves the instant roster: live hooks first, the enriched
// lister second, the legacy id list last.
func (p *Program) modelSnapshot() (CatalogSnapshot, bool) {
	if p.catalog.Snapshot != nil {
		snapshot := p.catalog.Snapshot()
		// Callers annotate Active in place. The hook returns an immutable
		// generation shared with the backend, so copy the slice first.
		snapshot.Options = append([]ModelOption(nil), snapshot.Options...)
		return snapshot, true
	}
	if p.listModelOptions != nil {
		options := p.listModelOptions()
		active := ""
		if p.currentModel != nil {
			active = p.currentModel()
		}
		for i := range options {
			if options[i].Active || (active != "" && options[i].ID == active) {
				options[i].Active = true
			}
		}
		return CatalogSnapshot{Options: options}, true
	}
	if p.listModels == nil {
		return CatalogSnapshot{}, false
	}
	var options []ModelOption
	for _, id := range p.listModels() {
		options = append(options, ModelOption{ID: id, Title: id})
	}
	return CatalogSnapshot{Options: options}, true
}

// refreshModelCatalog issues a background catalog refresh for the open model
// picker. It returns the Bubble Tea command to run, or nil when a refresh
// is unavailable, inapplicable, or already in flight: repeated requests for
// every keystroke would be a request flood, not freshness.
func (p *Program) refreshModelCatalog() tea.Cmd {
	if p.state.Picker == nil || p.state.Picker.Kind != PickerModels {
		return nil
	}
	if p.state.Picker.Refreshing {
		return nil
	}
	return p.issueRefresh()
}

// issueRefresh starts a refresh unless one is already in flight. It bumps the
// generation so a slower older response can never overwrite newer rows.
//
// The marker lives on the program rather than the open surface: closing and
// reopening /model must reuse the running refresh, not spawn a second one. The
// returned command is nil in that case, while the newly opened picker is told
// a refresh is already on its way.
func (p *Program) issueRefresh() tea.Cmd {
	if p.catalog.Refresh == nil {
		return nil
	}
	if p.state.Picker == nil && p.state.Plane == nil {
		return nil
	}
	if p.modelRefreshing {
		p.markRefreshing()
		return nil
	}
	p.modelSeq++
	p.modelRefreshing = true
	p.markRefreshing()
	ctx := p.catalogCtx
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := p.catalog.Refresh(ctx, p.modelSeq)
	if cmd == nil {
		// No command means no result will ever arrive; do not leave the
		// in-flight marker stuck and block every later refresh.
		p.modelRefreshing = false
		p.markRefreshed()
	}
	return cmd
}

// markRefreshing shows the subtle in-flight status on whichever surface is
// open.
func (p *Program) markRefreshing() {
	if p.state.Picker != nil {
		p.state.Picker.Refreshing = true
	}
	if p.state.Plane != nil {
		p.state.Plane.Refreshing = true
	}
}

// markRefreshed clears the in-flight status without applying rows.
func (p *Program) markRefreshed() {
	if p.state.Picker != nil {
		p.state.Picker.Refreshing = false
	}
	if p.state.Plane != nil {
		p.state.Plane.Refreshing = false
	}
}

// openSessionManager opens the Session Manager over the stored sessions. The
// program owns neither the store nor the replay, so both arrive as functions.
func (p *Program) openSessionManager() {
	if p.listSessions == nil || p.openSession == nil {
		p.state.Apply(Notice{Text: "session browsing is unavailable"})
		return
	}
	list, err := p.listSessions()
	if err != nil {
		p.state.Apply(Notice{Text: "sessions: " + err.Error()})
		return
	}
	if len(list) == 0 {
		p.state.Apply(Notice{Text: "no saved sessions yet"})
		return
	}
	// Legacy sessions opened before local titling existed keep a blank title
	// forever unless the roster itself derives one. The pass is deterministic
	// and synchronous, so the first render already shows the real label.
	p.backfillSessionTitles(list)
	list = p.markActiveSession(list)
	view := SessionManagerState{
		Items:    list,
		ActiveID: p.activeSessionID(),
	}
	// Size the roster window against the modal layout (composer and hints
	// hidden) rather than the surface being replaced, so the highlight stays
	// on screen without a resize.
	probe := p.state
	probe.SessionModal = &view
	view.VisibleRows = sessionManagerVisibleRows(probe)
	// Park the highlight on the loaded session so the manager opens oriented
	// on where the user already is; fall back to the top when it is absent.
	for i, item := range list {
		if item.ID == view.ActiveID {
			view.Cursor = i
			break
		}
	}
	view.EnsureVisible()
	p.state.Apply(SessionManagerOpened{View: view})
}

// activeSessionID returns the loaded session's id, or zero when none.
func (p *Program) activeSessionID() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session == nil {
		return 0
	}
	return p.session.ID
}

// resumeSession switches the program to a stored session chosen from the
// picker.
func (p *Program) resumeSession(item PickerItem) tea.Cmd {
	var id int64
	if _, err := fmt.Sscanf(item.Value, "%d", &id); err != nil {
		p.state.Apply(Notice{Text: "sessions: bad session id " + item.Value})
		return nil
	}
	return p.resumeSessionByID(id)
}

// resumeSessionByID switches the program to a stored session.
//
// History is replaced, never merged: the resumed conversation continues from
// where it left off, and mixing in the current one would send a transcript
// the model never saw.
func (p *Program) resumeSessionByID(id int64) tea.Cmd {
	if p.openAgentTxGuard() {
		p.pendingTxContinuation = func() tea.Cmd {
			return p.resumeSessionByIDNow(id)
		}
		return nil
	}
	return p.resumeSessionByIDNow(id)
}

func (p *Program) resumeSessionByIDNow(id int64) tea.Cmd {
	sess, opened, err := p.openSession(id)
	if err != nil {
		p.state.Apply(Notice{Text: "sessions: " + err.Error()})
		return nil
	}
	p.adoptSession(sess, opened)
	return nil
}

// adoptSession installs a session as the live conversation: its history, its
// replayed transcript, and a fresh telemetry window. The store is untouched —
// every session lives in the one database the program already points at, so
// only the session pointer moves.
//
// A new session never inherits session-scoped execution state: pending tool
// approvals are denied (an old proposal must never execute in the new
// session), whole-session tool approvals are cleared (authority never leaks),
// and the transcript is replaced, never merged.
func (p *Program) adoptSession(sess *session.Session, opened OpenedSession) {
	// The old session's ghost and any request still answering for it must not
	// surface in the session the user just adopted.
	p.cancelSuggestion()
	p.state.Apply(SuggestionCleared{})
	if p.pending != nil || len(p.approvalQueue) > 0 {
		p.denyApprovals("superseded by a new session")
	}
	p.pendingEscape = ""
	p.mu.Lock()
	previous := p.session
	previousTaskID := p.sessionTaskID
	sessionChanged := previous == nil || sess == nil || previous.ID != sess.ID
	p.history = append([]agent.Message(nil), opened.History...)
	// A resumed or new session is a fresh telemetry window: the prior
	// session's token counts and clock never carry over.
	p.resetSessionTelemetryLocked()
	p.sessionAllowed = nil
	// A session boundary drops any standing proposal decision with the rest
	// of the session state: the decision answered one session's execution,
	// and a new session must determine its own.
	p.proposal = nil
	p.session = sess
	if sessionChanged {
		// Session-local task/review bindings and transaction state never cross
		// a conversation boundary. Durable tasks remain resumable through
		// /task list and the pending transaction stays visible as foreign.
		p.sessionTaskID = ""
		p.lastParkedTaskID = ""
		p.freshTaskBoundarySession = 0
		p.pendingTxContinuation = nil
	}
	p.mu.Unlock()
	if sessionChanged {
		// The session being left no longer owns a live task binding: record
		// the detach in its own fact log. If the adopted session's own log
		// still claims a binding, clear it there too because adoption starts
		// detached; neither write can touch the other session's prefix.
		if previous != nil && previousTaskID != "" && (sess == nil || previous.ID != sess.ID) {
			p.detachSessionTaskFact(previous.ID)
		}
		if sess != nil && sess.TaskID != "" {
			p.detachSessionTaskFact(sess.ID)
		}
		p.detachTaskForNewSession()
		if p.loop != nil {
			p.loop.ResetToolArgumentGuard()
		}
		if p.agentTxGuard.Reset != nil {
			p.agentTxGuard.Reset()
		}
		p.state.Apply(AgentTxGuardClosed{})
		p.state.Apply(AgentTxRunSelected{})
		p.state.Apply(AgentTxPendingUpdated{})
	}
	// Scratch belongs to one conversation. Closing or switching away from the
	// old session removes its files before the new one starts; the durable
	// prompt remains in history.
	p.releasePromptScratch(previous, sess)
	// A commit proposal belongs to the old session's repository decision and
	// must not be answerable into the new one. The sequence bump and the
	// cancelled context make an in-flight answer harmless.
	p.commitSeq++
	p.commitRequest = nil
	p.commitProposing = false
	p.commitEditing = false
	p.clearCommitPlan()
	p.stopCommitRequest(commit.ErrSessionClosed)
	// A cancelled generation must not leave the new session's activity line
	// spinning. An execution already in flight stays visible so its real
	// result is reported rather than silently swallowed.
	if p.state.CommitPhase() != CommitExecuting {
		p.state.Apply(CommitChanged{Phase: CommitIdle})
	}
	p.state.Apply(HistoryReplaced{Entries: opened.Entries})
	p.publishSessionUsage()
	if len(opened.History) > 0 {
		p.state.Apply(UsageUnknown{})
	} else {
		p.state.Apply(UsageKnown{})
	}
	if sess != nil {
		// The adopted session owns the composer border immediately: its slot
		// and stored label are local facts, so no later read has to arrive
		// before the first frame names the conversation.
		p.state.Apply(WorkspaceUpdated{HasSession: true, Session: fmt.Sprintf("#%d", sess.ID)})
		p.state.Apply(SessionTitleUpdated{ID: sess.ID, Title: sess.Title})
		p.state.Apply(SessionProtectionUpdated{ID: sess.ID, Protected: sess.Protected})
		p.reportRecoveryInspection(sess.ID)
	}
	// A proposal still on screen belongs to the old session; close it so it
	// cannot be answered into the new one. Tool approvals were already denied
	// above through the blocked tool's reply channel.
	if p.state.Pending != nil {
		p.state.Apply(ApprovalAnswered{})
	}
	if p.live != nil {
		p.live.forget()
	}
	if opened.Notice != "" {
		p.state.Apply(Notice{Text: opened.Notice})
	}
	if sessionChanged {
		if sess != nil && len(opened.History) == 0 {
			p.mu.Lock()
			p.freshTaskBoundarySession = sess.ID
			p.mu.Unlock()
		}
		if snapshot := p.agentTxPendingSnapshot(); snapshot != nil {
			p.state.Apply(AgentTxPendingUpdated{
				TxID:            snapshot.TxID,
				ChangedFiles:    snapshot.ChangedFiles,
				TypeChanges:     snapshot.TypeChanges,
				TypeChangePaths: append([]string(nil), snapshot.TypeChangePaths...),
				Foreign:         snapshot.Foreign,
				OtherTxIDs:      append([]string(nil), snapshot.OtherTxIDs...),
			})
		}
	}
}

// MarkFreshSessionBoundary marks the opened session as a clean task boundary:
// durable tasks remain resumable through /task list, but the first intent
// cannot silently reattach an archived task, mirroring /new.
func (p *Program) MarkFreshSessionBoundary() {
	if p == nil {
		return
	}
	id := p.activeSessionID()
	if id == 0 {
		return
	}
	p.mu.Lock()
	p.freshTaskBoundarySession = id
	p.lastParkedTaskID = ""
	p.mu.Unlock()
	p.state.Apply(TaskCleared{})
}

// openJobsView lists background jobs. Choosing one shows its latest output;
// the wait tool remains the way to follow a running job.
func (p *Program) openJobsView() {
	if p.listJobs == nil {
		p.state.Apply(Notice{Text: "job listing is unavailable"})
		return
	}
	list := p.listJobs()
	if len(list) == 0 {
		p.state.Apply(Notice{Text: "no background jobs"})
		return
	}
	p.lastJobs = list
	var items []PickerItem
	for _, job := range list {
		title := fmt.Sprintf("%s %s", job.ID, job.Command)
		detail := fmt.Sprintf("exit %d", job.ExitCode)
		if job.Running {
			title += " (running)"
			detail = job.Elapsed
		}
		items = append(items, PickerItem{Title: title, Detail: detail, Value: job.ID})
	}
	p.state.Apply(PickerOpened{Kind: PickerJobs, Title: "background jobs", Items: items})
}

// applyThemeCommand handles /theme. With an explicit preference it switches
// immediately for scripted and muscle-memory use; bare /theme opens the
// interactive picker so Auto, Dark, and Light can be compared without knowing
// the spelling. The preference persists through the handler when one is
// installed; the effective palette is recomputed from it.
func (p *Program) applyThemeCommand(args []string) {
	if len(args) == 0 {
		p.openThemePicker()
		return
	}
	preference, ok := directThemeName(args[0])
	if !ok {
		p.state.Apply(Notice{Text: fmt.Sprintf("theme: unknown %q — choose auto, dark, or light", args[0])})
		return
	}
	p.applyTheme(preference)
	p.state.Apply(Notice{Text: p.themeSummary()})
}

// directThemeName reports whether an explicit /theme argument names a
// preference.
func directThemeName(arg string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case ThemeAuto:
		return ThemeAuto, true
	case ThemeDark:
		return ThemeDark, true
	case ThemeLight:
		return ThemeLight, true
	}
	return "", false
}

// resolveAppearance maps a preference to the effective palette and its source.
// Auto asks the detector once; explicit choices never do. A failed detection
// always falls back to Dark and is labelled as a fallback rather than a system
// result.
func (p *Program) resolveAppearance(preference string) (theme, source string) {
	preference = NormalizeThemePreference(preference)
	if preference == ThemeDark || preference == ThemeLight {
		return preference, ThemeSourceExplicit
	}
	if p.detectAppearance != nil {
		if detected, ok := p.detectAppearance(); ok {
			return NormalizeTheme(detected), ThemeSourceSystem
		}
	}
	return ThemeDark, ThemeSourceFallback
}

// applyTheme switches the live appearance from a stored preference and
// persists the preference. Every explicit path that changes theme goes through
// here, so the direct command and the picker cannot drift.
func (p *Program) applyTheme(preference string) {
	p.setThemePreference(preference, true)
}

// setThemePreference resolves and applies one preference. persist separates
// startup application from an explicit user choice: restoring saved settings
// must not rewrite them.
func (p *Program) setThemePreference(preference string, persist bool) {
	preference = NormalizeThemePreference(preference)
	theme, source := p.resolveAppearance(preference)
	// Invalidate an in-flight Auto probe: it was issued for an older choice.
	p.appearanceSeq++
	p.lastAppearanceCheck = time.Now()
	p.apply(ThemeChanged{Name: theme, Preference: preference, Source: source})
	if persist && p.onThemeChanged != nil {
		p.onThemeChanged(preference)
	}
}

// themeSummary names the stored preference, the effective palette, and how it
// was resolved. It is the one presentation of that three-part contract.
func (p *Program) themeSummary() string {
	return formatThemeSummary(p.state.ThemePreference, p.state.Theme, p.state.ThemeSource)
}

// openThemePicker opens the interactive appearance chooser. The current
// preference is pre-highlighted, so Enter without moving reaffirms the choice
// rather than silently flipping the screen.
func (p *Program) openThemePicker() {
	current := NormalizeThemePreference(p.state.ThemePreference)
	effective := NormalizeTheme(p.state.Theme)
	autoDetail := "follow system · now " + strings.ToLower(titleTheme(effective))
	switch p.state.ThemeSource {
	case ThemeSourceSystem:
		autoDetail += " (system)"
	case ThemeSourceFallback:
		autoDetail += " (fallback)"
	}
	items := []PickerItem{
		{Title: "Auto", Detail: autoDetail, Value: ThemeAuto},
		{Title: "Dark Theme", Detail: "Midnight Slate · cool adaptive dark", Value: ThemeDark},
		{Title: "Light Theme", Detail: "Warm Porcelain · soft adaptive light", Value: ThemeLight},
	}
	cursor := 0
	for i := range items {
		if items[i].Value == current {
			items[i].Active = true
			cursor = i
		}
	}
	p.state.Apply(PickerOpened{
		Kind:   PickerThemes,
		Title:  "Theme",
		Cursor: cursor,
		Items:  items,
	})
}

// SetSessionBrowser installs the session lister and opener behind /sessions.
func (p *Program) SetSessionBrowser(list func() ([]SessionItem, error), open func(id int64) (*session.Session, OpenedSession, error)) {
	p.listSessions = list
	p.openSession = open
}

// SessionActions are the Session Manager's write operations. Every field is
// nil-safe: a missing hook reports the action unavailable rather than
// pretending it succeeded.
type SessionActions struct {
	// New creates and opens a fresh session, returning what resuming it would
	// hand the program. Nil disables the "n" key.
	New func() (*session.Session, OpenedSession, error)
	// Rename relabels a session. Nil disables the "r" key.
	Rename func(id int64, title string) error
	// SetProtected tags or untags a session for retention. Nil disables the
	// "t" key.
	SetProtected func(id int64, protected bool) error
	// Archive hides a session from the default roster without deleting it.
	// Nil disables the "a" key.
	Archive func(id int64) error
	// Delete removes a session and its transcript. Nil disables the "d" key.
	Delete func(id int64) error
	// BindTask records in the session's append-only fact log that taskID is
	// the session's active durable task. Nil means the host keeps no fact log.
	BindTask func(id int64, taskID string) error
	// DetachTask clears the session's task binding in its fact log. Nil means
	// the host keeps no fact log.
	DetachTask func(id int64) error
}

// SetSessionActions installs the Session Manager's write operations. It is
// separate from SetSessionBrowser so a caller can offer browsing without
// exposing destructive actions.
func (p *Program) SetSessionActions(actions SessionActions) {
	p.sessionActions = actions
}

// SetModelLister installs the model list behind the /model picker.
func (p *Program) SetModelLister(list func() []string) {
	p.listModels = list
}

// SetModelOptionLister installs the enriched roster behind the /model picker.
//
// Options carry native ids plus caller-built detail (context, price, local
// vs remote, capabilities); the picker renders detail verbatim and resolves
// the native id, so no entry is fabricated and no alias silently substitutes.
func (p *Program) SetModelOptionLister(list func() []ModelOption) {
	p.listModelOptions = list
}

// SetJobsLister installs the background-job list behind /jobs.
func (p *Program) SetJobsLister(list func() []JobItem) {
	p.listJobs = list
}

// SetThemeChangedHandler installs the persistence behind /theme.
func (p *Program) SetThemeChangedHandler(onChange func(theme string)) {
	p.onThemeChanged = onChange
}

// SetTheme applies the saved theme preference, e.g. from settings. It resolves
// Auto against the host exactly once and does not persist the result.
func (p *Program) SetTheme(preference string) {
	p.setThemePreference(preference, false)
}

// SetAppearanceDetector replaces the host appearance probe. It is intended for
// embedded hosts and tests; nil makes Auto use the deterministic fallback.
func (p *Program) SetAppearanceDetector(detect func() (theme string, ok bool)) {
	p.detectAppearance = detect
}

// SetVerificationBoundaryTurns overrides the verification-boundary turn cap.
// Non-positive values keep the projector's built-in default.
func (p *Program) SetVerificationBoundaryTurns(turns int) {
	if p == nil {
		return
	}
	p.verificationBoundaryTurns = turns
}

// PublishWorkspace records chrome metadata (cwd, session, usage) without
// touching the transcript. Safe before Run (applies directly) and usable as
// documentation for the event path used live.
func (p *Program) PublishWorkspace(meta WorkspaceUpdated) {
	if p == nil {
		return
	}
	if p.started.Load() {
		p.publish(meta)
		return
	}
	p.state.Apply(meta)
}

// PublishIdentity records the runtime identity facts (user, greeting, git,
// readiness) without touching the transcript. Safe before Run.
func (p *Program) PublishIdentity(facts IdentityUpdated) {
	if p == nil {
		return
	}
	if p.started.Load() {
		p.publish(facts)
		return
	}
	p.state.Apply(facts)
}

// runOn invokes the command against a program.
//
// It exists so a test can exercise the dispatch table without a Bubble Tea
// runtime; the returned command would be a no-op there anyway.
func (c Command) runOn(p *Program) { p.runCommand(c) }

// openQuitConfirm asks whether the session should really exit. It is the /q
// path: unlike /quit and /exit it never exits on its own, so a stray command
// cannot discard the session. Confirming quits through quitNow, which denies
// any blocked tool first.
func (p *Program) openQuitConfirm() {
	p.state.Apply(QuitConfirmOpened{})
}

// quitNow ends the session from any idle-state quit path (/quit, /exit,
// confirmed /q, ctrl+d on an empty composer).
//
// A tool blocked in its approval prompt is denied first: without that the
// tool waits on an answer channel no UI reads after shutdown, stranding its
// goroutine (and the turn holding it) until the process exits. Denial is the
// same conservative answer n/esc gives, so quitting can never approve work.
func (p *Program) quitNow() tea.Cmd {
	p.commitSeq++
	p.commitRequest = nil
	p.commitProposing = false
	p.commitEditing = false
	p.clearCommitPlan()
	p.stopCommitRequest(commit.ErrSessionClosed)
	if p.pending != nil || len(p.approvalQueue) > 0 {
		p.denyApprovals("denied by user")
	} else if p.state.Pending != nil {
		p.answer(false, "denied by user")
	}
	// A running escape must not outlive the UI: cancelling the context kills
	// the child process instead of leaving it detached.
	if p.state.runningShell() != nil {
		p.cancelShellNow()
	}
	p.state.Apply(QuitRequested{})
	return tea.Quit
}

// answerSelection resolves the highlighted approval answer.
//
// The session-wide choice is the only one that carries memory: it records the
// tool (or the shell escape) as approved for the rest of the session and then
// answers affirmative. Every other choice maps through the usual affirmative
// test, so "No" still denies and a custom label still defaults to denial.
func (p *Program) answerSelection(choice string) (tea.Model, tea.Cmd) {
	if isSessionApprovalChoice(choice) {
		switch {
		case p.pending != nil:
			p.allowForSession(p.pending.toolName)
		case p.pendingEscape != "":
			p.allowForSession(shellApprovalTool)
		}
		return p.answer(true, "")
	}
	return p.answer(isAffirmative(choice), "denied by user")
}

// sessionAllowedFor reports whether a tool was approved for the whole session.
// ApprovalFunc reads it from a blocked tool's goroutine, so the map is guarded
// by mu; a nil map (a Program built outside NewProgram) reads as empty.
func (p *Program) sessionAllowedFor(tool string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.sessionAllowed[tool]
	return ok
}

// allowForSession remembers a tool as approved for the rest of the session.
// It is written from the update goroutine and read from tool goroutines.
func (p *Program) allowForSession(tool string) {
	if tool == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sessionAllowed == nil {
		p.sessionAllowed = make(map[string]struct{})
	}
	p.sessionAllowed[tool] = struct{}{}
}

// answer unblocks the tool that is waiting, or starts the confirmed shell
// escape that asked.
func (p *Program) answer(approved bool, reason string) (tea.Model, tea.Cmd) {
	if p.state.Pending != nil && p.state.Pending.Commit != nil {
		return p.answerCommit(approved, reason)
	}
	if p.pending != nil {
		// A buffered reply channel means this never blocks the UI even if the
		// tool has already given up.
		p.pending.answer <- approvalAnswer{approved: approved, reason: reason}
		p.pending = nil
		p.state.Apply(ApprovalAnswered{})
		p.presentNextApproval()
		return p, nil
	}
	// A shell escape awaiting confirmation carries no tool: on approval it
	// starts, on denial it simply closes.
	if p.pendingEscape != "" {
		command := p.pendingEscape
		p.pendingEscape = ""
		p.state.Apply(ApprovalAnswered{})
		if approved {
			return p, p.startEscape(command)
		}
		return p, nil
	}
	p.state.Apply(ApprovalAnswered{})
	return p, nil
}

// View implements tea.Model.
//
// In live mode it returns the live region only, unless onboarding is open:
// the wizard owns the screen until it commits, in every presentation mode.
// The transcript itself is not here: it has already left through print
// commands, and re-rendering it as a frame would make the renderer own a
// second copy of the scrollback.
func (p *Program) View() string {
	p.viewsRendered++
	if p.wizard != nil {
		return p.renderWizardFrame()
	}
	if p.live != nil {
		return p.live.view()
	}
	p.syncTranscript()
	return renderState(p.state, p.transcriptFrame)
}

// syncTranscript folds the current state into the retained layout and resolves
// the viewport. Only blocks whose revision changed are re-rendered, so a scroll
// or a mouse hit-test never walks the rendered history.
func (p *Program) syncTranscript() {
	if p.transcriptIndex == nil {
		p.transcriptIndex = &TranscriptLayout{}
	}
	layout := ComputeWorkspaceLayout(p.state)
	p.transcriptIndex.Refresh(&p.state, layout)
	if p.transcriptIndex.Reflowed {
		p.trace(traceLayout)
	}
	scroll := p.state.scrollIntent
	if scroll == 0 && p.state.Scroll > 0 && !p.state.Follow {
		// A caller that set the mirror directly still gets honest geometry.
		scroll = p.state.Scroll
	}
	vp := p.viewport.Update(p.state.Follow, scroll, p.state.ScrollSeq, transcriptBudget(p.state, layout), p.transcriptIndex)
	p.transcriptFrame = &transcriptFrame{index: p.transcriptIndex, vp: vp}
	if p.state.ScrollSeq != p.lastScrollSeq {
		p.lastScrollSeq = p.state.ScrollSeq
		p.trace(traceScroll)
	}
	if vp.Following != p.lastFollowing {
		p.lastFollowing = vp.Following
		if vp.Following {
			p.trace(traceFollow)
		} else {
			p.trace(traceDetach)
		}
	}
}

// enterAlternateScroll turns on alternate scroll mode and returns the function
// that turns it back off. The caller must always call it: the mode outlives the
// process state that set it, and a terminal left in alternate scroll keeps
// translating the wheel into arrows long after the UI is gone.
func (p *Program) enterAlternateScroll() func() {
	setAlternateScroll(p.termOut, true)
	var once sync.Once
	return func() { once.Do(func() { setAlternateScroll(p.termOut, false) }) }
}

// enterMouseReporting turns on button-event SGR mouse reporting (?1002 + ?1006)
// and returns an idempotent function that turns it back off. The idempotence
// lets cleanup run both before a signal re-raise and through defer.
func (p *Program) enterMouseReporting() func() {
	setMouseReporting(p.termOut, true)
	var once sync.Once
	return func() { once.Do(func() { setMouseReporting(p.termOut, false) }) }
}

// enterTerminalModes brackets the session with whichever wheel route the
// program selected: minimal SGR reporting by default, alternate scroll only
// when reporting was explicitly disabled.
func (p *Program) enterTerminalModes() func() {
	if p.mouseReporting {
		return p.enterMouseReporting()
	}
	return p.enterAlternateScroll()
}

// Run starts the UI and blocks until it exits.
//
// Terminal ownership stays with Bubble Tea throughout: alt-screen entry,
// raw mode, and their restoration on every exit path (normal, error,
// signal, panic) are its shutdown sequence's job. This method brackets the
// session with the mouse mode and releases it on every return path; SIGHUP is
// routed through a graceful quit so Bubble Tea restores the terminal before
// exit. The app's share also releases the approval bridge below so no tool
// outlives the UI.
//
// Button-event SGR reporting (?1002 + ?1006) is the default: wheel ticks,
// presses, releases, and drag motion arrive as mouse events on native
// terminals, inside tmux, and over SSH, so scrolling does not depend on
// terminal support for alternate scroll (1007) or on arrow-key disambiguation,
// and drag selection highlights live. All-motion tracking (?1003) is never
// enabled, so idle pointer moves still generate no traffic. The input boundary
// consumes split CSI/OSC sequences and recovers SGR mouse reports even when
// Bubble Tea splits a sequence across reads.
//
// Select mode (explicit opt-out) leaves selection and copy with the terminal
// and uses alternate scroll (1007) for the wheel, which only works on
// terminals implementing it.
func (p *Program) Run() error {
	defer p.closeDone()
	p.started.Store(true)
	defer p.started.Store(false)
	release := p.enterTerminalModes()
	defer release()

	tp := tea.NewProgram(p, tea.WithAltScreen(), tea.WithFPS(renderFPS))
	stopHangup, _ := watchHangup(tp.Quit)
	defer stopHangup()
	_, err := tp.Run()
	return err
}

// RunLive starts the output-first UI and blocks until it exits.
//
// It differs from Run in exactly one terminal fact, and that fact is the
// whole prototype: no alternate screen. Output goes to the terminal's normal
// buffer, so everything ohgo writes scrolls into the terminal's own
// scrollback and stays there.
//
// What is *not* different is the ownership boundary. Bubble Tea still owns
// raw mode, the hidden cursor, bracketed paste, and their restoration on
// every exit path (normal, error, signal, panic), with SIGHUP routed through a
// graceful quit; this method is still the lifecycle construction boundary. No
// mouse mode of any kind is requested —
// not 1000, 1002, 1003, 1006, not alternate scroll (1007), not cell motion —
// which is what leaves the wheel, drag selection and copy with the terminal.
// Note that tea.WithoutRenderer is deliberately not used here: it makes
// Bubble Tea skip terminal initialisation entirely, including raw mode, which
// would leave the composer unable to read a single keypress.
//
// The transcript is streamed rather than repainted: sealed rows are handed to
// the renderer as print lines and the renderer writes them above its frame,
// so the terminal scrolls them into the scrollback. Only the live region —
// the in-flight answer, the status line and the composer — is ever repainted,
// and it is bounded to a known row count, so nothing already in the scrollback
// is rewritten.
func (p *Program) RunLive() error {
	defer p.closeDone()
	p.started.Store(true)
	defer p.started.Store(false)

	painter := newLivePainter()
	p.live = painter
	tp := tea.NewProgram(p, tea.WithFPS(renderFPS))
	stopHangup, _ := watchHangup(tp.Quit)
	defer stopHangup()
	_, err := tp.Run()

	// Bubble Tea has stopped and restored the terminal, so what follows is
	// plain output: an answer whose turn was interrupted, or one still hidden
	// behind an overlay, still reaches the scrollback.
	painter.sealToTerminal(p.termOut, p.state)
	return err
}

// Context returns the program lifetime context. Work that belongs to the UI
// can derive from it and stop when Run returns instead of outliving the
// surface that asked for it. A zero Program reports a background context
// rather than panicking.
func (p *Program) Context() context.Context {
	if p == nil || p.catalogCtx == nil {
		return context.Background()
	}
	return p.catalogCtx
}

// closeDone releases tools blocked past shutdown. Idempotent: Run defers it,
// and headless tests drive shutdown without Run.
func (p *Program) closeDone() {
	p.doneOnce.Do(func() {
		if p.catalogCancel != nil {
			p.catalogCancel()
		}
		p.mu.Lock()
		cancel := p.suggestionCancel
		p.suggestionCancel = nil
		p.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if p.promptScratch != nil {
			_ = p.promptScratch.ReleaseAll()
		}
		if closer, ok := p.promptHistory.(interface{ Close() error }); ok {
			_ = closer.Close()
		} else if flusher, ok := p.promptHistory.(promptHistoryFlusher); ok {
			_ = flusher.Flush()
		}
		close(p.done)
	})
}

// drainPendingEvents folds every already-published event into the current
// frame.
//
// It never waits: an empty queue returns immediately, so the renderer is not
// delayed and no event is dropped. The bound exists only so a producer that
// outruns the update goroutine cannot monopolise a single frame indefinitely;
// the next waitForEvent picks up anything left.
func (p *Program) drainPendingEvents() {
	const frameEventBudget = 512
	for i := 0; i < frameEventBudget; i++ {
		select {
		case event := <-p.events:
			p.apply(event)
		default:
			return
		}
	}
}

// waitForEvent returns a command that blocks for the next state event.
func (p *Program) waitForEvent() tea.Cmd {
	return func() tea.Msg {
		event, ok := <-p.events
		if !ok {
			return nil
		}
		return teaEvent{event: event}
	}
}

// waitForApproval returns a command that blocks for the next question.
func (p *Program) waitForApproval() tea.Cmd {
	return func() tea.Msg {
		request, ok := <-p.approvals
		if !ok {
			return nil
		}
		return approvalPrompt{request: request}
	}
}

func tick() tea.Cmd {
	return tea.Tick(frameInterval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// appearanceProbeMsg carries one asynchronous Auto resolution. Seq ties the
// answer to the preference generation that requested it.
type appearanceProbeMsg struct {
	Seq   uint64
	Theme string
	OK    bool
}

// appearancePoll dispatches a host appearance probe at a bounded cadence while
// Auto is active. It never blocks Update and never runs for an explicit choice,
// so a user who forced a palette pays nothing for detection.
func (p *Program) appearancePoll(at time.Time) tea.Cmd {
	if NormalizeThemePreference(p.state.ThemePreference) != ThemeAuto || p.detectAppearance == nil {
		return nil
	}
	if !p.lastAppearanceCheck.IsZero() && at.Sub(p.lastAppearanceCheck) < appearancePollInterval {
		return nil
	}
	p.lastAppearanceCheck = at
	seq := p.appearanceSeq
	detect := p.detectAppearance
	return func() tea.Msg {
		theme, ok := detect()
		return appearanceProbeMsg{Seq: seq, Theme: theme, OK: ok}
	}
}

// handleProposalKey answers a request-derived proposal. The interaction is
// the permission dialog's own: arrows move, Enter confirms, Esc cancels. The
// pending turn has not started, so cancelling simply closes the prompt and
// leaves the typed request in the composer.
func (p *Program) handleProposalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k", "shift+tab", "left", "h":
		p.state.Apply(ApprovalMoved{Delta: -1})
		return p, nil
	case "down", "j", "tab", "right", "l":
		p.state.Apply(ApprovalMoved{Delta: 1})
		return p, nil
	case "enter":
		return p.resolveProposal()
	case "esc", "ctrl+c":
		p.state.Apply(ApprovalAnswered{})
		return p, nil
	}
	return p, nil
}

// resolveProposal records the human's choice as trusted structured state and
// releases the turn it was blocking.
//
// The choice is stored outside the transcript and the model input, then
// rendered into the turn's system context with control-plane provenance. It
// never becomes conversational text the model could reinterpret.
func (p *Program) resolveProposal() (tea.Model, tea.Cmd) {
	pending := p.state.Pending
	if pending == nil || pending.Proposal == nil {
		return p, nil
	}
	choice, ok := pending.Proposal.Choice(pending.Cursor)
	if !ok {
		return p, nil
	}
	resolution := &ProposalResolution{
		Option:    choice.ID,
		Label:     choice.Label,
		Directive: choice.Directive,
		Dimension: pending.Proposal.Dimension,
		Subject:   pending.Proposal.Subject,
		Question:  pending.Proposal.Question,
		Request:   pending.Proposal.Request,
	}
	p.mu.Lock()
	p.proposal = resolution
	p.mu.Unlock()
	p.state.Apply(ApprovalAnswered{})
	p.state.Apply(Notice{Text: "proposal: " + choice.Label + " (your choice)"})
	return p, p.startTurn(pending.Proposal.Request)
}

// proposalFor returns the standing human proposal decision for a turn's
// request, or nil when none applies.
//
// A decision serves the exact request it answered and explicit continuations
// of the same execution ("continue", ...). Any other request clears it, so a
// recorded choice can never constrain an unrelated turn. It is called from
// submit (to skip re-proposing a resolved choice) and from runTurn (to consume
// the choice), both under mu.
func (p *Program) proposalFor(text string) *ProposalResolution {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.proposal == nil {
		return nil
	}
	if text == p.proposal.Request || continuationPrompt(text) {
		return p.proposal
	}
	p.proposal = nil
	return nil
}

// proposalSystemBlock renders a recorded human proposal decision as a
// control-plane-authored system block for the turn that decision releases.
// The copy itself lives in the prompt package; this only maps trusted state
// onto it. A delegated choice yields no block: the human explicitly granted
// the authority, and there is nothing to convey.
func proposalSystemBlock(res *ProposalResolution) string {
	if res == nil {
		return ""
	}
	text, ok := prompt.ProposalDecision(res.Label, res.Directive, res.Question, res.Subject)
	if !ok {
		return ""
	}
	return text
}

// submit runs one turn off the UI goroutine.
//
// Prompts typed while a turn runs wait their turn instead of racing it:
// concurrent Loop.Run calls would interleave history writes and tool batches,
// which is the race this queue exists to prevent. When the turn ends, the
// returned message drains the queue on the update goroutine.
func (p *Program) submit(text string) tea.Cmd {
	// Submitting is the user's direct action for this composer: it cancels a
	// background suggestion request so no stale decision can surface over the
	// turn the user just started.
	p.cancelSuggestion()
	// $sup is routed to the ephemeral overlay before it can become a turn:
	// it must never persist, never touch history, and never reach the store
	// (§10.2). A bare "$sup" opens the panel with input focus and starts
	// no provider call; "$sup <request>" opens it and submits directly.
	if question, ok := ParseSupport(text); ok {
		if p.support == nil {
			return p.startTurn(text)
		}
		p.openSupport(question)
		if strings.TrimSpace(question) == "" || p.state.SupportBusy() {
			return nil
		}
		return p.startSupportRun(strings.TrimSpace(question))
	}
	// An explicit live-browser stop is local capability control, not a model
	// turn or a continuation of the paused task. Handle it before prediction,
	// task attachment, or provider routing.
	if p.interceptLiveBrowserStop(text) {
		return nil
	}
	// The submitted prompt names the session before prediction, approval, or
	// the provider can delay it. The derivation is local, so doing it on the
	// update goroutine costs a lookup and a small write, never a network wait.
	if sessionID := p.activeSessionID(); sessionID != 0 {
		p.setLocalSessionTitle(sessionID, text)
	}
	// A standing human proposal decision answers the turn before prediction
	// runs: re-proposing a resolved choice would interrogate the user about a
	// decision they already made. proposalFor also drops a decision its request
	// no longer matches, so a stale choice can never constrain an unrelated
	// turn.
	if p.proposalFor(text) != nil {
		return p.startTurn(text)
	}
	// A continuation of a finished task has nothing left to decide. It must not
	// reach prediction, which would offer a workspace move for work the task
	// has already proven.
	if _, ok := p.terminalTaskContinuation(text); ok {
		return p.startTurn(text)
	}
	// A continuation of the open task is already owned by the task state, not
	// by a new request to classify. Asking the workspace predictor here would
	// let the READ fallback turn "verify the fix" or "continue" into a forced
	// role change before the task layer can attach the turn.
	if p.continuesOpenTask(text) {
		return p.startTurn(text)
	}
	// Ask the workspace owner what it would propose for this request before
	// the turn begins. Predicting changes nothing: it only opens the decision
	// surface, and the turn starts when that decision is resolved, so no
	// provider request, tool, or mutation can run while it is pending
	// (I2, I4-I6). A program without a Predict hook keeps the pre-proposal
	// behavior and starts the turn immediately.
	//
	// taskOwned distinguishes a follow-up to the open task from a genuinely new
	// objective. Only the former may consult the task's persistent execution
	// authority: a new objective must be routed from the live role, never from
	// a previous task's grant.
	taskOwned := false
	if p.workspace.Current != nil {
		active := strings.ToLower(strings.TrimSpace(p.workspace.Current()))
		_, _, taskOwned = p.taskContinuationFor(text, active)
	}
	if p.workspace.Predict != nil && p.state.Transition == nil && p.state.Pending == nil {
		if proposed, ok := p.workspace.Predict(text, taskOwned); ok {
			if proposed.Automatic {
				return p.startAutomaticTurn(text, proposed)
			}
			if proposed.Kind == TransitionKindAmbiguous {
				p.openAuthorityChoice(text, proposed.Reason)
				return nil
			}
			if proposed.Kind == TransitionKindHandoff {
				// The durable preview is filled before the decision is shown,
				// so the human sees the objective and what will be carried.
				// It is a read: nothing is recorded and no authority moves. A
				// completed task has no open handoff record to carry, so the
				// preview would promise context the next task cannot inherit.
				if p.task.PreviewHandoff != nil && p.hasOpenTask() {
					if target, err := workspace.Parse(proposed.Proposed); err == nil {
						if preview, err := p.task.PreviewHandoff(target); err == nil {
							if preview.Summary == "" {
								preview.Summary = "Shared task context and role progress are preserved."
							}
							// The workspace summary is measured state from the
							// footer, never an invented "clean tree".
							preview.Workspace = p.handoffWorkspaceState()
							proposed.Handoff = &preview
						}
					}
				}
				p.state.Apply(TransitionProposed{
					Text:           text,
					Current:        proposed.Current,
					Proposed:       proposed.Proposed,
					CurrentAccent:  proposed.CurrentAccent,
					ProposedAccent: proposed.ProposedAccent,
					Intent:         proposed.Intent,
					Strength:       proposed.Strength,
					Question:       proposed.Question,
					Reason:         proposed.Reason,
					Automatic:      proposed.Automatic,
					Kind:           proposed.Kind,
					Handoff:        proposed.Handoff,
				})
				return nil
			}
			if proposed.Kind == TransitionKindProposal && proposed.Proposal != nil {
				labels := make([]string, len(proposed.Proposal.Options))
				for i, option := range proposed.Proposal.Options {
					labels[i] = option.Label
				}
				// The proposal uses the existing permission boundary: the
				// same dialog, the same frame, the same arrow/enter/esc
				// interaction. Only its question and choices differ.
				p.state.Apply(ApprovalAsked{
					Prompt:     "Request",
					Summary:    text,
					Reason:     proposed.Proposal.Reason,
					Capability: "workspace decision",
					Risk:       "standard",
					// A proposal is a decision, not a destructive call: the
					// amber read accent keeps it in the permission family.
					Mutating: false,
					Choices:  labels,
					Proposal: proposed.Proposal,
				})
				return nil
			}
			p.state.Apply(TransitionProposed{
				Text:           text,
				Current:        proposed.Current,
				Proposed:       proposed.Proposed,
				CurrentAccent:  proposed.CurrentAccent,
				ProposedAccent: proposed.ProposedAccent,
				Intent:         proposed.Intent,
				Strength:       proposed.Strength,
				Question:       proposed.Question,
				Reason:         proposed.Reason,
				Automatic:      proposed.Automatic,
				Kind:           proposed.Kind,
				Handoff:        proposed.Handoff,
			})
			return nil
		}
	}
	return p.startTurn(text)
}

// startTurn runs one turn off the UI goroutine. It is submit's tail without
// the prediction step, so a resolved proposal replays its prompt without
// being re-proposed.
func (p *Program) startTurn(text string) tea.Cmd {
	return p.startTurnWithChoice(text, "")
}

// startTurnNewTask runs a prompt the user explicitly confirmed as a fresh
// task (the "Start a new task" row of the ambiguous-continuation picker). It
// bypasses archived-task matching for this turn only; durable tasks remain
// resumable.
func (p *Program) startTurnNewTask(text string) tea.Cmd {
	return p.startTurnWithPolicy(text, "", true)
}

// startTurnWithChoice runs a request under the workspace explicitly chosen in
// the centered selector. The choice is captured by the command, not shared
// state, so another input cannot consume or overwrite it before execution.
func (p *Program) startTurnWithChoice(text string, choice workspace.Workspace) tea.Cmd {
	return p.startTurnWithPolicy(text, choice, false)
}

func (p *Program) startTurnWithPolicy(text string, choice workspace.Workspace, newTask bool) tea.Cmd {
	// A pending transaction can be detached by a new run, so a turn that may
	// mutate or execute must resolve it first. A read-only explanation cannot
	// touch the shadow workspace; blocking it with a modal is disruptive and
	// adds nothing. The compact pending/foreign badge still refreshes so the
	// state remains visible without interrupting the run.
	if p.agentTxTurnNeedsGuard(text) {
		if p.openAgentTxGuard() {
			p.pendingTxContinuation = func() tea.Cmd {
				return p.startTurnWithPolicyNow(text, choice, newTask)
			}
			return nil
		}
	} else {
		p.refreshAgentTxPending()
	}
	return p.startTurnWithPolicyNow(text, choice, newTask)
}

// agentTxTurnNeedsGuard reports whether a submitted prompt can mutate or
// execute against the host workspace. Read-only explanation/inspection turns
// do not need to resolve a pending transaction shadow. An explicit
// continuation of an open task keeps the guard because the persisted contract,
// not the short prompt wording, may carry mutation authority.
func (p *Program) agentTxTurnNeedsGuard(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	if p.requestRequirement(text).Capability == workspace.CapabilityRead {
		return p.continuesOpenTask(text)
	}
	return true
}

// startTurnWithPolicyNow is the unguarded turn start used after the pending
// transaction warning has been resolved.
func (p *Program) startTurnWithPolicyNow(text string, choice workspace.Workspace, newTask bool) tea.Cmd {
	p.clearAmbiguousPrompt()
	p.resetTurnLock(choice)
	seq := p.beginTurn()
	return func() tea.Msg {
		p.executeTurn(text, choice, seq, newTask)
		p.mu.Lock()
		suggestion := p.turnSuggestion
		executed := p.turnExecuted
		p.turnSuggestion = nil
		p.mu.Unlock()
		return turnFinishedMsg{suggestion: suggestion, seq: seq, executed: executed}
	}
}

// startAutomaticTurn applies a control-plane BUILD <-> FUZZ handoff and starts
// the same request under the target workspace.
//
// The decision is not authority: the program only calls the workspace owner's
// switch seam, exactly like an explicit command. Task continuity is recorded by
// that owner, so the same task and evidence survive the handoff. If the switch
// cannot be applied, the request is restored and never runs under the wrong
// authority.
func (p *Program) startAutomaticTurn(text string, proposed TurnTransition) tea.Cmd {
	if p.workspace.SwitchWithReason == nil && p.workspace.Switch == nil {
		p.state.Apply(Notice{Text: "workspace switching is unavailable"})
		p.restoreAuthorityRequest(text)
		return nil
	}
	if p.workspace.Current != nil && strings.EqualFold(strings.TrimSpace(p.workspace.Current()), proposed.Proposed) {
		return p.startTurn(text)
	}
	var err error
	if p.workspace.SwitchWithReason != nil {
		err = p.workspace.SwitchWithReason(proposed.Proposed, proposed.Reason, p.handoffWorkspaceState())
	} else {
		err = p.workspace.Switch(proposed.Proposed)
	}
	if err != nil {
		p.state.Apply(Notice{Text: "workspace: " + err.Error()})
		p.restoreAuthorityRequest(text)
		return nil
	}
	label := "workspace " + proposed.Current + " → " + proposed.Proposed
	if reason := strings.TrimSpace(proposed.Reason); reason != "" {
		label += ": " + reason
	}
	if model := strings.TrimSpace(proposed.Model); model != "" {
		label += " (model " + model + ")"
	}
	p.state.Apply(Notice{Text: label})
	return p.startTurn(text)
}

// resolveTransition consumes the pending decision and starts the turn.
//
// Accepting routes the workspace move through the owner's Switch — the one
// authoritative seam — and only then runs the turn. Rejecting a widening
// decision cancels the request because the current ASK authority cannot perform
// it; rejecting a narrowing decision runs the request under the capable current
// workspace. The prompt is cleared before the switch so the chrome the switch
// publishes cannot race a stale decision back onto the screen.
func (p *Program) resolveTransition(accept bool) (tea.Model, tea.Cmd) {
	pending := p.state.Transition
	if pending == nil {
		return p, nil
	}
	text, proposed := pending.Text, pending.Proposed
	summary, workspaceState := "", ""
	if pending.Handoff != nil {
		summary = pending.Handoff.Summary
		workspaceState = pending.Handoff.Workspace
	}
	p.state.Apply(TransitionResolved{})
	if !accept {
		// Declining a narrowing decision (BUILD or FUZZ -> ASK) keeps the
		// capable current workspace; cancelling the request would make a
		// harmless preference into a dead end.
		if pending.Kind == TransitionKindWorkspace {
			return p, p.startTurn(text)
		}
		// Declining a widening handoff from ASK is the "Keep ASK" boundary: the
		// session stays read-only and the turn continues under ASK. The agent
		// answers or proposes diffs in text; every execution or mutation call
		// is held by the gate as `guarded`, so no second escalation is needed
		// and the turn is never cancelled.
		current := strings.ToLower(strings.TrimSpace(pending.Current))
		if p.workspace.Current != nil {
			current = strings.ToLower(strings.TrimSpace(p.workspace.Current()))
		}
		if current == workspace.Ask.String() {
			p.state.Apply(Notice{Text: "◇ kept ASK · continuing in read-only mode"})
			// The prompt becomes the running turn, so it leaves the composer
			// now rather than leaking back as a queued draft.
			p.state.Apply(InputChanged{Text: ""})
			return p, p.startTurnWithChoice(text, workspace.Ask)
		}
		// A widening prompt from a non-ASK workspace has no capable current
		// authority to fall back on. Preserve the request rather than run it
		// under authority the human declined.
		p.restoreAuthorityRequest(text)
		return p, nil
	}
	if p.workspace.Switch == nil {
		p.state.Apply(Notice{Text: "workspace switching is unavailable"})
		p.restoreAuthorityRequest(text)
		return p, nil
	}
	target, err := workspace.Parse(proposed)
	if err != nil {
		p.state.Apply(Notice{Text: "workspace: " + err.Error()})
		p.restoreAuthorityRequest(text)
		return p, nil
	}
	// The pending decision is data, not authority. Re-derive the policy answer
	// for this exact request and require it to name the same target with the
	// same human-boundary disposition, so a stale, corrupted, or misproduced
	// prompt cannot move authority somewhere the policy never allowed.
	if p.workspace.Current != nil {
		if current, err := workspace.Parse(p.workspace.Current()); err == nil {
			contract := workspace.ContractFor(current)
			if p.workspace.ExecutionContract != nil {
				if _, _, owned := p.taskContinuationFor(text, current.String()); owned {
					contract = p.workspace.ExecutionContract()
				}
			}
			decision := workspace.DecideTransition(current, contract, p.requestRequirement(text))
			allowed := decision.NeedsConfirmation() && decision.Target == target
			if !allowed {
				p.state.Apply(Notice{Text: "this transition is no longer authorized; resend the request"})
				p.restoreAuthorityRequest(text)
				return p, nil
			}
		}
	}
	if p.workspace.Current != nil && strings.EqualFold(p.workspace.Current(), proposed) {
		// Already there (an external switch landed between prediction and
		// decision): run the turn without a redundant transition.
		return p, p.startTurn(text)
	}
	// A transition on an existing task is recorded durably before authority
	// moves, so an interruption between approval and application is
	// diagnosable. With no task yet there is no continuity to preserve: the
	// turn will create one under the target role.
	handoffID := ""
	if p.task.ProposeHandoff != nil && p.hasOpenTask() {
		view, err := p.task.ProposeHandoff(target, pending.Reason, summary, workspaceState, approvedTransitionObjective(text))
		if err != nil {
			p.state.Apply(Notice{Text: "handoff: " + err.Error()})
			p.restoreAuthorityRequest(text)
			return p, nil
		}
		handoffID = view.ID
		if p.task.ApproveHandoff != nil {
			if _, err := p.task.ApproveHandoff(handoffID); err != nil {
				if p.task.FailHandoff != nil {
					_ = p.task.FailHandoff(handoffID, "approval could not be recorded: "+err.Error())
				}
				p.state.Apply(Notice{Text: "handoff: " + err.Error()})
				p.restoreAuthorityRequest(text)
				return p, nil
			}
		}
	}
	if err := p.workspace.Switch(proposed); err != nil {
		// The accepted authority is not in force, so running the turn would
		// silently execute under the workspace the user declined. Report and
		// drop the prompt; the user can resend.
		if handoffID != "" && p.task.FailHandoff != nil {
			_ = p.task.FailHandoff(handoffID, "authority switch failed: "+err.Error())
		}
		p.state.Apply(Notice{Text: "workspace: " + err.Error()})
		p.restoreAuthorityRequest(text)
		return p, nil
	}
	// The handoff stays APPROVED here. The turn's Begin is the boundary where
	// the live role is known and the task is attached, so it applies the
	// transition and keeps the task identity in one step.
	return p, p.startTurn(text)
}

// handoffWorkspaceState is the measured workspace summary shown before a
// transition. It comes from the same footer facts the user already sees, and
// stays empty when the runtime has not measured them: a handoff never claims a
// clean tree it did not observe.
func (p *Program) handoffWorkspaceState() string {
	branch := strings.TrimSpace(p.state.Status.GitBranch)
	status := strings.TrimSpace(p.state.Status.GitStatus)
	switch {
	case branch != "" && status != "":
		return branch + "; " + status
	case branch != "":
		return branch
	default:
		return status
	}
}

// hasOpenTask reports whether a non-terminal task exists, so a transition can
// be recorded without creating a task before its first turn.
func (p *Program) hasOpenTask() bool {
	if p.task.Current == nil {
		return false
	}
	current, ok := p.task.Current()
	return ok && current.ID != "" && !taskStatusTerminal(current.Status)
}

// supportIdentity reads the effective SUP model and effort for display.
// Unknown stays unknown: the overlay says so rather than fabricating it.
func (p *Program) supportIdentity() (model, effort string) {
	if p.supportInfo == nil {
		return "", ""
	}
	return p.supportInfo()
}

// openSupport opens the overlay, optionally seeding it for a direct submit.
// Opening never invokes the provider: the call starts only when a
// non-empty request is submitted. The invoking line leaves the main
// composer: it belongs to the support input now, never to the next
// workspace turn.
func (p *Program) openSupport(question string) {
	p.cancelSuggestion()
	model, effort := p.supportIdentity()
	p.state.Apply(SupportOpened{Model: model, Effort: effort})
	p.state.Apply(InputChanged{Text: ""})
	if trimmed := strings.TrimSpace(question); trimmed != "" && !p.state.SupportBusy() {
		p.state.Apply(SupportInputChanged{Text: trimmed, Cursor: len([]rune(trimmed))})
	}
}

// openSupportChord opens the ephemeral $sup surface from the Ctrl+S chord.
//
// It differs from the "$sup" line in one deliberate way: the chord fires while
// a prompt is still being composed, so it must not consume or clear the main
// composer — the user keeps the draft they were writing. The overlay opens
// with input focus and starts no provider call until a request is submitted.
// A missing handler reports the surface unavailable rather than opening an
// overlay that could never answer.
func (p *Program) openSupportChord() {
	if p.support == nil {
		p.state.Apply(Notice{Text: "$sup is unavailable"})
		return
	}
	model, effort := p.supportIdentity()
	p.state.Apply(SupportOpened{Model: model, Effort: effort})
}

// startSupportRun begins one support turn for a non-empty request. It runs
// on the update goroutine: the Started event (with its sequence identity)
// applies synchronously, and the provider call runs off-goroutine.
func (p *Program) startSupportRun(request string) tea.Cmd {
	if p.support == nil || p.state.SupportPanel == nil || p.state.SupportBusy() {
		return nil
	}
	p.state.SupportSeq++
	seq := p.state.SupportSeq
	model, effort := p.supportIdentity()
	p.state.Apply(SupportStarted{Seq: seq, Request: request, Model: model, Effort: effort})

	ctx, cancel := context.WithCancel(context.Background())
	p.mu.Lock()
	p.supportCancel = cancel
	p.mu.Unlock()

	support := p.support
	return func() tea.Msg {
		p.runSupport(ctx, seq, request, support)
		return turnFinishedMsg{}
	}
}

// runSupport executes one ephemeral $sup exchange off the update goroutine.
//
// Nothing here touches p.history, the store, or the session: that isolation
// is the whole contract of the surface (I6, I17). Answer chunks stream
// into the overlay through SupportDelta; the terminal event carries the
// turn's sequence so stale turns cannot mutate the panel.
func (p *Program) runSupport(ctx context.Context, seq int, question string, support func(ctx context.Context, question string, onDelta func(string)) (string, error)) {
	defer func() {
		p.mu.Lock()
		p.supportCancel = nil
		p.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	// Chunks stream into the overlay as they arrive; the completed answer
	// then publishes only its unstreamed tail, so visible text is never
	// duplicated. Transports that never token-stream publish everything
	// in the terminal event.
	var streamed string
	answer, err := support(ctx, question, func(delta string) {
		if delta == "" {
			return
		}
		for _, chunk := range splitAssistantChunks(delta) {
			if p.publishOK(SupportDelta{Seq: seq, Text: chunk}) {
				streamed += chunk
			}
		}
	})
	if err != nil {
		// A cancelled context is an interruption, not a failure: the
		// single semantic cancellation already reached the panel through
		// SupportCancelledEvent, so only real failures publish here. The
		// reducer makes a duplicate cancellation a no-op either way.
		if errors.Is(err, context.Canceled) {
			p.publish(SupportCancelledEvent{Seq: seq, Text: "cancelled"})
		} else {
			p.publish(SupportFailedEvent{Seq: seq, Error: err.Error()})
		}
		return
	}
	rest := answer
	if streamed != "" {
		if strings.HasPrefix(answer, streamed) {
			rest = answer[len(streamed):]
		} else if n := commonPrefixLen(answer, streamed); n > 0 {
			rest = answer[n:]
		}
	}
	p.publish(SupportDone{Seq: seq, Text: rest})
}

// handleSupportKey routes keys while the support overlay is open.
//
// The contract is focus-explicit: while a turn runs, only Ctrl+C, Esc, and
// the scroll keys own the keyboard; otherwise printable keys are composer
// text except the yy chord with an empty composer and a copyable answer,
// which copies that answer. Enter submits, Esc closes (or cancels when
// running), Ctrl+C cancels a running turn, and Tab stays a no-op until
// another focusable control exists.
func (p *Program) handleSupportKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	panel := p.state.SupportPanel
	if panel == nil {
		return p, nil
	}
	// The response viewport scrolls in every state, including mid-turn: a
	// long streaming answer stays inspectable while it lands.
	switch msg.String() {
	case "pgup", "shift+up":
		p.state.Apply(SupportScrolled{Delta: p.supportPageStep()})
		return p, nil
	case "pgdown", "shift+down":
		p.state.Apply(SupportScrolled{Delta: -p.supportPageStep()})
		return p, nil
	case "ctrl+end":
		p.state.Apply(SupportScrollToBottom{})
		return p, nil
	}
	if panel.Status == SupportRunning {
		switch msg.String() {
		case "ctrl+c", "esc":
			p.cancelSupportNow("cancelled")
			return p, nil
		}
		return p, nil
	}
	switch msg.String() {
	case "enter":
		text := strings.TrimSpace(panel.Input)
		if text == "" {
			return p, nil
		}
		return p, p.startSupportRun(text)
	case "esc", "ctrl+c":
		p.state.Apply(SupportClosed{})
		return p, nil
	case "alt+enter", "ctrl+j":
		p.state.Apply(SupportInputChanged{
			Text:   insertAt(panel.Input, panel.Cursor, "\n"),
			Cursor: panel.Cursor + 1,
		})
		return p, nil
	case "backspace", "ctrl+h":
		text, cursor := deleteBefore(panel.Input, panel.Cursor)
		p.state.Apply(SupportInputChanged{Text: text, Cursor: cursor})
		return p, nil
	case "delete", "ctrl+d":
		text, cursor := deleteAt(panel.Input, panel.Cursor)
		p.state.Apply(SupportInputChanged{Text: text, Cursor: cursor})
		return p, nil
	case "left", "ctrl+b":
		p.state.Apply(SupportInputChanged{Text: panel.Input, Cursor: panel.Cursor - 1})
		return p, nil
	case "right", "ctrl+f":
		p.state.Apply(SupportInputChanged{Text: panel.Input, Cursor: panel.Cursor + 1})
		return p, nil
	case "home", "ctrl+a":
		p.state.Apply(SupportInputChanged{Text: panel.Input, Cursor: lineStart(panel.Input, panel.Cursor)})
		return p, nil
	case "end", "ctrl+e":
		p.state.Apply(SupportInputChanged{Text: panel.Input, Cursor: lineEnd(panel.Input, panel.Cursor)})
		return p, nil
	case "ctrl+u":
		text, cursor := killToStart(panel.Input, panel.Cursor)
		p.state.Apply(SupportInputChanged{Text: text, Cursor: cursor})
		return p, nil
	case "ctrl+k":
		text, _ := killToEnd(panel.Input, panel.Cursor)
		p.state.Apply(SupportInputChanged{Text: text, Cursor: panel.Cursor})
		return p, nil
	case "ctrl+w":
		text, cursor := killWordBack(panel.Input, panel.Cursor)
		p.state.Apply(SupportInputChanged{Text: text, Cursor: cursor})
		return p, nil
	case "up", "ctrl+p":
		if line, ok := lineAbove(panel.Input, panel.Cursor); ok {
			p.state.Apply(SupportInputChanged{Text: panel.Input, Cursor: line})
		}
		return p, nil
	case "down", "ctrl+n":
		if line, ok := lineBelow(panel.Input, panel.Cursor); ok {
			p.state.Apply(SupportInputChanged{Text: panel.Input, Cursor: line})
		}
		return p, nil
	case "tab", "shift+tab":
		// One focusable control exists (the input): Tab stays a no-op
		// rather than yielding focus nowhere.
		return p, nil
	default:
		// Printable keys are composer text, except the yy yank chord. Space
		// arrives as KeySpace, not KeyRunes: without this branch no space can
		// ever be typed into the support input.
		switch msg.Type {
		case tea.KeyRunes, tea.KeySpace:
			text := string(msg.Runes)
			if msg.Type == tea.KeySpace {
				text = " "
			}
			if text == "" {
				return p, nil
			}
			if msg.Type == tea.KeyRunes && supportYankChord(panel, msg, text) {
				p.state.Apply(SupportInputChanged{Text: "", Cursor: 0})
				return p, p.copySupportAnswer()
			}
			composed := insertAt(panel.Input, panel.Cursor, text)
			p.state.Apply(SupportInputChanged{Text: composed, Cursor: panel.Cursor + len([]rune(text))})
		}
		return p, nil
	}
}

// supportYankChord reports whether a KeyRunes press completes the yy chord
// that copies the current support answer. The chord only exists while the
// composer is empty (or already holds the first y) and an answer is present,
// so a single y and ordinary words containing y stay composer text. Bubble
// Tea may batch two fast keystrokes into one KeyRunes event, so both a batched
// "yy" and a second "y" after the first are recognized; a paste never is.
func supportYankChord(panel *SupportPanel, msg tea.KeyMsg, text string) bool {
	if panel == nil || msg.Paste || strings.TrimSpace(panel.Response) == "" {
		return false
	}
	switch {
	case panel.Input == "" && panel.Cursor == 0 && text == "yy":
		return true
	case panel.Input == "y" && panel.Cursor == 1 && text == "y":
		return true
	}
	return false
}

// drainQueue starts the oldest queued prompt. It runs on the update
// goroutine, so the shift applies directly.
func (p *Program) drainQueue() (tea.Model, tea.Cmd) {
	if len(p.state.Queued) == 0 {
		return p, nil
	}
	next := p.state.Queued[0]
	p.state.Apply(QueueShifted{})
	return p, p.submit(next)
}

// shellSyntaxHint is shown when the composer submits a bare "!" with no
// command: it teaches the syntax without running an empty shell.
const shellSyntaxHint = "! <command> — run a shell command in the workspace"

// submitEscape handles a "!<command>" line: it gates on the active authority
// and either runs the command or opens the confirmation it needs.
func (p *Program) submitEscape(command string) tea.Cmd {
	if strings.TrimSpace(command) == "" {
		p.state.Apply(Notice{Text: shellSyntaxHint})
		return nil
	}
	if p.shell.Run == nil {
		p.state.Apply(Notice{Text: "shell escape is unavailable"})
		return nil
	}
	if p.state.runningShell() != nil {
		p.state.Apply(Notice{Text: "a shell command is already running"})
		return nil
	}
	// The security boundary decides first when one is installed: a denied
	// command never runs, and an approved one uses the same confirmation
	// dialog a tool approval does.
	if p.shell.Authorize != nil {
		allowed, confirm, reason := p.shell.Authorize(command)
		if !allowed {
			if strings.TrimSpace(reason) == "" {
				reason = "command denied"
			}
			p.state.Apply(Notice{Text: reason})
			return nil
		}
		if confirm && !p.sessionAllowedFor(shellApprovalTool) {
			return p.confirmEscape(command)
		}
		return p.startEscape(command)
	}
	// Fallback for a caller that installs no boundary (tests): an unclassified
	// command is treated as mutating, so ASK always asks rather than running a
	// possible mutation unconfirmed.
	mutating := true
	if p.shell.Mutates != nil {
		mutating = p.shell.Mutates(command)
	}
	if exec.Decide(p.state.Status.Workspace, mutating) == exec.Confirm && !p.sessionAllowedFor(shellApprovalTool) {
		return p.confirmEscape(command)
	}
	return p.startEscape(command)
}

// confirmEscape asks the user to approve a mutating command in ASK. It reuses
// the approval modal, with a shell-specific header, so the keyboard contract
// is identical to a tool approval.
func (p *Program) confirmEscape(command string) tea.Cmd {
	p.pendingEscape = command
	p.state.Apply(ApprovalAsked{
		ToolName:   "shell",
		Prompt:     "Run shell command",
		Summary:    command,
		Action:     "Run this command in the workspace; the prompt covers this exact command.",
		Capability: "shell",
		Risk:       "elevated",
		Mutating:   true,
		Expanded:   false,
		Choices:    approvalChoicesFor(shellApprovalTool),
	})
	return nil
}

// startEscape launches an escape command off the update goroutine. The
// command's output streams back as ShellDelta events and closes with a single
// ShellFinished.
func (p *Program) startEscape(command string) tea.Cmd {
	run := p.shell.Run
	if run == nil {
		p.state.Apply(Notice{Text: "shell escape is unavailable"})
		return nil
	}
	p.mu.Lock()
	p.shellSeq++
	seq := p.shellSeq
	ctx, cancel := context.WithCancel(context.Background())
	p.shellCancel = cancel
	p.shellCancelSeq = seq
	p.mu.Unlock()

	p.state.Apply(InputChanged{Text: ""})
	p.state.Apply(ShellStarted{Command: command, At: time.Now(), Seq: seq})
	return func() tea.Msg {
		p.runEscape(ctx, seq, command, run)
		return nil
	}
}

// runEscape executes one command and publishes its lifecycle. It runs off the
// update goroutine; every state change leaves through the event channel.
func (p *Program) runEscape(ctx context.Context, seq int, command string, run func(context.Context, string, func(string)) (exec.EscapeResult, error)) {
	defer func() {
		p.mu.Lock()
		if p.shellCancelSeq == seq {
			p.shellCancel = nil
		}
		p.mu.Unlock()
	}()

	result, err := run(ctx, command, func(chunk string) {
		if chunk == "" {
			return
		}
		p.publish(ShellDelta{Text: chunk, Seq: seq})
	})
	if err != nil {
		text := err.Error()
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			text = "cancelled"
		}
		p.publish(ShellFinished{ExitCode: -1, Err: text, At: time.Now(), Seq: seq})
		return
	}
	p.publish(ShellFinished{
		ExitCode:  result.ExitCode,
		Duration:  result.Duration,
		Truncated: result.Truncated,
		At:        time.Now(),
		Seq:       seq,
	})
}

// cancelShellNow aborts the in-flight escape, if any. The worker's own
// ShellFinished event marks the block, so nothing is synthesised here.
func (p *Program) cancelShellNow() {
	p.mu.Lock()
	cancel := p.shellCancel
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// prepareTurnPrompt records a turn's full raw prompt in durable history, then
// offloads a compressed copy to scratch when it crosses either hybrid
// threshold. The returned text is the payload to send: the exact bytes read
// back from the scratch file when one exists, otherwise the original prompt.
//
// historyRecorded tells UserSubmitted not to append the prompt a second time.
// Offloading is best-effort: a scratch failure leaves the full prompt in the
// request, because a disposable cache must never be able to lose work.
func (p *Program) prepareTurnPrompt(text string) (string, bool) {
	if p.promptHistory != nil {
		p.promptHistory.Add(text)
	}
	if p.promptScratch == nil {
		return text, p.promptHistory != nil
	}
	if p.promptScratch.ShouldOffload(text) {
		// Offloading must never outrun durability. The in-memory history is
		// updated by Add; this flush makes the full raw prompt reach disk
		// before the disposable scratch file exists.
		if flusher, ok := p.promptHistory.(promptHistoryFlusher); ok {
			_ = flusher.Flush()
		}
	}
	path, content, offloaded, err := p.promptScratch.Offload(p.activeSessionID(), text)
	if err != nil {
		p.publish(Notice{Text: "prompt scratch: " + err.Error()})
		return text, p.promptHistory != nil
	}
	if !offloaded {
		return text, p.promptHistory != nil
	}
	p.publish(Notice{Text: "large prompt saved to " + path})
	return content, p.promptHistory != nil
}

// releasePromptScratch drops the old session's ephemeral files when the live
// conversation changes. The new session's files, if any, are untouched.
func (p *Program) releasePromptScratch(old, next *session.Session) {
	if p.promptScratch == nil || old == nil {
		return
	}
	if next != nil && old.ID == next.ID {
		return
	}
	if err := p.promptScratch.ReleaseSession(old.ID); err != nil {
		p.publish(Notice{Text: "prompt scratch: " + err.Error()})
	}
}

// runTurn executes a single turn.
//
// It never touches the queue: shifting state off the update goroutine would
// race the renderer, so the shift waits for turnFinishedMsg.
func (p *Program) runTurn(text string) {
	p.resetTurnLock("")
	seq := p.beginTurn()
	p.executeTurn(text, "", seq, false)
}

func (p *Program) runTurnWithChoice(text string, choice workspace.Workspace) {
	p.resetTurnLock(choice)
	seq := p.beginTurn()
	p.executeTurn(text, choice, seq, false)
}

// resetTurnLock binds the next turn to an explicit choice, or clears any lock
// a previous turn carried. A new turn always supersedes the previous lock:
// otherwise a dropped stale completion could leave a kept-ASK lock in force
// for an unrelated objective.
func (p *Program) resetTurnLock(choice workspace.Workspace) {
	p.mu.Lock()
	if choice.Valid() {
		p.turnWorkspaceLock = choice
	} else {
		p.turnWorkspaceLock = ""
	}
	p.mu.Unlock()
}

// beginTurn allocates the turn identity before the turn's goroutine starts.
// The identity is captured by the caller, so a late completion can never
// re-label itself with a newer turn's sequence.
func (p *Program) beginTurn() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.turnSeq++
	p.turnSuggestion = nil
	p.turnExecuted = false
	return p.turnSeq
}

// previousUserText returns the latest completed user prompt before the
// current turn. It is the bounded conversational referent for elliptical
// follow-ups; the current prompt itself has not been appended to history yet.
func (p *Program) previousUserText() string {
	p.mu.Lock()
	history := append([]agent.Message(nil), p.history...)
	p.mu.Unlock()
	text, _ := agent.LastUserText(history)
	return text
}

// intentContractForText derives the turn contract with bounded conversational
// context. The router's own contract extractor remains the single owner of
// the completion boundary; this only supplies the immediately preceding user
// request for a bare deictic follow-up.
func (p *Program) intentContractForText(text string) contract.IntentContract {
	previous := p.previousUserText()
	if p.workspace.RequestContract != nil {
		return p.workspace.RequestContract(text, previous)
	}
	return workspace.BuildIntentContractWithContext(text, previous)
}

// requestRequirement routes a prompt through the host's context-aware seam.
// The fallback builds the same context from the durable task projection when
// the program runs without a host-provided router.
func (p *Program) requestRequirement(text string) workspace.Requirement {
	previous := p.previousUserText()
	if p.workspace.RequestRequirement != nil {
		return p.workspace.RequestRequirement(text, previous)
	}
	ctx := workspace.RequestContext{Text: text, PreviousUser: previous}
	if current, ok := p.openTask(); ok {
		ctx.TaskObjective = current.Objective
		if current.HasContract {
			cloned := current.Contract
			ctx.TaskContract = &cloned
		}
		if current.PlanStatus != "" && current.PlanGoal != "" {
			switch strings.ToLower(strings.TrimSpace(current.PlanStatus)) {
			case "draft", "approved", "stale":
				ctx.PlanReady = true
				ctx.PlanGoal = current.PlanGoal
				ctx.PlanFiles = append([]string(nil), current.PlanFiles...)
				ctx.PlanVerification = append([]string(nil), current.PlanVerification...)
			}
		}
	} else if p.task.Current != nil {
		if recorded, found := p.task.Current(); found && recorded.ID != "" && recorded.PlanGoal != "" {
			switch strings.ToLower(strings.TrimSpace(recorded.PlanStatus)) {
			case "draft", "approved", "stale":
				ctx.PlanReady = true
				ctx.PlanGoal = recorded.PlanGoal
				ctx.PlanFiles = append([]string(nil), recorded.PlanFiles...)
				ctx.PlanVerification = append([]string(nil), recorded.PlanVerification...)
			}
		}
	}
	return workspace.AnalyzeRequestWithContext(ctx)
}

// executeTurn runs one turn under the identity captured by beginTurn.
//
// newTask is set only when the human confirmed starting a fresh task from the
// ambiguous-continuation picker; it skips archived-task matching for this turn
// without changing session or task ownership.
func (p *Program) executeTurn(text string, choice workspace.Workspace, seq int, newTask bool) {
	// A kept-ASK decision pins the turn even when a caller starts it without
	// an explicit per-turn choice. The lock is cleared at the turn boundary,
	// so it can never narrow a later turn.
	if !choice.Valid() {
		p.mu.Lock()
		choice = p.turnWorkspaceLock
		p.mu.Unlock()
	}
	// The submitted prompt names the session before anything else runs. The
	// label is derived locally, so it lands in the roster immediately and no
	// title request can compete with the turn or spend tokens.
	if sessionID := p.activeSessionID(); sessionID != 0 {
		p.setLocalSessionTitle(sessionID, text)
	}

	// Durable history is written before the disposable scratch copy, so a
	// prompt survives a closed session, a crash sweeper, or a full disk in the
	// project directory. The returned text comes from the scratch file when
	// one was written; it is sent directly in the request, never fetched by a
	// tool round-trip.
	text, historyRecorded := p.prepareTurnPrompt(text)

	// A proven or otherwise finished task owns no further continuation. Refuse
	// before routing so the finished task is neither archived nor replaced by
	// a duplicate objective.
	if current, ok := p.terminalTaskContinuation(text); ok {
		p.publish(UserSubmitted{Text: text, Seq: seq, At: time.Now(), HistoryRecorded: historyRecorded})
		p.publish(Notice{Text: terminalTaskNotice(current)})
		p.publishCritical(AssistantDone{Seq: seq})
		return
	}

	// The submitted prompt is the first event of the turn. Control-plane
	// decisions it triggers (an authority restore, a refusal) happen after it,
	// so the transcript reads in the order the user experienced.
	p.publish(UserSubmitted{Text: text, Seq: seq, At: time.Now(), HistoryRecorded: historyRecorded})

	// Resolve the live authority before routing. An explicit continuation is
	// owned by the open task and reaches this turn after the task layer
	// resolved it; a repeated objective was routed at submission so a BUILD
	// investigation could hand off to FUZZ before this boundary.
	activeAuthority := ""
	if choice.Valid() {
		activeAuthority = strings.ToLower(strings.TrimSpace(choice.String()))
	} else if p.workspace.Current != nil {
		activeAuthority = strings.ToLower(strings.TrimSpace(p.workspace.Current()))
	}

	// The completion contract is extracted from the user's own text before any
	// execution. It is the task's objective and the evidence boundary; the
	// model cannot add to or reinterpret it. A bare deictic follow-up resolves
	// against the previous user request when that request still owns the work,
	// so "this project" after a split request does not become a read-only
	// informational turn.
	intent := p.intentContractForText(text)
	requestIntent := intent

	// abortTurn ends a turn that never started execution: it reports the
	// reason and clears the cancellation handle. The durable task is left
	// exactly as it was, and the only cancellation path that can store a
	// terminal claim is cancelTurnNow, scoped to the active turn.
	abortTurn := func(notice string) {
		p.publish(Notice{Text: notice})
		p.publishCritical(AssistantDone{Seq: seq})
		p.mu.Lock()
		p.cancelTurn = nil
		p.turnCtx = nil
		p.mu.Unlock()
	}

	freshBoundary := p.newTaskBoundaryActive()
	var taskCurrent TaskResume
	taskOwned := false
	if !newTask {
		taskCurrent, _, taskOwned = p.taskContinuationFor(text, activeAuthority)
	}
	// A bare continuation of a task parked at a closed boundary does not
	// silently re-enter it: the boundary state would re-close the surface and
	// park the same review again. Name the explicit operator decision instead.
	if !taskOwned && !freshBoundary && !newTask && workspace.IsContinuation(text) {
		if parked, ok := p.parkedTask(); ok && deadlockedBoundary(parked) {
			id := shortTaskID(parked.ID)
			abortTurn("task " + id + " stopped at a closed boundary; run /task resume " + id +
				" to clear it and re-arm the work surface, or /new to start fresh")
			return
		}
		if resumable := p.deadlockedResumableBoundary(); len(resumable) == 1 {
			id := shortTaskID(resumable[0].ID)
			abortTurn("task " + id + " stopped at a closed boundary; run /task resume " + id +
				" to clear it and re-arm the work surface, or /new to start fresh")
			return
		}
	}
	if !taskOwned && !freshBoundary && !newTask {
		if matches := p.ambiguousResumeMatches(text, activeAuthority); len(matches) > 1 {
			if startsOwnActionObjective(intent) {
				// An action prompt that carries its own execution contract is a
				// complete objective. Old resumable tasks that happen to share
				// follow-up wording must not trap it in a repeated refusal loop;
				// they stay resumable and the user can still /task resume one.
				p.publish(Notice{Text: fmt.Sprintf(
					"detected %d resumable tasks matching this prompt; starting a new task (see /task list)",
					len(matches))})
			} else {
				// A bare continuation that several paused tasks could own has no
				// objective of its own. Starting a task from it produces a review
				// for a request that never named a target; the explicit choice is
				// the only truthful next step, and the picker lets the user choose
				// or start fresh without retyping the prompt.
				p.setAmbiguousPrompt(text)
				abortTurn(ambiguousResumeNoticeFor(matches))
				p.publishCritical(PickerOpened{
					Kind:  PickerAmbiguousTask,
					Title: fmt.Sprintf("%d resumable tasks match this prompt", len(matches)),
					Items: ambiguousTaskItems(matches),
				})
				return
			}
		}
	}
	if !taskOwned && !freshBoundary && !newTask {
		// Repeating a reviewed task's objective does not silently resume its
		// ledger. Name the decision so the new task is not mistaken for a
		// continuation of the reviewed one.
		if reviewed, ok := p.reviewedTaskCandidate(text, activeAuthority); ok {
			p.publish(Notice{Text: reviewedTaskNotice(reviewed)})
		}
	}
	if taskOwned && p.task.Current != nil {
		if _, active := p.task.Current(); !active {
			// Matching a persisted candidate is the activation event. Restore
			// it before authority reconciliation and Begin; startup itself
			// never binds it to this session.
			if p.task.ResumeTask == nil {
				taskOwned = false
			} else {
				projection := p.task.ResumeTask(taskCurrent.ID)
				if projection.Err != "" {
					abortTurn("task resume: " + projection.Err)
					return
				}
				current, ok := p.task.Current()
				if !ok {
					abortTurn("task resume did not attach the matching task")
					return
				}
				p.recordTaskBinding(taskCurrent.ID)
				taskCurrent = current
			}
		}
	}

	if taskOwned {
		p.clearParkedTask(taskCurrent.ID)
	}
	// A task-owned turn runs under the task's persisted authority contract,
	// not the ambient session default. A new session restores BUILD and a
	// resumed session restores whatever workspace it last held; neither is a
	// grant for an open task, and neither may narrow a grant the task already
	// holds. The workspace owner performs the move through the one switch
	// seam, so the live gate, the recorded role, and the model-visible
	// authority become the same fact before any provider call.
	//
	// An explicit per-turn choice is a human decision for this turn and wins:
	// the selector already moved the live workspace, and a human may narrow or
	// widen for the work in front of them. A pending handoff is also already
	// decided: its target is the authority this turn runs under, and Begin
	// widens the contract when it applies the approval. Restoring the task's
	// pre-approval role here would undo the human's decision.
	if taskOwned && !choice.Valid() && !handoffOwnsTurn(taskCurrent, activeAuthority) {
		switch {
		case p.workspace.RestoreTaskAuthority != nil:
			if err := p.workspace.RestoreTaskAuthority(); err != nil {
				p.publish(Notice{Text: "task authority: " + err.Error()})
				p.publishCritical(AssistantDone{Seq: seq})
				return
			}
			if p.workspace.Current != nil {
				activeAuthority = strings.ToLower(strings.TrimSpace(p.workspace.Current()))
			}
		case activeAuthority != "" && taskCurrent.Role != "" &&
			!strings.EqualFold(strings.TrimSpace(taskCurrent.Role), strings.TrimSpace(activeAuthority)):
			// No owner seam to restore through: refusing is the only truthful
			// option, because running would execute the task under an authority
			// its contract does not grant.
			p.publish(Notice{Text: "task authority: the task runs under " + taskCurrent.Role +
				" but no workspace owner can restore it"})
			p.publishCritical(AssistantDone{Seq: seq})
			return
		}
	}

	// The control plane validates the active authority before the model is asked.
	// A request the selected workspace cannot answer is refused unless this exact
	// turn carries the user's explicit choice from the authority selector.
	turn := TurnAuthority{}
	switch {
	case taskOwned && activeAuthority != "":
		// The task owns this turn. Continue under the authority already in
		// force; the persisted contract, not the prompt's READ-looking wording,
		// defines the work. The gate still admits every individual tool.
		turn = TurnAuthority{
			Active: strings.ToUpper(activeAuthority),
			Intent: taskIntentLabel(taskCurrent),
		}
	case choice.Valid():
		// The selector is the authority decision. Classification remains useful
		// task context, but it cannot veto or replace the user's chosen workspace;
		// tool admission still enforces that workspace's contract.
		turn = TurnAuthority{
			Active: choice.Label(),
			Intent: strings.ToUpper(string(workspace.Classify(text))),
		}
	case p.workspace.PrepareTurn != nil:
		turn = p.workspace.PrepareTurn(text)
	}
	if turn.Blocked {
		reason := turn.Reason
		if reason == "" {
			reason = "request refused by workspace authority"
		}
		p.publish(Notice{Text: reason})
		p.publishCritical(AssistantDone{Seq: seq})
		return
	}

	// The active authority is read from the route for a normal turn, or from
	// the live owner when the task already owned the continuation above. A role
	// change on the same objective is continuity, never a prediction.
	if activeAuthority == "" {
		activeAuthority = strings.ToLower(strings.TrimSpace(turn.Active))
	}
	if activeAuthority == "" && p.workspace.Current != nil {
		activeAuthority = strings.ToLower(strings.TrimSpace(p.workspace.Current()))
	}

	turnStarted := time.Now()
	ctx, cancel := context.WithCancel(context.Background())
	p.turnTerminal.Store(turnTerminalOpen)
	p.mu.Lock()
	p.cancelTurn = cancel
	p.turnCtx = ctx
	history := append([]agent.Message(nil), p.history...)
	// Capture the session this turn belongs to: a /new during the turn must
	// not let this turn's history or transcript leak into the new session.
	turnStore := p.store
	var turnSessID int64
	if p.session != nil {
		turnSessID = p.session.ID
	}
	p.mu.Unlock()

	// persistTo appends to the turn's own session, even if the live session
	// moved on while the turn was running.
	persistTo := func(msg agent.Message) {
		if turnStore == nil || turnSessID == 0 {
			return
		}
		stored, err := session.FromAgentMessage(msg)
		if err != nil || stored.Role == "" {
			return
		}
		if err := turnStore.Append(turnSessID, stored); err != nil {
			p.publish(Notice{Text: "could not save turn: " + err.Error()})
		}
	}

	facts := cognition.ProbeFacts(p.completionRoot)
	if len(p.workspaceDirtyPaths) > 0 {
		facts.DirtyPaths = append([]string(nil), p.workspaceDirtyPaths...)
	}

	// A persisted task is resumable, never mandatory. An explicit continuation
	// reuses the persisted contract and its pre-run target baseline; any other
	// prompt is a new intent and starts a new current-session task. The previous
	// task remains durable (detached, not deleted) and stays reachable through
	// /task list and /task resume. Relatedness — same repository, same files —
	// never implies continuation.
	//
	// A terminal task is never overwritten. It is archived through the same
	// Detach path before the new objective starts, so its objective, evidence,
	// proof, and timeline remain recoverable.
	var targetSnapshot *agent.TargetSnapshot
	priorChange := false
	priorStatus, priorReview, priorRole := "", "", ""
	if taskOwned && p.task.Current != nil {
		if current, ok := p.task.Current(); ok {
			priorStatus = current.Status
			priorReview = current.ReviewReason
			priorRole = current.Role
		}
	}
	if p.task.Current != nil {
		current, ok := p.task.Current()
		switch {
		case freshBoundary:
			if ok && p.task.Detach != nil {
				detached := p.task.Detach()
				if detached.Err != "" {
					abortTurn("task state was not recorded: " + detached.Err)
					return
				}
				if detached.ID != "" {
					p.publishTaskForTurn(seq, detached)
				}
				p.recordTaskBinding("")
			}
			p.recordTaskDecision("NEW_BOUNDARY")
		case !ok:
			p.recordTaskDecision("NEW_INTENT")
		case newTask:
			if p.task.Detach != nil {
				detached := p.task.Detach()
				if detached.Err != "" {
					abortTurn("task state was not recorded: " + detached.Err)
					return
				}
				if detached.ID != "" {
					p.publishTaskForTurn(seq, detached)
				}
				p.recordTaskBinding("")
			}
			p.recordTaskDecision("NEW_INTENT")
		case taskStatusTerminal(current.Status):
			if p.task.Detach != nil {
				detached := p.task.Detach()
				if detached.Err != "" {
					abortTurn("task state was not recorded: " + detached.Err)
					return
				}
				if detached.ID != "" {
					p.publishTaskForTurn(seq, detached)
				}
				p.recordTaskBinding("")
			}
			p.recordTaskDecision("NEW_INTENT")
		default:
			decision, continuing := taskTurnDecision(current, text, activeAuthority, intent)
			if continuing {
				p.recordTaskDecision(decision)
				if decision == "VERIFICATION_CONFLICT" && p.task.RecordVerificationConflict != nil {
					projection := p.task.RecordVerificationConflict(text)
					p.publishTaskForTurn(seq, projection)
					if projection.Err != "" {
						abortTurn("task verification conflict: " + projection.Err)
						return
					}
				}
				if !current.HasContract {
					abortTurn("an open task has no persisted completion contract; run /task cancel to abandon it, or start a new task with /task list to preserve it")
					return
				}
				intent = current.Contract
				// An approved widening transition that stated its own objective
				// runs that objective's contract. The persisted contract
				// describes the task it was working on before the approval;
				// running it here would shape a BUILD turn as the ASK
				// investigation the user just moved past, which is how a
				// mutation request reached a read-only tool surface.
				if approved, ok := handoffContract(current, requestIntent); ok {
					intent = approved
				}
				if decision == "PLAN_EDIT" && p.task.ReopenPlan != nil {
					projection := p.task.ReopenPlan()
					if projection.Err != "" {
						abortTurn("plan revision: " + projection.Err)
						return
					}
					p.publishTaskForTurn(seq, projection)
					if updated, ok := p.task.Current(); ok {
						current = updated
						if updated.HasContract {
							intent = updated.Contract
						}
					}
				}
				if reworkRequested(decision) && p.task.RecordRework != nil {
					// The previous change answered an earlier request. Record
					// the boundary before Begin and before the pre-run change
					// baseline is read, so this turn's projection and the
					// completion evaluator both see that a new change is now
					// required. The correction can also strengthen the
					// completion boundary with the behavior it named, so the
					// contract is re-read after the durable write. Authority is
					// untouched: the rework is a work boundary, not a grant.
					if projection := p.task.RecordRework(text); projection.Err != "" {
						abortTurn("task rework: " + projection.Err)
						return
					}
					if updated, ok := p.task.Current(); ok && updated.HasContract {
						intent = updated.Contract
					}
				}
				if current.Snapshot != nil {
					cloned := *current.Snapshot
					if p.completionRoot != "" {
						cloned.Root = p.completionRoot
					}
					targetSnapshot = &cloned
				}
				// Read the durable evidence boundary before Begin starts this
				// turn: a resumed verification-only run may prove the change a
				// prior run already observed.
				if p.task.HasCurrentChange != nil {
					priorChange = p.task.HasCurrentChange()
				}
			} else {
				// New intent: detach the durable task so it survives the
				// session boundary without owning the new intent, then
				// proceed with the fresh contract.
				if p.task.Detach != nil {
					detached := p.task.Detach()
					if detached.Err != "" {
						abortTurn("task state was not recorded: " + detached.Err)
						return
					}
					if detached.ID != "" {
						p.publishTaskForTurn(seq, detached)
					}
					p.recordTaskBinding("")
				}
				p.recordTaskDecision("NEW_INTENT")
			}
		}
	} else {
		if freshBoundary {
			p.recordTaskDecision("NEW_BOUNDARY")
		} else {
			p.recordTaskDecision("NEW_INTENT")
		}
	}

	// The completion contract's targets are captured before execution; the
	// snapshot is the pre-run state the evaluator compares against. A resumed
	// task keeps the baseline captured before its first run: recapturing an
	// already changed file would erase the change the contract must see. No
	// second repository index is built: the resolver is the symbols tool's own
	// index. Informational objectives are captured too: the shape needs to know
	// that a named path is absent before it can stop demanding its content.
	if targetSnapshot == nil && p.completionRoot != "" &&
		(intent.Kind == workspace.ObjectiveMutation || len(intent.Targets) > 0) {
		targetSnapshot = agent.CaptureTargetsContext(ctx, p.completionRoot, intent, p.completionResolver)
	}

	// The projection will withhold every capability and the evidence briefing
	// for a conversation. The seed must describe that same request: the
	// coding prompt and its tool schemas would overstate a greeting by the
	// entire stable prefix. The predicate runs on the final intent, because a
	// continuation replaces the user's text with the persisted contract above.
	conversationalTurn := false
	if p.task.Ephemeral != nil {
		conversationalTurn = p.task.Ephemeral(intent, activeAuthority, facts)
	}
	// An approved plan handoff is executable task work even when the task's
	// planning contract was informational. It must reach Begin so the plan
	// approval can convert that contract before any turn is judged.
	if taskOwned && p.task.Current != nil {
		if current, ok := p.task.Current(); ok &&
			strings.EqualFold(strings.TrimSpace(current.HandoffTo), workspace.Build.String()) &&
			strings.TrimSpace(current.PlanStatus) != "" &&
			strings.TrimSpace(current.PlanGoal) != "" {
			conversationalTurn = false
		}
	}

	// A turn is a task boundary: record (or resume) the durable task before
	// any provider call, so an interruption during this turn has something to
	// checkpoint. Bookkeeping only — it neither gates nor authorizes the turn.
	taskID := ""
	taskObjectiveState := ""
	if p.task.Begin != nil && !conversationalTurn {
		if !taskOwned {
			// The previous task is history. Until its replacement lands, the
			// sticky rail and the header's review badge must not keep claiming
			// an objective this session no longer owns.
			p.publishCritical(TaskCleared{Seq: seq})
		}
		projection := p.task.Begin(intent, targetSnapshot)
		taskID = projection.ID
		taskObjectiveState = projection.ObjectiveState
		p.publishTaskForTurn(seq, projection)
		if projection.Err != "" {
			abortTurn("task state was not recorded: " + projection.Err)
			return
		}
		p.recordTaskBinding(projection.ID)
		// The durable task owns the effective contract after Begin: a human
		// approved plan may have converted an informational planning contract
		// into an executable mutation contract.
		if p.task.Current != nil {
			if updated, ok := p.task.Current(); ok && updated.HasContract {
				intent = updated.Contract
			}
		}
		if !taskOwned {
			// A new task owns the session now; an older parked review must not
			// become the target of a later /retry.
			p.mu.Lock()
			p.lastParkedTaskID = ""
			p.mu.Unlock()
		}
		if freshBoundary {
			p.clearNewTaskBoundary(turnSessID)
		}
	}
	if targetSnapshot == nil && p.completionRoot != "" &&
		(intent.Kind == workspace.ObjectiveMutation || len(intent.Targets) > 0) {
		targetSnapshot = agent.CaptureTargetsContext(ctx, p.completionRoot, intent, p.completionResolver)
	}

	// The budget is granted at the turn boundary, before any execution. The
	// spawner shares this instance through the host's holder, so the same
	// grant covers the root and every descendant. A new user turn is a new
	// grant; the task ledger still carries the cumulative consumption.
	var runBudget *budget.Budget
	if p.task.RunBudget != nil {
		runBudget = p.task.RunBudget()
		if runBudget != nil {
			p.loop.SetBudget(runBudget)
		}
	}

	// A turn that opened no task is ephemeral: it has no lifecycle transition
	// and no verified footer to claim.
	ephemeral := conversationalTurn && taskID == ""

	// The task shape and evidence state are the runtime's own model of what
	// this turn needs. They narrow the action surface and build a smaller
	// context view; they never authorize a call. The security boundary still
	// evaluates every tool that remains, and completion still evaluates
	// evidence the runtime observed. The shape is built after the fresh run
	// grant is installed so an exhausted prior turn cannot poison this one.
	authorityLabel := activeAuthority
	// The projector describes what this turn can actually observe. When the
	// persisted objective needs a higher authority, judging the turn against
	// requirements the authority can never satisfy would turn a legitimate
	// investigation/answer phase into a false evidence gap. The persisted
	// contract is unchanged; only the projection is narrowed.
	shapeIntent, phaseDeferred := intent, false
	parsedAuthority, authorityErr := workspace.Parse(authorityLabel)
	if authorityErr == nil {
		if phase, deferred := workspace.PhaseContract(intent, parsedAuthority); deferred {
			shapeIntent, phaseDeferred = phase, true
		}
	}
	// Capability preflight, before any model turn. Authority is a permission,
	// not a promise: a BUILD turn whose objective needs a repository change or
	// a command must be refused here when the runtime cannot provide it.
	// Otherwise the model discovers the limit by proposing a call the task
	// surface withholds and then improvises prose, which spends a turn and
	// answers an execution request with a plan.
	//
	// The verdict is deterministic: the contract says what the objective needs,
	// and the constructed tool set says what this runtime can do. It is judged
	// against the shape phase, because a deferred objective legitimately needs
	// nothing beyond reading under the current authority.
	if authorityErr == nil {
		requiresMutation := false
		if parsedAuthority == workspace.Build && p.task.Current != nil {
			if current, ok := p.task.Current(); ok {
				switch strings.ToLower(strings.TrimSpace(current.PlanStatus)) {
				case "approved", "stale":
					requiresMutation = true
				}
			}
		}
		preflight := workspace.PreflightTurn(parsedAuthority, shapeIntent, p.loop.Tools(), requiresMutation)
		if !preflight.Ready() {
			reason := preflight.Reason()
			if p.task.Fail != nil {
				p.publishTaskForTurn(seq, p.task.Fail(agent.RunBlocked.String()+": "+reason))
			}
			abortTurn("BLOCKED — " + reason + ". No files were changed and no implementation was attempted.")
			return
		}
	}
	shape := cognition.BuildShape(shapeIntent, cognition.ShapeParams{
		Authority: authorityLabel,
		Intent:    turn.Intent,
		Phase:     phaseDeferred,
		Facts:     facts,
		Snapshot:  targetSnapshot,
		Budget:    cognition.BudgetShapeFrom(p.loop.Budget().Snapshot()),
	})
	var priorEvidence *cognition.EvidenceState
	if taskOwned && p.task.Evidence != nil {
		if evidence := p.task.Evidence(); evidence != nil {
			priorEvidence = evidence.Clone()
		}
	}
	// The compaction projection is a projection of authoritative state, never
	// a model summary. It reuses the same durable evidence the per-turn
	// projector observes and the same task orientation blocks the checkpoint
	// renders, so a compaction cannot change authority, objective, evidence,
	// or completion. Capturing completion at the turn boundary is correct: only
	// an authoritative runtime event may change it, and none happens mid-run.
	if p.task.Evidence != nil {
		evidence := p.task.Evidence()
		projector := cognition.NewProjector(shape, evidence, facts)
		projector.Options = cognition.ScheduleForModel(p.loop.Model())
		if p.verificationBoundaryTurns > 0 {
			projector.Options.VerificationTurns = p.verificationBoundaryTurns
		}
		projector.Advisor = p.experience.Advisor
		projector.TaskID = taskID
		p.loop.SetProjectionHook(projector.Project)
		p.loop.SetProjectionReportHook(p.task.RecordProjection)
		// The task checkpoint and completion state are captured at the turn
		// boundary because the task controller is not concurrent with the loop.
		// The evidence pointer is the one the projector updates in place during
		// this run, so a mid-turn compaction rebuilds its brief from the
		// observations already accepted instead of replaying their raw payloads.
		// A conversational turn carries no task state: rebuilding a greeting
		// from a paused objective would reintroduce the exact context the
		// runtime blocks withhold.
		var taskBlocks []string
		if !conversationalTurn && p.task.Context != nil {
			taskBlocks = p.task.Context()
		}
		baseline := cognition.CompactionProjection(shape, nil, taskObjectiveState, "", taskBlocks)
		if err := cognition.ValidateCompactionProjection(
			cognition.CompactionProjection(shape, evidence.Clone(), taskObjectiveState, "", taskBlocks), baseline); err != nil {
			p.loop.SetCompactionProjection(nil)
		} else {
			p.loop.SetCompactionProjection(func() (agent.ContextProjection, bool) {
				projection := cognition.CompactionProjection(shape, evidence.Clone(), taskObjectiveState, "", taskBlocks)
				if err := cognition.ValidateCompactionProjection(projection, baseline); err != nil {
					return agent.ContextProjection{}, false
				}
				return projection, true
			})
		}
	} else {
		// A program built without durable evidence keeps the pre-Phase-9
		// behaviour exactly for projection, but compaction still reconstructs
		// from the runtime's own task shape and authority rather than a model
		// summary.
		p.loop.SetProjectionHook(nil)
		p.loop.SetProjectionReportHook(nil)
		projection := cognition.CompactionProjection(shape, nil, taskObjectiveState, "", nil)
		p.loop.SetCompactionProjection(func() (agent.ContextProjection, bool) {
			return projection, projection.Objective != "" && projection.Authority != ""
		})
	}
	defer p.loop.SetCompactionProjection(nil)

	// "@" references are resolved once, at the turn boundary, before the
	// message is persisted or sent. Text files become context; images become
	// real image blocks. The active model's declared modalities gate the
	// latter: a text-only model is told the reference was not attached rather
	// than being led to believe it saw the image.
	contextText, images, warnings := ResolveMentions(text, p.readMention, p.readMentionImage)
	if len(images) > 0 {
		model := p.loop.Model()
		if !model.SupportsImages() {
			for _, image := range images {
				warnings = append(warnings, fmt.Sprintf(
					"could not attach @%s: model %s does not accept image input",
					image.Path, ai.Ref(model.Provider, model.ID)))
			}
			images = nil
		}
	}
	user := agent.UserMessage{Text: text}
	for _, image := range images {
		user.Images = append(user.Images, image.Content)
	}
	persistTo(user)

	// The grounding belongs to this turn. It is cleared when runTurn returns,
	// so a later turn never inherits an objective it did not state.
	p.loop.SetGrounding(intent.Grounding)
	defer p.loop.SetGrounding(nil)
	// The conclusion vocabulary is derived from the shape phase, not from the
	// persisted objective: a mutation run under ASK is answering the
	// informational phase and must not record a defect verdict.
	p.loop.SetConclusionMode(contract.ConclusionModeFor(shapeIntent.Kind, shapeIntent.Objective))
	defer p.loop.SetConclusionMode("")
	provenanceOf := func() agent.EvidenceProvenance {
		if p.task.ProjectionProvenance != nil {
			return p.task.ProjectionProvenance()
		}
		return agent.EvidenceProvenance{}
	}
	limitsOf := func() agent.GroundingLimits {
		if p.task.LastProjection != nil {
			if report, ok := p.task.LastProjection(); ok {
				return agent.LimitsFromReport(report)
			}
		}
		return agent.GroundingLimits{}
	}
	p.loop.SetInformationalReviews(intent, provenanceOf, limitsOf)
	p.loop.SetEvidenceGap(func() string {
		if p.task.ProjectionReview != nil {
			return p.task.ProjectionReview()
		}
		return ""
	})
	p.loop.SetAnswerFinalizer(func(turns []agent.Turn, answer, gap string) agent.FinalizedAnswer {
		return agent.FinalizeAnswerWithLimits(intent, turns, answer, provenanceOf(), gap, limitsOf())
	})
	defer p.loop.ClearInformationalReviews()
	defer p.loop.SetEvidenceGap(nil)
	defer p.loop.SetAnswerFinalizer(nil)

	if len(history) > 0 {
		history, _ = p.loop.CompactHistoryToolResults(history)
	}
	request := append(append([]agent.Message(nil), history...), user)

	// Reasoning is selected from the work, not the role. The policy is
	// installed for this run and consulted before every provider request, so a
	// depleting budget, growing context, or newly recorded evidence reaches the
	// next request rather than waiting for the next user turn. A role handoff
	// changes the model under the same policy, so the next request remaps the
	// demand onto that model's ladder.
	p.applyReasoning(intent, text, request)
	defer p.loop.SetReasoningPolicy(nil)

	// Progress is forwarded live so a slow tool is visible while it runs.
	// The loop's hook is installed for the duration of the turn rather than
	// at construction, because the program is the only thing that can turn
	// it into UI events.
	//
	// Answer deltas are buffered as a provisional candidate. The reducer keeps
	// them out of the transcript and the answer contract until Run publishes
	// the commit or withdrawal decision; the telemetry line reports the
	// review. Loop.drain sanitizes each delta before this hook, so the buffered
	// candidate observes the same runtime-state boundary as the settled answer.
	p.loop.SetTextDeltaHook(func(delta string) {
		for _, chunk := range splitAssistantChunks(delta) {
			p.publishOK(AssistantDelta{Text: chunk, At: time.Now(), Seq: seq})
		}
	})
	defer p.loop.SetTextDeltaHook(nil)
	var liveThinking strings.Builder
	// A stream with tool calls is investigation narration, not an answer. The
	// buffered candidate is discarded before the tool card opens so the two
	// never read as competing output.
	p.loop.SetAssistantMessageHook(func(message ai.AssistantMessage) {
		if len(message.ToolCalls()) > 0 {
			p.publishCritical(AssistantReconcile{Answer: agent.AnswerNarration, At: time.Now(), Seq: seq})
		}
	})
	defer p.loop.SetAssistantMessageHook(nil)
	// Reasoning is its own channel, so the transcript can represent it as a
	// collapsed block. It is published live for the same reason text is: a
	// long trace must be observable while it is happening, not reconstructed
	// from the completed message after the fact.
	p.loop.SetThinkingDeltaHook(func(delta string) {
		if delta == "" {
			return
		}
		for _, chunk := range splitAssistantChunks(delta) {
			if p.publishOK(ReasoningDelta{Text: chunk, At: time.Now(), Seq: seq}) {
				liveThinking.WriteString(chunk)
			}
		}
	})
	// The provider hook is the only truthful source for a slow or failed
	// transport. It reports each attempt and backoff before the loop sleeps, so
	// a 429 never masquerades as workspace preparation. It is published as a
	// state correction: a dropped wait event leaves the bar with no truthful
	// label for as long as the provider stays silent.
	p.loop.SetProviderActivityHook(func(activity agent.ProviderActivity) {
		message := ""
		if activity.Err != nil {
			message = sanitizeInline(activity.Err.Error())
		}
		p.publishCritical(ProviderStatusEvent{
			Phase: string(activity.Phase), Attempt: activity.Attempt,
			Attempts: activity.Attempts, Delay: activity.Delay,
			Status: activity.Status, Message: message, At: time.Now(), Seq: seq,
		})
	})
	defer p.loop.SetProviderActivityHook(nil)

	// The progress hook carries every transcript-visible call, including a
	// reused or refused one that never reached execution. This ledger tracks
	// what the live channel actually published, so the post-run pass can
	// publish anything a dropped event left behind. Without it the live
	// transcript would hide exactly the failures the user most needs to see.
	type publishedTool struct{ started, finished bool }
	var (
		publishedMu sync.Mutex
		published   = map[string]publishedTool{}
	)
	recordTool := func(id string, started, finished bool) {
		publishedMu.Lock()
		state := published[id]
		state.started = state.started || started
		state.finished = state.finished || finished
		published[id] = state
		publishedMu.Unlock()
	}
	p.loop.SetToolProgressHook(func(progress agent.ToolProgress) {
		if progress.ToolName == "recall" {
			// Recall retrieves internal archive ids. A miss is
			// suppressed from the transcript in agent.TranscriptTurn, so a live
			// card would leave an orphan spinner or expose archive internals;
			// successful hits are published by the settled turn pass instead.
			return
		}
		switch progress.Stage() {
		case agent.ProgressFinished:
			txPreview, displayText := extractTxPreview(progress.Result.Details, progress.Result.Text)
			text, truncated := TruncateForDisplay(displayText, toolOutputLimit)
			path, operation, diff := MutationMetadata(progress.Result.Details)
			ok := p.publishOK(ToolFinished{
				ID:        progress.CallID,
				Text:      text,
				Summary:   CompactResultSummary(displayText, progress.Result.IsError),
				Diff:      diff,
				Path:      path,
				Operation: operation,
				IsError:   progress.Result.IsError,
				Truncated: truncated,
				Chart:     chartInput(progress.Result.Details),
				Browser:   BrowserEvidenceFrom(progress.ToolName, progress.Result.Details),
				TxPreview: txPreview,
				At:        time.Now(),
				Seq:       seq,
			})
			recordTool(progress.CallID, false, ok)
			// A todo mutation is a meaningful task boundary: checkpoint it so
			// an interruption afterwards recovers the real progress. The todo
			// tool owns the list; the task layer only records its snapshot.
			if progress.ToolName == "todo" {
				p.syncTaskForTurn(seq)
			}
		case agent.ProgressStarted:
			// The announcement carries the call's arguments but no outcome
			// yet, so the block opens with what the call will do rather
			// than a blank name.
			ok := p.publishOK(ToolStarted{
				ID:         progress.CallID,
				Name:       progress.ToolName,
				Summary:    ToolSummaryForCall(progress.ToolName, progress.Args),
				Invocation: ToolInvocationForCall(progress.ToolName, progress.Args),
				At:         time.Now(),
				Seq:        seq,
			})
			recordTool(progress.CallID, ok, false)
		default:
			p.publishOK(ToolPreview{
				ID:      progress.CallID,
				Summary: oneLine(progress.Result.Text),
				Seq:     seq,
			})
		}
	})

	// "@" references are attached to the request as real context, not left as
	// a UI decoration: the prompt's tokens resolve against the workspace here,
	// once, so the model reasons over the actual bytes. The context is set
	// every turn — including to nil — so a prompt with no reference never
	// inherits the previous turn's files. A reference that cannot be read warns
	// in the transcript rather than sending nothing.
	for _, warning := range warnings {
		p.publish(Notice{Text: warning})
	}
	// Context is reconstructed, not replayed: the mention context plus the
	// deterministic task orientation. Both are set every turn — including to
	// nil — so a prompt never inherits the previous turn's context.
	//
	// They travel as the request's runtime suffix, never as system blocks. The
	// system prompt precedes the conversation on every wire protocol, so a
	// briefing that changes per turn placed there would invalidate the cached
	// conversation on every request; as the final message it costs only its own
	// bytes.
	//
	// Task continuity is orientation for continuing this task's work. A
	// conversational turn has no task work, so a paused task's unresolved
	// objective must not ride along: a small model reads the briefing as the
	// current request and answers the old objective instead of the user's
	// message. /task resume binds the task again, which makes taskOwned true.
	blocks := systemContextBlocks(contextText)
	if !conversationalTurn && p.task.Context != nil {
		if taskContext := p.task.Context(); len(taskContext) > 0 {
			blocks = append(blocks, prompt.TaskContinuityBlock(taskContext))
		}
	}
	// A standing human proposal decision rides the same reconstructed context
	// with control-plane provenance. proposalFor drops a decision its request
	// no longer matches, so an unrelated turn cannot inherit it — and a turn
	// with no standing decision sets no block, exactly as before.
	if block := proposalSystemBlock(p.proposalFor(text)); block != "" {
		blocks = append(blocks, block)
	}
	// Recency steering for relationship questions: the same guidance is in
	// the system prompt, but a weak model following a long transcript needs it
	// at the tail where the next request actually attends. The shape owns
	// whether this is a relationship turn; a conversational request must never
	// receive a leading structural hint beside the no-tools chat prompt.
	if !conversationalTurn && shape.NeedsRelationshipNavigation {
		if hint := prompt.InvestigationHint(text); hint != "" {
			blocks = append(blocks, hint)
		}
	}
	p.loop.SetRuntimeContext(blocks)

	// The recovery seam is bound at the turn boundary, to the session this
	// turn belongs to. A /new during the turn cannot retarget it, and the
	// checkpoint published at the end lands in the right timeline.
	p.installRecoveryJournal(turnSessID, taskID)

	// Live statusline seeding: the provider only reports measured usage at
	// turn completion, so without a provisional the upload count and the
	// context budget would sit stale for the whole streaming phase and jump
	// only when the turn ends. The seed counts the stable system prefix and the
	// offered tools of the last projection beside the messages; the
	// constructed tool set is not a request, because the projection narrows
	// it. Seeding the cumulative input estimate now makes ↑ visible while
	// Responding; the in-flight output estimate folds in through
	// liveSessionOut/livePercent on every AssistantDelta (see
	// session_bar.go), so ↓ and % grow incrementally without an extra event
	// per chunk — which is what keeps high-frequency streams flicker-free.
	// Measured totals correct the estimate at each turn boundary below.
	seedSystem, seedTools := p.loop.SystemBlocks(), p.estimatedTools()
	if conversationalTurn {
		seedSystem, seedTools = prompt.ChatBlocks(), nil
	}
	estimatedInput := estimateTurnInput(request, blocks, seedSystem, seedTools)
	var turnBaselineIn, turnBaselineOut int
	var turnSessionStart time.Time
	p.mu.Lock()
	if p.sessionStart.IsZero() {
		p.sessionStart = time.Now()
	}
	turnBaselineIn, turnBaselineOut = p.sessionIn, p.sessionOut
	turnSessionStart = p.sessionStart
	p.mu.Unlock()
	if estimatedInput > 0 {
		// The token counters seed a provisional estimate, but the spend stays
		// on the last measured total: a dollar figure derived from a heuristic
		// would carry decimal places it did not earn.
		p.publish(SessionMetricsUpdated{
			Input:   turnBaselineIn + estimatedInput,
			Output:  turnBaselineOut,
			Elapsed: time.Since(turnSessionStart),
		})
	}
	// Intermediate measured totals: a tool loop runs several provider calls
	// inside one Run, and waiting for the final accumulate would leave the
	// statusline stale between tool executions. Reporting each turn's
	// measured usage as it completes keeps ↑/↓/% moving while tools run.
	// The closure only publishes absolute cumulative totals for State; the
	// Program counters still accumulate once at the end, so nothing is
	// double-counted.
	var seenIn, seenOut int
	p.loop.SetTurnHook(func(turn agent.Turn) {
		// The loop classified the turn before reporting it. Only a terminal
		// review refusal may leave a labelled draft: a candidate superseded by
		// a correction is internal and must not become a visible artifact, and
		// prose that continued into a tool call is narration. The renderer
		// projects the disposition; it never infers one.
		switch turn.Answer {
		case agent.AnswerRejected:
			rejected, _ := turn.RejectedAnswer()
			p.publishCritical(AssistantReconcile{
				Text:   rejected.Text,
				Answer: agent.AnswerRejected,
				Reason: turn.AnswerReview,
				At:     time.Now(), Seq: seq,
			})
		case agent.AnswerSuperseded:
			// A bounded correction replaces this candidate internally. The
			// event discards the buffered candidate; the text is audit lineage
			// on the turn, never a transcript artifact.
			p.publishCritical(AssistantReconcile{
				Answer: agent.AnswerSuperseded, At: time.Now(), Seq: seq,
			})
		case agent.AnswerNarration:
			p.publishCritical(AssistantReconcile{Answer: agent.AnswerNarration, At: time.Now(), Seq: seq})
		}
		seenIn += turn.Assistant.Usage.Input
		seenOut += turn.Assistant.Usage.Output
		if seenIn == 0 && seenOut == 0 && turn.Assistant.Usage.Total == 0 {
			return
		}
		p.publishSessionMetrics(turnBaselineIn+seenIn, turnBaselineOut+seenOut, time.Since(turnSessionStart))
		if turn.Assistant.Usage.Total > 0 {
			p.publish(ContextUpdated{Used: turn.Assistant.Usage.Total, Window: p.windowTokens()})
		}
	})

	agentTxStatus := ""
	if p.onAgentTxRunStart != nil {
		agentTxStatus = p.onAgentTxRunStart(intent, activeAuthority)
		p.publish(AgentTxRunSelected{Status: agentTxStatus})
	}

	turns, err := p.loop.Run(ctx, request)
	// The run published its edit checkpoint, if any. Clearing the journal
	// keeps a later code path from capturing under this turn's scope.
	p.loop.SetJournal(nil)

	// Record what this run consumed before any lifecycle transition persists
	// it. The ledger is cumulative across resumes; the run grant itself is
	// never reused for another turn.
	if !ephemeral && runBudget != nil && p.task.RecordBudget != nil {
		p.task.RecordBudget(runBudget.Snapshot())
	}

	if p.usage != nil {
		p.usage.Add(turns)
	}
	// Persist the measured ledger for this run, not the cumulative process
	// log. A resumed session adds a new run's tokens; an unmeasured run leaves
	// the row as "not measured" rather than a fabricated zero.
	if p.store != nil && turnSessID != 0 {
		if measured := session.MeasuredUsage(turns); measured.Known() ||
			measured.Input > 0 || measured.Output > 0 ||
			measured.CacheRead > 0 || measured.CacheWrite > 0 {
			if err := p.store.AddUsage(turnSessID, measured); err != nil {
				p.publish(Notice{Text: "session usage: " + err.Error()})
			}
		}
	}
	// Progressive disclosure reads the live session's own accumulation, not
	// the lifetime /usage ledger: a cleared or resumed session starts clean.
	p.accumulateSessionMetrics(turns)
	// A provisional estimate must never survive as measured when the
	// provider reported nothing: unknown stays absent rather than rendering
	// a fabricated upload. When the measured totals did not move past the
	// baseline, revert the State to the baseline so the estimate does not
	// linger after the turn.
	if estimatedInput > 0 {
		p.mu.Lock()
		finalIn, finalOut := p.sessionIn, p.sessionOut
		p.mu.Unlock()
		if finalIn == turnBaselineIn && finalOut == turnBaselineOut {
			p.publishSessionMetrics(turnBaselineIn, turnBaselineOut, time.Since(turnSessionStart))
		}
	}

	// The run's own error is announced at the end of the turn, after its tool
	// outcomes and text have reached the transcript. Publishing it here made a
	// terminal verdict appear before the refused proposals that produced it, so
	// the transcript looked as though work continued after the task closed.
	loopErr := err
	reviewNotice := ""

	// A loop that stops at the wall-clock bound returns nil; the deadline is
	// still authoritative. Represent it as the resource stop it is, so the
	// task is paused unless already-complete evidence can justify completion.
	if err == nil {
		if deadline := p.loop.Deadline(); !deadline.IsZero() && !time.Now().Before(deadline) {
			err = context.DeadlineExceeded
		}
	}
	// Record the task outcome at the turn boundary from runtime evidence, not
	// from the model's stop alone. A clean finish is not proof that a requested
	// change happened, that it happened to the named target, or that the
	// verification covered it; a failure is not erased by a plausible closing
	// sentence.
	evidenceReview := ""
	if p.task.ProjectionReview != nil {
		evidenceReview = p.task.ProjectionReview()
	}
	provenance := agent.EvidenceProvenance{}
	if p.task.ProjectionProvenance != nil {
		provenance = p.task.ProjectionProvenance()
	}
	// The host's edit journal captured the run's workspace diff before and
	// after the mutating batch. It is the only evidence that can attribute a
	// shell mutation whose command text does not name the resulting paths.
	mutations := p.loop.LastMutation()
	mutations.TaskID = taskID
	mutations.ObjectiveID = taskID
	limit := projectionLimit{}
	// The terminal conclusion travels with the projection that produced it.
	// It is read here, before the task transition, so the durable review and
	// the user-visible explanation are the same decision. A stale report from
	// an earlier run is ignored: only a terminal projection owns a conclusion.
	var conclusion *agent.RunConclusion
	stageBlocked := false
	if p.task.LastProjection != nil {
		if report, ok := p.task.LastProjection(); ok {
			limit.Unresolved = report.Unresolved
			limit.Facets = report.UnresolvedFacets
			limit.Verification = report.VerificationLimited
			stageBlocked = report.Terminal && report.Stage == string(cognition.StageBlocked)
			if report.Terminal && report.Conclusion != nil {
				cloned := *report.Conclusion
				conclusion = &cloned
			}
		}
	}
	if stageBlocked && conclusion != nil {
		if pending := p.agentTxPendingSnapshot(); pending != nil {
			conclusion.Summary = withPendingTxResolution(conclusion.Summary, pending.TxID)
		}
	}
	var action = taskActionNone
	var reason string
	var reviewIssues []contract.GroundingIssue
	// proof is what the work established, independent of the verdict. A review
	// can mean "work unresolved" or "verified work, no publishable answer"; the
	// footer and the durable task must not collapse those.
	var proof agent.Proof
	if !ephemeral {
		out := classifyTaskOutcomeWithSourceSyntax(err, turns, intent, targetSnapshot, p.completionResolver, evidenceReview, priorChange, provenance, mutations, activeAuthority, limit, p.sourceSyntax)
		action, reason, reviewIssues, proof = out.Action, out.Reason, out.Issues, out.Proof
	}
	// The turn boundary is also the evidence boundary. The loop projects
	// before each request, but a run that stopped on a deadline, a turn limit,
	// or its final answer may have an unobserved last turn. Folding it here
	// keeps the checkpoint truthful without a second observation store.
	if !ephemeral && p.task.ObserveTurns != nil {
		p.task.ObserveTurns(turns)
	}
	// The journal diff is the durable counterpart of a shell mutation whose
	// command text names no paths. It is recorded at the mutating batch's run
	// position so a later check remains ordered after the change.
	if !ephemeral && p.task.ObserveJournal != nil && mutations.Captured {
		position := agent.MutationTurnPosition(turns, mutations.Turn)
		if mutations.HasOutcomeIndex {
			// The journal covers the first mutating call; its absolute run
			// position (1-based in the evidence log) keeps a baseline that
			// preceded it ahead of the change even after context compaction.
			position = mutations.OutcomeIndex + 1
		}
		p.task.ObserveJournal(mutations, position)
	}
	// Artifacts are captured on the tool goroutine during the run. Project
	// them at this boundary, where task state has one writer, so a FUZZ finding
	// is durable before the next BUILD turn can consume it.
	if !ephemeral && p.task.RecordArtifacts != nil {
		if err := p.task.RecordArtifacts(); err != nil {
			p.publish(Notice{Text: "task artifact: " + err.Error()})
		}
	}
	if !ephemeral && p.beforeTaskTransition != nil {
		p.beforeTaskTransition()
	}
	// Cancellation can land after Run returned but while post-run evidence is
	// still being read. The handle stays installed until the transition, so
	// ctx.Err is observable here. The atomic claim below is the linearization
	// point: the ctx check is only a fast path for a cancel whose callback has
	// not run yet.
	if ctx.Err() != nil {
		p.turnTerminal.CompareAndSwap(turnTerminalOpen, turnTerminalCancelled)
	}
	if action == taskActionReview && p.turnTerminal.Load() == turnTerminalCancelled {
		// Cancellation is an interruption, not a review verdict. Both are
		// non-terminal, but the human's stop is the more truthful transition.
		action, reason = taskActionPause, "interrupted"
	}
	if action == taskActionPhaseComplete && p.turnTerminal.Load() == turnTerminalCancelled {
		// A phase that completed just before the cancellation still belongs to
		// an interrupted task. Pause rather than leave it looking active.
		action, reason = taskActionPause, "interrupted"
	}
	if action == taskActionComplete || action == taskActionCompleteLimited {
		if !p.turnTerminal.CompareAndSwap(turnTerminalOpen, turnTerminalCompleted) {
			action, reason = taskActionPause, "interrupted"
		}
	}

	// The turn has made its terminal transition. Keeping the handle installed
	// until now is what lets a cancel during post-run evidence reach ctx.Err.
	// A session switch during the turn leaves the new session's history alone:
	// this turn belongs to the session it started in, and its transcript was
	// already persisted to that session above.
	p.mu.Lock()
	p.cancelTurn = nil
	p.turnCtx = nil
	var liveSessID int64
	if p.session != nil {
		liveSessID = p.session.ID
	}
	if liveSessID == turnSessID {
		// Rebase from the conversation the loop actually held: appending to the
		// pre-run request would reintroduce anything a compaction just removed.
		if history := p.loop.Context(); len(history) > 0 {
			p.history = history
		} else {
			p.history = rebase(request, turns)
		}
	}
	p.mu.Unlock()

	// The budget display is fed from the provider's own accounting, not an
	// estimate: a wrong percentage here misleads more than it helps.
	for _, turn := range turns {
		if used := turn.Assistant.Usage.Total; used > 0 {
			p.publish(ContextUpdated{Used: used, Window: p.windowTokens()})
		}
	}

	// Assistant text must reach the transcript exactly once. The live deltas
	// are a buffered candidate; the committed value is settled below, after
	// every turn's tool cards have been published in order. This is the
	// authoritative transfer: a delta dropped under backpressure, a rewrite
	// by the answer finalizer, or a non-streaming transport all converge on
	// the same single assistant block.
	//
	// Reasoning omitted by a non-streaming transport is revealed before the
	// answer, which is the order providers produce it.
	//
	// Text and outcomes publish per completed turn, never all text first and
	// all outcomes last. The live progress hook normally publishes every
	// visible outcome; this pass is the fallback for one that did not, and it
	// must land inside its own turn rather than after a later answer.
	streamedThinking := liveThinking.String()
	consumedThinking := 0
	committedAnswer := ""
	rejectedReason := ""
	rejectedText := ""
	for _, rawTurn := range turns {
		if rawTurn.Answer == agent.AnswerRejected {
			// A terminal refusal is not conversation and has no tool outcome.
			// Its one accountable artifact is published after this loop from
			// the control plane's reason, never from the raw prose.
			if rejectedReason == "" {
				rejectedReason = strings.TrimSpace(rawTurn.AnswerReview)
			}
			if artifact, ok := rawTurn.RejectedAnswer(); ok {
				rejectedText = artifact.Text
			}
			continue
		}
		turn := agent.TranscriptTurn(rawTurn)
		if len(turn.Assistant.Content) == 0 && len(turn.Results) == 0 {
			// The turn contained only answer-required control refusals. It
			// produced no action and no visible text, so it has no transcript
			// record.
			continue
		}
		if thinking := turn.Assistant.ThinkingText(); thinking != "" {
			rest := thinking
			if consumedThinking < len(streamedThinking) {
				skip := commonPrefixLen(thinking, streamedThinking[consumedThinking:])
				rest = thinking[skip:]
				consumedThinking += skip
			}
			for _, chunk := range splitAssistantChunks(rest) {
				p.publish(ReasoningDelta{Text: chunk, At: time.Now(), Seq: seq})
			}
		}
		if rawTurn.Answer == agent.AnswerCommitted {
			committedAnswer = turn.Assistant.Text()
		}
		// A call that never reached execution (denied authority, grounding
		// refusal, invalid arguments, budget stop) still produced a real
		// outcome. Publish its block now so the live view shows what failed
		// and the persisted result has a matching transcript card.
		for _, outcome := range turn.Results {
			publishedMu.Lock()
			state := published[outcome.CallID]
			publishedMu.Unlock()
			if state.started && state.finished {
				continue
			}
			if !state.started {
				p.publish(ToolStarted{
					ID:         outcome.CallID,
					Name:       outcome.ToolName,
					Summary:    ToolSummaryForCall(outcome.ToolName, outcome.Args),
					Invocation: ToolInvocationForCall(outcome.ToolName, outcome.Args),
					At:         time.Now(),
					Seq:        seq,
				})
			}
			if !state.finished || !state.started {
				txPreview, displayText := extractTxPreview(outcome.Result.Details, outcome.Result.Text)
				text, truncated := TruncateForDisplay(displayText, toolOutputLimit)
				path, operation, diff := MutationMetadata(outcome.Result.Details)
				summary := CompactResultSummary(displayText, outcome.Result.IsError)
				switch {
				case outcome.Guarded():
					summary = guardedToolSummary(outcome.Authorization.Authority)
				case outcome.Declined():
					summary = "declined · approval withheld"
				}
				p.publish(ToolFinished{
					ID:        outcome.CallID,
					Text:      text,
					Summary:   summary,
					Diff:      diff,
					Path:      path,
					Operation: operation,
					IsError:   outcome.Result.IsError,
					Guarded:   outcome.Guarded(),
					Declined:  outcome.Declined(),
					Truncated: truncated,
					Chart:     chartInput(outcome.Result.Details),
					Browser:   BrowserEvidenceFrom(outcome.ToolName, outcome.Result.Details),
					TxPreview: txPreview,
					At:        time.Now(),
					Seq:       seq,
				})
			}
		}
		// Every conversational turn persists its assistant plus all of its
		// results, in the same order as the plain path: dropping non-final
		// results would lose the evidence the transcript replays, and
		// persisting is the program's job here (the loop's turn hook only
		// publishes live metrics in UI mode — transcript text is settled by
		// the reconcile event below). A turn that produced only reasoning
		// has no replayable form, so it is displayed but never stored as
		// conversation. They land in the turn's own session, never in a
		// session created mid-turn.
		if !turn.Conversational() {
			continue
		}
		persistTo(agent.AssistantMessage{Message: turn.Assistant})
		for _, outcome := range turn.Results {
			persistTo(agent.ToolResultMessage{
				ToolCallID: outcome.CallID,
				ToolName:   outcome.ToolName,
				Content:    ai.TextBlocks(outcome.Result.Text),
				IsError:    outcome.Result.IsError,
			})
		}
	}
	// The answer disposition is the publication transaction's own record. A
	// committed turn settles the buffered candidate with its exact text; a
	// terminal refusal keeps that one candidate as a labelled display-only
	// draft with the control plane's reason. A run with neither (failure,
	// cancellation, budget stop, narration only) discards the candidate without
	// a review label: no transaction refused an answer, and the terminal footer
	// names the actual outcome.
	switch {
	case committedAnswer != "":
		p.publishCritical(AssistantReconcile{
			Text: committedAnswer, Answer: agent.AnswerCommitted,
			At: time.Now(), Seq: seq,
		})
	case rejectedReason != "":
		p.publishCritical(AssistantReconcile{
			Text: rejectedText, Answer: agent.AnswerRejected, Reason: rejectedReason,
			At: time.Now(), Seq: seq,
		})
	default:
		p.publishCritical(AssistantReconcile{
			Answer: agent.AnswerNarration,
			At:     time.Now(), Seq: seq,
		})
	}
	// The durable task transition lands after the turn's answer text, so the
	// user reads the model's own words before the verdict that judges them.
	// Publishing it earlier let the task status flip to needs_review while the
	// answer was still streaming visibly, or land a review verdict with no
	// answer on screen yet — two views of one turn disagreeing at the same
	// moment. The terminal footer below remains the last content either way.
	observedOutcome := experienceOutcome(action)
	switch action {
	case taskActionComplete, taskActionCompleteLimited:
		answered := false
		if len(turns) > 0 {
			// Answer evidence follows the publication decision, not raw model
			// prose. A rejected or superseded candidate is not an answer the
			// durable task may record, even if the turn still carries its text
			// for audit.
			answered = strings.TrimSpace(turns[len(turns)-1].AnswerText()) != ""
		}
		evidence := CompletionEvidence{Complete: true, Answered: answered}
		if action == taskActionCompleteLimited {
			evidence.VerificationLimitation = reason
		}
		var projection TaskProjection
		switch {
		case p.task.CompleteWithEvidence != nil:
			projection = p.task.CompleteWithEvidence(evidence)
		case p.task.Complete != nil:
			projection = p.task.Complete()
		}
		// A completion that could not be durably committed is never published
		// as COMPLETED, whatever the in-memory status says. The task layer
		// rolls back on a failed persist; this guard is repeated here so a
		// host hook with different semantics cannot leak a false PROVEN.
		if projection.ID != "" && projection.Err != "" {
			observedOutcome = "needs_review"
			switch {
			case hasOpenTaskItems(projection) || p.task.NeedsReview == nil:
				// Work remains or no review seam is installed: the task stays
				// active with the recorded error, never falsely done. The turn
				// footer must not report a clean verification either: the
				// answer was accepted but the task boundary did not complete.
				if hasOpenTaskItems(projection) {
					reviewNotice = "completion is not proven: work remains in the task plan"
				}
				p.publishTaskForTurn(seq, projection)
			default:
				// The evaluator said complete but the durable task could not
				// prove or commit it. Review is the truthful non-terminal
				// transition, and the footer must carry the same verdict.
				reviewNotice = "completion evidence: " + projection.Err
				p.publishTaskForTurn(seq, p.task.NeedsReview(reviewNotice, nil))
			}
			projection = TaskProjection{}
		}
		if projection.ID != "" {
			p.publishTaskForTurn(seq, projection)
		}
	case taskActionPhaseComplete:
		// The turn completed the part of the objective the active authority
		// can perform, but the persisted task still needs a higher authority.
		// Checkpoint the phase evidence without changing the lifecycle: the
		// task stays RUNNING with the same identity and contract, and no
		// completion proof is recorded.
		p.syncTaskForTurn(seq)
	case taskActionReview:
		// A terminal or tool-less boundary can end with reasoning only: the
		// model had no action and produced no visible answer. The user still
		// needs a truthful outcome, so synthesize the runtime conclusion from
		// what the run observed instead of showing only a hard-stop footer.
		if conclusion == nil && strings.TrimSpace(committedAnswer) == "" &&
			strings.TrimSpace(rejectedReason) == "" {
			closure := agent.SurfaceClosure{}
			if p.loop != nil {
				closure = p.loop.LastSurfaceClosure()
			}
			synthesized := runtimeFinalizationConclusionWithClosure(
				reason, turns, proof, taskID, activeAuthority, closure)
			conclusion = &synthesized
		}
		if detail, blocked := agent.InteractionBlockedByEnvironment(reason, turns); blocked {
			// A missing browser runner is a resumable environment blocker, not a
			// failed interaction assertion. The interaction requirement stays
			// strict; the task records why it could not be observed.
			conclusion = &agent.RunConclusion{
				Status:  agent.ConclusionBlockedEnvironment,
				Reason:  agent.ConclusionEnvironmentBlocked,
				Summary: "The UI interaction check could not run because no browser runner is available: " + detail + ". Install a supported browser and resume the task.",
			}
		}
		if conclusion != nil {
			// Classify the pause once, at the durable boundary: the footer
			// card, the persisted conclusion, and the experience tag all
			// project this same 3-tuple.
			txID := ""
			if pending := p.agentTxPendingSnapshot(); pending != nil {
				txID = pending.TxID
			}
			handoff := pauseHandoffFor(conclusion, reason, turns, taskID, txID)
			conclusion.Pause = &handoff
		}
		if conclusion != nil && conclusion.Reason == agent.ConclusionToolSurfaceClosed {
			p.trace(surfaceClosureTraceEvent(taskID, turnSessID, *conclusion, reason))
		}
		p.publishReviewBoundary(seq, reason, reviewIssues, conclusion, proof)
		// A run that could not establish its verification and produced no
		// committed answer owes the user an outcome, not only a review footer.
		// The conclusion is runtime-authored and labelled; it is not a model
		// answer and never enters the conversation sent to the provider.
		if conclusion != nil && strings.TrimSpace(committedAnswer) == "" {
			p.publishCritical(ConclusionPublished{
				Conclusion: *conclusion, At: time.Now(), Seq: seq,
			})
		}
		reviewNotice = reviewDetail(reason, conclusion)
	case taskActionPause:
		if p.task.Pause != nil {
			p.publishTaskForTurn(seq, p.task.Pause(reason))
		}
	case taskActionFail:
		if p.task.Fail != nil {
			p.publishTaskForTurn(seq, p.task.Fail(reason))
		}
	}

	// P6: a non-blocking learning checkpoint. It appears only when the task
	// exercised consequential judgment, and it never waits for an answer: the
	// task has already reached its terminal transition.
	if action == taskActionComplete || action == taskActionCompleteLimited || action == taskActionReview {
		if p.autonomy.Learning != nil {
			if text, ok := p.autonomy.Learning(); ok {
				p.PublishNotice(text)
			}
		}
	}

	// The terminal transition has landed. Record the structured run outcome for
	// the optional experience layer. It is advisory only and cannot change the
	// transition that just committed, the task's proof, or the workspace.
	pauseCause := ""
	if action == taskActionReview || action == taskActionPause {
		// Tag the classified cause so telemetry can separate timing flakes from
		// contract gaps without parsing the prose reason.
		pauseCause = string(agent.ClassifyPause(conclusion, reason, turns))
	}
	if !ephemeral && p.experience.Observe != nil {
		report := agent.ProjectionReport{}
		if p.task.LastProjection != nil {
			if last, ok := p.task.LastProjection(); ok {
				report = last
			}
		}
		var evidence *cognition.EvidenceState
		if p.task.Evidence != nil {
			evidence = p.task.Evidence()
		}
		p.experience.Observe(ExperienceObservation{
			TaskID:            taskID,
			SessionID:         fmt.Sprintf("%d", turnSessID),
			Workspace:         activeAuthority,
			PriorWorkspace:    priorRole,
			Intent:            intent,
			Shape:             shape,
			Turns:             turns,
			Projection:        report,
			Evidence:          evidence,
			PriorEvidence:     priorEvidence,
			Outcome:           observedOutcome,
			Reason:            reason,
			PauseCause:        pauseCause,
			PriorStatus:       priorStatus,
			PriorReviewReason: priorReview,
			StartedAt:         turnStarted,
			FinishedAt:        time.Now(),
			Scope:             "project",
		})
	}
	// A Gym question is post-task: the turn has already committed its
	// verdict, so this surface never gates execution. It stays quiet when
	// another modal already owns the screen.
	if !ephemeral && p.autonomy.Gym != nil {
		if prompt := p.autonomy.Gym(); prompt != nil {
			p.publish(GymProposed{Prompt: *prompt})
		}
	}
	// A settled task is parked before the footer, never left as the active
	// binding for the next prompt. This is what keeps a review objective from
	// becoming the runtime directive of an unrelated follow-up. The archive is
	// the session's resumable set; /task resume or /retry attaches it again.
	p.parkSettledTask(action)
	// The terminal verdict is the single footer of the turn. The decision is
	// derived from the runtime's own action, never from the model's closing
	// sentence; a cancelled turn is closed by TurnCancelled in the same slot.
	pendingTx := p.refreshAgentTxPending()
	if loopErr != nil {
		// A cancelled turn is an interruption, not a failure: reporting
		// it as an error would read as though something broke. The single
		// semantic cancellation already reached the transcript through
		// TurnCancelled, so only real failures publish here.
		if errors.Is(loopErr, context.Canceled) {
			cancelled := TurnCancelled{Seq: seq, At: time.Now()}
			if pendingTx != nil {
				cancelled.PendingTx = pendingTx.Label()
				cancelled.PendingTxID = pendingTx.TxID
				cancelled.PendingTxIDs = pendingTx.IDs()
				cancelled.PendingTxForeign = pendingTx.Foreign
			}
			p.publishCritical(cancelled)
		} else if reviewNotice == "" {
			// A review verdict already carries the reason in the single
			// terminal footer; publishing the error above it would state the
			// same failure twice.
			p.publish(Notice{Text: "error: " + loopErr.Error()})
		}
	}
	footer := turnFooterForOutcomeWithTask(action, reason, reviewNotice, loopErr, turns, activeAuthority, proof, taskID)
	if footer != nil && footer.Kind == FooterReview {
		footer.Resolution = turnResolution(proof, conclusion, turns)
		if conclusion != nil && conclusion.Pause != nil {
			footer.PauseHandoff = *conclusion.Pause
		} else {
			// A pause or failure has no durable conclusion; classify the same
			// 3-tuple for the card so no review footer is missing its handoff.
			txID := ""
			if pendingTx != nil {
				txID = pendingTx.TxID
			}
			footer.PauseHandoff = pauseHandoffFor(conclusion, reason, turns, taskID, txID)
		}
	} else if footer != nil && action == taskActionCompleteLimited {
		footer.Resolution = string(agent.ResolutionPartialWithGaps)
	} else if footer != nil && action == taskActionComplete {
		footer.Resolution = string(agent.ResolutionResolved)
	}
	if footer != nil && pendingTx != nil {
		footer.PendingTx = pendingTx.Label()
		footer.PendingTxID = pendingTx.TxID
		footer.PendingTxIDs = pendingTx.IDs()
		footer.PendingTxForeign = pendingTx.Foreign
	} else if footer != nil && strings.TrimSpace(agentTxStatus) != "" {
		footer.AgentTx = agentTxStatus
	}
	if footer != nil && footer.Kind == FooterReview && stageBlocked {
		if pendingTx != nil {
			footer.Next = stageBlockedNextWithTx(footer.Detail, taskID, pendingTx.TxID)
		} else {
			footer.Next = stageBlockedNext(footer.Detail, taskID)
		}
	}
	if footer != nil && footer.Kind == FooterReview && p.loop != nil {
		if hint := localNarrowHint(p.loop.Model()); hint != "" {
			footer.Next = strings.TrimSpace(footer.Next + "\n" + hint)
		}
	}
	p.publishCritical(AssistantDone{
		Seq:    seq,
		At:     time.Now(),
		Footer: footer,
	})

	// Slice the post-turn context here, where the committed answer and the
	// tool outcomes are already settled. The update goroutine decides whether
	// to ask and owns the result, so no UI state is read off-goroutine.
	if !errors.Is(loopErr, context.Canceled) && p.turnTerminal.Load() != turnTerminalCancelled {
		executed := turnExecuted(turns)
		// The persisted task objective is the goal the whole execution was
		// started for; the immediate prompt is the goal for an unattached
		// turn. Neither is inferred from the model's answer.
		goal := text
		if taskOwned && strings.TrimSpace(taskCurrent.Objective) != "" {
			goal = taskCurrent.Objective
		}
		p.mu.Lock()
		p.turnSuggestion = &suggest.Input{
			Goal:        goal,
			Conclusion:  tailRunes(committedAnswer, 1600),
			Limitations: suggestionLimitations(action, reason, reviewNotice, footer, loopErr, turns),
		}
		p.turnExecuted = executed
		p.mu.Unlock()
	}
}

// turnExecuted reports whether the turn invoked at least one tool. The "auto"
// suggestion policy triggers on this: a pure answer has no execution boundary
// to anticipate, while any tool call is a state-changing or observational
// action whose next step can matter.
func turnExecuted(turns []agent.Turn) bool {
	for _, turn := range turns {
		if len(turn.Results) > 0 {
			return true
		}
	}
	return false
}

// withPendingTxResolution makes the blocked-stage final report name the
// pending transaction's commit/abort commands even when the projection summary
// predates the host's badge snapshot.
func withPendingTxResolution(summary, txID string) string {
	summary = strings.TrimSpace(summary)
	txID = strings.TrimSpace(txID)
	if txID == "" {
		return summary
	}
	if strings.Contains(summary, "tx commit "+txID) && strings.Contains(summary, "tx abort "+txID) {
		return summary
	}
	line := fmt.Sprintf("Pending transaction: %s (tx commit %s / tx abort %s).", txID, txID, txID)
	if summary == "" {
		return line
	}
	return summary + "\n" + line
}

// reviewDetail chooses the footer's technical reason. A terminal runtime
// conclusion is the authoritative outcome; the projection's generic
// no-progress review must not make the footer say "repeated checks" when the
// actual boundary is verification or a refused edit.
func reviewDetail(reason string, conclusion *agent.RunConclusion) string {
	if conclusion != nil && strings.TrimSpace(conclusion.Summary) != "" {
		return strings.TrimSpace(conclusion.Summary)
	}
	return strings.TrimSpace(reason)
}

// windowTokens reports the context budget the runtime is actually bound by.
//
// A local provider may raise its window once the run starts (the loop widens
// num_ctx within the model's ceiling), so the constructor value is only the
// initial budget. A percentage computed against it would report a real
// allocation as overflow: one live run showed 107% against a window the
// server had already replaced.
func (p *Program) windowTokens() int {
	if p.loop != nil {
		if window := p.loop.Model().ContextWindow; window > 0 {
			return window
		}
	}
	return p.window
}

// readOnlyAuthority reports whether the workspace can only observe.
//
// FUZZ may execute, but it cannot change source: both surfaces offer
// discovery tools and withhold edit, write, and delete.
func readOnlyAuthority(authority string) bool {
	switch strings.ToUpper(strings.TrimSpace(authority)) {
	case "ASK", "FUZZ":
		return true
	}
	return false
}

// surfaceClosureTraceEvent renders the diagnostic log line for a review
// conclusion whose reason is tool_surface_closed. It carries the durable task
// identity, the structural snapshot generation, the deciding gate, its
// closure reason, and the blocked reason so a gate lock can be distinguished
// from a model that never answered.
func surfaceClosureTraceEvent(taskID string, sessionID int64, conclusion agent.RunConclusion, blocked string) string {
	return fmt.Sprintf(
		"surface.closed task_id=%s session_id=%d generation=%d cause=%s closure_reason=%q blocked=%q",
		taskID, sessionID, conclusion.Generation, conclusion.SurfaceClosedBy,
		conclusion.SurfaceClosureReason, blocked)
}

// runtimeFinalizationConclusion builds the fallback outcome for a run that
// reached a review boundary without a publishable final answer.
//
// It is runtime-authored, not a model answer: the completed/blocked/next-step
// lines come from observed tool activity and the evaluator's reason. It is
// deliberately bounded and never claims a completion or an action the run did
// not observe.
//
// authority is the workspace in force. Recovery guidance must match what the
// authority offers: telling a read-only ASK or FUZZ run to "take the offered
// edit action" names an action the surface never had.
func runtimeFinalizationConclusion(reason string, turns []agent.Turn, proof agent.Proof, taskID, authority string) agent.RunConclusion {
	return runtimeFinalizationConclusionWithClosure(reason, turns, proof, taskID, authority, agent.SurfaceClosure{})
}

// runtimeFinalizationConclusionWithClosure is runtimeFinalizationConclusion
// with the loop's recorded surface-closure diagnostic. The diagnostic records
// which gate or invariant withdrew the tools and its reason, so a closed
// surface can be distinguished from a model that simply did not answer.
func runtimeFinalizationConclusionWithClosure(reason string, turns []agent.Turn, proof agent.Proof, taskID, authority string, closure agent.SurfaceClosure) agent.RunConclusion {
	lower := strings.ToLower(strings.TrimSpace(reason))
	state := agent.ConclusionToolSurfaceClosed
	next := "Resolve the named blocker, or refine the request; /new starts fresh."
	switch {
	case strings.Contains(lower, "tool_call_incomplete") ||
		(strings.Contains(lower, "incomplete") && (strings.Contains(lower, "argument") || strings.Contains(lower, "tool call"))):
		state = agent.ConclusionToolCallIncomplete
		next = "Re-emit the tool call with complete arguments; if a large file exceeded the output limit, create a small complete skeleton first and add the remaining content with smaller edits, then resume."
	case strings.Contains(lower, "baseline"):
		state = agent.ConclusionBaselineNotEstablished
		next = "Run the required check on a target that currently lacks the behavior; if the page is already served, call verify without a service block against that URL, then apply the change and run the same check again."
	case strings.Contains(lower, "repetitive") || strings.Contains(lower, "repeated status"):
		state = agent.ConclusionRepetitionStalled
		if readOnlyAuthority(authority) {
			next = "Call a concrete discovery tool (read with offset=1, glob, or grep) and answer from the evidence you gathered instead of restating the plan."
		} else {
			next = "Take the offered edit or verify action instead of restating the plan; no result was recorded."
		}
	case strings.Contains(lower, "model loop") || strings.Contains(lower, "model_loop") ||
		strings.Contains(lower, "repeated strategy") || strings.Contains(lower, "repeated a strategy") ||
		strings.Contains(lower, "no meaningful task progress"):
		state = agent.ConclusionModelLoop
		next = "Change strategy or report the specific blocker; do not repeat the failing approach. Resume the task after resolving it."
	case strings.Contains(lower, "not applied") || strings.Contains(lower, "approval rejected") ||
		strings.Contains(lower, "edit was refused") || strings.Contains(lower, "consecutive turns of edit"):
		state = agent.ConclusionChangeNotApplied
		next = "Approve the edit or correct the target and anchor, then resume; do not repeat the refused call."
	case strings.Contains(lower, "environment blocker") || strings.Contains(lower, "missing pre-existing path"):
		state = agent.ConclusionVerificationNotEstablished
		next = "Restore the missing prerequisite outside the current change, then resume and re-run the check."
	case strings.Contains(lower, "verification"):
		state = agent.ConclusionVerificationNotEstablished
		next = "Run the required check after the change; if the endpoint is already serving, call verify without a service block."
	case strings.Contains(lower, "capability") || strings.Contains(lower, "authority"):
		state = agent.ConclusionCapabilityUnavailable
	case strings.Contains(lower, "rejected every proposed invocation"):
		state = agent.ConclusionInvocationRejected
		next = "Correct the rejected invocation arguments or choose an offered tool, then resume the task."
	}
	if taskID != "" {
		next += " Resume the task with /task resume " + shortTaskID(taskID) + " after resolving it."
	}

	completed := reviewProgress(turns)
	if completed == "" {
		completed = "No completed tool work was recorded."
	} else {
		completed = "This turn — " + completed
	}
	switch proof.Tier {
	case agent.ProofVisualVerified:
		completed += " Visual work was verified."
	case agent.ProofBehaviorVerified:
		completed += " A successful check followed the change."
	case agent.ProofImplemented:
		completed += " Work was implemented, but no successful check followed it."
	}
	blocked := strings.TrimSpace(reason)
	if blocked == "" {
		blocked = "the runtime reached an evidence boundary with no publishable final answer"
	}
	blocked = operatorBlockedReason(blocked, closure)
	if state == agent.ConclusionToolCallIncomplete {
		blocked = "the previous tool call did not complete because its argument JSON was incomplete; nothing from that call ran."
	}
	conclusion := agent.RunConclusion{
		Status:  agent.ConclusionUnresolved,
		Reason:  state,
		Summary: "Completed: " + completed + "\nBlocked: " + blocked + "\nNext: " + next,
	}
	if closure.By != "" {
		conclusion.SurfaceClosedBy = closure.By
		conclusion.SurfaceClosureReason = strings.TrimSpace(closure.Reason)
		conclusion.Generation = observedGeneration(turns)
	}
	return conclusion
}

// observedGeneration returns the newest structural snapshot generation
// present in the turn results, or zero when no structural result carried one.
func observedGeneration(turns []agent.Turn) uint64 {
	var generation uint64
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			details, ok := outcome.Result.Details.(map[string]any)
			if !ok {
				continue
			}
			raw, ok := details["generation"]
			if !ok {
				continue
			}
			var value uint64
			switch typed := raw.(type) {
			case uint64:
				value = typed
			case uint32:
				value = uint64(typed)
			case int:
				if typed > 0 {
					value = uint64(typed)
				}
			case int64:
				if typed > 0 {
					value = uint64(typed)
				}
			case float64:
				if typed > 0 {
					value = uint64(typed)
				}
			case string:
				if parsed, err := strconv.ParseUint(strings.TrimSpace(typed), 10, 64); err == nil {
					value = parsed
				}
			}
			if value > generation {
				generation = value
			}
		}
	}
	return generation
}

// publishReviewBoundary records the one review transition and reports whether
// a durable task accepted it.
//
// It is separate from the turn reconciler so the work proof is part of the
// transition contract, not an optional decoration added later. A rejected
// answer carries the proof when the host can store it; a conclusion review
// keeps its UNRESOLVED outcome and never inherits a stale proof.
func (p *Program) publishReviewBoundary(seq int, reason string, issues []contract.GroundingIssue, conclusion *agent.RunConclusion, proof agent.Proof) bool {
	switch {
	case conclusion != nil && p.task.ReviewUnresolved != nil:
		p.publishTaskForTurn(seq, p.task.ReviewUnresolved(reason, issues, *conclusion))
		return true
	case p.task.NeedsReviewWithProof != nil && proof.Answer == agent.AnswerRejected:
		// The work proof is durable evidence, not a second verdict: the task
		// stays NEEDS_REVIEW, while a resume can still say the fix was verified
		// and only the answer was withheld.
		p.publishTaskForTurn(seq, p.task.NeedsReviewWithProof(reason, issues, proof))
		return true
	case p.task.NeedsReview != nil:
		p.publishTaskForTurn(seq, p.task.NeedsReview(reason, issues))
		return true
	case p.task.Pause != nil:
		p.publishTaskForTurn(seq, p.task.Pause(reason))
	}
	return false
}

// parkSettledTask clears the active task binding after a settled turn.
//
// Completing, reviewing, pausing, or failing ends the execution contract for
// this turn. Keeping that task in the live slot made the next unrelated prompt
// inherit its resume directive and evidence boundary. Parking moves it to the
// durable resumable/archive set; only an explicit /task resume, /retry, or a
// prompt that actually continues it may attach it again.
func (p *Program) parkSettledTask(action taskAction) {
	switch action {
	case taskActionReview, taskActionPause:
	default:
		return
	}
	if p.task.Current == nil {
		return
	}
	current, ok := p.task.Current()
	if !ok || current.ID == "" {
		return
	}
	// The durable checkpoint remains the owner of the review record. The
	// session-level binding is cleared, so routing, context, and /retry do
	// not treat this task as active until an explicit resume attaches it.
	p.mu.Lock()
	p.lastParkedTaskID = current.ID
	p.mu.Unlock()
}

// parkedTaskID returns the review/paused task parked at the last boundary.
func (p *Program) parkedTaskID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastParkedTaskID
}

// clearParkedTask re-binds a parked task after an explicit resume.
func (p *Program) clearParkedTask(id string) {
	p.mu.Lock()
	if p.lastParkedTaskID == id {
		p.lastParkedTaskID = ""
	}
	p.mu.Unlock()
}

// taskIsParked reports whether the live checkpoint is parked rather than
// owning the next prompt. The controller remains its durable owner.
func (p *Program) taskIsParked(current TaskResume) bool {
	return current.ID != "" && current.ID == p.parkedTaskID()
}

// suggestionLimitations folds the run's own limitation signals into one
// bounded field. It never invents a limitation: the review reason, the footer
// detail, a real transport error, and the absence of a verification check are
// each measured facts.
func suggestionLimitations(action taskAction, reason, reviewNotice string, footer *TurnFooter, loopErr error, turns []agent.Turn) string {
	var parts []string
	add := func(text string) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		for _, existing := range parts {
			if existing == text {
				return
			}
		}
		parts = append(parts, text)
	}
	add(reason)
	add(reviewNotice)
	if footer != nil {
		// The footer detail is measured telemetry: the review reason for a
		// stopped run, or the counts a verified run actually observed.
		add(footer.Detail)
	}
	if loopErr != nil && !errors.Is(loopErr, context.Canceled) {
		add("error: " + loopErr.Error())
	}
	if action != taskActionComplete && action != taskActionNone && turnExecuted(turns) && collectTurnFacts(turns).checks == 0 {
		add("no verification checks ran")
	}
	return strings.Join(parts, "\n")
}

// tailRunes returns the last max runes of text, so a long answer contributes
// its conclusion rather than its opening.
func tailRunes(text string, max int) string {
	text = strings.TrimSpace(text)
	if max <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return strings.TrimSpace(string(runes[len(runes)-max:]))
}

// setLocalSessionTitle persists the deterministic label derived from prompt
// when the session still has no assigned title. It runs synchronously: the
// title is durable before the turn reaches the provider, so no token is spent
// and no placeholder is ever needed.
//
// The store is the authority when one exists, because a manual rename may have
// happened since the in-memory session snapshot. The returned value is the
// newly stored title, or "" when nothing changed.
func (p *Program) setLocalSessionTitle(sessionID int64, prompt string) string {
	if sessionID == 0 {
		return ""
	}
	title := localSessionTitle(prompt)
	if title == "" {
		return ""
	}

	p.mu.Lock()
	store := p.store
	p.mu.Unlock()

	if store != nil {
		current, err := store.Get(sessionID)
		if err != nil || sessionTitleAssigned(current.Title, current.Model) {
			return ""
		}
		if err := store.SetTitle(sessionID, title); err != nil {
			return ""
		}
	} else {
		p.mu.Lock()
		live := p.session
		assigned := live == nil || live.ID != sessionID ||
			sessionTitleAssigned(live.Title, live.Model)
		p.mu.Unlock()
		if assigned {
			return ""
		}
	}

	p.mu.Lock()
	if p.session != nil && p.session.ID == sessionID {
		p.session.Title = title
	}
	p.mu.Unlock()
	p.publish(SessionTitleUpdated{ID: sessionID, Title: title})
	return title
}

// backfillSessionTitles derives deterministic titles for legacy sessions that
// already have a stored first prompt but never received one. It is a local,
// synchronous pass: promptopt.SanitizeTitle costs no tokens, so opening the
// Session Manager can label every row immediately instead of scheduling
// provider work and rendering a waiting placeholder.
func (p *Program) backfillSessionTitles(items []SessionItem) {
	for i := range items {
		if sessionTitleAssigned(items[i].Title, items[i].Model) {
			continue
		}
		if title := p.setLocalSessionTitle(items[i].ID, items[i].InitialPrompt); title != "" {
			items[i].Title = title
		}
	}
}

// resetSessionTelemetryLocked zeroes the live session's progressive-disclosure
// telemetry: no active clock and no token counts. The caller holds mu.
func (p *Program) resetSessionTelemetryLocked() {
	p.sessionStart = time.Time{}
	p.sessionIn = 0
	p.sessionOut = 0
}

// estimatedTools returns the offered surface of the last projection, so the
// provisional upload count reflects the tools the runtime actually sends.
//
// The projection narrows the constructed set, and counting the whole set would
// overstate a request the projection trims. Before any projection exists the
// offered surface is unknown; the seed then omits it rather than reporting a
// surface the loop will not send.
func (p *Program) estimatedTools() []agent.Tool {
	if p.task.LastProjection == nil {
		return nil
	}
	report, ok := p.task.LastProjection()
	if !ok || len(report.ToolNames) == 0 {
		return nil
	}
	wanted := make(map[string]struct{}, len(report.ToolNames))
	for _, name := range report.ToolNames {
		wanted[name] = struct{}{}
	}
	offered := make([]agent.Tool, 0, len(report.ToolNames))
	for _, tool := range p.loop.Tools() {
		if _, ok := wanted[tool.Name()]; ok {
			offered = append(offered, tool)
		}
	}
	return offered
}

// estimateTurnInput approximates the input tokens for one turn's request so
// the statusline can seed the upload count while the stream is still open.
//
// It counts every billed component it can know before the first projection:
// the agent messages via the loop's own estimator, the per-turn runtime
// blocks, the stable system prompt, and the offered tool surface of the last
// projection. The provider's measured usage corrects it at each turn boundary,
// so a heuristic miss never survives the turn.
func estimateTurnInput(request []agent.Message, blocks []string, system []ai.SystemPromptBlock, tools []agent.Tool) int {
	estimate := agent.EstimateMessages(request)
	if len(blocks) > 0 {
		texts := make([]string, 0, len(blocks))
		for _, block := range blocks {
			if block != "" {
				texts = append(texts, block)
			}
		}
		estimate += tokens.CountBlocks(texts, tokens.ModeEstimate)
	}
	estimate += agent.EstimateSystemTokens(system)
	estimate += agent.EstimateToolTokens(tools)
	if estimate < 0 {
		return 0
	}
	return estimate
}

// accumulateSessionMetrics folds one request's measured usage into the live
// session and publishes the running totals. It runs on the turn goroutine, so
// every read and write of the counters goes through mu. A provider that does
// not report usage contributes nothing, and an all-zero session publishes no
// event: unknown stays absent rather than rendering a fabricated "0 in / 0
// out".
func (p *Program) accumulateSessionMetrics(turns []agent.Turn) {
	p.mu.Lock()
	if p.sessionStart.IsZero() {
		p.sessionStart = time.Now()
	}
	for _, turn := range turns {
		p.sessionIn += turn.Assistant.Usage.Input
		p.sessionOut += turn.Assistant.Usage.Output
	}
	in, out := p.sessionIn, p.sessionOut
	elapsed := time.Since(p.sessionStart)
	p.mu.Unlock()
	if in == 0 && out == 0 {
		return
	}
	p.publishSessionMetrics(in, out, elapsed)
}

// publishSessionMetrics updates the footer's token counters and the measured
// spend derived from them in one call. The two facts share an accounting
// source, so publishing them together keeps the cost from lagging the counts
// it prices.
func (p *Program) publishSessionMetrics(input, output int, elapsed time.Duration) {
	p.publish(SessionMetricsUpdated{Input: input, Output: output, Elapsed: elapsed})
	p.publishSessionUsageFor(input, output)
}

// publishSessionUsage republishes the measured spend from the live counters.
// A model switch changes the price schedule without moving a token, so the
// footer must be told again or it would keep valuing the same counts at the
// previous model's prices.
func (p *Program) publishSessionUsage() {
	p.mu.Lock()
	input, output := p.sessionIn, p.sessionOut
	p.mu.Unlock()
	p.publishSessionUsageFor(input, output)
}

// publishSessionUsageFor publishes the preformatted spend for the given session
// totals. An unpriced model clears the text rather than rendering a fabricated
// zero; a verified free model names itself free even before the first token.
func (p *Program) publishSessionUsageFor(input, output int) {
	p.publish(WorkspaceUpdated{UsageText: sessionUsageText(p.usage, input, output), HasUsage: true})
}

// sessionUsageText renders the footer's spend for the shared ledger. It is
// presentation only: the ledger owns the price schedule and the arithmetic,
// and an unknown price stays absent rather than becoming a zero.
func sessionUsageText(log *agent.UsageLog, input, output int) string {
	if log == nil {
		return ""
	}
	if log.Free() {
		return "(free)"
	}
	if !log.CostKnown() || (input == 0 && output == 0) {
		return ""
	}
	return formatSessionCost(log.CostOf(input, output, 0, 0))
}

// persist appends one message to the transcript, if a session is attached.

// SetModelSwitcher installs the handlers behind /model.
//
// They are functions because the program does not own the model registry: the
// CLI does. Passing them in keeps tui independent of ai's provider table.
func (p *Program) SetModelSwitcher(set func(id string) error, current func() string) {
	p.setModel = set
	p.currentModel = current
}

// SetSupportFunc installs the ephemeral $sup handler.
//
// The handler runs on the SUP role's model and must not persist anything:
// the program routes its exchange through the overlay, never the normal
// transcript. A nil handler leaves $sup unavailable, in which case it is
// treated as an ordinary prompt.
func (p *Program) SetSupportFunc(support func(ctx context.Context, question string) (string, error)) {
	if support == nil {
		p.support = nil
		return
	}
	p.support = func(ctx context.Context, question string, onDelta func(string)) (string, error) {
		return support(ctx, question)
	}
}

// SetSupportStreamFunc installs the streaming $sup handler. Chunks stream
// into the overlay as they arrive; the returned string completes the turn
// for transports that never token-stream. Same persistence contract as
// SetSupportFunc.
func (p *Program) SetSupportStreamFunc(support func(ctx context.Context, question string, onDelta func(string)) (string, error)) {
	p.support = support
}

// SetSupportInfo installs the reporter behind the overlay's SUP identity
// line. It must return the effective SUP model reference and effort from
// the canonical configuration authority, so the display never goes stale.
func (p *Program) SetSupportInfo(info func() (model, effort string)) {
	p.supportInfo = info
}

// SetSuggestionProvider installs the SUP-role next-step worker.
//
// The handler is called off the update goroutine after a settled turn and must
// not persist anything: the shared SUP surface's history is deliberately not
// used, so each call is one stateless decision. A nil handler disables the
// feature and leaves the ordinary history completion in place.
func (p *Program) SetSuggestionProvider(provider func(ctx context.Context, input suggest.Input) (suggest.Suggestion, error)) {
	p.suggest = provider
}

// SetSuggestionMode applies the saved policy at startup. It does not call the
// persistence handler: loading a value must not write it back.
func (p *Program) SetSuggestionMode(mode string) {
	p.state.Apply(SuggestionModeChanged{Mode: mode})
}

// SetSuggestionModeChangedHandler installs persistence behind /settings. Nil
// keeps the choice session-only, which is the safe default for tests and
// embedded hosts.
func (p *Program) SetSuggestionModeChangedHandler(onChange func(mode string)) {
	p.onSuggestionModeChanged = onChange
}

// requestSuggestion starts one background suggestion request for a settled
// turn, or returns nil when the policy, wiring, or turn facts do not call for
// one.
func (p *Program) requestSuggestion(m turnFinishedMsg) tea.Cmd {
	p.trace(fmt.Sprintf("suggest.request mode=%q seq=%d executed=%v has_context=%v has_provider=%v",
		p.state.SuggestionMode, m.seq, m.executed, m.suggestion != nil, p.suggest != nil))
	if p.suggest == nil || m.suggestion == nil || m.seq == 0 {
		p.trace("suggest.skip: unavailable or no turn context")
		return nil
	}
	switch config.NormalizeSuggestionMode(p.state.SuggestionMode) {
	case config.SuggestionOff:
		p.trace("suggest.skip: mode off")
		return nil
	case config.SuggestionAuto:
		if !m.executed {
			p.trace("suggest.skip: auto without execution")
			return nil
		}
	}
	// A new request supersedes an older one: only the latest turn's context
	// can describe where the user is now.
	p.cancelSuggestion()
	ctx, cancel := context.WithCancel(p.Context())
	p.mu.Lock()
	p.suggestionCancel = cancel
	p.mu.Unlock()
	input := *m.suggestion
	seq := m.seq
	p.trace(fmt.Sprintf("suggest.dispatch seq=%d goal_len=%d conclusion_len=%d limitations_len=%d",
		seq, len(input.Goal), len(input.Conclusion), len(input.Limitations)))
	return func() tea.Msg {
		p.trace("suggest.start seq=" + strconv.Itoa(seq))
		defer cancel()
		result, err := p.suggest(ctx, input)
		p.trace(fmt.Sprintf("suggest.done seq=%d decision=%q command=%q err=%v", seq, result.Decision, result.Command, err))
		return suggestionReadyMsg{seq: seq, suggestion: result, err: err}
	}
}

// cancelSuggestion aborts the in-flight suggestion request, if any. It is
// idempotent and safe to call from the update goroutine.
func (p *Program) cancelSuggestion() {
	p.mu.Lock()
	cancel := p.suggestionCancel
	p.suggestionCancel = nil
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// SetMentionLister installs the workspace path source behind the "@" trigger.
//
// The lister returns the candidate roster once, when the cursor first enters an
// "@" token; the inline palette filters it purely, so the lister must not
// pre-filter. Paths are slash-relative and a trailing slash marks a folder.
// A nil lister leaves "@" a literal character, which keeps the feature off for
// embedders and tests that do not own a workspace.
func (p *Program) SetMentionLister(lister func() []string) {
	p.listMentions = lister
}

// SetMentionReader installs the workspace file reader behind "@" context
// injection.
//
// It is the other half of the "@" contract: the lister offers paths to
// complete, and the reader turns an accepted path into the bytes the model
// receives. It must resolve within the workspace and return an error for a
// missing, unreadable, or out-of-root path, which becomes an explicit warning
// rather than silent empty context. A nil reader keeps "@" a pure UI
// affordance for embedders and tests that do not own a workspace.
func (p *Program) SetMentionReader(reader func(path string) (string, error)) {
	p.readMention = reader
}

// SetMentionImageReader installs the workspace image reader behind "@" image
// input.
//
// It is the observation half of the "@" contract. Selection and readability do
// not imply observation: the reader validates the bytes, and the turn attaches
// them as image input only when the active model advertises image support. A
// nil reader keeps images unavailable with an explicit warning rather than
// reading their bytes as text.
func (p *Program) SetMentionImageReader(reader func(path string) (ai.ImageContent, error)) {
	p.readMentionImage = reader
}

// SetCompletionContext installs the workspace root and structural resolver
// used to capture pre-run evidence for a mutation request.
//
// It must be called before any turn runs. A nil resolver leaves symbol and
// package targets unverifiable; a path-only contract can still be checked.
// The resolver is the existing symbols tool's index, never a second index.
func (p *Program) SetCompletionContext(root string, resolver agent.StructuralResolver) {
	p.completionRoot = root
	p.completionResolver = resolver
}

// SetWorkspaceDirtyPaths records the bounded pre-existing working-tree change
// list measured at startup. It is orientation data injected into the runtime
// state block, never evidence or authority.
func (p *Program) SetWorkspaceDirtyPaths(paths []string) {
	p.workspaceDirtyPaths = append([]string(nil), paths...)
}

// AttachSession wires the program to a persistent transcript.
//
// history is the replayed conversation from a previous run, so a resumed
// session continues rather than restarting. The program keeps its own copy: a
// caller mutating the slice afterwards must not change what the session sends.
// The replayed entries land in the transcript too, so a CLI resume shows
// what the model will continue instead of an empty welcome screen while the
// loop secretly holds full history. This mirrors the /sessions picker path,
// which applies HistoryReplaced on choosing.
func (p *Program) AttachSession(store *session.Store, sess *session.Session, history []agent.Message) {
	p.mu.Lock()
	previous := p.session
	p.store = store
	p.session = sess
	p.history = append([]agent.Message(nil), history...)
	// An attached session — new or resumed — starts with no standing proposal
	// decision: the choice belongs to the execution it released.
	p.proposal = nil
	p.mu.Unlock()
	p.releasePromptScratch(previous, sess)
	if sess != nil {
		// AttachSession is the CLI startup path; it owns the first frame, so
		// the border slot and label must be bound here rather than waiting for
		// a later chrome update.
		p.state.Apply(WorkspaceUpdated{HasSession: true, Session: fmt.Sprintf("#%d", sess.ID)})
		p.state.Apply(SessionTitleUpdated{ID: sess.ID, Title: sess.Title})
		p.state.Apply(SessionProtectionUpdated{ID: sess.ID, Protected: sess.Protected})
	}
	if p.state.Pending != nil {
		p.state.Apply(ApprovalAnswered{})
	}
	if len(history) == 0 {
		if sess != nil {
			p.reportRecoveryInspection(sess.ID)
			p.MarkFreshSessionBoundary()
		}
		return
	}
	p.state.Apply(HistoryReplaced{Entries: EntriesFromMessages(history)})
	p.state.Apply(UsageUnknown{})
	if sess != nil {
		p.state.Apply(Notice{Text: fmt.Sprintf("resumed session %d (%d messages)", sess.ID, len(history))})
		// A leftover interrupted recovery belongs to this session's workspace,
		// so it is surfaced when the session opens rather than waiting for an
		// undo that would be refused.
		p.reportRecoveryInspection(sess.ID)
	}
}

// persist appends one message to the transcript, if a session is attached.
//
// A storage failure is surfaced as a notice rather than aborting the turn: the
// conversation is still correct in memory, and losing the log is better than
// losing the answer.
func (p *Program) persist(msg agent.Message) {
	p.mu.Lock()
	store := p.store
	sess := p.session
	p.mu.Unlock()
	if store == nil || sess == nil {
		return
	}
	stored, err := session.FromAgentMessage(msg)
	if err != nil || stored.Role == "" {
		// A UI-only or unconvertible message has no stored form.
		return
	}
	if err := store.Append(sess.ID, stored); err != nil {
		p.publish(Notice{Text: "could not save turn: " + err.Error()})
	}
}

// PublishNotice records a transcript notice from outside the update
// goroutine. Like PublishWorkspace it is safe before Run and travels the
// event channel live, so background work (compaction reports, validation
// outcomes) never writes to the terminal directly.
func (p *Program) PublishNotice(text string) {
	p.publish(Notice{Text: text})
}

// PublishUpdateAvailable records a newer release in the header chrome from
// outside the update goroutine.
//
// It is deliberately not a Notice: an update hint is not part of the
// conversation, must not be persisted, and must not become model context.
func (p *Program) PublishUpdateAvailable(version string) {
	p.publish(UpdateFound{Version: version})
}

// rebase rebuilds history from the request that was sent plus the new turns.
// Answer-required control refusals are projected out so the next turn does not
// inherit tool calls that were never actions.
func rebase(request []agent.Message, turns []agent.Turn) []agent.Message {
	out := append([]agent.Message(nil), request...)
	return append(out, agent.ConversationMessages(turns)...)
}

// commonPrefixLen reports the shared byte prefix of two strings, so text
// already revealed while streaming is published once, never twice. The
// result always lands on a rune boundary: backing off a split continuation
// byte keeps the tail valid UTF-8 for CJK/emoji turns.
func commonPrefixLen(a, b string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	for i > 0 && i < len(a) && i < len(b) && !utf8.RuneStart(a[i]) {
		i--
	}
	return i
}

// publish sends a state event, dropping it if the UI has gone away.
func (p *Program) publish(event Event) {
	_ = p.publishOK(event)
}

// publishOK sends a state event and reports whether it landed. A full
// buffer must never block a tool: losing a preview line is acceptable, a
// stalled shell command is not.
func (p *Program) publishOK(event Event) bool {
	select {
	case p.events <- event:
		return true
	default:
		// A full buffer must never block a tool: losing a preview line is
		// acceptable, a stalled shell command is not.
		return false
	}
}

// publishCritical delivers an event that must not be dropped: the exact
// answer text, its withdrawal, and a turn's terminal transition are state
// corrections, not previews. It waits for the update goroutine instead of
// discarding under backpressure, and still returns when the UI has shut down.
func (p *Program) publishCritical(event Event) {
	select {
	case p.events <- event:
	case <-p.done:
	}
}

// ApprovalFunc returns the loop's approval hook.
//
// It blocks the calling tool until the user answers, which is what makes the
// prompt modal without the loop knowing a UI exists. Past shutdown there is
// no UI left to answer, so the tool is denied instead of parked forever: a
// denial the turn can complete beats a goroutine that never returns.
func (p *Program) ApprovalFunc() func(call ai.ToolCall, approval agent.Approval) (bool, string) {
	return func(call ai.ToolCall, approval agent.Approval) (bool, string) {
		// A tool approved "for entire session" never re-enters the dialog:
		// the remembered answer is the whole point of that choice.
		if p.sessionAllowedFor(call.Name) {
			return true, ""
		}
		// Bind the question to the turn it belongs to. A queued or in-flight
		// approval must release when the turn is cancelled, even if the UI
		// never presents or answers this specific request.
		turnCtx := p.currentTurnCtx()
		var turnDone <-chan struct{}
		if turnCtx != nil {
			turnDone = turnCtx.Done()
		}
		answer := make(chan approvalAnswer, 1)
		mutating := approval.Tier != agent.TierRead
		capability := strings.TrimSpace(string(approval.Tier))
		if capability == "" {
			capability = "unknown"
		}
		risk := "standard"
		if mutating {
			risk = "elevated"
		}
		request := approvalRequest{
			toolName:   call.Name,
			reason:     approval.Reason,
			capability: capability,
			risk:       risk,
			summary:    ToolInvocationForCall(call.Name, call.Arguments),
			action:     ToolActionForCall(call.Name, call.Arguments),
			preview:    approval.MutationPreview,
			// Anything but an explicit read is treated as state-changing:
			// an undeclared tier must never look harmless in the dialog.
			mutating: mutating,
			answer:   answer,
			turnDone: turnDone,
		}
		select {
		case p.approvals <- request:
		case <-p.done:
			return false, "session ended"
		case <-turnDone:
			return false, "turn cancelled"
		}
		select {
		case reply := <-answer:
			return reply.approved, reply.reason
		case <-p.done:
			return false, "session ended"
		case <-turnDone:
			return false, "turn cancelled"
		}
	}
}

// currentTurnCtx returns the in-flight turn context, or nil outside a turn.
func (p *Program) currentTurnCtx() context.Context {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.turnCtx
}

// approvalStale reports whether a queued question belongs to an ended turn.
func approvalStale(request approvalRequest) bool {
	if request.turnDone == nil {
		return false
	}
	select {
	case <-request.turnDone:
		return true
	default:
		return false
	}
}

// answerRemembered satisfies a queued question whose tool the human already
// approved for the session, so answering one prompt never re-asks its siblings.
func (p *Program) answerRemembered(request approvalRequest) bool {
	if !p.sessionAllowedFor(request.toolName) {
		return false
	}
	deliverApproval(request, true, "")
	return true
}

// presentApproval displays one question and records it as the pending answer
// target. Only the update goroutine calls this.
func (p *Program) presentApproval(request approvalRequest) {
	p.pending = &request
	p.state.Apply(ApprovalAsked{
		ToolName:        request.toolName,
		Reason:          request.reason,
		Capability:      request.capability,
		Risk:            request.risk,
		Summary:         request.summary,
		Action:          request.action,
		MutationPreview: request.preview,
		Mutating:        request.mutating,
		Choices:         approvalChoicesFor(request.toolName),
	})
}

// presentNextApproval shows the oldest live queued question, skipping ones
// whose turn ended or whose tool is already session-approved.
func (p *Program) presentNextApproval() {
	for len(p.approvalQueue) > 0 {
		next := p.approvalQueue[0]
		p.approvalQueue = p.approvalQueue[1:]
		if approvalStale(next) {
			continue
		}
		if p.answerRemembered(next) {
			continue
		}
		p.presentApproval(next)
		return
	}
	p.approvalQueue = nil
}

// denyApprovals refuses the displayed question and every queued sibling.
// Buffered reply channels mean this never blocks the update goroutine.
func (p *Program) denyApprovals(reason string) {
	if p.pending != nil {
		deliverApproval(*p.pending, false, reason)
		p.pending = nil
	}
	for _, request := range p.approvalQueue {
		deliverApproval(request, false, reason)
	}
	p.approvalQueue = nil
	p.state.Apply(ApprovalAnswered{})
}

// deliverApproval sends one decision without blocking the UI when the tool
// already gave up on its buffered reply channel.
func deliverApproval(request approvalRequest, approved bool, reason string) {
	if request.answer == nil {
		return
	}
	select {
	case request.answer <- approvalAnswer{approved: approved, reason: reason}:
	default:
	}
}

// isAffirmative reports whether a choice means "yes".
func isAffirmative(choice string) bool {
	switch strings.ToLower(choice) {
	case "yes", "y", "allow", "always":
		return true
	}
	return false
}

// shellApprovalTool is the name the "!" escape's confirmation is remembered
// under when the user allows it for the whole session. It matches the ToolName
// confirmEscape publishes so one choice covers the escape either way.
const shellApprovalTool = "shell"

// sessionApprovalChoice is the legacy session-wide label. Production dialogs
// name the tool they remember; the legacy form stays accepted so a rebuilt
// prompt or old test never loses the remembered answer.
const sessionApprovalChoice = "Allow for entire session"

// approvalChoicesFor names the exact grant in the session-wide choice. A user
// deciding between one call and a whole-session grant can see which tool the
// grant covers instead of inferring it from the dialog's position.
func approvalChoicesFor(tool string) []string {
	return []string{"Yes", sessionApprovalChoiceFor(tool), "No"}
}

// sessionApprovalChoiceFor renders the tool-specific session grant.
func sessionApprovalChoiceFor(tool string) string {
	name := strings.TrimSpace(tool)
	if name == "" {
		name = "this tool"
	}
	return "Allow '" + name + "' for this session"
}

// isSessionApprovalChoice reports whether a choice grants session-wide
// approval. It is whitespace- and case-insensitive and accepts both the
// tool-specific label and the legacy generic one, so the key handler and the
// dialog agree on what the answer means.
func isSessionApprovalChoice(choice string) bool {
	choice = strings.ToLower(strings.TrimSpace(choice))
	if choice == strings.ToLower(sessionApprovalChoice) {
		return true
	}
	return strings.HasPrefix(choice, "allow '") && strings.HasSuffix(choice, "' for this session")
}
