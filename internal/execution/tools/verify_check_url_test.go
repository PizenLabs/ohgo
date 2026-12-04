//go:build !windows

package tools

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A check that names the page as a path belongs to the service the plan just
// started. The recorded run wrote "index.html", the browser path reported a
// missing scheme as an unsupported browser, and the model stopped attempting
// page checks at all; the motion requirement was never observed.
func TestVerifyToolResolvesRelativeCheckURLAgainstTheService(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "relative check resolved")
	}))
	defer server.Close()

	result := NewVerifyTool(t.TempDir()).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"service": map[string]any{
			"command": fmt.Sprintf("sh -c 'echo %s; sleep 30'", server.URL),
			"readiness": map[string]any{
				"kind": "output", "expect": server.URL,
			},
		},
		"checks": []any{map[string]any{
			"kind": "http", "url": "index.html", "contains": []any{"relative check resolved"},
		}},
	})
	if result.IsError {
		t.Fatalf("a relative page path was not resolved against the service: %s", result.Text)
	}
	if !result.Verifies {
		t.Fatalf("the resolved check did not produce verification evidence: %s", result.Text)
	}
	if !strings.Contains(result.Text, server.URL+"/index.html") {
		t.Fatalf("the check text does not name the resolved target: %s", result.Text)
	}
}

// A malformed check target is a plan error, not an unavailable browser. When
// both shared UNSUPPORTED, a scheme-less URL read as "no browser is available"
// and the run never tried the check that its contract required.
func TestVerifyToolReportsMalformedBrowserURLAsAPlanError(t *testing.T) {
	result := NewVerifyTool(t.TempDir()).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser", "url": "index.html",
		}},
	})
	if !result.IsError {
		t.Fatalf("a scheme-less browser target passed: %s", result.Text)
	}
	if result.FailureClass != agent.ToolFailureInvalidArgument {
		t.Fatalf("failure class = %q, want %q; text: %s", result.FailureClass, agent.ToolFailureInvalidArgument, result.Text)
	}
	for _, want := range []string{"not a loopback http(s) URL", "{url}/index.html"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("the plan error did not name %q: %s", want, result.Text)
		}
	}
}
