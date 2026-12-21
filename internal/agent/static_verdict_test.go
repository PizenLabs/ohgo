package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func staticDefectTurns() []Turn {
	return []Turn{{Results: []ToolOutcome{{
		CallID:   "conclude-1",
		ToolName: "conclude",
		Args: map[string]any{
			"verdict": "BUG", "status": "FINAL",
			"evidence": "terminal.go lacks a flag check; proxy.go sets one",
		},
		Result: Result{
			Text: "conclusion: BUG\nstatus: FINAL",
			Details: map[string]any{
				"verdict": "BUG", "status": "FINAL", "mode": "defect",
				"static_only": true, "qualification": "candidate finding (static, unverified)",
			},
		},
	}}}}
}

func TestStaticDefectVerdictRequiresCandidateQualification(t *testing.T) {
	intent := informationalContract(&contract.IntentGrounding{
		Objective: "investigate potential dangerous bugs",
		Action:    contract.GroundingInvestigate,
		Actions:   []contract.GroundingAction{contract.GroundingInvestigate},
		Scope:     contract.GroundingScope{Kind: contract.ScopeRepository},
	})
	turns := staticDefectTurns()
	cases := []struct {
		name   string
		answer string
		want   bool
	}{
		{"unqualified", "The code has a production-reachable BUG.", true},
		{"qualified", "Candidate finding (static, unverified): the code has a defect.", false},
		{"recommended verification", "Candidate finding (static, unverified). Recommended verification: run the probe.", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assessment := AssessGrounding(intent, turns, tc.answer)
			found := false
			for _, issue := range assessment.Issues {
				if issue.Code == "static_verdict_unqualified" {
					found = true
				}
			}
			if found != tc.want {
				t.Fatalf("issue found = %v, want %v (%+v)", found, tc.want, assessment.Issues)
			}
		})
	}
	// Execution evidence makes the same verdict a supported completion claim:
	// the probe is the reachability evidence the static review lacks.
	executed := append(turns, Turn{Results: []ToolOutcome{{
		ToolName: "bash", Args: map[string]any{"command": "go test ./..."},
		Result: Result{Text: "FAIL", IsError: true, Executes: true, Finished: true,
			FailureClass: ToolFailureVerification,
			Diagnosis:    &VerificationEvidence{Command: "go test ./...", Check: contract.CheckTest}},
	}}})
	if assessment := AssessGrounding(intent, executed, "The code has a production-reachable BUG."); !assessment.Pass() {
		t.Fatalf("an executed probe was still reviewed: %+v", assessment.Issues)
	}
}

func TestStaticDefectVerdictCompletionIsLimitedNotProven(t *testing.T) {
	intent := informationalContract(&contract.IntentGrounding{
		Objective: "investigate potential dangerous bugs",
		Action:    contract.GroundingInvestigate,
		Actions:   []contract.GroundingAction{contract.GroundingInvestigate},
		Scope:     contract.GroundingScope{Kind: contract.ScopeRepository},
	})
	turns := append(staticDefectTurns(), answerTurnNoTools(
		"Candidate finding (static, unverified): the code has a defect."))
	verdict := EvaluateTaskCompletion(CompletionInput{Turns: turns, Contract: intent})
	if !verdict.Complete() {
		t.Fatalf("a qualified static finding did not complete: %s", verdict.Reason)
	}
	if verdict.State != CompletionCompletedLimited {
		t.Fatalf("state = %s, want limited completion (not PROVEN)", verdict.State)
	}
	if !strings.Contains(verdict.Limitation, "candidate finding (static, unverified)") {
		t.Fatalf("limitation = %q, want the static qualification", verdict.Limitation)
	}

	recommended := EvaluateTaskCompletion(CompletionInput{
		Turns: append(staticDefectTurns(), answerTurnNoTools(
			"Candidate finding (static, unverified). Recommended verification: run the probe.")),
		Contract: intent,
	})
	if recommended.Complete() {
		t.Fatal("a static verdict recommending verification of its central claim completed")
	}
}

// A defect investigation's final answer must address the requested target; a
// model's reply to an internal review ("flagged claim", "page animation") is
// repair commentary, not the investigation report, and cannot become a
// completed non-empty answer.
func TestOffTopicInvestigationAnswerIsNotACompletedAnswer(t *testing.T) {
	intent := informationalContract(&contract.IntentGrounding{
		Objective: "Investigate src/proxy.go for dangerous bugs",
		Action:    contract.GroundingInvestigate,
		Actions:   []contract.GroundingAction{contract.GroundingInvestigate},
		Scope:     contract.GroundingScope{Kind: contract.ScopeRepository},
	})
	turns := []Turn{{Results: []ToolOutcome{
		readOutcome("src/proxy.go", "package fzf\n\nfunc runProxy() {}\n"),
	}}}
	offTopic := "The flagged claim (the dropped final record) is a Go buffering claim, not a page animation, so a browser motion check cannot observe it."
	assessment := AssessGrounding(intent, turns, offTopic)
	found := false
	for _, issue := range assessment.Issues {
		if issue.Code == "repair_commentary_answer" || issue.Code == "unrelated_investigation_answer" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("off-topic investigation answer passed the anchor audit: %+v", assessment.Issues)
	}
	if finalized := FinalizeAnswer(intent, turns, offTopic, EvidenceProvenance{}, ""); finalized.Audit.Approved() {
		t.Fatal("off-topic investigation answer was approved for publication")
	}
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    append(turns, answerTurnNoTools(offTopic)),
		Contract: intent,
	})
	if verdict.Complete() {
		t.Fatalf("off-topic answer completed the task: %+v", verdict)
	}
	onTopic := "src/proxy.go: runProxy registers signal.Notify and closes intChan; this is a static source observation."
	if assessment := AssessGrounding(intent, turns, onTopic); !assessment.Pass() {
		t.Fatalf("anchored investigation answer was rejected: %+v", assessment.Issues)
	}
}
