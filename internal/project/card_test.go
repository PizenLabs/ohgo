package project

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// writeCardFile creates a file under root, making parent directories.
func writeCardFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestGenerateCardObservesProjectOrientation pins the core contract: a Card
// names the project, states its purpose, reports the primary language,
// identifies observed entry points and areas, and carries provenance for each
// field instead of presenting every fact with equal certainty.
func TestGenerateCardObservesProjectOrientation(t *testing.T) {
	root := t.TempDir()
	writeCardFile(t, root, "go.mod", "module github.com/example/widget\n\ngo 1.24\n")
	writeCardFile(t, root, "README.md", `# Widget

[![ci](https://img.shields.io/badge/ci-green.svg)](https://example.test)

A small CLI that formats widgets.
`)
	writeCardFile(t, root, "cmd/widget/main.go", "package main\n\nfunc main() {}\n")
	writeCardFile(t, root, "internal/core/core.go", "package core\n")
	writeCardFile(t, root, "docs/guide.md", "# guide\n")
	writeCardFile(t, root, "Makefile", "build:\n\ttrue\ntest: build\n\ttrue\n")
	writeCardFile(t, root, "Dockerfile", "FROM scratch\n")
	writeCardFile(t, root, ".github/workflows/ci.yml", "name: ci\n")

	card := GenerateCard(root)

	if card.Name != "widget" {
		t.Errorf("Name = %q, want widget (from go.mod module path)", card.Name)
	}
	if got := card.Provenance["name"]; got != "metadata:go.mod" {
		t.Errorf("name provenance = %q, want metadata:go.mod", got)
	}
	if card.Purpose != "A small CLI that formats widgets." {
		t.Errorf("Purpose = %q, want the README excerpt", card.Purpose)
	}
	if got := card.Provenance["purpose"]; got != "observed:README.md" {
		t.Errorf("purpose provenance = %q, want observed:README.md", got)
	}
	if len(card.Languages) == 0 || card.Languages[0] != "Go" {
		t.Errorf("Languages = %v, want Go first", card.Languages)
	}
	if !slices.Contains(card.Signals, "go.mod") || !slices.Contains(card.Signals, "Makefile") {
		t.Errorf("Signals = %v, want observed go.mod and Makefile", card.Signals)
	}
	if !slices.Contains(card.Signals, "Dockerfile") || !slices.Contains(card.Signals, "GitHub Actions") {
		t.Errorf("Signals = %v, want Dockerfile and GitHub Actions", card.Signals)
	}
	if !slices.Contains(card.Signals, "module github.com/example/widget") {
		t.Errorf("Signals = %v, want the observed module path", card.Signals)
	}
	if !slices.Contains(card.EntryPoints, "cmd/widget/main.go") {
		t.Errorf("EntryPoints = %v, want cmd/widget/main.go", card.EntryPoints)
	}
	for _, want := range []string{"cmd", "docs", "internal"} {
		if !slices.Contains(card.Areas, want) {
			t.Errorf("Areas = %v, want %q", card.Areas, want)
		}
	}
	for _, generated := range []string{".ohgo", ".github", ".git"} {
		if slices.Contains(card.Areas, generated) {
			t.Errorf("Areas = %v, must not name %q", card.Areas, generated)
		}
	}
	if len(card.Build) != 1 || card.Build[0] != "Makefile targets: build, test" {
		t.Errorf("Build = %v, want observed Makefile targets", card.Build)
	}
	if got := card.Provenance["build"]; got != "observed:Makefile" {
		t.Errorf("build provenance = %q, want observed:Makefile", got)
	}
}

// TestCardPrefersProjectIdentityOverManifests pins the source precedence:
// explicit project metadata outranks a manifest name, and its provenance
// names the metadata file rather than presenting it as source observation.
func TestCardPrefersProjectIdentityOverManifests(t *testing.T) {
	root := t.TempDir()
	if _, err := EnsureWith(root, Metadata{Name: "Display Name", Worker: "tester"}); err != nil {
		t.Fatal(err)
	}
	writeCardFile(t, root, "package.json", `{"name":"manifest-name"}`)

	card := GenerateCard(root)
	if card.Name != "Display Name" {
		t.Errorf("Name = %q, want the project.yml name", card.Name)
	}
	if got := card.Provenance["name"]; got != "metadata:.ohgo/project.yml" {
		t.Errorf("name provenance = %q, want metadata:.ohgo/project.yml", got)
	}
}

// TestCardReadsPackageJSONMetadata pins the manifest-derived fields: a project
// with no README still gets a name, purpose, declared entry points, framework
// signals, and build script names — each classified as metadata.
func TestCardReadsPackageJSONMetadata(t *testing.T) {
	root := t.TempDir()
	writeCardFile(t, root, "package.json", `{
  "name": "widget-ui",
  "description": "Widgets for C# teams",
  "main": "src/index.js",
  "bin": {"widget": "bin/widget.js"},
  "scripts": {"test": "vitest", "build": "vite build", "dev": "vite"},
  "dependencies": {"react": "19.0.0", "left-pad": "1.0.0"},
  "devDependencies": {"vite": "6.0.0", "typescript": "5.0.0"}
}`)
	writeCardFile(t, root, "src/index.js", "export {}\n")
	writeCardFile(t, root, "bin/widget.js", "#!/usr/bin/env node\n")

	card := GenerateCard(root)
	if card.Name != "widget-ui" {
		t.Errorf("Name = %q, want widget-ui", card.Name)
	}
	if card.Purpose != "Widgets for C# teams" {
		t.Errorf("Purpose = %q, want the package.json description verbatim", card.Purpose)
	}
	if got := card.Provenance["purpose"]; got != "metadata:package.json" {
		t.Errorf("purpose provenance = %q, want metadata:package.json", got)
	}
	if len(card.Languages) != 1 || card.Languages[0] != "JavaScript" {
		t.Errorf("Languages = %v, want JavaScript only (no tsconfig or .ts files)", card.Languages)
	}
	for _, want := range []string{"React", "Vite", "TypeScript"} {
		if !slices.Contains(card.Signals, want) {
			t.Errorf("Signals = %v, want framework %q", card.Signals, want)
		}
	}
	if slices.Contains(card.Signals, "left-pad") {
		t.Errorf("Signals = %v, must not list unknown dependencies", card.Signals)
	}
	if !slices.Equal(card.EntryPoints, []string{"src/index.js", "bin/widget.js"}) {
		t.Errorf("EntryPoints = %v, want manifest-declared existing files", card.EntryPoints)
	}
	if len(card.Build) != 1 || card.Build[0] != "package.json scripts: build, dev, test" {
		t.Errorf("Build = %v, want sorted script names", card.Build)
	}
}

// TestCardReadsCargoAndPyproject pins the non-Go/non-JS manifest paths and the
// quoted '#' handling: a "C#" description is not truncated as a TOML comment.
func TestCardReadsCargoAndPyproject(t *testing.T) {
	cargoRoot := t.TempDir()
	writeCardFile(t, cargoRoot, "Cargo.toml", "[package]\nname = \"widget-rs\"\ndescription = \"A widget tool for C# teams\"\n")
	cargo := GenerateCard(cargoRoot)
	if cargo.Name != "widget-rs" {
		t.Errorf("Cargo Name = %q, want widget-rs", cargo.Name)
	}
	if cargo.Purpose != "A widget tool for C# teams" {
		t.Errorf("Cargo Purpose = %q, want the quoted description intact", cargo.Purpose)
	}

	pyRoot := t.TempDir()
	writeCardFile(t, pyRoot, "pyproject.toml", "[project]\nname = \"widget-py\"\ndescription = \"A Python widget service\"\n")
	py := GenerateCard(pyRoot)
	if py.Name != "widget-py" {
		t.Errorf("pyproject Name = %q, want widget-py", py.Name)
	}
	if py.Purpose != "A Python widget service" {
		t.Errorf("pyproject Purpose = %q, want the description", py.Purpose)
	}
}

// TestCardDegradesOnMinimalAndMalformedRepositories pins fail-soft behavior:
// an empty directory yields only an inferred name, malformed metadata is
// ignored rather than fatal, and no field is fabricated from absence.
func TestCardDegradesOnMinimalAndMalformedRepositories(t *testing.T) {
	empty := t.TempDir()
	card := GenerateCard(empty)
	if card.Name == "" {
		t.Errorf("empty project produced no name at all")
	}
	if got := card.Provenance["name"]; got != "inferred:directory name" {
		t.Errorf("empty project name provenance = %q, want inferred:directory name", got)
	}
	if card.Purpose != "" || len(card.Languages) != 0 || len(card.EntryPoints) != 0 || len(card.Build) != 0 {
		t.Errorf("empty project fabricated fields: %+v", card)
	}

	malformed := t.TempDir()
	writeCardFile(t, malformed, "package.json", "{not json")
	writeCardFile(t, malformed, "go.mod", "module \n")
	if err := os.MkdirAll(filepath.Join(malformed, DirName), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCardFile(t, malformed, filepath.Join(DirName, FileName), "id: [unterminated\n")
	broken := GenerateCard(malformed)
	if broken.Purpose != "" {
		t.Errorf("malformed package.json produced a purpose: %q", broken.Purpose)
	}
	if !slices.Contains(broken.Signals, "package.json") {
		t.Errorf("malformed package.json should still be an observed marker: %v", broken.Signals)
	}
}

// TestGenerateCardRecordsUnreadableRoot pins the difference between "empty
// project" and "could not inspect": a root that cannot be listed reports the
// restriction so absence is not read as an empty repository.
func TestGenerateCardRecordsUnreadableRoot(t *testing.T) {
	root := t.TempDir()
	writeCardFile(t, root, "go.mod", "module example\n")
	if err := os.Chmod(root, 0o111); err != nil {
		t.Skipf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
	if _, err := os.ReadDir(root); err == nil {
		t.Skip("the root is still listable; the permission bit was not enforced")
	}

	card := GenerateCard(root)
	if card.RootError == "" {
		t.Fatal("unreadable root produced no RootError")
	}
	if !slices.Contains(card.Signals, "go.mod") {
		t.Errorf("statable marker dropped for an unreadable root: %v", card.Signals)
	}
}

// TestLoadCardDoesNotCreateProjectDir pins the startup-gate invariant: a Card
// cache must never be the side effect that creates .ohgo in an uninitialized
// directory.
func TestLoadCardDoesNotCreateProjectDir(t *testing.T) {
	root := t.TempDir()
	writeCardFile(t, root, "go.mod", "module example\n")

	card := LoadCard(root)
	if card.Name != "example" {
		t.Fatalf("LoadCard Name = %q, want example", card.Name)
	}
	if _, err := os.Stat(filepath.Join(root, DirName)); !os.IsNotExist(err) {
		t.Fatalf(".ohgo was created by LoadCard (err=%v)", err)
	}
}

// TestLoadCardCacheHitVersionAndMalformedRecovery pins the cache lifecycle: a
// matching fingerprint/version is reused, a wrong version or malformed file is
// regenerated, and a real metadata edit invalidates the stale Card.
func TestLoadCardCacheHitVersionAndMalformedRecovery(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, DirName), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCardFile(t, root, "go.mod", "module example\n")
	writeCardFile(t, root, "README.md", "# Example\n\nA first purpose sentence.\n")

	first := LoadCard(root)
	if first.Purpose != "A first purpose sentence." {
		t.Fatalf("first Purpose = %q", first.Purpose)
	}
	cachePath := cardCachePath(root)
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("cache was not written: %v", err)
	}

	// Prove the hit path is real: a cached Card with a sentinel name and the
	// current fingerprint must be returned instead of regenerated.
	sentinel := first
	sentinel.Name = "FROM_CACHE"
	data, err := json.Marshal(sentinel)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadCard(root); got.Name != "FROM_CACHE" {
		t.Fatalf("matching cache was not reused: Name = %q", got.Name)
	}

	// A schema version change must regenerate rather than trust old shape.
	wrongVersion := sentinel
	wrongVersion.Version = CardVersion + 1
	data, _ = json.Marshal(wrongVersion)
	if err := os.WriteFile(cachePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadCard(root); got.Name != "example" {
		t.Fatalf("wrong cache version was trusted: Name = %q", got.Name)
	}

	// Malformed cache recovers.
	if err := os.WriteFile(cachePath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadCard(root); got.Name != "example" {
		t.Fatalf("malformed cache blocked LoadCard: Name = %q", got.Name)
	}

	// A real README edit invalidates the cached purpose.
	writeCardFile(t, root, "README.md", "# Example\n\nA completely different purpose sentence.\n")
	if got := LoadCard(root); got.Purpose != "A completely different purpose sentence." {
		t.Fatalf("stale cache survived a README edit: Purpose = %q", got.Purpose)
	}

	// A new top-level directory invalidates through the root layout.
	writeCardFile(t, root, "newarea/file.txt", "x")
	if got := LoadCard(root); !slices.Contains(got.Areas, "newarea") {
		t.Fatalf("stale cache survived a new top-level area: Areas = %v", got.Areas)
	}
}

// TestLoadCardInvalidatesWhenDeclaredEntryDisappears pins the dynamic
// entry-point fingerprint: package.json is unchanged and the root layout is
// unchanged, but the manifest-declared file disappearing must invalidate the
// cached entry point.
func TestLoadCardInvalidatesWhenDeclaredEntryDisappears(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, DirName), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCardFile(t, root, "package.json", `{"name":"widget","main":"src/entry.js"}`)
	writeCardFile(t, root, "src/entry.js", "export {}\n")

	first := LoadCard(root)
	if !slices.Contains(first.EntryPoints, "src/entry.js") {
		t.Fatalf("EntryPoints = %v, want src/entry.js", first.EntryPoints)
	}
	if err := os.Remove(filepath.Join(root, "src", "entry.js")); err != nil {
		t.Fatal(err)
	}
	second := LoadCard(root)
	if slices.Contains(second.EntryPoints, "src/entry.js") {
		t.Fatalf("stale entry point survived deletion: %v", second.EntryPoints)
	}
}

// TestLoadCardInvalidatesOnManifestlessLanguageChange pins the walked-tree
// signature: with no root manifest and an unchanged root layout, adding a
// source file under a nested directory must refresh the detected languages.
func TestLoadCardInvalidatesOnManifestlessLanguageChange(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, DirName), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCardFile(t, root, "src/app.py", "print('hi')\n")

	first := LoadCard(root)
	if !slices.Contains(first.Languages, "Python") || slices.Contains(first.Languages, "Go") {
		t.Fatalf("first Languages = %v, want Python only", first.Languages)
	}
	writeCardFile(t, root, "src/tool.go", "package tool\n")
	second := LoadCard(root)
	if !slices.Contains(second.Languages, "Go") {
		t.Fatalf("stale cached languages after adding a Go source: %v", second.Languages)
	}
}

// TestCardSkipsGeneratedTreesAndBoundsLists pins the large-repository cost
// bound: generated/vendor directories never contribute areas or languages,
// list fields stay capped, and a long README is truncated rather than loaded
// wholesale.
func TestCardSkipsGeneratedTreesAndBoundsLists(t *testing.T) {
	root := t.TempDir()
	for index := range 24 {
		writeCardFile(t, root, "area"+string(rune('a'+index))+"/file.txt", "x")
	}
	writeCardFile(t, root, "vendor/lib.go", "package lib\n")
	writeCardFile(t, root, "node_modules/pkg/index.js", "export {}\n")
	writeCardFile(t, root, "dist/bundle.js", "x\n")
	writeCardFile(t, root, ".hidden/secret.go", "package secret\n")
	long := strings.Repeat("word ", 120)
	writeCardFile(t, root, "README.md", long+"\n\nA web toolkit.\n")

	card := GenerateCard(root)
	if len(card.Areas) > maxCardAreas {
		t.Errorf("Areas = %d entries, want <= %d", len(card.Areas), maxCardAreas)
	}
	for _, generated := range []string{"vendor", "node_modules", "dist", ".hidden"} {
		if slices.Contains(card.Areas, generated) {
			t.Errorf("Areas = %v, must skip generated directory %q", card.Areas, generated)
		}
	}
	if len(card.Languages) != 0 {
		t.Errorf("Languages = %v, want none from generated-only source", card.Languages)
	}
	if len(card.EntryPoints) > maxCardEntryPoints {
		t.Errorf("EntryPoints = %d entries, want <= %d", len(card.EntryPoints), maxCardEntryPoints)
	}
	if !strings.HasSuffix(card.Purpose, "…") {
		t.Errorf("Purpose was not truncated: %q", card.Purpose)
	}
	if len([]rune(card.Purpose)) > maxCardPurposeRunes {
		t.Errorf("Purpose length = %d runes, want <= %d", len([]rune(card.Purpose)), maxCardPurposeRunes)
	}
}

// TestCardRejectsEscapingEntryPoints pins containment: a manifest cannot make
// the Card name a file outside the project root.
func TestCardRejectsEscapingEntryPoints(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeCardFile(t, parent, "outside.js", "export {}\n")
	writeCardFile(t, root, "package.json", `{"name":"widget","main":"../outside.js"}`)

	card := GenerateCard(root)
	if len(card.EntryPoints) != 0 {
		t.Fatalf("EntryPoints = %v, want an escaping manifest path rejected", card.EntryPoints)
	}
}

// TestProbeDetectsPythonWithoutManifest pins the shared probe's source
// detection for a language that has no root marker.
func TestProbeDetectsPythonWithoutManifest(t *testing.T) {
	root := t.TempDir()
	writeCardFile(t, root, "scripts/tool.py", "print('hi')\n")

	card := GenerateCard(root)
	if len(card.Languages) == 0 || card.Languages[0] != "Python" {
		t.Fatalf("Languages = %v, want Python from the .py source", card.Languages)
	}
}

// TestGenerateCardIsDeterministic pins stable JSON: the same tree must produce
// byte-identical Cards so a cached Card and a regenerated one cannot churn the
// prompt prefix.
func TestGenerateCardIsDeterministic(t *testing.T) {
	root := t.TempDir()
	writeCardFile(t, root, "go.mod", "module example\n")
	writeCardFile(t, root, "README.md", "# Example\n\nA deterministic project.\n")
	writeCardFile(t, root, "cmd/app/main.go", "package main\n")
	writeCardFile(t, root, "Makefile", "build:\n\ttrue\n")

	first := GenerateCard(root)
	second := GenerateCard(root)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("GenerateCard is not deterministic:\nfirst=%+v\nsecond=%+v", first, second)
	}
	firstJSON, _ := json.Marshal(first)
	secondJSON, _ := json.Marshal(second)
	if string(firstJSON) != string(secondJSON) {
		t.Fatalf("JSON differs across identical runs:\n%s\n%s", firstJSON, secondJSON)
	}
}

// TestGenerateCardOnWorkspaceRepository runs the bounded generator against
// this real repository, so a regression that only appears on a real
// multi-package layout is caught rather than only synthetic fixtures.
func TestGenerateCardOnWorkspaceRepository(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Skip("not running inside the ohgo module")
	}

	card := GenerateCard(root)
	if card.Name != "ohgo" {
		t.Errorf("Name = %q, want ohgo", card.Name)
	}
	if card.Purpose == "" {
		t.Error("real repository produced no purpose from its README")
	}
	if strings.HasPrefix(strings.ToLower(card.Purpose), "status:") {
		t.Errorf("purpose picked the README status note: %q", card.Purpose)
	}
	if !slices.Contains(card.Languages, "Go") {
		t.Errorf("Languages = %v, want Go", card.Languages)
	}
	for _, area := range []string{"cmd", "internal"} {
		if !slices.Contains(card.Areas, area) {
			t.Errorf("Areas = %v, want %q", card.Areas, area)
		}
	}
	if !slices.Contains(card.EntryPoints, "cmd/ohgo/main.go") {
		t.Errorf("EntryPoints = %v, want cmd/ohgo/main.go", card.EntryPoints)
	}
	if !slices.Contains(card.Signals, "go.mod") {
		t.Errorf("Signals = %v, want go.mod", card.Signals)
	}
}

// TestExtractPurposeSkipsPromoAnnouncementsAndStatus pins the README quality
// contract: promo blocks, release news, and status notes are not a project's
// purpose, while an HTML-wrapped tagline is a valid statement.
func TestExtractPurposeSkipsPromoAnnouncementsAndStatus(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "promo inside html block",
			body: `<div align="center">
  <img src="logo.png" alt="tool">
</div>

<kbd>
  Show your love for tool -- T-shirts, mugs, and stickers now available!
</kbd>

---

tool is a fast command-line file searcher.
`,
			want: "tool is a fast command-line file searcher.",
		},
		{
			name: "release announcement before description",
			body: `# Tool

[![ci](https://img.shields.io/badge/ci-green.svg)](https://example.test)

## Tool 2.0 is now available!

We're excited to announce the release of Tool 2.0! It adds speed and fixes bugs.

---

Tool is a low-latency event processor.
`,
			want: "Tool is a low-latency event processor.",
		},
		{
			name: "html tagline before status note",
			body: `<p align="center">
  <strong>A controlled tool for reproducible builds.</strong><br />
  Builds, signs, and verifies artifacts.
</p>

> **Status:** pre-1.0 and under active development.
`,
			want: "A controlled tool for reproducible builds.",
		},
		{
			name: "wrapped sentence keeps the first sentence only",
			body: `# Tokio-like

A runtime for writing reliable, asynchronous applications with
the language. It is:

* Fast
`,
			want: "A runtime for writing reliable, asynchronous applications with the language.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractPurpose([]byte(tc.body)); got != tc.want {
				t.Errorf("extractPurpose() = %q, want %q", got, tc.want)
			}
		})
	}
}
