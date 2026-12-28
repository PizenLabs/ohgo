package tools

import (
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/diff"
	"github.com/PizenLabs/ohgo/internal/edit"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
)

// Mutation preview helpers used by the execution layer and the security gate.
// They never execute; they only describe what would change.

func isTextContent(s string) bool {
	if strings.ContainsRune(s, '\x00') {
		return false
	}
	return utf8.ValidString(s)
}

func makePreview(path string, op agent.MutationOp, oldText, newText string, binary bool) agent.MutationPreview {
	p := agent.MutationPreview{
		Path:         path,
		Operation:    op,
		MutationType: op,
		Type:         op,
		Op:           op,
		Binary:       binary,
		Unsupported:  binary,
	}
	if binary {
		return p
	}
	d := diff.Unified(oldText, newText, 3)
	p.Diff = d
	p.Delta = d
	p.Content = d
	p.Text = d
	return p
}

func evidenceFromPreview(p agent.MutationPreview, result string) agent.MutationEvidence {
	e := agent.MutationEvidence{
		Path:         p.Path,
		Operation:    p.Operation,
		MutationType: p.MutationType,
		Type:         p.Type,
		Op:           p.Op,
		Result:       result,
		Status:       result,
		Binary:       p.Binary,
		Unsupported:  p.Unsupported,
	}
	e.Diff = p.Diff
	e.Delta = p.Delta
	e.Content = p.Content
	e.Text = p.Text
	return e
}

// MutationPreviewForTool is the package-level entry point used by the security
// gate, which does not hold a tool instance. hostRoot is the authorized
// workspace root and activeRoot is its transaction shadow when one is open.
func MutationPreviewForTool(toolName, hostRoot, activeRoot string, args map[string]any) (agent.MutationPreview, bool, error) {
	if strings.TrimSpace(activeRoot) == "" {
		activeRoot = hostRoot
	}
	switch toolName {
	case "write":
		return previewWrite(hostRoot, activeRoot, args)
	case "edit":
		return previewEdit(hostRoot, activeRoot, args)
	case "delete":
		return previewDelete(hostRoot, activeRoot, args)
	}
	return agent.MutationPreview{}, false, nil
}

// stagedMutationResultFields maps a file-tool write to transaction evidence
// when an active transaction shadow exists. A shadow write is staged, never a
// host mutation; the session records the path so commit and verification see
// the same candidate workspace.
func stagedMutationResultFields(
	session *agenttx.Session,
	active agenttx.ActiveTransaction,
	inTx bool,
	hostRoot, shadowRoot, relPath string,
	op agent.MutationOp,
) (mutates bool, staged []agent.StagedChange, txID string, outcome agent.TransactionOutcome) {
	if !inTx {
		return true, nil, "", ""
	}
	opName := "modify"
	switch op {
	case agent.MutationCreate:
		opName = "add"
	case agent.MutationDelete:
		opName = "delete"
	}
	if session != nil {
		session.ObservePath(active.TxID, relPath, opName)
	}
	return false, []agent.StagedChange{{
		Path:          relPath,
		Op:            opName,
		TransactionID: active.TxID,
		ShadowRoot:    shadowRoot,
		TypeChange:    agenttx.PathTypeChanged(hostRoot, shadowRoot, relPath, opName, false),
	}}, active.TxID, agent.TransactionActive
}

// mutationPaths returns the canonical file a single-path mutation tool targets.
// A malformed argument yields no path: Execute refuses the call before it can
// change anything, so there is nothing for the dispatcher to serialize.
func mutationPaths(hostRoot, activeRoot string, args map[string]any) []string {
	raw, err := pathArg(args)
	if err != nil {
		return nil
	}
	path, err := resolveWorkspacePath(hostRoot, activeRoot, raw)
	if err != nil {
		return nil
	}
	return []string{path}
}

// MutationPaths implements agent.MutationPathReporter.
func (t *WriteTool) MutationPaths(args map[string]any) []string {
	return mutationPaths(t.Root, workspaceRoot(t.Root, t.Transactions), args)
}

// MutationPaths implements agent.MutationPathReporter.
func (t *EditTool) MutationPaths(args map[string]any) []string {
	return mutationPaths(t.Root, workspaceRoot(t.Root, t.Transactions), args)
}

// MutationPaths implements agent.MutationPathReporter.
func (t *DeleteTool) MutationPaths(args map[string]any) []string {
	return mutationPaths(t.Root, workspaceRoot(t.Root, t.Transactions), args)
}

// WriteTool preview.
func (t *WriteTool) MutationPreview(args map[string]any) (agent.MutationPreview, bool, error) {
	return previewWrite(t.Root, workspaceRoot(t.Root, t.Transactions), args)
}

func previewWrite(hostRoot, activeRoot string, args map[string]any) (agent.MutationPreview, bool, error) {
	raw, err := pathArg(args)
	if err != nil {
		return agent.MutationPreview{}, true, err
	}
	content, err := strArg(args, "content", "")
	if err != nil {
		return agent.MutationPreview{}, true, err
	}
	if _, present := args["content"]; !present {
		return agent.MutationPreview{}, true, fmt.Errorf("missing required argument %q", "content")
	}
	path, err := resolveWorkspacePath(hostRoot, activeRoot, raw)
	if err != nil {
		return agent.MutationPreview{}, true, err
	}
	oldContent := ""
	op := agent.MutationCreate
	if data, err := os.ReadFile(path); err == nil {
		op = agent.MutationModify
		oldContent = string(data)
	} else if !os.IsNotExist(err) {
		return agent.MutationPreview{}, true, err
	}
	binary := !isTextContent(oldContent) || !isTextContent(content)
	return makePreview(raw, op, oldContent, content, binary), true, nil
}

// EditTool preview.
func (t *EditTool) MutationPreview(args map[string]any) (agent.MutationPreview, bool, error) {
	return previewEdit(t.Root, workspaceRoot(t.Root, t.Transactions), args)
}

func previewEdit(hostRoot, activeRoot string, args map[string]any) (agent.MutationPreview, bool, error) {
	raw, err := pathArg(args)
	if err != nil {
		return agent.MutationPreview{}, true, err
	}
	old, err := strArg(args, "old_string", "")
	if err != nil {
		return agent.MutationPreview{}, true, err
	}
	replacement, err := strArg(args, "new_string", "")
	if err != nil {
		return agent.MutationPreview{}, true, err
	}
	if _, present := args["old_string"]; !present {
		return agent.MutationPreview{}, true, fmt.Errorf("missing required argument %q", "old_string")
	}
	if _, present := args["new_string"]; !present {
		return agent.MutationPreview{}, true, fmt.Errorf("missing required argument %q", "new_string")
	}
	if old == "" {
		return agent.MutationPreview{}, true, fmt.Errorf("old_string must not be empty")
	}
	if old == replacement {
		return agent.MutationPreview{}, true, fmt.Errorf("old_string and new_string are identical")
	}
	path, err := resolveWorkspacePath(hostRoot, activeRoot, raw)
	if err != nil {
		return agent.MutationPreview{}, true, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return agent.MutationPreview{}, true, err
	}
	original := string(data)
	found := edit.Find(original, old, edit.Options{AllowFuzzy: true})
	if found.Matched == nil {
		return agent.MutationPreview{}, true, editMatchError(raw, original, found)
	}
	updated, _, err := edit.Apply(original, *found.Matched, replacement)
	if err != nil {
		return agent.MutationPreview{}, true, err
	}
	binary := !isTextContent(original) || !isTextContent(updated)
	return makePreview(raw, agent.MutationModify, original, updated, binary), true, nil
}

// DeleteTool preview.
func (t *DeleteTool) MutationPreview(args map[string]any) (agent.MutationPreview, bool, error) {
	return previewDelete(t.Root, workspaceRoot(t.Root, t.Transactions), args)
}

func previewDelete(hostRoot, activeRoot string, args map[string]any) (agent.MutationPreview, bool, error) {
	raw, err := pathArg(args)
	if err != nil {
		return agent.MutationPreview{}, true, err
	}
	path, err := resolveWorkspacePath(hostRoot, activeRoot, raw)
	if err != nil {
		return agent.MutationPreview{}, true, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return agent.MutationPreview{}, true, err
	}
	original := string(data)
	binary := !isTextContent(original)
	return makePreview(raw, agent.MutationDelete, original, "", binary), true, nil
}

// Alias methods for callers that use a different name.
func (t *WriteTool) PreviewMutation(args map[string]any) (agent.MutationPreview, bool, error) {
	return t.MutationPreview(args)
}
func (t *EditTool) PreviewMutation(args map[string]any) (agent.MutationPreview, bool, error) {
	return t.MutationPreview(args)
}
func (t *DeleteTool) PreviewMutation(args map[string]any) (agent.MutationPreview, bool, error) {
	return t.MutationPreview(args)
}

// Type aliases and constants for callers that use the tools package's own
// vocabulary.
type MutationOp = agent.MutationOp
type MutationPreview = agent.MutationPreview
type MutationEvidence = agent.MutationEvidence

const (
	MutationCreate = agent.MutationCreate
	MutationModify = agent.MutationModify
	MutationDelete = agent.MutationDelete
)

var _ = evidenceFromPreview
var _ = strings.Contains
var _ = fmt.Sprintf
