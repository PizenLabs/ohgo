// Package task owns OHGO's durable task continuity state.
//
// A Task is what the user is trying to accomplish. It is deliberately not the
// same thing as an agent iteration, a turn, or a tool call: those are the
// execution engine's concern (the loop), while a Task is the coordination and
// continuity layer around them. The separation matters because execution may
// restart, context may be reconstructed, and an interrupted run may be resumed
// — and in every one of those cases the Task must remain continuous.
//
// The package is domain and persistence only. It never executes anything, never
// talks to a provider, and never grants authority: every method here records
// state, and state is evidence, not permission.
//
// A Task also owns the role-independent shared context (verified facts,
// hypotheses, task-linked evidence, questions) and each role's execution
// context. Those records are additive to the checkpoint and carry their own
// schema version; see context.go.
package task

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// TokenUsage is measured provider usage accumulated for one task. It is kept
// separate from the session's cumulative UsageLog so a task card and a
// multi-task session footer cannot be mistaken for the same accounting.
type TokenUsage struct {
	Input      int `json:"input,omitempty"`
	Output     int `json:"output,omitempty"`
	CacheRead  int `json:"cacheRead,omitempty"`
	CacheWrite int `json:"cacheWrite,omitempty"`
	Turns      int `json:"turns,omitempty"`
}

// Known reports whether at least one measured provider turn was recorded.
func (u TokenUsage) Known() bool {
	return u.Turns > 0 || u.Input > 0 || u.Output > 0 || u.CacheRead > 0 || u.CacheWrite > 0
}

// AddTurn folds one measured assistant turn into the task ledger. Unmeasured
// turns contribute nothing rather than fabricating zero usage.
func (u *TokenUsage) AddTurn(turn agent.Turn) {
	usage := turn.Assistant.Usage
	if usage.Total <= 0 && usage.Input <= 0 && usage.Output <= 0 {
		return
	}
	u.Turns++
	u.Input += usage.Input
	u.Output += usage.Output
	u.CacheRead += usage.CacheRead
	u.CacheWrite += usage.CacheWrite
}

// Status is where a task is in its lifecycle.
//
// The zero value is not a valid status; use StatusPending. The distinctions are
// load-bearing: PAUSED is not FAILED (an interruption is not a failure),
// CANCELLED is not FAILED (a deliberate stop is not a broken run), and an
// interruption is never COMPLETED.
type Status string

// Task lifecycle states.
const (
	// StatusPending means the task exists but has not started.
	StatusPending Status = "PENDING"
	// StatusRunning means the task is executing now.
	StatusRunning Status = "RUNNING"
	// StatusPaused means execution stopped at a recoverable checkpoint and the
	// task can be resumed. It is not terminal.
	StatusPaused Status = "PAUSED"
	// StatusNeedsReview means the turn ended without enough runtime evidence
	// to claim the objective was reached: a change was not verified, a tool
	// failure was not recovered, or a requested change was never observed. It
	// is not terminal; a later turn may supply the missing evidence.
	StatusNeedsReview Status = "NEEDS_REVIEW"
	// StatusBlockedEnvironment means the staged change and its task-specific
	// verification are complete, while a full workspace check is blocked by a
	// pre-existing environment defect outside the change. It is resumable and
	// never claims the failed check passed.
	StatusBlockedEnvironment Status = "BLOCKED_ENV"
	// StatusCompleted means the task reached its objective. Terminal.
	StatusCompleted Status = "COMPLETED"
	// StatusFailed means the task hit an unrecoverable execution error.
	// Terminal.
	StatusFailed Status = "FAILED"
	// StatusCancelled means the user deliberately abandoned the task.
	// Terminal.
	StatusCancelled Status = "CANCELLED"
	// StatusUndone means the task's workspace changes were reverted by an
	// explicit recovery command. It is terminal and never resumable: the
	// checkpoint that produced it no longer describes the workspace, so
	// resurrecting it would inject stale evidence into a later turn.
	StatusUndone Status = "UNDONE"
)

// IsTerminal reports whether no further transition is expected.
func (s Status) IsTerminal() bool {
	switch s {
	case StatusCompleted, StatusFailed, StatusCancelled, StatusUndone:
		return true
	default:
		return false
	}
}

// Valid reports whether the status is one this package defines.
func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusRunning, StatusPaused, StatusNeedsReview,
		StatusBlockedEnvironment, StatusCompleted, StatusFailed, StatusCancelled, StatusUndone:
		return true
	default:
		return false
	}
}

// TodoStatus is where one todo item is in its (small) lifecycle.
type TodoStatus string

// Todo states. The vocabulary is intentionally three-valued: Todos are mutable
// execution guidance, not a workflow engine.
const (
	// TodoTodo is not started.
	TodoTodo TodoStatus = "TODO"
	// TodoActive is being worked on now. At most one todo is active at a time.
	TodoActive TodoStatus = "ACTIVE"
	// TodoDone is finished. Whether that is a claim or verified is carried by
	// the item's Evidence, never by the status alone.
	TodoDone TodoStatus = "DONE"
)

// Valid reports whether the todo status is one this package defines.
func (s TodoStatus) Valid() bool {
	switch s {
	case TodoTodo, TodoActive, TodoDone:
		return true
	default:
		return false
	}
}

// Todo is one item of execution guidance.
//
// A Todo is not a claim of truth: Evidence records the runtime observation
// (a file changed, a command result, a test run) that justified marking it
// DONE. An item with no Evidence is a model proposal, and the architecture must
// never present it as independently verified.
type Todo struct {
	// ID is stable for the life of the item, so a checkpoint can address it.
	ID string `json:"id"`
	// Label is the human-readable task text.
	Label string `json:"label"`
	// Status is the lifecycle position.
	Status TodoStatus `json:"status"`
	// Evidence is the runtime observation supporting a DONE status, if any.
	Evidence string `json:"evidence,omitempty"`
}

// Task is the durable representation of what the user is trying to accomplish.
//
// The fields are deliberately few. Nothing here is speculative: each one is
// needed to resume without replaying the whole transcript, which is the whole
// point of the type.
type Task struct {
	// ID identifies the task across restarts. It is minted once and never
	// changes, so a resume continues the same task rather than a new one.
	ID string `json:"id"`
	// Objective is what the user is trying to accomplish.
	Objective string `json:"objective"`
	// Constraints are the limits the work must respect.
	Constraints []string `json:"constraints,omitempty"`
	// Phase is a coarse current stage, e.g. "plan", "act", "verify".
	Phase string `json:"phase,omitempty"`
	// Todos are the execution guidance, in order.
	Todos []Todo `json:"todos,omitempty"`
	// ActiveStep is a one-line description of the current step.
	ActiveStep string `json:"activeStep,omitempty"`
	// Findings are legacy, unclassified notes. They are deliberately not
	// verified facts: use RecordFact for evidence-backed knowledge and
	// RecordHypothesis for proposals. They are retained so older checkpoints
	// and projections keep loading.
	Findings []string `json:"findings,omitempty"`
	// NextAction is what should happen next, for orientation after a resume.
	NextAction string `json:"nextAction,omitempty"`
	// ResumeDirective is a derived, runtime-only orientation directive assembled from
	// the durable evidence at a turn boundary. It is never persisted and never
	// authority: it tells the model where the interrupted execution stopped,
	// so a continuation resumes that work instead of re-planning from the
	// objective. The evidence state remains the owner of the facts it names.
	ResumeDirective string `json:"-"`
	// Status is the lifecycle position.
	Status Status `json:"status"`
	// Context is the structured, role-independent task knowledge plus each
	// role's execution context. It is additive to the checkpoint and carries
	// its own schema version.
	Context SharedContext `json:"context,omitempty"`
	// ActiveRole is the execution role the task last ran under. It is
	// continuity metadata that becomes authority evidence only together with
	// ExecutionContract: TurnRole restores it when the contract authorizes the
	// capability, so it can never widen the task. A task written before it
	// existed derives the same value from its role contexts.
	ActiveRole workspace.Workspace `json:"activeRole,omitempty"`
	// ExecutionContract is the authority the task was created under and the
	// capabilities a human has authorized since. It is the persistent origin
	// that keeps "origin=build, current=ask" meaningful; it is never the live
	// gate and cannot admit a call. It is additive and optional; a checkpoint
	// written before it existed derives a conservative contract from the
	// restored role.
	ExecutionContract workspace.ExecutionContract `json:"executionContract,omitempty"`
	// Plan is the bounded ASK-authored plan, when one exists. It is advisory
	// metadata: it is never authority, never completion evidence, and never
	// overrides the persisted completion contract.
	Plan *Plan `json:"plan,omitempty"`
	// Handoff is the task's current cross-role transition record, when one
	// exists. It is continuity and recovery metadata: a pending handoff makes
	// an interrupted approval diagnosable, and an applied handoff names the
	// role that actually took over. It is never authority.
	Handoff *Handoff `json:"handoff,omitempty"`
	// Timeline is the bounded index of meaningful task events. It references
	// the authoritative records instead of copying them, and is never
	// authority or a completion signal. It is additive and optional.
	Timeline []TimelineEvent `json:"timeline,omitempty"`
	// Completion is the evidence proof attached to a COMPLETED task. It is
	// additive and optional; a historical completion without one reports as
	// COMPLETED_UNPROVEN rather than claiming success.
	Completion *CompletionProof `json:"completion,omitempty"`
	// Runtime is the minimal durable snapshot of runtime state: changed files,
	// executed verification commands, active resource leases, and open proof
	// gaps. It is continuity metadata for resume/compaction, never authority
	// and never a completion signal.
	Runtime *RuntimeCheckpoint `json:"runtime,omitempty"`
	// Recovery classifies the load that produced this task. It is diagnostic
	// only, never persisted, and never authority: it tells the runtime what a
	// restart could actually restore.
	Recovery RecoveryReport `json:"-"`
	// Usage is measured provider usage for this task only, not the session's
	// cumulative ledger. It is additive and optional for older checkpoints.
	Usage TokenUsage `json:"usage,omitempty"`
	// CreatedAt is when the task identity was minted. It never changes.
	CreatedAt time.Time `json:"createdAt,omitempty"`
	// ContextWarning reports that structured context was absent, refused, or
	// repaired on load. It is diagnostic only, never persisted, and never
	// authority: it exists so the runtime can expose incomplete continuity
	// instead of silently fabricating it.
	ContextWarning string `json:"-"`
	// Contract is the completion contract the task was started under. It is
	// authoritative across resumes: a later prompt cannot silently replace it,
	// and completion evaluates the new turn's evidence against this contract.
	Contract *contract.IntentContract `json:"contract,omitempty"`
	// Snapshot is the pre-run target evidence captured for the contract. It is
	// what lets a resumed mutation task recognize a change made before the
	// review boundary instead of recapturing the already-changed file as its
	// baseline. It is evidence, never authority. The type is the one Phase 4
	// owns; persisting it here avoids a second, drifting snapshot definition.
	Snapshot *agent.TargetSnapshot `json:"snapshot,omitempty"`
	// SpecAdvisory is the non-blocking task-creation advisory when the
	// request named no verifiable acceptance criteria. It is persisted so a
	// restart keeps the hint, and cleared once a passing check and in-scope
	// change complete the task. It never causes NEEDS_REVIEW.
	SpecAdvisory string `json:"specAdvisory,omitempty"`
	// ReviewReason explains why the task entered NEEDS_REVIEW. It is durable
	// so a resume or a restart does not lose the evidence boundary.
	ReviewReason string `json:"reviewReason,omitempty"`
	// ReviewIssues are the machine-readable claims behind ReviewReason, when
	// the review came from the deterministic answer audits. They are the
	// durable repair list: a resumed turn repairs the named claims instead of
	// re-auditing the answer from scratch. They are empty for lifecycle
	// reviews, which carry no claim list.
	ReviewIssues []contract.GroundingIssue `json:"reviewIssues,omitempty"`
	// ReviewProof is the work proof observed at the last review boundary, for
	// example a verified fix whose answer the publication gate refused. It
	// answers "what did the work establish?", never "was the answer published?"
	// or "is the task complete?". A plain review clears it so a later
	// uncertainty cannot inherit a prior proof. It is evidence, never
	// authority.
	ReviewProof *agent.Proof `json:"reviewProof,omitempty"`
	// Conclusion is the terminal semantic outcome of a review that cannot
	// continue this run, present only while the task is NEEDS_REVIEW. It is
	// separate from the lifecycle: the task stays resumable, while the
	// conclusion says the objective was left UNRESOLVED and why. Completion,
	// failure, and cancellation clear it because they own a different outcome.
	Conclusion *agent.RunConclusion `json:"conclusion,omitempty"`
	// SourceHashes records the SHA-256 of each named target file at the last
	// review boundary. An explicit resume compares them with the live
	// workspace before re-arming the tool surface, so a file that changed
	// outside ohgo is reported instead of silently invalidating the model's
	// next edit anchor. It is evidence, never authority.
	SourceHashes map[string]string `json:"sourceHashes,omitempty"`
	// StoppedAtDetach records the background jobs a session detach
	// terminated, with their commands and explicit listen ports. Those
	// servers are no longer active when the archived task is resumed in a
	// later session, so the resume directive names them instead of sending the
	// model to a dead port. It is continuity metadata, never authority.
	StoppedAtDetach []StoppedProcess `json:"stoppedAtDetach,omitempty"`
	// UpdatedAt is when the task last changed. It is the checkpoint ordering
	// key: a write carrying an older stamp must never overwrite a newer one.
	UpdatedAt time.Time `json:"updatedAt"`
}

// StoppedProcess is one background job terminated at a session detach. It is
// continuity metadata: it names what the next session must restart rather
// than a promise that any process is still running.
type StoppedProcess struct {
	JobID   string `json:"jobId,omitempty"`
	Command string `json:"command,omitempty"`
	Port    int    `json:"port,omitempty"`
}

// maxStoppedAtDetach bounds the persisted detach report. The job table caps
// running jobs well below this; the bound keeps a corrupt archive from
// expanding the resume directive without limit.
const maxStoppedAtDetach = 16

// ErrInvalidTransition means a lifecycle transition is not permitted from the
// task's current status.
var ErrInvalidTransition = errors.New("task: invalid status transition")

// ErrInvalidTask means a task is missing a field the contract requires.
var ErrInvalidTask = errors.New("task: invalid task")

// ErrObjectiveConflict means a new request does not match the non-terminal
// task's persisted contract. The caller must ask the human to continue the
// existing task or abandon it explicitly; silently attaching a different
// objective would let the old task inherit unrelated evidence.
var ErrObjectiveConflict = errors.New("task: new objective conflicts with the active task")

// ErrAuthorityConflict means the live workspace is not one the non-terminal
// task's execution contract authorizes. The task boundary restores the
// contract before Begin (Task.TurnRole); reaching it with a wider role means
// the host skipped that restore, and recording it would persist authority the
// human never granted.
var ErrAuthorityConflict = errors.New("task: live authority is not authorized by the task contract")

// Validate reports whether the task satisfies the contract a checkpoint needs.
func (t Task) Validate() error {
	if strings.TrimSpace(t.ID) == "" {
		return fmt.Errorf("%w: empty id", ErrInvalidTask)
	}
	if !t.Status.Valid() {
		return fmt.Errorf("%w: unknown status %q", ErrInvalidTask, t.Status)
	}
	if t.ActiveRole != "" && !t.ActiveRole.Valid() {
		return fmt.Errorf("%w: unknown active role %q", ErrInvalidTask, t.ActiveRole)
	}
	if t.ExecutionContract.Origin != "" && !t.ExecutionContract.Valid() {
		return fmt.Errorf("%w: unknown execution origin %q", ErrInvalidTask, t.ExecutionContract.Origin)
	}
	if t.Conclusion != nil {
		if err := t.Conclusion.Validate(); err != nil {
			return fmt.Errorf("%w: conclusion: %w", ErrInvalidTask, err)
		}
		if t.Status != StatusNeedsReview && t.Status != StatusBlockedEnvironment {
			return fmt.Errorf("%w: conclusion is only current at a review or environment-blocked boundary", ErrInvalidTask)
		}
	}
	if t.ReviewProof != nil {
		if !t.ReviewProof.Tier.Valid() {
			return fmt.Errorf("%w: review proof has unknown tier %q", ErrInvalidTask, t.ReviewProof.Tier)
		}
		if t.ReviewProof.Answer != agent.AnswerRejected &&
			t.ReviewProof.Answer != agent.AnswerCommitted && t.ReviewProof.Answer != agent.AnswerNarration &&
			t.ReviewProof.Answer != agent.AnswerSuperseded && t.ReviewProof.Answer != agent.AnswerUnclassified {
			return fmt.Errorf("%w: review proof has unknown answer disposition %q", ErrInvalidTask, t.ReviewProof.Answer)
		}
	}
	if (t.ExecutionContract.Execute || t.ExecutionContract.Mutate) && !t.ExecutionContract.Valid() {
		return fmt.Errorf("%w: execution capabilities without a valid origin", ErrInvalidTask)
	}
	if t.ExecutionContract.Mutate && !t.ExecutionContract.Execute {
		return fmt.Errorf("%w: mutation authority without execution authority", ErrInvalidTask)
	}
	if t.Plan != nil {
		if err := t.Plan.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidTask, err)
		}
	}
	if t.Handoff != nil {
		if err := t.Handoff.Validate(t); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidTask, err)
		}
	}
	for i, todo := range t.Todos {
		if strings.TrimSpace(todo.ID) == "" {
			return fmt.Errorf("%w: todo %d has an empty id", ErrInvalidTask, i)
		}
		if !todo.Status.Valid() {
			return fmt.Errorf("%w: todo %q has unknown status %q", ErrInvalidTask, todo.ID, todo.Status)
		}
	}
	if len(t.StoppedAtDetach) > maxStoppedAtDetach {
		return fmt.Errorf("%w: %d stopped processes exceed the bound of %d", ErrInvalidTask, len(t.StoppedAtDetach), maxStoppedAtDetach)
	}
	for i, process := range t.StoppedAtDetach {
		if process.Port < 0 || process.Port > 65535 {
			return fmt.Errorf("%w: stopped process %d has invalid port %d", ErrInvalidTask, i, process.Port)
		}
	}
	if err := t.ValidateTimeline(); err != nil {
		return err
	}
	if t.Completion != nil {
		if err := validateCompletionProofShape(*t.Completion); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidTask, err)
		}
	}
	if err := t.Context.Validate(t.ID); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidTask, err)
	}
	return nil
}

// New returns a task in RUNNING with a fresh identity.
//
// It starts RUNNING rather than PENDING because a task is only ever created at
// the moment a turn begins: there is no interval in which the task exists and
// execution has not started.
func New(objective string) (Task, error) {
	id, err := newID()
	if err != nil {
		return Task{}, err
	}
	now := time.Now().UTC()
	return Task{
		ID:        id,
		Objective: strings.TrimSpace(objective),
		Status:    StatusRunning,
		CreatedAt: now,
		UpdatedAt: now,
	}, nil
}

// Clone returns a deep copy, so a projection or checkpoint cannot alias the
// live task's slices.
func (t Task) Clone() Task {
	out := t
	out.Constraints = append([]string(nil), t.Constraints...)
	out.Findings = append([]string(nil), t.Findings...)
	out.Todos = append([]Todo(nil), t.Todos...)
	out.Context = t.Context.Clone()
	if t.Contract != nil {
		cloned := cloneContract(*t.Contract)
		out.Contract = &cloned
	}
	if t.Snapshot != nil {
		cloned := cloneSnapshot(*t.Snapshot)
		out.Snapshot = &cloned
	}
	if t.Plan != nil {
		cloned := t.Plan.Clone()
		out.Plan = &cloned
	}
	if t.Handoff != nil {
		cloned := t.Handoff.Clone()
		out.Handoff = &cloned
	}
	if t.Completion != nil {
		cloned := t.Completion.Clone()
		out.Completion = &cloned
	}
	if t.Conclusion != nil {
		cloned := *t.Conclusion
		if cloned.FinalEvidence != nil {
			final := cloned.FinalEvidence.Clone()
			cloned.FinalEvidence = &final
		}
		out.Conclusion = &cloned
	}
	if t.Runtime != nil {
		out.Runtime = cloneRuntimeCheckpoint(t.Runtime)
	}
	if len(t.SourceHashes) > 0 {
		out.SourceHashes = make(map[string]string, len(t.SourceHashes))
		for path, hash := range t.SourceHashes {
			out.SourceHashes[path] = hash
		}
	}
	out.StoppedAtDetach = append([]StoppedProcess(nil), t.StoppedAtDetach...)
	out.Timeline = make([]TimelineEvent, len(t.Timeline))
	for i, event := range t.Timeline {
		out.Timeline[i] = event.Clone()
	}
	out.Recovery.Missing = append([]string(nil), t.Recovery.Missing...)
	return out
}

// cloneContract deep-copies the slices a persisted contract owns.
func cloneContract(in contract.IntentContract) contract.IntentContract {
	out := in
	out.Targets = append([]contract.Target(nil), in.Targets...)
	out.ExpectedChanges = append([]contract.ExpectedChange(nil), in.ExpectedChanges...)
	out.Verification = append([]contract.VerificationRequirement(nil), in.Verification...)
	out.PlannedFiles = append([]string(nil), in.PlannedFiles...)
	out.Issues = append([]string(nil), in.Issues...)
	out.Grounding = cloneGrounding(in.Grounding)
	return out
}

// cloneGrounding deep-copies the semantic contract a checkpoint retains.
func cloneGrounding(in *contract.IntentGrounding) *contract.IntentGrounding {
	if in == nil {
		return nil
	}
	out := *in
	out.Actions = append([]contract.GroundingAction(nil), in.Actions...)
	out.Entities = append([]contract.Entity(nil), in.Entities...)
	out.Scope.Values = append([]string(nil), in.Scope.Values...)
	out.Constraints = append([]string(nil), in.Constraints...)
	out.Assumptions = append([]contract.Assumption(nil), in.Assumptions...)
	out.Ambiguities = append([]contract.Ambiguity(nil), in.Ambiguities...)
	return &out
}

// cloneSnapshot deep-copies the target evidence a checkpoint retains.
func cloneSnapshot(in agent.TargetSnapshot) agent.TargetSnapshot {
	out := in
	out.Issues = append([]string(nil), in.Issues...)
	out.Entries = make([]agent.TargetSnapshotEntry, len(in.Entries))
	for i, entry := range in.Entries {
		out.Entries[i] = entry
		out.Entries[i].Files = append([]agent.FileState(nil), entry.Files...)
		out.Entries[i].Symbols = append([]agent.SymbolState(nil), entry.Symbols...)
	}
	return out
}

// LastRole returns the execution role the task last ran under.
//
// The explicit field is authoritative; a task written before it existed falls
// back to the most recently touched role context. It is continuity metadata,
// never authority.
func (t Task) LastRole() workspace.Workspace {
	if t.ActiveRole.Valid() {
		return t.ActiveRole
	}
	return t.Context.LastRole()
}

// Origin returns the authority under which the task was created.
//
// It is read from the persisted execution contract, never from the current
// role. A task written before the contract existed has no recorded origin, so
// the zero Workspace is returned rather than fabricating one from the role it
// happens to be running under now.
func (t Task) Origin() workspace.Workspace {
	if t.ExecutionContract.Valid() {
		return t.ExecutionContract.Origin
	}
	return ""
}

// TurnRole returns the execution role a continuation of this task must run
// under.
//
// The persisted authority contract decides, not the ambient session: the role
// the task last ran under when the contract authorizes that role's capability,
// otherwise the strongest authority the contract actually grants. A new
// session, a restored workspace, a different model, or an older checkpoint can
// therefore never widen a task's authority, and a granted capability is not
// lost to the default that happened to be restored.
//
// It is the restore target for a task-owned turn. It never grants anything:
// the host must still move the live gate through the workspace owner, and that
// gate admits every call. A task with no usable contract and no recorded role
// reports the zero Workspace, so the caller keeps the live role instead of
// inventing one.
func (t Task) TurnRole() workspace.Workspace {
	if last := t.LastRole(); last.Valid() && t.ExecutionContract.PermitsRole(last) {
		return last
	}
	switch {
	case t.ExecutionContract.Permits(workspace.CapabilityMutate):
		return workspace.Build
	case t.ExecutionContract.Permits(workspace.CapabilityExecute):
		return workspace.Fuzz
	case t.ExecutionContract.Valid():
		return workspace.Ask
	}
	return t.LastRole()
}

// Todo returns the item with the given id.
func (t Task) FindTodo(id string) (Todo, bool) {
	for _, todo := range t.Todos {
		if todo.ID == id {
			return todo, true
		}
	}
	return Todo{}, false
}

// ActiveTodo returns the single active item, if any.
func (t Task) ActiveTodo() (Todo, bool) {
	for _, todo := range t.Todos {
		if todo.Status == TodoActive {
			return todo, true
		}
	}
	return Todo{}, false
}

// HasOpenTodos reports whether any todo is not DONE. It is display and resume
// context, never a completion precondition: a todo is a model proposal, so a
// stale item cannot keep an evidence-supported objective open.
func (t Task) HasOpenTodos() bool {
	for _, todo := range t.Todos {
		if todo.Status != TodoDone {
			return true
		}
	}
	return false
}

// transition moves the task to a new status, stamping UpdatedAt. It refuses any
// move the lifecycle does not permit, so an interruption can never silently
// become COMPLETED and a terminal task can never be re-opened in place.
func (t *Task) transition(to Status, at time.Time) error {
	if !canTransition(t.Status, to) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, t.Status, to)
	}
	t.Status = to
	if to != StatusNeedsReview && to != StatusBlockedEnvironment {
		// A conclusion is current state only at the boundary it explains.
		// Resuming, pausing, completing, or failing resolves or supersedes it;
		// keeping it would report a terminal outcome the lifecycle no longer
		// holds.
		t.Conclusion = nil
	}
	t.UpdatedAt = at
	return nil
}

// canTransition reports whether the lifecycle permits a move.
//
// Terminal states are absorbing: a completed or failed task is never re-opened.
// Continuing after completion means a *new* task, which is what keeps task
// identity honest across a resume.
func canTransition(from, to Status) bool {
	if from == to {
		return true
	}
	switch from {
	case StatusPending:
		return to == StatusRunning || to == StatusCancelled
	case StatusRunning:
		return to == StatusPaused || to == StatusNeedsReview ||
			to == StatusBlockedEnvironment || to == StatusCompleted ||
			to == StatusFailed || to == StatusCancelled
	case StatusPaused:
		return to == StatusRunning || to == StatusNeedsReview ||
			to == StatusBlockedEnvironment || to == StatusCancelled || to == StatusFailed
	case StatusNeedsReview:
		return to == StatusRunning || to == StatusPaused ||
			to == StatusBlockedEnvironment || to == StatusCancelled || to == StatusFailed
	case StatusBlockedEnvironment:
		return to == StatusRunning || to == StatusPaused ||
			to == StatusNeedsReview || to == StatusCancelled || to == StatusFailed
	default:
		// Terminal states absorb every transition.
		return false
	}
}

// Start moves a pending or paused task to RUNNING.
func (t *Task) Start(at time.Time) error { return t.transition(StatusRunning, at) }

// Pause records an interruption to a recoverable checkpoint.
//
// It is valid from RUNNING only: a task that already finished or failed is not
// paused, and a pending task has nothing to interrupt.
func (t *Task) Pause(at time.Time) error { return t.transition(StatusPaused, at) }

// Resume moves a paused task back to RUNNING, preserving its identity.
func (t *Task) Resume(at time.Time) error { return t.transition(StatusRunning, at) }

// NeedsReview records that a turn ended without enough evidence to claim
// completion. It is not a failure and not a completion.
func (t *Task) NeedsReview(at time.Time) error { return t.transition(StatusNeedsReview, at) }

// BlockedEnvironment records that the staged change and its task-specific
// check are complete, while a pre-existing environment defect blocks the full
// workspace verification. It stays resumable and is not a failed edit.
func (t *Task) BlockedEnvironment(at time.Time) error {
	return t.transition(StatusBlockedEnvironment, at)
}

// Complete marks the task finished. It is the only path to COMPLETED, and the
// caller is responsible for having actual completion evidence: an interruption
// must never reach this method.
//
// A completed task has no current review boundary. The historical reason is
// already recorded in the timeline, so keeping it on the task would make every
// later projection report resolved uncertainty as current.
func (t *Task) Complete(at time.Time) error {
	if err := t.transition(StatusCompleted, at); err != nil {
		return err
	}
	t.ReviewReason = ""
	t.ReviewIssues = nil
	t.ReviewProof = nil
	t.SourceHashes = nil
	t.SpecAdvisory = ""
	return nil
}

// ReviewWorkSummary explains what the last review's work proof established.
//
// It is derived from the recorded proof, never from the review prose, and it
// names the distinction the lifecycle status cannot: a review may carry a
// verified implementation even though no answer was published. An empty string
// means no work proof was recorded for that boundary.
func (t Task) ReviewWorkSummary() string {
	proof := t.ReviewProof
	if proof == nil {
		return ""
	}
	var summary string
	switch proof.Tier {
	case agent.ProofVisualVerified:
		summary = "visual work verified"
	case agent.ProofBehaviorVerified:
		summary = "verified work — a successful check followed the change"
	case agent.ProofImplemented:
		summary = "work implemented — no successful check followed it"
	case agent.ProofNone:
		return ""
	default:
		return ""
	}
	if proof.Answer == agent.AnswerRejected {
		summary += "; the answer was not published"
	}
	return summary
}

// Fail marks the task failed with an unrecoverable execution error.
func (t *Task) Fail(at time.Time) error { return t.transition(StatusFailed, at) }

// Cancel marks the task deliberately abandoned by the user.
func (t *Task) Cancel(at time.Time) error { return t.transition(StatusCancelled, at) }

// UndoWorkspace marks the task's workspace changes as reverted.
//
// This is not an execution lifecycle transition: recovery reverted a durable
// edit after the task had already settled, so the old lifecycle status is no
// longer true. It is deliberately allowed from any status except UNDONE, and
// it clears completion and review claims that the reverted workspace can no
// longer support. The historical reason remains in the timeline.
func (t *Task) UndoWorkspace(at time.Time) error {
	if t.Status == StatusUndone {
		return nil
	}
	t.Status = StatusUndone
	t.UpdatedAt = at
	t.Completion = nil
	t.ReviewReason = ""
	t.ReviewIssues = nil
	t.ReviewProof = nil
	t.SourceHashes = nil
	t.Conclusion = nil
	t.Handoff = nil
	t.SpecAdvisory = ""
	return nil
}

// AddTodo appends an item with a fresh id and returns the id.
func (t *Task) AddTodo(label string) (string, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return "", fmt.Errorf("%w: empty todo label", ErrInvalidTask)
	}
	id, err := newID()
	if err != nil {
		return "", err
	}
	t.Todos = append(t.Todos, Todo{ID: id, Label: label, Status: TodoTodo})
	return id, nil
}

// SetTodos replaces the guidance wholesale, assigning ids to any item that
// arrives without one. It is how a projection from the runtime's todo owner
// refreshes the task's snapshot without inventing a second mutation path.
//
// An item whose label already exists keeps its id, so a label-addressed
// checkpoint stays valid across repeated syncs.
func (t *Task) SetTodos(todos []Todo) error {
	byLabel := make(map[string]string, len(t.Todos))
	for _, existing := range t.Todos {
		byLabel[existing.Label] = existing.ID
	}
	out := make([]Todo, 0, len(todos))
	for _, todo := range todos {
		if strings.TrimSpace(todo.Label) == "" {
			continue
		}
		if strings.TrimSpace(todo.ID) == "" {
			if id, ok := byLabel[todo.Label]; ok {
				todo.ID = id
			} else {
				id, err := newID()
				if err != nil {
					return err
				}
				todo.ID = id
			}
		}
		if !todo.Status.Valid() {
			todo.Status = TodoTodo
		}
		out = append(out, todo)
	}
	t.Todos = out
	return nil
}

// SetTodoStatus updates one item, enforcing the single-active invariant.
//
// Marking an item ACTIVE demotes any other active item to TODO: two active
// items would read as "both are being done now", which is never true.
func (t *Task) SetTodoStatus(id string, status TodoStatus, evidence string) error {
	if !status.Valid() {
		return fmt.Errorf("%w: unknown todo status %q", ErrInvalidTask, status)
	}
	found := false
	for i := range t.Todos {
		if t.Todos[i].ID == id {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("%w: unknown todo %q", ErrInvalidTask, id)
	}
	for i := range t.Todos {
		if t.Todos[i].ID == id {
			continue
		}
		if status == TodoActive && t.Todos[i].Status == TodoActive {
			t.Todos[i].Status = TodoTodo
		}
	}
	for i := range t.Todos {
		if t.Todos[i].ID != id {
			continue
		}
		t.Todos[i].Status = status
		if evidence != "" {
			t.Todos[i].Evidence = evidence
		}
		if status != TodoDone {
			t.Todos[i].Evidence = ""
		}
	}
	return nil
}

// RemoveTodo drops an item. The runtime must not assume the original plan is
// permanently correct, so removing guidance that new evidence invalidated is a
// first-class operation.
func (t *Task) RemoveTodo(id string) bool {
	out := t.Todos[:0]
	removed := false
	for _, todo := range t.Todos {
		if todo.ID == id {
			removed = true
			continue
		}
		out = append(out, todo)
	}
	t.Todos = out
	return removed
}

// AddFinding records something learned that outlives the turn. The role is
// provenance for the timeline event; an invalid role records none rather than
// inventing one. The clock is supplied by the caller so the event is
// deterministic under an injected clock.
func (t *Task) AddFinding(role workspace.Workspace, text string, at time.Time) {
	if text = strings.TrimSpace(text); text != "" {
		t.Findings = append(t.Findings, text)
		event := TimelineEvent{
			At:      stamp(at),
			Kind:    TimelineFinding,
			Summary: text,
		}
		if role.Valid() {
			event.Role = role
		}
		t.AppendEvent(event)
	}
}

// newID mints a random identifier.
func newID() (string, error) {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("task: generate id: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}
