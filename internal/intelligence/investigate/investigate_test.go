package investigate

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/intelligence/evidence"
	"github.com/PizenLabs/ohgo/internal/intelligence/planner"
)

// fakeProvider is a scripted capability. It records every call so the test can
// prove the orchestrator executed the plan, not a fixed pipeline.
type fakeProvider struct {
	name      planner.Provider
	available bool
	obs       Observation
	err       error
	calls     []planner.Step
	// receivedFocus records the request focus each Observe call saw, so a
	// test can prove the engine's feed-forward reached the provider.
	receivedFocus string
}

func (f *fakeProvider) Name() planner.Provider { return f.name }

func (f *fakeProvider) Available(context.Context) bool { return f.available }

func (f *fakeProvider) Observe(_ context.Context, req Request, step planner.Step, _ *Meter) (Observation, error) {
	f.calls = append(f.calls, step)
	f.receivedFocus = req.Focus
	if f.err != nil {
		return Observation{}, f.err
	}
	return f.obs, nil
}

func record(provider evidence.Provider, subject, relation, object string) evidence.Record {
	return evidence.Record{
		Kind: evidence.KindObservation, Provider: provider, Source: evidence.SourceAST,
		Subject: subject, Relation: relation, Object: object,
		State: evidence.Observed, Confidence: 0.8, Freshness: evidence.FreshnessCurrent,
	}
}

// TestLocateRunsCheapestSufficientPath proves the live loop: retrieval runs,
// structural optionally follows, DAP is never selected for a locate question,
// and the planner's confidence estimate does not replace observed evidence.
func TestLocateRunsCheapestSufficientPath(t *testing.T) {
	retrievalProvider := &fakeProvider{
		name: planner.ProviderRetrieval, available: true,
		obs: Observation{
			State: evidence.Observed, Confidence: 0.55, Coverage: 0.5,
			Summary: "2 hits",
			Records: []evidence.Record{record(evidence.ProviderRetrieval, "file:auth.go", "ranked_for", "auth")},
			Facts:   []Fact{{Provider: "retrieval", Subject: "auth.go", Detail: "score 2.1"}},
		},
	}
	structuralProvider := &fakeProvider{
		name: planner.ProviderStructural, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.2, Coverage: 0.3,
			Records: []evidence.Record{record(evidence.ProviderStructural, "file:auth.go", "contains", "Authenticator")}},
	}
	semanticProvider := &fakeProvider{name: planner.ProviderSemantic, available: true}
	runtimeProvider := &fakeProvider{name: planner.ProviderRuntime, available: false}

	engine := New(retrievalProvider, structuralProvider, semanticProvider, runtimeProvider)
	result, err := engine.Run(context.Background(), Request{
		Question: "where is authentication implemented?", Intent: planner.IntentLocate,
		Budget: Budget{MaxSteps: 4},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(retrievalProvider.calls) != 1 {
		t.Fatalf("retrieval calls = %d, want 1", len(retrievalProvider.calls))
	}
	if len(runtimeProvider.calls) != 0 {
		t.Fatalf("runtime ran for a locate question: %d calls", len(runtimeProvider.calls))
	}
	if result.Status != StatusSufficient && result.Status != StatusPartial {
		t.Fatalf("status = %s", result.Status)
	}
	foundRuntimeSkip := false
	for _, skip := range result.Skips {
		if skip.Provider == planner.ProviderRuntime {
			foundRuntimeSkip = true
		}
	}
	if !foundRuntimeSkip {
		t.Fatalf("runtime skip was not recorded: %+v", result.Skips)
	}
	if result.Records == 0 || result.Confidence <= 0 {
		t.Fatalf("shared evidence was not recorded: records=%d confidence=%.2f", result.Records, result.Confidence)
	}
	if len(result.Steps) == 0 || result.Steps[0].Provider != planner.ProviderRetrieval {
		t.Fatalf("first executed step = %+v, want retrieval", result.Steps)
	}
}

// TestObservedEvidenceStopsExpansion proves re-planning uses observed
// confidence: a high-confidence first step ends the run before optional work.
func TestObservedEvidenceStopsExpansion(t *testing.T) {
	retrievalProvider := &fakeProvider{
		name: planner.ProviderRetrieval, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.99, Coverage: 0.9,
			Records: []evidence.Record{record(evidence.ProviderRetrieval, "file:a.go", "ranked_for", "q")}},
	}
	structuralProvider := &fakeProvider{name: planner.ProviderStructural, available: true}
	engine := New(retrievalProvider, structuralProvider)
	result, err := engine.Run(context.Background(), Request{
		Question: "where is auth?", Intent: planner.IntentLocate,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Steps) != 1 || result.Steps[0].Provider != planner.ProviderRetrieval {
		t.Fatalf("steps = %+v, want only retrieval", result.Steps)
	}
	if len(structuralProvider.calls) != 0 {
		t.Fatalf("structural ran after sufficiency: %d calls", len(structuralProvider.calls))
	}
	if result.Confidence < 0.9 {
		t.Fatalf("observed confidence = %.2f, want >= 0.9", result.Confidence)
	}
}

// TestContradictionsArePreserved proves a disagreement is retained with every
// provider's observation instead of being resolved to the most convenient one.
func TestContradictionsArePreserved(t *testing.T) {
	structuralProvider := &fakeProvider{
		name: planner.ProviderStructural, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.4, Coverage: 0.4,
			Records: []evidence.Record{record(evidence.ProviderStructural, "symbol:Charge", "calls", "A")}},
	}
	retrievalProvider := &fakeProvider{
		name: planner.ProviderRetrieval, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.4, Coverage: 0.4,
			Records: []evidence.Record{record(evidence.ProviderRetrieval, "symbol:Charge", "calls", "B")}},
	}
	semanticProvider := &fakeProvider{
		name: planner.ProviderSemantic, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.4, Coverage: 0.4,
			Records: []evidence.Record{record(evidence.ProviderSemantic, "symbol:Charge", "calls", "C")}},
	}
	engine := New(structuralProvider, retrievalProvider, semanticProvider)
	result, err := engine.Run(context.Background(), Request{
		Question: "how does checkout charge a card?", Intent: planner.IntentFlow,
		Budget: Budget{MaxSteps: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Contradictions) != 1 {
		t.Fatalf("contradictions = %d, want 1: %+v", len(result.Contradictions), result.Contradictions)
	}
	contradiction := result.Contradictions[0]
	if len(contradiction.Objects) != 3 {
		t.Fatalf("objects = %v, want three preserved observations", contradiction.Objects)
	}
	if len(contradiction.Records) != 3 {
		t.Fatalf("records = %d, want 3", len(contradiction.Records))
	}
}

// TestProviderFailureIsExplicit proves a failed provider is reported and the
// loop continues with the next provider, without inventing a fact.
func TestProviderFailureIsExplicit(t *testing.T) {
	failing := &fakeProvider{name: planner.ProviderRetrieval, available: true, err: errors.New("index unavailable")}
	structuralProvider := &fakeProvider{
		name: planner.ProviderStructural, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.5, Coverage: 0.5,
			Records: []evidence.Record{record(evidence.ProviderStructural, "repository", "architecture", "layered")}},
	}
	engine := New(failing, structuralProvider)
	result, err := engine.Run(context.Background(), Request{Question: "locate auth", Intent: planner.IntentLocate})
	if err != nil {
		t.Fatal(err)
	}
	failed := false
	for _, step := range result.Steps {
		if step.Provider == planner.ProviderRetrieval {
			failed = step.Failed && step.State == evidence.Unknown
		}
	}
	if !failed {
		t.Fatalf("retrieval failure was not explicit: %+v", result.Steps)
	}
	joined := strings.Join(result.Issues, "\n")
	if !strings.Contains(joined, "index unavailable") || !strings.Contains(joined, "no fact was inferred") {
		t.Fatalf("issues do not name the failure: %s", joined)
	}
	if len(structuralProvider.calls) != 1 {
		t.Fatalf("structural did not run after the failure: %d calls", len(structuralProvider.calls))
	}
}

// A provider that returns a failed outcome without an error is demoted for
// the rest of the investigation and the demotion is reported, so a mechanism
// that keeps returning nothing actionable cannot drive another retry.
func TestFailedProviderOutcomeIsReportedAndDemoted(t *testing.T) {
	failing := &fakeProvider{
		name: planner.ProviderRetrieval, available: true,
		obs: Observation{Outcome: OutcomeFailed},
	}
	structuralProvider := &fakeProvider{
		name: planner.ProviderStructural, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.7, Coverage: 0.5,
			Records: []evidence.Record{record(evidence.ProviderStructural, "repository", "architecture", "layered")}},
	}
	engine := New(failing, structuralProvider)
	result, err := engine.Run(context.Background(), Request{
		Question: "locate auth", Intent: planner.IntentLocate, Budget: Budget{MaxSteps: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	failed := false
	for _, step := range result.Steps {
		if step.Provider == planner.ProviderRetrieval {
			failed = step.Failed && step.State == evidence.Unknown
		}
	}
	if !failed {
		t.Fatalf("retrieval failure was not explicit: %+v", result.Steps)
	}
	joined := strings.Join(result.Issues, "\n")
	if !strings.Contains(joined, "provider skipped for the rest of this investigation") {
		t.Fatalf("issues do not report the provider demotion: %s", joined)
	}
	if len(structuralProvider.calls) != 1 {
		t.Fatalf("structural did not run after the failed outcome: %d calls", len(structuralProvider.calls))
	}
}

// Once every available provider has run below its confidence target, the
// result is a partial investigation, not "no provider is available". The
// provider-exhaustion path must not report an availability error as a routing
// fact.
func TestExhaustedProvidersReportPartialWithoutAvailabilityError(t *testing.T) {
	retrieval := &fakeProvider{
		name: planner.ProviderRetrieval, available: true,
		obs: Observation{
			State: evidence.Observed, Confidence: 0.2, Coverage: 0.2,
			Records: []evidence.Record{record(evidence.ProviderRetrieval, "file:flow.go", "ranked_for", "flow")},
		},
	}
	failing := &fakeProvider{name: planner.ProviderStructural, available: true, err: errors.New("focus required")}
	engine := New(retrieval, failing)
	result, err := engine.Run(context.Background(), Request{
		Question: "how does the flow work?", Intent: planner.IntentFlow, Budget: Budget{MaxSteps: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != StatusPartial {
		t.Fatalf("status = %s, want partial", result.Status)
	}
	joined := strings.Join(result.Issues, "\n")
	if strings.Contains(joined, "no provider is available") {
		t.Fatalf("provider exhaustion was misreported as no provider available: %s", joined)
	}
	if !strings.Contains(result.StopReason, "no provider could add evidence") {
		t.Fatalf("stop reason = %q, want the partial exhaustion classification", result.StopReason)
	}
}

// TestBudgetBoundsStepsAndRequests proves the shared meter stops work rather
// than silently continuing.
func TestBudgetBoundsStepsAndRequests(t *testing.T) {
	provider := &fakeProvider{
		name: planner.ProviderRetrieval, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.2,
			Records: []evidence.Record{record(evidence.ProviderRetrieval, "file:a.go", "ranked_for", "q")}},
	}
	engine := New(provider)
	result, err := engine.Run(context.Background(), Request{
		Question: "project overview", Intent: planner.IntentProject,
		Budget: Budget{MaxSteps: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Steps) != 1 {
		t.Fatalf("steps = %d, want 1", len(result.Steps))
	}
	meter := NewMeter(Budget{MaxLSPRequests: 1})
	if err := meter.ChargeLSP(); err != nil {
		t.Fatal(err)
	}
	if err := meter.ChargeLSP(); !errors.Is(err, ErrBudget) {
		t.Fatalf("second LSP charge = %v, want ErrBudget", err)
	}
}

// TestInferIntentIsDeterministic keeps the heuristic from changing between
// runs and from routing architecture questions to an expensive debug row.
func TestInferIntentIsDeterministic(t *testing.T) {
	cases := map[string]planner.Intent{
		"explain the architecture":              planner.IntentArchitecture,
		"what depends on internal/agent?":       planner.IntentImpact,
		"why does Serve panic at runtime?":      planner.IntentDebug,
		"where is authentication implemented?":  planner.IntentLocate,
		"how does checkout charge a card?":      planner.IntentFlow,
		"verify the change is complete":         planner.IntentVerify,
		"compare documentation with the source": planner.IntentDrift,
		"what is this project?":                 planner.IntentProject,
	}
	for question, want := range cases {
		for run := 0; run < 3; run++ {
			if got := InferIntent(question); got != want {
				t.Fatalf("InferIntent(%q) = %s, want %s", question, got, want)
			}
		}
	}
}

// TestCancellationStopsTheLoop proves a cancelled context ends the run with a
// cancellation status instead of continuing provider work.
func TestCancellationStopsTheLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	provider := &fakeProvider{
		name: planner.ProviderStructural, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.5},
	}
	result, err := New(provider).Run(ctx, Request{Question: "overview", Intent: planner.IntentProject})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != StatusCancelled {
		t.Fatalf("status = %s, want cancelled", result.Status)
	}
	if len(provider.calls) != 0 {
		t.Fatalf("provider ran after cancellation: %d calls", len(provider.calls))
	}
}

func plannerStep() planner.Step {
	return planner.Step{Provider: planner.ProviderSemantic, Strategy: "definition-references"}
}

// Providers must see the resolved intent, not the empty "auto" request. A
// provider that receives "" cannot map the request to its capability and
// reports a false unsupported outcome, which drops the native structural path.
func TestProvidersReceiveTheInferredIntent(t *testing.T) {
	seen := planner.Intent("")
	provider := &intentRecordingProvider{seen: &seen}
	if _, err := New(provider).Run(context.Background(), Request{
		Question: "where is authentication implemented?", Budget: Budget{MaxSteps: 1},
	}); err != nil {
		t.Fatal(err)
	}
	if seen != planner.IntentLocate {
		t.Fatalf("provider saw intent %q, want locate", seen)
	}
}

type intentRecordingProvider struct{ seen *planner.Intent }

func (p *intentRecordingProvider) Name() planner.Provider { return planner.ProviderRetrieval }

func (p *intentRecordingProvider) Available(context.Context) bool { return true }

func (p *intentRecordingProvider) Observe(_ context.Context, req Request, _ planner.Step, _ *Meter) (Observation, error) {
	*p.seen = req.Intent
	return Observation{State: evidence.Observed, Confidence: 0.5, Coverage: 0.5,
		Facts: []Fact{{Provider: "retrieval", Subject: "x", Detail: "y"}}}, nil
}

// retrievalRecord builds the record shape the BM25 provider emits: one ranked
// file with its repository-relative path in the scope and the refs.
func retrievalRecord(path string) evidence.Record {
	return evidence.Record{
		Kind: evidence.KindRetrieval, Provider: evidence.ProviderRetrieval,
		Source: evidence.SourceBM25, Subject: "file:" + path,
		Relation: "ranked_for", Object: "query",
		State: evidence.Observed, Confidence: 0.5, Freshness: evidence.FreshnessCurrent,
		Scope: evidence.Scope{Path: path},
		Refs:  []evidence.Ref{{Path: path}},
	}
}

// TestRetrievalFeedsFocusForward proves the closed loop inside one
// investigation: a selector-shaped question without an explicit focus takes
// the top-ranked parsable retrieval hit as its structural focus. The hit a
// parser cannot claim (shell completion scripts ranked first in the observed
// benchmark) is skipped, so the structural step runs against a coordinate the
// run can actually analyze instead of failing for lack of a selector.
func TestRetrievalFeedsFocusForward(t *testing.T) {
	retrievalProvider := &fakeProvider{
		name: planner.ProviderRetrieval, available: true,
		obs: Observation{
			State: evidence.Observed, Confidence: 0.5, Coverage: 0.35,
			Records: []evidence.Record{
				retrievalRecord("shell/completion.fish"),
				retrievalRecord("src/core.go"),
				retrievalRecord("src/pattern.go"),
			},
		},
	}
	structuralProvider := &fakeProvider{
		name: planner.ProviderStructural, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.3, Coverage: 0.3},
	}
	engine := New(retrievalProvider, structuralProvider)
	result, err := engine.Run(context.Background(), Request{
		Question: "how does the match flow run?", Intent: planner.IntentFlow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(structuralProvider.calls) == 0 {
		t.Fatal("structural step did not run")
	}
	if structuralProvider.receivedFocus != "src/core.go" {
		t.Fatalf("structural focus = %q, want the top parsable hit src/core.go", structuralProvider.receivedFocus)
	}
	if result.Focus != "src/core.go" {
		t.Fatalf("result focus = %q, want src/core.go", result.Focus)
	}
	derived := false
	for _, fact := range result.Facts {
		if fact.Subject == "focus" && strings.Contains(fact.Detail, "src/core.go") {
			derived = true
		}
	}
	if !derived {
		t.Fatalf("focus derivation was not recorded as a fact: %+v", result.Facts)
	}
}

// An explicit focus is user authority: retrieval must not replace it.
func TestExplicitFocusNotOverridden(t *testing.T) {
	retrievalProvider := &fakeProvider{
		name: planner.ProviderRetrieval, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.5, Coverage: 0.35,
			Records: []evidence.Record{retrievalRecord("src/core.go")}},
	}
	structuralProvider := &fakeProvider{
		name: planner.ProviderStructural, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.3, Coverage: 0.3},
	}
	engine := New(retrievalProvider, structuralProvider)
	if _, err := engine.Run(context.Background(), Request{
		Question: "how does the match flow run?", Intent: planner.IntentFlow,
		Focus: "src/pattern.go",
	}); err != nil {
		t.Fatal(err)
	}
	if structuralProvider.receivedFocus != "src/pattern.go" {
		t.Fatalf("structural focus = %q, want the explicit src/pattern.go", structuralProvider.receivedFocus)
	}
}

// Without a parsable hit there is nothing to derive: the structural step keeps
// its honest focus-required failure instead of guessing a selector.
func TestNoParsableHitLeavesFocusEmpty(t *testing.T) {
	retrievalProvider := &fakeProvider{
		name: planner.ProviderRetrieval, available: true,
		obs: Observation{State: evidence.Observed, Confidence: 0.5, Coverage: 0.35,
			Records: []evidence.Record{retrievalRecord("shell/completion.fish"), retrievalRecord("README.md")}},
	}
	structuralProvider := &fakeProvider{
		name: planner.ProviderStructural, available: true, err: errors.New("structural: intent requires a focus selector"),
		obs: Observation{},
	}
	engine := New(retrievalProvider, structuralProvider)
	result, err := engine.Run(context.Background(), Request{
		Question: "how does the match flow run?", Intent: planner.IntentFlow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if structuralProvider.receivedFocus != "" {
		t.Fatalf("structural focus = %q, want empty", structuralProvider.receivedFocus)
	}
	for _, fact := range result.Facts {
		if fact.Subject == "focus" {
			t.Fatalf("focus derivation was recorded without a parsable hit: %+v", fact)
		}
	}
}
