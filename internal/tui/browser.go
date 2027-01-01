package tui

import (
	"regexp"
	"strings"
	"time"
)

// Live browser presentation.
//
// The TUI owns exactly one fact about the browser: whether a session is live,
// where it points, and whether a real window exists. The capability owns the
// process; the control plane owns authority, evidence, and completion. Nothing
// in this file can start a browser, grant approval, or change a verdict.

// PublishBrowserSession records the host-published session state for chrome
// and the /browser action. Safe from a tool goroutine: it sends an event
// rather than touching State.
func (p *Program) PublishBrowserSession(session BrowserSession) {
	if p == nil {
		return
	}
	p.publish(BrowserSessionChanged{Session: session})
}

// SetBrowserFocus installs the human-invoked focus action behind /browser.
func (p *Program) SetBrowserFocus(focus func() error) {
	if p == nil {
		return
	}
	p.browserFocus = focus
}

// SetBrowserStop installs the local control that closes the live browser
// session. The callback reports whether a session was active; nil means the
// capability is not present in this host.
func (p *Program) SetBrowserStop(stop func() bool) {
	if p == nil {
		return
	}
	p.browserStop = stop
}

// liveBrowserStopRequest reports whether a prompt asks to stop the live browser
// session rather than asking the model for work. It is intentionally narrow:
// the capability name plus an explicit stop/close control verb, with optional
// courtesy and a trailing copied footer. A sentence about the page stopping a
// script ("stop the browser from hanging") is not a session control.
var liveBrowserStopRequestPattern = regexp.MustCompile(`(?i)^\s*` +
	`(?:(?:ok(?:ay)?|alright|now|please)[\s,]+)*` +
	`(?:(?:can|could|would|will)\s+you\s+(?:please\s+)?)?` +
	`(?:please\s+)?` +
	`(?:stop|close|shut\s*down|shutdown|kill|end|terminate|quit)\s+` +
	`(?:the\s+)?(?:live\s+)?(?:browser(?:\s+live)?(?:\s+session)?|browser_live)` +
	`(?:\s+please)?\s*[.!?]*` +
	`(?:\s+browser\s*[●•]?\s*live\b[\s\S]*)?\s*$`)

// liveBrowserStopRequest reports whether text is a local stop control for the
// live browser session.
func liveBrowserStopRequest(text string) bool {
	return liveBrowserStopRequestPattern.MatchString(strings.TrimSpace(text))
}

// liveBrowserStopNotice renders the result of a local live-browser stop.
func liveBrowserStopNotice(stopped bool) string {
	if stopped {
		return "live browser session stopped"
	}
	return "no live browser session is running"
}

// interceptLiveBrowserStop handles an explicit natural-language stop request
// on the host control plane, before routing, task continuation, or a provider
// call. Stopping a local browser process is a capability lifecycle control,
// not repository work: a model/provider failure must not leave the session
// alive and a paused mutation task must not be resumed by it.
func (p *Program) interceptLiveBrowserStop(text string) bool {
	if p.browserStop == nil || !liveBrowserStopRequest(text) {
		return false
	}
	if p.state.Status.Busy {
		// A running turn owns the transcript; close the session and name the
		// result without injecting a new turn or resetting its state.
		p.apply(InputChanged{Text: ""})
		stopped := p.browserStop()
		p.apply(BrowserSessionChanged{})
		p.apply(Notice{Text: liveBrowserStopNotice(stopped)})
		return true
	}
	seq := p.beginTurn()
	now := time.Now()
	p.apply(UserSubmitted{Text: text, Seq: seq, At: now})
	stopped := p.browserStop()
	p.apply(BrowserSessionChanged{})
	p.apply(Notice{Text: liveBrowserStopNotice(stopped)})
	p.apply(AssistantDone{Seq: seq, At: time.Now()})
	return true
}

// browserCommand handles /browser [view|stop]. View focuses the existing live
// window; stop closes the session. Neither opens a page or grants authority.
func (p *Program) browserCommand(args ...string) {
	subcommand := ""
	if len(args) > 0 {
		subcommand = strings.ToLower(strings.TrimSpace(args[0]))
	}
	switch subcommand {
	case "stop", "close", "off":
		if p.browserStop == nil {
			p.state.Apply(Notice{Text: "live browser control is unavailable in this session"})
			return
		}
		stopped := p.browserStop()
		p.state.Apply(BrowserSessionChanged{})
		p.state.Apply(Notice{Text: liveBrowserStopNotice(stopped)})
		return
	case "", "view", "focus", "show":
	default:
		p.state.Apply(Notice{Text: "usage: /browser [view|stop]"})
		return
	}
	session := p.state.Browser
	if !session.Active {
		p.state.Apply(Notice{Text: "no live browser session; browser_live starts one when a task needs it"})
		return
	}
	if !session.Headed {
		p.state.Apply(Notice{Text: "the live browser is headless, so there is no window to show; set browser.headed to true in an interactive session to make it visible"})
		return
	}
	if p.browserFocus == nil {
		p.state.Apply(Notice{Text: "browser window focus is unavailable in this session"})
		return
	}
	if err := p.browserFocus(); err != nil {
		p.state.Apply(Notice{Text: "could not show the browser window: " + err.Error()})
		return
	}
	where := browserSessionHost(session.URL)
	if where != "" {
		where = " · " + where
	}
	p.state.Apply(Notice{Text: "browser window focused" + where})
}
