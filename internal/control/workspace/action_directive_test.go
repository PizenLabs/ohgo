package workspace

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// Transaction subcommands are actions, not topics. A directive to call one
// must require observed execution; a question about how to call it remains an
// explanation.
func TestTransactionSubcommandDirectivesAreExecution(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		kind     contract.ObjectiveKind
		cap      Capability
		mutation bool
	}{
		{
			name:     "commit directive",
			text:     "Call the tx commit subcommand for the staged README transaction tx-1 and report the exact result. Do not retry and do not abort.",
			kind:     contract.ObjectiveExecution,
			cap:      CapabilityExecute,
			mutation: true,
		},
		{
			name:     "backticked commit command",
			text:     "Call bash with `tx commit tx-1` and report the exact result.",
			kind:     contract.ObjectiveExecution,
			cap:      CapabilityExecute,
			mutation: true,
		},
		{
			name:     "abort directive",
			text:     "Abort the conflicted README transaction tx-1 with the tx abort subcommand, then show git diff -- README.md.",
			kind:     contract.ObjectiveExecution,
			cap:      CapabilityExecute,
			mutation: true,
		},
		{
			name: "explanation about commit",
			text: "Explain how to call the tx commit subcommand for a staged transaction.",
			kind: contract.ObjectiveInformational,
			cap:  CapabilityRead,
		},
		{
			name: "negated directive",
			text: "Do not call the tx commit subcommand for tx-1.",
			kind: contract.ObjectiveInformational,
			cap:  CapabilityRead,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			intent := BuildIntentContract(tc.text)
			if intent.Kind != tc.kind {
				t.Fatalf("contract kind = %s, want %s (intent=%+v)", intent.Kind, tc.kind, intent)
			}
			requirement := AnalyzeRequest(tc.text)
			if requirement.Capability != tc.cap {
				t.Fatalf("capability = %s, want %s (requirement=%+v)", requirement.Capability, tc.cap, requirement)
			}
			if intent.Grounding == nil {
				t.Fatal("grounding missing")
			}
			if intent.Grounding.MutationIntent != tc.mutation {
				t.Fatalf("grounding mutation = %v, want %v", intent.Grounding.MutationIntent, tc.mutation)
			}
			if tc.mutation && !intent.Grounding.HasAction(contract.GroundingMutate) {
				t.Fatalf("grounding lacks mutate action: %+v", intent.Grounding)
			}
		})
	}
}

// A sentence that frames work ("As part of implementing shift-space …")
// describes context, not the current turn's effect. The key name "shift-space"
// must not be read as a layout mutation, and the trace/locate clause remains a
// read that a BUILD session can perform without switching authority.
func TestImplementationContextFrameDoesNotRequestMutation(t *testing.T) {
	cases := []string{
		"As part of implementing shift-space, trace the Kitty keyboard protocol CSI u sequence from raw terminal input to a key name. Name the exact files and functions involved (symbols), with file:line references. Do not edit yet.",
		"As part of the implementation, locate where named keys such as shift-tab and shift-delete are defined and parsed. Give exact file:line references and explain the lookup path for adding a new key name. Do not edit yet.",
		"As part of finishing the shift-space change, inspect the definitions of the active symbols you changed and summarize them with file:line references. Do not edit yet.",
	}
	for _, text := range cases {
		if RequestsMutation(text) {
			t.Errorf("context-framed read was classified as a mutation: %q", text)
		}
		if intent := BuildIntentContract(text); intent.Kind != contract.ObjectiveInformational {
			t.Errorf("contract kind = %s, want informational for %q", intent.Kind, text)
		}
		requirement := AnalyzeRequest(text)
		if requirement.Capability != CapabilityRead {
			t.Errorf("capability = %s, want read for %q", requirement.Capability, text)
		}
		decision := DecideTransition(Build, ContractFor(Build), requirement)
		if decision.Kind != DecisionStay || decision.Target != Build {
			t.Errorf("decision = %+v, want stay in BUILD for %q", decision, text)
		}
	}
}
