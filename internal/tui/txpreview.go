package tui

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// Agent-tx shadow preview projection.
//
// The bash tool reports transaction-shadow changes twice: as structured
// metadata on the result (the authoritative live source) and as [tx-shadow]
// lines in its text (the replay fallback). The transcript extracts the preview
// before the raw stdout truncator runs, strips the duplicated raw diff block,
// and renders the preview as a child of the bash tool row. Nothing here runs
// unless preview data is present, so ordinary bash and edit paths are
// unchanged.

// txShadowStatPattern matches one "path +N/-M" diffstat entry.
var txShadowStatPattern = regexp.MustCompile(`^(.*) \+(\d+)/-(\d+)$`)

// extractTxPreview returns the transaction preview and the display text with
// the duplicated raw [tx-shadow] block replaced by a brief reference line.
//
// Structured metadata wins because it is not subject to raw stdout
// truncation. When no structured payload is present (session replay, direct
// callers), the raw text is parsed before any caller-specific truncation can
// remove it. Non-tx text is returned byte-for-byte unchanged.
func extractTxPreview(details any, text string) (*agent.TxPreview, string) {
	preview := txPreviewFromDetails(details)
	if preview == nil {
		preview = parseTxShadowPreview(text)
	}
	if preview == nil {
		return nil, text
	}
	return preview, stripTxShadowText(text, preview)
}

// txPreviewFromDetails reads the optional structured preview carried under
// agent_tx.preview on a tool result. Details is a tool-owned boundary, so the
// shape is discovered here rather than assumed by the renderer.
func txPreviewFromDetails(details any) *agent.TxPreview {
	switch d := details.(type) {
	case map[string]any:
		if tx, ok := d["agent_tx"].(map[string]any); ok {
			if preview := txPreviewValue(tx["preview"]); preview != nil {
				return preview
			}
		}
		if preview := txPreviewValue(d["preview"]); preview != nil {
			return preview
		}
		if preview := txPreviewValue(d["tx_preview"]); preview != nil {
			return preview
		}
	case *agent.TxPreview:
		return d
	case agent.TxPreview:
		copy := d
		return &copy
	}
	return nil
}

// txPreviewValue decodes one typed or map-shaped preview value.
func txPreviewValue(value any) *agent.TxPreview {
	switch v := value.(type) {
	case *agent.TxPreview:
		return v
	case agent.TxPreview:
		copy := v
		return &copy
	case map[string]any:
		preview := &agent.TxPreview{}
		preview.TxID, _ = v["tx_id"].(string)
		files, _ := v["files"].([]any)
		for _, raw := range files {
			fileMap, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			file := agent.TxPreviewFile{}
			file.Path, _ = fileMap["path"].(string)
			file.Op, _ = fileMap["op"].(string)
			file.Added = intFieldValue(fileMap["added"])
			file.Removed = intFieldValue(fileMap["removed"])
			file.Note, _ = fileMap["note"].(string)
			file.Diff, _ = fileMap["diff"].(string)
			file.Bulk, _ = fileMap["bulk"].(bool)
			preview.Files = append(preview.Files, file)
		}
		return preview
	}
	return nil
}

// intFieldValue accepts the numeric shapes a decoded JSON map can hold.
func intFieldValue(value any) int {
	switch v := value.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

// parseTxShadowPreview reconstructs a preview from raw [tx-shadow] lines. It
// exists for session replay and direct callers that have only the tool text.
func parseTxShadowPreview(text string) *agent.TxPreview {
	if !strings.Contains(text, "[tx-shadow]") {
		return nil
	}
	preview := &agent.TxPreview{TxID: txIDFromText(text)}
	files := map[string]*agent.TxPreviewFile{}
	fileFor := func(path string) *agent.TxPreviewFile {
		if existing, ok := files[path]; ok {
			return existing
		}
		file := &agent.TxPreviewFile{Path: path, Op: "modify"}
		files[path] = file
		return file
	}
	var diffPath string
	var diffBody strings.Builder
	flushDiff := func() {
		if diffPath == "" {
			return
		}
		file := fileFor(diffPath)
		if diffBody.Len() > 0 {
			file.Diff = strings.TrimRight(diffBody.String(), "\n")
		}
		diffPath = ""
		diffBody.Reset()
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, "\r")
		if !strings.HasPrefix(line, "[tx-shadow]") {
			continue
		}
		rest := strings.TrimPrefix(line, "[tx-shadow]")
		switch {
		case strings.HasPrefix(rest, "   "):
			if diffPath != "" {
				diffBody.WriteString(strings.TrimPrefix(rest, "   "))
				diffBody.WriteByte('\n')
			}
		case strings.HasPrefix(rest, " diff "):
			flushDiff()
			path := strings.TrimSpace(strings.TrimPrefix(rest, " diff "))
			path = strings.TrimSuffix(path, ":")
			if path != "" {
				diffPath = path
				fileFor(path)
			}
		case strings.HasPrefix(rest, " markers:"):
			for _, entry := range strings.Split(strings.TrimSpace(strings.TrimPrefix(rest, " markers:")), ", ") {
				applyTxShadowStatEntry(entry, fileFor)
			}
		case strings.HasPrefix(rest, " bulk:"):
			for _, entry := range strings.Split(strings.TrimSpace(strings.TrimPrefix(rest, " bulk:")), ", ") {
				file := applyTxShadowStatEntry(entry, fileFor)
				if file != nil {
					file.Bulk = true
				}
			}
		}
	}
	flushDiff()
	if len(files) == 0 {
		return nil
	}
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		preview.Files = append(preview.Files, *files[path])
	}
	return preview
}

// applyTxShadowStatEntry parses one "path +N/-M" or "path (note)" entry.
func applyTxShadowStatEntry(entry string, fileFor func(string) *agent.TxPreviewFile) *agent.TxPreviewFile {
	entry = strings.TrimSpace(entry)
	if entry == "" || strings.HasPrefix(entry, "(+") {
		return nil
	}
	if match := txShadowStatPattern.FindStringSubmatch(entry); match != nil {
		path := strings.TrimSpace(match[1])
		if path == "" {
			return nil
		}
		added, _ := strconv.Atoi(match[2])
		removed, _ := strconv.Atoi(match[3])
		file := fileFor(path)
		file.Added = added
		file.Removed = removed
		return file
	}
	if strings.HasSuffix(entry, ")") {
		if idx := strings.LastIndex(entry, " ("); idx > 0 {
			path := strings.TrimSpace(entry[:idx])
			note := strings.TrimSpace(entry[idx+2 : len(entry)-1])
			if path != "" && note != "" {
				file := fileFor(path)
				file.Note = note
				return file
			}
		}
	}
	return nil
}

// txIDFromText recovers the transaction id from the [agent-tx] note when a
// replayed raw result carries no structured metadata.
func txIDFromText(text string) string {
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "[agent-tx]") {
			continue
		}
		if idx := strings.Index(line, "transaction "); idx >= 0 {
			token := strings.Fields(line[idx+len("transaction "):])
			if len(token) > 0 {
				return strings.Trim(token[0], ".,:;()")
			}
		}
	}
	return ""
}

// stripTxShadowText replaces the raw [tx-shadow] block with one brief
// reference line when the preview renders it. Other lines and the model-facing
// result text are untouched.
func stripTxShadowText(text string, preview *agent.TxPreview) string {
	if preview == nil || !strings.Contains(text, "[tx-shadow]") {
		return text
	}
	files, added, removed := txPreviewTotals(preview)
	reference := fmt.Sprintf("[tx-shadow] %d file(s) staged (+%d/-%d) — rendered in [tx-preview]",
		files, added, removed)
	var out []string
	wroteReference := false
	for _, raw := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(raw), "[tx-shadow]") {
			if !wroteReference {
				out = append(out, reference)
				wroteReference = true
			}
			continue
		}
		out = append(out, raw)
	}
	return strings.Join(out, "\n")
}

// txPreviewTotals sums the staged files for the child header.
func txPreviewTotals(preview *agent.TxPreview) (files, added, removed int) {
	if preview == nil {
		return 0, 0, 0
	}
	files = len(preview.Files)
	for _, file := range preview.Files {
		if file.Note != "" {
			continue
		}
		added += file.Added
		removed += file.Removed
	}
	return files, added, removed
}

// cleanTxShadowDiff removes per-line [tx-shadow] prefixes from a diff body
// while preserving the unified diff's own leading context spaces.
func cleanTxShadowDiff(diff string) string {
	if !strings.Contains(diff, "[tx-shadow]") {
		return diff
	}
	lines := strings.Split(diff, "\n")
	for i, raw := range lines {
		if !strings.Contains(raw, "[tx-shadow]") {
			continue
		}
		idx := strings.Index(raw, "[tx-shadow]")
		rest := raw[idx+len("[tx-shadow]"):]
		switch {
		case strings.HasPrefix(rest, "   "):
			rest = rest[3:]
		case strings.HasPrefix(rest, " "):
			rest = rest[1:]
		}
		lines[i] = raw[:idx] + rest
	}
	return strings.Join(lines, "\n")
}

// txPreviewOperation maps a receipt operation to the edit diff vocabulary.
func txPreviewOperation(op string) string {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "add", "create":
		return "CREATE"
	case "delete", "remove":
		return "DELETE"
	case "modify", "update", "":
		return "MODIFY"
	default:
		return strings.ToUpper(strings.TrimSpace(op))
	}
}

// renderTxPreview writes the [tx-preview] child block under its bash row.
// Non-bulk files render through the same unified-diff reader and row styler as
// an edit tool; bulk files stay a compact stat line until expanded.
func renderTxPreview(sb *strings.Builder, preview *agent.TxPreview, bulkExpanded bool, pal *Palette, layout Layout, indent string) {
	if preview == nil || len(preview.Files) == 0 {
		return
	}
	width := textWidth(layout)
	if width <= 0 {
		width = 80
	}
	if indent == "" {
		indent = "    "
	}
	txID := sanitizeInline(strings.TrimSpace(preview.TxID))
	if txID == "" {
		txID = "tx"
	}
	files, added, removed := txPreviewTotals(preview)
	header := fmt.Sprintf("[tx-preview] %s · staged only (not applied to host) · %d file(s) (+%d/-%d)",
		txID, files, added, removed)
	budget := width - CellWidth(indent)
	if budget < 8 {
		budget = 8
	}
	for i, part := range WrapToWidth(header, budget) {
		if i == 0 && strings.HasPrefix(part, "[tx-preview]") {
			sb.WriteString(indent + pal.Cyan.Render("[tx-preview]") + pal.Status.Render(strings.TrimPrefix(part, "[tx-preview]")) + "\n")
			continue
		}
		sb.WriteString(indent + pal.Status.Render(part) + "\n")
	}
	for _, file := range preview.Files {
		renderTxPreviewFile(sb, file, bulkExpanded, pal, layout, indent)
	}
}

// renderTxPreviewFile writes one staged file's header and bounded hunks.
func renderTxPreviewFile(sb *strings.Builder, file agent.TxPreviewFile, bulkExpanded bool, pal *Palette, layout Layout, indent string) {
	path := sanitizeInline(strings.TrimSpace(file.Path))
	if path == "" {
		path = "diff"
	}
	width := textWidth(layout)
	if width <= 0 {
		width = 80
	}
	if file.Bulk && !bulkExpanded {
		stat := path
		if file.Note != "" {
			stat += " (" + sanitizeInline(file.Note) + ")"
		} else {
			stat += fmt.Sprintf(" (+%d/-%d)", file.Added, file.Removed)
		}
		line := indent + pal.Cyan.Render(stat) + pal.Faint.Render(" · bulk (ctrl+o to expand)")
		if width > 0 && CellWidth(line) > width {
			line = TruncateToWidth(line, width)
		}
		sb.WriteString(line + "\n")
		return
	}
	if file.Note != "" {
		stat := fmt.Sprintf("%s (%s)", path, sanitizeInline(file.Note))
		sb.WriteString(indent + pal.Cyan.Render(stat) + "\n")
		return
	}
	diffText := cleanTxShadowDiff(file.Diff)
	if strings.TrimSpace(diffText) == "" {
		stat := fmt.Sprintf("%s (+%d/-%d)", path, file.Added, file.Removed)
		sb.WriteString(indent + pal.Cyan.Render(stat) + "\n")
		return
	}
	diffText, _ = TruncateForDisplay(diffText, 64*1024)
	view := parseCodeDiff(diffText)
	if len(view.lines) == 0 {
		stat := fmt.Sprintf("%s (+%d/-%d)", path, file.Added, file.Removed)
		sb.WriteString(indent + pal.Cyan.Render(stat) + "\n")
		return
	}
	added, removed := view.add, view.del
	if added == 0 && removed == 0 {
		added, removed = file.Added, file.Removed
	}
	headerPath := path
	if strings.TrimSpace(file.Path) == "" && view.path != "" {
		headerPath = sanitizeInline(view.path)
	}
	header := renderCodeDiffHeaderWithHint(headerPath, added, removed, txPreviewOperation(file.Op), width, indent, pal, "")
	sb.WriteString(header + "\n")
	renderCodeDiffRows(sb, view, headerPath, pal, layout, indent, maxToolLines(layout))
}
