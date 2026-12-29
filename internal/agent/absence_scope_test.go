package agent

import (
	"strings"
	"testing"
)

// Scoped prose and quoted docstring wording are not repository-wide absence
// conclusions. The prepare_answer audit must not refuse a plan for saying a
// fallback applies conditionally or that there is no single hardcoded value.
func TestScopedAndQuotedNegativePhrasesAreNotAbsenceClaims(t *testing.T) {
	for _, answer := range []string{
		"When no workspace profile applies, resolveFallbackProfile falls back to the global profile; this branch runs when the workspace has no profile.",
		"The indexed service repository has no single hardcoded fallback profile name.",
		"The docstring states `when the workspace has no profile` and should be read in that scope.",
		"```\nworkspace has no profile\n```",
	} {
		if claims := negativeClaims(answer); len(claims) != 0 {
			t.Fatalf("scoped/quoted negative was audited as an absence claim: %q -> %+v", answer, claims)
		}
	}
	// A genuine unscoped repository-wide absence remains audited.
	if claims := negativeClaims("The repository has no LICENSE file."); len(claims) == 0 {
		t.Fatal("unscoped repository absence was exempted")
	}

	plan := AnswerPlan{Claims: []string{
		"resolveFallbackProfile falls back to the global profile when the workspace has no profile.",
		"The repository has no single hardcoded fallback profile name.",
		"The docstring states `when the workspace has no profile`.",
	}}
	for _, issue := range ReviewAnswerPlan(claimContract(), nil, plan, EvidenceProvenance{}) {
		if issue.Category == "absence" {
			t.Fatalf("prepare_answer refused scoped/qualified claim as absence: %+v", issue)
		}
	}
	if !strings.Contains("no single hardcoded fallback profile name", "no single") {
		t.Fatal("test precondition")
	}
}
