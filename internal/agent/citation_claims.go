package agent

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// ShellSourceRead is one file a shell command opens as content. It is the
// shared interpretation of commands such as "cd backend && sed -n '1,90p'
// layout/bounded_context.go" and "cat README.md".
//
// WholeFile is true only when the reader emitted the entire file into the
// command's output. A paged read is an observation of that page, not of the
// file's total length.
type ShellSourceRead struct {
	Path      string
	WholeFile bool
}

var (
	unopenedCitationPattern = regexp.MustCompile(
		`(?i)\b(?:not|never)\s+(?:been\s+)?(?:opened|read|inspected|examined)\b|` +
			`\bunverified\s+pointers?\b|\bplanned\s+(?:path|file|module|component)\b|` +
			`\bproposed\s+(?:path|file|module|component)s?\b|` +
			`\bdoes\s+not\s+exist\s+(?:in\s+the\s+workspace\s+)?yet\b|` +
			`\bnot\s+present\s+in\s+(?:this|the)\s+workspace\b|\bto\s+be\s+created\b`)
	// citationExistencePredicate matches a predicate whose claim stops at the
	// presence of the named paths. A listing observation proves exactly that
	// much, and nothing about what the file does.
	citationExistencePredicate = regexp.MustCompile(
		`(?i)\b(?:contains?|includes?|lists?|has|have|there\s+(?:is|are)|exists?|present|ships?|bundles?)\b`)
	// citationContentPredicate matches wording that descends from presence to
	// behavior. A citation attached to any of these is content evidence: the
	// file must have been opened.
	citationContentPredicate = regexp.MustCompile(
		`(?i)\b(?:uses?|used|using|implements?|implemented|calls?|invokes?|wires?|wired|` +
			`configures?|configured|stores?|stored|persists?|validates?|publishes?|renders?|` +
			`serves?|serving|runs?|running|connects?|parses?|converts?|handles?|exposes?|` +
			`supports?|integrates?|generates?|cites?|quotes?|defin(?:e|es|ed|ing)|declar(?:e|es|ed|ing)|` +
			`(?:is|are|was|were)\s+(?:in|inside|within)|found|drives?|owns?|routes?|mounts?|` +
			`schedules?|triggers?|wraps?|loads?|reads?|writes?|executes?|launches?|` +
			`installs?|builds?|build|tests?|lives?|resides?|located|sits?)\b`)
	// citationContentNoun matches a role noun that turns a bare path into a
	// content claim: "a search wrapper (lib/search.ts)" asserts what the file
	// is, which a listing cannot establish.
	citationContentNoun = regexp.MustCompile(
		`(?i)\b(?:wrappers?|layers?|clients?|servers?|modules?|components?|adapters?|` +
			`services?|engines?|apps?|applications?|utilit(?:y|ies)|helpers?|managers?|` +
			`handlers?|controllers?|interfaces?|structs?|functions?|classes?|methods?|` +
			`types?|constructors?|declarations?|` +
			`entry\s*points?|endpoints?|commands?|jobs?|workers?|consumers?|producers?|` +
			`middlewares?|plugins?|drivers?|implementations?|pipelines?|schedulers?|caches?)\b`)
	shellReadCommand   = regexp.MustCompile(`(?i)^(?:cat|sed|head|tail|nl|less|more|bat)$`)
	shellReadSeparator = regexp.MustCompile(`\s*(?:&&|\|\||;|\n)\s*`)
	shellSedRange      = regexp.MustCompile(`^[0-9]+(?:,[0-9]+)?[a-zA-Z]?$`)
	shellSedScript     = regexp.MustCompile(`^[sgy][/|#]`)
	shellNumericArg    = regexp.MustCompile(`^-?[0-9]+$`)
)

// claimClauseBoundary splits a sentence into the list clauses a path's content
// claim can be attributed to. A compound sentence ("script.js owns note
// persistence, and tui/approval.go is a small Go component") states one thing
// per clause; the predicate that makes a bare path mention evidence-pointing
// must belong to the clause the path appears in.
var claimClauseBoundary = regexp.MustCompile(`,\s+(?:and\s+|or\s+)?|\s+and\s+|\s+or\s+|;\s+`)

// ShellSourceReads returns the file paths a shell command opens as content.
//
// Models page large source files through sed/head/tail instead of the read
// tool. Treating those as an unopened file loses real observations and makes
// the audit contradict the transcript. The parser is deliberately bounded: it
// recognizes content readers, tracks cd, and ignores scripts and flags. It is
// not a shell interpreter and does not accept a listing or a search.
func ShellSourceReads(command string) []ShellSourceRead {
	command = filepath.ToSlash(command)
	if strings.TrimSpace(command) == "" {
		return nil
	}
	var reads []ShellSourceRead
	cwd := ""
	for _, segment := range shellReadSeparator.Split(command, -1) {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			continue
		}
		parts := strings.Split(segment, "|")
		first := strings.TrimSpace(parts[0])
		fields := strings.Fields(first)
		index := 0
		for index < len(fields) {
			token := strings.Trim(fields[index], `"'`)
			if token == "sudo" || token == "command" || token == "env" || strings.Contains(token, "=") {
				index++
				continue
			}
			break
		}
		if index >= len(fields) {
			continue
		}
		reader := strings.ToLower(strings.Trim(fields[index], "\"'"))
		if reader == "cd" {
			if index+1 < len(fields) {
				cwd = joinShellPath(cwd, strings.Trim(fields[index+1], "\"'"))
			}
			continue
		}
		if !shellReadCommand.MatchString(reader) {
			continue
		}
		paths, whole := shellReadPaths(reader, fields[index+1:])
		if len(parts) > 1 {
			whole = false
		}
		if len(paths) > 1 {
			whole = false
		}
		for _, path := range paths {
			reads = append(reads, ShellSourceRead{
				Path:      joinShellPath(cwd, path),
				WholeFile: whole,
			})
		}
	}
	return reads
}

// ShellEchoOnly reports whether a shell command can only print model-supplied
// text and can therefore never observe the repository. It is deliberately
// conservative: any pipeline, redirection, substitution, or non-printing
// program makes the answer false, so a command that reads or changes state is
// never classified as a model echo.
func ShellEchoOnly(command string) bool {
	command = strings.TrimSpace(command)
	if command == "" || strings.ContainsAny(command, "`<>") ||
		strings.Contains(command, "$(") || strings.Contains(command, "<<") {
		return false
	}
	// A single pipe is a pipeline; a double pipe is an operator that splits
	// segments below. Reject pipelines because a downstream program can read
	// state the echoed text did not describe.
	if strings.Contains(strings.ReplaceAll(command, "||", ""), "|") {
		return false
	}
	for _, segment := range shellReadSeparator.Split(command, -1) {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			continue
		}
		fields := strings.Fields(segment)
		index := 0
		for index < len(fields) {
			token := strings.Trim(fields[index], `"'`)
			if token == "sudo" || token == "command" || token == "env" ||
				strings.Contains(token, "=") {
				index++
				continue
			}
			break
		}
		if index >= len(fields) {
			continue
		}
		program := strings.ToLower(filepath.Base(strings.Trim(fields[index], `"'`)))
		switch program {
		case "echo", "printf", "true", ":":
		default:
			return false
		}
	}
	return true
}

// shellReadPaths extracts candidate file arguments. sed's script is not a
// path, and a reader flag is not a path. A redirection makes the output a
// partial capture, so it is never a whole-file measurement.
func shellReadPaths(reader string, args []string) ([]string, bool) {
	whole := reader == "cat" || reader == "nl" || reader == "bat"
	var paths []string
	for index := 0; index < len(args); index++ {
		arg := strings.Trim(args[index], "\"'")
		if arg == "" {
			continue
		}
		if arg == ">" || arg == ">>" || arg == "2>" || arg == "2>>" {
			whole = false
			break
		}
		if strings.ContainsAny(arg, "<>") {
			whole = false
			continue
		}
		if strings.HasPrefix(arg, "-") {
			if (reader == "head" || reader == "tail") && (arg == "-n" || arg == "-c") {
				index++
			}
			if reader == "sed" && (arg == "-e" || arg == "-f" || strings.HasPrefix(arg, "--expression") || strings.HasPrefix(arg, "--file")) {
				index++
			}
			if reader == "sed" && (arg == "-i" || arg == "--in-place") {
				return nil, false
			}
			continue
		}
		if reader == "sed" {
			if shellSedRange.MatchString(arg) || shellSedScript.MatchString(arg) {
				continue
			}
		}
		if (reader == "head" || reader == "tail") && shellNumericArg.MatchString(arg) {
			continue
		}
		paths = append(paths, arg)
	}
	return paths, whole
}

func joinShellPath(base, name string) string {
	name = strings.TrimPrefix(filepath.ToSlash(name), "./")
	if base == "" || strings.HasPrefix(name, "/") {
		return name
	}
	return strings.TrimSuffix(base, "/") + "/" + name
}

// A path citation is an evidence reference: the answer points the reader at the
// file that is supposed to establish its claim.
//
// "Search: FlexSearch with a build-time prebuilt index (lib/search.ts)" reads as
// proof because the coordinate looks inspected, but a listing proves only that
// the path exists. The run never opened the file, so the answer cannot tell a
// wired mechanism from a declared dependency — and the reader has no way to
// notice.
//
// Evidence-pointing is a property of the sentence's substance, not of its
// punctuation. A sentence that asserts content about a path (a behavior
// predicate or a role noun) points at that path as its evidence whether or not
// the path is wrapped in parentheses; keying the rule on the citation form let
// the answer plan accept "src/pattern.go defines Pattern.Match at lines
// 343-361" and the prose audit refuse the same path wrapped as
// "(src/pattern.go:343)" — the same claim, judged by formatting. Headings,
// inventories, and honest capability reports carry no content predicate and
// stay exempt, so a route table or an inventory answer is not forced into a
// review.

// citationClaimIssue checks every source file the answer cites as evidence.
func citationClaimIssue(sentence string, turns []Turn) *claimIssue {
	// A sentence that names a path in order to say it was not opened is an
	// explicit limitation, not a citation. The completion audit must not
	// demand evidence the answer already says it did not inspect.
	if unopenedCitationPattern.MatchString(sentence) {
		return nil
	}
	existenceOnly := false
	existenceClassified := false
	for _, match := range claimPathMatches(sentence) {
		path := strings.Trim(sentence[match[0]:match[1]], "`'\" ")
		if !isImplementationPath(path) {
			continue
		}
		if !citedAsEvidence(sentence, match[0]) {
			// A bare mention is evidence-pointing only when a behavior
			// predicate shares the path's own clause: "script.js owns note
			// persistence, and tui/approval.go is a small Go component" is one
			// sentence, but the predicate belongs to script.js. Role nouns
			// stay citation-form-only: they are too polysemous for a
			// bare-mention gate ("App Router" reads as the role noun "app").
			if !bareMentionContentClaim(sentence, match[0]) {
				continue
			}
		}
		if citationSourceObserved(turns, path) || shellSourceCitationObserved(turns, path) {
			continue
		}
		start, end := citationLineWindow(sentence, match[1])
		if coordinateObserved(turns, path, start, end) {
			continue
		}
		if !citedAsEvidence(sentence, match[0]) {
			// A bare content claim may be supported by another opened file's
			// content: "the job runs scripts/telemetry.py" is observed in the
			// workflow file the run read, not in the script. A listing of the
			// cited path (symbols, structure, inventory) is not that
			// observation — it names the path wholesale, which is exactly the
			// declared-dependency trap this audit exists for.
			if relatedContentObserved(turns, path) {
				continue
			}
		}
		// An existence claim is the one fact a listing establishes: the path is
		// present. Only a sentence that asserts nothing beyond presence may
		// take that evidence; a cited path whose contents the sentence
		// describes still requires the file to have been opened. The wording is
		// classified only for a citation no content observation supports.
		if !existenceClassified {
			existenceOnly = citationExistenceOnly(sentence)
			existenceClassified = true
		}
		if existenceOnly && citationPathExists(turns, path) {
			continue
		}
		return &claimIssue{
			Code: "unsupported_source_citation",
			Detail: fmt.Sprintf(
				"the answer cites %s as evidence, but the run never opened it; a listing proves the path exists, not what it implements. Read it or present the path as an unverified pointer",
				path),
			Claim:       path,
			Location:    claimLocation(sentence, path),
			Category:    "citation",
			Requirement: "source content for the cited path",
			Reference:   path,
			Action:      "read the cited path or present it as an unverified pointer",
		}
	}
	return nil
}

// citedAsEvidence reports whether the path is presented in an explicit citation
// form: parentheses or brackets, optionally inside inline code.
func citedAsEvidence(sentence string, start int) bool {
	i := start - 1
	for i >= 0 && (sentence[i] == '`' || sentence[i] == ' ' || sentence[i] == '\t') {
		i--
	}
	return i >= 0 && (sentence[i] == '(' || sentence[i] == '[')
}

// stripClaimPathProse removes path tokens and directory fragments from a
// sentence so the remaining prose can be classified without a filename reading
// as a behavior verb ("install.sh" is not "installs").
func stripClaimPathProse(sentence string) string {
	prose := claimPathPattern.ReplaceAllString(sentence, " ")
	return claimDirectoryPattern.ReplaceAllString(prose, " ")
}

// bareMentionContentClaim reports whether the clause containing the path
// position asserts content with a behavior predicate. Clauses are the list
// separators a compound sentence uses; a predicate in a sibling clause ("X
// owns Y, and path is a component") does not turn the path into evidence.
func bareMentionContentClaim(sentence string, start int) bool {
	offset := 0
	for _, clause := range claimClauseBoundary.Split(sentence, -1) {
		next := offset + len(clause)
		if start < next {
			return citationContentPredicate.MatchString(stripClaimPathProse(clause))
		}
		offset = next
	}
	return false
}

// relatedContentObserved reports a successful read of a DIFFERENT file whose
// text names the cited path, or a source-scoped grep doing the same. A
// workflow that names the script it runs, or a caller that names its callee,
// is an observation of that relationship made in opened content — the
// observation class is the opened file, not the cited one. A listing of the
// cited path (symbols, structure, inventory) is excluded: it names the path
// wholesale, which is exactly the declared-dependency trap this audit exists
// for.
func relatedContentObserved(turns []Turn, path string) bool {
	needle := strings.ToLower(filepath.ToSlash(strings.TrimSpace(path)))
	if needle == "" {
		return false
	}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.IsError || outcome.Refused() || outcome.Result.Rejected() {
				continue
			}
			if outcome.ToolName != "read" && !sourceObservationOutcome(outcome) {
				continue
			}
			if claimPathsMatch(outcomePath(outcome), path) {
				continue
			}
			// A test fixture naming a production path is not an observation of
			// that production file. Only a non-test observation may back a
			// production citation through related content.
			if IsTestPath(outcomePath(outcome)) && !IsTestPath(path) {
				continue
			}
			if contentMentionsPathOutsideTests(outcome.Result.Text, needle) {
				return true
			}
		}
	}
	return false
}

// contentMentionsPath reports a path token inside observation content. A byte
// that continues a longer path token ("scripts" inside "myscripts") is not the
// named path; a directory separator is, because relative renders prefix "./".
func contentMentionsPath(text, needle string) bool {
	lower := strings.ToLower(text)
	for offset := 0; ; {
		index := strings.Index(lower[offset:], needle)
		if index < 0 {
			return false
		}
		index += offset
		offset = index + 1
		if index > 0 && contentPathByte(lower[index-1]) {
			continue
		}
		end := index + len(needle)
		if end < len(lower) && contentPathByte(lower[end]) {
			// A trailing period at the end of a sentence ("in src/foo.go.")
			// is punctuation, not an extension; it continues the path token
			// only when a path character follows it ("src/foo.go.bak").
			if lower[end] != '.' || end+1 < len(lower) && contentPathByte(lower[end+1]) {
				continue
			}
		}
		return true
	}
}

// contentPathByte reports a byte that can extend a path token. The directory
// separator is excluded: "bin/scripts/x.sh" legitimately contains
// "scripts/x.sh".
func contentPathByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' ||
		b == '_' || b == '.' || b == '-'
}

// citationExistenceOnly reports a sentence whose claim stops at the presence of
// the cited paths.
//
// The path tokens are removed before the wording is classified: a filename such
// as install.sh must not read as the behavior verb "install". A role noun or a
// behavior verb in the remaining prose keeps the sentence a content claim, so
// "contains a search wrapper (lib/search.ts)" still needs the file.
func citationExistenceOnly(sentence string) bool {
	prose := stripClaimPathProse(sentence)
	if citationContentPredicate.MatchString(prose) || citationContentNoun.MatchString(prose) {
		return false
	}
	return citationExistencePredicate.MatchString(prose)
}

// citationPathExists reports a listing observation that named the path. A
// listing proves the path exists and nothing more, which is the one claim an
// existence sentence makes.
func citationPathExists(turns []Turn, path string) bool {
	path = filepath.ToSlash(strings.TrimSpace(path))
	if path == "" {
		return false
	}
	needles := []string{path}
	if !strings.HasPrefix(path, "./") {
		needles = append(needles, "./"+path)
	}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.IsError || outcome.Refused() || outcome.Result.Rejected() {
				continue
			}
			// A shell command is not a listing observation: it may print
			// arbitrary content, and the report's noise came from shell
			// leakage rather than the inventory tools.
			switch outcome.ToolName {
			case "ls", "glob", "find", "structure":
			default:
				continue
			}
			for _, needle := range needles {
				if listingNamesPath(outcome.Result.Text, needle) {
					return true
				}
			}
		}
	}
	return false
}

// listingNamesPath reports a whole-token occurrence of a repository path in a
// listing's text. A substring match would let `app.ts` claim `myapp.ts`.
func listingNamesPath(text, path string) bool {
	lower := strings.ToLower(filepath.ToSlash(text))
	needle := strings.ToLower(path)
	if needle == "" {
		return false
	}
	for offset := 0; ; {
		index := strings.Index(lower[offset:], needle)
		if index < 0 {
			return false
		}
		start := offset + index
		end := start + len(needle)
		offset = start + 1
		if start > 0 && listingPathByte(lower[start-1]) {
			continue
		}
		if end < len(lower) && listingPathByte(lower[end]) {
			continue
		}
		return true
	}
}

func listingPathByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' ||
		b == '_' || b == '.' || b == '-' || b == '/'
}

// shellSourceCitationObserved reports a successful shell content read of the
// cited path. Models frequently page a large Go file through `sed` instead of
// the read tool; refusing that observation would report a file as unopened even
// though its contents were in the run. Only a content reader counts, so a
// directory listing or a path mentioned in a command is still not evidence.
func shellSourceCitationObserved(turns []Turn, path string) bool {
	path = filepath.ToSlash(strings.TrimSpace(path))
	if path == "" {
		return false
	}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.ToolName != "bash" || outcome.Result.IsError || outcome.Refused() ||
				outcome.Result.Rejected() {
				continue
			}
			command := proposalArgString(outcome.Args, "command")
			for _, read := range ShellSourceReads(command) {
				if claimPathsMatch(read.Path, path) {
					return true
				}
			}
		}
	}
	return false
}

// citationLineWindow returns the line range the answer attaches to a cited
// path, or zero when it gives none. "service.go:490-502" and "service.go:490"
// are explicit matched-line citations.
func citationLineWindow(sentence string, afterPath int) (int, int) {
	if afterPath < 0 || afterPath >= len(sentence) {
		return 0, 0
	}
	rest := sentence[afterPath:]
	limit := len(rest)
	if limit > 24 {
		limit = 24
	}
	rest = strings.TrimLeft(rest[:limit], " `'\"")
	if rest == "" || (rest[0] != ':' && rest[0] != '#') {
		return 0, 0
	}
	rest = rest[1:]
	if rest == "" {
		return 0, 0
	}
	start := 0
	for start < len(rest) && rest[start] >= '0' && rest[start] <= '9' {
		start++
	}
	if start == 0 {
		return 0, 0
	}
	first, ok := claimCountAllowZero(rest[:start])
	if !ok || first <= 0 {
		return 0, 0
	}
	last := first
	if start < len(rest) && rest[start] == '-' {
		digits := start + 1
		end := digits
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end > digits {
			if value, valid := claimCountAllowZero(rest[digits:end]); valid && value >= first {
				last = value
			}
		}
	}
	return first, last
}

// coordinateObserved reports an observation that binds the cited path to a
// specific line. The tools render that binding in three shapes: an inline
// "path:line:" hit, a grouped search block ("path:" header followed by
// "  line: content" lines), and a structural edge ("path: P" with a sibling
// "line: N"). Recognition was first keyed on tool name and wire format, so
// the audit read the repository's own grep renderer and structural index as
// "the file was never opened" and demanded reads of evidence the run already
// held. A line binding is line-scoped evidence: when the answer cites a line
// window, the bound line must fall inside it, so a citation cannot borrow an
// unrelated coordinate from the same file. A path named without a line
// binding is still only a name — that remains a listing's worth of evidence.
func coordinateObserved(turns []Turn, path string, windowStart, windowEnd int) bool {
	needle := strings.ToLower(filepath.ToSlash(strings.TrimSpace(path)))
	if needle == "" {
		return false
	}
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if !repositoryObservation(outcome) || staleOrUntrustedCoordinates(outcome) {
				continue
			}
			// A coordinate mentioned inside a test file's content is a fixture,
			// not an observation of the production file it names.
			if IsTestPath(outcomePath(outcome)) && !IsTestPath(path) {
				continue
			}
			if bindsPathLine(outcome.Result.Text, needle, windowStart, windowEnd) {
				return true
			}
		}
	}
	return false
}

// staleOrUntrustedCoordinates reports an observation whose line numbers came
// from a stale external index or an untrusted external payload. Those are
// candidates to verify with a live read/grep, never citation evidence.
func staleOrUntrustedCoordinates(outcome ToolOutcome) bool {
	details, ok := outcome.Result.Details.(map[string]any)
	if !ok {
		return false
	}
	if stale, ok := details["stale_coordinates"].(bool); ok && stale {
		return true
	}
	if trust, ok := details["trust"].(string); ok && strings.EqualFold(strings.TrimSpace(trust), "untrusted") {
		return true
	}
	return false
}

// bindsPathLine scans one observation's text for a line the text binds to
// needle, in any rendered coordinate shape.
func bindsPathLine(text, needle string, windowStart, windowEnd int) bool {
	lines := strings.Split(strings.ToLower(text), "\n")
	for index := range lines {
		line := lines[index]
		if inlineLineBinding(line, needle, windowStart, windowEnd) {
			return true
		}
		if pathKeyValue(line, needle) {
			if siblingLineBinding(lines, index, windowStart, windowEnd) {
				return true
			}
			continue
		}
		if groupedSearchHeader(line, needle) {
			if groupedSearchBinding(lines, index, windowStart, windowEnd) {
				return true
			}
		}
	}
	return false
}

// inlineLineBinding reports a "path:line:" coordinate on a single line.
// A byte before the needle that continues a longer path ("myapp.ts" inside
// "yourapp.ts") is not an observation of the claimed path; a directory
// separator is, because the tools render relative paths under "./" or a
// scope prefix.
func inlineLineBinding(line, needle string, windowStart, windowEnd int) bool {
	for offset := 0; ; {
		index := strings.Index(line[offset:], needle)
		if index < 0 {
			return false
		}
		index += offset
		offset = index + 1
		if index > 0 && inlinePathByte(line[index-1]) {
			continue
		}
		if lineOwnedByAnotherPath(line, index, needle) {
			continue
		}
		rest := line[index+len(needle):]
		if rest == "" || (rest[0] != ':' && rest[0] != '-') {
			continue
		}
		digits := 1
		for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
			digits++
		}
		if digits == 1 {
			continue
		}
		number, ok := claimCountAllowZero(rest[1:digits])
		if !ok || number <= 0 {
			continue
		}
		if windowStart > 0 && (number < windowStart || number > windowEnd) {
			continue
		}
		return true
	}
}

// lineOwnedByAnotherPath reports that the coordinate appears inside the
// content of a rendered search hit belonging to a different file. A test
// fixture whose line says "catalog.go:500" is not an observation of
// catalog.go:500; the hit prefix names the file that was actually searched.
func lineOwnedByAnotherPath(line string, matchIndex int, needle string) bool {
	if matchIndex <= 0 {
		return false
	}
	prefix := strings.TrimLeft(line[:matchIndex], " \t-*`")
	first := strings.IndexByte(prefix, ':')
	if first <= 0 {
		return false
	}
	owner := strings.Trim(prefix[:first], " \t`'\"")
	if owner == "" || !strings.Contains(owner, ".") {
		return false
	}
	rest := prefix[first+1:]
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if digits == 0 {
		return false
	}
	return !claimPathsMatch(owner, needle)
}

// contentMentionsPathOutsideTests reports a path token in observation content
// while ignoring rendered test-file blocks and search hits owned by test
// files. Test fixtures routinely embed literal production coordinates; they
// are not observations of the production file.
func contentMentionsPathOutsideTests(text, needle string) bool {
	if !contentMentionsPath(text, needle) {
		return false
	}
	lines := strings.Split(text, "\n")
	inTestBlock := false
	for _, raw := range lines {
		line := strings.ToLower(strings.TrimSpace(raw))
		if line == "" {
			inTestBlock = false
			continue
		}
		if strings.HasSuffix(line, ":") {
			header := strings.TrimSpace(strings.TrimSuffix(line, ":"))
			if pathLike(header) {
				inTestBlock = IsTestPath(header)
				continue
			}
		}
		if inTestBlock {
			continue
		}
		if owner := renderedLineOwner(line); owner != "" && IsTestPath(owner) {
			continue
		}
		if contentMentionsPath(raw, needle) {
			return true
		}
	}
	return false
}

// renderedLineOwner returns the file path prefix of a rendered "path:line:"
// search hit, or "" when the line has no such prefix.
func renderedLineOwner(line string) string {
	first := strings.IndexByte(line, ':')
	if first <= 0 {
		return ""
	}
	owner := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line[:first]), "-*"))
	if !pathLike(owner) {
		return ""
	}
	rest := line[first+1:]
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if digits == 0 {
		return ""
	}
	return owner
}

func pathLike(value string) bool {
	value = strings.TrimSpace(value)
	return strings.Contains(value, "/") || strings.Contains(value, ".")
}

// inlinePathByte reports a byte that can extend a path token backwards. The
// directory separator is excluded: "./src/x.go" legitimately contains
// "src/x.go".
func inlinePathByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' ||
		b == '_' || b == '.' || b == '-'
}

// pathKeyValue reports a line that names a path as the value of a path key,
// as the structural renderers emit: "- path: src/result.go" and
// "- callee_path: src/result.go" both end in "path: <needle>".
func pathKeyValue(line, needle string) bool {
	_, ok := strings.CutSuffix(line, "path: "+needle)
	return ok
}

// siblingLineBinding reports a line coordinate bound to the path key at
// pathIndex. The scan stays inside the entry: a blank line or the next "-"
// entry ends it, so an entry's line is never borrowed by another.
func siblingLineBinding(lines []string, pathIndex, windowStart, windowEnd int) bool {
	for i := pathIndex + 1; i < len(lines) && i <= pathIndex+8; i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "- ") {
			return false
		}
		for _, key := range []string{"line:", "caller_line:", "callee_line:"} {
			if !strings.HasPrefix(trimmed, key) {
				continue
			}
			raw := strings.TrimSpace(trimmed[len(key):])
			digits := 0
			for digits < len(raw) && raw[digits] >= '0' && raw[digits] <= '9' {
				digits++
			}
			if digits == 0 {
				break
			}
			number, ok := claimCountAllowZero(raw[:digits])
			if !ok || number <= 0 {
				break
			}
			if windowStart > 0 && (number < windowStart || number > windowEnd) {
				break
			}
			return true
		}
	}
	return false
}

// groupedSearchHeader reports a search block header: the path alone on its
// line, terminated by the colon the grouped grep renderer writes.
func groupedSearchHeader(line, needle string) bool {
	return strings.TrimSuffix(line, ":") == needle
}

// groupedSearchBinding reports a line bound by the block under a grouped
// header: "  744: content" lines belong to the header's path until a blank
// line or the next header ends the block.
func groupedSearchBinding(lines []string, headerIndex, windowStart, windowEnd int) bool {
	for i := headerIndex + 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasSuffix(trimmed, ":") {
			return false
		}
		digits := 0
		for digits < len(trimmed) && trimmed[digits] >= '0' && trimmed[digits] <= '9' {
			digits++
		}
		if digits == 0 || digits == len(trimmed) || trimmed[digits] != ':' {
			continue
		}
		number, ok := claimCountAllowZero(trimmed[:digits])
		if !ok || number <= 0 {
			continue
		}
		if windowStart > 0 && (number < windowStart || number > windowEnd) {
			continue
		}
		return true
	}
	return false
}

// citationSourceObserved reports a whole-path source observation: a read or a
// path-scoped grep of the cited file itself. A manifest entry or a path named
// without a coordinate is not source content; a line binding is, and
// coordinateObserved covers it.
func citationSourceObserved(turns []Turn, path string) bool {
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Result.IsError || outcome.Refused() {
				continue
			}
			if !claimPathsMatch(outcomePath(outcome), path) {
				continue
			}
			if sourceObservationOutcome(outcome) {
				return true
			}
		}
	}
	return false
}
