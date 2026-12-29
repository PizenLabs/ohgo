package agent

import "context"

// MutationFailureSnapshotThreshold is the number of consecutive failed
// mutation attempts on one target after which the host captures an automatic
// workspace snapshot. Two failures is enough to prove the anchor/target is
// stale without waiting for the failed-action circuit breaker to close the
// surface.
const MutationFailureSnapshotThreshold = 2

// MutationFailureSnapshotRecorder is an optional EditJournal capability: after
// K consecutive refused or failed mutation attempts on the same target, the
// loop asks the journal to snapshot the workspace before the circuit breaker
// closes the action surface. It is a backup seam, never an authority or
// restore path: the model cannot invoke it.
type MutationFailureSnapshotRecorder interface {
	RecordMutationFailureSnapshot(ctx context.Context, target, reason string, failures int) error
}

// EditJournal is the recovery seam around agent mutations.
//
// The loop calls BeginEdit once per run, immediately before it dispatches the
// first tool batch that can change the workspace, and commits the returned
// transaction when the run ends. The order is the contract: the pre-mutation
// state is captured and made durable before any mutating call is authorized, so
// a recovery point that does not exist cannot be assumed to exist.
//
// Implementations are host code. The loop never offers this interface to a
// model, a tool, or a projector: a journal observes execution, it does not
// authorize it, and it has no method that can restore or rewind anything.
type EditJournal interface {
	BeginEdit(ctx context.Context, boundary EditBoundary) (EditTransaction, error)
}

// EditTransaction is one in-progress edit boundary.
//
// Commit is called after the run's tools have finished, including when the run
// ended in error, because a mutation that already happened still needs its
// recovery point published. Abort is called when the journal itself gives up.
type EditTransaction interface {
	// Commit observes the post-mutation workspace and publishes the checkpoint.
	Commit(ctx context.Context) error
	// Abort discards the transaction without publishing a checkpoint.
	Abort()
	// Mutation returns the workspace mutation evidence published by this
	// transaction. The boolean is false when no evidence was published, which
	// is different from a captured boundary with no changes.
	Mutation() (MutationProvenance, bool)
}

// EditBoundary describes the turn whose tools are about to run.
//
// It is metadata for audit, never an instruction: a journal must not use it to
// decide whether a mutation is allowed. The security boundary makes that
// decision, and it runs later, per call.
type EditBoundary struct {
	// TaskID names the durable task this run belongs to, or "" for an
	// unattached run. The journal records it with the checkpoint so explicit
	// recovery can undo one task boundary at a time; it is not authority.
	TaskID string
	// Turn is the zero-based model turn within the run that first proposed a
	// mutating call.
	Turn int
	// OutcomeIndex is the zero-based run position of the first call in this
	// batch that required the boundary. It is absolute within the run, so a
	// compacted turn list cannot move the mutation before a baseline check
	// that actually preceded it.
	OutcomeIndex int
	// HasOutcomeIndex distinguishes a real first outcome from a boundary built
	// without one (tests, older hosts).
	HasOutcomeIndex bool
	// Tools names the tools in that batch, in the order the model emitted
	// them.
	Tools []string
}

// ReadOnlyExecutionReporter reports that a structured capability's executing
// invocation only observes the workspace. The journal still covers a
// write-classified invocation through Capability; this suppresses the opaque
// process fallback that exists for shell interpreters, whose syntax cannot
// prove what they will change.
type ReadOnlyExecutionReporter interface {
	ReadOnlyExecution(args map[string]any) bool
}

// VerificationMarker is an optional journal capability: it captures the
// source-workspace identity at a successful check.
//
// The identity covers source files and excludes generated build outputs, so a
// build that rewrites its output directory does not invalidate the checked
// state. Completion compares that identity with the run-end source identity:
// equality proves that no source file changed after the check, which
// command-shape classification cannot: a process the runtime could not
// classify may have rewritten an already-expected path. A journal that cannot
// provide the identity leaves the completion evaluator on the conservative
// rule.
type VerificationMarker interface {
	// MarkVerification returns an opaque source-workspace identity for the
	// current state. It must not mutate the workspace.
	MarkVerification(ctx context.Context) (string, error)
}

// SourceIdentifier is an optional journal capability: it reports the current
// source-workspace identity on demand.
//
// It is the reading half of a verification receipt. When an arbitrary
// execution runs after a passing check, the answer review compares the receipt
// the check recorded with this identity: equality proves the source files are
// still the checked state, so re-running the check would only repeat work.
type SourceIdentifier interface {
	SourceIdentity(ctx context.Context) (string, error)
}

// WorkspaceObservation is the workspace change one tool batch made, as the
// edit journal observed it.
type WorkspaceObservation struct {
	// Changes are the paths the batch added, modified, or deleted.
	Changes []MutationChange
	// Diff is the canonical unified diff for those paths. It is empty when the
	// journal cannot render one (binary content or a non-text file).
	Diff string
}

// WorkspaceObserver is an optional transaction capability: it reports the
// workspace changes since the transaction last observed it, without publishing
// the checkpoint.
//
// The loop asks after a batch that ran a write-capable process. The transaction
// captured the workspace before the batch, so a difference is what the process
// changed even though its command text never named a path: a python heredoc, a
// formatter, or a code generator. This is how those edits become attributable
// evidence — and, through the tool result the loop annotates, a visible diff —
// instead of a change the runtime reports it cannot attribute.
type WorkspaceObserver interface {
	Observe(ctx context.Context) (WorkspaceObservation, error)
}
