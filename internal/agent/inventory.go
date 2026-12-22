package agent

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// onlyFileClaimPattern matches an exclusive file-count claim. The qualifier is
// the noun immediately before "file" ("Go", "TypeScript", "main.go"). The
// optional words allow "only one real Go file" without accepting an arbitrary
// sentence.
var onlyFileClaimPattern = regexp.MustCompile(
	`(?i)\bonly\s+(one|two|three|four|five|six|seven|eight|nine|ten|\d+)\s+(?:[a-z0-9_.+#-]+\s+){0,3}?([a-z0-9_.+#-]+)\s+files?\b`)

// onlyFileScopePattern captures a path scope stated in the same sentence.
var onlyFileScopePattern = regexp.MustCompile(
	`(?i)\b(?:in|under|inside|within)\s+([a-z0-9_./-]+)`)

// inventorySizeClaimPattern matches an unqualified count of a directory's
// contents: "the project root contains four files", "there are five entries",
// "the repository has 4 files". A kind-qualified count ("four Go files") is
// deliberately excluded: a complete kind-scoped scan can support it, and the
// exclusive-count check owns the contradiction.
var inventorySizeClaimPattern = regexp.MustCompile(
	`(?i)\b(?:contains?|includes?|consists?\s+of|there\s+(?:are|is)|has|have)\s+(?:(?:a\s+total\s+of|only|just|exactly)\s+)?(one|two|three|four|five|six|seven|eight|nine|ten|\d+)\s+(files?|entries?)\b`)

// inventoryOwnerPattern requires the count claim to name the repository root.
// It keeps a sentence about an unrelated collection ("the archive contains
// four files") or a subdirectory ("a package has four files") out of a check
// that reads root listings. A claim with an explicit path scope is handled by
// that scope instead.
var inventoryOwnerPattern = regexp.MustCompile(
	`(?i)\b(?:(?:project|repository|repo|workspace)\s+root|root)\b`)

// inventoryRootWords maps prose scope words to the repository root. "In the
// project root" names the root, not a directory literally called "the".
var inventoryRootWords = map[string]bool{
	"the": true, "this": true, "that": true, "root": true,
	"project": true, "repository": true, "repo": true,
	"workspace": true, "directory": true, "folder": true, "tree": true,
}

// inventorySentenceBoundary splits on sentence punctuation only when it is
// followed by whitespace or the end. A period inside "main.go" or "v1.2" is
// part of the name, not a sentence boundary.
var inventorySentenceBoundary = regexp.MustCompile(`[.!?]+(?:\s+|$)`)

var wordCounts = map[string]int{
	"zero": 0, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5,
	"six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10,
	"eleven": 11, "twelve": 12, "thirteen": 13, "fourteen": 14, "fifteen": 15,
	"sixteen": 16, "seventeen": 17, "eighteen": 18, "nineteen": 19, "twenty": 20,
}

// inventoryClaimIssue checks an exclusive file-count claim against the files
// the run actually observed. A broad repository analysis that says "only one
// Go file exists" cannot be completed when the run's own glob or listing
// returned several Go files: the answer contradicts its evidence.
//
// The check is deliberately narrow. It only runs for a broad repository
// account, only for known file kinds, and only when the observed count is
// greater than the claimed count. An unsupported claim with no observed files
// is left to the grounding/provenance gates rather than guessed at.
func inventoryClaimIssue(root, answer string, turns []Turn) string {
	for _, sentence := range inventorySentences(answer) {
		match := onlyFileClaimPattern.FindStringSubmatch(sentence)
		if match == nil {
			continue
		}
		claimed := claimedFileCount(match[1])
		if claimed <= 0 {
			continue
		}
		extensions := fileKindExtensions(match[2])
		if len(extensions) == 0 {
			continue
		}
		scope := ""
		if scopeMatch := onlyFileScopePattern.FindStringSubmatch(sentence); scopeMatch != nil {
			scope = normalizeInventoryScope(scopeMatch[1])
		}
		files := observedFileInventory(root, turns)
		if scope != "" && !inventoryHasScope(files, scope) {
			// "in the repository" or another prose phrase is not a path scope.
			scope = ""
		}
		count, examples := countInventoryFiles(files, extensions, scope)
		if count <= claimed {
			continue
		}
		return fmt.Sprintf(
			"the answer claims only %d %s file(s), but the run observed %d%s: %s",
			claimed, strings.TrimSpace(match[2]), count, scopeSuffix(scope),
			strings.Join(examples, ", "))
	}
	return ""
}

// inventoryScopeIssue reports an unqualified inventory count the run's own
// listing cannot establish. It is distinct from inventoryClaimIssue: that
// check rejects a count contradicted by more observed files, while this one
// rejects a file or entry count whose observation was pruned by ignore rules,
// omitted hidden entries, or stopped before the scope was read.
//
// The contract is about truthfulness, not vocabulary. "The project root
// contains four files" is a complete-inventory claim; a listing that excluded
// a path cannot prove it, and an answer that says "four visible, non-ignored
// files" is the honest bounded form.
func inventoryScopeIssue(answer string, turns []Turn) (claim, detail string) {
	for _, sentence := range inventorySentences(answer) {
		match := inventorySizeClaimPattern.FindStringSubmatch(sentence)
		if match == nil {
			continue
		}
		claimed := claimedFileCount(match[1])
		if claimed <= 0 {
			continue
		}
		noun := strings.ToLower(match[2])
		if inventorySizeClaimQualified(sentence) {
			continue
		}
		scope := ""
		if scopeMatch := onlyFileScopePattern.FindStringSubmatch(sentence); scopeMatch != nil {
			scope = normalizeInventoryScope(scopeMatch[1])
			if inventoryRootWords[strings.ToLower(scope)] {
				scope = ""
			}
		}
		if scope == "" && !inventoryOwnerPattern.MatchString(sentence) {
			// A count of an unrelated collection is not a repository
			// inventory claim.
			continue
		}
		complete, gap, observed := inventoryListingEvidence(turns, scope)
		if !observed {
			continue
		}
		if gap != "" {
			return strings.TrimSpace(sentence), fmt.Sprintf(
				"the answer claims %s contains %d %s, but the run's listing is incomplete: %s",
				inventoryScopeName(scope), claimed, inventoryCountLabel(noun, claimed), gap)
		}
		if complete.ToolName != "ls" {
			// A glob is a match set, not a directory inventory: its paths may
			// include directories and may omit entries outside the pattern.
			// The model can list the directory itself or bound the count.
			return strings.TrimSpace(sentence), fmt.Sprintf(
				"the answer claims %s contains %d %s, but the run has a glob match set, not a directory listing; list the directory itself or qualify the count (%s)",
				inventoryScopeName(scope), claimed, inventoryCountLabel(noun, claimed), inventoryScopeQualifierHint(scope, noun))
		}
		files, entries, ok := inventoryListingCounts(complete, scope)
		if !ok {
			continue
		}
		direct := files
		if noun == "entry" || noun == "entries" {
			direct = entries
		}
		if len(direct) == claimed {
			continue
		}
		examples := direct
		if len(examples) > 3 {
			examples = examples[:3]
		}
		return strings.TrimSpace(sentence), fmt.Sprintf(
			"the answer claims %s contains %d %s, but the run's complete listing observed %d%s: %s",
			inventoryScopeName(scope), claimed, inventoryCountLabel(noun, claimed), len(direct),
			scopeSuffix(scope), strings.Join(examples, ", "))
	}
	return "", ""
}

// inventorySizeClaimQualified reports a count the sentence itself bounds to an
// observable subset. A qualifier turns "four files" into a claim a pruned
// listing can still support.
func inventorySizeClaimQualified(sentence string) bool {
	// The count's own clause ends at the enumeration colon. A qualifier in
	// the listed examples ("none are source files") does not bound the count.
	clause := sentence
	if index := strings.Index(clause, ":"); index >= 0 {
		clause = clause[:index]
	}
	lower := strings.ToLower(clause)
	for _, qualifier := range []string{
		"visible", "non-hidden", "nonhidden", "non-ignored", "nonignored",
		"unignored", "tracked", "source file", "source files", "listed",
		"returned", "shown", "excluding", "except", "hidden", "ignored",
		"dotfile", "untracked",
	} {
		if strings.Contains(lower, qualifier) {
			return true
		}
	}
	return false
}

// inventoryListingEvidence finds the best listing for the claimed scope. A
// complete observation settles the claim even when an earlier one was pruned;
// the last complete listing is the most recent state. With no observation at
// all the claim is left to the evidence gates.
func inventoryListingEvidence(turns []Turn, scope string) (complete ToolOutcome, gap string, observed bool) {
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.IsError {
				continue
			}
			switch outcome.ToolName {
			case "ls", "glob":
			default:
				continue
			}
			if !inventoryObservationCovers(outcome, scope) {
				continue
			}
			observed = true
			if reason := inventoryObservationGap(outcome); reason == "" {
				// A directory listing is the stronger inventory; a later
				// complete glob does not replace it.
				if outcome.ToolName == "ls" || complete.ToolName != "ls" {
					complete = outcome
				}
				continue
			} else if gap == "" {
				gap = reason
			}
		}
	}
	if complete.ToolName != "" {
		return complete, "", true
	}
	return ToolOutcome{}, gap, observed
}

// inventoryListingCounts reports the direct files and direct entries a
// complete directory listing observed in the claimed scope. Only ls is a
// directory inventory: a glob pattern can be kind- or name-scoped, so its
// match count is not a directory total.
func inventoryListingCounts(outcome ToolOutcome, scope string) (files, entries []string, ok bool) {
	if outcome.ToolName != "ls" {
		return nil, nil, false
	}
	details, ok := outcome.Result.Details.(map[string]any)
	if !ok {
		return nil, nil, false
	}
	paths := detailStringList(details, "paths")
	if paths == nil {
		// A producer that published no inventory cannot establish a count; an
		// empty list is a valid observed count of zero.
		return nil, nil, false
	}
	header := normalizeInventoryScope(detailValueString(details, "path"))
	for _, raw := range paths {
		// The directory marker is the tool's trailing slash. Preserve it
		// across normalization so a directory is not counted as a file.
		raw = filepath.ToSlash(strings.TrimSpace(raw))
		isDir := strings.HasSuffix(raw, "/")
		observed := normalizeInventoryScope(raw)
		if header != "" && header != "." {
			if observed == header {
				continue
			}
			prefix := header + "/"
			if !strings.HasPrefix(observed, prefix) {
				continue
			}
			observed = strings.TrimPrefix(observed, prefix)
		}
		if isDir {
			// A direct directory is an entry, not a file.
			entries = append(entries, observed)
			continue
		}
		if strings.Contains(observed, "/") {
			// A nested file is not a direct child.
			continue
		}
		entries = append(entries, observed)
		files = append(files, observed)
	}
	sort.Strings(files)
	sort.Strings(entries)
	return files, entries, true
}

// inventoryObservationCovers reports whether a listing observed the claimed
// directory. The tool's own relative header is authoritative; an absolute
// argument path cannot be compared without the workspace root.
func inventoryObservationCovers(outcome ToolOutcome, scope string) bool {
	observed := normalizeInventoryScope(argumentPath(outcome.Args))
	if details, ok := outcome.Result.Details.(map[string]any); ok {
		if header := detailValueString(details, "path"); strings.TrimSpace(header) != "" {
			observed = normalizeInventoryScope(header)
		}
	}
	if observed == "." {
		observed = ""
	}
	if scope == "" {
		return observed == ""
	}
	return observed == scope
}

// inventoryObservationGap names why one listing cannot establish a complete
// inventory. An empty string means the observation covered its whole scope.
func inventoryObservationGap(outcome ToolOutcome) string {
	details, _ := outcome.Result.Details.(map[string]any)
	if detailValueBool(details, "truncated") || detailValueBool(details, "timedOut") {
		return "the listing stopped before the whole scope was read"
	}
	if ignored := detailValueInt(details, "ignored"); ignored > 0 {
		if paths := detailStringList(details, "ignored_paths"); len(paths) > 0 {
			return fmt.Sprintf("%d path(s) were excluded by ignore rules (for example %s)", ignored, paths[0])
		}
		return fmt.Sprintf("%d path(s) were excluded by ignore rules", ignored)
	}
	if excluded := detailValueInt(details, "excluded"); excluded > 0 {
		return fmt.Sprintf("%d path(s) were pruned as dependency or build output", excluded)
	}
	text := strings.ToLower(outcome.Result.Text)
	if strings.Contains(text, "excluded by .gitignore") {
		return "at least one path was excluded by .gitignore"
	}
	for _, marker := range []string{"limit reached", "showing ", "more results", "timed out"} {
		if strings.Contains(text, marker) {
			return "the listing stopped before the whole scope was read"
		}
	}
	if outcome.ToolName == "ls" {
		hidden, ok := outcome.Args["hidden"].(bool)
		if !ok || !hidden {
			return "hidden entries were not listed"
		}
	}
	if outcome.ToolName == "glob" {
		if hidden, ok := outcome.Args["hidden"].(bool); ok && !hidden {
			return "hidden entries were not listed"
		}
	}
	return ""
}

func inventoryScopeName(scope string) string {
	if scope == "" {
		return "the repository root"
	}
	return "the " + scope + " directory"
}

func inventoryScopeQualifierHint(scope, noun string) string {
	hint := "for example: four visible, non-ignored " + inventoryCountLabel(noun, 4)
	if scope == "" {
		return hint
	}
	return hint + " in " + scope
}

func inventoryCountLabel(noun string, count int) string {
	entry := noun == "entry" || noun == "entries"
	if count == 1 {
		if entry {
			return "entry"
		}
		return "file"
	}
	if entry {
		return "entries"
	}
	return "files"
}

// inventorySentences splits an answer into sentence-sized units without
// breaking a dotted file name or version.
func inventorySentences(text string) []string {
	var out []string
	for _, sentence := range inventorySentenceBoundary.Split(text, -1) {
		if sentence = strings.TrimSpace(sentence); sentence != "" {
			out = append(out, sentence)
		}
	}
	return out
}

// claimedFileCount parses a word or decimal count.
func claimedFileCount(value string) int {
	value = strings.ToLower(strings.TrimSpace(value))
	if count, ok := wordCounts[value]; ok {
		return count
	}
	count, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}
	return count
}

// fileKindExtensions maps the claim's noun to the extensions it identifies.
func fileKindExtensions(kind string) []string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if strings.HasPrefix(kind, ".") {
		return []string{kind}
	}
	if strings.Contains(kind, ".") {
		// A qualified name such as "main.go" or "README.md" identifies a
		// basename, not every file with that extension.
		return []string{"=" + kind}
	}
	switch kind {
	case "go", "golang":
		return []string{".go"}
	case "typescript", "ts", "tsx":
		return []string{".ts", ".tsx"}
	case "javascript", "js", "jsx":
		return []string{".js", ".jsx"}
	case "python", "py":
		return []string{".py"}
	case "rust", "rs":
		return []string{".rs"}
	case "java":
		return []string{".java"}
	case "json":
		return []string{".json"}
	case "yaml", "yml":
		return []string{".yaml", ".yml"}
	case "markdown", "md":
		return []string{".md"}
	case "sql":
		return []string{".sql"}
	case "proto", "protobuf":
		return []string{".proto"}
	case "dockerfile":
		return []string{"Dockerfile"}
	case "makefile":
		return []string{"Makefile"}
	default:
		return nil
	}
}

// observedFileInventory collects every file path the run observed through a
// read, a glob, or a directory listing. It is a display-independent projection
// of the same tool outcomes completion already inspects.
func observedFileInventory(root string, turns []Turn) map[string]bool {
	files := map[string]bool{}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.IsError {
				continue
			}
			base := argumentPath(outcome.Args)
			if looksLikeInventoryFile(base) {
				files[normalizeInventoryPath(root, base)] = true
			}
			if details, ok := outcome.Result.Details.(map[string]any); ok {
				if detailPath, ok := details["path"].(string); ok && looksLikeInventoryFile(detailPath) {
					files[normalizeInventoryPath(root, detailPath)] = true
				}
			}
			switch outcome.ToolName {
			case "glob":
				for _, line := range strings.Split(outcome.Result.Text, "\n") {
					line = strings.TrimSpace(line)
					if looksLikeInventoryFile(line) {
						files[normalizeInventoryPath(root, line)] = true
					}
				}
			case "ls":
				if base == "" {
					continue
				}
				for _, line := range strings.Split(outcome.Result.Text, "\n") {
					name := strings.TrimSpace(line)
					if name == "" || strings.HasSuffix(name, "/") || !looksLikeInventoryFile(name) {
						continue
					}
					files[normalizeInventoryPath(root, filepath.ToSlash(filepath.Join(base, name)))] = true
				}
			}
		}
	}
	return files
}

// argumentPath returns the common path argument of a call.
func argumentPath(args map[string]any) string {
	for _, key := range []string{"path", "file"} {
		if value, ok := args[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// looksLikeInventoryFile reports whether a line names a file rather than a
// directory or a summary.
func looksLikeInventoryFile(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, " \t") {
		return false
	}
	if strings.HasSuffix(value, "/") || strings.HasPrefix(value, "No files matched") {
		return false
	}
	base := path.Base(value)
	ext := path.Ext(base)
	return len(ext) > 1 && len(ext) <= 8
}

// normalizeInventoryPath makes an observed path relative to the workspace root
// and slash-normalised, so an absolute read and a relative glob describe one
// file rather than two.
func normalizeInventoryPath(root, value string) string {
	value = filepath.ToSlash(strings.TrimSpace(value))
	value = strings.TrimPrefix(value, "./")
	root = filepath.ToSlash(strings.TrimSpace(root))
	if root != "" {
		root = strings.TrimSuffix(root, "/")
		if strings.HasPrefix(value, root+"/") {
			value = strings.TrimPrefix(value, root+"/")
		}
	}
	return value
}

func normalizeInventoryScope(value string) string {
	value = filepath.ToSlash(strings.TrimSpace(value))
	value = strings.TrimPrefix(value, "./")
	return strings.Trim(value, "/")
}

func inventoryHasScope(files map[string]bool, scope string) bool {
	for file := range files {
		if file == scope || strings.HasPrefix(file, scope+"/") {
			return true
		}
	}
	return false
}

func countInventoryFiles(files map[string]bool, extensions []string, scope string) (int, []string) {
	var matches []string
	for file := range files {
		if scope != "" && file != scope && !strings.HasPrefix(file, scope+"/") {
			continue
		}
		base := path.Base(file)
		for _, extension := range extensions {
			switch {
			case strings.HasPrefix(extension, "="):
				if strings.EqualFold(base, strings.TrimPrefix(extension, "=")) {
					matches = append(matches, file)
				}
			case strings.HasPrefix(extension, "."):
				if strings.HasSuffix(strings.ToLower(base), extension) {
					matches = append(matches, file)
				}
			default:
				if strings.EqualFold(base, extension) {
					matches = append(matches, file)
				}
			}
		}
	}
	sort.Strings(matches)
	count := len(matches)
	if len(matches) > 3 {
		matches = matches[:3]
	}
	return count, matches
}

func scopeSuffix(scope string) string {
	if scope == "" {
		return ""
	}
	return " under " + scope
}
