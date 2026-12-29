package agent

import (
	"testing"
)

// A stale external index coordinate is a hint to verify, not observed line
// evidence. The citation audit must require the live read the hint names.
func TestStaleExternalCoordinatesDoNotSatisfyCitation(t *testing.T) {
	const sentence = "The DefaultProvider field is defined at (internal/config/config.go:261)."
	stale := []Turn{{Results: []ToolOutcome{{
		CallID:   "gry-1",
		ToolName: "mcp_read",
		Result: Result{
			Text: "| {\"file\":\"internal/config/config.go\",\"lines\":[261,261]}",
			Details: map[string]any{
				"trust":             "untrusted",
				"stale_coordinates": true,
				"stale_coordinate_hint": "index line numbers are candidates; verify with a live read or grep before citing: " +
					"internal/config/config.go:261",
			},
		},
	}}}}
	if issue := citationClaimIssue(sentence, stale); issue == nil || issue.Category != "citation" {
		t.Fatalf("stale external coordinate satisfied citation: %+v", issue)
	}
	live := append(append([]Turn(nil), stale...), Turn{Results: []ToolOutcome{
		claimRead("internal/config/config.go", "261\t// DefaultProvider field.\n", 900),
	}})
	if issue := citationClaimIssue(sentence, live); issue != nil {
		t.Fatalf("live read did not satisfy citation: %+v", issue)
	}
}
