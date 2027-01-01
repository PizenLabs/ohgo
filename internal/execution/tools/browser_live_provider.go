package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// Live browser bounds: defaults and hard ceilings. A FUZZ investigation is
// a handful of operations; the ceilings exist so a looping model stops at a
// session boundary instead of driving Chromium forever.
const (
	DefaultLiveBrowserOperations = 60
	MaxLiveBrowserOperations     = 500
	DefaultLiveBrowserSelectors  = 20
	MaxLiveBrowserSelectors      = 100
	DefaultLiveBrowserChars      = 4_000
	MaxLiveBrowserChars          = 32_000
	DefaultLiveBrowserTimeout    = 15 * time.Second
	MaxLiveBrowserTimeout        = 60 * time.Second
	DefaultLiveBrowserTTL        = 10 * time.Minute
	MaxLiveBrowserTTL            = 30 * time.Minute
	liveBrowserMaxScreenshot     = 8 << 20
	liveBrowserLivenessInterval  = time.Second
	liveBrowserLivenessTimeout   = 750 * time.Millisecond
)

// LiveBrowserConfig bounds one live browser tool instance. It is separate
// from BrowserConfig because the GET browser and the live browser have
// different resources: one bounds fetches, the other bounds a process.
type LiveBrowserConfig struct {
	// AllowedHosts names public pages this tool may drive. Empty restricts
	// the tool to loopback dev servers, which is its default purpose. A
	// listed host must resolve to a public (or loopback) address; private
	// and metadata addresses are refused so an allowlist entry cannot be
	// used as a pivot into the local network.
	AllowedHosts []string
	// BrowserPath optionally overrides the headless browser binary.
	BrowserPath string
	// MaxOperations bounds tool operations per browser session.
	MaxOperations int
	// MaxSelectors bounds selectors per observe/assert call.
	MaxSelectors int
	// MaxChars bounds visible page text per observation.
	MaxChars int
	// OperationTimeout bounds one CDP operation sequence.
	OperationTimeout time.Duration
	// SessionTTL bounds idle lifetime; the next open relaunches.
	SessionTTL time.Duration
	// Headed launches a real Chromium window instead of a headless process.
	// The TUI sets it when a window server is available; verification itself
	// does not need it, so library users and tests keep the headless default.
	Headed bool
}

// normalized fills and clamps every bound.
func (c LiveBrowserConfig) normalized() LiveBrowserConfig {
	c.MaxOperations = boundInt(c.MaxOperations, DefaultLiveBrowserOperations, MaxLiveBrowserOperations)
	c.MaxSelectors = boundInt(c.MaxSelectors, DefaultLiveBrowserSelectors, MaxLiveBrowserSelectors)
	c.MaxChars = boundInt(c.MaxChars, DefaultLiveBrowserChars, MaxLiveBrowserChars)
	c.OperationTimeout = boundDuration(c.OperationTimeout, DefaultLiveBrowserTimeout, MaxLiveBrowserTimeout)
	c.SessionTTL = boundDuration(c.SessionTTL, DefaultLiveBrowserTTL, MaxLiveBrowserTTL)
	seen := map[string]bool{}
	var hosts []string
	for _, host := range c.AllowedHosts {
		host = normalizeHost(host)
		if host == "" || seen[host] {
			continue
		}
		seen[host] = true
		hosts = append(hosts, host)
	}
	c.AllowedHosts = hosts
	return c
}

// liveFault is a provider failure already classified into Ohgo's existing
// failure taxonomy. The provider never invents verdicts; it reports the
// scope (request, target, transport, start) and the tool shapes the result.
type liveFault struct {
	class          string
	retryable      bool
	stateDependent bool
	message        string
}

func (f *liveFault) Error() string { return f.message }

func liveArgumentFault(format string, args ...any) *liveFault {
	return &liveFault{class: agent.ToolFailureInvalidArgument, message: fmt.Sprintf(format, args...)}
}

func liveTargetFault(format string, args ...any) *liveFault {
	return &liveFault{class: agent.ToolFailureInvalidTarget, message: fmt.Sprintf(format, args...)}
}

// liveNavigationFault reports that the browser could not reach an admitted
// URL. The target is valid; the environment is not ready, so the failure is a
// state-dependent transport fault rather than a permanent target rejection.
func liveNavigationFault(rawURL, detail string) *liveFault {
	return &liveFault{
		class:          agent.ToolFailureTransport,
		retryable:      true,
		stateDependent: true,
		message: fmt.Sprintf(
			"navigation to %q failed in the browser: %s (the target may not be serving; a server started with '&' in a foreground bash call is terminated when that call returns — start it as a background job or use verify's service block for a one-shot check, then retry after it is listening)",
			rawURL, detail),
	}
}

// liveElementFacts are the L1 facts for one selector. Text and attribute
// values are truncated in page script so one observation stays bounded.
type liveElementFacts struct {
	Selector   string            `json:"selector"`
	Found      bool              `json:"found"`
	Visible    bool              `json:"visible"`
	Text       string            `json:"text,omitempty"`
	Value      string            `json:"value,omitempty"`
	Checked    bool              `json:"checked,omitempty"`
	Disabled   bool              `json:"disabled,omitempty"`
	Editable   bool              `json:"editable,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// livePageFacts are the L0/L1 facts for one observation.
type livePageFacts struct {
	URL      string             `json:"url"`
	Title    string             `json:"title"`
	Text     string             `json:"text,omitempty"`
	Elements []liveElementFacts `json:"elements,omitempty"`
}

// liveSession is the persistent provider state: one process, one page.
type liveSession struct {
	cancel      context.CancelFunc
	browser     *headlessBrowser
	client      *cdpClient
	dir         string
	allowed     map[string]bool
	ops         int
	opCancel    context.CancelFunc
	opInterrupt func() bool
	lastUsed    time.Time
	// url and headed describe the human-facing session: where the window is,
	// and whether a window exists at all.
	url    string
	headed bool
	pid    int
	// watchStop closes when the session is torn down so its liveness monitor
	// exits even if a probe is in flight.
	watchStop chan struct{}
	// mouseDown records a press that has not been released yet. The browser
	// page keeps a real pointerdown state across calls, so a second press or a
	// release without one is a request error rather than a second gesture.
	mouseDown bool
}

// liveProvider owns browser mechanism only: process lifecycle, CDP calls,
// DOM facts, OS-input dispatch, screenshot bytes. It makes no authority,
// evidence, or verdict decisions.
type liveProvider struct {
	cfg     LiveBrowserConfig
	allowed map[string]bool
	mu      sync.Mutex
	session *liveSession
	// retireReason explains why the last session ended without a tool call
	// (browser exit, idle TTL, or the target server stopped listening). It is
	// diagnostic only: the next observe/act reports it instead of a generic
	// "call open first", so a model can tell a stopped server from a live
	// page it never opened.
	retireReason string

	// watchInterval and probeTarget are the liveness monitor's clock and
	// network seams. newLiveProvider sets the production defaults; tests
	// replace them to exercise retirement without waiting a full second.
	watchInterval time.Duration
	probeTarget   func(context.Context, string) bool
	// onSessionClosed tells the presentation layer that the monitor retired
	// a session without a tool call. It runs outside mu.
	onSessionClosed func()
}

// newLiveProvider builds a provider. The browser launches lazily on first
// open so registering the tool costs nothing. The allowlist is normalized
// once because confinement runs after every navigation.
func newLiveProvider(cfg LiveBrowserConfig) *liveProvider {
	cfg = cfg.normalized()
	return &liveProvider{
		cfg:           cfg,
		allowed:       stringSet(cfg.AllowedHosts),
		watchInterval: liveBrowserLivenessInterval,
		probeTarget:   probeLiveTarget,
	}
}

// open navigates the persistent session to rawURL, launching the browser
// when no live session exists or the previous one died or hit its bound.
func (p *liveProvider) open(ctx context.Context, rawURL string) (livePageFacts, *liveFault) {
	p.mu.Lock()
	defer p.mu.Unlock()
	target, fault := p.validateTarget(ctx, rawURL)
	if fault != nil {
		return livePageFacts{}, fault
	}
	if fault := p.ensureLaunched(ctx); fault != nil {
		return livePageFacts{}, fault
	}
	s := p.session
	if fault := p.admitOperation(s); fault != nil {
		return livePageFacts{}, fault
	}
	p.pinHost(s, target)
	opCtx := p.opContext(ctx, s)
	defer p.clearDeadlines(s)
	var nav struct {
		ErrorText string `json:"errorText,omitempty"`
	}
	if err := s.client.call("Page.navigate", map[string]any{"url": target.String()}, &nav); err != nil {
		return livePageFacts{}, p.transportFault(s, "navigate", err)
	}
	if nav.ErrorText != "" {
		// A navigation error leaves the document on Chromium's error page and
		// the session has no valid URL. Retiring it here keeps a failed first
		// open from leaving a blank "BROWSER LIVE" session and Chromium process
		// behind (it was never watched because a session only starts its
		// liveness monitor after a successful load).
		if p.session == s {
			p.retireReason = "the requested page failed to load"
			p.closeLocked()
		}
		return livePageFacts{}, liveNavigationFault(target.String(), nav.ErrorText)
	}
	if err := s.client.waitEvent("Page.loadEventFired"); err != nil {
		return livePageFacts{}, p.transportFault(s, "wait for page load", err)
	}
	s.url = target.String()
	s.lastUsed = time.Now()
	p.retireReason = ""
	// A navigation cancels the document that held any pending press; the new
	// document starts with no held button.
	s.mouseDown = false
	facts, fault := p.factsLocked(opCtx, s, nil)
	if fault != nil {
		return livePageFacts{}, fault
	}
	p.startWatchLocked(s)
	return facts, nil
}

// observe returns current page facts. It never launches a browser: without
// a session there is nothing to observe, and the model should open first.
func (p *liveProvider) observe(ctx context.Context, selectors []string) (livePageFacts, *liveFault) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, fault := p.liveSessionLocked()
	if fault != nil {
		return livePageFacts{}, fault
	}
	if fault := p.admitOperation(s); fault != nil {
		return livePageFacts{}, fault
	}
	s.lastUsed = time.Now()
	opCtx := p.opContext(ctx, s)
	defer p.clearDeadlines(s)
	return p.factsLocked(opCtx, s, selectors)
}

// act dispatches one interaction and returns the selector's facts before
// and after. Dispatch success is not behaviour success; the caller asserts.
func (p *liveProvider) act(ctx context.Context, action, selector, text string) (before, after liveElementFacts, fault *liveFault) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, f := p.liveSessionLocked()
	if f != nil {
		return before, after, f
	}
	if f := p.admitOperation(s); f != nil {
		return before, after, f
	}
	opCtx := p.opContext(ctx, s)
	// The deadline covers the whole interaction: before, dispatch, the
	// frame settle, and after. Clearing it inside a mid-operation facts
	// read left dispatch and the rAF wait unbounded, so an unresponsive
	// page held the provider mutex forever and every later browser_live
	// call blocked behind it.
	defer p.clearDeadlines(s)
	facts, f := p.factsLocked(opCtx, s, []string{selector})
	if f != nil {
		return before, after, f
	}
	if len(facts.Elements) != 1 {
		return before, after, liveTargetFault("selector %q produced no facts", selector)
	}
	before = facts.Elements[0]
	if !before.Found {
		return before, after, liveTargetFault("selector %q matched no element on %q", selector, facts.URL)
	}
	if f := p.dispatchLocked(opCtx, s, action, selector, text); f != nil {
		return before, after, f
	}
	// Let the page settle two animation frames so the after-facts observe
	// the same document the interaction produced, not a mid-frame state.
	_ = p.evaluateLocked(opCtx, s, "new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)))", nil)
	s.lastUsed = time.Now()
	facts, f = p.factsLocked(opCtx, s, []string{selector})
	if f != nil {
		return before, after, f
	}
	if len(facts.Elements) == 1 {
		after = facts.Elements[0]
	}
	return before, after, nil
}

// capture writes one PNG screenshot into the session profile dir and
// returns its path and dimensions. It is the only screenshot path.
func (p *liveProvider) capture(ctx context.Context) (path string, width, height, size int, fault *liveFault) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, f := p.liveSessionLocked()
	if f != nil {
		return "", 0, 0, 0, f
	}
	if f := p.admitOperation(s); f != nil {
		return "", 0, 0, 0, f
	}
	p.opContext(ctx, s)
	defer p.clearDeadlines(s)
	var href string
	if err := p.evaluateLocked(ctx, s, "location.href", &href); err != nil {
		return "", 0, 0, 0, p.transportFault(s, "read page location", err)
	}
	if f := p.confine(s, href); f != nil {
		return "", 0, 0, 0, f
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := s.client.call("Page.captureScreenshot", map[string]any{"format": "png"}, &shot); err != nil {
		return "", 0, 0, 0, p.transportFault(s, "capture screenshot", err)
	}
	raw, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		return "", 0, 0, 0, &liveFault{class: agent.ToolFailureRuntime, message: fmt.Sprintf("screenshot payload is not valid base64: %v", err)}
	}
	if len(raw) > liveBrowserMaxScreenshot {
		return "", 0, 0, 0, liveTargetFault("screenshot exceeds the %d byte bound", liveBrowserMaxScreenshot)
	}
	config, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return "", 0, 0, 0, &liveFault{class: agent.ToolFailureRuntime, message: fmt.Sprintf("screenshot is not a readable PNG: %v", err)}
	}
	// Captures outlive the session: they are human-review evidence, so they
	// land in the OS temp dir (its own cleanup owns them), not the profile
	// dir that close removes.
	file, err := os.CreateTemp("", "ohgo-livebrowser-capture-*.png")
	if err != nil {
		return "", 0, 0, 0, &liveFault{class: agent.ToolFailureRuntime, message: fmt.Sprintf("create screenshot file: %v", err)}
	}
	path = file.Name()
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return "", 0, 0, 0, &liveFault{class: agent.ToolFailureRuntime, message: fmt.Sprintf("write screenshot: %v", err)}
	}
	if err := file.Close(); err != nil {
		return "", 0, 0, 0, &liveFault{class: agent.ToolFailureRuntime, message: fmt.Sprintf("close screenshot file: %v", err)}
	}
	s.lastUsed = time.Now()
	return path, config.Width, config.Height, len(raw), nil
}

// close terminates the session process and removes its profile.
func (p *liveProvider) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session != nil {
		p.retireReason = "the browser session was closed by the previous close operation"
	}
	p.closeLocked()
}

func (p *liveProvider) closeLocked() {
	if p.session == nil {
		return
	}
	s := p.session
	p.session = nil
	if s.watchStop != nil {
		close(s.watchStop)
		s.watchStop = nil
	}
	if s.opInterrupt != nil {
		s.opInterrupt()
		s.opInterrupt = nil
	}
	if s.opCancel != nil {
		s.opCancel()
		s.opCancel = nil
	}
	s.client.Close()
	s.browser.kill()
	s.cancel()
	_ = os.RemoveAll(s.dir)
}

// startWatchLocked installs the session's liveness monitor. It is the only
// path that retires a session while the model is idle: the browser can exit,
// the idle TTL can lapse, or the target server can stop listening after the
// last tool call published an active session.
func (p *liveProvider) startWatchLocked(s *liveSession) {
	if s.watchStop != nil {
		return
	}
	stop := make(chan struct{})
	s.watchStop = stop
	go p.watchSession(s, stop)
}

func (p *liveProvider) watchSession(s *liveSession, stop <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	interval := p.watchInterval
	if interval <= 0 {
		interval = liveBrowserLivenessInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-s.browser.exited:
			p.retireSession(s, "", time.Time{}, true, "the browser process exited")
			return
		case <-ticker.C:
			p.mu.Lock()
			if p.session != s {
				p.mu.Unlock()
				return
			}
			expired := p.sessionExpired(s)
			target := s.url
			lastUsed := s.lastUsed
			p.mu.Unlock()
			if expired {
				p.retireSession(s, "", time.Time{}, true, "the browser session idle TTL expired")
				return
			}
			if target == "" || p.probeTarget == nil || p.probeTarget(ctx, target) {
				continue
			}
			// A probe runs outside mu while operations can navigate or
			// refresh the session; only retire the exact state probed.
			if p.retireSession(s, target, lastUsed, false,
				fmt.Sprintf("the target server at %s stopped accepting connections (a task boundary, session detach, or an external stop can end it)", target)) {
				return
			}
		}
	}
}

// retireSession drops s when it is still the session the monitor observed.
// expectedTarget and lastUsed let a failed probe that raced with an operation
// decline to kill a session that moved or was refreshed. reason explains the
// retirement for the next liveSessionLocked fault.
func (p *liveProvider) retireSession(s *liveSession, expectedTarget string, lastUsed time.Time, force bool, reason string) bool {
	p.mu.Lock()
	if p.session != s {
		p.mu.Unlock()
		return false
	}
	if !force && (s.url != expectedTarget || !s.lastUsed.Equal(lastUsed)) {
		p.mu.Unlock()
		return false
	}
	p.retireReason = reason
	p.closeLocked()
	notify := p.onSessionClosed
	p.mu.Unlock()
	if notify != nil {
		notify()
	}
	return true
}

// probeLiveTarget reports whether the server named by the session URL still
// accepts TCP connections. It is a liveness check, not a fetch: a listening
// socket separates "there is still a server" from a stale footer row.
func probeLiveTarget(ctx context.Context, rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Hostname() == "" {
		return false
	}
	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	ctx, cancel := context.WithTimeout(ctx, liveBrowserLivenessTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(parsed.Hostname(), port))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// setHeaded selects the launch mode for the next session. A live session
// keeps the mode it started with; the host calls this before the first open.
func (p *liveProvider) setHeaded(headed bool) {
	p.mu.Lock()
	p.cfg.Headed = headed
	p.mu.Unlock()
}

// sessionInfo reports the human-facing session state. It is read-only
// presentation data: no authority, evidence, or verdict is derived from it.
func (p *liveProvider) sessionInfo() (active bool, url string, headed bool, pid int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session == nil {
		return false, "", false, 0
	}
	return true, p.session.url, p.session.headed, p.session.pid
}

// focusWindow brings the live headed browser to the front.
//
// On macOS it activates the application bundle that contains the launched
// binary (`open -a`). That needs no Automation permission; the earlier
// `System Events` script failed with -1743 on a normal terminal. The bundle is
// the same ephemeral app instance, so activation brings this session's window
// forward. A binary outside a bundle has no dependency-free focus path, and
// the caller reports that instead of pretending the window moved.
func (p *liveProvider) focusWindow() error {
	p.mu.Lock()
	s := p.session
	headed := s != nil && s.headed
	var executable string
	if s != nil && s.browser != nil && s.browser.cmd != nil {
		executable = s.browser.cmd.Path
	}
	p.mu.Unlock()
	if s == nil {
		return fmt.Errorf("no live browser session")
	}
	if !headed {
		return fmt.Errorf("the live browser session is headless; it has no window to show")
	}
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("bringing the browser window forward is available on macOS only")
	}
	bundle := macAppBundle(executable)
	if bundle == "" {
		return fmt.Errorf("the browser binary is not in an application bundle; the window is already open, use the window manager to show it")
	}
	if out, err := exec.Command("open", "-a", bundle).CombinedOutput(); err != nil {
		return fmt.Errorf("activate %s: %v: %s", filepath.Base(bundle), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// macAppBundle walks up from an executable inside an .app bundle and returns
// the bundle directory, or "" when there is none.
func macAppBundle(executable string) string {
	if strings.TrimSpace(executable) == "" {
		return ""
	}
	for dir := filepath.Dir(executable); dir != "/" && dir != "."; dir = filepath.Dir(dir) {
		if strings.HasSuffix(dir, ".app") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
	}
	return ""
}

// HeadedBrowserAvailable reports whether this host can show a Chromium
// window. It is a composition-time fact, not a capability decision: a session
// still starts no process until the model opens a page.
func HeadedBrowserAvailable() bool {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return true
	}
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

// validateTarget applies scheme, host-policy, and routability checks before
// Chromium is asked to navigate anywhere.
//
// The default target class is the local dev server: with no configured
// allowlist only loopback destinations are accepted, so the capability works
// without configuration while the model cannot reach arbitrary public pages
// or private services. A public page requires the human's explicit
// AllowedHosts entry, and even then a private or metadata address is refused.
func (p *liveProvider) validateTarget(ctx context.Context, rawURL string) (*url.URL, *liveFault) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return nil, liveArgumentFault("url %q is not an absolute URL", rawURL)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, liveTargetFault("url scheme %q is not supported; use http or https", parsed.Scheme)
	}
	host := normalizeHost(parsed.Host)
	if len(p.allowed) > 0 && !hostAllowed(parsed.Host, p.allowed) {
		return nil, liveTargetFault("host %q is not in the configured allowlist", host)
	}
	// With no configured allowlist the session pins its first host; a later
	// open to a different host is refused rather than silently widened.
	if len(p.allowed) == 0 && p.session != nil && len(p.session.allowed) > 0 && !hostAllowed(parsed.Host, p.session.allowed) {
		return nil, liveTargetFault("host %q differs from the session host; close and open a fresh session", host)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, parsed.Hostname())
	if err != nil {
		return nil, liveTargetFault("host %q does not resolve: %v", host, err)
	}
	for _, ip := range ips {
		if len(p.allowed) == 0 {
			if !ip.IP.IsLoopback() {
				return nil, liveTargetFault("host %q is not a loopback dev server; add it to browser.allowedHosts to drive a public page", host)
			}
			continue
		}
		// browserRoutable(true) admits public and loopback addresses while
		// always refusing private, link-local, multicast, and metadata ones.
		if !browserRoutable(ip.IP, true) {
			return nil, liveTargetFault("host %q resolves to a private address; the live browser refuses private-network targets", host)
		}
	}
	return parsed, nil
}

// confine refuses a page that navigated off the host set the policy admitted.
//
// Open validates the requested URL, but a page can steer itself afterwards
// through a redirect or script. Every observation and screenshot re-checks
// the live document URL, so a redirect cannot move the session to an origin
// the policy never admitted.
func (p *liveProvider) confine(s *liveSession, pageURL string) *liveFault {
	parsed, err := url.Parse(pageURL)
	if err != nil || parsed.Host == "" {
		return nil
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return liveTargetFault("page navigated to unsupported scheme %q", parsed.Scheme)
	}
	if len(p.allowed) > 0 {
		if !hostAllowed(parsed.Host, p.allowed) {
			return liveTargetFault("page navigated to host %q outside browser.allowedHosts", normalizeHost(parsed.Host))
		}
		return nil
	}
	if len(s.allowed) > 0 && !hostAllowed(parsed.Host, s.allowed) {
		return liveTargetFault("page navigated off the session host to %q; close and open a fresh session", normalizeHost(parsed.Host))
	}
	return nil
}

func stringSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, v := range values {
		set[v] = true
	}
	return set
}

// pinHost records the first opened host when no allowlist is configured.
func (p *liveProvider) pinHost(s *liveSession, target *url.URL) {
	if s.allowed == nil {
		s.allowed = map[string]bool{}
	}
	if len(p.cfg.AllowedHosts) == 0 && len(s.allowed) == 0 {
		s.allowed[normalizeHost(target.Host)] = true
	}
}

// ensureLaunched starts Chromium when there is no live session, and
// relaunches after a crash or bound exhaustion. Launch failure is a
// start fault: fail fast, never a retry loop here.
func (p *liveProvider) ensureLaunched(ctx context.Context) *liveFault {
	if p.session != nil {
		if p.sessionExpired(p.session) || p.session.ops >= p.cfg.MaxOperations {
			p.closeLocked()
		} else {
			return nil
		}
	}
	binary, err := browserBinaryPath(p.cfg.BrowserPath)
	if err != nil {
		return &liveFault{class: agent.ToolFailureEnvironmentUnavailable, message: err.Error()}
	}
	dir, err := os.MkdirTemp("", "ohgo-livebrowser-")
	if err != nil {
		return &liveFault{class: agent.ToolFailureStart, message: fmt.Sprintf("create browser profile: %v", err)}
	}
	// The process outlives the calling operation; its lifetime is the
	// session's, not one tool call's context.
	sessionCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	browser, err := startBrowser(sessionCtx, binary, dir, !p.cfg.Headed)
	if err != nil {
		cancel()
		_ = os.RemoveAll(dir)
		class := agent.ToolFailureStart
		if errors.Is(err, os.ErrNotExist) {
			class = agent.ToolFailureEnvironmentUnavailable
		}
		return &liveFault{class: class, message: fmt.Sprintf("start browser %q: %v", binary, err)}
	}
	opCtx, opCancel := context.WithTimeout(ctx, p.cfg.OperationTimeout)
	defer opCancel()
	port, err := browser.port(opCtx, dir)
	if err != nil {
		browser.kill()
		cancel()
		_ = os.RemoveAll(dir)
		return &liveFault{class: agent.ToolFailureStart, message: fmt.Sprintf("browser devtools port unavailable: %v: %s", err, browser.stderr.Tail(1024))}
	}
	wsURL, err := newCDPTarget(opCtx, port)
	if err != nil {
		browser.kill()
		cancel()
		_ = os.RemoveAll(dir)
		return &liveFault{class: agent.ToolFailureStart, message: fmt.Sprintf("create browser target: %v", err)}
	}
	client, err := dialCDP(opCtx, wsURL, p.cfg.OperationTimeout)
	if err != nil {
		browser.kill()
		cancel()
		_ = os.RemoveAll(dir)
		return &liveFault{class: agent.ToolFailureStart, message: fmt.Sprintf("connect to browser: %v", err)}
	}
	s := &liveSession{cancel: cancel, browser: browser, client: client, dir: dir, lastUsed: time.Now(), headed: p.cfg.Headed}
	if browser.cmd != nil && browser.cmd.Process != nil {
		s.pid = browser.cmd.Process.Pid
	}
	if err := client.call("Page.enable", nil, nil); err != nil {
		p.session = s
		p.closeLocked()
		return &liveFault{class: agent.ToolFailureStart, message: fmt.Sprintf("enable browser page: %v", err)}
	}
	// A verification session must observe the files the last BUILD wrote.
	// Chromium otherwise reuses a subresource (script, stylesheet) under its
	// heuristic freshness rules, so a re-open after a correction can run the
	// pre-change code and report a stale failure. The Network domain must be
	// enabled before the cache flag takes effect.
	if err := client.call("Network.enable", nil, nil); err != nil {
		p.session = s
		p.closeLocked()
		return &liveFault{class: agent.ToolFailureStart, message: fmt.Sprintf("enable browser network: %v", err)}
	}
	if err := client.call("Network.setCacheDisabled", map[string]any{"cacheDisabled": true}, nil); err != nil {
		p.session = s
		p.closeLocked()
		return &liveFault{class: agent.ToolFailureStart, message: fmt.Sprintf("disable browser cache: %v", err)}
	}
	// Match the verify probe: observe the page an ordinary visitor sees,
	// not headless Chromium's reduced-motion default.
	_ = client.call("Emulation.setEmulatedMedia", map[string]any{
		"features": []any{map[string]any{"name": "prefers-reduced-motion", "value": "no-preference"}},
	}, nil)
	p.session = s
	return nil
}

func (p *liveProvider) sessionExpired(s *liveSession) bool {
	return time.Since(s.lastUsed) > p.cfg.SessionTTL
}

func (p *liveProvider) liveSessionLocked() (*liveSession, *liveFault) {
	if p.session == nil {
		if p.retireReason != "" {
			return nil, liveTargetFault(
				"no live browser session: the previous session ended because %s; "+
					"if that server was stopped, start it again as a background job and then call open with its URL",
				p.retireReason)
		}
		return nil, liveTargetFault("no live browser session; call open first")
	}
	if p.sessionExpired(p.session) {
		p.retireReason = "the browser session idle TTL expired"
		p.closeLocked()
		return nil, liveTargetFault("browser session expired; call open to start a fresh one")
	}
	return p.session, nil
}

func (p *liveProvider) admitOperation(s *liveSession) *liveFault {
	if s.ops >= p.cfg.MaxOperations {
		return liveTargetFault("browser session operation bound (%d) reached; close and open a fresh session", p.cfg.MaxOperations)
	}
	s.ops++
	return nil
}

// opContext bounds one operation's CDP reads. The shared client has no
// per-call deadline of its own, so the provider sets the socket deadline
// for the operation and clears it after. Cancelling the caller's context
// shortens the deadline immediately so an interrupted turn releases the
// provider mutex instead of waiting out the full timeout.
func (p *liveProvider) opContext(ctx context.Context, s *liveSession) context.Context {
	deadline := time.Now().Add(p.cfg.OperationTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if s.opInterrupt != nil {
		s.opInterrupt()
		s.opInterrupt = nil
	}
	_ = s.client.conn.SetReadDeadline(deadline)
	_ = s.client.conn.SetWriteDeadline(deadline)
	if s.opCancel != nil {
		s.opCancel()
	}
	opCtx, cancel := context.WithDeadline(ctx, deadline)
	s.opCancel = cancel
	s.opInterrupt = context.AfterFunc(ctx, func() {
		_ = s.client.conn.SetDeadline(time.Now())
	})
	return opCtx
}

func (p *liveProvider) clearDeadlines(s *liveSession) {
	if s.opInterrupt != nil {
		s.opInterrupt()
		s.opInterrupt = nil
	}
	if s.opCancel != nil {
		s.opCancel()
		s.opCancel = nil
	}
	_ = s.client.conn.SetReadDeadline(time.Time{})
	_ = s.client.conn.SetWriteDeadline(time.Time{})
}

// transportFault classifies a CDP failure and drops the dead session so
// the next open relaunches instead of talking to a corpse.
func (p *liveProvider) transportFault(s *liveSession, what string, err error) *liveFault {
	if p.session == s {
		p.closeLocked()
	}
	return &liveFault{
		class:     agent.ToolFailureTransport,
		retryable: true,
		message:   fmt.Sprintf("browser %s failed (session closed; a fresh open relaunches): %v", what, err),
	}
}

// factsLocked evaluates the bounded facts expression. It must not clear the
// socket deadline: act calls it mid-operation, before dispatch and the frame
// settle, and those calls need the same bound.
func (p *liveProvider) factsLocked(ctx context.Context, s *liveSession, selectors []string) (livePageFacts, *liveFault) {
	var facts livePageFacts
	if err := p.evaluateLocked(ctx, s, liveFactsExpression(selectors, p.cfg.MaxChars), &facts); err != nil {
		return livePageFacts{}, p.transportFault(s, "observe page", err)
	}
	if facts.Elements == nil {
		facts.Elements = []liveElementFacts{}
	}
	if fault := p.confine(s, facts.URL); fault != nil {
		return livePageFacts{}, fault
	}
	return facts, nil
}

func (p *liveProvider) evaluateLocked(ctx context.Context, s *liveSession, expression string, result any) error {
	var evaluated cdpEvaluateResult
	if err := s.client.call("Runtime.evaluate", map[string]any{
		"expression":    expression,
		"awaitPromise":  true,
		"returnByValue": true,
	}, &evaluated); err != nil {
		return err
	}
	if evaluated.ExceptionDetails != nil {
		detail := evaluated.ExceptionDetails.Text
		if evaluated.ExceptionDetails.Exception != nil && evaluated.ExceptionDetails.Exception.Description != "" {
			detail = evaluated.ExceptionDetails.Exception.Description
		}
		return fmt.Errorf("page script failed: %s", detail)
	}
	if result == nil {
		return nil
	}
	if len(evaluated.Result.Value) == 0 {
		return fmt.Errorf("page script returned no value")
	}
	return json.Unmarshal(evaluated.Result.Value, result)
}

// dispatchLocked performs one interaction. Mouse input goes through real
// input at the element's centre so hit-testing is the page's own; a click
// on a covered element truthfully lands elsewhere. `click` dispatches press
// and release together, while `press` and `release` split the gesture across
// calls so a hold-to-charge or drag control can be held while asserted.
func (p *liveProvider) dispatchLocked(ctx context.Context, s *liveSession, action, selector, text string) *liveFault {
	sel, _ := json.Marshal(selector)
	if action == "click" || action == "press" || action == "release" {
		if action == "release" {
			if !s.mouseDown {
				return liveArgumentFault("release requires a preceding press on the control")
			}
		} else if s.mouseDown {
			return liveArgumentFault("a mouse press is already held; release it before another %s", action)
		}
		var point struct {
			Found   bool    `json:"found"`
			Visible bool    `json:"visible"`
			X       float64 `json:"x"`
			Y       float64 `json:"y"`
		}
		// CSS `scroll-behavior: smooth` makes scrollIntoView animate, so
		// measuring the rect in the same expression would dispatch the click
		// at the pre-scroll coordinates and miss an offscreen control.
		// "instant" overrides the page's scroll behavior and leaves the final
		// position synchronously observable.
		expr := fmt.Sprintf(`(() => { const el = document.querySelector(%s); if (!el) return {found:false};
			el.scrollIntoView({block:"center", inline:"center", behavior:"instant"});
			const r = el.getBoundingClientRect();
			const visible = r.width > 0 && r.height > 0 && el.getClientRects().length > 0;
			return {found:true, visible, x:r.left + r.width/2, y:r.top + r.height/2}; })()`, sel)
		if err := p.evaluateLocked(ctx, s, expr, &point); err != nil {
			return p.transportFault(s, "locate click target", err)
		}
		if !point.Found {
			return liveTargetFault("selector %q matched no element", selector)
		}
		if !point.Visible {
			return liveTargetFault("selector %q matched an element with no visible box", selector)
		}
		events := []string{"mousePressed", "mouseReleased"}
		switch action {
		case "press":
			events = []string{"mousePressed"}
		case "release":
			events = []string{"mouseReleased"}
		}
		for _, eventType := range events {
			if err := s.client.call("Input.dispatchMouseEvent", map[string]any{
				"type": eventType, "x": point.X, "y": point.Y, "button": "left", "clickCount": 1,
			}, nil); err != nil {
				return p.transportFault(s, "dispatch click", err)
			}
		}
		s.mouseDown = action == "press"
		return nil
	}
	if action == "type" || action == "fill" {
		var state struct {
			Found    bool `json:"found"`
			Editable bool `json:"editable"`
		}
		expr := fmt.Sprintf(`(() => { const el = document.querySelector(%s); if (!el) return {found:false};
			const editable = el.isContentEditable || ["INPUT","TEXTAREA","SELECT"].includes(el.tagName);
			return {found:true, editable}; })()`, sel)
		if err := p.evaluateLocked(ctx, s, expr, &state); err != nil {
			return p.transportFault(s, "locate input target", err)
		}
		if !state.Found {
			return liveTargetFault("selector %q matched no element", selector)
		}
		if !state.Editable {
			return liveTargetFault("selector %q matched an element that cannot take text", selector)
		}
		if action == "fill" {
			payload, _ := json.Marshal(text)
			fill := fmt.Sprintf(`(() => { const el = document.querySelector(%s);
				el.focus();
				if (el.isContentEditable) { el.textContent = %s; }
				else { el.value = %s; }
				el.dispatchEvent(new Event("input", {bubbles:true}));
				el.dispatchEvent(new Event("change", {bubbles:true}));
				return true; })()`, sel, payload, payload)
			if err := p.evaluateLocked(ctx, s, fill, nil); err != nil {
				return p.transportFault(s, "fill element", err)
			}
			return nil
		}
		focus := fmt.Sprintf(`(() => { document.querySelector(%s).focus(); return true; })()`, sel)
		if err := p.evaluateLocked(ctx, s, focus, nil); err != nil {
			return p.transportFault(s, "focus element", err)
		}
		if err := s.client.call("Input.insertText", map[string]any{"text": text}, nil); err != nil {
			return p.transportFault(s, "type text", err)
		}
		return nil
	}
	return liveArgumentFault("unsupported action %q; use click, press, release, type, or fill", action)
}

// liveFactsExpression builds the bounded observation script. Selectors are
// JSON-encoded into the script; their syntax errors surface as page-script
// failures the tool maps to a target fault, never as provider faults.
func liveFactsExpression(selectors []string, maxChars int) string {
	if selectors == nil {
		selectors = []string{}
	}
	payload, _ := json.Marshal(selectors)
	return fmt.Sprintf(`(() => {
		const selectors = %s;
		const maxChars = %d;
		const truncate = (s, n) => { s = String(s == null ? "" : s); return s.length > n ? s.slice(0, n) : s; };
		const visibleText = (el) => truncate((el.innerText || el.textContent || "").replace(/\s+/g, " ").trim(), maxChars);
		const elements = selectors.map((selector) => {
			let el = null;
			try { el = document.querySelector(selector); } catch (e) { el = null; }
			if (!el) return {selector, found: false, visible: false};
			const r = el.getBoundingClientRect();
			const attrs = {};
			let i = 0;
			for (const a of el.attributes) { if (i++ >= 12) break; attrs[a.name] = truncate(a.value, 128); }
			return {
				selector, found: true,
				visible: r.width > 0 && r.height > 0,
				text: truncate(visibleText(el), 500),
				value: "value" in el ? truncate(el.value, 500) : "",
				checked: !!el.checked,
				disabled: !!el.disabled,
				editable: el.isContentEditable || ["INPUT","TEXTAREA","SELECT"].includes(el.tagName),
				attributes: attrs,
			};
		});
		return {
			url: location.href,
			title: document.title || "",
			text: document.body ? visibleText(document.body) : "",
			elements,
		};
	})()`, payload, maxChars)
}
