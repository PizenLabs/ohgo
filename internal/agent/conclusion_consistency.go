package agent

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// declaredVerdictPattern matches an explicit verdict statement in prose, such
// as "verdict: BUG", "**Verdict:** SAFE", or "Investigation report — verdict:
// BUG". A bare mention of a verdict name elsewhere ("a SAFE path exists") is
// not a declaration and is left to the ordinary grounding audit.
var declaredVerdictPattern = regexp.MustCompile(
	`(?i)\b(?:verdict|conclusion|assessment|outcome)\b\s*(?:[:=\-—–]|is\b)?\s*[*_{\x60"']*\s*(ANSWERED|PARTIAL|UNRESOLVED|SAFE|BUG)\b`)

// AssessConclusionConsistency refuses an explicit verdict declaration that
// contradicts the recorded terminal conclusion. The conclusion is durable
// control state; after compaction the model sees a reconstructed brief, and a
// draft must not silently reverse a settled outcome into its opposite. This is
// a consistency check, not a semantic judgement of the finding: a genuinely
// new verdict requires a new conclude record with new evidence.
func AssessConclusionConsistency(recorded contract.ConclusionVerdict, text string) []contract.GroundingIssue {
	recorded = contract.ConclusionVerdict(strings.ToUpper(strings.TrimSpace(string(recorded))))
	if recorded == "" || strings.TrimSpace(text) == "" {
		return nil
	}
	var issues []contract.GroundingIssue
	seen := map[contract.ConclusionVerdict]bool{}
	for _, match := range declaredVerdictPattern.FindAllStringSubmatch(text, -1) {
		if len(match) < 2 {
			continue
		}
		declared := contract.ConclusionVerdict(strings.ToUpper(match[1]))
		if declared == recorded || seen[declared] {
			continue
		}
		seen[declared] = true
		issues = append(issues, contract.GroundingIssue{
			Code:        "verdict_reversed",
			Detail:      fmt.Sprintf("the text declares verdict %s, but the recorded terminal conclusion is %s; a recorded verdict cannot be reversed without new evidence", declared, recorded),
			Category:    "evidence",
			Requirement: "stay consistent with the recorded terminal conclusion",
			Action: fmt.Sprintf(
				"state the recorded %s verdict and its scope, or record a new terminal conclusion with new evidence before asserting %s",
				recorded, declared),
		})
	}
	return issues
}
