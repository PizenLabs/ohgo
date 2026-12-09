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
	for _, prefix := range []string{
		"vendor", "node_modules", "third_party", "third-party",
		"dist", "build", "gen", "generated",
	} {
		if normalized == prefix || strings.HasPrefix(normalized, prefix+"/") ||
			strings.Contains(normalized, "/"+prefix+"/") ||
			strings.HasSuffix(normalized, "/"+prefix) {
			return PathGenerated
		}
	}
	if strings.Contains(base, ".pb.") || strings.Contains(base, "_generated.") ||
		strings.Contains(base, ".gen.") || strings.HasSuffix(base, ".min.js") ||
		strings.HasSuffix(base, ".min.css") {
		return PathGenerated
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
	switch filepath.Ext(base) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs",
		".py", ".rs", ".java", ".kt", ".kts", ".rb", ".php", ".cs",
		".c", ".cc", ".cpp", ".h", ".hpp", ".swift", ".scala",
		".sh", ".bash", ".vue", ".svelte":
		return PathSource
	}
	return PathUnknown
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
