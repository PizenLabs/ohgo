package agent_test

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

func TestInteractionBlockedByEnvironmentRequiresMatchingInteractionReason(t *testing.T) {
	turns := []agent.Turn{{Results: []agent.ToolOutcome{{
		ToolName: "browser_live",
		Result: agent.Result{
			Text:         "no headless browser is available",
			FailureClass: agent.ToolFailureEnvironmentUnavailable,
			IsError:      true,
		},
	}}}}
	reason := "the changed source implements stateful UI controls (app.js) but no live interaction assertion verified their state transition; use browser_live to act on a control and assert the resulting state"
	detail, blocked := agent.InteractionBlockedByEnvironment(reason, turns)
	if !blocked || !strings.Contains(detail, "no headless browser") {
		t.Fatalf("blocked=%v detail=%q", blocked, detail)
	}
	if _, blocked := agent.InteractionBlockedByEnvironment("some unrelated review reason", turns); blocked {
		t.Fatal("unrelated review reason was classified as a browser environment blocker")
	}
}
