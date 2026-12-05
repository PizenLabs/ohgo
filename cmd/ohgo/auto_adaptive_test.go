package main

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/PizenLabs/ohgo/internal/tui"
)

// autoModel is the fixture ladder: three levels, deliberately not a universal
// low/medium/high contract. The resolver must use the model's own list.
func autoModel() ai.Model {
	return ai.Model{Provider: "test", ID: "auto", Reasoning: true, ReasoningEfforts: []string{"low", "medium", "high"}}
}

// captureRequests records every provider request and always answers with one
// sentence, so the test observes the exact effort that crossed the wire.
type captureRequests struct {
	mu      sync.Mutex
	seen    []ai.Request
	answers []string
}

func (c *captureRequests) fn() ai.StreamFn {
	return func(_ context.Context, req ai.Request) (*ai.Stream, error) {
		c.mu.Lock()
		c.seen = append(c.seen, req)
		answer := "done"
		if len(c.answers) > 0 {
			answer = c.answers[0]
			c.answers = c.answers[1:]
		}
		c.mu.Unlock()
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: answer}},
			StopReason: ai.StopEndTurn,
		}), nil
	}
}

func (c *captureRequests) snapshot() []ai.Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]ai.Request, len(c.seen))
	copy(out, c.seen)
	return out
}

// adaptiveHarness builds a live loop with an explicit AUTO role mode and no
// capacity pressure, so demand is the only variable between turns.
func adaptiveHarness(t *testing.T, model ai.Model, capture *captureRequests) *harness {
	t.Helper()
	loop, err := agent.New(agent.Config{
		Model:  model,
		Stream: capture.fn(),
		Tools: []agent.Tool{
			&spyTool{name: "read", tier: agent.TierRead},
			&spyTool{name: "write", tier: agent.TierWrite},
			&spyTool{name: "bash", tier: agent.TierExec},
		},
		Budget: budget.New(budget.Limits{Turns: 100, ModelCalls: 100}),
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	settings := config.Default()
	settings.AssignAuto("build", "")
	return &harness{
		loop: loop, settings: &settings, model: model,
		workspace: workspace.Build.Label(),
	}
}

// This is the original failure reproduced at the provider boundary: four
// consecutive AUTO turns resolve independently. A deep audit does not leave a
// HIGH lock behind for the rename, and the later ambiguous investigation
// raises effort again.
func TestAutoReasoningVariesAcrossConsecutiveTurns(t *testing.T) {
	capture := &captureRequests{answers: []string{"audited", "renamed", "explained", "investigated"}}
	h := adaptiveHarness(t, autoModel(), capture)

	turns := []struct {
		text string
		want string
	}{
		{"Refactor the task lifecycle across the continuity and control owners without breaking resume, evidence, or role handoffs.", "high"},
		{"Rename this variable.", "low"},
		{"Explain this one function.", "low"},
		{"Investigate this ambiguous failing test.", "medium"},
	}
	history := []agent.Message{}
	for _, turn := range turns {
		user := agent.UserMessage{Text: turn.text}
		request := append(append([]agent.Message(nil), history...), user)
		intent := workspace.BuildIntentContract(turn.text)
		requirement := workspace.AnalyzeRequest(turn.text)
		enabled, level := h.reasoningForWork(intent, requirement, nil, h.loop.RequestFacts(request))
		if !enabled || level != turn.want {
			t.Fatalf("%q resolved to %v/%q, want %q", turn.text, enabled, level, turn.want)
		}
		h.loop.SetReasoning(enabled, level)
		h.loop.SetReasoningPolicy(func(facts agent.ReasoningFacts) (bool, string) {
			return h.reasoningForWork(intent, requirement, nil, facts)
		})
		start := len(capture.snapshot())
		result, err := h.loop.Run(context.Background(), request)
		h.loop.SetReasoningPolicy(nil)
		if err != nil {
			t.Fatalf("%q run: %v", turn.text, err)
		}
		sent := capture.snapshot()[start:]
		if len(sent) == 0 {
			t.Fatalf("%q made no provider request", turn.text)
		}
		for _, req := range sent {
			if req.ReasoningEffort != turn.want {
				t.Fatalf("%q sent effort %q, want %q", turn.text, req.ReasoningEffort, turn.want)
			}
		}
		history = rebaseHistory(request, result)
	}

	// The durable preference is still AUTO. No concrete level was written by
	// the four resolved requests.
	profile := h.settings.Roles["build"]
	if !profile.Auto || profile.Effort != "" {
		t.Fatalf("profile after AUTO turns = %+v, want Auto with no level", profile)
	}
}

// The resolver follows the live model, not a stale harness field. A model
// switch between turns requires fresh capability resolution.
func TestAutoReasoningFollowsTheLiveModel(t *testing.T) {
	capture := &captureRequests{answers: []string{"deep"}}
	h := adaptiveHarness(t, autoModel(), capture)

	limited := ai.Model{Provider: "test", ID: "limited", Reasoning: true, ReasoningEfforts: []string{"minimal", "low"}}
	h.applyModel(limited)
	intent := workspace.BuildIntentContract("Refactor the task lifecycle across the continuity and control owners without breaking resume, evidence, or role handoffs.")
	requirement := workspace.AnalyzeRequest(intent.Objective)
	request := []agent.Message{agent.UserMessage{Text: intent.Objective}}
	enabled, level := h.reasoningForWork(intent, requirement, nil, h.loop.RequestFacts(request))
	if !enabled || level != "low" {
		t.Fatalf("AUTO on the limited model = %v/%q, want its highest supported level", enabled, level)
	}
	h.loop.SetReasoningPolicy(func(facts agent.ReasoningFacts) (bool, string) {
		return h.reasoningForWork(intent, requirement, nil, facts)
	})
	defer h.loop.SetReasoningPolicy(nil)
	if _, err := h.loop.Run(context.Background(), request); err != nil {
		t.Fatalf("run: %v", err)
	}
	sent := capture.snapshot()
	if len(sent) == 0 || sent[len(sent)-1].ReasoningEffort != "low" {
		t.Fatalf("requests = %+v, want the new model's own level", sent)
	}
	if profile := h.settings.Roles["build"]; !profile.Auto || profile.Effort != "" {
		t.Fatalf("model switch changed the AUTO mode: %+v", profile)
	}
}

// An explicit level remains explicit. When the current model does not publish
// it, the request omits the setting rather than reinterpreting the preference
// as AUTO or sending an invalid value.
func TestExplicitEffortIsCapabilityCheckedAndStaysExplicit(t *testing.T) {
	model := autoModel()
	capture := &captureRequests{answers: []string{"done"}}
	h := adaptiveHarness(t, model, capture)
	h.settings.AssignRole("build", model.Ref(), "high")

	h.applyModel(ai.Model{Provider: "test", ID: "plain", Reasoning: true, ReasoningEfforts: []string{"low"}})
	intent := workspace.BuildIntentContract("Rename this variable.")
	requirement := workspace.AnalyzeRequest(intent.Objective)
	request := []agent.Message{agent.UserMessage{Text: intent.Objective}}
	enabled, level := h.reasoningForWork(intent, requirement, nil, h.loop.RequestFacts(request))
	if enabled || level != "" {
		t.Fatalf("unsupported explicit level = %v/%q, want omission", enabled, level)
	}
	if h.effortMode("build") != tui.EffortModeExplicit {
		t.Fatalf("mode = %q, want the explicit preference preserved", h.effortMode("build"))
	}

	h.loop.SetReasoningPolicy(func(facts agent.ReasoningFacts) (bool, string) {
		return h.reasoningForWork(intent, requirement, nil, facts)
	})
	defer h.loop.SetReasoningPolicy(nil)
	if _, err := h.loop.Run(context.Background(), request); err != nil {
		t.Fatalf("run: %v", err)
	}
	sent := capture.snapshot()
	if len(sent) == 0 || sent[len(sent)-1].ReasoningEffort != "" {
		t.Fatalf("request = %+v, want no unsupported effort", sent)
	}
	if h.settings.Roles["build"].Effort != "high" {
		t.Fatalf("explicit preference was rewritten: %+v", h.settings.Roles["build"])
	}
}

// Restarting restores AUTO, not the last effective level. The persisted file
// never receives a request's resolved configuration.
func TestAutoSurvivesRestartAndDoesNotPersistTheEffectiveLevel(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	model := autoModel()
	settings := config.Default()
	settings.AssignAuto("build", model.Ref())
	if err := config.Save(settings); err != nil {
		t.Fatalf("save: %v", err)
	}

	first := &captureRequests{answers: []string{"deep"}}
	h := adaptiveHarness(t, model, first)
	h.settings.Roles = settings.Roles
	deep := workspace.BuildIntentContract("Refactor the task lifecycle across the continuity and control owners without breaking resume, evidence, or role handoffs.")
	if _, level := h.reasoningForWork(deep, workspace.AnalyzeRequest(deep.Objective), nil,
		agent.ReasoningFacts{Model: model, RemainingTurns: -1, RemainingModelCalls: -1}); level != "high" {
		t.Fatalf("deep request = %q, want high", level)
	}
	if err := config.Save(*h.settings); err != nil {
		t.Fatalf("save after request: %v", err)
	}

	reloaded, err := config.Load("")
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if profile := reloaded.Roles["build"]; !profile.Auto || profile.Effort != "" {
		t.Fatalf("restart profile = %+v, want Auto with no effective level", profile)
	}
	restarted := adaptiveHarness(t, model, &captureRequests{answers: []string{"done"}})
	restarted.settings = &reloaded
	if !restarted.demandActive("build") {
		t.Fatal("restart lost the AUTO policy and fell back to a fixed level")
	}
	simple := workspace.BuildIntentContract("Rename this variable.")
	if _, level := restarted.reasoningForWork(simple, workspace.AnalyzeRequest(simple.Objective), nil,
		agent.ReasoningFacts{Model: model, RemainingTurns: -1, RemainingModelCalls: -1}); level != "low" {
		t.Fatalf("restart trivial request = %q, want low", level)
	}
}

// Retry, compaction, and task continuation must not turn the first turn's
// effective level into a lock. The policy is deterministic from request
// evidence; the task state contributes only its current, not historical,
// open work.
func TestAutoRetryCompactionAndContinuationDoNotLockEffort(t *testing.T) {
	model := autoModel()
	h := adaptiveHarness(t, model, &captureRequests{answers: []string{"done"}})
	deep := workspace.BuildIntentContract("Refactor the task lifecycle across the continuity and control owners without breaking resume, evidence, or role handoffs.")
	if _, level := h.reasoningForWork(deep, workspace.AnalyzeRequest(deep.Objective), nil,
		agent.ReasoningFacts{Model: model, RemainingTurns: -1, RemainingModelCalls: -1}); level != "high" {
		t.Fatalf("deep turn = %q, want high", level)
	}

	simple := workspace.BuildIntentContract("Rename this variable.")
	requirement := workspace.AnalyzeRequest(simple.Objective)
	// A retry is the same request resolved again, not a new persistent state.
	for attempt := range 2 {
		enabled, level := h.reasoningForWork(simple, requirement, nil,
			agent.ReasoningFacts{Model: model, RemainingTurns: -1, RemainingModelCalls: -1})
		if !enabled || level != "low" {
			t.Fatalf("retry %d = %v/%q, want low", attempt, enabled, level)
		}
	}
	// Continuing a task with no open evidence is still the trivial request.
	enabled, level := h.reasoningForWork(simple, requirement, &task.Task{},
		agent.ReasoningFacts{Model: model, RemainingTurns: -1, RemainingModelCalls: -1})
	if !enabled || level != "low" {
		t.Fatalf("task continuation = %v/%q, want low", enabled, level)
	}
	if profile := h.settings.Roles["build"]; !profile.Auto || profile.Effort != "" {
		t.Fatalf("continuation wrote a fixed level: %+v", profile)
	}
}

// Diagnostics name the request source, the demand, the model's ladder, the
// resolved value, and the value the provider actually received.
func TestReasoningDiagnosisSeparatesRequestedResolvedAndApplied(t *testing.T) {
	capture := &captureRequests{answers: []string{"done"}}
	h := adaptiveHarness(t, autoModel(), capture)
	intent := workspace.BuildIntentContract("Rename this variable.")
	requirement := workspace.AnalyzeRequest(intent.Objective)
	request := []agent.Message{agent.UserMessage{Text: intent.Objective}}
	h.loop.SetReasoningPolicy(func(facts agent.ReasoningFacts) (bool, string) {
		return h.reasoningForWork(intent, requirement, nil, facts)
	})
	defer h.loop.SetReasoningPolicy(nil)
	if _, err := h.loop.Run(context.Background(), request); err != nil {
		t.Fatalf("run: %v", err)
	}
	line := h.reasoningDiagnosis()
	for _, want := range []string{"reasoning: auto", "demand=minimal", "model=test/auto", "supports=[low medium high]",
		"resolved=low", "applied-model=test/auto", "applied=low"} {
		if !strings.Contains(line, want) {
			t.Fatalf("diagnosis = %q, want %q", line, want)
		}
	}
}

// Two workspaces bound to different models resolve against their own ladders.
// A role switch must not carry the previous role's concrete level over.
func TestAutoResolvesPerWorkspaceModel(t *testing.T) {
	build := catalog.MustResolve("anthropic/claude-sonnet-4-6") // low/medium/high
	ask := catalog.MustResolve("deepseek/deepseek-v4-flash")    // low/high/max
	capture := &captureRequests{answers: []string{"one", "two"}}
	h := adaptiveHarness(t, build, capture)
	h.settings.AssignRole("build", build.Ref(), "")
	h.settings.AssignRole("ask", ask.Ref(), "")

	deep := workspace.BuildIntentContract("Refactor the task lifecycle across the continuity and control owners without breaking resume, evidence, or role handoffs.")
	requirement := workspace.AnalyzeRequest(deep.Objective)

	if _, level := h.reasoningForWork(deep, requirement, nil,
		agent.ReasoningFacts{Model: build, RemainingTurns: -1, RemainingModelCalls: -1}); level != "high" {
		t.Fatalf("BUILD model = %q, want high", level)
	}
	if _, err := h.SwitchWorkspace("ASK"); err != nil {
		t.Fatalf("SwitchWorkspace: %v", err)
	}
	if h.activeModel().Ref() != ask.Ref() {
		t.Fatalf("ASK live model = %q, want %q", h.activeModel().Ref(), ask.Ref())
	}
	enabled, level := h.reasoningForWork(deep, requirement, nil,
		agent.ReasoningFacts{Model: h.activeModel(), RemainingTurns: -1, RemainingModelCalls: -1})
	if !enabled || level != "max" {
		t.Fatalf("ASK model = %v/%q, want the deepseek ladder's highest level", enabled, level)
	}

	if _, err := h.SwitchWorkspace("BUILD"); err != nil {
		t.Fatalf("SwitchWorkspace back: %v", err)
	}
	if _, level := h.reasoningForWork(deep, requirement, nil,
		agent.ReasoningFacts{Model: h.activeModel(), RemainingTurns: -1, RemainingModelCalls: -1}); level != "high" {
		t.Fatalf("BUILD after return = %q, want high", level)
	}
}

// A manual compaction of an over-pressure history reconstructs the context and
// leaves the durable AUTO mode untouched. Compaction must reduce context, not
// rewrite the reasoning preference with the last effective level.
func TestCompactionDoesNotRewriteAutoPreference(t *testing.T) {
	model := autoModel()
	model.ContextWindow = 1000
	model.MaxOutputTokens = 200
	h := adaptiveHarness(t, model, &captureRequests{answers: []string{"done"}})
	h.settings.AssignAuto("build", model.Ref())
	deep := workspace.BuildIntentContract("Refactor the task lifecycle across the continuity and control owners without breaking resume, evidence, or role handoffs.")
	if _, level := h.reasoningForWork(deep, workspace.AnalyzeRequest(deep.Objective), nil,
		agent.ReasoningFacts{Model: model, RemainingTurns: -1, RemainingModelCalls: -1}); level != "high" {
		t.Fatalf("deep turn = %q, want high", level)
	}

	history := make([]agent.Message, 0, 40)
	for range 20 {
		history = append(history,
			agent.UserMessage{Text: strings.Repeat("inspect the lifecycle and record evidence ", 8)},
			agent.AssistantMessage{Message: ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: strings.Repeat("observed continuity state ", 8)}}}},
		)
	}
	projection := agent.ContextProjection{
		Authority:  "BUILD",
		Objective:  deep.Objective,
		Completion: "IN_PROGRESS",
		Blocks:     []string{"evidence: continuity state observed", "next action: verify"},
	}
	result, err := h.CompactHistory(context.Background(), tui.CompactionRequest{
		History: history, Projection: projection, HasProjection: true,
	})
	if err != nil {
		t.Fatalf("CompactHistory: %v", err)
	}
	if result.Mode == "" || result.AfterTokens > result.BeforeTokens {
		t.Fatalf("compaction result = %+v, want a truthful mode and no context growth", result)
	}

	profile := h.settings.Roles["build"]
	if !profile.Auto || profile.Effort != "" {
		t.Fatalf("compaction rewrote AUTO: %+v", profile)
	}
	simple := workspace.BuildIntentContract("Rename this variable.")
	if _, level := h.reasoningForWork(simple, workspace.AnalyzeRequest(simple.Objective), nil,
		agent.ReasoningFacts{Model: model, RemainingTurns: -1, RemainingModelCalls: -1}); level != "low" {
		t.Fatalf("post-compaction trivial turn = %q, want low", level)
	}
}

// Assigning a different model to a role must keep its AUTO mode. The model
// plane stages an effort control, and an untouched control is not a human
// choice to replace demand resolution with its default level.
func TestAssignRolePreservesAutoAcrossAModelChange(t *testing.T) {
	h, settings := modelControlHarness(t)
	settings.AssignAuto("build", catalog.DefaultRef)
	if err := config.Save(*settings); err != nil {
		t.Fatalf("save: %v", err)
	}

	applied, _, err := h.AssignRole(tui.RoleAssignment{Role: "build", Model: "openai/gpt-5", Auto: true})
	if err != nil {
		t.Fatalf("AssignRole: %v", err)
	}
	if !applied.Auto || applied.EffortMode != tui.EffortModeAuto {
		t.Fatalf("applied = %+v, want Auto preserved", applied)
	}
	profile := h.settings.Roles["build"]
	if !profile.Auto || profile.Effort != "" {
		t.Fatalf("profile = %+v, want Auto with no level", profile)
	}

	// A deliberate level still clears Auto.
	applied, _, err = h.AssignRole(tui.RoleAssignment{Role: "build", Model: "openai/gpt-5", Effort: "low"})
	if err != nil {
		t.Fatalf("AssignRole(level): %v", err)
	}
	if applied.Auto || applied.Effort != "low" {
		t.Fatalf("applied = %+v, want an explicit low level", applied)
	}
	profile = h.settings.Roles["build"]
	if profile.Auto || profile.Effort != "low" {
		t.Fatalf("profile = %+v, want explicit low", profile)
	}
}
