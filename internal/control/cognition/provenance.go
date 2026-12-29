package cognition

import (
	"regexp"
	"sort"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// Provenance bounds. The terms are a bounded audit aid, not a second copy of
// the documentation.
const (
	// MaxDocumentationTerms bounds the documentation-only vocabulary sent to
	// completion.
	MaxDocumentationTerms = 48
	// MaxProvenanceValueBytes is how much of one retained observation is
	// tokenised for provenance. The full value remains in evidence.
	MaxProvenanceValueBytes = 8 * 1024
)

// Provenance summarizes what the evidence can truthfully support.
//
// It is forward-looking state for the completion boundary: the projector
// builds it from observations it already owns, and the completion evaluator
// uses it to keep a documentation claim from being presented as an observed
// implementation fact.
func (s *EvidenceState) Provenance(shape TaskShape) agent.EvidenceProvenance {
	summary := agent.EvidenceProvenance{
		RequireAttribution: shape.Kind == contract.ObjectiveInformational &&
			shape.BroadRepositoryAnalysis,
		ExternalRequired: shape.External.Required,
	}
	if s == nil {
		return summary
	}
	claims := s.ClaimSummary()
	summary.HasImplementation = claims.HasImplementation
	summary.HasConfiguration = claims.HasConfiguration
	summary.HasDocumentation = claims.HasDocumentation
	summary.HasRuntimeObservation = claims.HasRuntime
	summary.StructuralScope = claims.StructuralScope
	summary.TestInventory = claims.TestInventory
	summary.TestFiles = claims.TestFiles
	summary.TestFilesKnown = claims.TestFilesKnown
	summary.TestTotal = claims.TestTotal
	summary.TestTotalKnown = claims.TestTotalKnown
	summary.ImplementationPaths = claims.ImplementationPaths
	summary.ConfigurationPaths = claims.ConfigurationPaths
	summary.DocumentationPaths = claims.DocumentationPaths
	for _, conflict := range claims.DocumentationManifestConflicts {
		summary.DocumentationConflicts = append(summary.DocumentationConflicts, agent.DocumentationConflict{
			Dependency:        conflict.Dependency,
			DocumentedVersion: conflict.DocumentedVersion,
			DeclaredVersion:   conflict.DeclaredVersion,
			DocumentationPath: conflict.DocumentationPath,
			DocumentationLine: conflict.DocumentationLine,
			ManifestPath:      conflict.ManifestPath,
			DocumentedMajor:   documentedMajor(conflict.DocumentedVersion),
			DeclaredMajor:     declaredMajor(conflict.DeclaredVersion),
		})
	}
	var documentation, implementation, configuration, structural, external []string
	var manifests []string
	var manifestText []string
	identity := map[string]bool{}
	for _, item := range s.Items {
		if item.Status == StatusConflicting || item.Status == StatusUnknown || item.Status == StatusRequired {
			continue
		}
		switch item.Provenance {
		case ProvenanceDocumentation:
			documentation = append(documentation, item.Value)
			for _, term := range DocumentationIdentityTerms(item.Value) {
				identity[term] = true
			}
		case ProvenanceExternal:
			if strings.TrimSpace(item.Value) != "" || strings.TrimSpace(item.Summary) != "" {
				summary.ExternalObserved = true
				external = append(external, item.Value)
			}
		case ProvenanceObservation:
			if isImplementationObservation(item) {
				// A grep item carries documentation matches in the same value
				// as source matches. Only the source sections are implementation
				// vocabulary; a README line that arrived in the same search must
				// not clear a documentation-only term.
				text := item.Value
				if strings.HasPrefix(item.ID, "search:grep:") {
					if source, _ := grepSourceText(item.Value); source != "" {
						text = source
					}
				}
				implementation = append(implementation, text)
			} else if isStructuralFact(item) {
				// A structural observation is names, paths, and edges queried
				// from the repository. It is the "structural fact" the
				// documentation-only test promises to check, so a term the run
				// saw there cannot be documentation-only.
				structural = append(structural, item.Value)
			}
		case ProvenanceManifest:
			implementation = append(implementation, item.Value)
			manifestText = append(manifestText, item.Value)
			if path := strings.TrimSpace(item.Source.Path); path != "" {
				manifests = append(manifests, path)
			}
		case ProvenanceConfiguration:
			// A Makefile target or Compose service is a declared artifact of
			// the repository, not prose about it. It cannot prove execution,
			// but a term that appears there is not documentation-only either,
			// so it must clear the attribution requirement.
			configuration = append(configuration, item.Value)
		}
	}
	// External, configuration, and structural content are not implementation,
	// but a term confirmed there is not documentation-only either. Subtract
	// them so an answer grounded in what the run observed is not forced to
	// attribute it.
	observedText := append([]string(nil), implementation...)
	observedText = append(observedText, external...)
	observedText = append(observedText, configuration...)
	observedText = append(observedText, structural...)
	observed := termSet(observedText)
	// The workspace probe and a module manifest read by the agent both
	// establish the implementation language even when the short token ("go",
	// "js") is below the content-term length floor. A language is an observed
	// property of the repository, not a documentation claim. The probe sees
	// only the root, so a nested backend/go.mod must contribute its language
	// from the observation itself.
	//
	// The user's own objective and named entities are not documentation-only
	// discoveries. A term the request supplied (for example buildTools or
	// agents) is part of the question, so repeating it in the answer cannot be
	// an unattributed claim invented from the README.
	requested := append([]string{shape.Objective, shape.RequestedAction}, shape.NamedEntities...)
	requested = append(requested, shape.Constraints...)
	for _, term := range ContentTerms(strings.Join(requested, "\n")) {
		observed[term] = true
	}
	if shape.RepositoryFacts.Go {
		addLanguageIdentity(observed, "go")
	}
	if shape.RepositoryFacts.JavaScript {
		addLanguageIdentity(observed, "javascript")
	}
	if shape.RepositoryFacts.Python {
		addLanguageIdentity(observed, "python")
	}
	if shape.RepositoryFacts.Rust {
		addLanguageIdentity(observed, "rust")
	}
	for _, path := range manifests {
		if language := agent.ManifestLanguage(path); language != "" {
			addLanguageIdentity(observed, language)
		}
	}
	summary.DocumentationTerms = documentationOnlyTerms(documentation, observed, identity, termSet(manifestText))
	return summary
}

// isStructuralFact reports a structural observation: paths, symbols, or edges
// queried from the repository itself. Its payload is not prose about the
// project, so its vocabulary counts as observed.
//
// Source reads and grep results are excluded because their payload needs
// source-only extraction; a grep can carry documentation matches beside source
// matches. An investigation payload is a provider's conclusion, not a
// repository fact, so it is excluded too.
func isStructuralFact(item EvidenceItem) bool {
	if item.Provenance != ProvenanceObservation || item.Retention != RetentionStructural {
		return false
	}
	return !strings.HasPrefix(item.ID, "search:grep:") &&
		!strings.HasPrefix(item.ID, "investigation:")
}

// addLanguageIdentity marks the answer vocabulary tokens that name one
// implementation language. The short forms are below the content-term length
// floor, so they must be added explicitly.
func addLanguageIdentity(observed map[string]bool, language string) {
	switch language {
	case "go":
		observed["go"] = true
		observed["golang"] = true
	case "javascript":
		observed["javascript"] = true
		observed["typescript"] = true
		observed["js"] = true
		observed["ts"] = true
	case "python":
		observed["python"] = true
	case "rust":
		observed["rust"] = true
	}
}

// documentationOnlyTerms returns bounded specific terms that appear in
// documentation but nowhere in the observed implementation or external
// evidence. Generic nouns ("platform", "service") are not claims; proper names
// and concrete metrics are. Identity terms are not claims: the answer may name
// the project the documentation names without attributing an implementation
// fact.
func documentationOnlyTerms(documentation []string, observed, identity map[string]bool, dependencies map[string]bool) []string {
	seen := map[string]bool{}
	var out []string
	for _, text := range documentation {
		for _, term := range documentationClaimTerms(text) {
			if seen[term] || provenanceTermObserved(term, observed) || identity[term] || dependencyNamesTerm(term, dependencies) {
				continue
			}
			seen[term] = true
			out = append(out, term)
			if len(out) >= MaxDocumentationTerms {
				return out
			}
		}
	}
	sort.Strings(out)
	return out
}

// provenanceTermAliases collapses spelling variants of one technology name.
// Source identifiers often use a short form ("Postgres") while documentation
// uses the formal name ("PostgreSQL"); they are one dependency, and a source
// observation of either is evidence of that stack term.
var provenanceTermAliases = map[string]string{
	"postgresql": "postgres",
	"postgres":   "postgres",
}

func provenanceTermObserved(term string, observed map[string]bool) bool {
	if observed[term] {
		return true
	}
	if alias := provenanceTermAliases[term]; alias != "" {
		return observed[alias]
	}
	return false
}

// dependencyNamesTerm reports a documented name corroborated by a dependency
// identifier that concatenates it: the README writes "Bubble Tea" while go.mod
// declares "bubbletea". Both are one name, and a declared dependency is
// observed evidence that the package exists.
//
// The comparison is limited to manifest vocabulary and to names of at least
// four characters. A source identifier that merely starts with the same
// letters ("react" beside "reactive") must not clear a documentation claim, and
// a two- or three-letter name is too ambiguous to prefix-match.
func dependencyNamesTerm(term string, dependencies map[string]bool) bool {
	if len(term) < 4 {
		return false
	}
	for dependency := range dependencies {
		if len(dependency) > len(term) && strings.HasPrefix(dependency, term) {
			return true
		}
	}
	return false
}

// identityDefinition recognises an opening line that defines the subject:
// "GoCommerce is an e-commerce application". Only the subject is identity; the
// predicate remains a documented claim about the implementation.
var identityDefinition = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9.+_-]*)\s+(?:is|are)\s+`)

// DocumentationIdentityTerms returns the terms a document uses to name its
// subject: the title, and the name an opening definition introduces.
//
// The project's own name is identity, and documentation is the evidence class
// that establishes a project-identity claim. The title alone is not enough: a
// README heading is often the repository slug ("# go-ecommerce") while the
// product name appears only in the first paragraph, so the name would be
// audited as an unverified implementation fact and veto an honest survey.
func DocumentationIdentityTerms(text string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(terms []string) {
		for _, term := range terms {
			if term == "" || seen[term] {
				continue
			}
			seen[term] = true
			out = append(out, term)
		}
	}
	heading := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(stripReadLinePrefix(raw))
		line = strings.TrimSpace(strings.TrimPrefix(line, "#"))
		if line == "" {
			continue
		}
		if !heading && len(line) <= 120 && !strings.ContainsAny(line, ".!?") {
			heading = true
			add(ContentTerms(line))
			continue
		}
		if match := identityDefinition.FindStringSubmatch(line); match != nil {
			subject := strings.ToLower(match[1])
			if !genericProvenanceTerm(subject) {
				add(ContentTerms(subject))
			}
		}
		break
	}
	return out
}

// numericClaimPattern keeps a metric such as "99.9%" or "100+" comparable even
// though surrounding prose punctuation is not part of the claim.
var numericClaimPattern = regexp.MustCompile(`\d+(?:\.\d+)?[%+]?`)

// numericFragment reports whether a whitespace token contains only digits and
// metric punctuation. Such a token is already represented by the regex pass;
// admitting it again would split "99.9%" into a bogus "9" claim.
func numericFragment(token string) bool {
	if token == "" {
		return false
	}
	for _, r := range token {
		if (r < '0' || r > '9') && r != '%' && r != '+' {
			return false
		}
	}
	return true
}

// documentationClaimTerms returns the specific claim-shaped terms in a
// documentation text: proper-name tokens and numbers. Lower-case generic words
// are not documentation claims and would make the completion check noisy.
func documentationClaimTerms(text string) []string {
	if len(text) > MaxProvenanceValueBytes {
		text = text[:MaxProvenanceValueBytes]
	}
	// The stored value is the read tool's display text, gutter included. Left
	// in place, the gutter's line numbers become documentation metrics and can
	// veto an answer that reports its own observed line count.
	text = stripReadLineNumbers(text)
	seen := map[string]bool{}
	var out []string
	add := func(term string) {
		term = strings.ToLower(strings.TrimSpace(term))
		if term == "" || seen[term] {
			return
		}
		seen[term] = true
		out = append(out, term)
	}
	for _, numeric := range numericClaimPattern.FindAllString(text, -1) {
		// A bare small integer is too ambiguous to be a documentation-only
		// claim: "18 entries present" and "React 18" are different facts that
		// share the token. Keep metrics and longer identifiers; the technology
		// name attached to a version remains the substantive claim.
		if len(numeric) < 3 && !strings.ContainsAny(numeric, ".%+") {
			continue
		}
		add(numeric)
	}
	for _, line := range strings.Split(text, "\n") {
		previous := ""
		for _, raw := range strings.Fields(agent.SplitProvenanceText(line)) {
			token := strings.Trim(raw, " \t\r\n.,;:!?()[]{}<>\"'`*_#|/-")
			if token == "" {
				previous = token
				continue
			}
			normalized := strings.ToLower(token)
			if !strings.Contains(token, ".") {
				normalized = stripVersionSuffix(normalized)
			}
			if len(normalized) < 2 || genericProvenanceTerm(normalized) {
				previous = token
				continue
			}
			numeric := false
			upper := false
			innerUpper := false
			allUpper := true
			for i, r := range token {
				if r >= '0' && r <= '9' {
					numeric = true
				}
				if r >= 'A' && r <= 'Z' {
					upper = true
					if i > 0 {
						innerUpper = true
					}
				} else {
					allUpper = false
				}
			}
			if !numeric && !upper {
				previous = token
				continue
			}
			// A first-letter capital is ambiguous: it may be a heading,
			// table, or sentence start ("Shopping"), not a proper name. It
			// becomes a claim when it appears mid-sentence after a lowercase
			// word ("uses Redis") or when its spelling itself is unmistakable
			// (PostgreSQL, RabbitMQ, gRPC, JWT, Go1.23). This keeps ordinary
			// domain nouns out of the documentation vocabulary.
			strong := innerUpper || numeric || (allUpper && upper)
			if !strong && startsLowerWord(previous) {
				strong = true
			}
			if !strong || (numeric && numericFragment(normalized)) {
				previous = token
				continue
			}
			add(normalized)
			previous = token
			if len(out) >= MaxDocumentationTerms*2 {
				return out
			}
		}
	}
	return out
}

// startsLowerWord reports whether a token begins with a lowercase ASCII
// letter. It is the context test for a mid-sentence proper name: "uses Redis"
// is a name, while "Redis" at the start of a heading is ambiguous.
func startsLowerWord(token string) bool {
	return token != "" && token[0] >= 'a' && token[0] <= 'z'
}

// termSet returns the observed vocabulary.
//
// It deliberately does not use ContentTerms: that function caps its output at
// the documentation vocabulary size, which is correct for what the answer may
// be told but wrong for an absence comparison. A large source file has more
// than 192 distinct tokens before the line that names a database driver, so the
// capped set omitted terms the run actually read. The documentation-only audit
// then vetoed "postgres" even though main.go contained it. The retained
// observation is already bounded when it enters the ledger, so this scan covers
// every token the run can still inspect.
func termSet(texts []string) map[string]bool {
	out := map[string]bool{}
	add := func(raw string) {
		raw = strings.Trim(raw, " \t\r\n.,;:!?()[]{}<>\"'`*_#|/-")
		token := strings.ToLower(raw)
		token = stripVersionSuffix(token)
		if token == "" || genericProvenanceTerm(token) {
			return
		}
		// Two-character vocabulary is normally grammar or an abbreviation
		// too generic to identify a claim. An all-uppercase token is a
		// proper noun the source actually names ("AI", "UI", "DB"), and
		// documented names of that shape would otherwise be unobservable:
		// the length floor alone made "AI" permanently documentation-only.
		if len(token) < 3 && (len(token) != 2 || !isUpperWord(raw)) {
			return
		}
		out[token] = true
	}
	for _, text := range texts {
		for _, raw := range strings.Fields(agent.SplitProvenanceText(text)) {
			add(raw)
			// A source identifier such as NewRedisClient or
			// NewPostgresConnection names the dependency even though the
			// documentation's spelling is not a whole token in the identifier.
			// Add its component words so a source read can corroborate the
			// documented name instead of leaving it documentation-only.
			for _, segment := range camelSegments(raw) {
				add(segment)
			}
		}
	}
	return out
}

// camelSegments splits an identifier at camelCase and acronym boundaries.
// A token with no mid-token boundary yields no segments, so its full spelling
// remains the only term.
func camelSegments(raw string) []string {
	var out []string
	start := 0
	for i := 1; i < len(raw); i++ {
		prev, current := raw[i-1], raw[i]
		nextLower := i+1 < len(raw) && raw[i+1] >= 'a' && raw[i+1] <= 'z'
		lowerToUpper := prev >= 'a' && prev <= 'z' && current >= 'A' && current <= 'Z'
		acronymToWord := prev >= 'A' && prev <= 'Z' && current >= 'A' && current <= 'Z' && nextLower
		if lowerToUpper || acronymToWord {
			if i > start {
				out = append(out, raw[start:i])
			}
			start = i
		}
	}
	if start > 0 {
		out = append(out, raw[start:])
	}
	return out
}

// isUpperWord reports an identifier written entirely in uppercase ASCII, the
// spelling of a short proper noun rather than an ordinary word.
func isUpperWord(token string) bool {
	if token == "" {
		return false
	}
	for _, r := range token {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// ContentTerms returns lower-case content terms in text.
//
// It is deliberately the same shape the answer's ClaimTerms produces, so the
// two sides compare directly. Grammar words are excluded; the bound keeps a
// large documentation file from inflating the projection.
func ContentTerms(text string) []string {
	if len(text) > MaxProvenanceValueBytes {
		text = text[:MaxProvenanceValueBytes]
	}
	var out []string
	seen := map[string]bool{}
	for _, raw := range strings.Fields(agent.SplitProvenanceText(text)) {
		token := strings.ToLower(strings.Trim(raw, " \t\r\n.,;:!?()[]{}<>\"'`*_#|/-"))
		token = stripVersionSuffix(token)
		if len(token) < 3 || genericProvenanceTerm(token) || seen[token] {
			continue
		}
		seen[token] = true
		out = append(out, token)
		if len(out) >= MaxDocumentationTerms*4 {
			return out
		}
	}
	return out
}

// stripVersionSuffix maps a dependency token such as "sqlite3" or "http2" to
// its identity stem. It only strips a suffix when a real word remains, so a
// numeric metric is untouched.
func stripVersionSuffix(token string) string {
	end := len(token)
	for end > 0 && token[end-1] >= '0' && token[end-1] <= '9' {
		end--
	}
	if end >= 3 && end < len(token) {
		return token[:end]
	}
	return token
}

// provenanceStopWords are grammar and generic words that carry no repository
// identity. They keep the documentation vocabulary focused on claims.
var provenanceStopWords = map[string]bool{
	"the": true, "and": true, "for": true, "that": true, "this": true,
	"with": true, "from": true, "have": true, "has": true, "are": true,
	"was": true, "were": true, "will": true, "would": true, "can": true,
	"could": true, "should": true, "may": true, "might": true, "must": true,
	"not": true, "you": true, "your": true, "our": true, "its": true,
	"their": true, "they": true, "them": true, "these": true, "those": true,
	"there": true, "here": true, "when": true, "where": true, "which": true,
	"what": true, "who": true, "why": true, "how": true, "all": true,
	"any": true, "each": true, "more": true, "most": true, "some": true,
	"such": true, "than": true, "then": true, "into": true, "onto": true,
	"over": true, "under": true, "about": true, "after": true, "before": true,
	"between": true, "through": true, "during": true, "without": true,
	"within": true, "also": true, "only": true, "just": true, "very": true,
	"moreover": true, "however": true, "therefore": true, "because": true,
	"while": true, "using": true, "used": true, "use": true, "uses": true,
	"get": true, "got": true, "make": true, "made": true, "see": true,
	"run": true, "runs": true, "running": true, "build": true, "builds": true,
	"test": true, "tests": true, "file": true, "files": true, "path": true,
	"paths": true, "code": true, "project": true, "repository": true,
	"repo": true, "codebase": true, "system": true, "application": true,
	"app": true, "source": true, "docs": true, "documentation": true,
	"readme": true, "license": true, "version": true, "content": true,
	"contents": true, "page": true, "section": true, "example": true,
	"examples": true, "following": true, "provided": true, "provide": true,
	"provides": true, "available": true, "support": true, "supports": true,
	"supported": true, "feature": true, "features": true, "including": true,
	"include": true, "includes": true, "included": true, "based": true,
	"requires": true, "require": true, "required": true, "requirement": true,
	"requirements": true, "ensure": true, "ensures": true,
	"framework": true, "frameworks": true, "database": true, "databases": true,
	"config": true, "configs": true, "configuration": true, "architecture": true,
	"structure": true, "stack": true,
	"technology": true, "technologies": true, "library": true, "libraries": true,
	"dependency": true, "dependencies": true, "tool": true, "tools": true,
	"usage": true, "setup": true, "installation": true, "overview": true,
	"introduction": true, "getting": true, "started": true, "layer": true,
	"layers": true, "component": true, "components": true, "purpose": true,
	"design": true, "choices": true, "notable": true, "key": true, "api": true,
	"server": true, "service": true, "services": true, "module": true,
	"modules": true, "package": true, "packages": true,
	// Marketing adjectives and generic qualifiers are not claims about the
	// implementation even when a README capitalises them.
	"comprehensive": true, "modern": true, "simple": true, "fast": true,
	"powerful": true, "minimal": true, "minimalist": true, "clean": true,
	"easy": true, "robust": true, "scalable": true, "production": true,
	"ready": true, "lightweight": true, "flexible": true, "secure": true,
	"advanced": true, "complete": true, "full": true, "automatic": true,
	"high": true, "low": true, "best": true, "great": true, "good": true,
	"new": true, "real": true, "true": true, "custom": true, "smart": true,
	"efficient": true, "reliable": true, "maintainable": true,
	"extensible": true, "modular": true, "clear": true, "explicit": true,
	"typical": true, "common": true, "solid": true, "strong": true,
	"designed": true, "built": true, "driven": true, "focused": true,
	"oriented": true, "friendly": true, "seamless": true, "intuitive": true,
	"elegant": true, "beautiful": true, "nice": true, "excellent": true,
	"quality": true, "professional": true, "tested": true, "proven": true,
	"stable": true, "active": true, "current": true, "latest": true,
	"recent": true, "major": true, "minor": true, "primary": true,
	"secondary": true, "multiple": true, "various": true, "several": true,
	"different": true, "similar": true, "specific": true, "general": true,
	"detailed": true, "template": true, "templates": true, "pattern": true,
	"patterns": true, "tooling": true, "scaffold": true, "boilerplate": true,
	"starter": true, "sample": true,
	"environment": true, "environments": true, "variable": true,
	"variables": true, "management": true, "development": true,
	"developer": true, "developers": true, "infrastructure": true,
	"deployment": true, "deployments": true, "organization": true,
	"separation": true, "concerns": true, "entry": true, "point": true,
	"endpoint": true, "endpoints": true, "route": true, "routes": true,
	"handler": true, "handlers": true, "middleware": true,
	"connection": true, "connections": true, "pool": true, "pooling": true,
	"shutdown": true, "timeout": true, "timeouts": true, "signal": true,
	"signals": true, "request": true, "requests": true, "response": true,
	"responses": true, "status": true, "body": true, "json": true,
	"cli": true, "command": true, "commands": true, "binary": true,
	"coverage": true, "reload": true, "cache": true, "token": true,
	"tokens": true, "auth": true, "authentication": true, "security": true,
	// Uppercase graph edge labels (INHERITS, IMPLEMENTS, OVERRIDE, DECORATES)
	// normalize to common English verbs. Recording them as documentation-only
	// terms made ordinary prose such as "server.rs implements ..." trigger a
	// provenance refusal.
	"implement": true, "implements": true, "implemented": true,
	"implementing": true, "implementation": true, "implementations": true,
	"inherit": true, "inherits": true, "inherited": true,
	"override": true, "overrides": true, "overridden": true,
	"decorate": true, "decorates": true, "decorated": true,
	"logging": true, "error": true, "errors": true, "metrics": true,
	"health": true,
	// Agent is a generic role noun, not a specific documented technology or
	// product claim. A README sentence about "Agents" must not force every
	// answer that says "agents" to attribute the word.
	"agent": true, "assistant": true, "assistants": true,
}

// genericProvenanceTerm reports whether a token is a grammar word, a generic
// project noun, or a plural of one. That keeps "APIs", "frameworks", and
// "tools" from being treated as specific claims about the implementation.
func genericProvenanceTerm(token string) bool {
	if provenanceStopWords[token] {
		return true
	}
	if strings.HasSuffix(token, "s") {
		return provenanceStopWords[strings.TrimSuffix(token, "s")]
	}
	if strings.HasSuffix(token, "es") {
		return provenanceStopWords[strings.TrimSuffix(token, "es")]
	}
	return false
}
