package security

import (
	"math"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// secretNames are exact filenames that conventionally hold credential material.
// The list is shared by the model boundary and the commit classifier so two
// subsystems cannot drift on what a secret file is.
var secretNames = map[string]bool{
	".env": true, ".netrc": true, ".npmrc": true, ".pypirc": true,
	".git-credentials": true, ".htpasswd": true, ".pgpass": true,
	"id_rsa": true, "id_dsa": true, "id_ecdsa": true, "id_ed25519": true,
	"credentials": true, "secrets": true,
}

// secretSuffixes are extensions that conventionally hold private key material.
var secretSuffixes = []string{".pem", ".key", ".p12", ".pfx", ".keystore", ".jks", ".secret", ".secrets"}

// SecretFileReason names why a path is credential material, or "".
//
// It is a path signal, not proof of content: the boundary still scans content
// and never hides a benign configuration value solely because of its filename.
func SecretFileReason(path string) string {
	clean := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(path), "./"), "\\", "/"))
	if clean == "" {
		return ""
	}
	base := pathBase(clean)
	if secretNames[base] {
		return "credential or secret file"
	}
	if base == ".env" || (strings.HasPrefix(base, ".env.") &&
		base != ".env.example" && base != ".env.sample" &&
		base != ".env.template" && base != ".env.dist") {
		return "environment file may contain secrets"
	}
	if strings.HasSuffix(base, ".env") {
		return "environment file may contain secrets"
	}
	if strings.HasPrefix(base, "credentials.") || strings.HasPrefix(base, "secrets.") {
		return "credential or secret file"
	}
	for _, suffix := range secretSuffixes {
		if strings.HasSuffix(base, suffix) {
			return "credential or private key file"
		}
	}
	if strings.HasSuffix(clean, "/.aws/credentials") ||
		strings.HasSuffix(clean, "/.docker/config.json") ||
		strings.HasSuffix(clean, "/.kube/config") {
		return "credential or secret file"
	}
	return ""
}

// pathBase returns the final path component of a slash-separated path.
func pathBase(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[i+1:]
	}
	return path
}

// HasPrivateKeyHeader reports whether text carries a private-key block header.
func HasPrivateKeyHeader(text string) bool {
	upper := strings.ToUpper(text)
	return strings.Contains(upper, "BEGIN RSA PRIVATE KEY") ||
		strings.Contains(upper, "BEGIN OPENSSH PRIVATE KEY") ||
		strings.Contains(upper, "BEGIN EC PRIVATE KEY") ||
		strings.Contains(upper, "BEGIN DSA PRIVATE KEY") ||
		strings.Contains(upper, "BEGIN PRIVATE KEY") ||
		strings.Contains(upper, "BEGIN ENCRYPTED PRIVATE KEY") ||
		strings.Contains(upper, "BEGIN PGP PRIVATE KEY BLOCK")
}

var (
	// reKeyValue recognizes structured assignments across .env, JSON, YAML,
	// TOML, INI, shell, and source literals. The value groups preserve quotes
	// so redaction replaces only the inner bytes.
	reKeyValue = regexp.MustCompile(`(?m)(?:^|[\s{,(;:\[?&+*\-"'])(?:-\s+)?(?:"([A-Za-z_][A-Za-z0-9_.\-/]*)"|'([A-Za-z_][A-Za-z0-9_.\-/]*)'|([A-Za-z_][A-Za-z0-9_.\-/]*))[ \t]*(?::=|=>|=|:)[ \t]*(?:"((?:[^"\\\r\n]|\\.)*)"|'((?:[^'\\\r\n]|\\.)*)'|` + "`([^`\\r\\n]*)`" + `|([^\s,;#}\]\r\n]+))`)

	// reSecretPhrase catches prose and header forms where the key contains a
	// space ("API key: ...", "password is ...").
	reSecretPhrase = regexp.MustCompile(`(?i)\b((?:api|access|secret|private|signing|encryption|client|auth(?:orization)?)[ _-]?(?:key|token|secret|password)|(?:database|db|user|admin|root)[ _-]?password|password|passwd|passphrase)[ \t]*(?::=|=>|=|:|is)[ \t]*(?:"([^"\\\r\n]*)"|'([^'\\\r\n]*)'|` + "`([^`\\r\\n]*)`" + `|([^\s,;}\]\r\n]+))`)

	reBearer = regexp.MustCompile(`(?i)\b(Bearer)[ \t]+([A-Za-z0-9._~+/=-]{12,})`)

	reNetrc = regexp.MustCompile(`(?im)\bpassword[ \t]+([^\s=:#][^\s#]*)`)

	reBeginPrivateKey = regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)
	reEndPrivateKey   = regexp.MustCompile(`(?i)-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)

	reSlackWebhook    = regexp.MustCompile(`(?i)https://hooks\.slack\.com/services/([A-Za-z0-9/_-]{10,})`)
	reDiscordWebhook  = regexp.MustCompile(`(?i)https://(?:canary\.|ptb\.)?discord(?:app)?\.com/api/webhooks/\d+/([A-Za-z0-9_-]{10,})`)
	reGenericCanary   = regexp.MustCompile(`(?i)\b[A-Z0-9_]*(?:SECRET|TOKEN|API_?KEY|PASSWORD|CREDENTIAL)[A-Z0-9_]*[_-][A-Za-z0-9][A-Za-z0-9._-]{11,}\b`)
	reHighEntropyBare = regexp.MustCompile(`[A-Za-z0-9+._\-]{24,}`)
	reSSHPublicKey    = regexp.MustCompile(`(?m)^(?:ssh-(?:rsa|dss|ed25519)|ecdsa-sha2-[A-Za-z0-9-]+)[ \t]+[A-Za-z0-9+/=]+(?:[ \t]+.*)?$`)
	rePrintEnvVar     = regexp.MustCompile(`(?i)\bprintenv\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reShellVar        = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?`)

	// rePrivateKeyFile matches private-key-looking filenames when no header is
	// present; public key filenames are deliberately excluded.
	rePrivateKeyFile = regexp.MustCompile(`(?i)(?:^|/)(?:id_rsa|id_dsa|id_ecdsa|id_ed25519)$|(?:^|[._-])private[._-]?key(?:[._-]|$)`)
)

// tokenPattern is one vendor-neutral known credential shape.
type tokenPattern struct {
	re         *regexp.Regexp
	kind       SecretKind
	confidence Confidence
	group      int
}

// knownTokenPatterns covers high-confidence token shapes. They are applied to
// every text regardless of key names; the value is still subject to the
// placeholder check so documentation samples do not become false positives.
var knownTokenPatterns = []tokenPattern{
	{regexp.MustCompile(`\b(?:AKIA|ASIA|AIDA|AROA|AGPA|AIPA|ANPA|ANVA|APKA)[A-Z0-9]{16}\b`), SecretKindAWSAccessKey, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36,}\b`), SecretKindAccessToken, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`), SecretKindAccessToken, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`), SecretKindAccessToken, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`), SecretKindAccessToken, ConfidenceHigh, 0},
	{regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}\b`), SecretKindAPIKey, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bsk-(?:proj-|ant-|or-v1-|live-|test-)?[A-Za-z0-9_-]{20,}\b`), SecretKindAPIKey, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`), SecretKindAPIKey, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{16,}\b`), SecretKindAPIKey, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`), SecretKindAccessToken, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bpypi-[A-Za-z0-9_-]{50,}\b`), SecretKindAccessToken, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bhf_[A-Za-z0-9]{30,}\b`), SecretKindAccessToken, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bdop_v1_[a-f0-9]{64}\b`), SecretKindAccessToken, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bdoo_v1_[a-f0-9]{64}\b`), SecretKindAccessToken, ConfidenceHigh, 0},
	{regexp.MustCompile(`\bya29\.[A-Za-z0-9_-]{20,}\b`), SecretKindOAuthToken, ConfidenceHigh, 0},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`), SecretKindJWT, ConfidenceHigh, 0},
}

// knownTokenCombined runs one prefix scan for the high-confidence token shapes
// instead of scanning the entire payload once per pattern. Individual patterns
// remain the source of truth for classification and the fallback for grouped
// patterns.
var knownTokenCombined = func() *regexp.Regexp {
	parts := make([]string, 0, len(knownTokenPatterns))
	for _, pattern := range knownTokenPatterns {
		if pattern.group != 0 {
			return nil
		}
		parts = append(parts, "(?:"+pattern.re.String()+")")
	}
	if len(parts) == 0 {
		return nil
	}
	return regexp.MustCompile(strings.Join(parts, "|"))
}()

// secretSourceContext is the trusted source context distilled for detectors.
type secretSourceContext struct {
	sensitivePath    bool
	privateKeyPath   bool
	sensitiveCommand bool
	configLike       bool
	sourceCodeLike   bool
	// sourceInspection marks a shell command whose output prints repository
	// source without naming one file (git diff/show/grep -r/rg). It relaxes
	// only generic constant identifiers; plain-identifier secret rules stay
	// strict so a leaked .env line in the same output is still redacted.
	sourceInspection bool
	bareVariable     bool
}

// analyzeSource derives confidence hints from the trusted invocation context.
func analyzeSource(ctx SecretContext) secretSourceContext {
	out := secretSourceContext{}
	if ctx.Path != "" {
		reason := SecretFileReason(ctx.Path)
		out.privateKeyPath = rePrivateKeyFile.MatchString(strings.ReplaceAll(ctx.Path, "\\", "/"))
		out.sourceCodeLike = isSourceCodePath(ctx.Path)
		// A .pem/.key extension may carry a public certificate or public key.
		// Rely on explicit private-key markers and structured credentials for
		// those files instead of entropy-scanning their base64 body.
		out.sensitivePath = reason != "" && (reason != "credential or private key file" || out.privateKeyPath)
		out.configLike = isConfigLikePath(ctx.Path) || reason != ""
	}
	if strings.TrimSpace(ctx.Command) != "" {
		command := ctx.Command
		sawSource := false
		for _, token := range commandPathTokens(command) {
			if SecretFileReason(token) != "" {
				out.sensitiveCommand = true
				out.configLike = true
			}
			if isSourceCodePath(token) {
				sawSource = true
			}
		}
		// A shell command that reads a source file emits source code into an
		// inline tool result, even though the tool invocation has no path
		// argument. Without this, generic identifiers in JS/CSS/HTML output
		// (const STORAGE_KEY = 'cache', key: 'value') are misclassified as
		// credentials and masked, hiding edit anchors from the model. A command
		// that also names a credential file keeps the sensitive/config context.
		if sawSource && !out.sensitivePath && !out.sensitiveCommand {
			out.sourceCodeLike = true
		}
		if !out.sensitivePath && !out.sensitiveCommand && commandInspectsSource(command) {
			out.sourceInspection = true
		}
		lower := strings.ToLower(command)
		if strings.Contains(lower, "printenv") || strings.Contains(lower, " env") ||
			strings.HasPrefix(strings.TrimSpace(lower), "env") ||
			strings.Contains(lower, "export") || strings.Contains(lower, "set |") ||
			strings.Contains(lower, "cat ") || strings.Contains(lower, "head ") ||
			strings.Contains(lower, "tail ") || strings.Contains(lower, "sed ") ||
			strings.Contains(lower, "awk ") || strings.Contains(lower, "cut ") {
			out.configLike = true
		}
		for _, m := range rePrintEnvVar.FindAllStringSubmatch(command, -1) {
			if len(m) > 1 && keyIsSensitive(m[1]) {
				out.bareVariable = true
			}
		}
		for _, m := range reShellVar.FindAllStringSubmatch(command, -1) {
			if len(m) > 1 && keyIsSensitive(m[1]) {
				// An echo/printf of a sensitive variable prints a bare value; other
				// commands still carry a key-shaped output.
				lowerCommand := strings.ToLower(command)
				if strings.Contains(lowerCommand, "echo") || strings.Contains(lowerCommand, "printf") {
					out.bareVariable = true
				}
			}
		}
		// A shell pipeline that strips keys from a secret file (cat .env |
		// cut -d= -f2) emits bare values; treat its non-framing output as
		// sensitive rather than guessing which token looks random.
		if out.sensitiveCommand && strings.Contains(command, "|") {
			lowerCommand := strings.ToLower(command)
			for _, transform := range []string{"cut ", "awk ", "sed ", "tr ", "xargs "} {
				if strings.Contains(lowerCommand, transform) {
					out.bareVariable = true
					break
				}
			}
		}
	}
	return out
}

// commandInspectsSource reports whether a shell command prints repository
// source without naming a single source file operand. Diff/show/blame and
// recursive grep are the common shapes; an explicit secret-file operand was
// already excluded before this runs.
func commandInspectsSource(command string) bool {
	segments := strings.FieldsFunc(strings.ToLower(command), func(r rune) bool {
		return r == ';' || r == '|' || r == '&' || r == '\n'
	})
	for _, segment := range segments {
		fields := strings.Fields(segment)
		for len(fields) > 0 && isShellAssignment(fields[0]) {
			fields = fields[1:]
		}
		if len(fields) == 0 {
			continue
		}
		name := filepath.Base(fields[0])
		switch name {
		case "grep", "egrep", "fgrep", "rg", "ripgrep", "ag", "ack":
			return true
		case "cat", "sed", "awk", "head", "tail", "nl", "less", "more", "bat":
			// A reader whose target is configuration or credential material
			// keeps config context; otherwise its inline output may be source
			// (stdin, a quoted variable, or an extensionless script).
			if !segmentTargetsConfig(fields[1:]) {
				return true
			}
		case "git":
			for i := 1; i < len(fields); i++ {
				arg := fields[i]
				switch arg {
				case "diff", "show", "grep", "blame":
					return true
				}
				if strings.HasPrefix(arg, "-") {
					// Value-taking global options precede the subcommand.
					if arg == "-C" || arg == "-c" || arg == "--git-dir" || arg == "--work-tree" {
						i++
					}
					continue
				}
				break
			}
		}
	}
	return false
}

// segmentTargetsConfig reports whether a reader command names a config-like
// or credential file operand. Such a command keeps strict secret context even
// though cat/sed output can otherwise contain source code.
func segmentTargetsConfig(tokens []string) bool {
	for _, token := range tokens {
		clean := strings.Trim(token, "\"'")
		if clean == "" || strings.HasPrefix(clean, "-") || strings.HasPrefix(clean, "<") || strings.HasPrefix(clean, ">") {
			continue
		}
		if SecretFileReason(clean) != "" || isConfigLikePath(clean) {
			return true
		}
	}
	return false
}

// isShellAssignment reports a leading VAR=value environment assignment.
func isShellAssignment(token string) bool {
	eq := strings.IndexByte(token, '=')
	if eq <= 0 {
		return false
	}
	for i, r := range token[:eq] {
		if i == 0 && unicode.IsDigit(r) {
			return false
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return true
}

// commandPathTokens extracts shell words that could name a source file.
func commandPathTokens(command string) []string {
	fields := strings.FieldsFunc(command, func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', ';', '|', '&', '(', ')', '<', '>', '"', '\'', '`', ',', '=', '$':
			return true
		}
		return false
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		field = strings.Trim(field, "(){}[]")
		if field != "" {
			out = append(out, field)
		}
	}
	return out
}

// isSourceCodePath reports source file extensions whose unquoted identifiers
// are code, not configuration literals.
func isSourceCodePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go", ".rs", ".ts", ".tsx", ".js", ".jsx", ".java", ".kt", ".kts",
		".c", ".cc", ".cpp", ".h", ".hpp", ".cs", ".rb", ".php", ".swift",
		".scala", ".py", ".html", ".htm", ".css", ".scss", ".sass", ".less",
		".vue", ".svelte", ".astro":
		return true
	}
	return false
}

// isConfigLikePath reports structured configuration extensions.
func isConfigLikePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".env", ".json", ".yaml", ".yml", ".toml", ".ini", ".cfg", ".conf",
		".properties", ".txt", ".md", ".xml", ".sh", ".bash", ".zsh":
		return true
	}
	base := strings.ToLower(pathBase(strings.ReplaceAll(path, "\\", "/")))
	return base == ".env" || strings.HasPrefix(base, ".env.")
}

// detectSecretSpans runs every deterministic detector and returns unique spans.
func detectSecretSpans(text string, ctx SecretContext) []secretSpan {
	source := analyzeSource(ctx)
	var spans []secretSpan
	add := func(start, end int, kind SecretKind, confidence Confidence, from DetectionSource) {
		if start >= 0 && end > start && start < len(text) && end <= len(text) {
			spans = append(spans, secretSpan{
				start: start, end: end, kind: kind, confidence: confidence, source: from,
			})
		}
	}

	// Private key blocks first: their body spans everything else inside.
	if containsFoldASCII(text, "-----begin") {
		for _, span := range detectPrivateKeyBlocks(text) {
			add(span.start, span.end, span.kind, span.confidence, span.source)
		}
	}

	// Structured keys and connection values.
	for _, span := range detectKeyValues(text, ctx, source) {
		add(span.start, span.end, span.kind, span.confidence, span.source)
	}

	// Comma/HTTP/webhook URL credentials and query parameters.
	for _, span := range detectURLSecrets(text) {
		add(span.start, span.end, span.kind, span.confidence, span.source)
	}

	// Known high-confidence token shapes.
	if knownTokenCombined != nil {
		if !mayContainKnownToken(text) {
			// None of the known prefixes can occur; skip the combined token
			// regex on ordinary repository text.
		} else {
			for _, m := range knownTokenCombined.FindAllStringIndex(text, -1) {
				matched := text[m[0]:m[1]]
				if isPlaceholderSecretValue(matched) {
					continue
				}
				var pattern tokenPattern
				found := false
				for _, candidate := range knownTokenPatterns {
					if candidate.re.MatchString(matched) {
						pattern, found = candidate, true
						break
					}
				}
				if !found {
					continue
				}
				add(m[0], m[1], pattern.kind, pattern.confidence, DetectionSourcePattern)
			}
		}
	} else {
		for _, pattern := range knownTokenPatterns {
			for _, m := range pattern.re.FindAllStringSubmatchIndex(text, -1) {
				start, end := m[0], m[1]
				if pattern.group > 0 && 2*pattern.group+1 < len(m) && m[2*pattern.group] >= 0 {
					start, end = m[2*pattern.group], m[2*pattern.group+1]
				}
				if isPlaceholderSecretValue(text[start:end]) {
					continue
				}
				add(start, end, pattern.kind, pattern.confidence, DetectionSourcePattern)
			}
		}
	}
	if containsFoldASCII(text, "bearer") {
		for _, m := range reBearer.FindAllStringSubmatchIndex(text, -1) {
			if len(m) < 6 || m[4] < 0 {
				continue
			}
			if isPlaceholderSecretValue(text[m[4]:m[5]]) {
				continue
			}
			add(m[4], m[5], SecretKindBearerToken, ConfidenceHigh, DetectionSourcePattern)
		}
	}
	if containsFoldASCII(text, "hooks.slack.com") {
		for _, m := range reSlackWebhook.FindAllStringSubmatchIndex(text, -1) {
			if len(m) >= 4 && m[2] >= 0 && !isPlaceholderSecretValue(text[m[2]:m[3]]) {
				add(m[2], m[3], SecretKindWebhookSecret, ConfidenceHigh, DetectionSourceURL)
			}
		}
	}
	if containsFoldASCII(text, "discord") {
		for _, m := range reDiscordWebhook.FindAllStringSubmatchIndex(text, -1) {
			if len(m) >= 4 && m[2] >= 0 && !isPlaceholderSecretValue(text[m[2]:m[3]]) {
				add(m[2], m[3], SecretKindWebhookSecret, ConfidenceHigh, DetectionSourceURL)
			}
		}
	}
	if containsAnyFoldASCII(text, "secret", "token", "password", "credential", "apikey", "api_key") {
		for _, m := range reGenericCanary.FindAllStringSubmatchIndex(text, -1) {
			value := text[m[0]:m[1]]
			if !hasDigitAndLetter(value) || isPlaceholderSecretValue(value) {
				continue
			}
			add(m[0], m[1], SecretKindSecret, ConfidenceMedium, DetectionSourcePattern)
		}
	}

	// Netrc uses bare "password value" tokens. Restrict the pattern to .netrc
	// files or explicit machine blocks so an ordinary assignment line is never
	// misparsed as a netrc password.
	if isNetrcSource(text, ctx) {
		for _, m := range reNetrc.FindAllStringSubmatchIndex(text, -1) {
			if len(m) >= 4 && m[2] >= 0 && !isPlaceholderSecretValue(text[m[2]:m[3]]) {
				add(m[2], m[3], SecretKindPassword, ConfidenceHigh, DetectionSourceStructured)
			}
		}
	}

	// A bare sensitive environment read (printenv PASSWORD / echo $TOKEN)
	// prints a value without a key. Redact non-framing lines fail-closed.
	if source.bareVariable {
		for _, span := range detectBareVariableOutput(text) {
			add(span.start, span.end, SecretKindSecret, ConfidenceMedium, DetectionSourceStructured)
		}
	}

	// Sensitive source files can contain opaque bare tokens. Only
	// high-entropy, non-identifier shapes qualify; commit hashes, UUIDs,
	// timestamps, and URLs are excluded explicitly.
	if source.sensitivePath || source.sensitiveCommand {
		for _, span := range detectBareSensitiveTokens(text) {
			add(span.start, span.end, span.kind, span.confidence, span.source)
		}
	}
	return spans
}

// mayContainKnownToken is a cheap prefix filter for the high-confidence
// token patterns. It avoids running the combined regex on ordinary text while
// leaving the regex as the authority for every candidate match.
func mayContainKnownToken(text string) bool {
	for i := 0; i < len(text); i++ {
		rest := text[i:]
		switch text[i] {
		case 'A':
			if strings.HasPrefix(rest, "AKIA") || strings.HasPrefix(rest, "ASIA") ||
				strings.HasPrefix(rest, "AIDA") || strings.HasPrefix(rest, "AROA") ||
				strings.HasPrefix(rest, "AGPA") || strings.HasPrefix(rest, "AIPA") ||
				strings.HasPrefix(rest, "ANPA") || strings.HasPrefix(rest, "ANVA") ||
				strings.HasPrefix(rest, "APKA") || strings.HasPrefix(rest, "AIza") {
				return true
			}
		case 'g':
			if strings.HasPrefix(rest, "ghp_") || strings.HasPrefix(rest, "gho_") ||
				strings.HasPrefix(rest, "ghu_") || strings.HasPrefix(rest, "ghs_") ||
				strings.HasPrefix(rest, "ghr_") || strings.HasPrefix(rest, "glpat-") ||
				strings.HasPrefix(rest, "github_pat_") {
				return true
			}
		case 'x':
			if strings.HasPrefix(rest, "xoxb-") || strings.HasPrefix(rest, "xoxa-") ||
				strings.HasPrefix(rest, "xoxp-") || strings.HasPrefix(rest, "xoxr-") ||
				strings.HasPrefix(rest, "xoxs-") {
				return true
			}
		case 's':
			if strings.HasPrefix(rest, "sk_") || strings.HasPrefix(rest, "rk_") ||
				strings.HasPrefix(rest, "sk-") || strings.HasPrefix(rest, "SG.") {
				return true
			}
		case 'n':
			if strings.HasPrefix(rest, "npm_") {
				return true
			}
		case 'p':
			if strings.HasPrefix(rest, "pypi-") {
				return true
			}
		case 'h':
			if strings.HasPrefix(rest, "hf_") {
				return true
			}
		case 'd':
			if strings.HasPrefix(rest, "dop_v1_") || strings.HasPrefix(rest, "doo_v1_") {
				return true
			}
		case 'y':
			if strings.HasPrefix(rest, "ya29.") || strings.HasPrefix(rest, "eyJ") {
				return true
			}
		case 'e':
			if strings.HasPrefix(rest, "eyJ") {
				return true
			}
		}
	}
	return false
}

// hasSensitiveKeyHint reports whether any credential-shaped key fragment is
// present. It is only a prefilter for the key/value parser; false positives
// merely run the parser, and false negatives are avoided by naming every
// classifier word that can make a key sensitive.
func hasSensitiveKeyHint(text string) bool {
	return containsAnyFoldASCII(text,
		"password", "passwd", "passphrase", "pass", "pwd",
		"secret", "token", "client", "webhook", "private", "jwt",
		"account", "credential", "creds", "sharedaccess", "key",
		"auth", "cookie", "session", "sas", "signature",
	)
}

// isNetrcSource reports whether the text is a .netrc file or carries an
// explicit netrc machine entry.
func isNetrcSource(text string, ctx SecretContext) bool {
	if strings.EqualFold(pathBase(strings.ReplaceAll(ctx.Path, "\\", "/")), ".netrc") {
		return true
	}
	for start := 0; start < len(text); {
		end := strings.IndexByte(text[start:], '\n')
		if end < 0 {
			end = len(text) - start
		}
		line := text[start : start+end]
		trim := 0
		for trim < len(line) && (line[trim] == ' ' || line[trim] == '\t' || line[trim] == '\r') {
			trim++
		}
		if len(line)-trim >= len("machine ") &&
			strings.EqualFold(line[trim:trim+len("machine ")], "machine ") {
			return true
		}
		if start+end == len(text) {
			break
		}
		start += end + 1
	}
	return false
}

// containsFoldASCII reports whether text contains needle under ASCII
// case-folding without allocating a lower-cased copy of a large payload.
func containsFoldASCII(text, needle string) bool {
	if needle == "" {
		return true
	}
	if len(needle) > len(text) {
		return false
	}
	for i := 0; i+len(needle) <= len(text); i++ {
		matched := true
		for j := 0; j < len(needle); j++ {
			c := text[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != needle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func containsAnyFoldASCII(text string, needles ...string) bool {
	for _, needle := range needles {
		if containsFoldASCII(text, needle) {
			return true
		}
	}
	return false
}

// detectPrivateKeyBlocks finds PEM/OpenSSH private-key block bodies and
// replaces everything between the header and footer (or to EOF when the block
// is truncated). Header and footer stay so the model can reason about format.
func detectPrivateKeyBlocks(text string) []secretSpan {
	var spans []secretSpan
	searchFrom := 0
	for searchFrom < len(text) {
		loc := reBeginPrivateKey.FindStringIndex(text[searchFrom:])
		if loc == nil {
			break
		}
		beginStart := searchFrom + loc[0]
		beginEnd := searchFrom + loc[1]
		var bodyStart int
		if nl := strings.IndexByte(text[beginEnd:], '\n'); nl >= 0 {
			bodyStart = beginEnd + nl + 1
		} else {
			bodyStart = len(text)
		}
		endLoc := reEndPrivateKey.FindStringIndex(text[beginEnd:])
		bodyEnd := len(text)
		if endLoc != nil {
			bodyEnd = beginEnd + endLoc[0]
			// Keep the newline directly before the END line.
			if bodyEnd > bodyStart && bodyEnd-1 < len(text) && text[bodyEnd-1] == '\n' {
				bodyEnd--
			}
			if endLoc[0] == 0 {
				bodyEnd = bodyStart
			}
		}
		kind := SecretKindPrivateKey
		if strings.Contains(strings.ToUpper(text[beginStart:beginEnd]), "SSH") {
			kind = SecretKindSSHPrivateKey
		}
		if bodyEnd > bodyStart {
			spans = append(spans, secretSpan{
				start: bodyStart, end: bodyEnd, kind: kind,
				confidence: ConfidenceHigh, source: DetectionSourcePrivateKey,
			})
		}
		if endLoc == nil {
			break
		}
		searchFrom = beginEnd + endLoc[1]
	}
	return spans
}

// detectKeyValues finds assignments and header values whose key indicates a
// credential. It redacts only the value span, preserving keys and structure.
func detectKeyValues(text string, ctx SecretContext, source secretSourceContext) []secretSpan {
	if !hasSensitiveKeyHint(text) {
		return nil
	}
	var spans []secretSpan
	for _, m := range reKeyValue.FindAllStringSubmatchIndex(text, -1) {
		rawKey, keyStart := firstGroupString(text, m, 1, 2, 3)
		valStart, valEnd := firstGroupRange(m, 4, 5, 6, 7)
		if rawKey == "" || valStart < 0 || valStart >= valEnd {
			continue
		}
		classification := classifySecretKey(rawKey)
		if !classification.sensitive || classification.connection {
			continue
		}
		// In source code a generic variable such as `const KEY = 'cache-name'`
		// is an application identifier, not a credential. Higher-confidence
		// key names (API_KEY, SECRET_KEY, …) and token patterns still run.
		if (source.sourceCodeLike || source.sourceInspection) &&
			classification.kind == SecretKindAPIKey &&
			classification.confidence == ConfidenceMedium && !classification.strong {
			continue
		}
		value := text[valStart:valEnd]
		// A source comparison (key === value, key == value) is not a key
		// assignment. The assignment regex consumes the first "=" and treats
		// the operator tail as an unquoted value; redacting it hides ordinary
		// JavaScript operators from the model and can corrupt source edits.
		if !isQuotedValueMatch(m, 4, 5, 6) &&
			(strings.HasPrefix(value, "=") || strings.HasPrefix(value, ">")) {
			continue
		}
		keyEnd := keyStart + len(rawKey)
		sep := text[keyEnd:valStart]
		quoted := isQuotedValueMatch(m, 4, 5, 6)
		norm := normalizeSecretKey(rawKey)
		// Header values are line-scoped; semicolons inside a Cookie header
		// separate cookies rather than ending the header value.
		if norm == "authorization" || norm == "proxy_authorization" || norm == "cookie" || norm == "set_cookie" {
			valEnd = lineValueEnd(text, valStart)
			value = text[valStart:valEnd]
		} else if !quoted && shouldExtendUnquoted(text, valStart, valEnd, sep, source, classification) {
			valEnd = lineValueEnd(text, valStart)
			value = text[valStart:valEnd]
		}
		if isPlaceholderSecretValue(value) {
			continue
		}
		if (classification.kind == SecretKindCredential || classification.kind == SecretKindCloudCredential) &&
			looksLikeReferenceValue(value) {
			// GOOGLE_APPLICATION_CREDENTIALS and similar name a file path or
			// URL that locates a credential; the reference is not the secret.
			continue
		}
		if !quoted && looksLikeCodeExpression(value) {
			continue
		}
		if !quoted && source.sourceCodeLike && isPlainIdentifier(value) {
			continue
		}
		switch norm {
		case "authorization", "proxy_authorization":
			spans = append(spans, authorizationHeaderSpans(value, valStart)...)
			continue
		case "cookie", "set_cookie":
			spans = append(spans, cookieHeaderSpans(value, valStart)...)
			continue
		}
		spans = append(spans, secretSpan{
			start: valStart, end: valEnd, kind: classification.kind,
			confidence: classification.confidence, source: DetectionSourceKeyName,
		})
	}

	// Space-containing phrases such as "API key: ..." and "password is ...".
	for _, m := range reSecretPhrase.FindAllStringSubmatchIndex(text, -1) {
		valStart, valEnd := firstGroupRange(m, 2, 3, 4, 5)
		if valStart < 0 || valStart >= valEnd {
			continue
		}
		value := text[valStart:valEnd]
		if !isQuotedValueMatch(m, 2, 3, 4) && !valueEndsAtDelimiter(text, valEnd) {
			valueEnd := lineValueEnd(text, valStart)
			if valueEnd > valStart {
				valEnd = valueEnd
				value = text[valStart:valEnd]
			}
		}
		if isPlaceholderSecretValue(value) {
			continue
		}
		quoted := isQuotedValueMatch(m, 2, 3, 4)
		if !quoted && looksLikeCodeExpression(value) {
			continue
		}
		if !quoted && source.sourceCodeLike && isPlainIdentifier(value) {
			continue
		}
		if !quoted && looksLikeReferenceValue(value) {
			continue
		}
		rawKey, _ := firstGroupString(text, m, 1)
		spans = append(spans, secretSpan{
			start: valStart, end: valEnd, kind: kindForSecretPhrase(rawKey),
			confidence: ConfidenceHigh, source: DetectionSourceKeyName,
		})
	}
	return spans
}

// looksLikeReferenceValue reports whether a value names the location of a
// credential rather than the credential itself.
func looksLikeReferenceValue(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, "./") ||
		strings.HasPrefix(value, "~/") || strings.Contains(value, "://") {
		return true
	}
	lower := strings.ToLower(value)
	for _, suffix := range []string{".json", ".yaml", ".yml", ".toml", ".ini", ".cfg", ".conf", ".pem", ".key", ".p12"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// looksLikeCodeExpression reports whether an unquoted value is a call or
// composite expression rather than a scalar literal.
func looksLikeCodeExpression(value string) bool {
	return strings.ContainsAny(value, "()[]")
}

func isPlainIdentifier(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

// firstGroupString returns the first populated submatch among groups.
func firstGroupString(text string, m []int, groups ...int) (string, int) {
	for _, g := range groups {
		if 2*g+1 < len(m) && m[2*g] >= 0 {
			return text[m[2*g]:m[2*g+1]], m[2*g]
		}
	}
	return "", -1
}

// firstGroupRange returns the first populated submatch range among groups.
func firstGroupRange(m []int, groups ...int) (int, int) {
	for _, g := range groups {
		if 2*g+1 < len(m) && m[2*g] >= 0 {
			return m[2*g], m[2*g+1]
		}
	}
	return -1, -1
}

// isQuotedValueMatch reports whether the matched value came from one of the
// supplied quoted groups (double, single, backtick) rather than the unquoted
// group.
func isQuotedValueMatch(m []int, groups ...int) bool {
	for _, g := range groups {
		if 2*g+1 < len(m) && m[2*g] >= 0 {
			return true
		}
	}
	return false
}

// shouldExtendUnquoted decides whether an unquoted scalar extends to the end
// of its line. Colon-separated configuration (YAML/headers/prose) is a scalar
// to EOL; assignment-separated values extend only in config-like sources and
// only when the rest of the line is not a source-code expression.
func shouldExtendUnquoted(text string, valStart, valEnd int, sep string, source secretSourceContext, class keyClassification) bool {
	// A semicolon/comma/closing delimiter ends the scalar (connection strings,
	// JSON-like inline objects); extending past it would swallow unrelated
	// context and could hide non-secret configuration.
	if valEnd < len(text) {
		switch text[valEnd] {
		case ';', ',', ')', ']', '}':
			return false
		}
	}
	sep = strings.TrimSpace(sep)
	if strings.Contains(sep, ":") && !strings.Contains(sep, "=") {
		return true
	}
	lineEnd := lineValueEnd(text, valStart)
	rest := text[valStart:lineEnd]
	if source.sourceCodeLike || strings.Contains(rest, "(") || strings.Contains(rest, ")") {
		return false
	}
	if source.configLike || class.strong || strings.HasPrefix(strings.TrimSpace(rest), "$") {
		return true
	}
	return false
}

// valueEndsAtDelimiter reports whether a matched scalar is immediately
// followed by a structural delimiter rather than trailing free text.
func valueEndsAtDelimiter(text string, end int) bool {
	if end >= len(text) {
		return true
	}
	switch text[end] {
	case ';', ',', ')', ']', '}':
		return true
	}
	return false
}

// lineValueEnd returns the end of the scalar value on the same line, stopping
// before an inline comment and trimming trailing whitespace.
func lineValueEnd(text string, start int) int {
	if start > len(text) {
		return start
	}
	end := len(text)
	if nl := strings.IndexByte(text[start:], '\n'); nl >= 0 {
		end = start + nl
	}
	// A whitespace-preceded '#' starts a YAML/.env comment.
	for i := start; i < end; i++ {
		if text[i] == '#' && (i == start || isBlankByte(text[i-1])) {
			end = i
			break
		}
	}
	for end > start && (isBlankByte(text[end-1]) || text[end-1] == '\r') {
		end--
	}
	return end
}

func isBlankByte(b byte) bool { return b == ' ' || b == '\t' }

// authorizationHeaderSpans redacts the credential in an Authorization value,
// preserving a recognized scheme ("Bearer", "Basic", ...) when present.
func authorizationHeaderSpans(value string, base int) []secretSpan {
	trimLeft := 0
	for trimLeft < len(value) && isBlankByte(value[trimLeft]) {
		trimLeft++
	}
	trimRight := len(value)
	for trimRight > trimLeft && isBlankByte(value[trimRight-1]) {
		trimRight--
	}
	if trimRight <= trimLeft {
		return nil
	}
	body := value[trimLeft:trimRight]
	scheme, rest, ok := strings.Cut(body, " ")
	if ok && isAuthScheme(scheme) && strings.TrimSpace(rest) != "" {
		restStart := trimLeft + len(scheme)
		for restStart < trimRight && isBlankByte(value[restStart]) {
			restStart++
		}
		cred := strings.TrimSpace(value[restStart:trimRight])
		if cred == "" || isPlaceholderSecretValue(cred) {
			return nil
		}
		kind := SecretKindAuthorization
		if strings.EqualFold(scheme, "Bearer") {
			kind = SecretKindBearerToken
		}
		return []secretSpan{{
			start: base + restStart, end: base + trimRight, kind: kind,
			confidence: ConfidenceHigh, source: DetectionSourceHeader,
		}}
	}
	if isPlaceholderSecretValue(body) {
		return nil
	}
	return []secretSpan{{
		start: base + trimLeft, end: base + trimRight, kind: SecretKindAuthorization,
		confidence: ConfidenceHigh, source: DetectionSourceHeader,
	}}
}

func isAuthScheme(scheme string) bool {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "bearer", "basic", "token", "bot", "digest", "negotiate", "api-key", "apikey":
		return true
	}
	return false
}

// cookieHeaderSpans keeps cookie names and attributes while replacing values.
func cookieHeaderSpans(value string, base int) []secretSpan {
	var spans []secretSpan
	segmentStart := 0
	for segmentStart <= len(value) {
		end := len(value)
		if semi := strings.IndexByte(value[segmentStart:], ';'); semi >= 0 {
			end = segmentStart + semi
		}
		seg := value[segmentStart:end]
		trimmed := strings.TrimLeft(seg, " \t")
		lead := len(seg) - len(trimmed)
		eq := strings.IndexByte(trimmed, '=')
		if eq >= 0 {
			name := strings.ToLower(strings.TrimSpace(trimmed[:eq]))
			if !cookieAttribute(name) {
				valStart := segmentStart + lead + eq + 1
				valEnd := end
				for valStart < valEnd && isBlankByte(value[valStart]) {
					valStart++
				}
				for valEnd > valStart && isBlankByte(value[valEnd-1]) {
					valEnd--
				}
				if valEnd > valStart {
					v := value[valStart:valEnd]
					if !isPlaceholderSecretValue(v) {
						spans = append(spans, secretSpan{
							start: base + valStart, end: base + valEnd, kind: SecretKindCookie,
							confidence: ConfidenceHigh, source: DetectionSourceHeader,
						})
					}
				}
			}
		}
		if end == len(value) {
			break
		}
		segmentStart = end + 1
	}
	return spans
}

func cookieAttribute(name string) bool {
	switch name {
	case "path", "domain", "expires", "max-age", "samesite", "secure", "httponly",
		"priority", "partitioned", "version", "comment":
		return true
	}
	return false
}

// keyClassification describes how a key name maps to a secret class.
type keyClassification struct {
	sensitive  bool
	strong     bool
	connection bool
	kind       SecretKind
	confidence Confidence
	segments   []string
	normalized string
}

// classifySecretKey maps a key/header/variable name to a credential class.
func classifySecretKey(raw string) keyClassification {
	norm := normalizeSecretKey(raw)
	segments := splitKeySegments(norm)
	out := keyClassification{normalized: norm, segments: segments}
	if norm == "" {
		return out
	}
	last := segments[len(segments)-1]

	// Public credentials are publishable by definition. Strong value patterns
	// still run independently and can catch a value that is actually secret.
	if hasSegment(segments, "public", "publishable", "pub", "cert", "certificate", "truststore") ||
		strings.HasSuffix(norm, "_public") || strings.HasPrefix(norm, "public_") ||
		norm == "client_id" || norm == "app_id" || norm == "tenant_id" {
		return out
	}

	// Connection-bearing keys are parsed by the URL/connection detectors so
	// only their credentials or sensitive query values are replaced.
	if last == "url" || last == "uri" || last == "dsn" || last == "connection_string" ||
		last == "connectionstring" || last == "conn_str" || last == "connstr" ||
		strings.HasSuffix(norm, "_connection_string") || strings.HasSuffix(norm, "_dsn") {
		out.connection = true
		return out
	}

	// Type/size/name/path qualifiers mean the value is metadata about a
	// credential, not the credential itself.
	switch last {
	case "ttl", "timeout", "len", "length", "size", "name", "path", "file", "dir",
		"directory", "format", "type", "kind", "algorithm", "alg", "header", "env",
		"ref", "version", "enabled", "disabled", "required", "max", "min", "count",
		"limit", "expiry", "expires", "duration", "interval", "retries", "mode",
		"host", "port", "user", "username", "database", "schema", "issuer",
		"audience", "scope", "sock", "socket", "address", "addr", "endpoint",
		"region", "bucket", "id", "ids", "field", "fields", "prefix", "suffix",
		"types", "kinds", "sources":
		return out
	}

	has := func(names ...string) bool { return hasSegment(segments, names...) }
	prefixedDB := has("database", "db", "postgres", "postgresql", "mysql", "mongo", "mongodb", "redis", "sql", "sqlserver")
	prefixedAWS := has("aws", "amazon")
	prefixedCloud := has("gcp", "google", "azure", "cloud")
	prefixedService := has("service", "services", "app", "application", "server", "backend", "internal")

	switch {
	case norm == "authorization" || norm == "proxy_authorization" || last == "authorization":
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindAuthorization, ConfidenceHigh
	case last == "cookie" || last == "cookies" || last == "set_cookie":
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindCookie, ConfidenceHigh
	case (last == "password" || last == "passwd" || last == "passphrase" || last == "pass") &&
		prefixedDB:
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindDatabasePassword, ConfidenceHigh
	case last == "password" || last == "passwd" || last == "passphrase" || last == "pass" ||
		(last == "pwd" && norm != "pwd" && norm != "oldpwd"):
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindPassword, ConfidenceHigh
	case has("client") && (last == "secret" || last == "key" || last == "token"):
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindClientSecret, ConfidenceHigh
	case has("webhook") && (last == "secret" || last == "token" || last == "key" || last == "url"):
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindWebhookSecret, ConfidenceHigh
	case has("private") && (last == "key" || last == "keyid"):
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindPrivateKey, ConfidenceHigh
	case prefixedAWS && has("secret") && last == "key":
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindAWSSecretKey, ConfidenceHigh
	case prefixedAWS && has("access") && last == "key":
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindAWSAccessKey, ConfidenceHigh
	case has("jwt") || last == "jwt":
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindJWT, ConfidenceHigh
	case has("account") && last == "key":
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindCloudCredential, ConfidenceHigh
	case has("sharedaccesskey", "sharedaccesssignature", "sharedaccesskeyid") ||
		(last == "sas" || last == "signature" || last == "sig") ||
		has("sas", "signature") && (last == "token" || last == "key" || last == "secret"):
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindServiceCredential, ConfidenceHigh
	case has("secret"):
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindSecret, ConfidenceHigh
	case has("token"):
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindAccessToken, ConfidenceHigh
	case has("credential", "credentials", "creds"):
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindCredential, ConfidenceHigh
	case has("apikey") || (has("api") && last == "key") || (has("access") && last == "key") ||
		(has("secret") && last == "key") || (has("signing", "encryption", "master") && last == "key"):
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindAPIKey, ConfidenceHigh
	case last == "key":
		out.sensitive, out.kind, out.confidence = true, SecretKindAPIKey, ConfidenceMedium
		out.strong = prefixedCloud || prefixedService
	case last == "auth" || last == "authentication":
		out.sensitive, out.kind, out.confidence = true, SecretKindCredential, ConfidenceMedium
	case has("session") && has("id", "key", "secret", "token"):
		out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindSessionSecret, ConfidenceHigh
	}
	// Historically common all-caps environment names concatenate words without
	// separators (DBPASSWORD, APIKEY, AUTHTOKEN). Split them by suffix only
	// when the original key was fully uppercase, so ordinary camel/lowercase
	// identifiers are not inferred as credentials.
	allCaps := raw == strings.ToUpper(raw) && strings.ToLower(raw) != raw
	if !out.sensitive && allCaps {
		switch {
		case strings.HasSuffix(norm, "password") || strings.HasSuffix(norm, "passwd") || strings.HasSuffix(norm, "passphrase"):
			out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindPassword, ConfidenceHigh
			if prefixedDB {
				out.kind = SecretKindDatabasePassword
			}
		case strings.HasSuffix(norm, "apikey"):
			out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindAPIKey, ConfidenceHigh
		case strings.HasSuffix(norm, "privatekey"):
			out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindPrivateKey, ConfidenceHigh
		case strings.HasSuffix(norm, "accesskey"):
			out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindAWSAccessKey, ConfidenceHigh
		case strings.HasSuffix(norm, "secretkey"):
			out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindSecret, ConfidenceHigh
		case strings.HasSuffix(norm, "clientsecret"):
			out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindClientSecret, ConfidenceHigh
		case strings.HasSuffix(norm, "webhooksecret"):
			out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindWebhookSecret, ConfidenceHigh
		case strings.HasSuffix(norm, "secret"):
			out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindSecret, ConfidenceHigh
		case strings.HasSuffix(norm, "token"):
			out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindAccessToken, ConfidenceHigh
		case strings.HasSuffix(norm, "credential") || strings.HasSuffix(norm, "credentials") || strings.HasSuffix(norm, "creds"):
			out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindCredential, ConfidenceHigh
		case strings.HasSuffix(norm, "authkey"):
			out.sensitive, out.strong, out.kind, out.confidence = true, true, SecretKindAPIKey, ConfidenceHigh
		}
	}
	if out.sensitive && prefixedCloud && out.confidence == ConfidenceHigh {
		out.kind = SecretKindCloudCredential
	}
	return out
}

// SensitiveSecretKey reports whether a map or struct field name is
// credential-shaped. Structured tool details use this key context so a secret
// value under a key such as "password" is detected even when the value alone
// has no recognizable token shape.
func SensitiveSecretKey(name string) bool {
	return classifySecretKey(name).sensitive
}

// keyIsSensitive reports whether a variable or key name is credential-shaped.
func keyIsSensitive(name string) bool {
	return SensitiveSecretKey(name)
}

// normalizeSecretKey lowercases and snake-cases a key name.
func normalizeSecretKey(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.Trim(raw, `"'`)
	if raw == "" {
		return ""
	}
	var sb strings.Builder
	runes := []rune(raw)
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			sb.WriteByte('_')
			continue
		}
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(runes[i-1]) ||
				(i+1 < len(runes) && unicode.IsUpper(runes[i-1]) && unicode.IsLower(runes[i+1]))) {
				sb.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		sb.WriteRune(r)
	}
	parts := strings.Split(sb.String(), "_")
	out := parts[:0]
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return strings.Join(out, "_")
}

// splitKeySegments splits a normalized key into its word segments.
func splitKeySegments(norm string) []string {
	if norm == "" {
		return nil
	}
	return strings.Split(norm, "_")
}

func hasSegment(segments []string, names ...string) bool {
	for _, segment := range segments {
		for _, name := range names {
			if segment == name {
				return true
			}
		}
	}
	return false
}

// kindForSecretPhrase picks a class from the matched phrase key.
func kindForSecretPhrase(rawKey string) SecretKind {
	norm := normalizeSecretKey(rawKey)
	switch {
	case strings.Contains(norm, "password") || strings.Contains(norm, "passwd"):
		if strings.Contains(norm, "database") || strings.Contains(norm, "db") {
			return SecretKindDatabasePassword
		}
		return SecretKindPassword
	case strings.Contains(norm, "token"):
		return SecretKindAccessToken
	case strings.Contains(norm, "secret"):
		return SecretKindSecret
	case strings.Contains(norm, "key"):
		return SecretKindAPIKey
	}
	return SecretKindSecret
}

// detectURLSecrets finds credentials in URL userinfo and sensitive query
// parameters. A URL with no credentials is left intact.
func detectURLSecrets(text string) []secretSpan {
	var spans []secretSpan
	searchFrom := 0
	for {
		idx := strings.Index(text[searchFrom:], "://")
		if idx < 0 {
			break
		}
		marker := searchFrom + idx
		urlStart := marker + 3
		urlEnd := urlStart
		for urlEnd < len(text) && !urlTerminator(text[urlEnd]) {
			urlEnd++
		}
		if urlEnd <= urlStart {
			searchFrom = urlStart
			continue
		}
		authorityEnd := urlEnd
		if rel := strings.IndexAny(text[urlStart:urlEnd], "/?#"); rel >= 0 {
			authorityEnd = urlStart + rel
		}
		authority := text[urlStart:authorityEnd]
		at := strings.LastIndexByte(authority, '@')
		if at >= 0 {
			userinfoStart := urlStart
			userinfoEnd := urlStart + at
			userinfo := text[userinfoStart:userinfoEnd]
			if colon := strings.IndexByte(userinfo, ':'); colon >= 0 {
				passStart := userinfoStart + colon + 1
				pass := strings.TrimSpace(text[passStart:userinfoEnd])
				if pass != "" && !isPlaceholderSecretValue(pass) {
					spans = append(spans, secretSpan{
						start: passStart, end: userinfoEnd, kind: SecretKindPassword,
						confidence: ConfidenceHigh, source: DetectionSourceURL,
					})
				}
			} else if len(userinfo) >= 16 && !isPlaceholderSecretValue(userinfo) && looksRandomSecret(userinfo) {
				spans = append(spans, secretSpan{
					start: userinfoStart, end: userinfoEnd, kind: SecretKindAccessToken,
					confidence: ConfidenceMedium, source: DetectionSourceURL,
				})
			}
		}
		// Query / fragment parameters.
		if frag := strings.IndexAny(text[urlStart:urlEnd], "?#"); frag >= 0 {
			paramBase := urlStart + frag + 1
			paramEnd := urlEnd
			for i := paramBase; i < paramEnd; i++ {
				if text[i] != '&' && text[i] != ';' {
					continue
				}
				spans = append(spans, queryParamSpans(text, paramBase, i)...)
				paramBase = i + 1
			}
			spans = append(spans, queryParamSpans(text, paramBase, paramEnd)...)
		}
		searchFrom = urlEnd
	}
	return spans
}

func urlTerminator(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '"', '\'', '`', '<', '>', ')', ']', '}':
		return true
	}
	return false
}

// queryParamSpans returns the value span for one sensitive query parameter.
func queryParamSpans(text string, start, end int) []secretSpan {
	if end <= start {
		return nil
	}
	segment := text[start:end]
	eq := strings.IndexByte(segment, '=')
	if eq <= 0 {
		return nil
	}
	name := segment[:eq]
	class := classifySecretKey(name)
	if !class.sensitive || class.connection {
		return nil
	}
	valStart := start + eq + 1
	valEnd := end
	value := text[valStart:valEnd]
	if isPlaceholderSecretValue(value) {
		return nil
	}
	return []secretSpan{{
		start: valStart, end: valEnd, kind: class.kind,
		confidence: class.confidence, source: DetectionSourceURL,
	}}
}

// detectBareVariableOutput redacts non-framing lines of a bare `printenv VAR`
// or `echo $SECRET` output. Shell wrappers echo "$ command" and an exit line;
// those structural lines stay so the model still knows what ran.
func detectBareVariableOutput(text string) []secretSpan {
	var spans []secretSpan
	lineStart := 0
	for lineStart <= len(text) {
		lineEnd := len(text)
		if nl := strings.IndexByte(text[lineStart:], '\n'); nl >= 0 {
			lineEnd = lineStart + nl
		}
		line := text[lineStart:lineEnd]
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "$ ") &&
			!strings.HasPrefix(trimmed, "[exit code") && !strings.HasPrefix(trimmed, "[output truncated") &&
			!strings.Contains(trimmed, "=") && !isPlaceholderSecretValue(trimmed) {
			start := lineStart + len(line) - len(strings.TrimLeft(line, " \t"))
			end := lineStart + len(strings.TrimRight(line, " \t"))
			if end > start {
				spans = append(spans, secretSpan{
					start: start, end: end, kind: SecretKindSecret,
					confidence: ConfidenceMedium, source: DetectionSourceStructured,
				})
			}
		}
		if lineEnd == len(text) {
			break
		}
		lineStart = lineEnd + 1
	}
	return spans
}

// detectBareSensitiveTokens finds opaque high-entropy tokens in a secret-named
// file or command output. It deliberately skips commit hashes, UUIDs,
// timestamps, URLs, paths, and ordinary identifiers.
func detectBareSensitiveTokens(text string) []secretSpan {
	publicRanges := publicKeyRanges(text)
	var spans []secretSpan
	for _, m := range reHighEntropyBare.FindAllStringIndex(text, -1) {
		value := text[m[0]:m[1]]
		if !looksRandomSecret(value) {
			continue
		}
		// Skip if the match is a suffix of a longer identifier/path/URL.
		if m[0] > 0 && isIdentifierByte(text[m[0]-1]) {
			continue
		}
		if inRanges(publicRanges, m[0], m[1]) {
			continue
		}
		spans = append(spans, secretSpan{
			start: m[0], end: m[1], kind: SecretKindSecret,
			confidence: ConfidenceMedium, source: DetectionSourceEntropy,
		})
	}
	return spans
}

// publicKeyRanges returns byte ranges inside PUBLIC KEY / CERTIFICATE PEM
// blocks and SSH public-key lines. Their base64 is public material.
func publicKeyRanges(text string) [][2]int {
	var ranges [][2]int
	upper := strings.ToUpper(text)
	for _, marker := range []string{"-----BEGIN PUBLIC KEY-----", "-----BEGIN RSA PUBLIC KEY-----", "-----BEGIN CERTIFICATE-----"} {
		from := 0
		for {
			idx := strings.Index(upper[from:], marker)
			if idx < 0 {
				break
			}
			start := from + idx
			end := len(text)
			endMarker := strings.Replace(marker, "BEGIN", "END", 1)
			if e := strings.Index(upper[start+len(marker):], endMarker); e >= 0 {
				end = start + len(marker) + e
			}
			ranges = append(ranges, [2]int{start, end})
			from = end
		}
	}
	for _, line := range reSSHPublicKey.FindAllStringIndex(text, -1) {
		ranges = append(ranges, [2]int{line[0], line[1]})
	}
	return ranges
}

func inRanges(ranges [][2]int, start, end int) bool {
	for _, r := range ranges {
		if start >= r[0] && start < r[1] {
			return true
		}
		if end > r[0] && end <= r[1] {
			return true
		}
	}
	return false
}

func isIdentifierByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}

// looksRandomSecret is a conservative entropy heuristic. It is only applied
// in a sensitive source context or to a value under a credential-shaped key;
// it is never used alone to classify ordinary prose or repository text.
func looksRandomSecret(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) < 20 || isPlaceholderSecretValue(value) {
		return false
	}
	if strings.ContainsAny(value, " \t\r\n") {
		return false
	}
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "/") || strings.HasPrefix(lower, "./") ||
		strings.HasPrefix(lower, "~/") || strings.Contains(lower, "://") ||
		strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") {
		return false
	}
	if isHexOrDash(value) || isUUID(value) || isDigitsAndPunctuation(value) {
		return false
	}
	var upper, lowerCount, digit, symbol int
	for _, r := range value {
		switch {
		case unicode.IsUpper(r):
			upper++
		case unicode.IsLower(r):
			lowerCount++
		case unicode.IsDigit(r):
			digit++
		default:
			symbol++
		}
	}
	if digit == 0 && (upper == 0 || lowerCount == 0 || len(value) < 32) {
		return false
	}
	classes := 0
	if upper > 0 {
		classes++
	}
	if lowerCount > 0 {
		classes++
	}
	if digit > 0 {
		classes++
	}
	if symbol > 0 {
		classes++
	}
	if classes < 2 {
		return false
	}
	return shannonEntropy(value) >= 3.5
}

func shannonEntropy(s string) float64 {
	if s == "" {
		return 0
	}
	var counts [256]int
	for i := range len(s) {
		counts[s[i]]++
	}
	n := float64(len(s))
	var h float64
	for _, c := range counts {
		if c == 0 {
			continue
		}
		p := float64(c) / n
		h -= p * math.Log2(p)
	}
	return h
}

func isHexOrDash(s string) bool {
	for i := range len(s) {
		c := s[i]
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if c < '0' || c > '9' && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
				return false
			}
		}
	}
	return true
}

func isDigitsAndPunctuation(s string) bool {
	for i := range len(s) {
		c := s[i]
		if c >= '0' && c <= '9' || c == '-' || c == ':' || c == '.' || c == '_' || c == '/' {
			continue
		}
		return false
	}
	return true
}

// hasDigitAndLetter reports whether s contains both a digit and a letter.
func hasDigitAndLetter(s string) bool {
	var digit, letter bool
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			digit = true
		case unicode.IsLetter(r):
			letter = true
		}
	}
	return digit && letter
}

// isPlaceholderSecretValue recognizes documentation samples, template
// references, scalar metadata, and repeated-character masks. It never treats
// a realistic random value as a placeholder.
func isPlaceholderSecretValue(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return true
	}
	lower := strings.ToLower(value)
	switch lower {
	case "null", "nil", "none", "~", "true", "false", "undefined",
		"required", "optional", "string", "number", "integer", "boolean",
		"object", "array", "bytes", "secret", "password", "token", "value",
		"changeme", "redacted", "empty", "unset",
		// Prose copulas ("when its API key is present", "the token is
		// available") describe state, not a credential literal. Treating these
		// status words as secret values replaced ordinary documentation words
		// with $$SECRETn$$ and pushed the marker into model reasoning/answers.
		"present", "absent", "available", "unavailable", "configured",
		"set", "missing", "enabled", "disabled", "provided", "needed",
		"used", "passed", "supplied", "resolved", "loaded", "stored",
		"valid", "invalid", "defined", "specified", "hardcoded", "checked",
		"expected", "found", "unknown", "known", "enforced", "allowed",
		"refused", "supported", "unsupported", "active", "inactive":
		return true
	}
	if isShellPlaceholder(lower) || strings.HasPrefix(lower, "{{") ||
		strings.HasPrefix(lower, "%(") || strings.HasPrefix(lower, "#{") ||
		strings.HasPrefix(lower, "<") || strings.HasPrefix(lower, "(") {
		return true
	}
	if strings.HasSuffix(lower, "...") {
		return true
	}
	for _, word := range []string{
		"example", "placeholder", "your_", "your-", "your ", "replace_me",
		"replace-me", "change_me", "change-me", "changeme", "dummy", "fake",
		"fixture", "sample", "redacted", "not_a_secret", "not-a-secret", "todo",
		"insert_here", "enter_", "paste_",
	} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	if strings.HasSuffix(lower, "_here") || strings.HasSuffix(lower, "-here") {
		return true
	}
	if strings.Contains(lower, "xxxx") || strings.Contains(lower, "****") {
		return true
	}
	if len(value) >= 4 && allSameRune(value) {
		return true
	}
	return false
}

// isShellPlaceholder recognizes template/reference values such as $VAR,
// ${VAR}, $(cmd), or the boundary's own $$SECRETn$$ marker. A literal hash or
// token that merely starts with "$" (for example bcrypt "$2b$...") is not a
// placeholder and remains detectable.
func isShellPlaceholder(lower string) bool {
	if !strings.HasPrefix(lower, "$") || len(lower) < 2 {
		return false
	}
	if strings.HasPrefix(lower, "$$") {
		return strings.HasSuffix(lower, "$$")
	}
	if strings.HasPrefix(lower, "${") || strings.HasPrefix(lower, "$(") {
		return true
	}
	if !isShellVarStart(lower[1]) {
		return false
	}
	for i := 2; i < len(lower); i++ {
		if !isShellVarPart(lower[i]) {
			return false
		}
	}
	return true
}

func isShellVarStart(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_'
}

func isShellVarPart(c byte) bool {
	return isShellVarStart(c) || c >= '0' && c <= '9'
}

func allSameRune(s string) bool {
	runes := []rune(s)
	if len(runes) == 0 {
		return true
	}
	for _, r := range runes[1:] {
		if r != runes[0] {
			return false
		}
	}
	return true
}
