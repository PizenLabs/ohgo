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

// A corrective follow-up that reports the rendered result is still wrong is a
// layout change, not a conversation. Without the change frame around the
// layout outcome the classifier fell back to READ, the projection offered no
// tools, and the correction could only be answered with prose.
func TestLayoutCorrectionIsAMutationObjective(t *testing.T) {
	const correction = "however, it is still asymmetrical, please help me adjust the layout"
	if !RequestsMutation(correction) {
		t.Fatal("RequestsMutation = false, want a layout change")
	}
	intent := BuildIntentContract(correction)
	if intent.Kind != contract.ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", intent.Kind)
	}
	if !intent.BehavioralObjective || !contract.LayoutObjective(intent.Objective) {
		t.Fatalf("contract = behavioral:%v layout:%v, want a rendered-geometry oracle",
			intent.BehavioralObjective, contract.LayoutObjective(intent.Objective))
	}
	if intent.Ambiguous {
		t.Fatalf("contract = %+v, want a bounded layout objective", intent)
	}
}

// The geometry vocabulary must name the defect, not only the desired state.
// "asymmetrical" is the observation a correction reports; a pattern that only
// recognizes "symmetric" misses the user's own words.
func TestLayoutObjectiveRecognizesAsymmetry(t *testing.T) {
	for _, text := range []string{
		"the footer is still asymmetric",
		"the columns are misaligned",
		"the middle item is off-center",
		"the spacing is uneven",
	} {
		if !contract.LayoutObjective(text) {
			t.Errorf("LayoutObjective(%q) = false, want a layout outcome", text)
		}
	}
}

// A source-code "layout" subject is a repository change, not a rendered
// geometry outcome. Requiring a browser observation for it would make a
// correct refactor incomplete.
func TestCodeLayoutSubjectDoesNotRequireARenderedObservation(t *testing.T) {
	const objective = "Move the layout package to internal/ui."
	if !RequestsMutation(objective) {
		t.Fatal("RequestsMutation = false, want a repository change")
	}
	intent := BuildIntentContract(objective)
	for _, requirement := range intent.Verification {
		if requirement.Observation == contract.ObserveBehavioral {
			t.Fatalf("code layout objective acquired a rendered observation: %+v", intent.Verification)
		}
	}
	if !contract.LayoutObjective(objective) || contract.RenderedLayoutObjective(objective) {
		t.Fatalf("layout vocabulary = %v rendered = %v, want a code subject",
			contract.LayoutObjective(objective), contract.RenderedLayoutObjective(objective))
	}
}

// A correction can supply the oracle an ambiguous objective never named. The
// strengthened contract is no longer ambiguous, and its completion now
// requires an observed behavior.
func TestStrengthenObservationRepairsAStaleAmbiguity(t *testing.T) {
	const issue = "the request does not name a verifiable target or behavioural check"
	intent := BuildIntentContract("redesign the footer")
	if !intent.Ambiguous {
		t.Fatalf("fixture contract = %+v, want the targetless ambiguity", intent)
	}
	strengthened, changed := StrengthenObservation(intent, contract.ObserveBehavioral)
	if !changed {
		t.Fatal("the behavioral observation did not change the contract")
	}
	if strengthened.Ambiguous || !strengthened.BehavioralObjective {
		t.Fatalf("strengthened = ambiguous:%v behavioral:%v, want a bounded behavioral objective",
			strengthened.Ambiguous, strengthened.BehavioralObjective)
	}
	for _, remaining := range strengthened.Issues {
		if remaining == issue {
			t.Fatal("the stale ambiguity issue survived strengthening")
		}
	}
}
