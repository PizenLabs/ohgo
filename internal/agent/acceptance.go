package agent

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// AcceptanceEvidence is the observed proof for the inferred acceptance
// conditions of a mutation request.
//
// It is runtime evidence, never model output. Satisfied is true when the
// requirement list is empty or every concrete artifact the request supplied is
// present in the changed source as read from disk. It proves the artifact
// exists in the source, not that the rendered page reaches or displays it; a
// behavioural observation remains a separate requirement.
type AcceptanceEvidence struct {
	// Satisfied reports whether every inferred requirement was observed.
	Satisfied bool
	// Detail explains the first missing or unreadable artifact in review
	// wording.
	Detail string
	// Missing lists the requirements this run did not observe.
	Missing []contract.AcceptanceRequirement
}

// acceptanceReadChunk bounds one file read while searching for a required
// literal. The overlap preserves a value split across a chunk boundary without
// loading a large file into memory.
const acceptanceReadChunk = 64 * 1024

// maxAcceptanceValueBytes bounds the literal a bounded source scan carries.
// Request inference already caps inferred links; this guards a manually
// constructed contract from allocating an unbounded overlap buffer.
const maxAcceptanceValueBytes = 8 * 1024

// acceptanceConcatChunk bounds one read while checking adjacent string
// concatenation, which is the only template/constant split a lexical scan can
// prove without evaluating the program.
const acceptanceConcatChunk = 32 * 1024

// AssessAcceptance verifies each inferred acceptance requirement against the
// source files the run changed.
//
// The disk is authoritative: an artifact absent from the final changed files
// is missing even if a tool payload or model message quoted it. When no changed
// source can be inspected (no workspace root or no attributed path), the
// requirement stays unsatisfied with an explicit unreadable reason instead of
// treating a tool payload as equivalent evidence.
func AssessAcceptance(requirements []contract.AcceptanceRequirement, root string, observedPaths []string) AcceptanceEvidence {
	result := AcceptanceEvidence{Satisfied: true}
	if len(requirements) == 0 {
		return result
	}
	var details []string
	for _, requirement := range requirements {
		value := strings.TrimSpace(requirement.Value)
		if value == "" {
			continue
		}
		if requirement.Kind != contract.AcceptanceContains && requirement.Kind != "" {
			result.Satisfied = false
			result.Missing = append(result.Missing, requirement)
			details = append(details, "unsupported inferred acceptance condition "+string(requirement.Kind))
			continue
		}
		observed, inspected := acceptanceValueObserved(root, observedPaths, value)
		if observed {
			continue
		}
		result.Satisfied = false
		result.Missing = append(result.Missing, requirement)
		label := requirement.Describe()
		if label == "" {
			label = value
		}
		if inspected {
			details = append(details, fmt.Sprintf("the changed source does not contain the requested %s", label))
		} else {
			details = append(details, fmt.Sprintf("the changed source could not be inspected to confirm the requested %s", label))
		}
	}
	if len(details) > 0 {
		result.Detail = strings.Join(details, "; ")
	}
	return result
}

// acceptanceValueObserved searches the changed source for value and reports
// whether at least one changed source file was actually inspectable.
func acceptanceValueObserved(root string, observedPaths []string, value string) (bool, bool) {
	if strings.TrimSpace(root) == "" || len(observedPaths) == 0 {
		return false, false
	}
	if len(value) > maxAcceptanceValueBytes {
		return false, true
	}
	inspected := false
	for _, rel := range observedPaths {
		if rel == "" || isRuntimeArtifactPath(rel) {
			continue
		}
		path := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		inspected = true
		if fileContainsAcceptanceValue(path, value) {
			return true, true
		}
	}
	return false, inspected
}

// fileContainsAcceptanceValue reports whether a changed source file contains
// the required artifact in a form that denotes the same value.
//
// Exact bytes are tried first. Bounded URL/escaping variants handle trailing
// slash differences, HTML/JSX entity escaping, JS slash escaping, and
// non-ASCII percent encoding. A final scan ignores quotes, whitespace, and
// string-concatenation plus signs, which covers an adjacent string split but
// never resolves an arbitrary runtime template expression.
func fileContainsAcceptanceValue(path, value string) bool {
	if value == "" {
		return true
	}
	if streamContainsAny(path, acceptanceValueVariants(value)) {
		return true
	}
	return fileContainsConcatenatedValue(path, value)
}

// fileContainsValue reports whether a regular file contains needle exactly,
// streaming in bounded chunks so a large changed file is not loaded whole.
func fileContainsValue(path, needle string) bool {
	return streamContainsAny(path, [][]byte{[]byte(needle)})
}

// streamContainsAny reports whether a file contains any needle, keeping one
// overlap window so a match split across chunks is still found.
func streamContainsAny(path string, needles [][]byte) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	maxLen := 0
	filtered := make([][]byte, 0, len(needles))
	for _, needle := range needles {
		if len(needle) == 0 {
			return true
		}
		filtered = append(filtered, needle)
		if len(needle) > maxLen {
			maxLen = len(needle)
		}
	}
	if len(filtered) == 0 {
		return false
	}
	overlap := maxLen - 1
	buf := make([]byte, acceptanceReadChunk+overlap)
	carry := 0
	for {
		n, readErr := file.Read(buf[carry:])
		window := buf[:carry+n]
		if n > 0 {
			for _, needle := range filtered {
				if bytes.Contains(window, needle) {
					return true
				}
			}
		}
		if readErr != nil || n == 0 {
			return false
		}
		keep := overlap
		if len(window) < keep {
			keep = len(window)
		}
		copy(buf[:keep], window[len(window)-keep:])
		carry = keep
	}
}

// acceptanceValueVariants returns bounded equivalent literals for value.
func acceptanceValueVariants(value string) [][]byte {
	base := []string{value}
	addBase := func(candidate string) {
		if candidate == "" || containsStringValue(base, candidate) {
			return
		}
		base = append(base, candidate)
	}
	if parsed, err := url.Parse(value); err == nil && parsed.Scheme != "" {
		normalized := *parsed
		normalized.Scheme = strings.ToLower(normalized.Scheme)
		normalized.Host = strings.ToLower(normalized.Host)
		addBase(normalized.String())
		if normalized.Host != "" || normalized.Scheme == "http" || normalized.Scheme == "https" {
			withSlash := normalized
			switch {
			case withSlash.Path == "":
				withSlash.Path = "/"
			case !strings.HasSuffix(withSlash.Path, "/"):
				withSlash.Path += "/"
			case withSlash.Path != "/":
				withSlash.Path = strings.TrimSuffix(withSlash.Path, "/")
			}
			withSlash.RawPath = ""
			addBase(withSlash.String())
		}
	}
	if encoded := percentEncodeNonASCII(value); encoded != value {
		addBase(encoded)
	}

	var variants []string
	add := func(candidate string) {
		if candidate != "" && !containsStringValue(variants, candidate) {
			variants = append(variants, candidate)
		}
	}
	for _, baseValue := range base {
		add(baseValue)
		if strings.ContainsAny(baseValue, "&<>\"'") {
			add(htmlEntityEscape(baseValue))
			if strings.Contains(baseValue, "&") {
				add(strings.ReplaceAll(baseValue, "&", "&#38;"))
				add(strings.ReplaceAll(baseValue, "&", "&#x26;"))
				add(strings.ReplaceAll(baseValue, "&", `\u0026`))
			}
		}
		if strings.Contains(baseValue, "/") {
			add(strings.ReplaceAll(baseValue, "/", `\/`))
		}
		if strings.ContainsAny(baseValue, "_*") {
			add(escapeMarkdownPunctuation(baseValue))
		}
	}
	out := make([][]byte, 0, len(variants))
	for _, candidate := range variants {
		out = append(out, []byte(candidate))
	}
	return out
}

func htmlEntityEscape(value string) string {
	return strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&#39;",
	).Replace(value)
}

func escapeMarkdownPunctuation(value string) string {
	return strings.NewReplacer("_", `\_`, "*", `\*`).Replace(value)
}

// percentEncodeNonASCII percent-encodes bytes outside visible ASCII plus
// spaces/control bytes, producing the encoded literal a URL parser commonly
// writes for a non-ASCII source value.
func percentEncodeNonASCII(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	changed := false
	for i := range len(value) {
		c := value[i]
		if c <= 0x20 || c >= 0x7f {
			fmt.Fprintf(&b, "%%%02X", c)
			changed = true
			continue
		}
		b.WriteByte(c)
	}
	if !changed {
		return value
	}
	return b.String()
}

func containsStringValue(values []string, candidate string) bool {
	for _, value := range values {
		if value == candidate {
			return true
		}
	}
	return false
}

// fileContainsConcatenatedValue checks a bounded literal split across adjacent
// quoted fragments ("https://…/" + "code"). It ignores quotes, whitespace, and
// concatenation plus signs, so separated fragments join into the required
// value while unrelated statements still leave syntax between them.
func fileContainsConcatenatedValue(path, value string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	needle := []byte(value)
	if len(needle) == 0 {
		return true
	}
	tail := make([]byte, 0, len(needle))
	combined := make([]byte, 0, len(needle)+acceptanceConcatChunk)
	filtered := make([]byte, 0, acceptanceConcatChunk)
	buf := make([]byte, acceptanceConcatChunk)
	for {
		n, readErr := file.Read(buf)
		if n > 0 {
			filtered = filtered[:0]
			for _, c := range buf[:n] {
				if acceptanceConcatenationNoise(c) {
					continue
				}
				filtered = append(filtered, c)
			}
			combined = append(combined[:0], tail...)
			combined = append(combined, filtered...)
			if bytes.Contains(combined, needle) {
				return true
			}
			keep := len(needle) - 1
			if keep > len(combined) {
				keep = len(combined)
			}
			tail = append(tail[:0], combined[len(combined)-keep:]...)
		}
		if readErr != nil || n == 0 {
			return false
		}
	}
}

// acceptanceConcatenationNoise are the bytes that carry no value in a string
// concatenation. Removing them joins adjacent fragments without joining
// separate statements, which still retain their punctuation.
func acceptanceConcatenationNoise(c byte) bool {
	switch c {
	case ' ', '\t', '\r', '\n', '"', '\'', '`', '+':
		return true
	default:
		return false
	}
}
