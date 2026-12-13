package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	exectools "github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/security"
)

// askReadGate admits the read-only calls this fixture makes.
type askReadGate struct{}

func (askReadGate) Evaluate(ai.ToolCall, agent.Tool) security.Decision {
	return security.Decision{Outcome: security.OutcomeAuto, Rule: "test_allow"}
}

func (askReadGate) Approve(ai.ToolCall, security.Decision) (security.Grant, bool) {
	return security.Grant{}, true
}

// writeBuildSourceWorkspace is the #2705 repository shape: a documented
// deployment detail (404.html) whose implementation lives in authored build
// tooling under build/, plus enough source for a broad survey.
func writeBuildSourceWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"package.json": `{"name":"anxng.github.io","private":true,"dependencies":{"react":"^18.0.0"},"devDependencies":{"vite":"^4.0.0"}}`,
		"README.md": "# anxng\n\nA fully static, keyboard-first tech blog built with React 18 and Vite.\n\n" +
			"GitHub Pages: the build copies index.html to 404.html and writes .nojekyll.\n",
		"vite.config.ts": "export default { plugins: [] }\n",
		"src/main.tsx":   "import { createRoot } from 'react-dom/client'\ncreateRoot(document.getElementById('root')!)\n",
		"src/App.tsx":    "export default function App() { return null }\n",
		"build/githubPagesPlugin.ts": "import fs from 'node:fs'\nimport path from 'node:path'\n\n" +
			"// GitHub Pages serves `404.html` for any path it cannot resolve. Copying the\n" +
			"// built index.html there lets the client router handle the path.\n" +
			"export default function githubPagesPlugin() {\n  return {\n    closeBundle(outDir: string) {\n" +
			"      fs.copyFileSync(path.join(outDir, 'index.html'), path.join(outDir, '404.html'))\n" +
			"    },\n  }\n}\n",
	}
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// buildToolCall is one tool call in the scripted assistant message.
func buildToolCall(id, name string, args map[string]any) ai.ContentBlock {
	return ai.ToolCall{ID: id, Name: name, Arguments: args}
}

// buildPlanCall is a prepare_answer call declaring one claim.
func buildPlanCall(id string, claims ...string) ai.AssistantMessage {
	items := make([]any, len(claims))
	for index, claim := range claims {
		items[index] = claim
	}
	return ai.AssistantMessage{
		Content: []ai.ContentBlock{ai.ToolCall{
			ID:        id,
			Name:      agent.AnswerPlanToolName,
			Arguments: map[string]any{"claims": items},
		}},
		StopReason: ai.StopToolUse,
	}
}

// buildTextAnswer is a final assistant prose message.
func buildTextAnswer(text string) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
		StopReason: ai.StopEndTurn,
	}
}

// TestTUISummaryPublishesAfterBuildSourceObservation drives the real TUI turn
// path for test #2705: the task controller owns the evidence, the program
// builds and installs the projector, records each projection report, and feeds
// its provenance into the plan and answer reviews. The documented 404.html
// claim is refused, the build plugin is grepped, the same claim is accepted,
// and the answer is committed and completed rather than withheld.
func TestTUISummaryPublishesAfterBuildSourceObservation(t *testing.T) {
	root := writeBuildSourceWorkspace(t)
	controller := task.NewController(task.NewStore(t.TempDir()), nil)
	controller.SetRoleSource(func() workspace.Workspace { return workspace.Ask })

	var requests atomic.Int64
	script := []ai.AssistantMessage{
		{Content: []ai.ContentBlock{
			buildToolCall("read-readme", "read", map[string]any{"path": "README.md"}),
			buildToolCall("read-main", "read", map[string]any{"path": "src/main.tsx"}),
			buildToolCall("read-app", "read", map[string]any{"path": "src/App.tsx"}),
		}, StopReason: ai.StopToolUse},
		buildPlanCall("plan-documented", "The build copies index.html to 404.html."),
		{Content: []ai.ContentBlock{
			buildToolCall("grep-404", "grep", map[string]any{"pattern": "404", "path": "build/githubPagesPlugin.ts"}),
		}, StopReason: ai.StopToolUse},
		buildPlanCall("plan-observed", "The build copies index.html to 404.html."),
		buildTextAnswer("Here's a summary based on what I read (I only inspected sources and docs in this session). " +
			"The project is a static React blog. The build copies index.html to 404.html so GitHub Pages serves " +
			"the app shell for paths it cannot resolve."),
	}
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				return nil, fmt.Errorf("unexpected provider request %d", index+1)
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools: []agent.Tool{
			exectools.NewReadTool(root),
			exectools.NewGrepTool(root),
			exectools.NewPrepareAnswerTool(),
		},
		Authorize:                 askReadGate{},
		MaxTurns:                  8,
		AnswerRequest:             "Write the final answer from the evidence already observed.",
		AnswerPlanRequest:         "Call prepare_answer before writing the answer.",
		AnswerPlanEvidenceRequest: "Gather the missing observation.",
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	program := NewProgram(loop, "test", 0)
	program.SetWorkspaceSwitcher(WorkspaceHooks{Current: func() string { return string(workspace.Ask) }})
	program.SetTaskHooks(runtimeHooks(controller))

	done := make(chan struct{})
	go func() { defer close(done); program.runTurn("sumarize this project help me") }()
	events := collectTurn(t, program)
	<-done

	var (
		firstPlan, secondPlan *ToolFinished
		committed             *AssistantReconcile
		footer                *TurnFooter
	)
	for _, event := range events {
		switch typed := event.(type) {
		case ToolFinished:
			switch typed.ID {
			case "plan-documented":
				firstPlan = &typed
			case "plan-observed":
				secondPlan = &typed
			}
		case AssistantReconcile:
			if typed.Answer == agent.AnswerCommitted {
				committed = &typed
			}
		case AssistantDone:
			footer = typed.Footer
		}
	}
	if firstPlan == nil || !firstPlan.IsError {
		t.Fatalf("the documented 404 claim was not refused before source evidence: %+v", firstPlan)
	}
	if !strings.Contains(firstPlan.Text, "404") || !strings.Contains(firstPlan.Text, "documentation-only") {
		t.Fatalf("first refusal does not name the documentation-only claim:\n%s", firstPlan.Text)
	}
	if secondPlan == nil {
		t.Fatalf("the plan was not re-audited after the grep: %+v", events)
	}
	if secondPlan.IsError {
		t.Fatalf("the plan kept the stale refusal after the source observation:\n%s", secondPlan.Text)
	}
	if committed == nil {
		t.Fatalf("the TUI published no committed answer: %+v", events)
	}
	if !strings.Contains(committed.Text, "404.html") {
		t.Fatalf("committed answer dropped the observed claim: %q", committed.Text)
	}
	if footer != nil && footer.Kind == FooterReview {
		t.Fatalf("the turn ended in review: %s — %s", footer.Headline, footer.Detail)
	}
	current, ok := controller.Current()
	if !ok {
		t.Fatal("the TUI turn recorded no durable task")
	}
	if current.Status != task.StatusCompleted {
		t.Fatalf("task status = %s, want COMPLETED; reason %q", current.Status, current.ReviewReason)
	}
	if got := int(requests.Load()); got != len(script) {
		t.Fatalf("provider requests = %d, want %d", got, len(script))
	}
}

// Ensure the fixture intent stays informational, so the test is about the
// answer path rather than routing.
func TestTUIBuildSourceFixtureIsInformational(t *testing.T) {
	if got := workspace.BuildIntentContract("sumarize this project help me").Kind; got != contract.ObjectiveInformational {
		t.Fatalf("intent kind = %s, want informational", got)
	}
}
