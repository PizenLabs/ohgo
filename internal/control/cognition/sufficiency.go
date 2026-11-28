package cognition

import (
	"fmt"
	"sort"
	"strings"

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
)

// MaxConsecutiveNoProgress is the semantic circuit breaker for a run that keeps
// observing without changing the task.
//
// A turn is progress when it applies a change, observes a successful check,
// changes the sufficiency stage or the unmet requirements, or establishes an
// explicit blocker. During the verification stage, new evidence alone is not
// progress: the task already has a change waiting for its check, and another
// read cannot close that obligation. That wait is bounded by
// MaxVerifyObservationTurns instead, which restarts on a new change; this
// counter must not also count the same turns against a smaller bound. The bound
// is deliberately independent of the model-turn budget; it stops the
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
// The window is derived from the enclosing grant: at most half of the model
// turns still available may be spent at a boundary whose deliverable is an
// action. That keeps the bound finite and proportional, so a long first pass
// over a real project is not cut short by a constant unrelated to its size,
// while the observation phase can never consume the whole grant. A grant too
// tight to hold the floor is its own bound.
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

// MaxVerifyObservationTurns bounds how long a change may remain at the
// verification boundary without a successful check. A change is new work and
// restarts the window; without one, another turn cannot establish the pending
// verification, whether the model is still reading or repeating a failing
// check. This is the sole bound at that boundary, so the generic no-progress
// counter does not close the surface first. Verification is a concrete,
// already-available action, so its window is a constant rather than a share of
// the grant.
const MaxVerifyObservationTurns = 8

// MaxConclusionAttempts bounds a provisional conclusion that names the same
// unresolved code coordinate. It lives with the other semantic bounds because
// it closes an investigation attempt, not a resource grant.
const MaxConclusionAttempts = 3

// VerificationRecord is one successful check at a run position.
type VerificationRecord struct {
	Position int
	Check    contract.VerificationCheck
	Class    agent.VerificationClass
	Scopes   []string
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
	// LastMutation is the outcome position of the last change.
	LastMutation int
	// LastVerification is the outcome position of the last successful check.
	LastVerification int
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
}

// SummarizeExecution folds completed turns into an ExecutionState.
func SummarizeExecution(turns []agent.Turn) ExecutionState {
	state := ExecutionState{
		LastMutation:     -1,
		LastVerification: -1,
		LastExecution:    -1,
		PendingFailures:  map[string]int{},
	}
	position := 0
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			state.ToolCalls++
			if outcome.Result.IsError {
				if !outcome.Refused() && !outcome.Result.NegativeObservation() {
					state.FailedActions++
					state.PendingFailures[outcome.ToolName]++
				}
				position++
				continue
			}
			definite := outcome.Result.Mutates || (outcome.Authorization != nil && outcome.Authorization.Mutates)
			if definite {
				state.Mutated = true
				state.LastMutation = position
				if path := outcomePath(outcome); path != "" {
					state.MutatedPaths = appendUnique(state.MutatedPaths, path)
				} else {
					state.MutatedUnattributed = true
				}
			}
			if outcome.Result.Executes && outcome.Result.Finished {
				state.Executed = true
				state.LastExecution = position
			}
			if outcome.Result.Runtime != nil {
				state.RuntimeObserved = true
				state.Executed = true
				state.LastExecution = position
			}
			if outcome.Result.Executes && !outcome.Result.Finished {
				state.BackgroundStarted = true
			}
			if outcome.Result.Verifies {
				state.Executed = true
				state.LastVerification = position
				record := VerificationRecord{
					Position: position,
					Check:    outcome.Result.Verification.EffectiveCheck(),
					Class:    outcome.Result.Verification.Class.EffectiveClass(),
				}
				if outcome.Result.Verification != nil {
					for _, scope := range outcome.Result.Verification.Scopes {
						if scope.All {
							record.Scopes = append(record.Scopes, "*")
							continue
						}
						record.Scopes = append(record.Scopes, scope.Path)
					}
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
		LastVerification: -1,
		LastExecution:    -1,
		PendingFailures:  map[string]int{},
	}
	if state == nil {
		return out
	}
	for _, item := range state.Items {
		if item.Status == StatusRequired || item.Status == StatusUnknown {
			continue
		}
		out.ToolCalls++
		switch {
		case isMutationEvidence(item):
			out.Mutated = true
			out.LastMutation = maxInt(out.LastMutation, item.Seq)
			if path := cleanPath(item.Source.Path); path != "" {
				out.MutatedPaths = appendUnique(out.MutatedPaths, path)
			} else {
				out.MutatedUnattributed = true
			}
		case isVerificationEvidenceItem(item):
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
			record := VerificationRecord{Position: item.Seq, Check: check, Class: class.EffectiveClass()}
			if scope != "" {
				record.Scopes = append(record.Scopes, scope)
			}
			out.Verifications = append(out.Verifications, record)
			out.LastVerification = maxInt(out.LastVerification, item.Seq)
		}
		if item.Executed {
			out.Executed = true
			out.LastExecution = maxInt(out.LastExecution, item.Seq)
		}
		if item.Runtime {
			out.RuntimeObserved = true
			out.Executed = true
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
	return out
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
	// VerificationConflict reports that an open user-reported contradiction of
	// the last verification bounds the next action. The missing requirement is
	// behavioral verification, not another change.
	VerificationConflict bool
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
	// tool from a repository question that had read nothing.
	evidence.ensureRequirements(shape)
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
			if !containsString(shape.Mutation.Paths, path) {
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
			result.Next = append(result.Next, nextEvidence(requirement.Key))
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
		targetsDone := mutationTargetsDone(shape, execution)
		if execution.Mutated {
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
				result.Next = append(result.Next, nextEvidence("verification"))
				result.Reasons = append(result.Reasons, "a change was observed but no successful check followed it")
				return result
			}
			result.Stage = StageComplete
			result.Reasons = append(result.Reasons, "the requested change and its verification are observed")
			return result
		}
		result.State = Sufficient
		result.Stage = StageAct
		result.Reasons = append(result.Reasons, "the required pre-change evidence is known")
		return result
	case contract.ObjectiveExecution:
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
			result.Next = append(result.Next, nextEvidence("verification"))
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
		missing = append(missing, requirement)
	}
	if requirement, ok := testSurveyRequirement(shape, evidence); ok {
		missing = append(missing, requirement)
	}
	if requirement, ok := testBehaviorRequirement(shape, evidence); ok {
		missing = append(missing, requirement)
	}
	return missing
}

// testSurveyRequirement reports the semantic test-inventory query a broad
// survey owes when the overview already counted test files.
//
// A metadata count is enough to know tests exist and not enough to describe
// them. Without this requirement a project account could stop at
// "test_files: 5" and then claim tests are absent or unexamined while the
// inventory already named them. A partial tests view still satisfies the
// acquisition: the point is to observe the semantic inventory, not to pretend
// an unparsed snapshot is complete.
func testSurveyRequirement(shape TaskShape, evidence *EvidenceState) (Requirement, bool) {
	if evidence == nil || shape.Kind != contract.ObjectiveInformational ||
		!shape.RepositoryScope || !shape.BroadRepositoryAnalysis {
		return Requirement{}, false
	}
	for _, need := range shape.RequiredKnowledge {
		if need.Key == "test_inventory" {
			// The request already asked about tests; its complete-inventory
			// requirement is stricter and owns the acquisition.
			return Requirement{}, false
		}
	}
	summary := evidence.ClaimSummary()
	if summary.TestInventory != "NOT_QUERIED" || !summary.TestFilesKnown || summary.TestFiles <= 0 {
		return Requirement{}, false
	}
	return Requirement{
		Key: "test_inventory_observed",
		Reason: "the overview reports " + itoa(summary.TestFiles) +
			" test file(s); query structure view=tests before describing the suite or its absence",
	}, true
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
		!shape.RepositoryScope || !shape.BroadRepositoryAnalysis {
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

// mutationTargetsDone reports whether every explicitly named path changed.
func mutationTargetsDone(shape TaskShape, execution ExecutionState) bool {
	if len(shape.Mutation.Paths) == 0 {
		return execution.Mutated
	}
	for _, path := range shape.Mutation.Paths {
		if !containsString(execution.MutatedPaths, path) {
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

// nextEvidence renders the highest-value next observation for a requirement.
func nextEvidence(key string) string {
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
