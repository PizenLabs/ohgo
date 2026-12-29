package task

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// fileHash returns the SHA-256 of a file's content, or the empty string when
// the path cannot be read.
func fileHash(root, rel string) string {
	if root == "" || strings.TrimSpace(rel) == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// captureSourceHashes records the current hash of every target file named by
// the task's pre-run snapshot. It runs at a review boundary so a later resume
// can detect workspace drift before the model edits a stale anchor.
func captureSourceHashes(t Task) map[string]string {
	if t.Snapshot == nil || t.Snapshot.Root == "" {
		return nil
	}
	hashes := map[string]string{}
	for _, entry := range t.Snapshot.Entries {
		for _, file := range entry.Files {
			path := strings.TrimSpace(file.Path)
			if path == "" {
				continue
			}
			if hash := fileHash(t.Snapshot.Root, path); hash != "" {
				hashes[path] = hash
			}
		}
	}
	if len(hashes) == 0 {
		return nil
	}
	return hashes
}

// sourceDrift compares the recorded review-boundary hashes with the live
// workspace and returns a deterministic list of drifted target paths.
func sourceDrift(t Task) []string {
	if len(t.SourceHashes) == 0 || t.Snapshot == nil || t.Snapshot.Root == "" {
		return nil
	}
	paths := make([]string, 0, len(t.SourceHashes))
	for path := range t.SourceHashes {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var drift []string
	for _, path := range paths {
		current := fileHash(t.Snapshot.Root, path)
		expected := t.SourceHashes[path]
		switch {
		case current == "":
			drift = append(drift, path+" (missing)")
		case current != expected:
			drift = append(drift, path+" (changed)")
		}
	}
	return drift
}

// rearmResumedBoundary clears stale control-plane boundary state and
// re-validates the review-time source hashes before a resumed turn runs.
//
// It returns the drifted target paths (empty when the workspace matches) so
// the caller can report the discrepancy without blocking the human's explicit
// resume.
func (c *Controller) rearmResumedBoundary(now time.Time) []string {
	drift := sourceDrift(c.task)
	if c.evidence != nil {
		c.evidence.RearmAfterResume()
	}
	c.task.SourceHashes = nil
	c.auditMu.Lock()
	c.audit = ""
	c.lastReport = agent.ProjectionReport{}
	c.hasReport = false
	c.auditMu.Unlock()
	summary := "resumed with a re-armed tool surface and cleared stale boundary state"
	if len(drift) > 0 {
		summary = "source files changed since the review boundary: " + strings.Join(drift, ", ") + "; boundary re-armed"
	}
	c.task.AppendEventIfChanged(TimelineEvent{
		At:      now,
		Kind:    TimelineCheckpoint,
		Role:    c.role,
		Status:  string(c.task.Status),
		Summary: summary,
	})
	return drift
}
