package tui

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// The production contract builder plus shape builder must classify the logged
// dangerous-bug prompt as a repository-scoped FUZZ investigation with the
// structural, execution, survey, and verdict requirements intact.
func TestDangerousBugPromptBuildsRepositoryInvestigationShape(t *testing.T) {
	prompt := "ok, proceed to investigate potential dangerous bugs"
	if got := workspace.Classify(prompt); got != workspace.IntentInvestigate {
		t.Fatalf("intent = %s, want investigate", got)
	}
	intent := workspace.BuildIntentContract(prompt)
	if intent.Kind != contract.ObjectiveInformational {
		t.Fatalf("kind = %s, want informational", intent.Kind)
	}
	shape := cognition.BuildShape(intent, cognition.ShapeParams{
		Authority: "fuzz",
		Intent:    "investigate",
		Facts:     cognition.RepositoryFacts{Go: true},
	})
	if !shape.Investigation || !shape.RepositoryScope || !shape.NeedsCodeNavigation || !shape.NeedsExecution {
		t.Fatalf("shape = %+v, want investigation with repository/code/execution flags", shape)
	}
	if shape.StructuralDepth == cognition.StructuralNone {
		t.Fatalf("structural depth = %s, want code navigation enabled", shape.StructuralDepth)
	}
	needs := map[string]bool{}
	for _, need := range shape.RequiredKnowledge {
		needs[need.Key] = true
	}
	for _, want := range []string{
		"repository_overview", "repository_survey", "execution_result", "investigation_conclusion",
	} {
		if !needs[want] {
			t.Fatalf("required knowledge = %v, missing %q", needs, want)
		}
	}
}
