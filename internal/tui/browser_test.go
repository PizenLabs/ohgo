package tui

import (
	"strings"
	"testing"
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
