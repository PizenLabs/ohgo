package cognition

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// DocumentationManifestConflict is one version disagreement between prose and
// a dependency manifest. It is derived from observations, never from model
// prose: both sides must have been read and both versions must be parseable.
//
// A conflict is a finding for the answer, not a publication veto. The runtime
// reports both sources; the model decides whether the documentation is stale,
// the manifest is wrong, or the two describe different artifacts.
type DocumentationManifestConflict struct {
	// Dependency is the manifest dependency name.
	Dependency string
	// DocumentedVersion is the version token found in the documentation.
	DocumentedVersion string
	// DeclaredVersion is the version spec found in the manifest.
	DeclaredVersion string
	// DocumentationPath is the prose artifact that makes the claim.
	DocumentationPath string
	// DocumentationLine is the 1-based line of the documented version.
	DocumentationLine int
	// ManifestPath is the manifest that declares the dependency.
	ManifestPath string
}

// Summary renders one bounded model-facing finding.
func (c DocumentationManifestConflict) Summary() string {
	doc := c.DocumentationPath
	if c.DocumentationLine > 0 {
		doc += ":" + itoa(c.DocumentationLine)
	}
	return fmt.Sprintf("%s says %s %s, but %s declares %s",
		doc, c.Dependency, c.DocumentedVersion, c.ManifestPath, c.DeclaredVersion)
}

// DocumentationManifestConflictsFromItems derives version disagreements from
// the documentation and dependency manifests currently in the ledger.
//
// It is deliberately narrow. A documentation statement must name a manifest
// dependency and a parseable major version near that name; the manifest must
// declare the same dependency with a parseable version; and the major versions
// must differ. A missing version, an unparseable spec, a scoped @types package,
// and a sentence that describes a migration or removal are not conflicts.
func (s *EvidenceState) DocumentationManifestConflictsFromItems() []DocumentationManifestConflict {
	if s == nil {
		return nil
	}
	var manifests []manifestDependency
	for _, item := range s.Items {
		if item.Status == StatusConflicting || item.Status == StatusUnknown || item.Status == StatusRequired {
			continue
		}
		if item.Provenance != ProvenanceManifest || strings.TrimSpace(item.Value) == "" {
			continue
		}
		// The stored value is the read tool's display text, gutter included.
		// A parser of the document's own bytes must strip "12\t" first.
		manifests = append(manifests, parseManifestDependencies(item.Source.Path,
			stripReadLineNumbers(item.Value))...)
	}
	if len(manifests) == 0 {
		return nil
	}

	seen := map[string]bool{}
	var out []DocumentationManifestConflict
	for _, item := range s.Items {
		if item.Status == StatusConflicting || item.Status == StatusUnknown || item.Status == StatusRequired {
			continue
		}
		if item.Provenance != ProvenanceDocumentation || strings.TrimSpace(item.Value) == "" {
			continue
		}
		path := strings.TrimSpace(item.Source.Path)
		for lineIndex, line := range strings.Split(stripReadLineNumbers(item.Value), "\n") {
			if documentationLineDisqualified(line) {
				continue
			}
			for _, dependency := range manifests {
				documented, ok := documentedVersionMention(line, dependencyAliases(dependency.Name))
				if !ok || documented.major == dependency.Major {
					continue
				}
				key := dependency.Path + "\x00" + dependency.Name + "\x00" +
					path + "\x00" + itoa(documented.major)
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, DocumentationManifestConflict{
					Dependency:        dependency.Name,
					DocumentedVersion: documented.text,
					DeclaredVersion:   dependency.Version,
					DocumentationPath: path,
					DocumentationLine: lineIndex + 1,
					ManifestPath:      dependency.Path,
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dependency != out[j].Dependency {
			return out[i].Dependency < out[j].Dependency
		}
		if out[i].ManifestPath != out[j].ManifestPath {
			return out[i].ManifestPath < out[j].ManifestPath
		}
		if out[i].DocumentationPath != out[j].DocumentationPath {
			return out[i].DocumentationPath < out[j].DocumentationPath
		}
		return out[i].DocumentationLine < out[j].DocumentationLine
	})
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

// manifestDependency is one declared dependency and its parseable major.
type manifestDependency struct {
	Name    string
	Version string
	Path    string
	Major   int
}

// versionMention is one version mention found in prose.
type versionMention struct {
	text  string
	major int
}

// maxDocumentationVersionWindow bounds the text scanned after a dependency
// mention. A version far from the name belongs to another subject.
const maxDocumentationVersionWindow = 40

var documentationVersionPattern = regexp.MustCompile(
	"^[\\s`'\"*_(\\[{:;,=^~<>]*(?:version\\s+|v)?(?:\\^|~|>=|<=|=)?\\s*v?(\\d+)(?:\\.\\d+)*")

// documentedVersion finds the first version token immediately after a
// dependency mention on one documentation line. It reports the line number and
// the version text as written.
func documentedVersionMention(line string, aliases []string) (versionMention, bool) {
	lower := strings.ToLower(line)
	for _, alias := range aliases {
		index := 0
		for {
			found := strings.Index(lower[index:], alias)
			if found < 0 {
				break
			}
			found += index
			if dependencyAliasBoundary(lower, found, alias) {
				rest := lower[found+len(alias):]
				if len(rest) > maxDocumentationVersionWindow {
					rest = rest[:maxDocumentationVersionWindow]
				}
				if match := documentationVersionPattern.FindStringSubmatch(rest); match != nil {
					text := strings.TrimSpace(match[0])
					text = strings.Trim(text, " \t`'\"*_(\\[{:;,=^~<>")
					major := 0
					for _, r := range match[1] {
						major = major*10 + int(r-'0')
					}
					if major > 0 && text != "" {
						return versionMention{text: text, major: major}, true
					}
				}
			}
			index = found + 1
		}
	}
	return versionMention{}, false
}

// dependencyAliasBoundary reports whether alias at index is a whole dependency
// name. A scoped package name is not a match for its unscoped suffix.
func dependencyAliasBoundary(line string, index int, alias string) bool {
	if index > 0 {
		previous := line[index-1]
		// A slash or at-sign before the match means the name is a suffix of a
		// scoped package (@types/react-router-dom), not the package itself.
		if previous == '/' || previous == '@' || isDependencyNameRune(previous) {
			return false
		}
	}
	end := index + len(alias)
	if end < len(line) && isDependencyNameRune(line[end]) {
		return false
	}
	return true
}

// isDependencyNameRune reports a character that continues a package name.
func isDependencyNameRune(r byte) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' ||
		r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.'
}

// dependencyAliases returns the names prose can use for a manifest dependency.
// @types packages are excluded: a runtime package version and its type-only
// declaration are not the same claim, and treating the type package as the
// runtime package produced a false mismatch on the observed ecommerce README.
func dependencyAliases(name string) []string {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" || strings.HasPrefix(lower, "@types/") {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(value string) {
		value = strings.TrimSpace(value)
		if len(value) < 4 || seen[value] || genericProvenanceTerm(value) {
			return
		}
		seen[value] = true
		out = append(out, value)
	}
	add(lower)
	add(strings.NewReplacer("-", " ", "_", " ").Replace(lower))
	if strings.Contains(lower, "/") {
		last := lower[strings.LastIndex(lower, "/")+1:]
		add(last)
		add(strings.NewReplacer("-", " ", "_", " ").Replace(last))
	}
	// A few ecosystems concatenate a technology and a file kind
	// ("tailwindcss"). Prose often separates them ("Tailwind CSS"), so admit
	// that human spelling without inventing arbitrary word splits.
	for _, suffix := range []string{"css", "js"} {
		if strings.HasSuffix(lower, suffix) && len(lower) > len(suffix)+3 {
			add(lower[:len(lower)-len(suffix)] + " " + suffix)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

// documentationLineDisqualified reports prose that describes a version change
// rather than the current documented version.
func documentationLineDisqualified(line string) bool {
	lower := strings.ToLower(line)
	for _, marker := range []string{
		"migrat", "upgrad", "downgrad", "previously", "used to ", "no longer",
		"removed in", "replaced by", "instead of", "deprecated",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// parseManifestDependencies extracts declared dependencies and versions from a
// manifest value. Malformed input contributes nothing rather than an invented
// conflict.
func parseManifestDependencies(path, value string) []manifestDependency {
	base := strings.ToLower(strings.TrimSpace(path))
	switch {
	case strings.HasSuffix(base, "package.json"):
		return parsePackageJSON(path, value)
	case strings.HasSuffix(base, "go.mod"):
		return parseGoMod(path, value)
	default:
		return nil
	}
}

type packageJSONManifest struct {
	Dependencies         map[string]string `json:"dependencies"`
	DevDependencies      map[string]string `json:"devDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
}

// parsePackageJSON reads the dependency maps a package manifest declares.
func parsePackageJSON(path, value string) []manifestDependency {
	var manifest packageJSONManifest
	if err := json.Unmarshal([]byte(value), &manifest); err != nil {
		return nil
	}
	var out []manifestDependency
	for _, dependencies := range []map[string]string{
		manifest.Dependencies,
		manifest.DevDependencies,
		manifest.PeerDependencies,
		manifest.OptionalDependencies,
	} {
		for name, version := range dependencies {
			if major := manifestMajor(version); major > 0 {
				out = append(out, manifestDependency{
					Name: name, Version: version, Path: path, Major: major,
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// parseGoMod reads direct and indirect require declarations. The module path
// is the dependency identity; prose can use either the full path or its last
// segment.
func parseGoMod(path, value string) []manifestDependency {
	var out []manifestDependency
	inBlock := false
	for _, raw := range strings.Split(value, "\n") {
		line := strings.TrimSpace(strings.SplitN(raw, "//", 2)[0])
		if line == "" {
			continue
		}
		if line == "require (" {
			inBlock = true
			continue
		}
		if inBlock && line == ")" {
			inBlock = false
			continue
		}
		fields := strings.Fields(line)
		if !inBlock {
			if len(fields) < 3 || fields[0] != "require" {
				continue
			}
			fields = fields[1:]
		}
		if len(fields) < 2 {
			continue
		}
		if major := manifestMajor(fields[1]); major > 0 {
			out = append(out, manifestDependency{
				Name: fields[0], Version: fields[1], Path: path, Major: major,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// documentedMajor extracts the major from a version token written in prose.
func documentedMajor(version string) int { return manifestMajor(version) }

// declaredMajor extracts the major from a manifest version spec.
func declaredMajor(version string) int { return manifestMajor(version) }

// manifestMajor extracts the first numeric component of a version spec.
func manifestMajor(version string) int {
	value := strings.TrimSpace(version)
	if value == "" {
		return 0
	}
	start := -1
	for i, r := range value {
		if r >= '0' && r <= '9' {
			start = i
			break
		}
	}
	if start < 0 {
		return 0
	}
	major := 0
	for _, r := range value[start:] {
		if r < '0' || r > '9' {
			break
		}
		major = major*10 + int(r-'0')
	}
	return major
}

// refreshDocumentationConflicts records findings while the prose and manifest
// that produced them are still in the ledger. Evidence trimming can evict a
// 20 KB README after enough source reads; recomputing only from the current
// items would silently lose a conflict the model already has to reconcile.
func (s *EvidenceState) refreshDocumentationConflicts() {
	if s == nil {
		return
	}
	found := s.DocumentationManifestConflictsFromItems()
	if len(found) == 0 {
		return
	}
	seen := map[string]bool{}
	for _, conflict := range s.DocumentationConflicts {
		seen[documentationConflictKey(conflict)] = true
	}
	for _, conflict := range found {
		key := documentationConflictKey(conflict)
		if seen[key] {
			continue
		}
		seen[key] = true
		s.DocumentationConflicts = append(s.DocumentationConflicts, conflict)
		if len(s.DocumentationConflicts) >= 6 {
			break
		}
	}
}

// documentationConflictKey deduplicates one finding by its observed sources
// and versions, not by prose wording.
func documentationConflictKey(conflict DocumentationManifestConflict) string {
	return conflict.ManifestPath + "\x00" + conflict.Dependency + "\x00" +
		conflict.DocumentationPath + "\x00" + itoa(documentedMajor(conflict.DocumentedVersion))
}
