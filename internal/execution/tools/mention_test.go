package tools

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWorkspaceMentionsPrunesAndSorts pins the roster contract: the walk
// offers directories and files, honours the built-in and hidden pruning, keeps
// ignored images selectable because a screenshot may be the user's evidence,
// prunes other ignored files, and returns a deterministic sorted list.
func TestWorkspaceMentionsPrunesAndSorts(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"main.go":             "package main",
		"b.go":                "package main",
		"pkg/util.go":         "package pkg",
		"node_modules/dep.go": "ignored",
		".hidden.go":          "hidden",
		"skipped.log":         "ignored by rule",
		"secret.txt":          "ignored, not an image",
		"Screenshot.png":      "\x89PNG\r\n\x1a\n",
		".gitignore":          "*.log\n*.txt\n*.png\n",
	})

	got := WorkspaceMentions(context.Background(), root, 0)
	var paths []string
	dirs := map[string]bool{}
	for _, p := range got {
		paths = append(paths, p.Path)
		if p.Dir {
			dirs[p.Path] = true
		}
	}
	want := []string{"Screenshot.png", "b.go", "main.go", "pkg", "pkg/util.go"}
	if len(paths) != len(want) {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("paths = %v, want %v", paths, want)
		}
	}
	if !dirs["pkg"] {
		t.Error("the directory entry was not marked as a directory")
	}
	if dirs["main.go"] {
		t.Error("a file was marked as a directory")
	}
}

// TestWorkspaceMentionsRespectsLimit proves the roster is bounded: a large
// tree returns at most the requested number of entries.
func TestWorkspaceMentionsRespectsLimit(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"a.go": "a",
		"b.go": "b",
		"c.go": "c",
	})
	got := WorkspaceMentions(context.Background(), root, 2)
	if len(got) != 2 {
		t.Fatalf("len = %d, want the requested cap of 2", len(got))
	}
}

// TestReadWorkspaceFileReadsInsideRoot proves a referenced file is returned
// verbatim while a traversal outside the workspace is refused.
func TestReadWorkspaceFileReadsInsideRoot(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"pkg/util.go": "package pkg"})

	got, err := ReadWorkspaceFile(root, "pkg/util.go")
	if err != nil {
		t.Fatalf("ReadWorkspaceFile: %v", err)
	}
	if got != "package pkg" {
		t.Fatalf("content = %q, want the file's bytes", got)
	}
	if _, err := ReadWorkspaceFile(root, "../escape.go"); err == nil {
		t.Fatal("a traversal outside the workspace was read, want an error")
	}
}

// TestReadWorkspaceFileRefusesDirectoryAndOversize proves a reference that has
// no file content to attach fails explicitly instead of returning something the
// model would misread.
func TestReadWorkspaceFileRefusesDirectoryAndOversize(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"pkg/util.go": "package pkg",
		"big.txt":     strings.Repeat("x", MentionFileMaxBytes+1),
	})
	if _, err := ReadWorkspaceFile(root, "pkg"); err == nil {
		t.Fatal("reading a directory succeeded, want an error")
	}
	if _, err := ReadWorkspaceFile(root, "big.txt"); err == nil {
		t.Fatal("an oversized file was read, want an error")
	}
}

// A binary attachment has no text to attach. Returning its bytes would send
// the model line-numbered noise; the reference must fail explicitly instead.
func TestReadWorkspaceFileRefusesBinary(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"payload.bin": "\x00\x01\x02\x03",
	})
	if _, err := ReadWorkspaceFile(root, "payload.bin"); err == nil {
		t.Fatal("a binary file was attached as text, want an error")
	}
}

// An image is not text context, even when a text reader is installed. The
// refusal must route it to the image seam instead of proposing OCR.
func TestReadWorkspaceFileRoutesImageToImageInput(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"Screenshot.png": "\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", MentionFileMaxBytes),
	})
	_, err := ReadWorkspaceFile(root, "Screenshot.png")
	if err == nil {
		t.Fatal("an image was attached as text context, want an error")
	}
	message := err.Error()
	for _, want := range []string{"PNG image", "cannot be attached as text", "sent as image input"} {
		if !strings.Contains(message, want) {
			t.Fatalf("error = %q, want it to contain %q", message, want)
		}
	}
}

// A referenced image is validated by its bytes, not its extension, and becomes
// the provider image block the model can actually observe.
func TestReadWorkspaceImageReturnsSupportedImage(t *testing.T) {
	root := t.TempDir()
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	if err := os.WriteFile(filepath.Join(root, "Screenshot.png"), png, 0o644); err != nil {
		t.Fatal(err)
	}
	image, err := ReadWorkspaceImage(root, "Screenshot.png")
	if err != nil {
		t.Fatalf("ReadWorkspaceImage: %v", err)
	}
	if image.MediaType != "image/png" || !bytes.Equal(image.Data, png) {
		t.Fatalf("image = %s with %d bytes, want image/png and the file bytes", image.MediaType, len(image.Data))
	}
}

// A file with an image extension but text bytes is not an image block. Sending
// it would make the model interpret garbage as pixels.
func TestReadWorkspaceImageRejectsSpoofedBytes(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"fake.png": "not an image"})
	if _, err := ReadWorkspaceImage(root, "fake.png"); err == nil {
		t.Fatal("a spoofed image was accepted")
	}
}

// A user reference cannot read outside the workspace through the image seam.
func TestReadWorkspaceImageRefusesTraversal(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"huge.png": "x"})
	if _, err := ReadWorkspaceImage(root, "../escape.png"); err == nil {
		t.Fatal("a traversal outside the workspace was read, want an error")
	}
}
