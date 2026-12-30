//go:build cgo

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func TestHeadlessProjectRunAppliesParserBackedFinalVerification(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "game.js")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(target, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	intent := contract.IntentContract{
		Kind:                contract.ObjectiveMutation,
		Objective:           "create a complete target shooting game",
		BehavioralObjective: true,
		Verification:        []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
		MutationScope:       contract.MutationScope{Kind: contract.MutationScopeWorkspace},
	}
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{{ToolName: "write",
			Args: map[string]any{"path": "game.js"},
			Result: agent.Result{
				Text: "wrote", Mutates: true, AffectedPaths: []string{"game.js"},
				Details: map[string]any{"path": "game.js"},
			}}}},
		{Results: []agent.ToolOutcome{{ToolName: "verify",
			Result: agent.Result{
				Text: "verification: PASS", Executes: true, Finished: true, Verifies: true,
				Verification: &agent.VerificationEvidence{
					Command: "node --check game.js", Check: contract.CheckAny,
					Class: agent.VerificationBehavioral,
				},
			}}}},
		{Assistant: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "Created the game."}},
			StopReason: ai.StopEndTurn,
		}},
	}
	write("(() => {\n  boot();\n})();\n")
	if outcome := projectRun(root, nil, nil, turns, intent, nil, nil, false, "",
		agent.EvidenceProvenance{}, agent.MutationProvenance{}, nil, nil, ""); outcome.State != runCompleted {
		t.Fatalf("valid source outcome = %s (%s), want completed", outcome.State, outcome.Reason)
	}

	write("(() => {\n  function boot() {\n    console.log(1);\n  }\n")
	outcome := projectRun(root, nil, nil, turns, intent, nil, nil, false, "",
		agent.EvidenceProvenance{}, agent.MutationProvenance{}, nil, nil, "")
	if outcome.State != runNeedsReview {
		t.Fatalf("syntax-broken outcome = %s (%s), want needs review", outcome.State, outcome.Reason)
	}
	for _, want := range []string{"parser-backed final verification", "game.js"} {
		if !strings.Contains(outcome.Reason, want) {
			t.Fatalf("reason = %q, want %q", outcome.Reason, want)
		}
	}
}
