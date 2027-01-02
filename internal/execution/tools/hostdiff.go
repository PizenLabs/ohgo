package tools

// Host-mutation diff capture for the native shell path.
//
// A host `cat > file << 'HTML'` runs outside agent-tx, so no transaction
// preview exists. The transcript still needs a reviewable diff instead of an
// uncoloured heredoc body, so the bash tool snapshots the deterministic write
// targets before the command and computes their unified diff afterwards.
// Bounded to a handful of text files; anything larger stays visible as raw
// stdout.

import (
	"os"
	"sort"
	"strings"

	"github.com/PizenLabs/ohgo/internal/diff"
)

const (
	hostDiffMaxFiles     = 8
	hostDiffFileLimit    = 512 * 1024
	hostDiffContextLines = 3
)

// hostFileSnapshot is one target's text before the command (or its absence).
type hostFileSnapshot struct {
	text   string
	exists bool
}

// hostMutationSnapshot is the pre-command state of the tracked targets.
type hostMutationSnapshot struct {
	paths []string
	files map[string]hostFileSnapshot
}

// hostDiffResult is the bounded unified diff the command produced.
type hostDiffResult struct {
	text      string
	paths     []string
	operation string
}

// snapshotHostMutation captures the text of each deterministic write target.
// It returns nil when no target can be snapshotted, so the common case pays
// nothing and the caller stays on the raw stdout body.
func snapshotHostMutation(root string, paths []string) *hostMutationSnapshot {
	if root == "" || len(paths) == 0 || len(paths) > hostDiffMaxFiles {
		return nil
	}
	ordered := append([]string(nil), paths...)
	sort.Strings(ordered)
	snap := &hostMutationSnapshot{files: make(map[string]hostFileSnapshot, len(ordered))}
	for _, rel := range ordered {
		file, ok := readHostSnapshotFile(root, rel)
		if !ok {
			continue
		}
		snap.paths = append(snap.paths, rel)
		snap.files[rel] = file
	}
	if len(snap.paths) == 0 {
		return nil
	}
	return snap
}

// readHostSnapshotFile reads one bounded text target. A missing file is a
// valid snapshot (the command may create it); a directory, oversized file, or
// unreadable path is skipped.
func readHostSnapshotFile(root, rel string) (hostFileSnapshot, bool) {
	resolved, err := resolvePath(root, rel)
	if err != nil {
		return hostFileSnapshot{}, false
	}
	info, err := os.Stat(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return hostFileSnapshot{}, true
		}
		return hostFileSnapshot{}, false
	}
	if info.IsDir() || info.Size() > hostDiffFileLimit {
		return hostFileSnapshot{}, false
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return hostFileSnapshot{}, false
	}
	return hostFileSnapshot{text: string(data), exists: true}, true
}

// hostMutationDiff computes the unified diff for every target whose content
// changed. Binary or unreadable results are skipped; the diff stays bounded by
// the snapshot limits above.
func hostMutationDiff(root string, snap *hostMutationSnapshot) hostDiffResult {
	if snap == nil || len(snap.paths) == 0 {
		return hostDiffResult{}
	}
	var out strings.Builder
	var changed []string
	operation := ""
	for _, rel := range snap.paths {
		before := snap.files[rel]
		after, ok := readHostSnapshotFile(root, rel)
		if !ok {
			continue
		}
		if before.exists == after.exists && before.text == after.text {
			continue
		}
		if !isTextContent(before.text) || !isTextContent(after.text) {
			continue
		}
		body := diff.Unified(before.text, after.text, hostDiffContextLines)
		if strings.TrimSpace(body) == "" {
			continue
		}
		op := "MODIFY"
		switch {
		case !before.exists:
			op = "CREATE"
		case !after.exists:
			op = "DELETE"
		}
		if operation == "" {
			operation = op
		} else {
			operation = "MODIFY"
		}
		out.WriteString("diff --git a/")
		out.WriteString(rel)
		out.WriteString(" b/")
		out.WriteString(rel)
		out.WriteString("\n--- a/")
		out.WriteString(rel)
		out.WriteString("\n+++ b/")
		out.WriteString(rel)
		out.WriteString("\n")
		out.WriteString(strings.TrimRight(body, "\n"))
		out.WriteString("\n")
		changed = append(changed, rel)
	}
	return hostDiffResult{text: out.String(), paths: changed, operation: operation}
}
