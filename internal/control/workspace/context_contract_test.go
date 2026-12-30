package workspace

import (
	"reflect"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// The reported flow: the user asks to split a project into three files, the
// answer asks for the code, and the user supplies the referent "this project".
// The deictic follow-up must resolve to the preceding mutation request instead
// of becoming an informational read-only task.
func TestContextContractResolvesBareProjectReferenceToPriorMutation(t *testing.T) {
	const prior = "Help me split this into 3 files: html, css, and js."
	if got := BuildIntentContract(prior); got.Kind != contract.ObjectiveMutation {
		t.Fatalf("split request kind = %s, want mutation", got.Kind)
	}
	resolved := BuildIntentContractWithContext("this project", prior)
	if resolved.Kind != contract.ObjectiveMutation {
		t.Fatalf("resolved kind = %s, want mutation", resolved.Kind)
	}
	if resolved.Objective != prior {
		t.Fatalf("resolved objective = %q, want the prior actionable request %q", resolved.Objective, prior)
	}
	if resolved.Grounding == nil || !resolved.Grounding.MutationIntent {
		t.Fatalf("resolved grounding = %+v, want mutation intent", resolved.Grounding)
	}

	// A question or an objective with its own action keeps its own contract.
	if got := BuildIntentContractWithContext("what is this project?", prior); got.Kind != contract.ObjectiveInformational {
		t.Fatalf("question inherited mutation: %+v", got)
	}
	if got := BuildIntentContractWithContext("this project", "analyze this project"); got.Kind == contract.ObjectiveMutation {
		t.Fatalf("read-only prior request made the follow-up mutating: %+v", got)
	}
}

// An approved plan's task contract must be executable, even when the planning
// turn itself was informational. Approval is the human authorization boundary
// that turns the plan goal into a mutation contract for BUILD.
func TestPlanExecutionContractIsExecutableMutation(t *testing.T) {
	base := contract.IntentContract{Objective: "plan the split", Kind: contract.ObjectiveInformational}
	got := PlanExecutionContract(base, "Split the game into index.html, styles.css, and script.js")
	if got.Kind != contract.ObjectiveMutation {
		t.Fatalf("kind = %s, want mutation", got.Kind)
	}
	if got.Objective != "Split the game into index.html, styles.css, and script.js" {
		t.Fatalf("objective = %q, want the approved plan goal", got.Objective)
	}
	if got.Ambiguous || !got.BehavioralObjective || len(got.Verification) == 0 {
		t.Fatalf("plan contract = %+v, want concrete behavioral verification", got)
	}
	if got.Grounding == nil || !got.Grounding.MutationIntent ||
		!got.Grounding.HasAction(contract.GroundingMutate) || got.Grounding.Action != contract.GroundingMutate {
		t.Fatalf("grounding = %+v, want mutation action", got.Grounding)
	}
	if strings.TrimSpace(got.Grounding.Objective) == "" {
		t.Fatal("grounding objective is empty")
	}
}

// A goal word such as "build a game" is the objective, not a request for a
// build check. Only the plan's explicit verification_contract supplies check
// kinds; prose browser checks fall back to VerifyAny.
func TestPlanExecutionContractDoesNotMistakeGoalVerbForBuildCheck(t *testing.T) {
	base := contract.IntentContract{Objective: "plan the racing game", Kind: contract.ObjectiveInformational}
	got := PlanExecutionContractFor(base, PlanExecutionSpec{
		Goal:  "Design and build a complete racing game",
		Files: []string{"index.html", "./styles.css"},
		Verification: []string{
			"Serve the folder with a local static server and confirm the menu loads",
			"Drive a full lap by keyboard and confirm the lap counter increments",
		},
	})
	if !reflect.DeepEqual(got.PlannedFiles, []string{"index.html", "styles.css"}) {
		t.Fatalf("planned files = %v, want canonical file map", got.PlannedFiles)
	}
	if len(got.Verification) == 0 {
		t.Fatal("plan contract has no verification requirement")
	}
	for _, requirement := range got.Verification {
		if requirement.EffectiveCheck() == contract.CheckBuild {
			t.Fatalf("plan goal verb became a build check: %+v", requirement)
		}
	}
	if !got.Grounding.HasAction(contract.GroundingMutate) {
		t.Fatalf("grounding = %+v, want mutation action", got.Grounding)
	}

	explicit := PlanExecutionContractFor(base, PlanExecutionSpec{
		Goal:         "fix the package",
		Verification: []string{"go test ./internal/continuity/task"},
	})
	if len(explicit.Verification) != 1 ||
		explicit.Verification[0].EffectiveCheck() != contract.CheckTest ||
		explicit.Verification[0].Scope != "internal/continuity/task" {
		t.Fatalf("explicit plan verification = %+v, want scoped test check", explicit.Verification)
	}
}
