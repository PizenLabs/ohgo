package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

const conductorObjective = "You are the benchmark conductor. Do NOT solve the task yourself. Use the Ohgo binary as the engineering agent. Initial task: investigate and fix the bug and verify."

func conductorContract() contract.IntentContract {
	return contract.IntentContract{Objective: conductorObjective, Kind: contract.ObjectiveExecution}
}

func bashDelegationOutcome(command string, result Result) ToolOutcome {
	return ToolOutcome{
		ToolName: "bash",
		Args:     map[string]any{"command": command},
		Result:   result,
	}
}

func completedDelegationOutcome() ToolOutcome {
	return bashDelegationOutcome("ohgo run --plain --workspace build --yes 'fix the bug'", Result{
		Executes: true, Finished: true, Text: "COMPLETED\nfixed and verified",
		Details: map[string]any{"delegated_result": contract.DelegatedResult{
			Schema: contract.DelegatedResultSchema, State: "COMPLETED", OK: true, Mutated: true, Verified: true,
		}},
	})
}

func conductorTurns(results ...ToolOutcome) []Turn {
	return []Turn{
		{Results: results},
		answerTurn("The delegated child reported a verified fix."),
	}
}

// None of the failure modes below may be projected as COMPLETED, regardless of
// what the parent model says in its report.
func TestDelegatedConductorNeverCompletesWithoutCompletedChildEvidence(t *testing.T) {
	cases := []struct {
		name       string
		turns      []Turn
		wantReason string
	}{
		{
			name: "provider failure in successful shell wrapper",
			turns: conductorTurns(bashDelegationOutcome("ohgo run --plain 'task'; echo DONE", Result{
				Executes: true, Finished: true,
				Text: "FAILED: agent: PROVIDER_REQUEST_FAILED: ai: provider returned HTTP 429: rate_limit_error\nDONE",
			})),
			wantReason: "provider",
		},
		{
			name: "structured provider failure with shell exit zero",
			turns: conductorTurns(bashDelegationOutcome("ohgo run --plain 'task'; echo DONE", Result{
				Executes: true, Finished: true, Text: "DONE",
				Details: map[string]any{"delegated_result": contract.DelegatedResult{
					Schema: contract.DelegatedResultSchema, State: "NEEDS_REVIEW", Reason: "provider unavailable",
					ProviderFailure: true, ProviderFailureReason: "provider rate limited",
				}},
			})),
			wantReason: "provider",
		},
		{
			name: "child launch failure",
			turns: conductorTurns(bashDelegationOutcome("ohgo run --plain 'task'", Result{
				Executes: false, Finished: false, IsError: true, Text: "ohgo: command not found",
			})),
			wantReason: "did not complete",
		},
		{
			name: "child process failure",
			turns: conductorTurns(bashDelegationOutcome("ohgo run --plain 'task'", Result{
				Executes: true, Finished: true, IsError: true, Text: "FAILED: agent: NO_MODEL_OUTPUT",
			})),
			wantReason: "did not complete",
		},
		{
			name: "blocked delegated execution",
			turns: conductorTurns(bashDelegationOutcome("ohgo run --plain 'task'", Result{
				Executes: true, Finished: true, Text: "NEEDS_REVIEW\nblocked",
				Details: map[string]any{"delegated_result": contract.DelegatedResult{
					Schema: contract.DelegatedResultSchema, State: "NEEDS_REVIEW", OK: false, Reason: "execution blocked",
				}},
			})),
			wantReason: "execution blocked",
		},
		{
			name: "missing required verification",
			turns: conductorTurns(bashDelegationOutcome("ohgo run --plain 'task'", Result{
				Executes: true, Finished: true, Text: "NEEDS_REVIEW\nchanged without tests",
				Details: map[string]any{"delegated_result": contract.DelegatedResult{
					Schema: contract.DelegatedResultSchema, State: "NEEDS_REVIEW", OK: false,
					Reason: "the change was not followed by a successful verification", Mutated: true, Verified: false,
				}},
			})),
			wantReason: "verification",
		},
		{
			name: "completed claim with unverified mutation",
			turns: conductorTurns(bashDelegationOutcome("ohgo run --plain 'task'", Result{
				Executes: true, Finished: true, Text: "COMPLETED",
				Details: map[string]any{"delegated_result": contract.DelegatedResult{
					Schema: contract.DelegatedResultSchema, State: "COMPLETED", OK: true,
					Mutated: true, Verified: false,
				}},
			})),
			wantReason: "verification",
		},
		{
			name: "missing delegated completion evidence",
			turns: conductorTurns(bashDelegationOutcome("ohgo run --plain 'task'", Result{
				Executes: true, Finished: true, Text: "COMPLETED\nI investigated the issue and it is fine.",
			})),
			wantReason: "structured completion evidence",
		},
		{
			name: "background launch not completed",
			turns: conductorTurns(bashDelegationOutcome("ohgo run --plain 'task'", Result{
				Executes: true, Finished: false, Text: "[background job job-1 started]",
				Details: map[string]any{"job": "job-1", "command": "ohgo run --plain 'task'"},
			})),
			wantReason: "not completed",
		},
		{
			name:       "delegation never launched",
			turns:      []Turn{answerTurn("The delegated child fixed the issue.")},
			wantReason: "not launched",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict := EvaluateTaskCompletion(CompletionInput{Turns: tc.turns, Contract: conductorContract()})
			if verdict.Complete() {
				t.Fatalf("%s was reported COMPLETED", tc.name)
			}
			if !strings.Contains(strings.ToLower(verdict.Reason), strings.ToLower(tc.wantReason)) {
				t.Fatalf("reason = %q, want it to mention %q", verdict.Reason, tc.wantReason)
			}
		})
	}
}

// A completed child result is authoritative even when the parent itself did
// not mutate or verify the repository.
func TestDelegatedConductorCompletesWithStructuredChildCompletion(t *testing.T) {
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    conductorTurns(completedDelegationOutcome()),
		Contract: conductorContract(),
	})
	if !verdict.Complete() {
		t.Fatalf("completed structured delegation = %s: %s", verdict.State, verdict.Reason)
	}
}

// A later diagnostic command that merely prints or greps the words "ohgo run"
// is not another delegated execution. It must not overwrite the completed
// child result with a missing-evidence failure.
func TestDelegatedCompletionSurvivesDiagnosticCommandMentioningOhgoRun(t *testing.T) {
	diagnostic := bashDelegationOutcome(`grep '"command":"ohgo run[^"]*"' .ohgo/ledger.jsonl | head -5`, Result{
		Executes: true, Finished: true, Text: `{"command":"ohgo run --plain task"}`,
	})
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    conductorTurns(completedDelegationOutcome(), diagnostic),
		Contract: conductorContract(),
	})
	if !verdict.Complete() {
		t.Fatalf("diagnostic command mentioning ohgo run broke completion = %s: %s", verdict.State, verdict.Reason)
	}
}

// A retry after a failed child attempt can still complete when the latest
// attempt returns a completed structured result.
func TestDelegatedConductorAcceptsCompletedRetry(t *testing.T) {
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns: conductorTurns(
			bashDelegationOutcome("ohgo run --plain 'task'", Result{
				Executes: true, Finished: true, IsError: true, Text: "FAILED: child crashed",
			}),
			completedDelegationOutcome(),
		),
		Contract: conductorContract(),
	})
	if !verdict.Complete() {
		t.Fatalf("completed retry = %s: %s", verdict.State, verdict.Reason)
	}
}
