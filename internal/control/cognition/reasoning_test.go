package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func reasoningModel(ladder ...string) ai.Model {
	return ai.Model{Provider: "test", ID: "reasoning", Reasoning: true, ReasoningEfforts: ladder}
}

// Demand follows the work's structure, not the role. The same objective must
// produce the same demand whether ASK or BUILD performs it; only the evidence
// in the input can raise it.
func TestAssessReasoningDemandIsRoleIndependent(t *testing.T) {
	simple := contract.IntentContract{
		Objective: "Rename this variable.",
		Kind:      contract.ObjectiveMutation,
		Targets:   []contract.Target{{Kind: contract.TargetSymbol, Value: "x"}},
	}
	if got := AssessReasoningDemand(ReasoningInput{Intent: &simple}); got != ReasoningMinimal {
		t.Fatalf("simple rename demand = %s, want minimal", got.Label())
	}

	moderate := simple
	moderate.BehavioralObjective = true
	moderate.Verification = []contract.VerificationRequirement{{Kind: contract.VerifyAny}}
	if got := AssessReasoningDemand(ReasoningInput{Intent: &moderate}); got != ReasoningModerate {
		t.Fatalf("verified rename demand = %s, want moderate", got.Label())
	}

	complex := contract.IntentContract{
		Objective: "Refactor the task lifecycle across the continuity and control owners without breaking resume, evidence, or role handoffs.",
		Kind:      contract.ObjectiveMutation,
		Targets: []contract.Target{
			{Kind: contract.TargetPackage, Value: "task"},
			{Kind: contract.TargetPackage, Value: "workspace"},
		},
		ExpectedChanges: []contract.ExpectedChange{
			{Target: contract.Target{Kind: contract.TargetPackage, Value: "task"}, Operation: contract.ChangeModify},
			{Target: contract.Target{Kind: contract.TargetPackage, Value: "workspace"}, Operation: contract.ChangeModify},
		},
		Verification: []contract.VerificationRequirement{{Kind: contract.VerifyScope, Scope: "./...", Check: contract.CheckTest}},
		Grounding: &contract.IntentGrounding{
			Actions:     []contract.GroundingAction{contract.GroundingRead, contract.GroundingInvestigate, contract.GroundingMutate},
			Entities:    []contract.Entity{{Value: "task"}, {Value: "workspace"}, {Value: "resume"}, {Value: "evidence"}},
			Ambiguities: []contract.Ambiguity{{Kind: "scope", Material: true}},
		},
	}
	if got := AssessReasoningDemand(ReasoningInput{Intent: &complex}); got != ReasoningHigh {
		t.Fatalf("complex refactor demand = %s, want high", got.Label())
	}
}

// The run's remaining capacity lowers the demand; it never raises it. Spending
// the last request thinking instead of answering is the failure this prevents.
func TestClampReasoningDemandUsesBudgetAndContext(t *testing.T) {
	cases := []struct {
		name  string
		in    ReasoningInput
		want  ReasoningDemand
		input ReasoningDemand
	}{
		{"last turn", ReasoningInput{RemainingTurns: 1}, ReasoningMinimal, ReasoningHigh},
		{"last call", ReasoningInput{RemainingModelCalls: 1}, ReasoningMinimal, ReasoningHigh},
		{"short run", ReasoningInput{RemainingTurns: 3}, ReasoningModerate, ReasoningHigh},
		{"unmetered", ReasoningInput{RemainingTurns: -1, RemainingModelCalls: -1}, ReasoningHigh, ReasoningHigh},
		{"context pressure", ReasoningInput{ContextWindow: 100, ContextUsed: 80}, ReasoningModerate, ReasoningHigh},
		{"context limit", ReasoningInput{ContextWindow: 100, ContextUsed: 95}, ReasoningMinimal, ReasoningHigh},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClampReasoningDemand(tc.input, tc.in); got != tc.want {
				t.Fatalf("clamp(%s) = %s, want %s", tc.input.Label(), got.Label(), tc.want.Label())
			}
		})
	}
}

// The mapping is over the model's own ladder. An empty or unknown ladder omits
// the setting rather than inventing the provider's middle value.
func TestReasoningSettingUsesTheModelsNativeLadder(t *testing.T) {
	model := reasoningModel("low", "medium", "high")

	enabled, level := ReasoningSetting(model, ReasoningMinimal)
	if !enabled || level != "low" {
		t.Fatalf("minimal = %v/%q, want the lowest native rung", enabled, level)
	}
	enabled, level = ReasoningSetting(model, ReasoningModerate)
	if !enabled || level != "medium" {
		t.Fatalf("moderate = %v/%q, want the middle native rung", enabled, level)
	}
	enabled, level = ReasoningSetting(model, ReasoningHigh)
	if !enabled || level != "high" {
		t.Fatalf("high = %v/%q, want the highest native rung", enabled, level)
	}

	if enabled, level := ReasoningSetting(ai.Model{Provider: "test", ID: "plain"}, ReasoningHigh); enabled || level != "" {
		t.Fatalf("non-reasoning model = %v/%q, want omission", enabled, level)
	}
	if enabled, level := ReasoningSetting(reasoningModel(), ReasoningHigh); enabled || level != "" {
		t.Fatalf("unknown ladder = %v/%q, want omission, not an invented level", enabled, level)
	}
	if enabled, level := ReasoningSetting(reasoningModel("low", "high"), ReasoningDemand(99)); enabled || level != "" {
		t.Fatalf("unknown demand = %v/%q, want omission", enabled, level)
	}
}

// A model that reasons regardless of the setting is never reported as
// disabled. When it publishes a ladder, its lowest rung is the closest
// available control; an explicit disable value is used only when the catalog
// publishes one and the model is not mandatory.
func TestReasoningSettingRespectsMandatoryAndDisable(t *testing.T) {
	mandatory := reasoningModel("low", "high")
	mandatory.ReasoningMandatory = true
	if enabled, level := ReasoningSetting(mandatory, ReasoningMinimal); !enabled || level != "low" {
		t.Fatalf("mandatory model minimal = %v/%q, want the lowest rung", enabled, level)
	}
	noLadder := ai.Model{Provider: "test", ID: "mandatory-noladder", Reasoning: true, ReasoningMandatory: true}
	if enabled, level := ReasoningSetting(noLadder, ReasoningMinimal); enabled || level != "" {
		t.Fatalf("mandatory model without ladder minimal = %v/%q, want omission", enabled, level)
	}

	disable := reasoningModel("low", "high")
	disable.ReasoningDisable = "none"
	enabled, level := ReasoningSetting(disable, ReasoningMinimal)
	if !enabled || level != "none" {
		t.Fatalf("disable model minimal = %v/%q, want the native disable value", enabled, level)
	}
}

// Every demand maps onto the model's own vocabulary. For any model and any
// valid demand, an enabled setting is one the model publishes (or its native
// disable token); a value outside the ladder is never returned.
func TestResolveDemandStaysInsideTheModelsVocabulary(t *testing.T) {
	models := []ai.Model{
		reasoningModel("minimal", "low", "medium", "high"),
		reasoningModel("low", "high"),
		reasoningModel("high"),
		reasoningModel(),
		{Provider: "test", ID: "disable", Reasoning: true, ReasoningDisable: "none"},
		{Provider: "test", ID: "mandatory", Reasoning: true, ReasoningEfforts: []string{"low", "high"}, ReasoningMandatory: true},
		{Provider: "test", ID: "plain"},
	}
	demands := []ReasoningDemand{ReasoningMinimal, ReasoningModerate, ReasoningHigh}
	for _, model := range models {
		for _, demand := range demands {
			resolution := ResolveDemand(model, demand)
			if resolution.Effort != "" && !resolvedInsideLadder(model, resolution) {
				t.Errorf("%s/%s: demand %s resolved to unadvertised %q (ladder %v)",
					model.Provider, model.ID, demand.Label(), resolution.Effort, model.ReasoningEfforts)
			}
			if !resolution.Enabled && resolution.Effort != "" {
				t.Errorf("%s/%s: omitted setting still carries effort %q", model.Provider, model.ID, resolution.Effort)
			}
		}
	}
}

// resolvedInsideLadder is the property every demand resolution must hold.
func resolvedInsideLadder(model ai.Model, resolution ReasoningResolution) bool {
	if model.ReasoningDisable != "" && strings.EqualFold(resolution.Effort, model.ReasoningDisable) {
		return true
	}
	for _, candidate := range model.ReasoningEfforts {
		if strings.EqualFold(candidate, resolution.Effort) {
			return true
		}
	}
	return false
}

// An explicit level the model does not publish is omitted, not clamped or
// forwarded. The preference is not rewritten, so it applies again on a model
// that exposes it.
func TestResolveExplicitConstrainsToTheModelLadder(t *testing.T) {
	model := reasoningModel("low", "high")
	if resolution := ResolveExplicit(model, "medium"); resolution.Enabled || resolution.Effort != "" {
		t.Fatalf("unsupported explicit level = %+v, want omission", resolution)
	}
	if resolution := ResolveExplicit(model, "high"); !resolution.Enabled || resolution.Effort != "high" {
		t.Fatalf("supported explicit level = %+v, want high", resolution)
	}
	if resolution := ResolveExplicit(model, "HIGH"); !resolution.Enabled || resolution.Effort != "high" {
		t.Fatalf("case-insensitive level = %+v, want the model's own spelling", resolution)
	}

	// Unknown capability is not proof of absence: the explicit value survives
	// because the model advertises reasoning, while AUTO still omits.
	unknown := ai.Model{Provider: "test", ID: "unknown", Reasoning: true}
	if resolution := ResolveExplicit(unknown, "medium"); !resolution.Enabled || resolution.Effort != "medium" {
		t.Fatalf("explicit level with no ladder = %+v, want preserved", resolution)
	}
	if resolution := ResolveDemand(unknown, ReasoningHigh); resolution.Enabled || resolution.Effort != "" {
		t.Fatalf("AUTO with no ladder = %+v, want omission", resolution)
	}

	if resolution := ResolveExplicit(ai.Model{Provider: "test", ID: "plain"}, "high"); resolution.Enabled {
		t.Fatal("a non-reasoning model accepted an explicit level")
	}
}

// A native disable is the provider's own off token. Where none exists, off on
// a model that reasons by default must select the lowest published rung:
// omitting reasoning_effort would fall through to the provider's default
// thinking level. Transports where thinking is opt-in omit the block, and a
// model with no published control cannot invent a level.
func TestResolveOffUsesNativeDisableThenLowestRung(t *testing.T) {
	disable := reasoningModel("low", "high")
	disable.ReasoningDisable = "none"
	if resolution := ResolveOff(disable); !resolution.Enabled || resolution.Effort != "none" {
		t.Fatalf("disable = %+v, want the native off token", resolution)
	}
	if resolution := ResolveExplicit(disable, "none"); !resolution.Enabled || resolution.Effort != "none" {
		t.Fatalf("explicit native disable = %+v, want the native off token", resolution)
	}

	byDefault := ai.Model{
		Provider: "test", ID: "by-default", API: ai.APIOpenAIChatCompletions,
		Reasoning: true, ReasoningEfforts: []string{"low", "high", "max"},
	}
	if resolution := ResolveOff(byDefault); !resolution.Enabled || resolution.Effort != "low" {
		t.Fatalf("reasoning-by-default off = %+v, want the lowest rung", resolution)
	}

	mandatory := reasoningModel("low", "high")
	mandatory.ReasoningMandatory = true
	if resolution := ResolveOff(mandatory); !resolution.Enabled || resolution.Effort != "low" {
		t.Fatalf("mandatory off = %+v, want the lowest rung", resolution)
	}
	if resolution := ResolveOff(ai.Model{Provider: "test", ID: "mandatory-noladder", Reasoning: true, ReasoningMandatory: true}); resolution.Enabled || resolution.Effort != "" {
		t.Fatalf("mandatory off without ladder = %+v, want omission", resolution)
	}

	anthropic := reasoningModel("minimal", "low", "high")
	anthropic.API = ai.APIAnthropicMessages
	if resolution := ResolveOff(anthropic); resolution.Enabled || resolution.Effort != "" {
		t.Fatalf("anthropic off = %+v, want omission because thinking is opt-in", resolution)
	}
	bedrock := reasoningModel("minimal", "low", "high")
	bedrock.API = ai.APIBedrockConverse
	if resolution := ResolveOff(bedrock); resolution.Enabled || resolution.Effort != "" {
		t.Fatalf("bedrock off = %+v, want omission because thinking is opt-in", resolution)
	}

	unknown := ai.Model{Provider: "test", ID: "unknown", Reasoning: true}
	if resolution := ResolveOff(unknown); resolution.Enabled || resolution.Effort != "" {
		t.Fatalf("off without a ladder = %+v, want omission", resolution)
	}
}
