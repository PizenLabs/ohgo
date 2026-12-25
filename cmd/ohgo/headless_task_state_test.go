package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// The plain/one-shot path records the same durable task state machine the TUI
// uses: task identity, completion proof, and review state persist under .ohgo
// instead of evaporating after each prompt.
func TestHeadlessTurnUsesCanonicalTaskState(t *testing.T) {
	t.Run("informational completion", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("Nimbus Notes is an offline notebook.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		stream := scriptedCompletionStream(
			ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ToolCall{
					ID: "read-1", Name: "read", Arguments: map[string]any{"path": "README.md"},
				}},
				StopReason: ai.StopToolUse,
			},
			stopMessage(),
		)
		opts := options{root: root, settings: config.Default(), autoApprove: true}
		opts.setAuthority(workspace.Build)
		loop, err := agent.New(agent.Config{
			Model:     catalog.MustResolve("anthropic/claude-sonnet-4-5"),
			Stream:    stream,
			Tools:     []agent.Tool{tools.NewReadTool(root)},
			Authorize: opts.newSecurityGate(nil),
			MaxTurns:  10,
		})
		if err != nil {
			t.Fatalf("agent.New: %v", err)
		}
		host := newHeadlessTaskHost(root, loop.Tools(), func() workspace.Workspace { return workspace.Build })
		var out bytes.Buffer
		outcome, _ := runHeadlessTurnWithTask(context.Background(), loop, root, &out,
			"What does README.md say?", nil, "build", host)
		if outcome.State != runCompleted {
			t.Fatalf("outcome = %s (%s), want COMPLETED", outcome.State, outcome.Reason)
		}
		snap, err := task.NewStore(root).Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !snap.Found {
			t.Fatal("headless turn recorded no durable task")
		}
		if snap.Task.Status != task.StatusCompleted {
			t.Fatalf("task status = %s (%s), want COMPLETED", snap.Task.Status, snap.Task.ReviewReason)
		}
		if snap.Task.Objective != "What does README.md say?" {
			t.Fatalf("task objective = %q", snap.Task.Objective)
		}
		if snap.Task.Completion == nil || !snap.Task.Completion.Answered {
			t.Fatalf("completion proof = %+v, want Answered proof", snap.Task.Completion)
		}
		for _, name := range []string{task.TaskFileName, task.ProgressFileName} {
			if _, err := os.Stat(filepath.Join(root, ".ohgo", name)); err != nil {
				t.Fatalf("durable task file %s missing: %v", name, err)
			}
		}
	})

	t.Run("unobserved mutation review", func(t *testing.T) {
		root := t.TempDir()
		loop := headlessLoop(t, root, scriptedCompletionStream(stopMessage()))
		host := newHeadlessTaskHost(root, loop.Tools(), func() workspace.Workspace { return workspace.Build })
		var out bytes.Buffer
		outcome, _ := runHeadlessTurnWithTask(context.Background(), loop, root, &out,
			"Update README.md to describe the project.", nil, "build", host)
		if outcome.State != runNeedsReview {
			t.Fatalf("outcome = %s (%s), want NEEDS_REVIEW", outcome.State, outcome.Reason)
		}
		snap, err := task.NewStore(root).Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !snap.Found || snap.Task.Status != task.StatusNeedsReview {
			t.Fatalf("task = %+v, want durable NEEDS_REVIEW", snap.Task)
		}
		if snap.Task.ReviewReason == "" {
			t.Fatal("review task lost its evidence reason")
		}
	})
}

// The reported false completion: a request to call tx commit was answered with
// prose that admitted the commit was not observed. The headless path must
// record NEEDS_REVIEW, not COMPLETED, and leave the durable task reviewable.
func TestActionDirectiveWithoutObservedExecutionNeedsReview(t *testing.T) {
	root := t.TempDir()
	loop := headlessLoop(t, root, scriptedCompletionStream(stopMessage()))
	host := newHeadlessTaskHost(root, loop.Tools(), func() workspace.Workspace { return workspace.Build })
	var out bytes.Buffer
	outcome, _ := runHeadlessTurnWithTask(context.Background(), loop, root, &out,
		"Call the tx commit subcommand for the staged README transaction tx-1 and report the exact result. Do not retry and do not abort.",
		nil, "build", host)
	if outcome.State != runNeedsReview {
		t.Fatalf("outcome = %s (%s), want NEEDS_REVIEW without an observed execution", outcome.State, outcome.Reason)
	}
	if !strings.Contains(outcome.Reason, "execution") {
		t.Fatalf("reason = %q, want the missing execution named", outcome.Reason)
	}
	snap, err := task.NewStore(root).Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !snap.Found || snap.Task.Status != task.StatusNeedsReview {
		t.Fatalf("task = %+v, want durable NEEDS_REVIEW", snap.Task)
	}
}
