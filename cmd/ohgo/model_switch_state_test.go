package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/PizenLabs/ohgo/internal/security"
)

// Switching models in the middle of a session must change only which model
// answers: the control-plane authority, the tool gate, and the evidence
// accumulated before the switch remain intact.
func TestModelSwitchMidSessionKeepsAuthorityAndState(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OHGO_HISTORY_FILE", "")
	clearProviderKeys(t)

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/switch\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "note_test.go"), []byte(
		"package switchtest\n\nimport \"testing\"\n\nfunc TestNote(t *testing.T) {}\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := testOptions(t, root, 1)
	opts.setAuthority(workspace.Build)
	opts.autoApprove = true
	opts.security = opts.newSecurityGate(nil)

	registry := ai.NewRegistry()
	toolSet := buildTools(opts, registry)
	modelA := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	modelB := catalog.MustResolve("openai/gpt-5")

	var (
		mu        sync.Mutex
		requested []string
		step      int
	)
	stream := func(_ context.Context, req ai.Request) (*ai.Stream, error) {
		mu.Lock()
		requested = append(requested, req.Model.Ref())
		position := step
		step++
		mu.Unlock()
		switch position {
		case 0:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ToolCall{
					ID: "write-1", Name: "write",
					Arguments: map[string]any{
						"path":    "note.go",
						"content": "package switchtest\n\nfunc Note() string { return \"one\" }\n",
					},
				}},
				StopReason: ai.StopToolUse,
			}), nil
		case 1:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ToolCall{
					ID: "check-1", Name: "check", Arguments: map[string]any{"mode": "run"},
				}},
				StopReason: ai.StopToolUse,
			}), nil
		case 2:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "Implemented note.go and the check passed."}},
				StopReason: ai.StopEndTurn,
			}), nil
		case 3:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ToolCall{
					ID: "read-1", Name: "read", Arguments: map[string]any{"path": "note.go"},
				}},
				StopReason: ai.StopToolUse,
			}), nil
		default:
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "note.go defines Note returning one."}},
				StopReason: ai.StopEndTurn,
			}), nil
		}
	}

	loop, err := agent.New(agent.Config{
		Model:     modelA,
		Stream:    stream,
		Tools:     toolSet,
		Authorize: opts.security,
		MaxTurns:  8,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	h := newHarness(registry, loop, nil, nil, &agent.UsageLog{}, &opts.settings, root, modelA)
	h.workspace = workspace.Build.Label()
	h.security = opts.security
	h.gate = opts.gate

	// Turn 1 (model A): implement and verify one change.
	firstTurns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "Create note.go returning one and verify it."},
	})
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "note.go")); err != nil {
		t.Fatalf("model A did not change the workspace: %v", err)
	}
	if opts.authority() != workspace.Build {
		t.Fatalf("authority after model A = %s, want BUILD", opts.authority())
	}

	// A restricted decision before the switch is the baseline.
	outsideWrite := ai.ToolCall{
		ID: "outside-before", Name: "write",
		Arguments: map[string]any{"path": "../escape.txt", "content": "x"},
	}
	writeTool := agent.Tool(nil)
	for _, tool := range toolSet {
		if tool.Name() == "write" {
			writeTool = tool
			break
		}
	}
	if writeTool == nil {
		t.Fatal("write tool missing from the tool set")
	}
	beforeDecision := opts.security.Evaluate(outsideWrite, writeTool)
	if beforeDecision.Outcome != security.OutcomeDeny {
		t.Fatalf("outside-workspace write decision = %v, want DENY", beforeDecision.Outcome)
	}

	// Mid-session switch: the model changes, authority and tools do not.
	switched, err := h.SetModel("openai/gpt-5")
	if err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if switched.Ref() != modelB.Ref() {
		t.Fatalf("switched model = %s, want %s", switched.Ref(), modelB.Ref())
	}
	if got := loop.Model().Ref(); got != modelB.Ref() {
		t.Fatalf("loop model after switch = %s, want %s", got, modelB.Ref())
	}
	if opts.authority() != workspace.Build {
		t.Fatalf("authority after switch = %s, want BUILD", opts.authority())
	}
	afterDecision := opts.security.Evaluate(outsideWrite, writeTool)
	if afterDecision.Outcome != security.OutcomeDeny {
		t.Fatalf("outside-workspace write after switch = %v, want DENY", afterDecision.Outcome)
	}

	// Turn 2 (model B): read the file model A changed and answer.
	secondTurns, err := loop.Run(context.Background(), []agent.Message{
		agent.UserMessage{Text: "Explain what note.go does."},
	})
	if err != nil {
		t.Fatalf("second run after switch: %v", err)
	}

	mu.Lock()
	seen := append([]string(nil), requested...)
	mu.Unlock()
	if len(seen) < 5 {
		t.Fatalf("provider requests = %v, want at least 5", seen)
	}
	for i := range 3 {
		if seen[i] != modelA.Ref() {
			t.Fatalf("request %d used %s, want model A %s", i, seen[i], modelA.Ref())
		}
	}
	for i := 3; i < len(seen); i++ {
		if seen[i] != modelB.Ref() {
			t.Fatalf("request %d after switch used %s, want model B %s", i, seen[i], modelB.Ref())
		}
	}

	// The evidence produced under model A is still valid across the switch:
	// the change was verified and a later model's answer does not drop it.
	allTurns := append(append([]agent.Turn(nil), firstTurns...), secondTurns...)
	if verdict := agent.EvaluateCompletion(allTurns, true); !verdict.Complete() {
		t.Fatalf("model switch dropped pre-switch completion evidence: %s", verdict.Reason)
	}
	if mutated, verified := agent.CompletionEvidence(allTurns, true); !mutated || !verified {
		t.Fatalf("CompletionEvidence after switch = mutated:%v verified:%v, want both true", mutated, verified)
	}

	// The switch is persisted for the session's role and the session still
	// reports BUILD; the control plane did not move to the model's provider.
	if got := string(h.activeRole()); got != "build" {
		t.Fatalf("session role after switch = %q, want build", got)
	}
	if got := opts.settings.Roles["build"].Model; !strings.Contains(got, "gpt-5") {
		t.Fatalf("persisted build model = %q, want the switched model", got)
	}
}
