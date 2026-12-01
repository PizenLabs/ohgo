package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A headless @ image reference reaches the model as an image block. The TUI
// and the one-shot path share the resolver, so this pins the surface that runs
// in automation and benchmark runs.
func TestResolveTurnMentionsAttachesImage(t *testing.T) {
	root := t.TempDir()
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	if err := os.WriteFile(filepath.Join(root, "Screenshot.png"), png, 0o644); err != nil {
		t.Fatal(err)
	}
	user, context := resolveTurnMentions(root, `see @Screenshot.png`, ai.Model{
		Provider: "p", ID: "vision", InputModalities: []string{"text", "image"},
	}, func(string) {})
	if len(user.Images) != 1 || user.Images[0].MediaType != "image/png" {
		t.Fatalf("images = %+v, want the referenced image", user.Images)
	}
	if context != "" {
		t.Fatalf("context = %q, want no text block for an image", context)
	}
}

// A text-only model is never handed pixels. The warning is the user's only
// truthful record that the attachment did not happen.
func TestResolveTurnMentionsWithholdsImageFromTextOnlyModel(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Screenshot.png"),
		[]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	user, _ := resolveTurnMentions(root, `see @Screenshot.png`, ai.Model{
		Provider: "p", ID: "text-only", InputModalities: []string{"text"},
	}, func(warning string) { warnings = append(warnings, warning) })
	if len(user.Images) != 0 {
		t.Fatalf("images = %+v, want none for a text-only model", user.Images)
	}
	joined := strings.Join(warnings, "\n")
	if !strings.Contains(joined, "Screenshot.png") || !strings.Contains(joined, "does not accept image input") {
		t.Fatalf("warnings = %v, want the withheld reference named", warnings)
	}
}

// A text reference remains context bytes, not an image attachment.
func TestResolveTurnMentionsAttachesText(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("sentinel"), 0o644); err != nil {
		t.Fatal(err)
	}
	user, context := resolveTurnMentions(root, `read @note.txt`, ai.Model{Provider: "p", ID: "text"}, func(string) {})
	if len(user.Images) != 0 {
		t.Fatalf("images = %+v, want none", user.Images)
	}
	if !strings.Contains(context, "sentinel") {
		t.Fatalf("context = %q, want the referenced bytes", context)
	}
}
