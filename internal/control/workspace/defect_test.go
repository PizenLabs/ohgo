package workspace

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A flat report that the running product hangs, freezes, crashes, or stops
// responding is a repair request even though it heads with a noun rather than
// an imperative verb. Treating it as informational let the runtime answer
// without editing or ever reading the catch logic.
func TestBehavioralFailureReportIsMutationDefect(t *testing.T) {
	for _, prompt := range []string{
		"The game won't hang when I hook an old boot instead of a fish",
		"The game hangs when I hook an old boot instead of a fish",
		"the game freezes when I hook an old boot",
		"the page crashes when I press start",
		"the app stops responding when I open the dialog",
		"the game won't start when I press play",
	} {
		intent := BuildIntentContract(prompt)
		if intent.Kind != contract.ObjectiveMutation {
			t.Fatalf("%q kind = %s, want mutation: %+v", prompt, intent.Kind, intent)
		}
		if !RequestsMutation(prompt) {
			t.Fatalf("%q did not request mutation", prompt)
		}
		if !intent.DiagnosisRequired {
			t.Fatalf("%q did not require a pre-change failing observation", prompt)
		}
		if !intent.BehavioralObjective {
			t.Fatalf("%q was not a behavioral objective: %+v", prompt, intent)
		}
		if got := AnalyzeRequest(prompt).Capability; got != CapabilityMutate {
			t.Fatalf("%q route capability = %s, want mutate", prompt, got)
		}
		if got := strongestObservation(intent.Verification); got != contract.ObserveTest {
			t.Fatalf("%q observation = %q, want test: %+v", prompt, got, intent.Verification)
		}
	}
}

// Understanding a failure stays informational. The defect vocabulary must not
// promote a question or a read-headed explanation into a change request.
func TestBehavioralFailureQuestionStaysInformational(t *testing.T) {
	for _, prompt := range []string{
		"why does the game hang when I hook a boot?",
		"explain why the game hangs when I hook a boot",
		"describe the freeze after catching a boot",
		"why does the app crash when I press start?",
		"the panel is stuck to the right edge",
	} {
		if intent := BuildIntentContract(prompt); intent.Kind != contract.ObjectiveInformational {
			t.Errorf("%q kind = %s, want informational: %+v", prompt, intent.Kind, intent)
		}
		if RequestsMutation(prompt) {
			t.Errorf("%q unexpectedly requested mutation", prompt)
		}
	}
}

// The follow-up that names the project resolves against the defect report's
// mutation contract instead of falling through to a read-only survey.
func TestDefectReportProjectFollowUpKeepsMutationContract(t *testing.T) {
	const prompt = "The game won't hang when I hook an old boot instead of a fish"
	prior := BuildIntentContract(prompt)
	if prior.Kind != contract.ObjectiveMutation {
		t.Fatalf("prior kind = %s, want mutation", prior.Kind)
	}
	followUp := BuildIntentContractWithContext("in this project", prompt)
	if followUp.Kind != contract.ObjectiveMutation {
		t.Fatalf("follow-up kind = %s, want mutation", followUp.Kind)
	}
	if followUp.Objective != prior.Objective || !followUp.DiagnosisRequired {
		t.Fatalf("follow-up = %+v, want the prior defect objective", followUp)
	}
}
