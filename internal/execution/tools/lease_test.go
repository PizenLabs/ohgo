package tools

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// An ephemeral port lease is owned by its task: another task cannot reserve
// the same port until the owner releases it, and the owner's release is the
// cleanup contract.
func TestRuntimeLeasesAllocateEphemeralPortAndReleaseByTask(t *testing.T) {
	leases := NewRuntimeLeases()
	first, err := leases.AllocatePort("task-a", "verify service", "")
	if err != nil {
		t.Fatalf("AllocatePort: %v", err)
	}
	if first.Port <= 0 || first.Fixed {
		t.Fatalf("ephemeral lease = %+v, want a positive non-fixed port", first)
	}
	if _, ok := leases.LeaseForPort(first.Port); !ok {
		t.Fatal("allocated port is not recorded in the registry")
	}
	if _, err := leases.ReservePort("task-b", first.Port, "background job", ""); !errors.Is(err, ErrPortLeased) {
		t.Fatalf("other task reserve error = %v, want ErrPortLeased", err)
	}
	again, err := leases.ReservePort("task-a", first.Port, "verify service", "")
	if err != nil || again.ID != first.ID {
		t.Fatalf("same task reserve = %+v, %v; want the existing lease", again, err)
	}
	if got := leases.ReleaseTask("task-a"); got != 1 {
		t.Fatalf("ReleaseTask = %d, want 1", got)
	}
	if len(leases.Snapshot()) != 0 {
		t.Fatalf("leases after release = %+v, want empty", leases.Snapshot())
	}
	second, err := leases.ReservePort("task-b", first.Port, "background job", "")
	if err != nil || !second.Fixed {
		t.Fatalf("reserve after release = %+v, %v; want a fixed lease", second, err)
	}
}

// A {port} placeholder in a background command receives a runtime-owned free
// port, the spawn reports it, and stopping the job releases the lease.
func TestBackgroundSpawnAllocatesAndReleasesLeasedPort(t *testing.T) {
	root := t.TempDir()
	bash, wait := spawnPair(root)
	result := bash.Execute(bgCtx(), bgArgs("sh -c 'printf %s {port}; sleep 30'"))
	if result.IsError {
		t.Fatalf("spawn: %s", result.Text)
	}
	details, _ := result.Details.(map[string]any)
	port, _ := details["port"].(int)
	printed := wait.Execute(bgCtx(), map[string]any{"jobId": details["job"], "timeout": float64(5000)})
	job, _ := details["job"].(string)
	if port <= 0 || job == "" {
		t.Fatalf("spawn details = %#v, want an assigned port and job id", result.Details)
	}
	if !strings.Contains(printed.Text, strconv.Itoa(port)) {
		t.Fatalf("expanded command output = %q, want the assigned port %d", printed.Text, port)
	}
	if _, ok := bash.LeasesRegistry().LeaseForPort(port); !ok {
		t.Fatalf("assigned port %d is not leased", port)
	}
	wait.Execute(bgCtx(), map[string]any{"jobId": job, "stop": true, "timeout": float64(5000)})
	if _, ok := bash.LeasesRegistry().LeaseForPort(port); ok {
		t.Fatalf("stopping %s left port %d leased", job, port)
	}
}

// A fixed-port background command is leased too, and a stopped job no longer
// blocks an identical replacement: the stale entry must not wedge the port.
func TestBackgroundFixedPortLeaseReleasesAndReplacementSpawns(t *testing.T) {
	port := availablePort(t)
	root := t.TempDir()
	bash, wait := spawnPair(root)
	command := fmt.Sprintf("sh -c 'sleep 30' --port %d", port)
	first := bash.Execute(bgCtx(), bgArgs(command))
	if first.IsError {
		t.Fatalf("first spawn: %s", first.Text)
	}
	if _, ok := bash.LeasesRegistry().LeaseForPort(port); !ok {
		t.Fatalf("fixed port %d is not leased", port)
	}
	firstJob, _ := first.Details.(map[string]any)["job"].(string)
	wait.Execute(bgCtx(), map[string]any{"jobId": firstJob, "stop": true, "timeout": float64(5000)})
	if _, ok := bash.LeasesRegistry().LeaseForPort(port); ok {
		t.Fatalf("stopping %s left port %d leased", firstJob, port)
	}
	second := bash.Execute(bgCtx(), bgArgs(command))
	if second.IsError {
		t.Fatalf("replacement spawn after stop was refused: %s", second.Text)
	}
	secondJob, _ := second.Details.(map[string]any)["job"].(string)
	wait.Execute(bgCtx(), map[string]any{"jobId": secondJob, "stop": true, "timeout": float64(5000)})
}

func availablePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

// A verify plan using {port} starts the service on a runtime-owned port,
// expands the placeholder in the command and readiness URL, and releases the
// lease when the owned service stops.
func TestVerifyServicePortPlaceholderAllocatesAndReleasesLease(t *testing.T) {
	root := t.TempDir()
	leases := NewRuntimeLeases()
	tool := NewVerifyTool(root)
	tool.Leases = leases
	result := tool.Execute(agent.Context{Ctx: context.Background(), TaskID: "task-port"}, map[string]any{
		"service": map[string]any{
			"command": "printf 'serving at http://127.0.0.1:{port}/\\n'; printf %s {port} > port.txt; sleep 30",
			"readiness": map[string]any{
				"kind":   "output",
				"expect": "serving at",
			},
		},
		"checks": []any{map[string]any{"kind": "command", "command": "sh -c 'exit 0'"}},
	})
	if result.IsError {
		t.Fatalf("verify: %s", result.Text)
	}
	raw, err := os.ReadFile(filepath.Join(root, "port.txt"))
	if err != nil {
		t.Fatalf("service command did not record its expanded port: %v", err)
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || port <= 0 {
		t.Fatalf("recorded port = %q, want a positive integer", strings.TrimSpace(string(raw)))
	}
	if _, ok := leases.LeaseForPort(port); ok {
		t.Fatalf("verify left port %d leased after stopping its service", port)
	}
	if got := leases.ReleaseTask("task-port"); got != 0 {
		t.Fatalf("ReleaseTask = %d, want 0 (already released)", got)
	}
}

// A readiness endpoint already accepting connections is an environment
// bottleneck with structured details, so the evidence ledger can separate it
// from a code error or a missing assertion.
func TestVerifyOccupiedPortRefusalIsEnvironmentBlocked(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = listener.Close() }()
	port := listener.Addr().(*net.TCPAddr).Port
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)
	tool := NewVerifyTool(t.TempDir())
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"service": map[string]any{
			"command":   fmt.Sprintf("sh -c 'sleep 30' --port %d", port),
			"readiness": map[string]any{"kind": "tcp", "url": url},
		},
		"checks": []any{map[string]any{"kind": "http", "url": url}},
	})
	if !result.IsError || !result.Refused {
		t.Fatalf("occupied-port plan = %+v, want a refused error", result)
	}
	details, _ := result.Details.(map[string]any)
	verification, _ := details["verification"].(map[string]any)
	service, _ := verification["service"].(map[string]any)
	if service["environmentBlocked"] != true || service["blocker"] != "port_occupied" {
		t.Fatalf("service details = %#v, want environmentBlocked=true blocker=port_occupied", service)
	}
}
