package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func TestConcludeRecordsAVerdictAndEvidence(t *testing.T) {
	tool := NewConcludeTool()
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"verdict":     "safe",
		"status":      "FINAL",
		"evidence":    "POST /checkout -> checkout.Place -> stock.Reserve before storage.Save; reserve returns ErrInsufficientStock for a missing variant",
		"uncertainty": "no integration test covers a deleted variant",
	})
	if result.IsError {
		t.Fatalf("conclude failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "conclusion: SAFE") {
		t.Fatalf("text = %q, want the normalized verdict", result.Text)
	}
	details, ok := result.Details.(map[string]any)
	if !ok || details["verdict"] != "SAFE" || details["evidence"] == "" || details["uncertainty"] == "" {
		t.Fatalf("details = %+v", result.Details)
	}
}

func TestConcludeRejectsADefectVerdictForAGeneralAnswer(t *testing.T) {
	result := NewConcludeTool().Execute(agent.Context{
		Ctx:            context.Background(),
		ConclusionMode: contract.ConclusionAnswer,
	}, map[string]any{
		"verdict":  "SAFE",
		"status":   "FINAL",
		"evidence": "the project is a Next.js blog",
	})
	if !result.IsError {
		t.Fatal("a general answer was recorded as a safety verdict")
	}
	if !strings.Contains(result.Text, "ANSWERED") || !strings.Contains(result.Text, "defect investigation") {
		t.Fatalf("error = %q, want the required vocabulary and the defect boundary", result.Text)
	}
}

func TestConcludeRecordsAnAnswerOutcome(t *testing.T) {
	result := NewConcludeTool().Execute(agent.Context{
		Ctx:            context.Background(),
		ConclusionMode: contract.ConclusionAnswer,
	}, map[string]any{
		"verdict":     "ANSWERED",
		"status":      "FINAL",
		"evidence":    "app/page.tsx loads Markdown posts through lib/post-loader.ts",
		"uncertainty": "runtime behavior was not observed",
	})
	if result.IsError {
		t.Fatalf("answer conclusion failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "conclusion: ANSWERED") ||
		!strings.Contains(result.Text, "status: FINAL") {
		t.Fatalf("text = %q, want the terminal conclusion label and status", result.Text)
	}
	if strings.Contains(result.Text, "answer: ANSWERED") {
		t.Fatalf("text = %q, a conclusion verdict was mislabeled as the user's answer", result.Text)
	}
	details, ok := result.Details.(map[string]any)
	if !ok || details["mode"] != string(contract.ConclusionAnswer) {
		t.Fatalf("details = %+v, want the answer mode", result.Details)
	}
}

func TestConcludeRejectsAnAnswerVerdictForADefectInvestigation(t *testing.T) {
	result := NewConcludeTool().Execute(agent.Context{
		Ctx:            context.Background(),
		ConclusionMode: contract.ConclusionDefect,
	}, map[string]any{
		"verdict":  "ANSWERED",
		"status":   "FINAL",
		"evidence": "the checkout path calls Reserve before Save",
	})
	if !result.IsError {
		t.Fatal("a defect investigation accepted an answer verdict")
	}
	if !strings.Contains(result.Text, "SAFE") || !strings.Contains(result.Text, "BUG") {
		t.Fatalf("error = %q, want the defect vocabulary", result.Text)
	}
	if !strings.Contains(result.Text, "only valid for a general answer") {
		t.Fatalf("error = %q, want ANSWERED named as a general-answer verdict", result.Text)
	}
	if strings.Contains(result.Text, "only valid for a defect investigation") {
		t.Fatalf("error = %q, misstates ANSWERED as a defect verdict", result.Text)
	}
}

func TestConcludeRejectsAnUnsupportedVerdict(t *testing.T) {
	for _, args := range []map[string]any{
		{"verdict": "PASS", "status": "FINAL", "evidence": "checked"},
		{"verdict": "SAFE", "status": "FINAL", "evidence": "   "},
		{"verdict": "SAFE", "evidence": "checked"},
		{"verdict": "SAFE", "status": "MAYBE", "evidence": "checked"},
	} {
		result := NewConcludeTool().Execute(agent.Context{Ctx: context.Background()}, args)
		if !result.IsError {
			t.Fatalf("conclude accepted %+v", args)
		}
	}
}

func TestConcludeProgressDoesNotBecomeATerminalConclusion(t *testing.T) {
	result := NewConcludeTool().Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"verdict":     "UNRESOLVED",
		"status":      "IN_PROGRESS",
		"evidence":    "entrypoint not yet read",
		"uncertainty": "still investigating",
	})
	if result.IsError {
		t.Fatalf("conclude progress failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "progress: investigation remains open") {
		t.Fatalf("text = %q, want a progress observation", result.Text)
	}
	details, ok := result.Details.(map[string]any)
	if !ok || details["status"] != "IN_PROGRESS" {
		t.Fatalf("details = %+v", result.Details)
	}
}

func TestConcludePreliminaryMarkerOverridesFinalStatus(t *testing.T) {
	result := NewConcludeTool().Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"verdict":     "UNRESOLVED",
		"status":      "FINAL",
		"evidence":    "partial checkout read",
		"uncertainty": "Preliminary only; investigation still in progress.",
	})
	if result.IsError {
		t.Fatalf("conclude failed: %s", result.Text)
	}
	details, ok := result.Details.(map[string]any)
	if !ok || details["status"] != "IN_PROGRESS" {
		t.Fatalf("details = %+v, want the preliminary marker to override FINAL", result.Details)
	}
}

func TestConcludePlaceholderEvidenceRemainsProgress(t *testing.T) {
	result := NewConcludeTool().Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"verdict":     "UNRESOLVED",
		"status":      "FINAL",
		"evidence":    "placeholder, not yet sufficient",
		"uncertainty": "",
	})
	if result.IsError {
		t.Fatalf("conclude failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "progress: investigation remains open") {
		t.Fatalf("text = %q, a placeholder conclusion was admitted", result.Text)
	}
	details, ok := result.Details.(map[string]any)
	if !ok || details["status"] != "IN_PROGRESS" {
		t.Fatalf("details = %+v, want a progress observation", result.Details)
	}
}

// The control plane's conclusion window is closed: a progress observation
// cannot satisfy the requirement and must not spend the turn the answer needs.
func TestConcludeRejectsProgressAtTheClosedWindow(t *testing.T) {
	result := NewConcludeTool().Execute(agent.Context{
		Ctx:             context.Background(),
		ConclusionFinal: true,
	}, map[string]any{
		"verdict":  "UNRESOLVED",
		"status":   "IN_PROGRESS",
		"evidence": "the failing test points at store.Save",
	})
	if !result.IsError || !strings.Contains(result.Text, "status FINAL is required") {
		t.Fatalf("result = %+v, want the closed-window refusal", result)
	}
}

// A FINAL call whose own uncertainty says the investigation is still open is
// downgraded to progress. At the closed window that downgrade is refused, so
// the model must record UNRESOLVED with the remaining gap instead.
func TestConcludeRejectsProvisionalFinalAtTheClosedWindow(t *testing.T) {
	result := NewConcludeTool().Execute(agent.Context{
		Ctx:             context.Background(),
		ConclusionFinal: true,
	}, map[string]any{
		"verdict":     "UNRESOLVED",
		"status":      "FINAL",
		"evidence":    "store.Save is the likely defect",
		"uncertainty": "the investigation is still in progress",
	})
	if !result.IsError || !strings.Contains(result.Text, "status FINAL is required") {
		t.Fatalf("result = %+v, want the closed-window refusal", result)
	}
}

// A defect verdict recorded from source reading alone is downgraded to a
// candidate finding (static, unverified); an observed execution or probe makes
// the same verdict a full one.
func TestConcludeMarksStaticDefectVerdictAsCandidate(t *testing.T) {
	static := NewConcludeTool().Execute(agent.Context{
		Ctx:            context.Background(),
		ConclusionMode: contract.ConclusionDefect,
	}, map[string]any{
		"verdict":  "BUG",
		"status":   "FINAL",
		"evidence": "src/terminal.go writes the file without O_EXCL",
	})
	if static.IsError {
		t.Fatalf("static conclude failed: %s", static.Text)
	}
	if !strings.Contains(static.Text, "conclusion: BUG") ||
		!strings.Contains(static.Text, "candidate finding (static, unverified)") {
		t.Fatalf("static result text = %q, want the qualified candidate finding", static.Text)
	}
	details, ok := static.Details.(map[string]any)
	if !ok || details["static_only"] != true || details["verdict"] != "BUG" || details["status"] != "FINAL" {
		t.Fatalf("static details = %+v", static.Details)
	}

	executed := NewConcludeTool().Execute(agent.Context{
		Ctx:               context.Background(),
		ConclusionMode:    contract.ConclusionDefect,
		ExecutionObserved: true,
	}, map[string]any{
		"verdict":  "BUG",
		"status":   "FINAL",
		"evidence": "go test ./... reproduces the failure",
	})
	if executed.IsError {
		t.Fatalf("executed conclude failed: %s", executed.Text)
	}
	if strings.Contains(executed.Text, "qualification: candidate finding") {
		t.Fatalf("an executed probe was qualified as static: %q", executed.Text)
	}
	details, ok = executed.Details.(map[string]any)
	if !ok {
		t.Fatalf("executed details = %+v", executed.Details)
	}
	if staticOnly, _ := details["static_only"].(bool); staticOnly {
		t.Fatalf("executed details = %+v, want static_only false", details)
	}
}

// The evidence gap passed to conclude is computed before the call records its
// observation. A FINAL call must not echo investigation_conclusion back as
// still missing; remaining requirements and unresolved targets must stay named.
func TestConcludeDoesNotEchoSatisfiedConclusionGap(t *testing.T) {
	tool := NewConcludeTool()
	result := tool.Execute(agent.Context{
		Ctx:            context.Background(),
		ConclusionMode: contract.ConclusionDefect,
		EvidenceGap:    "runtime evidence was not sufficient for the objective (INSUFFICIENT) at stage explore; missing: investigation_conclusion",
	}, map[string]any{
		"verdict":  "BUG",
		"status":   "FINAL",
		"evidence": "src/proxy.go:262 closes the signal channel without Stop",
	})
	if result.IsError {
		t.Fatalf("conclude failed: %s", result.Text)
	}
	if strings.Contains(result.Text, "answer boundary is still closed") ||
		strings.Contains(result.Text, "investigation_conclusion") {
		t.Fatalf("FINAL result echoed the satisfied conclusion gap: %q", result.Text)
	}
	if !strings.Contains(result.Text, "Answer synthesis is a separate step") {
		t.Fatalf("FINAL result did not announce answer synthesis: %q", result.Text)
	}

	remaining := tool.Execute(agent.Context{
		Ctx:            context.Background(),
		ConclusionMode: contract.ConclusionDefect,
		EvidenceGap:    "runtime evidence was not sufficient for the objective (INSUFFICIENT) at stage explore; missing: repository_survey; investigation_conclusion",
	}, map[string]any{
		"verdict":  "BUG",
		"status":   "FINAL",
		"evidence": "src/proxy.go:262 closes the signal channel without Stop",
	})
	if remaining.IsError {
		t.Fatalf("conclude with remaining gap failed: %s", remaining.Text)
	}
	if !strings.Contains(remaining.Text, "repository_survey") {
		t.Fatalf("remaining gaps disappeared: %q", remaining.Text)
	}
	if strings.Contains(remaining.Text, "investigation_conclusion") {
		t.Fatalf("FINAL result still named investigation_conclusion: %q", remaining.Text)
	}
}
