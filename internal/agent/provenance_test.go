package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func provenanceContract(objective string) contract.IntentContract {
	return contract.IntentContract{
		Kind:      contract.ObjectiveInformational,
		Objective: objective,
	}
}

// A documentation-only term stated as an observed fact is a review boundary.
func TestDocumentationClaimRequiresAttribution(t *testing.T) {
	provenance := EvidenceProvenance{
		RequireAttribution: true,
		HasDocumentation:   true,
		DocumentationTerms: []string{"postgresql", "redis", "kubernetes"},
	}
	answer := "The platform uses PostgreSQL, Redis, and Kubernetes."
	assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance)
	if assessment.Pass() {
		t.Fatal("an unattributed documentation claim passed as observed fact")
	}
	if !strings.Contains(assessment.Reason(), "documentation-only term") {
		t.Fatalf("reason = %q, want a documentation-provenance reason", assessment.Reason())
	}

	// A lowercase spelling is the same claim.
	answer = "The project uses postgresql."
	if assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance); assessment.Pass() {
		t.Fatal("a lower-case documentation claim passed as observed fact")
	}

	// A concrete metric is a claim even though it is not a proper name.
	provenance.DocumentationTerms = []string{"99.9", "100"}
	answer = "It handles 100+ requests per second with 99.9% uptime."
	if assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance); assessment.Pass() {
		t.Fatal("an unattributed documentation metric passed as observed fact")
	}
}

// A heading that attributes a section covers the claims under it, and the next
// unattributed heading ends that provenance. This is how a truthful analysis
// separates a README summary from observed implementation facts.
func TestAttributedSectionCoversItsClaims(t *testing.T) {
	provenance := EvidenceProvenance{
		RequireAttribution: true,
		HasDocumentation:   true,
		DocumentationTerms: []string{"postgresql", "redis", "react"},
	}
	answer := `## What the README Claims

- Backend: Go
- Frontend: React
- Infrastructure: PostgreSQL, Redis

## What Actually Exists

There is no React frontend and no PostgreSQL configuration; the source is a single HTTP server.`
	if assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance); !assessment.Pass() {
		t.Fatalf("a section-attributed analysis was rejected: %s", assessment.Reason())
	}
}

// Asserting that a documented claim is absent is not promoting it to fact.
func TestAbsenceAssertionIsNotADocumentationClaim(t *testing.T) {
	provenance := EvidenceProvenance{
		RequireAttribution: true,
		HasDocumentation:   true,
		DocumentationTerms: []string{"postgresql", "redis"},
	}
	answer := "PostgreSQL is not present in the repository, and Redis is not configured."
	if assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance); !assessment.Pass() {
		t.Fatalf("an absence assertion was rejected: %s", assessment.Reason())
	}
}

// Naming the documentation source is enough: the claim remains a claim about
// what the project says, not a fabricated implementation observation.
func TestAttributedDocumentationClaimPasses(t *testing.T) {
	provenance := EvidenceProvenance{
		RequireAttribution: true,
		HasDocumentation:   true,
		DocumentationTerms: []string{"postgresql", "redis", "kubernetes"},
	}
	answer := "According to the README, the platform uses PostgreSQL, Redis, and Kubernetes."
	if assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance); !assessment.Pass() {
		t.Fatalf("an attributed documentation claim was rejected: %s", assessment.Reason())
	}
	// Attribution in the preceding sentence also covers a following claim.
	answer = "The README describes the platform's stack. It uses PostgreSQL, Redis, and Kubernetes."
	if assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance); !assessment.Pass() {
		t.Fatalf("a claim covered by the preceding attribution was rejected: %s", assessment.Reason())
	}
}

// A term observed in the implementation is not documentation-only; the answer
// may state it without attribution.
func TestObservedImplementationTermPasses(t *testing.T) {
	provenance := EvidenceProvenance{
		RequireAttribution: true,
		HasDocumentation:   true,
		HasImplementation:  true,
		DocumentationTerms: []string{}, // the term was observed in source
	}
	answer := "The service uses PostgreSQL."
	if assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance); !assessment.Pass() {
		t.Fatalf("an observed implementation term was rejected: %s", assessment.Reason())
	}
}

// A generic role noun is not a documentation-only product claim, even when a
// README capitalises it mid-sentence.
func TestGenericAgentVocabularyIsNotADocumentationClaim(t *testing.T) {
	provenance := EvidenceProvenance{
		RequireAttribution: true,
		HasDocumentation:   true,
		DocumentationTerms: []string{"agents", "assistants"},
	}
	answer := "Agents coordinate the tool loop while assistants draft text."
	if assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance); !assessment.Pass() {
		t.Fatalf("a generic role noun was treated as a documented implementation claim: %s", assessment.Reason())
	}
}

// A generic answer with no specific term is not a documentation claim.
func TestGenericAnswerHasNoProvenanceClaim(t *testing.T) {
	provenance := EvidenceProvenance{
		RequireAttribution: true,
		HasDocumentation:   true,
		DocumentationTerms: []string{"postgresql", "kubernetes"},
	}
	answer := "The answer is grounded in the observed files."
	if assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance); !assessment.Pass() {
		t.Fatalf("a generic answer was rejected: %s", assessment.Reason())
	}
	// Generic project nouns and their plurals are not specific claims even if
	// a documentation heading capitalised them.
	provenance.DocumentationTerms = []string{"environment", "apis", "frameworks"}
	answer = "Environment variable management and APIs are supported by the frameworks."
	if assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance); !assessment.Pass() {
		t.Fatalf("a generic-noun answer was rejected: %s", assessment.Reason())
	}
}

// The provenance check applies only to a broad repository account. A targeted
// question or a non-repository answer is not forced to attribute.
func TestProvenanceOnlyAppliesToBroadRepositoryAccounts(t *testing.T) {
	provenance := EvidenceProvenance{
		RequireAttribution: false,
		HasDocumentation:   true,
		DocumentationTerms: []string{"postgresql"},
	}
	answer := "The project uses PostgreSQL."
	if assessment := AssessAnswerProvenance(provenanceContract("what is this project's license"), answer, provenance); !assessment.Pass() {
		t.Fatalf("a targeted answer was forced to attribute: %s", assessment.Reason())
	}
}

// A required external capability that never produced an observation is a
// review boundary even when the answer is otherwise well-formed.
func TestRequiredExternalObservationIsPartOfCompletion(t *testing.T) {
	turns := []Turn{{Assistant: ai.AssistantMessage{
		Content: []ai.ContentBlock{ai.TextContent{Text: "The local README describes a Go project."}},
	}}}
	intent := provenanceContract("check the project using the configured MCP server")
	got := EvaluateTaskCompletion(CompletionInput{
		Turns:    turns,
		Contract: intent,
		Provenance: EvidenceProvenance{
			ExternalRequired: true,
		},
	})
	if got.Complete() {
		t.Fatal("a required external capability was never observed but completion passed")
	}
	if !strings.Contains(got.Reason, "external knowledge") {
		t.Fatalf("reason = %q, want the external-observation reason", got.Reason)
	}

	got = EvaluateTaskCompletion(CompletionInput{
		Turns:    turns,
		Contract: intent,
		Provenance: EvidenceProvenance{
			ExternalRequired: true,
			ExternalObserved: true,
		},
	})
	if !got.Complete() {
		t.Fatalf("an observed external requirement was rejected: %s", got.Reason)
	}
}

// A bare small integer in documentation is too ambiguous to be a specific
// claim. "18 entries present" is the model's own count, not an assertion about
// the documented "React 18"; matching the token alone manufactured a false
// provenance review. Metrics and longer identifiers still count.
func TestBareSmallIntegerIsNotADocumentationClaim(t *testing.T) {
	provenance := EvidenceProvenance{
		RequireAttribution: true,
		HasDocumentation:   true,
		DocumentationTerms: []string{"18"},
	}
	answer := "The backend directory has 18 entries present locally."
	if assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance); !assessment.Pass() {
		t.Fatalf("an unrelated count was treated as a documentation claim: %s", assessment.Reason())
	}

	provenance.DocumentationTerms = []string{"100"}
	answer = "The service handles 100 requests per second."
	if assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer, provenance); assessment.Pass() {
		t.Fatal("a concrete documented metric passed as an observed fact")
	}
}

// A documentation-only term is a repairable claim, not a generic answer
// rejection. The correction must name the term and the action, so the model can
// attribute it or read the source without re-running the investigation.
func TestProvenanceReviewCarriesAClaimRepair(t *testing.T) {
	assessment := AssessAnswerProvenance(provenanceContract("analyze this project"),
		"The frontend uses HTMX for interactivity.",
		EvidenceProvenance{RequireAttribution: true, DocumentationTerms: []string{"htmx"}})
	if assessment.Pass() {
		t.Fatal("a documentation-only term was accepted")
	}
	repairs := assessment.Repairs()
	if len(repairs) != 1 {
		t.Fatalf("repairs = %+v, want one claim", repairs)
	}
	repair := repairs[0]
	if repair.Category != "attribution" || repair.Reference != "htmx" || repair.Requirement == "" || repair.Action == "" {
		t.Fatalf("repair = %+v, want attribution/htmx/requirement/action", repair)
	}
	if !strings.Contains(repair.Location, "HTMX") {
		t.Fatalf("location = %q, want the claim's sentence", repair.Location)
	}
}

// The pre-answer review can reject a documentation-only claim before the
// answer is published. The repair is the same structured attribution claim the
// completion audit would produce, so the loop can ask for a targeted fix.
func TestInformationalReviewRejectsDocumentationOnlyClaimBeforeCompletion(t *testing.T) {
	intent := provenanceContract("analyze this project")
	provenance := EvidenceProvenance{RequireAttribution: true, DocumentationTerms: []string{"htmx"}}
	answer := "The frontend uses HTMX for interactivity."
	if reason := ReviewInformationalAnswerWithProvenance(intent, nil, answer, provenance); reason == "" {
		t.Fatal("the pre-answer review accepted a documentation-only claim")
	}
	repairs := ReviewInformationalRepairsWithProvenance(intent, nil, answer, provenance)
	if len(repairs) != 1 || repairs[0].Category != "attribution" || repairs[0].Reference != "htmx" {
		t.Fatalf("repairs = %+v, want one attribution repair for htmx", repairs)
	}
}

// A correction must see every documentation-only claim in one pass. Reporting
// only the first one leaves the model to fix it, answer, and be rejected again
// for the next term — the regeneration loop this repair path exists to avoid.
func TestProvenanceReviewCollectsEveryDocumentedClaim(t *testing.T) {
	assessment := AssessAnswerProvenance(provenanceContract("analyze this project"),
		"The frontend uses HTMX for interactivity. The backend is a DDD example.",
		EvidenceProvenance{RequireAttribution: true, DocumentationTerms: []string{"htmx", "ddd"}})
	repairs := assessment.Repairs()
	if len(repairs) != 2 {
		t.Fatalf("repairs = %+v, want both documented claims", repairs)
	}
	if repairs[0].Reference != "htmx" || repairs[1].Reference != "ddd" {
		t.Fatalf("repairs = %+v, want htmx and ddd", repairs)
	}
}

// Ordinary domain nouns are the product's subject, not a specific documented
// claim. "Customer", "color", and "documents" are not provenance violations.
func TestCommonDomainNounsAreNotDocumentationClaims(t *testing.T) {
	answer := "The customer storefront offers color choices and documents the order flow."
	assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer,
		EvidenceProvenance{RequireAttribution: true, DocumentationTerms: []string{"customer", "color", "documents"}})
	if !assessment.Pass() {
		t.Fatalf("domain nouns were reviewed as documentation claims: %s", assessment.Reason())
	}
}

// Negation and "shared" are ordinary prose, not documentation-only claims.
func TestProseNegationIsNotADocumentationClaim(t *testing.T) {
	answer := "There is no runtime observation; the shared kernel is documented."
	assessment := AssessAnswerProvenance(provenanceContract("analyze this project"), answer,
		EvidenceProvenance{RequireAttribution: true, DocumentationTerms: []string{"no", "shared"}})
	if !assessment.Pass() {
		t.Fatalf("prose was reviewed as documentation claims: %s", assessment.Reason())
	}
}

// A detected documentation/manifest conflict must be stated with both observed
// sides. Repeating only the stale documented version is not a complete answer.
func TestAssessDocumentationConflictsRequiresBothSides(t *testing.T) {
	provenance := EvidenceProvenance{DocumentationConflicts: []DocumentationConflict{{
		Dependency:        "react-router-dom",
		DocumentedVersion: "v6",
		DeclaredVersion:   "^7.7.0",
		DocumentationPath: "README.md",
		DocumentationLine: 81,
		ManifestPath:      "package.json",
		DocumentedMajor:   6,
		DeclaredMajor:     7,
	}}}
	if assessment := AssessDocumentationConflicts(
		"src/App.tsx uses react-router-dom v6.", provenance); assessment.Pass() {
		t.Fatal("an answer repeating only the stale documented version passed")
	}
	answer := "README.md says react-router-dom v6, while package.json declares ^7.7.0."
	assessment := AssessDocumentationConflicts(answer, provenance)
	if !assessment.Pass() {
		t.Fatalf("an answer naming both versions was rejected: %s", assessment.Reason())
	}
}

// A help-text attribution is documentation attribution. The CLI's own usage
// text is where a command description comes from, so a claim introduced by
// "the help text documents ..." is not an unattributed implementation fact.
func TestHelpTextAttributionPasses(t *testing.T) {
	provenance := EvidenceProvenance{
		RequireAttribution: true,
		HasDocumentation:   true,
		DocumentationTerms: []string{"indexing", "sqlite"},
	}
	answer := "The CLI's help text documents the command as indexing a repository."
	if assessment := AssessAnswerProvenance(provenanceContract("explain this project"), answer, provenance); !assessment.Pass() {
		t.Fatalf("a help-text attribution was rejected: %s", assessment.Reason())
	}
	// Indexing is a generic process term, so it does not need attribution on
	// its own; a specific technology name still does.
	answer = "The tool performs indexing of a repository."
	if assessment := AssessAnswerProvenance(provenanceContract("explain this project"), answer, provenance); !assessment.Pass() {
		t.Fatalf("a generic indexing description was rejected: %s", assessment.Reason())
	}
	answer = "The tool stores data in SQLite."
	if assessment := AssessAnswerProvenance(provenanceContract("explain this project"), answer, provenance); assessment.Pass() {
		t.Fatal("an unattributed specific documentation claim passed")
	}
}

// A claim that explicitly cites a documentation file is attributed even when
// the source is a path such as docs/ARCHITECTURE.md rather than the word
// "README" or "documentation". Without path attribution, a correct citation of
// a documented fact triggers another repair pass for every documented term in
// the sentence.
func TestDocumentationPathAttributionCoversDocumentedTerms(t *testing.T) {
	provenance := EvidenceProvenance{
		RequireAttribution: true,
		HasDocumentation:   true,
		DocumentationTerms: []string{"wal", "fallback"},
	}
	answer := "docs/ARCHITECTURE.md lists SQLite tables including a WAL mode. " +
		"docs/CAPABILITIES.md describes a conservative lexical fallback."
	if assessment := AssessAnswerProvenance(provenanceContract("check this project and analyze what this project is about?"), answer, provenance); !assessment.Pass() {
		t.Fatalf("an explicit documentation-path attribution was rejected: %s", assessment.Reason())
	}
	// The path attribution must still require a reporting relation: merely
	// naming a docs path in an unrelated sentence does not excuse a claim.
	answer = "docs/ARCHITECTURE.md exists, and the implementation uses WAL mode."
	if assessment := AssessAnswerProvenance(provenanceContract("check this project and analyze what this project is about?"), answer, provenance); assessment.Pass() {
		t.Fatal("a bare docs path excused an unattributed claim")
	}
}
