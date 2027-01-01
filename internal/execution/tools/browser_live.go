package tools

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/security"
)

// LiveBrowserTool is the interactive counterpart to BrowserTool: one
// persistent headless session that FUZZ (or BUILD verification) can open,
// observe, act on, assert against, and capture. The GET browser stays
// read-only by contract; this tool owns mechanism-free semantics —
// authority, fault scope, and the assert verdict live here in Ohgo's
// existing taxonomy, never in the provider.
type LiveBrowserTool struct {
	Base
	Config LiveBrowserConfig

	provider *liveProvider

	// assertMu guards the repeated-failure streak. A failing assert that is
	// repeated unchanged after no interaction cannot produce a new answer;
	// naming the repetition in the result is what stops a model from
	// re-issuing the same request instead of diagnosing the page.
	assertMu   sync.Mutex
	assertKey  string
	assertHits int
	// interactionPending records that the last page event was a dispatched
	// act. An assertion after it observes a real state transition; the same
	// assertion on a page that was only opened observes rendering.
	interactionPending bool

	// navMu guards the current document identity. A live session already
	// sitting on the URL a model asks to open again is a repeated call, not
	// new evidence: on a page that was only opened, no click or assertion
	// happened yet, and the next required step is the interaction. Re-opening
	// stays allowed after an act or assert (a fresh document is how reload
	// persistence is verified) and after the session was retired.
	navMu           sync.Mutex
	lastOpenURL     string
	documentSettled bool

	// sessionMu guards the human-facing session projection. The observer is
	// presentation only: it cannot grant authority, change evidence, or decide
	// a verdict.
	sessionMu       sync.Mutex
	sessionObserver func(LiveBrowserSession)
}

// LiveBrowserSession is the human-facing state of one live browser session.
// It exists so the TUI can show that a browser is running and where; it is not
// an authority, evidence, or completion signal.
type LiveBrowserSession struct {
	Active bool
	URL    string
	Headed bool
	PID    int
}

// SetSessionObserver installs the presentation callback and immediately
// reports the current state. Safe to call before any browser starts.
func (t *LiveBrowserTool) SetSessionObserver(observer func(LiveBrowserSession)) {
	t.sessionMu.Lock()
	t.sessionObserver = observer
	t.sessionMu.Unlock()
	t.notifySession()
}

// notifySession publishes the provider's actual session state. It runs after
// every operation and whenever the liveness monitor retires an idle session,
// so a transport death, exited browser, idle TTL, or stopped target server
// clears the UI state without a second lifecycle model.
func (t *LiveBrowserTool) notifySession() {
	t.sessionMu.Lock()
	observer := t.sessionObserver
	t.sessionMu.Unlock()
	if observer == nil {
		return
	}
	active, url, headed, pid := t.provider.sessionInfo()
	observer(LiveBrowserSession{Active: active, URL: url, Headed: headed, PID: pid})
}

// SetHeaded selects a real browser window for the session. It is a host
// decision made before the first open; a running session keeps its mode until
// it is closed.
func (t *LiveBrowserTool) SetHeaded(headed bool) {
	t.sessionMu.Lock()
	t.Config.Headed = headed
	t.sessionMu.Unlock()
	t.provider.setHeaded(headed)
}

// LiveBrowserFrom returns the live browser tool in a session's tool set, if
// one is registered. The host uses it to attach the human-facing session
// observer and focus action without retaining a second reference.
func LiveBrowserFrom(toolSet []agent.Tool) (*LiveBrowserTool, bool) {
	for _, tool := range toolSet {
		if live, ok := tool.(*LiveBrowserTool); ok {
			return live, true
		}
	}
	return nil, false
}

// FocusWindow brings the live headed browser to the foreground. It is a
// human-invoked presentation action; the model cannot call it.
func (t *LiveBrowserTool) FocusWindow() error {
	return t.provider.focusWindow()
}

// NewLiveBrowserTool returns a bounded live browser tool. The browser
// process launches lazily on the first open; registering the tool (or
// never configuring it) costs nothing.
func NewLiveBrowserTool(cfg LiveBrowserConfig) *LiveBrowserTool {
	tool := &LiveBrowserTool{Config: cfg.normalized()}
	tool.provider = newLiveProvider(tool.Config)
	tool.provider.onSessionClosed = tool.notifySession
	tool.Base = NewBase("browser_live",
		"Drive one persistent headless browser page: open a URL, observe bounded page and element facts, click/press/release/type/fill (press then release holds a control), assert an expected state transition, or capture a screenshot for human review. The default target is a loopback dev server (start it as a live background job, for example bash with background=true, then open http://127.0.0.1:PORT; a server started with '&' in a foreground bash call is terminated when that call returns); a public page requires browser.allowedHosts. Use it only when runtime/UI state is the question; for source questions prefer read/grep/structure. A successful act only means input was dispatched — call assert to verify the transition actually happened. To verify persistence across reload, act, open the same URL again, then observe/assert the restored state. Observation returns URL, title, bounded visible text, and per-selector facts; screenshots happen only on capture.",
		map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"operation"},
			"properties": map[string]any{
				"operation": map[string]any{
					"type":        "string",
					"enum":        []any{"open", "observe", "act", "assert", "capture", "close"},
					"description": "open a URL in the persistent session, observe current state, interact, assert a state transition, capture a screenshot, or close the session.",
				},
				"url": map[string]any{
					"type": "string", "minLength": 1,
					"description": "Absolute http/https URL for the open operation.",
				},
				"action": map[string]any{
					"type":        "string",
					"enum":        []any{"click", "press", "release", "type", "fill"},
					"description": "Interaction for the act operation. click presses and releases; press holds the mouse button on the selector until a later release on that control; type appends via keyboard input; fill replaces the value.",
				},
				"selector": map[string]any{
					"type": "string", "minLength": 1,
					"description": "One CSS selector for act and assert.",
				},
				"selectors": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "CSS selectors to include in an observe call (bounded).",
				},
				"text": map[string]any{
					"type":        "string",
					"description": "Text for type/fill actions.",
				},
				"kind": map[string]any{
					"type":        "string",
					"enum":        []any{"exists", "absent", "visible", "hidden", "text_equals", "text_contains", "text_not_contains", "value_equals", "attr_equals", "checked", "unchecked", "number_lt", "number_gt", "number_lte", "number_gte", "number_equals"},
					"description": "Assertion kind for the assert operation.",
				},
				"expected": map[string]any{
					"description": "Expected text/value/attribute (string) or number (for number_* kinds).",
				},
				"attr": map[string]any{
					"type": "string", "minLength": 1,
					"description": "Attribute name for attr_equals.",
				},
				"timeout_ms": map[string]any{
					"type": "integer", "minimum": 0, "maximum": float64(maxLiveAssertTimeout / time.Millisecond),
					"description": "Bound a state-transition assertion: poll the selector until the expected state holds or this window expires. Omit or use 0 for one immediate check; a bounded poll produces temporal evidence.",
				},
				"adversarial_kind": map[string]any{
					"type":        "string",
					"enum":        []any{"negative", "secrets", "scope", "transaction"},
					"description": "Optional classification for a negative assertion (absent, hidden, unchecked, text_not_contains). Default negative; use secrets for a no-leakage check, scope for no scope creep, or transaction for no out-of-transaction mutation.",
				},
			},
		},
		agent.Approval{Tier: agent.TierRead, Reason: "most live-browser operations only observe; act is refined to execution authority per call"},
	)
	// Execution-class, like verify: the capability runs a browser against a
	// live app. It is deliberately not ActionExternal — that class means
	// "external knowledge", and the planner withholds it unless the request
	// asks for the web, which hid this tool from local UI verification.
	tool.SetActionClasses(agent.ActionExecute)
	return tool
}

// SecurityCapability implements agent.CapabilityNamer. The default is the
// read capability; act refines per invocation below.
func (t *LiveBrowserTool) SecurityCapability() security.Capability {
	return security.CapabilityExternalBrowserRead
}

// SecurityCapabilityFor implements agent.InvocationCapabilityNamer. Acting
// on a live page is execution against the target application, not a
// repository write: FUZZ and BUILD may run it after approval, ASK may not.
// The operation comes from the model's call, but the classification is
// this trusted code's, never the model's.
func (t *LiveBrowserTool) SecurityCapabilityFor(args map[string]any) security.Capability {
	if op, _ := args["operation"].(string); op == "act" {
		return security.CapabilityExternalBrowserExecute
	}
	return security.CapabilityExternalBrowserRead
}

// Capability implements agent.CapabilityReporter so the semantic layer sees
// the same per-call tier the security gate enforces.
func (t *LiveBrowserTool) Capability(args map[string]any) agent.Tier {
	if t.SecurityCapabilityFor(args) == security.CapabilityExternalBrowserExecute {
		return agent.TierExec
	}
	return agent.TierRead
}

// CloseSessions terminates the persistent browser process, if any.
func (t *LiveBrowserTool) CloseSessions() {
	t.provider.close()
	t.clearDocumentState()
	t.notifySession()
}

// StopSession closes the live session and reports whether one was active.
// It is the human-invoked control behind /browser stop and an explicit
// "stop browser live" request; closing an already closed session is safe and
// returns false.
func (t *LiveBrowserTool) StopSession() bool {
	if t == nil || t.provider == nil {
		return false
	}
	active, _, _, _ := t.provider.sessionInfo()
	t.CloseSessions()
	return active
}

// noteOpenDocument records the URL of the document a successful open loaded.
// The next act or assert settles it; another open of the same URL before then
// is refused as redundant.
func (t *LiveBrowserTool) noteOpenDocument(rawURL string) {
	t.navMu.Lock()
	t.lastOpenURL = rawURL
	t.documentSettled = false
	t.navMu.Unlock()
}

// noteDocumentAction records an act or assert on the current document. Either
// is a real page event, so a later open is a deliberate reload rather than a
// repeated no-op.
func (t *LiveBrowserTool) noteDocumentAction() {
	t.navMu.Lock()
	t.documentSettled = true
	t.navMu.Unlock()
}

// clearDocumentState forgets the tracked document on close or retirement.
func (t *LiveBrowserTool) clearDocumentState() {
	t.navMu.Lock()
	t.lastOpenURL = ""
	t.documentSettled = false
	t.navMu.Unlock()
}

// redundantOpenFault reports why opening rawURL again is a repeated call. The
// provider session is authoritative for liveness: a retired session (target
// server stopped, browser exited, TTL elapsed) is allowed to open again.
func (t *LiveBrowserTool) redundantOpenFault(rawURL string) *liveFault {
	t.navMu.Lock()
	last, settled := t.lastOpenURL, t.documentSettled
	t.navMu.Unlock()
	if last == "" || settled {
		return nil
	}
	active, sessionURL, _, _ := t.provider.sessionInfo()
	if !active {
		t.clearDocumentState()
		return nil
	}
	openURL := sessionURL
	if openURL == "" {
		openURL = last
	}
	if !sameLiveURL(rawURL, last) && !sameLiveURL(rawURL, openURL) {
		return nil
	}
	return liveArgumentFault(
		"open %q is redundant: that page is already open in the live session. Do not call browser_live open again. "+
			"The next required step is browser_live act on a control (click, or press then release for a hold control), "+
			"observe the resulting state, and browser_live assert the expected transition; a re-open is only useful after an act or assert (for example to verify persistence across a reload)",
		openURL)
}

// sameLiveURL compares two absolute URLs by the parts the browser treats as
// the document address. The trailing slash difference between a typed origin
// and a parsed URL is not a new page.
func sameLiveURL(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == b {
		return true
	}
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	pathA, pathB := ua.Path, ub.Path
	if pathA == "" {
		pathA = "/"
	}
	if pathB == "" {
		pathB = "/"
	}
	return ua.Scheme == ub.Scheme && ua.Host == ub.Host && pathA == pathB &&
		ua.RawQuery == ub.RawQuery && ua.Fragment == ub.Fragment
}

// Execute implements agent.Tool.
func (t *LiveBrowserTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	started := time.Now()
	result := t.execute(ctx, args)
	// Publish the session the provider actually holds, so the human surface
	// never shows a live browser after a transport death or TTL expiry.
	t.notifySession()
	return withAudit(result, started, ctx)
}

// execute performs one live-browser operation and returns an unaudited result.
func (t *LiveBrowserTool) execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.Result{Text: fmt.Sprintf("browser_live: %v", err), IsError: true, FailureClass: agent.ToolFailureCancelled}
	}
	operation, err := strArg(args, "operation", "")
	if err != nil {
		return argumentError("operation: %v", err)
	}
	// Every provider-touching operation is one external capability call;
	// close is local process cleanup and stays free, matching the GET
	// browser's charge-at-fetch discipline.
	switch operation {
	case "open", "observe", "act", "assert", "capture":
		if ctx.Budget != nil {
			if err := admitExternal(ctx); err != nil {
				return exhaustedResult(err)
			}
		}
	}
	switch operation {
	case "open":
		rawURL, err := strArg(args, "url", "")
		if err != nil || strings.TrimSpace(rawURL) == "" {
			return argumentError("open requires a url argument")
		}
		if fault := t.redundantOpenFault(rawURL); fault != nil {
			return liveFaultResult(fault)
		}
		facts, fault := t.provider.open(ctx.Ctx, rawURL)
		if fault != nil {
			return liveFaultResult(fault)
		}
		// A new document is a new hypothesis: a failure observed before the
		// navigation says nothing about the page now loaded, and no interaction
		// has happened on this document yet.
		t.resetAssertStreak()
		t.clearInteraction()
		t.noteOpenDocument(facts.URL)
		return liveFactsResult("open", facts)
	case "observe":
		selectors, fault := t.selectorList(args)
		if fault != nil {
			return liveFaultResult(fault)
		}
		facts, fault := t.provider.observe(ctx.Ctx, selectors)
		if fault != nil {
			return liveFaultResult(fault)
		}
		return liveFactsResult("observe", facts)
	case "act":
		action, err := strArg(args, "action", "")
		if err != nil || action == "" {
			return argumentError("act requires an action (click, press, release, type, or fill)")
		}
		selector, err := strArg(args, "selector", "")
		if err != nil || strings.TrimSpace(selector) == "" {
			return argumentError("act requires a selector")
		}
		text := ""
		if action == "type" || action == "fill" {
			value, present := args["text"]
			str, isString := value.(string)
			if !present || !isString {
				return argumentError("act %s requires a text string argument", action)
			}
			text = str
		}
		before, after, fault := t.provider.act(ctx.Ctx, action, selector, text)
		if fault != nil {
			return liveFaultResult(fault)
		}
		// The page state may have changed even when the node's facts did
		// not, so the next assert is a new observation rather than a
		// repetition of the previous failure.
		t.resetAssertStreak()
		t.noteInteraction()
		t.noteDocumentAction()
		return liveActResult(action, selector, before, after)
	case "assert":
		return t.assert(ctx, args)
	case "capture":
		path, width, height, size, fault := t.provider.capture(ctx.Ctx)
		if fault != nil {
			return liveFaultResult(fault)
		}
		details := map[string]any{
			"operation": "capture", "evidence_level": 2,
			"screenshot_path": path, "width": width, "height": height, "bytes": size,
			// The tool reads bytes, not pixels. Recording that here keeps the
			// UI from presenting a captured file as a visual verdict.
			"pixels_inspected": false,
		}
		return agent.Result{
			Text:    fmt.Sprintf("screenshot captured: %s (%dx%d, %d bytes). Pixels were not inspected: a screenshot is human-review evidence, not a visual verdict. For a machine-checked visual claim, assert element state or use verify geometry/appearance checks.", path, width, height, size),
			Details: details,
		}
	case "close":
		t.provider.close()
		t.resetAssertStreak()
		t.clearInteraction()
		t.clearDocumentState()
		return agent.Result{
			Text:    "live browser session closed",
			Details: map[string]any{"operation": "close", "session_live": false},
		}
	default:
		return argumentError("unsupported operation %q; use open, observe, act, assert, capture, or close", operation)
	}
}

// assertSpec is the parsed assert invocation.
type assertSpec struct {
	selector string
	kind     string
	expected string
	number   float64
	attr     string
	timeout  time.Duration
}

const (
	// maxLiveAssertTimeout bounds a polled browser assertion. The bound keeps
	// a stuck page from holding a turn indefinitely; a state that has not
	// settled inside it is a real temporal failure, not a transient flake.
	maxLiveAssertTimeout = 30 * time.Second
	// liveAssertPollInterval is how often a bounded assertion re-observes the
	// selector until the expected state holds or the window expires.
	liveAssertPollInterval = 75 * time.Millisecond
)

// negativeAssertKind reports whether an assertion proves a negative property
// (absence or a forbidden value) rather than a positive state.
func negativeAssertKind(kind string) bool {
	switch kind {
	case "absent", "hidden", "unchecked", "text_not_contains":
		return true
	default:
		return false
	}
}

// assert evaluates one expectation against freshly observed facts. The
// comparison happens here, in Go, over the provider's raw facts: a failed
// expectation is target-app evidence (a verification failure), not a tool
// failure, and a passed one is behaviour evidence, not tool success.
func (t *LiveBrowserTool) assert(ctx agent.Context, args map[string]any) agent.Result {
	selector, err := strArg(args, "selector", "")
	if err != nil || strings.TrimSpace(selector) == "" {
		return argumentError("assert requires a selector")
	}
	kind, err := strArg(args, "kind", "")
	if err != nil || kind == "" {
		return argumentError("assert requires a kind")
	}
	spec := assertSpec{selector: selector, kind: kind}
	switch kind {
	case "exists", "absent", "visible", "hidden", "checked", "unchecked":
		// No expected value.
	case "text_equals", "text_contains", "text_not_contains", "value_equals":
		value, ok := args["expected"].(string)
		if !ok {
			return argumentError("assert kind %s requires a string expected value", kind)
		}
		spec.expected = value
	case "attr_equals":
		attr, err := strArg(args, "attr", "")
		if err != nil || strings.TrimSpace(attr) == "" {
			return argumentError("assert kind attr_equals requires an attr name")
		}
		value, ok := args["expected"].(string)
		if !ok {
			return argumentError("assert kind attr_equals requires a string expected value")
		}
		spec.attr, spec.expected = attr, value
	case "number_lt", "number_gt", "number_lte", "number_gte", "number_equals":
		number, ok := numberArg(args["expected"])
		if !ok {
			return argumentError("assert kind %s requires a numeric expected value", kind)
		}
		spec.number = number
	default:
		return argumentError("unsupported assert kind %q", kind)
	}
	if raw, present := args["timeout_ms"]; present && raw != nil {
		ms, ok := numberArg(raw)
		if !ok || ms < 0 || ms > float64(maxLiveAssertTimeout/time.Millisecond) {
			return argumentError("timeout_ms must be a number between 0 and %d", maxLiveAssertTimeout/time.Millisecond)
		}
		spec.timeout = time.Duration(ms * float64(time.Millisecond))
	}
	adversarialKind := contract.AdversarialNegative
	if raw, present := args["adversarial_kind"]; present && raw != nil {
		value, ok := raw.(string)
		if !ok {
			return argumentError("adversarial_kind must be a string")
		}
		adversarialKind = contract.AdversarialKind(strings.TrimSpace(value))
		if !adversarialKind.Valid() || adversarialKind == contract.AdversarialAny {
			return argumentError("adversarial_kind must be negative, secrets, scope, or transaction")
		}
		if !negativeAssertKind(kind) {
			return argumentError("adversarial_kind requires a negative assert kind (absent, hidden, unchecked, or text_not_contains)")
		}
	}

	started := time.Now()
	deadline := started.Add(spec.timeout)
	polls := 0
	var (
		facts         livePageFacts
		element       liveElementFacts
		verdict       string
		observed      string
		wanted        string
		firstObserved string
		firstFound    bool
	)
	for {
		polls++
		observedFacts, fault := t.provider.observe(ctx.Ctx, []string{selector})
		if fault != nil {
			return liveFaultResult(fault)
		}
		if len(observedFacts.Elements) != 1 {
			return liveFaultResult(liveTargetFault("selector %q produced no facts", selector))
		}
		facts = observedFacts
		element = observedFacts.Elements[0]
		verdict, observed, wanted = evaluateAssert(spec, element)
		if polls == 1 {
			firstObserved, firstFound = observed, element.Found
		}
		if verdict == "PASS" || spec.timeout <= 0 {
			break
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		wait := liveAssertPollInterval
		if remaining < wait {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		if ctx.Ctx == nil {
			<-timer.C
			continue
		}
		select {
		case <-ctx.Ctx.Done():
			timer.Stop()
			return liveFaultResult(liveTargetFault("assert wait interrupted: %v", ctx.Ctx.Err()))
		case <-timer.C:
		}
	}
	ended := time.Now()
	firstState := firstObserved
	if !firstFound {
		firstState = "missing"
	}
	finalState := observed
	if !element.Found {
		finalState = "missing"
	}
	var temporal *agent.TemporalEvidence
	if spec.timeout > 0 {
		temporal = &agent.TemporalEvidence{
			StartedAt: started,
			EndedAt:   ended,
			TimeoutMS: int64(spec.timeout / time.Millisecond),
			Polls:     polls,
			Settled:   verdict == "PASS",
			From:      firstState,
			To:        finalState,
		}
	}
	var adversarial *agent.AdversarialEvidence
	if negativeAssertKind(kind) {
		adversarial = &agent.AdversarialEvidence{
			Kind:   adversarialKind,
			Passed: verdict == "PASS",
			Detail: fmt.Sprintf("%s %s", kind, selector),
		}
	}
	tier := contract.VerificationTier("")
	if adversarial != nil {
		tier = contract.TierAdversarial
	} else if temporal != nil {
		tier = contract.TierTemporal
	}
	hits := t.noteAssert(selector, kind, wanted, observed, verdict)
	// An assert is an intervening observation: a later open is a deliberate
	// reload, not the repeated no-op this tool refuses.
	t.noteDocumentAction()
	// An assertion after a dispatched interaction observed a state
	// transition. The same assertion on a page that was only opened observed
	// rendering, so the two must not share a verification identity: completion
	// requires the stronger one when the request asks how a control behaves.
	modality := "state"
	if t.observeInteraction(verdict == "PASS") {
		modality = "interaction"
	}
	target := agent.TargetIdentity{Kind: "browser", Primary: selector, Modality: modality}
	details := map[string]any{
		"operation": "assert", "evidence_level": 1,
		"selector": selector, "kind": kind, "modality": modality,
		"url": facts.URL, "found": element.Found,
		"observed": observed, "expected": wanted,
		"element": elementFactsMap(element),
	}
	if spec.timeout > 0 {
		details["timeout_ms"] = spec.timeout / time.Millisecond
		details["polls"] = polls
		details["from"] = firstState
		details["to"] = finalState
	}
	if verdict == "PASS" {
		details["verdict"] = "PASS"
		// A passed assert is behaviour evidence: the runtime counts it as a
		// check after the last change, exactly like a verify plan. Without
		// this the BUILD → browser-verify loop stalled ("a change was
		// observed but no successful check followed it") even though the
		// transition had just been observed.
		text := fmt.Sprintf("ASSERT PASS %s %s: observed %q matches expectation %q on %s", kind, selector, observed, wanted, facts.URL)
		if temporal != nil {
			text += fmt.Sprintf(" within %dms after %d poll(s)", temporal.TimeoutMS, temporal.Polls)
		}
		return agent.Result{
			Text:     text,
			Details:  details,
			Verifies: true,
			Verification: &agent.VerificationEvidence{
				Command:     "browser_live assert",
				Check:       contract.CheckAny,
				Class:       agent.VerificationBehavioral,
				Tier:        tier,
				Temporal:    temporal,
				Adversarial: adversarial,
				Target:      target,
			},
		}
	}
	details["verdict"] = "FAIL"
	if hits > 1 {
		details["repeat"] = hits
	}
	text := fmt.Sprintf("ASSERT FAIL %s %s: observed %q, expected %q on %s — the interaction may have dispatched, but the expected state transition did not occur.\n%s",
		kind, selector, observed, wanted, facts.URL, elementFactsLine(element))
	if temporal != nil && temporal.Polls > 1 {
		text += fmt.Sprintf("\nThe bounded observation window (%dms) expired after %d poll(s); the expected state did not settle.", temporal.TimeoutMS, temporal.Polls)
	}
	if advice := assertFailureAdvice(spec, element, hits); advice != "" {
		text += "\n" + advice
	}
	return agent.Result{
		Text:         text,
		Details:      details,
		IsError:      true,
		FailureClass: agent.ToolFailureVerification,
		Diagnosis: &agent.VerificationEvidence{
			Command:     "browser_live assert",
			Class:       agent.VerificationBehavioral,
			Tier:        tier,
			Temporal:    temporal,
			Adversarial: adversarial,
			Target:      target,
		},
	}
}

// noteInteraction records a dispatched interaction. The next assertion is
// observed as a state transition rather than a rendering fact.
func (t *LiveBrowserTool) noteInteraction() {
	t.assertMu.Lock()
	t.interactionPending = true
	t.assertMu.Unlock()
}

// clearInteraction forgets a pending interaction on navigation or close.
func (t *LiveBrowserTool) clearInteraction() {
	t.assertMu.Lock()
	t.interactionPending = false
	t.assertMu.Unlock()
}

// observeInteraction reports whether this assertion observed a dispatched
// interaction. A pass consumes the transition: the next assertion needs its
// own action. A failing assertion keeps it pending, because the control may be
// retried and the same transition is still the subject.
func (t *LiveBrowserTool) observeInteraction(passed bool) bool {
	t.assertMu.Lock()
	defer t.assertMu.Unlock()
	pending := t.interactionPending
	if passed {
		t.interactionPending = false
	}
	return pending
}

// noteAssert records an assert outcome and returns how many times this exact
// failure has been observed with no intervening navigation or interaction.
// A pass clears the streak: the state moved, so the next failure is new
// evidence rather than a repetition. The count is presentation/diagnosis
// only — it never changes the verdict, the failure class, or evidence.
func (t *LiveBrowserTool) noteAssert(selector, kind, expected, observed, verdict string) int {
	t.assertMu.Lock()
	defer t.assertMu.Unlock()
	if verdict == "PASS" {
		t.assertKey, t.assertHits = "", 0
		return 0
	}
	key := selector + "\x00" + kind + "\x00" + expected + "\x00" + observed
	if key != t.assertKey {
		t.assertKey, t.assertHits = key, 1
		return 1
	}
	t.assertHits++
	return t.assertHits
}

// resetAssertStreak forgets the previous failure. It runs on every event that
// can change what the page should be expected to do.
func (t *LiveBrowserTool) resetAssertStreak() {
	t.assertMu.Lock()
	t.assertKey, t.assertHits = "", 0
	t.assertMu.Unlock()
}

// assertFailureAdvice names the diagnosis a model is most likely to miss from
// the bare observed/expected pair. It uses only the facts the page returned:
// no guess about the application's implementation.
func assertFailureAdvice(spec assertSpec, element liveElementFacts, repeated int) string {
	var notes []string
	if element.Found && strings.TrimSpace(element.Text) == "" &&
		(spec.kind == "text_equals" || spec.kind == "text_contains") {
		notes = append(notes, fmt.Sprintf("%s exists but its text is empty; the message may be written to a child or sibling node, or the handler that writes it may not have run.", spec.selector))
	}
	if repeated > 1 {
		notes = append(notes, fmt.Sprintf("This is identical failure #%d with no intervening interaction; repeating the request cannot change the observed state. Inspect the page code that should perform the transition, or observe the node that receives the change, then act and assert the new state.", repeated))
	}
	return strings.Join(notes, " ")
}

func evaluateAssert(spec assertSpec, element liveElementFacts) (verdict, observed, wanted string) {
	found := element.Found
	switch spec.kind {
	case "exists":
		observed, wanted = strconv.FormatBool(found), "true"
	case "absent":
		observed, wanted = strconv.FormatBool(found), "false"
	case "visible":
		observed, wanted = strconv.FormatBool(found && element.Visible), "true"
	case "hidden":
		observed, wanted = strconv.FormatBool(!found || !element.Visible), "true"
	case "text_equals":
		observed, wanted = element.Text, spec.expected
	case "text_contains":
		observed, wanted = element.Text, spec.expected
	case "text_not_contains":
		observed, wanted = element.Text, spec.expected
	case "value_equals":
		observed, wanted = element.Value, spec.expected
	case "attr_equals":
		observed, wanted = element.Attributes[spec.attr], spec.expected
	case "checked":
		observed, wanted = strconv.FormatBool(element.Checked), "true"
	case "unchecked":
		observed, wanted = strconv.FormatBool(element.Checked), "false"
	default: // number_*
		observed = firstNumber(element.Value)
		if observed == "" {
			observed = firstNumber(element.Text)
		}
		wanted = strconv.FormatFloat(spec.number, 'g', -1, 64)
	}
	if !found && spec.kind != "absent" && spec.kind != "hidden" {
		return "FAIL", observed, wanted
	}
	switch spec.kind {
	case "exists", "visible", "checked":
		observedB, _ := strconv.ParseBool(observed)
		return passFail(observedB), observed, wanted
	case "absent":
		return passFail(!found), observed, wanted
	case "hidden":
		return passFail(observed == "true"), observed, wanted
	case "unchecked":
		return passFail(!element.Checked), observed, wanted
	case "text_equals", "value_equals", "attr_equals":
		return passFail(observed == wanted), observed, wanted
	case "text_contains":
		return passFail(strings.Contains(observed, wanted)), observed, wanted
	case "text_not_contains":
		return passFail(!strings.Contains(observed, wanted)), observed, wanted
	default:
		value, err := strconv.ParseFloat(strings.TrimSpace(observed), 64)
		if err != nil {
			return "FAIL", observed, wanted
		}
		var ok bool
		switch spec.kind {
		case "number_lt":
			ok = value < spec.number
		case "number_gt":
			ok = value > spec.number
		case "number_lte":
			ok = value <= spec.number
		case "number_gte":
			ok = value >= spec.number
		case "number_equals":
			ok = value == spec.number
		}
		return passFail(ok), observed, wanted
	}
}

func passFail(ok bool) string {
	if ok {
		return "PASS"
	}
	return "FAIL"
}

// firstNumber extracts the first integer-or-decimal token from s, so a
// counter rendered as "HP 40" or "40 / 100" can be asserted numerically.
func firstNumber(s string) string {
	start := -1
	for i, r := range s {
		if r >= '0' && r <= '9' {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 && (r == '.' || r == ',') {
			continue
		}
		if start >= 0 {
			return strings.TrimRight(s[start:i], ".,")
		}
	}
	if start >= 0 {
		return strings.TrimRight(s[start:], ".,")
	}
	return ""
}

func numberArg(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case string:
		number, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return number, err == nil
	}
	return 0, false
}

// selectorList parses and bounds the observe selectors argument.
func (t *LiveBrowserTool) selectorList(args map[string]any) ([]string, *liveFault) {
	raw, present := args["selectors"]
	if !present || raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, liveArgumentFault("selectors must be an array of strings")
	}
	if len(list) > t.Config.MaxSelectors {
		return nil, liveArgumentFault("selectors has %d entries; the bound is %d", len(list), t.Config.MaxSelectors)
	}
	selectors := make([]string, 0, len(list))
	for _, item := range list {
		selector, ok := item.(string)
		if !ok || strings.TrimSpace(selector) == "" {
			return nil, liveArgumentFault("every selector must be a non-empty string")
		}
		selectors = append(selectors, selector)
	}
	return selectors, nil
}

// liveFaultResult shapes a provider fault into Ohgo's result taxonomy:
// argument faults are request-level rejections, target faults are
// request-level with a healthy capability, transport/start faults are
// capability faults the failure ledger already knows how to bound.
func liveFaultResult(fault *liveFault) agent.Result {
	result := agent.Result{
		Text:                  fault.message,
		Details:               map[string]any{"operation": "browser_live", "failure_class": fault.class},
		FailureClass:          fault.class,
		FailureStateDependent: fault.stateDependent,
	}
	switch fault.class {
	case agent.ToolFailureInvalidArgument:
		result.IsError = true
		result.Text = "browser_live: invalid argument: " + fault.message
		// Reuse the canonical request-level shape so the failure ledger
		// counts the identical repeat without poisoning capability health.
		return argumentError("%s", fault.message)
	case agent.ToolFailureInvalidTarget:
		result.IsError = true
		result.Text = fault.message
		return targetError("%s", fault.message)
	}
	result.IsError = true
	result.FailureRetryable = fault.retryable
	return result
}

func liveFactsResult(operation string, facts livePageFacts) agent.Result {
	var b strings.Builder
	fmt.Fprintf(&b, "url: %s\ntitle: %s\n", facts.URL, facts.Title)
	if facts.Text != "" {
		fmt.Fprintf(&b, "text: %s\n", facts.Text)
	}
	for _, element := range facts.Elements {
		writeElementFacts(&b, element)
		b.WriteString("\n")
	}
	details := map[string]any{
		"operation": operation, "evidence_level": 1,
		"url": facts.URL, "title": facts.Title, "text": facts.Text,
		"elements": facts.Elements, "element_count": len(facts.Elements),
	}
	result := agent.Result{Text: strings.TrimRight(b.String(), "\n"), Details: details}
	// open and observe are live browser observations of the current final
	// document (URL, title, visible text, element facts). The answer audit
	// treats a rendered-content claim as behavioral evidence, so an
	// observation that actually followed the last change must carry that
	// evidence instead of leaving the run in "verification missing". The
	// runtime stamps SourceHash when this outcome is the last verification and
	// invalidates it positionally when a later mutation follows, so a stale
	// observation cannot ride across an edit. act and capture are not
	// evidence: a dispatched input is not proof a transition happened, and a
	// screenshot's pixels are not inspected.
	if operation == "open" || operation == "observe" {
		result.Verifies = true
		result.Verification = &agent.VerificationEvidence{
			Command: "browser_live " + operation,
			Check:   contract.CheckAny,
			Class:   agent.VerificationBehavioral,
			Target: agent.TargetIdentity{
				Kind:     "browser",
				Primary:  strings.TrimSpace(facts.URL),
				Modality: "page",
			},
		}
	}
	return result
}

// writeElementFacts writes one selector's observable state. The fact set is
// the evidence contract for observe, act, and assert, so every caller must
// describe the same element the same way.
func writeElementFacts(b *strings.Builder, element liveElementFacts) {
	fmt.Fprintf(b, "element %s found=%v visible=%v", element.Selector, element.Found, element.Visible)
	if element.Text != "" {
		fmt.Fprintf(b, " text=%q", element.Text)
	}
	if element.Value != "" {
		fmt.Fprintf(b, " value=%q", element.Value)
	}
	if element.Checked {
		b.WriteString(" checked=true")
	}
	if element.Disabled {
		b.WriteString(" disabled=true")
	}
	if len(element.Attributes) > 0 {
		keys := make([]string, 0, len(element.Attributes))
		for k := range element.Attributes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%q", k, element.Attributes[k]))
		}
		fmt.Fprintf(b, " attrs[%s]", strings.Join(parts, " "))
	}
}

// elementFactsLine renders one element on a single line for a diagnosis.
func elementFactsLine(element liveElementFacts) string {
	var b strings.Builder
	writeElementFacts(&b, element)
	return b.String()
}

// elementFactsMap is the structured form of one element's facts, shared by
// act's before/after and assert's observed element so the UI can render the
// same state the model was given.
func elementFactsMap(e liveElementFacts) map[string]any {
	return map[string]any{
		"selector": e.Selector, "found": e.Found, "visible": e.Visible,
		"text": e.Text, "value": e.Value, "checked": e.Checked, "disabled": e.Disabled,
		"attributes": e.Attributes,
	}
}

func liveActResult(action, selector string, before, after liveElementFacts) agent.Result {
	details := map[string]any{
		"operation": "act", "evidence_level": 1,
		"action": action, "selector": selector,
		"before": elementFactsMap(before), "after": elementFactsMap(after),
		"dispatched": true,
	}
	return agent.Result{
		Text:    fmt.Sprintf("act %s on %s dispatched (before text=%q value=%q; after text=%q value=%q). Dispatch is not proof the transition happened: assert the expected state.", action, selector, before.Text, before.Value, after.Text, after.Value),
		Details: details,
	}
}
