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

// buildSourceWorkspace is the #2705 shape: a documented deployment detail
// (404.html) whose implementation lives in authored build tooling under
// build/, plus enough source for a broad repository survey.
func buildSourceWorkspace(t *testing.T) string {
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
			"// built index.html there lets the client router handle the path instead of\n" +
			"// showing GitHub's default 404 page.\n" +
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

// toolBatch builds one assistant message with several tool calls.
func toolBatch(calls ...ai.ContentBlock) ai.AssistantMessage {
	return ai.AssistantMessage{Content: calls, StopReason: ai.StopToolUse}
}

// TestSummaryPublishesAfterBuildSourceObservation reproduces test #2705 end to
// end: an informational summary reads the README, declares the documented
// 404.html behavior, is refused because no source observation exists, greps
// the authored build plugin that implements it, re-declares the same claim,
// and must publish the answer. Before the path classifier treated authored
// build tooling as implementation, the evidence state never changed, the plan
// stayed refused, and the answer was withheld.
func TestSummaryPublishesAfterBuildSourceObservation(t *testing.T) {
	root := buildSourceWorkspace(t)
	prompt := "sumarize this project help me"
	intent := workspace.BuildIntentContract(prompt)
	if intent.Kind != contract.ObjectiveInformational {
		t.Fatalf("intent kind = %s, want informational", intent.Kind)
	}
	facts := cognition.ProbeFacts(root)
	shape := cognition.BuildShape(intent, cognition.ShapeParams{Authority: "ask", Facts: facts})
	projector := cognition.NewProjector(shape, cognition.NewEvidenceState(), facts)

	var (
		requests   atomic.Int64
		lastReport agent.ProjectionReport
		haveReport bool
	)
	script := []ai.AssistantMessage{
		// Survey: documentation plus the entry point and one module. The
		// build plugin is deliberately not read yet.
		toolBatch(
			toolCall("read-readme", "read", map[string]any{"path": "README.md"}),
			toolCall("read-main", "read", map[string]any{"path": "src/main.tsx"}),
			toolCall("read-app", "read", map[string]any{"path": "src/App.tsx"}),
		),
		// Answer boundary: the documented claim has no source observation.
		answerPlanCall("plan-documented", "The build copies index.html to 404.html."),
		// The refusal reopens the evidence surface. Grep is the exact repair.
		toolBatch(toolCall("grep-404", "grep", map[string]any{"pattern": "404", "path": "build/githubPagesPlugin.ts"})),
		// Same claim, now backed by an observed source line.
		answerPlanCall("plan-observed", "The build copies index.html to 404.html."),
		textAnswer("Here's a summary based on what I read (I only inspected sources and docs in this session). " +
			"The project is a static React blog. The build copies index.html to 404.html so GitHub Pages serves " +
			"the app shell for paths it cannot resolve."),
	}
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			index := int(requests.Add(1)) - 1
			if index >= len(script) {
				t.Fatalf("provider request %d exceeded the scripted %d requests", index+1, len(script))
			}
			return ai.NewCompletedStream(script[index]), nil
		},
		Tools: []agent.Tool{
			exectools.NewReadTool(root),
			exectools.NewGrepTool(root),
			exectools.NewPrepareAnswerTool(),
		},
		Project:                   projector.Project,
		Authorize:                 allowRead{},
		MaxTurns:                  8,
		AnswerRequest:             "Write the final answer from the evidence already observed.",
		AnswerPlanRequest:         "Call prepare_answer before writing the answer.",
		AnswerPlanEvidenceRequest: "Gather the missing observation.",
		OnProjection: func(report agent.ProjectionReport) {
			lastReport = report
			haveReport = true
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	provenanceOf := func() agent.EvidenceProvenance {
		if !haveReport {
			return agent.EvidenceProvenance{}
		}
		return lastReport.Provenance
	}
	limitsOf := func() agent.GroundingLimits {
		if !haveReport {
			return agent.GroundingLimits{}
		}
		return agent.LimitsFromReport(lastReport)
	}
	loop.SetInformationalReviews(intent, provenanceOf, limitsOf)
	loop.SetEvidenceGap(func() string {
		if !haveReport {
			return ""
		}
		return lastReport.EvidenceReview()
	})
	loop.SetAnswerFinalizer(func(turns []agent.Turn, answer, gap string) agent.FinalizedAnswer {
		return agent.FinalizeAnswerWithLimits(intent, turns, answer, provenanceOf(), gap, limitsOf())
	})
	defer loop.ClearInformationalReviews()
	defer loop.SetEvidenceGap(nil)
	defer loop.SetAnswerFinalizer(nil)

	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: prompt}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	first := outcomeByCallID(turns, "plan-documented")
	if first == nil || !first.Result.IsError {
		t.Fatalf("the documented 404 claim was not refused before source evidence: %+v", first)
	}
	if !strings.Contains(first.Result.Text, "404") ||
		!strings.Contains(first.Result.Text, "documentation-only") {
		t.Fatalf("first refusal does not name the documentation-only claim:\n%s", first.Result.Text)
	}

	second := outcomeByCallID(turns, "plan-observed")
	if second == nil {
		t.Fatalf("the plan was not re-audited after the grep: %d turns", len(turns))
	}
	if second.Result.IsError {
		t.Fatalf("the plan kept the stale refusal after the source observation:\n%s", second.Result.Text)
	}
	if result, ok := second.Result.Details.(agent.AnswerPlanResult); !ok || !result.Accepted {
		t.Fatalf("second plan result = %#v, want accepted", second.Result.Details)
	}

	last := turns[len(turns)-1]
	if last.Answer != agent.AnswerCommitted {
		t.Fatalf("final answer = %s, want committed; review %q", last.Answer, last.AnswerReview)
	}
	if !strings.Contains(last.Assistant.Text(), "404.html") {
		t.Fatalf("final answer dropped the observed claim: %q", last.Assistant.Text())
	}

	completion := agent.EvaluateTaskCompletion(agent.CompletionInput{
		Turns:          turns,
		Contract:       intent,
		Root:           root,
		EvidenceReview: lastReport.EvidenceReview(),
		Provenance:     provenanceOf(),
	})
	if !completion.Complete() {
		t.Fatalf("completion = %s: %s", completion.State, completion.Reason)
	}
	if got := int(requests.Load()); got != len(script) {
		t.Fatalf("provider requests = %d, want %d (one per scripted step)", got, len(script))
	}
}
