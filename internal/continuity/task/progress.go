package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/project"
)

// ProgressVersion is the on-disk schema version of progress.json. A reader
// refuses a checkpoint it does not understand rather than guessing at a shape,
// because a silently misread recovery artifact is worse than a reported one.
//
// Version 2 added the persisted completion contract, pre-run target snapshot,
// and review reason. Version 1 checkpoints still load: they simply cannot
// authorize completion, because a task with no contract has no evidence
// boundary. They are resolvable only by an explicit human cancel/replace.
//
// Version 3 is a downgrade barrier, not a shape change. Timeline and completion
// proof are still additive optional fields, so a version-2 reader can parse a
// version-3 file and ignore them — and then erase them on its next write,
// because encoding/json does not preserve unknown fields. The version bump is
// therefore the only reliable protection available with this architecture: a
// version-2 binary refuses a version-3 checkpoint with ErrCheckpointVersion
// before it can rewrite it. Newer binaries keep reading 1 and 2.
//
// Version 4 carries the task's persistent ExecutionContract. A version-3 reader
// would ignore and then erase the origin and the human-authorized capability
// flags on its next write, silently turning a BUILD task into an ASK-only one,
// so the downgrade barrier is required rather than optional. A version-4 reader
// derives a conservative contract from the restored role for older
// checkpoints; no origin can be recovered from a file that never stored one.
//
// Version 5 carries the contract's required observation class and the class a
// recorded verification observed. A version-4 reader would ignore both and
// could certify a static build as proof that a page moves or loops, so the
// downgrade barrier is required. A version-5 reader reconciles a version-4
// contract from its persisted objective on load and treats an unclassified
// verification record as the conservative static class.
//
// Version 6 adds the COVERAGE observation: a complete cycle that also sampled
// spatial coverage. A version-5 reader would treat the unknown observation as
// empty, so a covered gap requirement could be satisfied by any check; the
// downgrade barrier is required. A version-6 reader reconciles a version-5
// contract by deriving the stronger outcome observation from its objective.
//
// Version 7 adds target identity to verification and diagnosis evidence and the
// contract's diagnosis requirement. A version-6 reader would ignore the target
// and treat a passing check on a healthy sibling as proof for a broken
// component, and would drop the durable diagnosis target on its next write.
// The downgrade barrier is required. A version-7 reader reconciles a
// version-6 contract by deriving the diagnosis requirement from its objective
// and treats a legacy record without a target as unable to satisfy a
// same-target proof.
//
// Version 8 adds the reference artifact and enumerated candidate id to the
// durable binding and completion proof. A version-7 reader would drop both on
// its next write and could not revalidate a reference-bound repair, so the
// downgrade barrier is required. A version-8 reader derives the reference from
// the persisted objective and treats a proof without a binding as unable to
// support a reference-bound completion.
//
// Version 9 adds the VISUAL observation and verification class. A version-8
// reader would treat the unknown observation as empty and the unknown class as
// static, so an appearance requirement could be satisfied by a build or a
// behavioral check. The downgrade barrier is required. A version-9 reader
// reconciles a version-8 contract by deriving an explicit visual requirement
// from its objective; an appearance request that only asked for the result
// stays advisory and records a limited proof when no appearance was observed.
//
// Version 10 adds the bounded ASK-authored Plan (status, base commit, goal,
// file map, invariants, non-goals, verification contract, deviations) and the
// handoff reason code, expected exit, and evidence mark used by the bounce
// budget. A version-9 reader would drop the plan and the handoff fields on its
// next write, so the downgrade barrier is required. A version-10 reader keeps
// loading 1 through 9 with a nil Plan and empty handoff extensions.
//
// Version 11 adds explicit plan-execution state (execution objective and
// approval time), source-role handoff notes, and progress-sensitive evidence
// marks. A version-10 reader would ignore and erase those fields, so the
// downgrade barrier is required; older checkpoints still load with empty values.
//
// Version 12 adds plan revision identity so an edited plan keeps its plan ID
// while resetting approval. A version-11 reader would drop the revision on its
// next write, so the downgrade barrier is required; older checkpoints load with
// revision 1.
//
// Version 13 adds the contract's planned file map. A version-12 reader would
// drop it on its next write, collapsing implementation progress back into the
// verification boundary, so the downgrade barrier is required; older
// checkpoints load without planned files.
//
// Version 14 adds the verification tier vocabulary (requirement tier and
// adversarial kind, and tier evidence in the cognition Source record). A
// version-13 reader would drop the tier fields on its next write and could
// certify a temporal or adversarial requirement with an ordinary check, so
// the downgrade barrier is required; older checkpoints load with invariant
// defaults.
//
// Version 15 adds the minimal RuntimeCheckpoint (modified files, executed
// verification commands, active resource leases, open proof gaps). Version 16
// adds RunConclusion.FinalEvidence (the bounded final evidence pass: HTTP
// statuses, exit codes, structured console errors, and the actual diff
// summary). A version-15 reader would ignore and then erase both on its next
// write, losing the live lease, gap, and final-evidence state a resumed run
// needs, so the downgrade barrier is required; a version-16 reader loads older
// checkpoints with no runtime snapshot or final evidence.
//
// Phase 9's evidenceState and audit fields are additive and optional. Phase 1's
// structured context is an additive, self-versioned subdocument
// (ContextVersion), and Phase 2's handoff record is additive in the same way.
// None of them change the meaning of an existing field, so none of them move
// the version on their own.
const ProgressVersion = 16

// File names inside the project-local .ohgo directory.
const (
	// TaskFileName is the human- and model-readable projection.
	TaskFileName = "task.md"
	// ProgressFileName is the machine-readable recovery checkpoint.
	ProgressFileName = "progress.json"
)

// Progress is the machine-readable checkpoint.
//
// It carries only what recovery needs. It is deliberately not a transcript: the
// session store already owns conversation history, and duplicating it here
// would make a second, competing source of truth.
type Progress struct {
	// Version is the schema version written.
	Version int `json:"version"`
	// TaskID identifies the task this checkpoint belongs to.
	TaskID string `json:"taskId"`
	// Status is the task status at checkpoint time.
	Status Status `json:"status"`
	// Phase is the coarse current stage.
	Phase string `json:"phase,omitempty"`
	// ActiveTodo is the id of the active todo, if any.
	ActiveTodo string `json:"activeTodo,omitempty"`
	// CompletedTodos lists the ids of finished todos.
	CompletedTodos []string `json:"completedTodos,omitempty"`
	// LastAction is the last meaningful action observed.
	LastAction string `json:"lastAction,omitempty"`
	// Evidence references the runtime observations that justify progress.
	Evidence []string `json:"evidence,omitempty"`
	// NextAction is the next safe action after recovery.
	NextAction string `json:"nextAction,omitempty"`
	// CheckpointAt orders checkpoints: an older stamp never overwrites a newer.
	CheckpointAt time.Time `json:"checkpointAt"`
	// Budget is the task's cumulative resource ledger. It is optional on
	// read: checkpoints written before Phase 5 carry no budget and resume
	// with a fresh ledger rather than failing.
	Budget *budget.State `json:"budget,omitempty"`
	// Usage is this task's measured provider usage. It is additive on read so
	// older checkpoints resume without a fabricated zero ledger.
	Usage TokenUsage `json:"usage,omitempty"`
	// Contract is the authoritative completion contract. A non-terminal task
	// without one cannot complete; the missing boundary is reported rather
	// than replaced by a new prompt.
	Contract *contract.IntentContract `json:"contract,omitempty"`
	// Snapshot is the pre-run target evidence that belongs to Contract.
	Snapshot *agent.TargetSnapshot `json:"snapshot,omitempty"`
	// SpecAdvisory is the non-blocking task-creation advisory for a request
	// that named no verifiable acceptance criteria. Additive and optional: an
	// older checkpoint loads without one. It never drives NEEDS_REVIEW.
	SpecAdvisory string `json:"specAdvisory,omitempty"`
	// ReviewReason is the evidence-boundary explanation persisted when the
	// task entered NEEDS_REVIEW.
	ReviewReason string `json:"reviewReason,omitempty"`
	// ReviewIssues are the bounded machine-readable claims behind the
	// reason. Additive and optional: an older checkpoint loads with none.
	ReviewIssues []contract.GroundingIssue `json:"reviewIssues,omitempty"`
	// ReviewProof is the work proof observed at the same review boundary.
	// Additive and optional: an older checkpoint loads without one and keeps
	// the review boundary. It is evidence, never a completion claim.
	ReviewProof *agent.Proof `json:"reviewProof,omitempty"`
	// Conclusion is the terminal semantic outcome of a review that cannot
	// continue this run. Additive and optional: an older checkpoint loads
	// without one and keeps the plain review boundary.
	Conclusion *agent.RunConclusion `json:"conclusion,omitempty"`
	// SourceHashes records the named target hashes at the review boundary so
	// an explicit resume can detect workspace drift before re-arming tools.
	// Additive and optional: an older checkpoint loads without them.
	SourceHashes map[string]string `json:"sourceHashes,omitempty"`
	// EvidenceState is the bounded durable knowledge the runtime acquired. It
	// lets a resumed turn avoid rediscovering facts and lets a projection
	// explain what it retained or elided. It is evidence, never authority.
	EvidenceState *cognition.EvidenceState `json:"evidenceState,omitempty"`
	// Audit is the last context-projection audit, bounded. It is diagnostic
	// state: editing it cannot change authority, evidence, or completion.
	Audit string `json:"audit,omitempty"`
	// CreatedAt is the task creation time. It is additive and optional; a
	// checkpoint written before it existed loads with a zero value rather than
	// a fabricated timestamp.
	CreatedAt time.Time `json:"createdAt,omitempty"`
	// Context is the structured shared task context and per-role execution
	// contexts. It is additive and self-versioned (see ContextVersion), so the
	// surrounding checkpoint schema does not change meaning.
	Context *SharedContext `json:"context,omitempty"`
	// ActiveRole is the execution role the task last ran under. It is additive
	// and optional; it lets the turn boundary distinguish a role change from a
	// new objective and supplies the restore target that
	// ExecutionContract bounds. It is never a grant by itself.
	ActiveRole workspace.Workspace `json:"activeRole,omitempty"`
	// ExecutionContract is the persistent authority origin and the capabilities
	// a human has authorized. It is additive, optional, and never the live gate.
	// A checkpoint written before it existed loads a conservative contract from
	// the restored role; no origin can be recovered from a file that never
	// stored one.
	ExecutionContract workspace.ExecutionContract `json:"executionContract,omitempty"`
	// Plan is the bounded ASK-authored plan. It is additive and optional; a
	// checkpoint written before version 10 loads with no plan.
	Plan *Plan `json:"plan,omitempty"`
	// Handoff is the task's current cross-role transition record. It is
	// additive and optional; a checkpoint written before it existed loads with
	// no transition. It is recovery metadata, never authority.
	Handoff *Handoff `json:"handoff,omitempty"`
	// Runtime is the minimal durable runtime snapshot: changed files, executed
	// verification commands, active resource leases, and open proof gaps.
	// Version 15; bounded and additive in meaning but not readable by an older
	// build, which is why the schema version moved. Version 16 extends the
	// durable conclusion with the bounded final evidence pass.
	Runtime *RuntimeCheckpoint `json:"runtime,omitempty"`
	// Timeline is the bounded task-progression index. It is additive and
	// optional; an older reader ignores it. It references the authoritative
	// records instead of copying them.
	Timeline []TimelineEvent `json:"timeline,omitempty"`
	// Completion is the proof attached to a COMPLETED task. It is additive and
	// optional; a historical checkpoint without one loads as an unproven
	// completion instead of claiming evidence it never recorded.
	Completion *CompletionProof `json:"completion,omitempty"`
	// CompletionProblem explains why a completion proof was dropped on load.
	// It is diagnostic only and is never written.
	CompletionProblem string `json:"-"`
	// HandoffProblem explains why the handoff record could not be used. It is
	// diagnostic only and is never written.
	HandoffProblem string `json:"-"`
	// ContextDropped reports how many structured context records were
	// invalid or repaired on load. It is diagnostic only and is never written.
	ContextDropped int `json:"-"`
	// ContextProblem explains why the structured context could not be used at
	// all. It is diagnostic only and is never written.
	ContextProblem string `json:"-"`
	// AuthorityProblem explains why the recorded role had to be repaired
	// against the task's execution contract. It is diagnostic only and is
	// never written.
	AuthorityProblem string `json:"-"`
}

// ProgressFrom projects a task into its checkpoint form.
func ProgressFrom(t Task) Progress {
	p := Progress{
		Version:      ProgressVersion,
		TaskID:       t.ID,
		Status:       t.Status,
		Phase:        t.Phase,
		CheckpointAt: t.UpdatedAt,
		CreatedAt:    t.CreatedAt,
	}
	if !t.Context.Empty() {
		context := t.Context.Clone()
		p.Context = &context
	}
	// Persist the explicit role. A checkpoint written before the field existed
	// migrates from its role contexts on the next save.
	p.ActiveRole = t.LastRole()
	// The execution contract is authoritative task state, like the contract and
	// handoff: derived from the task, never from a caller-built Progress.
	p.ExecutionContract = t.ExecutionContract.Normalize()
	if t.Plan != nil {
		cloned := t.Plan.Clone()
		p.Plan = &cloned
	}
	if t.Handoff != nil {
		cloned := t.Handoff.Clone()
		p.Handoff = &cloned
	}
	if t.Runtime != nil {
		p.Runtime = cloneRuntimeCheckpoint(t.Runtime)
	}
	if t.Completion != nil {
		cloned := t.Completion.Clone()
		p.Completion = &cloned
	}
	p.Timeline = make([]TimelineEvent, len(t.Timeline))
	for i, event := range t.Timeline {
		p.Timeline[i] = event.Clone()
	}
	if active, ok := t.ActiveTodo(); ok {
		p.ActiveTodo = active.ID
	}
	for _, todo := range t.Todos {
		if todo.Status == TodoDone {
			p.CompletedTodos = append(p.CompletedTodos, todo.ID)
			if todo.Evidence != "" {
				p.Evidence = append(p.Evidence, todo.Evidence)
			}
		}
	}
	p.NextAction = t.NextAction
	p.Usage = t.Usage
	if t.Contract != nil {
		cloned := cloneContract(*t.Contract)
		p.Contract = &cloned
	}
	if t.Snapshot != nil {
		cloned := cloneSnapshot(*t.Snapshot)
		p.Snapshot = &cloned
	}
	p.SpecAdvisory = t.SpecAdvisory
	p.ReviewReason = t.ReviewReason
	p.ReviewIssues = boundReviewIssues(t.ReviewIssues)
	if t.ReviewProof != nil && t.ReviewProof.Tier.Valid() && t.ReviewProof.Tier != agent.ProofNone {
		cloned := t.ReviewProof.Clone()
		p.ReviewProof = &cloned
	}
	if t.Conclusion != nil {
		cloned := *t.Conclusion
		p.Conclusion = &cloned
	}
	if len(t.SourceHashes) > 0 {
		p.SourceHashes = make(map[string]string, len(t.SourceHashes))
		for path, hash := range t.SourceHashes {
			p.SourceHashes[path] = hash
		}
	}
	return p
}

// MaxReviewIssues bounds the persisted repair list. A review verdict can
// carry more claims than a checkpoint should replay; the repair directive
// and the projection stay bounded to the most actionable prefix.
const MaxReviewIssues = 8

// boundReviewIssues copies at most MaxReviewIssues issues. The copy is
// deliberate: a checkpoint must not alias the caller's slice, which a later
// transition could mutate in place.
func boundReviewIssues(issues []contract.GroundingIssue) []contract.GroundingIssue {
	if len(issues) == 0 {
		return nil
	}
	bounded := make([]contract.GroundingIssue, 0, min(len(issues), MaxReviewIssues))
	for _, issue := range issues {
		if len(bounded) >= MaxReviewIssues {
			break
		}
		bounded = append(bounded, issue)
	}
	return bounded
}

// Checkpoint errors, matched with errors.Is.
var (
	// ErrCorruptCheckpoint means progress.json could not be decoded.
	ErrCorruptCheckpoint = errors.New("task: corrupt progress checkpoint")
	// ErrCheckpointVersion means progress.json carries a schema this build
	// does not understand.
	ErrCheckpointVersion = errors.New("task: unsupported progress checkpoint version")
	// ErrStaleCheckpoint means a write carried an older stamp than the
	// checkpoint already on disk.
	ErrStaleCheckpoint = errors.New("task: stale checkpoint refused")
)

// Store persists the task artifact and its checkpoint under <root>/.ohgo.
//
// It is the single writer for both files. Writes are atomic (temp-then-rename)
// so a crash mid-write can never leave a half-written checkpoint a later run
// would refuse to read or, worse, misread as a different task.
//
// write is a function field so a test can inject a deterministic write failure
// at the persistence boundary; production always uses writeFileAtomic.
type Store struct {
	root  string
	write func(path string, data []byte) error

	// archiveProblems is the diagnostic result of the last archive listing. It
	// is guarded because the TUI update goroutine may read it while a turn
	// goroutine lists archives.
	problemsMu      sync.Mutex
	archiveProblems []ArchiveProblem
}

// NewStore returns a store rooted at a project root.
func NewStore(root string) *Store { return &Store{root: root, write: writeFileAtomic} }

// Root returns the project root the store writes under.
func (s *Store) Root() string { return s.root }

// writeFile is the store's one write path. A zero-value Store (only a test
// constructs one) still writes atomically rather than panicking.
func (s *Store) writeFile(path string, data []byte) error {
	if s.write == nil {
		return writeFileAtomic(path, data)
	}
	return s.write(path, data)
}

// Dir returns the project-local .ohgo directory.
func (s *Store) Dir() string { return filepath.Join(s.root, project.DirName) }

// TaskPath returns the projection path.
func (s *Store) TaskPath() string { return filepath.Join(s.Dir(), TaskFileName) }

// ProgressPath returns the checkpoint path.
func (s *Store) ProgressPath() string { return filepath.Join(s.Dir(), ProgressFileName) }

// Save writes the markdown projection and the JSON checkpoint, deriving the
// checkpoint from the task.
func (s *Store) Save(t Task) error {
	return s.SaveCheckpoint(t, ProgressFrom(t))
}

// SaveCheckpoint writes the JSON checkpoint and then the markdown projection.
//
// It exists so the controller can record a "last meaningful action" that is
// recovery context rather than part of the task contract. It refuses a write
// whose checkpoint stamp predates what is already on disk: a resume that raced
// a newer checkpoint must never roll recovery backwards.
//
// The checkpoint is the commit point, so it is written first. A failed
// checkpoint therefore returns an error without touching the human projection,
// which keeps task.md from announcing a status, proof, or role that was never
// committed. The projection is derived presentation: once the checkpoint has
// landed, a projection write failure is not a rollback signal (rolling memory
// back would make disk newer than memory), so it is left for the next
// checkpoint to refresh.
func (s *Store) SaveCheckpoint(t Task, progress Progress) error {
	if err := t.Validate(); err != nil {
		return err
	}
	// The task is the single in-memory owner of structured context. Deriving
	// the checkpoint's copy here prevents a caller-built Progress from writing
	// a second, divergent representation of the same facts.
	if !t.Context.Empty() {
		context := t.Context.Clone()
		progress.Context = &context
	} else {
		progress.Context = nil
	}
	progress.CreatedAt = t.CreatedAt
	if progress.TaskID == "" {
		progress.TaskID = t.ID
	}
	if progress.Status == "" {
		progress.Status = t.Status
	}
	// The task is the single in-memory owner, like structured context: a
	// caller-built checkpoint cannot persist a divergent active role, plan, or
	// handoff record.
	if t.Plan != nil {
		cloned := t.Plan.Clone()
		progress.Plan = &cloned
	} else {
		progress.Plan = nil
	}
	if t.Handoff != nil {
		cloned := t.Handoff.Clone()
		progress.Handoff = &cloned
	} else {
		progress.Handoff = nil
	}
	// The timeline and completion proof are owned by the task, like context and
	// the handoff: a caller-built checkpoint cannot persist a divergent history
	// or proof.
	progress.Timeline = make([]TimelineEvent, len(t.Timeline))
	for i, event := range t.Timeline {
		progress.Timeline[i] = event.Clone()
	}
	if t.Completion != nil {
		cloned := t.Completion.Clone()
		progress.Completion = &cloned
	} else {
		progress.Completion = nil
	}
	if t.Conclusion != nil {
		cloned := *t.Conclusion
		progress.Conclusion = &cloned
	} else {
		progress.Conclusion = nil
	}
	progress.ActiveRole = t.LastRole()
	// The task owns the execution contract, like its completion contract and
	// handoff: a caller-built checkpoint cannot persist a divergent authority
	// origin or a capability the human never granted.
	progress.ExecutionContract = t.ExecutionContract.Normalize()
	if !progress.CheckpointAt.IsZero() && t.UpdatedAt.After(progress.CheckpointAt) {
		progress.CheckpointAt = t.UpdatedAt
	}
	if progress.CheckpointAt.IsZero() {
		progress.CheckpointAt = time.Now().UTC()
	}
	if progress.Version == 0 {
		progress.Version = ProgressVersion
	}

	existing, found, err := s.LoadProgress()
	if err != nil {
		return err
	}
	if found && existing.CheckpointAt.After(progress.CheckpointAt) {
		return fmt.Errorf("%w: on-disk %s, incoming %s",
			ErrStaleCheckpoint,
			existing.CheckpointAt.UTC().Format(time.RFC3339Nano),
			progress.CheckpointAt.UTC().Format(time.RFC3339Nano))
	}

	dir := s.Dir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("task: create %s: %w", dir, err)
	}

	progressData, err := json.MarshalIndent(progress, "", "  ")
	if err != nil {
		return fmt.Errorf("task: encode progress: %w", err)
	}
	// The checkpoint lands first. It is the commit point: a caller that
	// receives an error therefore knows the authoritative transition did not
	// land, so it can roll the in-memory task back without leaving memory and
	// disk disagreeing. The human projection is then written from the same
	// committed task; a crash between the two writes leaves a stale projection
	// over a newer checkpoint, and Load takes status, contract, timeline, and
	// proof from the checkpoint, so the projection can never claim a
	// completion the checkpoint did not record.
	if err := s.writeFile(s.ProgressPath(), append(progressData, '\n')); err != nil {
		return err
	}
	if err := s.writeFile(s.TaskPath(), []byte(RenderMarkdown(t))); err != nil {
		// The checkpoint already committed, so this is not a rollback signal.
		// Keep the operation successful; the next checkpoint rewrites the
		// projection from the authoritative task.
		return nil
	}
	return nil
}

// Snapshot is what a load found on disk.
type Snapshot struct {
	// Task is the recovered task. When only the checkpoint exists it is built
	// from the checkpoint fields.
	Task Task
	// Progress is the checkpoint, zero when none was present.
	Progress Progress
	// Recovery classifies what the load could actually restore. It is derived,
	// never persisted, and empty when nothing was found.
	Recovery RecoveryReport
	// Found reports whether either artifact existed.
	Found bool
}

// Load reads the checkpoint and the projection.
//
// A corrupt checkpoint is reported but does not hide a readable projection: the
// returned Snapshot still carries the task parsed from task.md, so the caller
// can choose to recover from the human artifact. An unreadable projection with
// a valid checkpoint degrades the same way.
func (s *Store) Load() (Snapshot, error) {
	progress, progressFound, progressErr := s.LoadProgress()
	tm, mdFound, mdErr := s.LoadMarkdown()
	if !progressFound && !mdFound {
		return Snapshot{}, nil
	}

	t := tm
	if !mdFound || mdErr != nil {
		// Build a minimal task from the checkpoint so recovery is still
		// possible when the projection is gone.
		t = Task{ID: progress.TaskID, Status: progress.Status}
	}
	if progressFound && progressErr == nil {
		if progress.TaskID != "" {
			t.ID = progress.TaskID
		}
		t.Status = progress.Status
		t.Phase = progress.Phase
		t.NextAction = progress.NextAction
		if progress.Contract != nil {
			cloned := cloneContract(*progress.Contract)
			t.Contract = &cloned
			// The checkpoint is authoritative, so its contract supplies the
			// objective. A stale projection from an earlier task must not keep
			// describing a different intent after the checkpoint committed a
			// replacement.
			if objective := strings.TrimSpace(progress.Contract.Objective); objective != "" {
				t.Objective = objective
			}
		}
		if progress.Snapshot != nil {
			cloned := cloneSnapshot(*progress.Snapshot)
			t.Snapshot = &cloned
		}
		t.SpecAdvisory = progress.SpecAdvisory
		t.ReviewReason = progress.ReviewReason
		t.ReviewIssues = boundReviewIssues(progress.ReviewIssues)
		if len(progress.SourceHashes) > 0 {
			t.SourceHashes = make(map[string]string, len(progress.SourceHashes))
			for path, hash := range progress.SourceHashes {
				t.SourceHashes[path] = hash
			}
		}
		// The work proof is current only at an open review boundary.
		// A completed checkpoint drops it, exactly like the review reason.
		if progress.ReviewProof != nil && t.Status != StatusCompleted &&
			progress.ReviewProof.Tier.Valid() && progress.ReviewProof.Tier != agent.ProofNone {
			cloned := progress.ReviewProof.Clone()
			t.ReviewProof = &cloned
		} else {
			t.ReviewProof = nil
			progress.ReviewProof = nil
		}
		// A conclusion is current only at a review boundary and must carry
		// the vocabulary a durable record requires. An older or corrupt
		// checkpoint drops it rather than failing the whole task load: the
		// review reason still names the boundary.
		if progress.Conclusion != nil &&
			(t.Status == StatusNeedsReview || t.Status == StatusBlockedEnvironment) &&
			progress.Conclusion.Validate() == nil {
			cloned := *progress.Conclusion
			if cloned.FinalEvidence != nil {
				// An older or hand-edited checkpoint may carry an unbounded
				// final evidence pass; normalization on load keeps the
				// in-memory and next-written shapes bounded.
				normalized := cloned.FinalEvidence.Normalized()
				if normalized.Empty() {
					cloned.FinalEvidence = nil
				} else {
					cloned.FinalEvidence = &normalized
				}
			}
			t.Conclusion = &cloned
		} else {
			progress.Conclusion = nil
		}
		if t.Status == StatusCompleted {
			// A review reason is current state only while the review is open.
			// Older checkpoints may carry one after a completion; do not
			// resurrect resolved uncertainty in the human or model projection.
			t.ReviewReason = ""
			progress.ReviewReason = ""
			t.ReviewIssues = nil
			progress.ReviewIssues = nil
			t.ReviewProof = nil
			progress.ReviewProof = nil
			// The task-creation advisory is cleared by a proven completion:
			// checks passed and no drift was observed.
			t.SpecAdvisory = ""
			progress.SpecAdvisory = ""
		}
		if progress.CheckpointAt.After(t.UpdatedAt) {
			t.UpdatedAt = progress.CheckpointAt
		}
		if !progress.CreatedAt.IsZero() {
			t.CreatedAt = progress.CreatedAt
		}
		if progress.Context != nil {
			t.Context = progress.Context.Clone()
		}
		t.ActiveRole = progress.ActiveRole
		if !t.ActiveRole.Valid() {
			// A checkpoint written before the explicit field existed derives
			// the same value from its role contexts.
			t.ActiveRole = t.Context.LastRole()
		}
		t.ExecutionContract = progress.ExecutionContract.Normalize()
		if !t.ExecutionContract.Valid() {
			// A checkpoint written before the contract existed has no origin to
			// recover. Deriving from the last role is the conservative
			// migration path: it preserves the authority the task was actually
			// running under instead of inventing a stronger or weaker history.
			t.ExecutionContract = workspace.ContractFor(t.LastRole())
		}
		if progress.Plan != nil {
			clean, _, problem := sanitizePlan(progress.Plan)
			if clean == nil || problem != "" || clean.Goal == "" {
				t.ContextWarning = "task plan was not restored: " + firstNonEmpty(problem, "the plan is incomplete")
				progress.Plan = nil
			} else {
				t.Plan = clean
				progress.Plan = clean
			}
		}
		if progress.Runtime != nil {
			normalized := progress.Runtime.normalized(progress.CheckpointAt)
			if !normalized.Empty() {
				t.Runtime = &normalized
				progress.Runtime = &normalized
			} else {
				t.Runtime = nil
				progress.Runtime = nil
			}
		}
		if progress.Handoff != nil {
			// The handoff is checked against the real task, not the probe the
			// checkpoint loader used. Reconstruct the objective when the
			// projection is gone; the handoff's own copy is the only remaining
			// source. A later mismatch is then a real conflict and is dropped
			// with a diagnostic instead of leaving an unwritable task.
			if strings.TrimSpace(t.Objective) == "" {
				t.Objective = strings.TrimSpace(progress.Handoff.Objective)
			}
			clean, _, problem := sanitizeHandoff(progress.Handoff, t)
			if clean == nil {
				progress.HandoffProblem = problem
			} else {
				t.Handoff = clean
				progress.Handoff = clean
				if clean.Status == HandoffApplied && clean.To.Valid() {
					t.ActiveRole = clean.To
				}
				if clean.Status == HandoffInterrupted && !t.HasEvent(TimelineHandoff, clean.ID, string(clean.Status)) {
					t.AppendEvent(TimelineEvent{
						At:      clean.UpdatedAt,
						Kind:    TimelineHandoff,
						Role:    clean.From,
						Status:  string(clean.Status),
						Summary: "handoff interrupted on load: " + clean.From.Label() + " -> " + clean.To.Label(),
						Refs:    []string{clean.ID},
					})
				}
			}
		}
		if len(progress.Timeline) > 0 {
			clean, changes := sanitizeTimeline(progress.Timeline)
			progress.Timeline = clean
			t.Timeline = cloneTimeline(clean)
			progress.ContextDropped += changes
		}
		// The recorded role must be one the contract authorizes. A checkpoint
		// written while the runtime ignored the contract can carry a wider role
		// than the human ever granted (a FUZZ task resumed under a BUILD
		// default). The contract is the authority evidence; the role is a
		// projection of it, so the role is repaired, reported, and never
		// promoted. Otherwise the next continuation would silently restore the
		// escalated role.
		if t.ActiveRole.Valid() && t.ExecutionContract.Valid() && !t.ExecutionContract.PermitsRole(t.ActiveRole) {
			granted := t.TurnRole()
			progress.AuthorityProblem = fmt.Sprintf(
				"the recorded role %s is not authorized by the task contract (%s); restored %s",
				t.ActiveRole.Label(), t.ExecutionContract.String(), granted.Label())
			t.ActiveRole = granted
			progress.ActiveRole = granted
		}
		if progress.Completion != nil {
			problem := ""
			if t.Status != StatusCompleted {
				problem = "a completion proof exists for a non-completed task"
			} else if err := validateCompletionProofShape(*progress.Completion); err != nil {
				problem = err.Error()
			}
			if problem != "" {
				progress.CompletionProblem = problem
				progress.Completion = nil
			} else {
				cloned := progress.Completion.Clone()
				t.Completion = &cloned
			}
		}
		switch {
		case progress.ContextProblem != "":
			t.ContextWarning = "task context could not be restored: " + progress.ContextProblem
		case progress.HandoffProblem != "":
			t.ContextWarning = "task handoff was not restored: " + progress.HandoffProblem
		case progress.CompletionProblem != "":
			t.ContextWarning = "task completion proof was not restored: " + progress.CompletionProblem
		case progress.AuthorityProblem != "":
			t.ContextWarning = "task authority was repaired on load: " + progress.AuthorityProblem
		case progress.ContextDropped > 0:
			t.ContextWarning = fmt.Sprintf("%d task context record(s) were invalid and repaired or dropped on load", progress.ContextDropped)
		}
	}

	snap := Snapshot{Task: t, Progress: progress, Found: true}
	snap.Recovery = recoveryReport(progressFound, mdFound, progressErr, mdErr, progress, t)
	switch {
	case progressErr != nil:
		if t.ID != "" && t.ContextWarning == "" {
			t.ContextWarning = "task context was not restored: no readable progress checkpoint"
		}
		snap.Task = t
		return snap, progressErr
	case mdErr != nil:
		// The checkpoint was readable, so the structured task state is intact;
		// only the human projection was lost. Say that precisely instead of
		// implying the context itself was not restored.
		if t.ContextWarning == "" {
			t.ContextWarning = "the task projection could not be read; the checkpoint supplied the task state"
		}
		snap.Task = t
		return snap, mdErr
	case !progressFound:
		t.ContextWarning = "task context was not restored: no progress checkpoint"
		snap.Task = t
		return snap, nil
	}
	return snap, nil
}

// cloneTimeline deep-copies a sanitized event log.
func cloneTimeline(events []TimelineEvent) []TimelineEvent {
	if len(events) == 0 {
		return nil
	}
	out := make([]TimelineEvent, len(events))
	for i, event := range events {
		out[i] = event.Clone()
	}
	return out
}

// LoadProgress reads and validates the JSON checkpoint.
func (s *Store) LoadProgress() (Progress, bool, error) {
	data, err := os.ReadFile(s.ProgressPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Progress{}, false, nil
		}
		return Progress{}, false, fmt.Errorf("task: read %s: %w", s.ProgressPath(), err)
	}
	var progress Progress
	if err := json.Unmarshal(data, &progress); err != nil {
		return Progress{}, true, fmt.Errorf("%w: %v", ErrCorruptCheckpoint, err)
	}
	if progress.Version == 0 {
		return Progress{}, true, fmt.Errorf("%w: missing version", ErrCorruptCheckpoint)
	}
	if progress.Version > ProgressVersion {
		return progress, true, fmt.Errorf("%w: %d > %d", ErrCheckpointVersion, progress.Version, ProgressVersion)
	}
	if progress.TaskID == "" {
		return progress, true, fmt.Errorf("%w: empty task id", ErrCorruptCheckpoint)
	}
	if !progress.Status.Valid() {
		return progress, true, fmt.Errorf("%w: unknown status %q", ErrCorruptCheckpoint, progress.Status)
	}
	if progress.ActiveRole != "" && !progress.ActiveRole.Valid() {
		// The role is optional continuity metadata, not the task's identity.
		// Drop a damaged value and let the role-context fallback supply the
		// answer instead of making the whole checkpoint unreadable.
		progress.ActiveRole = ""
	}
	if progress.Context != nil {
		if progress.Context.Version > ContextVersion {
			progress.ContextProblem = fmt.Sprintf("context version %d is newer than this build supports (%d)", progress.Context.Version, ContextVersion)
			progress.Context = nil
		} else {
			clean, changes := progress.Context.Sanitize(progress.TaskID)
			progress.ContextDropped = changes
			if clean.Empty() {
				progress.Context = nil
			} else {
				progress.Context = &clean
			}
		}
	}
	if progress.Handoff != nil {
		probe := Task{ID: progress.TaskID, Objective: progress.Handoff.Objective}
		if progress.Context != nil {
			probe.Context = progress.Context.Clone()
		}
		clean, changes, problem := sanitizeHandoff(progress.Handoff, probe)
		progress.ContextDropped += changes
		if clean == nil {
			progress.Handoff = nil
			progress.HandoffProblem = problem
		} else {
			progress.Handoff = clean
			progress.HandoffProblem = problem
		}
	}
	return progress, true, nil
}

// LoadMarkdown reads and parses the projection.
func (s *Store) LoadMarkdown() (Task, bool, error) {
	data, err := os.ReadFile(s.TaskPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Task{}, false, nil
		}
		return Task{}, false, fmt.Errorf("task: read %s: %w", s.TaskPath(), err)
	}
	t, err := ParseMarkdown(string(data))
	if err != nil {
		return Task{}, true, err
	}
	return t, true, nil
}

// writeFileAtomic writes data to path via a temp file in the same directory.
//
// The temp file must share the directory: rename is only atomic within one
// filesystem, and a temp in /tmp would turn the install into a cross-device
// copy that a crash could truncate.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("task: create temp for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("task: write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("task: close %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("task: install %s: %w", path, err)
	}
	return nil
}

// NormalizeRecovered returns a task ready to resume, or the task unchanged
// when it needs no adjustment.
//
// A task left RUNNING on disk means the process stopped without a terminal
// transition — a crash, a kill, a closed terminal. It is restored as PAUSED,
// never COMPLETED: the runtime has no evidence the objective was reached, and
// claiming success would be a lie. A task already paused stays paused, and a
// terminal task is returned untouched.
func NormalizeRecovered(t Task) Task {
	if t.Status == StatusRunning || t.Status == StatusPending {
		t.Status = StatusPaused
	}
	return t
}
