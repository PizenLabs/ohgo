//go:build !windows

package tools

import (
	"context"
	"encoding/json"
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
	// The refusal is a control decision, so the model must be able to act on
	// it directly. The retry keeps the same assertions and drops the service
	// block; it never claims the process the plan did not start.
	const marker = "retry without the service block:\n"
	index := strings.Index(result.Text, marker)
	if index < 0 {
		t.Fatalf("refusal offered no service-less retry: %s", result.Text)
	}
	var retry map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(result.Text[index+len(marker):])), &retry); err != nil {
		t.Fatalf("retry is not a verification plan: %v\n%s", err, result.Text[index+len(marker):])
	}
	if _, hasService := retry["service"]; hasService {
		t.Fatalf("retry still declares a service: %+v", retry)
	}
	checks, _ := retry["checks"].([]any)
	if len(checks) != 1 {
		t.Fatalf("retry checks = %+v, want the original check", retry["checks"])
	}
	check, _ := checks[0].(map[string]any)
	if check["kind"] != "http" || check["url"] != server.URL {
		t.Fatalf("retry check = %+v, want the original absolute URL", check)
	}
}

// The refusal's retry plan must preserve the assertions the model actually
// wrote, including a service-relative page URL and the motion selector. This is
// the recorded failure shape: a motion check that never ran because the service
// block named an already-serving port.
func TestVerifyRetryWithoutServiceKeepsRelativeMotionCheck(t *testing.T) {
	args := map[string]any{"checks": []any{map[string]any{
		"kind": "browser",
		"url":  "{url}/index.html",
		"motion": map[string]any{
			"selector": ".projects__track",
		},
	}}}
	retry, ok := verifyRetryWithoutService(args, "127.0.0.1:8765")
	if !ok {
		t.Fatal("the motion check was not renderable as a service-less retry")
	}
	var plan map[string]any
	if err := json.Unmarshal([]byte(retry), &plan); err != nil {
		t.Fatalf("retry is not JSON: %v\n%s", err, retry)
	}
	if _, hasService := plan["service"]; hasService {
		t.Fatalf("retry still declares a service: %+v", plan)
	}
	checks, _ := plan["checks"].([]any)
	check, _ := checks[0].(map[string]any)
	if check["url"] != "http://127.0.0.1:8765/index.html" {
		t.Fatalf("retry URL = %v, want the endpoint page", check["url"])
	}
	motion, _ := check["motion"].(map[string]any)
	if motion["selector"] != ".projects__track" {
		t.Fatalf("retry motion = %+v, want the original selector", motion)
	}
}

func TestVerifyRetryWithoutServiceRewritesServiceRelativeURLs(t *testing.T) {
	cases := map[string]string{
		"":                      "http://127.0.0.1:8765/",
		"index.html":            "http://127.0.0.1:8765/index.html",
		"/index.html":           "http://127.0.0.1:8765/index.html",
		"{url}/index.html":      "http://127.0.0.1:8765/index.html",
		"http://127.0.0.1:9000": "http://127.0.0.1:9000",
	}
	for raw, want := range cases {
		if got := absoluteVerifyRetryURL(raw, "http://127.0.0.1:8765"); got != want {
			t.Fatalf("absoluteVerifyRetryURL(%q) = %q, want %q", raw, got, want)
		}
	}
}
