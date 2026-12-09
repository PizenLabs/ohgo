package tui

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// The advisory names the limit in the status bar so the user can narrow the
// request before a review does it for them. It must be present only where the
// runtime measured a small local model, and it must never read as a refusal.
func TestLocalStatusAdvisoryNamesSmallLocalModels(t *testing.T) {
	small := ai.Model{Provider: "ollama", ID: "qwen2.5:1.5b", Local: true, ParameterBillions: 1.5}
	if got := localStatusAdvisory(small); !strings.Contains(got, "local") || !strings.Contains(got, "stall") {
		t.Fatalf("advisory = %q, want a local-model stall note", got)
	}
	if got := localStatusAdvisory(ai.Model{Provider: "ollama", ID: "big", Local: true, ParameterBillions: 12}); got != "" {
		t.Fatalf("advisory = %q, want none for a 12B local model", got)
	}
	if got := localStatusAdvisory(ai.Model{Provider: "anthropic", ID: "cloud", ParameterBillions: 3}); got != "" {
		t.Fatalf("advisory = %q, want none for a hosted model", got)
	}
	if got := localStatusAdvisory(ai.Model{Provider: "ollama", ID: "unknown", Local: true}); got != "" {
		t.Fatalf("advisory = %q, want none without a measured parameter count", got)
	}
}

func TestLiveStatusLineRendersTheAdvisory(t *testing.T) {
	s := New()
	s.Status.Model = "ollama/qwen2.5:1.5b"
	s.Status.Advisory = localStatusAdvisory(ai.Model{Provider: "ollama", Local: true, ParameterBillions: 1.5})

	out := liveStatusLine(s, PaletteFor(s.Theme), ComputeLayout(s))
	if !strings.Contains(out, "exploration may stall") {
		t.Fatalf("status line = %q, want the advisory", out)
	}
}

// A local model benefits from a concrete plan; the review footer tells the
// user the cheapest way to supply one. Hosted models get no such hint.
func TestLocalNarrowHintOnlyForLocalModels(t *testing.T) {
	if got := localNarrowHint(ai.Model{Provider: "anthropic"}); got != "" {
		t.Fatalf("hint = %q, want none for a hosted model", got)
	}
	hint := localNarrowHint(ai.Model{Provider: "ollama", Local: true, ParameterBillions: 12})
	if !strings.Contains(hint, "name the files") || !strings.Contains(hint, "read index.html") {
		t.Fatalf("hint = %q, want the concrete-file suggestion", hint)
	}
}
