package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func inferredLinkContract(link string) contract.IntentContract {
	return contract.IntentContract{
		Objective:           "add discord with link: " + link,
		Kind:                contract.ObjectiveMutation,
		BehavioralObjective: true,
		Acceptance: []contract.AcceptanceRequirement{{
			Kind:  contract.AcceptanceContains,
			Value: link,
			Label: "discord",
		}},
		Verification:  []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
		MutationScope: contract.MutationScope{Kind: contract.MutationScopeWorkspace},
	}
}

func inferredLinkTurns(path string) []Turn {
	return []Turn{
		{Results: []ToolOutcome{toolOutcome("edit", Result{
			Text:          "edited " + path,
			Mutates:       true,
			AffectedPaths: []string{path},
		})}},
		{Results: []ToolOutcome{toolOutcome("check", Result{
			Text:     "checks: PASS",
			Executes: true,
			Finished: true,
			Verifies: true,
			Verification: &VerificationEvidence{
				Check: contract.CheckBuild,
				Class: VerificationStatic,
			},
		})}},
		cleanStopWithText("Added the Discord link to the site chrome."),
	}
}

func inferredLinkMutations(path string) MutationProvenance {
	return MutationProvenance{
		Captured: true,
		Source:   "test",
		Changes:  []MutationChange{{Path: path, Status: "M"}},
	}
}

// An inferred acceptance contract is satisfied only when the exact link the
// user supplied is present in the changed source. A passing build alone does
// not prove the requested artifact was added.
func TestCompletionRequiresInferredLinkInChangedSource(t *testing.T) {
	const link = "https://discord.gg/7T9tG2RF9"
	const path = "SiteChrome.tsx"
	root := t.TempDir()
	file := filepath.Join(root, path)
	if err := os.WriteFile(file, []byte(`<a href="https://github.com/PizenLabs/ohgo">GitHub</a>`), 0o644); err != nil {
		t.Fatal(err)
	}

	missing := EvaluateTaskCompletion(CompletionInput{
		Turns:     inferredLinkTurns(path),
		Contract:  inferredLinkContract(link),
		Root:      root,
		Mutations: inferredLinkMutations(path),
	})
	if missing.Complete() {
		t.Fatalf("completion = %s, want review when the link is absent from the changed file", missing.State)
	}
	if !strings.Contains(missing.Reason, "does not contain the requested discord") ||
		!strings.Contains(missing.Reason, link) {
		t.Fatalf("reason = %q, want the missing link named", missing.Reason)
	}
	if missing.Proof.BehaviorVerified || missing.Proof.Tier == ProofBehaviorVerified {
		t.Fatalf("proof = %+v, want the behavioral proof downgraded while the artifact is missing", missing.Proof)
	}

	added := `<a href="https://github.com/PizenLabs/ohgo">GitHub</a>` + "\n" +
		`<a href="` + link + `">Discord</a>`
	if err := os.WriteFile(file, []byte(added), 0o644); err != nil {
		t.Fatal(err)
	}
	complete := EvaluateTaskCompletion(CompletionInput{
		Turns:     inferredLinkTurns(path),
		Contract:  inferredLinkContract(link),
		Root:      root,
		Mutations: inferredLinkMutations(path),
	})
	if !complete.Complete() {
		t.Fatalf("completion = %s (%s), want complete when the changed file contains the link", complete.State, complete.Reason)
	}
}

// A value split across the streaming read boundary is still found, and a
// file that only contains a prefix is not falsely accepted.
func TestFileContainsValueAcrossChunkBoundary(t *testing.T) {
	dir := t.TempDir()
	const needle = "https://discord.gg/7T9tG2RF9"
	path := filepath.Join(dir, "large.tsx")
	prefix := strings.Repeat("a", acceptanceReadChunk-len(needle)/2)
	if err := os.WriteFile(path, []byte(prefix+needle+strings.Repeat("z", 128)), 0o644); err != nil {
		t.Fatal(err)
	}
	if !fileContainsValue(path, needle) {
		t.Fatal("a link spanning the read-chunk boundary was reported absent")
	}
	if fileContainsValue(path, "https://discord.gg/7T9tG2RF9?missing") {
		t.Fatal("a longer value was accepted from a shorter match")
	}
}

// A missing workspace root or unattributed path cannot be replaced by a tool
// payload: a diff can report a value that was later reverted or written
// elsewhere. The requirement stays unsatisfied with an unreadable reason.
func TestAssessAcceptanceDoesNotTreatPayloadAsDiskEvidence(t *testing.T) {
	const link = "https://discord.gg/7T9tG2RF9"
	requirement := []contract.AcceptanceRequirement{{Kind: contract.AcceptanceContains, Value: link, Label: "discord"}}
	if got := AssessAcceptance(requirement, "", nil); got.Satisfied {
		t.Fatal("a tool payload without a workspace root satisfied acceptance")
	}
	root := t.TempDir()
	if got := AssessAcceptance(requirement, root, nil); got.Satisfied {
		t.Fatal("an unattributed mutation path satisfied acceptance")
	}
	if got := AssessAcceptance(requirement, "", nil); !strings.Contains(got.Detail, "could not be inspected") {
		t.Fatalf("detail = %q, want an explicit unreadable reason", got.Detail)
	}
}

// Equivalent source spellings satisfy the supplied link: trailing-slash
// normalization, HTML/JSX entity escaping, JS slash escaping, percent encoding,
// and adjacent string concatenation. The artifact is the same value; a literal
// byte mismatch is not a failed implementation.
func TestAcceptanceMatchesEquivalentLinkSpellings(t *testing.T) {
	const link = "https://discord.gg/7T9tG2RF9?utm=a&b=1"
	cases := []struct {
		name    string
		content string
	}{
		{"trailing slash", `<a href="https://discord.gg/7T9tG2RF9/?utm=a&b=1">Discord</a>`},
		{"html entity", `<a href="https://discord.gg/7T9tG2RF9?utm=a&amp;b=1">Discord</a>`},
		{"numeric entity", `<a href="https://discord.gg/7T9tG2RF9?utm=a&#38;b=1">Discord</a>`},
		{"js slash escape", `const url = "https:\/\/discord.gg\/7T9tG2RF9?utm=a&b=1"`},
		{"adjacent concatenation", "const url = \"https://discord.gg/\" +\n  \"7T9tG2RF9?utm=a&b=1\""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "SiteChrome.tsx")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			requirement := []contract.AcceptanceRequirement{{Kind: contract.AcceptanceContains, Value: link, Label: "discord"}}
			if got := AssessAcceptance(requirement, root, []string{"SiteChrome.tsx"}); !got.Satisfied {
				t.Fatalf("acceptance = %+v, want equivalent spelling accepted for %s", got, tc.name)
			}
		})
	}
}

// A percent-encoded non-ASCII link matches its encoded source spelling.
func TestAcceptanceMatchesPercentEncodedLink(t *testing.T) {
	const raw = "https://example.com/café"
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "page.tsx"), []byte(`<a href="https://example.com/caf%C3%A9">Cafe</a>`), 0o644); err != nil {
		t.Fatal(err)
	}
	requirement := []contract.AcceptanceRequirement{{Kind: contract.AcceptanceContains, Value: raw, Label: "cafe"}}
	if got := AssessAcceptance(requirement, root, []string{"page.tsx"}); !got.Satisfied {
		t.Fatalf("acceptance = %+v, want percent-encoded spelling accepted", got)
	}
}
