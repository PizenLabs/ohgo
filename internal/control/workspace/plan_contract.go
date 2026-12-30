package workspace

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// PlanExecutionContract derives the executable completion contract for a
// human-approved ASK plan. The plan's goal is the approved execution
// objective; the plan artifact remains advisory context, while this contract
// gives BUILD the mutation and verification boundary the approval authorized.
func PlanExecutionContract(base IntentContract, goal string) IntentContract {
	objective := strings.TrimSpace(goal)
	if objective == "" {
		objective = strings.TrimSpace(base.Objective)
	}
	if objective == "" {
		objective = "execute the approved plan"
	}
	// Seed from an imperative mutation phrase so grounding, constraints, and
	// verification extraction come from the same deterministic classifier as
	// every other request. The resulting contract is then pinned to the plan
	// goal and to the mutation kind the human approved.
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
	if len(derived.Verification) == 0 {
		derived.Verification = []contract.VerificationRequirement{{Kind: contract.VerifyAny}}
	}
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
