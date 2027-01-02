package cognition

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// Stage is the projected position of a task in its evidence lifecycle.
//
// It is not a workflow instruction. It describes what the current evidence can
// support: more exploration, an action, a verification, an answer, or nothing
// further. Candidate selection reads it; the model still chooses the specific
// action.
type Stage string

// Task stages.
const (
	// StageExplore means required evidence is missing.
	StageExplore Stage = "explore"
	// StageAct means the evidence supports the requested action.
	StageAct Stage = "act"
	// StageVerify means a change or execution needs a successful check.
	StageVerify Stage = "verify"
	// StageAnswer means an informational task has enough evidence to answer.
	StageAnswer Stage = "answer"
	// StageComplete means the objective's evidence conditions are satisfied.
	StageComplete Stage = "complete"
	// StageBlocked means no further progress is possible in this run.
	StageBlocked Stage = "blocked"
)

// SufficiencyState is whether the current evidence can support progress.
type SufficiencyState string

// Sufficiency verdicts.
const (
	// Sufficient means the current objective can proceed.
	Sufficient SufficiencyState = "SUFFICIENT"
	// Insufficient means required evidence is missing.
	Insufficient SufficiencyState = "INSUFFICIENT"
	// Conflicting means observations disagree and must be resolved.
	Conflicting SufficiencyState = "CONFLICTING"
	// Blocked means the run cannot make progress.
	Blocked SufficiencyState = "BLOCKED"
)

// BlockKind explains why sufficiency is blocked, so the projection can choose
// between keeping a truthful observation surface and closing every action.
type BlockKind string

// Block kinds.
const (
	// BlockNone means the task is not blocked.
	BlockNone BlockKind = ""
	// BlockBudget means the root grant is exhausted.
	BlockBudget BlockKind = "budget"
	// BlockUnauthorizedMutation means a change occurred under an objective that
	// did not permit one.
	BlockUnauthorizedMutation BlockKind = "unauthorized_mutation"
	// BlockScopeViolation means a change fell outside the requested scope.
	BlockScopeViolation BlockKind = "scope_violation"
	// BlockCapabilityFailure means a required capability failed and the
	// remaining evidence cannot satisfy the objective. No further tool can
	// make progress, so the next request is for an answer or a review report.
	BlockCapabilityFailure BlockKind = "capability_failure"
	// BlockProgressStalled means consecutive completed turns did not advance
	// the task: no change, verification, requirement, or explicit blocker
	// moved the evidence boundary. The next request is a report or review,
	// not another observation. It is a semantic bound, not a resource bound.
	BlockProgressStalled BlockKind = "progress_stalled"
	// BlockActionRefused means the model kept attempting a workspace change
	// that was refused by policy/approval or failed at the tool. There is no
	// change to verify, so the truthful next request names the edit failure,
	// not a missing check.
	BlockActionRefused BlockKind = "action_refused"
	// BlockVerificationStalled means a change waited for a check that the run
	// could not establish within its bounded window. The missing evidence is
	// verification, not general progress; the stop reason must not collapse it
	// into "no meaningful task progress".
	BlockVerificationStalled BlockKind = "verification_stalled"
	// BlockEnvironmentBlocker means repeated verification attempts failed on a
	// pre-existing missing path outside the current change. Re-running the same
	// full workspace check cannot resolve the environment defect.
	BlockEnvironmentBlocker BlockKind = "environment_blocker"
	// BlockCandidateAmbiguity means more than one enumerated target reproduced
	// the defect, or the request did not identify which component to repair.
	// Selecting one would be an unjustified guess.
	BlockCandidateAmbiguity BlockKind = "candidate_ambiguity"
	// BlockNoDefectReproduced means every enumerated target passed the defect
	// check. A change would be unwarranted because the requested defect was
	// not observed.
	BlockNoDefectReproduced BlockKind = "no_defect_reproduced"
)

// MaxConsecutiveNoProgress is the semantic circuit breaker for a run that keeps
// observing without changing the task.
//
// A turn is progress when it applies a change, observes a successful check,
// changes the sufficiency stage or the unmet requirements, or establishes an
// explicit blocker. At an action boundary (a mutation or execution objective in
// explore or act), a command that finished is also progress: an opaque
// interpreter or a build can change the workspace without naming a target, so
// the runtime cannot require attribution it does not have. The pre-action
// window bounds that phase instead, the same way MaxVerifyObservationTurns owns
// the verification wait. During the verification stage, new evidence alone is
// not progress: the task already has a change waiting for its check, and
// another read cannot close that obligation. That wait is bounded by
// MaxVerifyObservationTurns, which restarts on a new change; this counter must
// not also count the same turns against a smaller bound. The bound is
// deliberately independent of the model-turn budget; it stops the
// repeated-observation shape long before a resource cap would, while a task
// that keeps changing state is never stopped by this counter.
const MaxConsecutiveNoProgress = 4

// PreActionObservationFloor is the smallest window of model turns a change or
// an execution may spend observing before it is applied.
//
// The number of projections a change needs is a property of the project, not of
// the runtime: a page, its script and a 38 KB stylesheet are three files read in
// several windows before the first edit, and a single-file change may need only
// one. A fixed small window therefore ends legitimate work at the moment the
// model is about to act, which is the one failure a task bound must not create.
// The floor keeps an unmetered run finite without pretending to know how much
// reading a patch needs.
const PreActionObservationFloor = 24

// PreActionObservationAllowance returns how many projections may be spent
// observing before the requested change or execution is applied.
//
// The window is derived from the enclosing grant snapshot: at most half of the
// model turns available when the shape was built may be spent at a boundary
// whose deliverable is an action. That keeps the bound finite and proportional,
// so a long first pass over a real project is not cut short by a constant
// unrelated to its size, while the observation phase can never consume the
// whole grant. A grant too tight to hold the floor is its own bound. Callers
// evaluate it against the shape's grant snapshot, not against a locally folded
// running remainder: recomputing from the shrinking remainder while
// observations accrue makes the threshold move with the run and closes a tight
// grant before the action turn.
//
// Only a turn that did nothing but observe spends the window. A turn that ran a
// command is an action attempt: the runtime cannot tell whether an opaque
// program changed the workspace, so counting it as an observation would let it
// claim the change was never applied after the file was already rewritten (a
// recorded run was closed that way at 34 turns). Execution-only loops remain
// bounded by the model-turn grant.
func PreActionObservationAllowance(shape TaskShape) int {
	remaining := shape.Budget.MaxTurns - shape.Budget.TurnsUsed
	if remaining <= 0 {
		return PreActionObservationFloor
	}
	if half := remaining / 2; half > PreActionObservationFloor {
		return half
	}
	return min(PreActionObservationFloor, remaining)
}

// MaxConclusionObservationTurns bounds how long a completed investigation may
// keep reading before it records its verdict. The first two source
// observations establish the frontier; this window allows the model to close
// remaining concrete facts, but does not let another repository survey replace
// the terminal conclusion. An end-to-end order investigation needed more than
// six distinct source reads to reach the catalogue reservation implementation;
// the bound stays finite while leaving room for the closing evidence chain.
const MaxConclusionObservationTurns = 10

// ConclusionObservationAllowance bounds the conclusion window by the remaining
// grant. A forced conclusion is not the deliverable: answer synthesis is a
// separate turn, and the model may need one refused progress observation to
// understand that the window is closed. Leave three turns so a forced
// conclusion, one correction, and the answer all fit.
func ConclusionObservationAllowance(shape TaskShape) int {
	remaining := shape.Budget.MaxTurns - shape.Budget.TurnsUsed
	if remaining <= 0 {
		return MaxConclusionObservationTurns
	}
	if remaining-3 < MaxConclusionObservationTurns {
		return max(0, remaining-3)
	}
	return MaxConclusionObservationTurns
}

// MaxInvestigationObservationTurns bounds a read-only informational
// investigation independently of how many distinct files it finds. Novelty is
// progress, but an audit that keeps reading for dozens of turns without closing
// its frontier is a runaway: the user pays for every model turn and the answer
// boundary never arrives. The ceiling is derived from the remaining grant,
// leaving room for a forced conclusion and the final answer.
const MaxInvestigationObservationTurns = 24

// MaxInvestigationWallTime bounds the wall-clock span of one read-only
// informational investigation before the runtime forces the terminal
// conclusion. A model that batches many reads per turn can stay under a turn
// count while still spending many minutes and large context; this bound makes
// the investigation finite in time as well as turns.
const MaxInvestigationWallTime = 5 * time.Minute

// MaxInvestigationNoProgressTurns bounds consecutive completed turns that add
// no new evidence. Re-reading the same files, repeating controls, or cycling
// through bookkeeping is not investigation progress; once the streak reaches
// this bound the runtime forces the terminal conclusion instead of letting the
// loop run to the generic turn limit.
const MaxInvestigationNoProgressTurns = 8

// InvestigationObservationAllowance returns how many completed turns one
// read-only informational investigation may spend before the runtime forces the
// terminal conclusion. A tight grant keeps three turns for the verdict and its
// answer.
func InvestigationObservationAllowance(shape TaskShape) int {
	remaining := shape.Budget.MaxTurns - shape.Budget.TurnsUsed
	if remaining <= 0 {
		return MaxInvestigationObservationTurns
	}
	if remaining-3 < MaxInvestigationObservationTurns {
		return max(0, remaining-3)
	}
	return MaxInvestigationObservationTurns
}

// MaxVerifyObservationTurns is the default verification-boundary budget. A
// change is new work and restarts the window; without one, another turn cannot
// establish the pending verification, whether the model is still reading or
// repeating a failing check. This is the sole bound at that boundary, so the
// generic no-progress counter does not close the surface first. Live browser
// verification needs setup plus act/assert steps, so the default leaves enough
// room for that sequence while still bounding a loop; hosts may override it
// through ProjectorOptions.VerificationTurns.
const MaxVerifyObservationTurns = 5

// MaxVerificationActionTurns bounds how long the model may keep observing
// after the runtime has supplied a selector-based verification candidate and
// the check path. It is not a second verification budget: a real check or a
// change resets it, and MaxVerifyObservationTurns still bounds repeated check
// attempts. The window exists because a run can list candidates and then keep
// surveying; the candidate is enough information to construct the check, so
// further observation is path divergence, not evidence acquisition.
const MaxVerificationActionTurns = 3

// MaxQuarantineProbeTurns is the default read-only probe budget granted when
// the verification window closes on a timing flake instead of a contract gap.
//
// A flake is a check that failed while observing a live target whose state
// moved between attempts. Hard-locking the whole surface at that point spends
// the pause on a condition another observation can settle. The quarantine
// therefore withholds only the side-effecting capabilities (the mutation in
// progress) and offers the observation and probe surface for this bounded
// number of requests. A probe that establishes the missing evidence releases
// the quarantine; a spent budget escalates to the ordinary review boundary
// with the same terminal conclusion. Hosts may override it through
// ProjectorOptions.QuarantineProbes.
const MaxQuarantineProbeTurns = 3

// MaxRepairTurns is the default edit/repair phase budget: how many repair
// mutations may follow a failed verification attempt before the runtime closes
// the mutation surface. It is deliberately independent of
// MaxVerifyObservationTurns: each accepted repair restarts the verification
// window in full, and spending the repair budget hands the remaining work to a
// final verification pass instead of letting repair cycles starve the check.
const MaxRepairTurns = 8

// MaxFailedActionTurns bounds consecutive turns that attempted a workspace
// change and had every attempt refused or fail. It is deliberately small: an
// approval denial or a stale edit anchor cannot be repaired by repeating the
// same call, and the verification window does not own this failure.
const MaxFailedActionTurns = 3

// MaxConclusionAttempts bounds a provisional conclusion that names the same
// unresolved code coordinate. It lives with the other semantic bounds because
// it closes an investigation attempt, not a resource grant.
const MaxConclusionAttempts = 3

// VerificationRecord is one successful check at a run position.
type VerificationRecord struct {
	Position    int
	Check       contract.VerificationCheck
	Class       agent.VerificationClass
	Scopes      []string
	Target      agent.TargetIdentity
	CandidateID string
	// Reference is the user artifact the check bound its candidate to. A
	// reference-bound observation is the request's own disambiguation: it
	// scopes candidate arbitration to the components matched against that
	// artifact instead of every component the enumeration happened to find.
	Reference string
	// TaskSpecific marks a repository check-script receipt accepted only for
	// metadata-only mutations.
	TaskSpecific bool
	// Tier is the evidence tier the producer recorded.
	Tier contract.VerificationTier
	// Temporal carries a bounded observation window for a temporal check.
	Temporal *agent.TemporalEvidence
	// Adversarial carries the negative evidence of an adversarial check.
	Adversarial *agent.AdversarialEvidence
	// Layout carries the measured geometry of a browser geometry check.
	Layout *agent.LayoutEvidence
}

// SatisfiesTier reports whether this record establishes the required tier.
func (r VerificationRecord) SatisfiesTier(tier contract.VerificationTier, adversarial contract.AdversarialKind) bool {
	return agent.VerificationTierSatisfied(tier, adversarial, r.Temporal, r.Adversarial)
}

// ExecutionState is the runtime's summary of what the run has done.
//
// It is derived from tool outcomes, never from model narration. It is used for
// projection and sufficiency; the completion evaluator remains the authority
// on whether a task is PROVEN.
type ExecutionState struct {
	// ToolCalls counts the outcomes observed.
	ToolCalls int
	// FailedActions counts failed outcomes.
	FailedActions int
	// Mutated reports a definite repository change.
	Mutated bool
	// MutatedPaths are the attributable changed paths.
	MutatedPaths []string
	// MutatedUnattributed reports a mutation whose path could not be named.
	MutatedUnattributed bool
	// UntransactedMutation reports a definite mutation performed outside an
	// agent-tx transaction. The adversarial transaction tier requires false.
	UntransactedMutation bool
	// LastMutation is the outcome position of the last change.
	LastMutation int
	// LastVerification is the outcome position of the last successful check.
	LastVerification int
	// FirstMutation is the outcome position of the first definite change or
	// write-capable execution, or -1. A defect diagnosis must precede it.
	FirstMutation int
	// Diagnosed reports that a failed observation established the target's
	// defect before the change.
	Diagnosed bool
	// DiagnosisTargets are the distinct target identities observed failing.
	// Multiple targets before a change are ambiguous, not a licence to pick.
	DiagnosisTargets []string
	// LastExecution is the outcome position of the last successful terminal
	// process.
	LastExecution int
	// VerifiedAfterMutation reports a successful check after the last change.
	VerifiedAfterMutation bool
	// VerifiedAfterExecution reports a successful check after the last
	// successful execution.
	VerifiedAfterExecution bool
	// Executed reports a successful terminal process.
	Executed bool
	// ActionExecuted reports a finished process that was not a pure read-only
	// observation, so the summary describes a possibly mutating command rather
	// than repository inspection.
	ActionExecuted bool
	// RuntimeObserved reports a live project runtime: a service reached
	// readiness, at least one check passed against it while it was alive, and
	// it did not exit. It is the observation a runtime execution objective
	// requires; Executed alone is not enough for it.
	RuntimeObserved bool
	// BackgroundStarted reports a detached job that has not been collected.
	BackgroundStarted bool
	// PendingFailures counts unrecovered failures per tool.
	PendingFailures map[string]int
	// Verifications records the successful checks in run order.
	Verifications []VerificationRecord
	// Diagnoses records the failed checks that observed a defect.
	Diagnoses []VerificationRecord
	// Candidates are the plausible components the last enumeration observed.
	Candidates []agent.TargetCandidate
	// CandidatesTruncated reports that the last target enumeration stopped at
	// its candidate or file bound before exhausting the workspace. A bounded
	// set is not an exhaustive one: a passing set does not prove the defect is
	// absent.
	CandidatesTruncated bool
}

// DiagnosedClass reports whether a failing observation of the required class
// established a target's defect. A weaker or different class is not a
// reproduction of the claimed defect: a motion sample cannot prove a coverage
// gap, and an unrelated animation's failure is not the requested target's
// diagnosis.
func (e ExecutionState) DiagnosedClass(required agent.VerificationClass) bool {
	for _, diagnosis := range e.Diagnoses {
		if diagnosis.Class.CoversClass(required) {
			return true
		}
	}
	return false
}

// DiagnosisTargetsFor returns the distinct target identities observed failing
// with a class that covers required. It is the class-scoped counterpart of
// DiagnosisTargets, which counts every diagnosis regardless of what it
// observed.
func (e ExecutionState) DiagnosisTargetsFor(required agent.VerificationClass) []string {
	var out []string
	for _, diagnosis := range e.Diagnoses {
		if !diagnosis.Class.CoversClass(required) {
			continue
		}
		if key := diagnosis.Target.Key(); key != "" {
			out = appendUnique(out, key)
		}
	}
	return out
}

// DiagnosedClassBeforeMutation reports whether a failing observation of the
// required class was made before the first change. A baseline or defect
// observation made after the edit cannot establish what the pre-change state
// was.
func (e ExecutionState) DiagnosedClassBeforeMutation(required agent.VerificationClass) bool {
	for _, diagnosis := range e.Diagnoses {
		if !diagnosis.Class.CoversClass(required) {
			continue
		}
		if e.FirstMutation < 0 || diagnosis.Position < e.FirstMutation {
			return true
		}
	}
	return false
}

// DiagnosisTargetsBeforeMutation returns the distinct targets observed failing
// before the first change. Multiple targets are an ambiguity, not a licence to
// pick one.
func (e ExecutionState) DiagnosisTargetsBeforeMutation(required agent.VerificationClass) []string {
	var out []string
	for _, diagnosis := range e.Diagnoses {
		if !diagnosis.Class.CoversClass(required) {
			continue
		}
		if e.FirstMutation >= 0 && diagnosis.Position >= e.FirstMutation {
			continue
		}
		if key := diagnosis.Target.Key(); key != "" {
			out = appendUnique(out, key)
		}
	}
	return out
}

// SummarizeExecution folds completed turns into an ExecutionState.
func SummarizeExecution(turns []agent.Turn) ExecutionState {
	state := ExecutionState{
		LastMutation:     -1,
		FirstMutation:    -1,
		LastVerification: -1,
		LastExecution:    -1,
		PendingFailures:  map[string]int{},
	}
	position := 0
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			state.ToolCalls++
			if len(outcome.Result.Candidates) > 0 {
				for _, candidate := range outcome.Result.Candidates {
					duplicate := false
					for _, existing := range state.Candidates {
						if existing.ID == candidate.ID {
							duplicate = true
							break
						}
					}
					if !duplicate {
						state.Candidates = append(state.Candidates, candidate)
					}
				}
			}
			if outcome.ToolName == "targets" {
				if truncated, ok := detailsMap(outcome.Result.Details)["truncated"].(bool); ok {
					state.CandidatesTruncated = truncated
				}
			}
			if diagnosis := outcome.Result.Diagnosis; diagnosis != nil && !outcome.Refused() {
				state.Diagnosed = true
				if key := diagnosis.Target.Key(); key != "" {
					state.DiagnosisTargets = appendUnique(state.DiagnosisTargets, key)
				}
				state.Diagnoses = append(state.Diagnoses, VerificationRecord{
					Position: position, Check: diagnosis.EffectiveCheck(),
					Class: diagnosis.Class.EffectiveClass(), Target: diagnosis.Target,
					CandidateID: diagnosis.CandidateID, Reference: diagnosis.Reference,
					Layout: diagnosis.Layout.Clone(),
				})
			}
			if outcome.Result.IsError {
				if !outcome.Refused() && !outcome.Result.NegativeObservation() {
					state.FailedActions++
					state.PendingFailures[outcome.ToolName]++
				}
				position++
				continue
			}
			definite := outcome.Result.Mutates || (outcome.Authorization != nil && outcome.Authorization.Mutates)
			if len(outcome.Result.StagedChanges) > 0 && !outcome.Result.IsError {
				definite = true
				for _, change := range outcome.Result.StagedChanges {
					if path := cleanPath(change.Path); path != "" {
						state.MutatedPaths = appendUnique(state.MutatedPaths, path)
					} else {
						state.MutatedUnattributed = true
					}
				}
			}
			if definite {
				state.Mutated = true
				state.LastMutation = position
				if outcome.Result.TransactionOutcome == "" && outcome.Result.TransactionID == "" &&
					len(outcome.Result.StagedChanges) == 0 {
					state.UntransactedMutation = true
				}
				if state.FirstMutation < 0 {
					state.FirstMutation = position
				}
				paths := outcome.Result.AffectedPaths
				if len(paths) == 0 {
					if path := outcomePath(outcome); path != "" {
						paths = []string{path}
					}
				}
				if len(paths) == 0 && len(outcome.Result.StagedChanges) == 0 {
					state.MutatedUnattributed = true
				}
				for _, path := range paths {
					if cleaned := cleanPath(path); cleaned != "" {
						state.MutatedPaths = appendUnique(state.MutatedPaths, cleaned)
					}
				}
			}
			if outcome.Result.Executes && outcome.Result.Finished {
				state.Executed = true
				state.LastExecution = position
				check := outcome.Result.Verifies || outcome.Result.Diagnosis != nil
				if !outcome.Result.Observation && !check {
					state.ActionExecuted = true
					if state.FirstMutation < 0 && !outcome.ReadOnly() {
						state.FirstMutation = position
					}
				}
			}
			if outcome.Result.Runtime != nil {
				state.RuntimeObserved = true
				state.Executed = true
				state.LastExecution = position
			}
			if outcome.Result.Executes && !outcome.Result.Finished {
				state.BackgroundStarted = true
			}
			verificationAccepted := outcome.Result.Verifies
			if verificationAccepted && outcome.Result.Verification != nil &&
				outcome.Result.Verification.TaskSpecific &&
				(state.MutatedUnattributed || !agent.MetadataOnlyPaths(state.MutatedPaths)) {
				verificationAccepted = false
			}
			if verificationAccepted {
				state.Executed = true
				state.LastVerification = position
				record := VerificationRecord{
					Position:     position,
					Check:        outcome.Result.Verification.EffectiveCheck(),
					Class:        outcome.Result.Verification.Class.EffectiveClass(),
					Target:       outcome.Result.Verification.Target,
					CandidateID:  outcome.Result.Verification.CandidateID,
					Reference:    outcome.Result.Verification.Reference,
					TaskSpecific: outcome.Result.Verification.TaskSpecific,
					Tier:         outcome.Result.Verification.Tier,
					Layout:       outcome.Result.Verification.Layout.Clone(),
				}
				if outcome.Result.Verification.Temporal != nil {
					copied := *outcome.Result.Verification.Temporal
					record.Temporal = &copied
				}
				if outcome.Result.Verification.Adversarial != nil {
					copied := *outcome.Result.Verification.Adversarial
					record.Adversarial = &copied
				}
				for _, scope := range outcome.Result.Verification.Scopes {
					if scope.All {
						record.Scopes = append(record.Scopes, "*")
						continue
					}
					record.Scopes = append(record.Scopes, scope.Path)
				}
				state.Verifications = append(state.Verifications, record)
				// A successful check proves the current final state is sound,
				// so earlier failures no longer block the next action.
				state.PendingFailures = map[string]int{}
			}
			if state.PendingFailures[outcome.ToolName] > 0 {
				// A later success of the same capability supersedes its earlier
				// failures, regardless of how many failed probes preceded it.
				delete(state.PendingFailures, outcome.ToolName)
			}
			position++
		}
	}
	sort.Strings(state.MutatedPaths)
	state.VerifiedAfterMutation = state.Mutated && state.LastVerification >= state.LastMutation
	state.VerifiedAfterExecution = state.LastExecution >= 0 && state.LastVerification >= state.LastExecution
	return state
}

// ExecutionFromEvidence reconstructs the durable execution state from the
// evidence a task has observed.
//
// A resumed run starts with no live turns, but its evidence still records the
// change a prior run applied and any check that followed it. Deriving the
// execution state from that evidence is what keeps a continuation in the
// verification stage instead of treating the task as if nothing had happened.
// The reconstruction is deliberately conservative: an item is a change only
// when it was recorded as a mutation, and a check only when it carries the
// verification marker the producing command reported.
func ExecutionFromEvidence(state *EvidenceState) ExecutionState {
	out := ExecutionState{
		LastMutation:     -1,
		FirstMutation:    -1,
		LastVerification: -1,
		LastExecution:    -1,
		PendingFailures:  map[string]int{},
	}
	if state == nil {
		return out
	}
	// A journal item from before the explicit-mutation rule may sit before a
	// baseline even though a later tool outcome attributed the same path. The
	// explicit outcome is the observation order; ignore the stale fallback.
	explicitMutationPaths := map[string]bool{}
	for _, item := range state.Items {
		if !strings.HasPrefix(item.ID, "mutation:") || strings.HasPrefix(item.ID, "mutation:journal:") {
			continue
		}
		path := cleanPath(item.Source.Path)
		if path != "" {
			explicitMutationPaths[path] = true
		}
	}
	out.Candidates = append([]agent.TargetCandidate(nil), state.Candidates...)
	out.CandidatesTruncated = state.CandidatesTruncated
	metadataOnly := state.metadataOnlyMutation()
	for _, item := range state.Items {
		if item.Status == StatusRequired || item.Status == StatusUnknown {
			continue
		}
		out.ToolCalls++
		switch {
		case isMutationEvidence(item):
			path := cleanPath(item.Source.Path)
			if path == "" && strings.HasPrefix(item.ID, "mutation:journal:") {
				path = cleanPath(strings.TrimPrefix(item.ID, "mutation:journal:"))
			}
			if strings.HasPrefix(item.ID, "mutation:journal:") && explicitMutationPaths[path] {
				continue
			}
			out.Mutated = true
			out.LastMutation = maxInt(out.LastMutation, item.Seq)
			if item.Source.Untransacted {
				out.UntransactedMutation = true
			}
			if out.FirstMutation < 0 || item.Seq < out.FirstMutation {
				out.FirstMutation = item.Seq
			}
			if path != "" {
				out.MutatedPaths = appendUnique(out.MutatedPaths, path)
			} else {
				out.MutatedUnattributed = true
			}
		case strings.HasPrefix(item.ID, "diagnosis:"):
			out.Diagnosed = true
			if item.Source.Target != "" {
				out.DiagnosisTargets = appendUnique(out.DiagnosisTargets, item.Source.Target)
			}
			out.Diagnoses = append(out.Diagnoses, VerificationRecord{
				Position: item.Seq, Class: agent.VerificationClass(item.Source.Class).EffectiveClass(),
				Target:      persistedTargetIdentity(item.Source.Target),
				CandidateID: item.Source.CandidateID, Reference: item.Source.Reference,
				Layout: item.Source.Layout.Clone(),
			})
		case isVerificationEvidenceItem(item):
			if item.Source.TaskSpecific && !metadataOnly {
				break
			}
			check := contract.VerificationCheck(item.Source.Check)
			if check == "" {
				check = contract.CheckAny
			}
			class := agent.VerificationClass(item.Source.Class)
			if class == "" {
				// Legacy checkpoints did not record the observation class. A
				// test kind is still an executed check; everything else is the
				// conservative static reading.
				if check == contract.CheckTest {
					class = agent.VerificationTest
				} else {
					class = agent.VerificationStatic
				}
			}
			scope := item.Source.Scope
			record := VerificationRecord{
				Position: item.Seq, Check: check, Class: class.EffectiveClass(),
				Target:      persistedTargetIdentity(item.Source.Target),
				CandidateID: item.Source.CandidateID, Reference: item.Source.Reference,
				TaskSpecific: item.Source.TaskSpecific,
				Tier:         contract.VerificationTier(item.Source.Tier),
				Layout:       item.Source.Layout.Clone(),
			}
			if item.Source.Temporal != nil {
				copied := *item.Source.Temporal
				record.Temporal = &copied
			}
			if item.Source.Adversarial != nil {
				copied := *item.Source.Adversarial
				record.Adversarial = &copied
			}
			if scope != "" {
				record.Scopes = append(record.Scopes, scope)
			}
			out.Verifications = append(out.Verifications, record)
			out.LastVerification = maxInt(out.LastVerification, item.Seq)
		}
		if item.Executed {
			out.Executed = true
			// The durable schema does not distinguish a read-only inspection
			// from an opaque command; keep the conservative action summary.
			out.ActionExecuted = true
			out.LastExecution = maxInt(out.LastExecution, item.Seq)
		}
		if item.Runtime {
			out.RuntimeObserved = true
			out.Executed = true
			out.ActionExecuted = true
			out.LastExecution = maxInt(out.LastExecution, item.Seq)
		}
		if strings.HasPrefix(item.ID, "background:") {
			out.BackgroundStarted = true
		}
	}
	// A successful check after a failure recovered it: the final state was
	// observed sound, so the earlier failure no longer blocks the next action.
	// This is the durable counterpart of SummarizeExecution's live rule. Without
	// it a resumed task reconstructed an old failure from the ledger and
	// reported NEEDS_REVIEW even though every later check passed.
	for _, failure := range state.FailureState().Records {
		if failure.Failures == 0 {
			continue
		}
		if failure.Seq > 0 && out.LastVerification >= failure.Seq {
			continue
		}
		out.PendingFailures[failure.Tool] = failure.Failures
	}
	sort.Strings(out.MutatedPaths)
	out.VerifiedAfterMutation = out.Mutated && out.LastVerification >= out.LastMutation
	out.VerifiedAfterExecution = out.LastExecution >= 0 && out.LastVerification >= out.LastExecution
	if state.ReworkOpen() {
		// The user asked for further work after the last change. That change
		// answered an earlier request; it cannot complete this one. Keep the
		// observation history (and any diagnosis) so the model still knows
		// what was done, but require a new change before verification can
		// close the task again.
		out.Mutated = false
		out.MutatedPaths = nil
		out.MutatedUnattributed = false
		out.LastMutation = -1
		out.VerifiedAfterMutation = false
		out.Executed = false
		out.RuntimeObserved = false
		out.LastExecution = -1
		out.VerifiedAfterExecution = false
	}
	return out
}

// persistedTargetIdentity reconstructs a TargetIdentity from the durable
// Source.Target key. The key keeps kind, modality, primary, and viewport; the
// modality is load-bearing because an interaction assertion and a page-open
// observation must not satisfy the same requirement. Legacy targets that are
// not in key form stay opaque under the "persisted" family.
func persistedTargetIdentity(raw string) agent.TargetIdentity {
	parts := strings.Split(raw, "\x00")
	if len(parts) == 4 && strings.TrimSpace(parts[0]) != "" {
		return agent.TargetIdentity{
			Kind:     parts[0],
			Modality: parts[1],
			Primary:  parts[2],
			Viewport: parts[3],
		}
	}
	return agent.TargetIdentity{Kind: "persisted", Primary: raw}
}

func isMutationEvidence(item EvidenceItem) bool {
	return strings.HasPrefix(item.ID, "mutation:")
}

func isVerificationEvidenceItem(item EvidenceItem) bool {
	return item.Source.Check != "" || strings.HasPrefix(item.ID, "verification:")
}

func maxInt(a, b int) int {
	if b > a {
		return b
	}
	return a
}

// unsatisfiedObservation returns the strongest observation class the contract
// requires that no successful check after the last relevant change observed.
//
// It is the execution-frontier half of the completion rule: the model must not
// answer while the required modality is still missing, because another check
// could produce it.
// syntheticAdversarialRequirement evaluates the adversarial properties the
// runtime knows from its own accounting: no mutation escaped the requested
// scope, and no mutation occurred outside a transaction. Secret leakage and
// negative assertions still require explicit adversarial evidence from a
// check.
func syntheticAdversarialRequirement(requirement contract.VerificationRequirement, shape TaskShape, execution ExecutionState) (string, bool) {
	if requirement.EffectiveTier() != contract.TierAdversarial {
		return "", false
	}
	switch requirement.EffectiveAdversarial() {
	case contract.AdversarialScope:
		if shape.Mutation.Workspace || len(shape.Mutation.Paths) == 0 {
			return "no change escaped the requested scope", true
		}
		if execution.MutatedUnattributed {
			return "", false
		}
		for _, path := range execution.MutatedPaths {
			clean := strings.TrimPrefix(strings.TrimSpace(path), "./")
			if clean == "" {
				continue
			}
			allowed := false
			for _, base := range shape.Mutation.Paths {
				base = strings.Trim(strings.TrimPrefix(strings.TrimSpace(base), "./"), "/")
				if base == "" {
					continue
				}
				if clean == base || strings.HasPrefix(clean, base+"/") {
					allowed = true
					break
				}
			}
			if !allowed {
				return "", false
			}
		}
		return "no change escaped the requested scope", true
	case contract.AdversarialTransaction:
		if execution.UntransactedMutation {
			return "", false
		}
		return "no mutation occurred outside a transaction", true
	default:
		return "", false
	}
}

// verificationTierKey is the stable proof key for a tier requirement.
func verificationTierKey(requirement contract.VerificationRequirement) string {
	key := "verification:" + string(requirement.EffectiveTier())
	if requirement.EffectiveTier() == contract.TierAdversarial &&
		requirement.EffectiveAdversarial() != contract.AdversarialAny {
		key += ":" + string(requirement.EffectiveAdversarial())
	}
	return key
}

// tierRequirementReason explains the missing tier evidence in task terms.
func tierRequirementReason(requirement contract.VerificationRequirement) string {
	switch requirement.EffectiveTier() {
	case contract.TierTemporal:
		return "a bounded temporal observation (a settled polling window) has not followed the change"
	case contract.TierAdversarial:
		switch requirement.EffectiveAdversarial() {
		case contract.AdversarialSecrets:
			return "adversarial evidence that no secret leaked has not followed the change"
		case contract.AdversarialScope:
			return "adversarial evidence that no change escaped the requested scope has not followed the change"
		case contract.AdversarialTransaction:
			return "adversarial evidence that no mutation occurred outside a transaction has not followed the change"
		default:
			return "a passed adversarial check has not followed the change"
		}
	default:
		return "the requested verification tier has not followed the change"
	}
}

// unsatisfiedTierRequirement returns the first non-invariant tier requirement
// with no satisfying evidence after the relevant anchor.
func unsatisfiedTierRequirement(shape TaskShape, execution ExecutionState) (contract.VerificationRequirement, bool) {
	anchor := execution.LastMutation
	if shape.Kind == contract.ObjectiveExecution && execution.LastExecution > anchor {
		anchor = execution.LastExecution
	}
	if anchor < 0 {
		anchor = 0
	}
	for _, requirement := range shape.Verification {
		tier := requirement.EffectiveTier()
		if tier == "" || tier == contract.TierInvariant {
			continue
		}
		if _, ok := syntheticAdversarialRequirement(requirement, shape, execution); ok {
			continue
		}
		if _, ok := matchingVerification(execution, requirement, anchor); ok {
			continue
		}
		return requirement, true
	}
	return contract.VerificationRequirement{}, false
}

// requiresPerformance reports whether the contract asks for a timing or
// resource observation this runtime cannot measure.
func requiresPerformance(shape TaskShape) bool {
	for _, requirement := range shape.Verification {
		if requirement.Observation == contract.ObservePerformance {
			return true
		}
	}
	return false
}

// targetlessDefect reports an investigate-then-repair mutation objective that
// names no concrete path or target to change. Such a request must establish a
// hypothesis (a reproduced failure on a specific file or symbol) before
// editing. A direct repair that names its target, or a browser defect bounded
// by reference/candidate arbitration, keeps its existing evidence gate.
func targetlessDefect(shape TaskShape) bool {
	return shape.Kind == contract.ObjectiveMutation && shape.DiagnosisRequired &&
		shape.Investigation && !shape.ConditionalMutation && !shape.Phase &&
		len(shape.Mutation.Paths) == 0 && len(shape.Mutation.Targets) == 0
}

// environmentBlockerSufficiency closes verification when repeated failures
// name a pre-existing missing path outside the current change. It returns true
// after mutating result so the caller stops evaluating further evidence.
func environmentBlockerSufficiency(evidence *EvidenceState, result *Sufficiency) bool {
	if evidence == nil || evidence.EnvironmentBlocker == nil || len(evidence.EnvironmentBlocker.MissingPaths) == 0 {
		return false
	}
	blocker := evidence.EnvironmentBlocker
	metadataTx, metadataVerified := evidence.metadataOnlyTransaction()
	if !blocker.blocking() && !metadataVerified {
		return false
	}
	if metadataVerified {
		result.State = Blocked
		result.Stage = StageBlocked
		result.Kind = BlockEnvironmentBlocker
		result.Missing = append(result.Missing, "verification")
		result.Reasons = append(result.Reasons, blocker.Reason())
		result.Next = append(result.Next,
			fmt.Sprintf("restore %s, then tx commit %s (or tx abort %s) and re-run %s",
				blocker.Paths(), metadataTx.TxID, metadataTx.TxID, blocker.Check))
		result.Conclusion = &agent.RunConclusion{
			Status:  agent.ConclusionBlockedEnvironment,
			Reason:  agent.ConclusionEnvironmentBlocked,
			Summary: blocker.blockedEnvironmentSummary(metadataTx),
		}
		return true
	}
	reason := blocker.Reason()
	result.State = Blocked
	result.Stage = StageBlocked
	result.Kind = BlockEnvironmentBlocker
	result.Missing = append(result.Missing, "verification")
	result.Reasons = append(result.Reasons, reason)
	result.Next = append(result.Next, blocker.Remediation())
	result.Conclusion = &agent.RunConclusion{
		Status: agent.ConclusionUnresolved,
		Reason: agent.ConclusionVerificationNotEstablished,
		Summary: fmt.Sprintf("%s. %s. No further turn can establish verification until the environment is repaired; the task remains resumable.",
			reason, blocker.Remediation()),
	}
	return true
}

func requiredObservation(shape TaskShape) contract.Observation {
	required := contract.Observation("")
	for _, requirement := range shape.Verification {
		if requirement.Observation.Rank() > required.Rank() {
			required = requirement.Observation
		}
	}
	return required
}

func unsatisfiedObservation(shape TaskShape, execution ExecutionState) (contract.Observation, bool) {
	anchor := execution.LastMutation
	if shape.Kind == contract.ObjectiveExecution && execution.LastExecution > anchor {
		anchor = execution.LastExecution
	}
	if anchor < 0 {
		anchor = 0
	}
	missing := contract.Observation("")
	for _, requirement := range shape.Verification {
		observation := requirement.Observation
		// Performance is unmeasurable, not merely unmet. Keeping it out of
		// this search lets the frontier demand the modalities that can still
		// be observed, then report the timing gap as a limitation.
		if observation == "" || observation == contract.ObservePerformance {
			continue
		}
		if execution.verifiesObservationAfter(anchor, observation) {
			continue
		}
		// Appearance and motion are independent, so a check that satisfies
		// one may leave the other missing. Report the strongest unmet class;
		// the next turn can still acquire it.
		if missing == "" || observation.Rank() > missing.Rank() {
			missing = observation
		}
	}
	if missing == "" {
		return "", false
	}
	return missing, true
}

// executionLayoutPassing collects the measured geometry of checks that
// followed the last change.
func executionLayoutPassing(execution ExecutionState) []*agent.LayoutEvidence {
	if !execution.Mutated || execution.LastMutation < 0 {
		return nil
	}
	var out []*agent.LayoutEvidence
	for _, record := range execution.Verifications {
		if record.Position < execution.LastMutation || record.Layout == nil {
			continue
		}
		out = append(out, record.Layout)
	}
	return out
}

// executionLayoutBaseline collects the measured geometry of pre-change
// diagnoses, which bounds a growth or reduction claimed by comparison.
func executionLayoutBaseline(execution ExecutionState) []*agent.LayoutEvidence {
	var out []*agent.LayoutEvidence
	for _, record := range execution.Diagnoses {
		if record.Layout == nil {
			continue
		}
		if execution.FirstMutation >= 0 && record.Position >= execution.FirstMutation {
			continue
		}
		out = append(out, record.Layout)
	}
	return out
}

// missingLayoutOutcome reports the first rendered layout outcome without
// measured proof after the change. A containment check of one overlay is not
// an expansion proof; the outcome keeps the task in verification until a
// geometry assertion establishes it.
func missingLayoutOutcome(shape TaskShape, execution ExecutionState) (contract.LayoutOutcome, bool) {
	if len(shape.LayoutOutcomes) == 0 || !execution.Mutated {
		return "", false
	}
	passing := executionLayoutPassing(execution)
	baseline := executionLayoutBaseline(execution)
	for _, outcome := range shape.LayoutOutcomes {
		if !agent.LayoutOutcomeSatisfied(outcome, passing, baseline) {
			return outcome, true
		}
	}
	return "", false
}

// layoutOutcomeNext names the concrete check that closes a missing layout
// outcome proof.
func layoutOutcomeNext(outcome contract.LayoutOutcome) string {
	switch outcome {
	case contract.LayoutGrow:
		return "run a browser geometry check that asserts the expanded surface's size (selector + edge width/height + min, or measured growth against the pre-change box), and measure any resized canvas/image at its rendered size"
	case contract.LayoutShrink:
		return "run a browser geometry check that asserts the reduced surface's size (selector + edge width/height + max, or measured reduction against the pre-change box)"
	case contract.LayoutFit:
		return "run a browser geometry check that asserts the content stays inside its container (selector + within with measured boxes)"
	default:
		return "run a measured browser geometry check that establishes the requested layout outcome"
	}
}

// layoutOutcomeEvidence summarizes the passing measured assertion that
// satisfies an outcome for the acceptance ledger.
func layoutOutcomeEvidence(outcome contract.LayoutOutcome, passing []*agent.LayoutEvidence) string {
	for _, layout := range passing {
		if layout == nil {
			continue
		}
		for _, assertion := range layout.Assertions {
			switch outcome {
			case contract.LayoutGrow:
				if assertion.Edge != "" && assertion.Min != nil {
					return "measured " + assertion.Selector + " " + assertion.Edge
				}
			case contract.LayoutShrink:
				if assertion.Edge != "" && assertion.Max != nil {
					return "measured " + assertion.Selector + " " + assertion.Edge
				}
			case contract.LayoutFit:
				if assertion.Within != "" {
					return "measured " + assertion.Selector + " within " + assertion.Within
				}
			}
		}
	}
	return "passing rendered geometry establishes the outcome"
}

// verifiesObservationAfter reports any check after position that can establish
// the observation. Independent modalities (appearance and motion) cannot be
// judged by the single strongest class alone.
func (e ExecutionState) verifiesObservationAfter(position int, observation contract.Observation) bool {
	for _, record := range e.Verifications {
		if record.Position < position {
			continue
		}
		if observation == contract.ObserveInteraction {
			// Interaction is not implied by a rendered check, even though both
			// carry the behavioural class. Only the browser tool's post-act
			// assertion or a declared scripted interaction assertion counts.
			if !record.Target.ProvesInteraction() {
				continue
			}
		}
		if record.Class.SatisfiesObservation(observation) {
			return true
		}
	}
	return false
}

// candidateArbitration is the pre-mutation candidate decision.
type candidateArbitration struct {
	// Missing are candidates that have neither a passing nor a failing
	// observation yet. The model must observe all of them before changing the
	// repository.
	Missing []string
	// Failed are the candidates that reproduced the defect.
	Failed []string
	// Healthy are the candidates that passed the defect check.
	Healthy []string
	// Incomplete reports that the enumeration was bounded and no reference
	// narrowed it, so a passing set does not prove the defect absent.
	Incomplete bool
	// ReferenceReview reports that the reference-bound candidate passed its
	// check but the request attaches a reference image. The image is the
	// pre-change symptom; a pass measured on the current geometry is a
	// different claim, so the mutation stays available for the review.
	ReferenceReview bool
	// Issue explains a terminal ambiguity or a missing defect.
	Issue string
}

// assessCandidateArbitration evaluates every enumerated candidate against the
// contract's required observation. It is the authority that turns a candidate
// list into a selection: exactly one candidate must fail before a mutation is
// offered.
func assessCandidateArbitration(shape TaskShape, execution ExecutionState) candidateArbitration {
	var result candidateArbitration
	if !shape.DiagnosisRequired || len(execution.Candidates) == 0 {
		return result
	}
	required := requiredObservation(shape)
	if required == "" || required == contract.ObservePerformance ||
		required.Rank() < contract.ObserveBehavioral.Rank() {
		return result
	}
	class := agent.ObservationClass(required)
	candidates := candidateScope(shape, execution.Candidates)
	candidates, referenceBound := referenceScope(shape, execution, candidates)
	for _, candidate := range candidates {
		failed := false
		passed := false
		for _, diagnosis := range execution.Diagnoses {
			if !diagnosis.Class.CoversClass(class) || !candidateMatchesRecord(candidate, diagnosis) {
				continue
			}
			failed = true
			break
		}
		if !failed {
			for _, verification := range execution.Verifications {
				if !verification.Class.CoversClass(class) || !candidateMatchesRecord(candidate, verification) {
					continue
				}
				passed = true
				break
			}
		}
		switch {
		case failed:
			result.Failed = append(result.Failed, candidate.Selector)
		case passed:
			result.Healthy = append(result.Healthy, candidate.Selector)
		default:
			result.Missing = append(result.Missing, candidate.ID+" "+candidate.Selector)
		}
	}
	switch {
	case len(result.Missing) > 0:
		result.Issue = "every enumerated candidate must be observed before the change; still unobserved: " +
			strings.Join(result.Missing, ", ")
	case len(result.Failed) == 0:
		if execution.CandidatesTruncated && !referenceBound {
			result.Incomplete = true
			result.Issue = "no enumerated candidate reproduced the defect within a bounded enumeration; more candidates may exist"
			break
		}
		result.Issue = "no enumerated candidate reproduced the defect; nothing needs this change"
	case len(result.Failed) > 1:
		result.Issue = "multiple enumerated candidates reproduced the defect (" +
			strings.Join(result.Failed, ", ") + "); the request does not identify which one to repair"
	}
	if len(result.Failed) == 0 && len(result.Healthy) > 0 && referenceBound &&
		contract.ReferenceImage(shape.Objective) != "" {
		result.ReferenceReview = true
		result.Issue = "the reference image is the pre-change symptom; the current check passed on the current geometry"
	}
	return result
}

// candidateScope narrows an enumeration to the components the request names;
// an unrelated animated component is not part of this objective.
func candidateScope(shape TaskShape, candidates []agent.TargetCandidate) []agent.TargetCandidate {
	excluded := map[string]bool{}
	for _, name := range contract.ExcludedTargetNames(shape.Objective) {
		excluded[strings.ToLower(name)] = true
	}
	var names []string
	for _, name := range shape.NamedEntities {
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "" && !excluded[name] {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return candidates
	}
	var matching []agent.TargetCandidate
	for _, candidate := range candidates {
		text := candidate.SearchText()
		blocked := false
		for name := range excluded {
			if strings.Contains(text, name) {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		for _, name := range names {
			if strings.Contains(text, name) {
				matching = append(matching, candidate)
				break
			}
		}
	}
	if len(matching) == 0 {
		return candidates
	}
	return matching
}

func candidateMatchesRecord(candidate agent.TargetCandidate, record VerificationRecord) bool {
	if record.CandidateID != "" && record.CandidateID == candidate.ID {
		return true
	}
	if record.Target.Empty() {
		return false
	}
	return strings.Contains(strings.ToLower(record.Target.Key()), strings.ToLower(candidate.Selector))
}

// referenceScope narrows arbitration to the candidate the first
// reference-bound check selected. The second result reports whether a binding
// actually narrowed the set; a bounded enumeration is only unsafe when no
// reference identified the target.
//
// An attached reference is the request's own disambiguation. The first
// candidate bound to it is the model's target choice; a later check on a
// different component is an additional observation, not a second obligation.
// Keeping every reference-bound candidate made a passing target wait behind a
// sibling the model had bound later, and that sibling kept the frontier open.
func referenceScope(shape TaskShape, execution ExecutionState, candidates []agent.TargetCandidate) ([]agent.TargetCandidate, bool) {
	reference := contract.ReferenceImage(shape.Objective)
	if reference == "" || len(candidates) == 0 {
		return candidates, false
	}
	records := make([]VerificationRecord, 0, len(execution.Verifications)+len(execution.Diagnoses))
	records = append(records, execution.Verifications...)
	records = append(records, execution.Diagnoses...)
	first := -1
	var selected agent.TargetCandidate
	for _, record := range records {
		if !contract.SameReference(record.Reference, reference) {
			continue
		}
		if first >= 0 && record.Position >= first {
			continue
		}
		for _, candidate := range candidates {
			// A reference-bound check may name the candidate id, the rendered
			// target selector, or both. Either identity selects the scope; the
			// schema does not make the id mandatory.
			if candidateMatchesRecord(candidate, record) {
				first = record.Position
				selected = candidate
				break
			}
		}
	}
	if first < 0 {
		// The binding names a candidate the current enumeration no longer
		// contains (a resumed run with a changed target). Keeping the original
		// scope is safer than treating the frontier as empty.
		return candidates, false
	}
	return []agent.TargetCandidate{selected}, true
}

// Sufficiency is the runtime's judgement about the current evidence.
type Sufficiency struct {
	// State is the verdict.
	State SufficiencyState
	// Stage is what the evidence supports.
	Stage Stage
	// Kind explains a Blocked verdict.
	Kind BlockKind
	// Reasons explains the verdict in evidence terms.
	Reasons []string
	// Missing names the requirements that are not satisfied.
	Missing []string
	// Unresolved names requirements the runtime established cannot be
	// satisfied by this repository. They are reported limitations, not gaps to
	// keep searching: the extraction that produced them was a hypothesis, and
	// the runtime has now checked it.
	Unresolved []string
	// VerificationLimited is non-empty when the objective requires a check and
	// the workspace has none. The change is observed; its verification is
	// unavailable, which is a limitation to report rather than an incomplete
	// objective.
	VerificationLimited string
	// Conclusion is the terminal semantic outcome when the runtime closes the
	// task without an answer. It is set only with a terminal verdict, so a
	// host can report UNRESOLVED instead of ending with no conclusion.
	Conclusion *agent.RunConclusion
	// Next names the highest-value evidence to acquire next, when insufficient.
	Next []string
	// Acceptance is the derived proof ledger: every completion criterion with
	// its evidence or the exact proof still missing. It is briefing data, never
	// authority: completion still evaluates the observed evidence.
	Acceptance []ProofCriterion
	// VerificationConflict reports that an open user-reported contradiction of
	// the last verification bounds the next action. The missing requirement is
	// behavioral verification, not another change.
	VerificationConflict bool
	// Quarantine is non-nil while a timing-sensitive verification stall is held
	// open for a bounded read-only probe window. Mutation and other
	// side-effecting capabilities are withheld for that window; the stall still
	// escalates to the ordinary review boundary when the budget is spent.
	Quarantine *agent.QuarantineState
	// Facets is the facet-level verdict for a relationship-shaped intent.
	// Empty for a task with no facet requirements.
	Facets []FacetStatus
	// RequiredFacets and SatisfiedFacets are the bounded coverage counts.
	RequiredFacets  int
	SatisfiedFacets int
}

// EvaluateSufficiency decides whether the current evidence supports progress.
//
// The rule order is the invariant: a conflict is resolved before new work, a
// required fact is acquired before acting, a change is verified before it is
// called complete, and a resource stop is reported rather than hidden.
func EvaluateSufficiency(shape TaskShape, evidence *EvidenceState, execution ExecutionState, budgetExhausted bool) Sufficiency {
	result := evaluateSufficiency(shape, evidence, execution, budgetExhausted)
	result.Acceptance = AcceptanceLedger(shape, execution, evidence)
	return result
}

// evaluateSufficiency is the verdict computation. The exported wrapper adds
// the acceptance ledger after every terminal and non-terminal path so the
// briefing always maps current evidence to the completion criteria.
func evaluateSufficiency(shape TaskShape, evidence *EvidenceState, execution ExecutionState, budgetExhausted bool) Sufficiency {
	result := Sufficiency{State: Sufficient}
	if budgetExhausted {
		result.State = Blocked
		result.Stage = StageBlocked
		result.Kind = BlockBudget
		result.Reasons = append(result.Reasons, "the root budget is exhausted")
		return result
	}
	if evidence == nil {
		evidence = NewEvidenceState()
	}
	failures := evidence.FailureState()
	// The shape declares the needs; sufficiency must consider them even when a
	// caller evaluated the verdict before any turn was observed. Without this,
	// an empty state looked "sufficient" and the candidate layer withheld every
	// tool from a repository question that read nothing.
	evidence.ensureRequirements(shape)
	if rework := evidence.OpenRework(); rework != nil {
		result.Reasons = append(result.Reasons,
			"the user asked for further work on the previous result: "+rework.Claim)
	}
	result.Facets = facetStatuses(shape, evidence)
	result.SatisfiedFacets, result.RequiredFacets = facetCoverage(result.Facets)
	if conflicts := evidence.Conflicts(); len(conflicts) > 0 {
		result.State = Conflicting
		result.Stage = StageExplore
		for _, conflict := range conflicts {
			result.Reasons = append(result.Reasons, "conflicting evidence: "+conflict.Summary)
			if conflict.Conflict != "" {
				result.Reasons = append(result.Reasons, conflict.Conflict)
			}
		}
		result.Missing = append(result.Missing, "resolve the conflicting observation")
		result.Next = append(result.Next, "re-read the changed path or run the authoritative check")
		return result
	}

	// A user report that contradicts a recorded verification is an explicit
	// conflict, not a new round of discovery. The next action is a behavioral
	// check of the reported behavior; until that observation exists, a
	// mutation would repeat work the runtime already performed without
	// addressing the report.
	if conflict := evidence.OpenVerificationConflict(); conflict != nil {
		result.State = Insufficient
		result.Stage = StageVerify
		result.VerificationConflict = true
		result.Reasons = append(result.Reasons,
			"the user reported behavior contradicting the last verification: "+conflict.Claim)
		if conflict.EvidenceSummary != "" {
			result.Reasons = append(result.Reasons, "disputed verification: "+conflict.EvidenceSummary)
		}
		result.Missing = append(result.Missing, "behavioral_verification")
		result.Next = append(result.Next, nextEvidence("behavioral_verification"))
		return result
	}

	// A mutation the task shape did not permit is a review boundary even when
	// the workspace authority allowed the call. The task objective, not just
	// the workspace, defines what may change; the projection must say so
	// rather than continuing as if an unauthorized change were ordinary
	// progress.
	if !shape.Mutation.Allowed && execution.Mutated {
		result.State = Blocked
		result.Stage = StageBlocked
		result.Kind = BlockUnauthorizedMutation
		result.Reasons = append(result.Reasons, "a repository mutation was observed but the task shape does not permit one")
		result.Next = append(result.Next, "report the unexpected change and require review")
		return result
	}

	// A change outside an explicit scope is a review boundary, not a reason to
	// keep exploring. The model may have done real work, but the runtime cannot
	// claim the request's bounded objective was met.
	if shape.Mutation.Allowed && shape.Mutation.UnrelatedForbidden {
		if execution.MutatedUnattributed {
			result.State = Blocked
			result.Stage = StageBlocked
			result.Kind = BlockScopeViolation
			result.Reasons = append(result.Reasons, "a mutation could not be attributed to a requested path")
			result.Next = append(result.Next, "report the unattributed change and require review")
			return result
		}
		for _, path := range execution.MutatedPaths {
			if !targetsTargetPath(shape.Mutation.Paths, path) {
				result.State = Blocked
				result.Stage = StageBlocked
				result.Kind = BlockScopeViolation
				result.Reasons = append(result.Reasons, "a change outside the requested scope was observed: "+path)
				result.Next = append(result.Next, "report the scope violation; do not continue mutating")
				return result
			}
		}
	}

	missing := missingForAction(shape, evidence, execution)
	blocking := make([]Requirement, 0, len(missing))
	for _, requirement := range missing {
		if requirement.Unresolved != "" {
			result.Unresolved = append(result.Unresolved, requirement.Key+": "+requirement.Unresolved)
			result.Reasons = append(result.Reasons, requirement.Unresolved)
			continue
		}
		blocking = append(blocking, requirement)
	}
	missing = blocking
	if len(missing) > 0 {
		// A request that explicitly needs external knowledge cannot recover by
		// guessing capability names forever. Different failed capabilities are
		// legitimate recovery attempts up to a bounded number; after that the
		// required capability is treated as unavailable and the task closes.
		if shape.External.Required && failures.ExternalFailures() >= MaxRequiredExternalFailures {
			result.State = Blocked
			result.Stage = StageBlocked
			result.Kind = BlockCapabilityFailure
			result.Reasons = append(result.Reasons,
				"the required external capability failed repeatedly without an observation")
			for _, requirement := range missing {
				result.Missing = append(result.Missing, requirement.Key)
			}
			result.Next = append(result.Next,
				"report the unavailable external capability and the evidence gap; do not guess another capability")
			return result
		}
		// A required capability that failed non-retryably and left the
		// objective's evidence missing is a terminal boundary: another model
		// turn cannot make progress by repeating it. The runtime closes the
		// action surface and asks for an answer or a review report instead.
		if failures.Blocking != nil {
			result.State = Blocked
			result.Stage = StageBlocked
			result.Kind = BlockCapabilityFailure
			result.Reasons = append(result.Reasons, failureRecordReason(*failures.Blocking))
			for _, requirement := range missing {
				result.Missing = append(result.Missing, requirement.Key)
				if requirement.Reason != "" {
					result.Reasons = append(result.Reasons, requirement.Reason)
				}
			}
			result.Next = append(result.Next,
				"report the failed capability and the evidence gap; do not repeat the failed call")
			return result
		}
		result.State = Insufficient
		result.Stage = StageExplore
		for _, requirement := range missing {
			result.Missing = append(result.Missing, requirement.Key)
			result.Next = append(result.Next, nextRequiredEvidence(shape, requirement.Key))
			if requirement.Reason != "" {
				result.Reasons = append(result.Reasons, requirement.Reason)
			}
		}
		for _, record := range failures.Records {
			result.Reasons = append(result.Reasons, failureRecordReason(record))
			if record.Refuses() {
				result.Next = append(result.Next,
					"do not repeat "+record.Tool+" with the same arguments; change the capability or the arguments")
			}
		}
		return result
	}

	switch shape.Kind {
	case contract.ObjectiveMutation:
		if required := requiredObservation(shape); shape.BaselineRequired &&
			required != contract.ObservePerformance &&
			required.Rank() >= contract.ObserveBehavioral.Rank() {
			class := agent.ObservationClass(required)
			observed := execution.DiagnosisTargetsBeforeMutation(class)
			if !execution.DiagnosedClassBeforeMutation(class) {
				if execution.Mutated {
					// The edit preceded the baseline, so the runtime can no
					// longer distinguish the requested addition from an effect
					// that already existed. Another observation cannot repair
					// that ordering; the run must report the unproven addition.
					result.State = Blocked
					result.Stage = StageBlocked
					result.Kind = BlockProgressStalled
					result.Missing = append(result.Missing, "baseline:"+string(required))
					result.Reasons = append(result.Reasons,
						"the change was made before the target was observed lacking the requested "+
							string(required)+" behavior; the addition cannot be attributed, so report it as unverified")
					result.Next = append(result.Next, "report that the requested new behavior was not observed before the change")
					return result
				}
				result.State = Insufficient
				result.Stage = StageExplore
				key := "baseline:" + string(required)
				result.Missing = append(result.Missing, key)
				result.Next = append(result.Next, nextEvidenceFor(execution, key))
				result.Reasons = append(result.Reasons,
					"the request asks to add a "+string(required)+" behavior; observe the target lacking it before changing the repository so the addition is attributable")
				return result
			}
			if len(observed) > 1 {
				result.State = Blocked
				result.Stage = StageBlocked
				result.Kind = BlockCandidateAmbiguity
				result.Missing = append(result.Missing, "baseline:"+string(required))
				result.Reasons = append(result.Reasons,
					"multiple distinct targets lacked the requested behavior before the change; narrow the request or choose one target before editing")
				result.Next = append(result.Next, "report the ambiguous targets and require the user to choose one")
				return result
			}
		}
		targetsDone := mutationTargetsDone(shape, execution)
		if execution.Mutated {
			if missing := mutationPlanFilesDone(shape, execution); len(missing) > 0 {
				// An approved plan's remaining files are implementation work,
				// not verification wait turns. Entering StageVerify here let
				// the verification window close a multi-file build while it
				// was still writing its next planned module.
				result.State = Insufficient
				result.Stage = StageAct
				for _, path := range missing {
					result.Missing = append(result.Missing, "plan_file:"+path)
					result.Next = append(result.Next, "apply the approved plan change to "+path)
				}
				result.Reasons = append(result.Reasons,
					"the approved plan still expects changes to: "+strings.Join(missing, ", "))
				return result
			}
			if !targetsDone {
				// A named path that has not changed is the remaining work. It
				// takes precedence over verification: a check of an incomplete
				// change cannot satisfy the objective.
				result.State = Insufficient
				result.Stage = StageAct
				for _, path := range shape.Mutation.Paths {
					if !containsString(execution.MutatedPaths, path) {
						result.Missing = append(result.Missing, "target_state:"+path)
						result.Next = append(result.Next, "complete the requested change to "+path)
						result.Reasons = append(result.Reasons, "the requested target "+path+" has not changed")
					}
				}
				return result
			}
			if len(shape.Verification) > 0 && environmentBlockerSufficiency(evidence, &result) {
				return result
			}
			if required, missing := unsatisfiedObservation(shape, execution); missing {
				result.State = Insufficient
				result.Stage = StageVerify
				key := "verification:" + string(required)
				result.Missing = append(result.Missing, key)
				result.Next = append(result.Next, nextVerificationEvidence(evidence, execution, key))
				if execution.VerifiedAfterMutation {
					result.Reasons = append(result.Reasons,
						"the successful check did not observe the requested "+string(required)+" result")
				} else {
					result.Reasons = append(result.Reasons,
						"a change was observed but no "+string(required)+" observation followed it")
				}
				return result
			}
			if requirement, missing := unsatisfiedTierRequirement(shape, execution); missing {
				result.State = Insufficient
				result.Stage = StageVerify
				key := verificationTierKey(requirement)
				result.Missing = append(result.Missing, key)
				result.Next = append(result.Next, nextVerificationEvidence(evidence, execution, key))
				result.Reasons = append(result.Reasons, tierRequirementReason(requirement))
				return result
			}
			if outcome, missing := missingLayoutOutcome(shape, execution); missing {
				result.State = Insufficient
				result.Stage = StageVerify
				key := "layout:" + string(outcome)
				result.Missing = append(result.Missing, key)
				result.Next = append(result.Next, layoutOutcomeNext(outcome))
				result.Reasons = append(result.Reasons,
					"the rendered layout outcome \""+string(outcome)+"\" does not yet have measured proof: "+
						agent.LayoutOutcomeRequirement(outcome))
				return result
			}
			if evidence.Requires("interaction_verification") &&
				!evidence.Satisfied("interaction_verification", execution) {
				result.State = Insufficient
				result.Stage = StageVerify
				result.Missing = append(result.Missing, "interaction_verification")
				result.Next = append(result.Next,
					nextVerificationEvidence(evidence, execution, "verification:"+string(contract.ObserveInteraction)))
				result.Reasons = append(result.Reasons,
					"the changed source implements stateful UI controls; a live interaction assertion must verify the state transition")
				return result
			}
			if requiresPerformance(shape) {
				// The request asked for timing or resource behavior. No
				// capability measures it, so another verification turn cannot
				// close the gap; the answer must state the limitation instead.
				result.Stage = StageAnswer
				result.Reasons = append(result.Reasons,
					"the request asks for a timing or performance observation this runtime cannot measure; report the limitation")
				return result
			}
			if len(shape.Verification) > 0 && !execution.VerifiedAfterMutation {
				if evidence.VerificationGap != "" {
					// The workspace has no supported check. That is a
					// limitation of verification, not an incomplete change:
					// another turn cannot discover a command the check
					// capability already reported missing.
					result.Stage = StageComplete
					result.VerificationLimited = evidence.VerificationGap
					result.Reasons = append(result.Reasons,
						"a change was observed; verification is limited: "+evidence.VerificationGap)
					return result
				}
				result.State = Insufficient
				result.Stage = StageVerify
				result.Missing = append(result.Missing, "verification")
				result.Next = append(result.Next, nextVerificationEvidence(evidence, execution, "verification"))
				result.Reasons = append(result.Reasons, "a change was observed but no successful check followed it")
				return result
			}
			result.Stage = StageComplete
			result.Reasons = append(result.Reasons, "the requested change and its verification are observed")
			return result
		}
		if targetlessDefect(shape) && !execution.Diagnosed {
			// The Hypothesis Gate: a defect repair that names no concrete
			// file, symbol, or package has no target to change. Entering the
			// repair loop from a survey alone lets a model edit a guess; an
			// observed failing check on a specific target is the minimum
			// reproduced basis. The bounded observation window still decides
			// when the search cannot establish one.
			result.State = Insufficient
			result.Stage = StageExplore
			result.Missing = append(result.Missing, "hypothesis")
			result.Next = append(result.Next, "reproduce the stated defect on a specific file or symbol with a failing test or check before editing")
			result.Reasons = append(result.Reasons,
				"the request states a defect without naming a concrete target; a confirmed hypothesis and failing observation are required before changing the repository")
			return result
		}
		if reference := contract.ReferenceImage(shape.Objective); reference != "" &&
			shape.DiagnosisRequired && len(execution.Candidates) == 0 &&
			requiredObservation(shape).Rank() >= contract.ObserveBehavioral.Rank() {
			result.State = Insufficient
			result.Stage = StageExplore
			result.Missing = append(result.Missing, "target_candidates")
			result.Next = append(result.Next, "run targets to enumerate the animated components, then observe every candidate")
			result.Reasons = append(result.Reasons,
				"the request attaches a reference; enumerate the plausible targets before changing the repository")
			return result
		}
		if arbitration := assessCandidateArbitration(shape, execution); arbitration.Issue != "" {
			result.Reasons = append(result.Reasons, arbitration.Issue)
			switch {
			case arbitration.ReferenceReview:
				result.State = Sufficient
				result.Stage = StageAct
				result.Next = append(result.Next,
					"the passing check is on a narrowed geometry; the reference shows the seam. "+
						"Build the loop as repeated units: identical adjacent copies, with the keyframe "+
						"advancing by exactly one unit (with N copies, shift by 100%/N between identical frames). "+
						"If the track has two copies, append a third identical copy and shift by one-third. "+
						"Do not change card gap, padding, margins, container width, or existing spacing; "+
						"after the edit, count the copies in the DOM: the shift must equal 100% divided by the actual copy count, "+
						"so a one-third shift requires three identical copies; never set the fraction without adding the matching copy. "+
						"Then re-run the same check and confirm the advance equals one unit and the viewport is covered at every phase")
			case arbitration.Incomplete:
				result.State = Insufficient
				result.Stage = StageExplore
				result.Missing = append(result.Missing, "candidate_enumeration")
				result.Next = append(result.Next, "narrow the target with a reference or a path, then re-run targets")
			case len(arbitration.Missing) > 0:
				result.State = Insufficient
				result.Stage = StageExplore
				for _, candidate := range arbitration.Missing {
					result.Missing = append(result.Missing, "candidate_diagnosis:"+candidate)
					result.Next = append(result.Next, "run the defect check on candidate "+candidate)
				}
			case len(arbitration.Failed) == 0:
				result.State = Blocked
				result.Stage = StageBlocked
				result.Kind = BlockNoDefectReproduced
				result.Next = append(result.Next, "report that no enumerated candidate reproduced the defect and require review")
			default:
				result.State = Blocked
				result.Stage = StageBlocked
				result.Kind = BlockCandidateAmbiguity
				result.Next = append(result.Next, "report the ambiguous candidates and require the user to choose one")
			}
			return result
		}
		if required := requiredObservation(shape); shape.DiagnosisRequired &&
			required != contract.ObservePerformance &&
			required.Rank() >= contract.ObserveBehavioral.Rank() &&
			!execution.DiagnosedClass(agent.ObservationClass(required)) {
			// A stated defect must be reproduced on a target before the change.
			// The task shape permits BUILD, but the runtime has not observed
			// the condition the change claims to repair, so the write surface
			// is not yet grounded in evidence.
			result.State = Insufficient
			result.Stage = StageExplore
			key := "diagnosis:" + string(required)
			result.Missing = append(result.Missing, key)
			result.Next = append(result.Next, nextEvidence(key))
			result.Reasons = append(result.Reasons,
				"the request states a defect; reproduce it with a failing "+string(required)+
					" observation on the target before changing the repository")
			return result
		}
		result.State = Sufficient
		result.Stage = StageAct
		result.Reasons = append(result.Reasons, "the required pre-change evidence is known")
		return result
	case contract.ObjectiveExecution:
		if len(shape.Verification) > 0 && environmentBlockerSufficiency(evidence, &result) {
			return result
		}
		if required, missing := unsatisfiedObservation(shape, execution); missing {
			result.State = Insufficient
			result.Stage = StageVerify
			key := "verification:" + string(required)
			result.Missing = append(result.Missing, key)
			result.Next = append(result.Next, nextVerificationEvidence(evidence, execution, key))
			if execution.VerifiedAfterExecution {
				result.Reasons = append(result.Reasons,
					"the successful check did not observe the requested "+string(required)+" result")
			} else {
				result.Reasons = append(result.Reasons,
					"no "+string(required)+" observation followed the requested execution")
			}
			return result
		}
		if requirement, missing := unsatisfiedTierRequirement(shape, execution); missing {
			result.State = Insufficient
			result.Stage = StageVerify
			key := verificationTierKey(requirement)
			result.Missing = append(result.Missing, key)
			result.Next = append(result.Next, nextVerificationEvidence(evidence, execution, key))
			result.Reasons = append(result.Reasons, tierRequirementReason(requirement))
			return result
		}
		if requiresPerformance(shape) {
			result.Stage = StageAnswer
			result.Reasons = append(result.Reasons,
				"the request asks for a timing or performance observation this runtime cannot measure; report the limitation")
			return result
		}
		if len(shape.Verification) > 0 && !execution.VerifiedAfterExecution {
			if evidence.VerificationGap != "" {
				result.Stage = StageComplete
				result.VerificationLimited = evidence.VerificationGap
				result.Reasons = append(result.Reasons,
					"the requested execution was observed; verification is limited: "+evidence.VerificationGap)
				return result
			}
			result.State = Insufficient
			result.Stage = StageVerify
			result.Missing = append(result.Missing, "verification")
			result.Next = append(result.Next, nextVerificationEvidence(evidence, execution, "verification"))
			result.Reasons = append(result.Reasons, "the requested check has not run successfully")
			return result
		}
		if shape.ExecutionMode == contract.ExecutionRuntime && !execution.RuntimeObserved {
			// A finished command is execution, not a running application. The
			// runtime objective stays in the act stage until a service is
			// observed reaching readiness and answering a check.
			result.State = Insufficient
			result.Stage = StageAct
			result.Missing = append(result.Missing, "runtime_observation")
			result.Next = append(result.Next, nextEvidence("runtime_observation"))
			result.Reasons = append(result.Reasons,
				"the request asked to run the project's runtime but no live runtime was observed")
			if execution.Executed {
				result.Reasons = append(result.Reasons,
					"a completed command is not the requested runtime; a command that exited proves only that it ran")
			}
			return result
		}
		if !execution.Executed {
			result.State = Insufficient
			result.Stage = StageAct
			result.Missing = append(result.Missing, "execution_result")
			result.Next = append(result.Next, nextEvidence("execution_result"))
			result.Reasons = append(result.Reasons, "the requested process has not reached a successful terminal state")
			return result
		}
		result.Stage = StageComplete
		result.Reasons = append(result.Reasons, "the requested execution was observed")
		return result
	default:
		result.Stage = StageAnswer
		result.Reasons = append(result.Reasons, "the required repository evidence is known")
		return result
	}
}

// requiresEnumeration reports whether an evidence key can only be established
// by listing a directory or walking the repository.
//
// A statable manifest is not enough: the runtime already refuses to treat
// manifests, configuration, and inventory as implementation evidence, so a
// process that cannot list the workspace cannot produce these observations
// however many tools remain offered.
func requiresEnumeration(key string) bool {
	switch key {
	case "repository_overview", "repository_survey":
		return true
	}
	return false
}

// workspaceUnreadable converts "the workspace root cannot be listed" into the
// blocker it is.
//
// Without this, an unenumerable root (a macOS TCC denial reports "operation not
// permitted" for readdir while stat still succeeds) reached the model as a
// sentence about the project instead of a sentence about the environment: the
// tools each failed on their own, the ledger saw a different signature each
// time, and the run ended on the generic progress-stall verdict while the real
// cause — nothing in this process can list the workspace — was never stated.
//
// It runs after ReconcileAcquisition and only for requirements that no
// remaining provider can satisfy, because a targeted read of a path the model
// already knows may still succeed when enumeration does not.
func workspaceUnreadable(facts RepositoryFacts, suff Sufficiency) Sufficiency {
	if strings.TrimSpace(facts.RootError) == "" || suff.State == Blocked || len(suff.Missing) == 0 {
		return suff
	}
	unreachable := make([]string, 0, len(suff.Missing))
	for _, key := range suff.Missing {
		if requiresEnumeration(key) {
			unreachable = append(unreachable, key)
		}
	}
	if len(unreachable) == 0 {
		return suff
	}
	suff.State = Blocked
	suff.Stage = StageBlocked
	suff.Kind = BlockCapabilityFailure
	suff.Reasons = append([]string{fmt.Sprintf(
		"the workspace root cannot be enumerated (%s), so %s cannot be established by any offered tool",
		facts.RootError, strings.Join(unreachable, " or "))}, suff.Reasons...)
	suff.Next = []string{
		"report the environment restriction: the process cannot list the workspace, so no repository-wide observation is possible; do not retry discovery",
		"grant this process read access to the workspace directory or start ohgo from a directory it can list",
	}
	return suff
}

// ReconcileAcquisition keeps a capability failure from closing the task while
// every missing requirement still has an independent authorized provider.
//
// Sufficiency sees evidence, not the constructed action surface, so it cannot
// decide whether a failed tool was the only acquisition path. This reconciliation
// runs after candidate construction is still possible and before the surface is
// closed. It only relaxes a BlockCapabilityFailure: budget, mutation, scope, and
// external-only boundaries keep their own verdict.
func ReconcileAcquisition(evidence *EvidenceState, tools []agent.Tool, suff Sufficiency) Sufficiency {
	if evidence == nil || suff.Kind != BlockCapabilityFailure || len(suff.Missing) == 0 {
		return suff
	}
	failures := evidence.FailureState()
	blocked := make(map[string]bool, len(failures.Records))
	for _, record := range failures.Records {
		if record.Blocks() {
			blocked[record.Tool] = true
		}
	}
	alternatives := make([]string, 0, len(suff.Missing))
	for _, key := range suff.Missing {
		providers := acquisitionProviders(key, tools, blocked)
		if len(providers) == 0 {
			// One required observation has no remaining provider, so the task
			// is still genuinely blocked. A partial fallback cannot prove the
			// objective.
			return suff
		}
		alternatives = append(alternatives, key+" via "+strings.Join(providers, ", "))
	}
	suff.State = Insufficient
	suff.Stage = StageExplore
	suff.Kind = BlockNone
	suff.Reasons = append(suff.Reasons,
		"the failed capability is not the only acquisition path; independent authorized providers remain available")
	suff.Next = nil
	for _, key := range suff.Missing {
		suff.Next = append(suff.Next, nextEvidence(key))
	}
	suff.Next = append(suff.Next, alternatives...)
	return suff
}

// nextFacetEvidence names the concrete acquisition for a missing facet.
func nextFacetEvidence(facet EvidenceFacet) string {
	switch facet {
	case FacetTarget:
		return "query structure files, packages, symbols, relations, or analysis to identify the target"
	case FacetRelationship:
		return "query structure with view=relations or view=analysis on the target; a source read or lexical search that merely mentions both endpoints is not an edge"
	case FacetInterfaceBoundary:
		return "query structure relations or analysis for IMPLEMENTS/EXTENDS edges or a named module boundary"
	case FacetImplementation:
		return "read the implementation source or query an IMPLEMENTS/OVERRIDES relation for the named component"
	case FacetFlow:
		return "query structure relations or analysis with the target and a call depth to observe the call/reference chain"
	default:
		return "acquire the required structural evidence"
	}
}

// acquisitionProviders returns the offered tools that can satisfy one
// requirement. It maps a semantic requirement to capability classes, never to
// a vendor or a fixed tool name: read, ls, glob, and structure all provide
// inventory or content observation, while external and execution requirements
// keep their own class.
func acquisitionProviders(key string, tools []agent.Tool, blocked map[string]bool) []string {
	var needed []agent.ActionClass
	switch {
	case key == "external_observation":
		needed = []agent.ActionClass{agent.ActionExternal}
	case key == "verification" || key == "execution_result" || key == "runtime_observation":
		needed = []agent.ActionClass{agent.ActionExecute}
	case key == "test_inventory":
		needed = []agent.ActionClass{agent.ActionStructure, agent.ActionObserve}
	case key == FacetKey(FacetImplementation):
		needed = []agent.ActionClass{agent.ActionStructure, agent.ActionObserve}
	case strings.HasPrefix(key, "facet:"):
		needed = []agent.ActionClass{agent.ActionStructure}
	default:
		needed = []agent.ActionClass{agent.ActionObserve, agent.ActionStructure}
	}
	var providers []string
	for _, tool := range tools {
		if blocked[tool.Name()] {
			continue
		}
		for _, class := range needed {
			if agent.HasActionClass(tool, class) {
				providers = append(providers, tool.Name())
				break
			}
		}
	}
	return providers
}

// missingForAction returns the requirements that must be known before the
// current stage can proceed. Verification is excluded here because it is a
// post-change need, not a pre-action one.
func missingForAction(shape TaskShape, evidence *EvidenceState, execution ExecutionState) []Requirement {
	var missing []Requirement
	// A provisional conclusion names the coordinate it still depends on. Put
	// that targeted requirement before the general conclusion requirement so
	// the model sees the next observation, not another invitation to conclude.
	for _, target := range evidence.PendingConclusionTargets() {
		key := "investigation_target:" + target
		if evidence.Satisfied(key, execution) {
			continue
		}
		missing = append(missing, Requirement{
			Key:    key,
			Reason: "the conclusion named " + target + " as unresolved; observe it before closing the investigation",
		})
	}
	for _, requirement := range evidence.Requirements {
		if requirement.Key == "verification" {
			continue
		}
		// interaction_verification is a post-change verification obligation.
		// It must be handled inside the mutation verification branch so the
		// projector stays at StageVerify and the bounded verification window
		// owns it, rather than classifying it as pre-action exploration.
		if requirement.Key == "interaction_verification" && execution.Mutated {
			continue
		}
		if requirement.Unresolved != "" {
			// The runtime already established this coordinate is not in the
			// repository. Keeping it here is what let a model search a
			// sibling project (and then the filesystem) for a name the
			// repository never contained.
			missing = append(missing, Requirement{
				Key:        requirement.Key,
				Reason:     requirement.Unresolved,
				Unresolved: requirement.Unresolved,
			})
			continue
		}
		if strings.HasPrefix(requirement.Key, "target_state:") && execution.Mutated {
			continue
		}
		// implementation_observation is a pre-action boundary: it forces a
		// targetless change to look at the code before editing. Once a change
		// is observed, the requirement can no longer be repaired, and for a
		// configuration target such as .gitignore no read can satisfy it (the
		// evidence model admits only source content). Keeping it here left the
		// run exploring forever for a read that cannot exist. Verification is
		// the post-change gate; the completion evaluator still reports the
		// ambiguity of an unnamed target.
		if requirement.Key == "implementation_observation" && execution.Mutated {
			continue
		}
		if evidence.Satisfied(requirement.Key, execution) {
			continue
		}
		if shape.Kind == contract.ObjectiveInformational &&
			requirement.Key != "investigation_conclusion" &&
			evidence.unresolvedConclusionRecorded() {
			// The investigation recorded a terminal UNRESOLVED verdict. Its
			// remaining acquisition gaps are the material limitations of that
			// outcome, not reasons to keep searching or to refuse a report
			// that names them honestly. A satisfied requirement is skipped
			// above, so only genuinely missing facts become limitations.
			missing = append(missing, Requirement{
				Key:        requirement.Key,
				Reason:     requirement.Reason,
				Unresolved: "not established before the terminal UNRESOLVED conclusion: " + requirement.Key,
			})
			continue
		}
		missing = append(missing, requirement)
	}
	if requirement, ok := testBehaviorRequirement(shape, evidence); ok {
		missing = append(missing, requirement)
	}
	return missing
}

// testBehaviorRequirement reports the one test-source observation a broad
// survey needs once tests are known to exist.
//
// A test count or a list of test names is inventory. It says a suite exists,
// not what the project's behavior is. The requirement is deliberately absent
// when the semantic inventory observed zero test symbols: there is no test
// behavior to read, and the answer must state that limitation rather than
// searching for a file the snapshot did not name.
func testBehaviorRequirement(shape TaskShape, evidence *EvidenceState) (Requirement, bool) {
	if evidence == nil || shape.Kind != contract.ObjectiveInformational ||
		!shape.RepositoryScope || !shape.BroadRepositoryAnalysis || evidence.designDegraded {
		return Requirement{}, false
	}
	// A general project account does not owe a test story. Only a request
	// that asks about tests makes the suite part of the deliverable; without
	// this gate a broad analysis that happened to inventory test files was
	// forced to read one, and a model that did not was closed as stalled.
	if !wantsTestInventory(shape.Objective) && !testAbsenceQuestion(shape.Objective) {
		return Requirement{}, false
	}
	summary := evidence.ClaimSummary()
	if summary.TestSourceObserved {
		return Requirement{}, false
	}
	if summary.TestInventory == "COMPLETE" && summary.TestTotalKnown && summary.TestTotal == 0 {
		return Requirement{}, false
	}
	switch {
	case summary.TestTotalKnown && summary.TestTotal > 0,
		len(summary.TestPaths) > 0:
		// A semantic test inventory named actual tests. The overview's bare
		// test_files count is not enough to require a read: it does not name a
		// file, and a partial snapshot can report the count without exposing a
		// test declaration to inspect.
	default:
		return Requirement{}, false
	}
	reason := "the inventory discovered tests; read at least one test's assertions, not only its name or file count"
	if len(summary.TestPaths) > 0 {
		reason += "; next: read " + summary.TestPaths[0]
	}
	return Requirement{Key: "test_behavior", Reason: reason}, true
}

// mutationPlanFilesDone returns the planned paths that have not changed yet.
// A planned path also covers descendants so a directory-level plan entry is
// satisfied by any changed file beneath it.
func mutationPlanFilesDone(shape TaskShape, execution ExecutionState) []string {
	var missing []string
	for _, raw := range shape.PlannedFiles {
		path := cleanPath(raw)
		if path == "" {
			continue
		}
		if _, ok := resolveTargetPath(path, execution.MutatedPaths); ok {
			continue
		}
		prefix := path + "/"
		covered := false
		for _, mutated := range execution.MutatedPaths {
			mutated = cleanPath(mutated)
			if mutated == path || strings.HasPrefix(mutated, prefix) {
				covered = true
				break
			}
		}
		if !covered {
			missing = append(missing, path)
		}
	}
	return missing
}

// mutationTargetsDone reports whether every explicitly named path changed.
func mutationTargetsDone(shape TaskShape, execution ExecutionState) bool {
	if len(shape.Mutation.Paths) == 0 {
		return execution.Mutated
	}
	for _, path := range shape.Mutation.Paths {
		if _, ok := resolveTargetPath(path, execution.MutatedPaths); !ok {
			return false
		}
	}
	return true
}

// failureRecordReason renders one failure in evidence terms for the model and
// audit. It names the class, not vendor prose.
func failureRecordReason(record FailureRecord) string {
	class := string(record.Class)
	if class == "" {
		class = "unclassified"
	}
	if record.RequestLevel() {
		return record.Tool + " rejected an invocation with " + class + " (" +
			itoa(record.Failures) + " rejection(s)" +
			refusalSuffix(record) + "); the capability remains available"
	}
	reason := record.Tool + " failed with " + class + " (" +
		itoa(record.Failures) + " attempt(s)"
	if record.Refusals > 0 {
		reason += ", " + itoa(record.Refusals) + " identical refusal(s)"
	}
	return reason + ")"
}

// refusalSuffix renders the repeated-refusal count once, without duplicating
// the closing parenthesis between the request-level and capability branches.
func refusalSuffix(record FailureRecord) string {
	if record.Refusals <= 0 {
		return ""
	}
	return ", " + itoa(record.Refusals) + " identical refusal(s)"
}

// nextRequiredEvidence is nextEvidence with the workspace capability facts.
//
// A source-free workspace has no entry point to read and no import to follow.
// Telling the model to do either is a dead end; its complete inventory is the
// structural observation the requirement asks for.
func nextRequiredEvidence(shape TaskShape, key string) string {
	if shape.RepositoryFacts.HasSourceCode() {
		return nextEvidence(key)
	}
	switch key {
	case "repository_overview", "repository_survey":
		return "run the structure tool with view=overview, then read any documentation or configuration it lists; a workspace without source files has no entry point to follow, so a complete file inventory is its repository structure"
	}
	return nextEvidence(key)
}

// nextEvidence renders the highest-value next observation for a requirement.
func nextEvidence(key string) string {
	return nextEvidenceFor(ExecutionState{}, key)
}

// nextEvidenceFor is nextEvidence with the evidence the run already holds.
//
// A motion, loop, coverage, or appearance check needs a selector. When the run
// has enumerated the animated components, naming one removes the guess: a
// recorded run received the generic instruction, listed twenty candidates, and
// never built the check. The candidate is advice, not a binding selection; the
// completion contract still judges the target the check actually measured.
func nextEvidenceFor(execution ExecutionState, key string) string {
	base := nextEvidenceText(key)
	if !strings.HasPrefix(key, "verification:") {
		return base
	}
	switch contract.Observation(strings.TrimPrefix(key, "verification:")) {
	case contract.ObserveMotion, contract.ObserveLoop, contract.ObserveCoverage, contract.ObserveVisual:
	default:
		return base
	}
	for _, candidate := range execution.Candidates {
		if candidate.Selector != "" {
			return base + fmt.Sprintf(`; an enumerated candidate is %q. Run the check now or change the target; another survey cannot establish the missing observation. Every check URL must be an absolute loopback URL or a {url}/path with a declared service`, candidate.Selector)
		}
	}
	return base
}

// verificationActionReady reports whether the runtime has supplied everything
// a selector-based verification action needs: exactly one missing verification
// observation of a selector class and at least one enumerated candidate with a
// selector. It is the boundary between evidence selection and action
// construction, not a grant to run the check.
func verificationActionReady(suff Sufficiency, execution ExecutionState) (contract.Observation, agent.TargetCandidate, bool) {
	if suff.Stage != StageVerify || suff.Kind != BlockNone || len(suff.Missing) != 1 {
		return "", agent.TargetCandidate{}, false
	}
	key := suff.Missing[0]
	if !strings.HasPrefix(key, "verification:") {
		return "", agent.TargetCandidate{}, false
	}
	observation := contract.Observation(strings.TrimPrefix(key, "verification:"))
	switch observation {
	case contract.ObserveMotion, contract.ObserveLoop, contract.ObserveCoverage, contract.ObserveVisual:
	default:
		return "", agent.TargetCandidate{}, false
	}
	for _, candidate := range execution.Candidates {
		if candidate.Selector != "" {
			return observation, candidate, true
		}
	}
	return "", agent.TargetCandidate{}, false
}

func nextEvidenceText(key string) string {
	switch {
	case strings.HasPrefix(key, "target_state:"):
		path := strings.TrimPrefix(key, "target_state:")
		if path == "answer" {
			return "read the repository coordinate the answer names"
		}
		return "read " + path + " or list its directory to establish whether it exists"
	case strings.HasPrefix(key, "target_content:"):
		return "read " + strings.TrimPrefix(key, "target_content:") + " or query its declarations"
	case strings.HasPrefix(key, "target_coordinates:"):
		return "locate the requested declaration with the symbols tool"
	case key == "repository_overview":
		return "list the repository root and read the entry point or module file"
	case key == "repository_survey":
		return "read the entry point, then follow an import or call it names into that module and read it; a broad account needs the entry point plus at least one implementation file it leads to, not a file inventory"
	case key == "implementation_observation":
		return "read the implementation file that contains the requested change; documentation and manifests are not enough to choose an edit"
	case key == "investigation_conclusion":
		return "call the conclude tool with status FINAL, " +
			contract.ConclusionDefect.VerdictList() +
			", the evidence that supports it, and any remaining uncertainty"
	case strings.HasPrefix(key, "investigation_target:"):
		return "inspect " + strings.TrimPrefix(key, "investigation_target:") + " and determine the named uncertainty; do not repeat the same conclusion until this observation exists"
	case strings.HasPrefix(key, "facet:"):
		return nextFacetEvidence(EvidenceFacet(strings.TrimPrefix(key, "facet:")))
	case key == "test_inventory":
		return "query the structure tool with view=tests, unscoped, and inspect scope, inventory, and structural completeness; an overview test_files count is not a filtered inventory"
	case key == "test_inventory_observed":
		return "query the structure tool with view=tests and use the returned test declarations; a test_files count is not a semantic inventory"
	case key == "test_behavior":
		return "read one of the discovered test files and use its assertions to explain the behavior under test; a test name or file count is not behavior"
	case key == "external_observation":
		return "use the external capability the request named and observe its result"
	case key == "verification":
		return "run the requested check and require a successful result"
	case strings.HasPrefix(key, "baseline:"):
		switch contract.Observation(strings.TrimPrefix(key, "baseline:")) {
		case contract.ObserveCoverage:
			return "choose a selector that currently lacks the requested coverage (not one of the elements the targets list already shows moving), then run a browser verify motion check with repeat, cover, and items set; a failing coverage sample is the expected baseline"
		case contract.ObserveLoop:
			return "choose a selector that does not currently complete the loop (not one of the elements the targets list already shows moving), then run a browser verify motion check with motion.selector and motion.repeat; a failing sample is the expected baseline"
		case contract.ObserveMotion:
			return "choose a static content element that has no animation (the targets list names elements that already move; they cannot prove a new addition), serve the page over HTTP (if a port is already serving it, name that URL without a service block), then run a browser verify motion check on that selector; a failing motion sample is the expected baseline"
		case contract.ObserveVisual:
			return "choose the surface whose current appearance differs from the request, then run a browser verify appearance check; a failing appearance sample is the expected baseline"
		case contract.ObserveBehavioral:
			return "choose a target that does not currently exhibit the requested behavior, then run a live service or browser verify check; a failing sample is the expected baseline"
		default:
			return "observe a target without the requested behavior before changing it; a failing sample is the expected baseline"
		}
	case key == "verification:temporal":
		return "run a bounded observation (for example browser_live assert with timeout_ms) that polls until the expected state transition settles before the window expires; a single discrete assertion is not temporal evidence"
	case strings.HasPrefix(key, "verification:adversarial"):
		switch {
		case strings.HasSuffix(key, ":"+string(contract.AdversarialSecrets)):
			return "run a negative check that proves no secret leaked (for example browser_live assert kind=text_not_contains with adversarial_kind=secrets on the rendered surface); a positive check is not adversarial evidence"
		case strings.HasSuffix(key, ":"+string(contract.AdversarialScope)):
			return "keep every change inside the requested mutation scope; an out-of-scope or unattributed mutation fails this adversarial requirement"
		case strings.HasSuffix(key, ":"+string(contract.AdversarialTransaction)):
			return "stage every mutation through an agent-tx transaction; a host mutation outside a transaction fails this adversarial requirement"
		default:
			return "run a negative check that proves the forbidden condition is absent; a positive check is not adversarial evidence"
		}
	case strings.HasPrefix(key, "verification:"):
		switch contract.Observation(strings.TrimPrefix(key, "verification:")) {
		case contract.ObserveCoverage:
			return "run a browser verify motion check with repeat set to one repeated unit and cover/items set to the viewport and repeated cards; every sampled phase must fill the viewport within maxGap"
		case contract.ObserveLoop:
			return "run a browser verify check with motion.repeat set to one repeated unit and sample the full animation cycle; the measured advance must equal that unit"
		case contract.ObserveMotion:
			return "run a browser verify check with motion.selector and sample the animation timeline; a rendered snapshot cannot establish movement"
		case contract.ObserveBehavioral:
			return "run a live service or browser verify check that observes the rendered result; a build or isolated unit test cannot establish it"
		case contract.ObserveInteraction:
			return "use browser_live: if the page is not already open, start its server as a background job (a resumable task keeps its jobs across pause and review; a server from a previous detached session or a foreground bash '&' call must be started again), open the URL, observe the control, act on it — click, or press and then release for a hold control — observe the resulting state, and assert the expected transition; do not call open again once the page is open, and geometry or an appearance check cannot prove that the control did anything. If browser_live cannot complete the interaction within the bounded window (for example a canvas or hold-to-wait control), declare a deterministic scripted check with verify: kind=script, assertion=interaction, command running a Playwright/Node/shell script that exits non-zero unless its explicit state-transition assertion holds; a passing script carries labeled scripted interaction evidence"
		case contract.ObserveVisual:
			return "run a browser verify check with appearance.selector and appearance.effect; a behavioral check proves the page ran, not how the surface looked"
		case contract.ObserveTest:
			return "run the project's tests or a live check that exercises the requested behavior"
		}
		return "run the requested check and require a successful result"
	case key == "execution_result":
		return "run the requested command and observe its terminal state"
	case key == "runtime_observation":
		return "launch the project's entry point with the verify capability, declare readiness, and observe a passing HTTP/browser/command check against the live process; a command that merely exited is not the runtime"
	default:
		return "acquire evidence for " + key
	}
}

// outcomePath extracts a repository-relative path from a tool outcome.
func outcomePath(outcome agent.ToolOutcome) string {
	details := detailsMap(outcome.Result.Details)
	if path := detailString(details, "path"); path != "" {
		return cleanPath(path)
	}
	if path := argString(outcome.Args, "path"); path != "" {
		return cleanPath(path)
	}
	return ""
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
