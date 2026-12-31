package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/recovery"
)

// Recoverer is the host's workspace recovery authority.
//
// It is deliberately three narrow methods over one session identity. The
// program never receives a store, a checkpoint id, or a path list to apply:
// undo/redo select their own target from the session's recorded timeline, and
// the journal is only ever handed to the loop, never to a tool.
type Recoverer interface {
	// Journal returns the edit checkpoint seam for a session. Nil means the
	// host could not bind one, in which case the loop is left without a
	// journal and mutating turns are refused by the host's own policy.
	Journal(sessionID int64) agent.EditJournal
	// Undo restores the workspace to the state before the applied edit.
	Undo(ctx context.Context, sessionID int64) recovery.Result
	// Redo restores the workspace to the next undone edit's after-state.
	Redo(ctx context.Context, sessionID int64) recovery.Result
	// Inspection reports a leftover interrupted operation, if any.
	Inspection(ctx context.Context, sessionID int64) string
}

// SnapshotRecoverer is the optional host capability behind /restore.
//
// It is separate from Recoverer so older recovery doubles keep compiling, but
// it carries the same human-only authority: listing and restoring mutation
// snapshots is reachable only from an explicit slash command, never a tool.
type SnapshotRecoverer interface {
	// Snapshots lists the session's automatic mutation-failure snapshots.
	Snapshots(sessionID int64) ([]recovery.MutationSnapshot, error)
	// RestoreSnapshot overwrites the workspace with one verified snapshot.
	RestoreSnapshot(ctx context.Context, sessionID int64, snapshotID string) recovery.Result
}

// recoveryFilesShown bounds the file list in a transcript notice.
const recoveryFilesShown = 12

// recoverWorkspace runs one explicit recovery command.
//
// It refuses while a turn is running: the running turn may be mid-mutation, and
// restoring underneath it would both corrupt the workspace and make the
// checkpoint's expected state meaningless. Recovery is a human command, so it
// is also never scheduled by the loop or by a tool.
func (p *Program) recoverWorkspace(op recovery.Op) {
	if p.recovery == nil {
		p.state.Apply(Notice{Text: "workspace recovery is unavailable in this session"})
		return
	}
	if p.state.Status.Busy {
		p.state.Apply(Notice{Text: fmt.Sprintf(
			"wait for the turn to finish before running /%s", op)})
		return
	}
	p.mu.Lock()
	var sessionID int64
	if p.session != nil {
		sessionID = p.session.ID
	}
	p.mu.Unlock()
	if sessionID == 0 {
		p.state.Apply(Notice{Text: fmt.Sprintf(
			"/%s needs a saved session; there is no edit timeline to move through", op)})
		return
	}

	ctx := context.Background()
	var result recovery.Result
	switch op {
	case recovery.OpUndo:
		result = p.recovery.Undo(ctx, sessionID)
	case recovery.OpRedo:
		result = p.recovery.Redo(ctx, sessionID)
	default:
		p.state.Apply(Notice{Text: "unknown recovery operation"})
		return
	}
	notice := FormatRecoveryResult(result)
	if result.Verified() {
		// Undo/redo changes the workspace state that produced any previous
		// incomplete write; do not carry the argument cap into a fresh state.
		if p.loop != nil {
			p.loop.ResetToolArgumentGuard()
		}
		if result.Op == recovery.OpUndo && result.TaskID != "" {
			notice += p.markUndoneTask(result.TaskID)
		}
	}
	p.state.Apply(Notice{Text: notice})
}

// restoreCommand is the human-only /restore flow.
//
// /restore list prints the session's mutation-failure snapshots; /restore
// <id> or a bare /restore opens a picker and then a confirmation prompt. No
// path reaches RestoreSnapshot without the second explicit selection, and the
// command refuses while a turn is running so it cannot overwrite a live edit.
func (p *Program) restoreCommand(args []string) {
	if p.recovery == nil {
		p.state.Apply(Notice{Text: "workspace recovery is unavailable in this session"})
		return
	}
	snapshotter, ok := p.recovery.(SnapshotRecoverer)
	if !ok {
		p.state.Apply(Notice{Text: "snapshot restore is unavailable in this session"})
		return
	}
	if p.state.Status.Busy {
		p.state.Apply(Notice{Text: "wait for the turn to finish before running /restore"})
		return
	}
	sessionID, notice := p.recoverySessionID()
	if notice != "" {
		p.state.Apply(Notice{Text: notice})
		return
	}
	snapshots, err := snapshotter.Snapshots(sessionID)
	if err != nil {
		p.state.Apply(Notice{Text: "restore unavailable: " + err.Error()})
		return
	}
	if len(snapshots) == 0 {
		p.state.Apply(Notice{Text: "no mutation-failure snapshots for this session"})
		return
	}
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "list":
			p.state.Apply(Notice{Text: FormatSnapshotList(snapshots)})
			return
		}
		snap, errText := MatchSnapshot(snapshots, args[0])
		if errText != "" {
			p.state.Apply(Notice{Text: errText})
			return
		}
		p.openRestoreConfirm(snap.ID, SnapshotDetail(snap))
		return
	}
	items := make([]PickerItem, 0, len(snapshots))
	for i := len(snapshots) - 1; i >= 0; i-- {
		snap := snapshots[i]
		items = append(items, PickerItem{
			Title:  snap.ID,
			Detail: SnapshotDetail(snap),
			Value:  snap.ID,
		})
	}
	p.state.Apply(PickerOpened{
		Kind:  PickerSnapshots,
		Title: "restore mutation-failure snapshot",
		Items: items,
	})
}

// openRestoreConfirm shows the destructive-action confirmation. Cancel is the
// first row and the default cursor, so Enter without navigation is safe.
func (p *Program) openRestoreConfirm(snapshotID, detail string) {
	if snapshotID == "" {
		p.state.Apply(Notice{Text: "no snapshot selected"})
		return
	}
	p.state.Apply(PickerOpened{
		Kind:  PickerRestoreConfirm,
		Title: "confirm workspace restore",
		Items: []PickerItem{
			{
				Title:  "Cancel",
				Detail: "leave the workspace unchanged",
				Value:  restoreConfirmCancel,
			},
			{
				Title:  "Restore " + snapshotID,
				Detail: detail + " — current files will be overwritten; a pre-restore backup is kept",
				Value:  snapshotID,
			},
		},
	})
}

// restoreSnapshot performs the confirmed restore and guides the operator on
// the next task action. It never changes conversation history or task state;
// the operator decides whether to /task resume afterwards.
func (p *Program) restoreSnapshot(snapshotID string) {
	snapshotter, ok := p.recovery.(SnapshotRecoverer)
	if !ok {
		p.state.Apply(Notice{Text: "snapshot restore is unavailable in this session"})
		return
	}
	sessionID, notice := p.recoverySessionID()
	if notice != "" {
		p.state.Apply(Notice{Text: notice})
		return
	}
	result := snapshotter.RestoreSnapshot(context.Background(), sessionID, snapshotID)
	text := FormatRecoveryResult(result)
	if result.Verified() {
		if p.loop != nil {
			p.loop.ResetToolArgumentGuard()
		}
		if p.task.Current != nil {
			if current, ok := p.task.Current(); ok && taskStatusReviewBoundary(current.Status) {
				text += "\ntask " + shortTaskID(current.ID) +
					" is still at its review boundary; run /task resume " + shortTaskID(current.ID) +
					" to re-validate source hashes and re-arm the work surface"
			}
		}
	}
	p.state.Apply(Notice{Text: text})
}

// recoverySessionID resolves the live session id used by /undo, /redo, and
// /restore.
func (p *Program) recoverySessionID() (int64, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session == nil || p.session.ID == 0 {
		return 0, "workspace recovery needs a saved session"
	}
	return p.session.ID, ""
}

// snapshotDetail renders one snapshot's one-line confirmation context.
func snapshotDetail(snap recovery.MutationSnapshot) string {
	target := snap.Target
	switch {
	case strings.HasPrefix(target, "edit\x00path:"):
		target = "edit " + strings.TrimPrefix(target, "edit\x00path:")
	case target == "":
		target = "workspace"
	}
	return fmt.Sprintf("%s · %d failure(s) · %s", target, snap.Failures, snap.CreatedAt.UTC().Format("2006-01-02 15:04:05Z"))
}

// SnapshotDetail renders one snapshot's one-line target/failure/time context.
func SnapshotDetail(snap recovery.MutationSnapshot) string {
	return snapshotDetail(snap)
}

// FormatSnapshotList renders a bounded list of snapshots in the transcript.
func FormatSnapshotList(snapshots []recovery.MutationSnapshot) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d mutation-failure snapshot(s):", len(snapshots))
	start := 0
	if len(snapshots) > recoveryFilesShown {
		start = len(snapshots) - recoveryFilesShown
	}
	for i := len(snapshots) - 1; i >= start; i-- {
		snap := snapshots[i]
		fmt.Fprintf(&sb, "\n%s · %s", snap.ID, snapshotDetail(snap))
		if snap.Reason != "" {
			fmt.Fprintf(&sb, "\n  %s", snap.Reason)
		}
	}
	sb.WriteString("\nRun /restore <id> to confirm a restore.")
	return sb.String()
}

// MatchSnapshot resolves an exact id or unique prefix.
func MatchSnapshot(snapshots []recovery.MutationSnapshot, query string) (recovery.MutationSnapshot, string) {
	query = strings.TrimSpace(query)
	for _, snap := range snapshots {
		if snap.ID == query {
			return snap, ""
		}
	}
	var matches []recovery.MutationSnapshot
	for _, snap := range snapshots {
		if strings.HasPrefix(snap.ID, query) {
			matches = append(matches, snap)
		}
	}
	switch len(matches) {
	case 0:
		return recovery.MutationSnapshot{}, "no snapshot matches " + query
	case 1:
		return matches[0], ""
	default:
		return recovery.MutationSnapshot{}, fmt.Sprintf("%q matches %d snapshots; use the full id", query, len(matches))
	}
}

// markUndoneTask closes the durable task whose changes /undo reverted and
// clears its live binding. The workspace change already succeeded; a task
// bookkeeping failure is reported as a caveat, never as a failed undo.
func (p *Program) markUndoneTask(taskID string) string {
	if p.task.MarkUndone == nil {
		return ""
	}
	projection := p.task.MarkUndone(taskID, "workspace changes undone")
	if projection.Err != "" {
		return "\ntask state was not updated: " + projection.Err
	}
	if p.task.Current != nil {
		if current, ok := p.task.Current(); ok && current.ID == taskID && p.task.Detach != nil {
			if detached := p.task.Detach(); detached.Err != "" {
				return "\ntask state was recorded as UNDONE but its live binding could not be cleared: " + detached.Err
			}
			p.recordTaskBinding("")
		}
	}
	p.clearParkedTask(taskID)
	return "\ntask " + shortTaskID(taskID) + " marked UNDONE; it is no longer resumable"
}

// reportRecoveryInspection surfaces a leftover interrupted operation.
//
// It never changes the workspace: an interrupted restore must be inspected by a
// human before any further recovery runs, so the notice states the condition
// and stops there.
func (p *Program) reportRecoveryInspection(sessionID int64) {
	if p.recovery == nil || sessionID == 0 {
		return
	}
	if message := p.recovery.Inspection(context.Background(), sessionID); message != "" {
		p.state.Apply(Notice{Text: "RECOVERY REQUIRES INSPECTION\n" + message})
	}
}

// installRecoveryJournal binds the loop's checkpoint seam to one session and
// durable task.
//
// It is called at the turn boundary, before Run, so a checkpoint can never be
// attributed to a session or task the program has since left. The task ID is
// metadata used by the explicit /undo command to move one task boundary at a
// time; it is never an authority grant. The journal is cleared after the run so
// nothing else in the program can capture under a stale scope.
func (p *Program) installRecoveryJournal(sessionID int64, taskID string) {
	if p.loop == nil {
		return
	}
	if p.recovery == nil || sessionID == 0 {
		p.loop.SetJournal(nil)
		return
	}
	p.loop.SetJournal(taskJournal{inner: p.recovery.Journal(sessionID), taskID: taskID})
}

// taskJournal stamps the durable task identity onto every boundary it captures.
// The recovery package records it as metadata; recovery still selects and
// restores only on an explicit host command.
type taskJournal struct {
	inner  agent.EditJournal
	taskID string
}

func (j taskJournal) BeginEdit(ctx context.Context, boundary agent.EditBoundary) (agent.EditTransaction, error) {
	if j.inner == nil {
		return nil, fmt.Errorf("workspace recovery is unavailable in this session")
	}
	boundary.TaskID = j.taskID
	return j.inner.BeginEdit(ctx, boundary)
}

// RecordMutationFailureSnapshot forwards the automatic snapshot request to
// the wrapped journal.
//
// Without this method the task wrapper hides the optional recorder capability
// from the loop, so consecutive invalid-mutation failures never capture the
// backup even though the underlying recovery controller supports it.
func (j taskJournal) RecordMutationFailureSnapshot(ctx context.Context, target, reason string, failures int) error {
	recorder, ok := j.inner.(agent.MutationFailureSnapshotRecorder)
	if !ok {
		return fmt.Errorf("workspace recovery does not capture mutation-failure snapshots")
	}
	return recorder.RecordMutationFailureSnapshot(ctx, target, reason, failures)
}

// MarkVerification forwards the receipt capture to the wrapped journal.
//
// The loop asks the journal it was given for the optional VerificationMarker
// capability. A wrapper that does not forward it hides the receipt even though
// the inner repository journal implements it, leaving every run on the
// conservative rule and re-asking for checks that already passed.
func (j taskJournal) MarkVerification(ctx context.Context) (string, error) {
	marker, ok := j.inner.(agent.VerificationMarker)
	if !ok {
		return "", fmt.Errorf("workspace recovery does not capture verification identity")
	}
	return marker.MarkVerification(ctx)
}

// SourceIdentity forwards the current source identity to the wrapped journal.
func (j taskJournal) SourceIdentity(ctx context.Context) (string, error) {
	identifier, ok := j.inner.(agent.SourceIdentifier)
	if !ok {
		return "", fmt.Errorf("workspace recovery does not report source identity")
	}
	return identifier.SourceIdentity(ctx)
}

// FormatRecoveryResult renders one recovery outcome as a transcript notice.
//
// The wording is part of the contract: a blocked request must say that no files
// were modified, and a failure must not read as success. The transcript is
// append-only here; nothing rewrites an earlier message.
func FormatRecoveryResult(result recovery.Result) string {
	op := result.Op
	if op == "" {
		op = recovery.OpUndo
	}
	verbPast := "Undid"
	arrow := "↶"
	if op == recovery.OpRedo {
		verbPast = "Redid"
		arrow = "↷"
	}
	if op == recovery.OpRestore {
		verbPast = "Restored"
		arrow = "⟲"
	}
	name := strings.ToUpper(string(op[:1])) + string(op[1:])

	switch result.State {
	case recovery.StateVerified:
		var sb strings.Builder
		switch {
		case op == recovery.OpRestore && result.SnapshotID != "":
			fmt.Fprintf(&sb, "%s %s snapshot %s · %s",
				arrow, verbPast, result.SnapshotID, pluralFiles(len(result.Files)))
		case result.TaskID != "":
			fmt.Fprintf(&sb, "%s %s task %s · %s",
				arrow, verbPast, shortTaskID(result.TaskID), pluralFiles(len(result.Files)))
		default:
			fmt.Fprintf(&sb, "%s %s edit #%d · %s",
				arrow, verbPast, result.Sequence, pluralFiles(len(result.Files)))
		}
		for i, change := range result.Files {
			if i == recoveryFilesShown {
				fmt.Fprintf(&sb, "\n… %d more", len(result.Files)-i)
				break
			}
			fmt.Fprintf(&sb, "\n%s %s", change.Status, change.Path)
		}
		for _, note := range result.Notes {
			sb.WriteString("\n" + note)
		}
		return sb.String()

	case recovery.StateBlocked:
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s blocked · %s\nNo files were modified; manual changes were preserved.", name, result.Reason)
		appendUnexpected(&sb, result.Unexpected)
		sb.WriteString("\nResolve or restore the unexpected paths, then run /" + string(op) + " again.")
		return sb.String()

	case recovery.StateEmpty:
		return fmt.Sprintf("Nothing to %s · %s", op, result.Reason)

	case recovery.StateInterrupted:
		var sb strings.Builder
		sb.WriteString("RECOVERY REQUIRES INSPECTION\n")
		sb.WriteString(result.Reason)
		sb.WriteString("\nNo automatic destructive action was taken.")
		appendUnexpected(&sb, result.Unexpected)
		return sb.String()

	case recovery.StateFailed:
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s failed · %s\nWorkspace state was not proven to match the target checkpoint.",
			name, result.Reason)
		appendUnexpected(&sb, result.Unexpected)
		return sb.String()

	default:
		return fmt.Sprintf("%s: %s", name, result.Reason)
	}
}

// appendUnexpected lists the paths that caused a refusal, bounded.
func appendUnexpected(sb *strings.Builder, changes []recovery.Change) {
	if len(changes) == 0 {
		return
	}
	sb.WriteString("\nUnexpected workspace changes:")
	for i, change := range changes {
		if i == recoveryFilesShown {
			fmt.Fprintf(sb, "\n… %d more", len(changes)-i)
			return
		}
		fmt.Fprintf(sb, "\n%s %s", change.Status, change.Path)
	}
}

// pluralFiles renders the file count without a stray "1 files".
func pluralFiles(count int) string {
	if count == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", count)
}
