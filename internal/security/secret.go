package security

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// SecretKind classifies one detected credential or secret material.
//
// The taxonomy is data: it names what was observed so evidence can report it
// without carrying the value. A consumer never decides authority from a kind.
type SecretKind string

// Secret classes detected by the boundary.
const (
	SecretKindAPIKey            SecretKind = "api_key"
	SecretKindAccessToken       SecretKind = "access_token"
	SecretKindBearerToken       SecretKind = "bearer_token"
	SecretKindOAuthToken        SecretKind = "oauth_token"
	SecretKindPassword          SecretKind = "password"
	SecretKindDatabasePassword  SecretKind = "database_password"
	SecretKindConnectionString  SecretKind = "database_connection_string"
	SecretKindCloudCredential   SecretKind = "cloud_credential"
	SecretKindAWSAccessKey      SecretKind = "aws_access_key"
	SecretKindAWSSecretKey      SecretKind = "aws_secret_key"
	SecretKindPrivateKey        SecretKind = "private_key"
	SecretKindSSHPrivateKey     SecretKind = "ssh_private_key"
	SecretKindJWT               SecretKind = "jwt"
	SecretKindWebhookSecret     SecretKind = "webhook_secret"
	SecretKindServiceCredential SecretKind = "service_credential"
	SecretKindClientSecret      SecretKind = "client_secret"
	SecretKindAuthorization     SecretKind = "authorization_header"
	SecretKindCookie            SecretKind = "cookie"
	SecretKindSessionSecret     SecretKind = "session_secret"
	SecretKindSecret            SecretKind = "secret"
	SecretKindCredential        SecretKind = "credential"
)

// Confidence records how strongly the detector believes a span is secret.
//
// It is evidence for policy and diagnostics, never a reason to leave a
// high-confidence finding unredacted.
type Confidence string

// Confidence levels.
const (
	ConfidenceHigh   Confidence = "high"
	ConfidenceMedium Confidence = "medium"
	ConfidenceLow    Confidence = "low"
)

// DetectionSource names the deterministic signal that produced a finding.
type DetectionSource string

// Detection sources.
const (
	DetectionSourcePath       DetectionSource = "path"
	DetectionSourceKeyName    DetectionSource = "key_name"
	DetectionSourceStructured DetectionSource = "structured_config"
	DetectionSourcePattern    DetectionSource = "known_pattern"
	DetectionSourceEntropy    DetectionSource = "entropy"
	DetectionSourcePrivateKey DetectionSource = "private_key_marker"
	DetectionSourceConnection DetectionSource = "connection_string"
	DetectionSourceHeader     DetectionSource = "http_header"
	DetectionSourceURL        DetectionSource = "url"
)

// Position locates a finding inside the scanned text.
//
// Offsets are byte offsets; Line and Column are 1-based. The boundary reports
// positions for correlation and audit, never the bytes at those positions.
type Position struct {
	Line   int `json:"line,omitempty"`
	Column int `json:"column,omitempty"`
	Offset int `json:"offset,omitempty"`
}

// SecretFinding is the structured observation of one sensitive span.
//
// It deliberately carries no value, no reversible encoding, and no partial
// slice of the secret. Path is the requesting coordinate when the runtime knows
// it; an unknown path stays empty rather than being guessed.
type SecretFinding struct {
	Path       string          `json:"path,omitempty"`
	Kind       SecretKind      `json:"kind"`
	Start      Position        `json:"start"`
	End        Position        `json:"end"`
	Confidence Confidence      `json:"confidence"`
	Source     DetectionSource `json:"source"`
}

// SecretVisibility states what a caller may expose for a detected secret.
//
// PUBLIC is the only state that permits raw content; it is never assigned when
// a secret was detected. REDACTED preserves structure with sensitive spans
// replaced. METADATA_ONLY and HUMAN_ONLY withhold content from the model while
// still allowing evidence of detection. BLOCKED refuses the content through the
// requesting capability.
type SecretVisibility string

// Visibility classes.
const (
	VisibilityPublic       SecretVisibility = "PUBLIC"
	VisibilityRedacted     SecretVisibility = "REDACTED"
	VisibilityMetadataOnly SecretVisibility = "METADATA_ONLY"
	VisibilityHumanOnly    SecretVisibility = "HUMAN_ONLY"
	VisibilityBlocked      SecretVisibility = "BLOCKED"
)

// NormalizeSecretVisibility maps a stored value to a known visibility.
//
// An unknown or PUBLIC value becomes REDACTED: a configuration typo must never
// widen secret exposure to raw content.
func NormalizeSecretVisibility(value string) SecretVisibility {
	switch SecretVisibility(strings.ToUpper(strings.TrimSpace(value))) {
	case VisibilityRedacted:
		return VisibilityRedacted
	case VisibilityMetadataOnly:
		return VisibilityMetadataOnly
	case VisibilityHumanOnly:
		return VisibilityHumanOnly
	case VisibilityBlocked:
		return VisibilityBlocked
	default:
		return VisibilityRedacted
	}
}

// SecretScanStatus names the boundary's truthful outcome.
type SecretScanStatus string

// Scan statuses.
const (
	// SecretScanDisabled means the human explicitly disabled the boundary.
	SecretScanDisabled SecretScanStatus = "DISABLED"
	// SecretScanClean means the scan completed and found nothing.
	SecretScanClean SecretScanStatus = "CLEAN"
	// SecretScanRedacted means secrets were detected and replaced in the view.
	SecretScanRedacted SecretScanStatus = "SECRET_REDACTED"
	// SecretScanDetected means secrets were detected and content was withheld
	// under a metadata/human-only visibility.
	SecretScanDetected SecretScanStatus = "SECRET_DETECTED"
	// SecretScanBlocked means the visibility refused the content entirely.
	SecretScanBlocked SecretScanStatus = "SECRET_BLOCKED"
	// SecretScanFailed means the scanner could not complete. It never means safe.
	SecretScanFailure SecretScanStatus = "SCANNER_FAILURE"
)

// SecretPolicy is the Control Plane's deterministic visibility policy.
//
// The zero value is safe: the boundary is active and resolves to REDACTED.
// Disabled exists only for an explicit human configuration switch; no model
// output, tool argument, or workspace mode can set it.
type SecretPolicy struct {
	// Disabled turns the boundary off. The zero value is false (active).
	Disabled bool
	// Visibility is the ceiling applied when secrets are detected. Empty or
	// unknown resolves to REDACTED.
	Visibility SecretVisibility
}

// DefaultSecretPolicy returns the safe default policy: enabled, redacted view.
func DefaultSecretPolicy() SecretPolicy {
	return SecretPolicy{Visibility: VisibilityRedacted}
}

// Normalized fills defaults and replaces any unrecognised ceiling with REDACTED.
func (p SecretPolicy) Normalized() SecretPolicy {
	if p.Visibility == "" {
		p.Visibility = VisibilityRedacted
		return p
	}
	p.Visibility = NormalizeSecretVisibility(string(p.Visibility))
	return p
}

// Active reports whether the boundary is enabled.
func (p SecretPolicy) Active() bool { return !p.Disabled }

// SecretContext describes where model-visible content came from.
//
// It is supplied by trusted runtime code, never by model prose. Path and
// Command are source hints used to raise confidence for structured values in
// files or environments that conventionally carry credentials; they are not
// authority and never cause content to be disclosed.
type SecretContext struct {
	Tool    string
	Path    string
	Command string
	URL     string
	Source  string
}

// SecretScan is the result of passing one text through the boundary.
type SecretScan struct {
	// Text is the only model-visible form of the input. On redaction it has
	// sensitive spans replaced; on metadata/block/failure it carries metadata
	// only and never original content.
	Text string
	// Findings hold structured observations (never values).
	Findings []SecretFinding
	// Visibility is the strictest scope applied to this scan.
	Visibility SecretVisibility
	// Status distinguishes clean, redacted, detected, blocked, and failure.
	Status SecretScanStatus
	// Redacted reports that sensitive spans were replaced in Text.
	Redacted bool
	// Blocked reports that content was withheld by policy.
	Blocked bool
	// Failed reports a scanner/policy failure. Callers must fail closed and
	// never treat it as a clean scan.
	Failed bool
	// Failure names why the scan failed, without including secret content.
	Failure string
}

// MaxSecretScanBytes bounds one scan. Tool outputs are already bounded far
// below this; a caller that supplied more is refused fail-closed rather than
// allowed to stream unscanned bytes to the model.
const MaxSecretScanBytes = 8 * 1024 * 1024

// SecretMarker returns the default non-reversible replacement for one span.
//
// The marker carries no prefix, suffix, or partial value of the secret. It is
// deterministic per position within one scan so surrounding reasoning can
// correlate two mentions in the same view.
func SecretMarker(index int) string {
	return fmt.Sprintf("$$SECRET%d$$", index)
}

// secretMarkerPattern matches the non-reversible marker SecretMarker emits.
// It is the only form the boundary produces, so a content audit and the
// renderers share one definition instead of re-declaring "$$SECRET...$$".
var secretMarkerPattern = regexp.MustCompile(`\$\$SECRET\d+\$\$`)

// ContainsSecretMarker reports whether data contains a secret-boundary
// redaction marker such as "$$SECRET1$$".
//
// A marker belongs in a model-visible tool result, never in source the model
// writes back to the workspace: writing one would persist a placeholder where
// a real value must be. The check is over bytes so a bounded file scanner can
// reuse it without decoding the whole file.
func ContainsSecretMarker(data []byte) bool {
	return secretMarkerPattern.Match(data)
}

// SecretRedactedText is the human/model-readable replacement used when a
// redaction marker must not appear in assistant-authored reasoning or answers.
const SecretRedactedText = "[redacted]"

// StripSecretMarkers replaces boundary markers with a neutral placeholder.
//
// Tool results may carry deterministic markers so surrounding reasoning can
// correlate redacted spans. Assistant reasoning/answer text must never repeat
// those markers: a model echoing a tool output would otherwise inject the
// runtime placeholder back into its own published text and next-request
// history.
func StripSecretMarkers(text string) string {
	if !strings.Contains(text, "$$SECRET") {
		return text
	}
	return secretMarkerPattern.ReplaceAllString(text, SecretRedactedText)
}

// ScanSecrets is the single Secret Boundary entry point.
//
// Detection is deterministic and content-local. The function is total for
// inputs within MaxSecretScanBytes; an oversized input returns a failed scan
// with no original content so a caller cannot mistake it for clean.
func (p SecretPolicy) ScanSecrets(text string, ctx SecretContext) SecretScan {
	policy := p.Normalized()
	if !policy.Active() {
		return SecretScan{
			Text:       text,
			Visibility: VisibilityPublic,
			Status:     SecretScanDisabled,
		}
	}
	if len(text) > MaxSecretScanBytes {
		scan := SecretScan{
			Text:       secretMetadata(policy.Visibility, nil, ctx, "scan_limit_exceeded"),
			Visibility: VisibilityBlocked,
			Status:     SecretScanFailure,
			Blocked:    true,
			Failed:     true,
			Failure:    "scan_limit_exceeded",
		}
		return scan
	}
	if text == "" {
		return SecretScan{Text: text, Visibility: VisibilityPublic, Status: SecretScanClean}
	}

	spans := detectSecretSpans(text, ctx)
	if len(spans) == 0 {
		return SecretScan{Text: text, Visibility: VisibilityPublic, Status: SecretScanClean}
	}

	// Build findings from the original spans before overlapping spans are
	// merged for rendering, deduplicating exact duplicates.
	findings := findingsFromSpans(text, spans, ctx)
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].Start.Offset != findings[j].Start.Offset {
			return findings[i].Start.Offset < findings[j].Start.Offset
		}
		if findings[i].End.Offset != findings[j].End.Offset {
			return findings[i].End.Offset < findings[j].End.Offset
		}
		return findings[i].Kind < findings[j].Kind
	})

	ceiling := policy.Visibility
	if ceiling != VisibilityRedacted && ceiling != VisibilityMetadataOnly &&
		ceiling != VisibilityHumanOnly && ceiling != VisibilityBlocked {
		ceiling = VisibilityRedacted
	}
	if ceiling != VisibilityRedacted {
		scan := SecretScan{
			Text:       secretMetadata(ceiling, findings, ctx, ""),
			Findings:   findings,
			Visibility: ceiling,
		}
		if ceiling == VisibilityBlocked {
			scan.Status = SecretScanBlocked
			scan.Blocked = true
		} else {
			scan.Status = SecretScanDetected
		}
		return scan
	}

	redacted := renderRedacted(text, spans)
	return SecretScan{
		Text:       redacted,
		Findings:   findings,
		Visibility: VisibilityRedacted,
		Status:     SecretScanRedacted,
		Redacted:   true,
	}
}

// RedactSecrets is a convenience wrapper returning only the safe text.
func RedactSecrets(text string, ctx SecretContext) string {
	return DefaultSecretPolicy().ScanSecrets(text, ctx).Text
}

// ValidateSecretPolicy converts a stored visibility string to a safe policy.
func ValidateSecretPolicy(enabled bool, visibility string) SecretPolicy {
	if !enabled {
		return SecretPolicy{Disabled: true, Visibility: VisibilityRedacted}
	}
	return SecretPolicy{Visibility: NormalizeSecretVisibility(visibility)}
}

// secretSpan is one absolute byte range detected in the input.
type secretSpan struct {
	start      int
	end        int
	kind       SecretKind
	confidence Confidence
	source     DetectionSource
}

// renderRedacted replaces merged overlapping spans with deterministic markers.
func renderRedacted(text string, spans []secretSpan) string {
	merged := mergeSpans(spans)
	var sb strings.Builder
	sb.Grow(len(text))
	last := 0
	for i, span := range merged {
		if span.start < last {
			continue
		}
		if span.start > last {
			sb.WriteString(text[last:span.start])
		}
		sb.WriteString(SecretMarker(i + 1))
		last = span.end
	}
	if last < len(text) {
		sb.WriteString(text[last:])
	}
	return sb.String()
}

// mergeSpans sorts spans and merges any overlap so no fragment of a secret can
// survive between two adjacent detections of the same value.
func mergeSpans(spans []secretSpan) []secretSpan {
	if len(spans) == 0 {
		return nil
	}
	ordered := append([]secretSpan(nil), spans...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].start != ordered[j].start {
			return ordered[i].start < ordered[j].start
		}
		return ordered[i].end > ordered[j].end
	})
	out := make([]secretSpan, 0, len(ordered))
	for _, span := range ordered {
		if span.start < 0 || span.end <= span.start {
			continue
		}
		if len(out) == 0 {
			out = append(out, span)
			continue
		}
		last := &out[len(out)-1]
		if span.start < last.end {
			if span.end > last.end {
				last.end = span.end
			}
			// Keep the stronger classification for diagnostics; rendering
			// only needs the merged range.
			if confidenceRank(span.confidence) > confidenceRank(last.confidence) {
				last.kind = span.kind
				last.confidence = span.confidence
				last.source = span.source
			}
			continue
		}
		out = append(out, span)
	}
	return out
}

// confidenceRank orders confidence for representative classification.
func confidenceRank(c Confidence) int {
	switch c {
	case ConfidenceHigh:
		return 3
	case ConfidenceMedium:
		return 2
	default:
		return 1
	}
}

// findingsFromSpans converts byte ranges into structured findings.
func findingsFromSpans(text string, spans []secretSpan, ctx SecretContext) []SecretFinding {
	lines := lineStarts(text)
	out := make([]SecretFinding, 0, len(spans))
	seen := map[string]bool{}
	for _, span := range spans {
		if span.start < 0 || span.end <= span.start || span.end > len(text) {
			continue
		}
		key := fmt.Sprintf("%d:%d:%s", span.start, span.end, span.kind)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, SecretFinding{
			Path:       ctx.Path,
			Kind:       span.kind,
			Start:      positionAt(lines, span.start),
			End:        positionAt(lines, span.end),
			Confidence: span.confidence,
			Source:     span.source,
		})
	}
	return out
}

// lineStarts returns the byte offset of every 1-based line start.
func lineStarts(text string) []int {
	starts := []int{0}
	for i := range len(text) {
		if text[i] == '\n' && i+1 < len(text) {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// positionAt resolves a byte offset to a 1-based line and column.
func positionAt(starts []int, offset int) Position {
	line := sort.Search(len(starts), func(i int) bool { return starts[i] > offset })
	if line < 1 {
		line = 1
	}
	start := starts[line-1]
	return Position{Line: line, Column: offset - start + 1, Offset: offset}
}

// secretMetadata renders a truthful metadata-only view with no original text.
func secretMetadata(visibility SecretVisibility, findings []SecretFinding, ctx SecretContext, failure string) string {
	kinds := uniqueSecretKinds(findings)
	var sb strings.Builder
	sb.WriteString("[secret boundary: ")
	if failure != "" {
		sb.WriteString("status=SCANNER_FAILURE reason=")
		sb.WriteString(singleLine(failure))
		sb.WriteString(" ")
	}
	if len(findings) == 0 {
		sb.WriteString("contains_secret=true")
	} else {
		sb.WriteString("contains_secret=true")
	}
	if ctx.Path != "" {
		sb.WriteString(" path=")
		sb.WriteString(singleLine(ctx.Path))
	}
	if len(kinds) > 0 {
		sb.WriteString(" secret_types=[")
		sb.WriteString(strings.Join(kinds, ","))
		sb.WriteString("]")
	}
	if len(findings) > 0 {
		fmt.Fprintf(&sb, " secrets=%d", len(findings))
	}
	sb.WriteString(" visibility=")
	sb.WriteString(string(visibility))
	sb.WriteString("]")
	return sb.String()
}

// uniqueSecretKinds returns sorted unique kinds for metadata evidence.
func uniqueSecretKinds(findings []SecretFinding) []string {
	seen := map[SecretKind]bool{}
	var kinds []string
	for _, f := range findings {
		if f.Kind == "" || seen[f.Kind] {
			continue
		}
		seen[f.Kind] = true
		kinds = append(kinds, string(f.Kind))
	}
	sort.Strings(kinds)
	return kinds
}

// singleLine collapses control characters for metadata fields.
func singleLine(value string) string {
	value = strings.ReplaceAll(value, "\n", " ")
	value = strings.ReplaceAll(value, "\r", " ")
	return strings.TrimSpace(value)
}

// SecretContextFor derives the trusted scan context from a tool invocation.
//
// It reads only typed argument fields the runtime already validated. A model
// cannot supply a context hint that changes policy; the hint only raises
// confidence for content that is already detected.
func SecretContextFor(toolName string, args map[string]any) SecretContext {
	ctx := SecretContext{Tool: toolName}
	if args == nil {
		return ctx
	}
	for _, key := range []string{"path", "file", "file_path", "target"} {
		if value, ok := args[key].(string); ok && strings.TrimSpace(value) != "" {
			ctx.Path = strings.TrimSpace(value)
			break
		}
	}
	if value, ok := args["command"].(string); ok {
		ctx.Command = value
		if ctx.Path == "" {
			for _, token := range commandPathTokens(value) {
				if SecretFileReason(token) != "" {
					ctx.Path = token
					break
				}
			}
		}
	}
	if value, ok := args["url"].(string); ok {
		ctx.URL = value
	}
	if value, ok := args["server"].(string); ok && strings.TrimSpace(value) != "" {
		ctx.Source = strings.TrimSpace(value)
	}
	return ctx
}
