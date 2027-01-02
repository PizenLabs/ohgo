package cognition

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/external/knowledge"
)

// EvidenceStatus is what the runtime currently knows about one fact.
type EvidenceStatus string

// Evidence statuses.
const (
	// StatusKnown means the fact was observed directly.
	StatusKnown EvidenceStatus = "KNOWN"
	// StatusUnknown means the fact is not known yet.
	StatusUnknown EvidenceStatus = "UNKNOWN"
	// StatusConflicting means two observations disagree.
	StatusConflicting EvidenceStatus = "CONFLICTING"
	// StatusDerived means the fact was inferred from other evidence.
	StatusDerived EvidenceStatus = "DERIVED"
	// StatusRequired means the fact is needed but has not been acquired.
	StatusRequired EvidenceStatus = "REQUIRED"
)

// Retention is how much of an observation must survive projection.
//
// The vocabulary is deliberately small and semantic. A diagnostic and a bug
// window are retained exactly; a directory listing or a search hit is
// structural; a large unrelated file read is eligible for a bounded excerpt;
// external content keeps its provenance and untrusted envelope; transient
// exploration output may be compacted to a line.
type Retention string

// Retention classes.
const (
	RetentionExact      Retention = "exact"
	RetentionStructural Retention = "structural"
	RetentionDerived    Retention = "derived"
	RetentionDiagnostic Retention = "diagnostic"
	RetentionExternal   Retention = "external"
	RetentionTransient  Retention = "transient"
)

// Provenance is what a repository observation actually observes.
//
// It keeps a README's description of the project distinct from a source read:
// both can be exact content, but only the source read establishes what the
// implementation does. The classification is derived from the path and the
// producing capability, never from model text.
type Provenance string

// Provenance classes.
const (
	// ProvenanceObservation is source code or a structural query: evidence of
	// what the implementation contains.
	ProvenanceObservation Provenance = "observation"
	// ProvenanceConfiguration is declared runtime or deployment configuration:
	// it states intended topology, not observed execution.
	ProvenanceConfiguration Provenance = "configuration"
	// ProvenanceDocumentation is README, docs, or another prose artifact: it
	// is evidence of what the project says about itself.
	ProvenanceDocumentation Provenance = "documentation"
	// ProvenanceManifest is a module or package manifest. It states dependency
	// or language facts, not architecture.
	ProvenanceManifest Provenance = "manifest"
	// ProvenanceGenerated is vendored or generated content. It is retained as
	// evidence but does not prove the project's own implementation.
	ProvenanceGenerated Provenance = "generated"
	// ProvenanceExternal is untrusted content from outside the workspace.
	ProvenanceExternal Provenance = "external"
	// ProvenanceDiagnostic is an error, check, or command result: a control
	// observation rather than a description of the implementation.
	ProvenanceDiagnostic Provenance = "diagnostic"
)

// Evidence bounds.
const (
	// MaxEvidenceValueBytes bounds one retained payload.
	MaxEvidenceValueBytes = 16 * 1024
	// MaxDiagnosticValueBytes bounds an exact error payload.
	MaxDiagnosticValueBytes = 8 * 1024
	// MaxEvidenceSummaryBytes bounds the model-facing one-line summary.
	MaxEvidenceSummaryBytes = 400
	// MaxEvidenceItems bounds the in-memory and persisted state. Trimming
	// removes low-value transient evidence first; conflicting, content-bearing,
	// and external observations are retained longest because they satisfy the
	// request's declared needs. Diagnostic command logs are retained only while
	// the bound allows.
	MaxEvidenceItems = 256
	// MaxEvidenceBytes bounds the retained payload total, so a checkpoint
	// cannot grow into a second transcript. Values are bounded per item and
	// the lowest-value items are evicted until the total fits. It is sized for
	// eight maximum-size exact observations: a smaller total evicted the item
	// describing an already-sent result, and projection then had to replay the
	// raw oversized message instead of its bounded excerpt.
	MaxEvidenceBytes = 8 * MaxEvidenceValueBytes
	// EvidenceVersion is the persisted schema version. Version 2 added
	// optional snapshot provenance to Source; version 3 adds language,
	// adapter, resolution, completeness, and truncation; version 4 adds
	// project-scope completeness; version 5 adds bounded structural counts
	// for claim support; version 6 adds inventory completeness, scope gaps,
	// and the producing structural view; version 7 adds a conclusion's
	// explicit unresolved code coordinates; version 8 adds structural evidence
	// facets; version 9 adds the bounded target-acquisition budget and the
	// verification-gap observation; version 10 adds the verification class and
	// the explicit open verification conflict; version 11 adds the explicit
	// rework boundary; version 12 adds the parent-observed delegation
	// lifecycle; version 13 adds the bounded observed-digest index so a
	// re-read after trim does not count as new evidence again. Older records
	// stay readable because every new field is optional and additive.
	// Version 14 adds Source.TransactionID for staged transaction evidence.
	// Version 15 adds Source.TypeChange for staged typechange classification
	// and Source.Command for task-specific check receipts.
	// Version 16 adds Source.Tier/Temporal/Adversarial and Source.Untransacted
	// for the verification tier decomposition. A version-15 reader would drop
	// those fields on its next write and could accept an ordinary check for a
	// temporal/adversarial requirement, so the barrier is required.
	// Version 17 adds Source.Layout (the measured geometry of a browser check).
	// A version-16 reader would drop it on its next write and could no longer
	// distinguish an asserted size from an unrelated containment check, so the
	// barrier is required.
	EvidenceVersion = 17
)

// Source records where one observation came from.
type Source struct {
	// Tool is the tool that produced it.
	Tool string `json:"tool,omitempty"`
	// CallID is the tool call identity, for replay and audit.
	CallID string `json:"callId,omitempty"`
	// Path is a repository-relative file or directory, when one applies.
	Path string `json:"path,omitempty"`
	// StartLine and EndLine bound an exact window.
	StartLine int `json:"startLine,omitempty"`
	EndLine   int `json:"endLine,omitempty"`
	// URL, Provider, and Trust describe external evidence.
	URL      string `json:"url,omitempty"`
	Provider string `json:"provider,omitempty"`
	Trust    string `json:"trust,omitempty"`
	// Check names a verification kind, when the observation is a check.
	Check string `json:"check,omitempty"`
	// Class is what the check observed: STATIC, TEST, or BEHAVIORAL. It is
	// separate from Check: a test command can execute code, while only a live
	// service or browser observation establishes runtime behavior. Empty
	// means STATIC, the conservative legacy reading.
	Class string `json:"class,omitempty"`
	// Scope is the repository-relative coverage a check reported, "*" for
	// every package. It lets the durable completion boundary verify that a
	// check covers what the contract asked for without re-deriving it.
	Scope string `json:"scope,omitempty"`
	// Target is the stable identity of the object a check observed. It binds a
	// defect diagnosis to the later recovery so a passing check on a healthy
	// sibling cannot stand in for the broken component.
	Target string `json:"target,omitempty"`
	// CandidateID is the enumerated candidate a check explicitly bound.
	CandidateID string `json:"candidateId,omitempty"`
	// Reference is the reference artifact the binding was made against.
	Reference string `json:"reference,omitempty"`
	// SnapshotID, GraphState, and Generation bind a structural observation to
	// the published snapshot that produced it. They are additive: a legacy
	// item without them is not treated as current.
	SnapshotID string `json:"snapshotId,omitempty"`
	GraphState string `json:"graphState,omitempty"`
	Generation uint64 `json:"generation,omitempty"`
	// Language, Adapter, and Resolution identify the syntax provenance of a
	// structural coordinate. They are empty for non-structural observations.
	Language   string `json:"language,omitempty"`
	Adapter    string `json:"adapter,omitempty"`
	Resolution string `json:"resolution,omitempty"`
	// Completeness is COMPLETE, PARTIAL, UNPARSED, or UNSUPPORTED. It is
	// independent of GraphState: a CURRENT snapshot can be structurally
	// partial.
	Completeness string `json:"completeness,omitempty"`
	// ScopeCompleteness is COMPLETE or PARTIAL for a structural snapshot's
	// project scope. Empty means the observation predates scope provenance or
	// is not structural.
	ScopeCompleteness string `json:"scopeCompleteness,omitempty"`
	// Truncated reports that the producing query hit its own bound.
	Truncated bool `json:"truncated,omitempty"`
	// InventoryCompleteness is COMPLETE or PARTIAL for a structural
	// snapshot's file inventory. It is independent of scope and structural
	// completeness: a complete file list can still contain unparsed source.
	InventoryCompleteness string `json:"inventoryCompleteness,omitempty"`
	// ExcludedRoots and ExcludedSourceFiles are the scope gaps a structural
	// observation disclosed. A nonzero count means an inventory is not
	// repository-wide even when its own result is untruncated.
	ExcludedRoots       int `json:"excludedRoots,omitempty"`
	ExcludedSourceFiles int `json:"excludedSourceFiles,omitempty"`
	// UnsupportedSources counts files whose language has no adapter. They are
	// inventoried but their content is not observed structurally.
	UnsupportedSources int `json:"unsupportedSources,omitempty"`
	// TransactionID names the optional transaction shadow a staged mutation
	// or transaction-bound verification belongs to. Empty means the host
	// workspace.
	TransactionID string `json:"transactionId,omitempty"`
	// TaskSpecific marks a repository check-script receipt that is valid only
	// for metadata-only mutations.
	TaskSpecific bool `json:"taskSpecific,omitempty"`
	// Command names the verification command a check receipt ran. It lets a
	// clean summary cite the exact task-specific check that passed.
	Command string `json:"command,omitempty"`
	// TypeChange marks staged mutation evidence whose filesystem kind changed
	// relative to the host. It keeps metadata-only transaction classification
	// from accepting a symlink materialization as an ordinary metadata edit.
	TypeChange bool `json:"typeChange,omitempty"`
	// Untransacted marks a mutation observed outside any agent-tx transaction.
	// It is evidence that the adversarial transaction tier failed; its absence
	// on legacy rows is not proof of containment.
	Untransacted bool `json:"untransacted,omitempty"`
	// Tier is the verification evidence tier (invariant, temporal, or
	// adversarial) the producing check recorded. Empty means invariant.
	Tier string `json:"tier,omitempty"`
	// Temporal carries the bounded observation window of a temporal check.
	// It is additive and optional; a legacy item has none and cannot satisfy a
	// temporal requirement.
	Temporal *agent.TemporalEvidence `json:"temporal,omitempty"`
	// Adversarial carries the negative evidence of an adversarial check.
	// Additive and optional; a legacy item has none and cannot satisfy an
	// adversarial requirement.
	Adversarial *agent.AdversarialEvidence `json:"adversarial,omitempty"`
	// Layout carries the measured geometry of a browser geometry check: the
	// assertions and the observed rects. It is what lets completion prove a
	// requested size or fit outcome instead of accepting any behavioral pass.
	Layout *agent.LayoutEvidence `json:"layout,omitempty"`
}

// EvidenceItem is one durable fact.
type EvidenceItem struct {
	// ID is a stable identity, e.g. "file:README.md".
	ID string `json:"id"`
	// Status is what the runtime knows.
	Status EvidenceStatus `json:"status"`
	// Retention is how the evidence survives projection.
	Retention Retention `json:"retention"`
	// Provenance is what the observation actually observes: implementation,
	// documentation, manifest, generated/vendored content, external content,
	// or a diagnostic.
	Provenance Provenance `json:"provenance,omitempty"`
	// Summary is a bounded model-facing description.
	Summary string `json:"summary"`
	// Value is the bounded retained payload. It is not sent whole by default;
	// projection chooses a view.
	Value string `json:"value,omitempty"`
	// Digest identifies the observed payload without duplicating it.
	Digest string `json:"digest,omitempty"`
	// Source records provenance and coordinates.
	Source Source `json:"source,omitempty"`
	// Counts retains the bounded numeric facts a structural result reported,
	// such as test_files and total. They are additive and optional; a claim
	// boundary must not have to parse a rendered line to know whether a
	// complete inventory observed zero test files.
	Counts map[string]int `json:"counts,omitempty"`
	// Complete reports that a listing or search result was not truncated.
	Complete bool `json:"complete,omitempty"`
	// Seq is the observation order, used to detect stale file state.
	Seq int `json:"seq,omitempty"`
	// Conflict explains a status of CONFLICTING.
	Conflict string `json:"conflict,omitempty"`
	// Executed reports that the observation came from a process that ran to a
	// successful terminal state. It is what separates a successful command,
	// which can support an execution objective, from a failed one, which is a
	// diagnostic. It is additive and optional: a legacy item without it is
	// treated as unknown, never as success.
	Executed bool `json:"executed,omitempty"`
	// Runtime reports that the observation is a live project runtime: a
	// service reached readiness, a check ran against it while it was alive,
	// and it did not exit. It is a stronger observation than Executed and is
	// the only one a runtime execution objective accepts. Additive and
	// optional: legacy items are not runtime observations.
	Runtime bool `json:"runtime,omitempty"`
	// View names the producing structural query (overview, files, tests, …)
	// when one applies. It lets the claim projection distinguish an inventory
	// from a targeted source observation without parsing the rendered line.
	View string `json:"view,omitempty"`
	// Facets names the evidence facets this observation establishes. It is
	// written from structured result fields at ingestion, never inferred from
	// the model's prose. Additive and optional: a legacy item without it uses
	// the facet fallbacks in facets.go.
	Facets []EvidenceFacet `json:"facets,omitempty"`
	// Unresolved names the concrete code coordinates a conclusion still
	// depends on. A conclusion is recorded for audit even when one of these is
	// unresolved, but it is not admissible until the runtime observes the
	// coordinate or a bounded attempt classifies the conclusion as UNRESOLVED.
	Unresolved []string `json:"unresolved,omitempty"`
}

// EvidenceClass is the claim-facing class of one observation.
//
// It is derived from the existing provenance, identity, and payload; it is not
// a second persisted model. The distinctions are load-bearing:
//
//	DOCUMENTATION   what the project says about itself
//	CONFIGURATION   declared topology or deployment
//	MANIFEST        declared modules and dependencies
//	INVENTORY       files, directories, or structural entities exist
//	SOURCE_PATH     a source coordinate exists; its content was not observed
//	SOURCE_CONTENT  source content was observed
//	SOURCE_IMPORT   observed source imports a dependency
//	SOURCE_USE      observed source performs an operation with a dependency
//	RUNTIME         behavior was observed while the project ran
//	STRUCTURAL      a structural relationship or declaration was observed
//	DIAGNOSTIC      the observation is a control or failure signal
//
// SOURCE_PATH and INVENTORY never support an implementation statement;
// SOURCE_IMPORT is not SOURCE_USE; and STRUCTURAL is not source content.
type EvidenceClass string

// Evidence classes.
const (
	EvidenceDocumentation EvidenceClass = "DOCUMENTATION"
	EvidenceConfiguration EvidenceClass = "CONFIGURATION"
	EvidenceManifest      EvidenceClass = "MANIFEST"
	EvidenceInventory     EvidenceClass = "INVENTORY"
	EvidenceSourcePath    EvidenceClass = "SOURCE_PATH"
	EvidenceSourceContent EvidenceClass = "SOURCE_CONTENT"
	EvidenceSourceImport  EvidenceClass = "SOURCE_IMPORT"
	EvidenceSourceUse     EvidenceClass = "SOURCE_USE"
	EvidenceRuntime       EvidenceClass = "RUNTIME"
	EvidenceStructural    EvidenceClass = "STRUCTURAL"
	EvidenceDiagnostic    EvidenceClass = "DIAGNOSTIC"
	EvidenceExternal      EvidenceClass = "EXTERNAL"
	EvidenceGenerated     EvidenceClass = "GENERATED"
)

// ReworkBoundary is a human instruction that the task's previous result does
// not complete the current request.
//
// It is weaker than a VerificationConflict: the user did not name a behavior
// that contradicts the check, only that more work is required. It is still
// durable state, not a model note: the change recorded before it belongs to an
// earlier request, so it cannot complete this one. A change observed after
// AtSeq supersedes the boundary without erasing the history.
type ReworkBoundary struct {
	// Claim is the user's request, bounded.
	Claim string `json:"claim,omitempty"`
	// AtSeq is the observation sequence at which the request was made.
	AtSeq int `json:"atSeq,omitempty"`
	// Execution reports that the task's deliverable is an observed execution
	// rather than a repository change. A new execution, not a check, then
	// supersedes the boundary.
	Execution bool `json:"execution,omitempty"`
	// Observation is the strongest observation the correction asked for. It
	// strengthens the task's completion boundary so the repaired change is
	// checked against the behavior the user named, not merely any check.
	Observation contract.Observation `json:"observation,omitempty"`
}

// VerificationConflictStatus is whether a user-reported behavior dispute is
// still awaiting investigation or has been answered by evidence.
type VerificationConflictStatus string

// Verification conflict states.
const (
	// VerificationConflictOpen means the reported behavior contradicts the
	// recorded verification and no behavioral investigation has answered it
	// yet.
	VerificationConflictOpen VerificationConflictStatus = "OPEN"
	// VerificationConflictResolved means a behavioral check ran after the
	// conflict. Resolution records pass or fail; it does not rewrite the
	// original verification.
	VerificationConflictResolved VerificationConflictStatus = "RESOLVED"
)

// VerificationConflict is an explicit dispute against one successful check.
//
// It is created only from a user report and a current verification record,
// never from model narration. A resolved conflict keeps its observation trail;
// it is not deleted. The next action is derived from the status: an open
// conflict requires behavioral investigation, while a resolved one lets the
// ordinary mutation/verification lifecycle continue.
type VerificationConflict struct {
	// Claim is the user's reported behavior, bounded.
	Claim string `json:"claim,omitempty"`
	// EvidenceID is the cognition verification item the report disputes.
	EvidenceID string `json:"evidenceId,omitempty"`
	// EvidenceSummary describes the disputed verification.
	EvidenceSummary string `json:"evidenceSummary,omitempty"`
	// ContradictionID is the task-layer contradiction record, when projected.
	// It lets the controller retire the contradiction after resolution without
	// deleting the history.
	ContradictionID string `json:"contradictionId,omitempty"`
	// AtSeq is the observation sequence of the disputed verification.
	AtSeq int `json:"atSeq,omitempty"`
	// Status is OPEN or RESOLVED.
	Status VerificationConflictStatus `json:"status,omitempty"`
	// Resolution is PASS or FAIL when a behavioral check answered the report.
	Resolution string `json:"resolution,omitempty"`
	// ResolvedBySeq is the observation sequence of the answering check.
	ResolvedBySeq int `json:"resolvedBySeq,omitempty"`
}

// Open reports whether the conflict still blocks ordinary progress.
func (c *VerificationConflict) Open() bool {
	return c != nil && c.Status == VerificationConflictOpen
}

// RecordVerificationConflict opens a conflict against one verification item.
func (s *EvidenceState) RecordVerificationConflict(claim, evidenceID, evidenceSummary string, atSeq int, contradictionID string) {
	if s == nil {
		return
	}
	s.VerificationConflict = &VerificationConflict{
		Claim:           strings.TrimSpace(claim),
		EvidenceID:      strings.TrimSpace(evidenceID),
		EvidenceSummary: strings.TrimSpace(evidenceSummary),
		ContradictionID: strings.TrimSpace(contradictionID),
		AtSeq:           atSeq,
		Status:          VerificationConflictOpen,
	}
}

// OpenVerificationConflict returns the conflict that still requires
// investigation, or nil. It is a read-only projection.
func (s *EvidenceState) OpenVerificationConflict() *VerificationConflict {
	if s == nil || s.VerificationConflict == nil || !s.VerificationConflict.Open() {
		return nil
	}
	conflict := *s.VerificationConflict
	return &conflict
}

// RecordRework records that the user asked for further work on the reviewed
// result. The boundary names the observation order it applies to and the kind
// of work that supersedes it (a repository change, or an execution for an
// execution objective), so a later action closes it without deleting the
// earlier evidence.
func (s *EvidenceState) RecordRework(claim string, atSeq int, execution bool, observation contract.Observation) {
	if s == nil {
		return
	}
	s.Rework = &ReworkBoundary{
		Claim:       strings.TrimSpace(claim),
		AtSeq:       atSeq,
		Execution:   execution,
		Observation: observation,
	}
}

// OpenRework returns the rework request that no later change has superseded,
// or nil. It is a read-only projection.
func (s *EvidenceState) OpenRework() *ReworkBoundary {
	if s == nil || s.Rework == nil || !s.ReworkOpen() {
		return nil
	}
	rework := *s.Rework
	return &rework
}

// ReworkOpen reports whether the user's request for further work is still
// unsatisfied. A definite change recorded after the request is the new work
// the request asked for; it supersedes the boundary without erasing history.
func (s *EvidenceState) ReworkOpen() bool {
	if s == nil || s.Rework == nil {
		return false
	}
	for _, item := range s.Items {
		if item.Seq <= s.Rework.AtSeq {
			continue
		}
		if strings.HasPrefix(item.ID, "mutation:") {
			return false
		}
		if !s.Rework.Execution {
			continue
		}
		// An execution objective is closed by a live runtime observation or a
		// completed command. A check that merely ran a command is not the
		// requested execution; the runtime observation or the command result
		// itself is.
		if item.Runtime || (item.Executed && item.Source.Check == "") {
			return false
		}
	}
	return true
}

// resolveVerificationConflict retires an open conflict when a behavioral
// observation answers it. A failed behavioral check is just as authoritative
// as a passing one: it confirms that the user's report needs a change, and the
// ordinary failure/verification rules then decide the next action.
func (s *EvidenceState) resolveVerificationConflict(outcome agent.ToolOutcome, seq int) {
	if s == nil || s.VerificationConflict == nil || !s.VerificationConflict.Open() {
		return
	}
	verification := outcome.Result.Verification
	if verification == nil || !verification.Class.Behavioral() || seq <= s.VerificationConflict.AtSeq {
		return
	}
	resolution := "FAIL"
	if !outcome.Result.IsError && outcome.Result.Verifies {
		resolution = "PASS"
	}
	s.VerificationConflict.Status = VerificationConflictResolved
	s.VerificationConflict.Resolution = resolution
	s.VerificationConflict.ResolvedBySeq = seq
}

// EvidenceClass derives the claim-facing class of an observation.
func (i EvidenceItem) EvidenceClass() EvidenceClass {
	if i.Status == StatusConflicting || i.Status == StatusUnknown || i.Status == StatusRequired {
		return EvidenceDiagnostic
	}
	if i.Runtime {
		return EvidenceRuntime
	}
	switch i.Provenance {
	case ProvenanceDocumentation:
		return EvidenceDocumentation
	case ProvenanceConfiguration:
		return EvidenceConfiguration
	case ProvenanceManifest:
		return EvidenceManifest
	case ProvenanceExternal:
		return EvidenceExternal
	case ProvenanceGenerated:
		return EvidenceGenerated
	case ProvenanceDiagnostic:
		return EvidenceDiagnostic
	}
	switch {
	case strings.HasPrefix(i.ID, "dir:"):
		return EvidenceInventory
	case strings.HasPrefix(i.ID, "search:glob:"):
		if len(globPaths(i.Value)) > 0 {
			return EvidenceSourcePath
		}
		return EvidenceDiagnostic
	case strings.HasPrefix(i.ID, "search:grep:"):
		if strings.TrimSpace(i.Value) == "" {
			return EvidenceDiagnostic
		}
		if matches, known := i.Counts["matches"]; (known && matches == 0) ||
			searchResultHasNoMatches(i.Value) {
			// A no-match search is not observed source content. Its text is a
			// diagnostic notice, not a matched line from the component. The
			// text check keeps a legacy checkpoint without Counts honest.
			return EvidenceDiagnostic
		}
		if !sourcePathIsImplementation(i.Source.Path) {
			return EvidenceStructural
		}
		return sourceContentClass(i.Value)
	case i.View != "" && strings.TrimSpace(i.Value) == "":
		// A structural row is a coordinate, not source content.
		return EvidenceStructural
	case strings.HasPrefix(i.ID, "file:"):
		if strings.TrimSpace(i.Value) == "" {
			return EvidenceSourcePath
		}
		return sourceContentClass(i.Value)
	case strings.HasPrefix(i.ID, "command:"):
		return EvidenceDiagnostic
	case strings.HasPrefix(i.ID, "verification:"):
		return EvidenceDiagnostic
	case strings.HasPrefix(i.ID, "external:"):
		return EvidenceExternal
	case strings.HasPrefix(i.ID, "error:"):
		return EvidenceDiagnostic
	default:
		return EvidenceStructural
	}
}

// searchResultHasNoMatches reports the producer's no-result notice. It is a
// bounded text check for legacy evidence items that predate Counts.
func searchResultHasNoMatches(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	for _, marker := range []string{
		"no matches", "no files matched", "0 matches", "0 files",
		"no results", "nothing matched",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// sourcePathIsImplementation duplicates the path classification used by
// isImplementationObservation, keeping one decision in agent.ClassifyPath.
func sourcePathIsImplementation(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" || path == "." || path == "./" {
		return false
	}
	switch agent.ClassifyPath(path) {
	case agent.PathDocumentation, agent.PathManifest, agent.PathConfiguration, agent.PathGenerated:
		return false
	default:
		return true
	}
}

// sourceContentClass distinguishes an import declaration from an actual
// dependency operation. A read that only imports a package is not use.
func sourceContentClass(text string) EvidenceClass {
	lower := strings.ToLower(text)
	if dependencyImportMarker(lower) {
		if dependencyUseMarker(lower) {
			return EvidenceSourceUse
		}
		return EvidenceSourceImport
	}
	// An operation-shaped call without an import/initialization is ordinary
	// source content. Calling os.Open is not evidence that the project uses an
	// external dependency.
	return EvidenceSourceContent
}

// dependencyImportMarker reports an import/require statement. The vocabulary
// is finite and language-shaped; it does not decide whether a dependency is
// used.
func dependencyImportMarker(text string) bool {
	for _, marker := range []string{
		"\nimport ", "\nimport(", "\nimport (", "\nfrom ", "\nrequire(",
		"\nrequire \"", "#include", "\nuse ", "\nusing ", "import \"",
		"import '", "from \"", "from '", "require(\"", "require('",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// dependencyUseMarker reports a concrete operation shape in source. It is a
// bounded signal for the state projection; the claim audit binds it to a
// dependency and component before accepting a claim.
func dependencyUseMarker(text string) bool {
	for _, marker := range []string{
		".set(", ".get(", ".hset(", ".hget(", ".lpush(", ".rpush(",
		".publish(", ".subscribe(", ".consume(", ".produce(", ".send(",
		".query(", ".queryrow(", ".exec(", ".insert(", ".update(",
		".delete(", ".find(", ".sign(", ".verify(", ".parse(", ".open(",
		".dial(", ".connect(", "newclient(", "amqp.dial(", "jwt.new(",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// Requirement is one evidence need declared by a task shape.
type Requirement struct {
	// Key is the stable identity the evidence must satisfy.
	Key string `json:"key"`
	// Reason explains why it matters.
	Reason string `json:"reason,omitempty"`
	// Misses counts definitive structural lookups that reported the named
	// coordinate absent. It is the acquisition budget for a heuristic target:
	// a name the user wrote but the repository does not contain must stop
	// being a blocking obligation once the runtime has looked for it.
	Misses int `json:"misses,omitempty"`
	// Unresolved is non-empty when the runtime established that this
	// requirement cannot be satisfied by this repository. It is a reported
	// limitation, not a reason to keep searching.
	Unresolved string `json:"unresolved,omitempty"`
	// MissTools names the distinct structural mechanisms that reported a
	// definitive negative for a facet. One capability's unresolved sites are
	// not the end of the search: a different structural view can still bind
	// the edge. The facet is only unresolvable once every mechanism tried.
	MissTools []string `json:"miss_tools,omitempty"`
}

// EvidenceState is the durable knowledge the runtime has acquired.
//
// It is a projection of observations, never a transcript. Two tool calls that
// observe the same fact collapse to one item; a later observation of the same
// path either updates it (after a recorded mutation) or marks it conflicting
// (a change the runtime did not perform).
type EvidenceState struct {
	// Version is the persisted schema version.
	Version int `json:"version"`
	// Items are the facts, in observation order.
	Items []EvidenceItem `json:"items,omitempty"`
	// Candidates are the plausible target components the last target
	// enumeration observed. They are evidence, never a selection.
	Candidates []agent.TargetCandidate `json:"candidates,omitempty"`
	// CandidatesTruncated reports that the last target enumeration stopped at
	// its bound before exhausting the workspace. A bounded enumeration cannot
	// support a "no defect exists" conclusion on its own.
	CandidatesTruncated bool `json:"candidatesTruncated,omitempty"`
	// Requirements are the needs the task shape declared.
	Requirements []Requirement `json:"requirements,omitempty"`
	// Seq is the last observation sequence.
	Seq int `json:"seq,omitempty"`
	// ObservedCalls prevents replaying an already-observed tool outcome when a
	// projector is called more than once for the same turn.
	ObservedCalls map[string]bool `json:"observedCalls,omitempty"`
	// LastMutationSeq records the observation order of the last recorded
	// mutation per path, so a later differing read is not mistaken for a
	// conflict when the runtime itself changed the file.
	LastMutationSeq map[string]int `json:"lastMutationSeq,omitempty"`
	// ObservedDigests remembers the content digest last recorded for an item
	// id, even after that item was trimmed from Items. Trimming must bound the
	// retained payload, but losing the identity of an already-observed file
	// must not make its next read look like new evidence and reset every
	// investigation budget. The map is metadata, bounded like ObservedCalls.
	ObservedDigests map[string]string `json:"observedDigests,omitempty"`
	// CompleteReadSeq remembers the last complete read observation for each
	// repository path, even if the payload was later trimmed to stay inside the
	// byte bound. A conclusion that names an already-read file as an
	// unresolved target must not force a reread merely because the evidence
	// ledger shed that payload; the mutation clock still invalidates a read
	// that predates a later repository change.
	CompleteReadSeq map[string]int `json:"completeReadSeq,omitempty"`
	// Failures is the durable capability-failure ledger. It is separate from
	// Items because a failure is not a repository fact: it is a control
	// observation that decides whether the same proposal may execute again.
	Failures []FailureRecord `json:"failures,omitempty"`
	// Facts is the bounded workspace probe the requirements were derived from.
	// It lets sufficiency distinguish a documentation-only project from a code
	// project whose broad account still lacks an implementation observation.
	Facts RepositoryFacts `json:"facts,omitempty"`
	// VerificationGap is non-empty when a completed check attempt established
	// that this workspace has no supported verification command. It is an
	// observation, not a pending requirement: another turn cannot discover a
	// command the check capability already reported missing.
	VerificationGap string `json:"verificationGap,omitempty"`
	// EnvironmentBlocker records a repeated verification failure caused by a
	// pre-existing missing file outside the current mutation scope. It is
	// durable so a resumed run does not rediscover the same environment defect
	// through another full workspace check.
	EnvironmentBlocker *EnvironmentBlocker `json:"environmentBlocker,omitempty"`
	// VerificationConflict records a user-reported behavior that disputes the
	// last successful verification. It is explicit state, not a model note:
	// the next projection must investigate the reported behavior before
	// another mutation can be offered as progress.
	VerificationConflict *VerificationConflict `json:"verificationConflict,omitempty"`
	// Rework records that the user asked for further work on the reviewed
	// result without naming a disputed behavior. The change recorded before it
	// no longer completes the request; a later change does.
	Rework *ReworkBoundary `json:"rework,omitempty"`
	// DocumentationConflicts are the version disagreements found while both
	// prose and a manifest were in the ledger. They are persisted because the
	// inputs that produced them can be evicted by later source reads; the
	// finding is still true and the answer still has to reconcile it.
	DocumentationConflicts []DocumentationManifestConflict `json:"documentationConflicts,omitempty"`
	// Delegation is the parent-observed lifecycle of a delegated engineering
	// child. Launched is independent of Completed so a failed child remains
	// visible as launched instead of looking unlaunched.
	Delegation DelegationRecord `json:"delegation,omitempty"`
	// conclusionMode is the terminal-outcome vocabulary of the current shape.
	// It is derived state, not a durable fact, so it is rebuilt by
	// ensureRequirements on every resume and is never serialized.
	conclusionMode contract.ConclusionMode
	// defectInvestigation marks a repository-scoped dangerous-bug
	// investigation. It is derived on every requirement build and makes the
	// survey requirement require more than one implementation source surface;
	// one file read cannot establish a repository-wide defect verdict.
	defectInvestigation bool
	// designDegraded is the capability-derived degraded-mode flag. When set,
	// design-level evidence depth (broad survey and extra test reading) is
	// reduced while safety invariants (scope, verification, failure handling)
	// remain unchanged. It is transient runtime state, never persisted.
	designDegraded bool
}

// NewEvidenceState returns an empty state.
func NewEvidenceState() *EvidenceState {
	return &EvidenceState{
		Version:         EvidenceVersion,
		ObservedCalls:   map[string]bool{},
		LastMutationSeq: map[string]int{},
		ObservedDigests: map[string]string{},
		CompleteReadSeq: map[string]int{},
	}
}

// ResetRequirements drops the declared needs because the completion contract
// changed.
//
// A task that is re-scoped by an approved transition keeps its observations —
// they are facts about the repository and remain true — but the previous
// objective's needs no longer describe what would satisfy this one, and holding
// them would report a permanent evidence gap for an objective nobody asked for.
func (s *EvidenceState) ResetRequirements() {
	if s == nil {
		return
	}
	s.Requirements = nil
}

// RearmAfterResume clears transient control-plane state that must not lock a
// resumed task out of its own repair.
//
// Observations, mutations, facts, and the user's rework instruction remain:
// they are repository knowledge or explicit human intent. What is cleared is
// the evidence of the previous run's closure — requirements derived against
// an earlier shape, terminal conclusion marks, environment blockers, and
// failure refusals. The next projection re-derives requirements from the
// current shape/snapshot, the failure ledger allows a corrected or repeated
// call to be attempted again, and the model is no longer told a closed
// investigation verdict already owns the answer boundary.
func (s *EvidenceState) RearmAfterResume() {
	if s == nil {
		return
	}
	s.Requirements = nil
	s.EnvironmentBlocker = nil
	s.VerificationGap = ""
	for i := range s.Failures {
		s.Failures[i].Resolved = true
		s.Failures[i].Refusals = 0
		s.Failures[i].StateStale = false
		s.Failures[i].StateRearms = 0
	}
	if len(s.Items) > 0 {
		kept := s.Items[:0]
		for _, item := range s.Items {
			if isConclusionObservation(item.ID) {
				continue
			}
			kept = append(kept, item)
		}
		s.Items = kept
	}
}

// Clone returns a deep copy, so a checkpoint cannot alias the live state.
func (s *EvidenceState) Clone() *EvidenceState {
	if s == nil {
		return NewEvidenceState()
	}
	out := *s
	out.Items = make([]EvidenceItem, len(s.Items))
	copy(out.Items, s.Items)
	out.Candidates = append([]agent.TargetCandidate(nil), s.Candidates...)
	for i := range out.Items {
		if len(out.Items[i].Counts) == 0 {
			continue
		}
		counts := make(map[string]int, len(out.Items[i].Counts))
		for key, value := range out.Items[i].Counts {
			counts[key] = value
		}
		out.Items[i].Counts = counts
	}
	for i := range out.Items {
		out.Items[i].Facets = append([]EvidenceFacet(nil), out.Items[i].Facets...)
		if temporal := out.Items[i].Source.Temporal; temporal != nil {
			copied := *temporal
			out.Items[i].Source.Temporal = &copied
		}
		if adversarial := out.Items[i].Source.Adversarial; adversarial != nil {
			copied := *adversarial
			out.Items[i].Source.Adversarial = &copied
		}
		if layout := out.Items[i].Source.Layout; layout != nil {
			out.Items[i].Source.Layout = layout.Clone()
		}
	}
	out.Requirements = append([]Requirement(nil), s.Requirements...)
	out.ObservedCalls = make(map[string]bool, len(s.ObservedCalls))
	for key, value := range s.ObservedCalls {
		out.ObservedCalls[key] = value
	}
	out.LastMutationSeq = make(map[string]int, len(s.LastMutationSeq))
	for key, value := range s.LastMutationSeq {
		out.LastMutationSeq[key] = value
	}
	out.ObservedDigests = make(map[string]string, len(s.ObservedDigests))
	for key, value := range s.ObservedDigests {
		out.ObservedDigests[key] = value
	}
	out.CompleteReadSeq = make(map[string]int, len(s.CompleteReadSeq))
	for key, value := range s.CompleteReadSeq {
		out.CompleteReadSeq[key] = value
	}
	out.Failures = append([]FailureRecord(nil), s.Failures...)
	out.DocumentationConflicts = append([]DocumentationManifestConflict(nil), s.DocumentationConflicts...)
	out.Delegation.History = append([]DelegationPhase(nil), s.Delegation.History...)
	if s.VerificationConflict != nil {
		conflict := *s.VerificationConflict
		out.VerificationConflict = &conflict
	}
	if s.EnvironmentBlocker != nil {
		blocker := *s.EnvironmentBlocker
		blocker.MissingPaths = append([]string(nil), s.EnvironmentBlocker.MissingPaths...)
		out.EnvironmentBlocker = &blocker
	}
	if s.Rework != nil {
		rework := *s.Rework
		out.Rework = &rework
	}
	return &out
}

// Empty reports whether the state has no observed facts, no enumerated
// candidates, and no explicit verification conflict or rework request. Both
// are durable state even when their supporting items were trimmed from the
// evidence ledger.
func (s *EvidenceState) Empty() bool {
	return s == nil || (len(s.Items) == 0 && len(s.Candidates) == 0 &&
		!s.CandidatesTruncated && s.VerificationConflict == nil && s.Rework == nil)
}

// Find returns the item with the given id.
func (s *EvidenceState) Find(id string) (EvidenceItem, bool) {
	if s == nil {
		return EvidenceItem{}, false
	}
	for _, item := range s.Items {
		if item.ID == id {
			return item, true
		}
	}
	return EvidenceItem{}, false
}

// Conflicts returns the items whose observations disagree.
func (s *EvidenceState) Conflicts() []EvidenceItem {
	if s == nil {
		return nil
	}
	var out []EvidenceItem
	for _, item := range s.Items {
		if item.Status == StatusConflicting {
			out = append(out, item)
		}
	}
	return out
}

// HasExternalObservation reports whether a successful external observation was
// recorded.
//
// Discovery is not an observation: it names capabilities without acquiring
// knowledge. An item is external evidence only when it carries the external
// provenance and a payload or summary to support a claim.
func (s *EvidenceState) HasExternalObservation() bool {
	if s == nil {
		return false
	}
	for _, item := range s.Items {
		if item.Provenance != ProvenanceExternal {
			continue
		}
		if item.Status == StatusConflicting || item.Status == StatusUnknown || item.Status == StatusRequired {
			continue
		}
		if strings.TrimSpace(item.Value) != "" || strings.TrimSpace(item.Summary) != "" {
			return true
		}
	}
	return false
}

// Missing returns the declared requirements the state cannot satisfy.
func (s *EvidenceState) Missing(execution ExecutionState) []Requirement {
	var out []Requirement
	for _, requirement := range s.Requirements {
		if s.Satisfied(requirement.Key, execution) {
			continue
		}
		out = append(out, requirement)
	}
	return out
}

// Requires reports whether the current projection carries the named
// requirement. It is the presence check; Satisfied answers whether the
// requirement has evidence.
func (s *EvidenceState) Requires(key string) bool {
	if s == nil {
		return false
	}
	for _, requirement := range s.Requirements {
		if requirement.Key == key {
			return true
		}
	}
	return false
}

// Satisfied reports whether one requirement key has adequate evidence.
func (s *EvidenceState) Satisfied(key string, execution ExecutionState) bool {
	if s == nil {
		return false
	}
	switch {
	case strings.HasPrefix(key, "target_state:"):
		path := strings.TrimPrefix(key, "target_state:")
		if path == "answer" {
			return s.hasAnyExact()
		}
		return s.targetStateKnown(path)
	case strings.HasPrefix(key, "target_content:"):
		path := cleanPath(strings.TrimPrefix(key, "target_content:"))
		if path == "" {
			return false
		}
		if item, ok := s.targetFile(path); ok && item.Status != StatusConflicting &&
			item.Status != StatusRequired && item.Status != StatusUnknown &&
			strings.TrimSpace(item.Value) != "" {
			return true
		}
		// A directory's content is its listing. An explicitly directory-scoped
		// target ("inspect backend/") cannot be satisfied by a file read, and
		// a truncated listing cannot prove the directory's contents.
		if item, ok := s.Find("dir:" + path); ok && item.Complete &&
			item.Status != StatusConflicting && item.Status != StatusRequired &&
			item.Status != StatusUnknown {
			return true
		}
		// A structural query naming the exact path is content-bearing
		// coordinate evidence for a question about a declaration or package.
		for _, item := range s.Items {
			if item.Source.Path != path {
				continue
			}
			if strings.HasPrefix(item.ID, "symbol:") || strings.HasPrefix(item.ID, "symbols:") {
				return item.Status != StatusConflicting && item.Status != StatusRequired && item.Status != StatusUnknown
			}
		}
		return false
	case strings.HasPrefix(key, "target_coordinates:"):
		value := strings.TrimPrefix(key, "target_coordinates:")
		return s.containsEvidence("symbol", value)
	case key == "repository_overview":
		return s.hasRepositoryOverview(s.Facts)
	case key == "repository_survey":
		return s.hasRepositorySurvey(s.Facts)
	case key == "implementation_observation":
		return s.hasImplementationObservation()
	case key == "investigation_conclusion":
		// Only the latest conclusion is authoritative. An earlier complete
		// conclusion cannot mask a later one that names a new unresolved
		// coordinate; otherwise the admissibility gate is bypassed by history.
		latest, ok := s.latestConclusion()
		return ok && latest.Complete && latest.Status != StatusConflicting &&
			latest.Status != StatusRequired && latest.Status != StatusUnknown &&
			!contract.IsProvisionalConclusion(latest.Value)
	case strings.HasPrefix(key, "investigation_target:"):
		return s.investigationTargetObserved(strings.TrimPrefix(key, "investigation_target:"), execution)
	case key == "vcs_observation":
		return s.hasVCSObservation()
	case key == "external_observation":
		return s.HasExternalObservation()
	case key == "test_inventory":
		return s.ClaimSummary().TestInventory == "COMPLETE"
	case key == "test_inventory_observed":
		return s.ClaimSummary().TestInventory != "NOT_QUERIED"
	case key == "test_behavior":
		return s.ClaimSummary().TestSourceObserved
	case key == "verification":
		return execution.VerifiedAfterMutation || len(execution.Verifications) > 0
	case key == "interaction_verification":
		return execution.verifiesObservationAfter(execution.LastMutation, contract.ObserveInteraction)
	case key == "execution_result":
		// A static source finding is a legitimate limited outcome when the
		// runtime could not reproduce the behaviour: conclude already marks a
		// SAFE/BUG verdict without execution as a candidate finding, and the
		// completion layer carries the limitation. Requiring a probe forever
		// while grounding refuses the scratch write turned the frontier into an
		// unreachable obligation.
		return execution.Executed || s.staticDefectConclusionRecorded()
	default:
		if strings.HasPrefix(key, "facet:") {
			return s.facetSatisfied(EvidenceFacet(strings.TrimPrefix(key, "facet:")))
		}
		for _, item := range s.Items {
			if item.ID == key && item.Status != StatusRequired && item.Status != StatusUnknown {
				return true
			}
		}
		return false
	}
}

// hasVCSObservation reports at least one completed version-control inspection.
// A command the tool did not mark as a read, a refusal, or a failed run is not
// an observation of the repository's state.
func (s *EvidenceState) hasVCSObservation() bool {
	for _, item := range s.Items {
		if !strings.HasPrefix(item.ID, "vcs:") {
			continue
		}
		if item.Status != StatusRequired && item.Status != StatusUnknown && item.Status != StatusConflicting {
			return true
		}
	}
	return false
}

// hasAnyExact reports whether any exact observation exists.
func (s *EvidenceState) hasAnyExact() bool {
	for _, item := range s.Items {
		if isConclusionObservation(item.ID) || modelEchoObservation(item) {
			continue
		}
		if item.Retention == RetentionExact && item.Status != StatusRequired && item.Status != StatusUnknown {
			return true
		}
	}
	return false
}

// hasRepositoryOverview reports whether the state has content-bearing
// evidence about the repository.
//
// A directory listing is structure, not an explanation: it tells the model
// which names exist without telling it what any of them do. Treating `ls` as
// enough for a repository overview let a model answer "explain this project"
// from filenames alone. A file read or a search that returned matching
// content is the minimum needed to support a content claim; symbols may
// establish coordinates for a structural answer.
func (s *EvidenceState) hasRepositoryOverview(facts RepositoryFacts) bool {
	for _, item := range s.Items {
		switch item.Status {
		case StatusConflicting, StatusUnknown, StatusRequired:
			continue
		}
		switch {
		case strings.HasPrefix(item.ID, "file:"):
			// A missing-file observation is target state, not content. It has
			// no retained value, so it cannot answer what the repository does.
			if item.Retention == RetentionExact && strings.TrimSpace(item.Value) != "" {
				return true
			}
		case strings.HasPrefix(item.ID, "search:grep:"), strings.HasPrefix(item.ID, "symbols:"):
			// A search that returned no payload or a structural query with no
			// coordinates observed nothing content-bearing.
			if strings.TrimSpace(item.Value) != "" {
				return true
			}
		case strings.HasPrefix(item.ID, "structure:"), strings.HasPrefix(item.ID, "graph:"),
			strings.HasPrefix(item.ID, "refs:"):
			// A structural edge binds two code endpoints and carries content;
			// an inventory alone does not. A workspace with no source code has
			// no endpoints to bind: its complete inventory is the parsed
			// structure, and demanding content would make the overview
			// unsatisfiable for an asset-only repository.
			if itemHasFacet(item, FacetRelationship) || relationshipTextEvidence(item) {
				return true
			}
			if !facts.HasSourceCode() && completeStructuralInventory(item) {
				return true
			}
		}
	}
	return false
}

// completeStructuralInventory reports a structural observation that enumerated
// the whole workspace with nothing excluded or truncated. It is the structural
// fact a source-free repository can produce.
func completeStructuralInventory(item EvidenceItem) bool {
	if item.Status == StatusConflicting || item.Status == StatusUnknown || item.Status == StatusRequired {
		return false
	}
	if item.Source.InventoryCompleteness != "COMPLETE" {
		return false
	}
	if item.Source.ScopeCompleteness != "COMPLETE" {
		return false
	}
	return !item.Source.Truncated
}

// hasImplementationObservation reports whether at least one source-content
// observation exists. A targetless mutation needs a concrete implementation
// fact before it can choose an edit; documentation and manifests are not
// enough to place the change.
func (s *EvidenceState) hasImplementationObservation() bool {
	if s == nil {
		return false
	}
	for _, item := range s.Items {
		if item.Status == StatusConflicting || item.Status == StatusUnknown || item.Status == StatusRequired {
			continue
		}
		switch {
		case strings.HasPrefix(item.ID, "file:"):
			if item.Retention == RetentionExact && strings.TrimSpace(item.Value) != "" &&
				isImplementationObservation(item) {
				return true
			}
		case strings.HasPrefix(item.ID, "search:grep:"), strings.HasPrefix(item.ID, "symbols:"):
			if strings.TrimSpace(item.Value) != "" && isImplementationObservation(item) {
				return true
			}
		}
	}
	return false
}

// hasRepositorySurvey reports whether the evidence supports a *broad* overview
// of the project rather than one targeted answer.
//
// A specific question ("does this workflow run automatically?") is answered by
// one content observation. "Analyze what this project is about" is not. A
// project with source code needs the entry point and at least one module it
// leads to: one read plus a structural inventory is a file count, not a model
// of the code, and it was enough for a real project analysis to stop at the
// CLI root. Two implementation observations are the minimum relationship pair,
// not a depth target; a repository whose structural snapshot reports exactly
// one source file is fully observed by reading it. A project with no source
// code instead needs two content observations, because the answer describes
// documentation rather than implementation.
func (s *EvidenceState) hasRepositorySurvey(facts RepositoryFacts) bool {
	// A repository-scoped dangerous-bug investigation needs a real source
	// frontier before its verdict is admitted. One read plus an inventory is a
	// valid broad overview, not a defect survey: the prompt can name one file,
	// but the implementation still has to inspect at least one related source
	// surface (or the sole file when the producer reports a single-file
	// repository). The completion and conclusion boundaries both consume this
	// requirement, so a model cannot bypass it by calling conclude early.
	if s.defectInvestigation && facts.HasSourceCode() {
		paths := s.implementationSourcePaths()
		if reported := s.reportedSourceFiles(); reported == 1 {
			return len(paths) >= 1
		}
		return len(paths) >= 2
	}
	content, implementation, structure := 0, 0, 0
	inventory := false
	for _, item := range s.Items {
		if item.Status == StatusConflicting || item.Status == StatusUnknown || item.Status == StatusRequired {
			continue
		}
		switch {
		case strings.HasPrefix(item.ID, "file:"):
			// A missing-file observation is target-state, not content.
			if item.Retention == RetentionExact && strings.TrimSpace(item.Value) != "" {
				content++
				if isImplementationObservation(item) {
					implementation++
				}
			}
		case strings.HasPrefix(item.ID, "search:grep:"), strings.HasPrefix(item.ID, "symbols:"):
			if strings.TrimSpace(item.Value) != "" {
				content++
				if isImplementationObservation(item) {
					implementation++
				}
			}
		case strings.HasPrefix(item.ID, "structure:"), strings.HasPrefix(item.ID, "graph:"),
			strings.HasPrefix(item.ID, "refs:"):
			if structuralObservationIsFactual(item) {
				structure++
			}
			if !facts.HasSourceCode() && completeStructuralInventory(item) {
				inventory = true
			}
		}
	}
	if !facts.HasSourceCode() && inventory {
		// There is no declaration or edge to observe in a source-free
		// workspace. A complete inventory is its parsed structure, so a
		// broad account can rest on the inventory and any readable
		// documentation the model also chose to inspect.
		return true
	}
	if content == 0 {
		return false
	}
	if !facts.HasSourceCode() {
		return content >= 2
	}
	if implementation == 0 {
		return false
	}
	switch sources := s.reportedSourceFiles(); {
	case sources == 1:
		// A single-file project is fully observed by reading it.
		return true
	case sources > 1:
		// The producer measured a multi-file project. The entry point plus one
		// implementation file is the minimum relationship pair; a structural
		// inventory does not stand in for reading a second source file.
		return implementation >= 2
	default:
		// No snapshot reported a source total. The runtime cannot invent a
		// numeric floor, so the structural/survey leg remains the best
		// available model. A missing adapter must not block investigation.
		return content >= 2 || structure > 0
	}
}

// structuralObservationIsFactual reports whether a structural observation
// carries a coordinate, an edge, or a parsed declaration rather than only an
// inventory. It is used only when no producer measured the source total.
func structuralObservationIsFactual(item EvidenceItem) bool {
	if itemHasFacet(item, FacetRelationship) || itemHasFacet(item, FacetTarget) {
		return true
	}
	for _, key := range []string{
		"symbols", "references", "calls", "total_edges", "total_references", "packages",
	} {
		if item.Counts[key] > 0 {
			return true
		}
	}
	return false
}

// implementationSourcePaths returns the distinct implementation source files
// observed by reads, source-bearing searches, or symbol queries. One file read
// repeated ten times is still one surface; the defect-investigation threshold
// counts distinct paths, not observations.
func (s *EvidenceState) implementationSourcePaths() map[string]bool {
	paths := map[string]bool{}
	if s == nil {
		return paths
	}
	add := func(path string) {
		path = cleanPath(path)
		if path != "" && sourcePathIsImplementation(path) {
			paths[path] = true
		}
	}
	for _, item := range s.Items {
		if !isImplementationObservation(item) {
			continue
		}
		switch {
		case strings.HasPrefix(item.ID, "file:"):
			if item.Source.Path != "" {
				add(item.Source.Path)
			} else {
				add(strings.TrimPrefix(item.ID, "file:"))
			}
		case strings.HasPrefix(item.ID, "search:grep:"):
			before := len(paths)
			for _, line := range strings.Split(item.Value, "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					continue
				}
				if path := grepGroupHeader(trimmed); path != "" {
					add(path)
					continue
				}
				if path := grepInlineMatchPath(trimmed); path != "" {
					add(path)
				}
			}
			if len(paths) == before && item.Source.Path != "" {
				add(item.Source.Path)
			}
		case strings.HasPrefix(item.ID, "symbols:"):
			if item.Source.Path != "" {
				add(item.Source.Path)
			}
		}
	}
	return paths
}

// reportedSourceFiles returns the largest source-file total a structural
// observation reported, or zero when no producer measured it. It is used only
// to exempt a genuinely single-file project from the second-observation rule;
// an unknown total never invents a number.
func (s *EvidenceState) reportedSourceFiles() int {
	if s == nil {
		return 0
	}
	sources := 0
	for _, item := range s.Items {
		if item.Counts["source_files"] > sources {
			sources = item.Counts["source_files"]
		}
	}
	return sources
}

// containsEvidence reports whether an item kind contains value.
func (s *EvidenceState) containsEvidence(kind, value string) bool {
	for _, item := range s.Items {
		if !strings.HasPrefix(item.ID, kind+":") {
			continue
		}
		if strings.Contains(item.Summary, value) || strings.Contains(item.Value, value) {
			return true
		}
	}
	return false
}

// bareDocumentNames are the extensionless documentation names the request
// extractor treats as files. Only these may resolve to a suffixed document;
// a bare directory target such as "docs" must still be satisfied by its own
// listing.
var bareDocumentNames = map[string]bool{
	"readme": true, "license": true, "changelog": true,
}

// targetFile returns the file observation that answers a named file target.
//
// A bare document name ("README") names the repository's readme, which is
// conventionally README.md. The read observation records the real path, so
// matching only "file:README" would leave the requirement unsatisfied forever
// and keep offering read tools to a model that had already read the document.
// A documentation name prefers a root document over one in a subdirectory.
// Any other bare filename resolves only when exactly one observed file carries
// it, so an ambiguous set stays unresolved rather than guessed.
func (s *EvidenceState) targetFile(path string) (EvidenceItem, bool) {
	path = cleanPath(path)
	if path == "" {
		return EvidenceItem{}, false
	}
	if item, ok := s.Find("file:" + path); ok {
		return item, true
	}
	if strings.Contains(path, "/") {
		return EvidenceItem{}, false
	}
	if filepath.Ext(path) == "" && bareDocumentNames[strings.ToLower(path)] {
		stem := strings.ToLower(path)
		var root, nested *EvidenceItem
		nestedCount := 0
		for i := range s.Items {
			item := &s.Items[i]
			if !strings.HasPrefix(item.ID, "file:") {
				continue
			}
			observed := cleanPath(item.Source.Path)
			if observed == "" || agent.ClassifyPath(observed) != agent.PathDocumentation {
				continue
			}
			if documentStem(observed) != stem {
				continue
			}
			if strings.Contains(observed, "/") {
				nested = item
				nestedCount++
				continue
			}
			if root != nil {
				// Two root documents with the same stem is not a name to guess
				// between.
				return EvidenceItem{}, false
			}
			root = item
		}
		if root != nil {
			return *root, true
		}
		if nested != nil && nestedCount == 1 {
			return *nested, true
		}
	}
	// A bare filename that the run observed at exactly one path is the file
	// the request named. The requirement carries the request's literal token
	// ("changelog.json"), while the read carries the repository path
	// ("internal/update/changelog.json"); without this bridge, target_state
	// could never be established by reading the only file that can answer it.
	return s.preReadByBasename(path)
}

// resolveTargetPath maps a requirement path to the observed path that names
// it. An exact path wins. A bare basename resolves only when exactly one
// observed path carries it; two candidates stay unresolved rather than
// guessed. The shape carries the request's literal token ("changelog.json"),
// while evidence and journal entries carry the repository path
// ("internal/update/changelog.json"); this is the bridge between them.
func resolveTargetPath(target string, observed []string) (string, bool) {
	target = cleanPath(target)
	if target == "" {
		return "", false
	}
	for _, path := range observed {
		if cleanPath(path) == target {
			return target, true
		}
	}
	if strings.Contains(target, "/") {
		return "", false
	}
	match := ""
	for _, path := range observed {
		path = cleanPath(path)
		if path == "" || filepath.Base(filepath.ToSlash(path)) != target {
			continue
		}
		if match != "" && match != path {
			return "", false
		}
		match = path
	}
	return match, match != ""
}

// matchesTargetPath reports whether one observed path names the target. It
// is the single-path form of resolveTargetPath, used where every observed path
// is judged individually (the mutation-scope boundary).
func matchesTargetPath(target, observed string) bool {
	target = cleanPath(target)
	observed = cleanPath(observed)
	if target == "" || observed == "" {
		return false
	}
	if target == observed {
		return true
	}
	return !strings.Contains(target, "/") && filepath.Base(filepath.ToSlash(observed)) == target
}

// targetsTargetPath reports whether any target names the observed path. It is
// the scope boundary's form: each mutation is judged against every requested
// target, so a bare name does not turn an in-scope change into a violation.
func targetsTargetPath(targets []string, observed string) bool {
	for _, target := range targets {
		if matchesTargetPath(target, observed) {
			return true
		}
	}
	return false
}

// documentStem returns the name a documentation file shares with a bare
// reference: the basename without a documentation suffix.
func documentStem(path string) string {
	base := strings.ToLower(filepath.Base(path))
	ext := strings.ToLower(filepath.Ext(base))
	switch ext {
	case ".md", ".markdown", ".rst", ".txt", ".adoc", ".org":
		return strings.TrimSuffix(base, ext)
	}
	return base
}

// targetStateKnown reports whether a path's existence state is known from a
// read, a complete directory listing, or a runtime mutation.
func (s *EvidenceState) targetStateKnown(path string) bool {
	path = cleanPath(path)
	if path == "" {
		return false
	}
	if item, ok := s.targetFile(path); ok {
		return item.Status == StatusKnown || item.Status == StatusDerived
	}
	if item, ok := s.Find("mutation:" + path); ok {
		return item.Status == StatusKnown
	}
	// A bare filename in the request ("update changelog.json") names the only
	// observed mutation with that basename. Transaction receipts carry the
	// repository path ("internal/update/changelog.json"), so without this
	// bridge a verified release transaction still stalled on target_state.
	if !strings.Contains(path, "/") {
		var observed []string
		for _, item := range s.Items {
			if !strings.HasPrefix(item.ID, "mutation:") || item.Status != StatusKnown {
				continue
			}
			if observedPath := cleanPath(item.Source.Path); observedPath != "" {
				observed = append(observed, observedPath)
			}
		}
		if _, ok := resolveTargetPath(path, observed); ok {
			return true
		}
	}
	// A complete listing of the target itself proves it exists. Without this,
	// "inspect order/checkout" could never establish target_state from its own
	// listing, only from a parent directory listing.
	if item, ok := s.Find("dir:" + path); ok && item.Complete {
		return true
	}
	// A structural query that names the exact path proves the path exists and
	// carries declarations. It is not a file read, but it is target-state and
	// coordinate evidence for a question about a declaration/package.
	for _, item := range s.Items {
		if item.Source.Path != path {
			continue
		}
		if strings.HasPrefix(item.ID, "symbol:") || strings.HasPrefix(item.ID, "symbols:") {
			return item.Status != StatusConflicting && item.Status != StatusRequired && item.Status != StatusUnknown
		}
	}
	dir := filepath.ToSlash(filepath.Dir(path))
	if dir == "." {
		dir = "."
	}
	// A complete listing of the parent establishes both presence and absence:
	// either the entry is in the listing or the file is not there.
	if item, ok := s.Find("dir:" + dir); ok && item.Complete {
		return true
	}
	return false
}

// ObserveTurns folds completed turns into the state. It is idempotent per tool
// call, so a projector may call it on every model turn.
//
// It reports the evidence gain of the final turn: how many outcomes recorded a
// repository fact, and how many of those facts were new. A turn that observed
// the repository without adding a fact is a turn whose exploration is spent,
// which is the only signal the runtime needs to stop offering tools. The
// counters describe one turn, not the run, so a model is never stopped for the
// total number of calls it made.
func (s *EvidenceState) ObserveTurns(shape TaskShape, turns []agent.Turn) (observed, novel int) {
	if s == nil {
		return 0, 0
	}
	if s.ObservedCalls == nil {
		s.ObservedCalls = map[string]bool{}
	}
	if s.LastMutationSeq == nil {
		s.LastMutationSeq = map[string]int{}
	}
	s.ensureRequirements(shape)
	last := len(turns) - 1
	for index, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.CallID != "" && s.ObservedCalls[outcome.CallID] {
				continue
			}
			if outcome.CallID != "" {
				s.ObservedCalls[outcome.CallID] = true
			}
			fact, changed := s.observe(outcome)
			if index == last && fact {
				observed++
				// A Useless result established no new information (a skipped or
				// failed investigation, an empty query, a NOT_RUN check). It is
				// still recorded for audit and absence claims, but it must not
				// move the progress frontier or a sequence of failed probes can
				// defeat the stagnation gate for an entire observation budget.
				if changed && !outcome.Result.Useless {
					novel++
				}
			}
		}
	}
	s.trim()
	return observed, novel
}

// ensureRequirements records the shape's needs once.
func (s *EvidenceState) ensureRequirements(shape TaskShape) {
	s.Facts = shape.RepositoryFacts
	s.conclusionMode = contract.ConclusionModeFor(shape.Kind, shape.Objective)
	s.defectInvestigation = shape.Kind == contract.ObjectiveInformational &&
		shape.Investigation && !shape.Phase && shape.RepositoryScope &&
		s.conclusionMode == contract.ConclusionDefect
	// A named path the pre-run probe observed absent has no state or content to
	// read. Leaving target_state/target_content as blocking needs makes the
	// requirement impossible: no later call can read a file that does not
	// exist. The absence is itself the observation, so record it as an
	// established limitation instead of an open obligation.
	absent := map[string]bool{}
	for _, path := range shape.Mutation.AbsentPaths {
		if path = cleanPath(path); path != "" {
			absent[path] = true
		}
	}
	if s.designDegraded {
		// A requirement persisted by an earlier non-degraded model is lowered
		// with the current capability-derived design depth; it is design
		// depth, not a safety invariant.
		kept := s.Requirements[:0]
		for _, requirement := range s.Requirements {
			if requirement.Key == "repository_survey" {
				continue
			}
			kept = append(kept, requirement)
		}
		s.Requirements = kept
	}
	for _, need := range shape.RequiredKnowledge {
		// In capability-derived degraded mode the broad repository-design
		// depth is not demanded: one content overview is enough for a
		// repository account, while every safety invariant stays in force.
		if s.designDegraded && need.Key == "repository_survey" {
			continue
		}
		found := false
		for _, existing := range s.Requirements {
			if existing.Key == need.Key {
				found = true
				break
			}
		}
		if !found {
			requirement := Requirement{Key: need.Key, Reason: need.Reason}
			// A deferred mutation phase still has to reach the authority
			// boundary: closing it to an answer because the target is absent
			// would hide the refusal that tells the model why it cannot write.
			if path, ok := requiredTargetPath(need.Key); ok && absent[path] && !shape.Phase {
				requirement.Unresolved = fmt.Sprintf(
					"%q does not exist in the workspace; its absence is the established state", path)
			}
			s.Requirements = append(s.Requirements, requirement)
		}
	}
	// A stateful UI mutation derives the interaction requirement from the
	// stored diff. Requirements are cleared at a resume boundary, so without
	// re-deriving it from evidence a paused browser task could complete after
	// `continue` on a static check alone.
	for _, item := range s.Items {
		if strings.HasPrefix(item.ID, "mutation:") && contract.IntroducesStatefulUIHandler(item.Value) {
			s.requireInteractionVerification()
			break
		}
	}
}

// requiredTargetPath returns the path named by a target_state or
// target_content requirement. Other requirements name a facet, symbol, or
// observation and have no filesystem path.
func requiredTargetPath(key string) (string, bool) {
	for _, prefix := range []string{"target_state:", "target_content:"} {
		if strings.HasPrefix(key, prefix) {
			path := cleanPath(strings.TrimPrefix(key, prefix))
			return path, path != ""
		}
	}
	return "", false
}

// ObserveOutcome folds one tool outcome into the state and reports whether it
// recorded a repository fact the state did not already hold.
//
// A refusal, a diagnostic, and a generic tool result are control signals, not
// repository facts: they never count as evidence gain, so a model that is
// adapting to errors is not mistaken for a model that is repeating itself.
func (s *EvidenceState) ObserveOutcome(outcome agent.ToolOutcome) bool {
	_, changed := s.observe(outcome)
	return changed
}

// observe is the one place the outcome-to-evidence switch lives. It reports
// whether the outcome carried a repository fact and whether that fact was new.
func (s *EvidenceState) observe(outcome agent.ToolOutcome) (fact, changed bool) {
	if s == nil {
		return false, false
	}
	if outcome.Refused() {
		// A withheld or denied action never ran. It is a control signal, not
		// an observation about the repository, and must not become evidence.
		// A failure refusal is still a repeated proposal, so it counts against
		// the capability's retry budget without executing.
		if outcome.Result.FailureRejected {
			s.Seq++
			s.recordFailureRefusal(outcome, s.Seq)
		}
		// A denied mutation whose anchor could not be applied is a rejected
		// invocation, not a policy decision about the repository. Recording it
		// request-level makes the exact (path, old_string, new_string) repeat
		// deterministic while every corrected invocation stays eligible.
		if outcome.Result.FailureClass == agent.ToolFailureInvocationRejected {
			s.Seq++
			s.recordFailure(outcome, s.Seq)
		}
		// A refused delegation proposal records the failed launch request so
		// its lifecycle is explicit; Launched stays false because no child
		// process started.
		s.recordRefusedDelegation(outcome, s.Seq+1)
		return false, false
	}
	if outcome.Result.Reused {
		// A reuse notice restates an observation that is already current. It
		// is not a new repository fact, and recording it as a read would make
		// the notice look like changed file content. It can still satisfy a
		// pending conclusion target: the model re-inspected the named
		// coordinate and saw its full payload, so the target observation must
		// count even though the file item was cached.
		if latest, ok := s.latestConclusion(); ok && !latest.Complete && len(latest.Unresolved) > 0 &&
			settlementObservation(outcome) {
			path := detailString(detailsMap(outcome.Result.Details), "path")
			if path == "" {
				path = argString(outcome.Args, "path")
			}
			s.Seq++
			s.settlePendingTargets(outcome, path, s.Seq)
		}
		// Record that this call was answered from the current snapshot so the
		// projection can replace the repeated payload with its derived summary.
		s.addReused(outcome)
		s.trim()
		return false, false
	}
	if outcome.Result.EnvelopeFragment != nil {
		// A staged fragment is transaction progress, not repository evidence:
		// nothing applied yet, and the logical call's outcome will be observed
		// when the final fragment executes it.
		return false, false
	}
	defer s.trim()
	s.Seq++
	seq := s.Seq
	s.markStateDependentStale(outcome, seq)
	s.resolveVerificationConflict(outcome, seq)
	details := detailsMap(outcome.Result.Details)
	path := detailString(details, "path")
	if path == "" {
		path = argString(outcome.Args, "path")
	}
	tool := outcome.ToolName

	if tool == "targets" {
		if truncated, ok := details["truncated"].(bool); ok {
			s.CandidatesTruncated = truncated
		}
	}

	if len(outcome.Result.Candidates) > 0 {
		seen := map[string]bool{}
		for _, candidate := range s.Candidates {
			seen[candidate.ID] = true
		}
		for _, candidate := range outcome.Result.Candidates {
			if candidate.ID != "" && !seen[candidate.ID] {
				seen[candidate.ID] = true
				s.Candidates = append(s.Candidates, candidate)
			}
		}
	}
	diagnosed := false
	if outcome.Result.Diagnosis != nil {
		diagnosed = s.addDiagnosis(outcome, seq)
	}

	if outcome.Result.IsError {
		// A diagnostic is not a repository observation. The exceptions are a
		// missing-file error, which establishes that the named path is absent,
		// and a command that ran to completion with a non-zero status. In both
		// cases the runtime performed the call, so the result is not a
		// capability failure the next projection must refuse.
		//
		// The failure ledger is separate: an absence, a completed command, and
		// a resource stop are successful control observations, while an
		// execution or verification failure is a capability fact the next
		// projection must be able to refuse.
		if !outcome.Result.NegativeObservation() && outcome.Result.Exhausted == nil {
			s.recordFailure(outcome, seq)
		}
		if isVerificationFailureOutcome(outcome) {
			s.observeEnvironmentBlocker(outcome, details, seq)
		}
		changed := s.recordDelegationOutcome(outcome, details, seq)
		if s.addError(outcome, path, seq) {
			changed = true
		}
		return changed || diagnosed, changed || diagnosed
	}

	// A successful observation of the same coordinate recovers an earlier
	// failure. A definite workspace change also invalidates non-fatal failures:
	// the same command or read is a different proposal once the code it
	// observes has changed, so a failed test must be retryable after the fix.
	if outcome.Result.Mutates || (outcome.Authorization != nil && outcome.Authorization.Mutates) {
		s.resolveNonFatalFailures()
		s.EnvironmentBlocker = nil
	}
	s.resolveFailure(outcome)
	delegationChanged := s.recordDelegationOutcome(outcome, details, seq)
	verificationUsable := s.verificationUsable(outcome)
	if outcome.Result.Verifies && verificationUsable {
		// A successful check proves the final state is sound, so every earlier
		// failure is recovered even when the retry used a different capability
		// or coordinate. The live execution summary already applies this rule;
		// the durable ledger must agree or a resumed task reports a failure the
		// run already closed.
		s.resolveFailuresBefore(seq)
		s.EnvironmentBlocker = nil
	}

	switch tool {
	case "read":
		// A read the runtime cannot attribute to a repository path is not a
		// repository observation. Counting it as "observed but not novel"
		// would tell the projector that exploration had stopped producing
		// facts and withhold every tool, even though nothing was learned.
		if cleanPath(path) == "" {
			s.addGeneric(outcome, seq)
			return false, false
		}
		fact, changed = true, s.addRead(outcome, path, details, seq)
	case "ls":
		fact, changed = true, s.addListing(outcome, path, details, seq)
	case "glob":
		fact, changed = true, s.addSearch(outcome, details, seq)
	case "grep":
		fact, changed = true, s.addSearch(outcome, details, seq)
	case "symbols":
		fact, changed = true, s.addSymbols(outcome, details, seq)
	case "graph", "refs", "structure":
		fact, changed = true, s.addStructural(outcome, details, seq)
	case "investigate":
		changed = s.addInvestigation(outcome, details, seq)
		// A failed/skipped/partial investigation that produced no fact is a
		// diagnostic control observation, not repository evidence.
		fact = !outcome.Result.Useless
	case "conclude":
		// A conclusion is a control decision, not a repository fact. Counting
		// it as observed/novel progress let a model avoid the no-new-evidence
		// bound by rephrasing its verdict.
		changed = s.addConclusion(outcome, details, seq)
	case "write", "edit", "delete":
		fact = true
		if outcome.Result.Mutates {
			changed = s.addMutation(outcome, path, details, seq)
		}
		if len(outcome.Result.StagedChanges) > 0 {
			if s.addStagedMutations(outcome, seq) {
				changed = true
			}
		}
	case "bash", "check", "verify":
		echoOnly := echoOnlyBashOutcome(outcome)
		fact = !echoOnly
		// Transaction lifecycle transitions and staged/host mutations belong
		// to this outcome before its verification record is evaluated. A
		// receipt-bearing command that both stages and checks (for example
		// `release.sh bump && release.sh check`, or any `tx exec` receipt that
		// repeats the cumulative changed_files) must let verificationUsable
		// see the metadata-only change it verifies. Recording verification
		// first made that decision depend on whether an earlier outcome had
		// already inserted the same mutation items.
		switch outcome.Result.TransactionOutcome {
		case agent.TransactionApplied:
			// The commit retires the staged record before the host mutation
			// replaces it; otherwise a path not in the commit's attribution
			// would remain as a phantom pending change. A shadow verification
			// receipt never becomes host proof: the post-commit host check is
			// the only evidence that covers the applied workspace.
			if s.retireStagedTransaction(outcome.Result.TransactionID) {
				changed = true
			}
		case agent.TransactionDiscarded:
			if s.retireStagedTransaction(outcome.Result.TransactionID) {
				changed = true
			}
		case agent.TransactionConflict:
			// Host drift invalidated the shadow verification receipt. Keep the
			// staged change (the transaction remains active) but drop the
			// receipt so compaction or resume cannot present it as current
			// proof of the conflicted host state.
			if s.retireStaleTransactionReceipts(outcome.Result.TransactionID) {
				changed = true
			}
		}
		// A command that changed the workspace is a mutation even though its
		// text named no path. The loop attributes an opaque interpreter's
		// write from the journal's before/after observation, and the
		// projection must see it as a change or the task stays at the action
		// boundary and closes as "no change observed" after the files were
		// already rewritten.
		if outcome.Result.Mutates {
			if s.addCommandMutation(outcome, details, seq) {
				changed = true
			}
		}
		// An active transaction holds real edits in its shadow workspace. They
		// are not host mutations, but the durable task still needs to observe
		// the change so a verified active transaction can complete instead of
		// closing as "no observed change".
		if len(outcome.Result.StagedChanges) > 0 {
			if s.addStagedMutations(outcome, seq) {
				changed = true
			}
		}
		if s.addBash(outcome, details, seq) {
			changed = true
		}
		if detailBool(details, "external_observation") && s.addExternal(outcome, details, seq) {
			changed = true
		}
	case "web_fetch", "search", "browser", "mcp_list", "mcp_read", "mcp_call":
		fact, changed = true, s.addExternal(outcome, details, seq)
	case "browser_live":
		fact, changed = true, s.addBrowser(outcome, details, seq)
	default:
		s.addGeneric(outcome, seq)
		fact, changed = false, false
	}
	// A conclusion's own payload never settles the gaps it declares; every
	// other successful repository observation is matched against the pending
	// targets while its full, untruncated text is still available. A control
	// echo, external page, mutation, or review replay is not an observation,
	// and a useless result established no coordinate.
	if !outcome.Result.Useless && settlementObservation(outcome) {
		s.settlePendingTargets(outcome, path, seq)
	}
	s.noteVerificationGap(outcome)
	s.noteRequirementMisses(outcome)
	s.refreshDocumentationConflicts()
	// A later observation may bind the edge the earlier negative could not.
	// The limitation described that evidence state, not the repository, so it
	// must not survive the observation that resolves it.
	s.clearResolvedFacetLimitations()
	if txID := outcomeShadowTxID(outcome); txID != "" {
		// Every observation made against a transaction shadow belongs to that
		// shadow, not to the host. Tagging the outcome's items lets abort,
		// commit, and conflict retire the whole observation set instead of
		// leaving a shadow read or verification to be replayed after
		// compaction as if it described the host.
		for i := range s.Items {
			if s.Items[i].Seq == seq && s.Items[i].Source.TransactionID == "" {
				s.Items[i].Source.TransactionID = txID
			}
		}
	}
	if delegationChanged {
		changed = true
	}
	return fact, changed
}

// MaxRequirementMisses bounds how many definitive structural lookups may report
// a named coordinate absent before the requirement is reported as not
// applicable instead of staying a blocking obligation.
//
// A target extracted from the user's wording is a hypothesis about where the
// work lives. Two complete lookups are enough to establish that the repository
// does not contain it; a third search cannot change that fact and only turns
// the extraction mistake into unbounded exploration.
const MaxRequirementMisses = contract.MaxTargetLookupMisses

// resolveUnacquirableTargets records a heuristic coordinate requirement as not
// applicable when no constructed structural capability can look up a
// coordinate for any source language this repository contains.
//
// The portable build compiles only the Go adapter. In a web-only repository
// the structural tools are therefore withheld, and a target the request
// extractor inferred can never be observed. Keeping it as a blocking
// obligation demands a lookup no available capability can perform and leaves a
// completed change unresolved; the extraction was a hypothesis, and this is
// the runtime establishing that it cannot confirm it.
func (s *EvidenceState) resolveUnacquirableTargets(tools []agent.Tool, facts RepositoryFacts) {
	if s == nil || coordinateLookupAvailable(tools, facts) {
		return
	}
	for i := range s.Requirements {
		requirement := &s.Requirements[i]
		if !strings.HasPrefix(requirement.Key, "target_coordinates:") || requirement.Unresolved != "" {
			continue
		}
		requirement.Unresolved = fmt.Sprintf(
			"%q cannot be looked up: no available structural capability supports this repository's source languages",
			strings.TrimPrefix(requirement.Key, "target_coordinates:"))
	}
}

// coordinateLookupAvailable reports whether a language-gated structural
// capability covers at least one source language the probe found.
//
// A tool with no declared language is not counted: the candidate layer offers
// it unconditionally, but it makes no claim to resolve a language-specific
// coordinate. When the runtime declares no language-gated structural tool at
// all (an embedder with a custom surface), absence is not established, so the
// requirement keeps its ordinary evidence path.
func coordinateLookupAvailable(tools []agent.Tool, facts RepositoryFacts) bool {
	languageGated := false
	for _, tool := range tools {
		if !agent.HasActionClass(tool, agent.ActionStructure) {
			continue
		}
		languages := agent.ToolRequiredLanguages(tool)
		if len(languages) == 0 {
			continue
		}
		languageGated = true
		for _, language := range languages {
			if facts.HasLanguage(language) {
				return true
			}
		}
	}
	return !languageGated
}

// noteRequirementMisses spends the acquisition budget of a heuristic target.
func (s *EvidenceState) noteRequirementMisses(outcome agent.ToolOutcome) {
	if modelEchoTool(outcome.ToolName) {
		return
	}
	if outcome.Refused() || outcome.Result.IsError || len(s.Requirements) == 0 {
		return
	}
	details := detailsMap(outcome.Result.Details)
	notFound := strings.EqualFold(strings.TrimSpace(detailString(details, "status")), "not_found") ||
		strings.Contains(strings.ToLower(outcome.Result.Text), "status: not_found")
	if notFound {
		interfaceBase := interfaceSelectorBase(details)
		for i := range s.Requirements {
			requirement := &s.Requirements[i]
			if !strings.HasPrefix(requirement.Key, "target_coordinates:") || requirement.Unresolved != "" {
				continue
			}
			value := strings.TrimPrefix(requirement.Key, "target_coordinates:")
			if !outcomeNamesValue(outcome, details, value) {
				continue
			}
			requirement.Misses++
			if requirement.Misses < MaxRequirementMisses {
				continue
			}
			if interfaceBase != "" {
				requirement.Unresolved = fmt.Sprintf(
					"%q is a method selector on interface %q; the index resolves the interface type, not the selector",
					value, interfaceBase)
				continue
			}
			requirement.Unresolved = fmt.Sprintf(
				"%q is not a coordinate this repository contains (%d structural lookups reported not_found); treated as not applicable",
				value, requirement.Misses)
		}
		s.noteInterfaceSelector(details)
	}
	s.noteUnbindableRelationship(outcome, details)
}

// interfaceSelectorBase returns the interface a not-found selector belongs to,
// or "" when the structural tool did not identify one.
func interfaceSelectorBase(details map[string]any) string {
	if !detailBool(details, "base_found") || detailString(details, "base_kind") != "interface" {
		return ""
	}
	if base := detailString(details, "base_symbol"); base != "" {
		return base
	}
	return detailString(details, "base_selector")
}

// noteInterfaceSelector turns "the selector is an interface method" into a
// reported limitation instead of an absent symbol.
//
// The Go adapter does not index interface methods as separate symbols because
// there is no concrete receiver to resolve. A query for `Saver.Save` therefore
// returns not_found even though the selector is real and its call site exists.
// Treating that as "the symbol does not exist" left the target and relationship
// facets MISSING forever: the model was told to keep looking for a coordinate
// the index cannot carry. The detail from the structural tool names the
// interface type, which is the observable coordinate that can still answer the
// question (its implementations and call sites) or support an honest UNKNOWN.
func (s *EvidenceState) noteInterfaceSelector(details map[string]any) {
	base := interfaceSelectorBase(details)
	if base == "" {
		return
	}
	for i := range s.Requirements {
		requirement := &s.Requirements[i]
		var facet EvidenceFacet
		switch requirement.Key {
		case FacetKey(FacetTarget):
			facet = FacetTarget
		case FacetKey(FacetRelationship):
			facet = FacetRelationship
		case FacetKey(FacetFlow):
			facet = FacetFlow
		default:
			continue
		}
		if requirement.Unresolved != "" || s.facetSatisfied(facet) {
			continue
		}
		requirement.Unresolved = fmt.Sprintf(
			"the requested selector is a method on interface %q; the index resolves the interface type, not the selector. Observe %q for implementations and call sites, or state the concrete dispatch as UNKNOWN",
			base, base)
	}
}

// noteUnbindableRelationship spends the acquisition budget of a relationship
// facet when the structural capability itself reports that the sites exist but
// cannot be bound.
//
// A callers/references query that found the target, returned no edge, and
// reported unresolved or ambiguous call sites is a definitive negative for that
// mechanism, not a missing observation. The reference tool and the structural
// inventory resolve different subsets of sites, so the facet only becomes
// UNRESOLVED once both have reported such a negative; one alone may leave edge
// types the other can bind. Without this bound the requirement stayed MISSING
// forever after both had failed, the model was told to acquire an edge no
// offered lookup could produce, and the run ended at the turn budget with a
// correct answer still unwritten. The answer must then name the relationship as
// UNKNOWN. The claim audit still refuses an unsupported edge claim, so this
// opens the answer boundary; it never manufactures evidence.
func (s *EvidenceState) noteUnbindableRelationship(outcome agent.ToolOutcome, details map[string]any) {
	if !detailBool(details, "found") || detailBool(details, "truncated") ||
		detailInt(details, "parse_failures") > 0 {
		return
	}
	unknown := detailsMap(details["unknown"])
	unresolved := detailInt(unknown, "dynamic_calls") + detailInt(unknown, "unresolved_uses") +
		detailInt(unknown, "ambiguous_uses")
	if unresolved == 0 {
		return
	}
	// A negative edge count is only meaningful from a relationship view.
	// refs answers one relation directly; structure only contributes when the
	// caller asked for relations, impact, or a targeted analysis.
	edges := 0
	switch outcome.ToolName {
	case "refs":
		edges = detailInt(details, "total_edges") + detailInt(details, "total_references")
	case "structure":
		switch detailString(details, "view") {
		case "relations", "impact", "analysis":
		default:
			return
		}
		edges = len(coordinateMaps(details["edges"])) + len(coordinateMaps(details["callers"]))
	default:
		return
	}
	if edges > 0 {
		return
	}
	for i := range s.Requirements {
		requirement := &s.Requirements[i]
		switch requirement.Key {
		case FacetKey(FacetRelationship), FacetKey(FacetFlow):
		default:
			continue
		}
		if requirement.Unresolved != "" || containsString(requirement.MissTools, outcome.ToolName) {
			continue
		}
		requirement.MissTools = append(requirement.MissTools, outcome.ToolName)
		// One mechanism's unresolved sites do not prove the edge unobtainable:
		// the reference tool and the structural inventory resolve different
		// subsets of call sites, and a structure result is what satisfies the
		// facet when it can bind them. Only after both have reported a
		// definitive negative is another lookup unable to change the answer.
		if !containsString(requirement.MissTools, "refs") ||
			!containsString(requirement.MissTools, "structure") {
			continue
		}
		requirement.Misses = len(requirement.MissTools)
		requirement.Unresolved = fmt.Sprintf(
			"the structural capabilities found the target but could not bind %d call/reference site(s); treat the relationship as UNKNOWN and name the declarations that were inspected",
			unresolved)
	}
}

// clearResolvedFacetLimitations drops a facet limitation once current evidence
// satisfies the facet. The limitation is a statement about what the structural
// capabilities could establish at the time; a subsequent observation that binds
// the edge supersedes it, and leaving it in place would report a resolved
// relationship as still unresolved.
func (s *EvidenceState) clearResolvedFacetLimitations() {
	for i := range s.Requirements {
		requirement := &s.Requirements[i]
		if requirement.Unresolved == "" || !strings.HasPrefix(requirement.Key, "facet:") {
			continue
		}
		facet := EvidenceFacet(strings.TrimPrefix(requirement.Key, "facet:"))
		if !s.facetSatisfied(facet) {
			continue
		}
		requirement.Unresolved = ""
		requirement.Misses = 0
		requirement.MissTools = nil
	}
}

// requirementUnresolved returns the recorded limitation for one requirement.
func (s *EvidenceState) requirementUnresolved(key string) string {
	if s == nil {
		return ""
	}
	for _, requirement := range s.Requirements {
		if requirement.Key == key {
			return requirement.Unresolved
		}
	}
	return ""
}

// outcomeNamesValue reports whether one structural miss was a lookup of value.
func outcomeNamesValue(outcome agent.ToolOutcome, details map[string]any, value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	for _, raw := range outcome.Args {
		if text, ok := raw.(string); ok && strings.EqualFold(strings.TrimSpace(text), value) {
			return true
		}
	}
	for _, key := range []string{"name", "query", "selector", "value", "symbol"} {
		if strings.EqualFold(strings.TrimSpace(detailString(details, key)), value) {
			return true
		}
	}
	return strings.Contains(outcome.Result.Text, value)
}

// noteVerificationGap records the definitive "no supported command" answer a
// check capability can give. It is cleared by a successful verification,
// because a later check proves the workspace could be verified after all.
func (s *EvidenceState) noteVerificationGap(outcome agent.ToolOutcome) {
	if outcome.Refused() {
		return
	}
	if outcome.Result.Verifies {
		s.VerificationGap = ""
		return
	}
	if outcome.ToolName != "check" && outcome.ToolName != "verify" {
		return
	}
	details := detailsMap(outcome.Result.Details)
	status := strings.ToUpper(strings.TrimSpace(detailString(details, "status")))
	if status != "NOT_RUN" && status != "UNAVAILABLE" {
		return
	}
	if status == "UNAVAILABLE" {
		s.VerificationGap = "verification infrastructure is unavailable in this workspace"
		return
	}
	s.VerificationGap = "no supported verification command was discovered for this workspace"
}

// addError records an exact diagnostic. A missing-file error also establishes
// that the named path is absent, which is legitimate target-state evidence.
func (s *EvidenceState) addError(outcome agent.ToolOutcome, path string, seq int) bool {
	text := bound(outcome.Result.Text, MaxDiagnosticValueBytes)
	summary := firstLine(outcome.Result.Text)
	id := "error:" + outcome.ToolName + ":" + outcome.CallID
	s.upsert(EvidenceItem{
		ID:         id,
		Status:     StatusKnown,
		Retention:  RetentionDiagnostic,
		Provenance: ProvenanceDiagnostic,
		Summary:    bound("error from "+outcome.ToolName+": "+summary, MaxEvidenceSummaryBytes),
		Value:      text,
		Digest:     digest(text),
		Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID, Path: path},
		Seq:        seq,
	})
	if path != "" && isMissingFileError(outcome.Result.Text) {
		return s.upsert(EvidenceItem{
			ID:         "file:" + cleanPath(path),
			Status:     StatusKnown,
			Retention:  RetentionExact,
			Provenance: classifyPathProvenance(path),
			Summary:    cleanPath(path) + ": absent (observed by " + outcome.ToolName + ")",
			Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID, Path: cleanPath(path)},
			Seq:        seq,
		})
	}
	return false
}

// addRead records an exact file observation.
func (s *EvidenceState) addRead(outcome agent.ToolOutcome, path string, details map[string]any, seq int) bool {
	path = cleanPath(path)
	if path == "" {
		s.addGeneric(outcome, seq)
		return false
	}
	text := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	totalLines := detailInt(details, "totalLines")
	offset := detailInt(details, "offset")
	limit := detailInt(details, "limit")
	complete := offset <= 1 && (totalLines == 0 || offset+limit-1 >= totalLines)
	summary := path
	if totalLines > 0 {
		summary += fmt.Sprintf(": %d lines", totalLines)
		if !complete {
			summary += fmt.Sprintf(" (window from line %d)", max(offset, 1))
		}
	}
	if first := firstContentLine(text); first != "" {
		summary += " — " + bound(first, 120)
	}
	item := EvidenceItem{
		ID:         "file:" + path,
		Status:     StatusKnown,
		Retention:  RetentionExact,
		Provenance: classifyPathProvenance(path),
		Summary:    bound(summary, MaxEvidenceSummaryBytes),
		Value:      text,
		Digest:     digest(text),
		Complete:   complete,
		Source:     Source{Tool: "read", CallID: outcome.CallID, Path: path, StartLine: max(offset, 1)},
		Seq:        seq,
	}
	if item.Source.StartLine > 0 && totalLines > 0 {
		item.Source.EndLine = min(item.Source.StartLine+max(limit, 1)-1, totalLines)
	}
	if previous, ok := s.Find(item.ID); ok {
		if previous.Digest != "" && previous.Digest != item.Digest {
			if mutationSeq, changed := s.LastMutationSeq[path]; changed && mutationSeq > previous.Seq {
				// The runtime changed the file; the new read is the current truth.
			} else if sameReadWindow(previous, item) {
				// Two observations of the same window disagree without a runtime
				// mutation between them. That is a real conflict.
				item.Status = StatusConflicting
				item.Conflict = "the file changed without a recorded runtime mutation"
				item.Summary = bound(path+": CONFLICTING content observed at two different times", MaxEvidenceSummaryBytes)
				if item.Value == "" {
					item.Value = previous.Value
				}
			}
		}
		// Different windows of one file are different observations, not a
		// contradiction. Keep both: the opening window carries a document's
		// identity definition, and a later page used to overwrite it, so the
		// project's own name became "documentation-only" and vetoed an answer
		// that merely repeated it.
		//
		// A whole-file observation stays complete when a later page is a subset
		// of it. The merged value is then exactly the earlier complete read, so
		// the file's contents are still known; clearing completeness made a
		// later page downgrade a full read and left target_state/target_content
		// unsatisfiable forever. A merge that had to concatenate different
		// content is not a complete observation of either version.
		if !sameReadWindow(previous, item) && previous.Value != "" && item.Value != "" {
			merged := mergeReadWindows(previous, item)
			if merged != item.Value {
				item.Value = merged
				item.Digest = digest(merged)
				if previous.Complete && merged == previous.Value {
					item.Complete = true
					item.Summary = previous.Summary
					item.Source = previous.Source
				} else {
					item.Complete = false
				}
			}
		}
	}
	if item.Status == StatusConflicting {
		delete(s.CompleteReadSeq, path)
	} else if item.Complete {
		s.recordCompleteRead(path, item.Seq)
	}
	return s.upsert(item)
}

// recordCompleteRead remembers a complete file observation independently of
// the bounded payload ledger. Trimming may evict the file item, but the fact
// that the run read the whole file remains true until a recorded mutation.
func (s *EvidenceState) recordCompleteRead(path string, seq int) {
	if s == nil {
		return
	}
	path = cleanPath(path)
	if path == "" || seq <= 0 {
		return
	}
	if s.CompleteReadSeq == nil {
		s.CompleteReadSeq = map[string]int{}
	}
	if seq > s.CompleteReadSeq[path] {
		s.CompleteReadSeq[path] = seq
	}
}

// completeReadObservation returns the observation sequence of a complete read
// for path, preferring the retained item when it is still present.
func (s *EvidenceState) completeReadObservation(path string) (int, bool) {
	if s == nil {
		return 0, false
	}
	path = cleanPath(path)
	if path == "" {
		return 0, false
	}
	if item, ok := s.Find("file:" + path); ok && item.Complete && item.Status != StatusConflicting {
		return item.Seq, true
	}
	seq, ok := s.CompleteReadSeq[path]
	return seq, ok
}

// sameReadWindow reports whether two reads cover the same source range.
//
// A complete read covers the whole file. Two partial reads are comparable only
// when they start at the same line and end at the same line; anything else
// observes a different region and may legitimately differ.
func sameReadWindow(previous, current EvidenceItem) bool {
	if previous.Complete || current.Complete {
		return previous.Complete && current.Complete
	}
	return previous.Source.StartLine == current.Source.StartLine &&
		previous.Source.EndLine == current.Source.EndLine
}

// mergeReadWindows keeps the opening window first and appends the later page,
// bounded. The opening window is what names the document; a later page alone
// does not define the project.
func mergeReadWindows(previous, current EvidenceItem) string {
	first, second := previous.Value, current.Value
	if current.Source.StartLine > 0 && current.Source.StartLine <= 1 &&
		previous.Source.StartLine > 1 {
		first, second = current.Value, previous.Value
	}
	if strings.Contains(first, second) {
		return first
	}
	if strings.Contains(second, first) {
		return second
	}
	return bound(first+"\n\n"+second, MaxEvidenceValueBytes)
}

// addListing records a directory listing as structural evidence.
func (s *EvidenceState) addListing(outcome agent.ToolOutcome, path string, details map[string]any, seq int) bool {
	path = cleanPath(path)
	if path == "" {
		path = "."
	}
	text := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	complete := !strings.Contains(text, "showing ") && !strings.Contains(strings.ToLower(text), "truncated")
	entries := detailInt(details, "entries")
	summary := "directory " + path
	if entries > 0 {
		summary += fmt.Sprintf(": %d entries", entries)
	}
	if first := firstContentLine(text); first != "" {
		summary += " — " + bound(first, 160)
	}
	return s.upsert(EvidenceItem{
		ID:         "dir:" + path,
		Status:     StatusKnown,
		Retention:  RetentionStructural,
		Provenance: ProvenanceObservation,
		Summary:    bound(summary, MaxEvidenceSummaryBytes),
		Value:      text,
		Digest:     digest(text),
		Complete:   complete,
		Source:     Source{Tool: "ls", CallID: outcome.CallID, Path: path},
		Seq:        seq,
	})
}

// addSearch records a bounded search result as derived structure.
func (s *EvidenceState) addSearch(outcome agent.ToolOutcome, details map[string]any, seq int) bool {
	pattern := detailString(details, "pattern")
	path := detailString(details, "path")
	if path == "" {
		path = argString(outcome.Args, "path")
	}
	id := "search:" + outcome.ToolName + ":" + pattern + ":" + path
	text := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	summary := outcome.ToolName
	if pattern != "" {
		summary += " " + pattern
	}
	if files := detailInt(details, "files"); files > 0 {
		summary += fmt.Sprintf(": %d file(s)", files)
	}
	if matches := detailInt(details, "matches"); matches > 0 {
		summary += fmt.Sprintf(": %d match(es)", matches)
	}
	if first := firstContentLine(text); first != "" {
		summary += " — " + bound(first, 140)
	}
	// A scan that pruned .gitignore paths or built-in directories did not cover
	// the tree. It may still return useful matches, but it cannot establish
	// that something absent from the result is absent from the repository. An
	// explicit gitignore=false override is an investigative scan, not a
	// complete project inventory, and retains that distinction.
	complete := detailInt(details, "ignored") == 0 &&
		detailInt(details, "excluded") == 0 &&
		!strings.Contains(text, "pass skip=") && !strings.Contains(text, "raise \"limit\"") &&
		!strings.Contains(strings.ToLower(text), "timed out") &&
		!strings.Contains(strings.ToLower(text), "truncated") &&
		gitignoreEnabled(details)
	counts := map[string]int{}
	for _, key := range []string{"matches", "files", "ignored", "excluded"} {
		if value, ok := details[key].(int); ok {
			counts[key] = value
		}
	}
	if len(counts) == 0 {
		counts = nil
	}
	return s.upsert(EvidenceItem{
		ID:         id,
		Status:     StatusDerived,
		Retention:  RetentionStructural,
		Provenance: classifyPathProvenance(path),
		Summary:    bound(summary, MaxEvidenceSummaryBytes),
		Value:      text,
		Digest:     digest(text),
		Counts:     counts,
		Complete:   complete,
		Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID, Path: path},
		Seq:        seq,
	})
}

// addSymbols records structural coordinates. The aggregate item is bounded;
// individual coordinates are retained up to a small cap.
func (s *EvidenceState) addSymbols(outcome agent.ToolOutcome, details map[string]any, seq int) bool {
	query := argString(outcome.Args, "symbol")
	if query == "" {
		query = argString(outcome.Args, "package")
	}
	if query == "" {
		query = argString(outcome.Args, "path")
	}
	text := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	complete := !detailBool(details, "truncated")
	if _, ok := details["complete"]; ok {
		complete = detailBool(details, "complete") && !detailBool(details, "partial")
	}
	changed := s.upsert(EvidenceItem{
		ID:         "symbols:" + query,
		Status:     StatusDerived,
		Retention:  RetentionStructural,
		Provenance: ProvenanceObservation,
		Summary:    bound("symbol query "+query+": "+firstLine(text), MaxEvidenceSummaryBytes),
		Value:      text,
		Digest:     digest(text),
		Complete:   complete,
		View:       "symbols",
		Source:     structuralSource(details, "symbols", outcome.CallID, "", 0, 0),
		Seq:        seq,
	})
	coords := coordinateMaps(details["coordinates"])
	for i, coord := range coords {
		if i >= 24 {
			break
		}
		path := detailString(coord, "path")
		symbol := detailString(coord, "symbol")
		if path == "" || symbol == "" {
			continue
		}
		if s.upsert(EvidenceItem{
			ID:         "symbol:" + path + ":" + symbol,
			Status:     StatusKnown,
			Retention:  RetentionStructural,
			Provenance: classifyPathProvenance(path),
			Summary: bound(symbol+" at "+path+":"+itoa(detailInt(coord, "start_line"))+
				"-"+itoa(detailInt(coord, "end_line")), MaxEvidenceSummaryBytes),
			Complete: complete,
			Source: structuralSourceWithCoordinate(details, coord, "symbols", outcome.CallID, path,
				detailInt(coord, "start_line"), detailInt(coord, "end_line")),
			Seq: seq,
		}) {
			changed = true
		}
	}
	return changed
}

// addConclusion records the model's terminal investigation verdict.
//
// It is a control observation, not a proof: the evidence and uncertainty are
// preserved verbatim for review, and completion still evaluates the claims.
// A conclusion that names a concrete unresolved code coordinate is recorded
// provisionally. The named coordinate becomes the next evidence requirement;
// another conclusion cannot close the task until that coordinate was observed
// or a bounded number of attempts explicitly classifies the result as
// UNRESOLVED. This is what keeps "I could not determine X" from becoming a
// terminal answer before X was even inspected.
func (s *EvidenceState) addConclusion(outcome agent.ToolOutcome, details map[string]any, seq int) bool {
	verdict := contract.ConclusionVerdict(strings.ToUpper(strings.TrimSpace(detailString(details, "verdict"))))
	if verdict == "" {
		return false
	}
	status := strings.ToUpper(strings.TrimSpace(detailString(details, "status")))
	if status == "" {
		status = "FINAL" // legacy observations predate the explicit status
	}
	evidence := strings.TrimSpace(detailString(details, "evidence"))
	uncertainty := strings.TrimSpace(detailString(details, "uncertainty"))
	// The control plane, not the model, owns the vocabulary. A SAFE/BUG
	// verdict on a general answer is not a closed investigation, and an
	// ANSWERED verdict on a failure hypothesis does not establish safety.
	if !s.conclusionMode.Accepts(verdict) {
		return s.addConclusionRejected(outcome, verdict, evidence, seq)
	}
	// Admission is a control decision, not a consequence of calling the tool.
	// A payload that says it is provisional, lacks supporting evidence, or
	// carries an unrecognized status remains an observation. It cannot satisfy
	// investigation_conclusion or open the answer boundary.
	if status == "IN_PROGRESS" || (status != "FINAL" && status != "") ||
		evidence == "" || contract.IsProvisionalConclusion(evidence, uncertainty) {
		return s.addConclusionProgress(outcome, string(verdict), evidence, details, seq)
	}
	declared := unresolvedConclusionTargets(uncertainty)
	targets := declared
	if verdict == contract.VerdictPartial {
		// PARTIAL is an explicit decision to stop with named gaps. Treating
		// those gaps as a pre-conclusion obligation would make the verdict
		// unusable: the answer could never be partial, only unfinished.
		targets = nil
	}
	previous, hasPrevious := s.latestConclusion()
	// A provisional conclusion's obligation cannot be erased by simply
	// omitting it from the next call. If it is not observed, it remains the
	// frontier; if it was observed, the next conclusion may close the task.
	if hasPrevious && !previous.Complete && len(previous.Unresolved) > 0 {
		targets = mergeConclusionTargets(previous.Unresolved, targets)
	}
	// A path obligation whose complete contents the run already observed was
	// not made real by the declaration; the model is naming a file it read.
	// The drop is path-only: symbol obligations keep the post-conclusion rule.
	targets = s.dropPreReadPathTargets(targets)
	attempts := 1
	newEvidence := false
	if hasPrevious && !previous.Complete {
		attempts = previous.Counts["attempts"] + 1
		newEvidence = s.hasObservationAfter(previous.Seq)
	}
	resolved := len(targets) == 0
	if !resolved && hasPrevious && !previous.Complete {
		resolved = s.targetsObservedAfter(previous.Seq, targets)
	}
	// A bounded investigation may explicitly settle as UNRESOLVED after it
	// actually attempted the named gap. A repeated conclusion with no new
	// observation is not an attempt; the projection's no-progress bound closes
	// that shape instead of accepting it here.
	hardLimit := !resolved && verdict == contract.VerdictUnresolved &&
		attempts >= MaxConclusionAttempts && newEvidence
	complete := resolved || hardLimit
	unresolved := append([]string(nil), targets...)
	if verdict == contract.VerdictPartial {
		// Keep the declared gaps in the record for audit even though they are
		// not obligations. PendingConclusionTargets ignores a complete record.
		unresolved = declared
	} else if complete && resolved {
		unresolved = nil
	}
	qualification := ""
	if staticOnly, _ := details["static_only"].(bool); staticOnly {
		qualification = strings.TrimSpace(detailString(details, "qualification"))
		if qualification == "" {
			qualification = "candidate finding (static, unverified)"
		}
	}
	value := "verdict: " + string(verdict) + "\nevidence: " + evidence
	if qualification != "" {
		value = "verdict: " + string(verdict) + "\nqualification: " + qualification + "\nevidence: " + evidence
	}
	if uncertainty != "" {
		value += "\nuncertainty: " + uncertainty
	}
	summary := "conclusion " + string(verdict) + ": " + evidence
	if qualification != "" {
		summary = "conclusion " + string(verdict) + " (" + qualification + "): " + evidence
	}
	item := EvidenceItem{
		ID:         "conclusion:" + digest(string(verdict)+"\x00"+evidence),
		Status:     StatusKnown,
		Retention:  RetentionExact,
		Provenance: ProvenanceDiagnostic,
		Summary:    bound(summary, MaxEvidenceSummaryBytes),
		Value:      bound(value, MaxEvidenceValueBytes),
		Digest:     digest(value),
		Complete:   complete,
		Unresolved: unresolved,
		View:       "conclusion",
		Source:     Source{Tool: "conclude", CallID: outcome.CallID},
		Seq:        seq,
		Counts:     map[string]int{"attempts": attempts},
	}
	if !complete {
		item.Conflict = "provisional conclusion: unresolved " + strings.Join(unresolved, ", ")
	} else if hardLimit {
		item.Conflict = "semantic limit reached: " + strings.Join(unresolved, ", ") + " remains unresolved"
	}
	return s.upsert(item)
}

// addConclusionProgress records an explicit progress observation. It is not a
// conclusion: it does not satisfy investigation_conclusion, does not create or
// clear a targeted obligation, and does not consume the terminal attempt
// budget. The return value is deliberately false so replaying a progress marker
// is not counted as new evidence or as task advancement.
func (s *EvidenceState) addConclusionProgress(outcome agent.ToolOutcome, verdict, evidence string, details map[string]any, seq int) bool {
	uncertainty := strings.TrimSpace(detailString(details, "uncertainty"))
	value := "verdict candidate: " + verdict + "\nevidence: " + evidence
	if uncertainty != "" {
		value += "\nuncertainty: " + uncertainty
	}
	s.upsert(EvidenceItem{
		ID:         "conclusion-progress:" + digest(verdict+"\x00"+evidence+"\x00"+uncertainty),
		Status:     StatusKnown,
		Retention:  RetentionDiagnostic,
		Provenance: ProvenanceDiagnostic,
		Summary:    bound("conclusion progress: "+evidence, MaxEvidenceSummaryBytes),
		Value:      bound(value, MaxEvidenceValueBytes),
		Digest:     digest(value),
		Complete:   false,
		View:       "conclusion_progress",
		Source:     Source{Tool: "conclude", CallID: outcome.CallID},
		Seq:        seq,
	})
	return false
}

// addConclusionRejected records a verdict from the wrong vocabulary. It is
// deliberately not a progress observation: progress implies the model is
// still gathering evidence for the same verdict, while this payload is a
// category error the projection must correct explicitly. It is never a
// completed conclusion and never satisfies investigation_conclusion.
func (s *EvidenceState) addConclusionRejected(outcome agent.ToolOutcome, verdict contract.ConclusionVerdict, evidence string, seq int) bool {
	value := "rejected verdict: " + string(verdict) +
		"\nrequired: " + s.conclusionMode.VerdictList() +
		"\nevidence: " + evidence
	s.upsert(EvidenceItem{
		ID:         "conclusion-invalid:" + digest(string(verdict)+"\x00"+evidence),
		Status:     StatusKnown,
		Retention:  RetentionDiagnostic,
		Provenance: ProvenanceDiagnostic,
		Summary:    bound("invalid conclusion verdict "+string(verdict)+"; required "+s.conclusionMode.VerdictList(), MaxEvidenceSummaryBytes),
		Value:      bound(value, MaxEvidenceValueBytes),
		Digest:     digest(value),
		Complete:   false,
		Conflict:   "invalid conclusion verdict: " + string(verdict) + " is not valid for this objective",
		View:       "conclusion_rejected",
		Source:     Source{Tool: "conclude", CallID: outcome.CallID},
		Seq:        seq,
	})
	return false
}

// latestConclusion returns the most recently recorded conclusion.
func (s *EvidenceState) latestConclusion() (EvidenceItem, bool) {
	var latest EvidenceItem
	found := false
	for _, item := range s.Items {
		if !strings.HasPrefix(item.ID, "conclusion:") {
			continue
		}
		if !found || item.Seq > latest.Seq {
			latest = item
			found = true
		}
	}
	return latest, found
}

// RecordedConclusion returns the latest complete, non-provisional conclusion.
// It is the durable terminal record, not a model summary, so compaction and
// answer review can preserve and enforce the same verdict.
func (s *EvidenceState) RecordedConclusion() (EvidenceItem, bool) {
	if s == nil {
		return EvidenceItem{}, false
	}
	latest, ok := s.latestConclusion()
	if !ok || !latest.Complete || latest.Status == StatusConflicting ||
		latest.Status == StatusRequired || latest.Status == StatusUnknown ||
		contract.IsProvisionalConclusion(latest.Value) {
		return EvidenceItem{}, false
	}
	return latest, true
}

// FinalConclusionRecorded reports whether a complete terminal conclusion has
// been recorded. It is the control-plane terminal boundary: once true, the
// investigation has a verdict that a model draft cannot silently reverse.
func (s *EvidenceState) FinalConclusionRecorded() bool {
	_, ok := s.RecordedConclusion()
	return ok
}

// RecordedVerdict returns the verdict of the latest complete conclusion, or
// the empty string when none has been recorded.
func (s *EvidenceState) RecordedVerdict() contract.ConclusionVerdict {
	item, ok := s.RecordedConclusion()
	if !ok {
		return ""
	}
	return conclusionVerdictOf(item)
}

// conclusionVerdictOf parses the verdict line from a conclusion item's value.
func conclusionVerdictOf(item EvidenceItem) contract.ConclusionVerdict {
	for _, line := range strings.Split(item.Value, "\n") {
		line = strings.TrimSpace(line)
		after, ok := strings.CutPrefix(line, "verdict:")
		if !ok {
			continue
		}
		verdict := contract.ConclusionVerdict(strings.ToUpper(strings.TrimSpace(after)))
		if verdict.Known() {
			return verdict
		}
	}
	return ""
}

// staticDefectConclusionRecorded reports a terminal SAFE/BUG verdict recorded
// without execution. The conclusion tool has already qualified it as a static
// candidate finding; the missing execution requirement is that limitation,
// not an obligation that makes the answer frontier unreachable.
func (s *EvidenceState) staticDefectConclusionRecorded() bool {
	verdict := s.RecordedVerdict()
	return verdict == contract.VerdictSafe || verdict == contract.VerdictBug
}

// unresolvedConclusionRecorded reports a terminal UNRESOLVED verdict. A model
// that explicitly settles the investigation as unresolved has named the gap as
// its outcome; remaining acquisition requirements are limitations of that
// outcome, not a reason to keep searching or refuse every answer.
func (s *EvidenceState) unresolvedConclusionRecorded() bool {
	return s.RecordedVerdict() == contract.VerdictUnresolved
}

// PendingConclusionTargets returns the named unresolved code coordinates of the
// latest conclusion. It is empty once the conclusion is admissible, including
// a bounded UNRESOLVED settlement.
func (s *EvidenceState) PendingConclusionTargets() []string {
	if s == nil {
		return nil
	}
	latest, ok := s.latestConclusion()
	if !ok || latest.Complete {
		return nil
	}
	return append([]string(nil), latest.Unresolved...)
}

// investigationTargetObserved reports whether a pending conclusion's named
// coordinate has been observed after that conclusion. Prior evidence is not
// enough: the model explicitly declared the fact unresolved, so the runtime
// requires a targeted observation rather than accepting a substring in an
// earlier survey.
func (s *EvidenceState) investigationTargetObserved(target string, _ ExecutionState) bool {
	if s == nil || strings.TrimSpace(target) == "" {
		return false
	}
	latest, ok := s.latestConclusion()
	if !ok || latest.Complete {
		return false
	}
	for _, unresolved := range latest.Unresolved {
		if unresolved == target {
			return s.targetsObservedAfter(latest.Seq, []string{target})
		}
	}
	return false
}

// isConclusionObservation reports control records produced by conclude. A
// progress record is not evidence of the repository and cannot satisfy either
// a conclusion or a named target.
func isConclusionObservation(id string) bool {
	return strings.HasPrefix(id, "conclusion:") ||
		strings.HasPrefix(id, "conclusion-progress:") ||
		strings.HasPrefix(id, "conclusion-invalid:")
}

// modelEchoTool reports a control tool whose result echoes model-authored
// content rather than observing the repository. Its output is feedback to the
// model, never evidence: it cannot settle a named target, satisfy an evidence
// requirement, or count as an observation attempt.
func modelEchoTool(name string) bool {
	switch name {
	case agent.AnswerPlanToolName, "conclude", "todo", "artifact", "task":
		return true
	default:
		return false
	}
}

// echoOnlyBashOutcome reports a shell invocation that can only print the
// model's own text. Its output is not a repository observation even though a
// process ran.
func echoOnlyBashOutcome(outcome agent.ToolOutcome) bool {
	if outcome.ToolName != "bash" || outcome.Result.Mutates || outcome.Result.Verifies {
		return false
	}
	details := detailsMap(outcome.Result.Details)
	command := detailString(details, "command")
	if command == "" {
		command = argString(outcome.Args, "command")
	}
	return agent.ShellEchoOnly(command)
}

// settlementObservation reports whether an outcome may settle a pending
// conclusion target by mentioning it. A mutation, control echo, external
// result, review replay, or model-echo shell command cannot observe a
// repository coordinate; only acquisition outcomes can settle one.
func settlementObservation(outcome agent.ToolOutcome) bool {
	if outcome.Result.IsError || outcome.Refused() || outcome.Result.Rejected() ||
		modelEchoTool(outcome.ToolName) || echoOnlyBashOutcome(outcome) {
		return false
	}
	switch outcome.ToolName {
	case "read", "ls", "glob", "grep", "symbols", "graph", "refs", "structure",
		"investigate", "targets":
		return true
	default:
		return false
	}
}

// modelEchoObservation reports a persisted generic evidence item whose only
// source was a control echo. Older checkpoints could still carry one; it must
// be ignored exactly as a new echo outcome is.
func modelEchoObservation(item EvidenceItem) bool {
	return strings.HasPrefix(item.ID, "tool:") && modelEchoTool(item.Source.Tool)
}

// echoOnlyCommandItem reports a persisted shell command item whose command
// only printed model-authored text. It remains execution evidence for an
// execution objective, but cannot count as a repository observation attempt.
func echoOnlyCommandItem(item EvidenceItem) bool {
	if item.Source.Tool != "bash" || !strings.HasPrefix(item.ID, "command:") {
		return false
	}
	summary := strings.TrimPrefix(item.Summary, "$ ")
	if cut := strings.IndexByte(summary, '\n'); cut >= 0 {
		summary = summary[:cut]
	}
	if cut := strings.Index(summary, " (exit "); cut >= 0 {
		summary = summary[:cut]
	}
	return agent.ShellEchoOnly(strings.TrimSpace(summary))
}

// observationRecord reports whether a persisted item can count as an
// observation for conclusion-attempt accounting. Cache replays, external
// results, delegated summaries, errors, and generic unknown-tool payloads are
// control or transport facts, not fresh observations of the repository.
func observationRecord(item EvidenceItem) bool {
	if isConclusionObservation(item.ID) || modelEchoObservation(item) || echoOnlyCommandItem(item) {
		return false
	}
	if item.Status == StatusRequired || item.Status == StatusUnknown {
		return false
	}
	if item.Provenance == ProvenanceExternal {
		return false
	}
	switch {
	case strings.HasPrefix(item.ID, "error:"),
		strings.HasPrefix(item.ID, "tool:"),
		strings.HasPrefix(item.ID, "reused:"),
		strings.HasPrefix(item.ID, "delegation:"),
		strings.HasPrefix(item.ID, "provider-failure:"),
		strings.HasPrefix(item.ID, "background:"),
		strings.HasPrefix(item.ID, "external:"):
		return false
	}
	return true
}

// coordinateObservationRecord reports whether an item can establish that a
// named repository coordinate was observed. The same repository-observation
// exclusions apply, and a mutation, command log, diagnosis, VCS snapshot, or
// external page cannot substitute for inspecting the coordinate itself.
func coordinateObservationRecord(item EvidenceItem) bool {
	if !observationRecord(item) {
		return false
	}
	if strings.HasPrefix(item.ID, "target_observed:") {
		return true
	}
	if item.Provenance == ProvenanceDiagnostic {
		return false
	}
	for _, prefix := range []string{
		"file:", "dir:", "search:", "symbols:", "symbol:", "structure:",
		"graph:", "graph_edge:", "call:", "refs:", "ref:", "package:",
		"entrypoint:", "test:", "config:", "investigation:",
	} {
		if strings.HasPrefix(item.ID, prefix) {
			return true
		}
	}
	return false
}

// hasObservationAfter reports whether the state recorded a genuine
// non-conclusion observation after seq. It is the attempt evidence for a hard
// UNRESOLVED settlement: repeating a conclusion, or producing an error, cache
// replay, external page, or generic control echo, is not an observation
// attempt.
func (s *EvidenceState) hasObservationAfter(seq int) bool {
	for _, item := range s.Items {
		if item.Seq <= seq || !observationRecord(item) {
			continue
		}
		return true
	}
	return false
}

// targetMatchText returns the observed payload a pending conclusion target may
// match. Query arguments, filenames in model-authored request IDs, and echoed
// query headers are excluded: a model that queries a symbol by name has not
// observed it merely by typing its name into the request.
func targetMatchText(item EvidenceItem) string {
	switch {
	case strings.HasPrefix(item.ID, "target_observed:"):
		return item.ID + "\n" + item.Summary
	case strings.HasPrefix(item.ID, "file:"), strings.HasPrefix(item.ID, "dir:"):
		// A read or listing proves the named coordinate exists; include the
		// summary only for zero-value structural file coordinates.
		return item.Source.Path + "\n" + item.Summary + "\n" + item.Value
	case strings.HasPrefix(item.ID, "search:"):
		if matches, ok := item.Counts["matches"]; ok && matches == 0 {
			return ""
		}
		if files, ok := item.Counts["files"]; ok && files == 0 {
			return ""
		}
		return item.Value
	case strings.HasPrefix(item.ID, "symbols:"),
		strings.HasPrefix(item.ID, "graph:"),
		strings.HasPrefix(item.ID, "refs:"):
		// Aggregate query items echo the model's selector; only the
		// coordinate items carry observed coordinates.
		return ""
	case strings.HasPrefix(item.ID, "structure:"):
		// A coordinate item names an actual path/line/symbol; the aggregate
		// query item only carries the requested selector.
		if item.Source.Path == "" {
			return ""
		}
		return item.Source.Path + "\n" + item.ID + "\n" + item.Summary + "\n" + item.Value
	case strings.HasPrefix(item.ID, "investigation:"):
		// The item ID contains the model's question; only the rendered facts
		// are observed content.
		return item.Value
	case strings.HasPrefix(item.ID, "symbol:"),
		strings.HasPrefix(item.ID, "graph_edge:"),
		strings.HasPrefix(item.ID, "call:"),
		strings.HasPrefix(item.ID, "ref:"),
		strings.HasPrefix(item.ID, "package:"),
		strings.HasPrefix(item.ID, "entrypoint:"),
		strings.HasPrefix(item.ID, "test:"),
		strings.HasPrefix(item.ID, "config:"):
		return item.Source.Path + "\n" + item.ID + "\n" + item.Summary + "\n" + item.Value
	default:
		return item.Value
	}
}

// targetsObservedAfter reports whether every named target appears in a
// repository coordinate observation after seq.
func (s *EvidenceState) targetsObservedAfter(seq int, targets []string) bool {
	if len(targets) == 0 {
		return true
	}
	observed := make(map[string]bool, len(targets))
	for _, item := range s.Items {
		if item.Seq <= seq || !coordinateObservationRecord(item) {
			continue
		}
		haystack := targetMatchText(item)
		if haystack == "" {
			continue
		}
		for _, target := range targets {
			if conclusionTargetMatches(haystack, target) {
				observed[target] = true
			}
		}
	}
	for _, target := range targets {
		if !observed[target] {
			return false
		}
	}
	return true
}

// settlementTargetText returns the observed payload used to settle a pending
// target at observe time. It excludes model-authored request text such as a
// shell command header or a structural query line.
func settlementTargetText(outcome agent.ToolOutcome, path string) string {
	text := outcome.Result.Text
	switch outcome.ToolName {
	case "read", "ls":
		return cleanPath(path) + "\n" + text
	case "structure", "symbols", "graph", "refs":
		var b strings.Builder
		for _, coord := range coordinateMaps(detailsMap(outcome.Result.Details)["coordinates"]) {
			if p := detailString(coord, "path"); p != "" {
				b.WriteString(p)
				b.WriteByte('\n')
			}
			if symbol := detailString(coord, "symbol"); symbol != "" {
				b.WriteString(symbol)
				b.WriteByte('\n')
			}
		}
		return b.String()
	default:
		return text
	}
}

// settlePendingTargets records, at observe time, the pending conclusion
// targets one successful observation actually mentions. The stored item's
// retained excerpt is bounded (MaxEvidenceValueBytes) and can later be
// evicted, so a target whose only mention lies outside the retained window
// would otherwise read as unobserved forever and force a reread that
// observes nothing new. The record is a tiny control fact whose ID carries
// the target, so the existing targetsObservedAfter match admits it without a
// second matching path.
func (s *EvidenceState) settlePendingTargets(outcome agent.ToolOutcome, path string, seq int) {
	latest, ok := s.latestConclusion()
	if !ok || latest.Complete || len(latest.Unresolved) == 0 {
		return
	}
	haystack := settlementTargetText(outcome, path)
	if haystack == "" {
		return
	}
	for _, target := range latest.Unresolved {
		if !conclusionTargetMatches(haystack, target) {
			continue
		}
		s.upsert(EvidenceItem{
			ID:         "target_observed:" + target,
			Status:     StatusKnown,
			Retention:  RetentionExact,
			Provenance: ProvenanceDiagnostic,
			Summary:    bound(target+" observed by "+outcome.ToolName, MaxEvidenceSummaryBytes),
			Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID},
			Seq:        seq,
		})
	}
}

// dropPreReadPathTargets removes path obligations whose complete contents
// the run already observed. A conclusion that names an already-read file as
// unresolved contradicts the evidence in hand; keeping the obligation would
// force a reread of a window the runtime holds and turn a stale declaration
// into a repeat-investigation loop. Symbol obligations are never dropped: an
// earlier observation that merely mentions a name is not the targeted
// inspection the conclusion declared missing, and a read that predates a
// mutation of the same file no longer describes the current state.
func (s *EvidenceState) dropPreReadPathTargets(targets []string) []string {
	if len(targets) == 0 {
		return targets
	}
	out := make([]string, 0, len(targets))
	for _, target := range targets {
		path := cleanPath(target)
		if path == "" {
			out = append(out, target)
			continue
		}
		seq, complete := s.completeReadObservation(path)
		observedPath := path
		if !complete && !strings.Contains(path, "/") {
			// A persisted conclusion may predate the path rule and name only a
			// basename. If any complete pre-read has that basename, the model
			// already observed the file it meant; an ambiguous name cannot be
			// turned into an unsatisfiable obligation.
			if item, ok := s.preReadByBasename(path); ok {
				seq, complete = item.Seq, item.Complete
				observedPath = cleanPath(item.Source.Path)
			}
		}
		if !complete {
			out = append(out, target)
			continue
		}
		if mutationSeq, mutated := s.LastMutationSeq[observedPath]; mutated && mutationSeq > seq {
			out = append(out, target)
			continue
		}
	}
	return out
}

// preReadByBasename finds the complete file observation whose basename equals
// name. A bare name resolves only when exactly one observed path carries it;
// two candidates stay unresolved rather than guessed. It answers legacy
// conclusions that named a bare file and bare path targets.
func (s *EvidenceState) preReadByBasename(name string) (EvidenceItem, bool) {
	if s == nil || name == "" {
		return EvidenceItem{}, false
	}
	var found EvidenceItem
	foundPath := ""
	for _, item := range s.Items {
		if !strings.HasPrefix(item.ID, "file:") || !item.Complete ||
			item.Status == StatusConflicting || item.Status == StatusUnknown {
			continue
		}
		path := cleanPath(item.Source.Path)
		if path == "" || filepath.Base(filepath.ToSlash(path)) != name {
			continue
		}
		if foundPath != "" && foundPath != path {
			return EvidenceItem{}, false
		}
		foundPath = path
		found = item
	}
	if foundPath != "" {
		return found, true
	}
	for path, seq := range s.CompleteReadSeq {
		cleaned := cleanPath(path)
		if cleaned == "" || filepath.Base(filepath.ToSlash(cleaned)) != name {
			continue
		}
		if foundPath != "" && foundPath != cleaned {
			return EvidenceItem{}, false
		}
		foundPath = cleaned
		found = EvidenceItem{
			ID:       "file:" + cleaned,
			Status:   StatusKnown,
			Complete: true,
			Source:   Source{Path: cleaned},
			Seq:      seq,
		}
	}
	return found, foundPath != ""
}

// addInvestigation records one bounded investigation as structural evidence.
//
// The tool result is a provider-backed observation, not model narration: its
// status, stop reason, facts, and provider attribution are what the runtime
// saw. Recording it is what lets a later projection know that an investigation
// was actually attempted instead of treating the call as a generic protocol
// event. The item does not claim the answer is proven; it records the
// investigation's own conclusion and leaves completion to the evidence
// evaluator.
func (s *EvidenceState) addInvestigation(outcome agent.ToolOutcome, details map[string]any, seq int) bool {
	question := argString(outcome.Args, "question")
	if strings.TrimSpace(question) == "" {
		question = "investigation"
	}
	status := detailString(details, "status")
	stop := detailString(details, "stop_reason")
	if status == "" {
		status = "unknown"
	}
	id := "investigation:" + question
	if len(id) > 180 {
		id = "investigation:" + digest(question)
	}
	summary := "investigation " + status
	if stop != "" {
		summary += " — " + stop
	}
	value := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	retention := RetentionStructural
	provenance := ProvenanceObservation
	complete := status == "sufficient"
	// A provider-local status of failed/cancelled/partial with no facts is a
	// diagnostic, not a repository observation. It stays visible for audit and
	// failure visibility but must not look like new evidence.
	if outcome.Result.Useless {
		retention = RetentionDiagnostic
		provenance = ProvenanceDiagnostic
		complete = false
	}
	changed := s.upsert(EvidenceItem{
		ID:         id,
		Status:     StatusDerived,
		Retention:  retention,
		Provenance: provenance,
		Summary:    bound(summary, MaxEvidenceSummaryBytes),
		Value:      value,
		Digest:     digest(value),
		Complete:   complete,
		View:       "investigate",
		Facets:     investigationFacets(details),
		Source:     Source{Tool: "investigate", CallID: outcome.CallID},
		Seq:        seq,
	})
	if outcome.Result.Useless {
		return false
	}
	return changed
}

// addReused records a call answered from an observation already current in the
// run as a derived item. The projection can then summarize the replay instead
// of carrying the same payload again; the original observation remains in the
// evidence ledger and the transcript.
func (s *EvidenceState) addReused(outcome agent.ToolOutcome) {
	if s == nil || outcome.CallID == "" {
		return
	}
	target := argString(outcome.Args, "path")
	if target == "" {
		target = argString(outcome.Args, "question")
	}
	if target == "" {
		target = argString(outcome.Args, "command")
	}
	if target == "" {
		target = argString(outcome.Args, "pattern")
	}
	summary := "reused " + outcome.ToolName + " observation"
	if target != "" {
		summary += ": " + bound(target, 160)
	}
	s.upsert(EvidenceItem{
		ID:         "reused:" + outcome.CallID,
		Status:     StatusDerived,
		Retention:  RetentionTransient,
		Provenance: ProvenanceObservation,
		Summary:    bound(summary, MaxEvidenceSummaryBytes),
		Digest:     digest(outcome.Result.Text),
		Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID},
		Seq:        s.Seq,
	})
}

// addStructural records graph, refs, and structure observations as structural
// evidence. It reuses the existing evidence model: one aggregate item per
// query plus a small bounded set of coordinate items.
func (s *EvidenceState) addStructural(outcome agent.ToolOutcome, details map[string]any, seq int) bool {
	query := argString(outcome.Args, "symbol")
	if query == "" {
		query = argString(outcome.Args, "package")
	}
	if query == "" {
		query = argString(outcome.Args, "path")
	}
	if query == "" {
		query = detailString(details, "view")
	}
	text := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	complete := detailBool(details, "complete") && !detailBool(details, "partial") &&
		!detailBool(details, "truncated")
	changed := s.upsert(EvidenceItem{
		ID:         outcome.ToolName + ":" + query,
		Status:     StatusDerived,
		Retention:  RetentionStructural,
		Provenance: ProvenanceObservation,
		Summary:    bound(outcome.ToolName+" "+query+": "+firstLine(text), MaxEvidenceSummaryBytes),
		Value:      text,
		Digest:     digest(text),
		Counts:     structuralCounts(details),
		Complete:   complete,
		View:       detailString(details, "view"),
		Facets:     structuralFacets(details),
		Source:     structuralSource(details, outcome.ToolName, outcome.CallID, "", 0, 0),
		Seq:        seq,
	})
	coords := coordinateMaps(details["coordinates"])
	for i, coord := range coords {
		if i >= 24 {
			break
		}
		path := detailString(coord, "path")
		if path == "" {
			continue
		}
		symbol := detailString(coord, "symbol")
		kind := detailString(coord, "kind")
		line := detailInt(coord, "line")
		endLine := detailInt(coord, "end_line")
		id := structuralCoordinateID(kind, path, line, symbol)
		if s.upsert(EvidenceItem{
			ID:         id,
			Status:     StatusKnown,
			Retention:  RetentionStructural,
			Provenance: classifyPathProvenance(path),
			Summary:    bound(symbol+" at "+path+":"+itoa(line), MaxEvidenceSummaryBytes),
			Complete:   !detailBool(details, "partial") && !detailBool(details, "truncated"),
			Facets:     coordinateFacets(kind, symbol),
			Source: structuralSourceWithCoordinate(details, coord, outcome.ToolName, outcome.CallID, path,
				line, endLine),
			Seq: seq,
		}) {
			changed = true
		}
	}
	return changed
}

// structuralCounts retains the numeric facts a structure view reports. The
// keys are a closed vocabulary shared with structuralSource; a missing key is
// unknown, never zero.
func structuralCounts(details map[string]any) map[string]int {
	keys := []string{
		"test_files", "total", "returned", "files", "packages", "symbols",
		"references", "calls", "entrypoints", "configs", "directories",
		"total_edges", "total_references", "source_files",
	}
	var counts map[string]int
	add := func(key string, value int) {
		if counts == nil {
			counts = map[string]int{}
		}
		counts[key] = value
	}
	for _, key := range keys {
		if value, ok := details[key].(int); ok {
			add(key, value)
		}
	}
	// The snapshot header is the producer's coverage accounting: it carries
	// the source-file total a view's own map does not repeat. The top level
	// wins when it is a scalar count; a view that lists rows under the same
	// key (overview's "files" slice) must not erase the snapshot total.
	if snapshot, ok := details["snapshot"].(map[string]any); ok {
		for _, key := range []string{
			"source_files", "parsed_files", "pending_files", "failed_files",
			"files", "directories", "symbols", "references", "calls", "test_files",
		} {
			if _, scalar := details[key].(int); scalar {
				continue
			}
			if value, ok := snapshot[key].(int); ok {
				add(key, value)
			}
		}
	}
	return counts
}

// structuralSource projects snapshot provenance into the existing Source
// shape. This is a field addition, not a second evidence model.
func structuralSource(details map[string]any, tool, callID, path string, start, end int) Source {
	completeness := detailString(details, "completeness")
	if completeness == "" {
		if complete, ok := details["structural_complete"].(bool); ok {
			if complete {
				completeness = "COMPLETE"
			} else {
				completeness = "PARTIAL"
			}
		}
	}
	scope := ""
	if complete, ok := details["scope_complete"].(bool); ok {
		if complete {
			scope = "COMPLETE"
		} else {
			scope = "PARTIAL"
		}
	}
	// An unresolved nested repository is a scope gap even when a producer
	// reports scope_complete. Its files are absent from this snapshot.
	if structuralNestedUnresolved(details) {
		scope = "PARTIAL"
	}
	inventory := ""
	if complete, ok := details["inventory_complete"].(bool); ok {
		if complete {
			inventory = "COMPLETE"
		} else {
			inventory = "PARTIAL"
		}
	}
	return Source{
		Tool:                  tool,
		CallID:                callID,
		Path:                  path,
		StartLine:             start,
		EndLine:               end,
		SnapshotID:            detailString(details, "snapshot_id"),
		GraphState:            detailString(details, "graph_state"),
		Generation:            uint64(detailInt(details, "generation")),
		Language:              detailString(details, "language"),
		Adapter:               detailString(details, "adapter"),
		Resolution:            detailString(details, "resolution"),
		Completeness:          completeness,
		ScopeCompleteness:     scope,
		Truncated:             detailBool(details, "truncated"),
		InventoryCompleteness: inventory,
		ExcludedRoots:         structuralExcludedRoots(details),
		ExcludedSourceFiles:   detailInt(details, "excluded_source_files"),
		UnsupportedSources:    structuralUnsupportedSources(details),
	}
}

// structuralNestedUnresolved reports a nested repository boundary the
// snapshot did not include. It is a scope gap independent of the producer's
// own scope boolean.
func structuralNestedUnresolved(details map[string]any) bool {
	for _, project := range coordinateMaps(details["nested_projects"]) {
		if included, ok := project["included"].(bool); !ok || !included {
			return true
		}
	}
	return false
}

// structuralExcludedRoots counts the scope gaps in a structural result.
func structuralExcludedRoots(details map[string]any) int {
	switch values := details["excluded_roots"].(type) {
	case []map[string]any:
		return len(values)
	case []any:
		return len(values)
	default:
		return detailInt(details, "excluded_roots")
	}
}

// structuralUnsupportedSources counts inventoried files whose language has no
// adapter. A structural inventory is not complete source coverage when it
// contains them.
func structuralUnsupportedSources(details map[string]any) int {
	switch values := details["unsupported_languages"].(type) {
	case []map[string]any:
		total := 0
		for _, item := range values {
			total += detailInt(item, "files")
		}
		return total
	default:
		return 0
	}
}

// gitignoreEnabled reports whether a scan honoured .gitignore. An explicit
// false override is an investigative scan; it does not establish a complete
// project inventory.
func gitignoreEnabled(details map[string]any) bool {
	if value, ok := details["gitignore"].(bool); ok {
		return value
	}
	return true
}

// structuralSourceWithCoordinate adds the per-coordinate language, adapter,
// resolution, and truncation facts that the aggregate query header cannot
// attribute to a single row.
func structuralSourceWithCoordinate(details, coord map[string]any, tool, callID, path string, start, end int) Source {
	source := structuralSource(details, tool, callID, path, start, end)
	if value := detailString(coord, "language"); value != "" {
		source.Language = value
	}
	if value := detailString(coord, "adapter"); value != "" {
		source.Adapter = value
	}
	if value := detailString(coord, "resolution"); value != "" {
		source.Resolution = value
	}
	if truncated, ok := coord["truncated"].(bool); ok {
		source.Truncated = truncated
	}
	return source
}

// structuralCoordinateID namespaces one coordinate by its graph role.
func structuralCoordinateID(kind, path string, line int, symbol string) string {
	prefix := "structure"
	switch kind {
	case "graph_edge":
		prefix = "graph_edge"
	case "package":
		prefix = "package"
	case "entrypoint":
		prefix = "entrypoint"
	case "test", "test_association":
		prefix = "test"
	case "call", "caller", "callee":
		prefix = "call"
	case "importer":
		prefix = "package"
	case "reference", "ref":
		prefix = "ref"
	case "file":
		prefix = "file"
	case "config":
		prefix = "config"
	case "target", "impact_target":
		prefix = "symbol"
	}
	if symbol == "" {
		symbol = kind
	}
	return prefix + ":" + path + ":" + itoa(line) + ":" + symbol
}

// retireStagedTransaction drops the staged mutation items and shadow
// verification receipts belonging to a transaction that was applied or
// discarded. An applied transaction's host mutation is recorded separately; a
// discarded transaction leaves no change. Keeping the staged item would let an
// aborted candidate satisfy a later completion as if it were still pending or
// applied, and keeping a shadow verification would let an aborted or applied
// transaction's receipt satisfy the host verification requirement after
// compaction.
func (s *EvidenceState) retireStagedTransaction(txID string) bool {
	txID = strings.TrimSpace(txID)
	if s == nil || txID == "" {
		return false
	}
	changed := s.retireStaleTransactionReceipts(txID)
	kept := s.Items[:0]
	for _, item := range s.Items {
		if strings.HasPrefix(item.ID, "mutation:") && item.Source.TransactionID == txID {
			if path := cleanPath(item.Source.Path); path != "" {
				if s.LastMutationSeq[path] == item.Seq {
					delete(s.LastMutationSeq, path)
				}
			}
			changed = true
			continue
		}
		kept = append(kept, item)
	}
	s.Items = kept
	return changed
}

// retireStaleTransactionReceipts drops every non-staged observation made
// inside one transaction shadow: verification receipts, commands, and reads.
// None of them describe the host workspace. A commit requires a post-commit
// host check, an abort leaves nothing to verify, and a conflict makes the
// receipt stale relative to the changed host state. Staged mutation evidence is
// left for the commit/abort path to retire.
func (s *EvidenceState) retireStaleTransactionReceipts(txID string) bool {
	txID = strings.TrimSpace(txID)
	if s == nil || txID == "" {
		return false
	}
	kept := s.Items[:0]
	changed := false
	for _, item := range s.Items {
		if item.Source.TransactionID == txID && !strings.HasPrefix(item.ID, "mutation:") {
			delete(s.ObservedDigests, item.ID)
			changed = true
			continue
		}
		kept = append(kept, item)
	}
	s.Items = kept
	return changed
}

// outcomeShadowTxID returns the active transaction shadow an outcome observed,
// or "" when the outcome ran on the host (including commit/abort/conflict
// control verbs).
func outcomeShadowTxID(outcome agent.ToolOutcome) string {
	id := strings.TrimSpace(outcome.Result.TransactionID)
	if id == "" && outcome.Result.Verification != nil {
		id = strings.TrimSpace(outcome.Result.Verification.TransactionID)
	}
	if id == "" {
		return ""
	}
	switch outcome.Result.TransactionOutcome {
	case agent.TransactionApplied, agent.TransactionDiscarded, agent.TransactionConflict:
		return ""
	}
	return id
}

// addStagedMutations records changes held in an unapplied transaction shadow.
//
// The record uses the same mutation:<path> identity as a host change so target
// and verification ordering can compare it, while the summary and value keep
// the pending transaction state explicit.
func (s *EvidenceState) addStagedMutations(outcome agent.ToolOutcome, seq int) bool {
	changed := false
	for _, change := range outcome.Result.StagedChanges {
		path := cleanPath(change.Path)
		if path == "" {
			continue
		}
		summary := "staged " + path
		if txID := strings.TrimSpace(change.TransactionID); txID != "" {
			summary += " in transaction " + txID
		}
		value := bound(outcome.Result.Text, MaxEvidenceValueBytes)
		if s.upsert(EvidenceItem{
			ID:         "mutation:" + path,
			Status:     StatusKnown,
			Retention:  RetentionExact,
			Provenance: ProvenanceObservation,
			Summary:    bound(summary, MaxEvidenceSummaryBytes),
			Value:      value,
			Digest:     digest(value),
			Source: Source{Tool: outcome.ToolName, CallID: outcome.CallID, Path: path,
				TransactionID: strings.TrimSpace(change.TransactionID), TypeChange: change.IsTypeChange()},
			Seq: seq,
		}) {
			changed = true
		}
		if s.LastMutationSeq == nil {
			s.LastMutationSeq = map[string]int{}
		}
		s.LastMutationSeq[path] = seq
	}
	return changed
}

// addCommandMutation records the changes a command was observed to make.
//
// A tool result carries the paths the runtime could attribute: a shell command
// whose syntax names them, or the journal observation the loop attached for an
// opaque interpreter. An attributed mutation with no path is still a change,
// and stays unattributed rather than inventing a target.
func (s *EvidenceState) addCommandMutation(outcome agent.ToolOutcome, details map[string]any, seq int) bool {
	paths := outcome.Result.AffectedPaths
	if len(paths) == 0 {
		if path := cleanPath(detailString(details, "path")); path != "" {
			paths = []string{path}
		}
	}
	if len(paths) == 0 {
		return s.addMutation(outcome, "", details, seq)
	}
	changed := false
	for _, path := range paths {
		if s.addMutation(outcome, path, details, seq) {
			changed = true
		}
	}
	return changed
}

// addMutation records a definite repository change.
func (s *EvidenceState) addMutation(outcome agent.ToolOutcome, path string, details map[string]any, seq int) bool {
	path = cleanPath(path)
	value := detailString(details, "diff")
	if value == "" {
		value = outcome.Result.Text
	}
	value = bound(value, MaxEvidenceValueBytes)
	summary := "changed " + path
	if bytes := detailInt(details, "bytes"); bytes > 0 {
		summary += fmt.Sprintf(" (%d bytes)", bytes)
	}
	if path == "" {
		summary = "changed the repository"
	}
	id := "mutation:" + path
	if path == "" {
		id = "mutation:" + outcome.CallID
	}
	untransacted := outcome.Result.TransactionOutcome == "" &&
		strings.TrimSpace(outcome.Result.TransactionID) == "" &&
		len(outcome.Result.StagedChanges) == 0
	changed := s.upsert(EvidenceItem{
		ID:         id,
		Status:     StatusKnown,
		Retention:  RetentionExact,
		Provenance: ProvenanceObservation,
		Summary:    bound(summary, MaxEvidenceSummaryBytes),
		Value:      value,
		Digest:     digest(value),
		Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID, Path: path, Untransacted: untransacted},
		Seq:        seq,
	})
	if path != "" {
		s.LastMutationSeq[path] = seq
	}
	if diff := detailString(details, "diff"); diff != "" && contract.IntroducesStatefulUIHandler(diff) {
		s.requireInteractionVerification()
	}
	return changed
}

// requireInteractionVerification adds a projection requirement when changed
// source introduces a stateful UI control. A page-open observation proves the
// page rendered, not that a click performed its transition; without this
// dynamic requirement the projector closed the action surface after open and
// made the interaction assertion the completion gate requires unreachable.
func (s *EvidenceState) requireInteractionVerification() {
	const key = "interaction_verification"
	for _, existing := range s.Requirements {
		if existing.Key == key {
			return
		}
	}
	s.Requirements = append(s.Requirements, Requirement{
		Key:    key,
		Reason: "the changed source implements stateful UI controls; a live interaction assertion must verify the state transition",
	})
}

// hasExplicitMutation reports whether a tool outcome already attributed a
// change to path. The journal remains useful for a path no tool named, but it
// must not reposition a change the tool itself observed.
func (s *EvidenceState) hasExplicitMutation(path string) bool {
	if s == nil || path == "" {
		return false
	}
	id := "mutation:" + path
	for _, item := range s.Items {
		if item.ID == id {
			return true
		}
	}
	return false
}

// retireRestoredMutations reconciles current mutation evidence with the
// journal's restored set. The path was touched earlier in the run, but its
// final state equals baseline; keeping a KNOWN mutation item would make every
// prefix-based consumer treat it as a current change. History is preserved as
// a restoration observation instead of a mutation.
func (s *EvidenceState) retireRestoredMutations(provenance agent.MutationProvenance, position int) {
	restored := provenance.RestoredPaths()
	if len(restored) == 0 {
		return
	}
	kept := s.Items[:0]
	for _, item := range s.Items {
		if strings.HasPrefix(item.ID, "mutation:") {
			path := cleanPath(item.Source.Path)
			if path == "" {
				path = strings.TrimPrefix(item.ID, "mutation:")
				path = strings.TrimPrefix(path, "journal:")
			}
			path = strings.TrimPrefix(path, "./")
			if restored[path] {
				delete(s.LastMutationSeq, path)
				continue
			}
		}
		kept = append(kept, item)
	}
	s.Items = kept
	for path := range restored {
		s.upsert(EvidenceItem{
			ID:         "restored:" + path,
			Status:     StatusKnown,
			Retention:  RetentionExact,
			Provenance: ProvenanceObservation,
			Summary:    "restored " + path + " to baseline",
			Source:     Source{Tool: "edit-journal", Path: path},
			Seq:        position,
		})
	}
}

// ObserveJournal records the host edit journal's workspace diff as mutation
// evidence.
//
// The journal captures what the command text cannot reveal: a shell mutation
// such as create-next-app changed paths the tool never named. The position is
// the run position of the mutating batch, so a verification that followed it is
// ordered after the change. A captured journal with no changes records nothing:
// the workspace did not change, and absence of evidence is not evidence of a
// change.
func (s *EvidenceState) ObserveJournal(provenance agent.MutationProvenance, position int) {
	if s == nil || !provenance.Captured {
		return
	}
	if s.LastMutationSeq == nil {
		s.LastMutationSeq = map[string]int{}
	}
	if position < 0 {
		position = 0
	}
	position = s.journalOrder(position)
	if position > s.Seq {
		s.Seq = position
	}
	if len(provenance.Restored) > 0 {
		s.retireRestoredMutations(provenance, position)
	}
	for _, change := range provenance.Changes {
		path := cleanPath(change.Path)
		if path == "" {
			continue
		}
		// A verify or other executing batch can open the journal before the
		// baseline even when it changes nothing. That boundary turn is not the
		// observation order of a later explicit edit: the tool outcome already
		// carries the actual mutation position. The journal is fallback
		// evidence for a path no outcome attributed; when an outcome did
		// attribute it, keep the outcome's position.
		if s.hasExplicitMutation(path) {
			continue
		}
		id := "mutation:journal:" + path
		s.upsert(EvidenceItem{
			ID:         id,
			Status:     StatusKnown,
			Retention:  RetentionExact,
			Provenance: ProvenanceObservation,
			Summary:    bound("changed "+path, MaxEvidenceSummaryBytes),
			Source:     Source{Tool: "edit-journal", Path: path, Untransacted: true},
			Seq:        position,
		})
		s.LastMutationSeq[path] = position
	}
	s.trim()
}

// journalOrder keeps a run-level journal diff from being ordered before a
// diagnosis that already observed the pre-change state. The host now supplies
// the mutating call's absolute position; older checkpoints carry a turn prefix,
// which can precede a baseline check in the same turn. The first explicit
// mutation is the batch the journal was opened for, so its position is the
// truthful fallback.
func (s *EvidenceState) journalOrder(position int) int {
	firstMutation := -1
	for _, item := range s.Items {
		if !strings.HasPrefix(item.ID, "mutation:") || strings.HasPrefix(item.ID, "mutation:journal:") {
			continue
		}
		if firstMutation < 0 || item.Seq < firstMutation {
			firstMutation = item.Seq
		}
	}
	if firstMutation <= position {
		return position
	}
	for _, item := range s.Items {
		if strings.HasPrefix(item.ID, "diagnosis:") && item.Seq >= position && item.Seq < firstMutation {
			return firstMutation
		}
	}
	return position
}

// Normalize repairs observation order written by an older checkpoint. A
// journal diff could be stamped at the mutating turn's prefix, before the
// baseline diagnosis that actually preceded the batch. The explicit mutation
// is the batch's own position, so a journal item before it is moved to it.
func (s *EvidenceState) Normalize() {
	if s == nil {
		return
	}
	for i := range s.Items {
		if !strings.HasPrefix(s.Items[i].ID, "mutation:journal:") {
			continue
		}
		if ordered := s.journalOrder(s.Items[i].Seq); ordered != s.Items[i].Seq {
			s.Items[i].Seq = ordered
		}
	}
}

// addDiagnosis records a failed check that observed a target's defect. It is a
// diagnostic observation, never a successful verification, but it is retained
// exactly so a resumed task keeps the pre-change half of the causal chain.
func (s *EvidenceState) addDiagnosis(outcome agent.ToolOutcome, seq int) bool {
	diagnosis := outcome.Result.Diagnosis
	details := detailsMap(outcome.Result.Details)
	command := detailString(details, "command")
	if command == "" {
		command = argString(outcome.Args, "command")
	}
	if command == "" {
		command = outcome.ToolName + " " + outcome.CallID
	}
	idKey := command
	if outcome.ToolName != "bash" {
		idKey = outcome.ToolName + ":" + command
	}
	class := string(diagnosis.Class.EffectiveClass())
	target := diagnosis.Target.Key()
	exit := detailInt(details, "exitCode")
	context := "diagnosis " + class + " " + diagnosis.Target.Label()
	if command != "" {
		context += " [" + bound(command, 120) + "]"
	}
	if exit != 0 {
		context += fmt.Sprintf(" exit %d", exit)
	}
	summary := bound(context+": "+bound(outcome.Result.Text, 160), MaxEvidenceSummaryBytes)
	return s.upsert(EvidenceItem{
		ID:         "diagnosis:" + digest(idKey+"|"+target+"|"+class),
		Status:     StatusKnown,
		Retention:  RetentionExact,
		Provenance: ProvenanceDiagnostic,
		Summary:    summary,
		Value:      bound(outcome.Result.Text, MaxEvidenceValueBytes),
		Digest:     digest(outcome.Result.Text),
		Source: Source{Tool: outcome.ToolName, CallID: outcome.CallID, Class: class,
			Target: target, CandidateID: diagnosis.CandidateID, Reference: diagnosis.Reference,
			Layout: diagnosis.Layout.Clone()},
		Seq: seq,
	})
}

// addBash records command execution, verification, and mutation evidence.
func (s *EvidenceState) addBash(outcome agent.ToolOutcome, details map[string]any, seq int) bool {
	command := detailString(details, "command")
	if command == "" && outcome.Result.Verification != nil {
		command = outcome.Result.Verification.Command
	}
	if command == "" {
		command = argString(outcome.Args, "command")
	}
	if command == "" && outcome.ToolName == "verify" {
		if service, ok := details["service"].(map[string]any); ok {
			command = detailString(service, "command")
		}
	}
	if command == "" {
		command = outcome.ToolName + " " + outcome.CallID
	}
	echoOnly := outcome.ToolName == "bash" && !outcome.Result.Mutates && !outcome.Result.Verifies &&
		agent.ShellEchoOnly(command)
	if echoOnly {
		// Keep the deterministic process result for an execution objective,
		// but never as repository observation or evidence gain. The item is
		// diagnostic provenance, excluded from target settlement and
		// conclusion-attempt accounting.
		s.upsert(EvidenceItem{
			ID:         "command:" + digest(command),
			Status:     StatusKnown,
			Retention:  RetentionDiagnostic,
			Provenance: ProvenanceDiagnostic,
			Summary:    bound("$ "+bound(command, 160), MaxEvidenceSummaryBytes),
			Value:      bound(outcome.Result.Text, MaxEvidenceValueBytes),
			Digest:     digest(outcome.Result.Text),
			Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID},
			Seq:        seq,
			Executed:   outcome.Result.Executes && outcome.Result.Finished && !outcome.Result.IsError,
		})
		return false
	}
	// Preserve the historical bash evidence identity: checkpoints store these
	// ids, and changing them would orphan every prior observation. Any other
	// capability gets its own namespace so a command run by verify cannot
	// overwrite the same command's bash observation.
	idKey := command
	if outcome.ToolName != "bash" {
		idKey = outcome.ToolName + ":" + command
	}
	text := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	exit := detailInt(details, "exitCode")
	summary := "$ " + bound(command, 160)
	if outcome.ToolName == "verify" || outcome.ToolName == "check" {
		summary = "verification " + bound(command, 160)
	}
	if exit != 0 {
		summary += fmt.Sprintf(" (exit %d)", exit)
	}
	executed := outcome.Result.Executes && outcome.Result.Finished && !outcome.Result.IsError &&
		!detailBool(details, "precondition_only")
	runtime := outcome.Result.Runtime != nil
	if runtime {
		summary += fmt.Sprintf(" (runtime observed: %d check(s))", outcome.Result.Runtime.Checks)
	}
	if reason := detailString(details, "skipped_precondition"); reason != "" {
		summary += " (skipped_precondition)"
	}
	changed := s.upsert(EvidenceItem{
		ID:         "command:" + digest(idKey),
		Status:     StatusKnown,
		Retention:  RetentionDiagnostic,
		Provenance: ProvenanceDiagnostic,
		Summary:    bound(summary, MaxEvidenceSummaryBytes),
		Value:      text,
		Digest:     digest(text),
		Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID},
		Seq:        seq,
		Executed:   executed,
		Runtime:    runtime,
	})
	if observed, _ := details["git_observation"].(bool); observed {
		// A completed git inspection is evidence of version-control state. It
		// is not implementation evidence, so it carries diagnostic provenance
		// and cannot stand in for a source read.
		if s.upsert(EvidenceItem{
			ID:         "vcs:" + digest(idKey),
			Status:     StatusKnown,
			Retention:  RetentionExact,
			Provenance: ProvenanceDiagnostic,
			Summary:    bound("version-control observation: "+summary, MaxEvidenceSummaryBytes),
			Value:      text,
			Digest:     digest(text),
			Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID},
			Seq:        seq,
			Executed:   true,
		}) {
			changed = true
		}
	}
	if outcome.Result.Verifies && s.verificationUsable(outcome) {
		if s.addVerificationEvidence(outcome, seq, idKey, summary, runtime) {
			changed = true
		}
	}
	// A command whose paths the runtime can attribute is recorded per path by
	// addCommandMutation. Only a change with no trustworthy path is recorded
	// as one unattributed command item: adding both would make an attributed
	// change look unattributed and turn a scoped objective into a false scope
	// violation.
	attributed := len(outcome.Result.AffectedPaths) > 0 || cleanPath(detailString(details, "path")) != ""
	if outcome.Result.Mutates && !attributed {
		id := "mutation:" + digest(idKey)
		if s.upsert(EvidenceItem{
			ID:         id,
			Status:     StatusKnown,
			Retention:  RetentionExact,
			Provenance: ProvenanceObservation,
			Summary:    bound("command may have changed the workspace: "+summary, MaxEvidenceSummaryBytes),
			Value:      text,
			Digest:     digest(text),
			Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID},
			Seq:        seq,
		}) {
			changed = true
		}
	}
	if outcome.Result.Executes && !outcome.Result.Finished {
		if s.upsert(EvidenceItem{
			ID:         "background:" + outcome.CallID,
			Status:     StatusKnown,
			Retention:  RetentionTransient,
			Provenance: ProvenanceDiagnostic,
			Summary:    bound("background job started: "+summary, MaxEvidenceSummaryBytes),
			Value:      text,
			Digest:     digest(text),
			Source:     Source{Tool: "bash", CallID: outcome.CallID},
			Seq:        seq,
		}) {
			changed = true
		}
	}
	if s.addShellSourceReads(outcome, command, text, seq) {
		changed = true
	}
	return changed
}

// addShellSourceReads records the source files a shell command opened. A shell
// content read is the same observation as the read tool's: the model saw the
// bytes, so the requirement ledger must not keep asking for a source read it
// already has. A command that concatenated several files is content evidence
// but not a complete observation of any one of them.
func (s *EvidenceState) addShellSourceReads(outcome agent.ToolOutcome, command, text string, seq int) bool {
	if outcome.Result.IsError || outcome.Refused() || strings.TrimSpace(text) == "" {
		return false
	}
	reads := agent.ShellSourceReads(command)
	if len(reads) == 0 {
		return false
	}
	changed := false
	truncated := agent.ShellOutputTruncated(text)
	for _, read := range reads {
		path := cleanPath(read.Path)
		if path == "" {
			continue
		}
		summary := path + " — shell content read"
		if len(reads) == 1 {
			if first := firstContentLine(text); first != "" {
				summary += " — " + bound(first, 120)
			}
		}
		if s.upsert(EvidenceItem{
			ID:         "file:" + path,
			Status:     StatusKnown,
			Retention:  RetentionExact,
			Provenance: classifyPathProvenance(path),
			Summary:    bound(summary, MaxEvidenceSummaryBytes),
			Value:      text,
			Digest:     digest(text),
			Complete:   read.WholeFile && len(reads) == 1 && !truncated,
			Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID, Path: path},
			Seq:        seq,
		}) {
			changed = true
		}
	}
	return changed
}

// addExternal records external evidence with mandatory provenance.
func (s *EvidenceState) addExternal(outcome agent.ToolOutcome, details map[string]any, seq int) bool {
	url := detailString(details, "url")
	if url == "" {
		url = argString(outcome.Args, "url")
	}
	evidence := externalEvidence(details)
	capability := ""
	locator := url
	source := ""
	provider := ""
	trust := string(knowledge.TrustUntrusted)
	if evidence != nil {
		capability = string(evidence.Provenance.Capability)
		locator = firstNonEmpty(evidence.Provenance.Locator, locator)
		source = evidence.Provenance.Source
		provider = evidence.Provenance.Provider
		trust = string(evidence.Trust)
	}
	if capability == "" {
		capability = outcome.ToolName
	}
	if trust == "" {
		trust = string(knowledge.TrustUntrusted)
	}
	text := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	summaryLine := firstContentLine(text)
	provenance := ProvenanceExternal
	retention := RetentionExternal
	displayCapability := capability
	if capability == string(knowledge.CapabilityMCPDiscovery) || detailBool(details, "discovery_only") {
		// Discovery names capabilities; it is not knowledge about the world.
		// Keeping it as external evidence would let an explicit "use MCP"
		// requirement look satisfied before any content was observed.
		provenance = ProvenanceDiagnostic
		retention = RetentionDiagnostic
		displayCapability = "mcp discovery"
	}
	if remote := detailString(details, "remote_error"); remote != "" {
		summaryLine = "remote_error: " + firstLine(remote)
	}
	id := "external:" + capability + ":" + firstNonEmpty(locator, digest(text))
	return s.upsert(EvidenceItem{
		ID:         id,
		Status:     StatusKnown,
		Retention:  retention,
		Provenance: provenance,
		Summary: bound("UNTRUSTED "+displayCapability+" from "+firstNonEmpty(source, url, "unknown")+
			": "+summaryLine, MaxEvidenceSummaryBytes),
		Value:  text,
		Digest: digest(text),
		Source: Source{Tool: outcome.ToolName, CallID: outcome.CallID, URL: locator,
			Provider: provider, Trust: trust},
		Seq: seq,
	})
}

// addBrowser records one live-browser observation as durable evidence.
//
// The browser observes the running result: a page fact, a dispatched
// interaction, or an assertion verdict. Without this case the projection saw
// only addGeneric, which never changes, so a run that opened and observed a
// real page accumulated no progress and was parked as stalled before it could
// act.
//
// The identity is the observed coordinate, not the call: re-observing an
// unchanged page is not new evidence, while the post-interaction state and a
// changed assertion result are. That is exactly the distinction the progress
// breaker needs.
func (s *EvidenceState) addBrowser(outcome agent.ToolOutcome, details map[string]any, seq int) bool {
	operation := detailString(details, "operation")
	if operation == "" {
		operation = argString(outcome.Args, "operation")
	}
	if operation == "" {
		s.addGeneric(outcome, seq)
		return false
	}
	selector := detailString(details, "selector")
	if selector == "" {
		selector = argString(outcome.Args, "selector")
	}
	url := detailString(details, "url")
	if url == "" {
		url = argString(outcome.Args, "url")
	}
	key := operation
	switch operation {
	case "open", "observe":
		if url != "" {
			key += ":" + url
		}
	case "act":
		action := detailString(details, "action")
		key += ":" + action + ":" + selector
	case "assert":
		kind := detailString(details, "kind")
		expected := detailString(details, "expected")
		key += ":" + kind + ":" + selector + ":" + expected
	}
	text := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	summary := "browser " + operation
	if selector != "" {
		summary += " " + bound(selector, 80)
	}
	if verdict := detailString(details, "verdict"); verdict != "" {
		summary += " " + verdict
	}
	changed := s.upsert(EvidenceItem{
		ID:         "browser:" + bound(key, 240),
		Status:     StatusKnown,
		Retention:  RetentionExact,
		Provenance: ProvenanceObservation,
		Summary:    bound(summary, MaxEvidenceSummaryBytes),
		Value:      text,
		Digest:     digest(text),
		Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID},
		Seq:        seq,
	})
	if outcome.Result.Verifies {
		if s.addVerificationEvidence(outcome, seq, "browser:"+key, summary, false) {
			changed = true
		}
	}
	return changed
}

// addVerificationEvidence records a successful check as verification evidence.
// It is shared by shell/verify/check and browser_live assertions: a passed
// browser state transition is a real check after the change, and without the
// evidence item ExecutionFromEvidence cannot satisfy the verification
// requirement even though the assertion passed.
func (s *EvidenceState) addVerificationEvidence(outcome agent.ToolOutcome, seq int, idKey, summary string, runtime bool) bool {
	check := ""
	class := ""
	scope := ""
	target := ""
	candidate := ""
	reference := ""
	txID := ""
	command := ""
	tier := ""
	var temporal *agent.TemporalEvidence
	var adversarial *agent.AdversarialEvidence
	var layout *agent.LayoutEvidence
	if outcome.Result.Verification != nil {
		check = string(outcome.Result.Verification.EffectiveCheck())
		class = string(outcome.Result.Verification.Class.EffectiveClass())
		target = outcome.Result.Verification.Target.Key()
		candidate = outcome.Result.Verification.CandidateID
		reference = outcome.Result.Verification.Reference
		txID = outcome.Result.Verification.TransactionID
		command = strings.TrimSpace(outcome.Result.Verification.Command)
		tier = string(outcome.Result.Verification.Tier)
		if temporalEvidence := outcome.Result.Verification.Temporal; temporalEvidence != nil {
			copied := *temporalEvidence
			temporal = &copied
		}
		if adversarialEvidence := outcome.Result.Verification.Adversarial; adversarialEvidence != nil {
			copied := *adversarialEvidence
			adversarial = &copied
		}
		layout = outcome.Result.Verification.Layout.Clone()
		if tier == "" && (temporal != nil || adversarial != nil) {
			tier = string(outcome.Result.Verification.EffectiveTier())
		}
		for _, s := range outcome.Result.Verification.Scopes {
			if s.All {
				scope = "*"
				break
			}
			if scope == "" {
				scope = s.Path
			}
		}
	}
	if txID == "" {
		txID = outcome.Result.TransactionID
	}
	text := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	return s.upsert(EvidenceItem{
		ID:         "verification:" + digest(idKey),
		Status:     StatusKnown,
		Retention:  RetentionExact,
		Provenance: ProvenanceObservation,
		Summary:    bound("verification "+check+" "+scope+": "+summary, MaxEvidenceSummaryBytes),
		Value:      text,
		Digest:     digest(text),
		Source: Source{Tool: outcome.ToolName, CallID: outcome.CallID, Check: check,
			Class: class, Scope: scope, Target: target, CandidateID: candidate, Reference: reference,
			TransactionID: txID, Command: command,
			TaskSpecific: outcome.Result.Verification != nil && outcome.Result.Verification.TaskSpecific,
			Tier:         tier, Temporal: temporal, Adversarial: adversarial, Layout: layout},
		Seq:      seq,
		Executed: true,
		Runtime:  runtime,
	})
}

// addGeneric records an unrecognised tool result conservatively.
func (s *EvidenceState) addGeneric(outcome agent.ToolOutcome, seq int) {
	if modelEchoTool(outcome.ToolName) {
		return
	}
	text := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	retention := RetentionTransient
	if len(text) > 0 && !outcome.Result.Useless {
		retention = RetentionExact
	}
	s.upsert(EvidenceItem{
		ID:         "tool:" + outcome.ToolName + ":" + outcome.CallID,
		Status:     StatusKnown,
		Retention:  retention,
		Provenance: ProvenanceDiagnostic,
		Summary:    bound(outcome.ToolName+": "+firstLine(text), MaxEvidenceSummaryBytes),
		Value:      text,
		Digest:     digest(text),
		Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID},
		Seq:        seq,
	})
}

// upsert replaces an item with the same id, preserving observation order. It
// reports whether the item is new or its observed content changed: replaying the
// same observation is not new evidence.
//
// The digest index outlives trimming: when an old item was evicted only to keep
// the payload bound, observing the identical content again restores the item
// without claiming new evidence. Without this, each re-read after trimming
// reset every progress and conclusion budget and let an investigation loop.
func (s *EvidenceState) upsert(item EvidenceItem) bool {
	if s.ObservedDigests == nil {
		s.ObservedDigests = map[string]string{}
	}
	knownDigest := ""
	if item.Digest != "" {
		knownDigest = s.ObservedDigests[item.ID]
	}
	for i := range s.Items {
		if s.Items[i].ID != item.ID {
			continue
		}
		changed := s.Items[i].Digest != item.Digest ||
			s.Items[i].Status != item.Status ||
			s.Items[i].Complete != item.Complete ||
			s.Items[i].Value != item.Value ||
			!equalCounts(s.Items[i].Counts, item.Counts)
		s.Items[i] = item
		s.rememberDigest(item.ID, item.Digest)
		return changed
	}
	s.Items = append(s.Items, item)
	s.rememberDigest(item.ID, item.Digest)
	if item.Digest != "" && knownDigest == item.Digest {
		return false
	}
	return true
}

// rememberDigest records the last observed content digest for an item id and
// keeps the index bounded so bookkeeping cannot grow the checkpoint.
func (s *EvidenceState) rememberDigest(id, digestValue string) {
	if id == "" || digestValue == "" {
		return
	}
	if s.ObservedDigests == nil {
		s.ObservedDigests = map[string]string{}
	}
	s.ObservedDigests[id] = digestValue
	if len(s.ObservedDigests) <= MaxEvidenceItems*4 {
		return
	}
	keys := make([]string, 0, len(s.ObservedDigests))
	for key := range s.ObservedDigests {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for i := 0; i < len(keys)-MaxEvidenceItems*4; i++ {
		delete(s.ObservedDigests, keys[i])
	}
}

// Bytes returns the retained payload size, for checkpoints and tests.
func (s *EvidenceState) Bytes() int {
	if s == nil {
		return 0
	}
	total := 0
	for _, item := range s.Items {
		total += item.retainedBytes()
	}
	return total
}

// retainedBytes is one item's contribution to the evidence bound. Bounded
// counts are small but they are still retained state, so they are counted.
func (i EvidenceItem) retainedBytes() int {
	total := len(i.ID) + len(i.Summary) + len(i.Value) + len(i.Conflict)
	for _, target := range i.Unresolved {
		total += len(target) + 1
	}
	for key := range i.Counts {
		total += len(key) + 8
	}
	return total
}

// isProofItem reports evidence that carries a verification result or a
// pre-change diagnosis. Proof must outlive ordinary reads/refetches during
// compaction: losing it forced the model to rediscover whether the fix was
// actually demonstrated.
func isProofItem(item EvidenceItem) bool {
	return strings.HasPrefix(item.ID, "diagnosis:") ||
		strings.HasPrefix(item.ID, "verification:")
}

// facetEvidenceToRetain names the newest evidence item that currently
// satisfies each required evidence facet. Losing it during trimming would
// report an established relationship as MISSING after later reads pushed the
// state over its byte bound, forcing the model to reacquire a fact it already
// established. Only one item per facet is protected, so structural queries
// cannot crowd out the source reads that satisfy the repository survey.
func (s *EvidenceState) facetEvidenceToRetain() map[string]bool {
	if s == nil || len(s.Requirements) == 0 {
		return nil
	}
	var out map[string]bool
	for _, requirement := range s.Requirements {
		if !strings.HasPrefix(requirement.Key, "facet:") || requirement.Unresolved != "" {
			continue
		}
		facet := EvidenceFacet(strings.TrimPrefix(requirement.Key, "facet:"))
		best := -1
		for i := range s.Items {
			item := s.Items[i]
			if item.Status == StatusRequired || item.Status == StatusUnknown || item.Status == StatusConflicting {
				continue
			}
			if !itemSatisfiesFacet(item, facet) {
				continue
			}
			if best < 0 ||
				item.Seq > s.Items[best].Seq ||
				(item.Seq == s.Items[best].Seq && item.retainedBytes() < s.Items[best].retainedBytes()) {
				best = i
			}
		}
		if best >= 0 {
			if out == nil {
				out = map[string]bool{}
			}
			out[s.Items[best].ID] = true
		}
	}
	return out
}

// requirementEvidenceToRetain names the items that currently satisfy the
// evidence frontier, so trimming cannot make an established requirement flip
// back to missing. A conclusion is handled separately as immutable; this set
// keeps the newest content/survey, executed command, VCS, and structural facts
// that the requirements already read. Keeping one frontier per kind leaves the
// rest of the byte budget free for ordinary observations.
func (s *EvidenceState) requirementEvidenceToRetain() map[string]bool {
	if s == nil || len(s.Requirements) == 0 {
		return nil
	}
	out := map[string]bool{}
	addNewest := func(match func(EvidenceItem) bool, limit int) {
		chosen := make([]int, 0, limit)
		for i := range s.Items {
			item := s.Items[i]
			if item.Status == StatusRequired || item.Status == StatusUnknown || item.Status == StatusConflicting {
				continue
			}
			if !match(item) {
				continue
			}
			// Keep the newest items by Seq.
			inserted := false
			for j := len(chosen); j > 0; j-- {
				if s.Items[chosen[j-1]].Seq <= item.Seq {
					chosen = append(chosen, 0)
					copy(chosen[j:], chosen[j-1:])
					chosen[j-1] = i
					inserted = true
					break
				}
			}
			if !inserted {
				chosen = append(chosen, i)
			}
			if len(chosen) > limit {
				chosen = chosen[:limit]
			}
		}
		for _, index := range chosen {
			out[s.Items[index].ID] = true
		}
	}
	needsSurvey := false
	for _, requirement := range s.Requirements {
		if requirement.Unresolved != "" {
			continue
		}
		switch requirement.Key {
		case "repository_overview", "repository_survey":
			needsSurvey = true
		case "execution_result":
			addNewest(func(item EvidenceItem) bool { return item.Executed || item.Runtime }, 1)
		case "vcs_observation":
			addNewest(func(item EvidenceItem) bool { return strings.HasPrefix(item.ID, "vcs:") }, 1)
		case "test_inventory", "test_inventory_observed", "test_behavior":
			addNewest(func(item EvidenceItem) bool {
				return strings.HasPrefix(item.ID, "structure:") || strings.HasPrefix(item.ID, "symbols:")
			}, 2)
		}
	}
	if needsSurvey {
		addNewest(func(item EvidenceItem) bool {
			if strings.TrimSpace(item.Value) == "" {
				return false
			}
			return strings.HasPrefix(item.ID, "file:") ||
				strings.HasPrefix(item.ID, "search:grep:") ||
				strings.HasPrefix(item.ID, "symbols:")
		}, 4)
		addNewest(func(item EvidenceItem) bool {
			return strings.HasPrefix(item.ID, "dir:") ||
				(strings.HasPrefix(item.ID, "structure:") && structuralObservationIsFactual(item)) ||
				strings.HasPrefix(item.ID, "graph:") ||
				strings.HasPrefix(item.ID, "refs:")
		}, 2)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// trim bounds the state by item count and payload bytes, dropping low-value
// evidence first.
func (s *EvidenceState) trim() {
	// Content-bearing observations and the frontier that satisfies declared
	// requirements are retained longest. Diagnostics and transient results are
	// evicted first; conclusion records are immutable terminal state and are
	// never sacrificed while another item remains.
	protected := s.facetEvidenceToRetain()
	required := s.requirementEvidenceToRetain()
	isImmutableConclusion := func(id string) bool {
		return strings.HasPrefix(id, "conclusion:")
	}
	priority := func(item EvidenceItem) int {
		if item.Status == StatusConflicting || isProofItem(item) || protected[item.ID] ||
			required[item.ID] || isImmutableConclusion(item.ID) ||
			strings.HasPrefix(item.ID, "target_observed:") ||
			strings.HasPrefix(item.ID, "mutation:") {
			return 0
		}
		switch {
		case item.Retention == RetentionExternal:
			return 1
		case strings.HasPrefix(item.ID, "file:"), strings.HasPrefix(item.ID, "dir:"),
			strings.HasPrefix(item.ID, "search:"), strings.HasPrefix(item.ID, "symbols:"),
			strings.HasPrefix(item.ID, "symbol:"), strings.HasPrefix(item.ID, "structure:"),
			strings.HasPrefix(item.ID, "graph:"), strings.HasPrefix(item.ID, "refs:"):
			return 1
		case item.Retention == RetentionDerived, item.Retention == RetentionStructural:
			return 2
		case item.Retention == RetentionExact:
			return 3
		case item.Retention == RetentionDiagnostic:
			return 4
		default:
			return 5
		}
	}
	// Low-value evidence sorts first so the eviction loop can drop it from the
	// front. Within one priority the oldest observation goes first.
	sort.SliceStable(s.Items, func(i, j int) bool {
		pi, pj := priority(s.Items[i]), priority(s.Items[j])
		if pi != pj {
			return pi > pj
		}
		return s.Items[i].Seq < s.Items[j].Seq
	})
	total := s.Bytes()
	for len(s.Items) > 1 && (len(s.Items) > MaxEvidenceItems || total > MaxEvidenceBytes) {
		drop := -1
		for i := range s.Items {
			if isImmutableConclusion(s.Items[i].ID) {
				continue
			}
			if priority(s.Items[i]) > 0 {
				drop = i
				break
			}
		}
		if drop < 0 {
			for i := range s.Items {
				if !isImmutableConclusion(s.Items[i].ID) {
					drop = i
					break
				}
			}
		}
		if drop < 0 {
			drop = 0
		}
		total -= s.Items[drop].retainedBytes()
		s.Items = append(s.Items[:drop], s.Items[drop+1:]...)
	}
	// The replay guard, observed-digest index, and mutation clock are metadata,
	// not facts. Cap them so a long session cannot grow the checkpoint through
	// bookkeeping alone.
	for len(s.ObservedCalls) > MaxEvidenceItems*4 {
		for key := range s.ObservedCalls {
			delete(s.ObservedCalls, key)
			break
		}
	}
	if len(s.ObservedDigests) > MaxEvidenceItems*4 {
		keys := make([]string, 0, len(s.ObservedDigests))
		for key := range s.ObservedDigests {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for i := 0; i < len(keys)-MaxEvidenceItems*4; i++ {
			delete(s.ObservedDigests, keys[i])
		}
	}
	if len(s.LastMutationSeq) > MaxEvidenceItems {
		type entry struct {
			key string
			seq int
		}
		entries := make([]entry, 0, len(s.LastMutationSeq))
		for key, seq := range s.LastMutationSeq {
			entries = append(entries, entry{key: key, seq: seq})
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].seq < entries[j].seq })
		for _, item := range entries[:len(entries)-MaxEvidenceItems] {
			delete(s.LastMutationSeq, item.key)
		}
	}
	if len(s.CompleteReadSeq) > MaxEvidenceItems {
		type entry struct {
			key string
			seq int
		}
		entries := make([]entry, 0, len(s.CompleteReadSeq))
		for key, seq := range s.CompleteReadSeq {
			entries = append(entries, entry{key: key, seq: seq})
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].seq < entries[j].seq })
		for _, item := range entries[:len(entries)-MaxEvidenceItems] {
			delete(s.CompleteReadSeq, item.key)
		}
	}
	s.trimFailures()
}

// equalCounts reports whether two bounded count maps carry the same facts.
func equalCounts(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if b[key] != value {
			return false
		}
	}
	return true
}

// detailsMap returns a tool result's details as a map.
func detailsMap(details any) map[string]any {
	if details == nil {
		return map[string]any{}
	}
	if values, ok := details.(map[string]any); ok {
		return values
	}
	return map[string]any{}
}

func detailString(details map[string]any, key string) string {
	value, _ := details[key].(string)
	return value
}

func detailInt(details map[string]any, key string) int {
	switch value := details[key].(type) {
	case int:
		return value
	case int64:
		return int(value)
	case uint64:
		return int(value)
	case uint:
		return int(value)
	case float64:
		return int(value)
	default:
		return 0
	}
}

func detailBool(details map[string]any, key string) bool {
	value, _ := details[key].(bool)
	return value
}

func argString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	value, _ := args[key].(string)
	return value
}

// externalEvidence extracts the first knowledge record from a tool result.
func externalEvidence(details map[string]any) *knowledge.Evidence {
	switch value := details["evidence"].(type) {
	case []knowledge.Evidence:
		if len(value) > 0 {
			return &value[0]
		}
	case knowledge.Evidence:
		return &value
	case []any:
		for _, entry := range value {
			if evidence, ok := entry.(knowledge.Evidence); ok {
				return &evidence
			}
		}
	}
	return nil
}

func isMissingFileError(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "no such file") ||
		strings.Contains(lower, "does not exist") ||
		strings.Contains(lower, "cannot find")
}

// classifyPathProvenance decides what a path observation can support.
//
// The path classification is owned by agent.ClassifyPath, so answer claim
// scope and evidence provenance cannot drift apart. Documentation is what the
// project says about itself; a manifest states dependencies; configuration
// declares intended topology; vendored and generated files are not the
// project's own implementation. Only source content can establish behavior.
func classifyPathProvenance(path string) Provenance {
	switch agent.ClassifyPath(path) {
	case agent.PathDocumentation:
		return ProvenanceDocumentation
	case agent.PathManifest:
		return ProvenanceManifest
	case agent.PathConfiguration:
		return ProvenanceConfiguration
	case agent.PathGenerated:
		return ProvenanceGenerated
	default:
		return ProvenanceObservation
	}
}

// isImplementationObservation reports whether an evidence item observed source
// content rather than a declaration about it.
//
// A Compose file, Makefile, dependency manifest, README, directory listing, or
// structural inventory describes intended topology and identity. None of them
// establishes that the implementation executes the described behavior. Only a
// source read or a source-scoped grep carries the content a behavior claim can
// be checked against.
func isImplementationObservation(item EvidenceItem) bool {
	if item.Status == StatusConflicting || item.Status == StatusUnknown || item.Status == StatusRequired {
		return false
	}
	if strings.TrimSpace(item.Value) == "" {
		return false
	}
	if item.Provenance != ProvenanceObservation {
		return false
	}
	switch {
	case strings.HasPrefix(item.ID, "file:"):
		return agent.ClassifyPath(item.Source.Path) == agent.PathSource
	case strings.HasPrefix(item.ID, "search:grep:"):
		if matches, known := item.Counts["matches"]; (known && matches == 0) ||
			searchResultHasNoMatches(item.Value) {
			// No matched source line was captured. The result is a diagnostic
			// notice, not an implementation observation.
			return false
		}
		// The coordinate of a grep is the file it matched, not the scope it
		// searched. A repository-wide grep has an empty or "." scope yet can
		// return source lines; classifying by the scope made that evidence
		// invisible, so a term the model had just verified in source remained
		// "documentation-only" and the answer review demanded another search.
		if source, matched := grepSourceText(item.Value); matched {
			return source != ""
		}
		// A legacy or single-file result without rendered file headers keeps
		// the scope fallback. The scope is only admissible when it names a
		// concrete source file; a directory cannot prove its own contents.
		return agent.ClassifyPath(item.Source.Path) == agent.PathSource
	default:
		return false
	}
}

// grepSourceText returns the portion of a rendered grep result that belongs to
// source files, and whether the result rendered any file coordinate at all.
//
// The producer groups matches under a "path:" header, and a single-file match
// may render as "path:line: text". Both forms are parsed here so the evidence
// model can attribute a match to the file that produced it. Documentation,
// manifest, configuration, and generated sections are excluded: a README hit
// must not corroborate an implementation claim merely because it arrived in
// the same search as a source hit.
func grepSourceText(text string) (source string, matched bool) {
	var out strings.Builder
	inSource := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if inSource {
				out.WriteString(line)
				out.WriteByte('\n')
			}
			continue
		}
		if path := grepGroupHeader(trimmed); path != "" {
			matched = true
			inSource = sourcePathIsImplementation(path)
			if inSource {
				out.WriteString(line)
				out.WriteByte('\n')
			}
			continue
		}
		if path := grepInlineMatchPath(trimmed); path != "" {
			matched = true
			inSource = false
			if sourcePathIsImplementation(path) {
				out.WriteString(line)
				out.WriteByte('\n')
			}
			continue
		}
		// A summary or note ends the last file section.
		inSource = false
	}
	return strings.TrimSpace(out.String()), matched
}

// grepGroupHeader returns the path of a "path:" group header, or "".
func grepGroupHeader(line string) string {
	if !strings.HasSuffix(line, ":") || strings.Contains(line, ": ") {
		return ""
	}
	path := strings.TrimSuffix(line, ":")
	if strings.ContainsAny(path, " \t") {
		return ""
	}
	return path
}

// grepInlineMatchPath returns the path of a "path:line: text" match, or "".
func grepInlineMatchPath(line string) string {
	sep := strings.IndexByte(line, ':')
	if sep <= 0 {
		return ""
	}
	rest := line[sep+1:]
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if digits == 0 || digits >= len(rest) || rest[digits] != ':' {
		return ""
	}
	path := strings.TrimSpace(line[:sep])
	if path == "" || strings.ContainsAny(path, " \t") {
		return ""
	}
	return path
}

func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		text = text[:index]
	}
	return strings.TrimSpace(text)
}

// stripReadLinePrefix removes the "123\t" prefix the read tool puts on every
// line of an observation. The stored evidence value is that display text, so a
// parser of the document's prose must see the line, not its gutter.
func stripReadLinePrefix(line string) string {
	trimmed := strings.TrimLeft(line, " \t")
	digits := 0
	for digits < len(trimmed) && trimmed[digits] >= '0' && trimmed[digits] <= '9' {
		digits++
	}
	if digits == 0 || digits >= len(trimmed) || trimmed[digits] != '\t' {
		return line
	}
	return trimmed[digits+1:]
}

// stripReadLineNumbers applies stripReadLinePrefix to every line.
func stripReadLineNumbers(text string) string {
	if !strings.Contains(text, "\t") {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = stripReadLinePrefix(line)
	}
	return strings.Join(lines, "\n")
}

// firstContentLine returns the first line of a read result without its line
// number prefix, so a summary names what the file is rather than "1\tpackage".
func firstContentLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(stripReadLinePrefix(line))
		if line == "" || strings.HasPrefix(line, "[showing ") {
			continue
		}
		return line
	}
	return ""
}

func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

func bound(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && (text[cut]&0xc0) == 0x80 {
		cut--
	}
	return strings.TrimSpace(text[:cut]) + "…"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func itoa(value int) string { return fmt.Sprintf("%d", value) }

// coordinateMaps accepts the slice shape the symbols tool returns and the
// generic shape a decoded payload may carry.
func coordinateMaps(value any) []map[string]any {
	switch typed := value.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, entry := range typed {
			if item, ok := entry.(map[string]any); ok {
				out = append(out, item)
			}
		}
		return out
	default:
		return nil
	}
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
