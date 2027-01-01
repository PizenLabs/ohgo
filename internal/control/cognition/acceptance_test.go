package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

func interactionMutationShape() TaskShape {
	shape := BuildShape(contract.IntentContract{
		Kind:      contract.ObjectiveMutation,
		Objective: "support search on the site",
		Verification: []contract.VerificationRequirement{{
			Kind:        contract.VerifyAny,
			Observation: contract.ObserveInteraction,
		}},
	}, ShapeParams{Authority: "build"})
	// This fixture isolates the post-change acceptance proof from the
	// pre-action repository survey performed by the full run.
	shape.RepositoryScope = false
	shape.RequiredKnowledge = nil
	return shape
}

func criterionByKey(criteria []ProofCriterion, key string) (ProofCriterion, bool) {
	for _, criterion := range criteria {
		if criterion.Key == key {
			return criterion, true
		}
	}
	return ProofCriterion{}, false
}

// Existing evidence must map to the acceptance criterion it satisfies and the
// remaining proof must name the exact missing observation. A dispatched
// browser interaction is not verification: only the assertion after it closes
// the interaction criterion, and a wrong-modality check must not close it.
func TestAcceptanceLedgerMapsInteractionEvidenceToTheRemainingAssertion(t *testing.T) {
	shape := interactionMutationShape()
	evidence := NewEvidenceState()
	execution := ExecutionState{
		LastMutation:     -1,
		FirstMutation:    -1,
		LastVerification: -1,
		LastExecution:    -1,
	}

	ledger := AcceptanceLedger(shape, execution, evidence)
	interaction, ok := criterionByKey(ledger, "verification:interaction")
	if !ok {
		t.Fatalf("ledger has no interaction criterion: %+v", ledger)
	}
	if interaction.Status != ProofPending || !strings.Contains(interaction.Next, "browser_live") {
		t.Fatalf("interaction criterion before any evidence = %+v, want pending browser proof", interaction)
	}

	execution.Mutated = true
	execution.LastMutation = 2
	execution.MutatedPaths = []string{"index.html", "js/search.js"}
	evidence.Items = append(evidence.Items, EvidenceItem{
		ID:     "browser:act:click:#search-clear",
		Status: StatusKnown,
		Seq:    3,
	})
	ledger = AcceptanceLedger(shape, execution, evidence)
	change, ok := criterionByKey(ledger, "mutation_observed")
	if !ok || change.Status != ProofSatisfied || !strings.Contains(change.Evidence, "js/search.js") {
		t.Fatalf("mutation criterion = %+v, want satisfied with changed paths", change)
	}
	interaction, _ = criterionByKey(ledger, "verification:interaction")
	if interaction.Status != ProofPending ||
		!strings.Contains(interaction.Next, "browser_live assert") ||
		!strings.Contains(interaction.Next, "#search-clear") {
		t.Fatalf("pending interaction criterion = %+v, want the exact assert now", interaction)
	}

	// A geometry observation on the same selector does not prove a control
	// transitioned state; the interaction criterion must stay pending.
	execution.Verifications = []VerificationRecord{{
		Position: 4,
		Check:    contract.CheckAny,
		Class:    agent.VerificationVisual,
		Target: agent.TargetIdentity{
			Kind: "browser", Primary: "#search-input", Modality: "geometry",
		},
	}}
	ledger = AcceptanceLedger(shape, execution, evidence)
	interaction, _ = criterionByKey(ledger, "verification:interaction")
	if interaction.Status != ProofPending {
		t.Fatalf("geometry proof satisfied the interaction criterion: %+v", interaction)
	}

	// The interaction assertion after the dispatched click is the proof that
	// closes the criterion.
	execution.Verifications = append(execution.Verifications, VerificationRecord{
		Position: 5,
		Check:    contract.CheckAny,
		Class:    agent.VerificationBehavioral,
		Target: agent.TargetIdentity{
			Kind: "browser", Primary: "#search-input", Modality: "interaction",
		},
	})
	ledger = AcceptanceLedger(shape, execution, evidence)
	interaction, _ = criterionByKey(ledger, "verification:interaction")
	if interaction.Status != ProofSatisfied ||
		!strings.Contains(interaction.Evidence, "#search-input") ||
		!strings.Contains(interaction.Evidence, "interaction") {
		t.Fatalf("interaction criterion after passing assert = %+v, want satisfied with target evidence", interaction)
	}
}

// An ambiguous acceptance contract is a non-blocking advisory, not a pending
// proof obligation. A verified in-scope change clears its remaining next-step
// hint without inventing acceptance criteria.
func TestAcceptanceLedgerDowngradesAmbiguousContractToAdvisory(t *testing.T) {
	shape := BuildShape(workspace.BuildIntentContract("support search function"), ShapeParams{Authority: "build"})
	if shape.Kind != contract.ObjectiveMutation || !shape.ContractAmbiguous {
		t.Fatalf("shape = kind %s ambiguous %v, want an ambiguous mutation request", shape.Kind, shape.ContractAmbiguous)
	}
	execution := ExecutionState{
		Mutated:          true,
		LastMutation:     2,
		FirstMutation:    2,
		LastVerification: 3,
		LastExecution:    3,
		Verifications: []VerificationRecord{{
			Position: 3,
			Check:    contract.CheckAny,
			Class:    agent.VerificationBehavioral,
			Target:   agent.TargetIdentity{Kind: "browser", Primary: "#search-input", Modality: "interaction"},
		}},
	}
	ledger := AcceptanceLedger(shape, execution, NewEvidenceState())
	criterion, ok := criterionByKey(ledger, "acceptance_contract")
	if !ok {
		t.Fatalf("ambiguous contract missing its acceptance criterion: %+v", ledger)
	}
	if criterion.Status != ProofAdvisory {
		t.Fatalf("ambiguous acceptance criterion = %+v, want ADVISORY", criterion)
	}
	if criterion.Next == "" || !strings.Contains(criterion.Line(), "[i]") {
		t.Fatalf("ambiguous advisory = %+v, want the pending hint rendered non-blocking", criterion)
	}

	execution.VerifiedAfterMutation = true
	cleared := AcceptanceLedger(shape, execution, NewEvidenceState())
	clearedCriterion, _ := criterionByKey(cleared, "acceptance_contract")
	if clearedCriterion.Status != ProofAdvisory || clearedCriterion.Next != "" {
		t.Fatalf("verified in-scope change did not clear the advisory hint: %+v", clearedCriterion)
	}
}

// The runtime state must show the acceptance ledger and the exact assertion a
// pending browser interaction still owes, so the next turn finishes the proof
// instead of narrating another survey.
func TestRuntimeStateNamesThePendingBrowserAssertion(t *testing.T) {
	shape := interactionMutationShape()
	evidence := NewEvidenceState()
	evidence.Items = append(evidence.Items, EvidenceItem{
		ID:     "browser:act:click:#search-clear",
		Status: StatusKnown,
		Seq:    3,
	})
	execution := ExecutionState{
		Mutated:          true,
		LastMutation:     2,
		FirstMutation:    2,
		LastVerification: -1,
		LastExecution:    -1,
	}
	suff := EvaluateSufficiency(shape, evidence, execution, false)
	if !strings.Contains(strings.Join(suff.Next, " "), "browser_live assert") {
		t.Fatalf("sufficiency next = %v, want the pending browser assertion", suff.Next)
	}
	text := RenderState(shape, evidence, execution, suff, CandidateSet{}, 0, 0)
	for _, want := range []string{
		"Acceptance criteria (proof ledger):",
		"- [x] a repository change matching the request is observed",
		"- [ ] a passing interaction observation follows the last change",
		"browser_live assert on the state changed by click #search-clear",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("state block missing %q:\n%s", want, text)
		}
	}
}

// A well-defined link addition gets a concrete acceptance criterion from the
// inferred contract. The ledger names the exact artifact still missing instead
// of asking the user to invent an observable behavior.
func TestAcceptanceLedgerNamesInferredLinkArtifact(t *testing.T) {
	const link = "https://discord.gg/7T9tG2RF9"
	shape := BuildShape(workspace.BuildIntentContract("add discord with link: "+link), ShapeParams{Authority: "build"})
	if shape.ContractAmbiguous {
		t.Fatalf("shape = ambiguous, want an inferred acceptance contract: %+v", shape.ContractIssues)
	}
	if len(shape.Acceptance) != 1 {
		t.Fatalf("shape acceptance = %+v, want one inferred requirement", shape.Acceptance)
	}
	key := "acceptance:" + string(contract.AcceptanceContains) + ":" + link
	execution := ExecutionState{
		Mutated:          true,
		LastMutation:     2,
		FirstMutation:    2,
		LastVerification: 3,
		LastExecution:    -1,
		MutatedPaths:     []string{"components/SiteChrome.tsx"},
	}

	pending := AcceptanceLedger(shape, execution, NewEvidenceState())
	criterion, ok := criterionByKey(pending, key)
	if !ok {
		t.Fatalf("ledger has no inferred acceptance criterion: %+v", pending)
	}
	if criterion.Status != ProofPending || !strings.Contains(criterion.Next, "include") {
		t.Fatalf("pending acceptance criterion = %+v, want the missing artifact named", criterion)
	}
	if strings.Contains(criterion.Next, "ask the user") {
		t.Fatalf("inferred acceptance criterion asks the user: %+v", criterion)
	}

	evidence := NewEvidenceState()
	evidence.Items = append(evidence.Items, EvidenceItem{
		ID:         "mutation:components/SiteChrome.tsx",
		Status:     StatusKnown,
		Provenance: ProvenanceObservation,
		Summary:    "changed components/SiteChrome.tsx",
		Value:      "+<a href=\"" + link + "\">Discord</a>",
		Source:     Source{Tool: "edit", Path: "components/SiteChrome.tsx"},
		Seq:        2,
	})
	satisfied := AcceptanceLedger(shape, execution, evidence)
	criterion, ok = criterionByKey(satisfied, key)
	if !ok || criterion.Status != ProofSatisfied {
		t.Fatalf("satisfied acceptance criterion = %+v, want the mutation diff to close it", criterion)
	}
	if !strings.Contains(criterion.Evidence, "components/SiteChrome.tsx") || !strings.Contains(criterion.Evidence, link) {
		t.Fatalf("acceptance evidence = %q, want the changed path and link", criterion.Evidence)
	}
}

// A link supplied as the artifact to add is input data, not an external
// observation requirement. Requiring web_fetch for it blocked the change when
// the fetch returned nothing and spent tokens fetching content the request
// already supplied.
func TestInferredAcceptanceURLIsInputArtifactNotExternalKnowledge(t *testing.T) {
	const link = "https://discord.gg/7T9tG2RF9"
	intent := workspace.BuildIntentContract("add discord with link: " + link)
	if len(intent.Acceptance) != 1 || intent.Acceptance[0].Value != link {
		t.Fatalf("contract = %+v, want an inferred link acceptance", intent)
	}
	shape := BuildShape(intent, ShapeParams{Authority: "build"})
	if shape.External.Required {
		t.Fatalf("external = %+v, want the supplied link treated as an input artifact", shape.External)
	}
	for _, need := range shape.RequiredKnowledge {
		if need.Key == "external_observation" {
			t.Fatalf("required knowledge = %+v, want no external observation for an input artifact", shape.RequiredKnowledge)
		}
	}
}

// An observation cue before the URL still asks for external knowledge even
// when the URL is also embedded in the change. The two requirements are
// separate: the artifact is known, the page content is not.
func TestObservationCueBeforeAcceptedLinkStillRequiresExternalKnowledge(t *testing.T) {
	const link = "https://example.com/status"
	intent := workspace.BuildIntentContract("read " + link + " and add a link to it in the footer")
	if len(intent.Acceptance) == 0 {
		t.Fatalf("contract = %+v, want the link artifact inferred", intent)
	}
	shape := BuildShape(intent, ShapeParams{Authority: "build"})
	if !shape.External.Required {
		t.Fatal("a URL under an observation cue must still require external knowledge")
	}
}

// A link supplied as the artifact is input data even when the request names
// its target file, which is exactly when inferred acceptance is not created.
func TestTargetedLinkAdditionDoesNotRequireExternalKnowledge(t *testing.T) {
	intent := workspace.BuildIntentContract("add discord link to README.md: https://discord.gg/7T9tG2RF9")
	shape := BuildShape(intent, ShapeParams{Authority: "build"})
	if shape.External.Required {
		t.Fatalf("external = %+v, want the supplied link treated as an input artifact for a targeted addition", shape.External)
	}
}

// A creation imperative must keep the mutation surface open: write/edit are
// withheld from an execution-only shape, so the build could never create the
// requested artifact.
func TestCreationImperativeAllowsMutationInBuild(t *testing.T) {
	intent := workspace.BuildIntentContract("make flappy birds game end to end using html,css,js")
	shape := BuildShape(intent, ShapeParams{Authority: "build", Facts: RepositoryFacts{}})
	if !shape.Mutation.Allowed || !shape.Authority.MutationAllowed || shape.Authority.ReadOnly {
		t.Fatalf("shape = %s, want mutation allowed in BUILD", shape.Summary())
	}
}

// A URL with no artifact vocabulary remains external knowledge even when it
// appears inside a mutation request.
func TestReferenceOnlyURLStillRequiresExternalKnowledge(t *testing.T) {
	intent := workspace.BuildIntentContract("fix the bug mentioned at https://example.com/issue/12")
	shape := BuildShape(intent, ShapeParams{Authority: "build"})
	if !shape.External.Required {
		t.Fatalf("external = %+v, want a reference-only URL to remain an external requirement", shape.External)
	}
}

// A loopback URL names a server the workspace itself owns. Requiring external
// knowledge for it withdrew local tools and forced mcp/web discovery before a
// page could be built or its local interaction asserted.
func TestLoopbackURLIsLocalExecutionNotExternalKnowledge(t *testing.T) {
	for _, text := range []string{
		"create index.html and verify http://127.0.0.1:8225/index.html with browser_live",
		"build the page and open http://localhost:3000/index.html",
		"serve the site at http://[::1]:8080/ and verify it",
	} {
		shape := BuildShape(workspace.BuildIntentContract(text), ShapeParams{Authority: "build"})
		if shape.External.Required {
			t.Errorf("BuildShape(%q).External = %+v, want local loopback URL not external", text, shape.External)
		}
	}
}

// The avatar-link request must keep write and edit on the action surface: an
// execution-only shape withdraws both and traps the turn in explore even
// though the user explicitly asked for a repository change.
func TestAvatarLinkRequestOffersMutationTools(t *testing.T) {
	const link = "https://i.guim.co.uk/img/media/88f6/master/2560.jpg?width=1200"
	intent := workspace.BuildIntentContract("use this link '" + link + "' for avatar about")
	shape := BuildShape(intent, ShapeParams{Authority: "build", Facts: RepositoryFacts{JavaScript: true}})
	if shape.ContractAmbiguous {
		t.Fatalf("shape = ambiguous, want inferred link acceptance: %+v", shape.ContractIssues)
	}
	if !shape.Mutation.Allowed || !shape.Authority.MutationAllowed {
		t.Fatalf("shape mutation = %+v, want mutation allowed in BUILD", shape.Mutation)
	}
	if shape.External.Required {
		t.Fatalf("external = %+v, want the supplied avatar link treated as input", shape.External)
	}
	if len(shape.Acceptance) != 1 || shape.Acceptance[0].Value != link || shape.Acceptance[0].Label != "avatar" {
		t.Fatalf("acceptance = %+v, want the avatar link acceptance", shape.Acceptance)
	}
	tools := []agent.Tool{
		testTool{name: "read", tier: agent.TierRead},
		testTool{name: "write", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate}},
		testTool{name: "edit", tier: agent.TierWrite, classes: []agent.ActionClass{agent.ActionMutate, agent.ActionRequiresExisting}, ops: []contract.ChangeOp{contract.ChangeModify}},
	}
	suff := EvaluateSufficiency(shape, NewEvidenceState(), ExecutionState{}, false)
	set := Candidates(shape, NewEvidenceState(), ExecutionState{}, tools, shape.RepositoryFacts, suff)
	var names []string
	for _, tool := range set.Tools {
		names = append(names, tool.Name())
	}
	if strings.Join(names, ",") != "read,write,edit" {
		t.Fatalf("candidates = %v, want read,write,edit", names)
	}
}

// A URL whose path happens to contain an artifact word is still an external
// target when the request asks to inspect it; only the surrounding request
// vocabulary can mark a link as content to embed.
func TestArtifactWordInURLPathDoesNotSuppressExternalRequirement(t *testing.T) {
	intent := workspace.BuildIntentContract("use https://example.com/avatar.png to check the page")
	shape := BuildShape(intent, ShapeParams{Authority: "build"})
	if !shape.External.Required {
		t.Fatalf("external = %+v, want the URL treated as an external observation target", shape.External)
	}
	if shape.Mutation.Allowed {
		t.Fatalf("mutation = %+v, want no repository change for an observation request", shape.Mutation)
	}
}

// Placement and external observation are separate requirements even when both
// mention the same artifact word: one asks to embed a supplied link, the other
// asks to inspect an endpoint whose content or authentication is not supplied.
func TestArtifactPlacementAndExternalCheckAreDistinct(t *testing.T) {
	const link = "https://cdn.example.com/avatar.png"
	placements := []string{
		"use " + link + " for the avatar",
		"embed the avatar from " + link,
		"put the image at " + link + " in the header",
	}
	for _, text := range placements {
		shape := BuildShape(workspace.BuildIntentContract(text), ShapeParams{Authority: "build"})
		if shape.External.Required {
			t.Errorf("BuildShape(%q).External = %+v, want supplied link as input", text, shape.External)
		}
		if !shape.Mutation.Allowed {
			t.Errorf("BuildShape(%q).Mutation = %+v, want the placement classified as a change", text, shape.Mutation)
		}
	}
	observations := []string{
		"verify the avatar at " + link,
		"confirm the image at " + link + " loads",
		"validate the endpoint at " + link,
		"test the logo at " + link,
		"inspect the avatar at " + link,
	}
	for _, text := range observations {
		shape := BuildShape(workspace.BuildIntentContract(text), ShapeParams{Authority: "build"})
		if !shape.External.Required {
			t.Errorf("BuildShape(%q).External = %+v, want the URL as an external observation", text, shape.External)
		}
		if shape.Mutation.Allowed {
			t.Errorf("BuildShape(%q).Mutation = %+v, want no repository change for an inspection", text, shape.Mutation)
		}
	}
}

// When the page is already open after the last change, the next-step text
// names the open URL and forbids another open: repeating open/observe instead
// of acting on the control was how a bounded verification window was spent.
func TestRuntimeStateNamesTheAlreadyOpenPage(t *testing.T) {
	shape := interactionMutationShape()
	evidence := NewEvidenceState()
	evidence.Items = append(evidence.Items, EvidenceItem{
		ID:     "browser:open:http://127.0.0.1:8080/",
		Status: StatusKnown,
		Seq:    3,
	})
	execution := ExecutionState{
		Mutated:          true,
		LastMutation:     2,
		FirstMutation:    2,
		LastVerification: -1,
		LastExecution:    -1,
	}
	suff := EvaluateSufficiency(shape, evidence, execution, false)
	next := strings.Join(suff.Next, " ")
	for _, want := range []string{
		"already open at http://127.0.0.1:8080/",
		"do not call browser_live open again",
		"browser_live act",
		"browser_live assert",
	} {
		if !strings.Contains(next, want) {
			t.Fatalf("sufficiency next = %q, want %q", next, want)
		}
	}

	ledger := AcceptanceLedger(shape, execution, evidence)
	interaction, ok := criterionByKey(ledger, "verification:interaction")
	if !ok || interaction.Status != ProofPending ||
		!strings.Contains(interaction.Next, "already open at http://127.0.0.1:8080/") {
		t.Fatalf("interaction criterion = %+v, want the already-open page guidance", interaction)
	}

	// A page opened before the last change may serve the old build; the
	// guidance must not tell the model to act on that stale document.
	stale := NewEvidenceState()
	stale.Items = append(stale.Items, EvidenceItem{
		ID:     "browser:open:http://127.0.0.1:8080/",
		Status: StatusKnown,
		Seq:    1,
	})
	staleNext := strings.Join(EvaluateSufficiency(shape, stale, execution, false).Next, " ")
	if strings.Contains(staleNext, "already open at") {
		t.Fatalf("stale pre-change page was named as open: %q", staleNext)
	}
}

func layoutMutationShape(outcomes ...contract.LayoutOutcome) TaskShape {
	return TaskShape{
		Version:   ShapeVersion,
		Kind:      contract.ObjectiveMutation,
		Objective: "expand the game screen because the content is cut off",
		Authority: Authority{Workspace: "build", ExecutionAllowed: true, MutationAllowed: true},
		Mutation:  MutationScope{Allowed: true, Workspace: true},
		Intent:    "execute",
		Verification: []contract.VerificationRequirement{{
			Kind:        contract.VerifyAny,
			Observation: contract.ObserveBehavioral,
		}},
		LayoutOutcomes: outcomes,
	}
}

func sizingDiagnosisOutcome() agent.ToolOutcome {
	return agent.ToolOutcome{ToolName: "verify", Result: agent.Result{
		Text: "layout: FAIL", IsError: true, FailureClass: agent.ToolFailureVerification,
		Diagnosis: &agent.VerificationEvidence{
			Class:  agent.VerificationBehavioral,
			Target: agent.TargetIdentity{Kind: "browser", Primary: ".panel,.stage", Modality: "geometry", Viewport: "1280x800"},
		},
	}}
}

func sizingPassOutcome(assertions []agent.LayoutAssertion, rects []agent.LayoutRect) agent.ToolOutcome {
	return agent.ToolOutcome{ToolName: "verify", Result: agent.Result{
		Text: "layout: PASS", Verifies: true, Executes: true, Finished: true,
		Verification: &agent.VerificationEvidence{
			Class:  agent.VerificationBehavioral,
			Target: agent.TargetIdentity{Kind: "browser", Primary: ".panel,.stage", Modality: "geometry", Viewport: "1280x800"},
			Layout: &agent.LayoutEvidence{
				Viewports:  []string{"1280x800"},
				Assertions: assertions,
				Rects:      rects,
			},
		},
	}}
}

// A passing containment check cannot close a rendered expansion outcome. The
// projection stays in verification and names the missing measured proof so the
// model runs a size assertion instead of answering early.
func TestLayoutOutcomeKeepsProjectionInVerification(t *testing.T) {
	shape := layoutMutationShape(contract.LayoutGrow, contract.LayoutFit)
	baseRects := []agent.LayoutRect{
		{Viewport: "1280x800", Selector: ".panel", Left: 200, Top: 150, Right: 700, Bottom: 400, Width: 500, Height: 250},
		{Viewport: "1280x800", Selector: ".stage", Left: 100, Top: 80, Right: 1100, Bottom: 675, Width: 1000, Height: 595},
	}
	edit := agent.Turn{Results: []agent.ToolOutcome{{
		ToolName: "edit",
		Result:   agent.Result{Text: "edited", Mutates: true, AffectedPaths: []string{"index.html"}},
	}}}
	turns := []agent.Turn{
		{Results: []agent.ToolOutcome{sizingDiagnosisOutcome()}},
		edit,
		{Results: []agent.ToolOutcome{sizingPassOutcome(
			[]agent.LayoutAssertion{{Selector: ".panel", Within: ".stage"}}, baseRects)}},
	}
	execution := SummarizeExecution(turns)
	suff := EvaluateSufficiency(shape, NewEvidenceState(), execution, false)
	if suff.Stage != StageVerify || suff.State != Insufficient {
		t.Fatalf("sufficiency = state:%s stage:%s kind:%s missing:%v reasons:%v, want insufficient verify", suff.State, suff.Stage, suff.Kind, suff.Missing, suff.Reasons)
	}
	if !containsString(suff.Missing, "layout:grow") {
		t.Fatalf("missing = %v, want layout:grow", suff.Missing)
	}
	grow, ok := criterionByKey(suff.Acceptance, "layout:grow")
	if !ok || grow.Status != ProofPending || !strings.Contains(grow.Next, "min") {
		t.Fatalf("layout:grow criterion = %+v (ok=%v), want pending with the min-bound guidance", grow, ok)
	}
	fit, ok := criterionByKey(suff.Acceptance, "layout:fit")
	if !ok || fit.Status != ProofSatisfied {
		t.Fatalf("layout:fit criterion = %+v (ok=%v), want satisfied by the measured containment", fit, ok)
	}

	minWidth := 900.0
	turns = append(turns, agent.Turn{Results: []agent.ToolOutcome{sizingPassOutcome(
		[]agent.LayoutAssertion{
			{Selector: ".stage", Edge: "width", Min: &minWidth},
			{Selector: ".panel", Within: ".stage"},
		}, baseRects)}})
	execution = SummarizeExecution(turns)
	suff = EvaluateSufficiency(shape, NewEvidenceState(), execution, false)
	if containsString(suff.Missing, "layout:grow") || containsString(suff.Missing, "layout:fit") {
		t.Fatalf("missing = %v, want the measured outcome proofs accepted", suff.Missing)
	}
	grow, ok = criterionByKey(suff.Acceptance, "layout:grow")
	if !ok || grow.Status != ProofSatisfied || !strings.Contains(grow.Evidence, ".stage width") {
		t.Fatalf("layout:grow criterion = %+v (ok=%v), want satisfied by the measured size", grow, ok)
	}
}
