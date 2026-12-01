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

// A declared service must own its readiness endpoint. When something already
// listens there and the service never advertises that endpoint, readiness and
// checks would observe the other process: a stale server or another project's
// port would become a false pass for this workspace.
func TestVerifyToolRefusesReadinessPortOwnedByAnotherProcess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "another project's server")
	}))
	defer server.Close()

	result := NewVerifyTool(t.TempDir()).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"service": map[string]any{
			"command": "sleep 30",
			"readiness": map[string]any{
				"kind": "http", "url": server.URL,
			},
		},
		"checks": []any{map[string]any{
			"kind": "http", "url": server.URL, "contains": []any{"another project's server"},
		}},
	})
	if !result.IsError {
		t.Fatalf("a stale readiness endpoint passed as this service's verification: %s", result.Text)
	}
	if result.FailureClass != agent.ToolFailureStart {
		t.Fatalf("failure class = %q, want %q; text: %s", result.FailureClass, agent.ToolFailureStart, result.Text)
	}
	if !strings.Contains(result.Text, "already accepting connections") ||
		!strings.Contains(result.Text, "did not advertise") {
		t.Fatalf("refusal did not name the stale endpoint: %s", result.Text)
	}
}
