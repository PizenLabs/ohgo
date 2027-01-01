package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// Task state values the task domain projects. They are duplicated here as
// plain strings rather than imported so the seam stays a projection: the TUI
// renders a vocabulary, it does not depend on the task package's types.
const (
	taskStatePending = "pending"
	taskStateActive  = "active"
	taskStateDone    = "done"
)

// TaskItem is one projected todo row.
type TaskItem struct {
	// State is one of pending, active, or done.
	State string
	// Label is the todo text.
	Label string
}

// TaskProjection is the UI projection of durable task state.
//
// It is a projection, never an owner: the TUI renders what the task layer
// reports, and never derives execution state from it. Err carries a checkpoint
// failure so the transcript can say the durable write did not land rather than
// showing a state that was not persisted.
type TaskProjection struct {
	// ID identifies the task. Empty means no task layer is installed and the
	// projection is dropped.
	ID string
	// Status is the lifecycle status (RUNNING, PAUSED, COMPLETED, ...).
	Status string
	// Objective is what the task is trying to accomplish.
	Objective string
	// SpecAdvisory is a non-blocking task-creation hint when the request named
	// no verifiable acceptance criteria. It never marks review status and is
	// cleared once a verified in-scope change completes the task.
	SpecAdvisory string
	// ReviewReason explains a NEEDS_REVIEW transition in evidence terms. It is
	// the durable reviewer-facing reason, not a model claim. Empty means the
	// mode has no review boundary or the projection does not carry one.
	ReviewReason string
	// ReviewIssues are the bounded machine-readable claims behind the reason,
	// rendered with the same repair-line format the model's correction
	// directive uses. Empty for lifecycle reviews.
	ReviewIssues []contract.GroundingIssue
	// Conclusion is the terminal semantic outcome of a review that cannot
	// continue this run. Empty for a resumable review with no terminal verdict.
	Conclusion *agent.RunConclusion
	// Items are the todos, in order.
	Items []TaskItem
	// TokensIn and TokensOut are this task's measured provider usage, not the
	// session's cumulative total. Zero means unmeasured.
	TokensIn  int
	TokensOut int
	// Err reports a projection or checkpoint failure, empty on success.
	Err string
	// ObjectiveState projects whether the objective is actually proven. It is
	// empty for a layer that does not report it.
	ObjectiveState string
	// Recovery classifies the last load when it could not restore everything.
	// Empty means the checkpoint was intact.
	Recovery string
	// Warning reports a continuity warning that did not prevent recovery, such
	// as a bounded log refusing a new record. It is diagnostic, never status.
	Warning string
}

// TaskResume is the durable state a new prompt must be checked against.
//
// HasContract distinguishes "this task was started under the Phase 7 contract
// schema" from a version-1 checkpoint: the latter has no evidence boundary and
// cannot be resumed into a completion. The projection is read-only; the
// controller remains the owner.
type TaskResume struct {
	ID           string
	Status       string
	Objective    string
	SpecAdvisory string
	ReviewReason string
	// WorkSummary describes what the work established at the last review
	// boundary, in observed terms. It is separate from ReviewReason: a review
	// may mean "work unresolved" or "verified work, answer not published". It is
	// read-only evidence and never a completion claim.
	WorkSummary string
	// Conclusion is the terminal semantic outcome of the last review, when the
	// runtime could not continue that run. It is read-only.
	Conclusion *agent.RunConclusion
	// Role is the execution role the task last ran under. It is continuity
	// metadata bounded by the task's contract: the turn boundary restores it
	// through the workspace owner, and the turn gate uses it to tell a role
	// change on the same objective from a genuinely new request. It never
	// grants a capability by itself.
	Role string
	// HandoffStatus and HandoffTo describe an approved transition awaiting its
	// turn boundary. An approved handoff is the human's explicit continuation
	// decision for this task, so the next turn attaches without re-asking for
	// a phrase. They are continuity metadata, never authority.
	HandoffStatus   string
	HandoffTo       string
	HandoffBy       string
	HandoffConsumed bool
	// HandoffApprovedObjective is the objective a human-approved transition
	// actually approved, when it differs from the task objective. It is how the
	// turn boundary knows the approval covered a new objective rather than the
	// task's previous one. Continuity metadata, never authority.
	HandoffApprovedObjective string
	Contract                 contract.IntentContract
	HasContract              bool
	Snapshot                 *agent.TargetSnapshot
	// ObjectiveState is the truthful completion projection (PROVEN,
	// NEEDS_REVIEW, BLOCKED, ...). It is read-only.
	ObjectiveState string
	// CompletionSummary explains the objective state in observed terms.
	CompletionSummary string
	// RecoveryState and RecoveryDetail classify what the last load restored.
	// They are empty when the checkpoint was intact.
	RecoveryState  string
	RecoveryDetail string
	// Warning is a continuity warning that did not block recovery.
	Warning string
	// VerificationConflict is the user's current report that contradicts a
	// recorded verification. It is continuity evidence, not authority: the
	// turn boundary routes it to behavioral investigation before another
	// change.
	VerificationConflict string
	// PlanStatus and PlanGoal describe an owned plan for routing and handoff
	// attachment. They are advisory task state, never authority or a completion
	// contract.
	PlanStatus       string
	PlanGoal         string
	PlanFiles        []string
	PlanVerification []string
}

// TimelineView is the UI projection of one durable task event.
type TimelineView struct {
	Seq     int
	At      time.Time
	Kind    string
	Role    string
	Status  string
	Summary string
	Refs    []string
}

// LineageView is the UI projection of one conclusion or observation.
type LineageView struct {
	Kind           string
	ID             string
	Stage          string
	Status         string
	Role           string
	Text           string
	Note           string
	Artifact       string
	EvidenceIDs    []string
	Contradictions []string
	Missing        []string
}

// CompletionEvidence is the host's evaluated completion decision.
type CompletionEvidence struct {
	// Complete is the evaluator's verdict.
	Complete bool
	// Reason explains a review verdict.
	Reason string
	// Answered reports a non-empty answer for an informational objective.
	Answered bool
	// VerificationLimitation is the control plane's observation that the
	// workspace has no supported check command. Non-empty completes a mutation
	// with a recorded limitation instead of an unavailable verification.
	VerificationLimitation string
}

// HandoffView is the UI projection of one durable role transition.
//
// It is descriptive, never authority: the counts come from the task record and
// the status is the record's own disposition. The program never derives a role
// or a capability from it.
type HandoffView struct {
	// ID is the durable handoff identity. Empty means a preview that has not
	// been recorded yet.
	ID string
	// From and To are workspace labels, e.g. "FUZZ" and "BUILD".
	From string
	To   string
	// Status is the durable lifecycle position (PROPOSED, APPLIED, ...).
	Status string
	// Objective is the task objective the transition preserves.
	Objective string
	// Reason explains why the transition is needed.
	Reason string
	// Summary is the concise description the target role will see.
	Summary string
	// Workspace is the measured workspace state at proposal time, or "" when
	// the host could not measure it.
	Workspace string
	// Carried is the number of shared records the transition references.
	Facts       int
	Hypotheses  int
	Questions   int
	Evidence    int
	Artifacts   int
	Constraints int
}

// TaskHooks wire the durable task continuity layer into the program.
//
// Every field is nil-safe: a program built without them runs exactly as before,
// with no task projection and no checkpointing. The hooks are the seam, so the
// program never imports the task domain and the task domain never reaches into
// the UI.
type TaskHooks struct {
	// Ephemeral reports whether a turn is conversation rather than task work.
	// A true turn is not begun, transitioned, or footed as a task. Nil keeps
	// every turn task-scoped, which preserves the behaviour of a host that has
	// not adopted the conversational fast path.
	//
	// The composition installs the control-plane predicate; the program does
	// not decide task policy from the prompt text.
	Ephemeral func(intent contract.IntentContract, authority string, facts cognition.RepositoryFacts) bool
	// Begin records that a turn is starting with this contract and pre-run
	// snapshot, creating or resuming the task, and returns its projection.
	Begin func(contract.IntentContract, *agent.TargetSnapshot) TaskProjection
	// Current returns the active task's persisted boundary, if any. The
	// controller remains the owner.
	Current func() (TaskResume, bool)
	// Sync refreshes and checkpoints the current task, returning a projection.
	Sync func() TaskProjection
	// Pause records an interruption and returns the paused projection.
	Pause func(reason string) TaskProjection
	// NeedsReview records that the turn ended without enough runtime evidence
	// to claim completion, and returns the reviewable projection. The issues
	// are the machine-readable claims behind the reason, when the review came
	// from the deterministic answer audits; they are empty for lifecycle
	// reviews, which have no claim list.
	NeedsReview func(reason string, issues []contract.GroundingIssue) TaskProjection
	// NeedsReviewWithProof records the review with the work proof the runtime
	// established. The lifecycle stays NEEDS_REVIEW; the proof is evidence for
	// the terminal projection and the resume summary, never a completion claim.
	// Nil falls back to NeedsReview without a durable proof.
	NeedsReviewWithProof func(reason string, issues []contract.GroundingIssue, proof agent.Proof) TaskProjection
	// ReviewUnresolved records a NEEDS_REVIEW transition whose run cannot
	// continue and whose semantic outcome is UNRESOLVED. The task stays
	// resumable; the conclusion is the terminal explanation this run owes the
	// user. Nil falls back to NeedsReview without a durable conclusion.
	ReviewUnresolved func(reason string, issues []contract.GroundingIssue, conclusion agent.RunConclusion) TaskProjection
	// RecordVerificationConflict records a user's report that observed
	// behavior contradicts the last verification. It creates explicit
	// conflict evidence; it never authorizes a repair.
	RecordVerificationConflict func(claim string) TaskProjection
	// RecordRework records that the user asked for further work on the
	// reviewed result. The previous change stays in the ledger but no longer
	// completes the current request, so the next projection reopens the action
	// surface. It never authorizes a repair.
	RecordRework func(claim string) TaskProjection
	// ReopenPlan resets an approved plan to draft before a plan-edit turn and
	// returns a draft-plan completion contract. It preserves task identity and
	// evidence; only re-approval restores executable plan state.
	ReopenPlan func() TaskProjection
	// Complete records a successful end and returns the projection.
	Complete func() TaskProjection
	// CompleteWithEvidence records a successful end only when the durable
	// task carries the observations the objective requires. It is the Phase 3
	// completion path; Complete remains for hosts that predate proofs.
	CompleteWithEvidence func(CompletionEvidence) TaskProjection
	// Fail records an execution failure and returns the projection.
	Fail func(reason string) TaskProjection
	// Cancel closes the task as deliberately abandoned. It never claims the
	// objective was completed.
	Cancel func(reason string) TaskProjection
	// AcceptReview closes a review task as accepted-without-completion. It is
	// the explicit human replacement path: the next prompt starts a new task
	// identity instead of inheriting the old contract.
	AcceptReview func(reason string) TaskProjection
	// Detach preserves the active task durably and clears the session binding.
	// A non-terminal task remains resumable via List/Resume; the live slot is
	// left empty so the next session or next new intent starts cleanly. It
	// never deletes durable work.
	Detach func() TaskProjection
	// ListResumable returns every resumable durable task, oldest first. Empty
	// when no layer is installed or nothing is resumable.
	ListResumable func() []TaskResume
	// ListArchived returns every archived task, oldest first, including
	// terminal history. It is read-only: listing never resumes or mutates.
	ListArchived func() []TaskResume
	// ResumeTask attaches one resumable task to the current session by ID, or
	// the latest when id is empty. It restores durable state and moves the
	// task to RUNNING.
	ResumeTask func(id string) TaskProjection
	// CancelResumable closes one resumable task by ID, or the latest when id
	// is empty. It never claims completion and the task stops being resumable.
	CancelResumable func(id string) TaskProjection
	// MarkUndone closes the task whose workspace changes an explicit /undo
	// reverted. The task becomes terminal and is never resumable. Nil leaves
	// the task state untouched; recovery still restores the workspace.
	MarkUndone func(id, reason string) TaskProjection
	// PruneArchived removes terminal detached tasks beyond the retained newest
	// keep. Non-terminal resumable tasks are never removed. Nil disables the
	// explicit /task prune command.
	PruneArchived func(keep int) (int, error)
	// PreviewHandoff describes the transition that would be recorded for a
	// target role, without creating it. It is used to show what will be
	// carried before the human approves. Nil disables the preview, not the
	// transition.
	PreviewHandoff func(target workspace.Workspace) (HandoffView, error)
	// ProposeHandoff records a pending transition without moving authority.
	// approvedObjective is the objective the approving turn stated, or "" when
	// the transition preserves the task's own objective.
	ProposeHandoff func(target workspace.Workspace, reason, summary, workspaceState, approvedObjective string) (HandoffView, error)
	// ApproveHandoff records the human's authorization before the host moves
	// authority. It does not move authority itself.
	ApproveHandoff func(id string) (HandoffView, error)
	// FailHandoff records that an approved transition could not be applied.
	// It never changes the recorded role.
	FailHandoff func(id, reason string) error
	// Context returns deterministic orientation blocks for the current task.
	Context func() []string
	// ObserveTurns folds a completed run's tool outcomes into the durable
	// evidence state. It is called at the turn boundary so an interrupted or
	// final run is observed even if no later projection request ran.
	ObserveTurns func([]agent.Turn)
	// ObserveJournal folds the host edit journal's workspace diff into the
	// durable evidence state at the run position of the mutating batch. It is
	// what makes a shell mutation whose command text names no paths visible to
	// the durable completion proof. Nil disables the projection.
	ObserveJournal func(agent.MutationProvenance, int)
	// RecordArtifacts drains structured artifacts produced during the turn
	// into the durable task. It runs at the same turn boundary, before the
	// completion transition, so a finding can become a BUILD-visible
	// hypothesis on the next turn. Nil disables the projection.
	RecordArtifacts func() error
	// HasCurrentChange reports whether the active task already carries a
	// current observed change. The turn evaluator uses it to let a resumed
	// verification-only turn reach the durable completion boundary instead of
	// refusing it for observing no mutation in the current run. It is evidence
	// metadata, never authorization, and it never completes a task by itself.
	HasCurrentChange func() bool
	// Evidence returns the task's durable evidence state. The projector
	// updates it in place; the controller checkpoints it at lifecycle
	// boundaries. Nil disables task-shaped projection.
	Evidence func() *cognition.EvidenceState
	// RecordProjection stores the last projection audit for /audit.
	RecordProjection func(agent.ProjectionReport)
	// LastProjection returns the last projection report, if one exists. It is
	// read-only diagnostic state used by the execution-experience observer.
	LastProjection func() (agent.ProjectionReport, bool)
	// ProjectionReview returns the last projection's evidence review, or ""
	// when the runtime had enough evidence. It is a completion veto, never an
	// authorization.
	ProjectionReview func() string
	// ProjectionProvenance returns the last projection's evidence provenance.
	// Completion uses it to keep documentation claims distinct from observed
	// implementation facts. It is a completion veto, never an authorization.
	ProjectionProvenance func() agent.EvidenceProvenance
	// Audit returns the last projection audit, for /audit.
	Audit func() string
	// RunBudget returns the fresh root grant for one turn. The host installs
	// it on the loop and on the subagent spawner before execution, so every
	// descendant of the turn shares the same instance.
	RunBudget func() *budget.Budget
	// RecordBudget folds a finished run's consumption into the durable task
	// ledger. It does not reset the in-memory grant.
	RecordBudget func(snapshot budget.Snapshot)
	// Timeline returns the durable task events, newest last, bounded by limit.
	Timeline func(limit int) []TimelineView
	// Lineage returns one record and its related records, or every record when
	// id is empty. It is read-only.
	Lineage func(id string) (LineageView, []LineageView, bool)
}

// TaskProjected publishes a task projection into the transcript.
//
// Seq ties a projection to the turn that produced it. Zero means the event
// comes from an out-of-turn owner (a slash command, session boundary, or
// host hook) and always applies. A turn-attributed projection whose Seq no
// longer matches the rendered turn is discarded, so a late completion from a
// previous ASK turn cannot overwrite the task surface while the user is
// already issuing BUILD prompts.
type TaskProjected struct {
	Projection TaskProjection
	Seq        int
}

func (TaskProjected) eventKind() string { return "task_projected" }

// SetTaskHooks installs the durable task continuity layer.
func (p *Program) SetTaskHooks(hooks TaskHooks) { p.task = hooks }

// PublishTask projects a task state into the transcript. It is safe to call
// from outside the update goroutine, like PublishNotice.
func (p *Program) PublishTask(projection TaskProjection) {
	if projection.ID == "" {
		return
	}
	p.publish(TaskProjected{Projection: projection})
}

// publishTaskForTurn publishes a task projection attributed to one turn. The
// reducer drops it if the turn already moved on before the event landed.
func (p *Program) publishTaskForTurn(seq int, projection TaskProjection) {
	if projection.ID == "" {
		return
	}
	p.publish(TaskProjected{Projection: projection, Seq: seq})
}

// TaskCleared removes the sticky task projection at a session boundary. The
// transcript block remains historical evidence; only the live header clears.
type TaskCleared struct {
	Seq int
}

func (TaskCleared) eventKind() string { return "task_cleared" }

// TaskSidebarToggled flips one sidebar disclosure. Item -1 is the TASK
// objective; a non-negative index is the todo at that position. It changes
// only presentation state: the runtime task payload is untouched.
type TaskSidebarToggled struct {
	Item int
}

func (TaskSidebarToggled) eventKind() string { return "task_sidebar_toggled" }

// TaskSidebarHover previews one sidebar disclosure while the pointer rests on
// it. Target is 0 for no hover, -1 for the TASK objective, or todo index+1.
type TaskSidebarHover struct {
	Target int
}

func (TaskSidebarHover) eventKind() string { return "task_sidebar_hover" }

// detachSessionTaskFact clears the durable task binding in one session's fact
// log. It is used at a session boundary for the session being left, which is
// no longer the active session pointer.
func (p *Program) detachSessionTaskFact(sessionID int64) {
	if sessionID == 0 || p.sessionActions.DetachTask == nil {
		return
	}
	if err := p.sessionActions.DetachTask(sessionID); err != nil {
		p.PublishNotice("session fact log: " + err.Error())
	}
}

// recordTaskBinding records that the active session's durable task binding
// changed. Bind/detach are boundary facts in the session's append-only log;
// they never carry a task's prior session prefix into the current session.
// The call is a no-op without a session or an installed fact-log host.
func (p *Program) recordTaskBinding(taskID string) {
	p.mu.Lock()
	var sessionID int64
	if p.session != nil {
		sessionID = p.session.ID
	}
	previous := p.sessionTaskID
	if sessionID == 0 || previous == taskID {
		p.mu.Unlock()
		return
	}
	p.sessionTaskID = taskID
	p.mu.Unlock()
	if previous != "" && previous != taskID {
		// Switching tasks is an explicit detach followed by a bind so the log
		// never holds two simultaneous bindings.
		p.detachSessionTaskFact(sessionID)
	}
	if taskID == "" {
		return
	}
	if p.sessionActions.BindTask == nil {
		return
	}
	if err := p.sessionActions.BindTask(sessionID, taskID); err != nil {
		p.PublishNotice("session fact log: " + err.Error())
	}
}

// ClearTask drops the live task projection without claiming the task ended.
// It is a state correction, so it must land even under event backpressure.
func (p *Program) ClearTask() {
	p.recordTaskBinding("")
	p.publishCritical(TaskCleared{})
}

// restoreResumedAuthority applies the resumed task's persisted authority to
// the live workspace.
//
// An explicit /task resume is a human selection of the task, so its contract is
// restored immediately instead of waiting for the first continuation prompt.
// The workspace owner performs the move; the program only asks and reports. A
// resumed task whose authority cannot be restored stays resumable and refuses
// the next turn rather than running under the wrong role.
func (p *Program) restoreResumedAuthority() {
	if p.workspace.RestoreTaskAuthority == nil {
		return
	}
	if err := p.workspace.RestoreTaskAuthority(); err != nil {
		p.state.Apply(Notice{Text: "task authority: " + err.Error()})
	}
}

// SyncTask checkpoints and republishes the current task, if a layer is
// installed. It is the hook a compaction report uses to keep the checkpoint in
// step with a reconstructed context.
func (p *Program) SyncTask() {
	if p.task.Sync == nil {
		return
	}
	p.PublishTask(p.task.Sync())
}

// syncTaskForTurn checkpoints the current task and attributes the projection
// to the running turn, so a late event cannot overwrite a newer turn's task.
func (p *Program) syncTaskForTurn(seq int) {
	if p.task.Sync == nil {
		return
	}
	p.publishTaskForTurn(seq, p.task.Sync())
}

// taskListLimit keeps /task list from pushing the working state off screen.
// The full set remains reachable through the /task resume picker.
const taskListLimit = 10

// taskPruneKeep is the default number of terminal archives `/task prune`
// retains when the operator names no count.
const taskPruneKeep = 10

// taskListNotice renders a bounded summary of resumable tasks.
func taskListNotice(resumable []TaskResume) string {
	if len(resumable) == 0 {
		return "no resumable tasks"
	}
	shown := resumable
	if len(shown) > taskListLimit {
		shown = shown[:taskListLimit]
	}
	var sb strings.Builder
	sb.WriteString("resumable tasks:")
	for _, r := range shown {
		fmt.Fprintf(&sb, "\n  %s %s: %s", r.Status, shortTaskID(r.ID), r.Objective)
	}
	if omitted := len(resumable) - len(shown); omitted > 0 {
		fmt.Fprintf(&sb, "\n  ... %d more; /task resume opens the full picker", omitted)
	}
	return sb.String()
}

// taskCommand handles /task status|list|show|resume|cancel|accept.
//
// Status, list, and show are read-only. Resume attaches a resumable durable
// task to the current session; cancel and accept close it as CANCELLED without
// ever claiming completion. The next prompt after a close starts a new task
// identity instead of inheriting the old contract.
//
// Durable work survives sessions: detaching (via /new or a new intent) never
// deletes it, and /task list shows what remains resumable.
func (p *Program) taskCommand(args []string) {
	action := "status"
	rest := []string{}
	if len(args) > 0 {
		action = strings.ToLower(args[0])
		rest = args[1:]
	}
	if p.state.Status.Busy {
		p.state.Apply(Notice{Text: "cancel the running turn before changing the task"})
		return
	}
	if p.task.Current == nil {
		p.state.Apply(Notice{Text: "task continuity is unavailable"})
		return
	}

	switch action {
	case "list":
		if p.task.ListResumable == nil {
			p.state.Apply(Notice{Text: "task listing is unavailable"})
			return
		}
		p.state.Apply(Notice{Text: taskListNotice(p.task.ListResumable())})
		return
	case "history":
		if p.task.ListArchived == nil {
			p.state.Apply(Notice{Text: "task history is unavailable"})
			return
		}
		archived := p.task.ListArchived()
		var terminal []TaskResume
		for _, r := range archived {
			if taskStatusTerminal(r.Status) {
				terminal = append(terminal, r)
			}
		}
		if len(terminal) == 0 {
			p.state.Apply(Notice{Text: "no completed task history"})
			return
		}
		var sb strings.Builder
		sb.WriteString("task history (newest last):")
		for i := len(terminal) - 1; i >= 0; i-- {
			r := terminal[i]
			fmt.Fprintf(&sb, "\n  %s %s: %s", r.Status, shortTaskID(r.ID), r.Objective)
			if state := strings.TrimSpace(r.ObjectiveState); state != "" {
				sb.WriteString(" (" + state + ")")
			}
		}
		p.state.Apply(Notice{Text: sb.String()})
		return
	case "show":
		target := strings.Join(rest, " ")
		resume, ok := p.selectTask(target)
		if !ok {
			return
		}
		p.state.Apply(Notice{Text: taskStatusText(resume, true)})
		return
	case "timeline":
		if p.task.Timeline == nil {
			p.state.Apply(Notice{Text: "task timeline is unavailable"})
			return
		}
		limit := 20
		if len(rest) > 0 {
			if parsed, err := parsePositiveInt(rest[0]); err == nil {
				limit = parsed
			}
		}
		if limit > 100 {
			limit = 100
		}
		events := p.task.Timeline(limit)
		if len(events) == 0 {
			p.state.Apply(Notice{Text: "no task events recorded"})
			return
		}
		var sb strings.Builder
		sb.WriteString("task timeline (newest last):")
		for _, event := range events {
			sb.WriteString("\n")
			sb.WriteString(formatTimelineEvent(event))
		}
		p.state.Apply(Notice{Text: sb.String()})
		return
	case "lineage", "trace", "evidence":
		if p.task.Lineage == nil {
			p.state.Apply(Notice{Text: "task lineage is unavailable"})
			return
		}
		target := strings.Join(rest, " ")
		focus, related, ok := p.task.Lineage(target)
		if !ok {
			if target == "" {
				p.state.Apply(Notice{Text: "no conclusions or observations recorded"})
			} else {
				p.state.Apply(Notice{Text: "no task record matches " + target})
			}
			return
		}
		var sb strings.Builder
		if focus.ID != "" {
			sb.WriteString(formatLineageEntry(focus))
			if len(related) > 0 {
				sb.WriteString("\nrelated:")
			}
		} else {
			sb.WriteString("task lineage:")
		}
		for _, entry := range related {
			sb.WriteString("\n")
			sb.WriteString(formatLineageEntry(entry))
		}
		p.state.Apply(Notice{Text: sb.String()})
		return
	case "resume":
		if p.task.ResumeTask == nil {
			p.state.Apply(Notice{Text: "task resume is unavailable"})
			return
		}
		target := strings.Join(rest, " ")
		id := p.resolveResumeID(target)
		if id == "__picker__" {
			return
		}
		projection := p.task.ResumeTask(id)
		if projection.Err != "" {
			p.state.Apply(Notice{Text: "task resume: " + projection.Err})
			return
		}
		p.clearParkedTask(projection.ID)
		p.recordTaskBinding(projection.ID)
		p.PublishTask(projection)
		p.restoreResumedAuthority()
		p.state.Apply(Notice{Text: "resumed task: " + projection.Objective})
		return
	case "cancel":
		target := strings.Join(rest, " ")
		if target == "" {
			// No ID: prefer the explicit resumable canceller when present so
			// a detached task can be cancelled without resuming it first.
			if p.task.CancelResumable != nil {
				projection := p.task.CancelResumable("")
				if projection.Err != "" {
					p.state.Apply(Notice{Text: "task cancel: " + projection.Err})
					return
				}
				if projection.ID != "" {
					p.PublishTask(projection)
				}
				p.state.Apply(Notice{Text: "task cancelled; the next prompt starts a new task"})
				return
			}
		} else if p.task.CancelResumable != nil {
			projection := p.task.CancelResumable(p.resolveCancelID(target))
			if projection.Err != "" {
				p.state.Apply(Notice{Text: "task cancel: " + projection.Err})
				return
			}
			if projection.ID != "" {
				p.PublishTask(projection)
			}
			p.state.Apply(Notice{Text: "task cancelled; the next prompt starts a new task"})
			return
		}
		current, ok := p.task.Current()
		if !ok {
			p.state.Apply(Notice{Text: "no task is active"})
			return
		}
		if taskStatusTerminal(current.Status) {
			p.state.Apply(Notice{Text: "task is already " + current.Status})
			return
		}
		if p.task.Cancel == nil {
			p.state.Apply(Notice{Text: "task cancellation is unavailable"})
			return
		}
		p.PublishTask(p.task.Cancel("cancelled by user"))
		p.state.Apply(Notice{Text: "task cancelled; the next prompt starts a new task"})
		return
	case "prune":
		if p.task.PruneArchived == nil {
			p.state.Apply(Notice{Text: "task pruning is unavailable"})
			return
		}
		keep := taskPruneKeep
		if len(rest) > 0 {
			if parsed, err := parsePositiveInt(rest[0]); err == nil {
				keep = parsed
			}
		}
		removed, err := p.task.PruneArchived(keep)
		if err != nil {
			p.state.Apply(Notice{Text: "task prune: " + err.Error()})
			return
		}
		if removed == 0 {
			p.state.Apply(Notice{Text: fmt.Sprintf("no terminal archives beyond the newest %d", keep)})
			return
		}
		p.state.Apply(Notice{Text: fmt.Sprintf("pruned %d terminal task archive(s); kept newest %d", removed, keep)})
		return
	case "status":
		current, ok := p.task.Current()
		if ok && p.taskIsParked(current) {
			if p.task.ListResumable != nil {
				if resumable := p.task.ListResumable(); len(resumable) > 0 {
					p.state.Apply(Notice{Text: fmt.Sprintf(
						"no active task in this session — task %s is parked at %s; %s available (see /task list)",
						shortTaskID(current.ID), current.Status, formatTaskCount(len(resumable)))})
					return
				}
			}
			p.state.Apply(Notice{Text: "no active task in this session — the reviewed task is parked; use /task list or /task resume"})
			return
		}
		if !ok {
			// No active task in this session is not an error: a durable task
			// may still be resumable. Point at the explicit recovery path.
			if p.task.ListResumable != nil {
				if resumable := p.task.ListResumable(); len(resumable) > 0 {
					p.state.Apply(Notice{Text: "no active task in this session — " + formatTaskCount(len(resumable)) + " resumable task(s) available (see /task list)"})
					return
				}
			}
			p.state.Apply(Notice{Text: "no task is active"})
			return
		}
		p.state.Apply(Notice{Text: taskStatusText(current, false)})
		return
	case "accept":
		current, ok := p.task.Current()
		if !ok {
			p.state.Apply(Notice{Text: "no task is active"})
			return
		}
		if taskStatusTerminal(current.Status) {
			p.state.Apply(Notice{Text: "task is already " + current.Status})
			return
		}
		if p.task.AcceptReview == nil {
			p.state.Apply(Notice{Text: "review acceptance is unavailable"})
			return
		}
		p.PublishTask(p.task.AcceptReview("reviewed and closed by user without a completion claim"))
		p.state.Apply(Notice{Text: "review closed without completion; the next prompt starts a new task"})
		return
	default:
		p.state.Apply(Notice{Text: "usage: /task [status|list|history|show [id]|timeline [n]|lineage [id]|resume [id]|cancel [id]|accept|prune [keep]]"})
	}
}

// taskStatusText renders the read-only status view. It names the objective
// state and the recovery classification only when they add information the
// lifecycle status does not already carry.
func taskStatusText(task TaskResume, includeID bool) string {
	var sb strings.Builder
	sb.WriteString("task ")
	sb.WriteString(task.Status)
	if task.ObjectiveState != "" && task.ObjectiveState != "ACTIVE" &&
		!strings.EqualFold(task.ObjectiveState, task.Status) {
		sb.WriteString(" · ")
		sb.WriteString(strings.ToUpper(task.ObjectiveState))
	}
	sb.WriteString(": ")
	sb.WriteString(task.Objective)
	blockedEnv := strings.EqualFold(strings.TrimSpace(task.Status), "BLOCKED_ENV")
	if advisory := strings.TrimSpace(task.SpecAdvisory); advisory != "" {
		sb.WriteString("\nspec advisory: ")
		sb.WriteString(advisory)
	}
	if task.ReviewReason != "" && (strings.EqualFold(task.Status, "NEEDS_REVIEW") || blockedEnv) {
		if blockedEnv {
			sb.WriteString("\nblocked environment: ")
		} else {
			sb.WriteString("\nneeds review: ")
		}
		sb.WriteString(sanitizeReviewReason(task.ReviewReason))
	}
	if task.WorkSummary != "" && strings.EqualFold(task.Status, "NEEDS_REVIEW") {
		sb.WriteString("\nwork: ")
		sb.WriteString(task.WorkSummary)
	}
	if task.Conclusion != nil && (strings.EqualFold(task.Status, "NEEDS_REVIEW") || blockedEnv) {
		sb.WriteString("\nconclusion: ")
		sb.WriteString(task.Conclusion.Label())
		if summary := strings.TrimSpace(sanitizeConclusionSummary(*task.Conclusion)); summary != "" {
			sb.WriteString(" — ")
			sb.WriteString(summary)
		}
	}
	if task.CompletionSummary != "" {
		switch task.ObjectiveState {
		case "PROVEN", "COMPLETED_UNPROVEN", "BLOCKED":
			sb.WriteString("\n")
			sb.WriteString(task.CompletionSummary)
		}
	}
	if task.RecoveryState != "" && task.RecoveryState != "INTACT" {
		sb.WriteString("\nrecovery: ")
		sb.WriteString(task.RecoveryState)
		if task.RecoveryDetail != "" {
			sb.WriteString(" — ")
			sb.WriteString(task.RecoveryDetail)
		}
	}
	if task.Warning != "" {
		sb.WriteString("\ncontinuity: ")
		sb.WriteString(task.Warning)
	}
	if includeID {
		sb.WriteString("\nid: ")
		sb.WriteString(task.ID)
	}
	return sb.String()
}

// conclusionAnswerText renders a terminal conclusion as the turn's final
// explanation. The status and reason stay on one line so the outcome survives
// a narrow terminal; the summary carries the observed detail.
func conclusionAnswerText(conclusion agent.RunConclusion) string {
	text := strings.TrimSpace(conclusion.Label())
	if resolution := strings.TrimSpace(string(conclusion.Resolution())); resolution != "" {
		text += " · " + resolution
	}
	if summary := strings.TrimSpace(sanitizeConclusionSummary(conclusion)); summary != "" {
		if conclusion.Status == agent.ConclusionBlockedEnvironment &&
			strings.Contains(strings.ToUpper(summary), "BLOCKED_ENV") {
			return summary
		}
		text += "\n\n" + summary
	}
	return text
}

// formatTimelineEvent renders one durable event without its payload.
func formatTimelineEvent(event TimelineView) string {
	when := ""
	if !event.At.IsZero() {
		when = event.At.Local().Format("15:04:05") + " "
	}
	role := ""
	if event.Role != "" {
		role = event.Role + " "
	}
	status := ""
	if event.Status != "" {
		status = " [" + event.Status + "]"
	}
	refs := ""
	if len(event.Refs) > 0 {
		refs = " (" + strings.Join(event.Refs, ",") + ")"
	}
	return fmt.Sprintf("  %d %s%s%s%s: %s%s", event.Seq, when, role, event.Kind, status, event.Summary, refs)
}

// formatLineageEntry renders one conclusion or observation with its stage.
func formatLineageEntry(entry LineageView) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "  %s#%s [%s/%s]", entry.Kind, entry.ID, entry.Stage, entry.Status)
	if entry.Role != "" {
		sb.WriteString(" ")
		sb.WriteString(entry.Role)
	}
	if entry.Text != "" {
		sb.WriteString(": ")
		sb.WriteString(entry.Text)
	}
	if len(entry.EvidenceIDs) > 0 {
		sb.WriteString(" evidence:")
		sb.WriteString(strings.Join(entry.EvidenceIDs, ","))
	}
	if entry.Artifact != "" {
		sb.WriteString(" artifact:")
		sb.WriteString(entry.Artifact)
	}
	if len(entry.Contradictions) > 0 {
		sb.WriteString(" contradicts:")
		sb.WriteString(strings.Join(entry.Contradictions, ","))
	}
	if len(entry.Missing) > 0 {
		sb.WriteString(" missing:")
		sb.WriteString(strings.Join(entry.Missing, ","))
	}
	if entry.Note != "" {
		sb.WriteString(" — ")
		sb.WriteString(entry.Note)
	}
	return sb.String()
}

// parsePositiveInt parses a bounded positive integer argument.
func parsePositiveInt(text string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return 0, err
	}
	if n <= 0 {
		return 0, fmt.Errorf("not a positive integer")
	}
	return n, nil
}

// selectTask locates one task for /task show by ID, objective substring, or
// the latest resumable when the query is empty.
func (p *Program) selectTask(query string) (TaskResume, bool) {
	query = strings.TrimSpace(query)
	if query == "" {
		if current, ok := p.task.Current(); ok {
			return current, true
		}
	}
	if p.task.ListResumable == nil {
		if current, ok := p.task.Current(); ok {
			return current, true
		}
		p.state.Apply(Notice{Text: "no task is active"})
		return TaskResume{}, false
	}
	// Resumable work is the common case. Only read the archive when the query
	// does not resolve there, so an ordinary /task show never scans history.
	if match, ok := matchTaskResume(p.task.ListResumable(), query); ok {
		return match, true
	}
	if p.task.ListArchived != nil {
		// Terminal work is archived, not resumable, but it remains inspectable.
		// Searching history here keeps /task show truthful for completed tasks.
		if match, ok := matchTaskResume(p.task.ListArchived(), query); ok {
			return match, true
		}
	}
	if query == "" {
		p.state.Apply(Notice{Text: "no task is active"})
	} else {
		p.state.Apply(Notice{Text: "no task matches " + query})
	}
	return TaskResume{}, false
}

// matchTaskResume finds one task by exact/prefix ID, then objective substring.
// An empty query selects the newest candidate. It is a pure projection helper:
// it never mutates a task or changes which task is active.
func matchTaskResume(candidates []TaskResume, query string) (TaskResume, bool) {
	if len(candidates) == 0 {
		return TaskResume{}, false
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return candidates[len(candidates)-1], true
	}
	for _, r := range candidates {
		if strings.EqualFold(r.ID, query) || strings.HasPrefix(strings.ToLower(r.ID), strings.ToLower(query)) {
			return r, true
		}
	}
	lowered := strings.ToLower(query)
	for _, r := range candidates {
		if strings.Contains(strings.ToLower(r.Objective), lowered) {
			return r, true
		}
	}
	return TaskResume{}, false
}

// resolveResumeID maps a /task resume argument to an ID. An empty argument
// resumes the latest; an ambiguous non-empty argument without an ID match opens
// the task picker instead of picking arbitrarily.
func (p *Program) resolveResumeID(query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return ""
	}
	if p.task.ListResumable == nil {
		return query
	}
	resumable := p.task.ListResumable()
	for _, r := range resumable {
		if strings.EqualFold(r.ID, query) || strings.HasPrefix(strings.ToLower(r.ID), strings.ToLower(query)) {
			return r.ID
		}
	}
	lowered := strings.ToLower(query)
	var matched []TaskResume
	for _, r := range resumable {
		if strings.Contains(strings.ToLower(r.Objective), lowered) {
			matched = append(matched, r)
		}
	}
	if len(matched) == 1 {
		return matched[0].ID
	}
	if len(matched) == 0 {
		return query
	}
	items := make([]PickerItem, 0, len(matched))
	for _, r := range matched {
		items = append(items, PickerItem{
			Title:  shortTaskID(r.ID) + " " + r.Objective,
			Detail: r.Status,
			Value:  r.ID,
		})
	}
	p.state.Apply(PickerOpened{Kind: PickerTasks, Title: "resume task", Items: items})
	return "__picker__"
}

// resolveCancelID maps a /task cancel argument to an ID, preferring an exact
// ID prefix and otherwise passing the query through for the controller to
// match deterministically.
func (p *Program) resolveCancelID(query string) string {
	query = strings.TrimSpace(query)
	if query == "" || p.task.ListResumable == nil {
		return query
	}
	for _, r := range p.task.ListResumable() {
		if strings.EqualFold(r.ID, query) || strings.HasPrefix(strings.ToLower(r.ID), strings.ToLower(query)) {
			return r.ID
		}
	}
	return query
}

// shortTaskID renders the leading bytes of a task ID for list rows.
func shortTaskID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// formatTaskCount renders a small count without importing strconv.
func formatTaskCount(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

// taskStatusTerminal reports whether the task's status absorbs further work.
func taskStatusTerminal(status string) bool {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "COMPLETED", "FAILED", "CANCELLED", "UNDONE":
		return true
	default:
		return false
	}
}

// taskStatusNeedsReview reports a durable task stopped at a review boundary.
func taskStatusNeedsReview(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "NEEDS_REVIEW")
}

// taskStatusBlockedEnvironment reports a task whose own staged check passed
// while a pre-existing workspace defect blocks the full check.
func taskStatusBlockedEnvironment(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "BLOCKED_ENV")
}

// taskStatusReviewBoundary reports a durable task stopped before a clean
// completion at either the evidence-review or environment-blocker boundary.
// Repeating such a task's objective in a new session must not auto-attach its
// old evidence or environment projection; explicit /task resume remains.
func taskStatusReviewBoundary(status string) bool {
	return taskStatusNeedsReview(status) || taskStatusBlockedEnvironment(status)
}

// deadlockedBoundary reports whether a settled task stopped at a closed
// control-plane boundary that a bare `continue` must not silently re-enter.
//
// Verification-not-established and background-gap reviews are recoverable by
// continuing the evidence work, and they stay eligible. A boundary that closed
// the action surface (answer boundary, failed-action circuit breaker, or a
// capability/progress block with a terminal conclusion) persists closure
// state; only an explicit /task resume clears it, re-validates source hashes,
// and re-arms the tool surface for the active phase.
func deadlockedBoundary(task TaskResume) bool {
	if !taskStatusNeedsReview(task.Status) || task.Conclusion == nil {
		return false
	}
	switch strings.TrimSpace(task.Conclusion.SurfaceClosedBy) {
	case "projection.answer_boundary", "gate.answer_plan_accepted", "gate.answer_plan",
		"loop.conclusion_final", "loop.force_answer", "loop.answer_window":
		return true
	}
	if task.Conclusion.Reason == agent.ConclusionChangeNotApplied {
		return true
	}
	return task.Conclusion.Reason == agent.ConclusionToolSurfaceClosed &&
		strings.Contains(strings.ToLower(task.ReviewReason), "action surface was closed by projection.answer_boundary")
}

// objectiveContinuation reports whether this turn repeats the open task's own
// objective with the same completion contract.
//
// An exact repeat is another turn on the work already in flight, not a second
// task: detaching would silently split the evidence, timeline, and proof across
// two identities. The rule is deliberately narrower than semantic similarity —
// only the same normalized objective and the same contract kind continue.
// Anything else still starts a new task.
func objectiveContinuation(current TaskResume, next contract.IntentContract) bool {
	if !current.HasContract {
		return false
	}
	persisted := strings.TrimSpace(current.Contract.Objective)
	requested := strings.TrimSpace(next.Objective)
	if persisted == "" || !strings.EqualFold(persisted, requested) {
		return false
	}
	return current.Contract.Kind == next.Kind
}

// roleContinuation reports whether this turn continues the current task
// because the execution role changed while the objective did not.
//
// Prompt phrasing alone is not identity: a user who switches from BUILD to
// FUZZ and repeats the same objective is continuing one task, not starting a
// second one. A different objective still starts a new task, and an unchanged
// role still requires an explicit continuation prompt, so neither unrelated
// prompts nor repeated work attach themselves to the old task.
func roleContinuation(current TaskResume, next contract.IntentContract, active string) bool {
	if !current.HasContract || current.Role == "" || active == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(current.Role), strings.TrimSpace(active)) {
		return false
	}
	persisted := strings.TrimSpace(current.Contract.Objective)
	requested := strings.TrimSpace(next.Objective)
	return persisted != "" && persisted == requested
}

// handoffContinuation reports whether an approved or automatically applied
// handoff owns this turn.
//
// A human approval is itself the continuation decision for the task. An
// automatic control-plane handoff is narrower: it attaches the next prompt only
// when the prompt continues the same objective or refers to the task's own
// result ("fix it"). After the handoff is consumed, later turns use the
// ordinary continuation policy.
func handoffContinuation(current TaskResume, active, text string, next contract.IntentContract) bool {
	// APPROVED is a proposal awaiting its turn boundary. APPLIED but not
	// consumed is an already-applied workspace command awaiting its next turn.
	pending := current.HandoffStatus == "APPROVED" ||
		(current.HandoffStatus == "APPLIED" && !current.HandoffConsumed)
	if !pending || current.HandoffTo == "" || active == "" {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(current.HandoffTo), strings.TrimSpace(active)) {
		return false
	}
	// A human switch is itself a continuation decision for this task. An
	// automatic control-plane switch is not: it preserves the task only when
	// this prompt continues the same objective or refers to its own result.
	// Otherwise an unrelated new objective would inherit the old contract.
	if strings.EqualFold(strings.TrimSpace(current.HandoffBy), "control-plane") {
		return objectiveContinuation(current, next) || taskFollowUp(current, text)
	}
	// A human approval covers the turn that follows it only when that turn
	// states the objective it runs. An executable request records that
	// objective on the handoff, so the approving turn attaches by lifecycle
	// rather than by comparing prose. An informational request records none;
	// approving a workspace move for it says nothing about the open task's
	// objective, so a different objective is a new intent. Attaching it would
	// run the task's persisted contract while the user asked something else and
	// brief the model to continue work that was never requested.
	if strings.TrimSpace(current.HandoffApprovedObjective) != "" {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(current.HandoffTo), workspace.Build.String()) &&
		current.PlanStatus != "" && current.PlanGoal != "" &&
		(workspace.IsPlanExecutionRequest(text) || workspace.IsPlanExecutionFollowUp(text) || workspace.IsTaskFollowUp(text)) {
		return true
	}
	return objectiveContinuation(current, next)
}

// approvedTransitionObjective is the objective a widening approval covers.
//
// A request that states an executable objective approves that objective: the
// human approved moving authority to perform *this* work. A question or a bare
// acknowledgement approves nothing new, so the transition preserves the task's
// own objective and no re-scope is recorded.
//
// A follow-up that names no target or behavioural check of its own ("fix it",
// "implement the fix") approves the task's existing objective, not a new one.
// Recording it would adopt an ambiguous contract at Begin and replace a
// verifiable completion boundary with a targetless one, which turns the
// approved work into a review.
func approvedTransitionObjective(text string) string {
	if workspace.IsPlanExecutionRequest(text) || workspace.IsPlanExecutionFollowUp(text) {
		// Approving a recorded plan for execution preserves the objective the
		// plan was made for. Re-scoping the task to the deictic prompt ("let's
		// do this game with the plan laid out") would replace the plan's
		// bounded objective with a targetless one.
		return ""
	}
	intent := workspace.BuildIntentContract(text)
	switch intent.Kind {
	case contract.ObjectiveMutation:
		if intent.Ambiguous {
			return ""
		}
		return intent.Objective
	case contract.ObjectiveExecution:
		return intent.Objective
	}
	return ""
}

// handoffContract reports the contract a human-approved transition turn must
// run.
//
// The persisted contract belongs to the objective the task was working on. A
// transition that approved a *new* objective must run that objective's
// contract, or BUILD would be shaped as the weaker task it succeeded. The
// caller uses the returned contract instead of the persisted one; adoption of
// it is the task controller's job at Begin.
//
// The approval is decided by its lifecycle, never by comparing prose: the
// recorded objective is the approving request's own text, while the turn's
// contract may be derived from a prepared form of it (a long prompt is
// compressed before the model sees it). What matters is that a human approved
// moving authority for the turn that follows the decision; that turn's contract
// is the one to run.
func handoffContract(current TaskResume, requested contract.IntentContract) (contract.IntentContract, bool) {
	pending := current.HandoffStatus == "APPROVED" ||
		(current.HandoffStatus == "APPLIED" && !current.HandoffConsumed)
	if !pending || strings.EqualFold(strings.TrimSpace(current.HandoffBy), "control-plane") {
		return contract.IntentContract{}, false
	}
	if strings.TrimSpace(current.HandoffApprovedObjective) == "" {
		// The transition recorded no new objective, so it preserves the
		// task's. Replacing that contract would be a re-scope nobody approved.
		return contract.IntentContract{}, false
	}
	return requested, true
}

// continuationPrompt recognizes a deliberate continuation of the open task.
//
// The vocabulary lives in the workspace request-classification package because
// the router must apply the same rule before it can propose a role change. It
// is an explicit-intent classifier, not semantic similarity: only language
// that names continuation resumes a resumable task. A new intent — even one
// about the same repository or the same files — is never a continuation merely
// because it is related. The hard safety rule is unchanged: completion still
// uses the persisted contract, this only decides attachment.
func continuationPrompt(text string) bool {
	return workspace.IsContinuation(text)
}

// verificationContinuation recognizes a natural request to check the open
// task's own result ("check whether the fix worked"). It is not a new READ
// objective: the task already owns the change and its verification contract.
//
// Only an execution or mutation task has a result to verify. An informational
// task keeps the ordinary new-intent rule, so "check the parser" cannot attach
// itself to an unrelated task merely because the wording resembles a check.
func verificationContinuation(current TaskResume, text string) bool {
	if !current.HasContract {
		return false
	}
	switch current.Contract.Kind {
	case contract.ObjectiveMutation, contract.ObjectiveExecution:
	default:
		return false
	}
	return workspace.IsVerificationContinuation(text)
}

// taskFollowUp recognizes a short request whose object is the open task's own
// result ("fix it", "implement the fix"). Only a task that can own a result
// (mutation or execution) may claim one; an informational task does not become
// a mutation task because the user said "fix it".
func taskFollowUp(current TaskResume, text string) bool {
	if !current.HasContract {
		return false
	}
	switch current.Contract.Kind {
	case contract.ObjectiveMutation, contract.ObjectiveExecution:
	default:
		return false
	}
	return workspace.IsTaskFollowUp(text)
}

// depthFollowUp recognizes a bare depth request ("more info", "go deeper")
// against an open informational task. The task owns the subject, so the
// request deepens it instead of starting a new objective whose fresh evidence
// state would repeat the investigation the user asked to extend. Only an
// informational contract may claim one: a mutation or execution task has no
// depth reading of "more info", and a terminal task is excluded by openTask
// rather than resurrected by wording.
func depthFollowUp(current TaskResume, text string) bool {
	if !current.HasContract || current.Contract.Kind != contract.ObjectiveInformational {
		return false
	}
	return workspace.IsDepthFollowUp(text)
}

// implementationRefinement reports whether an open mutation task owns a delta
// turn that states no capability of its own.
//
// A BUILD objective is an evolving unit of work: after a change is applied and
// before it is proven, the user often answers with a refinement ("I want to use
// green and black", "make it green", "make the buttons bigger") instead of
// repeating the objective. Such a statement carries no verb the classifier can
// place, so classifying it in isolation falls back to READ and builds an
// informational contract, which withholds the write surface from a BUILD task
// that is still executing. The delta therefore inherits the open mutation
// contract and its evidence.
//
// The rule is not "sticky BUILD", and it is not a general similarity rule. An
// explicit mutation prompt is a new mutation objective: it still reaches BUILD
// and the write surface, but it does not impersonate the open objective. An
// explicit read or investigation request states a different authority class; a
// whole-repository no-mutation limit vetoes attachment. Only a delta with no
// capability signal of its own, against an open mutation contract under BUILD,
// is a refinement.
func implementationRefinement(current TaskResume, text, active string, next contract.IntentContract) bool {
	if !current.HasContract || strings.TrimSpace(text) == "" {
		return false
	}
	if workspace.IsConversationalAcknowledgement(text) {
		// Greetings and thanks carry no delta, even though the classifier
		// cannot place them. They must not reopen an implementation.
		return false
	}
	if current.Contract.Kind != contract.ObjectiveMutation {
		return false
	}
	if role, err := workspace.Parse(active); err != nil || role != workspace.Build {
		return false
	}
	// The delta must be the READ fallback, not a request with an effect. A
	// mutation, execution, read, or investigation action chooses the turn's
	// own contract and is handled by the ordinary objective/authority policy.
	if next.Kind != contract.ObjectiveInformational {
		return false
	}
	if next.Grounding != nil && len(next.Grounding.Actions) > 0 {
		return false
	}
	// A stated read (or investigate/execute) action is a capability signal of
	// its own: "check this project", "explain the architecture" are new READ
	// objectives, not a delta inside the open mutation. Only the unclassified
	// fallback can be a refinement of the task's own object.
	if next.Grounding != nil && next.Grounding.Action.Known() {
		return false
	}
	if hasNoMutationConstraint(next) {
		return false
	}
	return true
}

// hasNoMutationConstraint reports whether the delta itself forbids repository
// mutation. That limit is an authority constraint, not a refinement.
func hasNoMutationConstraint(next contract.IntentContract) bool {
	if next.Grounding == nil {
		return false
	}
	for _, constraint := range next.Grounding.Constraints {
		if constraint == "no_mutation" {
			return true
		}
	}
	return false
}

// verificationConflictContinuation reports whether the prompt belongs to an
// explicit verification conflict.
//
// A user report that the observed behavior contradicts the last verification
// is not a new objective and not an ordinary follow-up: it opens a conflict
// that must be investigated before another change. Once a conflict is current,
// the task's own follow-up vocabulary keeps it attached until a behavioral
// observation answers it.
func verificationConflictContinuation(current TaskResume, text, active string, next contract.IntentContract) bool {
	if !current.HasContract {
		return false
	}
	switch current.Contract.Kind {
	case contract.ObjectiveMutation, contract.ObjectiveExecution:
	default:
		return false
	}
	if workspace.IsVerificationContradiction(text) {
		return true
	}
	if strings.TrimSpace(current.VerificationConflict) == "" {
		return false
	}
	return continuationPrompt(text) ||
		verificationContinuation(current, text) ||
		taskFollowUp(current, text) ||
		conflictRepairFollowUp(text) ||
		implementationRefinement(current, text, active, next)
}

// conflictRepairFollowUp recognizes a repair request that explicitly refers to
// the disputed result but adds a courtesy clause ("fix it help me and test it")
// the narrow task-follow-up vocabulary does not parse. It applies only while a
// verification conflict is open.
func conflictRepairFollowUp(text string) bool {
	normalized := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(text))), " ")
	for _, prefix := range []string{
		"fix it", "fix this", "fix that", "fix the issue", "fix the bug",
		"make it", "make this", "make that", "do it", "apply it",
		"verify it", "verify this", "test it", "test this", "check it",
	} {
		if normalized == prefix || strings.HasPrefix(normalized, prefix+" ") ||
			strings.HasPrefix(normalized, prefix+",") {
			return true
		}
	}
	return false
}

// taskTurnDecision reports which continuation rule owns the prompt, if any.
// The task layer makes one decision; routing, prediction, and attachment all
// consume it instead of each classifying the text separately.
// reviewedTaskRepeat reports a prompt whose only claim on an archived
// needs-review task is that it repeats the task's identity.
//
// Such a task was restored from a previous process after the runtime ended it
// without progress. Repeating the same objective is not evidence that the same
// ledger, evidence, and failure history should be resumed; retrying it is a
// decision the user makes explicitly (/task resume). An open task in the same
// session keeps its ordinary continuation contract.
func reviewedTaskRepeat(current TaskResume, next contract.IntentContract, active string) bool {
	if !taskStatusReviewBoundary(current.Status) {
		return false
	}
	return roleContinuation(current, next, active) || objectiveContinuation(current, next)
}

// planOperationDecision maps a prompt that refers to the open plan onto its
// task-continuation decision. All plan operations attach to the same task;
// only edit resets approval, and execute carries the plan's mutation intent.
func planOperationDecision(current TaskResume, text string) (string, bool) {
	if strings.TrimSpace(current.PlanStatus) == "" || strings.TrimSpace(current.PlanGoal) == "" {
		return "", false
	}
	switch strings.ToLower(strings.TrimSpace(current.PlanStatus)) {
	case "draft", "approved", "stale", "drifted":
	default:
		return "", false
	}
	switch workspace.ClassifyPlanOperation(text) {
	case workspace.PlanOperationExecute:
		return "PLAN_EXECUTION", true
	case workspace.PlanOperationEdit:
		return "PLAN_EDIT", true
	case workspace.PlanOperationReference:
		return "PLAN_REFERENCE", true
	case workspace.PlanOperationDiscuss:
		return "PLAN_DISCUSS", true
	}
	if workspace.IsPlanExecutionFollowUp(text) {
		return "PLAN_EXECUTION", true
	}
	return "", false
}

func planOperationDecisionTrue(current TaskResume, text string) bool {
	_, ok := planOperationDecision(current, text)
	return ok
}

func taskTurnDecision(current TaskResume, text, active string, next contract.IntentContract) (string, bool) {
	if liveBrowserStopRequest(text) {
		// A local capability control is not new work on the open task's
		// result; attaching it as an implementation refinement would resume a
		// paused mutation task and route a stop request to the model.
		return "", false
	}
	switch {
	case continuationPrompt(text):
		return "EXPLICIT_RESUME", true
	case verificationConflictContinuation(current, text, active, next):
		return "VERIFICATION_CONFLICT", true
	case handoffContinuation(current, active, text, next):
		return "HANDOFF_CONTINUATION", true
	case planOperationDecisionTrue(current, text):
		decision, _ := planOperationDecision(current, text)
		return decision, true
	case executionFollowUp(current, text):
		// "Run it" asks for the action again, not for a check of the previous
		// result. It must attach to the open execution task before the
		// verification rule can claim it; otherwise it either becomes a
		// verification (and a finished task answers "already proven") or a new
		// objective that conflicts with the open contract.
		return "EXECUTION_FOLLOW_UP", true
	case verificationContinuation(current, text):
		return "VERIFICATION_CONTINUATION", true
	case taskFollowUp(current, text):
		return "TASK_FOLLOW_UP", true
	case depthFollowUp(current, text):
		return "DEPTH_FOLLOW_UP", true
	case roleContinuation(current, next, active):
		return "ROLE_CONTINUATION", true
	case objectiveContinuation(current, next):
		return "OBJECTIVE_CONTINUATION", true
	case implementationRefinement(current, text, active, next):
		return "IMPLEMENTATION_REFINEMENT", true
	default:
		return "", false
	}
}

// reworkRequested reports whether a continuation decision asks for new work on
// the task's result rather than continuing the recorded checkpoint.
//
// A review boundary is not completion. "Fix it", a refinement of the task's
// own object, a repeated execution, and a report that the verified behavior is
// wrong all say the previous result is not the final one. They keep the task
// identity but supersede the change that produced that result, so the next
// projection reopens the action surface. An explicit "continue" and a
// verification request do not: they consume the checkpoint as it stands.
func reworkRequested(decision string) bool {
	switch decision {
	case "TASK_FOLLOW_UP", "IMPLEMENTATION_REFINEMENT", "EXECUTION_FOLLOW_UP", "VERIFICATION_CONFLICT":
		return true
	default:
		return false
	}
}

// handoffOwnsTurn reports whether a pending role transition already decides the
// authority of the next turn.
//
// APPROVED is the human's authorization awaiting its turn boundary; APPLIED but
// unconsumed is a workspace command awaiting the same. In both cases the live
// role must still be the decided target, which is what the approving turn runs
// under and what Begin applies or consumes. Otherwise the decision did not
// survive the session and the ordinary task-authority restore is the truthful
// reading.
func handoffOwnsTurn(current TaskResume, active string) bool {
	pending := current.HandoffStatus == "APPROVED" ||
		(current.HandoffStatus == "APPLIED" && !current.HandoffConsumed)
	if !pending || current.HandoffTo == "" {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(current.HandoffTo), strings.TrimSpace(active))
}

// taskIntentLabel projects the persisted contract as the turn's semantic
// intent. A continuation runs the task's work, not the new prompt's surface
// verb, so "check whether the fix worked" is an EXECUTE turn inside BUILD.
func taskIntentLabel(current TaskResume) string {
	if current.HasContract {
		switch current.Contract.Kind {
		case contract.ObjectiveMutation, contract.ObjectiveExecution:
			return "EXECUTE"
		}
	}
	return "READ"
}

// executionFollowUp recognizes a short request to perform the open execution
// task's action again ("run it", "start it"). It is narrower than a
// verification continuation: it names the action, not the result, so it keeps
// the open task attached and its runtime evidence obligation intact. A
// terminal task is never continued by it, so the repeated attempt starts a
// fresh task and must produce its own observation.
func executionFollowUp(current TaskResume, text string) bool {
	if !current.HasContract || current.Contract.Kind != contract.ObjectiveExecution {
		return false
	}
	return workspace.IsExecutionFollowUp(text)
}

// terminalTaskContinuation reports whether a continuation names a task that
// has already finished. It is a refusal, not a new task: a proven objective
// must terminate instead of being archived and re-run merely because the user
// repeated continuation vocabulary.
func (p *Program) terminalTaskContinuation(text string) (TaskResume, bool) {
	if p.task.Current == nil {
		return TaskResume{}, false
	}
	current, ok := p.task.Current()
	if !ok || current.ID == "" || !taskStatusTerminal(current.Status) {
		return TaskResume{}, false
	}
	if continuationPrompt(text) || verificationContinuation(current, text) || taskFollowUp(current, text) {
		return current, true
	}
	return TaskResume{}, false
}

// terminalTaskNotice explains why a continuation of a finished task is refused
// without inventing a new objective.
func terminalTaskNotice(current TaskResume) string {
	if strings.EqualFold(strings.TrimSpace(current.ObjectiveState), "PROVEN") {
		return "task already proven; no further verification is needed"
	}
	status := strings.ToLower(strings.TrimSpace(current.Status))
	if status == "" {
		status = "finished"
	}
	return "task already " + status + "; start a new objective to continue"
}

// openTask returns the active, non-terminal task that may own the next turn.
// A terminal task is archived by the turn boundary, not continued by it.
func (p *Program) openTask() (TaskResume, bool) {
	if p.task.Current == nil {
		return TaskResume{}, false
	}
	current, ok := p.task.Current()
	if !ok || current.ID == "" || taskStatusTerminal(current.Status) {
		return TaskResume{}, false
	}
	if p.taskIsParked(current) {
		return TaskResume{}, false
	}
	return current, true
}

// parkedTask returns the review or pause boundary parked at the last turn.
//
// A parked task does not own an unrelated objective, but it is still the
// referent of a correction: the user is reacting to the result that turn
// produced. Treating the parked task as "no task" made a corrective follow-up
// start a fresh task, or scan every resumable task where several matching
// contracts made the referent ambiguous. The identity is session-local
// (lastParkedTaskID), so a process restart still requires an explicit
// /task resume for a reviewed task's exact objective.
func (p *Program) parkedTask() (TaskResume, bool) {
	if p.task.Current == nil {
		return TaskResume{}, false
	}
	current, ok := p.task.Current()
	if !ok || current.ID == "" || taskStatusTerminal(current.Status) {
		return TaskResume{}, false
	}
	if !p.taskIsParked(current) {
		return TaskResume{}, false
	}
	return current, true
}

// reviewedTaskNotice explains why a reviewed task did not carry the prompt.
func reviewedTaskNotice(current TaskResume) string {
	name := strings.TrimSpace(current.ID)
	if name == "" {
		name = "the previous task"
	} else {
		name = "task " + name
	}
	reason := "ended needs review"
	if taskStatusBlockedEnvironment(current.Status) {
		reason = "was blocked by the environment"
	}
	return name + " " + reason + "; this prompt starts a new task. Use /task resume to retry the reviewed task."
}

// reviewedTaskCandidate returns the resumable needs-review task whose identity
// this prompt would otherwise have repeated. It is a read-only lookup for the
// user-facing notice; task ownership stays with taskContinuationFor.
func (p *Program) reviewedTaskCandidate(text, active string) (TaskResume, bool) {
	if p.task.ListResumable == nil || p.newTaskBoundaryActive() {
		return TaskResume{}, false
	}
	// Only the review parked by this session is an actionable continuation.
	// Resumable reviews from previous sessions/processes stay selectable with
	// /task resume; announcing them on every repeated objective was startup
	// noise, not a decision the user needed to make for the new task.
	parkedID := p.parkedTaskID()
	if parkedID == "" {
		return TaskResume{}, false
	}
	next := p.intentContractForText(text)
	candidates := p.task.ListResumable()
	for i := len(candidates) - 1; i >= 0; i-- {
		candidate := candidates[i]
		if candidate.ID == "" || candidate.ID != parkedID || !taskStatusReviewBoundary(candidate.Status) {
			continue
		}
		if reviewedTaskRepeat(candidate, next, active) {
			return candidate, true
		}
	}
	return TaskResume{}, false
}

// taskContinuationFor resolves task ownership for one prompt under the given
// authority. It is side-effect-free; the turn boundary records the decision
// only after this has determined that the task owns the prompt.
func (p *Program) taskContinuationFor(text, active string) (TaskResume, string, bool) {
	// /new is a hard boundary for the first intent in its session. Resumable
	// tasks remain listed and explicitly resumable, but this prompt cannot
	// attach to one of them.
	if p.newTaskBoundaryActive() {
		return TaskResume{}, "", false
	}
	next := p.intentContractForText(text)
	current, ok := p.openTask()
	if ok {
		decision, owned := taskTurnDecision(current, text, active, next)
		return current, decision, owned
	}
	// A task parked at the last boundary is still the referent of a
	// correction, even though it owns no new objective. Consulting it first
	// keeps the correction attached to the result the user is reacting to
	// instead of starting a fresh task or making the referent ambiguous
	// against every archived contract that matches the same short wording.
	// Repeating the reviewed objective is still not a resume; only an
	// explicit continuation or a correction may reattach it.
	if parked, ok := p.parkedTask(); ok {
		decision, owned := taskTurnDecision(parked, text, active, next)
		// A bare continuation cannot re-enter a task parked at a closed
		// boundary: re-running it without clearing the boundary repeats the
		// same closure. The operator must choose /task resume explicitly.
		// A correction ("fix it") is new intent and remains attached.
		if owned && decision == "EXPLICIT_RESUME" && deadlockedBoundary(parked) {
			owned = false
		}
		if owned && decision == "IMPLEMENTATION_REFINEMENT" {
			// A refinement refines a result that exists. An unclassified
			// conversational turn ("hello") has the same shape — informational
			// with no named action — but there is nothing to refine.
			owned = p.task.HasCurrentChange != nil && p.task.HasCurrentChange()
		}
		if owned && decision != "OBJECTIVE_CONTINUATION" && decision != "ROLE_CONTINUATION" {
			return parked, decision, true
		}
	}
	if p.task.ListResumable == nil || p.task.ResumeTask == nil {
		return TaskResume{}, "", false
	}

	// A persisted task is only activated in response to an intent that matches
	// it. Search newest-first so an exact repeat after /new continues the most
	// recently-created identity when older tasks have the same objective.
	candidates := p.task.ListResumable()
	var selected TaskResume
	selectedDecision := ""
	type weakMatch struct {
		task     TaskResume
		decision string
	}
	var weak []weakMatch
	for i := len(candidates) - 1; i >= 0; i-- {
		candidate := candidates[i]
		if candidate.ID == "" || taskStatusTerminal(candidate.Status) {
			continue
		}
		if reviewedTaskRepeat(candidate, next, active) {
			// Repeating a reviewed objective is not an explicit retry. The
			// archived task is available through /task resume (or /retry), and
			// silently reactivating it would reuse the ledger that just failed.
			continue
		}
		decision, owned := taskTurnDecision(candidate, text, active, next)
		if !owned {
			continue
		}
		if decision != "OBJECTIVE_CONTINUATION" && decision != "ROLE_CONTINUATION" {
			// A bare continuation cannot silently reopen a reviewed task whose
			// action surface closed; that requires explicit /task resume.
			if decision == "EXPLICIT_RESUME" && deadlockedBoundary(candidate) {
				continue
			}
			// An unclassified delta ("make it green") has no explicit referent;
			// only wording that names continuation, verification, execution, or
			// a repair of the task's result may reopen archived work.
			if decision == "IMPLEMENTATION_REFINEMENT" {
				continue
			}
			// Weaker but explicit continuation words ("continue", "fix it",
			// "check that it worked") still cannot disambiguate between several
			// resumable tasks. They attach only when exactly one archived task
			// matches; otherwise the prompt starts a new task and the user can
			// choose through /task resume.
			weak = append(weak, weakMatch{candidate, decision})
			continue
		}
		if selectedDecision == "" {
			selected, selectedDecision = candidate, decision
			continue
		}
		// Duplicate exact objectives have an unambiguous newest owner. Other
		// overlapping candidate matches are left for explicit /task resume
		// rather than guessed.
		if selectedDecision == "OBJECTIVE_CONTINUATION" && decision == selectedDecision &&
			strings.EqualFold(strings.TrimSpace(selected.Contract.Objective), strings.TrimSpace(candidate.Contract.Objective)) &&
			selected.Contract.Kind == candidate.Contract.Kind {
			continue
		}
		return TaskResume{}, "", false
	}
	if selectedDecision == "" && len(weak) == 1 {
		selected, selectedDecision = weak[0].task, weak[0].decision
	}
	return selected, selectedDecision, selectedDecision != ""
}

// newTaskBoundaryActive reports whether the live session is the first prompt
// boundary created by /new. It is a request-scoped policy marker, not task
// state; the task controller remains the only owner of task activation.
func (p *Program) newTaskBoundaryActive() bool {
	sessionID := p.activeSessionID()
	if sessionID == 0 {
		return false
	}
	p.mu.Lock()
	active := p.freshTaskBoundarySession == sessionID
	p.mu.Unlock()
	return active
}

func (p *Program) clearNewTaskBoundary(sessionID int64) {
	if sessionID == 0 {
		return
	}
	p.mu.Lock()
	if p.freshTaskBoundarySession == sessionID {
		p.freshTaskBoundarySession = 0
	}
	p.mu.Unlock()
}

// continuesOpenTask reports whether the open task already owns the prompt in a
// way that must bypass workspace prediction.
//
// Only continuations whose wording carries no capability signal bypass
// prediction: an explicit "continue", a verification of the task's own result,
// an implementation refinement of the open task's own object, or a handoff the
// human already decided. An exact repeat of the objective still states what the
// turn needs, so the control plane must be allowed to route it: a BUILD task
// resubmitted with an investigation objective has to reach FUZZ instead of
// silently staying in BUILD merely because the task is open. A task follow-up
// ("fix it") is predicted for the same reason.
func (p *Program) continuesOpenTask(text string) bool {
	active := ""
	if p.workspace.Current != nil {
		active = strings.ToLower(strings.TrimSpace(p.workspace.Current()))
	}
	_, decision, owned := p.taskContinuationFor(text, active)
	if !owned {
		return false
	}
	switch decision {
	case "EXPLICIT_RESUME", "HANDOFF_CONTINUATION", "VERIFICATION_CONTINUATION", "IMPLEMENTATION_REFINEMENT", "DEPTH_FOLLOW_UP":
		return true
	default:
		return false
	}
}

// latestTaskProjection returns the most recent durable task projection, or
// nil when the session has none. Apply keeps the pointer cached so the sticky
// tracker never scans a long transcript; hand-built fixtures fall back to one
// reverse scan and then cache the result.
func latestTaskProjection(s *State) *TaskProjection {
	if s == nil {
		return nil
	}
	if s.task != nil && s.task.ID != "" {
		return s.task
	}
	if s.taskKnown {
		return nil
	}
	for i := len(s.Entries) - 1; i >= 0; i-- {
		if s.Entries[i].Kind == EntryTask && s.Entries[i].Task != nil && s.Entries[i].Task.ID != "" {
			s.task = s.Entries[i].Task
			s.taskKnown = true
			return s.task
		}
	}
	s.taskKnown = true
	return nil
}

// taskAwaitingReview reports a live task stopped at a review boundary.
//
// It is the one resting state that is neither idle nor working: no turn is
// running, but the durable task is waiting for a human decision. The check is
// on lifecycle status, never on ReviewReason, so a terminal projection that
// still carries the historical reason cannot keep claiming a review. The
// helper takes State by value and only scans when the cache is cold, so the
// per-frame render path does not walk the transcript.
func taskBlockedEnvironment(s State) bool {
	task := s.task
	if task == nil && !s.taskKnown {
		task = latestTaskProjection(&s)
	}
	if task == nil || taskStatusTerminal(task.Status) {
		return false
	}
	return taskStatusBlockedEnvironment(task.Status)
}

func taskAwaitingReview(s State) bool {
	task := s.task
	if task == nil && !s.taskKnown {
		task = latestTaskProjection(&s)
	}
	if task == nil || taskStatusTerminal(task.Status) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(task.Status), "NEEDS_REVIEW")
}

// activeTaskProjection returns the latest task while it still owns a plan.
//
// The task rail is transient chrome, not a transcript for every request. It
// appears only when three facts hold: the preference is enabled, the task is
// still open, and the task has a todo plan. The rail closes on the terminal
// transition (COMPLETED, FAILED, CANCELLED), not when the last todo is marked
// done: the final answer still belongs to the task and must keep it anchored
// while the transcript scrolls. An ordinary question with no plan keeps the
// full-width transcript; a terminal projection settles back into history
// rather than staying pinned beside every later turn.
func activeTaskProjection(s *State) *TaskProjection {
	if s == nil || s.TaskRailDisabled {
		return nil
	}
	task := latestTaskProjection(s)
	if task == nil || taskStatusTerminal(task.Status) || len(task.Items) == 0 {
		return nil
	}
	return task
}

// deadlockedResumableBoundary returns resumable tasks whose last review closed
// the action surface. It lets a bare continuation name the explicit resume
// decision instead of starting a targetless new task.
func (p *Program) deadlockedResumableBoundary() []TaskResume {
	if p.task.ListResumable == nil {
		return nil
	}
	var out []TaskResume
	for _, candidate := range p.task.ListResumable() {
		if candidate.ID == "" || taskStatusTerminal(candidate.Status) {
			continue
		}
		if deadlockedBoundary(candidate) {
			out = append(out, candidate)
		}
	}
	return out
}

// ambiguousResumeMatches returns the resumable tasks that several weak
// continuation rules could claim for one prompt.
//
// Only continuation vocabulary participates. An exact objective repeat or a
// role change is resolved by taskContinuationFor and is never ambiguous here.
func (p *Program) ambiguousResumeMatches(text, active string) []TaskResume {
	if p.newTaskBoundaryActive() || p.task.ListResumable == nil {
		return nil
	}
	if !workspace.IsContinuation(text) && !workspace.IsTaskFollowUp(text) &&
		!workspace.IsVerificationContinuation(text) && !workspace.IsExecutionFollowUp(text) {
		return nil
	}
	next := p.intentContractForText(text)
	candidates := p.task.ListResumable()
	var matches []TaskResume
	for _, candidate := range candidates {
		if candidate.ID == "" || taskStatusTerminal(candidate.Status) {
			continue
		}
		decision, owned := taskTurnDecision(candidate, text, active, next)
		if !owned || decision == "OBJECTIVE_CONTINUATION" || decision == "ROLE_CONTINUATION" {
			continue
		}
		matches = append(matches, candidate)
	}
	return matches
}

// startsOwnActionObjective reports whether a prompt is a complete execution
// request on its own, rather than a bare continuation that depends on an
// existing task.
//
// Crossing this boundary is what keeps BUILD usable when old detachable tasks
// happen to share follow-up wording ("can you run it?"). The stored tasks are
// not ignored: they stay resumable and the choice remains available through
// /task list. A targetless mutation ("fix it") is not an action objective —
// starting a new task from it would guarantee a target-validation review — so
// it keeps the explicit choice.
func startsOwnActionObjective(next contract.IntentContract) bool {
	switch next.Kind {
	case contract.ObjectiveExecution:
		return true
	case contract.ObjectiveMutation:
		return !next.Ambiguous && len(next.Targets) > 0
	default:
		return false
	}
}

// ambiguousResumeNotice explains why a bare continuation did not run
// automatically and names the explicit resume choices. A single candidate is
// selected by the ordinary weak-match rule and never reaches this notice.
func (p *Program) ambiguousResumeNotice(text, active string) string {
	return ambiguousResumeNoticeFor(p.ambiguousResumeMatches(text, active))
}

// ambiguousResumeNoticeFor formats the refusal for the already-resolved
// candidate set so the caller that opens the picker does not rescan tasks.
func ambiguousResumeNoticeFor(matches []TaskResume) string {
	if len(matches) <= 1 {
		return ""
	}
	limit := len(matches)
	if limit > 3 {
		limit = 3
	}
	var choices []string
	for _, match := range matches[:limit] {
		objective := strings.TrimSpace(sanitizeInline(match.Objective))
		if objective == "" {
			objective = "untitled task"
		}
		choices = append(choices, "/task resume "+shortTaskID(match.ID)+" ("+objective+")")
	}
	notice := fmt.Sprintf("detected %d resumable tasks matching this prompt; it was not run automatically because the wording could continue any of them. choose one to resume, or start a new task: %s",
		len(matches), strings.Join(choices, ", "))
	if len(matches) > limit {
		notice += fmt.Sprintf(" · +%d more in /task list", len(matches)-limit)
	}
	return notice
}

// setAmbiguousPrompt remembers the prompt the ambiguous-continuation picker
// must run. Guarded by mu because the turn goroutine stores it and the update
// goroutine consumes it.
func (p *Program) setAmbiguousPrompt(text string) {
	p.mu.Lock()
	p.ambiguousPrompt = text
	p.mu.Unlock()
}

// takeAmbiguousPrompt consumes the pending prompt. An empty value means no
// prompt was pending (or a newer turn already cleared it).
func (p *Program) takeAmbiguousPrompt() string {
	p.mu.Lock()
	text := p.ambiguousPrompt
	p.ambiguousPrompt = ""
	p.mu.Unlock()
	return text
}

// clearAmbiguousPrompt drops a pending prompt when a new turn supersedes the
// decision it guarded.
func (p *Program) clearAmbiguousPrompt() {
	p.mu.Lock()
	p.ambiguousPrompt = ""
	p.mu.Unlock()
}

// ambiguousTaskItems builds the picker choices for an ambiguous continuation:
// starting a new task first (the direct confirmation path), then every
// matching resumable task so choosing one resumes and runs the pending prompt
// without retyping it.
func ambiguousTaskItems(matches []TaskResume) []PickerItem {
	items := make([]PickerItem, 0, len(matches)+1)
	items = append(items, PickerItem{
		Title:  "Start a new task",
		Detail: "run this prompt fresh; matched tasks stay resumable under /task list",
		Value:  ambiguousNewTaskValue,
	})
	for _, match := range matches {
		objective := strings.TrimSpace(sanitizeInline(match.Objective))
		if objective == "" {
			objective = "untitled task"
		}
		title := shortTaskID(match.ID) + " " + objective
		detail := strings.ToLower(strings.TrimSpace(match.Status))
		if detail == "" {
			detail = "resumable"
		}
		detail += " · resume with this prompt"
		items = append(items, PickerItem{Title: title, Detail: detail, Value: match.ID})
	}
	return items
}

// taskGlyph maps a projection state to its single status marker. One glyph
// column, no colour-only signal: done, active, pending read apart in a
// monochrome terminal. Done uses U+2713, the app's text-presentation check
// mark, not the emoji-capable U+2714 that fontconfig may route to a colour
// emoji font the terminal drops (see toolStatusGlyph). The squares are U+25A0
// and U+25A1 for the same reason: the medium squares U+25FC and U+25FB carry
// the Emoji property.
func taskGlyph(state string) string {
	switch state {
	case taskStateDone:
		return "✓"
	case taskStateActive:
		return "■"
	default:
		return "□"
	}
}

// taskLines renders a projection as terminal lines.
//
// The form is deliberately compact: one header naming the objective and status,
// then one row per todo under a single ⎿ continuation column. Completed work is
// styled subtly, active work distinctly, and pending work quietly, so the shape
// is legible without an IDE-style panel.
func taskLines(projection *TaskProjection, pal *Palette, layout Layout) []string {
	if projection == nil || projection.ID == "" {
		return nil
	}
	width := textWidth(layout)
	fit := func(s string) string {
		if width <= 0 {
			return s
		}
		return truncateWordsToWidth(s, width)
	}

	header := "task"
	if objective := strings.TrimSpace(projection.Summary()); objective != "" {
		header += "  " + objective
	} else if objective := strings.TrimSpace(sanitizeInline(projection.Objective)); objective != "" {
		header += "  " + objective
	}
	if projection.Status != "" {
		header += "  " + strings.ToLower(projection.Status)
	}
	if state := strings.ToUpper(strings.TrimSpace(projection.ObjectiveState)); state == "PROVEN" ||
		state == "COMPLETED_UNPROVEN" || state == "COMPLETED_LIMITED_VERIFICATION" {
		header += "  · " + strings.ToLower(state)
	}
	blockedEnv := taskStatusBlockedEnvironment(projection.Status)
	// A review or environment-blocked task is a stop that needs a human: the
	// header and its reason take the warning role so the row cannot hide among
	// muted telemetry. Every other task state stays in the quiet notice role.
	headerStyle := pal.Notice
	needsReview := strings.EqualFold(projection.Status, "needs_review")
	if needsReview || blockedEnv {
		headerStyle = pal.Warning
	}
	lines := []string{headerStyle.Render(fit(header))}
	if projection.TokensIn > 0 || projection.TokensOut > 0 {
		parts := make([]string, 0, 2)
		if projection.TokensIn > 0 {
			parts = append(parts, "↑"+formatTokens(projection.TokensIn))
		}
		if projection.TokensOut > 0 {
			parts = append(parts, "↓"+formatTokens(projection.TokensOut))
		}
		lines = append(lines, pal.Muted.Render(fit("  task tokens: "+strings.Join(parts, " · "))))
	}

	// A review is waiting on a human decision, so the reason is the most
	// useful row. Render it wrapped instead of leaving the user with an
	// unexplained status; the "no todos" placeholder would only crowd it out.
	const reviewPrefix = "  ⎿ "
	reviewWidth := width
	if reviewWidth > 0 {
		reviewWidth -= len(reviewPrefix)
		if reviewWidth < 20 {
			reviewWidth = width
		}
	}
	appendReviewRow := func(text string) {
		for i, line := range WrapToWidth(sanitizeInline(text), reviewWidth) {
			if i == 0 {
				line = reviewPrefix + line
			} else {
				line = "    " + line
			}
			lines = append(lines, headerStyle.Render(fit(line)))
		}
	}
	review := strings.TrimSpace(projection.ReviewReason)
	if review != "" && (needsReview || blockedEnv) {
		appendReviewRow(sanitizeReviewReason(review))
		// The durable claim list is what the resumed turn will repair. One
		// row per claim names the category, the required evidence class, and
		// the permitted action — the same repair-line format the model's own
		// correction directive uses — instead of one wrapped prose blob that
		// hides which sentence to fix. A long line wraps; truncating it would
		// drop the action the reader needs.
		for _, row := range strings.Split(agent.RepairInstructions(projection.ReviewIssues), "\n") {
			if strings.TrimSpace(row) == "" {
				continue
			}
			appendReviewRow(row)
		}
	}
	// The conclusion is the run's terminal semantic outcome, separate from
	// the review reason. It stays visible even when the model produced no
	// closing answer, so the turn cannot end with only a status line.
	if conclusion := projection.Conclusion; conclusion != nil && (needsReview || blockedEnv) {
		text := "conclusion: " + conclusion.Label()
		if summary := strings.TrimSpace(sanitizeConclusionSummary(*conclusion)); summary != "" {
			text += " — " + summary
		}
		appendReviewRow(text)
	}
	if (review == "" || (!needsReview && !blockedEnv)) && len(projection.Items) == 0 {
		lines = append(lines, pal.Status.Render(fit("  □ no todos")))
	}
	for i, item := range projection.Items {
		prefix := "  "
		if i == 0 {
			prefix = "⎿ "
		}
		label := item.Summary()
		if label == "" {
			label = sanitizeInline(item.Label)
		}
		text := fit(prefix + taskGlyph(item.State) + " " + label)
		switch item.State {
		case taskStateDone:
			text = pal.ToolDone.Render(text)
		case taskStateActive:
			text = pal.ToolRun.Render(text)
		default:
			text = pal.Status.Render(text)
		}
		lines = append(lines, text)
	}
	if projection.Err != "" {
		lines = append(lines, pal.ToolError.Render(fit("  ! "+projection.Err)))
	}
	if recovery := strings.TrimSpace(projection.Recovery); recovery != "" {
		lines = append(lines, pal.Status.Render(fit("  recovery: "+recovery)))
	}
	if warning := strings.TrimSpace(projection.Warning); warning != "" {
		lines = append(lines, pal.Status.Render(fit("  ! "+warning)))
	}
	return lines
}
