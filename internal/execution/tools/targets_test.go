package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

func TestTargetsEnumeratesAnimatedComponents(t *testing.T) {
	root := t.TempDir()
	html := `<!doctype html><html><head><style>
.ticker__track { display:flex; animation: ticker 18s linear infinite; }
.projects__track { display:flex; animation: projects 24s linear infinite; }
.static-card { color: red; }
@keyframes ticker { from { transform: translateX(0); } to { transform: translateX(-50%); } }
</style></head><body>
<div class="ticker__track"></div><div class="projects__track"></div>
</body></html>`
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewTargetsTool(root)
	result := tool.Execute(agent.Context{Ctx: context.Background()}, nil)
	if result.IsError {
		t.Fatalf("targets failed: %s", result.Text)
	}
	if len(result.Candidates) != 2 {
		t.Fatalf("candidates = %+v, want ticker and projects", result.Candidates)
	}
	seen := map[string]bool{}
	for _, candidate := range result.Candidates {
		if candidate.ID == "" || candidate.Source == "" || candidate.Selector == "" {
			t.Fatalf("incomplete candidate: %+v", candidate)
		}
		seen[candidate.Selector] = true
	}
	if !seen[".ticker__track"] || !seen[".projects__track"] {
		t.Fatalf("selectors = %v", seen)
	}
	if strings.Contains(result.Text, ".static-card") || strings.Contains(result.Text, "keyframes") {
		t.Fatalf("non-candidate reported: %s", result.Text)
	}
	if !strings.Contains(result.Text, "target=") && !strings.Contains(result.Text, "candidate=") {
		t.Fatalf("output does not teach binding: %s", result.Text)
	}
}

func TestTargetsIsBoundedAndStable(t *testing.T) {
	root := t.TempDir()
	var rules strings.Builder
	for i := 0; i < 40; i++ {
		rules.WriteString(".row-")
		rules.WriteString(string(rune('a' + i%26)))
		rules.WriteString(" { animation: move 1s linear infinite; }\n")
	}
	if err := os.WriteFile(filepath.Join(root, "a.css"), []byte(rules.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewTargetsTool(root)
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{"limit": float64(5)})
	if len(result.Candidates) != 5 {
		t.Fatalf("candidates = %d, want the limit 5", len(result.Candidates))
	}
	details, ok := result.Details.(map[string]any)
	if !ok || details["truncated"] != true {
		t.Fatalf("details = %+v, want truncated=true for a bounded enumeration", result.Details)
	}
	if !strings.Contains(result.Text, "more candidates may exist") {
		t.Fatalf("text = %q, want the truncation notice", result.Text)
	}
	again := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{"limit": float64(5)})
	for i := range result.Candidates {
		if result.Candidates[i].ID != again.Candidates[i].ID {
			t.Fatalf("candidate order/id is unstable: %v vs %v", result.Candidates, again.Candidates)
		}
	}
}
