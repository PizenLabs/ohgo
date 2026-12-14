package tui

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

// browserCommand focuses the existing live window. It is a presentation
// action: it cannot open a page, grant authority, or claim a verification.
func (p *Program) browserCommand() {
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
