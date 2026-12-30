package workspace

import (
	"path"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// PlanExecutionSpec is the bounded plan metadata that shapes the executable
// contract after a human approves plan execution.
type PlanExecutionSpec struct {
	Goal         string
	Files        []string
	Verification []string
}

// PlanExecutionContract derives the executable completion contract for a
// human-approved ASK plan that carries no structured metadata.
func PlanExecutionContract(base IntentContract, goal string) IntentContract {
	return PlanExecutionContractFor(base, PlanExecutionSpec{Goal: goal})
}

// PlanExecutionContractFor derives the executable completion contract for a
// human-approved ASK plan. The plan's goal is the approved execution
// objective; approved files and verification checks supply the execution
// boundary explicitly instead of re-reading verification words from the goal
// prose.
func PlanExecutionContractFor(base IntentContract, spec PlanExecutionSpec) IntentContract {
	objective := strings.TrimSpace(spec.Goal)
	if objective == "" {
		objective = strings.TrimSpace(base.Objective)
	}
	if objective == "" {
		objective = "execute the approved plan"
	}
	// Seed from an imperative mutation phrase so grounding and constraints
	// come from the same deterministic classifier as every other request. The
	// resulting contract is then pinned to the plan goal and to the mutation
	// kind the human approved.
	derived := BuildIntentContract("Implement this plan: " + objective)
	derived.Objective = objective
	derived.Kind = contract.ObjectiveMutation
	derived.ConditionalMutation = false
	derived.Deferred = false
	derived.DirectCommand = false
	derived.ExecutionMode = contract.ExecutionCommand
	derived.Ambiguous = false
	derived.Issues = nil
	derived.BehavioralObjective = true
	derived.Verification = planVerificationRequirements(spec.Verification)
	if len(derived.Verification) == 0 {
		derived.Verification = []contract.VerificationRequirement{{Kind: contract.VerifyAny}}
	}
	derived.PlannedFiles = normalizePlanFiles(spec.Files)
	if derived.Grounding == nil {
		derived.Grounding = &contract.IntentGrounding{Objective: objective}
	}
	derived.Grounding.Objective = objective
	derived.Grounding.MutationIntent = true
	if !derived.Grounding.HasAction(contract.GroundingMutate) {
		derived.Grounding.Actions = append([]contract.GroundingAction{contract.GroundingMutate}, derived.Grounding.Actions...)
	}
	derived.Grounding.Action = contract.GroundingMutate
	return derived
}

// planVerificationRequirements translates the plan's explicit verification
// contract into structured checks. Prose checks that name no recognized
// command fall back to VerifyAny; the plan context still carries their human
// wording to BUILD.
func planVerificationRequirements(lines []string) []contract.VerificationRequirement {
	var out []contract.VerificationRequirement
	for _, line := range lines {
		for _, req := range verificationRequirements(line, contract.ObjectiveMutation) {
			seen := false
			for _, existing := range out {
				if existing == req {
					seen = true
					break
				}
			}
			if !seen {
				out = append(out, req)
			}
		}
	}
	return out
}

// normalizePlanFiles bounds and canonicalizes plan paths while preserving
// their order. Invalid paths are ignored: the approved plan already validates
// its own structure, and an unusable path must not silently widen the task.
func normalizePlanFiles(files []string) []string {
	var out []string
	seen := make(map[string]bool, len(files))
	for _, raw := range files {
		file := strings.TrimSpace(strings.Trim(raw, "`'\""))
		file = strings.TrimPrefix(file, "./")
		file = path.Clean(file)
		if file == "." || file == "" || strings.HasPrefix(file, "../") || strings.HasPrefix(file, "/") {
			continue
		}
		if seen[file] {
			continue
		}
		seen[file] = true
		out = append(out, file)
	}
	return out
}

// PlanRevisionContract derives the informational planning contract for a plan
// being edited or awaiting re-approval. The human BUILD grant remains in the
// task's ExecutionContract; the completion contract no longer claims the
// previously approved plan is executable until it is approved again.
func PlanRevisionContract(base IntentContract, goal string) IntentContract {
	objective := strings.TrimSpace(goal)
	if objective == "" {
		objective = strings.TrimSpace(base.Objective)
	}
	if objective == "" {
		objective = "review the plan"
	}
	derived := BuildIntentContract("Review this plan: " + objective)
	derived.Objective = objective
	derived.Kind = contract.ObjectiveInformational
	derived.ConditionalMutation = false
	derived.Deferred = false
	derived.DirectCommand = false
	derived.ExecutionMode = ""
	derived.Ambiguous = false
	derived.Issues = nil
	derived.BehavioralObjective = false
	derived.Verification = nil
	if derived.Grounding == nil {
		derived.Grounding = &contract.IntentGrounding{}
	}
	derived.Grounding.Objective = objective
	derived.Grounding.MutationIntent = false
	derived.Grounding.Action = contract.GroundingRead
	derived.Grounding.Actions = []contract.GroundingAction{contract.GroundingRead}
	return derived
}
