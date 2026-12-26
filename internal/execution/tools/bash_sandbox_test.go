//go:build !windows

package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/execution/sandbox"
)

// A FUZZ execution is authorized as read-only by the authority decision, not
// by the command's spelling. Every one of these commands can mutate when it is
// allowed to; the boundary must stop all of them without a classifier knowing
// what they are.
func TestReadOnlyBashCannotMutateTheWorkspace(t *testing.T) {
	if !sandbox.ReadOnlySupported() {
		t.Skip("no enforceable read-only sandbox on this platform")
	}

	cases := []struct {
		name    string
		command string
		program string
	}{
		{"redirect", "echo hacked > file.txt", ""},
		{"append", "echo hacked >> file.txt", ""},
		{"remove", "rm file.txt", "rm"},
		{"move", "mv file.txt other.txt", "mv"},
		{"copy", "cp file.txt copy.txt", "cp"},
		{"sed in place", "sed -i 's/original/hacked/' file.txt", "sed"},
		{"awk write", `awk 'BEGIN{print "hacked" > "file.txt"}'`, "awk"},
		{"python open", `python3 -c "open('file.txt','w').write('hacked')"`, "python3"},
		{"python pathlib", `python3 -c "from pathlib import Path; Path('file.txt').write_text('hacked')"`, "python3"},
		{"python create", `python3 -c "open('newfile.txt','w').write('new')"`, "python3"},
		{"python mkdir", `python3 -c "import os; os.mkdir('newdir')"`, "python3"},
		{"perl open", `perl -e 'open(F,">file.txt"); print F "hacked"'`, "perl"},
		{"ruby write", `ruby -e 'File.write("file.txt","hacked")'`, "ruby"},
		{"bash nested", `bash -c 'echo hacked > file.txt'`, "bash"},
		{"sh nested", `sh -c 'echo hacked > file.txt'`, "sh"},
		{"osascript", `osascript -e 'do shell script "echo hacked > file.txt"'`, "osascript"},
		{"tee", `printf hacked | tee file.txt`, "tee"},
		{"dd", "dd if=/dev/zero of=file.txt bs=1 count=1", "dd"},
		{"truncate", "truncate -s 0 file.txt", "truncate"},
		{"chmod", "chmod 000 file.txt", "chmod"},
		{"touch", "touch file.txt", "touch"},
		{"symlink", "ln -sf /etc/passwd file.txt", "ln"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.program != "" {
				if _, err := exec.LookPath(tc.program); err != nil {
					t.Skipf("%s is not installed", tc.program)
				}
			}
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("original"), 0o644); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(filepath.Join(root, "file.txt"))
			if err != nil {
				t.Fatal(err)
			}

			tool := NewBashTool(root)
			result := tool.Execute(agent.Context{Ctx: context.Background(), ReadOnly: true}, map[string]any{
				"command": tc.command,
			})
			if !result.IsError {
				t.Logf("command reported success, checking the filesystem anyway: %s", result.Text)
			}

			content, err := os.ReadFile(filepath.Join(root, "file.txt"))
			if err != nil {
				t.Fatalf("the protected file disappeared: %v", err)
			}
			if string(content) != "original" {
				t.Fatalf("read-only execution mutated the workspace: file.txt = %q", content)
			}
			after, err := os.Stat(filepath.Join(root, "file.txt"))
			if err != nil {
				t.Fatalf("the protected file disappeared: %v", err)
			}
			if after.Mode() != before.Mode() {
				t.Fatalf("read-only execution changed the mode: %v -> %v", before.Mode(), after.Mode())
			}
			if !after.ModTime().Equal(before.ModTime()) {
				t.Fatalf("read-only execution changed the mtime: %v -> %v", before.ModTime(), after.ModTime())
			}
			for _, created := range []string{"other.txt", "copy.txt", "newfile.txt", "newdir"} {
				if _, err := os.Stat(filepath.Join(root, created)); err == nil {
					t.Fatalf("read-only execution created %s", created)
				}
			}
		})
	}
}

// The read-only boundary must not break ordinary observation: a command that
// only reads still returns its output.
func TestReadOnlyBashStillReads(t *testing.T) {
	if !sandbox.ReadOnlySupported() {
		t.Skip("no enforceable read-only sandbox on this platform")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := NewBashTool(root).Execute(agent.Context{Ctx: context.Background(), ReadOnly: true}, map[string]any{
		"command": "cat file.txt",
	})
	if result.IsError {
		t.Fatalf("read-only cat failed: %s", result.Text)
	}
	if !strings.Contains(result.Text, "original") {
		t.Fatalf("read-only cat did not return the file: %s", result.Text)
	}
}

// The same command is allowed to mutate when the authority decision does not
// mark it read-only. This proves the boundary follows authority rather than
// globally disabling the shell.
func TestBashWithoutReadOnlyAuthorityCanMutate(t *testing.T) {
	root := t.TempDir()
	result := NewBashTool(root).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "echo created > new.txt",
	})
	if result.IsError {
		t.Fatalf("write failed: %s", result.Text)
	}
	data, err := os.ReadFile(filepath.Join(root, "new.txt"))
	if err != nil {
		t.Fatalf("the write did not land: %v", err)
	}
	if strings.TrimSpace(string(data)) != "created" {
		t.Fatalf("new.txt = %q, want created", data)
	}
	if !result.Mutates {
		t.Fatal("a successful redirect was not reported as mutation evidence")
	}
}

// A background job is detached from the turn, not from authority. It must be
// sandboxed too, or a model could start a write and return immediately.
func TestReadOnlyBackgroundJobCannotMutate(t *testing.T) {
	if !sandbox.ReadOnlySupported() {
		t.Skip("no enforceable read-only sandbox on this platform")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}

	tool := NewBashTool(root)
	started := tool.Execute(agent.Context{Ctx: context.Background(), ReadOnly: true}, map[string]any{
		"command":    "echo hacked > file.txt",
		"background": true,
	})
	if started.IsError {
		// A fail-closed spawn is acceptable: the command never ran.
		return
	}
	details, _ := started.Details.(map[string]any)
	job, _ := details["job"].(string)
	if job == "" {
		t.Fatalf("background job id missing: %s", started.Text)
	}
	_ = NewWaitTool(tool.Jobs()).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"jobId":   job,
		"timeout": float64(2000),
	})

	content, err := os.ReadFile(filepath.Join(root, "file.txt"))
	if err != nil {
		t.Fatalf("the protected file disappeared: %v", err)
	}
	if string(content) != "original" {
		t.Fatalf("a read-only background job mutated the workspace: %q", content)
	}
}

// Verification is evidence, not authority. A successful test command is
// recorded so completion can require it after a mutation.
func TestBashReportsVerificationEvidence(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/check\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "check_test.go"), []byte("package check\n\nimport \"testing\"\n\nfunc TestOK(t *testing.T) {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := NewBashTool(root).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "go test ./...",
		"timeout": float64(60000),
	})
	if result.IsError {
		t.Fatalf("go test failed: %s", result.Text)
	}
	if !result.Verifies {
		t.Fatalf("a successful go test was not recorded as verification: %s", result.Text)
	}
	if result.Verification == nil || result.Verification.EffectiveClass() != agent.VerificationTest {
		t.Fatalf("test evidence = %+v, want TEST class", result.Verification)
	}
}

func TestIsVerificationCommand(t *testing.T) {
	yes := []string{
		"go test ./...",
		"go build ./...",
		"go vet ./...",
		"cargo test",
		"cargo check",
		"npm test",
		"npm run test",
		"pnpm build",
		"pytest -q",
		"python3 -m pytest",
		"make test",
		"make check",
		"mvn test",
		"./gradlew test",
		"dotnet test",
		"swift test",
		"deno test",
		"tsc --noEmit",
		"staticcheck ./...",
		"golangci-lint run",
		"cd sub && go test ./...",
	}
	for _, command := range yes {
		if !IsVerificationCommand(command) {
			t.Errorf("IsVerificationCommand(%q) = false, want true", command)
		}
	}

	no := []string{
		"go test ./... || true",
		"go test ./...; echo done",
		"echo go test ./...",
		"go run ./cmd/x",
		"git status",
		"ls -la",
		"gofmt -l .",
		"make",
		"golangci-lint linters",
		"",
		"go test ./... || true",
		"go test ./...; echo done",
		"go test ./... && rm -f x",
		"go test ./... && echo done; ls",
	}
	for _, command := range no {
		if IsVerificationCommand(command) {
			t.Errorf("IsVerificationCommand(%q) = true, want false", command)
		}
	}
}

func TestCompoundVerificationKeepsCheckEvidence(t *testing.T) {
	yes := []struct {
		command string
		check   string
	}{
		{"go test ./... -v 2>&1", "test"},
		{"make test && make build && test -s README.md && echo VERIFICATION_OK", "test"},
		{"make build && make test && make race && wc -c README.md", "test"},
		{"make build && go vet ./... && ls -la && (git status --porcelain 2>/dev/null || echo \"not a git repository\")", "build"},
		{"python3 -c \"assert True\" && node --check script.js && echo OK", "build"},
	}
	for _, tc := range yes {
		evidence := VerificationForIn(t.TempDir(), tc.command)
		if evidence == nil {
			t.Errorf("VerificationForIn(%q) = nil, want evidence", tc.command)
			continue
		}
		if string(evidence.Check) != tc.check {
			t.Errorf("VerificationForIn(%q) check = %s, want %s", tc.command, evidence.Check, tc.check)
		}
	}
}

func TestCompoundVerificationRejectsMaskedChains(t *testing.T) {
	no := []string{
		"make test && make build && echo done; ls",
		"make test || echo ok",
		"make test | tee log.txt",
		"make test && python3 edit.py",
	}
	for _, command := range no {
		if evidence := VerificationForIn(t.TempDir(), command); evidence != nil {
			t.Errorf("VerificationForIn(%q) = %+v, want nil", command, evidence)
		}
	}
}

// A command killed by its timeout must not leave its children running. The
// process group kill is what closes the output pipes and prevents an orphan
// from outliving the tool call.
func TestBashTimeoutKillsTheProcessGroup(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	root := t.TempDir()
	tool := NewBashTool(root)
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "echo $$ > shell.pid; sleep 5",
		"timeout": float64(150),
	})
	if !result.IsError {
		t.Fatalf("a timed-out command reported success: %s", result.Text)
	}
	data, err := os.ReadFile(filepath.Join(root, "shell.pid"))
	if err != nil {
		t.Skipf("the shell did not record its pid: %v", err)
	}
	pid := strings.TrimSpace(string(data))
	if pid == "" {
		t.Skip("the shell recorded an empty pid")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("child process %s survived the timeout", pid)
}

// processAlive reports whether a pid still exists. EPERM means it exists but
// belongs to another user, which is still alive for this test's purpose.
func processAlive(pid string) bool {
	n, err := strconv.Atoi(pid)
	if err != nil || n <= 0 {
		return false
	}
	err = syscall.Kill(n, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// A command that names a persistent write outside the workspace is refused
// before the process runs, regardless of the authorized BUILD workspace.
func TestBashRefusesOutsideWorkspaceWriteBeforeExecution(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := outsideWorkspacePath()
	tool := NewBashTool(root)
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "rm -rf " + outside,
	})
	if !result.IsError || !result.Refused {
		t.Fatalf("result = %+v, want a pre-execution refusal", result)
	}
	if result.FailureClass != agent.ToolFailureOutsideWorkspace {
		t.Fatalf("failure class = %q, want %q", result.FailureClass, agent.ToolFailureOutsideWorkspace)
	}
	if result.Mutates || result.Executes {
		t.Fatalf("a refused command reported execution evidence: %+v", result)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatalf("the refused target exists: %v", err)
	}
}

// An absolute path inside the workspace is authorized and executes.
func TestBashAllowsAbsolutePathInsideWorkspace(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "inside.txt")
	tool := NewBashTool(root)
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "touch " + inside,
	})
	if result.IsError {
		t.Fatalf("inside absolute path was refused: %+v", result)
	}
	if _, err := os.Stat(inside); err != nil {
		t.Fatalf("the command did not create the inside path: %v", err)
	}
}

// A git invocation that changes refs or config is a mutation even when a global
// option carries a value, and even when no file changes. The tool's evidence
// flag drives completion and affected paths, so misclassifying it let a real
// change be reported as an ordinary execution.
func TestBashReportsGitWritesAsMutationAndGitReadsAsExecution(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	tool := NewBashTool(root)
	// Identity is passed explicitly: the commits below run through the tool,
	// which inherits neither the test's environment nor a global git config.
	for _, setup := range []string{
		"git init -q",
		"git -c user.email=t@example.com -c user.name=t commit -q --allow-empty -m init",
	} {
		if result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{"command": setup}); result.IsError {
			t.Fatalf("setup %q failed: %s", setup, result.Text)
		}
	}

	writes := []string{
		"git branch feature-x",
		"git -C . -c user.email=t@example.com -c user.name=t commit -q --allow-empty -m second",
		"git remote add origin https://example.com/x.git",
	}
	for _, command := range writes {
		result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{"command": command})
		if result.IsError {
			t.Fatalf("%q failed: %s", command, result.Text)
		}
		if !result.Mutates {
			t.Errorf("%q was not reported as a mutation", command)
		}
	}

	read := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{"command": "git status --short && git branch -a"})
	if read.IsError || read.Mutates {
		t.Fatalf("a read-only git inspection = error %v, mutates %v: %s", read.IsError, read.Mutates, read.Text)
	}
}

// The opt-in must not change default BUILD behaviour: with the field false an
// opaque interpreter write outside the workspace still lands.
func TestBashSandboxIsolationDefaultOffAllowsOutsideWrite(t *testing.T) {
	requirePython3(t)
	root := t.TempDir()
	outsideFile := filepath.Join(outsideBashDir(t), "outside.txt")
	tool := NewBashTool(root)
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": opaqueWriteCommand(outsideFile, "written"),
	})
	if result.IsError {
		t.Fatalf("default BUILD shell refused the write: %s", result.Text)
	}
	if data, err := os.ReadFile(outsideFile); err != nil || strings.TrimSpace(string(data)) != "written" {
		t.Fatalf("default BUILD shell did not write outside root: %q, err %v", data, err)
	}
}

// With write isolation enabled, a writable BUILD command may write inside the
// workspace but not outside it, even through an interpreter the static target
// parser cannot see.
func TestBashSandboxIsolationBlocksOutsideWrite(t *testing.T) {
	if !sandbox.ContainmentSupported() {
		t.Skip("no enforceable write containment on this platform")
	}
	requirePython3(t)
	root := t.TempDir()
	insideFile := filepath.Join(root, "inside.txt")
	outsideFile := filepath.Join(outsideBashDir(t), "outside.txt")
	tool := NewBashTool(root)
	tool.SandboxIsolation = true
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": opaqueWriteCommand(insideFile, "inside") + "; " + opaqueWriteCommand(outsideFile, "written"),
	})

	if data, err := os.ReadFile(insideFile); err != nil || strings.TrimSpace(string(data)) != "inside" {
		t.Fatalf("inside write = %q, err %v; contained BUILD shell must still write the workspace. result: %s", data, err, result.Text)
	}
	if _, err := os.Stat(outsideFile); err == nil {
		t.Fatalf("write isolation allowed an outside write: %s", result.Text)
	}
	if !result.IsError {
		t.Fatalf("an outside write under write isolation reported success: %s", result.Text)
	}
}

// Read-only authority is stronger than write containment and stays in force
// even when the isolation opt-in is enabled.
func TestBashSandboxIsolationKeepsReadOnlyAuthority(t *testing.T) {
	if !sandbox.ReadOnlySupported() {
		t.Skip("no enforceable read-only sandbox on this platform")
	}
	root := t.TempDir()
	target := filepath.Join(root, "file.txt")
	if err := os.WriteFile(target, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewBashTool(root)
	tool.SandboxIsolation = true
	result := tool.Execute(agent.Context{Ctx: context.Background(), ReadOnly: true}, map[string]any{
		"command": "echo hacked > file.txt",
	})
	if !result.IsError {
		t.Fatalf("a read-only write reported success: %s", result.Text)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "original" {
		t.Fatalf("read-only execution mutated the workspace: %q, err %v", data, err)
	}
}

// The detached background path must apply the same write containment as the
// foreground path.
func TestBashSandboxIsolationBackgroundBlocksOutsideWrite(t *testing.T) {
	if !sandbox.ContainmentSupported() {
		t.Skip("no enforceable write containment on this platform")
	}
	requirePython3(t)
	root := t.TempDir()
	insideFile := filepath.Join(root, "inside.txt")
	outsideFile := filepath.Join(outsideBashDir(t), "outside.txt")
	tool := NewBashTool(root)
	tool.SandboxIsolation = true
	started := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command":    opaqueWriteCommand(insideFile, "inside") + "; " + opaqueWriteCommand(outsideFile, "written"),
		"background": true,
	})
	if started.IsError {
		t.Fatalf("background isolation refused to start: %s", started.Text)
	}
	details, _ := started.Details.(map[string]any)
	job, _ := details["job"].(string)
	if job == "" {
		t.Fatalf("background job id missing: %s", started.Text)
	}
	_ = NewWaitTool(tool.Jobs()).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"jobId":   job,
		"timeout": float64(5000),
	})

	if data, err := os.ReadFile(insideFile); err != nil || strings.TrimSpace(string(data)) != "inside" {
		t.Fatalf("background inside write = %q, err %v; want inside", data, err)
	}
	if _, err := os.Stat(outsideFile); err == nil {
		t.Fatalf("a write-isolated background job wrote outside the workspace")
	}
}

// opaqueWriteCommand builds a python write whose target path is not spelled in
// the command text, so the static workspace parser cannot refuse it and only
// the OS boundary decides. That is the interpreter case write containment
// exists to cover.
func opaqueWriteCommand(path, content string) string {
	return fmt.Sprintf(
		`python3 -c "import pathlib; pathlib.Path(bytes.fromhex('%x').decode()).write_text('%s')"`,
		path, content,
	)
}

func requirePython3(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
}

// outsideBashDir returns a fresh directory outside the temp and cache locations
// write containment allows.
func outsideBashDir(t *testing.T) string {
	t.Helper()
	base := "/var/tmp"
	info, err := os.Stat(base)
	if err != nil || !info.IsDir() {
		t.Skip("/var/tmp is unavailable for an outside-root write test")
	}
	dir, err := os.MkdirTemp(base, "ohgo-bash-outside-*")
	if err != nil {
		t.Skipf("cannot create a directory under /var/tmp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// The parent exports PATH/OHGO_* overrides for delegated commands. A duplicate
// inherited entry would keep the old value first for POSIX getenv and for
// shell PATH lookup, so overrides must replace inherited keys.
func TestBashEnvOverridesInheritedEntry(t *testing.T) {
	t.Setenv("OHGO_ENV_OVERRIDE_TEST", "inherited")
	tool := NewBashTool(t.TempDir())
	tool.Env = []string{"OHGO_ENV_OVERRIDE_TEST=overridden"}
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf '%s' \"$OHGO_ENV_OVERRIDE_TEST\"",
	})
	if result.IsError || !strings.Contains(result.Text, "overridden") || strings.Contains(result.Text, "inherited") {
		t.Fatalf("env override did not replace inherited entry: error=%v text=%q", result.IsError, result.Text)
	}
}
