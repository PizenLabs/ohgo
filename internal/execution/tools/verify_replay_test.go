package tools

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func verifyReplayPlanArgs(port int, label string) map[string]any {
	return map[string]any{
		"service": map[string]any{
			"command": fmt.Sprintf("python3 -m http.server %d", port),
			"readiness": map[string]any{
				"kind": "http",
				"url":  fmt.Sprintf("http://127.0.0.1:%d/", port),
			},
		},
		"checks": []any{map[string]any{
			"kind":     "browser",
			"name":     label,
			"url":      fmt.Sprintf("http://127.0.0.1:%d/index.html", port),
			"contains": []any{"Andrey Ng", "OpenCode"},
		}},
	}
}

// A restarted service port and a renamed check label are presentation details,
// not a new verification proposition. Their signature must stay identical so
// the replay cache cannot be bypassed by changing the port or label.
func TestVerifySignatureFoldsPortAndCheckLabel(t *testing.T) {
	tool := NewVerifyTool(t.TempDir())
	first, ok := tool.VerificationSignature(verifyReplayPlanArgs(5173, "portfolio renders"))
	if !ok {
		t.Fatal("the first plan had no signature")
	}
	second, ok := tool.VerificationSignature(verifyReplayPlanArgs(5174, "portfolio renders fresh 5174"))
	if !ok {
		t.Fatal("the restarted plan had no signature")
	}
	if first != second {
		t.Fatalf("signature changed across port/label variation:\nfirst  = %s\nsecond = %s", first, second)
	}

	changed := verifyReplayPlanArgs(5174, "portfolio renders fresh 5174")
	checks := changed["checks"].([]any)
	checks[0].(map[string]any)["contains"] = []any{"Different assertion"}
	third, ok := tool.VerificationSignature(changed)
	if !ok {
		t.Fatal("the changed plan had no signature")
	}
	if third == first {
		t.Fatal("a changed assertion shared the passing plan's signature")
	}
}

// The recorded report: after a passing plan, changing the server port and the
// check label re-executed the plan against unchanged source. The loop must
// replay the recorded pass instead of starting a second service.
func TestVerifyReplayIsNotBypassedByPortOrLabelChange(t *testing.T) {
	var firstHits, secondHits atomic.Int64
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		firstHits.Add(1)
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secondHits.Add(1)
		http.Error(w, "changed port re-executed the plan", http.StatusInternalServerError)
	}))
	defer second.Close()

	tool := NewVerifyTool(t.TempDir())
	call := func(id, url, label string) ai.AssistantMessage {
		return ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.ToolCall{
				ID: id, Name: "verify", Arguments: map[string]any{
					"checks": []any{map[string]any{
						"kind": "http", "name": label, "url": url, "contains": []any{"ok"},
					}},
				},
			}},
			StopReason: ai.StopToolUse,
		}
	}
	turns := replayLoopForTest(t, tool,
		call("verify-1", first.URL, "page loads"),
		call("verify-2", second.URL, "page loads fresh 5174"),
	)
	if len(turns) < 2 || len(turns[1].Results) != 1 {
		t.Fatalf("turns = %+v, want two verification outcomes", turns)
	}
	firstResult := turns[0].Results[0].Result
	if firstResult.IsError || !firstResult.Verifies {
		t.Fatalf("the first plan did not pass: %+v", firstResult)
	}
	secondResult := turns[1].Results[0].Result
	if !secondResult.Reused {
		t.Fatalf("a port/label change bypassed the replay cache: %+v", secondResult)
	}
	if got := firstHits.Load(); got != 1 {
		t.Fatalf("first server hits = %d, want 1", got)
	}
	if got := secondHits.Load(); got != 0 {
		t.Fatalf("the restarted-port plan re-executed %d time(s)", got)
	}
}
