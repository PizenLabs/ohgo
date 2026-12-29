package agent

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// AssessAnswerProvenance keeps documentation claims distinguishable from
// observed implementation facts.
//
// The check is deliberately narrow. It runs only for a broad repository
// account where the evidence contains documentation-only terms: a term that
// appears in a README or other documentation but nowhere in an observed source
// or structural fact. An answer sentence that names such a term as a proper
// name or a concrete metric is a documentation claim; it must say where the
// claim comes from ("the README describes ...", "according to the docs ...")
// rather than presenting it as an observed property of the implementation.
//
// It is a completion veto, never authority and never a substitute for reading
// the source. It does not judge whether an attributed claim is true; it only
// prevents an unattributed documentation claim from being silently promoted to
// a repository fact.
func AssessAnswerProvenance(intent contract.IntentContract, answer string, provenance EvidenceProvenance) contract.GroundingAssessment {
	assessment := contract.GroundingAssessment{Verdict: contract.GroundingPass}
	if intent.Kind != contract.ObjectiveInformational ||
		!provenance.RequireAttribution ||
		len(provenance.DocumentationTerms) == 0 {
		return assessment
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return assessment
	}
	documented := make(map[string]bool, len(provenance.DocumentationTerms))
	for _, term := range provenance.DocumentationTerms {
		term = strings.ToLower(strings.TrimSpace(term))
		if term != "" {
			documented[term] = true
		}
	}
	if len(documented) == 0 {
		return assessment
	}

	seen := map[string]bool{}
	addReview := func(sentence, term string) bool {
		if seen[term] {
			return false
		}
		seen[term] = true
		review := provenanceReview(sentence, term)
		assessment.Verdict = contract.GroundingReview
		assessment.Issues = append(assessment.Issues, review.Issues...)
		assessment.Reasons = append(assessment.Reasons, review.Reasons...)
		return len(assessment.Issues) >= MaxRepairInstructions
	}
	previous := ""
	attributedSection := false
	for _, line := range strings.Split(answer, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// A heading is a provenance boundary. "What the README claims" makes
		// the claims under it documentation-derived; the next heading without
		// an attribution ends that section. This is how a truthful analysis
		// separates documentation from observed implementation.
		if strings.HasPrefix(line, "#") {
			attributedSection = hasAttribution(line)
			previous = line
			continue
		}
		for _, sentence := range splitClaimSentences(line) {
			if attributedSection || hasAttribution(sentence) || hasAttribution(previous) || reportsAbsence(sentence) {
				previous = sentence
				continue
			}
			for _, term := range ClaimTerms(sentence) {
				if !documented[term] {
					continue
				}
				if addReview(sentence, term) {
					return assessment
				}
			}
			// A lower-case technology or concept name can still be a specific
			// documentation claim. Content terms in the answer that only the
			// documentation contains are checked too, so "the project uses
			// redis" cannot bypass the rule by avoiding capitalisation. Split
			// path/file punctuation the same way the provenance vocabulary
			// does, so "404.html" still matches the documented "404" term.
			for _, raw := range strings.Fields(sentence) {
				term := strings.ToLower(strings.Trim(raw, " \t\r\n.,;:!?()[]{}<>\"'`*_"))
				if len(term) >= 4 && !genericClaimTerm(term) && documented[term] {
					if addReview(sentence, term) {
						return assessment
					}
				}
				for _, part := range strings.Fields(SplitProvenanceText(raw)) {
					part = strings.ToLower(strings.Trim(part, " \t\r\n.,;:!?()[]{}<>\"'`*_"))
					if part == "" || part == term || genericClaimTerm(part) || !documented[part] {
						continue
					}
					if addReview(sentence, part) {
						return assessment
					}
				}
			}
			previous = sentence
		}
	}
	return assessment
}

// provenanceReview builds the completion veto for one documentation-only term.
func provenanceReview(sentence, term string) contract.GroundingAssessment {
	return contract.GroundingAssessment{
		Verdict: contract.GroundingReview,
		Issues: []contract.GroundingIssue{{
			Code:        "unsupported_documentation_claim",
			Detail:      "the answer presents documentation-only term " + term + " as an observed repository fact",
			Claim:       term,
			Location:    claimLocation(sentence, term),
			Category:    "attribution",
			Requirement: "a source observation or an explicit documentation attribution",
			Reference:   term,
			Action:      "attribute the term to the documentation or verify it in the observed source",
		}},
		Reasons: []string{
			"the answer presents documentation-only term " + term + " as an observed repository fact; attribute it to the documentation or verify it in the implementation",
		},
	}
}

// SplitProvenanceText separates path, package, and version punctuation so
// documentation and source observations compare the same vocabulary. It is
// shared with the cognition projector so both sides of the audit tokenize
// filenames such as 404.html identically.
func SplitProvenanceText(text string) string {
	return strings.NewReplacer(
		"/", " ", "\\", " ", "-", " ", ".", " ", "_", " ",
		"@", " ", ":", " ", "+", " ", "=", " ", "(", " ",
		")", " ", "[", " ", "]", " ", ",", " ", "\"", " ",
		"'", " ", "`", " ",
	).Replace(text)
}

// ClaimTerms returns the tokens in a sentence that can carry a specific
// documentation claim: proper-name-shaped words and concrete numeric metrics.
// Common sentence starters and grammar words are excluded so an ordinary
// sentence beginning with "The" is not treated as a claim about a product.
func ClaimTerms(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range strings.Fields(text) {
		token := strings.Trim(raw, " \t\r\n.,;:!?()[]{}<>\"'`*_")
		if token == "" {
			continue
		}
		normalized := strings.ToLower(token)
		if genericClaimTerm(normalized) {
			continue
		}
		numeric := false
		upper := false
		for _, r := range token {
			if r >= '0' && r <= '9' {
				numeric = true
			}
			if r >= 'A' && r <= 'Z' {
				upper = true
			}
		}
		if numeric {
			// A bare small integer is not a specific claim: "18 entries" and
			// "React 18" share the token but mean different things. Keep
			// metrics (100+, 99.9%) and longer identifiers; a technology name
			// attached to a version is still the substantive claim.
			original := normalized
			normalized = strings.TrimRight(normalized, "%+")
			if len(normalized) < 3 && !strings.ContainsAny(original, ".%+") {
				continue
			}
		} else if !upper || len(normalized) < 2 {
			continue
		}
		if seen[normalized] {
			continue
		}
		seen[normalized] = true
		out = append(out, normalized)
		if len(out) >= 32 {
			break
		}
	}
	return out
}

// splitClaimSentences splits an answer into sentence-sized units. Newlines are
// boundaries too: models often list claims one per line.
func splitClaimSentences(text string) []string {
	var out []string
	var b strings.Builder
	flush := func() {
		if sentence := strings.TrimSpace(b.String()); sentence != "" {
			out = append(out, sentence)
		}
		b.Reset()
	}
	runes := []rune(text)
	for i, r := range runes {
		switch r {
		case '\n':
			flush()
		case '.', '!', '?':
			if r == '.' && i+1 < len(runes) && sentenceDotContinues(runes[i+1]) {
				// A dot inside a filename, version, or abbreviation is not a
				// sentence boundary. Splitting docs/ARCHITECTURE.md here
				// left "md lists ..." as an unattributed sentence.
				b.WriteRune(r)
				continue
			}
			flush()
		default:
			b.WriteRune(r)
		}
	}
	flush()
	return out
}

// sentenceDotContinues reports whether a character after a dot continues the
// same token: a path extension, version, abbreviation, or closing quote before
// the following sentence.
func sentenceDotContinues(next rune) bool {
	if unicode.IsSpace(next) {
		return false
	}
	switch next {
	case '"', '\'', '`', ')', ']', '}':
		return false
	}
	return true
}

// reportsAbsence reports whether a sentence asserts that a documented claim is
// not present in the implementation. That is the opposite of promoting the
// claim to fact, so it is not a provenance violation.
func reportsAbsence(sentence string) bool {
	lower := strings.ToLower(sentence)
	lower = strings.NewReplacer("*", "", "_", "", "`", "").Replace(lower)
	for _, marker := range []string{
		"not present", "not found", "not implemented", "not in the repository",
		"not in this repository", "absent", "does not exist", "doesn't exist",
		"missing", "no evidence", "none of", "❌", "does not contain",
		"doesn't contain", "not supported", "not configured",
		"there is no", "there are no", "has no ", "have no ", "contains no ",
		"no longer", "is not ", "are not ",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// documentationPathAttribution names an explicit documentation file as the
// source of a claim. A bare "docs" directory mention is only a path fact, so
// the pattern requires either a reporting verb after the file or an explicit
// source preposition before it.
var documentationPathAttribution = regexp.MustCompile(`(?i)(?:` +
	`(?:per|according\s+to)\s+(?:the\s+)?docs?/[a-z0-9._/-]+` +
	`|docs?/[a-z0-9._/-]+\s+(?:says|states|describes|reports|lists|claims|documents|notes|mentions|defines|explains|contains|declares)\b` +
	`)`)

// hasAttribution reports whether a sentence names the source of a claim.
func hasAttribution(sentence string) bool {
	if documentationPathAttribution.MatchString(sentence) {
		return true
	}
	lower := strings.ToLower(sentence)
	for _, marker := range []string{
		"readme", "documentation", "documented",
		"help text", "help output", "usage text", "cli help", "command help",
		"documents", "documented as", "documents that", "documents the",
		"document states", "document says", "document describes", "document reports",
		"document claims", "document mentions", "document notes", "document explains",
		"document defines", "document lists",
		"spec states", "spec says", "spec describes", "spec reports",
		"guide states", "guide says", "guide describes", "guide reports",
		"section states", "section says", "section describes", "section reports",
		"module doc", "module comment", "doc comment", "source comment",
		"comment states", "comment says", "comment describes",
		"file states", "file says", "file describes",
		"according to", "described in", "stated in", "reported in",
		"project description", "repository description",
		"project says", "project states", "project claims", "project describes", "project reports",
		"repository says", "repository states", "repository claims", "repository describes", "repository reports",
		"claims to", "advertises", "marketing",
		"inferred", "i infer", "this suggests", "appears to", "likely", "probably",
		"not verified", "unverified", "cannot verify", "could not verify",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	// "docs" is also an ordinary directory name. A bare occurrence in a
	// source observation ("the root contains the crates, docs, eval") is not
	// documentation attribution; only the reporting forms name the document
	// as a source of the claim.
	for _, marker := range []string{
		"the docs say", "the docs state", "the docs describe", "the docs claim",
		"the docs report", "the docs mention",
		"docs say", "docs state", "docs describe", "docs claim",
		"docs report", "docs mention",
		"in the docs", "per the docs", "according to the docs",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// genericClaimTerms are grammar words and ordinary sentence starters that do
// not identify a specific repository claim.
var genericClaimTerms = map[string]bool{
	"the": true, "this": true, "that": true, "these": true, "those": true,
	"a": true, "an": true, "and": true, "or": true, "but": true, "if": true,
	"when": true, "while": true, "after": true, "before": true, "then": true,
	"it": true, "its": true, "they": true, "their": true, "we": true, "our": true,
	"i": true, "you": true, "your": true, "in": true, "on": true, "at": true,
	"for": true, "from": true, "with": true, "by": true, "as": true, "is": true,
	"are": true, "was": true, "were": true, "be": true, "been": true,
	"has": true, "have": true, "had": true, "do": true, "does": true, "did": true,
	"can": true, "could": true, "may": true, "might": true, "must": true,
	"should": true, "would": true, "will": true, "there": true, "here": true,
	"also": true, "however": true, "therefore": true, "overall": true,
	"project": true, "repository": true, "repo": true, "codebase": true,
	"application": true, "app": true, "system": true, "code": true,
	"file": true, "files": true, "source": true, "evidence": true,
	"observed": true, "answer": true, "grounded": true, "based": true,
	"uses": true, "use": true, "using": true, "includes": true, "include": true,
	"framework": true, "frameworks": true, "database": true, "databases": true,
	"config": true, "configs": true, "configuration": true, "architecture": true,
	// Indexing is a generic repository process, not a product name or a
	// concrete metric. Documentation that mentions it does not turn every use
	// of the word into a documentation-only implementation claim.
	"indexing": true, "indexes": true, "indexed": true, "indices": true, "reindexing": true,
	"structure": true, "feature": true, "features": true, "stack": true,
	"technology": true, "technologies": true, "library": true, "libraries": true,
	"dependency": true, "dependencies": true, "tool": true, "tools": true,
	"usage": true, "setup": true, "installation": true, "overview": true,
	"introduction": true, "getting": true, "started": true, "layer": true,
	"layers": true, "component": true, "components": true, "purpose": true,
	"design": true, "choices": true, "notable": true, "key": true, "api": true,
	"server": true, "service": true, "services": true, "module": true,
	"modules": true, "package": true, "packages": true,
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
	"starter": true, "example": true, "examples": true, "sample": true,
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
	"logging": true, "error": true, "errors": true, "metrics": true,
	"health": true,
	// Common domain vocabulary. These nouns name the product's subject, not a
	// specific documented claim; flagging them turns an ordinary storefront
	// description into a provenance review.
	"customer": true, "customers": true, "color": true, "colors": true,
	"agent": true, "assistant": true, "assistants": true,
	"colour": true, "colours": true, "document": true, "documents": true,
	"account": true, "accounts": true, "address": true, "addresses": true,
	"admin": true, "product": true, "products": true, "order": true,
	"orders": true, "cart": true, "carts": true, "checkout": true,
	"payment": true, "payments": true, "shipping": true, "review": true,
	"reviews": true, "wishlist": true, "price": true, "prices": true,
	"stock": true, "category": true, "categories": true, "attribute": true,
	"attributes": true, "promo": true, "fulfillment": true, "store": true,
	"stores": true, "search": true, "user": true, "users": true,
	"ui": true, "ux": true, "adapter": true, "adapters": true,
	"port": true, "ports": true, "domain": true, "domains": true,
	// Graph edge labels are commonly written in uppercase documentation
	// (INHERITS, IMPLEMENTS, OVERRIDE, DECORATES). Their lower-case prose
	// forms are ordinary verbs, not specific documentation claims.
	"implement": true, "implements": true, "implemented": true,
	"implementing": true, "implementation": true, "implementations": true,
	"inherit": true, "inherits": true, "inherited": true,
	"override": true, "overrides": true, "overridden": true,
	"decorate": true, "decorates": true, "decorated": true,
	"context": true, "contexts": true, "bounded": true, "hexagonal": true,
	"monolith": true, "monolithic": true, "crud": true,
	"no": true, "not": true, "shared": true,
}

// genericClaimTerm reports whether a token is a grammar word, a generic
// project noun, or a plural of one.
func genericClaimTerm(token string) bool {
	if genericClaimTerms[token] {
		return true
	}
	if strings.HasSuffix(token, "s") {
		return genericClaimTerms[strings.TrimSuffix(token, "s")]
	}
	if strings.HasSuffix(token, "es") {
		return genericClaimTerms[strings.TrimSuffix(token, "es")]
	}
	return false
}

// AssessDocumentationConflicts requires the answer to name both observed sides
// of a documentation/manifest version disagreement.
//
// Detection without publication enforcement let an answer repeat the README's
// stale version while the manifest declared another. The conflict is already an
// observed fact, not an inference; the only honest treatments are to state both
// versions and their sources or to omit the disputed version entirely. This
// audit enforces the first when a version is mentioned.
func AssessDocumentationConflicts(answer string, provenance EvidenceProvenance) contract.GroundingAssessment {
	assessment := contract.GroundingAssessment{Verdict: contract.GroundingPass}
	if len(provenance.DocumentationConflicts) == 0 || strings.TrimSpace(answer) == "" {
		return assessment
	}
	lower := strings.ToLower(answer)
	for _, conflict := range provenance.DocumentationConflicts {
		dependency := strings.ToLower(strings.TrimSpace(conflict.Dependency))
		if dependency == "" {
			continue
		}
		names := []string{dependency, strings.ReplaceAll(dependency, "-", " ")}
		isNamed := false
		for _, name := range names {
			if strings.Contains(lower, name) {
				isNamed = true
				break
			}
		}
		if !isNamed {
			continue
		}
		if versionMentioned(lower, conflict.DocumentedVersion, conflict.DocumentedMajor) &&
			versionMentioned(lower, conflict.DeclaredVersion, conflict.DeclaredMajor) {
			continue
		}
		issue := documentationConflictIssue(conflict)
		assessment.Verdict = contract.GroundingReview
		assessment.Issues = append(assessment.Issues, issue)
		assessment.Reasons = append(assessment.Reasons, issue.Detail)
		if len(assessment.Issues) >= MaxRepairInstructions {
			break
		}
	}
	return assessment
}

// documentationConflictIssue names the observed conflict and the required
// repair.
func documentationConflictIssue(conflict DocumentationConflict) contract.GroundingIssue {
	doc := conflict.DocumentationPath
	if conflict.DocumentationLine > 0 {
		doc += ":" + strconv.Itoa(conflict.DocumentationLine)
	}
	return contract.GroundingIssue{
		Code: "unreported_documentation_conflict",
		Detail: "the observed documentation and manifest disagree on " + conflict.Dependency +
			"; the answer states one version or omits the conflict",
		Claim:       conflict.Dependency,
		Location:    doc,
		Category:    "attribution",
		Requirement: "a claim naming both observed versions and their sources",
		Reference:   conflict.Dependency,
		Action: "state: " + doc + " says " + conflict.Dependency + " " +
			conflict.DocumentedVersion + ", but " + conflict.ManifestPath + " declares " +
			conflict.DeclaredVersion,
	}
}

// versionMentioned reports a version token or its major in text.
func versionMentioned(text, version string, major int) bool {
	normalized := strings.ToLower(strings.TrimSpace(version))
	normalized = strings.TrimLeft(normalized, "^~>=< v")
	normalized = strings.Trim(normalized, " \t`'\"*_()[]{}:;,.")
	if normalized != "" && strings.Contains(text, normalized) {
		return true
	}
	if major <= 0 {
		return false
	}
	target := strconv.Itoa(major)
	for index := 0; index < len(text); {
		found := strings.Index(text[index:], target)
		if found < 0 {
			return false
		}
		found += index
		before := found == 0 || text[found-1] < '0' || text[found-1] > '9'
		after := found+len(target) >= len(text) || text[found+len(target)] < '0' || text[found+len(target)] > '9'
		if before && after {
			return true
		}
		index = found + 1
	}
	return false
}
