package tools

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/edit"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
)

// EditTool replaces an exact string in a file.
type EditTool struct {
	Base
	// Root bounds every edit.
	Root string
	// Transactions, when active, routes edits into the transaction shadow.
	Transactions *agenttx.Session
}

// NewEditTool returns an edit tool rooted at root.
func NewEditTool(root string) *EditTool {
	tool := &EditTool{Root: root}
	tool.Base = NewBase("edit",
		"Replace an exact string in a file with another. The string to replace "+
			"must appear exactly once, so include enough surrounding context to "+
			"make it unique.",
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Path to the file, absolute or relative to the working directory.",
				},
				"old_string": map[string]any{
					"type":        "string",
					"description": "The exact text to replace. It must appear exactly once in the file.",
				},
				"new_string": map[string]any{
					"type":        "string",
					"description": "The replacement text.",
				},
			},
			"required": []string{"path", "old_string", "new_string"},
		},
		agent.Approval{Tier: agent.TierWrite, Reason: "edits file contents"},
	)
	tool.SetMutationOperations(contract.ChangeModify, contract.ChangeAny)
	tool.SetActionClasses(agent.ActionMutate, agent.ActionRequiresExisting)
	return tool
}

// Execute implements agent.Tool.
func (t *EditTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.ErrorResult("%v", err)
	}

	raw, err := pathArg(args)
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	old, err := strArg(args, "old_string", "")
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	replacement, err := strArg(args, "new_string", "")
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	if _, present := args["old_string"]; !present {
		return agent.ErrorResult("missing required argument %q", "old_string")
	}
	if _, present := args["new_string"]; !present {
		return agent.ErrorResult("missing required argument %q", "new_string")
	}
	if old == "" {
		return agent.ErrorResult("old_string must not be empty; use write to create a file")
	}
	if old == replacement {
		return agent.ErrorResult("old_string and new_string are identical")
	}

	if err := validateLazyMutationPath(t.Root, raw, t.Transactions); err != nil {
		return agent.ErrorResult("resolve path: %v", err)
	}
	root, active, inTx, refusal := prepareMutationWorkspace(ctx.Ctx, "edit", t.Root, t.Transactions)
	if refusal != nil {
		return *refusal
	}
	path, err := resolveWorkspacePath(t.Root, root, raw)
	if err != nil {
		return agent.ErrorResult("resolve path: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return agent.ErrorResult("read %q: %v", raw, err)
	}
	original := string(data)

	// Locate the span with the fuzzy matcher rather than a plain
	// strings.Replace. The exact-first, ambiguity-refusing behaviour is
	// preserved; what it adds is a near match, so a model that mis-transcribes
	// one character of a long line gets a correction instead of a failure.
	found := edit.Find(original, old, edit.Options{AllowFuzzy: true})
	if found.Matched == nil {
		// The preview and the execution must give the same correction. A
		// generic "not found" hid whether the anchor was missing or ambiguous,
		// which is exactly the feedback a model needs to fix it.
		return agent.ErrorResult("%v", editMatchError(raw, original, found))
	}

	match := found.Matched
	updated, _, err := edit.Apply(original, *match, replacement)
	if err != nil {
		return agent.ErrorResult("apply edit: %v", err)
	}
	if drift := edit.SyntaxDrift(raw, original, updated); drift != "" {
		return agent.ErrorResult(
			"edit refused for %s: the replacement would leave the source structurally invalid (%s); re-read the target and apply a complete replacement",
			raw, drift)
	}
	sourceHash := contentHash([]byte(original))
	resultHash, err := atomicReplaceVerified(path, []byte(original), true, []byte(updated), modeForPath(path))
	if err != nil {
		return agent.ErrorResult("write %q: %v", raw, err)
	}

	line := match.StartLine
	if line == 0 {
		line = strings.Count(original[:match.StartIndex], "\n") + 1
	}
	text := fmt.Sprintf("Replaced 1 occurrence in %s (line %d).", raw, line)
	if match.Confidence < 1.0 {
		// A fuzzy correction must be visible: silently editing slightly
		// different text than was asked for is the kind of thing that erodes
		// trust in every other edit.
		text += fmt.Sprintf(" Matched approximately (confidence %.2f).", match.Confidence)
	}
	relPath := repositoryPath(root, path, raw)
	mutates, staged, txID, txOutcome := stagedMutationResultFields(t.Transactions, active, inTx, t.Root, root, relPath, agent.MutationModify)
	if inTx {
		text += fmt.Sprintf(" Staged in transaction %s (not applied to host).", active.TxID)
	}

	op := agent.MutationModify
	binary := !isTextContent(original) || !isTextContent(updated)
	p := makePreview(raw, op, original, updated, binary)
	ev := evidenceFromPreview(p, "success")
	details := map[string]any{
		"path":              relPath,
		"line":              line,
		"confidence":        match.Confidence,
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

// editMatchError explains why an edit's old_string did not locate one span.
// The ambiguity case is deliberately distinct from absence: a model that sees
// "appears N times" can add context, while "not found" plus the closest line
// tells it the anchor is stale. Both carry a line-numbered snippet of the
// actual target, because the line number alone forces another whole-file read
// before the model can re-anchor.
func editMatchError(raw, original string, found edit.Outcome) error {
	switch {
	case found.Occurrences > 1:
		message := fmt.Sprintf("old_string appears %d times in %q; include more context to make it unique",
			found.Occurrences, raw)
		if snippet := occurrenceSnippet(original, found.OccurrenceLines); snippet != "" {
			message += "\n" + snippet
		}
		return errors.New(message)
	case found.Closest != nil:
		line := found.Closest.StartLine
		span := strings.Count(found.Closest.ActualText, "\n") + 1
		message := fmt.Sprintf(
			"old_string not found in %q; closest match was line %d (confidence %.2f); re-read that line range before retrying",
			raw, line, found.Closest.Confidence)
		if snippet := editLineSnippet(original, line-2, line+span+1); snippet != "" {
			message += ":\n" + snippet
		} else {
			message += fmt.Sprintf(": %q", firstLine(found.Closest.ActualText))
		}
		return errors.New(message)
	default:
		return fmt.Errorf("old_string not found in %q", raw)
	}
}

// editSnippetLines caps how much of a long file one error render includes.
const (
	editSnippetMaxLines = 7
	editSnippetMaxWidth = 200
)

// editLineSnippet renders a bounded line-numbered range of content. It scans
// only until the requested range ends, so a miss near the top of a large file
// does not split the whole file into strings.
func editLineSnippet(content string, firstLine, lastLine int) string {
	if firstLine < 1 {
		firstLine = 1
	}
	if lastLine < firstLine {
		lastLine = firstLine
	}
	if lastLine-firstLine >= editSnippetMaxLines {
		lastLine = firstLine + editSnippetMaxLines - 1
	}
	var sb strings.Builder
	lineNo := 1
	pos := 0
	for pos <= len(content) {
		end := strings.IndexByte(content[pos:], '\n')
		line := content[pos:]
		next := len(content) + 1
		if end >= 0 {
			line = content[pos : pos+end]
			next = pos + end + 1
		}
		if lineNo >= firstLine && lineNo <= lastLine {
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			fmt.Fprintf(&sb, "%d\t%s", lineNo, truncateSnippetLine(line))
		}
		if end < 0 || lineNo >= lastLine {
			break
		}
		pos = next
		lineNo++
	}
	return sb.String()
}

// occurrenceSnippet shows the first few ambiguous occurrences with their
// actual line numbers so the model can pick the context it needs.
func occurrenceSnippet(content string, lines []int) string {
	if len(lines) == 0 {
		return ""
	}
	const maxShown = 4
	var parts []string
	for _, line := range lines {
		if len(parts) >= maxShown {
			break
		}
		if snippet := editLineSnippet(content, line, line); snippet != "" {
			parts = append(parts, snippet)
		}
	}
	if len(lines) > len(parts) {
		parts = append(parts, fmt.Sprintf("… %d more occurrence(s)", len(lines)-len(parts)))
	}
	return strings.Join(parts, "\n")
}

func truncateSnippetLine(line string) string {
	runes := []rune(line)
	if len(runes) <= editSnippetMaxWidth {
		return line
	}
	return string(runes[:editSnippetMaxWidth]) + "…"
}

// firstLine returns the first line of a text, for a one-line error message.
func firstLine(text string) string {
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		return text[:idx]
	}
	return text
}
