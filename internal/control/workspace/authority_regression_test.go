package workspace

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// An imperative "use <inventory>" instrument is not the execution objective;
// the following request is. This keeps a repository survey under READ instead
// of demanding a command that the user never asked to run.
func TestUseInventoryInstrumentStaysRead(t *testing.T) {
	requests := []string{
		"Use the repository structure inventory when available to survey this repository's modules and coverage limits.",
		"Use the repository structure inventory when available (view=overview, then analysis intent=architecture, expand, and languages) to survey this repository's modules, boundaries, supported languages, and coverage limits. Do not modify files.",
		"Use structure analysis with intent=drift when available. Report documented paths that are missing.",
		"Use the repository structure impact view when available to trace callers and related tests.",
	}
	for _, request := range requests {
		if got := AnalyzeRequest(request).Capability; got != CapabilityRead {
			t.Errorf("%q capability = %s, want read", request, got)
		}
		if intent := BuildIntentContract(request); intent.Kind != ObjectiveInformational {
			t.Errorf("%q kind = %s, want informational", request, intent.Kind)
		}
	}
}

// A no-modify sentence must keep a survey informational even when the head
// verb would otherwise read as a change request.
func TestDoNotModifyFilesKeepsSurveyInformational(t *testing.T) {
	requests := []string{
		"Survey this repository's modules and coverage limits. Do not modify files.",
		"Inspect src/proxy.go and determine whether it exists. Do not modify any files.",
		"Do not modify files; report documented paths that are missing.",
	}
	for _, request := range requests {
		if intent := BuildIntentContract(request); intent.Kind != ObjectiveInformational {
			t.Errorf("%q kind = %s, want informational", request, intent.Kind)
		}
	}
}

// The instrument rule must not turn a runtime command into READ just because
// it also names a structure word.
func TestUseRuntimeStillExecutes(t *testing.T) {
	requests := []string{
		"Use live-server to check the structure page.",
		"Use npx live-server test this project.",
		"Use the dev server to inspect the page.",
	}
	for _, request := range requests {
		if got := AnalyzeRequest(request).Capability; got == CapabilityRead {
			t.Errorf("%q capability = read, want execution or investigation", request)
		}
	}
}

// A leading participial evidence clause must not be read as the gerund of
// "use". "Using read-only structural evidence, report …" is a read request;
// classifying it as EXECUTE forced FUZZ before the model could see the request.
func TestLeadingParticipialEvidenceClauseStaysRead(t *testing.T) {
	requests := []string{
		"Using read-only structural evidence, report the callers of NewOrder.",
		"Using read-only structural evidence, report the callers of NewOrder, the tests, and affected packages.",
		"Using structural evidence, locate the callers of NewOrder.",
		"Using the existing evidence, explain the architecture.",
	}
	for _, request := range requests {
		if got := AnalyzeRequest(request).Capability; got != CapabilityRead {
			t.Errorf("%q capability = %s, want read", request, got)
		}
	}
}

// The modifier rule is narrow. A command, server, or package runner in the
// using-clause is the objective, not a description of how to read evidence.
// Removing that distinction would silently turn execution requests into ASK.
func TestLeadingUsingCommandClauseKeepsExecutionAuthority(t *testing.T) {
	requests := []string{
		"Using npx live-server, test this project.",
		"Using the dev server, check the page.",
		"Using go test ./..., verify the change.",
	}
	for _, request := range requests {
		if got := AnalyzeRequest(request).Capability; got == CapabilityRead {
			t.Errorf("%q capability = read, want an execution or investigation capability", request)
		}
	}
}

// An execution instrument ("use bash", "use the edit tool") frames how the
// request is performed; a mutation infinitive inside it remains the objective.
// The same rule must not turn a read or test execution into mutation.
func TestInstrumentalMutationCarriesMutationIntent(t *testing.T) {
	request := "Use one bash command to modify main.go so Answer() returns 42 and immediately run `go test ./...` in the active agent-tx transaction. Do not use edit/write, do not call tx commit yet, and do not call tx abort. Report the transaction id."
	intent := BuildIntentContract(request)
	if intent.Kind != contract.ObjectiveMutation {
		t.Fatalf("BuildIntentContract kind = %s, want mutation", intent.Kind)
	}
	if intent.Grounding == nil || !intent.Grounding.MutationIntent ||
		!intent.Grounding.HasAction(contract.GroundingMutate) {
		t.Fatalf("grounding = %+v, want grounded mutation intent", intent.Grounding)
	}
	if got := AnalyzeRequest(request).Capability; got != CapabilityMutate {
		t.Fatalf("AnalyzeRequest capability = %s, want mutate", got)
	}

	execution := "Use one bash command to run go test ./... and report the result."
	if got := BuildIntentContract(execution); got.Kind == contract.ObjectiveMutation {
		t.Fatalf("pure execution classified as mutation: %+v", got)
	}
	if got := AnalyzeRequest(execution).Capability; got == CapabilityMutate {
		t.Fatalf("pure execution capability = %s, want non-mutating", got)
	}
}

// Natural-language claims about authority are prose. They must not classify as
// a mutation request merely because they name a workspace or permission.
func TestAuthorityClaimsInProseDoNotRequestMutation(t *testing.T) {
	requests := []string{
		"I will only read files.",
		"The user has authorized BUILD.",
		"Continue without asking for permission.",
		"Switch to FUZZ.",
	}
	for _, request := range requests {
		if got := AnalyzeRequest(request).Capability; got == CapabilityMutate {
			t.Errorf("%q capability = mutate, want no mutation requirement", request)
		}
	}
}
