//go:build !windows

package tools

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A verify service owns and stops its process group. Repeating the same fixed
// port immediately must not collide with an orphan from the first run.
func TestVerifyServiceReleasesFixedPortForReuse(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is unavailable")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("release port: %v", err)
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("port reuse"), 0o644); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)
	args := map[string]any{
		"service": map[string]any{
			"command": fmt.Sprintf("python3 -m http.server %d --bind 127.0.0.1", port),
			"readiness": map[string]any{
				"kind": "http", "url": url, "timeout": "10s",
			},
		},
		"checks": []any{map[string]any{
			"kind": "http", "url": url, "status": float64(200), "contains": []any{"port reuse"},
		}},
	}
	tool := NewVerifyTool(root)
	for attempt := 1; attempt <= 2; attempt++ {
		result := tool.Execute(agent.Context{Ctx: context.Background()}, args)
		if result.IsError {
			t.Fatalf("verify run %d failed on the same port: %s", attempt, result.Text)
		}
		if !result.Verifies {
			t.Fatalf("verify run %d did not verify: %+v", attempt, result)
		}
	}
}
