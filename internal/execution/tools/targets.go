package tools

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// Target enumeration bounds. The enumeration is a bounded source observation,
// not a repository survey.
const (
	MaxTargetCandidates = 20
	maxTargetScanFiles  = 400
	maxTargetScanBytes  = 2 << 20
)

// cssRule matches one selector list and declaration block. It is deliberately
// lexical: nested at-rules and comments are handled by skipping selectors that
// are themselves at-rules, not by building a CSS parser.
var cssRule = regexp.MustCompile(`(?s)([^{}]+)\{([^{}]*)\}`)

var selectorIdentifier = regexp.MustCompile(`[.#]([A-Za-z_][A-Za-z0-9_-]*)`)

var animationDeclaration = regexp.MustCompile(`(?i)(?:^|;)\s*animation(?:-name)?\s*:\s*([^;]+)`)

// TargetsTool enumerates plausible animated components before a visual fix.
//
// It reads source, never a rendered page. A candidate is a selector with an
// animation declaration and a source coordinate; the browser check then binds
// its observed target to that candidate id. Source enumeration is used because
// it is deterministic across browsers and can name the file the model will
// change; the rendered signal still comes from verify.
type TargetsTool struct {
	Base
	// Root is the workspace root.
	Root string
}

// NewTargetsTool returns the candidate enumeration capability.
func NewTargetsTool(root string) *TargetsTool {
	tool := &TargetsTool{Root: root}
	tool.Base = NewBase("targets",
		"Enumerate plausible animated or moving components in the workspace before a visual fix. "+
			"Returns stable candidate ids, selectors, labels, the animation that made them candidates, "+
			"and source coordinates. Use targets first, then pass the chosen candidate id and the "+
			"reference artifact to verify. Enumeration is an observation, not a selection.",
		map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Optional workspace-relative file or directory to scan.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"minimum":     1.0,
					"maximum":     float64(MaxTargetCandidates),
					"description": "Maximum candidates to return.",
				},
			},
		},
		agent.Approval{Tier: agent.TierRead},
	)
	tool.SetGroup(ToolGroupSearchDiscovery)
	return tool
}

// Execute implements agent.Tool.
func (t *TargetsTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.ErrorResult("%v", err)
	}
	root := t.Root
	if raw, _ := args["path"].(string); strings.TrimSpace(raw) != "" {
		resolved, err := resolvePath(root, raw)
		if err != nil {
			return agent.ErrorResult("resolve path: %v", err)
		}
		root = resolved
	}
	limit := MaxTargetCandidates
	if raw, ok := args["limit"]; ok && raw != nil {
		value, err := intArg(args, "limit", limit)
		if err != nil {
			return agent.ErrorResult("%v", err)
		}
		if value < 1 || value > MaxTargetCandidates {
			return agent.ErrorResult("limit must be between 1 and %d", MaxTargetCandidates)
		}
		limit = value
	}

	candidates, truncated := scanTargetCandidates(root, limit)
	if len(candidates) == 0 {
		details := map[string]any{"targets": candidates, "count": 0}
		if truncated {
			details["truncated"] = true
		}
		return agent.Result{
			Text:     "targets: no animated components found in source",
			Details:  details,
			Executes: false,
			Finished: true,
		}
	}
	var text strings.Builder
	fmt.Fprintf(&text, "targets: %d candidate(s)", len(candidates))
	if truncated {
		text.WriteString(" (limit reached; more candidates may exist)")
	}
	text.WriteByte('\n')
	for _, candidate := range candidates {
		fmt.Fprintf(&text, "- %s  %s  [%s]  %s", candidate.ID, candidate.Selector, candidate.Role, candidate.Animation)
		if candidate.Source != "" {
			fmt.Fprintf(&text, "  · %s", candidate.Source)
		}
		text.WriteByte('\n')
	}
	text.WriteString("Choose the candidate the reference shows, then pass candidate=<id> and reference=<artifact> to verify.")
	details := map[string]any{"targets": candidates, "count": len(candidates)}
	if truncated {
		details["truncated"] = true
	}
	return agent.Result{
		Text:       strings.TrimRight(text.String(), "\n"),
		Details:    details,
		Candidates: candidates,
		Executes:   false,
		Finished:   true,
	}
}

// scanTargetCandidates walks source files and returns animated selectors.
//
// The second result reports that the walk stopped at the candidate or file
// bound before exhausting the workspace. A bounded enumeration is not an
// exhaustive one: the caller must not treat every animated component as
// observed when more may exist.
func scanTargetCandidates(root string, limit int) ([]agent.TargetCandidate, bool) {
	seen := map[string]bool{}
	var out []agent.TargetCandidate
	files := 0
	truncated := false
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if files >= maxTargetScanFiles || len(out) >= limit {
			truncated = true
			return filepath.SkipAll
		}
		if entry.IsDir() {
			name := entry.Name()
			if name == ".git" || name == ".ohgo" || name == ".agent-tx" || name == "node_modules" ||
				name == "vendor" || name == "dist" || name == "build" {
				return filepath.SkipDir
			}
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".css", ".html", ".htm", ".js", ".jsx", ".ts", ".tsx", ".vue", ".svelte":
		default:
			return nil
		}
		info, statErr := entry.Info()
		if statErr != nil || info.Size() > maxTargetScanBytes {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		files++
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		text := string(data)
		for _, match := range cssRule.FindAllStringSubmatchIndex(text, -1) {
			if len(match) < 6 {
				continue
			}
			body := text[match[4]:match[5]]
			anim := animationDeclaration.FindStringSubmatch(body)
			if len(anim) < 2 {
				continue
			}
			animation := strings.TrimSpace(strings.Split(anim[1], " ")[0])
			if animation == "" || animation == "none" {
				continue
			}
			selectors := text[match[2]:match[3]]
			for _, rawSelector := range strings.Split(selectors, ",") {
				selector := normalizeCandidateSelector(rawSelector)
				if selector == "" || seen[selector] {
					continue
				}
				seen[selector] = true
				line := strings.Count(text[:match[0]], "\n") + 1
				id := "target-" + shortDigest(selector)
				out = append(out, agent.TargetCandidate{
					ID:        id,
					Selector:  selector,
					Label:     candidateLabel(selector),
					Role:      candidateRole(selector),
					Animation: animation,
					Source:    rel + ":" + strconv.Itoa(line),
				})
				if len(out) >= limit {
					truncated = true
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].Selector != out[j].Selector {
			return out[i].Selector < out[j].Selector
		}
		return out[i].Source < out[j].Source
	})
	return out, truncated
}

// normalizeCandidateSelector keeps a class/id selector and drops descendant and
// pseudo syntax. A candidate is one component, not a full CSS selector chain.
func normalizeCandidateSelector(raw string) string {
	// A lexical match can start before the rule it found (the HTML prefix
	// before an inline style block). The selector is the text after the last
	// statement/block boundary on that line.
	if index := strings.LastIndexAny(raw, "}\n;"); index >= 0 {
		raw = raw[index+1:]
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "@") || strings.Contains(raw, "<") {
		return ""
	}
	if index := strings.IndexAny(raw, ">+~"); index >= 0 {
		raw = raw[:index]
	}
	if index := strings.IndexByte(raw, ':'); index >= 0 {
		raw = raw[:index]
	}
	raw = strings.TrimSpace(raw)
	if !selectorIdentifier.MatchString(raw) {
		return ""
	}
	return raw
}

// candidateLabel turns the selector's last class/id into a readable label.
func candidateLabel(selector string) string {
	matches := selectorIdentifier.FindAllStringSubmatch(selector, -1)
	if len(matches) == 0 {
		return selector
	}
	value := matches[len(matches)-1][1]
	value = strings.ReplaceAll(value, "__", " ")
	value = strings.ReplaceAll(value, "_", " ")
	value = strings.ReplaceAll(value, "-", " ")
	return strings.TrimSpace(value)
}

func candidateRole(selector string) string {
	lower := strings.ToLower(selector)
	for _, word := range []string{"track", "marquee", "carousel", "ticker", "row", "strip"} {
		if strings.Contains(lower, word) {
			return "animated row"
		}
	}
	return "animated element"
}

func shortDigest(value string) string {
	sum := sha1.Sum([]byte(value))
	return hex.EncodeToString(sum[:])[:10]
}
