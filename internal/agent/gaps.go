package agent

import (
	"fmt"
	"strings"
)

// GapClass classifies why a run's proof is incomplete. The three classes keep
// a code/check failure apart from a missing runtime proof and both apart from
// an infrastructure bottleneck such as an occupied port.
//
// The classification is derived from structured outcome fields and the durable
// conclusion, never from model prose: a host must be able to tell "the check
// ran and failed" from "the check never ran" without parsing text.
type GapClass string

// Gap classes.
const (
	// GapCodeError is a check or assertion that executed and observed a
	// failure the change must repair.
	GapCodeError GapClass = "code_error"
	// GapMissingProof is an observation or runtime proof that was not
	// established (a skipped or absent assertion, an unverified change).
	GapMissingProof GapClass = "missing_proof"
	// GapEnvironmentBlocked is a precondition the runtime or workspace could
	// not satisfy, such as a port already accepting connections, a missing
	// runner, or an unavailable capability. It is not a defect in the change.
	GapEnvironmentBlocked GapClass = "environment_blocked"
)

// ProofGap is one classified proof gap in the evidence ledger.
type ProofGap struct {
	Class  GapClass `json:"class"`
	Tool   string   `json:"tool,omitempty"`
	Detail string   `json:"detail,omitempty"`
}

// GapSummary is the bounded, countable view of a run's proof gaps.
type GapSummary struct {
	CodeErrors         int        `json:"codeErrors,omitempty"`
	MissingProofs      int        `json:"missingProofs,omitempty"`
	EnvironmentBlocked int        `json:"environmentBlocked,omitempty"`
	Entries            []ProofGap `json:"entries,omitempty"`
}

// maxGapEntries bounds the durable gap list. The counters stay exact; a long
// run cannot turn its checkpoint into a second transcript.
const maxGapEntries = 8

// maxGapDetail bounds one entry's detail text.
const maxGapDetail = 200

// Empty reports whether no gap of any class was recorded.
func (s GapSummary) Empty() bool {
	return s.CodeErrors == 0 && s.MissingProofs == 0 && s.EnvironmentBlocked == 0 && len(s.Entries) == 0
}

// Add records one deduplicated gap. The counters count distinct entries even
// after the durable list reaches its bound.
func (s *GapSummary) Add(gap ProofGap) {
	gap.Detail = boundGapDetail(gap.Detail)
	for _, existing := range s.Entries {
		if existing.Class == gap.Class && existing.Tool == gap.Tool && existing.Detail == gap.Detail {
			return
		}
	}
	if len(s.Entries) >= maxGapEntries {
		// The list is bounded, but a duplicate past the bound still must not
		// inflate the counters. Compare against the dropped detail is not
		// possible, so only count what the bounded list can prove distinct.
		return
	}
	s.Entries = append(s.Entries, gap)
	switch gap.Class {
	case GapCodeError:
		s.CodeErrors++
	case GapMissingProof:
		s.MissingProofs++
	case GapEnvironmentBlocked:
		s.EnvironmentBlocked++
	}
}

// Label renders the three-state counts as one stable line.
func (s GapSummary) Label() string {
	parts := make([]string, 0, 3)
	if s.CodeErrors > 0 {
		parts = append(parts, countNoun(s.CodeErrors, "code/check error", "code/check errors"))
	}
	if s.MissingProofs > 0 {
		parts = append(parts, countNoun(s.MissingProofs, "missing proof", "missing proofs"))
	}
	if s.EnvironmentBlocked > 0 {
		parts = append(parts, countNoun(s.EnvironmentBlocked, "environment bottleneck", "environment bottlenecks"))
	}
	return strings.Join(parts, ", ")
}

func countNoun(n int, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func boundGapDetail(detail string) string {
	detail = strings.Join(strings.Fields(strings.TrimSpace(detail)), " ")
	if len(detail) > maxGapDetail {
		detail = strings.TrimSpace(detail[:maxGapDetail-1]) + "…"
	}
	return detail
}

// GapSummaryOf recomposes a summary from a bounded gap list. It is used when
// the entries come back from a durable pause handoff and only the list is
// stored.
func GapSummaryOf(gaps []ProofGap) GapSummary {
	var summary GapSummary
	for _, gap := range gaps {
		if gap.Class == "" {
			continue
		}
		if len(summary.Entries) >= maxGapEntries {
			break
		}
		exists := false
		for _, existing := range summary.Entries {
			if existing.Class == gap.Class && existing.Tool == gap.Tool && existing.Detail == gap.Detail {
				exists = true
				break
			}
		}
		if exists {
			continue
		}
		summary.Entries = append(summary.Entries, gap)
		switch gap.Class {
		case GapCodeError:
			summary.CodeErrors++
		case GapMissingProof:
			summary.MissingProofs++
		case GapEnvironmentBlocked:
			summary.EnvironmentBlocked++
		}
	}
	return summary
}

// ClassifyGaps derives the run's proof gaps from the observed turns and the
// durable conclusion. It never upgrades an environment block into a code
// failure or a missing proof, so the review surface can state which of the
// three states actually stopped the run.
func ClassifyGaps(turns []Turn, conclusion *RunConclusion) GapSummary {
	var summary GapSummary
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if gap, ok := classifyOutcomeGap(outcome); ok {
				summary.Add(gap)
			}
		}
	}
	if conclusion != nil {
		switch {
		case conclusion.Status == ConclusionBlockedEnvironment ||
			conclusion.Reason == ConclusionEnvironmentBlocked:
			summary.Add(ProofGap{
				Class:  GapEnvironmentBlocked,
				Detail: firstGapText(conclusion.Reason, conclusion.Summary),
			})
		case conclusion.Reason == ConclusionVerificationNotEstablished ||
			conclusion.Reason == ConclusionBaselineNotEstablished ||
			conclusion.Reason == ConclusionDiagnosisNotEstablished:
			summary.Add(ProofGap{
				Class:  GapMissingProof,
				Detail: conclusion.Reason,
			})
		}
	}
	return summary
}

// classifyOutcomeGap maps one tool outcome to a gap class using only
// structured result fields. Refused proposals (except an explicitly
// environment-blocked refusal) and malformed invocations produced no evidence,
// so they are not gaps.
func classifyOutcomeGap(outcome ToolOutcome) (ProofGap, bool) {
	result := outcome.Result
	if result.AnswerRequired || result.CandidateRejected || result.FailureRejected {
		return ProofGap{}, false
	}
	details, _ := result.Details.(map[string]any)
	blocker := strings.ToLower(strings.TrimSpace(detailString(details, "blocker")))
	if outcomeEnvironmentBlocked(outcome) {
		return ProofGap{
			Class:  GapEnvironmentBlocked,
			Tool:   outcome.ToolName,
			Detail: firstGapText(blocker, detailString(details, "detail"), failedCheckLabel(outcome), result.Text),
		}, true
	}
	if result.Refused || result.Rejected() {
		return ProofGap{}, false
	}
	codeError := result.FailureClass == ToolFailureVerification ||
		(outcome.ToolName == "check" && result.FailureClass == ToolFailureExecutionFailed) ||
		(outcome.ToolName == "browser_live" && result.IsError &&
			strings.EqualFold(detailString(details, "verdict"), "FAIL"))
	if codeError {
		return ProofGap{
			Class:  GapCodeError,
			Tool:   outcome.ToolName,
			Detail: firstGapText(failedCheckLabel(outcome), detailString(details, "detail"), result.Text),
		}, true
	}
	return ProofGap{}, false
}

func firstGapText(candidates ...string) string {
	for _, candidate := range candidates {
		if value := strings.TrimSpace(candidate); value != "" {
			return value
		}
	}
	return ""
}

// outcomeEnvironmentBlocked reports whether one tool outcome names a
// structured infrastructure bottleneck. An environment-blocked refusal
// (occupied port, unavailable endpoint) is deliberately a refusal so the same
// plan can be retried after the environment changes; it still names a real
// infrastructure gap. Only structured fields count, never prose.
func outcomeEnvironmentBlocked(outcome ToolOutcome) bool {
	if outcomeInfrastructureBlocked(outcome) {
		return true
	}
	result := outcome.Result
	if result.AnswerRequired || result.CandidateRejected || result.FailureRejected || result.Refused {
		return false
	}
	switch result.FailureClass {
	case ToolFailureEnvironmentUnavailable, ToolFailureCapabilityUnavailable:
		return true
	}
	return false
}

// outcomeInfrastructureBlocked is the narrower pause-cause predicate: only an
// explicit structured infrastructure bottleneck (an occupied port, an
// unavailable endpoint) counts. A missing runner or capability failure keeps
// the existing capability_gap classification, and prose never counts.
func outcomeInfrastructureBlocked(outcome ToolOutcome) bool {
	result := outcome.Result
	if result.AnswerRequired || result.CandidateRejected || result.FailureRejected {
		return false
	}
	details, _ := result.Details.(map[string]any)
	if detailBool(details, "environmentBlocked") {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(detailString(details, "blocker"))) {
	case "port_occupied", "port_unavailable", "endpoint_unavailable", "server_unreachable":
		return true
	}
	return false
}

// AttachGaps classifies the run's gaps once, stores them on the conclusion for
// durable persistence, and returns the summary for a pause handoff. It also
// records the deterministic final evidence pass (HTTP statuses, exit codes,
// structured console errors, and the actual diff summary) so a conclusion
// carries what the run observed instead of only a missing-proof sentence.
func AttachGaps(conclusion *RunConclusion, turns []Turn) GapSummary {
	summary := ClassifyGaps(turns, conclusion)
	if conclusion != nil {
		if !summary.Empty() {
			cloned := summary
			conclusion.Gaps = &cloned
		}
		if final := SummarizeFinalEvidence(turns); !final.Empty() {
			conclusion.FinalEvidence = &final
		}
	}
	return summary
}

// CheckpointFacts is the minimal durable summary of a run's runtime state:
// the files it changed, the verification commands it ran, and the proof gaps
// it left open. It is cut from observed outcomes, never model prose, and is
// bounded so a checkpoint stays a checkpoint.
type CheckpointFacts struct {
	ModifiedFiles        []string   `json:"modifiedFiles,omitempty"`
	VerificationCommands []string   `json:"verificationCommands,omitempty"`
	Gaps                 GapSummary `json:"gaps,omitempty"`
}

// Bounds for one checkpoint snapshot.
const (
	maxCheckpointFiles = 32
	maxCheckpointComm  = 16
)

// SummarizeTurns extracts the minimal checkpoint facts from a run's turns.
func SummarizeTurns(turns []Turn, conclusion *RunConclusion) CheckpointFacts {
	var facts CheckpointFacts
	seenFiles := map[string]struct{}{}
	seenCommands := map[string]struct{}{}
	addFile := func(path string) {
		path = strings.TrimPrefix(strings.TrimSpace(path), "./")
		if path == "" {
			return
		}
		if _, seen := seenFiles[path]; seen || len(facts.ModifiedFiles) >= maxCheckpointFiles {
			return
		}
		seenFiles[path] = struct{}{}
		facts.ModifiedFiles = append(facts.ModifiedFiles, path)
	}
	addCommand := func(command string) {
		command = strings.TrimSpace(command)
		if command == "" {
			return
		}
		if _, seen := seenCommands[command]; seen || len(facts.VerificationCommands) >= maxCheckpointComm {
			return
		}
		seenCommands[command] = struct{}{}
		facts.VerificationCommands = append(facts.VerificationCommands, command)
	}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			result := outcome.Result
			if result.AnswerRequired || result.CandidateRejected || result.FailureRejected {
				continue
			}
			changed := result.Mutates || result.TransactionOutcome == TransactionApplied || len(result.AffectedPaths) > 0
			if changed && !result.Refused {
				for _, path := range result.AffectedPaths {
					addFile(path)
				}
				if path := outcomePath(outcome); path != "" {
					addFile(path)
				}
			}
			if result.Verification != nil {
				addCommand(result.Verification.Command)
			}
			if result.Diagnosis != nil {
				addCommand(result.Diagnosis.Command)
			}
			if result.Verifies || result.Diagnosis != nil {
				if details, ok := result.Details.(map[string]any); ok {
					addCommand(detailString(details, "command"))
				}
			}
		}
	}
	facts.Gaps = ClassifyGaps(turns, conclusion)
	return facts
}
