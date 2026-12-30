package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

func echoFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":             "module example.com/widget\n\ngo 1.24\n",
		"README.md":          "# Widget\n\nA small widget library.\n",
		"internal/core.go":   "package internal\n\nfunc Run() {}\n",
		"internal/parser.go": "package internal\n\nfunc Parse() {}\n",
	}
	for name, body := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func echoReadCall(id, path string) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content: []ai.ContentBlock{ai.ToolCall{
			ID:        id,
			Name:      "read",
			Arguments: map[string]any{"path": path},
		}},
		StopReason: ai.StopToolUse,
	}
}

// artifactEchoCall records a plan whose target repeats the model's own
// source-location claim. The tool result echoes that text verbatim, which is
// the control-tool echo path under test.
func artifactEchoCall() ai.AssistantMessage {
	return ai.AssistantMessage{
		Content: []ai.ContentBlock{ai.ToolCall{
			ID:   "artifact-echo",
			Name: "artifact",
			Arguments: map[string]any{
				"kind":   "plan",
				"target": "The parser loop is defined in internal/parser.go:42.",
				"plan": map[string]any{
					"goal":  "document the parser loop location",
					"files": []any{map[string]any{"path": "internal/parser.go"}},
				},
			},
		}},
		StopReason: ai.StopToolUse,
	}
}

func echoAnswerPlanCall() ai.AssistantMessage {
	return ai.AssistantMessage{
		Content: []ai.ContentBlock{ai.ToolCall{
			ID:   "plan-echo",
			Name: "prepare_answer",
			Arguments: map[string]any{
				"claims": []any{"The parser loop is defined in internal/parser.go:42."},
			},
		}},
		StopReason: ai.StopToolUse,
	}
}

func answerEchoText() ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "The parser loop is defined in `internal/parser.go:42`."}},
		StopReason: ai.StopEndTurn,
	}
}

// TestControlEchoCannotCorroborateSourceCitationEndToEnd drives the production
// loop, projection, and completion review with a scripted model. The run reads
// the README plus two implementation files (satisfying the broad survey), and
// records an artifact whose echo names `internal/parser.go:42`. The final
// answer repeats that citation. In the echo-only arm parser.go was never
// opened, so the run must end NEEDS_REVIEW; in the source-read arm parser.go
// was opened, so the same answer completes. The model behaves identically in
// both arms; only the observation differs.
func TestControlEchoCannotCorroborateSourceCitationEndToEnd(t *testing.T) {
	root := echoFixture(t)
	opts := options{root: root, settings: config.Default(), autoApprove: true}
	opts.setAuthority(workspace.Ask)

	build := func(stream ai.StreamFn) *agent.Loop {
		toolSet := append(buildTools(opts, ai.NewRegistry()), tools.NewArtifactTool(
			func(workspace.Artifact) error { return nil },
			func() workspace.Workspace { return workspace.Ask },
		))
		loop, err := agent.New(agent.Config{
			Model:     catalog.MustResolve("anthropic/claude-sonnet-4-5"),
			Stream:    stream,
			Tools:     toolSet,
			Authorize: opts.newSecurityGate(nil),
			MaxTurns:  8,
		})
		if err != nil {
			t.Fatalf("agent.New: %v", err)
		}
		return loop
	}

	const objective = "Check this project and analyze what this project is about?"

	t.Run("echo only", func(t *testing.T) {
		loop := build(scriptedCompletionStream(
			echoReadCall("read-readme", "README.md"),
			artifactEchoCall(),
			echoReadCall("read-core", "internal/core.go"),
			echoAnswerPlanCall(),
			answerEchoText(),
		))
		var out bytes.Buffer
		outcome, turns := runHeadlessTurnAs(context.Background(), loop, root, &out, objective, nil, "ask")
		t.Logf("echo run: state=%s reason=%s turns=%d\n%s", outcome.State, outcome.Reason, len(turns), out.String())
		if outcome.State == runCompleted {
			t.Fatalf("an echo-only run completed a citation of an unopened file: %s", out.String())
		}
	})

	t.Run("source read", func(t *testing.T) {
		loop := build(scriptedCompletionStream(
			echoReadCall("read-readme", "README.md"),
			artifactEchoCall(),
			echoReadCall("read-parser", "internal/parser.go"),
			echoAnswerPlanCall(),
			answerEchoText(),
		))
		var out bytes.Buffer
		outcome, turns := runHeadlessTurnAs(context.Background(), loop, root, &out, objective, nil, "ask")
		t.Logf("read run: state=%s reason=%s turns=%d\n%s", outcome.State, outcome.Reason, len(turns), out.String())
		if outcome.State != runCompleted {
			t.Fatalf("an opened source citation did not complete: state=%s reason=%s\n%s", outcome.State, outcome.Reason, out.String())
		}
	})
}
