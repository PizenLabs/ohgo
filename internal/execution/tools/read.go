package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/edit"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
)

// Preview limits shared by the read tool and its tests.
const (
	// ReadMaxLines caps how many lines one call returns.
	ReadMaxLines = 2000
	// ReadMaxLineLength caps the width of one rendered line.
	ReadMaxLineLength = 2000
	// ReadDefaultLimit is the line budget when the model does not pick one.
	ReadDefaultLimit = 2000
)

// ReadTool reads a file with line numbers.
type ReadTool struct {
	Base
	// Root bounds every read.
	Root string
	// Transactions, when active, supplies the transaction shadow this read
	// observes.
	Transactions *agenttx.Session
}

// NewReadTool returns a read tool rooted at root.
func NewReadTool(root string) *ReadTool {
	tool := &ReadTool{Root: root}
	tool.Base = NewBase("read",
		"Read a file and return its contents with 1-based line numbers. "+
			"Use offset to page through a large file.",
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Path to the file, absolute or relative to the working directory.",
				},
				"offset": map[string]any{
					"type": "integer",
					// The line/byte distinction is the mistake a small model
					// actually made: it passed a file's byte size as the line
					// offset. Naming both units here is cheaper than one failed
					// call and a refusal.
					"description": "1-based line number to start from, not a byte offset. Defaults to 1.",
					"minimum":     1.0,
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum number of lines to return.",
					"minimum":     1.0,
					"maximum":     float64(ReadMaxLines),
				},
			},
			"required": []string{"path"},
		},
		agent.Approval{Tier: agent.TierRead},
	)
	tool.SetGroup(ToolGroupFileOperations)
	return tool
}

// Execute implements agent.Tool.
func (t *ReadTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.ErrorResult("%v", err)
	}

	raw, err := pathArg(args)
	if err != nil {
		return argumentError("%v", err)
	}
	root := workspaceRoot(t.Root, t.Transactions)
	path, err := resolveWorkspacePath(t.Root, root, raw)
	if err != nil {
		return targetError("resolve path: %v", err)
	}
	if isProjectState(root, path) {
		return targetError("%s is this run's own task state (objective, plan, progress), not project source; "+
			"it is already part of your context. Read the project files the change needs instead.", raw)
	}

	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return absenceResult("stat %q: %v", raw, err)
		}
		return targetError("stat %q: %v", raw, err)
	}
	if info.IsDir() {
		entries, readErr := os.ReadDir(path)
		if readErr != nil {
			return targetError("%q is a directory, not a file", raw)
		}
		if len(entries) == 0 {
			return targetError("%q is an empty directory, not a file", raw)
		}
		names := make([]string, 0, len(entries))
		for i, entry := range entries {
			if i >= 50 {
				break
			}
			name := entry.Name()
			if entry.IsDir() {
				name += "/"
			}
			names = append(names, name)
		}
		suffix := ""
		if len(entries) > len(names) {
			suffix = fmt.Sprintf(" … (%d entries total)", len(entries))
		}
		return targetError("%q is a directory, not a file; entries: %s%s",
			raw, strings.Join(names, ", "), suffix)
	}

	offset, err := intArg(args, "offset", 1)
	if err != nil {
		return argumentError("%v", err)
	}
	limit, err := intArg(args, "limit", ReadDefaultLimit)
	if err != nil {
		return argumentError("%v", err)
	}
	if offset < 1 {
		return argumentError("offset must be >= 1, got %d", offset)
	}
	if limit < 1 {
		return argumentError("limit must be >= 1, got %d", limit)
	}
	if limit > ReadMaxLines {
		limit = ReadMaxLines
	}
	// No file has more lines than bytes, so an offset beyond the byte size is
	// already past the end. Reject it from metadata instead of reading and
	// splitting the file: a model that emitted a timestamp-sized number as an
	// offset otherwise paid the whole file cost to learn the same fact, and
	// the message can name the size it knows.
	// An empty file has no line to page to and keeps its own "is empty"
	// result below; a non-regular file's size says nothing about its content.
	if info.Mode().IsRegular() && info.Size() > 0 && int64(offset) > info.Size() {
		return argumentError("offset %d is past the end of %q (%d bytes); pass offset=1 to read from the start%s",
			offset, raw, info.Size(), siblingHint(path, raw))
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return absenceResult("read %q: %v", raw, err)
		}
		return targetError("read %q: %v", raw, err)
	}
	if len(data) == 0 {
		return agent.Result{Text: fmt.Sprintf("%s is empty.", raw), Useless: true}
	}
	if kind, image := rasterImageKind(raw); image {
		return targetError("%s", imageInputRefusal(raw, kind, len(data)))
	}
	// A binary file is not text. Returning the bytes with line numbers invites
	// a model to interpret noise; name the file's kind and let it choose a
	// text source or an observable check instead.
	text := string(data)
	if !isTextContent(text) {
		return targetError("%s is a binary file (%d bytes); the read tool returns text only. Use a text source or verify the rendered result instead.", raw, len(data))
	}

	lines := strings.Split(text, "\n")
	// A trailing newline produces a final empty element that is not a line.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	total := len(lines)
	start := offset - 1
	if start >= total {
		return argumentError("offset %d is past the end of %q (%d lines); pass offset=1 to read from the start%s",
			offset, raw, total, siblingHint(path, raw))
	}
	end := min(start+limit, total)

	var sb strings.Builder
	for i := start; i < end; i++ {
		if err := checkCancelled(ctx.Ctx); err != nil {
			return agent.ErrorResult("%v", err)
		}
		line := lines[i]
		if len([]rune(line)) > ReadMaxLineLength {
			runes := []rune(line)
			line = string(runes[:ReadMaxLineLength]) + "… [truncated]"
		}
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "%d\t%s", i+1, line)
	}

	if end < total {
		fmt.Fprintf(&sb, "\n\n[showing lines %d-%d of %d]", start+1, end, total)
	}

	return agent.Result{
		Text: sb.String(),
		Details: map[string]any{
			"path":       repositoryPath(root, path, raw),
			"offset":     offset,
			"limit":      limit,
			"totalLines": total,
		},
	}
}

// siblingHint names other text files beside a failed target. The read tool
// already knows the directory; one bounded listing turns a dead end into a
// concrete alternative without the model planning a survey. It is guidance,
// never evidence: the sibling still has to be read.
func siblingHint(resolved, raw string) string {
	entries, err := os.ReadDir(filepath.Dir(resolved))
	if err != nil {
		return ""
	}
	base := filepath.Base(resolved)
	names := make([]string, 0, 3)
	for _, entry := range entries {
		if len(names) == 3 {
			break
		}
		name := entry.Name()
		if name == base || entry.IsDir() || strings.HasPrefix(name, ".") || !agent.IsTextFilePath(name) {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return ""
	}
	return "; other files here: " + joinChoices(names)
}

// WriteTool writes a file, replacing its contents.
type WriteTool struct {
	Base
	// Root bounds every write.
	Root string
	// Transactions, when active, routes writes into the transaction shadow
	// and records them as staged rather than host mutations.
	Transactions *agenttx.Session
}

// NewWriteTool returns a write tool rooted at root.
func NewWriteTool(root string) *WriteTool {
	tool := &WriteTool{Root: root}
	tool.Base = NewBase("write",
		"Write content to a file, creating it and any missing parent "+
			"directories. Replaces the file when it already exists.",
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Path to write, absolute or relative to the working directory.",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "The complete file contents.",
				},
			},
			"required": []string{"path", "content"},
		},
		agent.Approval{Tier: agent.TierWrite, Reason: "overwrites file contents"},
	)
	tool.SetMutationOperations(contract.ChangeCreate, contract.ChangeModify, contract.ChangeAny)
	return tool
}

// Execute implements agent.Tool.
func (t *WriteTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.ErrorResult("%v", err)
	}

	raw, err := pathArg(args)
	if err != nil {
		return argumentError("%v", err)
	}
	content, err := strArg(args, "content", "")
	if err != nil {
		return argumentError("%v", err)
	}
	if _, present := args["content"]; !present {
		return argumentError("missing required argument %q", "content")
	}

	if err := validateLazyMutationPath(t.Root, raw, t.Transactions); err != nil {
		return targetError("resolve path: %v", err)
	}
	root, active, inTx, refusal := prepareMutationWorkspace(ctx.Ctx, "write", t.Root, t.Transactions)
	if refusal != nil {
		return *refusal
	}
	path, err := resolveWorkspacePath(t.Root, root, raw)
	if err != nil {
		return targetError("resolve path: %v", err)
	}

	oldContent := ""
	op := agent.MutationCreate
	if data, err := os.ReadFile(path); err == nil {
		op = agent.MutationModify
		oldContent = string(data)
	} else if !os.IsNotExist(err) {
		return targetError("read %q: %v", raw, err)
	}

	if drift := edit.SyntaxDrift(raw, oldContent, content); drift != "" {
		return targetError(
			"write refused for %s: the content is structurally invalid (%s); write a complete file or repair it first",
			raw, drift)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return targetError("create parent directory: %v", err)
	}
	existed := op == agent.MutationModify
	sourceHash := contentHash([]byte(oldContent))
	resultHash, err := atomicReplaceVerified(path, []byte(oldContent), existed, []byte(content), modeForPath(path))
	if err != nil {
		return targetError("write %q: %v", raw, err)
	}

	relPath := repositoryPath(root, path, raw)
	mutates, staged, txID, txOutcome := stagedMutationResultFields(t.Transactions, active, inTx, t.Root, root, relPath, op)
	text := fmt.Sprintf("Wrote %d bytes to %s.", len(content), raw)
	if inTx {
		text += fmt.Sprintf(" Staged in transaction %s (not applied to host).", active.TxID)
	}
	binary := !isTextContent(oldContent) || !isTextContent(content)
	p := makePreview(raw, op, oldContent, content, binary)
	ev := evidenceFromPreview(p, "success")
	details := map[string]any{
		"path":              relPath,
		"bytes":             len(content),
		"lines":             strings.Count(content, "\n") + 1,
		"operation":         string(op),
		"mutation":          string(op),
		"mutation_type":     string(op),
		"type":              string(op),
		"op":                string(op),
		"diff":              p.Diff,
		"delta":             p.Delta,
		"content_delta":     p.Delta,
		"binary":            p.Binary,
		"unsupported":       p.Unsupported,
		"result":            "success",
		"status":            "success",
		"source_hash":       sourceHash,
		"result_hash":       resultHash,
		"mutation_evidence": ev,
	}
	if inTx {
		details["transaction_id"] = active.TxID
		details["staged"] = true
	}
	return agent.Result{
		Text:               text,
		Mutates:            mutates,
		StagedChanges:      staged,
		TransactionID:      txID,
		TransactionOutcome: txOutcome,
		Details:            details,
	}
}

// joinChoices renders a bounded target list as prose.
func joinChoices(values []string) string {
	switch len(values) {
	case 1:
		return values[0]
	case 2:
		return values[0] + " or " + values[1]
	default:
		return strings.Join(values[:len(values)-1], ", ") + ", or " + values[len(values)-1]
	}
}
