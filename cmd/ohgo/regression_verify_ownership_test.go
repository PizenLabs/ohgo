package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// regressionOwnershipRequest is the recorded request whose run ended
// UNRESOLVED/verification_not_established: the change was applied, the model
// served the page by hand, and every verify plan declared a service for the
// endpoint the hand-started server already owned.
const regressionOwnershipRequest = "Currently, the project display section overflows the screen; I would like it to be aligned with the website's layout for a more refined look?"

// verifiedSiteFixture writes the page the stale endpoint serves. The HTTP check
// in the scripted plan asserts this body, so a passing check is a real
// behavioral observation of the running page.
func verifiedSiteFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{
		"index.html": "<!doctype html><html><body><nav></nav><main><section class=\"projects\">ok</section></main></body></html>",
		"styles.css": "body{margin:0}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// ownedServicePlan is the plan shape the recorded run repeated: it declares a
// service that cannot own the endpoint because the run's own hand-started
// server is already listening. Each call rebuilds the map so the two proposals
// are byte-identical without sharing mutable state.
func ownedServicePlan(endpoint string) map[string]any {
	return map[string]any{
		"service": map[string]any{
			"command": "sleep 30",
			"readiness": map[string]any{
				"kind": "http",
				"url":  endpoint + "/index.html",
			},
		},
		"checks": []any{map[string]any{
			"kind": "http", "url": endpoint + "/index.html", "contains": []any{"ok"},
		}},
	}
}

// TestRegressionVerifyOwnershipRefusalKeepsTheRetryAvailable is the recorded
// failure: the endpoint a prior bash call started was refused as "a process
// this plan does not own", the refusal was recorded as a non-retryable
// execution failure, and the runtime then refused the identical plan from that
// memory even after the model had stopped the holder. The verification window
// closed with the change unverified. A refusal about a precondition the tool
// re-probes on every call cannot be remembered as a capability failure.
func TestRegressionVerifyOwnershipRefusalKeepsTheRetryAvailable(t *testing.T) {
	root := verifiedSiteFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "<!doctype html><section class=\"projects\">ok</section>")
	}))
	defer server.Close()

	intent := workspace.BuildIntentContract(regressionOwnershipRequest)
	if intent.Kind != workspace.ObjectiveMutation {
		t.Fatalf("fixture intent = %s, want mutation", intent.Kind)
	}
	facts := cognition.ProbeFacts(root)
	read := &countingTool{inner: tools.NewReadTool(root)}
	write := &countingTool{inner: tools.NewWriteTool(root)}
	verify := &countingTool{inner: tools.NewVerifyTool(root)}

	script := []ai.AssistantMessage{
		callTurn("read-1", "read", map[string]any{"path": "index.html"}),
		callTurn("write-1", "write", map[string]any{
			"path":    "styles.css",
			"content": "body{margin:0}\n.projects{max-width:1200px;margin-inline:auto;padding-inline:2.5rem}\n",
		}),
		// The declaration cannot own the endpoint the run already serves.
		callTurn("verify-1", "verify", ownedServicePlan(server.URL)),
		// The recorded recovery: stop the hand-started server.
		callTurn("bash-1", "bash", map[string]any{"command": "true"}),
		// The identical plan must be executed and refused again, never
		// refused from the failure ledger.
		callTurn("verify-2", "verify", ownedServicePlan(server.URL)),
		callTurn("bash-2", "bash", map[string]any{"command": "true"}),
		// The recovery the refusal names: no service block, the running
		// endpoint named in the check.
		callTurn("verify-3", "verify", map[string]any{
			"checks": []any{map[string]any{
				"kind": "http", "url": server.URL + "/index.html", "contains": []any{"ok"},
			}},
		}),
		finalAnswer("The projects section is aligned with the site container; the served page reports ok."),
	}
	stream, _ := countingStream(script, finalAnswer("The change is complete and verified against the served page."))

	opts := options{root: root, settings: config.Default(), autoApprove: true}
	opts.setAuthority(workspace.Build)
	loop, err := agent.New(agent.Config{
		Model:     catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:    stream,
		Tools:     []agent.Tool{read, write, verify, tools.NewBashTool(root)},
		Authorize: opts.newSecurityGate(nil),
		MaxTurns:  40,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	shape := cognition.BuildShape(intent, cognition.ShapeParams{
		Authority: "build",
		Facts:     facts,
		Budget:    cognition.BudgetShapeFrom(loop.Budget().Snapshot()),
	})
	projector := cognition.NewProjector(shape, cognition.NewEvidenceState(), facts)
	// This regression exercises two refused service plans and two recovery
	// commands before the successful check; keep the verification window wide
	// enough that the retry-availability contract, not the default cap, is
	// what the test measures.
	projector.Options.VerificationTurns = 8
	loop.SetGrounding(intent.Grounding)
	loop.SetProjectionHook(projector.Project)

	turns, runErr := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: regressionOwnershipRequest}})
	if runErr != nil && !errors.Is(runErr, agent.ErrTaskBlocked) {
		t.Fatalf("Run: %v", runErr)
	}

	executed := verify.invoked()
	if len(executed) != 3 {
		t.Fatalf("verify executed %d time(s), want 3; the identical retry was refused from failure memory", len(executed))
	}
	var results []agent.Result
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.ToolName == "verify" {
				results = append(results, outcome.Result)
			}
		}
	}
	if len(results) != 3 {
		t.Fatalf("verify produced %d result(s), want 3: %+v", len(results), results)
	}
	for i := range 2 {
		if !results[i].Refused {
			t.Fatalf("verify #%d was not a control refusal: %+v", i+1, results[i])
		}
		if !strings.Contains(results[i].Text, "already accepting connections") {
			t.Fatalf("verify #%d did not report the foreign endpoint: %s", i+1, results[i].Text)
		}
		if !strings.Contains(results[i].Text, "omit the service block") {
			t.Fatalf("verify #%d did not name the recovery: %s", i+1, results[i].Text)
		}
	}
	if !results[2].Verifies || results[2].IsError {
		t.Fatalf("the checks-only plan did not verify the running page: %+v", results[2])
	}
}
