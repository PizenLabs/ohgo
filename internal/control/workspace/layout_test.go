package workspace

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A layout request framed as a desired state is a repository change. The
// recorded failure classified it as informational, so BUILD exposed only
// observation tools (read/ls/grep/symbols/structure); the agent could see the
// hero and the INSTALL section but had no edit capability and ended in review
// with the change never attempted.
func TestLayoutDesireIsAMutationObjective(t *testing.T) {
	const objective = `I would like the main screen—preceding the "00. INSTALL" section—to occupy its own dedicated space within the layout, rather than being attached to the content section further down the webpage.`

	if got := Classify(objective); got != IntentExecute {
		t.Fatalf("Classify = %s, want %s", got, IntentExecute)
	}
	if !RequestsMutation(objective) {
		t.Fatal("RequestsMutation = false, want a repository change")
	}
	intent := BuildIntentContract(objective)
	if intent.Kind != contract.ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", intent.Kind)
	}
	if !contract.LayoutObjective(intent.Objective) {
		t.Fatal("the layout outcome was not recognized")
	}
	requirement := AnalyzeRequest(objective)
	if requirement.Capability != CapabilityMutate || requirement.Strength != StrengthStrong {
		t.Fatalf("requirement = %+v, want a strong mutation requirement", requirement)
	}
}

// The same imperative frames work for other layout verbs; the change frame,
// not a single vocabulary word, is what makes the request a mutation.
func TestLayoutChangeFramesAreMutations(t *testing.T) {
	for _, objective := range []string{
		"Move the hero section above the INSTALL content.",
		"Make the main screen occupy its own full-width band.",
		"I want the hero to sit above the rest of the page content.",
		"The site header should span the full viewport.",
	} {
		if !RequestsMutation(objective) {
			t.Errorf("RequestsMutation(%q) = false, want a change", objective)
		}
		if got := BuildIntentContract(objective).Kind; got != contract.ObjectiveMutation {
			t.Errorf("kind(%q) = %s, want mutation", objective, got)
		}
	}
}

// Discussing a layout is not a request to change it. The vocabulary alone must
// not promote a read question into BUILD, or the runtime would answer by
// editing something the user only asked about.
func TestLayoutDescriptionStaysInformational(t *testing.T) {
	for _, objective := range []string{
		"Explain the layout of the home page and where the hero sits.",
		"I would like to understand the page layout and its sections.",
		"Read the layout section of the documentation.",
		"Describe the position of the hero relative to the INSTALL section.",
	} {
		if RequestsMutation(objective) {
			t.Errorf("RequestsMutation(%q) = true, want no change request", objective)
		}
		if got := BuildIntentContract(objective).Kind; got != contract.ObjectiveInformational {
			t.Errorf("kind(%q) = %s, want informational", objective, got)
		}
		if got := AnalyzeRequest(objective).Capability; got == CapabilityMutate {
			t.Errorf("AnalyzeRequest(%q) = mutate, want a read capability", objective)
		}
	}
}
