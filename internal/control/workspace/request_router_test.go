package workspace

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// Plan execution, reference, discussion, and editing are distinct intents.
// A reference-only or plan-edit request must never become a repository
// mutation because it contains an execution-looking verb.
func TestPlanOperationsAreDistinctRoutingIntents(t *testing.T) {
	cases := []struct {
		text         string
		ctx          RequestContext
		wantCap      Capability
		wantOp       PlanOperation
		wantDirect   bool
		wantContract ObjectiveKind
	}{
		{
			text: "ok, let's do it", ctx: RequestContext{PlanReady: true, PlanGoal: "split the game"},
			wantCap: CapabilityMutate, wantOp: PlanOperationExecute, wantDirect: false, wantContract: ObjectiveMutation,
		},
		{
			text: "use the plan", ctx: RequestContext{PlanReady: true, PlanGoal: "split the game"},
			wantCap: CapabilityMutate, wantOp: PlanOperationExecute, wantDirect: true, wantContract: ObjectiveMutation,
		},
		{
			text: "use the plan as reference only, don't build yet", ctx: RequestContext{PlanReady: true, PlanGoal: "split the game"},
			wantCap: CapabilityRead, wantOp: PlanOperationReference, wantDirect: false, wantContract: ObjectiveInformational,
		},
		{
			text: "explain why we should not use the plan", ctx: RequestContext{PlanReady: true, PlanGoal: "split the game"},
			wantCap: CapabilityRead, wantOp: PlanOperationDiscuss, wantDirect: false, wantContract: ObjectiveInformational,
		},
		{
			text: "change step 2 of the plan", ctx: RequestContext{PlanReady: true, PlanGoal: "split the game"},
			wantCap: CapabilityRead, wantOp: PlanOperationEdit, wantDirect: false, wantContract: ObjectiveInformational,
		},
	}
	for _, tc := range cases {
		ctx := tc.ctx
		ctx.Text = tc.text
		req := AnalyzeRequestWithContext(ctx)
		if req.Capability != tc.wantCap || req.PlanOperation != tc.wantOp {
			t.Errorf("%q = cap %s op %s, want %s/%s", tc.text, req.Capability, req.PlanOperation, tc.wantCap, tc.wantOp)
		}
		if got := RequestsMutation(tc.text); got != tc.wantDirect {
			t.Errorf("RequestsMutation(%q) = %v, want %v", tc.text, got, tc.wantDirect)
		}
		derived := RequestContract(ctx, "")
		if derived.Kind != tc.wantContract {
			t.Errorf("RequestContract(%q).Kind = %s, want %s", tc.text, derived.Kind, tc.wantContract)
		}
	}
}

// A verification-style investigation of an approved plan stays in BUILD; it is
// work BUILD can perform directly, so the classifier must not bounce it to
// FUZZ solely on the strong investigate classification.
func TestPlanVerificationKeepsBuildAuthority(t *testing.T) {
	planContract := &IntentContract{Objective: "split the game", Kind: ObjectiveMutation}
	ctx := RequestContext{
		Text:         "test it",
		PlanReady:    true,
		PlanGoal:     "split the game",
		TaskContract: planContract,
	}
	req := AnalyzeRequestWithContext(ctx)
	if req.Capability != CapabilityInvestigate || !req.KeepInBuild {
		t.Fatalf("requirement = %+v, want investigate retained in BUILD", req)
	}
	decision := DecideTransition(Build, ContractFor(Build), req)
	if decision.Proposed() {
		t.Fatalf("plan verification proposal = %+v, want stay in BUILD", decision)
	}
}

// Short verification/reproduction follow-ups are not automatically mutations.
func TestFollowUpVerificationAndReproductionDoNotBecomeMutation(t *testing.T) {
	ctx := RequestContext{Text: "reproduce it", PlanReady: true, PlanGoal: "split the game"}
	if req := AnalyzeRequestWithContext(ctx); req.Capability != CapabilityInvestigate {
		t.Fatalf("reproduce requirement = %+v, want investigate", req)
	}
	ctx.Text = "verify it"
	if req := AnalyzeRequestWithContext(ctx); req.Capability == CapabilityMutate {
		t.Fatalf("verify requirement = %+v, want non-mutation", req)
	}
}

// Unicode and mixed-language imperative prompts keep their letters instead of
// being stripped to empty tokens, and common mutation verbs route as mutation.
func TestUnicodeMixedLanguageMutationRequestsRoute(t *testing.T) {
	for _, text := range []string{
		"crée un fichier index.html",
		"cambia el archivo index.html",
		"crear un archivo index.html",
	} {
		if !RequestsMutation(text) {
			t.Errorf("RequestsMutation(%q) = false, want true", text)
		}
		req := AnalyzeRequestWithContext(RequestContext{Text: text})
		if req.Capability != CapabilityMutate {
			t.Errorf("%q requirement = %+v, want mutate", text, req)
		}
		if got := BuildIntentContract(text); got.Kind != contract.ObjectiveMutation {
			t.Errorf("BuildIntentContract(%q) = %s, want mutation", text, got.Kind)
		}
	}
}

// Revising a plan is an ASK activity. From another workspace the router asks
// to narrow to ASK; within ASK the request is a plain read/edit operation.
func TestPlanEditRoutesToAskFromExecutionWorkspaces(t *testing.T) {
	ctx := RequestContext{Text: "change step 2 of the plan", PlanReady: true, PlanGoal: "split the game"}
	req := AnalyzeRequestWithContext(ctx)
	if req.PlanOperation != PlanOperationEdit {
		t.Fatalf("requirement = %+v, want edit_plan", req)
	}
	if decision := DecideTransition(Build, ContractFor(Build), req); !decision.NeedsConfirmation() || decision.Target != Ask {
		t.Fatalf("BUILD plan edit decision = %+v, want confirmed ASK target", decision)
	}
	if decision := DecideTransition(Ask, ContractFor(Ask), req); decision.Proposed() {
		t.Fatalf("ASK plan edit decision = %+v, want stay", decision)
	}
}

// A bare mutation follow-up refers to an earlier result the request does not
// restate. Its contract requires at least a test-strength check; a static
// parse/build check must not certify the fix as proven.
func TestBareMutationFollowUpRequiresTestOrStrongerVerification(t *testing.T) {
	for _, text := range []string{"ok, fix it", "fix it", "fix this"} {
		intent := BuildIntentContract(text)
		if intent.Kind != contract.ObjectiveMutation || !intent.Ambiguous {
			t.Fatalf("%q contract = %+v, want ambiguous mutation", text, intent)
		}
		if !contractRequiresTestObservation(intent) {
			t.Errorf("%q verification = %+v, want a test-or-stronger observation", text, intent.Verification)
		}
	}
	ordinary := BuildIntentContract("Update the code to be more robust.")
	if contractRequiresTestObservation(ordinary) {
		t.Errorf("non-follow-up ambiguous mutation unexpectedly requires a test: %+v", ordinary.Verification)
	}
}

func contractRequiresTestObservation(intent contract.IntentContract) bool {
	for _, requirement := range intent.Verification {
		if requirement.Observation == contract.ObserveTest {
			return true
		}
	}
	return intent.BehavioralObjective
}
