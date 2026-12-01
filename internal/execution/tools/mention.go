package tools

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// isImagePath reports whether a name names a provider-supported image. The
// bytes are validated later by ReadWorkspaceImage.
func isImagePath(path string) bool {
	_, ok := ai.ImageMediaTypeForPath(path)
	return ok
}

// MentionPath is one workspace entry offered for "@" completion by the UI.
type MentionPath struct {
	// Path is the slash path relative to the workspace root.
	Path string
	// Dir reports whether the entry is a directory.
	Dir bool
}

// Mention bounds.
const (
	// MentionDefaultLimit caps the roster offered for "@" completion. The list
	// is a discovery aid, not a file index: a bounded, deterministic roster is
	// enough to complete a path, and an unbounded walk would stall the
	// composer on a large tree.
	MentionDefaultLimit = 2000
	// MentionTimeout bounds the walk. A partial roster is still useful — the
	// UI never claims it is complete — so the deadline truncates rather than
	// fails.
	MentionTimeout = 750 * time.Millisecond
)

// MentionFileMaxBytes caps the size of one file attached as "@" context. A
// reference is context, not a dump: a larger file is refused with an explicit
// error so the turn still proceeds rather than attaching a giant blob.
const MentionFileMaxBytes = 256 * 1024

// MentionImageMaxBytes caps one image reference sent as image input. The bound
// is the provider transport ceiling, not a context-window estimate: a larger
// image fails at the request boundary after the whole file is read, so it is
// refused before any bytes are attached.
const MentionImageMaxBytes = 20 * 1024 * 1024

// ReadWorkspaceImage reads one workspace-relative image for "@" image input.
//
// It resolves through resolvePath, so a reference cannot escape root by
// traversal or symlink. The extension names the expected format, but the bytes
// are sniffed before they become an image block: a text file with an image
// extension must not reach a model as pixels. Errors name the path as written.
func ReadWorkspaceImage(root, path string) (ai.ImageContent, error) {
	resolved, err := resolvePath(root, path)
	if err != nil {
		return ai.ImageContent{}, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return ai.ImageContent{}, err
	}
	if info.IsDir() {
		return ai.ImageContent{}, fmt.Errorf("%q is a directory, not an image", path)
	}
	if info.Size() == 0 {
		return ai.ImageContent{}, fmt.Errorf("%q is empty", path)
	}
	if info.Size() > MentionImageMaxBytes {
		return ai.ImageContent{}, fmt.Errorf("%q is %d bytes, over the %d-byte image limit", path, info.Size(), MentionImageMaxBytes)
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return ai.ImageContent{}, err
	}
	// The stat check above is not enough: the file can grow between stat and
	// read. The provider boundary cares about the bytes actually returned.
	if len(data) > MentionImageMaxBytes {
		return ai.ImageContent{}, fmt.Errorf("%q is over the %d-byte image limit", path, MentionImageMaxBytes)
	}
	mediaType, _, ok := sniffImageMediaType(data)
	if !ok {
		if named, image := rasterImageKind(path); image {
			return ai.ImageContent{}, fmt.Errorf("%q is a %s image; image input accepts PNG, JPEG, GIF, or WebP", path, named)
		}
		return ai.ImageContent{}, fmt.Errorf("%q is not a supported image (PNG, JPEG, GIF, or WebP)", path)
	}
	return ai.ImageContent{MediaType: mediaType, Data: data}, nil
}

// ReadWorkspaceFile reads one workspace-relative file for "@" context
// injection.
//
// It resolves through resolvePath, so a reference can never escape root by
// traversal or a symlink, and it refuses directories and files above
// MentionFileMaxBytes with an explicit error rather than returning partial
// content. Errors name the path as written, so the caller can cite the source
// the user typed rather than a resolved path they never saw.
func ReadWorkspaceFile(root, path string) (string, error) {
	resolved, err := resolvePath(root, path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%q is a directory", path)
	}
	// An image is not text. The turn pipeline attaches it through
	// ReadWorkspaceImage; a text reader must not send line-numbered pixels.
	if kind, image := rasterImageKind(path); image {
		return "", fmt.Errorf("%q is a %s image (%d bytes) and cannot be attached as text context; reference it with @ so it is sent as image input",
			path, kind, info.Size())
	}
	if info.Size() > MentionFileMaxBytes {
		return "", fmt.Errorf("%q is %d bytes, over the %d-byte context limit", path, info.Size(), MentionFileMaxBytes)
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return "", err
	}
	text := string(data)
	if !isTextContent(text) {
		return "", fmt.Errorf("%q is a binary file (%d bytes) and cannot be attached as text context", path, len(data))
	}
	return text, nil
}

// WorkspaceMentions walks root and returns up to limit entries for "@"
// completion, directories and files alike.
//
// It applies the same built-in, hidden, and .gitignore pruning the search
// tools use, so a reference surface cannot suggest a path the read tool would
// refuse. Paths are slash-relative to root and sorted, so the roster is
// deterministic across calls and independent of directory-read order.
func WorkspaceMentions(ctx context.Context, root string, limit int) []MentionPath {
	if limit <= 0 {
		limit = MentionDefaultLimit
	}
	ctx, cancel := context.WithTimeout(ctx, MentionTimeout)
	defer cancel()

	ignorer := newIgnorer(root, true)
	out := make([]MentionPath, 0, 64)
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			// A permission error or a vanished file is skipped, not fatal:
			// the rest of the tree is still worth offering.
			if path == root {
				return err
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return filepath.SkipAll
		default:
		}
		if path == root {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		name := entry.Name()
		if entry.IsDir() {
			if isBuiltInExclude(name) || isHidden(name) || ignorer.ignored(rel, true) {
				return filepath.SkipDir
			}
		} else if isHidden(name) {
			return nil
		} else if ignorer.ignored(rel, false) && !isImagePath(name) {
			// A screenshot is often gitignored while still being the artifact
			// the user is asking about. Images stay selectable; other ignored
			// files remain pruned so the roster does not become a secrets list.
			return nil
		}
		out = append(out, MentionPath{Path: rel, Dir: entry.IsDir()})
		if len(out) >= limit {
			return filepath.SkipAll
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
