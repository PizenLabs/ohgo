package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func planIssueCodes(issues []contract.GroundingIssue) map[string]bool {
	codes := map[string]bool{}
	for _, issue := range issues {
		codes[issue.Code] = true
	}
	return codes
}

// A pre-prose plan is audited by the same claim rules as the final answer. A
// whole-service implementation claim backed only by the entry point is refused
// before any answer prose exists.
func TestReviewAnswerPlanRefusesUnsupportedImplementationClaim(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("backend/cmd/product-service/main.go", "package main", 20),
	}}}
	plan := AnswerPlan{Claims: []string{"Product-service is fully implemented."}}
	issues := ReviewAnswerPlan(claimContract(), turns, plan, EvidenceProvenance{})
	codes := planIssueCodes(issues)
	if !codes["unsupported_implementation_claim"] && !codes["unsupported_completeness_claim"] {
		t.Fatalf("plan issues = %+v, want an implementation refusal", issues)
	}

	supportedTurns := []Turn{{Results: []ToolOutcome{
		claimStructureFiles("backend/internal/product", []string{
			"backend/internal/product/service.go",
		}),
		claimRead("backend/internal/product/service.go", "package product", 40),
	}}}
	issues = ReviewAnswerPlan(claimContract(), supportedTurns, plan, EvidenceProvenance{})
	codes = planIssueCodes(issues)
	if codes["unsupported_implementation_claim"] || codes["unsupported_completeness_claim"] {
		t.Fatalf("scoped source still refused the plan: %+v", issues)
	}
}

// A manifest declaration is enough to name the stack. A behavioral claim about
// the same dependency still requires a source operation.
func TestReviewAnswerPlanDistinguishesStackFromBehavior(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("backend/go.mod", "module ecommerce\nrequire (\n"+
			"  gorm.io/gorm v1.25.5\n"+
			"  gorm.io/driver/postgres v1.5.4\n"+
			"  github.com/redis/go-redis/v9 v9.3.1\n"+
			")", 52),
	}}}
	stack := AnswerPlan{Claims: []string{"The backend uses GORM, PostgreSQL, and Redis."}}
	issues := ReviewAnswerPlan(claimContract(), turns, stack, EvidenceProvenance{})
	if planIssueCodes(issues)["unsupported_dependency_claim"] {
		t.Fatalf("a manifest-backed stack was refused: %+v", issues)
	}

	behavior := AnswerPlan{Claims: []string{"The backend uses Redis for caching."}}
	issues = ReviewAnswerPlan(claimContract(), turns, behavior, EvidenceProvenance{})
	if !planIssueCodes(issues)["unsupported_dependency_claim"] {
		t.Fatalf("a behavioral dependency claim was accepted: %+v", issues)
	}
}

// A summary saying the server has a React web UI is supported by source
// imports even when the sentence describing the project uses "written in Go".
// That clause names the server language, not an operational React write.
func TestReviewAnswerPlanAcceptsReactSummaryFromObservedImports(t *testing.T) {
	plan := AnswerPlan{Claims: []string{
		"A self-hosted push-notification server written in Go (module `github.com/gotify/server/v3`), with a React web UI.",
	}}
	turns := []Turn{{Results: []ToolOutcome{
		{ToolName: "grep", Args: map[string]any{"pattern": "React", "path": "ui/src"},
			Result: Result{
				Text:    "ui/src/client/Clients.tsx:\n  1: import React, {useEffect} from 'react';",
				Details: map[string]any{"files": 1, "pattern": "React", "shown": 1},
			}},
		claimRead("ui/src/client/Clients.tsx",
			"import React, {useEffect} from 'react';\nexport default function Clients() { return null; }", 42),
	}}}
	issues := ReviewAnswerPlan(claimContract(), turns, plan, EvidenceProvenance{})
	if planIssueCodes(issues)["unsupported_dependency_claim"] {
		t.Fatalf("observed React imports refused the summary plan: %+v", issues)
	}
	if issues := ReviewAnswerPlan(claimContract(), nil, plan, EvidenceProvenance{}); !planIssueCodes(issues)["unsupported_dependency_claim"] {
		t.Fatalf("unobserved React summary was accepted: %+v", issues)
	}
}

// A source read that shows the ORM operation is evidence for the operation
// claim. Requiring a constructor call first refused "writes inside a GORM
// transaction" even when the read contained Transaction and Create.
func TestReviewAnswerPlanAcceptsObservedORMTransaction(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("backend/internal/order/repository/repository.go", `package repository

import "gorm.io/gorm"

type repository struct{ db *gorm.DB }

func (r *repository) Create(ctx context.Context, order *domain.Order) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(order).Error; err != nil {
			return err
		}
		return nil
	})
}
`, 47),
	}}}
	plan := AnswerPlan{Claims: []string{
		"The repository writes the order and its items inside a single GORM transaction.",
	}}
	issues := ReviewAnswerPlan(claimContract(), turns, plan, EvidenceProvenance{})
	if planIssueCodes(issues)["unsupported_dependency_claim"] {
		t.Fatalf("an observed GORM transaction was refused: %+v", issues)
	}
}

// Limitations are honest scope statements, not assertions. A plan that leaves
// an inspected-window detail open is not refused for it.
func TestReviewAnswerPlanDoesNotAuditLimitationsAsClaims(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("README.md", "# Project\nA Go service.", 20),
	}}}
	plan := AnswerPlan{
		Claims:      []string{"The repository contains a Go service."},
		Limitations: []string{"The internal package source was not read in this pass."},
	}
	issues := ReviewAnswerPlan(claimContract(), turns, plan, EvidenceProvenance{})
	for _, issue := range issues {
		if strings.Contains(strings.ToLower(issue.Detail), "internal package") {
			t.Fatalf("a limitation was audited as a claim: %+v", issues)
		}
	}
}

// A requested deliverable the plan honestly leaves unverified is a completion
// gap, not a claim the preflight may refuse. The final answer still has to
// state it.
func TestReviewAnswerPlanDoesNotRefuseAnHonestFacetLimitation(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("README.md", "# Project\nA Go service.", 20),
	}}}
	intent := claimContract()
	intent.RequiredFacets = []contract.RequiredFacet{{Facet: contract.FacetTests}}
	plan := AnswerPlan{
		Claims:      []string{"The repository contains a Go service."},
		Limitations: []string{"The test inventory was not inspected in this pass."},
	}
	if issues := ReviewAnswerPlan(intent, turns, plan, EvidenceProvenance{}); len(issues) != 0 {
		t.Fatalf("honest facet limitation refused the plan: %+v", issues)
	}
}

func TestParseAnswerPlanValidatesShape(t *testing.T) {
	plan, err := ParseAnswerPlan(map[string]any{
		"claims":      []any{"The project uses Go.", "The project uses Go."},
		"limitations": []any{"The UI was not inspected in this pass."},
	})
	if err != nil {
		t.Fatalf("ParseAnswerPlan: %v", err)
	}
	if len(plan.Claims) != 1 || len(plan.Limitations) != 1 {
		t.Fatalf("plan = %+v, want one deduplicated claim and one limitation", plan)
	}
	if _, err := ParseAnswerPlan(map[string]any{"claims": []any{}}); err == nil {
		t.Fatal("an empty plan was accepted")
	}
	if _, err := ParseAnswerPlan(map[string]any{"claims": []any{42}}); err == nil {
		t.Fatal("a non-string claim was accepted")
	}
}

// A refused plan is a control decision, not an execution failure. Completion
// must not turn it into a pending failure after the answer itself succeeds.
func TestRefusedAnswerPlanIsControlFeedbackNotAFailure(t *testing.T) {
	turns := []Turn{
		{Results: []ToolOutcome{{
			ToolName: AnswerPlanToolName,
			Args:     map[string]any{"claims": []any{"An unsupported claim."}},
			Result: Result{
				Text:         "answer plan refused",
				IsError:      true,
				FailureClass: ToolFailureAnswerPlan,
			},
		}}},
		{Results: []ToolOutcome{claimRead("README.md", "# Project\nA Go service.", 20)}},
	}
	verdict := claimVerdict(turns, "The project is a Go service.")
	if !verdict.Complete() {
		t.Fatalf("a refused plan vetoed completion: %s", verdict.Reason)
	}
}

// The accepted plan is a claim-strength contract, not a one-time gate. A
// documented claim may not become an unattributed world claim in the prose.
func TestReviewAnswerPlanConformanceCatchesStrengthenedClaim(t *testing.T) {
	plan := AnswerPlan{Claims: []string{
		"According to the README, storage is a local SQLite database with no hosted service, API key, or telemetry.",
	}}
	answer := "Everything is stored in a local SQLite database; the README states there is no hosted service, API key, or telemetry."
	issues := ReviewAnswerPlanConformance(nil, answer, plan)
	if len(issues) != 1 || issues[0].Code != "plan_claim_strengthened" {
		t.Fatalf("issues = %+v, want one strengthened documented claim", issues)
	}
	if !strings.Contains(issues[0].Claim, "Everything is stored") {
		t.Fatalf("issue named the wrong clause: %+v", issues[0])
	}
	if !strings.Contains(issues[0].Action, "According to the README") {
		t.Fatalf("repair did not carry the accepted wording: %+v", issues[0])
	}

	acceptedWording := "According to the README, storage is a local SQLite database; the README states there is no hosted service, API key, or telemetry."
	if issues := ReviewAnswerPlanConformance(nil, acceptedWording, plan); len(issues) != 0 {
		t.Fatalf("the accepted wording was refused: %+v", issues)
	}
}

// A plan with no documentation attribution cannot impose an attribution rule
// on a source-observed claim, and a plan ledger renders exactly the accepted
// claims it was given.
func TestAnswerPlanLedgerRendersAcceptedClaims(t *testing.T) {
	plan := AnswerPlan{
		Claims:      []string{"The root Cargo.toml declares seven crates.", "The CLI is defined in crates/gry-cli/src/main.rs."},
		Limitations: []string{"The internals were not read in this pass."},
	}
	got := RenderAnswerPlanLedger("Accepted:\n{{claims}}\nLimits:\n{{limitations}}", plan)
	for _, want := range []string{"The root Cargo.toml declares seven crates.", "The CLI is defined", "The internals were not read", "Limits:"} {
		if !strings.Contains(got, want) {
			t.Fatalf("ledger missing %q:\n%s", want, got)
		}
	}
	if issues := ReviewAnswerPlanConformance(nil, "The root Cargo.toml declares seven crates.", plan); len(issues) != 0 {
		t.Fatalf("a source-only plan imposed attribution: %+v", issues)
	}
}

// A generic subject asserted by both a documentation claim and a source claim
// is not documentation-only. The final answer may use it without repeating the
// README attribution.
func TestReviewAnswerPlanConformanceDoesNotAttributeObservedTerms(t *testing.T) {
	plan := AnswerPlan{Claims: []string{
		"According to the README, the backend is fully implemented.",
		"The backend is a Go service.",
	}}
	answer := "The backend serves HTTP and declares its module in backend/go.mod."
	if issues := ReviewAnswerPlanConformance(nil, answer, plan); len(issues) != 0 {
		t.Fatalf("an observed generic subject was treated as documentation-only: %+v", issues)
	}
}

// A directory named docs in a source observation is not documentation
// attribution. Treating it as one made "crates" documentation-only and refused
// a source-observed workspace fact.
func TestReviewAnswerPlanConformanceTreatsDirectoryListsAsObserved(t *testing.T) {
	plan := AnswerPlan{Claims: []string{
		"The repository root contains the crates, docs, eval, scripts, tests, and third_party directories.",
	}}
	answer := "- **Cargo.toml** (workspace, version 1.0.6, edition 2021, license Apache-2.0) defines seven crates: `gry-core`, `gry-store`."
	if issues := ReviewAnswerPlanConformance(nil, answer, plan); len(issues) != 0 {
		t.Fatalf("a source observation listing the docs directory became an attribution rule: %+v", issues)
	}
	// The reporting form still attributes: a documented claim may not become a
	// world fact.
	documented := AnswerPlan{Claims: []string{
		"The docs say storage is a local SQLite database.",
	}}
	if issues := ReviewAnswerPlanConformance(nil, "The project uses SQLite.", documented); len(issues) == 0 {
		t.Fatal("a documented claim was strengthened without attribution")
	}
}

// A plan for a broad account must carry every observed documentation/manifest
// conflict; detection that never reaches the answer is not useful.
func TestReviewAnswerPlanRequiresDetectedDocumentationConflict(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("README.md", "- **react-router-dom v6** (`^6.26.0`)", 81),
		claimRead("package.json", `{"dependencies":{"react-router-dom":"^7.7.0"}}`, 17),
	}}}
	provenance := EvidenceProvenance{DocumentationConflicts: []DocumentationConflict{{
		Dependency: "react-router-dom", DocumentedVersion: "v6", DeclaredVersion: "^7.7.0",
		DocumentationPath: "README.md", DocumentationLine: 81, ManifestPath: "package.json",
		DocumentedMajor: 6, DeclaredMajor: 7,
	}}}
	plan := AnswerPlan{Claims: []string{"src/App.tsx uses react-router-dom routes /shop and /admin."}}
	issues := ReviewAnswerPlan(claimContract(), turns, plan, provenance)
	if !planIssueCodes(issues)["unreported_documentation_conflict"] {
		t.Fatalf("a plan omitting the observed conflict was accepted: %+v", issues)
	}

	plan.Claims = append(plan.Claims,
		"The README says react-router-dom v6, while package.json declares ^7.7.0.")
	issues = ReviewAnswerPlan(claimContract(), turns, plan, provenance)
	if planIssueCodes(issues)["unreported_documentation_conflict"] {
		t.Fatalf("a plan naming both versions was refused: %+v", issues)
	}
}

// A sentence-level attribution records the documentation source, not every
// identifier in the sentence. Source identifiers and code tokens must not
// become attribution rules for the final answer.
func TestConformanceTracksOnlyDocumentationOnlyTerms(t *testing.T) {
	turns := []Turn{{Results: []ToolOutcome{
		claimRead("crates/gry-parse/src/extract.rs", "use tree_sitter::{Node, Parser, Tree};", 1200),
	}}}
	plan := AnswerPlan{Claims: []string{
		"According to the README, gry is local-first code intelligence for AI agents and uses tree_sitter.",
	}}
	answer := "As observed in source, gry-parse imports tree_sitter::{Node, Parser, Tree}."
	if issues := ReviewAnswerPlanConformanceDocumented(turns, answer, plan, []string{"agentic harness"}); len(issues) != 0 {
		t.Fatalf("a source identifier became a documentation rule: %+v", issues)
	}
	// A genuinely documentation-only term still enforces attribution.
	docOnly := AnswerPlan{Claims: []string{
		"According to the README, the project sends telemetry.",
	}}
	if issues := ReviewAnswerPlanConformanceDocumented(nil, "The project uses telemetry.", docOnly, []string{"telemetry"}); len(issues) == 0 {
		t.Fatal("a documentation-only term lost its attribution rule")
	}
}

// The plan preflight must not accept a plan while the completion gate still
// reports an evidence gap. An accepted plan tells the model to stop calling
// tools; the completion gate then withdraws the answer. The two verdicts must
// agree.
func TestInformationalPlanReviewRefusesWhileEvidenceFrontierIsOpen(t *testing.T) {
	loop, err := New(Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{}), nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	loop.SetInformationalReviews(
		contract.IntentContract{Kind: contract.ObjectiveInformational, Objective: "Read CAPABILITIES.md"},
		func() EvidenceProvenance { return EvidenceProvenance{} },
		func() GroundingLimits { return GroundingLimits{} },
	)
	loop.SetEvidenceGap(func() string {
		return "runtime evidence was not sufficient for the objective (INSUFFICIENT) at stage explore; missing: target_state:CAPABILITIES.md"
	})
	issues := loop.cfg.AnswerPlanReview(nil, AnswerPlan{Claims: []string{"The document exists."}})
	found := false
	for _, issue := range issues {
		if issue.Code == "unsupported_evidence_frontier" &&
			strings.Contains(issue.Detail, "target_state:CAPABILITIES.md") {
			found = true
		}
	}
	if !found {
		t.Fatalf("plan issues = %+v, want the evidence-frontier refusal", issues)
	}
}

type gateOpenTool struct{}

func (gateOpenTool) Name() string        { return "read" }
func (gateOpenTool) Description() string { return "read a file" }
func (gateOpenTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object","properties":{}}`))
}
func (gateOpenTool) Approval() Approval            { return Approval{Tier: TierRead} }
func (gateOpenTool) Exclusive(map[string]any) bool { return false }
func (gateOpenTool) Execute(Context, map[string]any) Result {
	return Result{}
}

// A plan accepted for the withheld answer must not close the evidence surface
// a correction reopened to obtain a missing observation. Wording-only
// revisions still arrive closed and must remain answered from prose.
func TestAnswerPlanGateDoesNotCloseReopenedCorrectionSurface(t *testing.T) {
	loop := &Loop{cfg: Config{AnswerPlanReview: func([]Turn, AnswerPlan) []contract.GroundingIssue {
		return nil
	}}}
	tool := gateOpenTool{}
	open := loop.answerPlanGate(answerPlanGateInput{
		Built:         []Tool{tool},
		Active:        []Tool{tool},
		BoundaryKnown: true,
		Correcting:    true,
		PlanPassed:    true,
	})
	if open.Closed || len(open.Active) != 1 {
		t.Fatalf("reopened correction surface was closed: %+v", open)
	}
	closed := loop.answerPlanGate(answerPlanGateInput{
		Built:         []Tool{tool},
		BoundaryKnown: true,
		Correcting:    true,
		Closed:        true,
		PlanPassed:    true,
	})
	if !closed.Closed || len(closed.Active) != 0 {
		t.Fatalf("closed wording revision reopened a surface: %+v", closed)
	}
}

// An accepted answer plan is not a repository action. While the task still
// requires mutation or execution, the gate must keep the action tools offered
// and withhold only the accepted plan tool.
func TestAnswerPlanGateKeepsActionSurfaceWhileRepositoryWorkRemains(t *testing.T) {
	loop := &Loop{cfg: Config{AnswerPlanReview: func([]Turn, AnswerPlan) []contract.GroundingIssue {
		return nil
	}}}
	read := gateOpenTool{}
	write := &scriptedTool{name: "write"}
	plan := &scriptedTool{name: AnswerPlanToolName}
	out := loop.answerPlanGate(answerPlanGateInput{
		Built:          []Tool{read, write, plan},
		Active:         []Tool{read, write, plan},
		Evidence:       []Tool{read, write},
		BoundaryKnown:  true,
		PlanPassed:     true,
		ActionRequired: true,
	})
	if out.Closed {
		t.Fatalf("accepted plan closed the action surface: %+v", out)
	}
	if toolNamed(out.Active, AnswerPlanToolName) != nil {
		t.Fatalf("accepted plan stayed offered: %+v", toolNames(out.Active))
	}
	if toolNamed(out.Active, "read") == nil || toolNamed(out.Active, "write") == nil {
		t.Fatalf("action tools were not retained: %+v", toolNames(out.Active))
	}
	if !strings.Contains(out.Withheld, "repository work remains") {
		t.Fatalf("withheld reason = %q, want the remaining repository work named", out.Withheld)
	}
}
