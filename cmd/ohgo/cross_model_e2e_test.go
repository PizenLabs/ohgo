package main

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/recovery"
	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/PizenLabs/ohgo/internal/tui"
)

// motionFixture writes a fresh miniature of the recorded web-test6 site: one
// accent variable and one animated title. Each subtest gets its own copy, so a
// mutation from one path cannot leak into the other.
func motionFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	html := `<!doctype html><html><head><link rel="stylesheet" href="styles.css"></head>
<body><h1 class="hero-title">Mason</h1></body></html>`
	css := `:root { --accent: #c9f75b; }
.hero-title { color: var(--accent); animation: sheen 3s ease-in-out infinite; }
@keyframes sheen {
  0%, 100% { transform: translateX(0); }
  50% { transform: translateX(8px); }
}
`
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "styles.css"), []byte(css), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// scriptedMessages serves one assistant message per request.
func scriptedMessages(messages ...ai.AssistantMessage) ai.StreamFn {
	var mu sync.Mutex
	index := 0
	return func(context.Context, ai.Request) (*ai.Stream, error) {
		mu.Lock()
		defer mu.Unlock()
		if index >= len(messages) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
				StopReason: ai.StopEndTurn,
			}), nil
		}
		message := messages[index]
		index++
		return ai.NewCompletedStream(message), nil
	}
}

func toolCallTurn(id, name string, args map[string]any) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.ToolCall{ID: id, Name: name, Arguments: args}},
		StopReason: ai.StopToolUse,
	}
}

func answerMessage(text string) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
		StopReason: ai.StopEndTurn,
	}
}

// runCrossModelPath executes one mutation mechanism through the real tools,
// the real recovery journal, the real verification tool, and the real answer
// finalizer. The model is scripted: this test isolates the runtime's
// model-independent guarantees, not a model's quality.
func runCrossModelPath(t *testing.T, mutation ai.AssistantMessage) ([]agent.Turn, agent.Proof, task.Task) {
	t.Helper()
	return runCrossModelPathAt(t, motionFixture(t), ".hero-title", mutation)
}

// runCrossModelPathAt executes one mutation mechanism against a prepared
// workspace. motionSelector names the animated element the browser check
// samples, so the recorded site and the miniature fixture share one harness.
func runCrossModelPathAt(t *testing.T, root, motionSelector string, mutation ai.AssistantMessage) ([]agent.Turn, agent.Proof, task.Task) {
	t.Helper()
	server := httptest.NewServer(http.FileServer(http.Dir(root)))
	defer server.Close()

	store, err := recovery.Open(filepath.Join(t.TempDir(), "recovery.db"))
	if err != nil {
		t.Fatalf("recovery.Open: %v", err)
	}
	defer func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Errorf("close recovery store: %v", closeErr)
		}
	}()
	scope, err := recovery.NewScope(1, root)
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	journal, err := store.Controller(scope)
	if err != nil {
		t.Fatalf("Controller: %v", err)
	}

	intent := contract.IntentContract{
		Objective:           "Change the main color to yellow and add some smooth motion effects.",
		Kind:                contract.ObjectiveMutation,
		BehavioralObjective: true,
		Verification:        []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}
	opts := options{root: root, settings: config.Default(), autoApprove: true}
	opts.setAuthority(workspace.Build)
	gate := opts.newSecurityGate(nil)
	loop, err := agent.New(agent.Config{
		Model: catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: scriptedMessages(
			mutation,
			toolCallTurn("verify-call", "verify", map[string]any{
				"checks": []any{map[string]any{
					"kind":   "browser",
					"url":    server.URL,
					"motion": map[string]any{"selector": motionSelector},
				}},
			}),
			// The implementation fact is true; the timing claim is not. This is
			// the session #1673 answer the publication gate must refuse.
			answerMessage("The accent is yellow and the motion is now smoother and faster."),
		),
		Tools:     []agent.Tool{tools.NewBashTool(root), tools.NewEditTool(root), tools.NewVerifyTool(root)},
		Authorize: gate,
		Grounding: &contract.IntentGrounding{
			Objective:      intent.Objective,
			Action:         contract.GroundingMutate,
			MutationIntent: true,
			Confidence:     contract.GroundingConfidenceHigh,
		},
		MaxTurns: 10,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	loop.SetJournal(journal)
	defer loop.SetJournal(nil)
	loop.SetAnswerFinalizer(func(turns []agent.Turn, answer, gap string) agent.FinalizedAnswer {
		return agent.FinalizeAnswer(intent, turns, answer, agent.EvidenceProvenance{}, gap)
	})
	defer loop.SetAnswerFinalizer(nil)

	turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: intent.Objective}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Observation: the runtime attributed the change to the call that made it,
	// whatever writer the model chose.
	mutationOutcome, ok := outcomeFor(turns, mutation.Content)
	if !ok {
		t.Fatalf("mutation outcome not found in %d turns", len(turns))
	}
	path, _, diff := tui.MutationMetadata(mutationOutcome.Result.Details)
	if !mutationOutcome.Result.Mutates || (len(mutationOutcome.Result.AffectedPaths) == 0 && path == "") {
		t.Fatalf("mutation was not observed: %+v", mutationOutcome.Result)
	}
	if strings.TrimSpace(diff) == "" {
		t.Fatalf("observed mutation carries no diff: %+v", mutationOutcome.Result.Details)
	}
	// Verification: the motion check is real evidence, not prose.
	verifyOutcome, ok := outcomeForTool(turns, "verify")
	if !ok {
		t.Fatalf("verify outcome not found in %d turns", len(turns))
	}
	// The browser probe is optional. A host can carry a browser binary it
	// still cannot launch (a container without the namespaces Chrome's zygote
	// needs), and the tool reports that as an absent capability, not a failed
	// assertion. This scenario needs real geometry, so it skips there instead
	// of pinning the environment's inability; a genuine assertion failure has
	// a different class and still fails below.
	if !verifyOutcome.Result.Verifies && verifyOutcome.Result.FailureClass == agent.ToolFailureInsufficient {
		reason := strings.SplitN(strings.TrimSpace(verifyOutcome.Result.Text), "\n", 2)[0]
		t.Skipf("browser motion check unavailable on this host: %s", reason)
	}
	if !verifyOutcome.Result.Verifies || verifyOutcome.Result.Verification == nil {
		t.Fatalf("verify outcome = %+v, want a successful motion check", verifyOutcome.Result)
	}
	if verifyOutcome.Result.Verification.Class != agent.VerificationMotion {
		t.Fatalf("verification class = %s, want MOTION", verifyOutcome.Result.Verification.Class)
	}
	// Answer: the overclaim was refused.
	last := turns[len(turns)-1]
	if last.Answer != agent.AnswerRejected {
		t.Fatalf("final answer disposition = %s, want REJECTED", last.Answer)
	}

	classified := agent.ClassifyRunOutcome(nil, agent.CompletionInput{Turns: turns, Contract: intent}, false)
	if classified.Verdict != agent.RunNeedsReview {
		t.Fatalf("verdict = %s, want NEEDS_REVIEW; reason=%q", classified.Verdict, classified.Reason)
	}
	if !classified.Proof.Implemented || !classified.Proof.BehaviorVerified ||
		classified.Proof.Tier != agent.ProofBehaviorVerified {
		t.Fatalf("proof = %+v, want implemented and behavior-verified work", classified.Proof)
	}
	if classified.Proof.Answer != agent.AnswerRejected {
		t.Fatalf("proof answer = %s, want REJECTED", classified.Proof.Answer)
	}

	controller := task.NewController(task.NewStore(t.TempDir()), nil)
	if _, err := controller.Begin(intent, nil); err != nil {
		t.Fatalf("task Begin: %v", err)
	}
	review, err := controller.ReviewWithProof(classified.Reason, classified.Proof)
	if err != nil {
		t.Fatalf("ReviewWithProof: %v", err)
	}
	if review.Status != task.StatusNeedsReview {
		t.Fatalf("task status = %s, want NEEDS_REVIEW", review.Status)
	}
	if summary := review.ReviewWorkSummary(); !strings.Contains(summary, "verified work") {
		t.Fatalf("work summary = %q, want verified work", summary)
	}
	return turns, classified.Proof, review
}

func outcomeFor(turns []agent.Turn, content []ai.ContentBlock) (agent.ToolOutcome, bool) {
	for _, block := range content {
		call, ok := block.(ai.ToolCall)
		if !ok {
			continue
		}
		for _, turn := range turns {
			for _, outcome := range turn.Results {
				if outcome.CallID == call.ID {
					return outcome, true
				}
			}
		}
	}
	return agent.ToolOutcome{}, false
}

func outcomeForTool(turns []agent.Turn, name string) (agent.ToolOutcome, bool) {
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.ToolName == name {
				return outcome, true
			}
		}
	}
	return agent.ToolOutcome{}, false
}

// Both model strategies must reach the same truthful state: the work is
// implemented and behaviorally verified, the answer is refused, and the task
// is a review that names the verified work instead of reporting it unchecked.
func TestCrossModelPathsReachTheSameTruthfulState(t *testing.T) {
	opaque := toolCallTurn("opaque-call", "bash", map[string]any{
		"command": `python3 - <<'PY'
from pathlib import Path
p = Path("styles.css")
s = p.read_text()
s = s.replace("#c9f75b", "#ffd633")
p.write_text(s)
PY
`,
	})
	native := toolCallTurn("native-call", "edit", map[string]any{
		"path":       "styles.css",
		"old_string": "#c9f75b",
		"new_string": "#ffd633",
	})

	_, opaqueProof, opaqueReview := runCrossModelPath(t, opaque)
	_, nativeProof, nativeReview := runCrossModelPath(t, native)

	if opaqueProof.Answer != nativeProof.Answer || opaqueProof.Tier != nativeProof.Tier {
		t.Fatalf("proofs differ by mechanism: opaque=%+v native=%+v", opaqueProof, nativeProof)
	}
	if opaqueReview.Status != nativeReview.Status ||
		opaqueReview.ReviewWorkSummary() != nativeReview.ReviewWorkSummary() {
		t.Fatalf("reviews differ by mechanism: opaque=%q native=%q",
			opaqueReview.ReviewWorkSummary(), nativeReview.ReviewWorkSummary())
	}
	if !strings.Contains(opaqueReview.ReviewWorkSummary(), "verified work") {
		t.Fatalf("opaque work summary = %q, want verified work", opaqueReview.ReviewWorkSummary())
	}
}

// Execution capability is not mutation authority. ASK cannot execute at all;
// FUZZ may execute, but an opaque interpreter runs behind the read-only
// sandbox, and a native writer is denied at admission. The model's writer
// choice cannot widen either boundary.
func TestOpaqueInterpreterCannotMutateOutsideBuild(t *testing.T) {
	python := toolCallTurn("opaque-call", "bash", map[string]any{
		"command": `python3 - <<'PY'
from pathlib import Path
Path("styles.css").write_text("body { color: #ffd633; }\n")
PY
`,
	})
	edit := toolCallTurn("native-call", "edit", map[string]any{
		"path":       "styles.css",
		"old_string": "#c9f75b",
		"new_string": "#ffd633",
	})

	cases := []struct {
		authority workspace.Workspace
		mutation  ai.AssistantMessage
		mayRun    bool
	}{
		{workspace.Ask, python, false},
		{workspace.Ask, edit, false},
		{workspace.Fuzz, python, true},
		{workspace.Fuzz, edit, false},
	}
	for _, tc := range cases {
		t.Run(tc.authority.String()+"/"+tc.mutation.Content[0].(ai.ToolCall).Name, func(t *testing.T) {
			root := motionFixture(t)
			opts := options{root: root, settings: config.Default(), autoApprove: true}
			opts.setAuthority(tc.authority)
			gate := opts.newSecurityGate(nil)
			loop, err := agent.New(agent.Config{
				Model:     catalog.MustResolve("anthropic/claude-sonnet-4-5"),
				Stream:    scriptedMessages(tc.mutation, answerMessage("done")),
				Tools:     []agent.Tool{tools.NewBashTool(root), tools.NewEditTool(root)},
				Admit:     opts.admit(),
				Authorize: gate,
				MaxTurns:  4,
			})
			if err != nil {
				t.Fatalf("agent.New: %v", err)
			}
			turns, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "change the palette"}})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			body, err := os.ReadFile(filepath.Join(root, "styles.css"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(body), "#ffd633") {
				t.Fatalf("authority %s allowed a %s mutation:\n%s", tc.authority, tc.mutation.Content[0].(ai.ToolCall).Name, body)
			}
			outcome, ok := outcomeFor(turns, tc.mutation.Content)
			if !ok {
				t.Fatalf("no outcome recorded: %+v", turns)
			}
			if outcome.Result.Mutates {
				t.Fatalf("authority %s reported a mutation: %+v", tc.authority, outcome.Result)
			}
			if !tc.mayRun && outcome.Result.Executes {
				t.Fatalf("authority %s executed a denied call: %+v", tc.authority, outcome.Result)
			}
		})
	}
}

// recordedSite extracts the recorded project's HEAD into a fresh directory. It
// is deliberately independent of the project's working tree, which the recorded
// sessions already modified.
func recordedSite(t *testing.T, repo string) string {
	t.Helper()
	command := exec.Command("git", "-C", repo, "archive", "HEAD")
	archive, err := command.Output()
	if err != nil {
		t.Fatalf("git archive HEAD: %v", err)
	}
	root := t.TempDir()
	reader := tar.NewReader(bytes.NewReader(archive))
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read archive: %v", err)
		}
		target := filepath.Join(root, filepath.Clean(header.Name))
		if !strings.HasPrefix(target, root+string(filepath.Separator)) && target != root {
			t.Fatalf("archive entry escapes the workspace: %q", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
		case tar.TypeReg:
			body, err := io.ReadAll(reader)
			if err != nil {
				t.Fatalf("read %q: %v", header.Name, err)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, body, 0o644); err != nil {
				t.Fatalf("write %q: %v", header.Name, err)
			}
		}
	}
	return root
}

// TestRecordedSiteFreshE2E runs both recorded mutation strategies against a
// fresh HEAD copy of the actual web-test6 project. It is opt-in because it
// depends on an external checkout; the deterministic fixture test above stays
// in the regular suite. Run it with:
//
//	OHGO_E2E_SITE=/path/to/test/web-test6 go test ./cmd/ohgo -run TestRecordedSiteFreshE2E
func TestRecordedSiteFreshE2E(t *testing.T) {
	site := strings.TrimSpace(os.Getenv("OHGO_E2E_SITE"))
	if site == "" {
		t.Skip("set OHGO_E2E_SITE to a web-test6 checkout to run the recorded-site E2E")
	}
	opaque := toolCallTurn("opaque-call", "bash", map[string]any{
		"command": `python3 - <<'PY'
from pathlib import Path
for name in ("styles.css", "script.js", "favicon.svg"):
    p = Path(name)
    p.write_text(p.read_text().replace("#c9f75b", "#ffd633"))
PY
`,
	})
	native := toolCallTurn("native-call", "edit", map[string]any{
		"path":       "styles.css",
		"old_string": "--accent: #c9f75b;",
		"new_string": "--accent: #ffd633;",
	})
	_, opaqueProof, opaqueReview := runCrossModelPathAt(t, recordedSite(t, site), ".code-card", opaque)
	_, nativeProof, nativeReview := runCrossModelPathAt(t, recordedSite(t, site), ".code-card", native)
	if opaqueProof.Answer != nativeProof.Answer || opaqueProof.Tier != nativeProof.Tier {
		t.Fatalf("proofs differ by mechanism on the recorded site: opaque=%+v native=%+v", opaqueProof, nativeProof)
	}
	if opaqueReview.ReviewWorkSummary() != nativeReview.ReviewWorkSummary() {
		t.Fatalf("reviews differ by mechanism on the recorded site: opaque=%q native=%q",
			opaqueReview.ReviewWorkSummary(), nativeReview.ReviewWorkSummary())
	}
	if !strings.Contains(opaqueReview.ReviewWorkSummary(), "verified work") {
		t.Fatalf("recorded site work summary = %q, want verified work", opaqueReview.ReviewWorkSummary())
	}
}
