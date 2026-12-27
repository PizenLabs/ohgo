package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

type reviewReadTool struct {
	text string
	n    atomic.Int64
}

func (t *reviewReadTool) Name() string        { return "read" }
func (t *reviewReadTool) Description() string { return "read fixture" }
func (t *reviewReadTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (t *reviewReadTool) Approval() Approval            { return Approval{Tier: TierRead} }
func (t *reviewReadTool) Exclusive(map[string]any) bool { return false }
func (t *reviewReadTool) Execute(Context, map[string]any) Result {
	t.n.Add(1)
	return Result{Text: t.text, Details: map[string]any{"path": "components/TerminalBlog.tsx"}}
}

// reviewActionTool is a mutating capability. The repair window's action
// allowance is tested against this, not against observations: reads are
// exempt so a correction can gather the evidence it was asked to repair.
type reviewActionTool struct {
	n atomic.Int64
}

func (t *reviewActionTool) Name() string        { return "write" }
func (t *reviewActionTool) Description() string { return "write fixture" }
func (t *reviewActionTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (t *reviewActionTool) Approval() Approval            { return Approval{Tier: TierWrite} }
func (t *reviewActionTool) Exclusive(map[string]any) bool { return false }
func (t *reviewActionTool) Execute(Context, map[string]any) Result {
	t.n.Add(1)
	return Result{Text: "written", Mutates: true, AffectedPaths: []string{"styles.css"}}
}

// sequenceVerifyTool replays scripted verification outcomes so a test can
// model the observed order: a baseline failure, malformed plans, then a real
// check after the edits.
type sequenceVerifyTool struct {
	outcomes []Result
	calls    atomic.Int64
}

func (t *sequenceVerifyTool) Name() string        { return "verify" }
func (t *sequenceVerifyTool) Description() string { return "verify fixture" }
func (t *sequenceVerifyTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (t *sequenceVerifyTool) Approval() Approval            { return Approval{Tier: TierExec} }
func (t *sequenceVerifyTool) Exclusive(map[string]any) bool { return false }
func (t *sequenceVerifyTool) Execute(Context, map[string]any) Result {
	index := int(t.calls.Add(1)) - 1
	if index >= len(t.outcomes) {
		return t.outcomes[len(t.outcomes)-1]
	}
	return t.outcomes[index]
}

// orderedRepairAction records which action calls in a correction batch
// executed. It closes twoRan after the second execution so a parked call can
// tell whether the rest of the batch spent the allowance while it was waiting.
type orderedRepairAction struct {
	n      atomic.Int64
	mu     sync.Mutex
	paths  []string
	once   sync.Once
	twoRan chan struct{}
}

func (t *orderedRepairAction) Name() string        { return "write" }
func (t *orderedRepairAction) Description() string { return "write fixture" }
func (t *orderedRepairAction) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (t *orderedRepairAction) Approval() Approval            { return Approval{Tier: TierWrite} }
func (t *orderedRepairAction) Exclusive(map[string]any) bool { return false }
func (t *orderedRepairAction) Execute(_ Context, args map[string]any) Result {
	path, _ := args["path"].(string)
	t.mu.Lock()
	t.paths = append(t.paths, path)
	ran := len(t.paths)
	t.mu.Unlock()
	t.n.Add(1)
	if ran >= 2 {
		t.once.Do(func() { close(t.twoRan) })
	}
	return Result{Text: "written", Mutates: true, AffectedPaths: []string{"styles.css"}}
}
func (t *orderedRepairAction) countFor(path string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	count := 0
	for _, got := range t.paths {
		if got == path {
			count++
		}
	}
	return count
}

// reviewVerifyTool rejects its first invalid calls at the request boundary and
// executes the rest. It models the observed sequence: several malformed plans
// before the first edit, none of which acquired evidence.
type reviewVerifyTool struct {
	invalid int
	calls   atomic.Int64
	ran     atomic.Int64
}

func (t *reviewVerifyTool) Name() string        { return "verify" }
func (t *reviewVerifyTool) Description() string { return "verify fixture" }
func (t *reviewVerifyTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (t *reviewVerifyTool) Approval() Approval            { return Approval{Tier: TierExec} }
func (t *reviewVerifyTool) Exclusive(map[string]any) bool { return false }
func (t *reviewVerifyTool) Execute(Context, map[string]any) Result {
	if int(t.calls.Add(1)) <= t.invalid {
		return Result{
			Text:         "invalid verification plan: viewports requires at least one check",
			IsError:      true,
			FailureClass: ToolFailureInvalidArgument,
		}
	}
	t.ran.Add(1)
	return Result{
		Text:     "verification: PASS",
		Executes: true,
		Finished: true,
		Verifies: true,
		Verification: &VerificationEvidence{
			Command: "verify", Check: contract.CheckAny, Class: VerificationStatic,
		},
	}
}

type reviewStream struct {
	responses []ai.AssistantMessage
	index     int
	requests  []ai.Request
}

func (s *reviewStream) fn() ai.StreamFn {
	return func(_ context.Context, req ai.Request) (*ai.Stream, error) {
		s.requests = append(s.requests, req)
		if s.index >= len(s.responses) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
				StopReason: ai.StopEndTurn,
			}), nil
		}
		response := s.responses[s.index]
		s.index++
		return ai.NewCompletedStream(response), nil
	}
}

func reviewAnswer(text string) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
		StopReason: ai.StopEndTurn,
	}
}

func reviewIntent(facets ...contract.Facet) contract.IntentContract {
	intent := contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Grounding: &contract.IntentGrounding{},
	}
	for _, facet := range facets {
		intent.RequiredFacets = append(intent.RequiredFacets, contract.RequiredFacet{Facet: facet})
	}
	return intent
}

const testReviewDirective = "Runtime completion review: {{reason}}. Correct the answer or state the limitation."

func newReviewLoop(t *testing.T, stream ai.StreamFn, tool Tool, intent contract.IntentContract, directive string) *Loop {
	t.Helper()
	loop, err := New(Config{
		Model:                   catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:                  stream,
		Tools:                   []Tool{tool},
		Grounding:               intent.Grounding,
		CompletionReviewRequest: directive,
		AnswerReview: func(turns []Turn, answer string) string {
			return ReviewInformationalAnswer(intent, turns, answer)
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return loop
}

// newActionReviewLoop installs a mutation grounding so the correction window
// can authorize the edit the repair actually needs. The review rejects only the
// deliberately unsupported candidate; the correction tests are about the tool
// allowance, not facet extraction.
func newActionReviewLoop(t *testing.T, stream ai.StreamFn, tools []Tool, directive string) *Loop {
	t.Helper()
	grounding := &contract.IntentGrounding{
		Action:         contract.GroundingMutate,
		Actions:        []contract.GroundingAction{contract.GroundingMutate, contract.GroundingExecute},
		MutationIntent: true,
	}
	loop, err := New(Config{
		Model:                   catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:                  stream,
		Tools:                   tools,
		Grounding:               grounding,
		CompletionReviewRequest: directive,
		AnswerReview: func(_ []Turn, answer string) string {
			if strings.Contains(answer, "Unsupported") {
				return "the answer contains an unsupported claim"
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return loop
}

// A missing required facet can be corrected before the run ends. The loop gets
// exactly one correction request, and the corrected answer becomes the final
// turn the completion evaluator sees.
func TestAnswerReviewCorrectsMissingFacetOnce(t *testing.T) {
	intent := reviewIntent(contract.FacetTests)
	stream := &reviewStream{responses: []ai.AssistantMessage{
		reviewAnswer("This is a Next.js blog."),
		reviewAnswer("Tests: 4 associated test files."),
	}}
	loop := newReviewLoop(t, stream.fn(), &reviewReadTool{}, intent, testReviewDirective)
	var reported []Turn
	loop.SetTurnHook(func(turn Turn) { reported = append(reported, turn) })
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "report the tests"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want the rejected answer plus one correction", len(turns))
	}
	if len(reported) != 2 || reported[0].Answer != AnswerSuperseded || reported[1].Answer != AnswerCommitted {
		t.Fatalf("reported turns = %+v, want the candidate superseded before publication", reported)
	}
	if got := turns[len(turns)-1].Assistant.Text(); !strings.Contains(got, "Tests: 4") {
		t.Fatalf("final answer = %q, want the corrected facet", got)
	}
	if turns[0].Answer != AnswerSuperseded {
		t.Fatal("the rejected candidate was not superseded")
	}
	if turns[len(turns)-1].Answer != AnswerCommitted {
		t.Fatal("the accepted answer was withheld")
	}
}

// The correction is bounded. A model that repeats the unsupported answer is
// returned to the host, which reports NEEDS_REVIEW; the loop never spins.
func TestAnswerReviewStopsAfterOneCorrection(t *testing.T) {
	intent := reviewIntent(contract.FacetTests)
	stream := &reviewStream{responses: []ai.AssistantMessage{
		reviewAnswer("This is a Next.js blog."),
		reviewAnswer("This is a Next.js blog."),
		reviewAnswer("This is a Next.js blog."),
	}}
	loop := newReviewLoop(t, stream.fn(), &reviewReadTool{}, intent, testReviewDirective)
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "report the tests"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want exactly one correction attempt", len(turns))
	}
}

// Without a host-authorized directive the loop must not spend a turn on an
// empty correction request.
func TestAnswerReviewWithoutDirectiveDoesNotRetry(t *testing.T) {
	intent := reviewIntent(contract.FacetTests)
	stream := &reviewStream{responses: []ai.AssistantMessage{
		reviewAnswer("This is a Next.js blog."),
		reviewAnswer("Tests: 4 associated test files."),
	}}
	loop := newReviewLoop(t, stream.fn(), &reviewReadTool{}, intent, "")
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "report the tests"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 1 {
		t.Fatalf("turns = %d, want no correction without a directive", len(turns))
	}
}

// The corrected answer may use evidence the first answer ignored. This is the
// code-claim failure: read the component, invent a prop, then correct against
// the declaration the run already observed.
func TestAnswerReviewCorrectsInventedProp(t *testing.T) {
	intent := reviewIntent()
	read := &reviewReadTool{text: terminalBlogSource}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		{
			Content: []ai.ContentBlock{
				ai.ToolCall{ID: "call_read", Name: "read", Arguments: map[string]any{"path": "components/TerminalBlog.tsx"}},
			},
			StopReason: ai.StopToolUse,
		},
		reviewAnswer("`TerminalBlog` accepts a `showDetails` prop."),
		reviewAnswer("`TerminalBlog` accepts a `publishedAt` prop."),
	}}
	loop := newReviewLoop(t, stream.fn(), read, intent, testReviewDirective)
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "what props does TerminalBlog accept?"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if read.n.Load() != 1 {
		t.Fatalf("read executions = %d, want 1", read.n.Load())
	}
	if got := turns[len(turns)-1].Assistant.Text(); !strings.Contains(got, "publishedAt") {
		t.Fatalf("final answer = %q, want the corrected prop", got)
	}
}

// The correction request names only the rejected claims, not a rewritten
// answer. Each line carries the evidence class and the permitted action, and
// the list is capped so a broad rejection stays a bounded repair.
func TestClaimRepairDirectiveListsOnlyRejectedClaims(t *testing.T) {
	repairs := []contract.GroundingIssue{
		{Code: "doc", Detail: "documentation-only term htmx", Claim: "htmx", Category: "attribution", Requirement: "source observation or attribution", Action: "attribute or verify"},
		{Code: "abs", Detail: "tests treated as absent", Claim: "tests", Category: "absence", Requirement: "complete inventory", Action: "inspect or bound"},
	}
	got := completionRepairDirective(
		"count={{count}} budget={{budget}}\n{{repairs}}\nreason={{reason}}",
		"fallback {{reason}}", "the audit reason", repairs, 2)
	for _, want := range []string{
		"count=2", "budget=2", `"htmx"`, `"tests"`, "required: complete inventory",
		"action: attribute or verify", "reason=the audit reason",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("directive missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "fallback") {
		t.Fatalf("the prose fallback replaced the claim list:\n%s", got)
	}

	many := make([]contract.GroundingIssue, 0, 8)
	for range 8 {
		many = append(many, contract.GroundingIssue{Code: "x", Detail: "d", Claim: "claim", Category: "absence"})
	}
	if got := completionRepairDirective("{{count}}/{{repairs}}", "fb", "r", many, 1); !strings.HasPrefix(got, "5/") {
		t.Fatalf("repair list was not capped: %s", got)
	}
	if got := completionRepairDirective("{{count}}", "fallback {{reason}}", "r", nil, 1); got != "fallback r" {
		t.Fatalf("no repairs did not fall back to prose: %q", got)
	}
}

// The bounded repair line must carry the audit's permitted wording, not only
// the evidence class and the generic action. A model told only "bound the
// claim" rewords the same absence until the plan attempts are spent.
func TestRepairInstructionCarriesThePermittedWording(t *testing.T) {
	repairs := []contract.GroundingIssue{{
		Code:        "unsupported_negative_conclusion",
		Detail:      `the run's static test inventory reports 0 test file(s); a static inventory is not proof that tests do not exist. Say "0 test files were reported" or remove the claim`,
		Claim:       "test",
		Category:    "absence",
		Requirement: "complete current inventory",
		Action:      "inspect the observed subject or bound the claim to the inspected scope",
		Location:    "no test files were observed",
	}}
	line := RepairInstructions(repairs)
	for _, want := range []string{
		"detail: the run's static test inventory reports 0 test file(s)",
		`Say "0 test files were reported"`,
		"required: complete current inventory",
		"action: inspect the observed subject",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("repair line missing %q:\n%s", want, line)
		}
	}
}

// The correction window has its own small call bound. A model that tries to
// reopen the whole investigation after one rejected claim executes only the
// allowance; the remaining calls are refused before the tool runs.
func TestCorrectionBudgetBoundsToolCalls(t *testing.T) {
	write := &reviewActionTool{}
	var calls []ai.ContentBlock
	for index := 0; index < 5; index++ {
		calls = append(calls, ai.ToolCall{
			ID: fmt.Sprintf("call-%d", index), Name: "write",
			Arguments: map[string]any{"path": fmt.Sprintf("src/%d.go", index)},
		})
	}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		reviewAnswer("Unsupported claim."),
		{Content: calls, StopReason: ai.StopToolUse},
		reviewAnswer("Tests: 4 associated test files."),
	}}
	loop := newActionReviewLoop(t, stream.fn(), []Tool{write}, testReviewDirective)
	loop.cfg.CorrectionToolCalls = 2
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "report the tests"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if write.n.Load() != 2 {
		t.Fatalf("correction executed %d tool calls, want 2", write.n.Load())
	}
	if len(turns) != 3 {
		t.Fatalf("turns = %d, want answer, bounded correction, answer", len(turns))
	}
	if got := turns[len(turns)-1].Assistant.Text(); !strings.Contains(got, "Tests: 4") {
		t.Fatalf("final answer = %q, want the accepted repaired answer", got)
	}
}

// A correction batch is one model action: the allowance must admit its calls
// in the order the model emitted them. With concurrent dispatch the goroutine
// that reaches the counter last can consume the final slot and push an earlier
// call past the window, so the executed evidence depends on scheduling. Park
// the first call before its admission while the rest of the batch runs; a
// serialized correction window still admits it.
func TestCorrectionBudgetAdmitsCallsInModelOrder(t *testing.T) {
	var calls []ai.ContentBlock
	for index := range 5 {
		calls = append(calls, ai.ToolCall{
			ID: fmt.Sprintf("call-%d", index), Name: "write",
			Arguments: map[string]any{"path": fmt.Sprintf("src/%d.go", index)},
		})
	}
	write := &orderedRepairAction{twoRan: make(chan struct{})}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		reviewAnswer("Unsupported claim."),
		{Content: calls, StopReason: ai.StopToolUse},
		reviewAnswer("Tests: 4 associated test files."),
	}}
	loop := newActionReviewLoop(t, stream.fn(), []Tool{write}, testReviewDirective)
	loop.cfg.CorrectionToolCalls = 2
	loop.cfg.Approve = func(call ai.ToolCall, _ Approval) (bool, string) {
		if path, _ := call.Arguments["path"].(string); path != "src/0.go" {
			return true, ""
		}
		// A concurrent batch can spend both slots while this call is parked
		// before admission. A serialized window cannot start the others first,
		// so the timer is the expected branch and the first call still runs.
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-write.twoRan:
		case <-timer.C:
		}
		return true, ""
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "report the tests"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := write.countFor("src/0.go"); got != 1 {
		t.Fatalf("first correction call executed %d times, want model-order admission", got)
	}
	if got := write.n.Load(); got != 2 {
		t.Fatalf("correction executed %d tool calls, want 2", got)
	}
	if len(turns) != 3 {
		t.Fatalf("turns = %d, want answer, bounded correction, answer", len(turns))
	}
}

// The repair allowance is for actions, not observations. A rejected answer
// that needs several reads before the edit must still be able to write and
// re-verify; charging reads to the same small allowance closed the window with
// Edits: 0 in the observed UI task.
func TestRepairWindowChargesActionsNotObservations(t *testing.T) {
	read := &reviewReadTool{text: "source body"}
	write := &reviewActionTool{}
	verify := &reviewVerifyTool{}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		reviewAnswer("Unsupported claim."),
		{Content: []ai.ContentBlock{
			ai.ToolCall{ID: "read-a", Name: "read", Arguments: map[string]any{"path": "styles.css"}},
			ai.ToolCall{ID: "read-b", Name: "read", Arguments: map[string]any{"path": "script.js"}},
			ai.ToolCall{ID: "read-c", Name: "read", Arguments: map[string]any{"path": "index.html"}},
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			ai.ToolCall{ID: "write", Name: "write", Arguments: map[string]any{"path": "styles.css"}},
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			ai.ToolCall{ID: "verify", Name: "verify", Arguments: map[string]any{"check": "motion"}},
		}, StopReason: ai.StopToolUse},
		reviewAnswer("Tests: 4 associated test files."),
	}}
	loop := newActionReviewLoop(t, stream.fn(), []Tool{read, write, verify}, testReviewDirective)
	loop.cfg.CorrectionToolCalls = 2
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change the colour and add motion"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if read.n.Load() != 3 {
		t.Fatalf("correction reads = %d, want all three observations offered", read.n.Load())
	}
	if write.n.Load() != 1 {
		t.Fatalf("correction writes = %d, want the edit admitted after the reads", write.n.Load())
	}
	if verify.ran.Load() != 1 {
		t.Fatalf("correction verifies = %d, want the post-edit check admitted", verify.ran.Load())
	}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.FailureClass == ToolFailureCorrectionBudget {
				t.Fatalf("the repair window closed on an observation: %s", outcome.Result.Text)
			}
		}
	}
	if len(turns) != 5 || turns[len(turns)-1].Answer != AnswerCommitted {
		t.Fatalf("turns = %d, final = %v, want the corrected answer committed", len(turns), turns[len(turns)-1].Answer)
	}
}

// A malformed verification plan is rejected at the request boundary: it
// executes nothing and observes nothing. It must not spend the window the
// model needs to submit a corrected plan, apply the edit, and check it.
func TestInvalidVerifyPlanDoesNotSpendRepairWindow(t *testing.T) {
	write := &reviewActionTool{}
	verify := &reviewVerifyTool{invalid: 2}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		reviewAnswer("Unsupported claim."),
		{Content: []ai.ContentBlock{
			ai.ToolCall{ID: "verify-a", Name: "verify", Arguments: map[string]any{"check": "a"}},
			ai.ToolCall{ID: "verify-b", Name: "verify", Arguments: map[string]any{"check": "b"}},
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			ai.ToolCall{ID: "write", Name: "write", Arguments: map[string]any{"path": "styles.css"}},
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			ai.ToolCall{ID: "verify", Name: "verify", Arguments: map[string]any{"check": "motion"}},
		}, StopReason: ai.StopToolUse},
		reviewAnswer("Tests: 4 associated test files."),
	}}
	loop := newActionReviewLoop(t, stream.fn(), []Tool{write, verify}, testReviewDirective)
	loop.cfg.CorrectionToolCalls = 2
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change the colour and add motion"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if verify.calls.Load() != 3 {
		t.Fatalf("verify calls = %d, want the two rejected plans plus the executed check", verify.calls.Load())
	}
	if verify.ran.Load() != 1 || write.n.Load() != 1 {
		t.Fatalf("verify ran = %d, writes = %d; want both the edit and its check admitted", verify.ran.Load(), write.n.Load())
	}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.FailureClass == ToolFailureCorrectionBudget {
				t.Fatalf("an invalid plan spent the repair window: %s", outcome.Result.Text)
			}
		}
	}
	if len(turns) != 5 || turns[len(turns)-1].Answer != AnswerCommitted {
		t.Fatalf("turns = %d, final = %v, want the corrected answer committed", len(turns), turns[len(turns)-1].Answer)
	}
}

// The observed UI sequence: a failed baseline, malformed verify plans, and
// several greps before the first edit. None of the failed plans or
// observations may close the window; the default action allowance must still
// admit both edits and their post-change check.
func TestRepairWindowSurvivesBaselineAndInvalidVerifyTurns(t *testing.T) {
	const baselineFail = "verification: FAIL; baseline element does not move"
	read := &reviewReadTool{text: "source body"}
	write := &reviewActionTool{}
	verify := &sequenceVerifyTool{outcomes: []Result{
		{Text: baselineFail, IsError: true, Executes: true, Finished: true,
			FailureClass: ToolFailureVerification,
			Verification: &VerificationEvidence{Command: "verify", Check: contract.CheckAny, Class: VerificationMotion}},
		{Text: "invalid verification plan: viewports requires at least one check", IsError: true, FailureClass: ToolFailureInvalidArgument},
		{Text: "invalid verification plan: selector requires a check", IsError: true, FailureClass: ToolFailureInvalidArgument},
		{Text: "verification: PASS; motion sampled", Executes: true, Finished: true, Verifies: true,
			Verification: &VerificationEvidence{Command: "verify", Check: contract.CheckAny, Class: VerificationMotion}},
	}}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		reviewAnswer("Unsupported claim."),
		{Content: []ai.ContentBlock{
			ai.ToolCall{ID: "baseline", Name: "verify", Arguments: map[string]any{"check": "baseline"}},
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			ai.ToolCall{ID: "invalid-a", Name: "verify", Arguments: map[string]any{"check": "a"}},
			ai.ToolCall{ID: "invalid-b", Name: "verify", Arguments: map[string]any{"check": "b"}},
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			ai.ToolCall{ID: "grep-a", Name: "read", Arguments: map[string]any{"path": "styles.css"}},
			ai.ToolCall{ID: "grep-b", Name: "read", Arguments: map[string]any{"path": "script.js"}},
			ai.ToolCall{ID: "grep-c", Name: "read", Arguments: map[string]any{"path": "index.html"}},
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			ai.ToolCall{ID: "edit-a", Name: "write", Arguments: map[string]any{"path": "styles.css"}},
			ai.ToolCall{ID: "edit-b", Name: "write", Arguments: map[string]any{"path": "script.js"}},
		}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{
			ai.ToolCall{ID: "check", Name: "verify", Arguments: map[string]any{"check": "motion"}},
		}, StopReason: ai.StopToolUse},
		reviewAnswer("Tests: 4 associated test files."),
	}}
	loop := newActionReviewLoop(t, stream.fn(), []Tool{read, write, verify}, testReviewDirective)
	// Leave the default action allowance: this is the path a live run takes.
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change the colour and add motion"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if read.n.Load() != 3 {
		t.Fatalf("observations = %d, want all three greps admitted", read.n.Load())
	}
	if write.n.Load() != 2 {
		t.Fatalf("edits = %d, want both edits admitted after the early failures", write.n.Load())
	}
	if verify.calls.Load() != 4 {
		t.Fatalf("verify calls = %d, want baseline, two invalid plans, and the post-edit check", verify.calls.Load())
	}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.FailureClass == ToolFailureCorrectionBudget {
				t.Fatalf("an early failure closed the repair window: %s", outcome.Result.Text)
			}
		}
	}
	if turns[len(turns)-1].Answer != AnswerCommitted {
		t.Fatalf("final answer = %v, want committed after the post-edit check", turns[len(turns)-1].Answer)
	}
}

// A correction may need more than one model turn: read one thing, then
// another. The reopened surface lasts for the whole correction window, not
// only the first request, and the budget still bounds it.
func TestCorrectionSurfaceSpansMultipleRequests(t *testing.T) {
	intent := reviewIntent(contract.FacetTests)
	read := &reviewReadTool{text: "source body"}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		reviewAnswer("This is a Next.js blog."),
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "read-a", Name: "read", Arguments: map[string]any{"path": "src/a.go"}}}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "read-b", Name: "read", Arguments: map[string]any{"path": "src/b.go"}}}, StopReason: ai.StopToolUse},
		reviewAnswer("Tests: 4 associated test files."),
	}}
	loop := newReviewLoop(t, stream.fn(), read, intent, testReviewDirective)
	loop.cfg.CorrectionToolCalls = 3
	loop.SetInformationalRepairs(intent)
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "report the tests"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if read.n.Load() != 2 {
		t.Fatalf("correction reads = %d, want two across the correction window", read.n.Load())
	}
	if len(turns) != 4 {
		t.Fatalf("turns = %d, want answer, read, read, answer", len(turns))
	}
	if got := turns[len(turns)-1].Assistant.Text(); !strings.Contains(got, "Tests: 4") {
		t.Fatalf("final answer = %q", got)
	}
	// The repair instruction must follow every request in the correction
	// window. Withholding it after the first read leaves the next turn with
	// only the generic state block, so it follows an unrelated frontier.
	directives := 0
	for _, request := range stream.requests {
		if strings.Contains(strings.Join(messageTexts(request.Messages), "\n"), "Runtime completion review:") {
			directives++
		}
	}
	if directives != 3 {
		t.Fatalf("correction directive carried by %d request(s), want every request in the correction window", directives)
	}
}

// Three model texts — a rejected candidate, an answer abandoned for another
// tool call, and the final answer — must publish exactly one conclusion.
func TestOnlyTheFinalAnswerIsPublished(t *testing.T) {
	intent := reviewIntent(contract.FacetTests)
	stream := &reviewStream{responses: []ai.AssistantMessage{
		reviewAnswer("This is a Next.js blog."),
		{
			Content: []ai.ContentBlock{
				ai.TextContent{Text: "I will replace this answer after one more read."},
				ai.ToolCall{ID: "read-1", Name: "read", Arguments: map[string]any{"path": "components/TerminalBlog.tsx"}},
			},
			StopReason: ai.StopToolUse,
		},
		reviewAnswer("Tests: 4 associated test files."),
	}}
	loop := newReviewLoop(t, stream.fn(), &reviewReadTool{}, intent, testReviewDirective)
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "report the tests"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	var published []string
	for _, turn := range turns {
		if text := strings.TrimSpace(TranscriptTurn(turn).Assistant.Text()); text != "" {
			published = append(published, text)
		}
	}
	if len(published) != 1 {
		t.Fatalf("published %d answers: %q", len(published), published)
	}
	if !strings.Contains(published[0], "Tests: 4") {
		t.Fatalf("published %q, want only the final answer", published[0])
	}
}

// TestReviewInformationalAnswerRejectsALabelOnlyFragment guards a truncated
// model answer whose only content is Markdown formatting plus a label. The
// runtime must not publish that shell as a completed project finding.
func TestReviewInformationalAnswerRejectsALabelOnlyFragment(t *testing.T) {
	intent := contract.IntentContract{Objective: "analyze this project", Kind: contract.ObjectiveInformational}
	for _, answer := range []string{"- Project", "# Project", "**Project**", "1. Project name", "- Project:\n- Status"} {
		if reason := ReviewInformationalAnswer(intent, nil, answer); strings.TrimSpace(reason) == "" {
			t.Errorf("label-only answer %q was accepted", answer)
		}
	}
	for _, answer := range []string{
		"This project is a Go coding agent.",
		"# Project\nThe project is a Go coding agent.",
		"- main.go",
		"Yes.",
	} {
		if reason := ReviewInformationalAnswer(intent, nil, answer); reason != "" {
			t.Errorf("substantive answer %q was rejected: %q", answer, reason)
		}
	}
}

// A plan-only answer is rejected before it can consume the completion
// verdict. The loop withholds the text from the transcript and spends its one
// correction window asking for the answer the user requested.
func TestReviewInformationalAnswerRejectsAPlanOnlyMessage(t *testing.T) {
	intent := contract.IntentContract{Objective: "analyze this project", Kind: contract.ObjectiveInformational}
	reason := ReviewInformationalAnswer(intent, nil, "Let me read the main module and then explain the project.")
	if strings.TrimSpace(reason) == "" {
		t.Fatal("a plan-only message was accepted as an answer")
	}
	if !strings.Contains(strings.ToLower(reason), "answer") {
		t.Fatalf("reason = %q, want a request for the actual answer", reason)
	}
	if got := ReviewInformationalAnswer(intent, nil, "This project is a Go coding agent."); got != "" {
		t.Fatalf("a substantive answer was rejected: %q", got)
	}
}

// The correction allowance is evidence repair, not plan bookkeeping. Its
// default is fixed and independent of the model-authored todo list; the
// explicit host bound still wins.
func TestCorrectionActionBudgetIgnoresOpenPlan(t *testing.T) {
	plan := &scriptedPlanTool{items: []string{"recolour the palette", "add motion", "re-verify"}}
	loop := &Loop{cfg: Config{Tools: []Tool{plan}}}
	if got := loop.correctionToolBudget(); got != DefaultCorrectionToolCalls {
		t.Fatalf("default budget = %d, want %d independent of plan size", got, DefaultCorrectionToolCalls)
	}
	loop.cfg.CorrectionToolCalls = 3
	if got := loop.correctionToolBudget(); got != 3 {
		t.Fatalf("explicit budget = %d, want the host's bound", got)
	}

	// The limit belongs to the window, not to the current checklist.
	free := &Loop{cfg: Config{Tools: []Tool{plan}}}
	free.correctionLimit.Store(int64(free.correctionToolBudget()))
	free.correctionActive.Store(true)
	free.correctionCalls.Store(2)
	plan.items = []string{"recolour the palette"}
	if got := free.remainingCorrectionCalls(); got != 2 {
		t.Fatalf("remaining after the plan shrank = %d, want the frozen window's 2", got)
	}
}

// An answer after an edit but before any passing check is withheld once for a
// targeted re-verification. The model must re-run the check; if it passes, the
// next answer is committed.
func TestTrailingEditAfterPassGetsOneReverify(t *testing.T) {
	write := &reviewActionTool{}
	verify := &reviewVerifyTool{}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "edit", Name: "write", Arguments: map[string]any{"path": "styles.css"}}}, StopReason: ai.StopToolUse},
		reviewAnswer("done"),
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "check", Name: "verify", Arguments: map[string]any{"check": "motion"}}}, StopReason: ai.StopToolUse},
		reviewAnswer("done"),
	}}
	loop := newActionReviewLoop(t, stream.fn(), []Tool{write, verify}, testReviewDirective)
	loop.cfg.VerificationContinuationRequest = "Runtime verification continuation: {{reason}}"
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change the colour and add motion"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if verify.ran.Load() != 1 {
		t.Fatalf("re-verifications = %d, want the one targeted check", verify.ran.Load())
	}
	if len(turns) != 4 {
		t.Fatalf("turns = %d, want edit, withheld answer, check, final answer", len(turns))
	}
	if turns[len(turns)-1].Answer != AnswerCommitted {
		t.Fatalf("final answer = %v, want committed after the re-check", turns[len(turns)-1].Answer)
	}
	if len(stream.requests) != 4 {
		t.Fatalf("requests = %d, want one continuation", len(stream.requests))
	}
	state := strings.Join(messageTexts(stream.requests[2].Messages), "\n")
	if !strings.Contains(state, "Runtime verification continuation:") {
		t.Fatalf("the re-verify continuation was not carried:\n%s", state)
	}
	if !strings.Contains(state, "repository change followed") {
		t.Fatalf("the continuation did not name the outstanding verification:\n%s", state)
	}
}

// A clean edit → check → answer sequence earns no continuation.
func TestVerifiedAnswerGetsNoReverifyContinuation(t *testing.T) {
	write := &reviewActionTool{}
	verify := &reviewVerifyTool{}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "edit", Name: "write", Arguments: map[string]any{"path": "styles.css"}}}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "check", Name: "verify", Arguments: map[string]any{"check": "motion"}}}, StopReason: ai.StopToolUse},
		reviewAnswer("done"),
	}}
	loop := newActionReviewLoop(t, stream.fn(), []Tool{write, verify}, testReviewDirective)
	loop.cfg.VerificationContinuationRequest = "Runtime verification continuation: {{reason}}"
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change the colour and add motion"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 3 || len(stream.requests) != 3 {
		t.Fatalf("turns = %d, requests = %d; want no continuation after the check", len(turns), len(stream.requests))
	}
	if !strings.Contains(turns[len(turns)-1].Assistant.Text(), "done") {
		t.Fatalf("final answer = %q", turns[len(turns)-1].Assistant.Text())
	}
}

// A failed re-check followed by another repair edit is a normal recovery
// boundary. The one-shot continuation used to end the run with an unverified
// last edit: the model had already spent its nudge on an earlier edit. The
// second continuation must re-arm so the repair can be checked, while a third
// answer after another edit stays terminal.
func TestFailedReverifyAfterAnotherEditGetsSecondNudge(t *testing.T) {
	write := &reviewActionTool{}
	verify := &sequenceVerifyTool{outcomes: []Result{
		{Text: "verification: PASS; motion sampled", Executes: true, Finished: true, Verifies: true,
			Verification: &VerificationEvidence{Command: "verify", Check: contract.CheckAny, Class: VerificationMotion}},
		{Text: "verification: FAIL; #btn-play does not move", IsError: true, Executes: true, Finished: true,
			FailureClass: ToolFailureVerification,
			Verification: &VerificationEvidence{Command: "verify", Check: contract.CheckAny, Class: VerificationMotion}},
		{Text: "verification: PASS; motion sampled", Executes: true, Finished: true, Verifies: true,
			Verification: &VerificationEvidence{Command: "verify", Check: contract.CheckAny, Class: VerificationMotion}},
	}}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "edit-a", Name: "write", Arguments: map[string]any{"path": "styles.css"}}}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "check-a", Name: "verify", Arguments: map[string]any{"check": "motion"}}}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "edit-b", Name: "write", Arguments: map[string]any{"path": "styles.css"}}}, StopReason: ai.StopToolUse},
		reviewAnswer("done"),
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "check-b", Name: "verify", Arguments: map[string]any{"check": "motion"}}}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "edit-c", Name: "write", Arguments: map[string]any{"path": "styles.css"}}}, StopReason: ai.StopToolUse},
		reviewAnswer("done"),
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "check-c", Name: "verify", Arguments: map[string]any{"check": "motion"}}}, StopReason: ai.StopToolUse},
		reviewAnswer("done"),
	}}
	loop := newActionReviewLoop(t, stream.fn(), []Tool{write, verify}, testReviewDirective)
	loop.cfg.VerificationContinuationRequest = "Runtime verification continuation: {{reason}}"
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change the colour and add motion"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if verify.calls.Load() != 3 {
		t.Fatalf("verify calls = %d, want the initial pass, failed re-check, and final pass", verify.calls.Load())
	}
	if turns[len(turns)-1].Answer != AnswerCommitted {
		t.Fatalf("final answer = %v, want committed after the second re-check", turns[len(turns)-1].Answer)
	}
	for _, index := range []int{4, 7} {
		state := strings.Join(messageTexts(stream.requests[index].Messages), "\n")
		if !strings.Contains(state, "Runtime verification continuation:") {
			t.Fatalf("request %d lost the verification continuation:\n%s", index, state)
		}
	}
}

// A trailing edit after a passing check is the exact unsafe shape: the answer
// follows a change that the earlier PASS did not cover. It gets one targeted
// re-check, and the same target/viewport check then commits the answer.
func TestEditAfterPassGetsOneReverify(t *testing.T) {
	write := &reviewActionTool{}
	verify := &reviewVerifyTool{}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "edit-a", Name: "write", Arguments: map[string]any{"path": "styles.css"}}}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "check-a", Name: "verify", Arguments: map[string]any{"check": "motion"}}}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "edit-b", Name: "write", Arguments: map[string]any{"path": "styles.css"}}}, StopReason: ai.StopToolUse},
		reviewAnswer("done"),
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "check-b", Name: "verify", Arguments: map[string]any{"check": "motion"}}}, StopReason: ai.StopToolUse},
		reviewAnswer("done"),
	}}
	loop := newActionReviewLoop(t, stream.fn(), []Tool{write, verify}, testReviewDirective)
	loop.cfg.VerificationContinuationRequest = "Runtime verification continuation: {{reason}}"
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change the colour and add motion"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if verify.ran.Load() != 2 {
		t.Fatalf("checks = %d, want the pre-edit pass and the post-edit re-check", verify.ran.Load())
	}
	if len(turns) != 6 {
		t.Fatalf("turns = %d, want edit, check, edit, withheld answer, check, answer", len(turns))
	}
	if turns[len(turns)-1].Answer != AnswerCommitted {
		t.Fatalf("final answer = %v, want committed after the targeted re-check", turns[len(turns)-1].Answer)
	}
	state := strings.Join(messageTexts(stream.requests[4].Messages), "\n")
	if !strings.Contains(state, "Runtime verification continuation:") {
		t.Fatalf("the trailing edit earned no re-verify continuation:\n%s", state)
	}
}

// reviewTestCheckTool presents the structured test check the completion
// contract accepts. A check tool that only ran static analysis is a different
// capability.
type reviewTestCheckTool struct {
	ran atomic.Int64
}

func (t *reviewTestCheckTool) Name() string        { return "check" }
func (t *reviewTestCheckTool) Description() string { return "check fixture" }
func (t *reviewTestCheckTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object"}`))
}
func (t *reviewTestCheckTool) Approval() Approval            { return Approval{Tier: TierExec} }
func (t *reviewTestCheckTool) Exclusive(map[string]any) bool { return false }
func (t *reviewTestCheckTool) Execute(Context, map[string]any) Result {
	t.ran.Add(1)
	return Result{
		Text:     "checks: PASS (1 checks · node)",
		Executes: true,
		Finished: true,
		Verifies: true,
		Verification: &VerificationEvidence{
			Command: "npm test", Check: contract.CheckTest, Class: VerificationBehavioral,
		},
	}
}

// A request that names tests cannot publish an answer whose final change has
// only a static check or a piped bash test. The loop asks once for the
// structured test check, then accepts the next answer.
func TestMissingTestCheckGetsOneContinuation(t *testing.T) {
	write := &reviewActionTool{}
	check := &reviewTestCheckTool{}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "edit", Name: "write", Arguments: map[string]any{"path": "styles.css"}}}, StopReason: ai.StopToolUse},
		reviewAnswer("done"),
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "check", Name: "check", Arguments: map[string]any{"checks": []any{"test"}}}}, StopReason: ai.StopToolUse},
		reviewAnswer("done"),
	}}
	loop := newActionReviewLoop(t, stream.fn(), []Tool{write, check}, testReviewDirective)
	loop.cfg.Grounding.Objective = "change the colour and run npm test"
	loop.cfg.TestCheckContinuationRequest = "Runtime test verification continuation: {{reason}}"
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change the colour and run npm test"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if check.ran.Load() != 1 {
		t.Fatalf("test checks = %d, want one", check.ran.Load())
	}
	if len(turns) != 4 {
		t.Fatalf("turns = %d, want edit, withheld answer, test check, final answer", len(turns))
	}
	if turns[len(turns)-1].Answer != AnswerCommitted {
		t.Fatalf("final answer = %v, want committed after the test check", turns[len(turns)-1].Answer)
	}
	if len(stream.requests) != 4 {
		t.Fatalf("requests = %d, want one continuation", len(stream.requests))
	}
	state := strings.Join(messageTexts(stream.requests[2].Messages), "\n")
	if !strings.Contains(state, "Runtime test verification continuation:") {
		t.Fatalf("the test-check continuation was not carried:\n%s", state)
	}
	if !strings.Contains(state, "no structured test check") {
		t.Fatalf("the continuation did not name the missing test check:\n%s", state)
	}
}

// A test check already after the final change needs no continuation.
func TestPresentTestCheckGetsNoContinuation(t *testing.T) {
	write := &reviewActionTool{}
	check := &reviewTestCheckTool{}
	stream := &reviewStream{responses: []ai.AssistantMessage{
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "edit", Name: "write", Arguments: map[string]any{"path": "styles.css"}}}, StopReason: ai.StopToolUse},
		{Content: []ai.ContentBlock{ai.ToolCall{ID: "check", Name: "check", Arguments: map[string]any{"checks": []any{"test"}}}}, StopReason: ai.StopToolUse},
		reviewAnswer("done"),
	}}
	loop := newActionReviewLoop(t, stream.fn(), []Tool{write, check}, testReviewDirective)
	loop.cfg.Grounding.Objective = "change the colour and run npm test"
	loop.cfg.TestCheckContinuationRequest = "Runtime test verification continuation: {{reason}}"
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change the colour and run npm test"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 3 || len(stream.requests) != 3 {
		t.Fatalf("turns = %d, requests = %d; want no continuation after the test check", len(turns), len(stream.requests))
	}
}
