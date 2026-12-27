// Command card benchmarks the bounded Project Card across repository sizes.
//
// It measures the deterministic generation cost, the rendered prompt cost, and
// the direct-read orientation cost a model would otherwise pay to obtain the
// same facts (root listing, README head, and root manifest reads). It is
// offline and makes no provider calls; every synthetic repository is created
// in a temporary directory and removed on exit.
//
// Usage:
//
//	go run ./bench/card
//	go run ./bench/card -repo /path/to/a/real/repo -out docs/benchmarks/results/project-card.json
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/project"
	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/tokens"
)

// Baseline read bounds mirror the card generator's own bounds so the direct
// read comparison measures the same information, not a larger fetch.
const (
	baselineReadmeBytes   = 8 * 1024
	baselineManifestBytes = 64 * 1024
)

// benchManifestFiles are the root manifests a model would read for orientation.
var benchManifestFiles = []string{
	"go.mod", "go.work",
	"package.json", "tsconfig.json",
	"Cargo.toml", "pyproject.toml", "requirements.txt",
	"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle",
	"Gemfile", "CMakeLists.txt", "Directory.Build.props",
	"Makefile", "Dockerfile", "docker-compose.yml", "compose.yml",
}

// Measurement is one repository's benchmark row.
type Measurement struct {
	Kind  string `json:"kind"`
	Repo  string `json:"repo"`
	Notes string `json:"notes,omitempty"`

	GenerateMS  float64 `json:"generate_ms"`
	CacheHitMS  float64 `json:"cache_hit_ms,omitempty"`
	CacheActive bool    `json:"cache_active"`

	CardJSONBytes    int `json:"card_json_bytes"`
	CardPromptBytes  int `json:"card_prompt_bytes"`
	CardPromptTokens int `json:"card_prompt_tokens"`
	Signals          int `json:"signals"`
	Areas            int `json:"areas"`
	EntryPoints      int `json:"entry_points"`
	Languages        int `json:"languages"`
	ProvenanceFields int `json:"provenance_fields"`

	BaselineListingBytes int `json:"baseline_listing_bytes"`
	BaselineFilesRead    int `json:"baseline_files_read"`
	BaselineBytes        int `json:"baseline_bytes"`
	BaselineTokens       int `json:"baseline_tokens"`
	TokenSavings         int `json:"token_savings"`
}

// Report is the full benchmark output.
type Report struct {
	SchemaVersion int           `json:"schema_version"`
	Measurement   string        `json:"measurement"`
	GeneratedAt   string        `json:"generated_at"`
	Note          string        `json:"note"`
	Results       []Measurement `json:"results"`
}

func main() {
	var (
		repoFlag = flag.String("repo", "", "additional real repository path (comma-separated for several)")
		outPath  = flag.String("out", "", "optional JSON output path")
	)
	flag.Parse()

	cwd, err := os.Getwd()
	if err != nil {
		fail(fmt.Sprintf("getwd: %v", err))
	}
	moduleRoot := findModuleRoot(cwd)
	if moduleRoot == "" {
		fail(fmt.Sprintf("run from inside the ohgo module (no go.mod found above %s)", cwd))
	}

	synthetic, cleanup, err := buildSyntheticRepos()
	if err != nil {
		fail(fmt.Sprintf("synthetic fixtures: %v", err))
	}
	defer cleanup()

	var results []Measurement
	results = append(results,
		measure("small", synthetic.small, "synthetic: go.mod + README + cmd/app"),
		measure("medium", moduleRoot, "this repository"),
		measure("monorepo", synthetic.monorepo, "synthetic: 8 top-level areas + node_modules"),
		measure("large", synthetic.large, "synthetic: 40 dirs, 4000 files, deep and vendored trees"),
	)
	for _, raw := range strings.Split(*repoFlag, ",") {
		path := strings.TrimSpace(raw)
		if path == "" {
			continue
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			fail(fmt.Sprintf("resolve %q: %v", path, err))
		}
		if info, err := os.Stat(abs); err != nil || !info.IsDir() {
			fail(fmt.Sprintf("repo %q is not a directory", path))
		}
		results = append(results, measure("real", abs, filepath.Base(abs)))
	}

	printTable(results)
	if *outPath != "" {
		report := Report{
			SchemaVersion: 1,
			Measurement:   "measured",
			GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
			Note:          "Offline deterministic measurement: generation/prompt cost plus the bounded direct-read baseline a model would pay to obtain the same orientation. No provider or model call is made.",
			Results:       results,
		}
		if err := writeJSON(*outPath, report); err != nil {
			fail(fmt.Sprintf("write %s: %v", *outPath, err))
		}
		fmt.Printf("wrote %s\n", *outPath)
	}
}

// syntheticRepos holds the temp repositories used by the benchmark.
type syntheticRepos struct {
	small    string
	monorepo string
	large    string
}

// buildSyntheticRepos creates the small, monorepo, and large fixtures in one
// temporary directory. Creation time is not measured.
func buildSyntheticRepos() (syntheticRepos, func(), error) {
	parent, err := os.MkdirTemp("", "ohgo-card-bench-*")
	if err != nil {
		return syntheticRepos{}, func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(parent) }

	// small: a tiny single-package Go project.
	small := filepath.Join(parent, "small")
	if err := writeFiles(small, map[string]string{
		"go.mod":             "module example/widget\n\ngo 1.24\n",
		"README.md":          "# Widget\n\nA small CLI that formats widgets.\n",
		"cmd/widget/main.go": "package main\n\nfunc main() {}\n",
		"Makefile":           "build:\n\ttrue\ntest:\n\ttrue\n",
	}); err != nil {
		cleanup()
		return syntheticRepos{}, func() {}, err
	}

	// monorepo: many top-level areas and a dependency tree.
	monorepo := filepath.Join(parent, "monorepo")
	files := map[string]string{
		"package.json": `{
  "name": "monorepo",
  "description": "A workspace with web apps, services, and shared packages",
  "scripts": {"build": "turbo build", "test": "turbo test"},
  "workspaces": ["packages/*", "apps/*", "services/*"]
}`,
		"README.md":     "# Monorepo\n\nA multi-package workspace with web apps and services.\n",
		"tsconfig.json": "{}",
	}
	for _, area := range []string{"apps", "packages", "services", "web", "infra", "docs", "tools", "scripts"} {
		files[area+"/README.md"] = "# " + area + "\n"
	}
	for index := range 40 {
		files[fmt.Sprintf("node_modules/pkg%02d/index.js", index)] = "export {}\n"
		files[fmt.Sprintf("packages/shared%02d/index.ts", index)] = "export {}\n"
	}
	if err := writeFiles(monorepo, files); err != nil {
		cleanup()
		return syntheticRepos{}, func() {}, err
	}

	// large: thousands of files at the allowed depth plus deep and vendored
	// trees that the bounded probe must not let dominate the Card.
	large := filepath.Join(parent, "large")
	largeReadme := "# Large\n\nA large multi-package repository used to measure bounded orientation cost across thousands of files.\n\n" +
		strings.Repeat("Installation and usage details for this repository.\n", 200)
	largeFiles := map[string]string{
		"go.mod":            "module example/large\n\ngo 1.24\n",
		"README.md":         largeReadme,
		"cmd/large/main.go": "package main\n\nfunc main() {}\n",
		"Makefile":          "build:\n\ttrue\ntest:\n\ttrue\n",
	}
	for dir := range 40 {
		for file := range 50 {
			largeFiles[fmt.Sprintf("pkg%02d/file%02d.go", dir, file)] = "package pkg\n"
		}
	}
	for index := range 800 {
		largeFiles[fmt.Sprintf("vendor/lib%02d/code.go", index)] = "package lib\n"
	}
	for index := range 800 {
		largeFiles[fmt.Sprintf("node_modules/mod%02d/index.js", index)] = "export {}\n"
	}
	for index := range 100 {
		largeFiles[fmt.Sprintf("cmd/large/deep/a/b/c/d/file%03d.go", index)] = "package deep\n"
	}
	if err := writeFiles(large, largeFiles); err != nil {
		cleanup()
		return syntheticRepos{}, func() {}, err
	}
	return syntheticRepos{small: small, monorepo: monorepo, large: large}, cleanup, nil
}

// measure runs one repository's measurements.
func measure(kind, root, notes string) Measurement {
	result := Measurement{Kind: kind, Repo: filepath.Base(root), Notes: notes}

	start := time.Now()
	card := project.GenerateCard(root)
	result.GenerateMS = elapsedMilliseconds(time.Since(start))
	cardJSON, _ := json.Marshal(card)
	result.CardJSONBytes = len(cardJSON)
	result.Signals = len(card.Signals)
	result.Areas = len(card.Areas)
	result.EntryPoints = len(card.EntryPoints)
	result.Languages = len(card.Languages)
	result.ProvenanceFields = len(card.Provenance)

	rendered := prompt.ProjectCardContext(card)
	result.CardPromptBytes = len(rendered)
	result.CardPromptTokens = tokens.Count(rendered, tokens.ModeEstimate)

	// Cache hit: only measurable when the project runtime directory exists.
	if info, err := os.Stat(filepath.Join(root, project.DirName)); err == nil && info.IsDir() {
		result.CacheActive = true
		_ = project.LoadCard(root)
		start = time.Now()
		_ = project.LoadCard(root)
		result.CacheHitMS = elapsedMilliseconds(time.Since(start))
	}

	base := baselineOrientation(root)
	result.BaselineListingBytes = base.listingBytes
	result.BaselineFilesRead = base.filesRead
	result.BaselineBytes = base.bytes
	result.BaselineTokens = base.tokens
	result.TokenSavings = base.tokens - result.CardPromptTokens
	return result
}

// baselineResult is the direct-read orientation cost for one root.
type baselineResult struct {
	listingBytes int
	filesRead    int
	bytes        int
	tokens       int
}

// baselineOrientation measures the bytes and estimated tokens a model would
// receive from the minimal direct reads needed to derive the same orientation:
// a root listing, the README head, root manifest contents, and the cmd
// listing when present.
func baselineOrientation(root string) baselineResult {
	var result baselineResult
	var collected strings.Builder

	if entries, err := os.ReadDir(root); err == nil {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() {
				name += "/"
			}
			names = append(names, name)
		}
		listing := strings.Join(names, "\n")
		result.listingBytes = len(listing)
		collected.WriteString(listing)
		collected.WriteString("\n")
	}

	addFile := func(rel string, limit int64) {
		data, ok := readUpTo(filepath.Join(root, filepath.FromSlash(rel)), limit)
		if !ok {
			return
		}
		result.filesRead++
		result.bytes += len(data)
		collected.Write(data)
		collected.WriteString("\n")
	}
	for _, name := range []string{"README.md", "README", "README.rst", "README.txt"} {
		if _, ok := readUpTo(filepath.Join(root, name), baselineReadmeBytes); ok {
			addFile(name, baselineReadmeBytes)
			break
		}
	}
	for _, name := range benchManifestFiles {
		addFile(name, baselineManifestBytes)
	}
	if entries, err := os.ReadDir(filepath.Join(root, "cmd")); err == nil {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() {
				name += "/"
			}
			names = append(names, name)
		}
		listing := strings.Join(names, "\n")
		result.bytes += len(listing)
		collected.WriteString(listing)
		collected.WriteString("\n")
	}

	result.bytes += result.listingBytes
	result.tokens = tokens.Count(collected.String(), tokens.ModeEstimate)
	return result
}

// readUpTo reads at most limit bytes. A directory yields false because the
// baseline models file reads; a separate listing accounts for cmd/.
func readUpTo(path string, limit int64) ([]byte, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil, false
	}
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

// writeFiles creates every file in one tree.
func writeFiles(root string, files map[string]string) error {
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// findModuleRoot walks up from dir to the nearest go.mod.
func findModuleRoot(dir string) string {
	current := dir
	for {
		if _, err := os.Stat(filepath.Join(current, "go.mod")); err == nil {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
	}
}

// printTable renders the measured rows.
func printTable(results []Measurement) {
	fmt.Printf("%-8s %10s %10s %9s %9s %9s %10s %9s %8s\n",
		"kind", "gen_ms", "cache_ms", "card_tok", "base_tok", "savings", "card_b", "base_b", "areas")
	for _, r := range results {
		fmt.Printf("%-8s %10.2f %10.2f %9d %9d %9d %10d %9d %8d\n",
			r.Kind, r.GenerateMS, r.CacheHitMS, r.CardPromptTokens,
			r.BaselineTokens, r.TokenSavings, r.CardJSONBytes, r.BaselineBytes, r.Areas)
	}
}

// elapsedMilliseconds reports fractional milliseconds from a duration.
func elapsedMilliseconds(d time.Duration) float64 {
	return float64(d.Microseconds()) / 1000.0
}

// writeJSON writes an indented report, creating parent directories.
func writeJSON(path string, value Report) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// fail prints the error and exits non-zero.
func fail(message string) {
	fmt.Fprintf(os.Stderr, "card benchmark: %s\n", message)
	os.Exit(1)
}
