package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// testContext returns a tool context backed by a background context.
func testContext() agent.Context {
	return agent.Context{Ctx: context.Background()}
}

func TestReadToolNumbersLinesAndPagesWithOffset(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.go")
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\nfour\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tool := NewReadTool(root)
	result := tool.Execute(testContext(), map[string]any{"path": "a.go"})
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Text)
	}
	want := "1\tone\n2\ttwo\n3\tthree\n4\tfour"
	if result.Text != want {
		t.Errorf("text = %q, want %q", result.Text, want)
	}

	// A trailing newline must not create a phantom fifth line.
	if got := result.Details.(map[string]any)["totalLines"]; got != 4 {
		t.Errorf("totalLines = %v, want 4", got)
	}
}

// A raster image cannot be read as text, and the refusal must name the
// alternative instead of only the limitation. A generic binary error sent a
// real run through sips, raw PNG decoding, and Vision OCR trying to see the
// screenshot. The observable contract is now capability-accurate: read cannot
// return pixels, a user's @ reference carries the image, and anything else
// needs a browser observation.
func TestReadToolRefusesImageWithVerificationAlternative(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Screenshot.png")
	if err := os.WriteFile(path, []byte("\x89PNG\r\n\x1a\n\x00\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := NewReadTool(root).Execute(testContext(), map[string]any{"path": "Screenshot.png"})
	if !result.IsError {
		t.Fatalf("text = %q, want an image-input error", result.Text)
	}
	for _, want := range []string{"PNG image", "read tool returns text only", "with @", "verify tool", "Do not attempt OCR"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("error = %q, want it to contain %q", result.Text, want)
		}
	}
}

// A non-image binary keeps the generic refusal: it has no visual alternative,
// and the model must fall back to a text source or a rendered check.
func TestReadToolRefusesNonImageBinaryFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "payload.bin")
	if err := os.WriteFile(path, []byte("\x00\x01\x02\x03"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := NewReadTool(root).Execute(testContext(), map[string]any{"path": "payload.bin"})
	if !result.IsError {
		t.Fatalf("text = %q, want a binary-file error", result.Text)
	}
	if !strings.Contains(result.Text, "binary file") {
		t.Fatalf("error = %q, want it to name the binary limitation", result.Text)
	}
}

// Tool evidence is repository-scoped. A model may name an absolute path, but
// the Details metadata must stay relative or the runtime cannot attribute the
// observation to the workspace and completion cannot see that it happened.
func TestReadToolReportsRepositoryRelativePathForAbsoluteArgument(t *testing.T) {
	root := t.TempDir()
	absolute := filepath.Join(root, "README.md")
	if err := os.WriteFile(absolute, []byte("# project\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := NewReadTool(root).Execute(testContext(), map[string]any{"path": absolute})
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Text)
	}
	details, ok := result.Details.(map[string]any)
	if !ok {
		t.Fatalf("Details = %T, want map[string]any", result.Details)
	}
	if got := details["path"]; got != "README.md" {
		t.Fatalf("details path = %#v, want repository-relative %q", got, "README.md")
	}
}

func TestReadToolRejectsOffsetPastEnd(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := NewReadTool(root).Execute(testContext(), map[string]any{
		"path":   "a.go",
		"offset": 99.0,
	})
	if !result.IsError {
		t.Fatal("expected an error for an offset past the end of the file")
	}
	if !strings.Contains(result.Text, "past the end") {
		t.Errorf("error = %q, want a past-the-end message", result.Text)
	}
}

// A timestamp-sized offset must be rejected from file metadata, before the
// file is read, and the error must name the file whose size was checked.
// The live failure cost a full read of styles.css and 57s of the turn to
// learn that the offset was absurd.
func TestReadToolRejectsAbsurdOffsetFromMetadata(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "styles.css"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := NewReadTool(root).Execute(testContext(), map[string]any{
		"path":   "styles.css",
		"offset": 1361677760000000.0,
	})
	if !result.IsError {
		t.Fatal("expected an error for an absurd offset")
	}
	for _, want := range []string{"past the end", `"styles.css"`, "8 bytes", "offset=1"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("error = %q, want it to contain %q", result.Text, want)
		}
	}
}

// The metadata bound must not turn an empty file's own "is empty" result
// into a page error: it has zero bytes and one valid offset.
func TestReadToolKeepsEmptyFileResult(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "empty.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	result := NewReadTool(root).Execute(testContext(), map[string]any{"path": "empty.md", "offset": 1.0})
	if result.IsError {
		t.Fatalf("error = %q, want the empty-file result", result.Text)
	}
	if !strings.Contains(result.Text, "is empty") {
		t.Fatalf("text = %q, want the empty file named", result.Text)
	}
}

// Invocation and target faults are request-level: the capability stays
// available and another argument or target remains eligible. Without these
// labels an argument typo was recorded as a remote capability outage and
// locked every later read.
func TestReadToolClassifiesInvocationAndTargetFaults(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		args  map[string]any
		class string
	}{
		{"offset past the end", map[string]any{"path": "a.go", "offset": 99.0}, agent.ToolFailureInvalidArgument},
		{"absurd offset", map[string]any{"path": "a.go", "offset": 1361677760000000.0}, agent.ToolFailureInvalidArgument},
		{"directory", map[string]any{"path": "sub"}, agent.ToolFailureInvalidTarget},
	}
	for _, c := range cases {
		result := NewReadTool(root).Execute(testContext(), c.args)
		if !result.IsError {
			t.Fatalf("%s: expected an error", c.name)
		}
		if result.FailureClass != c.class {
			t.Fatalf("%s: class = %q, want %q", c.name, result.FailureClass, c.class)
		}
		if !result.Rejected() {
			t.Fatalf("%s: class %q is not request-level", c.name, result.FailureClass)
		}
	}
}

func TestReadToolReportsDirectoryAndMissingFile(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "a.go"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tool := NewReadTool(root)
	result := tool.Execute(testContext(), map[string]any{"path": "sub"})
	if !result.IsError {
		t.Error("expected a directory to be rejected")
	}
	if !strings.Contains(result.Text, "a.go") {
		t.Errorf("directory error should list entries, got %q", result.Text)
	}
	missing := tool.Execute(testContext(), map[string]any{"path": "missing.go"})
	if !missing.IsError {
		t.Error("expected a missing file to be rejected")
	}
	if !missing.ObservedAbsence {
		t.Error("a missing file is an absence observation, not an unrecovered failure")
	}
}

func TestReadToolRefusesPathsOutsideRoot(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := NewReadTool(root).Execute(testContext(), map[string]any{"path": outside})
	if !result.IsError {
		t.Fatal("expected a path outside the root to be rejected")
	}
	if !strings.Contains(result.Text, "escapes") {
		t.Errorf("error = %q, want an escape message", result.Text)
	}
}

func TestReadToolHonoursCancellation(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := NewReadTool(root).Execute(agent.Context{Ctx: ctx}, map[string]any{"path": "a.go"})
	if !result.IsError {
		t.Fatal("expected a cancelled context to fail")
	}
}

func TestWriteToolCreatesFileAndParents(t *testing.T) {
	root := t.TempDir()
	result := NewWriteTool(root).Execute(testContext(), map[string]any{
		"path":    "nested/dir/a.go",
		"content": "package main\n",
	})
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Text)
	}

	data, err := os.ReadFile(filepath.Join(root, "nested", "dir", "a.go"))
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	if string(data) != "package main\n" {
		t.Errorf("contents = %q, want %q", data, "package main\n")
	}
}

// A mutation's evidence must be attributable to the same repository-relative
// path the contract names, even when the model used an absolute path.
func TestWriteToolReportsRepositoryRelativePathForAbsoluteArgument(t *testing.T) {
	root := t.TempDir()
	absolute := filepath.Join(root, "notes.md")

	result := NewWriteTool(root).Execute(testContext(), map[string]any{
		"path": absolute, "content": "hello\n",
	})
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Text)
	}
	details, ok := result.Details.(map[string]any)
	if !ok {
		t.Fatalf("Details = %T, want map[string]any", result.Details)
	}
	if got := details["path"]; got != "notes.md" {
		t.Fatalf("details path = %#v, want repository-relative %q", got, "notes.md")
	}
}

func TestWriteToolRequiresContent(t *testing.T) {
	root := t.TempDir()
	result := NewWriteTool(root).Execute(testContext(), map[string]any{"path": "a.go"})
	if !result.IsError {
		t.Fatal("expected a missing content argument to fail")
	}
	if !strings.Contains(result.Text, "content") {
		t.Errorf("error = %q, want a missing-content message", result.Text)
	}
}

func TestEditToolReplacesUniqueString(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.go")
	if err := os.WriteFile(path, []byte("package main\n\nfunc old() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := NewEditTool(root).Execute(testContext(), map[string]any{
		"path":       "a.go",
		"old_string": "func old() {}",
		"new_string": "func renamed() {}",
	})
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Text)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "func renamed() {}") {
		t.Errorf("file = %q, want the replacement", data)
	}
	if strings.Contains(string(data), "func old() {}") {
		t.Errorf("file = %q, still contains the original", data)
	}
}

func TestEditToolRefusesAmbiguousMatch(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.go")
	if err := os.WriteFile(path, []byte("x\nx\nx\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := NewEditTool(root).Execute(testContext(), map[string]any{
		"path":       "a.go",
		"old_string": "x",
		"new_string": "y",
	})
	if !result.IsError {
		t.Fatal("expected an ambiguous match to be refused")
	}
	if !strings.Contains(result.Text, "3 times") {
		t.Errorf("error = %q, want a count of 3", result.Text)
	}

	// Refusing must leave the file untouched.
	data, _ := os.ReadFile(path)
	if string(data) != "x\nx\nx\n" {
		t.Errorf("file was modified: %q", data)
	}
}

func TestEditToolRefusesMissingAndIdenticalStrings(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewEditTool(root)

	if result := tool.Execute(testContext(), map[string]any{
		"path": "a.go", "old_string": "absent", "new_string": "x",
	}); !result.IsError {
		t.Error("expected a missing old_string to fail")
	}

	if result := tool.Execute(testContext(), map[string]any{
		"path": "a.go", "old_string": "same", "new_string": "same",
	}); !result.IsError {
		t.Error("expected identical strings to fail")
	}

	if result := tool.Execute(testContext(), map[string]any{
		"path": "a.go", "old_string": "", "new_string": "x",
	}); !result.IsError {
		t.Error("expected an empty old_string to fail")
	}
}

func TestBashToolReturnsOutputAndExitCode(t *testing.T) {
	root := t.TempDir()
	result := NewBashTool(root).Execute(testContext(), map[string]any{"command": "echo hello"})
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Text)
	}
	if !strings.Contains(result.Text, "hello") {
		t.Errorf("text = %q, want the command output", result.Text)
	}
	if !strings.Contains(result.Text, "exit code 0") {
		t.Errorf("text = %q, want exit code 0", result.Text)
	}
}

func TestBashToolMarksNonZeroExitAsError(t *testing.T) {
	root := t.TempDir()
	result := NewBashTool(root).Execute(testContext(), map[string]any{
		"command": "echo out; echo err >&2; exit 3",
	})
	if !result.IsError {
		t.Fatal("expected a non-zero exit to be an error")
	}
	if !strings.Contains(result.Text, "out") || !strings.Contains(result.Text, "err") {
		t.Errorf("text = %q, want both stdout and stderr", result.Text)
	}
	if !strings.Contains(result.Text, "exit code 3") {
		t.Errorf("text = %q, want exit code 3", result.Text)
	}
}

// A search that finds nothing exits 1 and is a successful negative
// observation, not an unrecovered runtime failure. The result stays an error
// for the model, but completion and the failure ledger must not veto it.
func TestBashToolTreatsSearchNoMatchAsObservedAbsence(t *testing.T) {
	root := t.TempDir()
	result := NewBashTool(root).Execute(testContext(), map[string]any{
		"command": `grep -rn "needle" .`,
	})
	if !result.IsError {
		t.Fatal("absence must stay visible to the model as an error")
	}
	if !result.ObservedAbsence {
		t.Fatalf("grep no-match was not an absence observation: %+v", result)
	}
	if result.FailureClass != "" {
		t.Fatalf("failure class = %q, want none for an absence observation", result.FailureClass)
	}

	failed := NewBashTool(root).Execute(testContext(), map[string]any{"command": "false"})
	if !failed.IsError || failed.ObservedAbsence {
		t.Fatalf("a non-search exit 1 was recorded as absence: %+v", failed)
	}
	if failed.FailureClass != agent.ToolFailureCommand {
		t.Fatalf("failure class = %q, want %q", failed.FailureClass, agent.ToolFailureCommand)
	}
	if !failed.NegativeObservation() {
		t.Fatal("a completed non-zero command must be a negative observation, not a capability failure")
	}
}

// A recognised check that exits non-zero is the opposite of a benign command
// result: it contradicts the final state and must stay a hard failure.
func TestBashToolFailedCheckIsVerificationFailure(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/fail\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "fail_test.go"), []byte("package fail\n\nimport \"testing\"\n\nfunc TestFail(t *testing.T) { t.Fatal(\"boom\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := NewBashTool(root).Execute(testContext(), map[string]any{"command": "go test ./..."})
	if !result.IsError {
		t.Fatal("a failed check must be an error")
	}
	if result.FailureClass != agent.ToolFailureVerification {
		t.Fatalf("failure class = %q, want %q", result.FailureClass, agent.ToolFailureVerification)
	}
	if result.NegativeObservation() {
		t.Fatal("a failed verification must not be a negative observation")
	}
}

// git on an unborn branch exits 128 with no commits. That is a normal answer
// about the repository, not a runtime failure; it must not poison completion
// or make the shell look unavailable.
func TestBashToolGitWithoutCommitsIsANegativeObservation(t *testing.T) {
	root := t.TempDir()
	tool := NewBashTool(root)
	if result := tool.Execute(testContext(), map[string]any{"command": "git init -q"}); result.IsError {
		t.Fatalf("git init failed: %s", result.Text)
	}
	result := tool.Execute(testContext(), map[string]any{
		"command": "git status --short && git log --oneline -5",
	})
	if !result.IsError {
		t.Fatal("the command exited non-zero and must stay an error for the model")
	}
	if !result.NegativeObservation() {
		t.Fatalf("an unborn branch is an observation about the repository, not a runtime failure: %+v", result)
	}
	if result.FailureClass == agent.ToolFailureRuntime ||
		result.FailureClass == agent.ToolFailureVerification {
		t.Fatalf("failure class = %q, want an observation, not a capability failure", result.FailureClass)
	}
	if !strings.Contains(result.Text, "does not have any commits yet") {
		t.Fatalf("text = %q, want git's own explanation preserved", result.Text)
	}
}

// A bare non-zero exit with no absence or check classification is a completed
// command, not a runtime failure.
func TestBashToolNonZeroExitIsACompletedCommand(t *testing.T) {
	result := NewBashTool(t.TempDir()).Execute(testContext(), map[string]any{
		"command": "git log --oneline -5 2>/dev/null",
	})
	if !result.IsError {
		t.Fatal("the command exited non-zero and must stay an error for the model")
	}
	if result.FailureClass != agent.ToolFailureCommand {
		t.Fatalf("failure class = %q, want %q; text=%s", result.FailureClass, agent.ToolFailureCommand, result.Text)
	}
	if !result.NegativeObservation() {
		t.Fatal("a completed non-zero command must not be a capability failure")
	}
}

func TestBashToolTimesOut(t *testing.T) {
	root := t.TempDir()
	result := NewBashTool(root).Execute(testContext(), map[string]any{
		"command": "sleep 30",
		"timeout": 150.0,
	})
	if !result.IsError {
		t.Fatal("expected a timeout to be an error")
	}
	if !strings.Contains(result.Text, "timed out") {
		t.Errorf("text = %q, want a timeout message", result.Text)
	}
}

func TestBashToolRunsInRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "marker.txt"), []byte("here"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := NewBashTool(root).Execute(testContext(), map[string]any{"command": "cat marker.txt"})
	if !strings.Contains(result.Text, "here") {
		t.Errorf("text = %q, want the working directory to be root", result.Text)
	}
}

func TestBashToolTruncatesLargeOutput(t *testing.T) {
	root := t.TempDir()
	// Produce more output than the cap allows.
	result := NewBashTool(root).Execute(testContext(), map[string]any{
		"command": "head -c 100000 /dev/zero | tr '\\0' 'a'",
	})
	if !strings.Contains(result.Text, "truncated") {
		t.Errorf("text = %q, want a truncation notice", result.Text)
	}
	if len(result.Text) > BashMaxOutput+200 {
		t.Errorf("text length = %d, want at most %d", len(result.Text), BashMaxOutput+200)
	}
}

func TestToolSchemasRejectBadArguments(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name string
		tool agent.Tool
		args map[string]any
	}{
		{"read without path", NewReadTool(root), map[string]any{}},
		{"read with non-string path", NewReadTool(root), map[string]any{"path": 12.0}},
		{"write without content", NewWriteTool(root), map[string]any{"path": "a"}},
		{"edit without old_string", NewEditTool(root), map[string]any{"path": "a", "new_string": "b"}},
		{"bash with non-string command", NewBashTool(root), map[string]any{"command": 5.0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := agent.ValidateArgs(tc.tool, tc.args)
			if err == nil {
				t.Fatal("expected schema validation to fail")
			}
		})
	}
}

func TestToolApprovalTiers(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name string
		tool agent.Tool
		want agent.Tier
	}{
		{"read", NewReadTool(root), agent.TierRead},
		{"write", NewWriteTool(root), agent.TierWrite},
		{"edit", NewEditTool(root), agent.TierWrite},
		{"bash", NewBashTool(root), agent.TierExec},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.tool.Approval().Tier; got != tc.want {
				t.Errorf("tier = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBashToolIsExclusive(t *testing.T) {
	root := t.TempDir()
	if !NewBashTool(root).Exclusive(nil) {
		t.Error("bash must run alone")
	}
	if NewReadTool(root).Exclusive(nil) {
		t.Error("read should be shareable")
	}
}

func TestBashStreamsProgress(t *testing.T) {
	// A command that runs longer than the throttle interval must produce at
	// least one preview before it exits. Without streaming, a slow command
	// shows nothing at all until it finishes.
	root := t.TempDir()
	var (
		mu       sync.Mutex
		previews []string
	)
	ctx := agent.Context{
		Ctx: context.Background(),
		OnProgress: func(r agent.Result) {
			mu.Lock()
			previews = append(previews, r.Text)
			mu.Unlock()
		},
	}

	// Emit output, then sleep past the throttle window, then emit more.
	result := NewBashTool(root).Execute(ctx, map[string]any{
		"command": "echo first; sleep 0.4; echo last",
	})
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Text)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(previews) == 0 {
		t.Fatal("no progress previews were emitted for a command that ran for 0.4s")
	}
	// The previews must come from the command's own output.
	if !strings.Contains(strings.Join(previews, "\n"), "first") {
		t.Errorf("previews did not contain the command output: %v", previews)
	}
}

func TestBashWorksWithoutAProgressCallback(t *testing.T) {
	// The callback is optional; a caller with no UI must still get the output.
	root := t.TempDir()
	result := NewBashTool(root).Execute(testContext(), map[string]any{"command": "echo hello"})
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Text)
	}
	if !strings.Contains(result.Text, "hello") {
		t.Errorf("output = %q, want the command output", result.Text)
	}
}

func TestBashCombinesStdoutAndStderrInPreviews(t *testing.T) {
	// The final output interleaves both streams, so a preview must show both:
	// a preview carrying only one stream would not match what arrives at the
	// end, and the user would see output appear from nowhere.
	root := t.TempDir()
	var (
		mu       sync.Mutex
		previews []string
	)
	ctx := agent.Context{
		Ctx: context.Background(),
		OnProgress: func(r agent.Result) {
			mu.Lock()
			previews = append(previews, r.Text)
			mu.Unlock()
		},
	}

	// Write stderr, wait past the throttle window, then write stdout, so both
	// streams are guaranteed to be inside a single preview.
	result := NewBashTool(root).Execute(ctx, map[string]any{
		"command": "echo err >&2; sleep 0.4; echo out",
	})
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Text)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(previews) == 0 {
		t.Fatal("no previews were emitted")
	}
	// The latest preview carries everything written so far, which is what a
	// UI shows as the command runs.
	last := previews[len(previews)-1]
	if !strings.Contains(last, "err") {
		t.Errorf("stderr missing from the preview: %q", last)
	}
	if !strings.Contains(last, "out") {
		t.Errorf("stdout missing from the preview: %q", last)
	}
}

func TestEditToolAcceptANearMatchAndSaySo(t *testing.T) {
	// The value over strings.Replace: a model that mis-transcribes one
	// character of a long line gets the edit applied rather than a failure —
	// and it must be told the match was approximate.
	root := t.TempDir()
	real := "\tthis is a reasonably long line of source code here\n"
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte(real), 0o644); err != nil {
		t.Fatal(err)
	}

	result := NewEditTool(root).Execute(testContext(), map[string]any{
		"path":       "a.go",
		"old_string": "\tthis is a reasonably long line of source code herf",
		"new_string": "\treplaced",
	})
	if result.IsError {
		t.Fatalf("a near match was refused: %s", result.Text)
	}
	// The approximate match must be reported, or a later reader cannot tell
	// that the file holds slightly different text than was requested.
	if !strings.Contains(result.Text, "approximately") {
		t.Errorf("an approximate match was silent: %s", result.Text)
	}

	data, err := os.ReadFile(filepath.Join(root, "a.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "\treplaced") {
		t.Errorf("file = %q, want the replacement applied", data)
	}
}

func TestEditToolSuggestsTheClosestMatch(t *testing.T) {
	// A failed edit must offer a concrete suggestion: "not found" alone forces
	// the model to re-read the whole file to find what it got wrong.
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"),
		[]byte("\tthis is a reasonably long line of source code here\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := NewEditTool(root).Execute(testContext(), map[string]any{
		"path":       "a.go",
		"old_string": "\tthis is a reasonably long line of source code herf",
		"new_string": "\treplaced",
	})
	_ = result

	// A target that is genuinely unrelated must fail with a closest match.
	unrelated := NewEditTool(root).Execute(testContext(), map[string]any{
		"path":       "a.go",
		"old_string": "something completely different\n",
		"new_string": "\treplaced",
	})
	if !unrelated.IsError {
		t.Fatal("an unrelated target was accepted")
	}
	if !strings.Contains(unrelated.Text, "closest match") {
		t.Errorf("error = %q, want a closest-match suggestion", unrelated.Text)
	}
}

// A rejected edit reports the closest lines with their actual line numbers.
// The line number alone still leaves the model guessing what the file says,
// which is what produced repeated identical retries against a stale anchor.
func TestEditToolFailureIncludesNumberedSnippet(t *testing.T) {
	root := t.TempDir()
	body := "alpha\nconst theme = 'an-theme';\nomega\n"
	if err := os.WriteFile(filepath.Join(root, "a.js"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	result := NewEditTool(root).Execute(testContext(), map[string]any{
		"path":       "a.js",
		"old_string": "const theme = 'zz-theme';",
		"new_string": "const theme = 'an-theme';",
	})
	if !result.IsError {
		t.Fatalf("a stale anchor was accepted: %q", result.Text)
	}
	for _, want := range []string{
		"closest match was line 2",
		"1\talpha",
		"2\tconst theme = 'an-theme';",
		"3\tomega",
	} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("edit error missing %q:\n%s", want, result.Text)
		}
	}
}

func TestEditToolStillRefusesAnAmbiguousMatch(t *testing.T) {
	// Adding fuzzy matching must not weaken the ambiguity rule: guessing which
	// occurrence a model meant would silently corrupt the wrong line.
	root := t.TempDir()
	body := "alpha\nbeta\ngamma\nbeta\ndelta\n"
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	result := NewEditTool(root).Execute(testContext(), map[string]any{
		"path":       "a.go",
		"old_string": "beta",
		"new_string": "BETA",
	})
	if !result.IsError {
		t.Fatal("an ambiguous match was resolved")
	}
	if !strings.Contains(result.Text, "2 times") {
		t.Errorf("error = %q, want the occurrence count", result.Text)
	}

	// The file must be untouched.
	data, _ := os.ReadFile(filepath.Join(root, "a.go"))
	if string(data) != body {
		t.Errorf("the file was modified by a refused edit: %q", data)
	}
}

// A model names a submodule with cwd instead of spelling a shell `cd`. The
// command must actually run there, because a silently ignored working
// directory turns a correct invocation into a misleading failure.
func TestBashToolRunsInTheRequestedSubdirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "backend"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "backend", "go.mod"), []byte("module example.com/app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := NewBashTool(root).Execute(testContext(), map[string]any{
		"command": "cat go.mod", "cwd": "backend",
	})
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Text)
	}
	if !strings.Contains(result.Text, "module example.com/app") {
		t.Fatalf("command did not run in backend: %s", result.Text)
	}
}

// The per-call directory is still bounded by the workspace: a command may move
// down the tree, never out of it.
func TestBashToolRefusesCWDOutsideWorkspace(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	for _, cwd := range []string{"..", outside} {
		result := NewBashTool(root).Execute(testContext(), map[string]any{
			"command": "pwd", "cwd": cwd,
		})
		if !result.IsError {
			t.Fatalf("cwd %q was accepted: %s", cwd, result.Text)
		}
	}
}

// The runtime's own task state is not project source. A run that reads it
// spends turns re-deriving the objective and plan the runtime already injected,
// so the read surface names the reason and points back at the repository.
func TestReadToolRefusesProjectState(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".ohgo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".ohgo", "task.md"), []byte("objective: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := NewReadTool(root).Execute(testContext(), map[string]any{"path": ".ohgo/task.md"})
	if !result.IsError {
		t.Fatalf("task state was read as source: %q", result.Text)
	}
	if result.FailureClass != agent.ToolFailureInvalidTarget {
		t.Fatalf("failure class = %q, want %q", result.FailureClass, agent.ToolFailureInvalidTarget)
	}
	for _, want := range []string{"own task state", "must not be read or searched", "create/write the requested project files"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("error = %q, want %q", result.Text, want)
		}
	}

	readers := []struct {
		name string
		tool agent.Tool
		args map[string]any
	}{
		{name: "ls", tool: NewLsTool(root), args: map[string]any{"path": ".ohgo"}},
		{name: "glob", tool: NewGlobTool(root), args: map[string]any{"pattern": "*", "path": ".ohgo"}},
		{name: "grep", tool: NewGrepTool(root), args: map[string]any{"pattern": "objective", "path": ".ohgo/task.md"}},
	}
	for _, reader := range readers {
		got := reader.tool.Execute(testContext(), reader.args)
		if !got.IsError || got.FailureClass != agent.ToolFailureInvalidTarget {
			t.Fatalf("%s: error=%v class=%q, want the project-state refusal", reader.name, got.IsError, got.FailureClass)
		}
		if !strings.Contains(got.Text, "create/write the requested project files") {
			t.Fatalf("%s: guidance = %q, want the workspace-creation direction", reader.name, got.Text)
		}
	}
}

// Refusing the discard before the process starts keeps a model's "clean
// baseline" from deleting uncommitted work it was asked to complete.
func TestBashRefusesWorktreeDiscard(t *testing.T) {
	result := NewBashTool(t.TempDir()).Execute(testContext(), map[string]any{
		"command": "git checkout HEAD -- index.html styles.css",
	})
	if !result.IsError || !result.Refused {
		t.Fatalf("discard was allowed: error=%v refused=%v text=%q", result.IsError, result.Refused, result.Text)
	}
	if result.FailureClass != agent.ToolFailureAuthorization {
		t.Fatalf("failure class = %q, want %q", result.FailureClass, agent.ToolFailureAuthorization)
	}
	if !strings.Contains(result.Text, "discards uncommitted") {
		t.Fatalf("error = %q, want the discard reason", result.Text)
	}
}

// A past-the-end offset must name the correction and a real alternative. The
// live small-model failure repeated the same out-of-range offset on the same
// file; "396 lines" alone gave it nothing to change.
func TestReadToolPastEndNamesCorrectionAndSibling(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("<html></html>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "styles.css"), []byte("body{margin:0}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "logo.png"), []byte("not really a png"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := NewReadTool(root).Execute(testContext(), map[string]any{
		"path":   "index.html",
		"offset": 6.0, // past the single line, inside the byte size
	})
	if !result.IsError {
		t.Fatal("expected an error for an offset past the end of the file")
	}
	for _, want := range []string{"past the end", "1 lines", "offset=1", "other files here", "styles.css"} {
		if !strings.Contains(result.Text, want) {
			t.Errorf("error = %q, want it to contain %q", result.Text, want)
		}
	}
	if strings.Contains(result.Text, "logo.png") {
		t.Errorf("error = %q, want only text siblings named", result.Text)
	}
}
