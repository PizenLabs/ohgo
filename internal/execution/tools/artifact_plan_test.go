package tools

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func TestArtifactToolRecordsStructuredPlan(t *testing.T) {
	var recorded []workspace.Artifact
	tool := NewArtifactTool(func(a workspace.Artifact) error {
		recorded = append(recorded, a)
		return nil
	}, fixedArtifactWorkspace(workspace.Ask))
	result := runArtifact(t, tool, map[string]any{
		"kind": "plan", "target": "add plan state",
		"plan": map[string]any{
			"goal":                  "persist an ASK plan",
			"files":                 []any{map[string]any{"path": "internal/continuity/task/plan.go", "change": "add plan"}},
			"invariants":            []any{"plan is advisory"},
			"non_goals":             []any{"no plans directory"},
			"verification_contract": []any{"go test ./internal/continuity/task"},
		},
	})
	if result.IsError {
		t.Fatalf("recording a plan failed: %s", result.Text)
	}
	if len(recorded) != 1 || recorded[0].Plan == nil {
		t.Fatalf("recorded = %+v, want a structured plan", recorded)
	}
	plan := recorded[0].Plan
	if plan.Goal != "persist an ASK plan" || len(plan.Files) != 1 || plan.Files[0].Path == "" ||
		len(plan.Invariants) != 1 || len(plan.NonGoals) != 1 || len(plan.VerificationContract) != 1 {
		t.Fatalf("plan = %+v", plan)
	}
	if strings.Contains(result.Text, "sample") {
		t.Fatalf("unexpected plan result text: %s", result.Text)
	}
}
