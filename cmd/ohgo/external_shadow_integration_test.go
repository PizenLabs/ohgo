package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func TestMCPServerHelper(t *testing.T) {
	if os.Getenv("OHGO_MCP_SHADOW_HELPER") != "1" {
		t.Skip("helper process entry point")
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1024), 256*1024)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var request struct {
			ID     *int           `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil || request.ID == nil {
			continue
		}
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{
				"name": "cwd", "description": "read the server working directory",
				"inputSchema": map[string]any{"type": "object"},
			}}}
		case "tools/call":
			dir, _ := os.Getwd()
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": dir}}}
		default:
			_ = encoder.Encode(map[string]any{
				"jsonrpc": "2.0", "id": *request.ID,
				"error": map[string]any{"code": -32601, "message": "unknown method"},
			})
			continue
		}
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": *request.ID, "result": result})
	}
	os.Exit(0)
}

// An active transaction is one workspace for external MCP services too: a
// stdio server configured at the workspace root must restart in the shadow and
// return to the host root after the transaction closes.
func TestExternalMCPFollowsActiveTransactionShadow(t *testing.T) {
	clearAgentTxEnv(t)
	t.Setenv("OHGO_MCP_SHADOW_HELPER", "1")
	txBinary := agentTxTestBinary(t)
	root := t.TempDir()
	enabled := true
	opts := testOptions(t, root, 1)
	opts.settings.AgentTx = &config.AgentTxSettings{
		Enabled: &enabled, Binary: txBinary, Backend: "copy", AutoApply: false,
	}
	opts.settings.MCP = &config.MCPSettings{Servers: []config.MCPServer{{
		Name:    "shadow",
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestMCPServerHelper$"},
		Env:     []string{"OHGO_MCP_SHADOW_HELPER"},
		Tools:   map[string]string{"cwd": "read"},
		Enabled: &enabled,
	}}}
	toolSet := buildTools(opts, ai.NewRegistry())
	var (
		bash    *tools.BashTool
		mcpRead *tools.MCPReadTool
	)
	for _, tool := range toolSet {
		switch typed := tool.(type) {
		case *tools.BashTool:
			bash = typed
		case *tools.MCPReadTool:
			mcpRead = typed
		}
	}
	if bash == nil || mcpRead == nil {
		t.Fatal("buildTools did not construct the bash and mcp_read tools")
	}
	ctx := agent.Context{Ctx: context.Background(), Budget: budget.New(budget.Limits{
		Turns: 8, ModelCalls: 8, ToolCalls: 8, ExternalCalls: 64, ExternalBytes: 1 << 20,
	})}
	cwd := func() string {
		result := mcpRead.Execute(ctx, map[string]any{"server": "shadow", "tool": "cwd"})
		if result.IsError {
			t.Fatalf("mcp_read failed: %s", result.Text)
		}
		value := strings.TrimSpace(result.Text)
		if index := strings.Index(value, "--- begin untrusted content ---"); index >= 0 {
			value = strings.TrimSpace(value[index+len("--- begin untrusted content ---"):])
		}
		if index := strings.Index(value, "--- end untrusted content ---"); index >= 0 {
			value = strings.TrimSpace(value[:index])
		}
		value = strings.TrimSpace(strings.TrimPrefix(value, "|"))
		resolved, err := filepath.EvalSymlinks(value)
		if err != nil {
			return value
		}
		return resolved
	}
	wantRoot, _ := filepath.EvalSymlinks(root)
	if got := cwd(); got != wantRoot {
		t.Fatalf("host mcp server cwd = %q, want %q", got, wantRoot)
	}

	staged := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "cd " + root + " && printf 'staged\\n' > staged.txt",
	})
	if staged.IsError || staged.TransactionID == "" || staged.TransactionOutcome != agent.TransactionActive {
		t.Fatalf("staging transaction failed: %s", staged.Text)
	}
	shadow := agenttx.ShadowRootFor(root, staged.TransactionID)
	wantShadow, err := filepath.EvalSymlinks(shadow)
	if err != nil {
		wantShadow = shadow
	}
	if got := cwd(); got != wantShadow {
		t.Fatalf("active transaction mcp server cwd = %q, want %q", got, wantShadow)
	}

	aborted := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "tx abort " + staged.TransactionID,
	})
	if aborted.IsError {
		t.Fatalf("abort failed: %s", aborted.Text)
	}
	if got := cwd(); got != wantRoot {
		t.Fatalf("mcp server did not return to host root after abort: %q, want %q", got, wantRoot)
	}
}
