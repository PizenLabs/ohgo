package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// TestProjectCardReachesSessionPrompt proves the production composition path
// carries the card to the provider: buildLoop builds the system prompt, the
// card fields appear with provenance, and the orientation-only boundary is
// present so the card cannot be read as behavioral proof.
func TestProjectCardReachesSessionPrompt(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example/widget\n\ngo 1.24\n")
	write("README.md", "# Widget\n\nA small sample CLI that checks widgets.\n")
	write("cmd/widget/main.go", "package main\n\nfunc main() {}\n")

	server := newRecordingServer(t, ackStreamWire)
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)

	opts := options{
		root:        root,
		model:       catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		settings:    config.Default(),
		autoApprove: true,
	}
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	if _, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "hello"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if server.count() != 1 {
		t.Fatalf("requests = %d, want 1", server.count())
	}
	body := server.last()
	for _, want := range []string{
		"# Project Card",
		"orientation, not proof",
		"Name: widget",
		"metadata: go.mod",
		"A small sample CLI that checks widgets.",
		"observed: README.md",
		"Languages: Go",
		"Entry points: cmd/widget/main.go",
		"verify in source or a check before claiming behavior",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("provider request missing %q:\n%s", want, body)
		}
	}
}

// TestProjectCardBenchmarkControlOmitsCard proves the live benchmark's
// control arm removes only the card block: the production prompt for the
// same fixture still exists, but no Project Card reaches the provider.
func TestProjectCardBenchmarkControlOmitsCard(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example/widget\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"),
		[]byte("# Widget\n\nA small sample CLI that checks widgets.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	server := newRecordingServer(t, ackStreamWire)
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)
	opts := options{
		root:                   root,
		model:                  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		settings:               config.Default(),
		autoApprove:            true,
		benchmarkNoProjectCard: true,
	}
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	if _, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "hello"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	body := server.last()
	if strings.Contains(body, "# Project Card") || strings.Contains(body, "orientation, not proof") {
		t.Fatalf("benchmark control arm carried a Project Card:\n%s", body)
	}
	if !strings.Contains(body, "Working directory:") {
		t.Fatalf("benchmark control arm lost the normal environment prompt:\n%s", body)
	}
}

// TestProjectCardStaysStableAcrossTurns proves the card is session-start
// orientation, not per-turn state: two turns of one session carry the same
// card block instead of regenerating or dropping it.
func TestProjectCardStaysStableAcrossTurns(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example/widget\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"),
		[]byte("# Widget\n\nA stable orientation fixture.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	server := newRecordingServer(t, ackStreamWire)
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)
	opts := options{
		root:        root,
		model:       catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		settings:    config.Default(),
		autoApprove: true,
	}
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	for turn := range 2 {
		if _, err := loop.Run(context.Background(),
			[]agent.Message{agent.UserMessage{Text: "hello"}}); err != nil {
			t.Fatalf("Run turn %d: %v", turn+1, err)
		}
	}
	if server.count() != 2 {
		t.Fatalf("requests = %d, want 2", server.count())
	}
	server.mu.Lock()
	bodies := append([]string(nil), server.bodies...)
	server.mu.Unlock()
	for index, body := range bodies {
		for _, want := range []string{
			"# Project Card — session-start orientation, not proof",
			"Name: widget",
			"A stable orientation fixture.",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("turn %d request missing %q", index+1, want)
			}
		}
	}
}
