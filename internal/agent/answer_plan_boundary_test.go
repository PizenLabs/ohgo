package agent_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	exectools "github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// planBoundaryRun drives a scripted informational run with the real
// projector, the real plan gate, and the real prepare_answer capability.
type planBoundaryRun struct {
	requests   int64
	reports    []agent.ProjectionReport
	turns      []agent.Turn
	err        error
	lastAnswer agent.AnswerDisposition
}

func newPlanBoundaryRun(t *testing.T, script []ai.AssistantMessage, maxTurns int) *planBoundaryRun {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":    "module example.com/ohgo\n\ngo 1.24\n",
		"README.md": "# ohgo\n",
		"main.go":   "package main\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prompt := "check this project and analyze what this project is about?"
	intent := workspace.BuildIntentContract(prompt)
	if intent.Kind != contract.ObjectiveInformational {
		t.Fatalf("intent kind = %s, want informational", intent.Kind)
	}
	facts := cognition.ProbeFacts(root)
	shape := cognition.BuildShape(intent, cognition.ShapeParams{Authority: "ask", Facts: facts})
	projector := cognition.NewProjector(shape, cognition.NewEvidenceState(), facts)

	run := &planBoundaryRun{}
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			index := int(atomic.AddInt64(&run.requests, 1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools:                   []agent.Tool{evidenceReadTool{}, evidenceListTool{}, exectools.NewPrepareAnswerTool()},
		Project:                 projector.Project,
		Authorize:               allowRead{},
		MaxTurns:                maxTurns,
		AnswerRequest:           "Write the final answer from the evidence already observed.",
		CompletionReviewRequest: "Runtime completion review: {{reason}}.",
		OnProjection: func(report agent.ProjectionReport) {
			run.reports = append(run.reports, report)
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func([]agent.Turn, agent.AnswerPlan) []contract.GroundingIssue { return nil })
	defer loop.SetAnswerPlanReview(nil)

	run.turns, run.err = loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: prompt}})
	if len(run.turns) > 0 {
		run.lastAnswer = run.turns[len(run.turns)-1].Answer
	}
	return run
}

func answerPlanCall(id string, claims ...string) ai.AssistantMessage {
	items := make([]any, len(claims))
	for index, claim := range claims {
		items[index] = claim
	}
	return ai.AssistantMessage{
		Content: []ai.ContentBlock{ai.ToolCall{
			ID:   id,
			Name: agent.AnswerPlanToolName,
			Arguments: map[string]any{
				"claims": items,
			},
		}},
		StopReason: ai.StopToolUse,
	}
}

func textAnswer(text string) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
		StopReason: ai.StopEndTurn,
	}
}

func outcomeByCallID(turns []agent.Turn, callID string) *agent.ToolOutcome {
	for turnIndex := len(turns) - 1; turnIndex >= 0; turnIndex-- {
		for outcomeIndex := range turns[turnIndex].Results {
			if turns[turnIndex].Results[outcomeIndex].CallID == callID {
				return &turns[turnIndex].Results[outcomeIndex]
			}
		}
	}
	return nil
}

func acceptedPlanCount(turns []agent.Turn) int {
	count := 0
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			result, ok := outcome.Result.Details.(agent.AnswerPlanResult)
			if ok && result.Accepted {
				count++
			}
		}
	}
	return count
}

func reportToolNames(report agent.ProjectionReport) string {
	return strings.Join(report.ToolNames, ",")
}

// The pre-prose plan is a preflight of the final claims. Offering it while
// the evidence contract is still open let a real run declare an answer the
// control plane had not authorized: the accepted ledger then competed with
// the evidence frontier and the model replanned instead of observing. The
// plan must appear only at the boundary, exactly once, and never return after
// it was accepted.
func TestAnswerPlanIsOfferedOnlyAtTheAnswerBoundary(t *testing.T) {
	run := newPlanBoundaryRun(t, []ai.AssistantMessage{
		answerPlanCall("early-plan", "The project has a README."),
		{Content: overviewCall("observe-1"), StopReason: ai.StopToolUse},
		answerPlanCall("boundary-plan", "The project has a README."),
		answerPlanCall("reopen-plan", "The project has a README."),
		textAnswer("The project is a small Go coding agent."),
	}, 8)

	if run.err != nil {
		t.Fatalf("Run: %v", run.err)
	}
	if len(run.reports) < 4 {
		t.Fatalf("projections = %d, want the early, boundary, and closed requests", len(run.reports))
	}
	early := run.reports[0]
	if early.AnswerEligible {
		t.Fatalf("precondition: the first request reached the answer boundary: %s", run.reports[0].Reason)
	}
	if strings.Contains(reportToolNames(early), agent.AnswerPlanToolName) {
		t.Fatalf("exploration offered the answer plan: %s", reportToolNames(early))
	}
	earlyOutcome := outcomeByCallID(run.turns, "early-plan")
	if earlyOutcome == nil || !earlyOutcome.Result.IsError {
		t.Fatalf("early plan was not refused: %+v", earlyOutcome)
	}
	if !strings.Contains(earlyOutcome.Result.Text, "answer boundary") {
		t.Fatalf("early plan refusal does not name the boundary: %q", earlyOutcome.Result.Text)
	}

	boundary := run.reports[2]
	if !strings.Contains(boundary.Reason, "answer plan required") {
		t.Fatalf("the read turn did not reach the answer boundary: %s", boundary.Reason)
	}
	if got := reportToolNames(boundary); got != agent.AnswerPlanToolName {
		t.Fatalf("boundary surface = %q, want only %q", got, agent.AnswerPlanToolName)
	}
	boundaryOutcome := outcomeByCallID(run.turns, "boundary-plan")
	if boundaryOutcome == nil || boundaryOutcome.Result.IsError {
		t.Fatalf("boundary plan was not accepted: %+v", boundaryOutcome)
	}
	result, ok := boundaryOutcome.Result.Details.(agent.AnswerPlanResult)
	if !ok || !result.Accepted {
		t.Fatalf("boundary plan result = %#v, want accepted", boundaryOutcome.Result.Details)
	}

	closed := run.reports[3]
	if len(closed.ToolNames) != 0 {
		t.Fatalf("accepted plan left tools offered: %s", reportToolNames(closed))
	}
	reopen := outcomeByCallID(run.turns, "reopen-plan")
	if reopen == nil || !reopen.Result.IsError {
		t.Fatalf("a plan call after acceptance was not refused: %+v", reopen)
	}
	if !strings.Contains(reopen.Result.Text, "accepted") {
		t.Fatalf("post-acceptance refusal does not name the accepted plan: %q", reopen.Result.Text)
	}
	if accepted := acceptedPlanCount(run.turns); accepted != 1 {
		t.Fatalf("accepted plans = %d, want exactly one", accepted)
	}
	if run.lastAnswer != agent.AnswerCommitted {
		t.Fatalf("final answer = %q, want committed", run.lastAnswer)
	}
	if run.requests != 5 {
		t.Fatalf("provider requests = %d, want one per scripted turn", run.requests)
	}
}

// #2604 regression: the host cannot report its answer boundary, so the plan
// tool stays offered during exploration. Once a plan is accepted it is the
// preflight's terminal state: a second call must not be accepted again, or the
// model can resubmit the accepted ledger while no action advances the task.
func TestAcceptedPlanIsNotReopenedWithoutAProjector(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":    "module example.com/ohgo\n\ngo 1.24\n",
		"README.md": "# ohgo\n",
		"main.go":   "package main\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := []ai.AssistantMessage{
		answerPlanCall("first-plan", "The project has a README."),
		answerPlanCall("reopen-plan", "The project has a README."),
		textAnswer("The project is a small Go coding agent."),
	}
	var requests atomic.Int64
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools:                   []agent.Tool{evidenceReadTool{}, evidenceListTool{}, exectools.NewPrepareAnswerTool()},
		Authorize:               allowRead{},
		MaxTurns:                8,
		AnswerPlanRequest:       "Call prepare_answer before writing the answer.",
		CompletionReviewRequest: "Runtime completion review: {{reason}}.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func([]agent.Turn, agent.AnswerPlan) []contract.GroundingIssue { return nil })
	defer loop.SetAnswerPlanReview(nil)

	turns, runErr := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "check this project and analyze what this project is about?"},
	})
	if runErr != nil {
		t.Fatalf("Run: %v", runErr)
	}
	if accepted := acceptedPlanCount(turns); accepted != 1 {
		t.Fatalf("accepted plans = %d, want exactly one", accepted)
	}
	reopen := outcomeByCallID(turns, "reopen-plan")
	if reopen == nil || !reopen.Result.IsError {
		t.Fatalf("the plan was reopened after acceptance: %+v", reopen)
	}
	if !strings.Contains(reopen.Result.Text, "accepted") {
		t.Fatalf("reopened plan refusal does not name the accepted plan: %q", reopen.Result.Text)
	}
	if len(turns) == 0 || turns[len(turns)-1].Answer != agent.AnswerCommitted {
		t.Fatalf("the run did not publish the answer after the accepted plan: %+v", turns)
	}
	if requests.Load() != 3 {
		t.Fatalf("provider requests = %d, want the three scripted turns", requests.Load())
	}
}

// The accepted plan also closes evidence tools, not only prepare_answer. A
// model that tries to keep reading after acceptance must get a refusal and
// then write the answer instead of spending the run in exploration.
func TestAcceptedPlanClosesEvidenceToolsWithoutAProjector(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":    "module example.com/ohgo\n\ngo 1.24\n",
		"README.md": "# ohgo\n",
		"main.go":   "package main\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := []ai.AssistantMessage{
		answerPlanCall("first-plan", "The project has a README."),
		{Content: readCall("post-plan-read"), StopReason: ai.StopToolUse},
		textAnswer("The project is a small Go coding agent."),
	}
	var requests atomic.Int64
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools:                   []agent.Tool{evidenceReadTool{}, evidenceListTool{}, exectools.NewPrepareAnswerTool()},
		Authorize:               allowRead{},
		MaxTurns:                8,
		AnswerPlanRequest:       "Call prepare_answer before writing the answer.",
		CompletionReviewRequest: "Runtime completion review: {{reason}}.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func([]agent.Turn, agent.AnswerPlan) []contract.GroundingIssue { return nil })
	defer loop.SetAnswerPlanReview(nil)

	turns, runErr := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "check this project and analyze what this project is about?"},
	})
	if runErr != nil {
		t.Fatalf("Run: %v", runErr)
	}
	read := outcomeByCallID(turns, "post-plan-read")
	if read == nil || !read.Result.IsError {
		t.Fatalf("evidence read after accepted plan executed: %+v", read)
	}
	if !read.Result.AnswerRequired {
		t.Fatalf("post-plan refusal was not the intentional answer boundary: %+v", read.Result)
	}
	if read.Result.FailureClass == agent.ToolFailureInvocationRejected {
		t.Fatalf("intentional surface closure was classified as invocation_rejected: %+v", read.Result)
	}
	if len(turns) == 0 || turns[len(turns)-1].Answer != agent.AnswerCommitted {
		t.Fatalf("the run did not publish the answer after the accepted plan: %+v", turns)
	}
	if requests.Load() != 3 {
		t.Fatalf("provider requests = %d, want the three scripted turns", requests.Load())
	}
}

// Once the accepted plan closes the tool surface, a compliant model emits the
// final answer directly. There must be no extra rejected invocation or tool
// retry between gate.answer_plan_accepted and answer publication.
func TestAcceptedPlanTransitionsDirectlyToFinalAnswer(t *testing.T) {
	script := []ai.AssistantMessage{
		answerPlanCall("plan-1", "The project has a README."),
		textAnswer("The project has a README."),
	}
	var requests atomic.Int64
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the clean plan script", index+1)
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools:             []agent.Tool{evidenceReadTool{}, exectools.NewPrepareAnswerTool()},
		Authorize:         allowRead{},
		MaxTurns:          6,
		AnswerPlanRequest: "Call prepare_answer before writing the answer.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func([]agent.Turn, agent.AnswerPlan) []contract.GroundingIssue { return nil })
	defer loop.SetAnswerPlanReview(nil)

	turns, runErr := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "explain the README"},
	})
	if runErr != nil {
		t.Fatalf("Run: %v", runErr)
	}
	if got := int(requests.Load()); got != 2 {
		t.Fatalf("provider requests = %d, want plan + final answer only", got)
	}
	if len(turns) != 2 || turns[1].Answer != agent.AnswerCommitted {
		t.Fatalf("turns = %+v, want two turns ending in committed answer", turns)
	}
	if len(turns[1].Results) != 0 {
		t.Fatalf("final answer turn carried trailing invocations: %+v", turns[1].Results)
	}
	closure := loop.LastSurfaceClosure()
	if closure.By != "gate.answer_plan_accepted" {
		t.Fatalf("surface closure = %+v, want gate.answer_plan_accepted", closure)
	}
}

// A final answer rejected for a missing observation reopens the evidence
// surface for correction. The accepted plan belonged to the withheld draft;
// keeping it terminal closed that surface again, so the model could not follow
// the correction to the evidence (observed as reasoning-only empty output and
// NEEDS_REVIEW after an accepted plan).
func TestAcceptedPlanCorrectionReopensEvidenceAndClearsStaleLedger(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":    "module example.com/ohgo\n\ngo 1.24\n",
		"README.md": "# ohgo\n",
		"main.go":   "package main\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prompt := "check this project and analyze what this project is about?"
	intent := workspace.BuildIntentContract(prompt)
	facts := cognition.ProbeFacts(root)
	shape := cognition.BuildShape(intent, cognition.ShapeParams{Authority: "ask", Facts: facts})
	projector := cognition.NewProjector(shape, cognition.NewEvidenceState(), facts)

	script := []ai.AssistantMessage{
		{Content: []ai.ContentBlock{ai.ToolCall{
			ID:        "read-1",
			Name:      "read",
			Arguments: map[string]any{"path": "README.md"},
		}}, StopReason: ai.StopToolUse},
		answerPlanCall("plan-1", "The project is a small Go coding agent."),
		textAnswer("I cannot determine the exact default model."),
		{Content: []ai.ContentBlock{ai.ToolCall{
			ID:        "ls-2",
			Name:      "ls",
			Arguments: map[string]any{"path": "."},
		}}, StopReason: ai.StopToolUse},
		textAnswer("The README describes a coding agent with a controlled runtime."),
	}
	var requests atomic.Int64
	var correctionRequest ai.Request
	var correctionReport agent.ProjectionReport
	var finalRuntime string
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the script", index+1)
			}
			if index == 3 {
				correctionRequest = req
			}
			if index == 4 {
				for _, message := range req.Messages {
					if state, ok := message.(ai.RuntimeStateMessage); ok {
						finalRuntime += state.Text + "\n"
					}
				}
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools:                   []agent.Tool{evidenceReadTool{}, evidenceListTool{}, exectools.NewPrepareAnswerTool()},
		Project:                 projector.Project,
		Authorize:               allowRead{},
		MaxTurns:                10,
		AnswerRequest:           "Write the final answer from the evidence already observed.",
		AnswerPlanRequest:       "Call prepare_answer before writing the answer.",
		AnswerPlanLedgerRequest: "Accepted plan ledger:\n{{claims}}",
		CompletionReviewRequest: "Runtime completion review: {{reason}}.",
		OnProjection: func(report agent.ProjectionReport) {
			if report.Turn == 3 {
				correctionReport = report
			}
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetAnswerPlanReview(func([]agent.Turn, agent.AnswerPlan) []contract.GroundingIssue { return nil })
	loop.SetAnswerReview(func(_ []agent.Turn, answer string) string {
		if strings.Contains(answer, "cannot determine") {
			return "the answer reports an inability to find evidence as the result"
		}
		return ""
	})

	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: prompt}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := requests.Load(); got != 5 {
		t.Fatalf("provider requests = %d, want plan, draft, correction read, corrected answer (5)", got)
	}
	if len(correctionRequest.Tools) == 0 {
		t.Fatalf("correction request offered no evidence tool: %+v", correctionRequest)
	}
	if correctionReport.SurfaceClosedBy != "" {
		t.Fatalf("correction surface closed by %q, want reopened evidence", correctionReport.SurfaceClosedBy)
	}
	outcome := outcomeByCallID(turns, "ls-2")
	if outcome == nil {
		t.Fatalf("correction evidence call missing: %+v", turns)
	}
	if outcome.Result.IsError || outcome.Refused() || outcome.Result.AnswerRequired {
		t.Fatalf("correction evidence call was refused: %+v", outcome.Result)
	}
	if strings.Contains(finalRuntime, "Accepted plan") || strings.Contains(finalRuntime, "Accepted claims") {
		t.Fatalf("stale accepted-plan ledger survived correction:\n%s", finalRuntime)
	}
	if last := turns[len(turns)-1]; last.Answer != agent.AnswerCommitted {
		t.Fatalf("final answer disposition = %s, want committed; review=%q", last.Answer, last.AnswerReview)
	}
}
