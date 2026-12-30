package main

import (
	"context"
	"testing"
)

func TestPlanBuildPlumbingWithScriptedTransport(t *testing.T) {
	if testing.Short() {
		t.Skip("planbuild plumbing runs real go test checks in fixtures")
	}
	results, err := runPlanBuildSuite(context.Background(), liveModel{ref: "scripted/fake"}, true, defaultLiveOptions(), "F1-debug-add")
	if err != nil {
		t.Fatalf("runPlanBuildSuite: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %d, want direct and plan arms", len(results))
	}
	byArm := map[string]runMetrics{}
	for _, result := range results {
		byArm[result.Arm] = result
	}
	direct, plan := byArm["direct"], byArm["plan"]
	if direct.PlanInjected || direct.CheckPassed != true || plan.CheckPassed != true {
		t.Fatalf("arms = direct(%+v) plan(%+v)", direct, plan)
	}
	if plan.PlanStatus != "approved" || !plan.PlanInjected {
		t.Fatalf("plan arm status=%q injected=%v, want approved plan injection", plan.PlanStatus, plan.PlanInjected)
	}
	if plan.RequestCount <= direct.RequestCount {
		t.Fatalf("plan arm requests=%d, direct=%d; want the plan phase included", plan.RequestCount, direct.RequestCount)
	}
	if plan.ProviderInputTokens <= direct.ProviderInputTokens {
		t.Fatalf("plan arm input tokens=%d, direct=%d; want plan context measured", plan.ProviderInputTokens, direct.ProviderInputTokens)
	}
}
