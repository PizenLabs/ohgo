package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func TestArtifactToolSchemaExposesStructuredPlan(t *testing.T) {
	tool := NewArtifactTool(func(workspace.Artifact) error { return nil }, fixedArtifactWorkspace(workspace.Ask))
	var schema map[string]any
	if err := json.Unmarshal(tool.Parameters().RawJSON(), &schema); err != nil {
		t.Fatalf("decode artifact schema: %v", err)
	}
	properties, _ := schema["properties"].(map[string]any)
	plan, _ := properties["plan"].(map[string]any)
	if plan["type"] != "object" {
		t.Fatalf("artifact plan property = %+v, want an object schema the model can see", plan)
	}
	planProperties, _ := plan["properties"].(map[string]any)
	for _, field := range []string{"goal", "files", "invariants", "non_goals", "verification_contract"} {
		if _, ok := planProperties[field]; !ok {
			t.Errorf("artifact plan schema is missing %q", field)
		}
	}
	if !strings.Contains(tool.Description(), "structured plan object") {
		t.Errorf("artifact description does not advertise the structured plan: %q", tool.Description())
	}
}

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

func TestArtifactToolRefusesAPlanWithoutStructuredFields(t *testing.T) {
	var recorded int
	tool := NewArtifactTool(func(workspace.Artifact) error {
		recorded++
		return nil
	}, fixedArtifactWorkspace(workspace.Ask))
	for name, args := range map[string]map[string]any{
		"target only": {"kind": "plan", "target": "build the game"},
		"goal only":   {"kind": "plan", "target": "build the game", "plan": map[string]any{"goal": "build the game"}},
	} {
		result := runArtifact(t, tool, args)
		if !result.IsError || !strings.Contains(result.Text, "structured plan object") {
			t.Fatalf("%s: result = %+v, want refusal naming the structured plan fields", name, result)
		}
	}
	if recorded != 0 {
		t.Fatalf("recorded %d incomplete plans, want 0", recorded)
	}
}

// A plan revision keeps the existing plan identity when the caller supplies it,
// instead of minting a new artifact identity that would supersede the plan.
func TestArtifactToolPlanRevisionUsesRequestedID(t *testing.T) {
	var recorded []workspace.Artifact
	tool := NewArtifactTool(func(a workspace.Artifact) error {
		recorded = append(recorded, a)
		return nil
	}, fixedArtifactWorkspace(workspace.Ask))
	result := runArtifact(t, tool, map[string]any{
		"kind": "plan", "id": "plan-existing", "target": "split the game",
		"plan": map[string]any{
			"goal":  "split the game into three files",
			"files": []any{map[string]any{"path": "index.html"}},
		},
	})
	if result.IsError {
		t.Fatalf("revising a plan failed: %s", result.Text)
	}
	if len(recorded) != 1 || recorded[0].ID != "plan-existing" {
		t.Fatalf("recorded = %+v, want plan id plan-existing", recorded)
	}
}
