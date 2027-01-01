package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// A live browser must be visible without opening a dashboard: one footer fact
// names the session and the command that focuses its window. The human needs
// to know a real browser is running before trusting a rendered claim.
func TestLiveBrowserSessionIsVisibleInStatus(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 120, Height: 30})
	s.Apply(BrowserSessionChanged{Session: BrowserSession{
		Active: true,
		URL:    "http://127.0.0.1:8734/index.html",
		Headed: true,
		PID:    4242,
	}})
	out := stripANSI(renderStatusBar(s, nil, 120))
	if !strings.Contains(out, "BROWSER ● LIVE 127.0.0.1:8734") {
		t.Fatalf("live browser is not visible in the footer:\n%s", out)
	}
	if !strings.Contains(out, "/browser view") {
		t.Fatalf("the footer offers no way to show the window:\n%s", out)
	}
}

// A headless session is still named, but it must not pretend a window exists.
func TestHeadlessBrowserSessionIsLabelled(t *testing.T) {
	s := New()
	s.Apply(TerminalResized{Width: 120, Height: 30})
	s.Apply(BrowserSessionChanged{Session: BrowserSession{Active: true, URL: "http://127.0.0.1:8734/"}})
	out := stripANSI(renderStatusBar(s, nil, 120))
	if !strings.Contains(out, "BROWSER ● LIVE") || !strings.Contains(out, "headless") {
		t.Fatalf("headless session was not labelled truthfully:\n%s", out)
	}
}

// /browser is a presentation action: it focuses the existing window and never
// starts a browser or changes a verdict. A headless session reports the real
// limitation instead of claiming a window was shown.
func TestBrowserCommandFocusesOnlyAHeadedSession(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	focused := false
	p.SetBrowserFocus(func() error {
		focused = true
		return nil
	})

	p.state.Apply(BrowserSessionChanged{Session: BrowserSession{Active: true, URL: "http://127.0.0.1:8734/"}})
	p.browserCommand()
	if focused {
		t.Fatal("a headless session focused a window that does not exist")
	}
	if got := lastNotice(p); !strings.Contains(got, "headless") {
		t.Fatalf("headless /browser notice = %q", got)
	}

	p.state.Apply(BrowserSessionChanged{Session: BrowserSession{Active: true, URL: "http://127.0.0.1:8734/", Headed: true}})
	p.browserCommand()
	if !focused {
		t.Fatal("/browser did not focus the live headed session")
	}
	if got := lastNotice(p); !strings.Contains(got, "browser window focused") {
		t.Fatalf("/browser notice = %q", got)
	}

	p.state.Apply(BrowserSessionChanged{Session: BrowserSession{}})
	p.browserCommand()
	if got := lastNotice(p); !strings.Contains(got, "no live browser session") {
		t.Fatalf("inactive /browser notice = %q", got)
	}
}

// Only explicit live-session stop controls are intercepted. Ordinary prompts
// that mention a browser or a hang must reach the model normally.
func TestLiveBrowserStopRequestNarrowVocabulary(t *testing.T) {
	for _, text := range []string{
		"ok, can you stop browser live",
		"stop browser live",
		"close the live browser",
		"please stop the browser session",
		"close browser_live please",
		"ok, can you stop browser live BROWSER ● LIVE 127.0.0.1:8765",
	} {
		if !liveBrowserStopRequest(text) {
			t.Errorf("liveBrowserStopRequest(%q) = false, want true", text)
		}
	}
	for _, text := range []string{
		"stop the game from hanging",
		"close the browser dialog in the code",
		"explain browser live",
		"stop browser live reload tests",
		"",
	} {
		if liveBrowserStopRequest(text) {
			t.Errorf("liveBrowserStopRequest(%q) = true, want false", text)
		}
	}
}

// Stopping the live browser is host control: it closes the session, clears
// the footer, and ends the local turn without routing to a provider or
// resuming the paused task.
func TestLiveBrowserStopClosesSessionWithoutModelTurn(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	stopped := 0
	p.SetBrowserStop(func() bool {
		stopped++
		return true
	})
	p.state.Apply(BrowserSessionChanged{Session: BrowserSession{Active: true, URL: "http://127.0.0.1:8765/"}})
	p.state.Apply(InputChanged{Text: "ok, can you stop browser live"})

	if cmd := p.submit("ok, can you stop browser live"); cmd != nil {
		t.Fatal("stop control returned a command that could start a provider turn")
	}
	if stopped != 1 {
		t.Fatalf("browserStop calls = %d, want 1", stopped)
	}
	if p.state.Browser.Active {
		t.Fatal("footer still shows a live browser after stop")
	}
	if p.state.Status.Busy {
		t.Fatal("stop control left the UI busy")
	}
	if got := lastNotice(p); !strings.Contains(got, "live browser session stopped") {
		t.Fatalf("stop notice = %q", got)
	}
	if len(p.state.Entries) == 0 || p.state.Input != "" {
		t.Fatalf("stop prompt did not render and clear: entries=%d input=%q", len(p.state.Entries), p.state.Input)
	}
}

// Enter on a typed stop request takes the same local control path before the
// busy queue or workspace prediction can start a model turn.
func TestLiveBrowserStopKeyEntryNeverStartsTurn(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	stopped := 0
	p.SetBrowserStop(func() bool {
		stopped++
		return true
	})
	p.state.Apply(BrowserSessionChanged{Session: BrowserSession{Active: true, URL: "http://127.0.0.1:8765/"}})

	keyPress(p, runes("ok, can you stop browser live"))
	keyPress(p, tea.KeyMsg{Type: tea.KeyEnter})

	if stopped != 1 {
		t.Fatalf("browserStop calls = %d, want 1", stopped)
	}
	if p.state.Browser.Active || p.state.Status.Busy || p.state.Input != "" {
		t.Fatalf("after stop: active=%v busy=%v input=%q", p.state.Browser.Active, p.state.Status.Busy, p.state.Input)
	}
	if len(p.state.Entries) == 0 {
		t.Fatal("stop prompt was not shown in the transcript")
	}
}

// /browser stop is the explicit local form of the same control.
func TestBrowserCommandStopClosesSession(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	active := true
	p.SetBrowserStop(func() bool {
		was := active
		active = false
		return was
	})
	p.state.Apply(BrowserSessionChanged{Session: BrowserSession{Active: true, URL: "http://127.0.0.1:8765/"}})

	p.browserCommand("stop")

	if p.state.Browser.Active {
		t.Fatal("/browser stop left the footer live")
	}
	if got := lastNotice(p); !strings.Contains(got, "live browser session stopped") {
		t.Fatalf("/browser stop notice = %q", got)
	}

	p.state.Apply(BrowserSessionChanged{Session: BrowserSession{}})
	p.browserCommand("stop")
	if got := lastNotice(p); !strings.Contains(got, "no live browser session") {
		t.Fatalf("inactive /browser stop notice = %q", got)
	}
}

// A stop control while a turn is running closes the session without injecting
// a synthetic user turn or resetting the running turn's busy state.
func TestLiveBrowserStopWhileBusyKeepsTurnState(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	stopped := 0
	p.SetBrowserStop(func() bool {
		stopped++
		return true
	})
	p.state.Apply(BrowserSessionChanged{Session: BrowserSession{Active: true, URL: "http://127.0.0.1:8765/"}})
	p.state.Apply(UserSubmitted{Text: "fix it", Seq: 7, At: time.Now()})

	if !p.interceptLiveBrowserStop("stop browser live") {
		t.Fatal("stop control was not intercepted")
	}
	if stopped != 1 {
		t.Fatalf("browserStop calls = %d, want 1", stopped)
	}
	if p.state.Browser.Active {
		t.Fatal("session stayed live while busy")
	}
	if !p.state.Status.Busy {
		t.Fatal("stop control cleared the running turn's busy state")
	}
	if p.state.TurnSeq != 7 {
		t.Fatalf("turn seq = %d, want the running turn 7", p.state.TurnSeq)
	}
}

// A paused mutation task must not claim the stop prompt as an implementation
// refinement and resume the model on it.
func TestLiveBrowserStopDoesNotAttachToPausedTask(t *testing.T) {
	current := TaskResume{
		ID:          "task-1",
		Status:      "PAUSED",
		HasContract: true,
		Contract: contract.IntentContract{
			Objective: "fix it",
			Kind:      contract.ObjectiveMutation,
			Ambiguous: true,
		},
	}
	next := workspace.BuildIntentContract("ok, can you stop browser live")
	if decision, ok := taskTurnDecision(current, "ok, can you stop browser live", "build", next); ok {
		t.Fatalf("stop prompt attached to the paused task as decision %q", decision)
	}
}
