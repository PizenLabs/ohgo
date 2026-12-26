package cognition

import (
	"fmt"
	"sort"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// CompactionStateBounds bound the durable-state projection a compaction
// reconstructs from. They are deliberately larger than the per-turn runtime
// state block: after compaction this projection is the primary brief, so it
// must carry the objective, constraints, verified facts, changes, verification,
// and the next action without turning into a second transcript.
const (
	// CompactionBlockBytes bounds the reconstructed durable-state blocks.
	CompactionBlockBytes = 12 * 1024
	// CompactionEvidenceItems bounds evidence lines in the reconstruction.
	CompactionEvidenceItems = 64
	// CompactionFailureItems bounds failed-strategy lines in the reconstruction.
	// A failed strategy needs one compact line so the model cannot retry a
	// rejected direction after compaction; it never needs the tool payload.
	CompactionFailureItems = 16
)

// CompactionProjection builds the authoritative Tier-0/1 context a state-first
// compaction reconstructs from.
//
// It is deterministic: the same shape, evidence, completion state, durable
// blocks, and next action always produce the same projection. It never
// contains assistant prose or a model summary, so compaction cannot upgrade a
// hypothesis into a fact or change authority/completion.
//
// blocks is the control/continuity plane's durable orientation block list (the
// same blocks the task checkpoint renders). When nil, the projection renders a
// bounded brief from shape and evidence. completionState is the authoritative
// objective state (PROVEN, NEEDS_REVIEW, IN_PROGRESS, …) and is preserved
// verbatim.
func CompactionProjection(shape TaskShape, evidence *EvidenceState, completionState, nextAction string, blocks []string) agent.ContextProjection {
	authority := compactionAuthority(shape)
	conclusionBlock := compactionConclusionBlock(evidence)
	if len(blocks) == 0 {
		blocks = compactionBlocks(shape, evidence, nextAction)
	} else {
		blocks = append([]string(nil), blocks...)
		if conclusionBlock != "" {
			blocks = append([]string{conclusionBlock}, blocks...)
		}
		if evidenceBlock := compactionEvidenceBlock(evidence); evidenceBlock != "" {
			blocks = append(blocks, evidenceBlock)
		}
	}
	if failureBlock := compactionFailureBlock(evidence); failureBlock != "" {
		blocks = append(blocks, failureBlock)
	}
	return agent.ContextProjection{
		Authority:  authority,
		Objective:  shape.Objective,
		Completion: completionState,
		Blocks:     blocks,
		Counts:     CompactionCounts(shape, evidence),
	}
}

// TaskCompactionProjection builds and validates the authoritative projection
// for a manual or automatic compaction from durable task state.
//
// It centralises the fallback intent, authority normalization, and baseline
// validation shared by the full-screen and plain-REPL hosts, so a manual
// /compact reconstructs from the same durable task state instead of silently
// degrading to a model summary. It returns false when no durable blocks exist
// or the candidate cannot preserve authority, objective, and completion.
func TaskCompactionProjection(
	intent contract.IntentContract,
	objective, objectiveState, authority string,
	blocks []string,
	evidence *EvidenceState,
) (agent.ContextProjection, bool) {
	if len(blocks) == 0 {
		return agent.ContextProjection{}, false
	}
	if strings.TrimSpace(intent.Objective) == "" {
		intent = contract.IntentContract{
			Objective: objective,
			Kind:      contract.ObjectiveInformational,
		}
	}
	if strings.TrimSpace(authority) == "" {
		authority = "ask"
	}
	shape := BuildShape(intent, ShapeParams{
		Authority: strings.ToLower(strings.TrimSpace(authority)),
		Intent:    "compact",
	})
	projection := CompactionProjection(shape, evidence, objectiveState, "", blocks)
	if projection.Objective == "" {
		projection.Objective = objective
	}
	if err := projection.Validate(); err != nil {
		return agent.ContextProjection{}, false
	}
	// The control plane validates the candidate against a baseline built from
	// the same authoritative fields. A projection that changed authority,
	// objective, or completion is refused and the caller falls back.
	baseline := CompactionProjection(shape, nil, objectiveState, "", blocks)
	if err := ValidateCompactionProjection(projection, baseline); err != nil {
		return agent.ContextProjection{}, false
	}
	return projection, true
}

// compactionAuthority renders the live authority as a fact.
func compactionAuthority(shape TaskShape) string {
	parts := []string{shape.Authority.Workspace}
	if shape.Authority.Workspace == "" {
		parts = []string{"unresolved"}
	}
	if shape.Authority.ReadOnly {
		parts = append(parts, "read-only")
	}
	if shape.Authority.MutationAllowed {
		parts = append(parts, "mutation permitted")
	} else {
		parts = append(parts, "mutation forbidden")
	}
	if shape.Authority.ExecutionAllowed {
		parts = append(parts, "execution permitted")
	} else {
		parts = append(parts, "execution forbidden")
	}
	return strings.Join(parts, " · ")
}

// compactionBlocks renders the durable brief from shape and evidence.
func compactionBlocks(shape TaskShape, evidence *EvidenceState, nextAction string) []string {
	var blocks []string
	var contract strings.Builder
	fmt.Fprintf(&contract, "Task shape: %s", shape.Summary())
	if len(shape.Constraints) > 0 {
		fmt.Fprintf(&contract, "\nConstraints: %s", strings.Join(shape.Constraints, "; "))
	}
	if len(shape.NamedEntities) > 0 {
		fmt.Fprintf(&contract, "\nNamed entities: %s", strings.Join(shape.NamedEntities, ", "))
	}
	if len(shape.RepositoryFacts.DirtyPaths) > 0 {
		fmt.Fprintf(&contract, "\nWorking tree at turn start (pre-existing, not this run's edits): %s",
			bound(strings.Join(shape.RepositoryFacts.DirtyPaths, ", "), 360))
	}
	if shape.RequestedAction != "" {
		fmt.Fprintf(&contract, "\nRequested action: %s", shape.RequestedAction)
	}
	if directive := delegationDirective(shape, evidence); directive != "" {
		fmt.Fprintf(&contract, "\n%s", directive)
	}
	if len(shape.Ambiguities) > 0 {
		fmt.Fprintf(&contract, "\nUnresolved: %s", strings.Join(shape.Ambiguities, "; "))
	}
	if clarification, ok := MaterialAmbiguityClarification(shape); ok {
		fmt.Fprintf(&contract, "\n%s", clarification)
	}
	if len(shape.Verification) > 0 {
		fmt.Fprintf(&contract, "\nVerification required: %s", verificationSummary(shape.Verification))
	}
	if len(shape.Completion) > 0 {
		var conditions []string
		for _, condition := range shape.Completion {
			conditions = append(conditions, condition.Description)
		}
		fmt.Fprintf(&contract, "\nCompletion conditions: %s", strings.Join(conditions, "; "))
	}
	if contract.Len() > 0 {
		blocks = append(blocks, bound(contract.String(), 2400))
	}
	if block := compactionConclusionBlock(evidence); block != "" {
		blocks = append(blocks, block)
	}

	if block := compactionEvidenceBlock(evidence); block != "" {
		blocks = append(blocks, block)
	}

	if strings.TrimSpace(nextAction) != "" {
		blocks = append(blocks, "Next action: "+bound(nextAction, 600))
	}
	if len(blocks) == 0 {
		// A projection with no durable content would validate but reconstruct
		// nothing. The objective and authority headers are always present, so
		// this only guards a caller that passed an empty shape.
		blocks = append(blocks, "Task state: no durable records are available beyond the objective and authority.")
	}
	return blocks
}

// compactionEvidenceBlock renders accepted runtime observations as compact
// evidence references. It is included even when the task checkpoint supplies
// its own orientation blocks: the checkpoint carries task-linked references,
// while the evidence state carries the observations the turn actually
// accepted and must not replay as raw tool payloads.
func compactionEvidenceBlock(evidence *EvidenceState) string {
	if evidence == nil {
		return ""
	}
	// Proof (verifications and pre-change diagnoses) is projected first and
	// newest-first, so the byte/item bound can never drop the evidence that
	// demonstrated the fix behind later file reads or external refetches.
	proof := make([]EvidenceItem, 0)
	rest := make([]EvidenceItem, 0, len(evidence.Items))
	for _, item := range evidence.Items {
		if isProofItem(item) {
			proof = append(proof, item)
		} else {
			rest = append(rest, item)
		}
	}
	sort.SliceStable(proof, func(i, j int) bool { return proof[i].Seq > proof[j].Seq })
	sort.SliceStable(rest, func(i, j int) bool { return rest[i].Seq < rest[j].Seq })
	items := append(proof, rest...)
	var facts strings.Builder
	shown := 0
	for _, item := range items {
		if item.Status == StatusUnknown {
			continue
		}
		if shown >= CompactionEvidenceItems {
			facts.WriteString("\n…[evidence bounded]")
			break
		}
		if shown == 0 {
			facts.WriteString("Evidence (status, provenance, summary):")
		}
		fmt.Fprintf(&facts, "\n- %s [%s/%s] %s",
			bound(item.ID, 120), item.Status, compactionProvenance(item), bound(item.Summary, 360))
		shown++
	}
	if facts.Len() == 0 {
		return ""
	}
	return bound(facts.String(), CompactionBlockBytes)
}

// compactionFailureBlock renders the unresolved failed strategies as compact
// references. Failure memory is in-memory control state: without projecting it
// here, compaction drops every rejected direction and the reconstructed model
// can retry the exact call the runtime is about to refuse.
func compactionFailureBlock(evidence *EvidenceState) string {
	if evidence == nil {
		return ""
	}
	state := evidence.FailureState()
	if len(state.Records) == 0 {
		return ""
	}
	records := append([]FailureRecord(nil), state.Records...)
	sort.SliceStable(records, func(i, j int) bool {
		if records[i].Seq != records[j].Seq {
			return records[i].Seq < records[j].Seq
		}
		return records[i].Signature < records[j].Signature
	})
	var b strings.Builder
	shown := 0
	for _, record := range records {
		if shown >= CompactionFailureItems {
			b.WriteString("\n…[failed strategies bounded]")
			break
		}
		if shown == 0 {
			b.WriteString("Failed strategies (do not repeat; an identical call is refused):")
		}
		class := string(record.Class)
		if class == "" {
			class = "unclassified"
		}
		target := strings.TrimSpace(record.Target)
		if target == "" {
			target = strings.TrimSpace(record.Tool)
		}
		fmt.Fprintf(&b, "\n- %s -> %s [%s] attempts=%d refusals=%d",
			bound(strings.TrimSpace(record.Tool), 80),
			bound(target, 160),
			class,
			record.Failures,
			record.Refusals)
		if summary := strings.TrimSpace(record.Summary); summary != "" {
			fmt.Fprintf(&b, " %s", bound(firstLine(summary), 200))
		}
		shown++
	}
	if shown == 0 {
		return ""
	}
	return bound(b.String(), CompactionBlockBytes)
}

// compactionConclusionBlock renders the immutable terminal record as its own
// block. The evidence list is bounded and can shed older entries; the verdict,
// its scope, and the stated uncertainty must survive compaction intact so the
// reconstructed model cannot reverse a settled SAFE/BUG/UNRESOLVED outcome or
// narrow the investigation to the last few files.
func compactionConclusionBlock(evidence *EvidenceState) string {
	item, ok := evidence.RecordedConclusion()
	if !ok {
		return ""
	}
	pathSet := map[string]bool{}
	addPath := func(path string) {
		path = strings.TrimSpace(path)
		if path != "" && !strings.Contains(path, "\n") && len(pathSet) < 24 {
			pathSet[path] = true
		}
	}
	for _, observed := range evidence.Items {
		if observed.Status == StatusRequired || observed.Status == StatusUnknown {
			continue
		}
		if path := strings.TrimSpace(observed.Source.Path); path != "" {
			addPath(path)
			continue
		}
		if path := strings.TrimPrefix(observed.ID, "file:"); path != observed.ID {
			addPath(path)
		}
	}
	for id := range evidence.ObservedDigests {
		if path := strings.TrimPrefix(id, "file:"); path != id {
			addPath(path)
		}
	}
	pathList := make([]string, 0, len(pathSet))
	for path := range pathSet {
		pathList = append(pathList, path)
	}
	sort.Strings(pathList)
	var checks []string
	seenChecks := map[string]bool{}
	for _, observed := range evidence.Items {
		if !isVerificationEvidenceItem(observed) {
			continue
		}
		line := strings.TrimSpace(observed.Summary)
		if line == "" || seenChecks[line] {
			continue
		}
		seenChecks[line] = true
		checks = append(checks, line)
		if len(checks) >= 6 {
			break
		}
	}
	var b strings.Builder
	b.WriteString("Recorded investigation conclusion (authoritative; do not reverse without new evidence):\n")
	b.WriteString(bound(strings.TrimSpace(item.Value), 2400))
	if len(pathList) > 0 {
		b.WriteString("\nObserved paths: ")
		b.WriteString(bound(strings.Join(pathList, ", "), 600))
	}
	if len(checks) > 0 {
		b.WriteString("\nChecks recorded: ")
		b.WriteString(bound(strings.Join(checks, "; "), 600))
	}
	return b.String()
}

// compactionProvenance names what one observation observes.
func compactionProvenance(item EvidenceItem) string {
	if item.Source.Check != "" || strings.HasPrefix(item.ID, "verification:") {
		return "verification"
	}
	if item.Provenance != "" {
		return string(item.Provenance)
	}
	return "observation"
}

// CompactionCounts reports what a projection preserves, from runtime state.
func CompactionCounts(shape TaskShape, evidence *EvidenceState) agent.PreservationCounts {
	counts := agent.PreservationCounts{
		Constraints: len(shape.Constraints),
		Completion:  len(shape.Completion),
	}
	if evidence != nil {
		for _, item := range evidence.Items {
			if item.Status == StatusUnknown {
				continue
			}
			counts.Evidence++
			if strings.HasPrefix(item.ID, "mutation:") {
				counts.Changes++
			}
			if item.Source.Check != "" || strings.HasPrefix(item.ID, "verification:") {
				counts.Verifications++
			}
		}
		counts.Failures = len(evidence.FailureState().Records)
	}
	return counts
}

// ValidateCompactionProjection rejects a candidate that does not preserve the
// authoritative fields of the baseline. It is the control-plane trust boundary
// for compaction: a projection may add bounded evidence detail, but it may
// never change authority, objective, or completion.
func ValidateCompactionProjection(candidate, baseline agent.ContextProjection) error {
	if err := candidate.Validate(); err != nil {
		return err
	}
	if candidate.Authority != baseline.Authority {
		return fmt.Errorf("cognition: compaction changed authority from %q to %q", baseline.Authority, candidate.Authority)
	}
	if candidate.Objective != baseline.Objective {
		return fmt.Errorf("cognition: compaction changed the objective")
	}
	if candidate.Completion != baseline.Completion {
		return fmt.Errorf("cognition: compaction changed completion state from %q to %q", baseline.Completion, candidate.Completion)
	}
	return nil
}
