// Bounded project metadata probe.
//
// A project probe reads a fixed set of root manifests and a bounded slice of
// the directory tree to report the project's languages, markers, and top-level
// areas. It exists so the repository orientation surface (the Project Card and
// the runtime's RepositoryFacts) shares one definition of "what languages and
// manifests are here" instead of drifting copies.
//
// The probe is deliberately metadata-only: it never parses source, never walks
// generated or dependency trees, and stops after a fixed file budget. A
// missing or unreadable marker is simply absent, and an unlistable root is
// reported as RootError rather than mistaken for an empty project.

package project

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Canonical language identifiers reported by Probe.
const (
	LanguageGo         = "go"
	LanguageJavaScript = "javascript"
	LanguageTypeScript = "typescript"
	LanguagePython     = "python"
	LanguageRust       = "rust"
	LanguageJava       = "java"
	LanguageCSharp     = "csharp"
	LanguageKotlin     = "kotlin"
	LanguageRuby       = "ruby"
	LanguageCPP        = "cpp"
	LanguageMake       = "make"
)

// DefaultMaxSourceFiles bounds Signals.SourceFiles when a text-file predicate
// is supplied and no caller bound is set.
const DefaultMaxSourceFiles = 24

// maxProbeEntries bounds the number of files the bounded tree walk inspects.
const maxProbeEntries = 512

// maxProbeAreas bounds the top-level authored directories a probe names.
const maxProbeAreas = 12

// ProbeOptions configures a bounded project probe.
type ProbeOptions struct {
	// TextFile, when non-nil, identifies files worth naming as next reads in
	// Signals.SourceFiles. A caller that has no shared text-file predicate
	// leaves it nil and pays no per-file callback.
	TextFile func(name string) bool
	// MaxSourceFiles bounds Signals.SourceFiles when TextFile is set. A
	// non-positive value uses DefaultMaxSourceFiles.
	MaxSourceFiles int
	// IncludeSignature asks the probe to hash the bounded walked tree so a
	// derived orientation cache can detect added or renamed source files
	// without a repository-wide scan.
	IncludeSignature bool
}

// Signals is the bounded, model-free observation of a working directory root.
//
// It is orientation data, never evidence of behavior: no completion or
// authorization decision may depend on a Signals field.
type Signals struct {
	// Languages lists the detected languages, most-represented first. A
	// manifest counts toward its language so a marker-only repository still
	// reports its implementation language.
	Languages []string
	// Markers lists the recognized root manifest files that exist, sorted.
	Markers []string
	// Areas lists the authored top-level directories, sorted. Generated,
	// dependency, and hidden directories are excluded.
	Areas []string
	// RootFiles is the number of entries in the root directory when it could
	// be listed.
	RootFiles int
	// HiddenEntries names the dot-prefixed root entries, sorted and bounded.
	// A bare count ("2 root entries") is ambiguous when ls hides dotfiles by
	// default; naming them prevents the model from guessing `.`/`..` and
	// reporting an empty workspace that actually contains `.git`/`.ohgo`.
	HiddenEntries []string
	// RootError is the root enumeration failure, when stat succeeds but readdir
	// does not (for example a permission denial).
	RootError string
	// Signature hashes the names and kinds of entries in the bounded walk when
	// ProbeOptions.IncludeSignature is set. It detects a language-affecting
	// source change without reading file contents.
	Signature string
	// SourceFiles names text sources found by the bounded walk, root first.
	// It is populated only when ProbeOptions.TextFile is set.
	SourceFiles []string
}

// markerLanguage maps a root manifest to the implementation language it
// identifies. package.json is a JavaScript package manifest; a TypeScript
// project is distinguished by tsconfig.json or by .ts sources.
var markerLanguage = map[string]string{
	"go.mod":                LanguageGo,
	"go.work":               LanguageGo,
	"package.json":          LanguageJavaScript,
	"tsconfig.json":         LanguageTypeScript,
	"pyproject.toml":        LanguagePython,
	"requirements.txt":      LanguagePython,
	"Cargo.toml":            LanguageRust,
	"pom.xml":               LanguageJava,
	"build.gradle":          LanguageJava,
	"build.gradle.kts":      LanguageKotlin,
	"settings.gradle":       LanguageJava,
	"Gemfile":               LanguageRuby,
	"CMakeLists.txt":        LanguageCPP,
	"Directory.Build.props": LanguageCSharp,
	"Makefile":              LanguageMake,
}

// probeMarkerOrder is the marker scan order; sorting Markers at the end keeps
// the reported list deterministic independent of map iteration.
var probeMarkerOrder = []string{
	"go.mod", "go.work", "package.json", "tsconfig.json",
	"pyproject.toml", "requirements.txt", "Cargo.toml",
	"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle",
	"Gemfile", "CMakeLists.txt", "Directory.Build.props", "Makefile",
}

// probeSkippedDirs are never descended into or named as authored areas:
// dependency, build, cache, and tool-state directories.
var probeSkippedDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "testdata": true,
	"dist": true, "build": true, "target": true, ".next": true,
}

// Probe inspects dir with bounded filesystem work.
//
// The root is read at most once for its entries; the recursive walk is capped
// at maxProbeEntries files and two directory levels below the root. A missing
// directory yields an empty Signals rather than an error.
func Probe(dir string, opts ProbeOptions) Signals {
	var signals Signals
	if strings.TrimSpace(dir) == "" {
		return signals
	}
	if opts.MaxSourceFiles <= 0 {
		opts.MaxSourceFiles = DefaultMaxSourceFiles
	}
	counts := map[string]int{}

	for _, name := range probeMarkerOrder {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.IsDir() {
			continue
		}
		signals.Markers = append(signals.Markers, name)
		if language, ok := markerLanguage[name]; ok {
			addLanguage(counts, language)
		}
	}
	sort.Strings(signals.Markers)

	var treeHash hash.Hash
	if opts.IncludeSignature {
		treeHash = sha256.New()
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		// Markers are still real: stat needs no enumeration, so a root that
		// cannot be listed can still prove which manifests exist. Only the
		// listing itself is unavailable, and the caller must say which.
		signals.RootError = truncateBytes(err.Error(), 200)
	} else {
		signals.RootFiles = len(entries)
		signals.HiddenEntries = hiddenEntryNames(entries)
		signals.Areas = authoredAreas(entries)
		seen := map[string]bool{}
		probeEntries(dir, "", 0, &signals, counts, opts, seen, treeHash)
		sortSourceFiles(signals.SourceFiles)
	}
	if treeHash != nil {
		signals.Signature = hex.EncodeToString(treeHash.Sum(nil))
	}
	signals.Languages = orderedLanguages(counts)
	return signals
}

// writeSig records one bounded-walk entry into the optional tree signature.
func writeSig(treeHash hash.Hash, value string) {
	if treeHash == nil {
		return
	}
	_, _ = treeHash.Write([]byte(value))
}

// maxProbeHiddenEntries bounds the hidden root entries a probe names.
const maxProbeHiddenEntries = 8

// hiddenEntryNames returns the dot-prefixed root entries, directories marked
// with a trailing slash, sorted and bounded. Directories are named so the
// model can tell `.git/` from a root file without another probe.
func hiddenEntryNames(entries []os.DirEntry) []string {
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, ".") {
			continue
		}
		if entry.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) > maxProbeHiddenEntries {
		extra := len(names) - maxProbeHiddenEntries
		names = append(names[:maxProbeHiddenEntries], fmt.Sprintf("+%d more", extra))
	}
	return names
}

// authoredAreas returns the top-level authored directory names: visible,
// non-generated directories, sorted and bounded.
func authoredAreas(entries []os.DirEntry) []string {
	var areas []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || probeSkippedDirs[strings.ToLower(name)] {
			continue
		}
		areas = append(areas, name)
	}
	sort.Strings(areas)
	if len(areas) > maxProbeAreas {
		areas = areas[:maxProbeAreas]
	}
	return areas
}

// probeEntries walks a bounded slice of the tree, never entering generated or
// dependency directories. depth counts directory levels below the root; the
// walk stops before depth 3, matching the historical probe bound.
func probeEntries(root, rel string, depth int, signals *Signals, counts map[string]int, opts ProbeOptions, seen map[string]bool, treeHash hash.Hash) {
	if depth > 2 || len(seen) > maxProbeEntries {
		return
	}
	dir := filepath.Join(root, filepath.FromSlash(rel))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if len(seen) > maxProbeEntries {
			return
		}
		name := entry.Name()
		childRel := name
		if rel != "" {
			childRel = rel + "/" + name
		}
		if entry.IsDir() {
			if probeSkippedDirs[strings.ToLower(name)] {
				continue
			}
			if strings.HasPrefix(name, ".") && name != ".github" {
				continue
			}
			writeSig(treeHash, "d:"+childRel+"\n")
			probeEntries(root, childRel, depth+1, signals, counts, opts, seen, treeHash)
			continue
		}
		seen[childRel] = true
		writeSig(treeHash, "f:"+childRel+"\n")
		detectFileLanguage(name, counts)
		if opts.TextFile != nil && len(signals.SourceFiles) < opts.MaxSourceFiles && opts.TextFile(name) {
			signals.SourceFiles = append(signals.SourceFiles, childRel)
		}
	}
}

// detectFileLanguage records the language implied by a file name. It mirrors
// the manifest mapping so a repository without a root manifest still reports
// the implementation language its source files establish.
func detectFileLanguage(name string, counts map[string]int) {
	lower := strings.ToLower(name)
	switch lower {
	case "go.mod", "go.work":
		addLanguage(counts, LanguageGo)
	case "package.json":
		addLanguage(counts, LanguageJavaScript)
	case "tsconfig.json":
		addLanguage(counts, LanguageTypeScript)
	case "pom.xml", "build.gradle", "settings.gradle":
		addLanguage(counts, LanguageJava)
	case "build.gradle.kts":
		addLanguage(counts, LanguageKotlin)
	case "cargo.toml":
		addLanguage(counts, LanguageRust)
	case "gemfile":
		addLanguage(counts, LanguageRuby)
	case "cmakelists.txt":
		addLanguage(counts, LanguageCPP)
	}
	switch {
	case strings.HasSuffix(lower, ".go"):
		addLanguage(counts, LanguageGo)
	case strings.HasSuffix(lower, ".ts"), strings.HasSuffix(lower, ".tsx"):
		addLanguage(counts, LanguageTypeScript)
	case strings.HasSuffix(lower, ".js"), strings.HasSuffix(lower, ".jsx"),
		strings.HasSuffix(lower, ".mjs"), strings.HasSuffix(lower, ".cjs"):
		addLanguage(counts, LanguageJavaScript)
	case strings.HasSuffix(lower, ".py"), strings.HasSuffix(lower, ".pyi"):
		addLanguage(counts, LanguagePython)
	case strings.HasSuffix(lower, ".java"):
		addLanguage(counts, LanguageJava)
	case strings.HasSuffix(lower, ".cs"):
		addLanguage(counts, LanguageCSharp)
	case strings.HasSuffix(lower, ".kt"), strings.HasSuffix(lower, ".kts"):
		addLanguage(counts, LanguageKotlin)
	case strings.HasSuffix(lower, ".rs"):
		addLanguage(counts, LanguageRust)
	case strings.HasSuffix(lower, ".rb"):
		addLanguage(counts, LanguageRuby)
	case strings.HasSuffix(lower, ".c"), strings.HasSuffix(lower, ".h"),
		strings.HasSuffix(lower, ".cc"), strings.HasSuffix(lower, ".cpp"),
		strings.HasSuffix(lower, ".hpp"), strings.HasSuffix(lower, ".cxx"):
		addLanguage(counts, LanguageCPP)
	}
}

// addLanguage records one language occurrence. The RepositoryFacts mapper
// treats TypeScript as JavaScript too when it builds language booleans; the
// raw counts stay separate so the Card reports the language actually used.
func addLanguage(counts map[string]int, language string) {
	if language == "" {
		return
	}
	counts[language]++
}

// orderedLanguages returns the detected languages, most occurrences first and
// name-ascending for ties.
func orderedLanguages(counts map[string]int) []string {
	if len(counts) == 0 {
		return nil
	}
	languages := make([]string, 0, len(counts))
	for language := range counts {
		languages = append(languages, language)
	}
	sort.Slice(languages, func(i, j int) bool {
		if counts[languages[i]] != counts[languages[j]] {
			return counts[languages[i]] > counts[languages[j]]
		}
		return languages[i] < languages[j]
	})
	return languages
}

// sortSourceFiles orders the bounded source list root-first, then by path.
func sortSourceFiles(files []string) {
	sort.SliceStable(files, func(i, j int) bool {
		left, right := strings.Count(files[i], "/"), strings.Count(files[j], "/")
		if left != right {
			return left < right
		}
		return files[i] < files[j]
	})
}

// truncateBytes bounds a diagnostic string without splitting a UTF-8 rune,
// so a hostile filesystem error cannot grow the orientation record.
func truncateBytes(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && value[cut]&0xc0 == 0x80 {
		cut--
	}
	return strings.TrimSpace(value[:cut]) + "…"
}
