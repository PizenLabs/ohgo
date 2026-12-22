package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// Once a FINAL conclusion opens the answer boundary, task bookkeeping is not
// offered again: a todo loop after the verdict produced false progress-stall
// reviews even though the evidence was complete.
func TestFinalConclusionWithdrawsTodoTool(t *testing.T) {
	conclude := newScriptedTool("conclude", "conclusion: SAFE")
	conclude.result.Details = map[string]any{"status": "FINAL", "verdict": "SAFE"}
	todo := newScriptedTool("todo", "Todo: 0/1 done")
	streamFn, requests := scriptedStream(
		reuseCallMessage(ai.ToolCall{ID: "conclude-1", Name: "conclude"}),
		reuseAnswerMessage("done"),
	)
	loop, err := New(Config{
		Model:         catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:        streamFn,
		Tools:         []Tool{conclude, todo},
		AnswerRequest: "answer from the evidence already observed",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "investigate"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	recorded := requests()
	if len(recorded) < 2 {
		t.Fatalf("requests = %d, want the conclusion request and the answer request", len(recorded))
	}
	for _, spec := range recorded[1].Tools {
		if spec.Name == "todo" || spec.Name == "conclude" {
			t.Fatalf("request after FINAL still offered %q", spec.Name)
		}
	}
}

// An explicit verdict declaration cannot reverse the recorded terminal
// conclusion; a different verdict needs a new conclusion record with new
// evidence.
func TestAssessConclusionConsistencyRefusesReversal(t *testing.T) {
	if issues := AssessConclusionConsistency("", "verdict: BUG"); len(issues) != 0 {
		t.Fatalf("no recorded verdict should impose no consistency rule: %+v", issues)
	}
	if issues := AssessConclusionConsistency("SAFE", "Investigation report — verdict: SAFE.\nThe lookup is bounded."); len(issues) != 0 {
		t.Fatalf("matching verdict was flagged: %+v", issues)
	}
	issues := AssessConclusionConsistency("SAFE", "Investigation report — verdict: BUG\nFinding: zero-key lookups return an empty record.")
	if len(issues) == 0 {
		t.Fatal("a reversed verdict declaration was accepted")
	}
	if !strings.Contains(issues[0].Detail, "SAFE") || !strings.Contains(issues[0].Detail, "BUG") {
		t.Fatalf("issue = %+v, want both recorded and declared verdicts named", issues[0])
	}
	if got := AssessConclusionConsistency("UNRESOLVED", "**Verdict:** BUG"); len(got) == 0 {
		t.Fatal("an explicit bold verdict declaration was not detected")
	}
}

// The record-aware review wiring must reject a reconstructed plan or answer
// that reverses the durable verdict, not only the standalone helper.
func TestInformationalReviewsRejectVerdictReversal(t *testing.T) {
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) { return nil, nil },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	intent := contract.IntentContract{Kind: contract.ObjectiveInformational, Objective: "investigate potential dangerous bugs"}
	loop.SetInformationalReviews(intent,
		func() EvidenceProvenance { return EvidenceProvenance{} },
		func() GroundingLimits { return GroundingLimits{RecordedVerdict: contract.VerdictSafe} },
	)
	reversed := loop.cfg.AnswerPlanReview(nil, AnswerPlan{Claims: []string{"Investigation report — verdict: BUG"}})
	found := false
	for _, issue := range reversed {
		if issue.Code == "verdict_reversed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("reversed plan issues = %+v, want verdict_reversed", reversed)
	}
	reason := loop.cfg.AnswerReview(nil, "Investigation report — verdict: BUG")
	if !strings.Contains(reason, "recorded terminal conclusion is SAFE") {
		t.Fatalf("answer review = %q, want the verdict consistency refusal", reason)
	}
}

// A conclusion that names an unresolved target earns two corrective turns:
// one to observe the target and one to re-record the verdict. Closing after the
// observation turn rejected the investigation without letting it settle.
func TestDeferredTargetConclusionAllowsReRecordTurn(t *testing.T) {
	conclude := newScriptedTool("conclude", "conclusion: UNRESOLVED\nstatus: FINAL")
	conclude.result.Details = map[string]any{"status": "FINAL", "verdict": "UNRESOLVED"}
	read := newScriptedTool("read", "file contents")
	ls := newScriptedTool("ls", "entries")
	call := func(id, name string) ai.AssistantMessage {
		return reuseCallMessage(ai.ToolCall{ID: id, Name: name})
	}
	streamFn, requests := scriptedStream(
		call("conclude-1", "conclude"),
		call("read-1", "read"),
		call("ls-2", "ls"),
		reuseAnswerMessage("done"),
	)
	loop, err := New(Config{
		Model:    catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:   streamFn,
		Tools:    []Tool{conclude, read, ls},
		MaxTurns: 8,
		Project: func(req ProjectionRequest) ProjectionResult {
			return ProjectionResult{
				Tools:  req.Tools,
				Report: ProjectionReport{Missing: []string{"investigation_target:api/message.go"}},
			}
		},
		AnswerRequest: "answer from the evidence already observed",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	loop.SetEvidenceGap(func() string { return "missing: investigation_target:api/message.go" })
	defer loop.SetEvidenceGap(nil)
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "investigate"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(read.invoked()) + len(ls.invoked()); got != 2 {
		t.Fatalf("corrective tool executions = %d, want two turns while a target gap remains", got)
	}
	reqs := requests()
	if len(reqs) < 4 {
		t.Fatalf("requests = %d, want conclude, two corrective turns, and the answer", len(reqs))
	}
	if len(reqs[2].Tools) == 0 {
		t.Fatal("the second corrective request closed the surface before the target was re-recorded")
	}
	if len(reqs[3].Tools) != 0 {
		t.Fatalf("request after the corrective window offered %d tools", len(reqs[3].Tools))
	}
}

type closingConclusionTool struct {
	*scriptedTool
	closed int
}

func (t *closingConclusionTool) CloseOnConclusion() { t.closed++ }

// Even when the pre-conclusion evidence review names only the missing
// conclusion, a FINAL verdict that still names an unobserved target must get
// a corrective observation and re-record turn before prose is forced.
func TestPostConclusionTargetGapGetsCorrectiveTurn(t *testing.T) {
	conclude := newScriptedTool("conclude", "conclusion: BUG\nstatus: FINAL")
	conclude.result.Details = map[string]any{"status": "FINAL", "verdict": "BUG"}
	read := newScriptedTool("read", "package database")
	plan := &closingConclusionTool{scriptedTool: newScriptedTool("todo", "Todo: 0/1 done")}
	call := func(id, name string) ai.AssistantMessage {
		return reuseCallMessage(ai.ToolCall{ID: id, Name: name, Arguments: map[string]any{"value": id}})
	}
	streamFn, requests := scriptedStream(
		call("conclude-1", "conclude"),
		call("read-1", "read"),
		call("conclude-2", "conclude"),
		reuseAnswerMessage("final answer"),
	)
	projectedRequests := 0
	loop, err := New(Config{
		Model:    catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:   streamFn,
		Tools:    []Tool{conclude, read, plan},
		MaxTurns: 8,
		Project: func(req ProjectionRequest) ProjectionResult {
			projectedRequests++
			result := ProjectionResult{Tools: req.Tools}
			switch projectedRequests {
			case 1:
				result.Report.Missing = []string{"investigation_conclusion"}
			case 2:
				result.Report.Missing = []string{"investigation_target:database/user.go"}
			case 3:
				result.Report.Missing = []string{"investigation_conclusion"}
			default:
				result.Report.AnswerEligible = true
			}
			return result
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "investigate"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(conclude.invoked()) != 2 {
		t.Fatalf("conclude executions = %d, want first verdict and re-recorded verdict", len(conclude.invoked()))
	}
	if len(read.invoked()) != 1 {
		t.Fatalf("read executions = %d, want one target corrective observation", len(read.invoked()))
	}
	if plan.closed < 1 {
		t.Fatal("the open plan was not closed after the FINAL conclusion")
	}
	reqs := requests()
	if len(reqs) < 4 {
		t.Fatalf("requests = %d, want conclude, observe, re-conclude, answer", len(reqs))
	}
	if !requestOffersTool(reqs[1], "read") {
		t.Fatal("the target correction request did not offer read")
	}
	if !requestOffersTool(reqs[2], "conclude") {
		t.Fatal("the re-record request did not offer conclude")
	}
	if len(reqs[3].Tools) != 0 {
		t.Fatalf("the final answer request offered %d tools", len(reqs[3].Tools))
	}
}

func requestOffersTool(req ai.Request, name string) bool {
	for _, tool := range req.Tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}
