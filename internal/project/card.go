// Project Card: a compact, bounded orientation of the current project.
//
// A Card answers only "what is this project?" — enough for the model to choose
// its next investigation instead of spending turns rediscovering the language,
// manifests, entry points, and top-level layout. It is not an index, not a
// dependency graph, and not evidence of behavior. The control plane remains
// authoritative: the Card never grants permission, satisfies completion, or
// substitutes for reading source or running a check.
//
// Generation is deterministic and bounded: a fixed list of root manifests, a
// bounded README head, one root listing, and the shared bounded project probe.
// It never parses source, walks dependency trees, or indexes the repository.
// Freshness is a fingerprint over the contributing files' stat records and the
// root layout, so a metadata edit invalidates a cached Card without a repo
// walk. A generation or cache failure degrades to a smaller Card, never a task
// failure.

package project

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// CardVersion is the persisted and rendered schema version. Bump it when a
// field changes meaning so an older cache is regenerated rather than trusted.
const CardVersion = 1

// Provenance classes. A field carries one so the model can tell a direct
// observation from a manifest declaration or a naming-convention inference.
const (
	// ProvenanceObserved is content read from an authored file or a
	// filesystem fact (README prose, file existence, directory listing).
	ProvenanceObserved = "observed"
	// ProvenanceMetadata is a declaration in structured project metadata
	// (.ohgo/project.yml or a manifest field).
	ProvenanceMetadata = "metadata"
	// ProvenanceInferred is derived without a direct declaration, such as
	// taking the directory name as the project name.
	ProvenanceInferred = "inferred"
)

const (
	cardCacheSubdir = "cache"
	cardCacheName   = "project-card.json"

	maxCardManifestBytes = 64 * 1024
	maxCardReadmeBytes   = 8 * 1024
	maxCardPurposeRunes  = 200
	maxCardEntryPoints   = 6
	maxCardAreas         = 12
	maxCardSignals       = 10
	maxCardBuildEntries  = 6
	maxCardLanguages     = 5
	maxCardScripts       = 6
	maxCardTargets       = 6
	maxCardSignalLen     = 120
)

// Card is a compact orientation record for one project root.
//
// Every non-empty field carries its provenance in Provenance. An absent field
// is unknown rather than invented; the renderer omits it.
type Card struct {
	// Version and Fingerprint are cache identity, never rendered as claims.
	Version     int    `json:"version"`
	Fingerprint string `json:"fingerprint"`

	// Name is the stable human-readable project name.
	Name string `json:"name,omitempty"`
	// Purpose is a one-sentence description from the README or manifest.
	Purpose string `json:"purpose,omitempty"`
	// Languages lists the primary implementation languages, most-represented
	// first.
	Languages []string `json:"languages,omitempty"`
	// Signals names observed manifests, configs, and framework dependencies.
	Signals []string `json:"signals,omitempty"`
	// EntryPoints names existing primary entry files.
	EntryPoints []string `json:"entryPoints,omitempty"`
	// Areas names the authored top-level directories.
	Areas []string `json:"areas,omitempty"`
	// Build names observed build/test declaration surfaces (scripts, targets).
	Build []string `json:"build,omitempty"`
	// RootError records that the root could not be enumerated, so absence of
	// other fields must not be read as an empty project.
	RootError string `json:"rootError,omitempty"`
	// Provenance maps a field name to "<class>[:<source>]".
	Provenance map[string]string `json:"provenance,omitempty"`
}

// Empty reports whether the Card carries no orientation at all.
func (c Card) Empty() bool {
	return c.Name == "" && c.Purpose == "" && len(c.Languages) == 0 &&
		len(c.Signals) == 0 && len(c.EntryPoints) == 0 && len(c.Areas) == 0 &&
		len(c.Build) == 0 && c.RootError == ""
}

// cardWatchPaths are the root-level paths whose stat record and existence
// decide whether a cached Card is still fresh, plus the fixed entry-point
// candidates the generator may name. Only these paths are statted.
var cardWatchPaths = []string{
	filepath.Join(DirName, FileName),
	"README.md", "README", "README.rst", "README.txt",
	"go.mod", "go.work",
	"package.json", "tsconfig.json",
	"Cargo.toml", "pyproject.toml", "requirements.txt",
	"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle",
	"Gemfile", "CMakeLists.txt", "Directory.Build.props",
	"Makefile", "Dockerfile", "docker-compose.yml", "compose.yml",
	filepath.Join(".github", "workflows"),
	"main.go", "cmd",
	"src/main.rs", "src/lib.rs",
	"src/main.ts", "src/index.ts", "src/app.ts",
	"src/main.js", "src/index.js", "index.js",
	"main.py", "app.py", "__main__.py", "src/main.py",
}

// GenerateCard builds a fresh Card for dir, bypassing the cache.
//
// It never fails: an unreadable root yields a Card carrying RootError and
// whatever statable markers exist.
func GenerateCard(dir string) Card {
	root := Root(dir)
	if strings.TrimSpace(root) == "" {
		return Card{Version: CardVersion}
	}
	signals := Probe(root, ProbeOptions{IncludeSignature: true})
	return generateCard(root, fingerprintRoot(root, signals.Signature), signals)
}

// LoadCard returns a fresh cached Card when one exists for dir, otherwise
// regenerates it and refreshes the cache when the project runtime directory
// already exists.
//
// It never creates <project>/.ohgo: card caching must not be the side effect
// that makes an uninitialized directory look initialized to the startup gate.
func LoadCard(dir string) Card {
	root := Root(dir)
	if strings.TrimSpace(root) == "" {
		return Card{Version: CardVersion}
	}
	signals := Probe(root, ProbeOptions{IncludeSignature: true})
	fingerprint := fingerprintRoot(root, signals.Signature)
	if cached, ok := readCardCache(root, fingerprint); ok {
		return cached
	}
	card := generateCard(root, fingerprint, signals)
	writeCardCache(root, card)
	return card
}

// Fingerprint returns the freshness token for dir's project orientation.
//
// It is bounded by construction: the shared probe stops after a fixed file
// budget and two directory levels, and the remaining work is a fixed list of
// stat calls plus root-level listings. It never reads README or manifest
// contents except package.json's entry-path declaration.
func Fingerprint(dir string) string {
	root := Root(dir)
	signals := Probe(root, ProbeOptions{IncludeSignature: true})
	return fingerprintRoot(root, signals.Signature)
}

// fingerprintRoot hashes the stat records of every contributing path, the
// bounded walked-tree signature, the cmd/ children, and the root layout. A
// moved or renamed checkout invalidates through the base name.
func fingerprintRoot(root, treeSignature string) string {
	hash := sha256.New()
	_, _ = fmt.Fprintf(hash, "root:%s\n", filepath.Base(root))
	_, _ = fmt.Fprintf(hash, "tree:%s\n", treeSignature)
	for _, rel := range cardWatchPaths {
		full := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(full)
		if err != nil {
			_, _ = fmt.Fprintf(hash, "%s:missing\n", rel)
			continue
		}
		_, _ = fmt.Fprintf(hash, "%s:%t:%d:%d\n", rel, info.IsDir(), info.Size(), info.ModTime().UnixNano())
	}
	// The cmd/ children carry the Go entry-point set: a new command directory
	// changes cmd/'s own mtime only when added or removed, so include each
	// child's stat to catch main.go appearing or disappearing inside one.
	if entries, err := os.ReadDir(filepath.Join(root, "cmd")); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			child := filepath.Join("cmd", entry.Name())
			if info, err := os.Stat(filepath.Join(root, child)); err == nil {
				_, _ = fmt.Fprintf(hash, "%s:%d:%d\n", child, info.Size(), info.ModTime().UnixNano())
			}
		}
	}
	if entries, err := os.ReadDir(root); err == nil {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		_, _ = fmt.Fprintf(hash, "entries:%s\n", strings.Join(names, ","))
	} else {
		_, _ = fmt.Fprintf(hash, "entries:error\n")
	}
	// package.json main/bin are arbitrary paths named in the manifest; stat
	// them so an entry point appearing or disappearing invalidates the cache
	// even when package.json itself is unchanged.
	if pkg, ok := readPackageJSON(root); ok {
		for _, rel := range pkg.entryPaths() {
			full := filepath.Join(root, filepath.FromSlash(rel))
			if info, err := os.Stat(full); err == nil {
				_, _ = fmt.Fprintf(hash, "pkg:%s:%t:%d:%d\n", rel, info.IsDir(), info.Size(), info.ModTime().UnixNano())
			} else {
				_, _ = fmt.Fprintf(hash, "pkg:%s:missing\n", rel)
			}
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// cardCachePath is the project-local derived cache file.
func cardCachePath(root string) string {
	return filepath.Join(root, DirName, cardCacheSubdir, cardCacheName)
}

// readCardCache returns a cached Card only when its schema version and
// freshness fingerprint both match. A malformed cache is a miss, never an
// error: the cache is disposable.
func readCardCache(root, fingerprint string) (Card, bool) {
	data, err := os.ReadFile(cardCachePath(root))
	if err != nil {
		return Card{}, false
	}
	var card Card
	if err := json.Unmarshal(data, &card); err != nil {
		return Card{}, false
	}
	if card.Version != CardVersion || card.Fingerprint != fingerprint {
		return Card{}, false
	}
	return card, true
}

// writeCardCache atomically writes the derived Card, but only when the
// project runtime directory already exists. It is best-effort: a read-only
// project still gets the Card in memory.
func writeCardCache(root string, card Card) {
	projectDir := filepath.Join(root, DirName)
	if info, err := os.Stat(projectDir); err != nil || !info.IsDir() {
		return
	}
	dir := filepath.Join(projectDir, cardCacheSubdir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	data, err := json.Marshal(card)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, cardCacheName+".*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	_ = os.Rename(tmpName, cardCachePath(root))
}

// generateCard builds a Card from bounded root signals, reusing the shared
// probe for language and manifest detection.
func generateCard(root, fingerprint string, signals Signals) Card {
	card := Card{Version: CardVersion, Fingerprint: fingerprint}

	identity, found, _ := Load(root)
	pkg, hasPkg := readPackageJSON(root)
	goMod := readBoundedText(filepath.Join(root, "go.mod"), maxCardManifestBytes)
	cargo := readBoundedText(filepath.Join(root, "Cargo.toml"), maxCardManifestBytes)
	pyproject := readBoundedText(filepath.Join(root, "pyproject.toml"), maxCardManifestBytes)

	cardSound(&card, root, signals, identity, found, pkg, hasPkg, goMod, cargo, pyproject)
	return card
}

// cardSound fills the Card fields in precedence order: explicit project
// metadata, then manifests, then bounded documentation and layout.
func cardSound(card *Card, root string, signals Signals, identity Identity, identityFound bool, pkg packageJSON, hasPkg bool, goMod, cargo, pyproject string) {
	module, _ := parseGoMod(goMod)
	cargoName := parseTOMLField([]byte(cargo), []string{"package"}, "name")
	cargoDescription := parseTOMLField([]byte(cargo), []string{"package"}, "description")
	pyName := pyprojectField(pyproject, "name")
	pyDescription := pyprojectField(pyproject, "description")

	// Name: explicit project identity > manifest name > directory basename.
	switch {
	case identityFound && strings.TrimSpace(identity.Name) != "":
		card.Name = strings.TrimSpace(identity.Name)
		setProvenance(card, "name", ProvenanceMetadata, filepath.Join(DirName, FileName))
	case hasPkg && strings.TrimSpace(pkg.Name) != "":
		card.Name = strings.TrimSpace(pkg.Name)
		setProvenance(card, "name", ProvenanceMetadata, "package.json")
	case moduleBase(module) != "":
		card.Name = moduleBase(module)
		setProvenance(card, "name", ProvenanceMetadata, "go.mod")
	case strings.TrimSpace(cargoName) != "":
		card.Name = strings.TrimSpace(cargoName)
		setProvenance(card, "name", ProvenanceMetadata, "Cargo.toml")
	case strings.TrimSpace(pyName) != "":
		card.Name = strings.TrimSpace(pyName)
		setProvenance(card, "name", ProvenanceMetadata, "pyproject.toml")
	default:
		if base := filepath.Base(root); base != "." && base != string(filepath.Separator) && base != "" {
			card.Name = base
			setProvenance(card, "name", ProvenanceInferred, "directory name")
		}
	}

	// Purpose: README prose > manifest description.
	if purpose, source := readmePurpose(root); purpose != "" {
		card.Purpose = purpose
		setProvenance(card, "purpose", ProvenanceObserved, source)
	} else if hasPkg && strings.TrimSpace(pkg.Description) != "" {
		card.Purpose = cleanPurposeValue(pkg.Description)
		setProvenance(card, "purpose", ProvenanceMetadata, "package.json")
	} else if clean := cleanPurposeValue(cargoDescription); clean != "" {
		card.Purpose = clean
		setProvenance(card, "purpose", ProvenanceMetadata, "Cargo.toml")
	} else if clean := cleanPurposeValue(pyDescription); clean != "" {
		card.Purpose = clean
		setProvenance(card, "purpose", ProvenanceMetadata, "pyproject.toml")
	}
	if card.Purpose == "" {
		// Drop an empty provenance entry left by an unusable description.
		delete(card.Provenance, "purpose")
	}

	// Languages: from the shared probe, primary first.
	if languages := displayLanguages(signals.Languages); len(languages) > 0 {
		card.Languages = languages
		setProvenance(card, "languages", ProvenanceObserved, "")
	}

	// Signals: observed manifests, configs, and known framework dependencies.
	if observed := cardSignals(root, signals, pkg, hasPkg, module); len(observed) > 0 {
		card.Signals = observed
		setProvenance(card, "signals", ProvenanceObserved, "")
	}

	// Entry points: existing files only, declared paths before conventions.
	if entryPoints := cardEntryPoints(root, pkg); len(entryPoints) > 0 {
		card.EntryPoints = entryPoints
		setProvenance(card, "entryPoints", ProvenanceObserved, "")
	}

	if len(signals.Areas) > 0 {
		areas := append([]string(nil), signals.Areas...)
		if len(areas) > maxCardAreas {
			areas = areas[:maxCardAreas]
		}
		card.Areas = areas
		setProvenance(card, "areas", ProvenanceObserved, "")
	}

	build, fromMakefile := cardBuild(root, pkg, hasPkg)
	if len(build) > 0 {
		card.Build = build
		if fromMakefile {
			setProvenance(card, "build", ProvenanceObserved, "Makefile")
		} else {
			setProvenance(card, "build", ProvenanceMetadata, "package.json")
		}
	}

	if signals.RootError != "" {
		card.RootError = signals.RootError
		setProvenance(card, "rootError", ProvenanceObserved, "")
	}
}

// setProvenance records the evidence class and optional source for a field.
func setProvenance(card *Card, field, class, source string) {
	if card.Provenance == nil {
		card.Provenance = map[string]string{}
	}
	if source != "" {
		card.Provenance[field] = class + ":" + source
		return
	}
	card.Provenance[field] = class
}

// packageJSON is the bounded subset of package.json orientation reads.
type packageJSON struct {
	Name            string            `json:"name"`
	Description     string            `json:"description"`
	Main            string            `json:"main"`
	Bin             json.RawMessage   `json:"bin"`
	Scripts         map[string]string `json:"scripts"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}

// readPackageJSON reads and parses package.json with a bounded read. A
// missing, oversized, or malformed file yields ok=false rather than an error.
func readPackageJSON(root string) (packageJSON, bool) {
	data, ok := readBounded(filepath.Join(root, "package.json"), maxCardManifestBytes)
	if !ok {
		return packageJSON{}, false
	}
	var pkg packageJSON
	if err := json.Unmarshal(data, &pkg); err != nil {
		return packageJSON{}, false
	}
	return pkg, true
}

// entryPaths returns the manifest-declared entry paths in deterministic order.
func (p packageJSON) entryPaths() []string {
	var paths []string
	if strings.TrimSpace(p.Main) != "" {
		paths = append(paths, strings.TrimSpace(p.Main))
	}
	if len(p.Bin) == 0 {
		return paths
	}
	var single string
	if err := json.Unmarshal(p.Bin, &single); err == nil {
		if strings.TrimSpace(single) != "" {
			paths = append(paths, strings.TrimSpace(single))
		}
		return paths
	}
	var entries map[string]string
	if err := json.Unmarshal(p.Bin, &entries); err != nil {
		return paths
	}
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if value := strings.TrimSpace(entries[key]); value != "" {
			paths = append(paths, value)
		}
	}
	return paths
}

// frameworkDisplay maps a package.json dependency key to its display name.
// The list is a bounded orientation vocabulary, not a compatibility matrix.
var frameworkDisplay = map[string]string{
	"react":            "React",
	"react-dom":        "React",
	"next":             "Next.js",
	"vue":              "Vue",
	"nuxt":             "Nuxt",
	"svelte":           "Svelte",
	"@sveltejs/kit":    "SvelteKit",
	"solid-js":         "Solid",
	"@angular/core":    "Angular",
	"express":          "Express",
	"fastify":          "Fastify",
	"koa":              "Koa",
	"@nestjs/core":     "NestJS",
	"electron":         "Electron",
	"react-native":     "React Native",
	"vite":             "Vite",
	"webpack":          "webpack",
	"tailwindcss":      "Tailwind CSS",
	"prisma":           "Prisma",
	"jest":             "Jest",
	"vitest":           "Vitest",
	"mocha":            "Mocha",
	"playwright":       "Playwright",
	"@playwright/test": "Playwright",
	"cypress":          "Cypress",
	"typescript":       "TypeScript",
}

// displayLanguages maps probe language identifiers to display names, drops
// build tools that are not languages, and bounds the list.
func displayLanguages(languages []string) []string {
	display := map[string]string{
		LanguageGo:         "Go",
		LanguageJavaScript: "JavaScript",
		LanguageTypeScript: "TypeScript",
		LanguagePython:     "Python",
		LanguageRust:       "Rust",
		LanguageJava:       "Java",
		LanguageCSharp:     "C#",
		LanguageKotlin:     "Kotlin",
		LanguageRuby:       "Ruby",
		LanguageCPP:        "C++",
	}
	var out []string
	seen := map[string]bool{}
	for _, language := range languages {
		name, ok := display[language]
		if !ok || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
		if len(out) == maxCardLanguages {
			break
		}
	}
	return out
}

// cardSignals combines observed root markers, known framework dependencies,
// and configuration signals into a bounded ordered list.
func cardSignals(root string, signals Signals, pkg packageJSON, hasPkg bool, module string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(value string) {
		value = truncateRunes(strings.TrimSpace(value), maxCardSignalLen)
		if value == "" || seen[value] || len(out) >= maxCardSignals {
			return
		}
		seen[value] = true
		out = append(out, value)
	}
	for _, marker := range signals.Markers {
		add(marker)
	}
	if module != "" {
		add("module " + module)
	}
	if hasPkg {
		keys := make([]string, 0, len(pkg.Dependencies)+len(pkg.DevDependencies))
		for key := range pkg.Dependencies {
			keys = append(keys, key)
		}
		for key := range pkg.DevDependencies {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if name, ok := frameworkDisplay[key]; ok {
				add(name)
			}
		}
	}
	for _, config := range []string{"Dockerfile", "docker-compose.yml", "compose.yml"} {
		if info, err := os.Stat(filepath.Join(root, config)); err == nil && !info.IsDir() {
			add(config)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(root, ".github", "workflows")); err == nil && len(entries) > 0 {
		add("GitHub Actions")
	}
	return out
}

// cardEntryPoints selects existing entry files: package.json declared paths
// first, then conventional roots, then cmd/*/main.go.
func cardEntryPoints(root string, pkg packageJSON) []string {
	var out []string
	seen := map[string]bool{}
	add := func(rel string) {
		if len(out) >= maxCardEntryPoints {
			return
		}
		rel = cleanRel(rel)
		if rel == "" || seen[rel] {
			return
		}
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || info.IsDir() {
			return
		}
		seen[rel] = true
		out = append(out, rel)
	}
	for _, rel := range pkg.entryPaths() {
		add(rel)
	}
	for _, rel := range []string{
		"main.go",
		"src/main.rs", "src/lib.rs",
		"src/main.ts", "src/index.ts", "src/app.ts",
		"src/main.js", "src/index.js", "index.js",
		"main.py", "app.py", "__main__.py", "src/main.py",
	} {
		add(rel)
	}
	if entries, err := os.ReadDir(filepath.Join(root, "cmd")); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			add("cmd/" + entry.Name() + "/main.go")
		}
	}
	return out
}

// cardBuild reports observed build/test declaration surfaces: package.json
// script names and Makefile target names. It never invents a command.
func cardBuild(root string, pkg packageJSON, hasPkg bool) ([]string, bool) {
	var out []string
	fromMakefile := false
	if hasPkg && len(pkg.Scripts) > 0 {
		names := make([]string, 0, len(pkg.Scripts))
		for name := range pkg.Scripts {
			names = append(names, name)
		}
		sort.Strings(names)
		if len(names) > maxCardBuildEntries {
			names = names[:maxCardBuildEntries]
		}
		out = append(out, "package.json scripts: "+strings.Join(names, ", "))
	}
	if targets := makefileTargets(root); len(targets) > 0 {
		fromMakefile = true
		if len(targets) > maxCardTargets {
			targets = targets[:maxCardTargets]
		}
		out = append(out, "Makefile targets: "+strings.Join(targets, ", "))
	}
	return out, fromMakefile
}

// makefileTargets extracts simple top-level Makefile target names.
func makefileTargets(root string) []string {
	data, ok := readBounded(filepath.Join(root, "Makefile"), maxCardManifestBytes)
	if !ok {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") || line[0] == '\t' || line[0] == ' ' {
			continue
		}
		if strings.HasPrefix(line, ".") || strings.HasPrefix(line, "_") {
			continue
		}
		colon := strings.Index(line, ":")
		if colon <= 0 {
			continue
		}
		if colon+1 < len(line) && line[colon+1] == '=' {
			// Variable assignment, not a target.
			continue
		}
		name := strings.TrimSpace(line[:colon])
		if name == "" || strings.ContainsAny(name, " \t$%=") {
			continue
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
		if len(out) >= maxCardTargets {
			break
		}
	}
	return out
}

// readmePurpose returns the first meaningful README prose paragraph and its
// source file name. Only a bounded head is read.
func readmePurpose(root string) (string, string) {
	for _, name := range []string{"README.md", "README", "README.rst", "README.txt"} {
		data, ok := readBounded(filepath.Join(root, name), maxCardReadmeBytes)
		if !ok {
			continue
		}
		if purpose := extractPurpose(data); purpose != "" {
			return purpose, name
		}
	}
	return "", ""
}

var (
	markdownImage   = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	markdownLink    = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	markdownHTMLTag = regexp.MustCompile(`<[^>]+>`)
)

// extractPurpose finds the first meaningful prose sentence in a README head.
//
// Headings, badges, images, HTML blocks, tables, fences, front matter, and
// announcement paragraphs are skipped: those are structure or news, not a
// statement of what the project is. The first sentence of the first qualifying
// paragraph is the purpose.
func extractPurpose(data []byte) string {
	lines := strings.Split(string(data), "\n")
	inFence := false
	inFrontMatter := false
	inComment := false
	for index := 0; index < len(lines); index++ {
		line := strings.TrimSpace(strings.TrimSuffix(lines[index], "\r"))
		if index == 0 && line == "---" {
			inFrontMatter = true
			continue
		}
		if inFrontMatter {
			if line == "---" {
				inFrontMatter = false
			}
			continue
		}
		if inComment {
			if strings.Contains(line, "-->") {
				inComment = false
			}
			continue
		}
		if strings.HasPrefix(line, "<!--") {
			if !strings.Contains(line, "-->") {
				inComment = true
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if line == "" || isStructuralLine(line) {
			continue
		}
		cleanedLine := cleanPurpose(line)
		if !looksLikePurpose(cleanedLine) {
			continue
		}
		// Continue an unbroken paragraph so a wrapped sentence stays whole.
		parts := []string{cleanedLine}
		next := index + 1
		for ; next < len(lines); next++ {
			follow := strings.TrimSpace(strings.TrimSuffix(lines[next], "\r"))
			if follow == "" || isStructuralLine(follow) {
				break
			}
			follow = cleanPurpose(follow)
			if follow == "" {
				break
			}
			parts = append(parts, follow)
			if len([]rune(strings.Join(parts, " "))) >= maxCardPurposeRunes {
				break
			}
		}
		index = next
		candidate := firstSentence(strings.Join(parts, " "))
		if !looksLikePurpose(candidate) || looksLikeAnnouncement(candidate) {
			continue
		}
		return truncateRunes(candidate, maxCardPurposeRunes)
	}
	return ""
}

// isStructuralLine reports lines that are markdown structure rather than prose.
func isStructuralLine(line string) bool {
	if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[![") ||
		strings.Contains(line, "![") || strings.HasPrefix(line, "---") ||
		strings.HasPrefix(line, "===") || strings.HasPrefix(line, "***") ||
		strings.HasPrefix(line, "___") || strings.HasPrefix(line, "|") ||
		strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
		return true
	}
	// Reference-link definitions such as "[badge]: https://...".
	return strings.HasPrefix(line, "[") && strings.Contains(line, "]:")
}

// looksLikeAnnouncement rejects release news and sponsorship copy that often
// precede a README's actual project description.
func looksLikeAnnouncement(value string) bool {
	lower := strings.ToLower(value)
	for _, marker := range []string{
		"we're excited", "we are excited", "excited to announce",
		"announce the release", "release announcement",
		"t-shirt", "t-shirts", "merch", "sponsor", "show your love",
		"follow us on", "star us", "give us a star",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// firstSentence returns the first sentence of a paragraph. A one-sentence
// purpose avoids a README paragraph that ends in a dangling lead-in ("It is:").
func firstSentence(value string) string {
	runes := []rune(strings.TrimSpace(value))
	for i := range runes {
		switch runes[i] {
		case '.', '!', '?':
			if i+1 >= len(runes) {
				return strings.TrimSpace(string(runes[:i+1]))
			}
			if !unicode.IsSpace(runes[i+1]) {
				continue
			}
			next := i + 1
			for next < len(runes) && unicode.IsSpace(runes[next]) {
				next++
			}
			if next >= len(runes) {
				return strings.TrimSpace(string(runes[:i+1]))
			}
			if isAbbreviation(string(runes[:i+1])) {
				continue
			}
			if unicode.IsUpper(runes[next]) || unicode.IsDigit(runes[next]) ||
				runes[next] == '"' || runes[next] == '“' {
				return strings.TrimSpace(string(runes[:i+1]))
			}
		}
	}
	return strings.TrimSpace(value)
}

// isAbbreviation reports a trailing abbreviation that does not end a sentence.
func isAbbreviation(head string) bool {
	fields := strings.Fields(strings.ToLower(head))
	if len(fields) == 0 {
		return false
	}
	switch strings.TrimRight(fields[len(fields)-1], ".") {
	case "e.g", "i.e", "vs", "etc", "mr", "mrs", "ms", "dr", "st", "fig", "no":
		return true
	}
	return false
}

// cleanPurpose strips inline markdown noise and collapses whitespace.
func cleanPurpose(value string) string {
	value = strings.TrimSpace(strings.TrimLeft(value, ">"))
	value = markdownImage.ReplaceAllString(value, "")
	value = markdownLink.ReplaceAllString(value, "$1")
	value = markdownHTMLTag.ReplaceAllString(value, "")
	value = strings.TrimSpace(value)
	for _, marker := range []string{"- ", "* ", "+ "} {
		if strings.HasPrefix(value, marker) {
			value = strings.TrimSpace(strings.TrimPrefix(value, marker))
			break
		}
	}
	value = strings.NewReplacer("**", "", "__", "", "`", "", "*", "").Replace(value)
	return strings.Join(strings.Fields(value), " ")
}

// looksLikePurpose rejects fragments that are not a project description.
func looksLikePurpose(value string) bool {
	if value == "" {
		return false
	}
	if strings.Count(value, " ") < 1 {
		return false
	}
	lower := strings.ToLower(value)
	for _, noise := range []string{"table of contents", "license", "copyright", "badge"} {
		if lower == noise {
			return false
		}
	}
	for _, prefix := range []string{"status:", "note:", "warning:", "contents", "changelog", "release notes"} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	return len([]rune(value)) >= 12
}

// cleanPurposeValue normalizes a manifest description like a README line.
func cleanPurposeValue(value string) string {
	cleaned := firstSentence(cleanPurpose(value))
	if !looksLikePurpose(cleaned) {
		return ""
	}
	return truncateRunes(cleaned, maxCardPurposeRunes)
}

// parseGoMod returns the module path and Go directive from a bounded go.mod.
func parseGoMod(data string) (module, version string) {
	for _, raw := range strings.Split(data, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "module":
			if module == "" {
				module = strings.Trim(fields[1], `"`)
			}
		case "go":
			if version == "" {
				version = fields[1]
			}
		}
	}
	return module, version
}

// moduleBase returns the project name implied by a module path, skipping a
// Go major-version suffix such as "/v2".
func moduleBase(module string) string {
	module = strings.Trim(strings.TrimSpace(module), "/")
	if module == "" {
		return ""
	}
	parts := strings.Split(module, "/")
	base := parts[len(parts)-1]
	if len(parts) > 1 && isModuleVersionSegment(base) {
		base = parts[len(parts)-2]
	}
	return base
}

// isModuleVersionSegment reports whether a module path segment is a Go major
// version suffix (v2, v3, ...).
func isModuleVersionSegment(segment string) bool {
	if len(segment) < 2 || segment[0] != 'v' {
		return false
	}
	for _, r := range segment[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// pyprojectField reads a name/description from [project] or [tool.poetry].
func pyprojectField(data, key string) string {
	if value := parseTOMLField([]byte(data), []string{"project"}, key); value != "" {
		return value
	}
	return parseTOMLField([]byte(data), []string{"tool.poetry"}, key)
}

// parseTOMLField returns a quoted string field from one of the named TOML
// tables. It is a bounded line scan, not a general TOML parser.
func parseTOMLField(data []byte, sections []string, key string) string {
	allowed := map[string]bool{}
	for _, section := range sections {
		allowed[strings.ToLower(section)] = true
	}
	current := ""
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if close := strings.Index(line, "]"); close > 0 {
				current = strings.ToLower(strings.TrimSpace(line[1:close]))
			}
			continue
		}
		if !allowed[current] {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 || strings.TrimSpace(line[:eq]) != key {
			continue
		}
		value := strings.TrimSpace(line[eq+1:])
		// A quoted value may contain "#", so only strip an inline comment
		// outside the quote. An unquoted value ends at the comment.
		if len(value) > 0 && (value[0] == '"' || value[0] == '\'') {
			quote := value[0]
			if end := strings.IndexByte(value[1:], quote); end >= 0 {
				value = value[1 : 1+end]
			} else {
				value = strings.Trim(value, string(quote))
			}
		} else if index := strings.Index(value, "#"); index >= 0 {
			value = strings.TrimSpace(value[:index])
		}
		if value != "" {
			return value
		}
	}
	return ""
}

// readBoundedText reads a small manifest head, returning "" when missing.
func readBoundedText(path string, limit int64) string {
	data, ok := readBounded(path, limit)
	if !ok {
		return ""
	}
	return string(data)
}

// readBounded reads at most limit bytes from path.
func readBounded(path string, limit int64) ([]byte, bool) {
	file, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, limit))
	if err != nil {
		return nil, false
	}
	return data, true
}

// cleanRel normalizes a project-relative path and rejects escapes and
// absolute paths so a manifest cannot point the Card outside the root.
func cleanRel(rel string) string {
	rel = strings.TrimSpace(filepath.ToSlash(rel))
	if rel == "" || filepath.IsAbs(rel) || strings.HasPrefix(rel, "..") {
		return ""
	}
	cleaned := filepath.ToSlash(filepath.Clean(rel))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return cleaned
}

// truncateRunes bounds a value by runes, marking a real truncation rather
// than silently returning a prefix.
func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if limit <= 0 || len(runes) <= limit {
		return value
	}
	return string(runes[:limit-1]) + "…"
}
