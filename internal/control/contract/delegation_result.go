package contract

import (
	"encoding/json"
	"strings"
)

// Environment variables exchanged between a parent shell tool and a delegated
// ohgo child process. The parent marks the child as delegated and supplies a
// result path; the child writes one structured verdict there before exiting.
// A shell wrapper around the child cannot hide the child's own outcome because
// the verdict travels through this channel instead of the wrapper's exit code.
const (
	// DelegationEnv marks a process launched as delegated engineering work.
	DelegationEnv = "OHGO_DELEGATED"
	// DelegationResultEnv names the file where the child writes its structured
	// completion verdict. The parent creates a per-call temporary path.
	DelegationResultEnv = "OHGO_RESULT_FILE"
	// DelegationModelEnv carries the parent's resolved model to a delegated
	// child. The child inherits the model that actually ran the parent unless
	// it names a different --model on its own command line, so a delegated
	// child cannot fail by falling back to a different configured role model.
	DelegationModelEnv = "OHGO_DELEGATED_MODEL"
)

// DelegatedResult is the structured completion channel a delegated child
// writes for its parent. It carries the child's evidence-based verdict, the
// provider failure classification when one stopped the run, and the child's
// observed mutation/verification facts. It is additive to stdout: the parent
// reads it from the tool's details, never by parsing model prose.
type DelegatedResult struct {
	// Schema versions the record. Current value is 1.
	Schema int `json:"schema"`
	// State is the child's terminal verdict (COMPLETED, NEEDS_REVIEW, PAUSED,
	// FAILED, CANCELLED).
	State string `json:"state"`
	// Reason explains a non-success verdict.
	Reason string `json:"reason,omitempty"`
	// OK reports a successful completion verdict.
	OK bool `json:"ok"`
	// ProviderFailure reports that the child stopped because its model
	// provider was unavailable, rather than because of the task.
	ProviderFailure bool `json:"providerFailure,omitempty"`
	// ProviderFailureReason is the classified provider failure.
	ProviderFailureReason string `json:"providerFailureReason,omitempty"`
	// Mutated reports that the child observed a repository change.
	Mutated bool `json:"mutated,omitempty"`
	// Verified reports that the child observed a successful verification after
	// its last change.
	Verified bool `json:"verified,omitempty"`
	// VerificationChecks and VerificationClasses carry the check kinds
	// (test/build/vet/any) and observation classes (TEST/STATIC/BEHAVIORAL/...)
	// the child's successful post-change checks proved, so the parent can
	// publish an accurate result without re-running the child's verification.
	VerificationChecks  []string `json:"verificationChecks,omitempty"`
	VerificationClasses []string `json:"verificationClasses,omitempty"`
	// Turns and ToolCalls measure the child trajectory.
	Turns     int `json:"turns,omitempty"`
	ToolCalls int `json:"toolCalls,omitempty"`
}

// DelegatedResultSchema is the current schema version.
const DelegatedResultSchema = 1

// DelegatedResultFromDetails extracts the structured child verdict from a
// tool result's Details payload. It accepts the typed value stored by the bash
// tool and the decoded map form used after serialization.
func DelegatedResultFromDetails(details any) (DelegatedResult, bool) {
	container, ok := details.(map[string]any)
	if !ok {
		return DelegatedResult{}, false
	}
	raw, ok := container["delegated_result"]
	if !ok || raw == nil {
		return DelegatedResult{}, false
	}
	var result DelegatedResult
	switch value := raw.(type) {
	case DelegatedResult:
		result = value
	case *DelegatedResult:
		if value == nil {
			return DelegatedResult{}, false
		}
		result = *value
	case map[string]any:
		data, err := json.Marshal(value)
		if err != nil {
			return DelegatedResult{}, false
		}
		if err := json.Unmarshal(data, &result); err != nil {
			return DelegatedResult{}, false
		}
	default:
		return DelegatedResult{}, false
	}
	if result.Schema != DelegatedResultSchema || strings.TrimSpace(result.State) == "" {
		return DelegatedResult{}, false
	}
	return result, true
}

// ProviderFailureReason recognizes provider availability/transport failures in
// text produced by a delegated process. It is a bounded classifier over the
// stable failure vocabulary, not a general error-message parser. Structured
// child results carry the same reason directly; the text form exists because a
// shell wrapper can still echo a child's stderr when no result file was read.
func ProviderFailureReason(text string) string {
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "rate_limit_error"), strings.Contains(lower, "rate limit exceeded"),
		strings.Contains(lower, "provider returned http 429"):
		return "provider rate limited"
	case strings.Contains(lower, "provider returned http 410"), strings.Contains(lower, "modeldeprecated"):
		return "provider model unavailable"
	case strings.Contains(lower, "provider_request_failed"):
		return "provider request failed"
	case strings.Contains(lower, "provider_stream_failed"):
		return "provider stream failed"
	case strings.Contains(lower, "provider_stalled"):
		return "provider stalled"
	}
	return ""
}
