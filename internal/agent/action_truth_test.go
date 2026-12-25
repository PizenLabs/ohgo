package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A model planning and describing an action is not the action. The reported
// failure was a turn that called only prepare_answer, admitted the commit was
// never observed, and was still certified COMPLETED because the request had
// been classified informational.
func TestImperativeActionCompletionRequiresObservedExecution(t *testing.T) {
	objective := "Call the tx commit subcommand for the staged README transaction tx-1 and report the exact result. Do not retry and do not abort."
	plan := Turn{Results: []ToolOutcome{{ToolName: AnswerPlanToolName, Result: Result{
		Text:    "plan accepted",
		Details: AnswerPlanResult{Reviewed: true, Accepted: true},
	}}}}
	answer := answerTurn("The exact result of tx commit was not observed. Next step: run tx commit tx-1.")
	answer.Answer = AnswerCommitted
	turns := []Turn{plan, answer}

	// Even a legacy or misclassified informational contract cannot turn a
	// claim about an unperformed action into completion.
	informational := EvaluateTaskCompletion(CompletionInput{
		Turns:    turns,
		Contract: contract.IntentContract{Objective: objective, Kind: contract.ObjectiveInformational},
	})
	if informational.Complete() {
		t.Fatalf("completion = %s, want review when the directed action was never observed", informational.State)
	}
	if !strings.Contains(informational.Reason, "no successful execution was observed") {
		t.Fatalf("reason = %q, want the missing execution named", informational.Reason)
	}

	execution := EvaluateTaskCompletion(CompletionInput{
		Turns:    turns,
		Contract: contract.IntentContract{Objective: objective, Kind: contract.ObjectiveExecution},
	})
	if execution.Complete() {
		t.Fatalf("execution contract completed from a plan and prose alone: %+v", execution)
	}
	if !strings.Contains(execution.Reason, "no successful execution was observed") {
		t.Fatalf("execution reason = %q, want the missing execution named", execution.Reason)
	}

	executed := append([]Turn{{
		Results: []ToolOutcome{{ToolName: "bash", Result: Result{
			Text:     "tx commit tx-1: conflict (exit 3)",
			Executes: true,
			Finished: true,
			Details:  map[string]any{"command": "tx commit tx-1", "exitCode": 3},
		}}},
	}}, answer)
	observed := EvaluateTaskCompletion(CompletionInput{
		Turns:    executed,
		Contract: contract.IntentContract{Objective: objective, Kind: contract.ObjectiveExecution},
	})
	if !observed.Complete() {
		t.Fatalf("execution with an observed terminal result was not complete: %s", observed.Reason)
	}
	if !observed.Proof.Published || !observed.Proof.Implemented {
		t.Fatalf("proof = %+v, want published answer plus observed execution", observed.Proof)
	}
}
