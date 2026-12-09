package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// relationshipShape is a relationship question whose target facet is satisfied
// by a reference lookup and whose relationship facet needs a bound edge.
func relationshipShape(t *testing.T) TaskShape {
	t.Helper()
	return BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: "Who calls Store.Save? Report every call site with file and line.",
	}, ShapeParams{Authority: "ask", Intent: "read", Facts: RepositoryFacts{Go: true}})
}

// refsOutcome is one reference lookup for the target. totals/unknown describe
// what the structural capability reported.
func refsOutcome(callID string, edges, references, dynamic, unresolved int) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID:   callID,
		ToolName: "refs",
		Args:     map[string]any{"symbol": "Store.Save", "relation": "callers"},
		Result: agent.Result{
			Text: "status: no_edges\ndynamic_calls: " + itoa(dynamic) + "\n",
			Details: map[string]any{
				"status":           "no_edges",
				"symbol":           "Store.Save",
				"found":            true,
				"complete":         false,
				"partial":          false,
				"truncated":        false,
				"parse_failures":   0,
				"total_edges":      edges,
				"total_references": references,
				"unknown": map[string]any{
					"dynamic_calls":   dynamic,
					"unresolved_uses": unresolved,
					"ambiguous_uses":  0,
				},
				"coordinates": []map[string]any{{
					"kind": "target", "path": "store.go", "line": 7, "symbol": "Store.Save",
				}},
			},
		},
	}
}

// structureOutcome is one relationship-view inventory query for the same
// target. Its edges list is empty when the view could not bind them.
func structureOutcome(callID string) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID:   callID,
		ToolName: "structure",
		Args:     map[string]any{"view": "relations", "symbol": "Store.Save"},
		Result: agent.Result{
			Text: "view: relations\nfound: true\nedges: 0\ndynamic_calls: 4\n",
			Details: map[string]any{
				"status":         "ok",
				"view":           "relations",
				"selector":       "Store.Save",
				"found":          true,
				"truncated":      false,
				"parse_failures": 0,
				"edges":          []map[string]any{},
				"callers":        []map[string]any{},
				"unknown": map[string]any{
					"dynamic_calls":   4,
					"unresolved_uses": 0,
					"ambiguous_uses":  0,
				},
				"coordinates": []map[string]any{{
					"kind": "target", "path": "store.go", "line": 7, "symbol": "Store.Save",
				}},
			},
		},
	}
}

// One mechanism's definitive negative is not enough. The reference query can
// report unresolved dispatch while the structural inventory would still bind
// the same sites, so the facet stays open until both mechanisms report a
// negative. Only then may the answer state the relationship as UNKNOWN.
func TestUnbindableRelationshipFacetRequiresEveryMechanism(t *testing.T) {
	shape := relationshipShape(t)
	state := NewEvidenceState()
	state.ensureRequirements(shape)

	state.ObserveOutcome(refsOutcome("refs-1", 0, 0, 4, 0))
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if !containsString(suff.Missing, FacetKey(FacetRelationship)) {
		t.Fatalf("one refs negative closed the facet early: missing=%v facets=%v", suff.Missing, suff.Facets)
	}

	state.ObserveOutcome(refsOutcome("refs-2", 0, 0, 4, 0))
	suff = EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if !containsString(suff.Missing, FacetKey(FacetRelationship)) {
		t.Fatalf("a repeated refs negative closed the facet: missing=%v facets=%v", suff.Missing, suff.Facets)
	}

	state.ObserveOutcome(structureOutcome("structure-1"))
	suff = EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if suff.State != Sufficient || suff.Stage != StageAnswer {
		t.Fatalf("sufficiency = %s/%s, want SUFFICIENT/answer; missing=%v facets=%v",
			suff.State, suff.Stage, suff.Missing, suff.Facets)
	}
	if len(suff.Unresolved) == 0 || !strings.Contains(strings.Join(suff.Unresolved, " "), "UNKNOWN") {
		t.Fatalf("the limitation was not reported: %+v", suff.Unresolved)
	}
	status := facetStatus(suff.Facets, FacetRelationship)
	if status.State != FacetUnresolved {
		t.Fatalf("relationship facet = %s, want UNRESOLVED", status.State)
	}
	if len(missingFacetLabels(suff.Facets)) != 0 {
		t.Fatalf("an unresolved facet is still reported as missing: %v", missingFacetLabels(suff.Facets))
	}
	rendered := RenderState(shape, state, ExecutionState{}, suff,
		CandidateSet{Tools: []agent.Tool{testTool{name: "read", tier: agent.TierRead}}},
		DefaultStateBlockBytes, DefaultStateBlockItems)
	if !strings.Contains(rendered, "(unresolved: relationship)") {
		t.Fatalf("the state does not disclose the unresolved facet:\n%s", rendered)
	}
}

// A non-relationship structure view (files, overview) says nothing about an
// edge and must not spend a mechanism's negative report.
func TestNonRelationshipStructureViewDoesNotResolveTheFacet(t *testing.T) {
	shape := relationshipShape(t)
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	state.ObserveOutcome(refsOutcome("refs-1", 0, 0, 4, 0))
	overview := structureOutcome("structure-1")
	overview.Result.Details.(map[string]any)["view"] = "files"
	state.ObserveOutcome(overview)
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if !containsString(suff.Missing, FacetKey(FacetRelationship)) {
		t.Fatalf("a non-relationship inventory resolved the facet: missing=%v facets=%v", suff.Missing, suff.Facets)
	}
}

// A bound edge satisfies the facet normally; the unresolved path must not fire
// when the capability did its job.
func TestBoundRelationshipFacetStaysSatisfied(t *testing.T) {
	shape := relationshipShape(t)
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	state.ObserveOutcome(refsOutcome("refs-1", 1, 1, 0, 0))
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	status := facetStatus(suff.Facets, FacetRelationship)
	if status.State != FacetSatisfied {
		t.Fatalf("relationship facet = %s with a bound edge, want SATISFIED", status.State)
	}
	if suff.State != Sufficient {
		t.Fatalf("sufficiency = %s with every facet satisfied, want SUFFICIENT (missing=%v)", suff.State, suff.Missing)
	}
}

// Partial, truncated, or target-less results are not definitive negatives.
// Resolving the facet from them would accept "not established" from an
// incomplete observation.
func TestIncompleteRelationshipReportsDoNotResolveTheFacet(t *testing.T) {
	shape := relationshipShape(t)
	for name, mutate := range map[string]func(agent.ToolOutcome) agent.ToolOutcome{
		"truncated": func(outcome agent.ToolOutcome) agent.ToolOutcome {
			outcome.Result.Details.(map[string]any)["truncated"] = true
			return outcome
		},
		"parse-failure": func(outcome agent.ToolOutcome) agent.ToolOutcome {
			outcome.Result.Details.(map[string]any)["parse_failures"] = 1
			return outcome
		},
		"target-not-found": func(outcome agent.ToolOutcome) agent.ToolOutcome {
			outcome.Result.Details.(map[string]any)["found"] = false
			return outcome
		},
	} {
		t.Run(name, func(t *testing.T) {
			state := NewEvidenceState()
			state.ensureRequirements(shape)
			state.ObserveOutcome(mutate(refsOutcome("refs-1", 0, 0, 4, 0)))
			state.ObserveOutcome(mutate(refsOutcome("refs-2", 0, 0, 4, 0)))
			suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
			if !containsString(suff.Missing, FacetKey(FacetRelationship)) {
				t.Fatalf("%s resolved the facet from an incomplete observation: missing=%v facets=%v",
					name, suff.Missing, suff.Facets)
			}
		})
	}
}

func facetStatus(statuses []FacetStatus, facet EvidenceFacet) FacetStatus {
	for _, status := range statuses {
		if status.Facet == facet {
			return status
		}
	}
	return FacetStatus{}
}

// A later observation that binds the edge supersedes the limitation. The
// projection must not keep reporting a resolved relationship as unresolved.
func TestBoundEdgeClearsTheFacetLimitation(t *testing.T) {
	shape := relationshipShape(t)
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	state.ObserveOutcome(refsOutcome("refs-1", 0, 0, 4, 0))
	state.ObserveOutcome(structureOutcome("structure-1"))
	if unresolved := state.requirementUnresolved(FacetKey(FacetRelationship)); unresolved == "" {
		t.Fatal("fixture did not record the limitation")
	}
	state.ObserveOutcome(refsOutcome("refs-2", 1, 1, 0, 0))
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if status := facetStatus(suff.Facets, FacetRelationship); status.State != FacetSatisfied {
		t.Fatalf("relationship facet = %s after a bound edge, want SATISFIED", status.State)
	}
	if len(suff.Unresolved) != 0 {
		t.Fatalf("a resolved facet is still reported unresolved: %v", suff.Unresolved)
	}
}

// interfaceSelectorOutcome is a reference lookup for a method declared on an
// interface. The index cannot address the selector, but it reports the base
// type so the runtime can distinguish a limitation from an absent symbol.
func interfaceSelectorOutcome(callID string) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID:   callID,
		ToolName: "refs",
		Args:     map[string]any{"symbol": "Saver.Save", "relation": "callers"},
		Result: agent.Result{
			Text: "status: not_found\nselector_base: iface.Saver\nselector_base_kind: interface\n",
			Details: map[string]any{
				"status":           "not_found",
				"symbol":           "Saver.Save",
				"found":            false,
				"complete":         true,
				"truncated":        false,
				"parse_failures":   0,
				"total_edges":      0,
				"total_references": 0,
				"base_found":       true,
				"base_kind":        "interface",
				"base_selector":    "Saver",
				"base_symbol":      "iface.Saver",
				"base_path":        "store.go",
				"base_line":        4,
				"base_end_line":    6,
				"coordinates": []map[string]any{{
					"kind": "target", "path": "store.go", "line": 4, "end_line": 6,
					"symbol": "iface.Saver",
				}},
			},
		},
	}
}

// interfaceTypeOutcome observes the interface type itself with a reference
// edge, which is the coordinate that can still answer the question.
func interfaceTypeOutcome(callID string) agent.ToolOutcome {
	return agent.ToolOutcome{
		CallID:   callID,
		ToolName: "structure",
		Args:     map[string]any{"view": "relations", "symbol": "Saver"},
		Result: agent.Result{
			Text: "view: relations\nfound: true\nedges: 2\n",
			Details: map[string]any{
				"status":         "ok",
				"view":           "relations",
				"selector":       "Saver",
				"found":          true,
				"truncated":      false,
				"parse_failures": 0,
				"unknown":        map[string]any{"dynamic_calls": 0},
				"targets":        []map[string]any{{"kind": "type", "path": "store.go", "line": 4, "symbol": "iface.Saver"}},
				"edges":          []map[string]any{{"kind": "REFERENCES", "from": "iface.Saver", "to": "iface.MemStore"}},
				"coordinates":    []map[string]any{{"kind": "impact_target", "path": "store.go", "line": 4, "symbol": "iface.Saver"}},
			},
		},
	}
}

// An interface method selector is not an addressable static symbol. The two
// facets that depend on it become reported limitations, and the answer boundary
// opens instead of demanding a lookup the index cannot perform.
func TestInterfaceSelectorResolvesFacetLimitation(t *testing.T) {
	shape := relationshipShape(t)
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	state.ObserveOutcome(interfaceSelectorOutcome("refs-iface"))
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if suff.State != Sufficient || suff.Stage != StageAnswer {
		t.Fatalf("sufficiency = %s/%s, want SUFFICIENT/answer; missing=%v facets=%v",
			suff.State, suff.Stage, suff.Missing, suff.Facets)
	}
	joined := strings.Join(suff.Unresolved, " ")
	if !strings.Contains(joined, "interface") || !strings.Contains(joined, "Saver") {
		t.Fatalf("the limitation does not name the interface: %v", suff.Unresolved)
	}
	// The interface coordinate is the target; only the edge is unobtainable.
	if status := facetStatus(suff.Facets, FacetTarget); status.State != FacetSatisfied {
		t.Fatalf("target facet = %s, want SATISFIED by the interface coordinate", status.State)
	}
	if status := facetStatus(suff.Facets, FacetRelationship); status.State != FacetUnresolved {
		t.Fatalf("relationship facet = %s, want UNRESOLVED", status.State)
	}
	if len(missingFacetLabels(suff.Facets)) != 0 {
		t.Fatalf("an unresolved facet is still reported as missing: %v", missingFacetLabels(suff.Facets))
	}
}

// A not_found result without a base type is still an absent symbol, not an
// interface limitation. The facet must stay open so the model keeps looking.
func TestNotFoundWithoutBaseDoesNotResolveTheFacet(t *testing.T) {
	shape := relationshipShape(t)
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	outcome := interfaceSelectorOutcome("refs-missing")
	details := outcome.Result.Details.(map[string]any)
	delete(details, "base_found")
	delete(details, "base_kind")
	delete(details, "base_selector")
	delete(details, "base_symbol")
	delete(details, "base_path")
	delete(details, "base_line")
	delete(details, "base_end_line")
	delete(details, "coordinates")
	state.ObserveOutcome(outcome)
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if !containsString(suff.Missing, FacetKey(FacetTarget)) {
		t.Fatalf("an unbased not_found closed the target facet: missing=%v facets=%v", suff.Missing, suff.Facets)
	}
}

// Observing the interface type itself supersedes the selector limitation. The
// state must not keep reporting an unresolved target after a real coordinate
// was observed.
func TestInterfaceTypeObservationClearsSelectorLimitation(t *testing.T) {
	shape := relationshipShape(t)
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	state.ObserveOutcome(interfaceSelectorOutcome("refs-iface"))
	state.ObserveOutcome(interfaceTypeOutcome("structure-saver"))
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if len(suff.Unresolved) != 0 {
		t.Fatalf("the interface observation did not clear the limitation: %v", suff.Unresolved)
	}
	for _, facet := range []EvidenceFacet{FacetTarget, FacetRelationship} {
		if status := facetStatus(suff.Facets, facet); status.State != FacetSatisfied {
			t.Fatalf("%s facet = %s after observing the interface, want SATISFIED", facet, status.State)
		}
	}
}

// The projector records the unresolved facet in the report. That is the
// runtime state completion reads; it must not have to re-derive the interface
// negative from individual tool turns.
func TestProjectorRecordsUnresolvedFacet(t *testing.T) {
	shape := relationshipShape(t)
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	state.ObserveOutcome(interfaceSelectorOutcome("refs-iface"))
	projector := NewProjector(shape, state, RepositoryFacts{Go: true})
	projected := projector.Project(agent.ProjectionRequest{
		Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
		Tools: []agent.Tool{
			testTool{name: "read", tier: agent.TierRead},
			testTool{name: "structure", tier: agent.TierRead, classes: []agent.ActionClass{agent.ActionObserve, agent.ActionStructure}},
		},
	})
	found := false
	for _, key := range projected.Report.UnresolvedFacets {
		if key == FacetKey(FacetRelationship) {
			found = true
		}
	}
	if !found {
		t.Fatalf("report unresolved facets = %v, want %s", projected.Report.UnresolvedFacets, FacetKey(FacetRelationship))
	}
}
