package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStdioMCPHelper is a real child process used by TestStdioClientRoundTrip.
// It is inert unless the parent sets the helper environment variable.
func TestStdioMCPHelper(t *testing.T) {
	if os.Getenv("OHGO_MCP_HELPER") != "1" {
		return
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
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			continue
		}
		if request.ID == nil {
			continue
		}
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05"}
		case "tools/list":
			result = map[string]any{"tools": []any{
				map[string]any{"name": "echo", "description": "echo", "inputSchema": map[string]any{
					"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}},
				}},
			}}
		case "resources/list":
			result = map[string]any{"resources": []any{}}
		case "tools/call":
			arguments, _ := request.Params["arguments"].(map[string]any)
			text, _ := arguments["text"].(string)
			if text == "cwd" {
				wd, _ := os.Getwd()
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": wd}}}
			} else {
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "echo: " + text}}}
			}
		default:
			_ = encoder.Encode(map[string]any{
				"jsonrpc": "2.0", "id": *request.ID,
				"error": map[string]any{"code": -32601, "message": "method not found"},
			})
			continue
		}
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": *request.ID, "result": result})
	}
	os.Exit(0)
}

// The production stdio client must frame JSON-RPC lines, filter the
// environment, and complete a real discover/call/close cycle.
func TestManagerRootProviderRestartsServersForShadow(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	current := rootA
	var dirs []string
	var processes []*scriptedProcess
	cfg := ServerConfig{
		Name:        "test",
		Command:     "fake",
		Dir:         rootA,
		DirProvider: func() string { return current },
		Tools:       map[string]string{"read_tool": "read"},
	}
	manager, err := newManager([]ServerConfig{cfg}, func(c ServerConfig) (serverProcess, error) {
		dirs = append(dirs, c.currentDir())
		process := &scriptedProcess{handler: standardHandler(t, []any{
			map[string]any{"name": "read_tool", "description": "read", "inputSchema": map[string]any{"type": "object"}},
		}, nil)}
		processes = append(processes, process)
		return process, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	manager.SetWorkspaceRootProvider(func() string { return current })
	t.Cleanup(func() { _ = manager.Close() })

	if _, err := manager.Discover(context.Background(), "test", Meter{}); err != nil {
		t.Fatalf("first Discover: %v", err)
	}
	current = rootB
	if _, err := manager.Discover(context.Background(), "test", Meter{}); err != nil {
		t.Fatalf("second Discover: %v", err)
	}
	if len(dirs) < 2 || dirs[0] != rootA || dirs[1] != rootB {
		t.Fatalf("MCP server dirs = %v, want %q then %q", dirs, rootA, rootB)
	}
	if len(processes) < 2 {
		t.Fatalf("MCP server was not restarted on root change: %d process(es)", len(processes))
	}
	processes[0].mu.Lock()
	killed := processes[0].killed
	processes[0].mu.Unlock()
	if !killed {
		t.Fatal("host MCP server remained alive after switching to the shadow")
	}
}

func TestStdioClientRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping subprocess test in short mode")
	}
	t.Setenv("OHGO_MCP_HELPER", "1")
	cfg := ServerConfig{
		Name:     "helper",
		Command:  os.Args[0],
		Args:     []string{"-test.run=TestStdioMCPHelper"},
		Env:      []string{"OHGO_MCP_HELPER"},
		Tools:    map[string]string{"echo": "read"},
		MaxBytes: 64 * 1024,
	}
	manager, err := NewManager([]ServerConfig{cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close() })

	discovery, err := manager.Discover(context.Background(), "helper", Meter{})
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	capabilities := discovery.Capabilities
	if len(capabilities) != 1 || capabilities[0].Name != "echo" || capabilities[0].Classification != ClassRead {
		t.Fatalf("capabilities = %+v", capabilities)
	}
	result, err := manager.CallTool(context.Background(), "helper", "echo", map[string]any{"text": "hello"}, ModeRead, Meter{})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !strings.Contains(result.Text, "echo: hello") {
		t.Fatalf("result = %+v", result)
	}
}

// A configured working directory reaches the child process, so a
// repository-aware server starts in the agent's workspace rather than the
// shell's directory.
func TestStdioClientUsesConfiguredDir(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping subprocess test in short mode")
	}
	t.Setenv("OHGO_MCP_HELPER", "1")
	dir := t.TempDir()
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := ServerConfig{
		Name:     "helper",
		Command:  os.Args[0],
		Args:     []string{"-test.run=TestStdioMCPHelper"},
		Dir:      dir,
		Env:      []string{"OHGO_MCP_HELPER"},
		Tools:    map[string]string{"echo": "read"},
		MaxBytes: 64 * 1024,
	}
	manager, err := NewManager([]ServerConfig{cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close() })
	result, err := manager.CallTool(context.Background(), "helper", "echo", map[string]any{"text": "cwd"}, ModeRead, Meter{})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	got, err := filepath.EvalSymlinks(strings.TrimSpace(result.Text))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("child dir = %q, want %q", got, want)
	}
}
