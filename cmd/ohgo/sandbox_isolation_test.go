package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/execution/sandbox"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// The sandboxIsolation setting must reach the bash tool the session actually
// uses: enabled confines BUILD writes, omitted keeps the historical shell.
func TestBuildToolsAppliesSandboxIsolationSetting(t *testing.T) {
	if !sandbox.ContainmentSupported() {
		t.Skip("no enforceable write containment on this platform")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}

	for _, tc := range []struct {
		name    string
		enabled bool
	}{
		{"default off", false},
		{"configured on", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			outsideDir := sandboxIsolationOutsideDir(t)
			insideFile := filepath.Join(root, "inside.txt")
			outsideFile := filepath.Join(outsideDir, "outside.txt")

			opts := testOptions(t, root, 1)
			opts.settings.SandboxIsolation = tc.enabled
			var bash *tools.BashTool
			for _, tool := range buildTools(opts, ai.NewRegistry()) {
				if candidate, ok := tool.(*tools.BashTool); ok {
					bash = candidate
					break
				}
			}
			if bash == nil {
				t.Fatal("buildTools did not construct a bash tool")
			}

			result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
				"command": opaqueSandboxWrite(insideFile, "inside") + "; " + opaqueSandboxWrite(outsideFile, "outside"),
			})
			if data, err := os.ReadFile(insideFile); err != nil || strings.TrimSpace(string(data)) != "inside" {
				t.Fatalf("inside write = %q, err %v; result: %s", data, err, result.Text)
			}
			_, outsideErr := os.Stat(outsideFile)
			if tc.enabled && outsideErr == nil {
				t.Fatalf("sandboxIsolation:true did not confine the outside write: %s", result.Text)
			}
			if !tc.enabled && outsideErr != nil {
				t.Fatalf("sandboxIsolation:false confined the outside write: %v; result: %s", outsideErr, result.Text)
			}
		})
	}
}

func opaqueSandboxWrite(path, content string) string {
	return fmt.Sprintf(
		`python3 -c "import pathlib; pathlib.Path(bytes.fromhex('%x').decode()).write_text('%s')"`,
		path, content,
	)
}

func sandboxIsolationOutsideDir(t *testing.T) string {
	t.Helper()
	base := "/var/tmp"
	info, err := os.Stat(base)
	if err != nil || !info.IsDir() {
		t.Skip("/var/tmp is unavailable for an outside-root write test")
	}
	dir, err := os.MkdirTemp(base, "ohgo-cmd-outside-*")
	if err != nil {
		t.Skipf("cannot create a directory under /var/tmp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
