package tui

import (
	"strings"
	"testing"
	"time"
)

// A workspace guard is protection, not failure. The transcript must use the
// guarded state and the protective copy, and it must never borrow the error
// glyph or the error role.
func TestGuardedToolRendersAsProtection(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 100, Height: 24})
	s.Apply(WorkspaceUpdated{Workspace: "ASK", WorkspaceAccent: ModeAccentAsk, HasWorkspace: true})
	s.Apply(UserSubmitted{Text: "cat .gitignore", Seq: 1, At: time.Now()})
	s.Apply(ToolStarted{
		ID: "call-1", Name: "bash", Summary: "cat .gitignore",
		Invocation: "cat .gitignore", At: time.Now(), Seq: 1,
	})
	s.Apply(ToolFinished{
		ID:      "call-1",
		Text:    "policy_guard: workspace=ASK allows read-only inspection only; execution and mutation are held.",
		Summary: guardedToolSummary("ask"),
		Guarded: true,
		At:      time.Now(),
		Seq:     1,
	})
	s.Apply(AssistantDone{Seq: 1})

	var tool *ToolEntry
	for i := range s.Entries {
		if s.Entries[i].Kind == EntryTool && s.Entries[i].Tool != nil {
			tool = s.Entries[i].Tool
		}
	}
	if tool == nil {
		t.Fatal("the guarded call produced no transcript block")
	}
	if tool.Status != ToolGuarded {
		t.Fatalf("status = %s, want %s", tool.Status, ToolGuarded)
	}
	out := stripANSI(Render(s))
	for _, want := range []string{"◈", "guarded · ASK stays read-only (execution held)"} {
		if !strings.Contains(out, want) {
			t.Errorf("guarded frame does not show %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"✗", "failed", "blocked", "denied"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("guarded frame used failure copy %q:\n%s", forbidden, out)
		}
	}
}

// A completion from an older turn must not drain the current turn's queue or
// clear its lock. The turn identity is the monotonic sequence every lifecycle
// event already uses, so a cancelled turn reporting late is inert.
func TestStaleTurnCompletionCannotDrainTheCurrentQueue(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	stale := p.beginTurn()
	seq := p.beginTurn()
	p.state.Apply(UserSubmitted{Text: "current", Seq: seq})
	p.state.Apply(MessageQueued{Text: "queued next"})

	_, cmd := p.Update(turnFinishedMsg{seq: stale})
	if cmd != nil {
		t.Fatal("a stale completion scheduled work for the current turn")
	}
	if got := len(p.state.Queued); got != 1 {
		t.Fatalf("queue length = %d, want the current turn's prompt preserved", got)
	}
}

// A human decline is a decision, not an execution failure, and the transcript
// presents it with the neutral declined state.
func TestDeclinedToolRendersAsDecision(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 100, Height: 24})
	s.Apply(WorkspaceUpdated{Workspace: "BUILD", WorkspaceAccent: ModeAccentBuild, HasWorkspace: true})
	s.Apply(UserSubmitted{Text: "write the file", Seq: 1, At: time.Now()})
	s.Apply(ToolStarted{ID: "call-1", Name: "write", Summary: "write file", Invocation: "write file", At: time.Now(), Seq: 1})
	s.Apply(ToolFinished{
		ID: "call-1", Text: "approval rejected (approval_rejected): the operation was not approved",
		Summary: "declined · approval withheld", Declined: true, At: time.Now(), Seq: 1,
	})
	s.Apply(AssistantDone{Seq: 1})

	var tool *ToolEntry
	for i := range s.Entries {
		if s.Entries[i].Kind == EntryTool && s.Entries[i].Tool != nil {
			tool = s.Entries[i].Tool
		}
	}
	if tool == nil || tool.Status != ToolDeclined {
		t.Fatalf("tool = %+v, want the declined state", tool)
	}
	out := stripANSI(Render(s))
	if !strings.Contains(out, "◇") {
		t.Errorf("declined frame does not show the neutral glyph:\n%s", out)
	}
	if strings.Contains(out, "✗") {
		t.Errorf("declined frame used the failure glyph:\n%s", out)
	}
}
