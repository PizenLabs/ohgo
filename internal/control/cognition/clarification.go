package cognition

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// MaterialAmbiguityClarification returns the early clarification the model
// must obtain from the user before mutating or executing.
//
// It is non-empty only when the contract grounding flagged a material
// ambiguity: a dimension whose resolution changes what may be executed. An
// unverifiable target is not a clarification request; that is an answer
// limitation, handled by the completion contract. Asking early keeps the run
// from guessing an option and only learning about the ambiguity at the repair
// stage.
func MaterialAmbiguityClarification(shape TaskShape) (string, bool) {
	if len(shape.MaterialAmbiguities) == 0 {
		return "", false
	}
	if shape.Kind != contract.ObjectiveMutation && shape.Kind != contract.ObjectiveExecution {
		return "", false
	}
	details := make([]string, 0, len(shape.MaterialAmbiguities))
	for _, detail := range shape.MaterialAmbiguities {
		detail = strings.TrimSpace(detail)
		if detail == "" {
			continue
		}
		details = append(details, bound(detail, 200))
	}
	if len(details) == 0 {
		return "", false
	}
	return "Clarification required before mutation or execution: ask the user to resolve " +
		strings.Join(details, "; ") +
		". Read-only observation may continue meanwhile; do not pick an option on the user's behalf.", true
}

// EarlyClarification reports the clarification while the run has not mutated
// or executed anything yet. Once a change or process has run, the ambiguity is
// no longer "early": the completion and review path owns the verdict.
func EarlyClarification(shape TaskShape, execution ExecutionState) (string, bool) {
	if execution.Mutated || execution.Executed {
		return "", false
	}
	return MaterialAmbiguityClarification(shape)
}
