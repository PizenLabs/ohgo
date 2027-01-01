package tools

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func TestEvaluateAssertTextNotContains(t *testing.T) {
	spec := assertSpec{kind: "text_not_contains", expected: "SECRET"}
	passed, observed, wanted := evaluateAssert(spec, liveElementFacts{Found: true, Text: "visible page text"})
	if passed != "PASS" || observed != "visible page text" || wanted != "SECRET" {
		t.Fatalf("text_not_contains(clean) = %s observed=%q wanted=%q, want PASS", passed, observed, wanted)
	}
	failed, _, _ := evaluateAssert(spec, liveElementFacts{Found: true, Text: "leaked SECRET token"})
	if failed != "FAIL" {
		t.Fatalf("text_not_contains(clean) with secret = %s, want FAIL", failed)
	}
	missing, _, _ := evaluateAssert(spec, liveElementFacts{Found: false, Text: ""})
	if missing != "FAIL" {
		t.Fatalf("text_not_contains without the target = %s, want FAIL (a missing node cannot prove its text clean)", missing)
	}
}

func TestLiveAssertRejectsInvalidTimeoutBeforeLaunch(t *testing.T) {
	tool := NewLiveBrowserTool(LiveBrowserConfig{})
	defer tool.CloseSessions()
	result := liveCall(tool, map[string]any{
		"operation": "assert", "selector": "#x", "kind": "exists", "timeout_ms": float64(-1),
	})
	if !result.IsError || result.FailureClass != agent.ToolFailureInvalidArgument {
		t.Fatalf("negative timeout result = error %t class %q, want invalid argument", result.IsError, result.FailureClass)
	}
}

// A bounded assertion polls until the expected transition settles; its
// verification evidence carries a valid temporal window instead of a single
// discrete snapshot.
//
// The transition is tied to the observation read rather than a wall-clock
// timeout: under a loaded machine the first poll could arrive after a 150ms
// page timer and pass on Polls:1, which made this test flaky.
func TestBoundedAssertPollsUntilStateSettles(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><body><div id="state">idle</div>`+
			`<script>var reads=0;Object.defineProperty(document.getElementById('state'),'innerText',`+
			`{get:function(){return reads++===0?'idle':'ready';}});</script>`+
			`</body></html>`)
	}))
	defer server.Close()
	tool := liveTestTool(t, LiveBrowserConfig{})
	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	result := liveCall(tool, map[string]any{
		"operation": "assert", "selector": "#state", "kind": "text_contains", "expected": "ready",
		"timeout_ms": float64(2000),
	})
	if result.IsError {
		t.Fatalf("bounded assert failed: %s", result.Text)
	}
	if result.Verification == nil || result.Verification.Temporal == nil {
		t.Fatalf("bounded assert carried no temporal evidence: %+v", result.Verification)
	}
	temporal := result.Verification.Temporal
	if !temporal.Valid() || temporal.Polls < 2 || temporal.TimeoutMS != 2000 || temporal.From == temporal.To {
		t.Fatalf("temporal evidence = %+v, want a bounded, polled, settled transition", temporal)
	}
	if result.Verification.Tier != contract.TierTemporal {
		t.Fatalf("verification tier = %q, want temporal", result.Verification.Tier)
	}
}

func TestNegativeAssertCarriesAdversarialEvidence(t *testing.T) {
	server := liveTestApp(t)
	tool := liveTestTool(t, LiveBrowserConfig{})
	if result := liveCall(tool, map[string]any{"operation": "open", "url": server.URL + "/"}); result.IsError {
		t.Fatalf("open failed: %s", result.Text)
	}
	result := liveCall(tool, map[string]any{
		"operation": "assert", "selector": "#hp", "kind": "text_not_contains", "expected": "SECRET",
		"adversarial_kind": "secrets",
	})
	if result.IsError {
		t.Fatalf("negative assert failed: %s", result.Text)
	}
	if result.Verification == nil || result.Verification.Adversarial == nil ||
		!result.Verification.Adversarial.Passed || result.Verification.Adversarial.Kind != contract.AdversarialSecrets {
		t.Fatalf("negative assert evidence = %+v, want passed adversarial secret evidence", result.Verification)
	}
	// The classification is only valid on a negative assertion; attaching it
	// to a positive assertion would mislabel what was observed.
	invalid := liveCall(tool, map[string]any{
		"operation": "assert", "selector": "#hp", "kind": "exists", "adversarial_kind": "secrets",
	})
	if !invalid.IsError || invalid.FailureClass != agent.ToolFailureInvalidArgument {
		t.Fatalf("positive assert with adversarial_kind = error %t class %q, want invalid argument", invalid.IsError, invalid.FailureClass)
	}
}
