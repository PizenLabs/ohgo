package workspace

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// BuildIntentContractWithContext derives the turn's contract from the current
// user text, resolving a bare deictic follow-up against the immediately
// preceding user request when that request still carries the actionable work.
//
// The current text is still the instruction. This helper only fills the
// referent for an elliptical message such as "this project" that follows a
// mutation or execution request in the same conversation. It never widens a
// request that states its own read, investigate, execution, or mutation goal.
func BuildIntentContractWithContext(text, previousUser string) IntentContract {
	current := BuildIntentContract(text)
	if !isBareContextReference(text, current) {
		return current
	}
	previous := strings.TrimSpace(previousUser)
	if previous == "" || strings.EqualFold(previous, strings.TrimSpace(text)) {
		return current
	}
	prior := BuildIntentContract(previous)
	if prior.Kind != contract.ObjectiveMutation && prior.Kind != contract.ObjectiveExecution {
		return current
	}
	return cloneIntentContract(prior)
}

// isBareContextReference reports whether the prompt names only the referent of
// an earlier request rather than naming its own action. The vocabulary is
// deliberately finite: a question, an explicit verb, or a composed objective
// is never replaced by the previous turn.
func isBareContextReference(text string, current IntentContract) bool {
	if current.Kind != contract.ObjectiveInformational || current.DirectCommand {
		return false
	}
	if current.Grounding != nil {
		if current.Grounding.Action != contract.GroundingUnknown || len(current.Grounding.Actions) > 0 {
			return false
		}
	}
	normalized := stripPoliteness(normalizeRequest(text))
	if normalized == "" || strings.Contains(normalized, ",") {
		return false
	}
	fields := strings.Fields(normalized)
	if len(fields) == 0 || len(fields) > 4 {
		return false
	}
	if len(fields) == 1 {
		switch fields[0] {
		case "this", "that", "it":
			return true
		}
	}
	referent := false
	subject := false
	for _, field := range fields {
		switch field {
		case "this", "that", "these", "those", "it", "its", "the", "our":
			referent = true
		case "project", "projects", "repository", "repositories", "repo", "repos",
			"codebase", "workspace", "app", "application", "site", "program",
			"product", "code", "file", "files":
			subject = true
		}
	}
	return referent && subject
}

// cloneIntentContract deep-copies the bounded contract a context resolution
// carries forward.
func cloneIntentContract(in IntentContract) IntentContract {
	out := in
	out.Targets = append([]Target(nil), in.Targets...)
	out.ExpectedChanges = append([]ExpectedChange(nil), in.ExpectedChanges...)
	out.Verification = append([]VerificationRequirement(nil), in.Verification...)
	out.PlannedFiles = append([]string(nil), in.PlannedFiles...)
	out.Acceptance = append([]AcceptanceRequirement(nil), in.Acceptance...)
	out.RequiredFacets = append([]RequiredFacet(nil), in.RequiredFacets...)
	out.Issues = append([]string(nil), in.Issues...)
	if in.Grounding != nil {
		grounding := *in.Grounding
		grounding.Actions = append([]contract.GroundingAction(nil), in.Grounding.Actions...)
		grounding.Entities = append([]contract.Entity(nil), in.Grounding.Entities...)
		grounding.Scope.Values = append([]string(nil), in.Grounding.Scope.Values...)
		grounding.Constraints = append([]string(nil), in.Grounding.Constraints...)
		grounding.Assumptions = append([]contract.Assumption(nil), in.Grounding.Assumptions...)
		grounding.Ambiguities = append([]contract.Ambiguity(nil), in.Grounding.Ambiguities...)
		out.Grounding = &grounding
	}
	return out
}
