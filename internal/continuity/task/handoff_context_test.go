package task

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// A handoff carries handoff-safe source progress and artifact references to
// the target role while keeping the source role's private plan/strategy out of
// the target briefing.
func TestHandoffCarriesProgressAndArtifactReferencesWithoutPrivateContext(t *testing.T) {
	role := workspace.Fuzz
	controller := planTestController(t, &role)
	if _, err := controller.Begin(contract.IntentContract{Objective: "verify the checkout failure", Kind: contract.ObjectiveMutation}, nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := controller.UpdateRoleContext(workspace.Fuzz, RoleContextUpdate{
		Strategy:  "private-strategy-marker",
		Progress:  []string{"reproduction recorded on checkout"},
		Artifacts: []string{"artifact:repro"},
	}); err != nil {
		t.Fatalf("UpdateRoleContext: %v", err)
	}
	handoff, err := controller.ProposeHandoff(HandoffInput{
		To: workspace.Build, Reason: "root cause found", ReasonCode: HandoffReasonRootCauseFound,
	})
	if err != nil {
		t.Fatalf("ProposeHandoff: %v", err)
	}
	if len(handoff.SourceNotes) == 0 || !strings.Contains(strings.Join(handoff.SourceNotes, " "), "reproduction recorded") {
		t.Fatalf("handoff source notes = %v, want progress summary", handoff.SourceNotes)
	}
	if strings.Contains(strings.Join(handoff.SourceNotes, " "), "private-strategy-marker") {
		t.Fatalf("handoff source notes leaked private strategy: %v", handoff.SourceNotes)
	}
	if len(handoff.Artifacts) == 0 || !strings.Contains(strings.Join(handoff.Artifacts, " "), "artifact:repro") {
		t.Fatalf("handoff artifacts = %v, want artifact reference", handoff.Artifacts)
	}
	current, _ := controller.Current()
	brief := strings.Join(ContextFor(current, workspace.Build, ""), "\n")
	if !strings.Contains(brief, "reproduction recorded") || !strings.Contains(brief, "artifact:repro") {
		t.Fatalf("target briefing lost handoff progress/artifact reference:\n%s", brief)
	}
	if strings.Contains(brief, "private-strategy-marker") {
		t.Fatalf("target briefing leaked private strategy:\n%s", brief)
	}
}
