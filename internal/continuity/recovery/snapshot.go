package recovery

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// MutationSnapshot is an automatic workspace snapshot captured after a
// repeated mutation failure on one target.
//
// It is a recovery point, not a completion or undo claim: the tree is stored
// in the same content-addressed blob store as checkpoints and is verified
// against its hash before use.
type MutationSnapshot struct {
	ID         string
	SessionID  int64
	Repository string
	Root       string
	TreeHash   string
	Target     string
	Reason     string
	Failures   int
	CreatedAt  time.Time
}

// snapshotID derives a stable identity from the scope, tree content, reason,
// and time. The reason and target are part of the identity so a pre-restore
// backup and a failure snapshot of the same tree never overwrite each other.
func snapshotID(scope Scope, treeHash, target, reason, at string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%s\x00%s",
		scope.SessionID, scope.Repository, treeHash, target, reason, at)))
	return "snap-" + hex.EncodeToString(sum[:8])
}

// recordSnapshotLocked stores a snapshot row for an already-captured tree.
// The caller holds store.mu.
func (s *Store) recordSnapshotLocked(scope Scope, treeHash, target, reason string, failures int, createdAt string) (string, error) {
	id := snapshotID(scope, treeHash, target, reason, createdAt)
	if _, err := s.db.Exec(
		`INSERT OR REPLACE INTO workspace_snapshots
		   (id, session_id, repository, root, tree_hash, target, reason, failures, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, scope.SessionID, scope.Repository, scope.Root,
		treeHash, target, reason, failures, createdAt,
	); err != nil {
		return "", fmt.Errorf("recovery: record mutation-failure snapshot: %w", err)
	}
	return id, nil
}

// RecordMutationFailureSnapshot captures and stores the current workspace
// tree after consecutive failed mutation attempts on one target.
//
// The contents are stored through the recovery blob/tree store so a later
// explicit recovery can verify and restore them. It never mutates the
// workspace and never publishes an undo checkpoint: a failed edit attempt did
// not change the workspace, so the backup is a safety point, not a timeline
// step.
func (c *Controller) RecordMutationFailureSnapshot(ctx context.Context, target, reason string, failures int) error {
	if c == nil || c.store == nil {
		return errors.New("recovery: store is unavailable")
	}
	c.store.mu.Lock()
	defer c.store.mu.Unlock()
	tree, err := c.store.captureTree(ctx, c.scope.Root)
	if err != nil {
		return fmt.Errorf("recovery: capture mutation-failure snapshot: %w", err)
	}
	_, err = c.store.recordSnapshotLocked(c.scope, tree.Hash(), target, reason, failures, now())
	return err
}

// Snapshots lists this session/workspace's mutation-failure snapshots.
func (c *Controller) Snapshots(limit int) ([]MutationSnapshot, error) {
	if c == nil || c.store == nil {
		return nil, errors.New("recovery: store is unavailable")
	}
	return c.store.MutationSnapshots(c.scope, limit)
}

// MutationSnapshots lists a scope's automatic mutation snapshots, newest last.
func (s *Store) MutationSnapshots(scope Scope, limit int) ([]MutationSnapshot, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("recovery: store is unavailable")
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(
		`SELECT id, session_id, repository, root, tree_hash, target, reason, failures, created_at
		 FROM workspace_snapshots
		 WHERE session_id = ? AND repository = ?
		 ORDER BY created_at ASC LIMIT ?`,
		scope.SessionID, scope.Repository, limit)
	if err != nil {
		return nil, fmt.Errorf("recovery: read mutation snapshots: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []MutationSnapshot
	for rows.Next() {
		snap, err := scanMutationSnapshot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, snap)
	}
	return out, rows.Err()
}

// RestoreSnapshot restores the workspace to a verified mutation-failure
// snapshot.
//
// This is an explicit human command with one deliberate difference from
// undo/redo: it overwrites live drift instead of refusing to move. That is the
// recovery an operator needs when a drifted NEEDS_REVIEW workspace cannot be
// resumed. It still fails closed when the snapshot is missing, belongs to
// another scope, or its stored blobs fail verification. Before overwriting
// anything it captures the live tree as a pre-restore snapshot so the
// overwritten state remains recoverable; the undo timeline is left untouched.
func (c *Controller) RestoreSnapshot(ctx context.Context, id string) Result {
	if c == nil || c.store == nil {
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed,
			Reason: "recovery: store is unavailable"}
	}
	c.store.mu.Lock()
	defer c.store.mu.Unlock()

	if result, ok := c.resolveInflightLocked(ctx); !ok {
		result.Op = OpRestore
		result.SnapshotID = id
		return result
	}
	if err := c.repairPendingLocked(ctx); err != nil {
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed, Reason: err.Error()}
	}
	if corrupt, err := c.corruptPending(ctx); err != nil {
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed, Reason: err.Error()}
	} else if corrupt != "" {
		return Result{Op: OpRestore, SnapshotID: id, State: StateInterrupted, Reason: corrupt}
	}

	snap, err := c.store.mutationSnapshot(id)
	if err != nil {
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed, Reason: err.Error()}
	}
	if snap.SessionID != c.scope.SessionID || snap.Repository != c.scope.Repository || snap.Root != c.scope.Root {
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed,
			Reason: fmt.Sprintf("%v: %s", ErrWrongWorkspace, id)}
	}
	if err := c.store.verifyTree(snap.TreeHash); err != nil {
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed, Reason: err.Error()}
	}
	targetTree, err := c.store.loadTree(snap.TreeHash)
	if err != nil {
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed, Reason: err.Error()}
	}

	// Capture the live tree and its blobs before deciding to overwrite it. The
	// captured tree is both the transition source and the pre-restore backup.
	current, err := c.store.captureTree(ctx, c.scope.Root)
	if err != nil {
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed,
			Reason: fmt.Sprintf("scan workspace: %v", err)}
	}
	if current.Hash() == snap.TreeHash {
		return Result{Op: OpRestore, SnapshotID: id, State: StateEmpty,
			Reason: "workspace already matches this snapshot"}
	}
	backupID, err := c.store.recordSnapshotLocked(c.scope, current.Hash(), snap.Target,
		"pre-restore backup before "+snap.ID, 0, now())
	if err != nil {
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed, Reason: err.Error()}
	}

	changes := Diff(current, targetTree)
	timeline, err := readTimelineTx(c.store.db, c.scope)
	if err != nil {
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed, Reason: err.Error()}
	}
	plan := inflightRecord{
		Op:           OpRestore,
		CheckpointID: snap.ID,
		FromTree:     current.Hash(),
		ToTree:       snap.TreeHash,
		Cursor:       timeline.Cursor,
		Redo:         append([]string(nil), timeline.Redo...),
		Changes:      changes,
	}
	c.recordTransition(ctx, transitionRecord{
		Op: OpRestore, Checkpoint: snap.ID,
		FromTree: current.Hash(), ToTree: snap.TreeHash,
		Changes: changes, State: StatePlanned, Reason: "planned",
	})
	if err := c.beginInflight(ctx, plan); err != nil {
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed, Reason: err.Error()}
	}
	c.recordTransition(ctx, transitionRecord{
		Op: OpRestore, Checkpoint: snap.ID,
		FromTree: current.Hash(), ToTree: snap.TreeHash,
		Changes: changes, State: StateExecuting, Reason: "executing",
	})
	if err := Apply(ctx, c.scope.Root, current, targetTree, c.store); err != nil {
		c.recordTransition(ctx, transitionRecord{
			Op: OpRestore, Checkpoint: snap.ID,
			FromTree: current.Hash(), ToTree: snap.TreeHash,
			Changes: changes, State: StateFailed, Reason: err.Error(),
		})
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed, Files: changes,
			Reason: "restore interrupted: " + err.Error()}
	}

	c.scanner.Forget(pathsOf(changes)...)
	verified, residual, err := c.verifyRestore(ctx, current, targetTree)
	if err != nil {
		c.recordTransition(ctx, transitionRecord{
			Op: OpRestore, Checkpoint: snap.ID,
			FromTree: current.Hash(), ToTree: snap.TreeHash,
			Changes: changes, State: StateFailed, Reason: err.Error(),
		})
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed, Files: changes,
			Reason: "restore verification failed: " + err.Error()}
	}
	if !verified {
		reason := "restore failed verification: workspace does not match the snapshot"
		c.recordTransition(ctx, transitionRecord{
			Op: OpRestore, Checkpoint: snap.ID,
			FromTree: current.Hash(), ToTree: snap.TreeHash,
			Changes: changes, State: StateFailed, Reason: reason,
		})
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed, Files: changes, Reason: reason}
	}
	if err := c.finishInflight(ctx, plan); err != nil {
		c.recordTransition(ctx, transitionRecord{
			Op: OpRestore, Checkpoint: snap.ID,
			FromTree: current.Hash(), ToTree: snap.TreeHash,
			Changes: changes, State: StateFailed, Reason: err.Error(),
		})
		return Result{Op: OpRestore, SnapshotID: id, State: StateFailed, Files: changes, Reason: err.Error()}
	}

	notes := []string{
		"pre-restore backup retained as snapshot " + backupID + "; restore it the same way if this was a mistake",
		"the undo timeline is unchanged; /undo remains available only while the workspace matches its expected state",
	}
	if len(residual) > 0 {
		notes = append(notes, fmt.Sprintf(
			"%d director%s left in place because they hold files outside the snapshot",
			len(residual), plural(len(residual), "y", "ies")))
	}
	c.recordTransition(ctx, transitionRecord{
		Op: OpRestore, Checkpoint: snap.ID,
		FromTree: current.Hash(), ToTree: snap.TreeHash,
		Changes: changes, State: StateVerified,
	})
	return Result{
		Op: OpRestore, State: StateVerified, CheckpointID: snap.ID, SnapshotID: snap.ID,
		Files: changes, Notes: notes,
	}
}

// mutationSnapshot loads one snapshot row without verifying its tree.
func (s *Store) mutationSnapshot(id string) (MutationSnapshot, error) {
	row := s.db.QueryRow(
		`SELECT id, session_id, repository, root, tree_hash, target, reason, failures, created_at
		 FROM workspace_snapshots WHERE id = ?`, id)
	snap, err := scanMutationSnapshot(row)
	if errors.Is(err, sql.ErrNoRows) {
		return MutationSnapshot{}, fmt.Errorf("%w: %s", ErrNoCheckpoint, id)
	}
	return snap, err
}

// VerifyMutationSnapshot loads one snapshot and proves its stored tree and
// blobs are intact. It does not mutate the workspace.
func (s *Store) VerifyMutationSnapshot(scope Scope, id string) (MutationSnapshot, error) {
	if s == nil || s.db == nil {
		return MutationSnapshot{}, errors.New("recovery: store is unavailable")
	}
	snap, err := s.mutationSnapshot(id)
	if err != nil {
		return MutationSnapshot{}, err
	}
	if snap.SessionID != scope.SessionID || snap.Repository != scope.Repository || snap.Root != scope.Root {
		return MutationSnapshot{}, fmt.Errorf("%w: %s", ErrWrongWorkspace, id)
	}
	if err := s.verifyTree(snap.TreeHash); err != nil {
		return MutationSnapshot{}, err
	}
	return snap, nil
}

type sqlRowScanner interface {
	Scan(dest ...any) error
}

func scanMutationSnapshot(row sqlRowScanner) (MutationSnapshot, error) {
	var (
		snap      MutationSnapshot
		createdAt string
	)
	if err := row.Scan(&snap.ID, &snap.SessionID, &snap.Repository, &snap.Root,
		&snap.TreeHash, &snap.Target, &snap.Reason, &snap.Failures, &createdAt); err != nil {
		return MutationSnapshot{}, fmt.Errorf("recovery: scan mutation snapshot: %w", err)
	}
	stamp, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return MutationSnapshot{}, fmt.Errorf("%w: snapshot time %q: %v", ErrCorrupt, createdAt, err)
	}
	snap.CreatedAt = stamp
	return snap, nil
}
