// Package tui renders the interactive agent session.
//
// The state machine in model.go is deliberately free of any terminal
// dependency: every transition is exercised by a test, and only the rendering
// and the Bubble Tea wiring touch a real terminal. That split exists because
// the original is 172k lines of differential rendering, and the part worth
// preserving here is the *behaviour* — buffered candidate review, approval
// memory, tool lifecycle — not the drawing code.
package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/presentation/chart"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/tokens"
	diffview "github.com/PizenLabs/ohgo/internal/tui/diff"
)

// ToolStatus is where a tool call is in its lifecycle.
type ToolStatus string

// Tool lifecycle states. The order matters: it is the order the view renders.
const (
	// ToolPending means the call has not started executing.
	ToolPending ToolStatus = "pending"
	// ToolRunning means the tool is executing.
	ToolRunning ToolStatus = "running"
	// ToolDone means the tool completed without error.
	ToolDone ToolStatus = "done"
	// ToolError means the tool completed with an error.
	ToolError ToolStatus = "error"
	// ToolCancelled means the call did not produce an outcome: the turn was
	// cancelled while it ran, or the run reached its terminal boundary before
	// the call reported one. It is terminal and distinct from a tool failure:
	// the operation never produced a result, so presenting it as an error
	// would be false.
	ToolCancelled ToolStatus = "cancelled"
	// ToolGuarded means the live workspace held the call back to protect its
	// boundary. Nothing ran; this is policy working, not an execution failure.
	ToolGuarded ToolStatus = "guarded"
	// ToolDeclined means the human refused the call at the approval boundary.
	// Nothing ran, and the refusal is a decision rather than an error.
	ToolDeclined ToolStatus = "declined"
)

// Entry is one line in the transcript.
//
// Exactly one of the embedded kinds is meaningful, discriminated by Kind.
//
// Entry is the canonical block representation: it holds logical content, never
// terminal coordinates or rendered bytes. ID identifies the block across
// scrolling, expansion and resize; rev is a cache token the retained layout
// uses to decide which projection is stale.
type Entry struct {
	// ID is the block's stable identity for the lifetime of this view. It is
	// assigned when the entry enters the transcript and is never derived from
	// a screen row.
	ID BlockID
	// rev advances whenever the entry's rendered projection can change. It is
	// a dirty token for the layout cache, not semantic state.
	rev uint64
	// Kind tells which payload is set.
	Kind EntryKind
	// AppearedAt is when this block first entered the document, used only for
	// the short fade-in projection. Zero means "do not fade": resumed history
	// did not just appear, and must never replay an entrance animation.
	AppearedAt time.Time
	// FinalLineAt is when the trailing answer line settled. The line receives
	// the same short entrance fade after AssistantDone, so the end of a
	// streamed answer does not pop to full brightness. Zero means no fade.
	FinalLineAt time.Time
	// RevealAt is when a settled answer began revealing its buffered text.
	// The publication decision still owns the full AssistantText or
	// WithdrawnText; this field only bounds the rendered projection while the
	// display catches up at a reading pace. Zero means show the full text.
	RevealAt time.Time
	// RevealGrown is how many logical newlines of the reveal have already been
	// counted into Scroll. It keeps a detached viewport anchored while the
	// answer grows instead of jumping by the full answer height at once.
	RevealGrown int

	// UserText is set when Kind is EntryUser.
	UserText string
	// AssistantText is set when Kind is EntryAssistant.
	AssistantText string
	// Provisional marks an assistant block whose text is still being
	// streamed or is awaiting the runtime's answer decision. The text is
	// buffered in the entry but never rendered, copied, persisted, or handed
	// to output-first scrollback: it may be withdrawn when the turn turns out
	// to be tool narration or a rejected draft, and unapproved prose must not
	// appear and vanish mid-read. The accept/discard transition clears the
	// marker and, for an accepted answer, replaces the text with the exact
	// committed value.
	Provisional bool
	// Runtime marks an assistant block authored by the runtime rather than
	// the model. It currently carries the terminal conclusion published when
	// the model produced no final answer, so the turn ends with an
	// authoritative explanation instead of only a status footer. The block is
	// visibly labelled as a runtime conclusion and never enters the model's
	// conversation.
	Runtime bool
	// Discarded marks a buffered assistant candidate the runtime withdrew.
	// The entry remains as a tombstone so entry indexes (and the output-first
	// painter's progress) stay stable. A rejected answer keeps its text in
	// WithdrawnText for display only; AssistantText stays empty so no copy,
	// persistence, or answer projection can treat it as a result.
	Discarded bool
	// WithdrawnText is the text of a rejected answer candidate. It is shown
	// under a "draft withdrawn" label so a streaming candidate cannot vanish
	// without a trace. It is never copied or treated as the answer.
	WithdrawnText string
	// WithdrawnReason is the control-plane review boundary that withdrew the
	// draft, verbatim. The renderer never synthesises or substitutes one.
	WithdrawnReason string
	// Superseded marks an answer candidate that a bounded correction replaced.
	// It is audit lineage, not transcript content: the correction is an
	// internal repair step, so the entry is a non-renderable tombstone.
	// AssistantText stays empty so no answer projection, copy path, or
	// renderer can treat the replaced candidate as the answer. The distinction
	// from Discarded is deliberate: a rejected draft is a terminal refusal a
	// host may show, while a superseded candidate is internal history only.
	Superseded bool
	// SupersededText is the candidate text a correction replaced. It exists
	// for audit and diagnostics only; the transcript never renders it.
	SupersededText string
	// SupersededBy names the committed answer that replaced this candidate. It
	// stays empty while the candidate is unresolved: the turn ended without a
	// final answer, or the investigation has not finished yet.
	SupersededBy BlockID
	// Reasoning is set when Kind is EntryReasoning: the model's own thinking
	// trace, represented as a block rather than inferred from prose.
	Reasoning *ReasoningEntry
	// Tool is set when Kind is EntryTool.
	Tool *ToolEntry
	// Shell is set when Kind is EntryShell: a "!" escape command and its
	// streamed output.
	Shell *ShellEntry
	// Notice is set when Kind is EntryNotice.
	Notice string
	// Task is set when Kind is EntryTask: the compact projection of the
	// durable task state.
	Task *TaskProjection
	// Footer is set when Kind is EntryFooter: the turn's single terminal
	// status line, appended after the answer and every tool outcome settle.
	// It is display metadata, never copyable block content.
	Footer *TurnFooter
	// SupportText is set when Kind is EntrySupport: the question when
	// SupportIsQuestion, else the answer.
	SupportText string
	// SupportIsQuestion marks a support question entry rather than an answer.
	SupportIsQuestion bool
	// Chart is set when Kind is EntryChart. It is the re-plannable input, not
	// a spec rendered for a different terminal width.
	Chart *chart.PlanInput
}

// EntryKind discriminates an Entry.
type EntryKind string

// Entry kinds.
const (
	// EntryUser is something the user typed.
	EntryUser EntryKind = "user"
	// EntryAssistant is text the model produced.
	EntryAssistant EntryKind = "assistant"
	// EntryReasoning is the model's reasoning trace. It is a real runtime
	// block, not text the renderer guessed at: the provider's thinking channel
	// produces it, and it is collapsed by default so it cannot dominate the
	// transcript.
	EntryReasoning EntryKind = "reasoning"
	// EntryTool is a tool call and its outcome.
	EntryTool EntryKind = "tool"
	// EntryShell is a "!" escape command and its streamed output. It is an
	// interaction affordance, not a model turn, so it never enters history
	// or the session store.
	EntryShell EntryKind = "shell"
	// EntryNotice is a system notice, e.g. a compaction.
	EntryNotice EntryKind = "notice"
	// EntryTask is the compact projection of durable task state. It is a
	// projection, never an owner: it carries no execution authority and the
	// task domain remains the single source of truth.
	EntryTask EntryKind = "task"
	// EntryFooter is the turn's single terminal footer. It is appended after
	// the stream settles, so it always lands below the response it describes
	// rather than in the task block above it. A turn renders exactly one:
	// verified, review, or cancelled.
	EntryFooter EntryKind = "footer"
	// EntrySupport is one turn of the ephemeral $sup surface. It is rendered
	// but never persisted and never enters the model's context (§10.2, I17).
	EntrySupport EntryKind = "support"
	// EntryChart is a runtime-owned visualization. Its structured input is
	// re-planned at the current width; it is never raw terminal art.
	EntryChart EntryKind = "chart"
)

// ReasoningEntry is the live state of one reasoning trace.
//
// It is a presentation block over a provider thinking channel. Its lifecycle is
// the same shape as a tool's: it opens when the first delta arrives, updates in
// place, and ends when the runtime moves on to visible text or an action.
type ReasoningEntry struct {
	// Text is the reasoning content accumulated so far.
	Text string
	// StartedAt and EndedAt bound the trace. Zero means the runtime did not
	// measure that instant; the renderer then shows no fabricated duration.
	StartedAt time.Time
	EndedAt   time.Time
	// Closed reports the trace stopped growing. It is independent of the
	// timestamps so a fixture with no clock still has a definite lifecycle.
	Closed bool
	// Expanded is presentation-only. Reasoning is collapsed by default so a
	// long trace stays available without displacing the answer.
	Expanded bool
	// DwellUntil is the earliest instant at which the closed trace may stop
	// presenting its live frame. It is a visual floor only: the runtime
	// already finished at EndedAt, and the duration display keeps that
	// measured value.
	DwellUntil time.Time
}

// Duration returns how long the trace took, or zero when it is unknown.
//
// An open trace measures against now, because it is still running. A closed
// trace whose end was not measured reports zero rather than growing with render
// time.
func (r *ReasoningEntry) Duration(now time.Time) time.Duration {
	if r == nil || r.StartedAt.IsZero() {
		return 0
	}
	end := r.EndedAt
	if end.IsZero() {
		if r.Closed || r.Text == "" {
			return 0
		}
		end = now
	}
	if end.Before(r.StartedAt) {
		return 0
	}
	return end.Sub(r.StartedAt)
}

// BrowserSession is the human-facing state of the live browser, as published
// by the host. Zero means no session. It never carries authority or evidence.
type BrowserSession struct {
	Active bool
	URL    string
	Headed bool
	PID    int
}

// BrowserSessionChanged publishes the live browser state for chrome and the
// /browser action. It is presentation-only and never enters the transcript.
type BrowserSessionChanged struct {
	Session BrowserSession
}

func (BrowserSessionChanged) eventKind() string { return "browser_session_changed" }

// ToolEntry is the live state of one tool call.
type ToolEntry struct {
	// ID is the provider's tool call id.
	ID string
	// Name is the tool being called.
	Name string
	// Status is the lifecycle position.
	Status ToolStatus
	// Invocation describes what the call does, captured at start from its
	// arguments and never overwritten by the outcome. It keeps the badge
	// line truthful after the finish replaces Summary with the result.
	Invocation string
	// Summary is a short human-readable description of what the call is doing.
	// It is filled from streamed arguments while the call runs.
	Summary string
	// Streaming reports that the running call has produced partial output.
	// It is a presentation fact, not a second lifecycle: the call is still
	// ToolRunning, and the partial text is replaced by the final outcome rather
	// than appended to it.
	Streaming bool
	// Text is the outcome, set when the call finishes.
	Text string
	// Diff is the canonical unified diff a mutation tool reported, when the
	// outcome carried one. It is copy material, and expanding the block
	// renders it as a syntax-highlighted diff rather than raw result text.
	Diff string
	// Path is the modified file's path, when the mutation result identified
	// one. It names the expanded diff header and chooses its language.
	Path string
	// Operation is the mutation kind (CREATE, MODIFY, DELETE) when the
	// producer reported it. Empty stays absent rather than being guessed.
	Operation string
	// StartedAt and EndedAt bound execution, for the duration display.
	StartedAt time.Time
	EndedAt   time.Time
	// Truncated marks that the outcome text was cut for display.
	Truncated bool
	// Expanded is presentation-only: whether the transcript shows the
	// bounded body below the compact summary. It never affects execution,
	// approval, or the stored outcome. In a batch it is the node-body layer;
	// the tree's macro disclosure lives on the shared run.
	Expanded bool
	// DwellUntil is the earliest instant at which a terminal status may
	// replace the executing frame. A fast call keeps its intent frame for
	// this visual floor; the measured duration and outcome are already
	// recorded and are never delayed or altered.
	DwellUntil time.Time
	// run groups this call with adjacent calls for compact telemetry. It is
	// presentation metadata, not execution state: every member keeps its own
	// lifecycle, result, and identity.
	run *toolRun
	// Chart is the structured input a chart capability returned, or nil. It
	// is UI-only: Text carries the compact acknowledgement the model saw.
	Chart *chart.PlanInput
	// Browser is the structured evidence a browser_live result carried, or
	// nil. Like Chart it is UI-only and derived from Details; the model-facing
	// Text is unchanged, and a resumed transcript simply has no projection.
	Browser *BrowserEvidence
	// TxPreview is the structured agent-tx shadow preview carried by a bash
	// result, or nil. It renders as a child block under this row, independent
	// of Expanded so the transactional diff is visible while raw stdout stays
	// collapsed.
	TxPreview *agent.TxPreview
	// TxPreviewBulkExpanded discloses bulk files inside TxPreview. It is
	// presentation-only and defaults to false; ordinary source/config diffs
	// stay auto-expanded regardless of this flag.
	TxPreviewBulkExpanded bool
}

// toolRun is one adjacent batch of tool calls. The collapsed projection is a
// single telemetry footer; expanding it reveals the per-call tree. Members are
// stable pointers because Entry slices move when the transcript grows.
type toolRun struct {
	members []*ToolEntry
	// isOpen is the tree's macro disclosure state. A member body is a
	// separate presentation flag, so opening the tree never forces every
	// node's detail into the transcript.
	isOpen bool
	// phaseStart and phaseEnd are the execution-authority labels observed
	// when the run opened and when its last member finished. Empty means the
	// producer did not report a workspace; the header then omits the segment.
	phaseStart string
	phaseEnd   string
	// start and end are transcript indices of the first and last member.
	start int
	end   int
}

// Duration returns how long the call took, or zero if it has not started.
func (t *ToolEntry) Duration() time.Duration {
	return t.durationAt(time.Now())
}

// revealsArtifact reports whether the compact row hides content the call
// produced: a unified diff, a chart, or a transaction preview. It is the one
// behavioural rule for default disclosure, so a standalone block, a batch
// node, and a reopened tree all agree without branching on a tool name or a
// fixed size.
func (t *ToolEntry) revealsArtifact() bool {
	if t == nil {
		return false
	}
	if t.Chart != nil || t.TxPreview != nil {
		return true
	}
	return t.Status == ToolDone && strings.TrimSpace(t.Diff) != ""
}

// revealsBody reports whether default disclosure expands the raw tool body.
// A transaction preview is already visible as a child block, so it opens the
// containing batch without expanding the command's raw stdout.
func (t *ToolEntry) revealsBody() bool {
	return t != nil && t.revealsArtifact() && t.TxPreview == nil
}

// durationAt measures a call against the presentation clock. A running call
// uses now so geometry and the rendered elapsed value come from one instant;
// a terminal call keeps its measured end and never grows with render time.
func (t *ToolEntry) durationAt(now time.Time) time.Duration {
	if t == nil || t.StartedAt.IsZero() {
		return 0
	}
	end := t.EndedAt
	if end.IsZero() {
		end = now
	}
	if end.Before(t.StartedAt) {
		return 0
	}
	return end.Sub(t.StartedAt)
}

// presentationStatus is the status the transcript may show at now.
//
// The semantic status is already terminal when a call finishes; this method
// only enforces the minimum active-frame dwell for a call that ended faster
// than a person can perceive. Cancellation opts out: a cancelled turn must
// converge immediately rather than leave a spinner behind.
func (t *ToolEntry) presentationStatus(now time.Time) ToolStatus {
	if t == nil {
		return ToolPending
	}
	if t.Status == ToolRunning || t.Status == ToolPending || t.Status == ToolCancelled {
		return t.Status
	}
	if t.DwellUntil.IsZero() || !now.Before(t.DwellUntil) {
		return t.Status
	}
	return ToolRunning
}

// dwelling reports whether the terminal status is still behind the visual
// floor.
func (t *ToolEntry) dwelling(now time.Time) bool {
	return t != nil && t.presentationStatus(now) == ToolRunning &&
		t.Status != ToolRunning && t.Status != ToolPending
}

// reasoningPresentationOpen reports whether the collapsed trace must still
// animate at now. A closed trace keeps its spinner for the dwell floor, then
// becomes a static history row.
func (r *ReasoningEntry) reasoningPresentationOpen(now time.Time) bool {
	if r == nil {
		return false
	}
	if !r.Closed {
		return true
	}
	return !r.DwellUntil.IsZero() && now.Before(r.DwellUntil)
}

// anchor returns the first member of a run.
func (r *toolRun) anchor() *ToolEntry {
	if r == nil || len(r.members) == 0 {
		return nil
	}
	return r.members[0]
}

// expanded reports the run's presentation state.
func (r *toolRun) expanded() bool {
	return r != nil && r.isOpen
}

// settledAt reports whether every member has reached its terminal visual
// frame. A run with any live member stays rendered as individual rows.
func (r *toolRun) settledAt(now time.Time) bool {
	if r == nil || len(r.members) == 0 {
		return false
	}
	for _, member := range r.members {
		if member.presentationStatus(now) == ToolRunning || member.presentationStatus(now) == ToolPending {
			return false
		}
	}
	return true
}

// duration is the measured wall span of the batch. Concurrent members share
// time, so the span is the honest "in Xms" the footer reports; the sum would
// overstate elapsed time.
func (r *toolRun) duration() (time.Duration, bool) {
	if r == nil || len(r.members) == 0 {
		return 0, false
	}
	var first, last time.Time
	for _, member := range r.members {
		if member.StartedAt.IsZero() {
			continue
		}
		if first.IsZero() || member.StartedAt.Before(first) {
			first = member.StartedAt
		}
		end := member.EndedAt
		if end.IsZero() {
			// A member without a measured end contributes its start. The
			// settled footer measures the real end; a live tree must not make
			// its header width churn on every presentation tick.
			end = member.StartedAt
		}
		if last.IsZero() || end.After(last) {
			last = end
		}
	}
	if first.IsZero() || last.Before(first) {
		return 0, false
	}
	return last.Sub(first), true
}

// ShellStatus is where a "!" escape command is in its lifecycle.
type ShellStatus string

// Shell lifecycle states. They mirror the tool lifecycle so the two blocks
// read the same way.
const (
	// ShellRunning means the command is executing.
	ShellRunning ShellStatus = "running"
	// ShellDone means the command exited with status 0.
	ShellDone ShellStatus = "done"
	// ShellError means the command failed, was cancelled, or exited non-zero.
	ShellError ShellStatus = "error"
)

// ShellEntry is the live state of one "!" escape command.
//
// It is deliberately not a ToolEntry: the escape is typed by the human, runs
// outside the agent loop, and is never persisted or sent to the model, so it
// shares the lifecycle vocabulary without sharing the tool's semantics.
type ShellEntry struct {
	// Command is the raw command as typed, without the leading "!".
	Command string
	// Output is the combined stdout and stderr streamed so far.
	Output string
	// Status is the lifecycle position.
	Status ShellStatus
	// ExitCode is the process exit status; -1 when unknown or aborted.
	ExitCode int
	// Err carries a start/cancel failure, empty on a normal exit.
	Err string
	// StartedAt and Duration bound execution. Duration is the engine's own
	// measurement, so the rendered elapsed time is the process's, not the
	// UI's render cadence.
	StartedAt time.Time
	Duration  time.Duration
	// Truncated marks that Output hit the runner's cap.
	Truncated bool
	// Seq identifies the run, so a late chunk from an aborted command is
	// dropped instead of appending to a newer block.
	Seq int
}

// PendingApproval is a question the user must answer before a tool runs, or a
// proposal decision rendered through the same permission boundary.
type PendingApproval struct {
	// ToolName is the tool that wants to run. It is empty for a proposal,
	// whose Proposal and Reason carry the context instead.
	ToolName string
	// Prompt, when non-empty, is a shell-specific label shown above the call
	// in the dialog. It exists for the "!" shell escape, whose confirmation
	// is not a tool invocation.
	Prompt string
	// Reason is why the prompt appears, when the tool declared one.
	Reason string
	// Capability and Risk are the approval's metadata projection. Empty
	// values derive from Mutating, so a caller that predates the fields still
	// gets a truthful boundary description.
	Capability string
	Risk       string
	// Summary describes what this particular call will do. Approval uses the
	// full invocation so the dialog never asks for trust in a pre-truncated
	// command.
	Summary string
	// Action is the resolved, user-facing purpose of the call (for example
	// "Discover test/build commands in . (dry-run)"). It answers what the tool
	// will actually do, not just which capability class it belongs to.
	Action string
	// Expanded opens the full payload in the approval dialog. Collapsed mode
	// shows the first five display rows and a counter, so a long command never
	// hides its tail without a way to inspect it.
	Expanded bool
	// MutationPreview is the dedicated mutation preview, rendered separately
	// from Reason.
	MutationPreview agent.MutationPreview
	// Mutating marks a call that changes state (write, exec, destructive)
	// rather than reading. It is presentation only: it selects the frame
	// accent (rose vs amber), never the answer. The producer derives it from
	// the tool's declared tier, so the renderer never guesses from a name.
	Mutating bool
	// Choices are the offered answers.
	Choices []string
	// Cursor is the highlighted choice index.
	Cursor int
	// Proposal, when non-nil, marks this as a request-derived proposal rather
	// than a tool approval. It supplies the contextual question and the
	// resolutions; Choices mirrors the option labels so the existing
	// navigation and layout stay authoritative.
	Proposal *workspace.Proposal
	// Commit, when non-nil, marks this as the /commit proposal dialog. The
	// exact message and scope are rendered as dedicated rows in the same
	// permission surface.
	Commit *CommitProposalView
}

// IsProposal reports whether the pending question is a proposal decision.
func (p *PendingApproval) IsProposal() bool { return p != nil && p.Proposal != nil }

// Selected reports the currently highlighted choice.
func (p *PendingApproval) Selected() string {
	if p.Cursor < 0 || p.Cursor >= len(p.Choices) {
		return ""
	}
	return p.Choices[p.Cursor]
}

// Move shifts the cursor, stopping at either end.
//
// It deliberately does not wrap. Wrapping made every navigation key a way onto
// the affirmative choice: the cursor opens on the conservative option, and with
// two choices a forward move landed on the other index, so pressing Tab or an
// arrow to look around and then Enter reflexively ran the tool. Stopping at the
// ends keeps the conservative default the resting place, so the affirmative
// option is only ever reached by a deliberate move, never by wrap-around.
func (p *PendingApproval) Move(delta int) {
	if len(p.Choices) == 0 {
		p.Cursor = 0
		return
	}
	next := p.Cursor + delta
	if next < 0 {
		next = 0
	}
	if next >= len(p.Choices) {
		next = len(p.Choices) - 1
	}
	p.Cursor = next
}

// TransitionPrompt is a pending workspace-transition proposal: a request the
// classifier placed in a lower-authority workspace, awaiting the user's
// decision.
//
// It owns the keyboard while set, so no turn can start until it is resolved
// and nothing the model could do is attributed to the proposed workspace
// before the user accepts (I2, I4-I6). It is ephemeral: it never enters the
// transcript, history, or session, and it carries no probability — Strength
// is the classifier's evidence level (I12).
type TransitionPrompt struct {
	// Text is the turn awaiting the decision. It is replayed under whichever
	// workspace the decision leaves in force.
	Text string
	// Current and Proposed are workspace labels, e.g. "BUILD" and "ASK".
	Current  string
	Proposed string
	// CurrentAccent and ProposedAccent are the semantic accents for the two
	// workspaces, from the producer. They are presentation only.
	CurrentAccent  string
	ProposedAccent string
	// Intent is the classified request, e.g. "READ".
	Intent string
	// Strength is the classifier's evidence level, retained for diagnostics
	// and tests. It is deliberately not rendered: the dialog explains the
	// request in words, because a level is not a calibrated score and a
	// percentage would be fabricated (I12).
	Strength string
	// Question is the heading, e.g. "Switch to ASK?".
	Question string
	// Reason is the one-line explanation under the heading.
	Reason string
	// Automatic is true only for a control-plane execution-workspace handoff.
	// A prompt is only created for a human decision, so this is diagnostic.
	Automatic bool
	// Kind names the decision, e.g. "handoff".
	Kind string
	// Handoff carries the transition's carried-context and workspace facts for
	// the handoff kind. Nil for an ordinary narrowing transition.
	Handoff *HandoffView
	// Selection is the highlighted choice: 0 keeps the current workspace
	// (the conservative default), 1 accepts the proposed one.
	Selection int
}

// Selected reports whether the proposed transition is highlighted. The
// default is false: Enter alone never changes authority (I2).
func (t *TransitionPrompt) Selected() bool { return t.Selection == 1 }

// Move shifts the highlight, stopping at either end. Like PendingApproval it
// deliberately does not wrap, so an extra keypress cannot land on the
// authority-changing choice by accident.
func (t *TransitionPrompt) Move(delta int) {
	next := t.Selection + delta
	if next < 0 {
		next = 0
	}
	if next > 1 {
		next = 1
	}
	t.Selection = next
}

// Status is the persistent footer.
type Status struct {
	// Model is the model in use.
	Model string
	// Advisory is a short, non-blocking reliability note about the active
	// model, e.g. a small local model whose multi-step tool use may stall. It
	// never gates a capability. Empty hides the segment.
	Advisory string
	// Effort is the active thinking effort for the header badge, e.g. "max".
	// Empty hides the badge: the view never invents a level, and "off"
	// normalizes to empty since disabled thinking has no level to show.
	Effort string
	// ContextUsed and ContextWindow size the budget display.
	ContextUsed   int
	ContextWindow int
	// ContextKnown reports that ContextUsed is a real measurement for this
	// session. A resumed session starts false: the transcript is restored, but
	// provider usage was never persisted, so 0 would be a false measurement.
	ContextKnown bool
	// Busy marks that a turn is in flight.
	Busy bool
	// Spinner is the animation frame index; the caller owns advancing it.
	Spinner int
	// Cwd is the working directory shown in the status line. Empty hides it.
	Cwd string
	// Session names the session, e.g. "#12". Empty hides it.
	Session string
	// SessionTitle is the live session's navigation label. The composer border
	// renders it through promptopt.SanitizeTitle, so a manual rename is bounded
	// without rewriting the stored label here. Empty means the session has no
	// title yet; the border renders the "New Session" placeholder instead.
	SessionTitle string
	// SessionProtected marks the live session as retention-protected. The
	// composer border appends the discrete ★ marker after the label.
	SessionProtected bool
	// UsageText is the preformatted measured spend, e.g. "(0.02$)" or
	// "(free)". Empty hides it. The producer labels estimates; the view never
	// invents numbers, and an unknown price stays absent rather than rendering
	// as zero.
	UsageText string
	// Workspace is the execution authority label, e.g. "BUILD". Empty hides
	// it. It is authority identity, not decoration: it tells the user which
	// boundary the session is running under.
	Workspace string
	// WorkspaceAccent is the dark-screen semantic color for the workspace,
	// from workspace.Style(). The view prefers the theme-specific form when
	// the label is known; empty falls back to a neutral accent.
	WorkspaceAccent string
	// Autonomy is the execution policy in force ("manual" or "adaptive"). It
	// is orthogonal to Workspace: autonomy decides whether an already-
	// permitted action prompts, while the workspace decides what is permitted.
	Autonomy string
	// User is the project worker display name from the project-local metadata.
	// Empty hides it: the view never invents a name.
	User string
	// Greeting is the time-of-day greeting, e.g. "Good evening, Jack."
	Greeting string
	// GitBranch is the short branch name (or short SHA when detached).
	GitBranch string
	// GitStatus is the cleanliness summary, e.g. "clean" or "3 changed".
	GitStatus string
	// GitStaged, GitModified, and GitUntracked are the repository status
	// counts when GitKnown is set. They let /status name which kind of change
	// is present; unknown counts stay zero and GitKnown false, so the card
	// never fabricates a clean tree from a failed status read.
	GitStaged    int
	GitModified  int
	GitUntracked int
	GitKnown     bool
	// Ready is runtime readiness, e.g. "ready". Empty renders "ready".
	Ready string
	// Version is the binary version, e.g. "0.1.0-dev" or "v1.0.0". Empty
	// hides it: the header and the welcome frame show no version rather
	// than an invented one.
	Version string
	// UpdateAvailable is a newer release found by the background check,
	// e.g. "v1.2.3". Empty hides the hint. It is chrome, not transcript:
	// the notification never enters the conversation or the model context.
	UpdateAvailable string
	// UpdateRunning reports that an explicit /update is in flight. The header
	// then shows progress instead of the availability hint. It is chrome
	// only: agent turns, tools, and typing keep running normally.
	UpdateRunning bool
	// UpdateStage is the current explicit-update phase, e.g. "downloading".
	// Empty while no update is running.
	UpdateStage string
}

// ProviderWait is the live provider transport state.
//
// It is a projection of the loop's retry report, not a timer: Attempt,
// Attempts, Delay, and Status are measured by the loop. At anchors the
// countdown; the bar never substitutes render time for the measured start.
type ProviderWait struct {
	// Phase is requested, retrying, failed, or recovered.
	Phase string
	// Attempt is the failed or in-flight attempt number, 1-based.
	Attempt int
	// Attempts is the total attempts the retry policy allows.
	Attempts int
	// Delay is the measured backoff before the next attempt.
	Delay time.Duration
	// Status is the HTTP status when the provider supplied one.
	Status int
	// Message is the scrubbed transport failure for a terminal failure.
	Message string
	// At is when the transition was reported.
	At time.Time
}

// VersionLabel normalizes a raw version for display alongside the brand.
//
// It trims surrounding space, reports "" for unknown, and ensures the
// leading "v" ("1.0.0" becomes "v1.0.0", "v1.0.0" passes through), so every
// surface spells the release the same way without each call site repeating
// the rule.
func VersionLabel(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "v") {
		return v
	}
	return "v" + v
}

// Percent renders the context budget, or -1 when there is no window.
//
// A model with no published window must not render "0%", which would look like
// an empty context rather than an unknown one.
func (s Status) Percent() int {
	if s.ContextWindow <= 0 {
		return -1
	}
	if !s.ContextKnown && s.ContextUsed == 0 {
		// A restored transcript has no measured context. Rendering 0% would
		// claim an empty context the runtime never observed.
		return -1
	}
	return tokens.Percent(s.ContextUsed, s.ContextWindow)
}

// State is everything the view renders. It owns no terminal handles.
type State struct {
	// Entries are the transcript, oldest first.
	Entries []Entry
	// Status is the footer.
	Status Status
	// Browser is the live browser session the host last published. It is
	// presentation state only: the tool owns the process, and no authority or
	// evidence decision reads this field.
	Browser BrowserSession
	// ProviderWait is the current provider transport state while a turn runs.
	// Nil means no provider failure or retry is outstanding.
	ProviderWait *ProviderWait
	// UsageUnknown reports that this session's prior token usage is not
	// available. It is set when a stored transcript is resumed: usage was
	// never persisted, so reporting zero would be false precision.
	UsageUnknown bool
	// Tip is the rotating hint the composer paints ahead of the caret while
	// the input is empty. A submitted prompt advances it to the next curated
	// entry; repaints, resizes, and theme changes never shuffle it.
	Tip string
	// SuggestionText is the adaptive next-step ghost text, when the SUP worker
	// proposed one for SuggestionSeq. It is presentation-only: it never enters
	// the input buffer or the submission until the user accepts it.
	SuggestionText string
	// SuggestionSeq is the turn the cached suggestion belongs to. A late reply
	// from an older turn is dropped by comparing it with TurnSeq, while the
	// cache survives typing so an emptied composer restores the same ghost.
	SuggestionSeq int
	// SuggestionMode is the configured "off", "auto", or "always" policy for
	// requesting a suggestion after a settled turn.
	SuggestionMode string
	// Integrations is the sidebar's snapshot of active MCP and LSP
	// connections. It is a projection with no connection authority: the
	// managers remain the owners and the view never probes a server.
	Integrations []IntegrationStatus
	// Input is the text being composed.
	Input string
	// Cursor is the rune offset in Input where typing lands.
	Cursor int
	// ComposerScroll is the first display row of the composer's visible
	// window. It tracks the cursor when the input folds past maxComposerRows,
	// so the block cursor is always painted; zero shows the top rows.
	ComposerScroll int
	// Submitted remembers past prompts for history recall, oldest first.
	Submitted []string
	// HistCursor selects a Submitted entry, or -1 for the live input.
	HistCursor int
	// HistDraft stashes the live input while history is being browsed.
	HistDraft string
	// Pastes holds the payloads behind collapsed paste chips in Input. A chip
	// renders inline as "[Paste #N - K lines]" while its full text waits here
	// for submission; the payload is released once its label leaves Input.
	Pastes []PasteChip
	// NextPasteID numbers the next collapsed paste. It never reuses an id, so
	// a stale label can never resurrect a deleted payload.
	NextPasteID int
	// Queued holds prompts typed while a turn runs, in order. They submit
	// automatically when the turn completes.
	Queued []string
	// Scroll is how many lines above the bottom edge the viewport shows.
	// Zero follows the live edge. It is retained as the event-level mirror of
	// the user's scroll intent; TranscriptLayout is the geometry authority,
	// so this number is never interpreted as a terminal row.
	Scroll int
	// scrollIntent is the user's accumulated scroll distance, untouched by
	// output growth. The viewport tracker uses it to distinguish "the user
	// scrolled" from "content arrived while detached"; the Scroll mirror keeps
	// both effects for compatibility with callers that observe it.
	scrollIntent int
	// ScrollSeq advances only on an explicit scroll transition. The viewport
	// tracker treats it as the boundary between a user action and reflow.
	ScrollSeq int
	// Follow reports the viewport tracks new output. Scrolling up clears it;
	// scrolling back to the bottom restores it.
	Follow bool
	// Selection is the application-owned logical selection, or nil. Positions
	// name a block and a row inside it, never a terminal coordinate.
	Selection *Selection
	// CopyNotice is transient clipboard feedback, e.g. "Copied", shown in
	// the existing top header at the far right. It is ephemeral UI state
	// only: it never enters the document, the transcript, the session, the
	// runtime authority, or any execution state. It is set only after the
	// clipboard path reports success and clears automatically after
	// copyNoticeTTL. Empty means no confirmation is visible.
	CopyNotice string
	// CopyGen identifies the current clipboard confirmation generation. Every
	// successful copy increments it and schedules an expiry carrying that
	// generation; a stale expiry whose generation trails the current one is
	// ignored, so the latest copy always owns the visible lifetime.
	CopyGen uint64
	// InterruptConfirm marks the first Esc of a double-tap interrupt. It is
	// ephemeral UI state: it never cancels anything itself. While it is set
	// and a turn is running, the hint row asks for a second Esc; the second
	// Esc interrupts, and an expiry message clears it after
	// interruptConfirmTTL.
	InterruptConfirm bool
	// InterruptGen identifies the current double-tap generation. Every armed
	// confirmation increments it and schedules an expiry carrying that
	// generation; a stale expiry whose generation trails the current one is
	// ignored, so an old timer can never clear a newer confirmation.
	InterruptGen uint64
	// Width and Height are the terminal size in cells. Zero means unknown,
	// in which case the view renders everything without slicing.
	Width  int
	Height int
	// Theme is the effective appearance used for rendering: ThemeDark or
	// ThemeLight. Components consume this resolved value and never inspect
	// system configuration themselves.
	Theme string
	// ThemePreference is the stored choice: "auto", "dark", or "light". It is
	// deliberately separate from Theme so an auto preference survives a
	// resolution and a system appearance change never rewrites the choice.
	ThemePreference string
	// ThemeSource records where the effective appearance came from:
	// ThemeSourceSystem when auto detected the system, ThemeSourceExplicit
	// when the user forced a palette, and ThemeSourceFallback when auto could
	// not detect one and the deterministic dark fallback applied. It is
	// presentation metadata, never a claim that detection succeeded.
	ThemeSource string
	// Picker is the open selection overlay, or nil.
	Picker *PickerState
	// Plane is the open model control plane, or nil. It is the persistent
	// split-pane surface behind /model; the single-overlay Picker remains for
	// sessions, jobs, and the connect flow.
	Plane *ModelPlaneState
	// ConnectKey is the open /connect API-key modal, or nil. It is a working
	// modal like the Provider Manager: it owns the keyboard, edits a masked
	// buffer, and reports validation in place. The buffer never enters the
	// transcript, history, or a session.
	ConnectKey *ConnectKeyView
	// ConnOK and ConnDetail report the last connection probe. Unknown until
	// the first probe: the UI never blocks startup on network, and the header
	// hides an unknown connection rather than rendering a negative placeholder.
	// ConnChecking marks a probe in flight so the header can name it.
	ConnChecking bool
	ConnOK       bool
	ConnDetail   string
	// Pending is a non-nil approval prompt.
	Pending *PendingApproval
	// Commit is the /commit lifecycle, or nil when idle. It is the single
	// source the activity line, header, and tests read; the proposal payload
	// itself lives in the Program because it contains non-renderable state.
	Commit *CommitActivity
	// Compaction is the explicit /compact lifecycle, or nil when idle. It is
	// the single source the activity line reads while the command runs; the
	// terminal result is a deterministic transcript notice.
	Compaction *CompactionActivity
	// QuitConfirm is a non-nil quit-confirmation prompt opened by /q. It
	// reuses PendingApproval for its Yes/No choices so the conservative
	// default and the no-wrap navigation match the tool approval dialog.
	QuitConfirm *PendingApproval
	// UpdateRestart is the terminal state of a successful explicit /update,
	// or nil. The running process still executes the old binary, so the card
	// says a restart is required and waits for an explicit Enter before the
	// process exits. It never restarts automatically.
	UpdateRestart *UpdateRestartView
	// PostUpdate is the one-shot What's New acknowledgement for a pending
	// transition created by a successful update, or nil. It is only opened by
	// the host after verifying the persisted transition against the running
	// version; an UpdateFound observation never sets it.
	PostUpdate *PostUpdateView
	// Transition is a pending workspace-transition proposal, or nil. While
	// set it owns the keyboard and the decision surface: no turn may start
	// until the user accepts or rejects it, so no provider request, tool, or
	// mutation runs while it is unresolved (I4-I6). It is ephemeral and never
	// enters the transcript, history, or session.
	Transition *TransitionPrompt
	// Gym is the post-task learning question, or nil. It is a reflection
	// surface, not an execution gate: the task is already complete, and it
	// never withholds a tool or changes authority.
	Gym *GymPrompt
	// Permissions is the open authority selector, or nil. It is a modal
	// overlay like the picker: while set it owns the keyboard and the middle
	// of the screen, and confirming routes the chosen name through the
	// workspace owner rather than changing authority here.
	Permissions *PermissionsState
	// StatusModal is the open /status card, or nil. It is a read-only modal:
	// while set it owns the keyboard and the middle of the screen, and any
	// key dismisses it back to the composer. It is a snapshot taken when the
	// card opened, so it never enters the transcript, history, or session.
	StatusModal *StatusView
	// UsageModal is the open /usage inspector, or nil. It is the same
	// read-only modal family as StatusModal: any key dismisses it, and it
	// never enters the transcript, history, or session.
	UsageModal *UsageView
	// SessionModal is the open /sessions Session Manager, or nil. Unlike the
	// read-only cards it owns a working roster: while set it captures every
	// key, moves its own cursor, and dispatches write actions through the
	// program. It never enters the transcript, history, or session itself.
	SessionModal *SessionManagerState
	// HelpModal is the open Command & Help Center, or nil. It is the single
	// surface behind /help, /commands, the "?" shortcut, and ^p on a fresh
	// session. It is a working modal like the Session Manager: it owns the
	// keyboard, filters its roster live, and runs the highlighted command. It
	// never enters the transcript, history, or session itself.
	HelpModal *HelpCenterState
	// SettingsModal is the open /settings preferences surface, or nil. It is a
	// working modal: it owns the keyboard, toggles the preferences the host
	// exposes, and returns to the composer on close. It never enters the
	// transcript, history, or session.
	SettingsModal *SettingsState
	// TaskRailDisabled records the user's durable task-rail preference. The
	// zero value keeps the rail enabled; only an explicit setting or /settings
	// toggle suppresses it. The rail still stays hidden unless an open task has
	// at least one open todo.
	TaskRailDisabled bool
	// AgentTxPolicy projects the stored task-selection policy ("disabled",
	// "auto", or "enabled"). AgentTxStatus projects the effective runtime
	// boundary ("enabled", "disabled", "auto", "env override", or "fallback").
	// AgentTxLocked is true while an active transaction owns the workspace.
	AgentTxPolicy string
	AgentTxStatus string
	AgentTxLocked bool
	// AgentTxRun is the resolved per-run choice surfaced in the status/footer
	// while a turn runs and after it settles. Empty means no per-run choice
	// was advertised (disabled policy or an unsupported host).
	AgentTxRun string
	// AgentTxGuard is the pending uncommitted transaction warning shown before
	// a new task boundary detaches the active transaction pointer.
	AgentTxGuard *AgentTxGuardState
	// AgentTxPending is the distinct pending-transaction state. Its full count
	// badge belongs to the footer/verified strip; top chrome renders only the
	// compact active marker. It is independent of needs_review.
	AgentTxPending *AgentTxPendingState
	// FinalSyntaxExternalJSFallback records the opt-in non-cgo JS/TS
	// completion parser fallback. The host owns persistence and the checker
	// reads the live setting, so a settings toggle affects the next completion.
	FinalSyntaxExternalJSFallback bool
	// AutoPruneEnabled and KeepRecentMax record the durable transcript
	// cleanup preference. Pruning itself is owned by the host; these fields
	// only make /settings render and edit the configured values.
	AutoPruneEnabled bool
	KeepRecentMax    int
	// InfoModal is the open /info page, or nil. It is a read-only modal like
	// the /status card: any key dismisses it. It never enters the transcript,
	// history, or session.
	InfoModal *InfoView
	// InformationModal is an alias field for InfoModal, kept in sync.
	InformationModal *InformationView // ConnectModal is the open /connect Provider Manager, or nil. It is a
	// working modal like the Session Manager: it owns the keyboard, moves its
	// own cursor, and starts the guided setup for the highlighted provider. It
	// never enters the transcript, history, or session itself.
	ConnectModal *ConnectView
	// Diff is the open interactive diff inspector, or nil. It is a full-screen
	// modal overlay: while set it owns the keyboard and the pane area, and it
	// reads the repository through its own on-demand git driver. It never
	// enters the transcript, history, or session.
	Diff *diffview.Model
	// Quit is set once the session has been asked to exit.
	Quit bool
	// PaletteCursor selects within the inline palette (the "/" command,
	// "@" file, and "$" support suggestions share one overlay). It is derived
	// UI cursor state, reset whenever the input text itself changes.
	PaletteCursor int
	// PaletteHide dismisses the inline palette while keeping the typed text
	// (esc). Any input change shows it again.
	PaletteHide bool
	// PaletteFiles is the workspace roster the "@" trigger completes against,
	// installed by the owner. Paths are slash-relative; a trailing slash marks
	// a directory. Empty disables file completion.
	PaletteFiles []string
	// closedAssistant marks that the trailing assistant entry has ended, so
	// the next turn opens a new one.
	closedAssistant bool
	// footerEmitted records that the current turn already rendered its single
	// terminal footer. AssistantDone and TurnCancelled share the slot, so a
	// cancellation followed by a late completion cannot stack a second line.
	// A new prompt resets it.
	footerEmitted bool
	// task is the latest projected task state. The transcript keeps its
	// EntryTask for history and live mode; the sticky sidebar/header reads
	// this cached projection so a canvas frame never scans a long transcript
	// to find it. taskKnown distinguishes "no task" from "not scanned yet" so
	// an idle 10k-block transcript is not walked on every frame.
	task      *TaskProjection
	taskKnown bool
	// TaskRailObjectiveExpanded is the clicked disclosure state for the TASK
	// objective in the sidebar. TaskRailExpandedItems is a bitset of clicked
	// todo disclosures. Both are ephemeral presentation state: the runtime task
	// keeps the full objective and labels, and a session or task change clears
	// these so a new task never inherits the prior task's expansion.
	TaskRailObjectiveExpanded bool
	TaskRailExpandedItems     uint64
	// TaskRailHoverObjective and TaskHoverItem hold the transient hover preview
	// (TaskHoverItem is index+1; zero means no hovered item). Hovering reveals
	// the same full text as a click without persisting the expansion.
	TaskRailHoverObjective bool
	TaskHoverItem          int
	// Support reports that the ephemeral $sup surface is open. It is UI state
	// only: the workspace and session authority are unchanged while it is set
	// (§34). It is derived from SupportPanel: non-nil means open.
	Support bool
	// SupportPanel is the ephemeral support overlay. Non-nil while the
	// surface is open; nil after close discards it. It never enters the
	// normal transcript, history, or session.
	SupportPanel *SupportPanel
	// SupportSeq identifies the latest support turn. Support lifecycle
	// events carry it so a late event from an old support turn cannot
	// mutate the new one.
	SupportSeq int
	// TurnSeq identifies the latest turn. Lifecycle events carry it so a late
	// event from an old turn cannot mutate the new one.
	TurnSeq int
	// TurnStartedAt is when the current turn began, zero when unknown. It is
	// the authoritative start for the model-phase activity line: elapsed time
	// derives from it, never from render time, so the UI cannot invent a
	// duration the runtime did not measure.
	TurnStartedAt time.Time
	// TurnElapsed is the displayed duration of the turn in the bottom status
	// line. Frame ticks advance it while the turn runs; the terminal turn
	// event locks the measured final span so idle observation keeps the exact
	// execution time. A new prompt resets it to zero.
	TurnElapsed time.Duration
	// Cancelled records the current turn reached its terminal cancellation
	// state. It makes repeated cancels idempotent and lets late progress
	// events be dropped instead of resurrecting Running.
	Cancelled bool
	// OutputTokens counts estimated output tokens streamed this turn. It is
	// reset on every new turn and recomputed from the trailing assistant
	// text on each delta, so the activity line can report live progress
	// without inventing telemetry the runtime did not measure.
	OutputTokens int
	// SessionActive reports that a prompt has run in this session. It gates
	// progressive disclosure: while false the helper bar teaches the
	// shortcuts; once true it shows the measured session telemetry instead.
	SessionActive bool
	// SessionIn and SessionOut are cumulative per-session token counts from
	// the runtime's own ledger. Zero means unknown: the helper bar hides an
	// unmeasured counter rather than rendering a fabricated "0 in / 0 out".
	SessionIn  int
	SessionOut int
	// SessionElapsed is the measured session duration at the last telemetry
	// sample. It is stored rather than read at render time so Render stays
	// pure and deterministic.
	SessionElapsed time.Duration
	// nextBlockID and nextEntryRev allocate stable identities and dirty
	// tokens for transcript blocks. They never leave the UI state.
	nextBlockID  int
	nextEntryRev uint64
	// frame advances on every presentation tick. It is the repaint clock for
	// fades and dwell floors, independent of the slower spinner cadence.
	frame uint64
	// frameAt is the timestamp of the latest presentation tick. Renderers
	// read it instead of wall time so a tick produces one coherent frame;
	// zero falls back to time.Now for one-shot renders.
	frameAt time.Time
	// telemetry is the contextual live action phrase and its dwell anchor.
	// It is presentation state only: every frame re-derives the candidate
	// from the runtime, so the latch can delay pixels but never execution.
	telemetry telemetryStatus
	// animated names blocks whose projection changes with the frame: a new
	// block fading in, or a fast tool/reasoning block holding its dwell
	// frame. It stays small and is pruned when each effect settles.
	animated []int
	// dirty and dirtyReset are the layout cache's invalidation hints. They
	// record which blocks Apply changed, so a refresh does not have to scan
	// the whole document to find a single streamed block.
	dirty      []int
	dirtyReset bool
	// runningTools counts ToolRunning blocks. DeriveRuntime asks whether any
	// tool runs on every header render; without the counter an idle 10k-block
	// transcript would be scanned per frame. runtimeTracked distinguishes a
	// counter maintained by Apply from a hand-built fixture, which still falls
	// back to a scan.
	runningTools   int
	runtimeTracked bool
	// assistantText reports the most recent assistant entry has streamed
	// text. DeriveRuntime asks this on every busy frame; the flag keeps an
	// idle/tool-only history from being scanned for it.
	assistantText bool
}

// New returns an empty state.
func New() State {
	return State{
		HistCursor:      -1,
		Follow:          true,
		Theme:           ThemeDark,
		ThemePreference: config.DefaultThemePreference,
		ThemeSource:     ThemeSourceFallback,
		KeepRecentMax:   DefaultKeepRecentSessions,
		Tip:             firstHint(hintContextWelcome),
		SuggestionMode:  config.DefaultSuggestionMode,
	}
}

// sessionSlotID parses the "#N" slot label into the session id. It returns
// zero when no live slot is set, which also means no session-scoped event may
// claim the composer border.
func sessionSlotID(slot string) int64 {
	var id int64
	if _, err := fmt.Sscanf(strings.TrimSpace(slot), "#%d", &id); err != nil {
		return 0
	}
	return id
}

// Apply folds one event into the state.
//
// This is the only place a transition happens, which is what makes the
// behaviour testable without a terminal.
func (s *State) Apply(event Event) {
	if !s.runtimeTracked {
		// A fixture may have installed entries directly. Count once before
		// the incremental bookkeeping takes over.
		s.runningTools = 0
		s.assistantText = false
		for i := range s.Entries {
			if s.Entries[i].Kind == EntryTool && s.Entries[i].Tool != nil && s.Entries[i].Tool.Status == ToolRunning {
				s.runningTools++
			}
		}
		for i := len(s.Entries) - 1; i >= 0; i-- {
			if s.Entries[i].Kind == EntryAssistant {
				s.assistantText = s.Entries[i].AssistantText != "" && !s.Entries[i].Provisional
				break
			}
		}
		for i := len(s.Entries) - 1; i >= 0; i-- {
			if s.Entries[i].Kind == EntryTask && s.Entries[i].Task != nil && s.Entries[i].Task.ID != "" {
				s.task = s.Entries[i].Task
				break
			}
		}
		s.taskKnown = true
		s.runtimeTracked = true
	}
	switch e := event.(type) {
	case FrameTick:
		at := e.At
		if at.IsZero() {
			at = time.Now()
		}
		if !s.frameAt.IsZero() && at.Before(s.frameAt) {
			at = s.frameAt
		}
		s.frame++
		s.frameAt = at
		// The bottom status line counts up from the turn's measured start.
		// Ticks are the only live clock: a render never substitutes wall time.
		if s.Status.Busy && !s.TurnStartedAt.IsZero() {
			if elapsed := at.Sub(s.TurnStartedAt); elapsed >= 0 {
				s.TurnElapsed = elapsed
			}
		}
		s.advancePresentation(at)
		s.advanceAnswerReveal(at)
		s.noteTelemetryStatus(at)

	case UserSubmitted:
		seq := e.Seq
		if seq == 0 {
			seq = s.TurnSeq + 1
		}
		s.TurnSeq = seq
		s.Cancelled = false
		s.ProviderWait = nil
		s.footerEmitted = false
		s.TurnStartedAt = e.At
		s.AgentTxRun = ""
		s.resetTelemetryStatus()
		// A new execution phase clears the previous turn's ghost cache. The
		// worker result is also sequence-checked, so a late reply cannot
		// resurrect text for the turn that just ended.
		s.SuggestionText = ""
		s.SuggestionSeq = 0
		// A new prompt starts a fresh measured turn in the bottom status line.
		s.TurnElapsed = 0
		// A resolved decision never outlives the turn it was made for: a new
		// turn supersedes any proposal still held (I: stale state cannot
		// survive into another turn).
		s.Transition = nil
		s.Gym = nil
		s.pushEntry(Entry{Kind: EntryUser, UserText: e.Text, AppearedAt: e.At})
		s.Input = ""
		s.Cursor = 0
		s.Pastes = nil
		// Each submitted prompt advances the composer's placeholder hint
		// within the authority that now owns the next prompt, so the next
		// empty composer teaches a different, relevant binding.
		s.Tip = s.nextHintFor()
		s.Status.Busy = true
		// The prompt joins recallable history. Consecutive duplicates are
		// collapsed so holding enter does not flood the history.
		if len(s.Submitted) == 0 || s.Submitted[len(s.Submitted)-1] != e.Text {
			s.Submitted = append(s.Submitted, e.Text)
		}
		s.HistCursor = -1
		s.HistDraft = ""
		s.OutputTokens = 0
		// The first prompt flips the helper bar from shortcuts to telemetry;
		// a run that later clears returns it to the clean state.
		s.SessionActive = true
		s.Selection = nil
		s.growScroll(countLines(e.Text))

	case ReasoningDelta:
		if e.Seq != 0 && e.Seq != s.TurnSeq {
			return
		}
		if s.Cancelled {
			return
		}
		s.ProviderWait = nil
		s.appendReasoning(e.Text, e.At)
		s.growScroll(strings.Count(e.Text, "\n"))
		s.noteTelemetryStatus(e.At)

	case AssistantDelta:
		if e.Seq != 0 && e.Seq != s.TurnSeq {
			return
		}
		if s.Cancelled {
			return
		}
		s.ProviderWait = nil
		// Visible text ends any open reasoning trace: the model has moved from
		// thinking to answering, so the collapsed block must stop claiming to
		// be live.
		s.closeReasoning(e.At)
		s.appendAssistant(e.Text, e.At)
		s.OutputTokens = s.currentOutputTokens()
		// The candidate is buffered, not painted; its line count must not
		// move a viewport the reader is using for the tool trace. The
		// committed text grows the scroll on reconcile.
		s.noteTelemetryStatus(e.At)

	case AssistantReconcile:
		// The stream closed. The runtime either accepted the text as a
		// publishable answer or withdrew it as tool narration / a rejected
		// draft. The exact text replaces the buffered accumulation, so a
		// dropped delta or a finalized rewrite cannot leave a partial block
		// or a duplicated tail.
		if e.Seq != 0 && e.Seq != s.TurnSeq {
			return
		}
		if s.Cancelled {
			return
		}
		// A disposition is the control plane's authoritative answer boundary.
		// Reconcile the open trace here, before the answer (or its withdrawal)
		// becomes visible, so no frame can show Thought ACTIVE beside a final
		// answer. This is a lifecycle transition, not a renderer guess.
		s.reconcileReasoning(e.At)
		if e.Answer != agent.AnswerCommitted {
			// Only the response transaction's committed answer may settle the
			// buffered candidate as an answer. A terminal refusal keeps its
			// text for display. A superseded candidate is an internal repair
			// step: it is withdrawn from the transcript while its lineage stays
			// audit-only. Narration is not a candidate and is withdrawn too.
			if e.Answer == agent.AnswerSuperseded {
				s.supersedeCandidate(e.Text, e.At)
				return
			}
			if e.Answer == agent.AnswerRejected {
				if s.lastProvisionalAssistant() < 0 {
					s.appendWithheldAssistant(e.Text, e.Reason, e.At)
					return
				}
				s.discardProvisionalAssistant(e.At, e.Reason)
				return
			}
			s.discardProvisionalAssistant(e.At, "")
			return
		}
		s.settleAssistant(e.Text, e.At)
		s.OutputTokens = s.currentOutputTokens()
		if e.At.IsZero() {
			// No reveal clock: the full text is visible in this frame, so a
			// detached viewport must account for all of it now. A settled
			// answer with a clock grows Scroll as the reveal becomes visible.
			s.growScroll(strings.Count(e.Text, "\n"))
		}
		s.noteTelemetryStatus(e.At)

	case ConclusionPublished:
		if e.Seq != 0 && e.Seq != s.TurnSeq {
			return
		}
		if s.Cancelled {
			return
		}
		text := conclusionAnswerText(e.Conclusion)
		if strings.TrimSpace(text) == "" {
			return
		}
		s.ProviderWait = nil
		// The conclusion closes the turn's reasoning and answer boundary. It
		// is a new block, never an extension of a buffered candidate: a
		// publication decision has already settled that candidate.
		s.reconcileReasoning(e.At)
		s.closedAssistant = true
		s.pushEntry(Entry{
			Kind: EntryAssistant, AssistantText: text, Runtime: true, AppearedAt: e.At,
		})
		s.assistantText = true
		s.growScroll(countLines(text))

	case SuggestionProposed:
		// The worker's reply is authoritative only for the turn it was asked
		// for, and only while that turn is settled. A reply that crosses a new
		// turn boundary or a cancellation is discarded, never applied late.
		if e.Seq == 0 || e.Seq != s.TurnSeq || s.Status.Busy || s.Cancelled {
			return
		}
		text := sanitizeInline(strings.TrimSpace(e.Text))
		if text == "" {
			return
		}
		s.SuggestionText = text
		s.SuggestionSeq = e.Seq

	case SuggestionCleared:
		s.SuggestionText = ""
		s.SuggestionSeq = 0

	case AssistantDone:
		// A turn boundary supersedes any pending proposal. A proposal can
		// never be open while a turn runs, so this only ever drops state a
		// resolved decision should already have cleared.
		s.Transition = nil
		if e.Seq != 0 && e.Seq != s.TurnSeq {
			return
		}
		s.ProviderWait = nil
		// The run is terminal: every transient activity it owns converges
		// before the footer lands. A dropped finish event or an unclassified
		// trace must not survive as an orphaned spinner.
		s.convergeTransientActivities(e.At)
		// No reconcile arrived, so no publication decision classified this
		// candidate. It is discarded rather than promoted to an answer.
		s.discardProvisionalAssistants(e.At, "")
		if open := s.openAssistant(); open >= 0 {
			// A turn boundary is final: no reconcile is coming, so the
			// accumulated text is the settled answer and may enter scrollback.
			s.closedAssistant = true
			at := e.At
			if at.IsZero() {
				at = time.Now()
			}
			s.Entries[open].FinalLineAt = at
			s.bumpEntry(open)
			s.markAnimated(open)
		}
		s.Status.Busy = false
		// Freeze the measured span so idle observation keeps the exact time.
		s.lockTurnElapsed(e.At)
		// A trailing tool batch becomes a compact telemetry footer only once
		// the turn has settled; until then another call may still join it.
		s.bumpTailToolRun()
		// The stream is settled now, so the turn's single terminal footer
		// lands at the true tail of the output. If cancellation already
		// closed this turn, refresh that footer's pending transaction handoff
		// instead of leaving stale or empty manual actions behind.
		if s.footerEmitted {
			if e.Footer != nil {
				s.updateLastFooterPendingTx(e.Footer.PendingTx, e.Footer.PendingTxID, e.Footer.PendingTxIDs, e.Footer.PendingTxForeign)
			}
		} else {
			s.appendTurnFooter(e.Footer, e.At)
		}
		s.resetTelemetryStatus()

	case TurnCancelled:
		// The same turn-boundary rule as AssistantDone: a cancellation can
		// never race an open proposal, because no turn runs while one is open.
		s.Transition = nil
		if e.Seq != 0 && e.Seq != s.TurnSeq {
			return
		}
		if s.Cancelled {
			if e.PendingTx != "" || e.PendingTxID != "" || len(e.PendingTxIDs) > 0 {
				s.updateLastFooterPendingTx(e.PendingTx, e.PendingTxID, e.PendingTxIDs, e.PendingTxForeign)
			}
			return
		}
		s.Cancelled = true
		s.Status.Busy = false
		s.ProviderWait = nil
		s.lockTurnElapsed(e.At)
		s.Queued = nil
		// Cancellation is a deliberate abort: no dwell floor may leave a
		// spinner behind after the turn has converged to cancelled.
		s.reconcileReasoning(e.At)
		// A partial stream is not an answer; the human stopped the turn before
		// any publication decision. Keep what they saw as one display-only
		// draft and name the interruption, rather than sealing it as a result.
		s.discardProvisionalAssistants(e.At, "the turn was interrupted")
		if open := s.openAssistant(); open >= 0 {
			// The partial draft is settled for display and may be sealed.
			s.closedAssistant = true
		}
		for i := range s.Entries {
			entry := &s.Entries[i]
			if entry.Kind != EntryTool || entry.Tool == nil {
				continue
			}
			if entry.Tool.Status == ToolRunning || entry.Tool.Status == ToolPending {
				entry.Tool.Status = ToolCancelled
				entry.Tool.Streaming = false
				entry.Tool.Summary = "cancelled"
				entry.Tool.Text = "cancelled"
				entry.Tool.EndedAt = e.At
				entry.Tool.DwellUntil = time.Time{}
				s.bumpEntry(i)
				continue
			}
			if !entry.Tool.DwellUntil.IsZero() {
				entry.Tool.DwellUntil = time.Time{}
				s.bumpEntry(i)
			}
		}
		s.runningTools = 0
		s.bumpTailToolRun()
		s.appendTurnFooter(&TurnFooter{
			Kind:             FooterCancelled,
			PendingTx:        e.PendingTx,
			PendingTxID:      e.PendingTxID,
			PendingTxIDs:     append([]string(nil), e.PendingTxIDs...),
			PendingTxForeign: e.PendingTxForeign,
		}, e.At)
		s.resetTelemetryStatus()

	case BrowserSessionChanged:
		s.Browser = e.Session
		s.dirtyReset = true

	case ToolStarted:
		if e.Seq != 0 && e.Seq != s.TurnSeq {
			return
		}
		if s.Cancelled {
			return
		}
		// A streamed call is content: the provider is answering, so the
		// transport wait ends even though no text or reasoning arrived.
		s.ProviderWait = nil
		// An action ends any open reasoning trace: the model stopped thinking
		// and asked the runtime to do something.
		s.closeReasoning(e.At)
		// A second announcement for the same call updates nothing: an
		// empty partial report must never open a duplicate block next to
		// the running one.
		if existing := s.tool(e.ID); existing != nil {
			return
		}
		invocation := e.Invocation
		if invocation == "" {
			invocation = e.Summary
		}
		tool := &ToolEntry{
			ID:         e.ID,
			Name:       e.Name,
			Status:     ToolRunning,
			Invocation: invocation,
			Summary:    e.Summary,
			StartedAt:  e.At,
		}
		// Adjacent calls are one compact action batch. The group is purely a
		// projection: each member keeps its own lifecycle and result.
		if previous := s.tailToolEntry(); previous != nil {
			if previous.run == nil {
				previous.run = &toolRun{
					members:    []*ToolEntry{previous},
					start:      len(s.Entries) - 1,
					phaseStart: s.Status.Workspace,
				}
			}
			tool.run = previous.run
			tool.run.members = append(tool.run.members, tool)
		} else {
			tool.run = &toolRun{
				members:    []*ToolEntry{tool},
				start:      len(s.Entries),
				phaseStart: s.Status.Workspace,
			}
		}
		s.Entries = append(s.Entries, Entry{Kind: EntryTool, Tool: tool, AppearedAt: e.At})
		s.assignIdentity(len(s.Entries) - 1)
		tool.run.end = len(s.Entries) - 1
		s.markAnimated(len(s.Entries) - 1)
		s.markAnimated(tool.run.start)
		s.runningTools++
		s.growScroll(1)
		s.noteTelemetryStatus(e.At)

	case ToolPreview:
		if e.Seq != 0 && e.Seq != s.TurnSeq {
			return
		}
		if s.Cancelled {
			return
		}
		// A preview updates the summary of a *running* call only. Once a call
		// has finished, a late preview would resurrect stale progress on top
		// of the real outcome.
		if idx := s.toolIndex(e.ID); idx >= 0 && s.Entries[idx].Tool != nil && s.Entries[idx].Tool.Status == ToolRunning {
			s.Entries[idx].Tool.Summary = e.Summary
			s.Entries[idx].Tool.Streaming = true
			s.bumpEntry(idx)
		}

	case ToolFinished:
		if e.Seq != 0 && e.Seq != s.TurnSeq {
			return
		}
		if s.Cancelled {
			return
		}
		idx := s.toolIndex(e.ID)
		if idx < 0 {
			return
		}
		tool := s.Entries[idx].Tool
		if tool.Status == ToolRunning && s.runningTools > 0 {
			s.runningTools--
		}
		tool.EndedAt = e.At
		// A call that finished inside the human perception floor keeps its
		// executing frame for the remainder of the floor. Its status, result,
		// and duration are already terminal; only the pixels wait.
		tool.DwellUntil = dwellUntil(tool.StartedAt, e.At)
		// The outcome replaces the running summary, but the invocation
		// stays: the badge keeps saying what ran while the summary line
		// says what it produced.
		tool.Summary = e.Summary
		tool.Streaming = false
		tool.Text = e.Text
		tool.Diff = e.Diff
		tool.Path = e.Path
		tool.Operation = e.Operation
		tool.Truncated = e.Truncated
		tool.Chart = e.Chart
		tool.Browser = e.Browser
		tool.TxPreview = e.TxPreview
		tool.TxPreviewBulkExpanded = false
		switch {
		case e.Guarded:
			tool.Status = ToolGuarded
		case e.Declined:
			tool.Status = ToolDeclined
		case e.IsError:
			tool.Status = ToolError
		default:
			tool.Status = ToolDone
		}
		if tool.revealsArtifact() {
			// A diff, chart, or transaction preview is the artifact of the
			// call, not hidden detail. The renderer bounds the rows, so a
			// large change cannot flood the transcript. The same rule opens a
			// batch that contains it, or the artifact would be invisible
			// behind a collapsed footer. A tx preview opens the batch without
			// expanding the bash row's raw stdout body.
			if tool.revealsBody() {
				tool.Expanded = true
			}
			if tool.run != nil {
				tool.run.isOpen = true
			}
		}
		if tool.run != nil {
			// Record the authority the batch actually ended under. A
			// workspace transition between calls is data, not an authority
			// change made by the renderer.
			if tool.run.phaseStart == "" {
				tool.run.phaseStart = s.Status.Workspace
			}
			tool.run.phaseEnd = s.Status.Workspace
		}
		s.bumpEntry(idx)
		s.bumpToolRun(tool.run)
		s.markAnimated(idx)
		if tool.run != nil {
			s.markAnimated(tool.run.start)
		}
		s.growScroll(countLines(e.Text) + 1)
		s.noteTelemetryStatus(e.At)

	case ToolToggled:
		// Expansion is presentation-only: flipping it never re-runs the
		// tool, mutates its result, or touches approval state. For a batch,
		// the last member is the Ctrl+O target and owns the group's flag; all
		// members are dirtied because the anchor renders every tree row.
		if idx := s.toolIndex(e.ID); idx >= 0 {
			tool := s.Entries[idx].Tool
			if tool.run != nil && len(tool.run.members) > 1 &&
				toolRunGroupEligible(*s, tool.run) {
				tool.run.isOpen = !tool.run.isOpen
				// A tree opens with each node at its own disclosure default:
				// artifact bodies (a diff or chart) are the content the call
				// produced, while ordinary output stays compact until asked
				// for. This is a projection rule, never execution state.
				if tool.run.isOpen {
					for _, member := range tool.run.members {
						member.Expanded = member.revealsBody()
						if member.TxPreview != nil {
							member.TxPreviewBulkExpanded = member.Expanded
						}
					}
				}
				s.bumpToolRun(tool.run)
				return
			}
			tool.Expanded = !tool.Expanded
			if tool.TxPreview != nil {
				tool.TxPreviewBulkExpanded = tool.Expanded
			}
			s.bumpEntry(idx)
		}

	case ToolNodeToggled:
		// The tree's macro disclosure and a node's body are independent. A
		// node toggle is accepted only while its run is open, so a collapsed
		// batch can never hide an expanded body behind the footer.
		if idx := s.toolIndex(e.ID); idx >= 0 {
			tool := s.Entries[idx].Tool
			if tool.run == nil || !tool.run.expanded() {
				return
			}
			if !toolExpandable(tool) && tool.Status != ToolRunning {
				return
			}
			tool.Expanded = !tool.Expanded
			if tool.TxPreview != nil {
				tool.TxPreviewBulkExpanded = tool.Expanded
			}
			s.bumpToolRun(tool.run)
		}

	case ReasoningToggled:
		// Reasoning expansion is the same presentation-only contract as a
		// tool body: it changes what is visible, never what ran.
		if idx := s.BlockIndex(e.ID); idx >= 0 && s.Entries[idx].Kind == EntryReasoning && s.Entries[idx].Reasoning != nil {
			s.Entries[idx].Reasoning.Expanded = !s.Entries[idx].Reasoning.Expanded
			s.bumpEntry(idx)
		}

	case ShellStarted:
		s.Entries = append(s.Entries, Entry{Kind: EntryShell, Shell: &ShellEntry{
			Command:   e.Command,
			Status:    ShellRunning,
			Seq:       e.Seq,
			StartedAt: e.At,
		}, AppearedAt: e.At})
		s.assignIdentity(len(s.Entries) - 1)
		s.growScroll(1)

	case ShellDelta:
		shell := s.shell(e.Seq)
		if shell == nil || shell.Status != ShellRunning {
			return
		}
		shell.Output += e.Text
		if idx := s.shellIndex(e.Seq); idx >= 0 {
			s.bumpEntry(idx)
		}
		s.growScroll(strings.Count(e.Text, "\n"))

	case ShellFinished:
		idx := s.shellIndex(e.Seq)
		if idx < 0 {
			return
		}
		shell := s.Entries[idx].Shell
		shell.Duration = e.Duration
		shell.ExitCode = e.ExitCode
		shell.Truncated = e.Truncated
		shell.Err = e.Err
		switch {
		case e.Err != "", e.ExitCode != 0:
			shell.Status = ShellError
		default:
			shell.Status = ShellDone
		}
		s.bumpEntry(idx)
		s.growScroll(1)

	case ChartShown:
		// A chart is an ordinary owned transcript block: it participates in
		// scrolling, selection, resize reflow, and live mode through the same
		// document path as every other block.
		input := e.Input
		s.pushEntry(Entry{Kind: EntryChart, Chart: &input, AppearedAt: e.At})
		s.growScroll(8)

	case Notice:
		s.pushEntry(Entry{Kind: EntryNotice, Notice: e.Text})
		s.growScroll(countLines(e.Text))

	case UpdateFound:
		// Availability is chrome, not conversation: it must never enter the
		// transcript, the session store, or the model's context. An empty
		// version is ignored rather than clearing an existing hint, so a
		// failed or empty refresh cannot erase a real observation.
		if version := strings.TrimSpace(e.Version); version != "" {
			s.Status.UpdateAvailable = VersionLabel(version)
		}

	case UpdateStarted:
		s.Status.UpdateRunning = true
		s.Status.UpdateStage = "checking for updates"

	case UpdateProgress:
		if !s.Status.UpdateRunning {
			return
		}
		if stage := strings.TrimSpace(e.Stage); stage != "" {
			s.Status.UpdateStage = stage
		}

	case UpdateFinished:
		s.Status.UpdateRunning = false
		s.Status.UpdateStage = ""
		// Only a real outcome invalidates the observation. A failure leaves
		// the hint intact because the newer release is still known to exist.
		if e.Err == "" && (e.InstalledVersion != "" || e.AlreadyCurrent) {
			s.Status.UpdateAvailable = ""
		}
		// The installed binary is durable, but this process is still the old
		// one. The card must stay until the user explicitly presses Enter.
		if e.Err == "" && !e.AlreadyCurrent && strings.TrimSpace(e.InstalledVersion) != "" {
			s.UpdateRestart = &UpdateRestartView{Version: VersionLabel(e.InstalledVersion)}
		}

	case PostUpdateOpened:
		notice := e.Notice
		notice.Version = strings.TrimSpace(notice.Version)
		notice.Title = strings.TrimSpace(notice.Title)
		notice.URL = strings.TrimSpace(notice.URL)
		notice.LinkErr = ""
		notice.Cursor = 0
		notice.Changes = append([]PostUpdateChange(nil), notice.Changes...)
		resetPostUpdateCursor(&notice)
		s.PostUpdate = &notice

	case PostUpdateMoved:
		movePostUpdateCursor(s.PostUpdate, e.Delta)

	case PostUpdateLinkFocused:
		focusPostUpdateLink(s.PostUpdate)

	case PostUpdateLinkFailed:
		if s.PostUpdate != nil {
			s.PostUpdate.LinkErr = strings.TrimSpace(e.Err)
		}

	case PostUpdateAcknowledged:
		s.PostUpdate = nil

	case PostUpdateAckFailed:
		if s.PostUpdate != nil {
			s.PostUpdate.Err = strings.TrimSpace(e.Err)
		}

	case TaskCleared:
		// A turn-attributed clear from a previous turn must not clear the task
		// the user is already working on.
		if e.Seq != 0 && e.Seq != s.TurnSeq {
			return
		}
		// A new session starts without a live task. The previous task block,
		// when present, is transcript history; the sticky header must not keep
		// claiming an objective this session does not own.
		s.task = nil
		s.taskKnown = true
		s.TaskRailObjectiveExpanded = false
		s.TaskRailExpandedItems = 0
		s.TaskRailHoverObjective = false
		s.TaskHoverItem = 0

	case TaskSidebarToggled:
		if e.Item < 0 {
			s.TaskRailObjectiveExpanded = !s.TaskRailObjectiveExpanded
		} else if e.Item < 64 {
			s.TaskRailExpandedItems ^= uint64(1) << uint(e.Item)
		}

	case TaskSidebarHover:
		s.TaskRailHoverObjective = e.Target < 0
		if e.Target > 0 {
			s.TaskHoverItem = e.Target
		} else {
			s.TaskHoverItem = 0
		}

	case TaskProjected:
		// A turn-attributed projection from an older turn must not replace the
		// task surface after the user moved on (for example, an ASK completion
		// landing while BUILD prompts are already being submitted).
		if e.Seq != 0 && e.Seq != s.TurnSeq {
			return
		}
		// The projection replaces the current task block in place, so a long
		// turn does not stack a fresh panel on every todo change. A dropped
		// empty projection keeps the previous one rather than blanking it.
		if e.Projection.ID == "" {
			return
		}
		projection := e.Projection
		if s.task == nil || s.task.ID != projection.ID {
			s.TaskRailObjectiveExpanded = false
			s.TaskRailExpandedItems = 0
			s.TaskRailHoverObjective = false
			s.TaskHoverItem = 0
		}
		s.task = &projection
		s.taskKnown = true
		index := -1
		for i := len(s.Entries) - 1; i >= 0; i-- {
			if s.Entries[i].Kind == EntryTask {
				index = i
				break
			}
		}
		if index >= 0 {
			s.Entries[index].Task = &projection
			s.bumpEntry(index)
		} else if !s.insertBeforeTrailingFooter(Entry{Kind: EntryTask, Task: &projection}) {
			s.Entries = append(s.Entries, Entry{Kind: EntryTask, Task: &projection})
			s.assignIdentity(len(s.Entries) - 1)
		}
		s.growScroll(len(projection.Items) + 2)

	case HistoryReplaced:
		// A resumed session continues rather than restarts: the replayed
		// transcript replaces the view outright. It is a fresh session
		// boundary, so the progressive-disclosure telemetry restarts clean:
		// the prior session's token counts and clock do not belong to it.
		s.replaceEntries(e.Entries)
		// A session boundary during a live turn must not erase the transport
		// state that turn is in: the provider is still streaming, and clearing
		// it makes the bar fall back to "preparing workspace" for as long as
		// the provider stays silent. An idle boundary still clears the prior
		// session's wait.
		if !s.Status.Busy {
			s.ProviderWait = nil
		}
		s.task = nil
		s.taskKnown = false
		s.task = latestTaskProjection(s)
		s.taskKnown = true
		s.TaskRailObjectiveExpanded = false
		s.TaskRailExpandedItems = 0
		s.TaskRailHoverObjective = false
		s.TaskHoverItem = 0
		// A session boundary invalidates the prior session's turn identities:
		// late events from a turn that belonged to the old session must not
		// apply to this transcript.
		s.TurnSeq = 0
		s.closedAssistant = true
		s.footerEmitted = false
		s.OutputTokens = 0
		s.Transition = nil
		s.Gym = nil
		s.Selection = nil
		// A transient clipboard confirmation never survives a session
		// boundary: the selection it confirmed no longer exists.
		s.CopyNotice = ""
		s.Scroll = 0
		s.scrollIntent = 0
		s.ScrollSeq++
		s.Follow = true
		s.resetSessionMetrics()
		s.resetTelemetryStatus()
		// A waiting or terminal commit phase belongs to the session that
		// produced it. An execution already in flight stays visible so its
		// real result is reported rather than silently swallowed.
		if !s.CommitActive() {
			s.Commit = nil
		}

	case IntegrationsUpdated:
		// A complete snapshot, not a delta: the sidebar never has to
		// reconcile stale rows after a server is disabled or a language
		// server exits.
		s.Integrations = append([]IntegrationStatus(nil), e.Items...)

	case ProviderStatusEvent:
		if e.Seq != 0 && e.Seq != s.TurnSeq {
			return
		}
		// A transport transition is immediate: it must not wait behind the
		// presentation dwell that smooths tool phrases.
		s.telemetry = telemetryStatus{}
		if e.Phase == "" {
			s.ProviderWait = nil
			break
		}
		// Every reported phase is a wait the runtime is actually in, including
		// "streaming": the request was accepted and the stream is open, but no
		// content has arrived. Clearing it there left the turn looking like
		// workspace preparation for as long as the model stayed silent.
		s.ProviderWait = &ProviderWait{
			Phase: e.Phase, Attempt: e.Attempt, Attempts: e.Attempts,
			Delay: e.Delay, Status: e.Status, Message: e.Message, At: e.At,
		}

	case ContextUpdated:
		s.Status.ContextUsed = e.Used
		s.Status.ContextWindow = e.Window
		s.Status.ContextKnown = true

	case UsageUnknown:
		s.UsageUnknown = true
		s.Status.ContextKnown = false
		s.Status.ContextUsed = 0

	case UsageKnown:
		s.UsageUnknown = false

	case ModelEffortUpdated:
		s.Status.Effort = NormalizeEffort(e.Effort)

	case ModelUpdated:
		s.Status.Model = strings.TrimSpace(e.Model)

	case SessionMetricsUpdated:
		s.SessionIn = e.Input
		s.SessionOut = e.Output
		s.SessionElapsed = e.Elapsed

	case Compacted:
		// Compaction is announced as a notice, never silently: the user must
		// be able to tell that history was summarised rather than lost.
		s.Entries = append(s.Entries, Entry{
			Kind:   EntryNotice,
			Notice: fmt.Sprintf("context compacted: %d messages summarised, %d retained", e.Messages, e.Retained),
		})
		s.assignIdentity(len(s.Entries) - 1)
		s.Status.ContextUsed = e.AfterTokens
		s.Status.ContextWindow = e.Window
		s.Status.ContextKnown = true
		s.growScroll(1)

	case CompactionChanged:
		if e.Phase == CompactionRunning {
			s.Compaction = &CompactionActivity{Phase: e.Phase, StartedAt: e.At}
		} else {
			s.Compaction = nil
		}
		s.noteTelemetryStatus(e.At)

	case CommitChanged:
		if e.Phase == CommitIdle {
			s.Commit = nil
			break
		}
		started := e.At
		if started.IsZero() && s.Commit != nil {
			// A transition that names no new start keeps the phase's real
			// start time; substituting render time would fabricate elapsed.
			started = s.Commit.StartedAt
		}
		s.Commit = &CommitActivity{Phase: e.Phase, StartedAt: started, Text: e.Text}
		s.noteTelemetryStatus(started)

	case ApprovalAsked:
		s.Pending = &PendingApproval{
			ToolName:        e.ToolName,
			Prompt:          e.Prompt,
			Reason:          e.Reason,
			Capability:      e.Capability,
			Risk:            e.Risk,
			Summary:         e.Summary,
			Action:          e.Action,
			MutationPreview: e.MutationPreview,
			Mutating:        e.Mutating,
			Expanded:        e.Expanded,
			Choices:         e.Choices,
			Cursor:          defaultApprovalSelection(e.Choices),
			Proposal:        e.Proposal,
			Commit:          e.Commit,
		}
		s.noteTelemetryStatus(time.Time{})

	case ApprovalMoved:
		if s.Pending != nil {
			s.Pending.Move(e.Delta)
		}

	case ApprovalToggled:
		if s.Pending != nil {
			s.Pending.Expanded = !s.Pending.Expanded
		}

	case ApprovalAnswered:
		s.Pending = nil
		s.noteTelemetryStatus(time.Time{})

	case QuitConfirmOpened:
		s.QuitConfirm = &PendingApproval{
			ToolName: "quit",
			Summary:  "Really quit?",
			Choices:  append([]string(nil), quitConfirmChoices...),
			Cursor:   defaultApprovalSelection(quitConfirmChoices),
		}

	case QuitConfirmMoved:
		if s.QuitConfirm != nil {
			s.QuitConfirm.Move(e.Delta)
		}

	case QuitConfirmClosed:
		s.QuitConfirm = nil

	case TransitionProposed:
		// The highlight opens on "keep current", so a stray Enter reaffirms
		// the workspace instead of moving authority (I2).
		s.Transition = &TransitionPrompt{
			Text:           e.Text,
			Current:        e.Current,
			Proposed:       e.Proposed,
			CurrentAccent:  e.CurrentAccent,
			ProposedAccent: e.ProposedAccent,
			Intent:         e.Intent,
			Strength:       e.Strength,
			Question:       e.Question,
			Reason:         e.Reason,
			Automatic:      e.Automatic,
			Kind:           e.Kind,
			Handoff:        e.Handoff,
			Selection:      0,
		}

	case TransitionMoved:
		if s.Transition != nil {
			s.Transition.Move(e.Delta)
		}

	case TransitionResolved:
		s.Transition = nil

	case GymProposed:
		prompt := e.Prompt
		if prompt.Selection < 0 || prompt.Selection >= len(prompt.Choices) {
			prompt.Selection = 0
		}
		s.Gym = &prompt

	case GymMoved:
		if s.Gym != nil {
			s.Gym.Move(e.Delta)
		}

	case GymResolved:
		s.Gym = nil

	case PermissionsOpened:
		// The cursor parks on the authority in force, so Enter on an
		// unchanged selection is a deliberate reaffirmation rather than a
		// silent jump to another mode.
		s.Permissions = &PermissionsState{
			Cursor:  authorityIndexForLabel(s.Status.Workspace),
			Title:   e.Title,
			Reason:  e.Reason,
			Request: e.Request,
		}

	case PermissionsMoved:
		if s.Permissions != nil {
			s.Permissions.Move(e.Delta)
		}

	case PermissionsClosed:
		s.Permissions = nil

	case StatusModalOpened:
		// The card renders a snapshot, so a later state change cannot make a
		// fact it already printed stale underneath it.
		view := e.View
		s.StatusModal = &view

	case StatusModalClosed:
		s.StatusModal = nil

	case SettingsOpened:
		s.SettingsModal = &SettingsState{
			Autonomy:            normalizeAutonomyLabel(s.Status.Autonomy),
			AgentTxPolicy:       s.AgentTxPolicy,
			AgentTxStatus:       s.AgentTxStatus,
			AgentTxLocked:       s.AgentTxLocked,
			SuggestionMode:      config.NormalizeSuggestionMode(s.SuggestionMode),
			FinalSyntaxFallback: s.FinalSyntaxExternalJSFallback,
			AutoPrune:           s.AutoPruneEnabled,
			KeepRecent:          normalizeKeepRecent(s.KeepRecentMax),
		}

	case SettingsMoved:
		if s.SettingsModal != nil {
			s.SettingsModal.Move(e.Delta)
		}

	case SettingsClosed:
		s.SettingsModal = nil

	case SettingsNoticed:
		if s.SettingsModal != nil {
			s.SettingsModal.Notice = e.Text
		}

	case TaskRailToggled:
		s.TaskRailDisabled = !e.Enabled

	case FinalSyntaxFallbackChanged:
		s.FinalSyntaxExternalJSFallback = e.Enabled
		if s.SettingsModal != nil {
			s.SettingsModal.FinalSyntaxFallback = e.Enabled
		}

	case AgentTxChanged:
		policy := normalizeAgentTxPolicy(e.Policy)
		if strings.TrimSpace(e.Policy) == "" {
			policy = normalizeAgentTxPolicy(e.Status)
		}
		s.AgentTxPolicy = policy
		s.AgentTxStatus = e.Status
		s.AgentTxLocked = e.Locked
		if s.SettingsModal != nil {
			s.SettingsModal.AgentTxPolicy = policy
			s.SettingsModal.AgentTxStatus = e.Status
			s.SettingsModal.AgentTxLocked = e.Locked
		}

	case AgentTxRunSelected:
		s.AgentTxRun = strings.TrimSpace(e.Status)

	case AgentTxPendingUpdated:
		if strings.TrimSpace(e.TxID) == "" {
			s.AgentTxPending = nil
		} else {
			s.AgentTxPending = &AgentTxPendingState{
				TxID:            e.TxID,
				ChangedFiles:    e.ChangedFiles,
				TypeChanges:     e.TypeChanges,
				TypeChangePaths: append([]string(nil), e.TypeChangePaths...),
				Foreign:         e.Foreign,
				OtherTxIDs:      append([]string(nil), e.OtherTxIDs...),
			}
		}

	case AgentTxGuardOpened:
		s.AgentTxGuard = &AgentTxGuardState{
			TxID:            e.TxID,
			ChangedFiles:    e.ChangedFiles,
			TypeChanges:     e.TypeChanges,
			TypeChangePaths: append([]string(nil), e.TypeChangePaths...),
			Foreign:         e.Foreign,
			OtherTxIDs:      append([]string(nil), e.OtherTxIDs...),
			Cursor:          len(agentTxGuardChoices) - 1,
		}

	case AgentTxGuardMoved:
		if s.AgentTxGuard != nil {
			s.AgentTxGuard.Move(e.Delta)
		}

	case AgentTxGuardNoticed:
		if s.AgentTxGuard != nil {
			s.AgentTxGuard.Notice = e.Text
		}

	case AgentTxGuardClosed:
		s.AgentTxGuard = nil

	case SuggestionModeChanged:
		s.SuggestionMode = config.NormalizeSuggestionMode(e.Mode)
		if s.SettingsModal != nil {
			s.SettingsModal.SuggestionMode = s.SuggestionMode
		}

	case CleanupSettingsChanged:
		s.AutoPruneEnabled = e.AutoPrune
		s.KeepRecentMax = normalizeKeepRecent(e.KeepRecent)
		if s.SettingsModal != nil {
			s.SettingsModal.AutoPrune = s.AutoPruneEnabled
			s.SettingsModal.KeepRecent = s.KeepRecentMax
		}

	case UsageModalOpened:
		// Same snapshot contract as the status card: the facts are frozen at
		// open, so nothing already printed can go stale underneath it.
		view := e.View
		s.UsageModal = &view

	case UsageModalClosed:
		s.UsageModal = nil

	case InfoModalOpened:
		view := e.View
		s.InfoModal = &view
		s.InformationModal = &view

	case InfoModalClosed:
		s.InfoModal = nil
		s.InformationModal = nil

	case InformationModalOpened:
		view := e.View
		s.InformationModal = &view
		s.InfoModal = &view

	case InformationModalClosed:
		s.InformationModal = nil
		s.InfoModal = nil
	case SessionManagerOpened:
		// The roster is a snapshot taken when the modal opened, so a later
		// store change cannot make a printed row stale underneath it.
		view := e.View
		s.SessionModal = &view

	case SessionManagerClosed:
		s.SessionModal = nil

	case SessionManagerMoved:
		if s.SessionModal != nil {
			s.SessionModal.Move(e.Delta)
		}

	case SessionManagerPaged:
		if s.SessionModal != nil {
			s.SessionModal.Page(e.Delta)
		}

	case SessionManagerTop:
		if s.SessionModal != nil {
			s.SessionModal.Top()
		}

	case SessionManagerBottom:
		if s.SessionModal != nil {
			s.SessionModal.Bottom()
		}

	case SessionManagerReloaded:
		if s.SessionModal != nil {
			s.SessionModal.SetItems(e.Items)
			s.SessionModal.Mode = SessionBrowse
			s.SessionModal.Rename = ""
			s.SessionModal.ConfirmID = 0
			s.SessionModal.Confirm = ""
			s.SessionModal.Notice = e.Notice
		}

	case SessionManagerRenameStarted:
		if s.SessionModal != nil {
			if item, ok := s.SessionModal.Selected(); ok {
				s.SessionModal.Mode = SessionRename
				s.SessionModal.Rename = item.Title
				s.SessionModal.Notice = ""
			}
		}

	case SessionManagerRenameChanged:
		if s.SessionModal != nil {
			s.SessionModal.Rename = e.Text
		}

	case SessionManagerConfirmAsked:
		if s.SessionModal != nil && e.ID != 0 {
			s.SessionModal.Mode = SessionConfirm
			s.SessionModal.ConfirmID = e.ID
			s.SessionModal.Confirm = e.Action
			s.SessionModal.Notice = ""
		}

	case SessionManagerModeCancelled:
		if s.SessionModal != nil {
			s.SessionModal.Mode = SessionBrowse
			s.SessionModal.Rename = ""
			s.SessionModal.ConfirmID = 0
			s.SessionModal.Confirm = ""
		}

	case SessionManagerNoticed:
		if s.SessionModal != nil {
			s.SessionModal.Notice = e.Text
		}

	case HelpCenterOpened:
		// The roster is a snapshot taken when the modal opened, so a later
		// registry change cannot make a printed row stale underneath it.
		view := e.View
		s.HelpModal = &view
		// Size the roster window from the modal interior immediately: a zero
		// VisibleRows means "render everything", which would let the table eat
		// the action hint below it.
		s.HelpModal.VisibleRows = helpCenterVisibleRows(*s)

	case HelpCenterClosed:
		s.HelpModal = nil

	case HelpCenterMoved:
		if s.HelpModal != nil {
			s.HelpModal.Move(e.Delta)
		}

	case HelpCenterViewSwitched:
		if s.HelpModal != nil {
			s.HelpModal.SwitchView(e.Delta)
		}

	case HelpCenterPaged:
		if s.HelpModal != nil {
			s.HelpModal.Page(e.Delta)
		}

	case HelpCenterTop:
		if s.HelpModal != nil {
			s.HelpModal.Top()
		}

	case HelpCenterBottom:
		if s.HelpModal != nil {
			s.HelpModal.Bottom()
		}

	case HelpCenterTyped:
		if s.HelpModal != nil {
			s.HelpModal.InsertFilterText(e.Text)
		}

	case HelpCenterBackspaced:
		if s.HelpModal != nil {
			s.HelpModal.DeleteFilterBefore()
		}

	case HelpCenterDeleted:
		if s.HelpModal != nil {
			s.HelpModal.DeleteFilterAt()
		}

	case HelpCenterFilterCursorMoved:
		if s.HelpModal != nil {
			s.HelpModal.MoveFilterCursor(e.Delta)
		}

	case HelpCenterFilterCleared:
		if s.HelpModal != nil {
			s.HelpModal.ClearFilter()
		}

	case ConnectModalOpened:
		// The roster is a snapshot taken when the modal opened, so a later
		// catalog change cannot make a printed row stale underneath it.
		view := e.View
		s.ConnectModal = &view

	case ConnectModalClosed:
		s.ConnectModal = nil

	case ConnectModalMoved:
		if s.ConnectModal != nil {
			s.ConnectModal.Move(e.Delta)
		}

	case ConnectModalPaged:
		if s.ConnectModal != nil {
			s.ConnectModal.Page(e.Delta)
		}

	case ConnectModalTop:
		if s.ConnectModal != nil {
			s.ConnectModal.Top()
		}

	case ConnectModalBottom:
		if s.ConnectModal != nil {
			s.ConnectModal.Bottom()
		}

	case InputChanged:
		s.Input = e.Text
		s.Cursor = len([]rune(e.Text))
		s.PaletteCursor = 0
		s.PaletteHide = false
		s.prunePastes()
		s.syncComposerScroll()

	case ComposerChanged:
		s.setComposer(e.Text, e.Cursor)

	case PasteCollapsed:
		s.NextPasteID++
		chip := PasteChip{ID: s.NextPasteID, Payload: e.Text, Lines: e.Lines}
		s.Pastes = append(s.Pastes, chip)
		label := pasteChipLabel(chip)
		s.setComposer(insertAt(s.Input, s.Cursor, label), s.Cursor+len([]rune(label)))

	case PaletteMoved:
		s.PaletteHide = false
		s.movePalette(e.Delta)

	case PaletteFilesLoaded:
		s.PaletteFiles = append([]string(nil), e.Files...)

	case HistoryMoved:
		s.moveHistory(e.Delta)

	case MessageQueued:
		s.Queued = append(s.Queued, e.Text)
		s.growScroll(1)

	case QueueShifted:
		if len(s.Queued) > 0 {
			s.Queued = append([]string(nil), s.Queued[1:]...)
		}

	case QueueCleared:
		s.Queued = nil

	case ScrollMoved:
		s.Scroll += e.Delta
		s.scrollIntent += e.Delta
		// Attachment follows the user's intent, not the compatibility mirror:
		// while detached, growScroll also advances Scroll for output that has
		// arrived. Using Scroll here would make the wheel need one tick per
		// streamed line before it could reattach.
		if s.scrollIntent <= 0 {
			s.Scroll = 0
			s.scrollIntent = 0
			s.Follow = true
		} else {
			s.Follow = false
		}
		s.ScrollSeq++

	case ScrollToBottom:
		s.Scroll = 0
		s.scrollIntent = 0
		s.Follow = true
		s.ScrollSeq++

	case TerminalResized:
		s.Width = e.Width
		s.Height = e.Height
		if s.Picker != nil {
			s.Picker.SetVisibleRows(pickerRowsFor(*s))
		}
		if s.Plane != nil {
			s.Plane.SetVisibleRows(planeRowsFor(*s))
		}
		if s.SessionModal != nil {
			s.SessionModal.SetVisibleRows(sessionManagerVisibleRows(*s))
		}
		if s.HelpModal != nil {
			s.HelpModal.VisibleRows = helpCenterVisibleRows(*s)
		}
		if s.ConnectModal != nil {
			s.ConnectModal.SetVisibleRows(connectVisibleRows(*s))
		}
		// The fold width changes with the terminal, so the visible window must
		// be recomputed or a resize could scroll the caret out of view.
		s.syncComposerScroll()

	case ThemeChanged:
		if strings.TrimSpace(e.Preference) != "" {
			s.ThemePreference = NormalizeThemePreference(e.Preference)
		}
		if strings.TrimSpace(e.Name) != "" {
			s.Theme = NormalizeTheme(e.Name)
		}
		switch e.Source {
		case ThemeSourceSystem, ThemeSourceExplicit, ThemeSourceFallback:
			s.ThemeSource = e.Source
		}
		if s.ThemeSource == "" {
			if s.ThemePreference == ThemeAuto {
				s.ThemeSource = ThemeSourceFallback
			} else {
				s.ThemeSource = ThemeSourceExplicit
			}
		}

	case DiffOpened:
		s.Diff = e.Model

	case DiffClosed:
		s.Diff = nil

	case PickerOpened:
		s.Picker = NewPicker(e.Kind, e.Title, e.Items)
		s.Picker.Loading = e.Loading
		s.Picker.Origin = e.Origin
		s.Picker.Refreshing = e.Stale
		if e.Cursor > 0 {
			s.Picker.Cursor = e.Cursor
			s.Picker.clampCursor(len(s.Picker.Filtered()))
		}
		s.Picker.SetVisibleRows(pickerRowsFor(*s))

	case PickerFilterChanged:
		if s.Picker != nil {
			s.Picker.SetFilter(e.Text)
		}

	case PickerTyped:
		if s.Picker != nil {
			s.Picker.InsertFilterText(e.Text)
		}

	case PickerFilterBackspace:
		if s.Picker != nil {
			s.Picker.DeleteFilterBefore()
		}

	case PickerFilterDelete:
		if s.Picker != nil {
			s.Picker.DeleteFilterAt()
		}

	case PickerFilterCursorMoved:
		if s.Picker != nil {
			s.Picker.MoveFilterCursor(e.Delta)
		}

	case PickerFilterCleared:
		if s.Picker != nil {
			s.Picker.ClearFilter()
		}

	case PickerToggled:
		if s.Picker != nil {
			s.Picker.TogglePending()
		}

	case PickerMoved:
		if s.Picker != nil {
			s.Picker.Move(e.Delta)
		}

	case PickerPaged:
		if s.Picker != nil {
			s.Picker.Page(e.Delta)
		}

	case PickerTop:
		if s.Picker != nil {
			s.Picker.Top()
		}

	case PickerBottom:
		if s.Picker != nil {
			s.Picker.Bottom()
		}

	case PickerRowsChanged:
		if s.Picker != nil {
			s.Picker.SetVisibleRows(e.Rows)
		}

	case ModelsRefreshed:
		if s.Picker != nil && s.Picker.Kind == PickerModels {
			s.Picker.Loading = false
			s.Picker.Refreshing = false
			// Fresh rows apply even alongside a partial failure: four
			// live providers beat one dead daemon, and the error names
			// which source stayed cached. Only an empty snapshot keeps
			// the current rows untouched.
			if len(e.Snapshot.Options) > 0 {
				items := optionsToItems(e.Snapshot.Options)
				if !samePickerItems(s.Picker.Items, items) {
					s.Picker.SetItems(items)
				}
				if e.Snapshot.Origin != "" {
					s.Picker.Origin = e.Snapshot.Origin
				}
			}
			s.Picker.ErrMsg = e.Err
		}
		if s.Plane != nil {
			s.Plane.Loading = false
			s.Plane.Refreshing = false
			s.Plane.Stale = false
			s.Plane.SyncedAt = e.Snapshot.SyncedAt
			s.Plane.SyncAdded = e.Snapshot.Added
			s.Plane.SyncRemoved = e.Snapshot.Removed
			s.Plane.SyncFailed = e.Snapshot.Failed
			if len(e.Snapshot.Options) > 0 {
				if !sameModelOptions(s.Plane.Models, e.Snapshot.Options) {
					s.Plane.SetModels(e.Snapshot.Options)
				}
				if e.Snapshot.Origin != "" {
					s.Plane.Origin = e.Snapshot.Origin
				}
				// The refreshed roster decides availability. Print the warning
				// but never rewrite the active model or a role binding.
				s.Plane.ActiveMissing = e.MissingActive
			}
			s.Plane.ErrMsg = e.Err
			// Re-run the active provider scope and query against the rows that
			// just arrived, and clamp every cursor to the new slice lengths.
			s.Plane.ReconcileAfterRefresh()
			// A refresh replaces the rows the variant options point at, so
			// an open prompt cannot survive it: cancel and say why rather
			// than confirming a stale row.
			if s.Plane.Variant != nil {
				s.Plane.CancelVariant()
				s.Plane.Notice = "catalog refreshed — choose the variant again"
			}
		}

	case PickerClosed:
		s.Picker = nil

	case ModelPlaneOpened:
		s.Plane = NewModelPlane(e)
		// Size the list window from the modal interior immediately: a
		// zero VisibleRows means "render everything", which would let the
		// lists eat the detail block. The program's open path recomputes
		// this too; doing it here keeps every opener correct.
		s.Plane.SetVisibleRows(planeRowsFor(*s))

	case ModelPlaneClosed:
		s.Plane = nil

	case PlaneMoved:
		if s.Plane != nil {
			if s.Plane.Variant != nil {
				s.Plane.MoveVariant(e.Delta)
			} else {
				s.Plane.Move(e.Delta)
			}
		}

	case PlanePaged:
		if s.Plane != nil {
			if s.Plane.Variant != nil {
				s.Plane.EndVariant(e.Delta > 0)
			} else {
				s.Plane.Page(e.Delta)
			}
		}

	case PlaneTop:
		if s.Plane != nil {
			if s.Plane.Variant != nil {
				s.Plane.EndVariant(false)
			} else {
				s.Plane.Top()
			}
		}

	case PlaneBottom:
		if s.Plane != nil {
			if s.Plane.Variant != nil {
				s.Plane.EndVariant(true)
			} else {
				s.Plane.Bottom()
			}
		}

	case PlaneFocusChanged:
		if s.Plane != nil {
			if e.Right {
				s.Plane.FocusModels()
			} else {
				s.Plane.FocusProviders()
			}
		}

	case PlaneFocusSet:
		if s.Plane != nil {
			s.Plane.setFocus(e.Focus)
		}

	case PlaneFocusMoved:
		if s.Plane != nil {
			if e.Delta < 0 {
				for i := 0; i < -e.Delta; i++ {
					s.Plane.PrevFocus()
				}
			} else {
				for i := 0; i < e.Delta; i++ {
					s.Plane.NextFocus()
				}
			}
		}

	case PlaneModeToggled:
		if s.Plane != nil {
			s.Plane.ToggleMode()
		}

	case PlaneFilterChanged:
		if s.Plane != nil {
			s.Plane.SetFilter(e.Text)
		}

	case PlaneTyped:
		if s.Plane != nil {
			s.Plane.InsertFilterText(e.Text)
		}

	case PlaneFilterBackspace:
		if s.Plane != nil {
			s.Plane.DeleteFilterBefore()
		}

	case PlaneFilterDelete:
		if s.Plane != nil {
			s.Plane.DeleteFilterAt()
		}

	case PlaneFilterCursorMoved:
		if s.Plane != nil {
			s.Plane.MoveFilterCursor(e.Delta)
		}

	case PlaneFilterCleared:
		if s.Plane != nil {
			s.Plane.ClearFilter()
		}

	case PlaneVariantOpened:
		if s.Plane != nil {
			if model, ok := s.Plane.ChosenModel(); ok {
				s.Plane.OpenVariant(model)
			}
		}

	case PlaneVariantMoved:
		if s.Plane != nil {
			s.Plane.MoveVariant(e.Delta)
		}

	case PlaneVariantClosed:
		if s.Plane != nil {
			s.Plane.CancelVariant()
		}

	case PlaneEffortCycled:
		if s.Plane != nil {
			s.Plane.MoveEffort(e.Delta)
		}

	case PlaneRoleCycled:
		if s.Plane != nil {
			s.Plane.NextRole(e.Delta)
		}

	case PlaneRoleStaged:
		if s.Plane != nil {
			s.Plane.StageRole()
		}

	case PlaneModelStaged:
		if s.Plane != nil {
			s.Plane.beginModelFirst(e.Model)
		}

	case PlaneRoleChosen:
		if s.Plane != nil {
			s.Plane.chooseRole()
		}

	case PlaneModelChosen:
		if s.Plane != nil {
			s.Plane.chooseModel()
		}

	case PlaneStageCancelled:
		if s.Plane != nil {
			s.Plane.CancelStage()
		}

	case PlaneVariantConfirmed:
		if s.Plane != nil {
			s.Plane.ConfirmVariant(e.Model)
		}

	case PlaneAssigned:
		if s.Plane != nil {
			s.Plane.ApplyAssignment(e.Result, e.Roles, e.Notice)
		}

	case PlaneAuthOpened:
		if s.Plane != nil {
			s.Plane.OpenAuth()
		}

	case PlaneAuthClosed:
		if s.Plane != nil {
			s.Plane.CloseAuth()
		}

	case PlaneAuthTyped:
		if s.Plane != nil {
			s.Plane.InsertAuthText(e.Text)
		}

	case PlaneAuthBackspace:
		if s.Plane != nil {
			s.Plane.DeleteAuthBefore()
		}

	case PlaneAuthDelete:
		if s.Plane != nil {
			s.Plane.DeleteAuthAt()
		}

	case PlaneAuthCursorMoved:
		if s.Plane != nil {
			s.Plane.MoveAuthCursor(e.Delta)
		}

	case PlaneAuthClearedToStart:
		if s.Plane != nil {
			s.Plane.ClearAuthToStart()
		}

	case PlaneAuthClearedToEnd:
		if s.Plane != nil {
			s.Plane.ClearAuthToEnd()
		}

	case PlaneAuthWordBack:
		if s.Plane != nil {
			s.Plane.DeleteAuthWordBack()
		}

	case PlaneAuthSaved:
		if s.Plane != nil {
			s.Plane.ApplyAuthSaved(e.Providers, e.Notice)
		}

	case PlaneAuthFailed:
		if s.Plane != nil {
			s.Plane.Notice = e.Notice
		}

	case PlaneRowsChanged:
		if s.Plane != nil {
			s.Plane.SetVisibleRows(e.Rows)
		}

	case PlaneEndpointsChanged:
		if s.Plane != nil {
			if e.Roles != nil {
				s.Plane.SetRoles(e.Roles)
			}
			s.Plane.ApplyEndpointsSaved(e.Endpoints, e.Providers, e.Notice)
		}

	case PlaneEndpointOpened:
		if s.Plane != nil {
			s.Plane.OpenEndpoint(e.Key)
		}

	case PlaneEndpointAdded:
		if s.Plane != nil {
			s.Plane.OpenNewEndpoint()
		}

	case PlaneEndpointEdited:
		if s.Plane != nil {
			if !s.Plane.OpenEditEndpoint() {
				s.Plane.Notice = "select an endpoint first"
			}
		}

	case PlaneEndpointBack:
		if s.Plane != nil {
			s.Plane.BackCustom()
		}

	case PlaneEndpointFieldMoved:
		if s.Plane != nil {
			s.Plane.MoveEditorFocus(e.Delta)
		}

	case PlaneEndpointCursorMoved:
		if s.Plane != nil {
			s.Plane.MoveEditorCursor(e.Delta)
		}

	case PlaneEndpointTyped:
		if s.Plane != nil {
			s.Plane.InsertEditorText(e.Text)
		}

	case PlaneEndpointBackspace:
		if s.Plane != nil {
			s.Plane.DeleteEditorBefore()
		}

	case PlaneEndpointDelete:
		if s.Plane != nil {
			s.Plane.DeleteEditorAt()
		}

	case PlaneEndpointProbeStarted:
		if s.Plane != nil && s.Plane.EndpointEditor != nil {
			s.Plane.EndpointEditor.ProbeSeq = e.Seq
			s.Plane.EndpointEditor.Probing = true
			s.Plane.EndpointEditor.ProbeStatus = "probing…"
		}

	case PlaneEndpointProbeFinished:
		if s.Plane != nil {
			s.Plane.ApplyEndpointProbe(e.Seq, e.BaseURL, e.APIKeyEnv, e.Result)
		}

	case PlaneEndpointProbing:
		if s.Plane != nil {
			s.Plane.EndpointProbeSeq = e.Seq
			s.Plane.EndpointProbing = true
			s.Plane.EndpointProbe = EndpointProbeResult{Detail: "probing…"}
			s.Plane.Notice = ""
		}

	case PlaneEndpointEvidence:
		if s.Plane != nil && e.Seq == s.Plane.EndpointProbeSeq && e.Key == s.Plane.customEndpointKey {
			s.Plane.EndpointProbing = false
			s.Plane.EndpointProbe = e.Result
			s.Plane.Notice = e.Result.Detail
		}

	case PlaneEndpointDiscoveryOpened:
		if s.Plane != nil {
			s.Plane.OpenDiscovery()
		}

	case PlaneEndpointDiscoveryMoved:
		if s.Plane != nil {
			s.Plane.MoveDiscovery(e.Delta)
		}

	case PlaneEndpointDiscoveryToggled:
		if s.Plane != nil {
			s.Plane.ToggleDiscovery()
		}

	case PlaneEndpointDiscoveryAdded:
		if s.Plane != nil {
			if count := s.Plane.AddDiscoverySelection(); count > 0 {
				s.Plane.Notice = fmt.Sprintf("%d models staged — Ctrl+S saves", count)
			} else {
				s.Plane.Notice = "no models selected"
			}
		}

	case PlaneEndpointDeleteAsked:
		if s.Plane != nil {
			s.Plane.AskDeleteEndpoint()
		}

	case PlaneEndpointDeleteCancelled:
		if s.Plane != nil {
			s.Plane.CancelDeleteEndpoint()
		}

	case PlaneEndpointFailed:
		if s.Plane != nil {
			s.Plane.Notice = e.Notice
			if s.Plane.EndpointEditor != nil {
				s.Plane.EndpointEditor.Probing = false
				s.Plane.EndpointEditor.ProbeStatus = e.Notice
			}
		}

	case ConnectKeyOpened:
		// A fresh buffer: the previous provider's key is never carried over.
		view := e.View
		s.ConnectKey = &view

	case ConnectKeyClosed:
		s.ConnectKey = nil

	case ConnectKeyChanged:
		if s.ConnectKey != nil {
			s.ConnectKey.Key = e.Key
		}

	case ConnectKeyValidating:
		if s.ConnectKey != nil {
			s.ConnectKey.Validating = true
			s.ConnectKey.Error = ""
		}

	case ConnectKeyFailed:
		if s.ConnectKey != nil {
			s.ConnectKey.Validating = false
			s.ConnectKey.Error = e.Error
		}

	case ProbeStarted:
		s.ConnChecking = true

	case ProbeFinished:
		s.ConnChecking = false
		s.ConnOK = e.OK
		s.ConnDetail = e.Detail

	case AutonomyUpdated:
		s.Status.Autonomy = normalizeAutonomyLabel(e.Mode)
		if s.SettingsModal != nil {
			s.SettingsModal.Autonomy = s.Status.Autonomy
		}

	case WorkspaceUpdated:
		if e.HasCwd {
			s.Status.Cwd = e.Cwd
		}
		if e.HasSession {
			s.Status.Session = e.Session
		}
		if e.HasUsage {
			s.Status.UsageText = e.UsageText
		}
		if e.HasWorkspace {
			changed := s.Status.Workspace != e.Workspace
			s.Status.Workspace = e.Workspace
			s.Status.WorkspaceAccent = e.WorkspaceAccent
			// The workspace moved, so a proposal naming the old one is stale.
			s.Transition = nil
			s.Gym = nil
			// The placeholder follows the authority: a new mode teaches a
			// binding that mode can actually use.
			if changed {
				s.Tip = s.nextHintFor()
			}
		}
		if e.HasUser {
			s.Status.User = e.User
		}
		if e.HasGreeting {
			s.Status.Greeting = e.Greeting
		}
		if e.HasGit {
			s.Status.GitBranch = e.GitBranch
			s.Status.GitStatus = e.GitStatus
			s.Status.GitStaged = e.GitStaged
			s.Status.GitModified = e.GitModified
			s.Status.GitUntracked = e.GitUntracked
			s.Status.GitKnown = e.GitKnown
		}
		if e.HasReady {
			s.Status.Ready = e.Ready
		}

	case SessionTitleUpdated:
		// The title is already durable. The live session's composer border
		// binds it immediately; a roster that is on screen is refreshed too.
		// A closed manager re-reads the store when it next opens.
		if sessionSlotID(s.Status.Session) == e.ID {
			s.Status.SessionTitle = e.Title
		}
		if s.SessionModal != nil {
			for i := range s.SessionModal.Items {
				if s.SessionModal.Items[i].ID == e.ID {
					s.SessionModal.Items[i].Title = e.Title
				}
			}
		}

	case SessionProtectionUpdated:
		// Protection is a session-scoped fact. Only the live session owns the
		// border marker; a roster row refreshes through its own listing.
		if sessionSlotID(s.Status.Session) == e.ID {
			s.Status.SessionProtected = e.Protected
		}

	case IdentityUpdated:
		s.Status.User = e.User
		s.Status.Greeting = e.Greeting
		s.Status.GitBranch = e.GitBranch
		s.Status.GitStatus = e.GitStatus
		s.Status.GitStaged = e.GitStaged
		s.Status.GitModified = e.GitModified
		s.Status.GitUntracked = e.GitUntracked
		s.Status.GitKnown = e.GitKnown
		if e.Ready != "" {
			s.Status.Ready = e.Ready
		}

	case QuitRequested:
		s.Quit = true
		s.QuitConfirm = nil
		s.Transition = nil
		s.Gym = nil
		s.UpdateRestart = nil
		s.PostUpdate = nil

	case SupportTurn:
		// Legacy single-event form: the exchange lands in the overlay as a
		// finished turn. It never touches the normal transcript, history, or
		// session (I17). EntrySupport entries are no longer produced: the
		// panel is the surface, not the main viewport.
		if s.SupportPanel == nil {
			s.SupportSeq++
			s.SupportPanel = &SupportPanel{Status: SupportIdle, Seq: s.SupportSeq}
		}
		s.SupportPanel.Request = e.Question
		s.SupportPanel.Response = e.Answer
		s.SupportPanel.Status = SupportCompleted
		s.SupportPanel.Input = ""
		s.SupportPanel.Cursor = 0
		s.SupportPanel.Scroll = 0
		s.Support = true
		s.growScroll(countLines(e.Question) + countLines(e.Answer) + 2)

	case SupportOpened:
		if s.SupportPanel == nil {
			s.SupportPanel = &SupportPanel{Status: SupportIdle}
		}
		if s.SupportPanel.Status == SupportRunning {
			break
		}
		if e.Model != "" {
			s.SupportPanel.Model = e.Model
			s.SupportPanel.Effort = e.Effort
		}
		if s.SupportPanel.Status != SupportCompleted &&
			s.SupportPanel.Status != SupportCancelled &&
			s.SupportPanel.Status != SupportFailed {
			s.SupportPanel.Status = SupportIdle
		}
		s.SupportPanel.Scroll = 0
		s.Support = true

	case SupportInputChanged:
		if s.SupportPanel == nil || s.SupportPanel.Status == SupportRunning {
			break
		}
		s.SupportPanel.Input = e.Text
		s.SupportPanel.Cursor = clampCursor(e.Text, e.Cursor)

	case SupportStarted:
		seq := e.Seq
		if seq == 0 {
			s.SupportSeq++
			seq = s.SupportSeq
		} else if seq > s.SupportSeq {
			s.SupportSeq = seq
		}
		if s.SupportPanel == nil {
			s.SupportPanel = &SupportPanel{}
		}
		s.SupportPanel.Request = e.Request
		s.SupportPanel.Response = ""
		s.SupportPanel.Status = SupportRunning
		s.SupportPanel.Seq = seq
		s.SupportPanel.Model = e.Model
		s.SupportPanel.Effort = e.Effort
		s.SupportPanel.Error = ""
		s.SupportPanel.Input = ""
		s.SupportPanel.Cursor = 0
		s.SupportPanel.Scroll = 0
		s.Support = true
		s.growScroll(countLines(e.Request) + 1)

	case SupportDelta:
		panel := s.SupportPanel
		if panel == nil || e.Seq != panel.Seq || panel.Status != SupportRunning {
			break
		}
		panel.Response += e.Text
		s.growScroll(strings.Count(e.Text, "\n"))

	case SupportDone:
		panel := s.SupportPanel
		if panel == nil || e.Seq != panel.Seq || panel.Status != SupportRunning {
			break
		}
		if e.Text != "" {
			panel.Response += e.Text
		}
		panel.Status = SupportCompleted

	case SupportFailedEvent:
		panel := s.SupportPanel
		if panel == nil || e.Seq != panel.Seq || panel.Status != SupportRunning {
			break
		}
		panel.Status = SupportFailed
		panel.Error = e.Error

	case SupportCancelledEvent:
		panel := s.SupportPanel
		if panel == nil || e.Seq != panel.Seq {
			break
		}
		// Idempotent: the first cancellation wins; a terminal panel
		// stays terminal without a second line.
		if panel.Status != SupportRunning {
			break
		}
		panel.Status = SupportCancelled
		panel.Error = ""
		if e.Text != "" && e.Text != "cancelled" {
			panel.Response = e.Text
		}

	case SupportClosed:
		// Closing discards the ephemeral panel outright: the surface must
		// return the user to the previous interaction, not leave a transcript
		// of a conversation that never happened.
		kept := s.Entries[:0]
		for _, entry := range s.Entries {
			if entry.Kind != EntrySupport {
				kept = append(kept, entry)
			}
		}
		s.Entries = kept
		// Removing support blocks shifts every later index and may make two
		// tool rows adjacent. Rebuild the presentation groups and drop stale
		// timed-phase positions.
		linkToolRuns(s.Entries)
		s.animated = nil
		s.SupportPanel = nil
		s.Support = false

	case SupportScrolled:
		// The response viewport follows the transcript convention: an
		// offset above the live edge, floored at zero. Overshoot parks
		// at the oldest line in the view, which clamps to the content
		// without mutating the stored offset.
		if s.SupportPanel == nil {
			break
		}
		s.SupportPanel.Scroll += e.Delta
		if s.SupportPanel.Scroll < 0 {
			s.SupportPanel.Scroll = 0
		}

	case SupportScrollToBottom:
		if s.SupportPanel == nil {
			break
		}
		s.SupportPanel.Scroll = 0

	case Cleared:
		// /clear drops the transcript so the next turn starts from nothing.
		// The status line is preserved: the model and budget still apply.
		// Queued prompts go too — they were typed against the context that
		// was just dropped. Recallable history stays: it is memory, not
		// context. The viewport rejoins the live edge: a stale scroll offset
		// would pin the next turn's output to the top of an empty
		// transcript instead of following it.
		s.Entries = nil
		s.dirtyReset = true
		s.dirty = s.dirty[:0]
		s.animated = nil
		s.runningTools = 0
		s.assistantText = false
		s.Pending = nil
		s.QuitConfirm = nil
		s.Transition = nil
		s.Gym = nil
		s.Permissions = nil
		s.StatusModal = nil
		s.UsageModal = nil
		s.SessionModal = nil
		s.HelpModal = nil
		s.SettingsModal = nil
		s.ConnectModal = nil
		s.ConnectKey = nil
		s.Queued = nil
		s.Scroll = 0
		s.scrollIntent = 0
		s.ScrollSeq++
		s.Follow = true
		s.Selection = nil
		// Clearing drops the transient confirmation with the transcript it
		// confirmed; a stale expiry after this is a no-op via the generation.
		s.CopyNotice = ""
		s.closedAssistant = false
		s.footerEmitted = false
		s.OutputTokens = 0
		s.UsageUnknown = false
		s.SuggestionText = ""
		s.SuggestionSeq = 0
		s.resetSessionMetrics()
		// Clearing returns to the onboarding interaction, so the placeholder
		// starts from that pool rather than carrying an active-session hint.
		s.Tip = firstHint(hintContext(*s))
	}
}

// resetSessionMetrics returns progressive disclosure to its clean state: no
// active session and no token or duration telemetry. The helper bar falls
// back to the shortcut hints rather than reporting zeros.
func (s *State) resetSessionMetrics() {
	s.SessionActive = false
	s.Status.ContextKnown = false
	s.Status.ContextUsed = 0
	s.SessionIn = 0
	s.SessionOut = 0
	// The measured spend priced the old session's tokens; it must not survive
	// the boundary as if the new session had already spent it.
	s.Status.UsageText = ""
	s.SessionElapsed = 0
	s.TurnElapsed = 0
}

// lockTurnElapsed freezes the bottom status timer at the measured terminal
// instant. An unmeasured start or end leaves the last live tick in place rather
// than replacing it with a fabricated duration.
func (s *State) lockTurnElapsed(at time.Time) {
	if s.TurnStartedAt.IsZero() || at.IsZero() || at.Before(s.TurnStartedAt) {
		return
	}
	s.TurnElapsed = at.Sub(s.TurnStartedAt)
}

// currentOutputTokens estimates tokens for the trailing open assistant
// entry. It recounts the whole entry rather than summing per-chunk estimates
// so chunk-boundary rounding cannot inflate the total. Zero when no entry is
// open: unknown stays absent rather than fabricated.
func (s *State) currentOutputTokens() int {
	idx := s.openAssistant()
	if idx < 0 {
		return s.OutputTokens
	}
	return tokens.Count(s.Entries[idx].AssistantText, tokens.ModeEstimate)
}

// growScroll keeps a scrolled-up viewport pinned while new output lands.
//
// In follow mode the view tracks the live edge, so there is nothing to do.
// Scrolled up, the offset from the bottom must grow by the lines just added,
// or the viewport would drift downward with every event. This is only the
// compatibility mirror: TranscriptLayout re-resolves geometry from the visual
// rows, and the viewport tracker anchors on a block, so wrapped output cannot
// make the rendered position drift even when this estimate is coarse.
func (s *State) growScroll(lines int) {
	if !s.Follow {
		s.Scroll += lines
	}
}

// The answer is buffered until the publication decision, then revealed at a
// reading pace. A fixed upper duration keeps a long analysis responsive; the
// lower bound prevents a two-word answer from showing one rune for seconds.
const (
	answerRevealRunesPerSecond = 1200
	answerRevealMinDuration    = 100 * time.Millisecond
	answerRevealMaxDuration    = 3 * time.Second
)

// answerRevealedText returns the prefix of a settled answer the display may
// show at now. It reveals complete words, never a partial rune, and returns the
// full text when no reveal is active or the clock has not been set (for
// exports, resumed history, and pure-state tests).
func answerRevealedText(text string, started, now time.Time) string {
	if started.IsZero() || now.IsZero() {
		return text
	}
	runes := []rune(text)
	if len(runes) == 0 {
		return ""
	}
	if !now.After(started) {
		return ""
	}
	duration := time.Duration(len(runes)) * time.Second / answerRevealRunesPerSecond
	if duration < answerRevealMinDuration {
		duration = answerRevealMinDuration
	}
	if duration > answerRevealMaxDuration {
		duration = answerRevealMaxDuration
	}
	elapsed := now.Sub(started)
	if elapsed >= duration {
		return text
	}
	visible := int(float64(len(runes)) * elapsed.Seconds() / duration.Seconds())
	if visible < 1 {
		visible = 1
	}
	if visible >= len(runes) {
		return text
	}
	for visible > 0 && !unicode.IsSpace(runes[visible-1]) {
		visible--
	}
	if visible == 0 {
		// A single very long token still has to start revealing.
		visible = 1
	}
	return string(runes[:visible])
}

// advanceAnswerReveal grows a detached viewport as the settled answer becomes
// visible. Following viewports stay at the live edge; a reveal that has
// finished clears its clock so the entry can seal into ordinary history.
func (s *State) advanceAnswerReveal(at time.Time) {
	if at.IsZero() {
		return
	}
	for i := range s.Entries {
		entry := &s.Entries[i]
		if entry.Kind != EntryAssistant || entry.RevealAt.IsZero() {
			continue
		}
		full := entry.AssistantText
		if entry.Discarded {
			full = entry.WithdrawnText
		}
		if strings.TrimSpace(full) == "" {
			entry.RevealAt = time.Time{}
			entry.RevealGrown = 0
			continue
		}
		visible := answerRevealedText(full, entry.RevealAt, at)
		if grown := strings.Count(visible, "\n"); grown > entry.RevealGrown {
			s.growScroll(grown - entry.RevealGrown)
			entry.RevealGrown = grown
		}
		if visible == full {
			entry.RevealAt = time.Time{}
			entry.RevealGrown = 0
			// The retained layout keeps the last block it rendered. Completion
			// clears the animation clock, so without this final bump the
			// transcript would freeze on the last partial prefix.
			s.bumpEntry(i)
		}
	}
}

// entryRevealPending reports whether the entry still has display text to
// reveal at now. It is shared by the layout animation pruning and the reveal
// itself so "the animation is over" and "the text is complete" cannot drift.
func entryRevealPending(entry Entry, now time.Time) bool {
	if entry.Kind != EntryAssistant || entry.RevealAt.IsZero() {
		return false
	}
	full := entry.AssistantText
	if entry.Discarded {
		full = entry.WithdrawnText
	}
	if strings.TrimSpace(full) == "" {
		return false
	}
	return answerRevealedText(full, entry.RevealAt, now) != full
}

// pushEntry appends a block and gives it a stable identity.
func (s *State) pushEntry(entry Entry) {
	s.Entries = append(s.Entries, entry)
	s.assignIdentity(len(s.Entries) - 1)
}

// assignIdentity allocates the block ID and dirty token for an entry that just
// entered the transcript.
func (s *State) assignIdentity(index int) {
	if index < 0 || index >= len(s.Entries) {
		return
	}
	// An adjacent batch changes its anchor's projection when a member is
	// appended: a single tool row becomes a telemetry footer. The new block's
	// own dirty hint cannot cover that earlier anchor.
	s.touchToolRunBefore(index)
	if s.Entries[index].AppearedAt.IsZero() {
		// Production events carry their own timestamps; fixtures and system
		// notices can rely on the frame that created them.
		s.Entries[index].AppearedAt = time.Now()
	}
	s.nextBlockID++
	s.nextEntryRev++
	s.Entries[index].ID = BlockID(fmt.Sprintf("block-%d", s.nextBlockID))
	s.Entries[index].rev = s.nextEntryRev
	s.dirty = append(s.dirty, index)
	s.markAnimated(index)
}

// bumpEntry marks one block's projection stale after an in-place update.
func (s *State) bumpEntry(index int) {
	if index < 0 || index >= len(s.Entries) {
		return
	}
	s.nextEntryRev++
	s.Entries[index].rev = s.nextEntryRev
	s.dirty = append(s.dirty, index)
}

// presentationAt is the clock a renderer must use for fade and dwell phases.
//
// A presentation tick fixes one instant per frame; without one (a one-shot
// Render or a direct fixture) wall time is the only truthful fallback.
func (s *State) presentationAt() time.Time {
	if !s.frameAt.IsZero() {
		return s.frameAt
	}
	return time.Now()
}

// markAnimated records a block whose projection changes with the frame.
func (s *State) markAnimated(index int) {
	if index < 0 || index >= len(s.Entries) {
		return
	}
	// A fixture can create a block with an already-old timestamp; it has no
	// live phase to animate and must not be dirtied on the first tick.
	if !entryPresentationLive(s.Entries[index], s.presentationAt()) {
		return
	}
	for _, existing := range s.animated {
		if existing == index {
			return
		}
	}
	s.animated = append(s.animated, index)
}

// advancePresentation prunes settled animation participants at at and dirties
// their final frame. Without the final bump a dwell or fade that expires
// between ticks would keep its last transient projection cached forever.
func (s *State) advancePresentation(at time.Time) {
	if len(s.animated) == 0 {
		return
	}
	keep := s.animated[:0]
	for _, index := range s.animated {
		if index < 0 || index >= len(s.Entries) {
			continue
		}
		entry := s.Entries[index]
		if entryPresentationLive(entry, at) {
			keep = append(keep, index)
			continue
		}
		// Leave the settled projection dirty for this frame. A batch member
		// expiring also re-renders its whole run: the anchor may now be
		// eligible to replace every individual row with the footer.
		s.bumpEntry(index)
		if entry.Kind == EntryTool && entry.Tool != nil && entry.Tool.run != nil &&
			len(entry.Tool.run.members) > 1 {
			s.bumpToolRun(entry.Tool.run)
		}
	}
	s.animated = keep
}

// entryPresentationLive reports whether an entry still has a timed visual
// phase (fade or dwell) at now.
func entryPresentationLive(entry Entry, now time.Time) bool {
	if entryFading(entry, now) {
		return true
	}
	// A settled answer still revealing its display prefix changes every
	// frame. Treating it as animated keeps the retained layout dirty until
	// entryRevealPending reports the full text is visible; otherwise the
	// layout freezes after the entrance fade and never shows the rest.
	if entryRevealPending(entry, now) {
		return true
	}
	switch entry.Kind {
	case EntryAssistant:
		return !entry.FinalLineAt.IsZero() && now.Sub(entry.FinalLineAt) < fadeDuration
	case EntryTool:
		if entry.Tool == nil {
			return false
		}
		if entry.Tool.dwelling(now) {
			return true
		}
		if _, tweening := entry.Tool.statusSettleAge(now); tweening {
			return true
		}
		if entry.Tool.run != nil {
			for _, member := range entry.Tool.run.members {
				if member.dwelling(now) {
					return true
				}
				if _, tweening := member.statusSettleAge(now); tweening {
					return true
				}
			}
		}
	case EntryReasoning:
		return entry.Reasoning != nil && entry.Reasoning.reasoningPresentationOpen(now) &&
			entry.Reasoning.Closed && !entry.Reasoning.DwellUntil.IsZero()
	}
	return false
}

// touchToolRunBefore dirties the run that ends immediately before index.
func (s *State) touchToolRunBefore(index int) {
	if index <= 0 || index > len(s.Entries) {
		return
	}
	previous := &s.Entries[index-1]
	if previous.Kind != EntryTool || previous.Tool == nil || previous.Tool.run == nil {
		return
	}
	s.bumpToolRun(previous.Tool.run)
}

// bumpToolRun dirties every member of a run. The anchor renders the group, but
// the last member's flag owns expansion, so both ends must re-render together.
func (s *State) bumpToolRun(run *toolRun) {
	if run == nil {
		return
	}
	end := run.end
	if end >= len(s.Entries) {
		end = len(s.Entries) - 1
	}
	for i := run.start; i <= end; i++ {
		if i < 0 || i >= len(s.Entries) {
			continue
		}
		if s.Entries[i].Kind == EntryTool && s.Entries[i].Tool != nil && s.Entries[i].Tool.run == run {
			s.bumpEntry(i)
		}
	}
}

// bumpTailToolRun dirties the final run when the turn settles, which is when a
// trailing batch becomes eligible for its collapsed footer.
func (s *State) bumpTailToolRun() {
	if entry := s.tailToolEntry(); entry != nil && entry.run != nil {
		s.bumpToolRun(entry.run)
	}
}

// tailToolEntry returns the trailing tool entry, or nil when the last block is
// something else (a run only grows by adjacency).
func (s *State) tailToolEntry() *ToolEntry {
	if len(s.Entries) == 0 {
		return nil
	}
	last := &s.Entries[len(s.Entries)-1]
	if last.Kind != EntryTool || last.Tool == nil {
		return nil
	}
	return last.Tool
}

// dwellUntil returns the visual floor for a call that ended at finished.
//
// Unknown timestamps opt out: the UI must not invent a dwell instant the
// runtime did not measure. A call that already ran longer than the floor has
// nothing to hold.
func dwellUntil(started, finished time.Time) time.Time {
	if started.IsZero() || finished.IsZero() {
		return time.Time{}
	}
	floor := started.Add(toolMinDwell)
	if finished.Before(floor) {
		return floor
	}
	return time.Time{}
}

// linkToolRuns rebuilds adjacency groups after a transcript is installed from
// stored messages. Stored calls keep their own identities and results; only
// the presentation grouping is recomputed.
func linkToolRuns(entries []Entry) {
	var run *toolRun
	for i := range entries {
		entry := &entries[i]
		if entry.Kind != EntryTool || entry.Tool == nil {
			run = nil
			continue
		}
		if run == nil {
			run = &toolRun{start: i}
			entry.Tool.run = run
		} else {
			entry.Tool.run = run
		}
		run.members = append(run.members, entry.Tool)
		run.end = i
	}
}

// clearDirty consumes the layout invalidation hints. The UI goroutine calls it
// after a successful Refresh; a second cache (a one-shot Render) rebuilds from
// scratch and never relies on these hints.
func (s *State) clearDirty() {
	s.dirty = s.dirty[:0]
	s.dirtyReset = false
}

// replaceEntries installs a whole transcript, as a resume does. IDs are
// reassigned because a persisted transcript has no view identity to preserve:
// the old selection and viewport refer to blocks that no longer exist.
func (s *State) replaceEntries(entries []Entry) {
	s.Entries = append([]Entry(nil), entries...)
	s.dirty = s.dirty[:0]
	s.dirtyReset = true
	s.runningTools = 0
	s.assistantText = false
	s.animated = nil
	linkToolRuns(s.Entries)
	for i := range s.Entries {
		s.nextBlockID++
		s.nextEntryRev++
		s.Entries[i].ID = BlockID(fmt.Sprintf("block-%d", s.nextBlockID))
		s.Entries[i].rev = s.nextEntryRev
		// Resumed history is already present. It must not replay an entrance
		// fade or a visual dwell floor it never actually had.
		s.Entries[i].AppearedAt = time.Time{}
		s.Entries[i].FinalLineAt = time.Time{}
		if s.Entries[i].Kind == EntryTool && s.Entries[i].Tool != nil && s.Entries[i].Tool.Status == ToolRunning {
			s.runningTools++
		}
	}
	for i := len(s.Entries) - 1; i >= 0; i-- {
		if s.Entries[i].Kind == EntryAssistant {
			s.assistantText = s.Entries[i].AssistantText != "" && !s.Entries[i].Provisional
			break
		}
	}
}

// countLines counts the logical lines of a text block.
func countLines(text string) int {
	if text == "" {
		return 1
	}
	return strings.Count(text, "\n") + 1
}

// clampCursor bounds a rune offset to its text.
func clampCursor(text string, pos int) int {
	n := len([]rune(text))
	if pos < 0 {
		return 0
	}
	if pos > n {
		return n
	}
	return pos
}

// setComposer is the single write path for the composed text and cursor.
// Editing over a recalled entry leaves history and abandons the stashed draft
// (there is no way back to it once it is edited), and any change prunes paste
// chips whose labels no longer appear so payloads never outlive their pills.
func (s *State) setComposer(text string, cursor int) {
	if s.Input != text {
		// New text re-opens discovery and parks on the top match.
		s.PaletteCursor = 0
		s.PaletteHide = false
	}
	s.Input = text
	s.Cursor = clampCursor(text, cursor)
	if s.HistCursor >= 0 {
		// Editing a recalled entry returns to live input: the stashed draft is
		// abandoned and can never be restored, so it must not keep a paste
		// payload alive.
		s.HistCursor = -1
		s.HistDraft = ""
	}
	s.prunePastes()
	s.syncComposerScroll()
}

// syncComposerScroll advances the composer's visible window to the cursor,
// folding the input the way the full-screen renderer does. The live renderer
// clamps to its own width at paint time, so a width mismatch can only fail to
// advance the stored window — it can never hide the cursor.
func (s *State) syncComposerScroll() {
	layout := ComputeLayout(*s)
	clean, cleanCursor := sanitizeWithCursor(s.Input, s.Cursor)
	rows, cursorRow, _, have := layoutComposer(clean, cleanCursor, composerTextWidthFor(*s, layout))
	if !have {
		cursorRow = 0
	}
	s.ComposerScroll = composerScrollOffset(s.ComposerScroll, cursorRow, len(rows), maxComposerRows)
}

// moveHistory browses recallable prompts. Positive delta goes older.
//
// The live input is stashed as a draft on entry and restored when browsing
// back past the newest entry, so recall never eats what was being typed.
func (s *State) moveHistory(delta int) {
	if len(s.Submitted) == 0 {
		return
	}
	if s.HistCursor < 0 {
		// Entering from live input stashes the draft; newer from live is a
		// no-op because there is nothing newer than what is being typed.
		if delta <= 0 {
			return
		}
		s.HistDraft = s.Input
		s.HistCursor = len(s.Submitted) - 1
	} else if delta > 0 {
		// Older clamps at the first prompt: overshooting must not wrap
		// around to live input, which would read as history vanishing.
		s.HistCursor--
		if s.HistCursor < 0 {
			s.HistCursor = 0
		}
	} else {
		// Newer past the newest entry returns to live input and restores
		// the stashed draft, so recall never eats what was being typed.
		s.HistCursor++
		if s.HistCursor >= len(s.Submitted) {
			s.HistCursor = -1
			s.Input = s.HistDraft
			s.Cursor = len([]rune(s.Input))
			s.syncComposerScroll()
			return
		}
	}
	s.Input = s.Submitted[s.HistCursor]
	s.Cursor = len([]rune(s.Input))
	s.syncComposerScroll()
}

// defaultApprovalSelection picks the safest choice, which is the last one.
//
// "Deny" is listed last so the cursor lands on it: a tool that forgets to say
// what its choices mean still defaults to the conservative answer.
func defaultApprovalSelection(choices []string) int {
	if len(choices) == 0 {
		return 0
	}
	return len(choices) - 1
}

// appendTurnFooter writes the turn's single terminal footer.
//
// The footer is a lifecycle event, not part of the task block: it lands after
// the answer the user just read. The slot is exclusive, so a cancellation
// followed by a late AssistantDone cannot print two lines, and a repeated
// boundary cannot duplicate one. A legacy caller that supplies no footer
// leaves the transcript unchanged rather than inventing a verdict.
func (s *State) appendTurnFooter(footer *TurnFooter, at time.Time) {
	if footer == nil || s.footerEmitted {
		return
	}
	s.footerEmitted = true
	s.pushEntry(Entry{Kind: EntryFooter, Footer: footer, AppearedAt: at})
	if rows := footerLines(footer, 0); len(rows) > 0 {
		s.growScroll(len(rows))
	}
}

// updateLastFooterPendingTx refreshes the pending-transaction handoff on the
// turn's terminal footer after a late cancellation/runtime update. It never
// adds a second footer or indicator: the existing canonical badge and action
// line are updated in place.
func (s *State) updateLastFooterPendingTx(badge, id string, ids []string, foreign bool) {
	for i := len(s.Entries) - 1; i >= 0; i-- {
		entry := &s.Entries[i]
		if entry.Kind != EntryFooter || entry.Footer == nil {
			continue
		}
		entry.Footer.PendingTx = badge
		entry.Footer.PendingTxID = id
		entry.Footer.PendingTxIDs = append([]string(nil), ids...)
		entry.Footer.PendingTxForeign = foreign
		s.bumpEntry(i)
		return
	}
}

// insertBeforeTrailingFooter keeps the turn's footer terminal when a late
// projection arrives after the turn boundary.
//
// A cancellation is applied synchronously, while the run goroutine may still
// publish its paused task projection. Appending that block below the footer
// would leave the transcript looking as though work continued after the turn
// closed, so the projection takes the row immediately above the footer.
func (s *State) insertBeforeTrailingFooter(entry Entry) bool {
	if !s.footerEmitted || len(s.Entries) == 0 {
		return false
	}
	last := len(s.Entries) - 1
	if s.Entries[last].Kind != EntryFooter {
		return false
	}
	s.Entries = append(s.Entries, Entry{})
	copy(s.Entries[last+1:], s.Entries[last:])
	s.Entries[last] = entry
	s.assignIdentity(last)
	return true
}

// openAssistant returns the index of the trailing assistant entry that can
// still be extended, or -1 when a new one must be started.
func (s *State) openAssistant() int {
	if len(s.Entries) == 0 || s.closedAssistant {
		return -1
	}
	last := len(s.Entries) - 1
	if s.Entries[last].Kind != EntryAssistant || s.Entries[last].Discarded || s.Entries[last].Superseded {
		return -1
	}
	return last
}

// appendReasoning extends the open reasoning entry, or starts one.
//
// Reasoning is appended in place while the model is thinking. A new trace
// starts only after a non-reasoning block, so text, a tool call, and a second
// thinking phase stay in the order the provider produced them.
func (s *State) appendReasoning(text string, at time.Time) {
	if text == "" {
		return
	}
	if index := s.openReasoning(); index >= 0 {
		if s.Entries[index].Reasoning.StartedAt.IsZero() {
			s.Entries[index].Reasoning.StartedAt = at
		}
		s.Entries[index].Reasoning.Text += text
		s.bumpEntry(index)
		return
	}
	entry := Entry{Kind: EntryReasoning, Reasoning: &ReasoningEntry{Text: text, StartedAt: at}, AppearedAt: at}
	s.Entries = append(s.Entries, entry)
	s.assignIdentity(len(s.Entries) - 1)
}

// closeReasoning marks every open reasoning trace finished at at.
//
// Only the trailing trace can receive deltas, but an earlier trace can be left
// open when the control plane settles an answer or a tool without a text delta
// first. Closing every trace is what makes the activity lifecycle converge: a
// trace that can no longer grow is never allowed to keep a live spinner.
//
// When the runtime did not measure the end, the start is used: the duration is
// then zero rather than growing with render time, which would fabricate time
// the runtime never observed.
func (s *State) closeReasoning(at time.Time) {
	s.closeReasoningAt(at, true)
}

// reconcileReasoning closes every open trace at an authoritative boundary
// without a dwell floor.
//
// The answer boundary and the run boundary are both terminal for thought: the
// next frame must not show Thought still active beside a final answer. The
// measured duration stays exact; only the transient live frame is dropped.
func (s *State) reconcileReasoning(at time.Time) {
	s.closeReasoningAt(at, false)
}

func (s *State) closeReasoningAt(at time.Time, holdDwell bool) {
	for i := range s.Entries {
		entry := &s.Entries[i]
		if entry.Kind != EntryReasoning || entry.Reasoning == nil {
			continue
		}
		reasoning := entry.Reasoning
		if reasoning.Closed {
			// A trace already closed by visible text can still be inside its
			// dwell floor. An authoritative answer or run boundary ends that
			// floor too, so no spinner survives beside a final answer.
			if !holdDwell && !reasoning.DwellUntil.IsZero() {
				reasoning.DwellUntil = time.Time{}
				s.bumpEntry(i)
			}
			continue
		}
		reasoning.Closed = true
		if !reasoning.StartedAt.IsZero() {
			end := at
			if end.IsZero() {
				end = reasoning.StartedAt
			}
			reasoning.EndedAt = end
			if holdDwell {
				reasoning.DwellUntil = dwellUntil(reasoning.StartedAt, end)
			} else {
				reasoning.DwellUntil = time.Time{}
			}
		}
		s.bumpEntry(i)
		if holdDwell {
			s.markAnimated(i)
		}
	}
}

// convergeTransientActivities reconciles every activity the turn still owns at
// its terminal boundary.
//
// The run terminal is authoritative even when the control plane published no
// matching preview: a reasoning trace that can no longer grow is closed, and a
// call that never reported an outcome becomes a terminal cancelled row rather
// than an orphaned spinner. This is the reducer-level enforcement of "Run
// terminal implies zero live activities"; renderers never infer it from time,
// text, or the absence of deltas.
func (s *State) convergeTransientActivities(at time.Time) {
	s.reconcileReasoning(at)
	for i := range s.Entries {
		entry := &s.Entries[i]
		if entry.Kind != EntryTool || entry.Tool == nil {
			continue
		}
		tool := entry.Tool
		switch tool.Status {
		case ToolRunning, ToolPending:
			tool.Status = ToolCancelled
			tool.Streaming = false
			tool.EndedAt = at
			tool.DwellUntil = time.Time{}
			s.bumpEntry(i)
		default:
			if !tool.DwellUntil.IsZero() {
				tool.DwellUntil = time.Time{}
				s.bumpEntry(i)
			}
		}
	}
	s.runningTools = 0
}

// openReasoning returns the trailing reasoning entry that can still grow, or
// -1. It must be the trailing block: any later text or action ends the trace.
func (s *State) openReasoning() int {
	if len(s.Entries) == 0 {
		return -1
	}
	last := len(s.Entries) - 1
	entry := &s.Entries[last]
	if entry.Kind != EntryReasoning || entry.Reasoning == nil || entry.Reasoning.Closed {
		return -1
	}
	return last
}

// appendAssistant extends the open assistant entry, or starts one.
//
// Whitespace that arrives while an answer is open is real content: it is the
// paragraph break the markdown renderer needs. Whitespace that would *start* a
// block is provider framing around a tool round, not an answer, so it is
// dropped. Creating an entry for it would split the surrounding tool run: the
// transcript would gain an empty gap and the expand hint would jump to two
// calls instead of one. This matches the replay path, which never materialises
// a whitespace-only assistant block.
func (s *State) appendAssistant(text string, at time.Time) {
	if text == "" {
		return
	}
	if index := s.openAssistant(); index >= 0 && s.Entries[index].Provisional {
		s.Entries[index].AssistantText += text
		// The text is buffered, not visible: assistantText is the visibility
		// flag the runtime and layout read, so it must stay false until the
		// publication decision commits the entry.
		s.assistantText = false
		s.bumpEntry(index)
		return
	}
	if strings.TrimSpace(text) == "" {
		return
	}
	// A settled answer is a completed block. New text belongs to the next
	// turn, never to the previous answer.
	s.closedAssistant = true
	s.Entries = append(s.Entries, Entry{
		Kind:          EntryAssistant,
		AssistantText: text,
		AppearedAt:    at,
		Provisional:   true,
	})
	s.assistantText = false
	s.assignIdentity(len(s.Entries) - 1)
	s.closedAssistant = false
}

// discardProvisionalAssistants discards every buffered candidate still waiting
// for a decision at a turn boundary. An unclassified candidate is not an
// answer: no response transaction committed it. A terminal refusal is settled
// earlier by the AssistantReconcile that carries the runtime's reason; this
// fallback exists so an aborted or interrupted turn cannot leave its partial
// text looking like a completed answer.
func (s *State) discardProvisionalAssistants(at time.Time, reason string) {
	for s.lastProvisionalAssistant() >= 0 {
		s.discardProvisionalAssistant(at, reason)
	}
}

// lastProvisionalAssistant finds the trailing streamed block awaiting the
// runtime's answer decision. It is not the same as openAssistant: a
// reasoning block may have been appended after the text, and the accept must
// still replace the text.
func (s *State) lastProvisionalAssistant() int {
	for i := len(s.Entries) - 1; i >= 0; i-- {
		entry := s.Entries[i]
		if entry.Kind == EntryAssistant && entry.Provisional && !entry.Discarded {
			return i
		}
	}
	return -1
}

// settleAssistant replaces the buffered candidate with the exact committed
// answer. An empty accepted text discards an empty buffered block; text with
// no buffered block (a non-streaming transport) opens one, so every transport
// has the same transcript representation.
func (s *State) settleAssistant(text string, at time.Time) {
	index := s.lastProvisionalAssistant()
	if strings.TrimSpace(text) == "" {
		if index >= 0 {
			s.discardProvisionalAssistant(at, "")
		}
		return
	}
	if index < 0 {
		s.Entries = append(s.Entries, Entry{
			Kind:          EntryAssistant,
			AssistantText: text,
			AppearedAt:    at,
			RevealAt:      at,
		})
		index = len(s.Entries) - 1
		s.assignIdentity(index)
		s.assistantText = true
		s.closedAssistant = false
		s.resolveCandidates(index)
		s.markAnimated(index)
		return
	}
	entry := &s.Entries[index]
	entry.AssistantText = text
	entry.Provisional = false
	if !at.IsZero() && entry.RevealAt.IsZero() {
		entry.RevealAt = at
		entry.RevealGrown = 0
	}
	s.assistantText = true
	s.bumpEntry(index)
	s.markAnimated(index)
	s.resolveCandidates(index)
}

// supersedeCandidate discards a buffered candidate that a bounded correction
// replaced.
//
// A superseded candidate is an internal repair step, not a transcript
// artifact. The entry becomes an audit-only tombstone: AssistantText moves out
// of the answer contract and the text is retained in SupersededText for
// diagnostics, while every projection (answer, copy, live paint, retained
// layout) sees an empty block. The tombstone keeps the entry's identity and
// index so a committed answer in the same turn can link to it without
// renumbering the document.
//
// A non-streaming transport never displayed the candidate, so there is nothing
// to discard and no artifact is invented. Empty text with a buffer uses the
// text the user never saw.
func (s *State) supersedeCandidate(text string, at time.Time) {
	index := s.lastProvisionalAssistant()
	if index < 0 {
		return
	}
	if strings.TrimSpace(text) == "" {
		text = s.Entries[index].AssistantText
	}
	entry := &s.Entries[index]
	entry.AssistantText = ""
	entry.Provisional = false
	entry.Superseded = true
	entry.SupersededText = text
	entry.FinalLineAt = time.Time{}
	s.closedAssistant = true
	s.refreshAssistantText()
	s.bumpEntry(index)
	if !at.IsZero() {
		s.closeReasoning(at)
	}
}

// resolveCandidates records that the committed answer at index replaces every
// unresolved candidate of its own turn. The scan stops at the turn's user
// prompt, so an earlier turn's unresolved candidate is never linked to a later
// answer. Only the audit link changes: the candidate was already withdrawn
// from the transcript when the correction started.
func (s *State) resolveCandidates(index int) {
	answer := blockIDAt(s.Entries, index)
	for i := index - 1; i >= 0; i-- {
		entry := &s.Entries[i]
		if entry.Kind == EntryUser {
			return
		}
		if entry.Kind == EntryAssistant && entry.Superseded && entry.SupersededBy == "" {
			entry.SupersededBy = answer
			s.bumpEntry(i)
		}
	}
}

// refreshAssistantText recomputes whether any block holds accepted answer text.
func (s *State) refreshAssistantText() {
	s.assistantText = false
	for i := len(s.Entries) - 1; i >= 0; i-- {
		if s.Entries[i].Kind == EntryAssistant && !s.Entries[i].Provisional &&
			strings.TrimSpace(s.Entries[i].AssistantText) != "" {
			s.assistantText = true
			break
		}
	}
}

// appendWithheldAssistant records a terminal refusal that never streamed as a
// preview, so a completed-transport response still leaves one accountable
// artifact. It is display-only from the start: AssistantText stays empty and
// the prose lives in WithdrawnText.
func (s *State) appendWithheldAssistant(text, reason string, at time.Time) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	reason = strings.TrimSpace(reason)
	// The turn hook and the post-run settlement both report the same refusal.
	// Reuse the existing artifact so one semantic event has one
	// representation. Only the last assistant block can be this refusal; a
	// different candidate after it means a new artifact.
	for i := len(s.Entries) - 1; i >= 0; i-- {
		entry := &s.Entries[i]
		if entry.Kind != EntryAssistant {
			continue
		}
		if entry.Discarded && strings.TrimSpace(entry.WithdrawnText) == text {
			if reason != "" && entry.WithdrawnReason != reason {
				entry.WithdrawnReason = reason
				s.bumpEntry(i)
			}
			return
		}
		break
	}
	s.Entries = append(s.Entries, Entry{
		Kind:            EntryAssistant,
		Discarded:       true,
		WithdrawnText:   text,
		WithdrawnReason: reason,
		AppearedAt:      at,
		RevealAt:        at,
	})
	s.assignIdentity(len(s.Entries) - 1)
}

// discardProvisionalAssistant withdraws a streamed block the runtime did not
// accept. The tombstone keeps later entry indexes stable.
//
// A non-empty withdrawn reason preserves the text as a labelled draft: an
// answer that streamed as a normal block must not vanish silently when the
// review rejects it. The displayed text moves to WithdrawnText, so it is never
// copied, persisted, or projected as the answer.
func (s *State) discardProvisionalAssistant(at time.Time, withdrawn string) {
	index := s.lastProvisionalAssistant()
	if index < 0 {
		return
	}
	entry := &s.Entries[index]
	if reason := strings.TrimSpace(withdrawn); reason != "" {
		entry.WithdrawnText = entry.AssistantText
		entry.WithdrawnReason = reason
		if !at.IsZero() {
			entry.RevealAt = at
			entry.RevealGrown = 0
		}
	}
	entry.AssistantText = ""
	entry.Provisional = false
	entry.Discarded = true
	entry.FinalLineAt = time.Time{}
	s.refreshAssistantText()
	s.bumpEntry(index)
	if !entry.RevealAt.IsZero() {
		s.markAnimated(index)
	}
	if !at.IsZero() {
		s.closeReasoning(at)
	}
}

// tool finds a tool entry by call id.
func (s *State) tool(id string) *ToolEntry {
	for i := len(s.Entries) - 1; i >= 0; i-- {
		entry := &s.Entries[i]
		if entry.Kind == EntryTool && entry.Tool != nil && entry.Tool.ID == id {
			return entry.Tool
		}
	}
	return nil
}

// shell finds a "!" escape block by run sequence. A zero seq matches the most
// recent block, for callers that do not track identity.
func (s *State) shell(seq int) *ShellEntry {
	for i := len(s.Entries) - 1; i >= 0; i-- {
		entry := &s.Entries[i]
		if entry.Kind != EntryShell || entry.Shell == nil {
			continue
		}
		if seq == 0 || entry.Shell.Seq == seq {
			return entry.Shell
		}
	}
	return nil
}

// runningShell returns the in-flight escape block, or nil. There is never
// more than one: the program refuses a second while the first runs.
func (s *State) runningShell() *ShellEntry {
	for i := len(s.Entries) - 1; i >= 0; i-- {
		entry := &s.Entries[i]
		if entry.Kind == EntryShell && entry.Shell != nil && entry.Shell.Status == ShellRunning {
			return entry.Shell
		}
	}
	return nil
}

// LatestToolID names the most recent tool block, or "" when there is none.
//
// Ctrl+O operates on this block: with no cursor model in the transcript,
// the latest activity is the smallest deterministic rule consistent with
// the interaction model — the user just watched it run.
func (s *State) LatestToolID() string {
	for i := len(s.Entries) - 1; i >= 0; i-- {
		if entry := &s.Entries[i]; entry.Kind == EntryTool && entry.Tool != nil {
			return entry.Tool.ID
		}
	}
	return ""
}

// LatestExpandableBlockID names the most recent block with a hidden body, or
// false when there is none.
//
// Ctrl+O operates on this block. Tools and reasoning share one rule because
// both are presentation-only bodies; the rule stays deterministic by selecting
// the block the user just watched arrive.
func (s *State) LatestExpandableBlockID() (BlockID, bool) {
	for i := len(s.Entries) - 1; i >= 0; i-- {
		if entryExpandable(s.Entries[i]) {
			return blockIDAt(s.Entries, i), true
		}
	}
	return "", false
}

// toolIndex returns the transcript index of a tool block, or -1.
func (s *State) toolIndex(id string) int {
	for i := len(s.Entries) - 1; i >= 0; i-- {
		entry := &s.Entries[i]
		if entry.Kind == EntryTool && entry.Tool != nil && entry.Tool.ID == id {
			return i
		}
	}
	return -1
}

// shellIndex returns the transcript index of an escape block, or -1. A zero
// seq matches the most recent block, mirroring shell().
func (s *State) shellIndex(seq int) int {
	for i := len(s.Entries) - 1; i >= 0; i-- {
		entry := &s.Entries[i]
		if entry.Kind != EntryShell || entry.Shell == nil {
			continue
		}
		if seq == 0 || entry.Shell.Seq == seq {
			return i
		}
	}
	return -1
}

// AssistantText returns the concatenated committed assistant text, for tests
// and for the non-interactive renderer. A provisional candidate is buffered
// internally and is never part of the answer projection.
func (s *State) AssistantText() string {
	var sb strings.Builder
	for _, entry := range s.Entries {
		if entry.Kind == EntryAssistant && !entry.Provisional {
			sb.WriteString(entry.AssistantText)
		}
	}
	return sb.String()
}

// Events are the only way State changes. They are plain values so a test can
// build a script of them.

// Event is one state transition.
type Event interface{ eventKind() string }

// FrameTick advances the presentation clock without changing runtime state.
//
// It exists so fade phases and minimum dwell floors have a frame source that
// is independent of stream, tool, and spinner events. At is the instant the
// frame represents; zero means "now". A tick never delays execution: it only
// decides which visual phase the already-known state may show.
type FrameTick struct {
	// At is the instant this frame represents. Zero means the current time.
	At time.Time
}

func (FrameTick) eventKind() string { return "frame_tick" }

// UserSubmitted is a line the user entered.
type UserSubmitted struct {
	Text string
	// Seq identifies the turn. Zero means legacy callers without an id.
	Seq int
	// At is when the turn actually began, the authoritative start for the
	// model-phase activity line. Zero means unknown, and unknown shows no
	// elapsed time rather than a fabricated one.
	At time.Time
	// HistoryRecorded marks that turn preparation already appended the full
	// prompt to durable history before offloading it. Without this flag the
	// same prompt would be recorded twice: once before scratch and once when
	// the UI event is applied.
	HistoryRecorded bool
}

func (UserSubmitted) eventKind() string { return "user_submitted" }

// ReasoningDelta is streamed model reasoning text.
//
// It travels on its own channel because a reasoning trace is a different
// presentation block from the visible answer: it must be collapsible and must
// never be mistaken for prose the user asked for.
type ReasoningDelta struct {
	Text string
	// At is when the runtime received this delta. Zero means unknown, in
	// which case no duration is invented.
	At time.Time
	// Seq identifies the turn. Zero accepts any turn for legacy callers.
	Seq int
}

func (ReasoningDelta) eventKind() string { return "reasoning_delta" }

// AssistantDelta is streamed model text.
type AssistantDelta struct {
	Text string
	// At is when the runtime received this delta. It closes an open reasoning
	// trace at the moment the visible answer began.
	At time.Time
	// Seq identifies the turn. Zero accepts any turn for legacy callers.
	Seq int
}

func (AssistantDelta) eventKind() string { return "assistant_delta" }

// AssistantReconcile settles the buffered candidate of one turn with the exact
// value the runtime committed, or discards it under the runtime's own
// classification.
//
// Deltas are a progressive buffer, not the authoritative text: a delta can be
// dropped under backpressure, and the answer finalizer can rewrite the
// committed answer. Text is the whole final value, so the reducer replaces
// rather than appends. Answer is the control plane's disposition; the renderer
// never infers it from event order, empty text, or stream completion.
//
// Only AnswerCommitted settles the buffer as an answer. AnswerRejected keeps
// the buffer as one labelled display-only draft; when no candidate streamed (a
// completed-transport response), Text opens that draft so the refusal is still
// accountable. Every other disposition discards the buffer outright.
//
// A disposition is also the Thought boundary. Applying it reconciles every open
// reasoning trace before the answer is projected, so a final answer can never
// appear beside an activity that still claims to be running.
type AssistantReconcile struct {
	// Text is the exact committed answer, or the withheld prose for
	// AnswerRejected. It is ignored for other dispositions.
	Text   string
	Answer agent.AnswerDisposition
	// Reason is the control-plane review boundary for AnswerRejected. It is
	// shown verbatim under the withdrawn draft and is never synthesised by
	// the renderer.
	Reason string
	// At is when the turn settled. Zero means unknown.
	At time.Time
	// Seq identifies the turn. Zero accepts any turn for legacy callers.
	Seq int
}

func (AssistantReconcile) eventKind() string { return "assistant_reconcile" }

// ConclusionPublished publishes a terminal semantic outcome as the turn's
// final explanation.
//
// It exists for the run that stopped because verification could not be
// established and the model produced no committed answer. The block is
// authored by the runtime, not the model, and is published before the terminal
// footer so the user sees an outcome rather than an unexplained review status.
type ConclusionPublished struct {
	Conclusion agent.RunConclusion
	At         time.Time
	// Seq identifies the turn. Zero accepts any turn.
	Seq int
}

func (ConclusionPublished) eventKind() string { return "conclusion_published" }

// AssistantDone marks the end of a turn.
type AssistantDone struct {
	// At is when the turn settled. Zero means unknown.
	At time.Time
	// Seq identifies the turn. Zero accepts any turn for legacy callers.
	Seq int
	// Footer is the turn's single terminal status line, derived by the
	// runtime from its own verification state. Nil means the turn has no
	// settled verdict (an aborted turn that never ran). A cancelled turn is
	// closed by TurnCancelled instead, which owns the same slot.
	Footer *TurnFooter
}

func (AssistantDone) eventKind() string { return "assistant_done" }

// TurnCancelled is the single semantic cancellation transition for a turn.
// The reducer makes it idempotent: the first one wins, later duplicates and
// stale turns are dropped, so the renderer naturally receives one terminal
// cancellation state and the spinner projection converges to idle.
type TurnCancelled struct {
	// Seq identifies the turn. Zero means the current turn.
	Seq int
	// At is when cancellation settled. Zero means unknown.
	At time.Time
	// PendingTx, PendingTxID, PendingTxIDs, and PendingTxForeign carry the
	// uncommitted shadow state observed at cancellation so the cancelled
	// footer keeps the same canonical indicator and manual resolution hint as
	// every other turn outcome.
	PendingTx        string
	PendingTxID      string
	PendingTxIDs     []string
	PendingTxForeign bool
}

func (TurnCancelled) eventKind() string { return "turn_cancelled" }

// ToolStarted announces a call beginning.
//
// Summary describes what this particular call does, derived from its
// arguments at publication time — never inferred from assistant prose.
type ToolStarted struct {
	ID      string
	Name    string
	Summary string
	// Invocation is the full, untruncated target of the call. Summary is the
	// compact display form; the badge keeps this one so expanding a long
	// path or command reveals every segment instead of the cut summary.
	// Empty falls back to Summary for legacy callers.
	Invocation string
	At         time.Time
	// Seq identifies the turn. Zero accepts any turn for legacy callers.
	Seq int
}

func (ToolStarted) eventKind() string { return "tool_started" }

// ToolPreview updates a running call's summary.
type ToolPreview struct {
	ID      string
	Summary string
	// Seq identifies the turn. Zero accepts any turn for legacy callers.
	Seq int
}

func (ToolPreview) eventKind() string { return "tool_preview" }

// ToolFinished records a call's outcome.
//
// Summary is the compact, deterministic description of the outcome (line
// count, first error line), shown even when the full text below is bounded
// or truncated. IsError keeps success and failure distinct without
// re-deriving it from the text.
type ToolFinished struct {
	ID      string
	Text    string
	Summary string
	// Diff is the canonical unified diff from a mutation result, when the
	// tool produced one. /copy uses it as the fallback for a code-edit turn
	// whose prose contains no diff; Ctrl+O renders it as an expanded diff.
	Diff string
	// Path and Operation describe the mutation target when the result
	// carried structured mutation evidence. They stay empty for ordinary
	// tool calls rather than being inferred from the summary.
	Path      string
	Operation string
	IsError   bool
	// Guarded marks a call the workspace policy held back. It is a refusal,
	// never an execution failure, so the renderer must not use the error role.
	Guarded bool
	// Declined marks a call the human refused at the approval boundary.
	Declined  bool
	Truncated bool
	// Chart is the UI-only structured input a chart capability produced. The
	// model-facing Text remains the compact acknowledgement.
	Chart *chart.PlanInput
	// Browser is the UI-only structured evidence a browser_live result
	// carried. Nil for every other tool and for a result without Details.
	Browser *BrowserEvidence
	// TxPreview is the structured shadow preview carried by an agent-tx bash
	// outcome. Nil for every non-tx call.
	TxPreview *agent.TxPreview
	At        time.Time
	// Seq identifies the turn. Zero accepts any turn for legacy callers.
	Seq int
}

func (ToolFinished) eventKind() string { return "tool_finished" }

// ToolToggled flips one tool block between its collapsed and expanded
// projections. It carries only the call id: the target is the same
// semantic block, and the toggle never touches execution state.
type ToolToggled struct {
	// ID is the provider's tool call id to expand or collapse.
	ID string
}

func (ToolToggled) eventKind() string { return "tool_toggled" }

// ToolNodeToggled flips one node body inside an already-expanded batch tree.
// The run's macro disclosure and a node's detail are independent presentation
// flags; a node toggle never mutates execution state or the run's open state.
type ToolNodeToggled struct {
	// ID is the provider's tool call id whose detail row is toggled.
	ID string
}

func (ToolNodeToggled) eventKind() string { return "tool_node_toggled" }

// ReasoningToggled flips one reasoning block between collapsed and expanded.
// It carries the transcript block identity, not a provider call id, because
// reasoning has no execution identity.
type ReasoningToggled struct {
	// ID is the reasoning block's stable transcript identity.
	ID BlockID
}

func (ReasoningToggled) eventKind() string { return "reasoning_toggled" }

// ShellStarted announces a "!" escape command beginning.
type ShellStarted struct {
	// Command is the raw command as typed, without the leading "!".
	Command string
	// At is when execution began.
	At time.Time
	// Seq identifies the run so a late chunk from an aborted command is
	// dropped rather than appended to a newer block.
	Seq int
}

func (ShellStarted) eventKind() string { return "shell_started" }

// ShellDelta streams a chunk of combined command output.
type ShellDelta struct {
	// Text is the chunk appended to the running block.
	Text string
	// Seq identifies the run.
	Seq int
}

func (ShellDelta) eventKind() string { return "shell_delta" }

// ShellFinished records an escape command's outcome.
type ShellFinished struct {
	// ExitCode is the process exit status; -1 when unknown or aborted.
	ExitCode int
	// Duration is the engine's measured execution time.
	Duration time.Duration
	// Err carries a start or cancellation failure; empty on a normal exit.
	Err string
	// Truncated reports that the output hit the runner's cap.
	Truncated bool
	// At is when the command ended.
	At time.Time
	// Seq identifies the run.
	Seq int
}

func (ShellFinished) eventKind() string { return "shell_finished" }

// ChartShown appends a runtime-owned visualization. The payload is the
// re-plannable input, never a rendered chart: a resize must reflow the same
// data instead of scaling art produced for another width.
type ChartShown struct {
	Input chart.PlanInput
	At    time.Time
}

func (ChartShown) eventKind() string { return "chart_shown" }

// Notice adds a system line.
type Notice struct{ Text string }

func (Notice) eventKind() string { return "notice" }

// UpdateFound reports a newer release discovered in the background. It is
// chrome-only: it updates the header hint and never enters the transcript.
//
// This event is observation, not authority. Applying it must never start an
// installation; only the explicit /update command crosses that boundary.
type UpdateFound struct{ Version string }

func (UpdateFound) eventKind() string { return "update_found" }

// UpdateStarted marks an explicit /update in flight. It is emitted only by the
// command handler, never by an observation.
type UpdateStarted struct{}

func (UpdateStarted) eventKind() string { return "update_started" }

// UpdateProgress reports one stage of the explicit update already running.
type UpdateProgress struct{ Stage string }

func (UpdateProgress) eventKind() string { return "update_progress" }

// UpdateFinished closes an explicit update attempt.
//
// A successful install, or a truthful "already current", invalidates the
// availability hint. A failure keeps it: a newer release is still known to
// exist, so hiding the hint would misreport the machine's state.
type UpdateFinished struct {
	// InstalledVersion is the release now on disk. Empty when nothing was
	// installed.
	InstalledVersion string
	// AlreadyCurrent reports that the authority found no newer release.
	AlreadyCurrent bool
	// Err is the failure text. Non-empty preserves the availability hint.
	Err string
}

func (UpdateFinished) eventKind() string { return "update_finished" }

// UpdateRestartView is the restart-required card content. It is derived from
// UpdateFinished{InstalledVersion}: a verified install, not a separate event,
// is what makes a restart necessary.
type UpdateRestartView struct {
	// Version is the release now on disk.
	Version string
}

// PostUpdateChange is one release note rendered by the What's New card. It is
// presentation data: the host loads it from the binary's local changelog.
type PostUpdateChange struct {
	Type  string
	Title string
}

// PostUpdateView is the centered one-shot What's New acknowledgement.
//
// It exists only because a verified /update created a pending transition. A
// newer release merely being available, or a release having notes, never
// creates it.
type PostUpdateView struct {
	// Version is the release the transition installed.
	Version string
	// Title is the release's local notes title, or empty when the release has
	// no notes.
	Title string
	// Changes are bounded release notes, in changelog order.
	Changes []PostUpdateChange
	// URL is the human-facing release page the card links to. Empty hides the
	// link row; the card never invents a destination the host did not supply.
	URL string
	// Cursor is the highlighted row among the visible notes and, last, the
	// release link. It is presentation state, reset whenever the card opens.
	Cursor int
	// Err reports that the acknowledgement could not be persisted. The card
	// stays open so the user can retry or leave the pending state intact.
	Err string
	// LinkErr reports that the release page could not be opened. The card
	// stays open so the user can retry or dismiss it with Enter.
	LinkErr string
}

// PostUpdateOpened presents a pending post-update acknowledgement.
type PostUpdateOpened struct{ Notice PostUpdateView }

func (PostUpdateOpened) eventKind() string { return "post_update_opened" }

// PostUpdateMoved shifts the highlighted row within the visible notes and the
// release link. The highlight clamps at both ends so a repeated arrow key
// cannot leave the selectable rows.
type PostUpdateMoved struct{ Delta int }

func (PostUpdateMoved) eventKind() string { return "post_update_moved" }

// PostUpdateLinkFocused parks the highlight on the release link, which is how
// the "m" shortcut reaches it without walking the list.
type PostUpdateLinkFocused struct{}

func (PostUpdateLinkFocused) eventKind() string { return "post_update_link_focused" }

// PostUpdateLinkFailed keeps the card open when the release page could not be
// opened, so the notice is not consumed by an action that never happened.
type PostUpdateLinkFailed struct{ Err string }

func (PostUpdateLinkFailed) eventKind() string { return "post_update_link_failed" }

// PostUpdateAcknowledged dismisses the card after the user pressed Enter.
type PostUpdateAcknowledged struct{}

func (PostUpdateAcknowledged) eventKind() string { return "post_update_acknowledged" }

// PostUpdateAckFailed keeps the card open when persistence failed.
type PostUpdateAckFailed struct{ Err string }

func (PostUpdateAckFailed) eventKind() string { return "post_update_ack_failed" }

// ProviderStatusEvent reports one provider transport transition from the
// loop. It is presentation input, never an authority or retry decision.
type ProviderStatusEvent struct {
	Phase    string
	Attempt  int
	Attempts int
	Delay    time.Duration
	Status   int
	Message  string
	At       time.Time
	Seq      int
}

func (ProviderStatusEvent) eventKind() string { return "provider_status" }

// UsageUnknown marks the session's prior usage as unavailable. It is used
// when a stored transcript is resumed and no usage ledger was persisted.
type UsageUnknown struct{}

func (UsageUnknown) eventKind() string { return "usage_unknown" }

// UsageKnown clears the unavailable marker for a genuinely new session, whose
// ledger starts empty rather than unknown.
type UsageKnown struct{}

func (UsageKnown) eventKind() string { return "usage_known" }

// ContextUpdated sizes the budget display.
type ContextUpdated struct {
	Used   int
	Window int
}

func (ContextUpdated) eventKind() string { return "context_updated" }

// SessionMetricsUpdated reports the cumulative per-session token telemetry and
// elapsed duration from the runtime's ledger. The runtime owns the clock and
// the usage accounting; the state stores what it measured rather than reading
// the wall clock at render time, so Render stays pure. A zero field means
// unknown, and the helper bar hides an unknown counter instead of showing 0.
type SessionMetricsUpdated struct {
	// Input and Output are cumulative tokens across the session.
	Input  int
	Output int
	// Elapsed is the measured session duration.
	Elapsed time.Duration
}

func (SessionMetricsUpdated) eventKind() string { return "session_metrics_updated" }

// Compacted announces that history was summarised.
type Compacted struct {
	Messages    int
	Retained    int
	AfterTokens int
	Window      int
}

func (Compacted) eventKind() string { return "compacted" }

// ApprovalAsked opens a prompt.
type ApprovalAsked struct {
	ToolName string
	// Prompt, when non-empty, is a shell-specific label shown above the call.
	// It is used by the "!" shell escape, whose confirmation is not a tool
	// call.
	Prompt          string
	Reason          string
	Capability      string
	Risk            string
	Summary         string
	Action          string
	MutationPreview agent.MutationPreview
	// Mutating marks a call that changes state; the dialog accents a
	// destructive boundary differently from a read one.
	Mutating bool
	Expanded bool
	Choices  []string
	// Proposal, when non-nil, turns the prompt into a proposal decision. The
	// question, reason, and choices come from the request-derived proposal;
	// the dialog shell remains the one permission surface.
	Proposal *workspace.Proposal
	// Commit carries the /commit proposal payload when the prompt is a commit
	// decision.
	Commit *CommitProposalView
}

func (ApprovalAsked) eventKind() string { return "approval_asked" }

// ApprovalMoved shifts the highlighted choice.
type ApprovalMoved struct{ Delta int }

func (ApprovalMoved) eventKind() string { return "approval_moved" }

// ApprovalToggled opens or closes the approval payload. It never changes the
// selected answer, so inspecting a command cannot accidentally approve it.
type ApprovalToggled struct{}

func (ApprovalToggled) eventKind() string { return "approval_toggled" }

// ApprovalAnswered closes the prompt.
type ApprovalAnswered struct{}

func (ApprovalAnswered) eventKind() string { return "approval_answered" }

// quitConfirmChoices are the answers offered by the /q quit-confirmation
// dialog. The last is the safest so the default cursor lands on it: quitting
// must be a deliberate move off the resting place, never the resting place.
var quitConfirmChoices = []string{"Yes", "No"}

// QuitConfirmOpened asks whether the session should really exit. It is opened
// by /q; confirming quits, dismissing stays.
type QuitConfirmOpened struct{}

func (QuitConfirmOpened) eventKind() string { return "quit_confirm_opened" }

// QuitConfirmMoved shifts the quit-confirmation highlight. Positive goes down.
type QuitConfirmMoved struct{ Delta int }

func (QuitConfirmMoved) eventKind() string { return "quit_confirm_moved" }

// QuitConfirmClosed dismisses the quit-confirmation prompt without exiting.
type QuitConfirmClosed struct{}

func (QuitConfirmClosed) eventKind() string { return "quit_confirm_closed" }

// TransitionProposed opens the workspace-transition decision surface for a
// request the classifier placed in a lower-authority workspace. Opening it
// changes no authority: that waits for the user's answer (I2, I4-I6).
type TransitionProposed struct {
	// Text is the turn awaiting the decision.
	Text string
	// Current and Proposed are workspace labels, e.g. "BUILD" and "ASK".
	Current  string
	Proposed string
	// CurrentAccent and ProposedAccent are the semantics accents from the
	// producer (workspace.Style()), never invented here.
	CurrentAccent  string
	ProposedAccent string
	// Intent is the classified request, e.g. "READ".
	Intent string
	// Strength is the classifier's evidence level, e.g. "strong". It is a
	// level, never a percentage (I12).
	Strength string
	// Question is the heading, e.g. "Switch to ASK?".
	Question string
	// Reason is the one-line explanation under the heading.
	Reason string
	// Automatic marks a control-plane handoff. A human-decision prompt should
	// not be automatic; the field keeps the projection complete.
	Automatic bool
	// Kind names the decision, e.g. "handoff".
	Kind string
	// Handoff carries the transition's carried-context and workspace facts.
	Handoff *HandoffView
}

func (TransitionProposed) eventKind() string { return "transition_proposed" }

// TransitionMoved shifts the transition highlight. Positive moves toward the
// proposed workspace.
type TransitionMoved struct{ Delta int }

func (TransitionMoved) eventKind() string { return "transition_moved" }

// TransitionResolved clears the transition prompt. It is published exactly
// once per proposal, on accept, reject, or cancel, so the surface can never
// outlive the decision that consumed it.
type TransitionResolved struct{}

func (TransitionResolved) eventKind() string { return "transition_resolved" }

// PermissionsOpened opens the authority selector with the cursor parked on the
// authority in force. Request is non-empty only when the selector is resolving
// an ambiguous user intent; that request runs only after an explicit choice.
type PermissionsOpened struct {
	Title   string
	Reason  string
	Request string
}

func (PermissionsOpened) eventKind() string { return "permissions_opened" }

// PermissionsMoved shifts the authority highlight. Positive goes down; the
// registry wraps at both ends.
type PermissionsMoved struct{ Delta int }

func (PermissionsMoved) eventKind() string { return "permissions_moved" }

// PermissionsClosed dismisses the selector without changing authority.
type PermissionsClosed struct{}

func (PermissionsClosed) eventKind() string { return "permissions_closed" }

// StatusModalOpened shows the /status card with a snapshot of the facts to
// report. The view is copied, so the card is a stable read of the moment it
// opened.
type StatusModalOpened struct {
	// View is the snapshot the card renders.
	View StatusView
}

func (StatusModalOpened) eventKind() string { return "status_modal_opened" }

// StatusModalClosed dismisses the status card.
type StatusModalClosed struct{}

func (StatusModalClosed) eventKind() string { return "status_modal_closed" }

// SettingsOpened shows the /settings preferences surface.
type SettingsOpened struct{}

func (SettingsOpened) eventKind() string { return "settings_opened" }

// SettingsMoved shifts the settings highlight. Positive goes down; the row
// registry is small and wraps at both ends.
type SettingsMoved struct{ Delta int }

func (SettingsMoved) eventKind() string { return "settings_moved" }

// SettingsClosed dismisses the preferences surface without changing anything.
type SettingsClosed struct{}

func (SettingsClosed) eventKind() string { return "settings_closed" }

// TaskRailToggled applies the durable task-rail preference. The host owns
// persistence; the state event only makes the view obey the new value.
type TaskRailToggled struct{ Enabled bool }

func (TaskRailToggled) eventKind() string { return "task_rail_toggled" }

// FinalSyntaxFallbackChanged applies the durable opt-in non-cgo JS/TS
// completion parser fallback. The host owns persistence and the checker reads
// the live setting.
type FinalSyntaxFallbackChanged struct{ Enabled bool }

func (FinalSyntaxFallbackChanged) eventKind() string { return "final_syntax_fallback_changed" }

// AgentTxChanged publishes the agent-tx task-selection policy and effective
// execution boundary after the host applies a settings toggle or resolves the
// runtime status.
type AgentTxChanged struct {
	Policy string
	Status string
	Locked bool
}

func (AgentTxChanged) eventKind() string { return "agent_tx_changed" }

// AgentTxRunSelected publishes the resolved per-run choice for the status and
// footer projection. An empty Status clears the marker.
type AgentTxRunSelected struct {
	Status string
}

func (AgentTxRunSelected) eventKind() string { return "agent_tx_run_selected" }

// AgentTxPendingUpdated publishes the distinct pending-transaction badge. An
// empty TxID clears it.
type AgentTxPendingUpdated struct {
	TxID            string
	ChangedFiles    int
	TypeChanges     int
	TypeChangePaths []string
	Foreign         bool
	OtherTxIDs      []string
}

func (AgentTxPendingUpdated) eventKind() string { return "agent_tx_pending_updated" }

// AgentTxGuardOpened raises the non-destructive warning for a pending
// uncommitted transaction before a new task detaches the active pointer.
type AgentTxGuardOpened struct {
	TxID            string
	ChangedFiles    int
	TypeChanges     int
	TypeChangePaths []string
	Foreign         bool
	OtherTxIDs      []string
}

func (AgentTxGuardOpened) eventKind() string { return "agent_tx_guard_opened" }

// AgentTxGuardMoved shifts the highlighted guard choice.
type AgentTxGuardMoved struct{ Delta int }

func (AgentTxGuardMoved) eventKind() string { return "agent_tx_guard_moved" }

// AgentTxGuardNoticed records a failed guard action while leaving the warning
// open so the user can choose a different resolution.
type AgentTxGuardNoticed struct{ Text string }

func (AgentTxGuardNoticed) eventKind() string { return "agent_tx_guard_noticed" }

// AgentTxGuardClosed dismisses the pending-transaction warning.
type AgentTxGuardClosed struct{}

func (AgentTxGuardClosed) eventKind() string { return "agent_tx_guard_closed" }

// CleanupSettingsChanged applies the durable session-retention preference.
// The host owns persistence and the actual pruning pass.
type CleanupSettingsChanged struct {
	AutoPrune  bool
	KeepRecent int
}

func (CleanupSettingsChanged) eventKind() string { return "cleanup_settings_changed" }

// SuggestionProposed carries one parsed adaptive next-step command for the
// turn that produced it.
type SuggestionProposed struct {
	// Text is the single-line command the ghost text shows.
	Text string
	// Seq identifies the turn the suggestion answers.
	Seq int
}

func (SuggestionProposed) eventKind() string { return "suggestion_proposed" }

// SuggestionCleared drops the cached adaptive ghost without a transcript
// entry. A session boundary owns the next prompt, so old ghost text must not
// reappear in it.
type SuggestionCleared struct{}

func (SuggestionCleared) eventKind() string { return "suggestion_cleared" }

// SuggestionModeChanged applies the durable adaptive-suggestion policy. The
// host owns persistence; the state event makes the next turn obey it.
type SuggestionModeChanged struct{ Mode string }

func (SuggestionModeChanged) eventKind() string { return "suggestion_mode_changed" }

// SettingsNoticed reports a manual-clean outcome inside the open settings
// modal without adding a transcript entry.
type SettingsNoticed struct{ Text string }

func (SettingsNoticed) eventKind() string { return "settings_noticed" }

// UsageModalOpened shows the /usage inspector with a snapshot of the ledger
// and provider roster. The view is copied, so the card is a stable read of the
// moment it opened.
type UsageModalOpened struct {
	// View is the snapshot the card renders.
	View UsageView
}

func (UsageModalOpened) eventKind() string { return "usage_modal_opened" }

// UsageModalClosed dismisses the usage inspector.
type UsageModalClosed struct{}

func (UsageModalClosed) eventKind() string { return "usage_modal_closed" }

// SessionManagerOpened shows the Session Manager with a roster snapshot. The
// view is copied, so the roster is a stable read of the moment it opened.
type SessionManagerOpened struct {
	// View is the roster snapshot the manager renders.
	View SessionManagerState
}

func (SessionManagerOpened) eventKind() string { return "session_manager_opened" }

// SessionManagerClosed dismisses the Session Manager without acting.
type SessionManagerClosed struct{}

func (SessionManagerClosed) eventKind() string { return "session_manager_closed" }

// SessionManagerMoved shifts the roster highlight. Positive goes down; the
// list wraps at both ends.
type SessionManagerMoved struct{ Delta int }

func (SessionManagerMoved) eventKind() string { return "session_manager_moved" }

// SessionManagerPaged shifts the roster highlight by approximately one
// viewport without wrapping.
type SessionManagerPaged struct{ Delta int }

func (SessionManagerPaged) eventKind() string { return "session_manager_paged" }

// SessionManagerTop parks the highlight on the first session.
type SessionManagerTop struct{}

func (SessionManagerTop) eventKind() string { return "session_manager_top" }

// SessionManagerBottom parks the highlight on the last session.
type SessionManagerBottom struct{}

func (SessionManagerBottom) eventKind() string { return "session_manager_bottom" }

// SessionManagerReloaded replaces the roster after a write action, preserving
// the highlight by id when the selected session survives.
type SessionManagerReloaded struct {
	// Items is the fresh roster.
	Items []SessionItem
	// Notice reports the action that caused the reload.
	Notice string
}

func (SessionManagerReloaded) eventKind() string { return "session_manager_reloaded" }

// SessionManagerRenameStarted enters the inline rename editor, seeded with the
// highlighted session's current title.
type SessionManagerRenameStarted struct{}

func (SessionManagerRenameStarted) eventKind() string { return "session_manager_rename_started" }

// SessionManagerRenameChanged replaces the rename buffer.
type SessionManagerRenameChanged struct{ Text string }

func (SessionManagerRenameChanged) eventKind() string { return "session_manager_rename_changed" }

// SessionManagerConfirmAsked opens a destructive-action confirmation for one
// session.
type SessionManagerConfirmAsked struct {
	// ID is the session the action targets.
	ID int64
	// Action names the action and its consequence in words.
	Action string
}

func (SessionManagerConfirmAsked) eventKind() string { return "session_manager_confirm_asked" }

// SessionManagerModeCancelled returns the modal to browsing, discarding any
// in-progress rename or confirmation.
type SessionManagerModeCancelled struct{}

func (SessionManagerModeCancelled) eventKind() string { return "session_manager_mode_cancelled" }

// SessionManagerNoticed records an action outcome without changing the roster.
type SessionManagerNoticed struct{ Text string }

func (SessionManagerNoticed) eventKind() string { return "session_manager_noticed" }

// HelpCenterOpened shows the Command & Help Center with a registry snapshot.
// The view is copied, so the roster is a stable read of the moment it opened.
type HelpCenterOpened struct {
	// View is the command snapshot the modal renders.
	View HelpCenterState
}

func (HelpCenterOpened) eventKind() string { return "help_center_opened" }

// HelpCenterClosed dismisses the Command & Help Center without acting.
type HelpCenterClosed struct{}

func (HelpCenterClosed) eventKind() string { return "help_center_closed" }

// HelpCenterMoved shifts the command highlight. Positive goes down; the list
// wraps at both ends.
type HelpCenterMoved struct{ Delta int }

func (HelpCenterMoved) eventKind() string { return "help_center_moved" }

// HelpCenterViewSwitched cycles the active tab by delta, wrapping both ways.
// Each tab keeps its own query and highlight, so the switch is non-destructive.
type HelpCenterViewSwitched struct{ Delta int }

func (HelpCenterViewSwitched) eventKind() string { return "help_center_view_switched" }

// HelpCenterPaged shifts the command highlight by approximately one viewport
// without wrapping.
type HelpCenterPaged struct{ Delta int }

func (HelpCenterPaged) eventKind() string { return "help_center_paged" }

// HelpCenterTop parks the highlight on the first command.
type HelpCenterTop struct{}

func (HelpCenterTop) eventKind() string { return "help_center_top" }

// HelpCenterBottom parks the highlight on the last command.
type HelpCenterBottom struct{}

func (HelpCenterBottom) eventKind() string { return "help_center_bottom" }

// HelpCenterTyped inserts text into the search box at the cursor.
type HelpCenterTyped struct{ Text string }

func (HelpCenterTyped) eventKind() string { return "help_center_typed" }

// HelpCenterBackspaced deletes the rune before the search cursor.
type HelpCenterBackspaced struct{}

func (HelpCenterBackspaced) eventKind() string { return "help_center_backspaced" }

// HelpCenterDeleted deletes the rune under the search cursor.
type HelpCenterDeleted struct{}

func (HelpCenterDeleted) eventKind() string { return "help_center_deleted" }

// HelpCenterFilterCursorMoved shifts the search cursor. It never changes the
// highlight.
type HelpCenterFilterCursorMoved struct{ Delta int }

func (HelpCenterFilterCursorMoved) eventKind() string { return "help_center_filter_cursor_moved" }

// HelpCenterFilterCleared empties the search box and restores the highlight to
// the top of the full roster.
type HelpCenterFilterCleared struct{}

func (HelpCenterFilterCleared) eventKind() string { return "help_center_filter_cleared" }

// ConnectModalOpened shows the /connect Provider Manager with a roster
// snapshot. The view is copied, so the roster is a stable read of the moment it
// opened.
type ConnectModalOpened struct {
	// View is the roster snapshot the manager renders.
	View ConnectView
}

func (ConnectModalOpened) eventKind() string { return "connect_modal_opened" }

// ConnectModalClosed dismisses the Provider Manager without acting.
type ConnectModalClosed struct{}

func (ConnectModalClosed) eventKind() string { return "connect_modal_closed" }

// ConnectModalMoved shifts the roster highlight. Positive goes down; the list
// wraps at both ends.
type ConnectModalMoved struct{ Delta int }

func (ConnectModalMoved) eventKind() string { return "connect_modal_moved" }

// ConnectModalPaged shifts the roster highlight by approximately one viewport
// without wrapping.
type ConnectModalPaged struct{ Delta int }

func (ConnectModalPaged) eventKind() string { return "connect_modal_paged" }

// ConnectModalTop parks the highlight on the first provider.
type ConnectModalTop struct{}

func (ConnectModalTop) eventKind() string { return "connect_modal_top" }

// ConnectModalBottom parks the highlight on the last provider.
type ConnectModalBottom struct{}

func (ConnectModalBottom) eventKind() string { return "connect_modal_bottom" }

// DiffOpened installs the interactive diff inspector as the active overlay.
// The model owns its own repository reads; the program only routes keys and
// paints its View while it is set.
type DiffOpened struct {
	// Model is the inspector to show. A nil model is ignored by the overlay
	// render, so a caller must always pass a constructed one.
	Model *diffview.Model
}

func (DiffOpened) eventKind() string { return "diff_opened" }

// DiffClosed dismisses the inspector and returns the screen to the transcript.
type DiffClosed struct{}

func (DiffClosed) eventKind() string { return "diff_closed" }

// InputChanged sets the composed line.
type InputChanged struct{ Text string }

func (InputChanged) eventKind() string { return "input_changed" }

// QuitRequested ends the session.
type QuitRequested struct{}

func (QuitRequested) eventKind() string { return "quit_requested" }

// ToolSummaryForCall renders a one-line description of a call from its
// arguments.
//
// It exists so a long-running tool shows progress rather than a name, and it
// reads only the common keys: a tool that stores its target elsewhere still
// gets a name, which is better than a blank line. External capabilities carry
// an explicit "external" marker so network activity never reads as local
// execution.
func ToolSummaryForCall(name string, args map[string]any) string {
	summary := toolSummaryBody(name, args, false)
	if IsExternalTool(name) {
		return "external " + summary
	}
	return summary
}

// ToolInvocationForCall renders the same description as ToolSummaryForCall but
// keeps every argument value whole. Paths and URLs are already complete in the
// summary; this form additionally leaves long commands and patterns intact so
// expanding a block reveals every argument, not only its first 60 characters.
func ToolInvocationForCall(name string, args map[string]any) string {
	invocation := toolSummaryBody(name, args, true)
	if IsExternalTool(name) {
		return "external " + invocation
	}
	return invocation
}

// ToolActionForCall translates a tool call into the resolved action a person
// is being asked to approve. The summary names the invocation; this names its
// practical effect, so an abstract tool such as check or verify does not ask
// for trust in a capability label alone.
func ToolActionForCall(name string, args map[string]any) string {
	switch name {
	case "check":
		mode := strings.ToLower(footerStringArg(args, "mode"))
		if mode == "" {
			mode = "discover"
		}
		path := footerStringArg(args, "path")
		if path == "" {
			path = "."
		}
		if mode == "run" {
			return "Run the repository's checks in " + oneLineFull(path)
		}
		return "Discover test/build/static-analysis commands in " + oneLineFull(path) + " (dry-run; no process runs)"
	case "verify":
		service := nestedStringArg(args, "service", "command")
		checks := 0
		if list, ok := args["checks"].([]any); ok {
			checks = len(list)
		}
		count := countLabel(checks, "verification check")
		if service != "" {
			if checks == 0 {
				return "Start the service command below, run its checks, then stop it"
			}
			return "Start the service command below, run " + count + ", then stop it"
		}
		if checks > 0 {
			return "Run " + count
		}
		return "Run verification checks"
	case "targets":
		path := footerStringArg(args, "path")
		if path == "" {
			path = "."
		}
		return "List animated components in " + oneLineFull(path) + " (read-only)"
	case "bash":
		return "Run the exact shell command shown below"
	case "read":
		if path := footerStringArg(args, "path"); path != "" {
			return "Read " + oneLineFull(path)
		}
	case "write", "edit":
		if path := footerPathArg(args); path != "" {
			return "Change " + oneLineFull(path)
		}
	case "web_search":
		if query := footerStringArg(args, "query"); query != "" {
			return "Search the web for " + oneLineFull(query)
		}
	case "browser":
		operation := footerStringArg(args, "operation")
		if operation == "" {
			operation = "browser"
		}
		if rawURL := footerStringArg(args, "url"); rawURL != "" {
			return "Run browser " + operation + " against " + oneLineFull(rawURL)
		}
		return "Run browser " + operation
	case "browser_live":
		if footerStringArg(args, "operation") == "act" {
			action := footerStringArg(args, "action")
			target := footerStringArg(args, "selector")
			return strings.TrimSpace("Interact with the live page: " + action + " " + oneLineFull(target))
		}
	case "mcp_call":
		server := footerStringArg(args, "server")
		tool := footerStringArg(args, "tool")
		if server != "" || tool != "" {
			return "Call MCP " + oneLineFull(strings.TrimSpace(server+" "+tool))
		}
	}
	return ""
}

// nestedStringArg returns one trimmed string from a nested argument object.
func nestedStringArg(args map[string]any, object, key string) string {
	fields, ok := args[object].(map[string]any)
	if !ok {
		return ""
	}
	value, _ := fields[key].(string)
	return strings.TrimSpace(value)
}

// IsExternalTool reports whether a tool talks to an external actor.
//
// It is presentation only: authority is still decided by the security gate,
// never by this classification.
func IsExternalTool(name string) bool {
	switch name {
	case "search", "mcp_list", "mcp_read", "mcp_call", "browser", "web_fetch":
		return true
	}
	return false
}

// toolSummaryBody renders the tool-specific part of a call summary.
//
// full leaves commands and patterns unbounded for the expandable invocation;
// the compact summary keeps them short for the collapsed badge. Path and URL
// targets are always complete: their collapsed form is bounded at paint time,
// so the semantic value stays recoverable.
func toolSummaryBody(name string, args map[string]any, full bool) string {
	switch name {
	case "prepare_answer":
		if claims, ok := args["claims"].([]any); ok && len(claims) > 0 {
			return fmt.Sprintf("prepare_answer %d claim(s)", len(claims))
		}
		if claims, ok := args["claims"].([]string); ok && len(claims) > 0 {
			return fmt.Sprintf("prepare_answer %d claim(s)", len(claims))
		}
		return "prepare_answer"
	case "search":
		if query, ok := args["query"].(string); ok && query != "" {
			return fmt.Sprintf("search %s", oneLine(query))
		}
	case "mcp_list":
		if server, ok := args["server"].(string); ok && server != "" {
			return fmt.Sprintf("mcp_list %s", oneLine(server))
		}
		return "mcp_list"
	case "mcp_read", "mcp_call":
		server, _ := args["server"].(string)
		target, _ := args["tool"].(string)
		if target == "" {
			target, _ = args["resource"].(string)
		}
		if server != "" || target != "" {
			return fmt.Sprintf("%s %s %s", name, oneLine(server), oneLine(target))
		}
	case "browser":
		operation, _ := args["operation"].(string)
		if operation == "" {
			operation = "browser"
		}
		if rawURL, ok := args["url"].(string); ok && rawURL != "" {
			return fmt.Sprintf("browser %s %s", operation, oneLine(rawURL))
		}
		if index, ok := args["index"].(float64); ok {
			return fmt.Sprintf("browser %s #%d", operation, int(index))
		}
		return "browser " + operation
	case "browser_live":
		// The badge names the operation's target, not just the capability:
		// an assert row without its selector and predicate reads as tool
		// noise, and the value of the transcript is the evidence chain.
		operation, _ := args["operation"].(string)
		if operation == "" {
			operation = "browser_live"
		}
		switch operation {
		case "open":
			if rawURL, ok := args["url"].(string); ok && rawURL != "" {
				return "browser_live open " + oneLine(rawURL)
			}
		case "act":
			action, _ := args["action"].(string)
			selector, _ := args["selector"].(string)
			return strings.TrimSpace("browser_live act " + oneLine(action) + " " + oneLineFull(selector))
		case "assert":
			kind, _ := args["kind"].(string)
			selector, _ := args["selector"].(string)
			return strings.TrimSpace("browser_live assert " + oneLine(kind) + " " + oneLineFull(selector))
		case "observe":
			if selectors, ok := args["selectors"].([]any); ok && len(selectors) > 0 {
				return fmt.Sprintf("browser_live observe %d selector(s)", len(selectors))
			}
		}
		return "browser_live " + operation
	case "verify":
		if service, ok := args["service"].(map[string]any); ok {
			if command, ok := service["command"].(string); ok && command != "" {
				if full {
					return "verify " + strings.TrimSpace(sanitizeBlock(command))
				}
				return "verify " + oneLine(command)
			}
		}
		if checks, ok := args["checks"].([]any); ok {
			return fmt.Sprintf("verify %d check(s)", len(checks))
		}
		return "verify"
	}
	for _, key := range []string{"path", "command", "pattern", "url", "file"} {
		if value, ok := args[key]; ok {
			if text, ok := value.(string); ok && text != "" {
				// Paths and URLs are identified by their tail (the basename or
				// host), so their summary keeps both ends. Commands and patterns
				// keep their head because the verb and leading literal matter
				// more than the final argument.
				if key == "path" || key == "file" || key == "url" {
					// Targets identified by their tail stay complete in the
					// semantic summary. The collapsed badge bounds them at
					// paint time; pre-cutting here would make the full path
					// unrecoverable when the block is expanded.
					return fmt.Sprintf("%s %s", name, oneLineFull(text))
				}
				if full {
					if key == "command" || key == "pattern" {
						// Commands and patterns may be multi-line scripts. Keep
						// their structure so the approval dialog can inspect it.
						return fmt.Sprintf("%s %s", name, strings.TrimSpace(sanitizeBlock(text)))
					}
					return fmt.Sprintf("%s %s", name, oneLineFull(text))
				}
				return fmt.Sprintf("%s %s", name, oneLine(text))
			}
		}
	}
	return name
}

// oneLineFull collapses whitespace without bounding the result. It exists for
// presentation state that must remain recoverable in full, such as a path the
// user explicitly expands; the renderer still wraps it to the terminal.
func oneLineFull(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// CompactResultSummary derives the one-line outcome description for a
// finished tool call from its real output.
//
// It is deliberately generic: per-tool phrasing ("PASS — 27 tests") would
// require the renderer to understand every tool, which is how renderers
// become execution detectors. Line counts and the first error line are
// always honest. Empty and single-line successes need no summary — the
// badge plus the bounded body already says it.
func CompactResultSummary(text string, isError bool) string {
	trimmed := strings.TrimRight(text, "\n")
	if isError {
		first := trimmed
		if i := strings.Index(first, "\n"); i >= 0 {
			first = first[:i]
		}
		first = oneLine(first)
		if first == "" {
			return "error"
		}
		// Filesystem errors are the common exploratory failure, and their raw
		// form ("stat \"…\": no such file or directory") is long enough to
		// truncate away the part that matters. Reduce only states the text
		// actually proves; anything else keeps its own first line.
		lower := strings.ToLower(first)
		switch {
		case strings.Contains(lower, "no such file or directory"),
			strings.Contains(lower, "file does not exist"):
			return "file not found"
		case strings.Contains(lower, "permission denied"):
			return "permission denied"
		case strings.Contains(lower, "is a directory"):
			return "is a directory"
		}
		return "error: " + first
	}
	if trimmed == "" || !strings.Contains(trimmed, "\n") {
		return ""
	}
	lines := strings.Count(trimmed, "\n") + 1
	return fmt.Sprintf("%d lines", lines)
}

// guardedToolSummary names the workspace boundary that held a call. The copy
// is protective, not punitive: the call was never attempted, so the summary
// must never read as an execution failure.
func guardedToolSummary(authority string) string {
	switch strings.ToUpper(strings.TrimSpace(authority)) {
	case "ASK":
		return "guarded · ASK stays read-only (execution held)"
	case "FUZZ":
		return "guarded · FUZZ protects working tree (write held)"
	}
	return "guarded · workspace policy held the capability"
}

// oneLine collapses whitespace and truncates a value for a summary line.
//
// The cut lands on a rune boundary: a byte cut inside a multi-byte rune
// would show as � in the approval dialog this feeds.
func oneLine(text string) string {
	const max = 60
	collapsed := strings.Join(strings.Fields(text), " ")
	if len(collapsed) > max {
		cut := max
		for cut > 0 && !utf8.RuneStart(collapsed[cut]) {
			cut--
		}
		return collapsed[:cut] + "…"
	}
	return collapsed
}

// assistantChunkRunes bounds one AssistantDelta event so a long turn
// reveals chunk-by-chunk across successive renders instead of landing as
// a single block. Small turns stay a single event: chunking is
// progressive disclosure, never pacing — no timers, no blocked loop.
const assistantChunkRunes = 1024

// splitAssistantChunks slices text into rune-bounded chunks for
// sequential publishing. It returns nil for empty text, and the
// concatenation of the chunks always equals the input.
func splitAssistantChunks(text string) []string {
	if text == "" {
		return nil
	}
	runes := []rune(text)
	var out []string
	for len(runes) > 0 {
		n := assistantChunkRunes
		if n > len(runes) {
			n = len(runes)
		}
		out = append(out, string(runes[:n]))
		runes = runes[n:]
	}
	return out
}

// TruncateForDisplay cuts a long outcome so one tool cannot flood the view.
//
// The cut lands on a rune boundary for the same reason: the outcome is
// displayed (after sanitizeBlock repairs it to �), and keeping a whole
// character beats displaying a replacement glyph for half of one.
func TruncateForDisplay(text string, limit int) (string, bool) {
	if limit <= 0 || len(text) <= limit {
		return text, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "\n… [truncated]", true
}

// ModelID renders a model as "provider/id", matching the CLI's own format.
func ModelID(model ai.Model) string {
	return model.Ref()
}

// Command is a parsed slash command.
type Command struct {
	// Name is the command name without the leading slash.
	Name string
	// Args are the whitespace-separated arguments.
	Args []string
	// Raw is the line as typed, for echoing and error messages.
	Raw string
}

// ParseCommand parses a line that starts with "/".
//
// It reports ok=false for anything else, so a caller can treat a line as a
// command or a prompt without inspecting it itself. Arguments are split on
// whitespace only: quoting would need escaping rules that a typed command line
// rarely needs.
func ParseCommand(line string) (Command, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "/") {
		return Command{}, false
	}

	body := strings.TrimPrefix(trimmed, "/")
	fields := strings.Fields(body)
	if len(fields) == 0 {
		// A bare "/" is more likely a path or a typo than a command.
		return Command{}, false
	}
	return Command{
		Name: strings.ToLower(fields[0]),
		Args: fields[1:],
		Raw:  trimmed,
	}, true
}

// IsCommand reports whether a line is a slash command.
func IsCommand(line string) bool {
	_, ok := ParseCommand(line)
	return ok
}

// ParseSupport reports whether a line invokes the ephemeral support surface
// and returns its question.
//
// $sup is a capability of ASK, not a workspace and not a slash command (§10.1,
// I6): it is recognised separately so it can be routed to an isolated
// conversation that never touches the main context. A bare "$sup" carries an
// empty question, which the caller treats as "close the surface".
func ParseSupport(line string) (question string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed != "$sup" && !strings.HasPrefix(trimmed, "$sup ") && !strings.HasPrefix(trimmed, "$sup\t") {
		return "", false
	}
	return strings.TrimSpace(strings.TrimPrefix(trimmed, "$sup")), true
}

// CommandSubcommand documents one argument form of a command.
//
// It is help text only: the parent command's handler owns dispatch, so a
// subcommand row cannot invent a second routing path.
type CommandSubcommand struct {
	// Usage is the argument shape without the command word, e.g.
	// "inspect <server>".
	Usage string
	// Description is one line of help.
	Description string
}

// CommandSpec describes one command for the help listing.
type CommandSpec struct {
	// Name is the command word.
	Name string
	// Usage shows the arguments, e.g. "model <provider/id>".
	Usage string
	// Description is one line of help.
	Description string
	// Category groups the slash menu: WORKSPACE or CONTROL.
	Category string
	// Hidden keeps a command out of the listing, for aliases.
	Hidden bool
	// Subcommands documents argument forms that deserve their own help row.
	// The registry remains the single source for runtime help and generated
	// reference output.
	Subcommands []CommandSubcommand
}

// Slash command categories. Workspace commands change execution authority;
// control commands drive the UI. The menu renders them as separate groups,
// never one undifferentiated list.
const (
	// CommandGroupWorkspace holds /ask, /fuzz, /build.
	CommandGroupWorkspace = "WORKSPACE"
	// CommandGroupControl holds /model, /help and the rest.
	CommandGroupControl = "CONTROL"
)

// Commands is the registry.
//
// It lives beside the state machine rather than in the UI so the help text and
// the dispatch table cannot drift apart.
var Commands = []CommandSpec{
	{Name: "ask", Usage: "ask", Description: "Ask / read-only", Category: CommandGroupWorkspace},
	{Name: "fuzz", Usage: "fuzz", Description: "Explore / investigate", Category: CommandGroupWorkspace},
	{Name: "build", Usage: "build", Description: "Build / modify", Category: CommandGroupWorkspace},
	{Name: "new", Usage: "new [name]", Description: "start a new session", Category: CommandGroupControl},
	{Name: "help", Usage: "help", Description: "open the command & help center", Category: CommandGroupControl},
	{Name: "commands", Usage: "commands", Description: "open the command & help center", Category: CommandGroupControl},
	{Name: "clear", Usage: "clear", Description: "clear the transcript and start a fresh context", Category: CommandGroupControl},
	{Name: "cancel", Usage: "cancel", Description: "stop the running turn", Category: CommandGroupControl},
	{Name: "model", Usage: "model [provider/id]", Description: "browse or switch the model", Category: CommandGroupControl},
	{Name: "effort", Usage: "effort [level|off|auto]", Description: "show or set the active workspace's thinking effort", Category: CommandGroupControl},
	{Name: "models", Usage: "models", Description: "browse every known model", Hidden: true, Category: CommandGroupControl},
	{Name: "permissions", Usage: "permissions", Description: "choose the execution authority", Category: CommandGroupControl},
	{Name: "mode", Usage: "mode", Description: "choose the execution authority", Hidden: true, Category: CommandGroupControl},
	{Name: "sessions", Usage: "sessions", Description: "manage saved sessions: resume, new, rename, archive, delete", Category: CommandGroupControl},
	{Name: "resume", Usage: "resume", Description: "browse and resume saved sessions", Hidden: true, Category: CommandGroupControl},
	{Name: "jobs", Usage: "jobs", Description: "inspect background jobs", Category: CommandGroupControl},
	{Name: "task", Usage: "task [status|list|show|resume|cancel|accept]", Description: "manage durable tasks: inspect, list, resume, or abandon", Category: CommandGroupControl},
	{Name: "browser", Usage: "browser", Description: "show the live browser window when a browser session is active", Category: CommandGroupControl},
	{Name: "activity", Usage: "activity [n]", Description: "inspect what Ohgo executed, decided, and verified", Category: CommandGroupControl},
	{Name: "experience", Usage: "experience [list|show <id>|retire <id>|reject <id>]", Description: "inspect or retire learned execution experience", Hidden: true, Category: CommandGroupControl},
	{Name: "autonomy", Usage: "autonomy [manual|adaptive|candidates]", Description: "choose how much runs without a prompt; authority is unchanged", Hidden: true, Category: CommandGroupControl},
	{Name: "ledger", Usage: "ledger [n]", Description: "inspect recent action decisions and outcomes", Hidden: true, Category: CommandGroupControl},
	{Name: "learn", Usage: "learn", Description: "reflect on the last task's consequential decisions", Hidden: true, Category: CommandGroupControl},
	{Name: "audit", Usage: "audit", Description: "explain the last context projection and action surface", Category: CommandGroupControl},
	{Name: "theme", Usage: "theme [auto|dark|light]", Description: "choose the appearance", Category: CommandGroupControl},
	{Name: "settings", Usage: "settings", Description: "configure autonomy, experience, and interface preferences", Category: CommandGroupControl},
	{Name: "connect", Usage: "connect", Description: "set up a provider connection", Category: CommandGroupControl},
	{Name: "disconnect", Usage: "disconnect [provider]", Description: "remove a saved credential", Category: CommandGroupControl},
	{Name: "status", Usage: "status", Description: "show workspace, session, and authority status", Category: CommandGroupControl},
	{Name: "update", Usage: "update", Description: "install the latest release if one is available", Category: CommandGroupControl},
	{Name: "usage", Usage: "usage", Description: "inspect token usage, cost, and providers", Category: CommandGroupControl},
	{Name: "chart", Usage: "chart [dataset.json]", Description: "render runtime telemetry or a structured dataset as a chart (no model call)", Category: CommandGroupControl},
	{Name: "info", Usage: "info", Description: "show documentation and changelog", Category: CommandGroupControl},
	{Name: "about", Usage: "about", Description: "show documentation and changelog", Hidden: true, Category: CommandGroupControl},
	{Name: "docs", Usage: "docs", Description: "show documentation and changelog", Hidden: true, Category: CommandGroupControl},
	{Name: "changelog", Usage: "changelog", Description: "show documentation and changelog", Hidden: true, Category: CommandGroupControl}, {Name: "doctor", Usage: "doctor [--tools|--intelligence|--verbose|--json]", Description: "diagnose setup; drill into tools, intelligence, or full detail", Category: CommandGroupControl},
	{Name: "mcp", Usage: "mcp", Description: "manage MCP servers and capabilities", Category: CommandGroupControl, Subcommands: []CommandSubcommand{
		{Usage: "list", Description: "show configured MCP servers and cached status"},
		{Usage: "inspect <server>", Description: "inspect one MCP server"},
		{Usage: "refresh [server]", Description: "refresh MCP discovery"},
		{Usage: "enable <server>", Description: "enable one MCP server"},
		{Usage: "disable <server>", Description: "disable one MCP server"},
	}},
	{Name: "diff", Usage: "diff [target]", Description: "inspect the working-tree diff", Category: CommandGroupControl},
	{Name: "commit", Usage: "commit [--all|-a] [--compact|-c] [--retry|--edit]", Description: "propose one commit, or plan and approve all logical commits", Category: CommandGroupControl, Subcommands: []CommandSubcommand{
		{Usage: "-a", Description: "plan and approve every logical commit (alias --all)"},
		{Usage: "-c", Description: "coalesce fragmented changes into fewer logical commits (alias --compact; implies -a)"},
		{Usage: "--retry", Description: "discard the current proposal and prepare it again"},
		{Usage: "--edit", Description: "edit the commit message before committing"},
	}},
	{Name: "undo", Usage: "undo", Description: "revert the last agent edit", Category: CommandGroupControl},
	{Name: "redo", Usage: "redo", Description: "restore an undone agent edit", Category: CommandGroupControl},
	{Name: "restore", Usage: "restore [list|id]", Description: "restore a verified mutation-failure snapshot (confirmation required)", Category: CommandGroupControl, Subcommands: []CommandSubcommand{
		{Usage: "list", Description: "list this session's mutation-failure snapshots"},
		{Usage: "<id>", Description: "confirm and restore one snapshot"},
	}},
	{Name: "retry", Usage: "retry", Description: "re-send the last prompt", Category: CommandGroupControl},
	{Name: "copy", Usage: "copy [-a|--all|-c|--context]", Description: "copy the latest answer, all of it, or the session context", Category: CommandGroupControl, Subcommands: []CommandSubcommand{
		{Usage: "-a", Description: "copy the entire latest answer (alias --all)"},
		{Usage: "-c", Description: "copy the active session context (alias --context)"},
	}},
	{Name: "compact", Usage: "compact", Description: "compact context, preserving task state", Category: CommandGroupControl},
	{Name: "quit", Usage: "quit", Description: "exit the session", Hidden: true, Category: CommandGroupControl},
	{Name: "exit", Usage: "exit", Description: "exit the session", Hidden: true, Category: CommandGroupControl},
	{Name: "q", Usage: "q", Description: "exit the session", Hidden: true, Category: CommandGroupControl},
}

// SuggestCommand names the closest known command to a typo, for the "did you
// mean" hint. Distance 2 covers transpositions and one wrong letter without
// suggesting something unrelated for a genuinely unknown word.
func SuggestCommand(name string) (string, bool) {
	best, bestDist := "", 3
	for _, spec := range Commands {
		// Hidden aliases stay out of discovery (see filterCommands), so they
		// stay out of the suggestion too: hinting /mode for a typo would
		// surface a name the palette deliberately hides, and a hidden alias
		// can easily beat the command it aliases on distance.
		if spec.Hidden {
			continue
		}
		// Single-letter aliases match every single-letter typo at distance
		// 1 and would hijack suggestions like /a (meant /ask) into /q, so
		// they stay out of the hint while remaining runnable.
		if len(spec.Name) <= 1 {
			continue
		}
		if d := editDistance(name, spec.Name); d < bestDist {
			best, bestDist = spec.Name, d
		}
	}
	return best, best != ""
}

// editDistance is the Levenshtein distance over command names. Local because
// the vocabulary is a dozen short words: importing a diff engine for this
// would be the tail wagging the dog.
func editDistance(a, b string) int {
	la, lb := len(a), len(b)
	prev := make([]int, lb+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur := make([]int, lb+1)
		cur[0] = i
		for j := 1; j <= lb; j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			cur[j] = min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[lb]
}

func min3(a, b, c int) int {
	if a > b {
		a = b
	}
	if a > c {
		a = c
	}
	return a
}

// LookupCommand finds a command by name, case-insensitively.
func LookupCommand(name string) (CommandSpec, bool) {
	for _, spec := range Commands {
		if strings.EqualFold(spec.Name, name) {
			return spec, true
		}
	}
	return CommandSpec{}, false
}

// HelpText renders the command listing for the plain-text REPL's /help and
// /commands. The full-screen UI no longer prints this into the transcript: it
// opens the Command & Help Center instead, so the same registry is presented
// as a navigable, filterable modal.
func HelpText() string {
	indent := strings.Repeat(" ", modalPadX)
	var sb strings.Builder
	sb.WriteString(indent + "Commands:\n\n")
	for i, group := range []string{CommandGroupWorkspace, CommandGroupControl} {
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(indent + group + "\n")
		for _, spec := range Commands {
			if spec.Hidden {
				continue
			}
			if groupOf(spec) != group {
				continue
			}
			fmt.Fprintf(&sb, "%s  /%-22s %s\n", indent, spec.Usage, spec.Description)
			for _, sub := range spec.Subcommands {
				fmt.Fprintf(&sb, "%s    /%-20s %s\n", indent, spec.Name+" "+sub.Usage, sub.Description)
			}
		}
	}
	sb.WriteString("\n" + indent + "Anything else is sent to the model.")
	return strings.TrimRight(sb.String(), "\n")
}

// groupOf returns the menu group for a command. Empty categories from older
// callers fall back to CONTROL so help never loses a row.
func groupOf(spec CommandSpec) string {
	if spec.Category == CommandGroupWorkspace {
		return CommandGroupWorkspace
	}
	return CommandGroupControl
}

// Cleared is published when /clear wipes the transcript.
type Cleared struct{}

func (Cleared) eventKind() string { return "cleared" }

// ComposerChanged sets the composed text and cursor together.
//
// InputChanged stays for callers that replace the whole line (clearing after
// a command): it pins the cursor to the end, which is what "replace" means.
type ComposerChanged struct {
	// Text is the new composed text.
	Text string
	// Cursor is the rune offset where typing lands.
	Cursor int
}

func (ComposerChanged) eventKind() string { return "composer_changed" }

// PasteCollapsed folds a large multi-line paste into an inline chip. The
// payload is retained for submission and the label is inserted at the cursor.
type PasteCollapsed struct {
	// Text is the paste's full payload.
	Text string
	// Lines is the logical line count shown in the label.
	Lines int
}

func (PasteCollapsed) eventKind() string { return "paste_collapsed" }

// HistoryMoved browses recallable prompts. Positive delta goes older.
type HistoryMoved struct{ Delta int }

func (HistoryMoved) eventKind() string { return "history_moved" }

// PaletteMoved shifts the inline palette highlight. Positive goes down.
type PaletteMoved struct{ Delta int }

func (PaletteMoved) eventKind() string { return "palette_moved" }

// PaletteFilesLoaded installs the workspace roster the "@" trigger completes
// against. It is applied once per session, when the first "@" token appears,
// so a session that never references a file never pays for the walk.
type PaletteFilesLoaded struct{ Files []string }

func (PaletteFilesLoaded) eventKind() string { return "palette_files_loaded" }

// SlashActive reports whether the composer holds a completable slash line:
// single-line input starting with "/". Multiline input stays prose.
func SlashActive(input string) bool {
	if !strings.HasPrefix(input, "/") {
		return false
	}
	return !strings.Contains(input, "\n")
}

// SlashSuggestions filters the authoritative command registry by the text
// after the leading "/". Hidden aliases stay out, matching /help, so the
// list can never drift from what dispatch accepts. It is the "/" trigger's
// view of the unified palette, kept for callers that want commands only.
func SlashSuggestions(input string) []CommandSpec {
	if !SlashActive(input) {
		return nil
	}
	return filterCommands(strings.TrimPrefix(input, "/"))
}

// movePalette shifts the inline palette highlight, wrapping at both ends.
func (s *State) movePalette(delta int) {
	n := len(paletteEntriesFor(*s))
	if n == 0 {
		s.PaletteCursor = 0
		return
	}
	s.PaletteCursor = (s.PaletteCursor + delta) % n
	if s.PaletteCursor < 0 {
		s.PaletteCursor += n
	}
}

// MessageQueued holds a prompt typed while a turn runs.
type MessageQueued struct{ Text string }

func (MessageQueued) eventKind() string { return "message_queued" }

// QueueShifted drops the head of the queue once its turn starts.
type QueueShifted struct{}

func (QueueShifted) eventKind() string { return "queue_shifted" }

// QueueCleared drops every queued prompt.
type QueueCleared struct{}

func (QueueCleared) eventKind() string { return "queue_cleared" }

// maxQueued bounds prompts typed while a turn runs. Typing past it is
// reported rather than silently dropped, so the user knows where their words
// went.
const maxQueued = 5

// ScrollMoved shifts the viewport by lines. Positive goes up (older).
type ScrollMoved struct{ Delta int }

func (ScrollMoved) eventKind() string { return "scroll_moved" }

// ScrollToBottom re-engages the live edge.
type ScrollToBottom struct{}

func (ScrollToBottom) eventKind() string { return "scroll_to_bottom" }

// TerminalResized records the terminal size for viewport slicing.
type TerminalResized struct {
	Width  int
	Height int
}

func (TerminalResized) eventKind() string { return "terminal_resized" }

// Theme names.
const (
	// ThemeAuto follows the system appearance. It resolves to ThemeDark or
	// ThemeLight at the presentation boundary; it is never a palette.
	ThemeAuto = config.ThemeAuto
	// ThemeDark is the Midnight Slate appearance and the deterministic fallback.
	ThemeDark = config.ThemeDark
	// ThemeLight is the Warm Porcelain appearance.
	ThemeLight = config.ThemeLight
)

// Theme sources. They describe how the effective appearance was resolved and
// keep a detected system value distinguishable from the fallback.
const (
	// ThemeSourceSystem means auto resolved from the host's appearance.
	ThemeSourceSystem = "system"
	// ThemeSourceExplicit means the user forced dark or light.
	ThemeSourceExplicit = "explicit"
	// ThemeSourceFallback means auto could not detect the host and used dark.
	ThemeSourceFallback = "fallback"
)

// NormalizeThemePreference maps a stored choice to auto, dark, or light. The
// persisted format has one parser, owned by config; this alias keeps callers
// inside presentation from importing policy twice.
func NormalizeThemePreference(name string) string {
	return config.NormalizeThemePreference(name)
}

// NormalizeTheme maps an effective appearance name to a palette. Auto is not
// valid here: resolution must happen first. Anything unrecognised becomes
// dark, so a render can never fail.
func NormalizeTheme(name string) string {
	if strings.EqualFold(strings.TrimSpace(name), ThemeLight) {
		return ThemeLight
	}
	return ThemeDark
}

// Mouse modes: how the full-screen UI receives the wheel.
const (
	// MouseSelect never requests mouse reporting, so the terminal keeps text
	// selection and drag-copy. The wheel arrives as arrow keys via alternate
	// scroll mode, which terminals without it — and multiplexers such as tmux,
	// which consume the wheel for their own copy-mode — do not provide.
	MouseSelect = "select"
	// MouseReport requests real mouse events, so the wheel works everywhere
	// including inside tmux, at the cost of the terminal's own selection.
	MouseReport = "report"
)

// NormalizeMouse maps a configured mode to a known one. Anything unrecognised
// becomes MouseSelect: a typo must not silently cost the user drag-copy, which
// is the capability they are more likely to notice losing.
func NormalizeMouse(name string) string {
	if strings.EqualFold(strings.TrimSpace(name), MouseReport) {
		return MouseReport
	}
	return MouseSelect
}

// ThemeChanged resolves an appearance transition.
//
// Name is the effective palette (dark or light). Preference, when non-empty,
// records the stored choice that produced it; an empty value preserves the
// existing preference so a system-driven resolution never overwrites auto.
// Source names how the effective value was obtained.
type ThemeChanged struct {
	Name       string
	Preference string
	Source     string
}

func (ThemeChanged) eventKind() string { return "theme_changed" }

// PickerOpened shows a selection overlay.
type PickerOpened struct {
	// Kind selects what choosing means, e.g. "sessions", "models", "jobs",
	// or "themes".
	Kind string
	// Title heads the overlay.
	Title string
	// Cursor parks the initial highlight on an item index. It is clamped to
	// the visible roster, so a stale or out-of-range value cannot point past
	// the list.
	Cursor int
	// Items are the choices.
	Items []PickerItem
	// Loading reports the first catalog snapshot has not arrived yet.
	Loading bool
	// Origin names the snapshot: "live", "cached", "bundled", or "".
	Origin string
	// Stale reports cached rows shown while a refresh runs.
	Stale bool
}

func (PickerOpened) eventKind() string { return "picker_opened" }

// PickerToggled stages an MCP enable/disable change on the highlighted row.
// It never runs a hook or performs I/O.
type PickerToggled struct{}

func (PickerToggled) eventKind() string { return "picker_toggled" }

// PickerFilterChanged re-filters the visible items.
type PickerFilterChanged struct{ Text string }

func (PickerFilterChanged) eventKind() string { return "picker_filter_changed" }

// PickerMoved shifts the highlight. Positive goes down.
type PickerMoved struct{ Delta int }

func (PickerMoved) eventKind() string { return "picker_moved" }

// PickerPaged shifts the highlight by approximately one viewport.
// Positive goes down; paging parks at the ends rather than wrapping.
type PickerPaged struct{ Delta int }

func (PickerPaged) eventKind() string { return "picker_paged" }

// PickerTop parks the highlight on the first result.
type PickerTop struct{}

func (PickerTop) eventKind() string { return "picker_top" }

// PickerBottom parks the highlight on the last result.
type PickerBottom struct{}

func (PickerBottom) eventKind() string { return "picker_bottom" }

// PickerTyped inserts text into the query at the query cursor.
type PickerTyped struct{ Text string }

func (PickerTyped) eventKind() string { return "picker_typed" }

// PickerFilterBackspace deletes the rune before the query cursor.
type PickerFilterBackspace struct{}

func (PickerFilterBackspace) eventKind() string { return "picker_filter_backspace" }

// PickerFilterDelete deletes the rune under the query cursor.
type PickerFilterDelete struct{}

func (PickerFilterDelete) eventKind() string { return "picker_filter_delete" }

// PickerFilterCursorMoved shifts the query cursor. Positive goes right.
type PickerFilterCursorMoved struct{ Delta int }

func (PickerFilterCursorMoved) eventKind() string { return "picker_filter_cursor_moved" }

// PickerFilterCleared empties the query.
type PickerFilterCleared struct{}

func (PickerFilterCleared) eventKind() string { return "picker_filter_cleared" }

// PickerRowsChanged resizes the result window, e.g. after a resize.
type PickerRowsChanged struct{ Rows int }

func (PickerRowsChanged) eventKind() string { return "picker_rows_changed" }

// PickerClosed dismisses the overlay without choosing.
type PickerClosed struct{}

func (PickerClosed) eventKind() string { return "picker_closed" }

// ModelPlaneOpened opens the persistent split-pane model control surface.
//
// The caller owns the roster and the role list: it builds both from
// authoritative metadata and the configuration authority, so the plane never
// fabricates a model fact or a persistence decision.
type ModelPlaneOpened struct {
	// Providers is the provider pane, including the synthetic All row.
	Providers []ProviderRow
	// Models is the merged model roster.
	Models []ModelOption
	// Roles is the effective role configuration.
	Roles []RoleAssignment
	// Endpoints is the configured custom-endpoint roster.
	Endpoints []EndpointOption
	// ActiveRole is the role an Enter applies to in model mode.
	ActiveRole string
	// Loading reports the first roster has not arrived yet.
	Loading bool
	// Origin names the snapshot: "live", "cached", "bundled", "loading".
	Origin string
	// Stale reports cached rows shown while a refresh runs.
	Stale bool
	// SyncedAt is the newest successful provider fetch behind the roster.
	SyncedAt time.Time
	// Added and Removed are the latest sync's roster differences.
	Added   int
	Removed int
	// Failed counts providers whose latest refresh failed.
	Failed int
	// ActiveMissing names the runtime's active model when the opening roster
	// no longer lists it. It is displayed, never used to rewrite config.
	ActiveMissing string
}

func (ModelPlaneOpened) eventKind() string { return "model_plane_opened" }

// ModelPlaneClosed dismisses the control plane without applying anything.
type ModelPlaneClosed struct{}

func (ModelPlaneClosed) eventKind() string { return "model_plane_closed" }

// PlaneMoved shifts the highlight in the focused pane. Positive goes down.
type PlaneMoved struct{ Delta int }

func (PlaneMoved) eventKind() string { return "plane_moved" }

// PlanePaged shifts the highlight by approximately one viewport.
type PlanePaged struct{ Delta int }

func (PlanePaged) eventKind() string { return "plane_paged" }

// PlaneTop parks the highlight on the first row of the focused pane.
type PlaneTop struct{}

func (PlaneTop) eventKind() string { return "plane_top" }

// PlaneBottom parks the highlight on the last row of the focused pane.
type PlaneBottom struct{}

func (PlaneBottom) eventKind() string { return "plane_bottom" }

// PlaneFocusChanged moves focus between the two panes. Right=true focuses the
// right pane (models in model mode), false the left.
type PlaneFocusChanged struct{ Right bool }

func (PlaneFocusChanged) eventKind() string { return "plane_focus_changed" }

// PlaneFocusSet moves the keyboard to an explicit control. Tab cycling and
// programmatic focus both go through it so the mode stays in step.
type PlaneFocusSet struct{ Focus PlaneFocus }

func (PlaneFocusSet) eventKind() string { return "plane_focus_set" }

// PlaneFocusMoved steps the keyboard through the Tab order. Positive goes
// forward, negative goes back.
type PlaneFocusMoved struct{ Delta int }

func (PlaneFocusMoved) eventKind() string { return "plane_focus_moved" }

// PlaneModeToggled swaps model browsing and role assignment.
type PlaneModeToggled struct{}

func (PlaneModeToggled) eventKind() string { return "plane_mode_toggled" }

// PlaneFilterChanged replaces the query.
type PlaneFilterChanged struct{ Text string }

func (PlaneFilterChanged) eventKind() string { return "plane_filter_changed" }

// PlaneTyped inserts text into the query at the cursor.
type PlaneTyped struct{ Text string }

func (PlaneTyped) eventKind() string { return "plane_typed" }

// PlaneFilterBackspace deletes the rune before the query cursor.
type PlaneFilterBackspace struct{}

func (PlaneFilterBackspace) eventKind() string { return "plane_filter_backspace" }

// PlaneFilterDelete deletes the rune under the query cursor.
type PlaneFilterDelete struct{}

func (PlaneFilterDelete) eventKind() string { return "plane_filter_delete" }

// PlaneFilterCursorMoved shifts the query cursor.
type PlaneFilterCursorMoved struct{ Delta int }

func (PlaneFilterCursorMoved) eventKind() string { return "plane_filter_cursor_moved" }

// PlaneFilterCleared empties the query.
type PlaneFilterCleared struct{}

func (PlaneFilterCleared) eventKind() string { return "plane_filter_cleared" }

// PlaneVariantOpened starts the choose-a-variant prompt for the highlighted
// model. It is a no-op when the model needs no choice.
type PlaneVariantOpened struct{}

func (PlaneVariantOpened) eventKind() string { return "plane_variant_opened" }

// PlaneVariantMoved shifts the variant highlight. Positive goes down.
type PlaneVariantMoved struct{ Delta int }

func (PlaneVariantMoved) eventKind() string { return "plane_variant_moved" }

// PlaneVariantClosed dismisses the variant prompt without choosing.
type PlaneVariantClosed struct{}

func (PlaneVariantClosed) eventKind() string { return "plane_variant_closed" }

// PlaneEffortCycled moves the pending thinking effort among the highlighted
// model's authoritative options.
type PlaneEffortCycled struct{ Delta int }

func (PlaneEffortCycled) eventKind() string { return "plane_effort_cycled" }

// PlaneRoleCycled moves the active role in model mode.
type PlaneRoleCycled struct{ Delta int }

func (PlaneRoleCycled) eventKind() string { return "plane_role_cycled" }

// PlaneRoleStaged begins the roles-first transaction for the highlighted role:
// the role is staged and the flow moves to model selection. It never assigns.
type PlaneRoleStaged struct{}

func (PlaneRoleStaged) eventKind() string { return "plane_role_staged" }

// PlaneModelStaged begins the model-first transaction for a picked model: the
// model is staged and the flow moves to role selection. It never assigns.
type PlaneModelStaged struct{ Model ModelOption }

func (PlaneModelStaged) eventKind() string { return "plane_model_staged" }

// PlaneRoleChosen confirms the highlighted role in the role stage and advances
// to the effort (or apply) step.
type PlaneRoleChosen struct{}

func (PlaneRoleChosen) eventKind() string { return "plane_role_chosen" }

// PlaneModelChosen confirms the highlighted model in the roles-flow model step
// and advances to the effort (or apply) step.
type PlaneModelChosen struct{}

func (PlaneModelChosen) eventKind() string { return "plane_model_chosen" }

// PlaneStageCancelled backs out one step of the assignment transaction,
// discarding transient state without persisting or closing.
type PlaneStageCancelled struct{}

func (PlaneStageCancelled) eventKind() string { return "plane_stage_cancelled" }

// PlaneVariantConfirmed commits a chosen variant row and advances the flow.
type PlaneVariantConfirmed struct{ Model ModelOption }

func (PlaneVariantConfirmed) eventKind() string { return "plane_variant_confirmed" }

// PlaneAssigned records the outcome of an assignment attempt: the applied
// role, the refreshed role roster, and a one-line notice (confirmation or
// refusal).
type PlaneAssigned struct {
	// Result is the assignment that was applied.
	Result RoleAssignment
	// Roles is the refreshed effective role roster, or nil to leave it.
	Roles []RoleAssignment
	// Notice is the confirmation or refusal shown in the footer.
	Notice string
}

func (PlaneAssigned) eventKind() string { return "plane_assigned" }

// PlaneAuthOpened starts inline API-key entry for the highlighted provider.
type PlaneAuthOpened struct{}

func (PlaneAuthOpened) eventKind() string { return "plane_auth_opened" }

// PlaneAuthClosed abandons key entry without saving.
type PlaneAuthClosed struct{}

func (PlaneAuthClosed) eventKind() string { return "plane_auth_closed" }

// PlaneAuthTyped inserts text into the key entry at the cursor.
type PlaneAuthTyped struct{ Text string }

func (PlaneAuthTyped) eventKind() string { return "plane_auth_typed" }

// PlaneAuthBackspace deletes the rune before the entry cursor.
type PlaneAuthBackspace struct{}

func (PlaneAuthBackspace) eventKind() string { return "plane_auth_backspace" }

// PlaneAuthDelete deletes the rune under the entry cursor.
type PlaneAuthDelete struct{}

func (PlaneAuthDelete) eventKind() string { return "plane_auth_delete" }

// PlaneAuthCursorMoved shifts the entry cursor. Positive goes right.
type PlaneAuthCursorMoved struct{ Delta int }

func (PlaneAuthCursorMoved) eventKind() string { return "plane_auth_cursor_moved" }

// PlaneAuthClearedToStart deletes everything before the entry cursor.
type PlaneAuthClearedToStart struct{}

func (PlaneAuthClearedToStart) eventKind() string { return "plane_auth_cleared_to_start" }

// PlaneAuthClearedToEnd deletes everything from the entry cursor onward.
type PlaneAuthClearedToEnd struct{}

func (PlaneAuthClearedToEnd) eventKind() string { return "plane_auth_cleared_to_end" }

// PlaneAuthWordBack deletes the word before the entry cursor.
type PlaneAuthWordBack struct{}

func (PlaneAuthWordBack) eventKind() string { return "plane_auth_word_back" }

// PlaneAuthSaved records a successful key save: the prompt closes, the
// provider pane refreshes, and the footer confirms the provider.
type PlaneAuthSaved struct {
	// Providers is the refreshed provider pane, or nil to leave it.
	Providers []ProviderRow
	// Notice is the confirmation shown in the footer.
	Notice string
}

func (PlaneAuthSaved) eventKind() string { return "plane_auth_saved" }

// PlaneAuthFailed records a refused save. The prompt stays open so the key
// can be corrected; only the footer notice changes.
type PlaneAuthFailed struct {
	// Notice is the refusal shown in the footer.
	Notice string
}

func (PlaneAuthFailed) eventKind() string { return "plane_auth_failed" }

// PlaneRowsChanged resizes the list window, e.g. after a resize.
type PlaneRowsChanged struct{ Rows int }

func (PlaneRowsChanged) eventKind() string { return "plane_rows_changed" }

// PlaneEndpointsChanged swaps the configured endpoint roster from the
// configuration authority and returns to the endpoint list.
type PlaneEndpointsChanged struct {
	// Endpoints is the refreshed endpoint roster.
	Endpoints []EndpointOption
	// Providers is the refreshed provider pane, or nil to leave it.
	Providers []ProviderRow
	// Roles is the refreshed effective role roster, or nil to leave it.
	Roles []RoleAssignment
	// Notice is the confirmation or refusal.
	Notice string
}

func (PlaneEndpointsChanged) eventKind() string { return "plane_endpoints_changed" }

// PlaneEndpointOpened shows one configured endpoint's models.
type PlaneEndpointOpened struct{ Key string }

func (PlaneEndpointOpened) eventKind() string { return "plane_endpoint_opened" }

// PlaneEndpointAdded starts the compact editor for a new endpoint.
type PlaneEndpointAdded struct{}

func (PlaneEndpointAdded) eventKind() string { return "plane_endpoint_added" }

// PlaneEndpointEdited starts the compact editor for the visible endpoint.
type PlaneEndpointEdited struct{}

func (PlaneEndpointEdited) eventKind() string { return "plane_endpoint_edited" }

// PlaneEndpointBack returns one level from discovery, editor, or detail.
type PlaneEndpointBack struct{}

func (PlaneEndpointBack) eventKind() string { return "plane_endpoint_back" }

// PlaneEndpointFieldMoved moves the editor's focused field.
type PlaneEndpointFieldMoved struct{ Delta int }

func (PlaneEndpointFieldMoved) eventKind() string { return "plane_endpoint_field_moved" }

// PlaneEndpointCursorMoved moves the cursor inside the focused field.
type PlaneEndpointCursorMoved struct{ Delta int }

func (PlaneEndpointCursorMoved) eventKind() string { return "plane_endpoint_cursor_moved" }

// PlaneEndpointTyped inserts text into the focused field.
type PlaneEndpointTyped struct{ Text string }

func (PlaneEndpointTyped) eventKind() string { return "plane_endpoint_typed" }

// PlaneEndpointBackspace deletes before the focused cursor.
type PlaneEndpointBackspace struct{}

func (PlaneEndpointBackspace) eventKind() string { return "plane_endpoint_backspace" }

// PlaneEndpointDelete deletes at the focused cursor.
type PlaneEndpointDelete struct{}

func (PlaneEndpointDelete) eventKind() string { return "plane_endpoint_delete" }

// PlaneEndpointProbeStarted marks a probe in flight and records its sequence.
type PlaneEndpointProbeStarted struct{ Seq int }

func (PlaneEndpointProbeStarted) eventKind() string { return "plane_endpoint_probe_started" }

// PlaneEndpointProbeFinished records probe evidence for the matching request.
type PlaneEndpointProbeFinished struct {
	Seq       int
	BaseURL   string
	APIKeyEnv string
	Result    EndpointProbeResult
}

func (PlaneEndpointProbeFinished) eventKind() string { return "plane_endpoint_probe_finished" }

// PlaneEndpointProbing marks a detail-view probe in flight.
type PlaneEndpointProbing struct{ Seq int }

func (PlaneEndpointProbing) eventKind() string { return "plane_endpoint_probing" }

// PlaneEndpointEvidence records detail-view probe evidence. It is never
// persistence authority.
type PlaneEndpointEvidence struct {
	Seq    int
	Key    string
	Result EndpointProbeResult
}

func (PlaneEndpointEvidence) eventKind() string { return "plane_endpoint_evidence" }

// PlaneEndpointDiscoveryOpened shows discovered/model selection.
type PlaneEndpointDiscoveryOpened struct{}

func (PlaneEndpointDiscoveryOpened) eventKind() string { return "plane_endpoint_discovery_opened" }

// PlaneEndpointDiscoveryMoved shifts the discovered-model highlight.
type PlaneEndpointDiscoveryMoved struct{ Delta int }

func (PlaneEndpointDiscoveryMoved) eventKind() string { return "plane_endpoint_discovery_moved" }

// PlaneEndpointDiscoveryToggled flips the highlighted model's selection.
type PlaneEndpointDiscoveryToggled struct{}

func (PlaneEndpointDiscoveryToggled) eventKind() string { return "plane_endpoint_discovery_toggled" }

// PlaneEndpointDiscoveryAdded copies the selection into the editor draft.
type PlaneEndpointDiscoveryAdded struct{}

func (PlaneEndpointDiscoveryAdded) eventKind() string { return "plane_endpoint_discovery_added" }

// PlaneEndpointDeleteAsked opens the y/n confirmation for the visible endpoint.
type PlaneEndpointDeleteAsked struct{}

func (PlaneEndpointDeleteAsked) eventKind() string { return "plane_endpoint_delete_asked" }

// PlaneEndpointDeleteCancelled dismisses the confirmation.
type PlaneEndpointDeleteCancelled struct{}

func (PlaneEndpointDeleteCancelled) eventKind() string { return "plane_endpoint_delete_cancelled" }

// PlaneEndpointFailed reports a refused save/delete without losing the editor.
type PlaneEndpointFailed struct{ Notice string }

func (PlaneEndpointFailed) eventKind() string { return "plane_endpoint_failed" }

// HistoryReplaced swaps the transcript for replayed entries on resume.
type HistoryReplaced struct {
	// Entries is the replayed transcript, oldest first.
	Entries []Entry
}

func (HistoryReplaced) eventKind() string { return "history_replaced" }

// ConnectKeyOpened opens the /connect API-key modal over a provider snapshot.
// The view is copied, so the modal works on a stable read of the provider.
type ConnectKeyOpened struct {
	// View is the credential modal state to show.
	View ConnectKeyView
}

func (ConnectKeyOpened) eventKind() string { return "connect_key_opened" }

// ConnectKeyClosed dismisses the API-key modal without submitting.
type ConnectKeyClosed struct{}

func (ConnectKeyClosed) eventKind() string { return "connect_key_closed" }

// ConnectKeyChanged replaces the masked credential buffer.
type ConnectKeyChanged struct{ Key string }

func (ConnectKeyChanged) eventKind() string { return "connect_key_changed" }

// ConnectKeyValidating marks the credential check in flight, locking the
// field and clearing any prior failure.
type ConnectKeyValidating struct{}

func (ConnectKeyValidating) eventKind() string { return "connect_key_validating" }

// ConnectKeyFailed reports a rejected credential in place, so the modal stays
// open and the key can be fixed without redoing the flow.
type ConnectKeyFailed struct{ Error string }

func (ConnectKeyFailed) eventKind() string { return "connect_key_failed" }

// DoctorLine is one diagnostic row for the /doctor overlay output.
type DoctorLine struct {
	// Section groups the row, e.g. "Model & Provider". Empty keeps the row
	// with the previous section.
	Section string
	// Name is the check, e.g. "credentials".
	Name string
	// Status is OK, FALLBACK, OPTIONAL, WARN, ERROR, or a drill-down label.
	Status string
	// Detail is the outcome or fix. It never carries secret bytes: sources
	// are named ("environment (X)"), values never printed.
	Detail string
	// Informational marks a recommendation or drill-down row. The failure
	// tally excludes it.
	Informational bool
	// Hint prints a plain footer hint rather than a table row.
	Hint bool
	// Raw prints Detail verbatim, used for --json in the notice surfaces.
	Raw bool
}

// ProbeStarted records that a background connection probe is in flight. The
// header names the check only while it is running or after a result lands;
// before the first probe the connection segment stays absent.
type ProbeStarted struct{}

func (ProbeStarted) eventKind() string { return "probe_started" }

// ProbeFinished records a background connection probe. Probes run off the
// update goroutine so a slow endpoint never freezes the UI; the result lands
// here and the header reflects it.
type ProbeFinished struct {
	// OK reports the endpoint answered and accepted the credential.
	OK bool
	// Detail is the one-line outcome.
	Detail string
}

func (ProbeFinished) eventKind() string { return "probe_finished" }

// AutonomyUpdated records the autonomy policy in force for chrome.
//
// It is separate from WorkspaceUpdated because authority and autonomy are
// orthogonal: one decides what may run, the other decides whether an
// already-permitted action still owes a prompt.
type AutonomyUpdated struct {
	// Mode is "manual" or "adaptive". Empty resolves to the safe default.
	Mode string
}

func (AutonomyUpdated) eventKind() string { return "autonomy_updated" }

// WorkspaceUpdated carries out-of-band chrome metadata: working directory,
// session label, measured usage text, and the execution authority. It never
// touches the transcript, so a resize or a usage tick cannot duplicate
// requests or mutate history.
type WorkspaceUpdated struct {
	// Cwd is the working directory for the status line. Empty leaves it.
	Cwd string
	// Session names the session, e.g. "#12". Empty leaves it.
	Session string
	// UsageText is the preformatted measured spend, e.g. "(0.02$)" or
	// "(free)". Empty clears it.
	UsageText string
	// Workspace is the execution authority label, e.g. "BUILD".
	Workspace string
	// WorkspaceAccent is the semantic accent for the authority. The producer
	// reads it from workspace.Style(), so the TUI never hardcodes a workspace
	// colour (§9). The view resolves the light-screen form from the label and
	// the active theme; this value remains the dark-screen fallback.
	WorkspaceAccent string
	// HasCwd, HasSession, HasUsage, HasWorkspace mark which fields apply: an
	// empty string can be a deliberate clear, not just an omission.
	HasCwd       bool
	HasSession   bool
	HasUsage     bool
	HasWorkspace bool
	// User is the local display name. HasUser marks it applies.
	User    string
	HasUser bool
	// Greeting is the time-of-day greeting. HasGreeting marks it applies.
	Greeting    string
	HasGreeting bool
	// GitBranch and GitStatus carry truthful repository state. HasGit marks
	// they apply. GitStaged, GitModified, and GitUntracked carry the counts
	// when GitKnown is set; an unknown status leaves GitKnown false so the
	// card reports the summary line alone rather than inventing zeros.
	GitBranch    string
	GitStatus    string
	GitStaged    int
	GitModified  int
	GitUntracked int
	GitKnown     bool
	HasGit       bool
	// Ready names runtime readiness. HasReady marks it applies.
	Ready    string
	HasReady bool
}

func (WorkspaceUpdated) eventKind() string { return "workspace_updated" }

// IdentityUpdated carries the runtime identity facts: local display name,
// greeting, git state, and readiness. It never touches the transcript.
type IdentityUpdated struct {
	// User is the local display name. Empty clears it.
	User string
	// Greeting is the time-of-day greeting.
	Greeting string
	// GitBranch is the short branch name.
	GitBranch string
	// GitStatus is the cleanliness summary.
	GitStatus string
	// GitStaged, GitModified, and GitUntracked are the status counts;
	// GitKnown marks them measured. Unknown counts stay zero so /status never
	// reports a fabricated clean tree.
	GitStaged    int
	GitModified  int
	GitUntracked int
	GitKnown     bool
	// Ready names runtime readiness.
	Ready string
}

func (IdentityUpdated) eventKind() string { return "identity_updated" }

// SessionTitleUpdated reports a locally derived title. It carries only the
// durable result: the label is stored before the event is published, so no
// in-flight state exists to represent.
type SessionTitleUpdated struct {
	// ID is the session the title belongs to.
	ID int64
	// Title is the persisted label.
	Title string
}

func (SessionTitleUpdated) eventKind() string { return "session_title_updated" }

// SessionProtectionUpdated reports that a session's retention tag changed. It
// carries the persisted result, so the live composer border can show or clear
// the marker without re-reading the store.
type SessionProtectionUpdated struct {
	// ID is the session whose tag changed.
	ID int64
	// Protected is the persisted retention tag.
	Protected bool
}

func (SessionProtectionUpdated) eventKind() string { return "session_protection_updated" }

// SupportStatus is where a support turn is in its lifecycle.
type SupportStatus string

// Support lifecycle states.
const (
	// SupportIdle means the panel is open for input with no turn in flight.
	SupportIdle SupportStatus = "idle"
	// SupportRunning means a support request is executing.
	SupportRunning SupportStatus = "running"
	// SupportCompleted means the support response finished.
	SupportCompleted SupportStatus = "completed"
	// SupportCancelled means the support turn was cancelled.
	SupportCancelled SupportStatus = "cancelled"
	// SupportFailed means the support turn ended in an error.
	SupportFailed SupportStatus = "failed"
)

// SupportPanel is the ephemeral $sup overlay state.
//
// It owns the support interaction while open: its input, the in-flight or
// finished response, and the effective SUP model identity the runtime
// resolved. It is discarded on close and never enters the normal
// transcript, history, or session.
type SupportPanel struct {
	// Input is the support request being composed.
	Input string
	// Cursor is the rune offset in Input where typing lands.
	Cursor int
	// Request is the submitted support question for the current turn.
	Request string
	// Response is the streamed support answer for the current turn.
	Response string
	// Status is the lifecycle position of the current turn.
	Status SupportStatus
	// Seq identifies the current support turn. Stale events are dropped.
	Seq int
	// Model is the effective SUP model reference, e.g. "provider/id".
	Model string
	// Effort is the effective thinking effort, or "" when unset.
	Effort string
	// Error carries a failure message when Status is SupportFailed.
	Error string
	// Scroll is the response viewport offset in lines above the live edge.
	// Zero follows new output; positive looks back at older lines while
	// streaming continues underneath. It is presentation-only and never
	// enters the transcript, history, or session.
	Scroll int
}

// SupportInputFocused reports whether the panel owns printable input: the
// panel is open and no support turn is running.
func (s *State) SupportInputFocused() bool {
	if s.SupportPanel == nil {
		return false
	}
	return s.SupportPanel.Status != SupportRunning
}

// SupportBusy reports whether a support turn is in flight.
func (s *State) SupportBusy() bool {
	return s.SupportPanel != nil && s.SupportPanel.Status == SupportRunning
}

// SupportOpened opens the ephemeral surface without starting a turn. A
// bare "$sup" carries no request, so no provider call occurs yet.
type SupportOpened struct {
	// Model is the effective SUP model reference for display.
	Model string
	// Effort is the effective thinking effort for display.
	Effort string
}

func (SupportOpened) eventKind() string { return "support_opened" }

// SupportInputChanged sets the support composer's text and cursor.
type SupportInputChanged struct {
	// Text is the new support input.
	Text string
	// Cursor is the rune offset where typing lands.
	Cursor int
}

func (SupportInputChanged) eventKind() string { return "support_input_changed" }

// SupportStarted begins one support turn with its own sequence identity.
type SupportStarted struct {
	// Seq identifies the support turn.
	Seq int
	// Request is the submitted support question.
	Request string
	// Model is the effective SUP model reference.
	Model string
	// Effort is the effective thinking effort.
	Effort string
}

func (SupportStarted) eventKind() string { return "support_started" }

// SupportDelta streams one chunk of the support answer.
type SupportDelta struct {
	// Seq identifies the support turn.
	Seq int
	// Text is the chunk to append.
	Text string
}

func (SupportDelta) eventKind() string { return "support_delta" }

// SupportDone marks a support turn successfully completed.
type SupportDone struct {
	// Seq identifies the support turn.
	Seq int
	// Text is appended when the transport did not stream (empty otherwise).
	Text string
}

func (SupportDone) eventKind() string { return "support_done" }

// SupportFailedEvent marks a support turn failed with an error.
type SupportFailedEvent struct {
	// Seq identifies the support turn.
	Seq int
	// Error is the user-visible failure.
	Error string
}

func (SupportFailedEvent) eventKind() string { return "support_failed" }

// SupportCancelledEvent is the single semantic cancellation transition
// for a support turn: the first one wins, later duplicates and stale
// turns are dropped.
type SupportCancelledEvent struct {
	// Seq identifies the support turn.
	Seq int
	// Text is the user-visible cancellation line. Empty renders "cancelled".
	Text string
}

func (SupportCancelledEvent) eventKind() string { return "support_cancelled" }

// SupportTurn records one ephemeral $sup exchange. It never persists and never
// enters the model's context (I17).
//
// It is the legacy single-event form: it opens the overlay (when needed)
// with the finished exchange, so older callers keep working while the
// interactive path streams through SupportStarted/SupportDelta/SupportDone.
type SupportTurn struct {
	// Question is what the user asked.
	Question string
	// Answer is the support model's reply.
	Answer string
}

func (SupportTurn) eventKind() string { return "support_turn" }

// SupportClosed dismisses the ephemeral surface, removing its entries.
type SupportClosed struct{}

func (SupportClosed) eventKind() string { return "support_closed" }

// SupportScrolled moves the support response viewport. Positive Delta looks
// back at older lines; negative returns toward the live edge. The view
// clamps to the content, so overshoot simply parks at the oldest line.
type SupportScrolled struct {
	// Delta is the lines to move. Positive goes up (older).
	Delta int
}

func (SupportScrolled) eventKind() string { return "support_scrolled" }

// SupportScrollToBottom re-engages the support live edge.
type SupportScrollToBottom struct{}

func (SupportScrollToBottom) eventKind() string { return "support_scroll_to_bottom" }

// ModelOption is one enriched model row for the picker. Detail lines are
// built by the caller (which owns the catalog); the picker only renders
// them, so the TUI never fabricates model facts.
type ModelOption struct {
	// ID is the native "provider/id" reference the switcher resolves.
	ID string
	// Provider groups the picker and stays distinct per source catalog:
	// the same underlying model under two providers is two rows.
	Provider string
	// Title is the display name, defaulting to ID.
	Title string
	// Detail is preformatted context/price/capability text. Empty hides it.
	Detail string
	// Active marks the current model.
	Active bool
	// Name is the display name from the source catalog, distinct from the
	// canonical ID. Empty falls back to Title for matching.
	Name string
	// Context is the context window in tokens, or zero when unknown.
	Context int
	// ContextAutomatic reports Context is a conservative fallback rather
	// than discovered or user-verified metadata.
	ContextAutomatic bool
	// PriceKnown reports explicit pricing metadata backs this row. Free is
	// meaningless without it, and the row must not claim a price.
	PriceKnown bool
	// Free reports verified zero pricing. Only meaningful when PriceKnown.
	Free bool
	// Origin names the snapshot behind the row: "live", "cached", or
	// "bundled". It tells the UI what freshness to claim, never a fact
	// about the model itself.
	Origin string
	// Capabilities lists confirmed capabilities, e.g. "reasoning",
	// "images". Absent means unconfirmed, never unsupported-by-default.
	Capabilities []string
	// MaxOutput is the model's maximum completion in tokens, or zero when
	// unknown.
	MaxOutput int
	// MaxOutputAutomatic reports MaxOutput is a conservative fallback.
	MaxOutputAutomatic bool
	// CostInput, CostOutput, CostCacheRead and CostCacheWrite are the
	// per-million-token USD schedule. They are meaningful only when
	// PriceKnown is true; a zero under PriceKnown is a real zero (free),
	// not a missing value.
	CostInput      float64
	CostOutput     float64
	CostCacheRead  float64
	CostCacheWrite float64
	// InputModalities lists the content kinds the model accepts, e.g.
	// "text", "image". Empty means unknown, never unsupported.
	InputModalities []string
	// ThinkingEfforts lists the effort levels the model exposes, in
	// ascending cost order. Empty means no explicit ladder; Reasoning and
	// ReasoningKnown then decide support.
	ThinkingEfforts []string
	// Reasoning reports the model accepts a thinking budget.
	Reasoning bool
	// ReasoningKnown reports Reasoning is authoritative. False means the
	// source said nothing, so the UI renders "unknown", never
	// "unsupported".
	ReasoningKnown bool

	// searchBlob is the lowercase match corpus, built once when the snapshot
	// is assembled. Keypress filtering must not lowercase and concatenate
	// every row again; empty falls back to building it on demand for rows
	// constructed outside a snapshot.
	searchBlob string
}

// indexModelSearch precomputes each row's lowercase match corpus in place.
// It runs when a roster is built or replaced, never on the keypress path.
func indexModelSearch(options []ModelOption) {
	for i := range options {
		options[i].searchBlob = modelSearchCorpus(options[i])
	}
}

// sameModelOptions reports whether two rosters are indistinguishable to the
// control plane. A refresh that changes nothing must not swap the rows out
// from under the user's cursor.
func sameModelOptions(a, b []ModelOption) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		// Origin is per-row provenance, not a displayed fact: the plane shows
		// freshness once for the whole roster, so cached->live alone must not
		// rebuild the rows. Changed facts still differ through the fields below.
		x, y := a[i], b[i]
		if x.ID != y.ID || x.Provider != y.Provider || x.Title != y.Title ||
			x.Detail != y.Detail || x.Active != y.Active || x.Name != y.Name ||
			x.Context != y.Context || x.ContextAutomatic != y.ContextAutomatic ||
			x.PriceKnown != y.PriceKnown ||
			x.Free != y.Free || x.MaxOutput != y.MaxOutput || x.MaxOutputAutomatic != y.MaxOutputAutomatic ||
			x.CostInput != y.CostInput ||
			x.CostOutput != y.CostOutput || x.CostCacheRead != y.CostCacheRead ||
			x.CostCacheWrite != y.CostCacheWrite || x.Reasoning != y.Reasoning ||
			x.ReasoningKnown != y.ReasoningKnown ||
			!slices.Equal(x.Capabilities, y.Capabilities) ||
			!slices.Equal(x.InputModalities, y.InputModalities) ||
			!slices.Equal(x.ThinkingEfforts, y.ThinkingEfforts) {
			return false
		}
	}
	return true
}

// CatalogSnapshot is one model roster with freshness metadata.
type CatalogSnapshot struct {
	// Options is the merged roster, sorted by provider then id.
	Options []ModelOption
	// Origin names the snapshot: "live", "cached", "bundled", or
	// "loading" before the first rows arrive.
	Origin string
	// Stale reports the rows predate a refresh in flight: show them, but
	// say they are stale.
	Stale bool
	// SyncedAt is the newest successful provider fetch behind the rows.
	// Zero means no provider has ever synced.
	SyncedAt time.Time
	// Added and Removed are the provider roster differences from the latest
	// sync. They are what a refresh actually changed.
	Added   int
	Removed int
	// Failed counts providers whose latest forced refresh failed. A failure
	// preserves that provider's previous rows.
	Failed int
}

// PrepareSearch precomputes every row's lowercase match corpus. The snapshot
// producer calls it once, so filtering a keystroke only scans precomputed
// strings instead of rebuilding them.
func (s CatalogSnapshot) PrepareSearch() CatalogSnapshot {
	indexModelSearch(s.Options)
	return s
}

// ModelsRefreshed swaps the model picker's roster for fresh catalog data.
//
// Seq pairs the result with its refresh: a slower older response must never
// overwrite a newer one, so the Program drops any result whose Seq trails
// the latest issued refresh.
type ModelsRefreshed struct {
	// Seq is the refresh generation this result answers.
	Seq int
	// Snapshot is the merged roster to show.
	Snapshot CatalogSnapshot
	// Err carries failure as text; empty means success. A failure keeps
	// the cached rows and records the reason on the picker.
	Err string
	// MissingActive names the runtime's active model when the refreshed
	// roster no longer lists it. The selection is never rewritten: the
	// plane marks it unavailable instead. Empty means it is still listed
	// or no roster arrived.
	MissingActive string
}

func (ModelsRefreshed) eventKind() string { return "models_refreshed" }

// ValidationFinished ends an async /connect credential check with the
// discovered models, or the reason it failed.
type ValidationFinished struct {
	// Provider and KeyIsNew pair the result with the pending flow: a stale
	// validation from an abandoned attempt must not open a picker.
	Provider string
	Key      string
	KeyIsNew bool
	// Models are the discovered ids to choose from.
	Models []string
	// Detail confirms success for the transcript.
	Detail string
	// Err carries failure as text; empty means success.
	Err string
}

func (ValidationFinished) eventKind() string { return "validation_finished" }
