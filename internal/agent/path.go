package agent

import (
	"path/filepath"
	"strings"
)

// PathClass is what a repository path can establish.
//
// It is the single path classifier used by answer claim scope and by the
// cognition layer's evidence provenance. Keeping it in the lower layer avoids a
// second set of suffix rules drifting from the evidence rules.
type PathClass string

// Path classes.
const (
	// PathUnknown is a path the classifier does not recognize, such as a
	// directory name with no extension. It is not documentation or a manifest.
	PathUnknown PathClass = "unknown"
	// PathSource is implementation source code.
	PathSource PathClass = "source"
	// PathDocumentation is prose about the project.
	PathDocumentation PathClass = "documentation"
	// PathManifest is dependency or package metadata.
	PathManifest PathClass = "manifest"
	// PathConfiguration is declared runtime or deployment configuration.
	PathConfiguration PathClass = "configuration"
	// PathGenerated is vendored, generated, or minified content.
	PathGenerated PathClass = "generated"
)

// manifestLanguages maps a manifest base name to the implementation language
// it identifies. An empty language marks a manifest for a language the runtime
// does not model (Java, Ruby, PHP, Elixir): it is still manifest evidence, but
// it contributes no language identity.
var manifestLanguages = map[string]string{
	"go.mod": "go", "go.sum": "go", "go.work": "go",
	"package.json": "javascript", "package-lock.json": "javascript",
	"yarn.lock": "javascript", "pnpm-lock.yaml": "javascript",
	"cargo.toml": "rust", "cargo.lock": "rust",
	"pyproject.toml": "python", "requirements.txt": "python",
	"poetry.lock": "python", "pipfile": "python", "pipfile.lock": "python",
	"pom.xml": "", "build.gradle": "", "build.gradle.kts": "",
	"settings.gradle": "", "settings.gradle.kts": "",
	"gemfile": "", "gemfile.lock": "",
	"composer.json": "", "composer.lock": "",
	"mix.exs": "", "mix.lock": "",
}

// ClassifyPath decides what a path observation can establish. The
// classification is deterministic and path-based.
func ClassifyPath(path string) PathClass {
	normalized := strings.ToLower(filepath.ToSlash(strings.TrimSpace(path)))
	if normalized == "" {
		return PathUnknown
	}
	base := filepath.Base(normalized)
	// Dependency roots are third-party content by definition: a source file
	// there is not the project's own implementation, whatever its extension.
	for _, prefix := range []string{"vendor", "node_modules", "third_party", "third-party"} {
		if inPathDirectory(normalized, prefix) {
			return PathGenerated
		}
	}
	// Artifact names are generated regardless of the directory that holds
	// them. This runs before the build-output heuristic so a minified bundle
	// stays generated even when it sits in an ambiguous directory.
	if strings.Contains(base, ".pb.") || strings.Contains(base, "_generated.") ||
		strings.Contains(base, ".gen.") || strings.HasSuffix(base, ".min.js") ||
		strings.HasSuffix(base, ".min.css") {
		return PathGenerated
	}
	// Build-output directories usually hold derived artifacts, but they also
	// hold authored build tooling: a Vite plugin at build/plugins.ts is source
	// of truth, not a generated copy. The directory name alone cannot decide,
	// and treating a read source file as generated made its observations
	// invisible to provenance, so a term it verified stayed "documentation
	// only" and the answer gate refused a claim the run had already read.
	// A recognized source extension is authored source; anything else in an
	// output directory is the generated artifact it looks like.
	for _, prefix := range []string{"dist", "build", "gen", "generated"} {
		if inPathDirectory(normalized, prefix) {
			if sourceExtension(filepath.Ext(base)) {
				return PathSource
			}
			return PathGenerated
		}
	}
	if _, ok := manifestLanguages[base]; ok {
		return PathManifest
	}
	if normalized == "docs" || normalized == "doc" || normalized == "documentation" ||
		strings.HasPrefix(normalized, "docs/") || strings.HasPrefix(normalized, "doc/") ||
		strings.HasPrefix(normalized, "documentation/") ||
		strings.HasSuffix(normalized, "/docs") || strings.HasSuffix(normalized, "/doc") ||
		strings.HasSuffix(normalized, "/documentation") ||
		strings.HasPrefix(base, "readme") || strings.HasPrefix(base, "changelog") ||
		strings.HasPrefix(base, "contributing") || strings.HasPrefix(base, "license") ||
		strings.HasPrefix(base, "licence") || strings.HasPrefix(base, "notice") ||
		strings.HasSuffix(base, ".md") || strings.HasSuffix(base, ".markdown") ||
		strings.HasSuffix(base, ".rst") || strings.HasSuffix(base, ".adoc") ||
		strings.HasSuffix(base, ".org") || strings.HasSuffix(base, ".txt") {
		return PathDocumentation
	}
	switch base {
	case "dockerfile", "docker-compose.yml", "docker-compose.yaml",
		"compose.yml", "compose.yaml", "makefile":
		return PathConfiguration
	}
	switch filepath.Ext(base) {
	case ".yml", ".yaml", ".toml", ".ini", ".conf", ".config":
		return PathConfiguration
	}
	for _, prefix := range []string{"k8s", "deploy", "deployment", "helm", "charts", ".github"} {
		if normalized == prefix || strings.HasPrefix(normalized, prefix+"/") ||
			strings.Contains(normalized, "/"+prefix+"/") ||
			strings.HasSuffix(normalized, "/"+prefix) {
			return PathConfiguration
		}
	}
	if sourceExtension(filepath.Ext(base)) {
		return PathSource
	}
	return PathUnknown
}

// sourceExtension reports whether an extension names a language whose authored
// content is implementation source. It is shared by the plain source check and
// the build-output heuristic so one list decides both.
func sourceExtension(ext string) bool {
	switch ext {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs",
		".py", ".rs", ".java", ".kt", ".kts", ".rb", ".php", ".cs",
		".c", ".cc", ".cpp", ".h", ".hpp", ".swift", ".scala",
		".sh", ".bash", ".vue", ".svelte":
		return true
	}
	return false
}

// inPathDirectory reports whether one normalized path is the named directory
// or sits below any occurrence of it.
func inPathDirectory(normalized, dir string) bool {
	return normalized == dir || strings.HasPrefix(normalized, dir+"/") ||
		strings.Contains(normalized, "/"+dir+"/") ||
		strings.HasSuffix(normalized, "/"+dir)
}

// buildArtifactRootDirs and buildArtifactNestedDirs name generated build,
// dependency, and cache output. A match inside one is not project source: it
// cannot refute an answer's absence claim about authored code.
var buildArtifactRootDirs = map[string]bool{
	"out": true, "dist": true, "build": true, "gen": true, "generated": true,
	"coverage": true, "target": true, "bin": true, "obj": true,
	"node_modules": true, "vendor": true, "third_party": true, "third-party": true,
	".next": true, ".nuxt": true, ".svelte-kit": true, ".turbo": true,
	".vercel": true, ".cache": true, ".git": true, "__pycache__": true,
}

var buildArtifactNestedDirs = map[string]bool{
	"node_modules": true, "vendor": true, "__pycache__": true,
	".next": true, ".nuxt": true, ".svelte-kit": true, ".turbo": true,
	".vercel": true, ".cache": true, ".git": true,
}

// IsBuildArtifactPath reports whether a repository-relative path is generated
// build, dependency, or cache output rather than authored project content.
//
// Answer absence audits use this classification: an output artifact under out/
// or a TypeScript build-info file is not a source file, so listing it must not
// contradict "no source file" in the repository.
func IsBuildArtifactPath(path string) bool {
	normalized := strings.ToLower(filepath.ToSlash(strings.TrimSpace(path)))
	normalized = strings.Trim(normalized, "/")
	if normalized == "" || normalized == "." {
		return false
	}
	parts := strings.Split(normalized, "/")
	if buildArtifactRootDirs[parts[0]] {
		return true
	}
	for _, part := range parts[:len(parts)-1] {
		if buildArtifactNestedDirs[part] {
			return true
		}
	}
	base := parts[len(parts)-1]
	return strings.HasSuffix(base, ".tsbuildinfo") ||
		strings.HasSuffix(base, ".pyc") ||
		strings.HasSuffix(base, ".pyo")
}

// IsTextFilePath reports whether a path names content a reader can interpret
// as text. It is the one allowlist shared by the workspace probe (which names
// a next read target) and the read tool (which names a sibling after a failed
// target). Naming a binary in either place would cost the model a failed call.
func IsTextFilePath(path string) bool {
	base := strings.ToLower(filepath.Base(filepath.ToSlash(strings.TrimSpace(path))))
	// Extensionless conventions: their content is text by definition.
	switch base {
	case "readme", "changelog", "makefile", "dockerfile", "license", "licence", "notice":
		return true
	}
	switch filepath.Ext(base) {
	case ".go", ".js", ".mjs", ".cjs", ".jsx", ".ts", ".tsx", ".css", ".scss", ".sass",
		".less", ".html", ".htm", ".vue", ".svelte", ".py", ".rb", ".rs", ".java",
		".kt", ".kts", ".cs", ".c", ".h", ".cc", ".cpp", ".hpp", ".cxx", ".php",
		".swift", ".scala", ".sh", ".bash", ".zsh", ".sql", ".md", ".markdown", ".rst",
		".txt", ".json", ".yaml", ".yml", ".toml", ".ini", ".cfg", ".conf", ".xml", ".svg":
		return true
	}
	return false
}

// IsTestPath reports whether a source path belongs to a test suite.
//
// It is deliberately path-based: a test's behavior is established by reading
// it, not by guessing from the name of the code it exercises. The rules cover
// the naming conventions of the languages the structural adapters parse, plus
// the conventional test directories shared across them.
func IsTestPath(path string) bool {
	normalized := strings.ToLower(filepath.ToSlash(strings.TrimSpace(path)))
	if normalized == "" {
		return false
	}
	base := filepath.Base(normalized)
	switch {
	case strings.HasSuffix(base, "_test.go"),
		strings.HasSuffix(base, "_test.py"),
		strings.HasSuffix(base, "_test.rs"),
		strings.HasSuffix(base, "_test.rb"),
		strings.HasSuffix(base, "_test.exs"),
		strings.HasSuffix(base, "_spec.rb"),
		(strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py")),
		strings.Contains(base, ".test."),
		strings.Contains(base, ".spec."):
		return true
	}
	// Java, Kotlin, and .NET place tests under src/test or a Tests directory
	// while the source lives under src/main. The directory is the convention;
	// a production class can carry a Test-like suffix, so the basename alone
	// is not enough.
	for _, segment := range strings.Split(normalized, "/") {
		switch segment {
		case "tests", "test", "spec", "specs", "__tests__", "__test__":
			return true
		}
	}
	return false
}

// IsMetadataOnlyPath reports whether a changed path is release/documentation
// metadata rather than code or an asset. A metadata-only change may be
// verified by a task-specific receipt (for example a release check script),
// while code, configuration, and asset changes still require a standard
// verification check.
func IsMetadataOnlyPath(path string) bool {
	normalized := strings.ToLower(filepath.ToSlash(strings.TrimSpace(path)))
	if normalized == "" {
		return false
	}
	// A file under an assets tree is an artifact even when its extension is
	// textual (.txt, .json, .md). Treating it as prose would let a metadata
	// receipt cover a missing or mutated asset.
	if normalized == "assets" || strings.HasPrefix(normalized, "assets/") ||
		strings.Contains(normalized, "/assets/") || strings.HasSuffix(normalized, "/assets") {
		return false
	}
	switch ClassifyPath(normalized) {
	case PathManifest, PathDocumentation:
		return true
	default:
		return false
	}
}

// MetadataOnlyPaths reports whether every changed path is metadata-only and
// at least one path is named. An empty or unattributed change returns false.
func MetadataOnlyPaths(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, path := range paths {
		if !IsMetadataOnlyPath(path) {
			return false
		}
	}
	return true
}

// ManifestLanguage returns the implementation language a manifest path
// identifies, or "" when the path is not a recognized manifest or the language
// is not modeled.
func ManifestLanguage(path string) string {
	normalized := strings.ToLower(filepath.ToSlash(strings.TrimSpace(path)))
	if normalized == "" {
		return ""
	}
	return manifestLanguages[filepath.Base(normalized)]
}
