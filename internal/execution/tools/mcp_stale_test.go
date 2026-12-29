package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/execution/mcp"
	"github.com/PizenLabs/ohgo/internal/external/knowledge"
)

func TestStaleMCPIndexAttachesCoordinateVerificationHint(t *testing.T) {
	payload := `{
		"project":"ohgo",
		"status":"stale",
		"freshness":{"freshness":"stale","stale":true,"stale_paths":["internal/config/config.go"]},
		"modified_paths":["internal/config/config.go"],
		"nodes":[{"file":"internal/config/config.go","lines":[261,261]}]
	}`
	hint := staleIndexCoordinateHint(payload)
	for _, want := range []string{"internal/config/config.go:261", "live read or grep", "before citing"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("hint = %q, want %q", hint, want)
		}
	}
	details := map[string]any{"operation": "read"}
	result := publishMCPTool(agent.Context{Ctx: context.Background()}, details,
		"req-1", "gry", "get_task_context", knowledge.CapabilityMCPReadTool,
		mcp.ToolResult{Text: payload}, "")
	if !strings.Contains(result.Text, "stale_coordinate_hint:") {
		t.Fatalf("published MCP result missing stale hint:\n%s", result.Text)
	}
	published, ok := result.Details.(map[string]any)
	if !ok || published["stale_coordinates"] != true {
		t.Fatalf("stale_coordinates detail = %#v", result.Details)
	}
}

// A search_graph payload carries no freshness envelope. Local verification
// must still catch an indexed line that no longer contains the symbol and
// attach the live-read hint, while a matching coordinate stays quiet.
func TestStaleMCPCoordinatesAreVerifiedAgainstLocalSource(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "internal", "example", "config.go")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	source := "package example\n\nfunc helper() {}\n\n// DefaultBinding is the configured fallback.\nconst DefaultBinding = \"example/model\"\n"
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	stalePayload := `{"project":"ohgo","total":1,"returned":1,"results":[{"qn":"example.internal.example.config.DefaultBinding","name":"DefaultBinding","label":"Constant","file":"internal/example/config.go","lines":[3,3]}]}`
	hint := staleIndexCoordinateHint(stalePayload, root)
	for _, want := range []string{"internal/example/config.go:3", "live read or grep", "before citing"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("hint = %q, want %q", hint, want)
		}
	}
	validPayload := `{"project":"ohgo","total":1,"returned":1,"results":[{"qn":"example.internal.example.config.DefaultBinding","name":"DefaultBinding","label":"Constant","file":"internal/example/config.go","lines":[6,6]}]}`
	if hint := staleIndexCoordinateHint(validPayload, root); hint != "" {
		t.Fatalf("valid coordinate received a stale hint: %q", hint)
	}
	outOfRange := `{"results":[{"file":"internal/example/config.go","lines":[99,99]}]}`
	if hint := staleIndexCoordinateHint(outOfRange, root); !strings.Contains(hint, "internal/example/config.go:99") {
		t.Fatalf("out-of-range coordinate hint = %q", hint)
	}
}
