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
//
// The refusal is a control decision about this plan, not a failed capability:
// the endpoint probe runs again on the next call, so a model that stops the
// holder (often a server its own earlier command started) must be allowed to
// replay the identical plan.
func TestVerifyToolRefusesReadinessPortOwnedByAnotherProcess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "another project's server")
	}))
	defer server.Close()

	args := map[string]any{
		"service": map[string]any{
			"command": "sleep 30",
			"readiness": map[string]any{
				"kind": "http", "url": server.URL,
			},
		},
		"checks": []any{map[string]any{
			"kind": "http", "url": server.URL, "contains": []any{"another project's server"},
		}},
	}
	tool := NewVerifyTool(t.TempDir())
	result := tool.Execute(agent.Context{Ctx: context.Background()}, args)
	if !result.IsError {
		t.Fatalf("a stale readiness endpoint passed as this service's verification: %s", result.Text)
	}
	if !result.Refused {
		t.Fatalf("the ownership refusal was recorded as a capability failure: %s", result.Text)
	}
	if result.FailureClass != "" {
		t.Fatalf("failure class = %q, want none for a control refusal", result.FailureClass)
	}
	for _, want := range []string{"already accepting connections", "did not advertise", "omit the service block", server.URL} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("refusal did not contain %q: %s", want, result.Text)
		}
	}
}
