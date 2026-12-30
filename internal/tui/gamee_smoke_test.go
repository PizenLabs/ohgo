package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/continuity/recovery"
	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// The gamee failure: a weak model repeats an invalid edit anchor until the
// no-progress breaker parks the task in NEEDS_REVIEW with a closed action
// boundary. A bare "continue" must not re-enter that boundary; the refusal
// names /task resume, explicit resume re-arms the tool surface, and the next
// turn can apply the corrected edit and verify it.
func TestGameeAnchorFailuresParkThenExplicitResumeCompletes(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is required to verify the JavaScript gamee fixture")
	}
	root := t.TempDir()
	target := filepath.Join(root, "game.js")
	if err := os.WriteFile(target, []byte("function boot() {\n  const value = 1;\n  console.log(value);\n}\nboot();\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	store, err := recovery.Open(filepath.Join(t.TempDir(), "recovery.db"))
	if err != nil {
		t.Fatalf("recovery.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	scope, err := recovery.NewScope(1, root)
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}

	badEdit := func(id string) ai.AssistantMessage {
		return readinessToolCall(id, "edit", map[string]any{
			"path":       "game.js",
			"old_string": "function missing() {}",
			"new_string": "function present() {}",
		})
	}
	messages := []ai.AssistantMessage{
		badEdit("bad-1"),
		badEdit("bad-2"),
		badEdit("bad-3"),
		badEdit("bad-4"),
		readinessToolCall("fix-1", "edit", map[string]any{
			"path":       "game.js",
			"old_string": "const value = 1;",
			"new_string": "const value = 2;",
		}),
		readinessToolCall("check-1", "bash", map[string]any{
			"command": "node --check game.js",
		}),
		readinessAnswer("Updated game.js to value 2 and verified it with node --check."),
	}
	runtime := newReadinessRuntime(t, root, workspace.Build,
		[]agent.Tool{tools.NewReadTool(root), tools.NewEditTool(root), tools.NewBashTool(root)},
		messages)
	runtime.program.SetRecovery(&storeRecoverer{store: store, root: root})
	runtime.program.sourceSyntax = tools.CheckSourceSyntax
	runtime.program.session = sessionForTest(1)

	runtime.turn("Fix the gamee game loop in game.js and verify it with node --check.")
	parked := runtime.currentTask()
	t.Logf("after first turn: status=%s reason=%q conclusion=%+v requests=%d", parked.Status, parked.ReviewReason, parked.Conclusion, *runtime.index)
	if parked.Status != task.StatusNeedsReview {
		t.Fatalf("task status = %s, want NEEDS_REVIEW: %s", parked.Status, parked.ReviewReason)
	}
	if !deadlockedBoundary(runtimeResume(parked)) {
		t.Fatalf("anchor-failure review was not classified as a closed boundary: conclusion=%+v", parked.Conclusion)
	}
	snapshots, err := store.MutationSnapshots(scope, 10)
	if err != nil || len(snapshots) == 0 {
		t.Fatalf("anchor failures produced no mutation snapshot: %+v (err=%v)", snapshots, err)
	}
	requestsBeforeContinue := *runtime.index

	// A bare continue must not re-enter the closed boundary. It reports the
	// explicit action instead of burning another request on the same closure.
	runtime.turn("continue")
	if *runtime.index != requestsBeforeContinue {
		t.Fatalf("continue reached the model %d time(s) at a closed boundary", *runtime.index-requestsBeforeContinue)
	}
	if !strings.Contains(noticeText(runtime.program), "/task resume "+shortTaskID(parked.ID)) {
		t.Fatalf("continue refusal did not name /task resume:\n%s", noticeText(runtime.program))
	}

	// Explicit /task resume clears the boundary and re-arms the surface.
	Command{Name: "task", Args: []string{"resume", parked.ID}}.runOn(runtime.program)
	runtime.turn("continue")
	completed := runtime.currentTask()
	if completed.ID != parked.ID {
		t.Fatalf("resume replaced the task: %q -> %q", parked.ID, completed.ID)
	}
	if completed.Status != task.StatusCompleted {
		t.Fatalf("task after explicit resume = %s (%s), want COMPLETED", completed.Status, completed.ReviewReason)
	}
	if completed.ObjectiveState() != task.ObjectiveProven {
		t.Fatalf("objective state = %s, want PROVEN", completed.ObjectiveState())
	}
	data, err := os.ReadFile(target)
	if err != nil || !strings.Contains(string(data), "const value = 2;") {
		t.Fatalf("game.js = %q (err=%v), want the corrected edit", data, err)
	}
}
