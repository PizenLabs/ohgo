package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/tui"
	"github.com/PizenLabs/ohgo/internal/vcs"
)

// stoppedTaskProcesses adapts the tools job table's stopped-job report to the
// task boundary vocabulary, so a detach records the commands and ports it
// terminated for the resumed session.
func stoppedTaskProcesses(toolSet []agent.Tool, taskID string) []task.StoppedProcess {
	stopped := tools.StopTaskProcessJobs(toolSet, taskID)
	if len(stopped) == 0 {
		return nil
	}
	out := make([]task.StoppedProcess, 0, len(stopped))
	for _, job := range stopped {
		out = append(out, task.StoppedProcess{JobID: job.JobID, Command: job.Command, Port: job.Port})
	}
	return out
}

// recordRuntimeCheckpoint persists the minimal durable runtime snapshot for
// one run: changed files, executed verification commands, active resource
// leases, and open proof gaps. It never records raw tool output, and a
// persistence failure is reported without changing the run verdict.
func recordRuntimeCheckpoint(controller *task.Controller, toolSet []agent.Tool, turns []agent.Turn, conclusion *agent.RunConclusion) {
	if controller == nil {
		return
	}
	facts := agent.SummarizeTurns(turns, conclusion)
	snapshot := task.RuntimeCheckpoint{
		ModifiedFiles:        facts.ModifiedFiles,
		VerificationCommands: facts.VerificationCommands,
		OpenGaps:             facts.Gaps.Entries,
	}
	for _, lease := range tools.ActiveLeases(toolSet) {
		snapshot.ActiveLeases = append(snapshot.ActiveLeases, task.RuntimeLease{
			ID:      lease.ID,
			Kind:    string(lease.Kind),
			Purpose: lease.Purpose,
			Port:    lease.Port,
			Fixed:   lease.Fixed,
			JobID:   lease.JobID,
		})
	}
	if err := controller.RecordRuntimeCheckpoint(snapshot); err != nil {
		fmt.Fprintf(os.Stderr, "ohgo: task runtime checkpoint: %v\n", err)
	}
}

// taskRuntimeRecorder keeps the latest run's turns for the task hooks that do
// not receive them, so a review or pause boundary can record the same minimal
// runtime snapshot as ObserveTurns.
type taskRuntimeRecorder struct {
	mu         sync.Mutex
	controller *task.Controller
	toolSet    []agent.Tool
	turns      []agent.Turn
}

func newTaskRuntimeRecorder(controller *task.Controller, toolSet []agent.Tool) *taskRuntimeRecorder {
	return &taskRuntimeRecorder{controller: controller, toolSet: toolSet}
}

func (r *taskRuntimeRecorder) observeTurns(turns []agent.Turn) {
	r.controller.ObserveTurns(turns)
	r.mu.Lock()
	r.turns = append([]agent.Turn(nil), turns...)
	r.mu.Unlock()
	recordRuntimeCheckpoint(r.controller, r.toolSet, turns, nil)
}

func (r *taskRuntimeRecorder) record(conclusion *agent.RunConclusion) {
	r.mu.Lock()
	turns := append([]agent.Turn(nil), r.turns...)
	r.mu.Unlock()
	recordRuntimeCheckpoint(r.controller, r.toolSet, turns, conclusion)
}

// installTaskContinuity wires the durable task continuity layer behind the
// TUI.
//
// The task artifact is project-local (.ohgo/task.md, .ohgo/progress.json, and
// .ohgo/tasks/ for detached work), so durable work survives session
// boundaries but never owns future intent: a new session starts with an empty
// session binding, and a new intent detaches the old task rather than being
// blocked by it. The controller is bookkeeping only — the loop still owns
// execution and the workspace still owns authority — so this wiring cannot
// grant a capability. role supplies the live execution role for role-scoped
// context; it is nil-safe and a nil source keeps the pre-Phase-1 BUILD default.
//
// It returns the controller so the caller can hook a compaction report into a
// checkpoint. A nil store or missing todo tool still installs a usable layer:
// the objective and lifecycle are recorded even when no todo list exists.
func installTaskContinuity(program *tui.Program, root string, toolSet []agent.Tool, role func() workspace.Workspace, holders ...*budget.Holder) *task.Controller {
	controller := task.NewController(task.NewStore(root), todoSource(toolSet))
	if reset := todoResetter(toolSet); reset != nil {
		controller.SetTodoResetter(reset)
	}
	controller.SetTaskBoundaryHook(func(taskID string) []task.StoppedProcess {
		return stoppedTaskProcesses(toolSet, taskID)
	})
	controller.SetRoleSource(role)
	// The artifact tool runs on the loop goroutine and the task layer has one
	// writer at a turn boundary. Buffer its records during the run and project
	// them through the ordinary task boundary instead of mutating task state
	// from inside a tool call.
	artifacts := attachArtifactSink(toolSet, controller)
	var holder *budget.Holder
	if len(holders) > 0 {
		holder = holders[0]
	}
	if holder != nil && holder.Get() != nil {
		controller.SetBudgetLimits(holder.Get().Limits())
	}
	recorder := newTaskRuntimeRecorder(controller, toolSet)
	hooks := tui.TaskHooks{
		// A conversation is not task work: no lifecycle, no checkpoint, no
		// resumable entry. The predicate is the control plane's, not a second
		// copy of the text heuristics.
		Ephemeral: func(intent contract.IntentContract, authority string, facts cognition.RepositoryFacts) bool {
			return cognition.ConversationalIntent(intent, authority, facts)
		},
		Begin: func(intent contract.IntentContract, snapshot *agent.TargetSnapshot) tui.TaskProjection {
			recorded, err := controller.Begin(intent, snapshot)
			return taskProjection(recorded, err)
		},
		Current: func() (tui.TaskResume, bool) {
			current, ok := controller.Current()
			if !ok {
				return tui.TaskResume{}, false
			}
			resume := taskResume(current)
			if conflict, ok := controller.VerificationConflict(); ok {
				resume.VerificationConflict = conflict.Claim
			}
			return resume, true
		},
		Sync: func() tui.TaskProjection {
			recorded, err := controller.Sync()
			recorder.record(nil)
			return taskProjection(recorded, err)
		},
		Pause: func(reason string) tui.TaskProjection {
			recorded, err := controller.Pause(reason)
			recorder.record(nil)
			return taskProjection(recorded, err)
		},
		NeedsReview: func(reason string, issues []contract.GroundingIssue) tui.TaskProjection {
			recorded, err := controller.NeedsReview(reason, issues...)
			recorder.record(nil)
			return taskProjection(recorded, err)
		},
		NeedsReviewWithProof: func(reason string, issues []contract.GroundingIssue, proof agent.Proof) tui.TaskProjection {
			recorded, err := controller.ReviewWithProof(reason, proof, issues...)
			recorder.record(nil)
			return taskProjection(recorded, err)
		},
		ReviewUnresolved: func(reason string, issues []contract.GroundingIssue, conclusion agent.RunConclusion) tui.TaskProjection {
			recorded, err := controller.ReviewUnresolved(reason, conclusion, issues...)
			recorder.record(&conclusion)
			return taskProjection(recorded, err)
		},
		RecordVerificationConflict: func(claim string) tui.TaskProjection {
			recorded, err := controller.RecordVerificationConflict(claim)
			return taskProjection(recorded, err)
		},
		RecordRework: func(claim string) tui.TaskProjection {
			recorded, err := controller.RecordRework(claim)
			return taskProjection(recorded, err)
		},
		ReopenPlan: func() tui.TaskProjection {
			recorded, err := controller.ReopenPlanForEdit()
			return taskProjection(recorded, err)
		},
		Complete: func() tui.TaskProjection {
			recorded, err := controller.Complete()
			return taskProjection(recorded, err)
		},
		CompleteWithEvidence: func(evidence tui.CompletionEvidence) tui.TaskProjection {
			recorded, err := controller.CompleteWithEvidence(task.CompletionEvidence{
				Complete:               evidence.Complete,
				Reason:                 evidence.Reason,
				Answered:               evidence.Answered,
				VerificationLimitation: evidence.VerificationLimitation,
			})
			return taskProjection(recorded, err)
		},
		Fail: func(reason string) tui.TaskProjection {
			recorded, err := controller.Fail(reason)
			return taskProjection(recorded, err)
		},
		Cancel: func(reason string) tui.TaskProjection {
			recorded, err := controller.Cancel(reason)
			return taskProjection(recorded, err)
		},
		AcceptReview: func(reason string) tui.TaskProjection {
			recorded, err := controller.Cancel(reason)
			return taskProjection(recorded, err)
		},
		Detach: func() tui.TaskProjection {
			detached, _, err := controller.Detach()
			if err != nil {
				return tui.TaskProjection{Err: err.Error()}
			}
			// A terminal task is archived, not resumable, but it is still a
			// real detachment the transcript must show. Only an empty ID means
			// there was no active task.
			if detached.ID == "" {
				return tui.TaskProjection{}
			}
			return taskProjection(detached, nil)
		},
		ListResumable: func() []tui.TaskResume {
			tasks, err := controller.ListResumable()
			if err != nil {
				return nil
			}
			out := make([]tui.TaskResume, 0, len(tasks))
			for _, t := range tasks {
				out = append(out, taskResume(t))
			}
			return out
		},
		ListArchived: func() []tui.TaskResume {
			tasks, err := controller.ArchivedTasks()
			if err != nil {
				return nil
			}
			out := make([]tui.TaskResume, 0, len(tasks))
			for _, t := range tasks {
				out = append(out, taskResume(t))
			}
			return out
		},
		ResumeTask: func(id string) tui.TaskProjection {
			recorded, err := controller.ResumeTask(id)
			if err != nil {
				return taskProjection(recorded, err)
			}
			// An archived task can carry an approved-but-unresolved transition.
			// The restored workspace is available at this boundary too, so
			// resolve it before the next turn instead of letting Begin guess.
			recorded, notice := reconcileHandoff(controller, recorded, role)
			if notice != "" {
				program.PublishNotice(notice)
			}
			return taskProjection(recorded, nil)
		},
		CancelResumable: func(id string) tui.TaskProjection {
			recorded, err := controller.CancelResumable(id, "cancelled by user")
			return taskProjection(recorded, err)
		},
		MarkUndone: func(id, reason string) tui.TaskProjection {
			recorded, err := controller.MarkUndone(id, reason)
			return taskProjection(recorded, err)
		},
		PruneArchived: controller.PruneArchived,
		PreviewHandoff: func(target workspace.Workspace) (tui.HandoffView, error) {
			recorded, err := controller.PreviewHandoff(task.HandoffInput{To: target})
			return handoffView(recorded), err
		},
		ProposeHandoff: func(target workspace.Workspace, reason, summary, workspaceState, approvedObjective string) (tui.HandoffView, error) {
			recorded, err := controller.ProposeHandoff(task.HandoffInput{
				To:                target,
				Reason:            reason,
				Summary:           summary,
				Workspace:         workspaceState,
				ApprovedObjective: approvedObjective,
			})
			return handoffView(recorded), err
		},
		ApproveHandoff: func(id string) (tui.HandoffView, error) {
			recorded, err := controller.ApproveHandoff(id)
			return handoffView(recorded), err
		},
		FailHandoff: func(id, reason string) error {
			_, err := controller.FailHandoff(id, reason)
			return err
		},
		Context:          controller.Context,
		ObserveTurns:     recorder.observeTurns,
		ObserveJournal:   controller.ObserveJournal,
		RecordArtifacts:  artifacts.drain,
		HasCurrentChange: controller.HasCurrentChange,
		Evidence:         controller.Evidence,
		RecordProjection: controller.RecordProjection,
		LastProjection:   controller.LastProjection,
		ProjectionReview: func() string {
			report, ok := controller.LastProjection()
			if !ok {
				return ""
			}
			return report.EvidenceReview()
		},
		ProjectionProvenance: func() agent.EvidenceProvenance {
			report, ok := controller.LastProjection()
			if !ok {
				return agent.EvidenceProvenance{}
			}
			return report.Provenance
		},
		Audit: controller.Audit,
		Timeline: func(limit int) []tui.TimelineView {
			current, ok := controller.Current()
			if !ok {
				return nil
			}
			views := timelineViews(current.Timeline, limit)
			if dropped := current.TimelineDropped(); dropped > 0 {
				views = append([]tui.TimelineView{{
					Kind:    "timeline",
					Summary: fmt.Sprintf("%d older event(s) elided by the timeline bound", dropped),
				}}, views...)
			}
			return views
		},
		Lineage: func(id string) (tui.LineageView, []tui.LineageView, bool) {
			if _, ok := controller.Current(); !ok {
				return tui.LineageView{}, nil, false
			}
			if strings.TrimSpace(id) == "" {
				entries := controller.Lineage()
				if len(entries) > 40 {
					views := lineageViews(entries[:40])
					views = append(views, tui.LineageView{
						Kind: "lineage",
						ID:   "…",
						Text: fmt.Sprintf("%d more records; use /task lineage <id>", len(entries)-40),
					})
					return tui.LineageView{}, views, true
				}
				return tui.LineageView{}, lineageViews(entries), len(entries) > 0
			}
			focus, related, found := controller.TraceLineage(id)
			if !found {
				// A prefix or statement fragment is a convenience, not a
				// second index: resolve it against the same derived lineage.
				for _, entry := range controller.Lineage() {
					if strings.HasPrefix(strings.ToLower(entry.ID), strings.ToLower(id)) ||
						strings.Contains(strings.ToLower(entry.Text), strings.ToLower(id)) {
						focus, related, found = controller.TraceLineage(entry.ID)
						break
					}
				}
			}
			return lineageView(focus), lineageViews(related), found
		},
	}
	if holder != nil {
		// The TUI grants a fresh run budget at each turn boundary through the
		// controller, then records what the tree consumed. The holder is the
		// same instance every spawner reads, so descendants cannot obtain a
		// separate grant.
		hooks.RunBudget = func() *budget.Budget {
			grant := controller.RunBudget()
			holder.Set(grant)
			return grant
		}
		hooks.RecordBudget = controller.RecordBudget
	}
	program.SetTaskHooks(hooks)

	// A checkpoint left in the live slot belongs to the process that wrote it.
	// On startup it becomes resumable history, not the new session's active
	// task. The controller owns that transition so Current remains empty until
	// an incoming intent matches or the user explicitly resumes a task.
	_, found, err := controller.Restore()
	switch {
	case err != nil:
		fmt.Fprintf(os.Stderr, "ohgo: task continuity unavailable: %v\n", err)
	case found:
		if _, _, detachErr := controller.Detach(); detachErr != nil {
			fmt.Fprintf(os.Stderr, "ohgo: could not detach recovered task: %v\n", detachErr)
		}
	}
	if resumable, listErr := controller.ListResumable(); listErr == nil && len(resumable) > 0 {
		program.PublishNotice(resumableTasksNotice(len(resumable)))
	}
	if problems := controller.ArchiveProblems(); len(problems) > 0 {
		program.PublishNotice(fmt.Sprintf(
			"%d detached task file(s) could not be read (see /task list)", len(problems)))
	}
	return controller
}

// resumableTasksNotice reports the actual number of durable tasks, not a
// hardcoded singleton. The count is user-facing state and must match
// /task list.
func resumableTasksNotice(count int) string {
	prefix := "No active task. "
	if count == 1 {
		return prefix + "1 resumable task available. Use /task list to inspect.\nUse /new to start a completely new task."
	}
	return fmt.Sprintf("%s%d resumable tasks available. Use /task list to inspect.\nUse /new to start a completely new task.", prefix, count)
}

// artifactBuffer captures artifacts recorded by the artifact tool during a
// run. The tool executes on the loop goroutine; the task layer is written at
// the turn boundary, so the sink only appends here and drain performs the
// durable projection once.
type artifactBuffer struct {
	mu         sync.Mutex
	controller *task.Controller
	pending    []workspace.Artifact
}

func (b *artifactBuffer) record(artifact workspace.Artifact) error {
	b.mu.Lock()
	b.pending = append(b.pending, artifact)
	b.mu.Unlock()
	return nil
}

// drain projects every buffered artifact into the task, preserving the first
// failure without dropping the rest of the batch.
func (b *artifactBuffer) drain() error {
	b.mu.Lock()
	batch := b.pending
	b.pending = nil
	b.mu.Unlock()
	if b.controller == nil {
		return nil
	}
	var first error
	for _, artifact := range batch {
		if err := b.controller.RecordArtifact(artifact); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// attachArtifactSink installs the task projection on the existing artifact
// tool. The session sink stays authoritative; this is an additive observer.
func attachArtifactSink(toolSet []agent.Tool, controller *task.Controller) *artifactBuffer {
	buffer := &artifactBuffer{controller: controller}
	for _, tool := range toolSet {
		artifact, ok := tool.(*tools.ArtifactTool)
		if !ok {
			continue
		}
		artifact.AddSink(buffer.record)
	}
	return buffer
}

// reconcileHandoff resolves an approved transition against the restored
// workspace. The controller owns the decision; this function only supplies the
// live authority and projects the truthful notice.
func reconcileHandoff(controller *task.Controller, current task.Task, role func() workspace.Workspace) (task.Task, string) {
	if current.Handoff == nil || current.Handoff.Status != task.HandoffApproved {
		return current, ""
	}
	live := workspace.Workspace("")
	if role != nil {
		live = role()
	}
	recovery, err := controller.ReconcileRecoveredHandoff(live)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ohgo: task handoff recovery: %v\n", err)
	}
	if updated, ok := controller.Current(); ok {
		current = updated
	}
	return current, recovery.Notice
}

// taskResume converts a durable task into the TUI's resume contract.
//
// Role is the task's explicit last role, with a role-context fallback for a
// checkpoint written before the field existed. It is continuity metadata for
// the turn gate, never an authority grant.
func taskResume(recorded task.Task) tui.TaskResume {
	resume := tui.TaskResume{
		ID:           recorded.ID,
		Status:       string(recorded.Status),
		Objective:    recorded.Objective,
		SpecAdvisory: recorded.SpecAdvisory,
		ReviewReason: recorded.ReviewReason,
		WorkSummary:  recorded.ReviewWorkSummary(),
		Role:         string(recorded.LastRole()),
	}
	if recorded.Conclusion != nil {
		conclusion := *recorded.Conclusion
		resume.Conclusion = &conclusion
	}
	resume.ObjectiveState = string(recorded.ObjectiveState())
	resume.CompletionSummary = recorded.CompletionSummary()
	resume.Warning = recorded.ContextWarning
	if !recorded.Recovery.Empty() {
		resume.RecoveryState = string(recorded.Recovery.State)
		resume.RecoveryDetail = recorded.Recovery.Detail
	}
	if recorded.Handoff != nil {
		resume.HandoffStatus = string(recorded.Handoff.Status)
		resume.HandoffTo = recorded.Handoff.To.String()
		resume.HandoffBy = recorded.Handoff.ApprovedBy
		resume.HandoffConsumed = recorded.Handoff.Consumed
		resume.HandoffApprovedObjective = recorded.Handoff.ApprovedObjective
	}
	if recorded.Plan != nil {
		resume.PlanStatus = string(recorded.Plan.Status)
		resume.PlanGoal = recorded.Plan.Goal
		for _, file := range recorded.Plan.FileMap {
			if path := strings.TrimSpace(file.Path); path != "" {
				resume.PlanFiles = append(resume.PlanFiles, path)
			}
		}
		resume.PlanVerification = append(resume.PlanVerification, recorded.Plan.VerificationContract...)
	}
	if recorded.Contract != nil {
		resume.Contract = *recorded.Contract
		resume.HasContract = true
	}
	if conflict, ok := recorded.VerificationConflict(); ok {
		resume.VerificationConflict = conflict.Claim
	}
	resume.Snapshot = recorded.Snapshot
	return resume
}

// handoffView converts a durable handoff into the TUI projection.
//
// The projection carries counts and labels, never record text: the UI can show
// what will be carried without becoming a second copy of the task context.
func handoffView(recorded task.Handoff) tui.HandoffView {
	carried := recorded.Carried()
	return tui.HandoffView{
		ID:          recorded.ID,
		From:        recorded.From.Label(),
		To:          recorded.To.Label(),
		Status:      string(recorded.Status),
		Objective:   recorded.Objective,
		Reason:      recorded.Reason,
		Summary:     recorded.Summary,
		Workspace:   recorded.Workspace,
		Facts:       carried.Facts,
		Hypotheses:  carried.Hypotheses,
		Questions:   carried.Questions,
		Evidence:    carried.Evidence,
		Artifacts:   carried.Artifacts,
		Constraints: carried.Constraints,
	}
}

// taskProjection converts a domain task into the TUI projection.
func taskProjection(recorded task.Task, err error) tui.TaskProjection {
	projection := tui.TaskProjection{
		ID:             recorded.ID,
		Status:         string(recorded.Status),
		Objective:      recorded.Objective,
		SpecAdvisory:   recorded.SpecAdvisory,
		ReviewReason:   recorded.ReviewReason,
		ReviewIssues:   recorded.ReviewIssues,
		ObjectiveState: string(recorded.ObjectiveState()),
		Recovery:       recoveryLabel(recorded),
		Warning:        recorded.ContextWarning,
		TokensIn:       recorded.Usage.Input,
		TokensOut:      recorded.Usage.Output,
	}
	if recorded.Conclusion != nil {
		conclusion := *recorded.Conclusion
		projection.Conclusion = &conclusion
	}
	for _, item := range task.Items(recorded) {
		projection.Items = append(projection.Items, tui.TaskItem{
			State: string(item.State),
			Label: item.Label,
		})
	}
	if err != nil {
		projection.Err = err.Error()
	}
	return projection
}

// recoveryLabel reports a non-intact recovery, or "" when the checkpoint was
// intact. An intact recovery is not repeated in every task block.
func recoveryLabel(recorded task.Task) string {
	if recorded.Recovery.Empty() || recorded.Recovery.State == task.RecoveryIntact {
		return ""
	}
	return recorded.Recovery.Label()
}

// timelineViews converts durable events into the TUI's read-only projection.
func timelineViews(events []task.TimelineEvent, limit int) []tui.TimelineView {
	if len(events) == 0 {
		return nil
	}
	if limit <= 0 || limit > len(events) {
		limit = len(events)
	}
	events = events[len(events)-limit:]
	out := make([]tui.TimelineView, 0, len(events))
	for _, event := range events {
		view := tui.TimelineView{
			Seq:     event.Seq,
			At:      event.At,
			Kind:    event.Kind.String(),
			Status:  event.Status,
			Summary: event.Summary,
			Refs:    append([]string(nil), event.Refs...),
		}
		if event.Role.Valid() {
			view.Role = event.Role.Label()
		}
		out = append(out, view)
	}
	return out
}

// lineageView converts one derived lineage entry into the TUI projection.
func lineageView(entry task.LineageEntry) tui.LineageView {
	view := tui.LineageView{
		Kind:           entry.Kind,
		ID:             entry.ID,
		Stage:          string(entry.Stage),
		Status:         entry.Status,
		Text:           entry.Text,
		Note:           entry.Note,
		Artifact:       entry.Artifact,
		EvidenceIDs:    append([]string(nil), entry.EvidenceIDs...),
		Contradictions: append([]string(nil), entry.Contradicts...),
		Missing:        append([]string(nil), entry.Missing...),
	}
	if entry.Role.Valid() {
		view.Role = entry.Role.Label()
	}
	return view
}

// lineageViews converts a bounded set of lineage entries.
func lineageViews(entries []task.LineageEntry) []tui.LineageView {
	out := make([]tui.LineageView, 0, len(entries))
	for _, entry := range entries {
		out = append(out, lineageView(entry))
	}
	return out
}

// structuralResolver returns the existing symbol index through the symbols
// tool, or nil when the tool set has no structural tool.
//
// It is the same instance the model queries, so semantic completion never
// builds a second repository index.
func structuralResolver(toolSet []agent.Tool) agent.StructuralResolver {
	for _, tool := range toolSet {
		if symbols, ok := tool.(*tools.SymbolsTool); ok {
			return symbols
		}
	}
	return nil
}

// todoSource finds the session's todo tool and returns its snapshot.
//
// The todo tool stays the single owner of todo mutation; the task layer records
// a durable snapshot rather than introducing a second writer. No todo tool
// means no snapshot, which the controller handles.
func todoSource(toolSet []agent.Tool) task.Source {
	todo := todoOwner(toolSet)
	if todo == nil {
		return nil
	}
	return func() []task.Todo { return todoSnapshot(todo) }
}

// todoOwner finds the session's single todo tool.
func todoOwner(toolSet []agent.Tool) *tools.TodoTool {
	for _, tool := range toolSet {
		if todo, ok := tool.(*tools.TodoTool); ok {
			return todo
		}
	}
	return nil
}

// todoResetter returns the new-task boundary reset for the session plan.
//
// The controller invokes it only when it creates a new task. A resumed task
// keeps its durable todo snapshot, and the previous task already archived its
// own list before the reset runs.
func todoResetter(toolSet []agent.Tool) func() {
	todo := todoOwner(toolSet)
	if todo == nil {
		return nil
	}
	return todo.Reset
}

// todoSnapshot projects the tool list into the task's todo vocabulary.
//
// A completed item carries the tool's report as evidence, tagged as a model
// claim rather than independent verification: the todo tool records what the
// model asserted, and the architecture must not present that as proof.
func todoSnapshot(todo *tools.TodoTool) []task.Todo {
	list := todo.Snapshot()
	var out []task.Todo
	for _, phase := range list.Phases {
		for _, item := range phase.Tasks {
			status := task.TodoTodo
			switch item.Status {
			case tools.TaskCompleted, tools.TaskAbandoned:
				status = task.TodoDone
			case tools.TaskInProgress:
				status = task.TodoActive
			}
			entry := task.Todo{Label: item.Content, Status: status}
			if status == task.TodoDone {
				entry.Evidence = "model claim (" + string(item.Status) + ")"
			}
			out = append(out, entry)
		}
	}
	return out
}

// configureTaskPlanSources installs the host-owned model and git HEAD readers
// used by plan recording and stale detection. Both are read-only metadata;
// nil callbacks leave the respective feature disabled.
func configureTaskPlanSources(controller *task.Controller, root string, model func() string) {
	if controller == nil {
		return
	}
	if model != nil {
		controller.SetModelSource(model)
	}
	controller.SetBaseCommitSource(func() string { return currentHeadCommit(root) })
}

// currentHeadCommit returns the repository HEAD commit, or "" outside a git
// repository or on an unborn branch.
func currentHeadCommit(root string) string {
	repo, err := vcs.Discover(root)
	if err != nil || repo == nil {
		return ""
	}
	sha, err := repo.HeadSHA(context.Background())
	if err != nil {
		return ""
	}
	return sha
}

// headlessTaskHost wires the same durable task controller behind the plain
// REPL and one-shot entrypoints that the TUI uses. The UI is only a
// presentation layer: beginning a task, folding observations, and recording
// the terminal lifecycle all go through task.Controller.
type headlessTaskHost struct {
	controller *task.Controller
	artifacts  *artifactBuffer
	toolSet    []agent.Tool
}

// newHeadlessTaskHost creates the headless task boundary. An empty root has no
// project-local store to own, so the caller keeps the stateless path.
func newHeadlessTaskHost(root string, toolSet []agent.Tool, role func() workspace.Workspace) *headlessTaskHost {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	controller := task.NewController(task.NewStore(root), todoSource(toolSet))
	if reset := todoResetter(toolSet); reset != nil {
		controller.SetTodoResetter(reset)
	}
	controller.SetTaskBoundaryHook(func(taskID string) []task.StoppedProcess {
		return stoppedTaskProcesses(toolSet, taskID)
	})
	if role != nil {
		controller.SetRoleSource(role)
	}
	configureTaskPlanSources(controller, root, nil)
	// A checkpoint in the live slot belongs to a prior process. Startup makes
	// it resumable history so a fresh invocation never inherits an old task's
	// review, environment blocker, or objective binding.
	if _, found, err := controller.Restore(); err == nil && found {
		if _, _, detachErr := controller.Detach(); detachErr != nil {
			fmt.Fprintf(os.Stderr, "ohgo: could not detach recovered task: %v\n", detachErr)
		}
	}
	return &headlessTaskHost{
		controller: controller,
		artifacts:  attachArtifactSink(toolSet, controller),
		toolSet:    toolSet,
	}
}

// begin attaches the turn to the canonical task state. A different objective
// is a new task boundary: the previous task is archived as resumable before the
// new one starts, matching the TUI's new-intent boundary.
func (h *headlessTaskHost) begin(intent contract.IntentContract, snapshot *agent.TargetSnapshot) bool {
	if h == nil || h.controller == nil {
		return false
	}
	if current, ok := h.controller.Current(); ok && current.ID != "" {
		objective := current.Objective
		if current.Contract != nil && strings.TrimSpace(current.Contract.Objective) != "" {
			objective = current.Contract.Objective
		}
		if strings.TrimSpace(objective) != strings.TrimSpace(intent.Objective) || current.Status.IsTerminal() {
			if _, _, err := h.controller.Detach(); err != nil {
				fmt.Fprintf(os.Stderr, "ohgo: task detach: %v\n", err)
				return false
			}
		}
	}
	if _, err := h.controller.Begin(intent, snapshot); err != nil {
		// A process race can leave a conflicting checkpoint; park it once and
		// retry so the current turn still records its own task.
		if _, _, detachErr := h.controller.Detach(); detachErr == nil {
			if _, retryErr := h.controller.Begin(intent, snapshot); retryErr == nil {
				return true
			} else {
				err = retryErr
			}
		}
		fmt.Fprintf(os.Stderr, "ohgo: task state: %v\n", err)
		return false
	}
	return true
}

func (h *headlessTaskHost) evidence() *cognition.EvidenceState {
	if h == nil || h.controller == nil {
		return nil
	}
	return h.controller.Evidence()
}

// taskID reports the current durable task identity, or "" for an unattached
// run. It is the loop's task-id source for scoping detached tool work.
func (h *headlessTaskHost) taskID() string {
	if h == nil || h.controller == nil {
		return ""
	}
	if current, ok := h.controller.Current(); ok {
		return current.ID
	}
	return ""
}

// detach archives the current task at an explicit session boundary (/new).
// A non-terminal task stays resumable; a terminal task moves to history.
func (h *headlessTaskHost) detach() error {
	if h == nil || h.controller == nil {
		return nil
	}
	_, _, err := h.controller.Detach()
	return err
}

// report renders the current durable task for the plain REPL's /task command.
func (h *headlessTaskHost) report() string {
	if h == nil || h.controller == nil {
		return "task continuity is unavailable"
	}
	current, ok := h.controller.Current()
	if !ok || current.ID == "" {
		return "no active task"
	}
	line := fmt.Sprintf("%s · %s · %s", current.Status, current.ObjectiveState(), current.Objective)
	if current.ReviewReason != "" {
		line += " · " + current.ReviewReason
	}
	return line
}

func (h *headlessTaskHost) context() []string {
	if h == nil || h.controller == nil {
		return nil
	}
	return h.controller.Context()
}

// compactionProjection builds the authoritative /compact projection from the
// same durable task state the TUI uses. Without it, the plain REPL would fall
// back to a model summary even while a durable checkpoint exists.
func (h *headlessTaskHost) compactionProjection(authority string) (agent.ContextProjection, bool) {
	if h == nil || h.controller == nil {
		return agent.ContextProjection{}, false
	}
	current, ok := h.controller.Current()
	if !ok || current.ID == "" {
		return agent.ContextProjection{}, false
	}
	blocks := h.controller.Context()
	if len(blocks) == 0 {
		return agent.ContextProjection{}, false
	}
	var evidence *cognition.EvidenceState
	if source := h.controller.Evidence(); source != nil {
		evidence = source.Clone()
	}
	intent := contract.IntentContract{
		Objective: current.Objective,
		Kind:      contract.ObjectiveInformational,
	}
	if current.Contract != nil && strings.TrimSpace(current.Contract.Objective) != "" {
		intent = *current.Contract
	}
	if strings.TrimSpace(authority) == "" {
		authority = string(current.LastRole())
	}
	return cognition.TaskCompactionProjection(
		intent,
		current.Objective,
		string(current.ObjectiveState()),
		authority,
		blocks,
		evidence,
	)
}

// sync checkpoints the current task after a context transition without
// changing its status, matching the full-screen host's post-compaction sync.
func (h *headlessTaskHost) sync() {
	if h == nil || h.controller == nil {
		return
	}
	if _, err := h.controller.Sync(); err != nil {
		fmt.Fprintf(os.Stderr, "ohgo: task state: %v\n", err)
	}
}

// finish folds the completed run into the same durable task lifecycle the TUI
// uses. It never changes the run verdict; a persistence failure is reported so
// the task cannot silently claim a state it did not record.
func (h *headlessTaskHost) finish(outcome runOutcome, turns []agent.Turn, mutations agent.MutationProvenance) {
	if h == nil || h.controller == nil {
		return
	}
	if current, ok := h.controller.Current(); !ok || current.ID == "" {
		return
	}
	h.controller.ObserveTurns(turns)
	if mutations.Captured {
		position := agent.MutationTurnPosition(turns, mutations.Turn)
		if mutations.HasOutcomeIndex {
			position = mutations.OutcomeIndex + 1
		}
		h.controller.ObserveJournal(mutations, position)
	}
	if h.artifacts != nil {
		if err := h.artifacts.drain(); err != nil {
			fmt.Fprintf(os.Stderr, "ohgo: task artifact: %v\n", err)
		}
	}
	recordRuntimeCheckpoint(h.controller, h.toolSet, turns, outcome.Conclusion)
	var err error
	switch outcome.State {
	case runCompleted:
		answered := len(turns) > 0 && strings.TrimSpace(turns[len(turns)-1].AnswerText()) != ""
		_, err = h.controller.CompleteWithEvidence(task.CompletionEvidence{
			Complete:               true,
			Answered:               answered,
			VerificationLimitation: strings.TrimSpace(outcome.Reason),
		})
	case runNeedsReview, runBlockedEnvironment:
		if outcome.Conclusion != nil {
			agent.AttachGaps(outcome.Conclusion, turns)
			_, err = h.controller.ReviewUnresolved(outcome.Reason, *outcome.Conclusion)
		} else {
			_, err = h.controller.NeedsReview(outcome.Reason)
		}
	case runPaused, runCancelled, runFailedInfrastructure:
		// Cancellation and infrastructure failure are interruptions, not
		// failed work. Pause preserves the checkpoint and authority for resume.
		_, err = h.controller.Pause(outcome.Reason)
	case runFailed:
		_, err = h.controller.Fail(outcome.Reason)
	default:
		_, err = h.controller.Sync()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "ohgo: task state: %v\n", err)
	}
}
