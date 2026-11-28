package ast

import (
	"path"
	"strings"
	"time"
)

// Freshness is the runtime state of one published structural snapshot.
//
// It is index state, not a task lifecycle. A query must never present a stale
// or invalid snapshot as current: the index refreshes before answering and
// returns the refresh error rather than coordinates from a tree that no longer
// matches the source.
type Freshness string

// Snapshot freshness values.
const (
	// FreshnessCurrent means the last successful snapshot matches the tree.
	FreshnessCurrent Freshness = "CURRENT"
	// FreshnessUpdating means a refresh is in progress.
	FreshnessUpdating Freshness = "UPDATING"
	// FreshnessStale means the tree changed but the snapshot has not caught up.
	FreshnessStale Freshness = "STALE"
	// FreshnessInvalid means there is no usable snapshot; queries must error.
	FreshnessInvalid Freshness = "INVALID"
)

// NodeKind is the canonical structural node vocabulary.
//
// It is a query projection vocabulary, not a second stored graph. Every value
// is derived from the same file records the coordinate queries already use.
type NodeKind string

// Canonical node kinds.
const (
	NodeProject     NodeKind = "project"
	NodeDirectory   NodeKind = "directory"
	NodeFile        NodeKind = "file"
	NodeModule      NodeKind = "module"
	NodePackage     NodeKind = "package"
	NodeNamespace   NodeKind = "namespace"
	NodeSymbol      NodeKind = "symbol"
	NodeClass       NodeKind = "class"
	NodeStruct      NodeKind = "struct"
	NodeInterface   NodeKind = "interface"
	NodeTrait       NodeKind = "trait"
	NodeEnum        NodeKind = "enum"
	NodeFunction    NodeKind = "function"
	NodeMethod      NodeKind = "method"
	NodeField       NodeKind = "field"
	NodeProperty    NodeKind = "property"
	NodeConstant    NodeKind = "constant"
	NodeVariable    NodeKind = "variable"
	NodeTypeAlias   NodeKind = "type_alias"
	NodeRecord      NodeKind = "record"
	NodeObject      NodeKind = "object"
	NodeConstructor NodeKind = "constructor"
	NodeTest        NodeKind = "test"
	NodeConfig      NodeKind = "config"
	NodeEntrypoint  NodeKind = "entrypoint"
)

// EdgeKind is the canonical structural edge vocabulary.
type EdgeKind string

// Canonical edge kinds.
const (
	EdgeContains   EdgeKind = "CONTAINS"
	EdgeDefines    EdgeKind = "DEFINES"
	EdgeImports    EdgeKind = "IMPORTS"
	EdgeExports    EdgeKind = "EXPORTS"
	EdgeReferences EdgeKind = "REFERENCES"
	EdgeCalls      EdgeKind = "CALLS"
	EdgeExtends    EdgeKind = "EXTENDS"
	EdgeImplements EdgeKind = "IMPLEMENTS"
	EdgeOverrides  EdgeKind = "OVERRIDES"
	EdgeTests      EdgeKind = "TESTS"
	EdgeEntrypoint EdgeKind = "ENTRYPOINT"
	EdgeDependsOn  EdgeKind = "DEPENDS_ON"
)

// SourceRef is the provenance of one structural node or edge.
//
// Line and column fields are 1-based. Columns are UTF-8 byte offsets, matching
// Go's token.Position; the source byte range remains the authoritative witness.
// An aggregate edge carries the deterministic witness that proves it; when no
// witness exists the edge is not emitted, so a consumer never receives an
// unsourced relationship.
type SourceRef struct {
	Path      string   `json:"path"`
	Package   string   `json:"package,omitempty"`
	Symbol    string   `json:"symbol,omitempty"`
	Language  Language `json:"language,omitempty"`
	Adapter   string   `json:"adapter,omitempty"`
	StartLine int      `json:"start_line,omitempty"`
	EndLine   int      `json:"end_line,omitempty"`
	StartCol  int      `json:"start_column,omitempty"`
	EndCol    int      `json:"end_column,omitempty"`
	Test      bool     `json:"test,omitempty"`
}

// Node is one canonical structural fact. ID is snapshot-scoped: a line change
// changes a symbol coordinate, and every edge/query carries the generation so
// a consumer can tell when it was observed.
type Node struct {
	ID         string    `json:"id"`
	Kind       NodeKind  `json:"kind"`
	Name       string    `json:"name"`
	Qualified  string    `json:"qualified_name,omitempty"`
	NativeKind string    `json:"native_kind,omitempty"`
	Language   Language  `json:"language,omitempty"`
	Exported   bool      `json:"exported,omitempty"`
	Source     SourceRef `json:"source"`
}

// Edge is one proven structural relationship between two canonical nodes.
type Edge struct {
	From       string     `json:"from"`
	To         string     `json:"to"`
	Kind       EdgeKind   `json:"kind"`
	Certainty  string     `json:"certainty,omitempty"`
	Resolution Resolution `json:"resolution,omitempty"`
	Language   Language   `json:"language,omitempty"`
	Adapter    string     `json:"adapter,omitempty"`
	Source     SourceRef  `json:"source"`
}

// SymbolNodeID returns the canonical snapshot-scoped identity of a declaration.
func SymbolNodeID(rel string, line int, qualified string) string {
	return "sym:" + rel + ":" + itoa(line) + ":" + qualified
}

// TestNodeID returns the canonical identity of a test declaration.
func TestNodeID(rel string, line int, qualified string) string {
	return "test:" + rel + ":" + itoa(line) + ":" + qualified
}

// EntrypointNodeID returns the canonical identity of a Go entrypoint.
func EntrypointNodeID(rel string, line int, qualified string) string {
	return "entry:" + rel + ":" + itoa(line) + ":" + qualified
}

// PackageNodeID returns the canonical identity of one package in one directory.
func PackageNodeID(dir, name string) string {
	if dir == "" {
		dir = "."
	}
	return "pkg:" + dir + "#" + name
}

// FileNodeID returns the canonical identity of one indexed file.
func FileNodeID(rel string) string { return "file:" + rel }

// DirectoryNodeID returns the canonical identity of one indexed directory.
func DirectoryNodeID(rel string) string {
	if rel == "" {
		rel = "."
	}
	return "dir:" + rel
}

// ConfigNodeID returns the canonical identity of one configuration fact.
func ConfigNodeID(rel string) string { return "config:" + rel }

// ModuleNodeID returns the canonical identity of one Go module.
func ModuleNodeID(module string) string { return "module:" + module }

// ProjectNodeID returns the canonical identity used when a snapshot has no
// module path. It deliberately uses the repository-relative root spelling so a
// node identity never embeds the machine's absolute path.
func ProjectNodeID(module string) string {
	if module != "" {
		return "project:" + module
	}
	return "project:."
}

// SymbolKind is the language-neutral declaration vocabulary used by the
// canonical graph. Kind remains the Go adapter's compatibility wire value.
type SymbolKind string

// Canonical symbol kinds.
const (
	SymbolPackage     SymbolKind = "package"
	SymbolModule      SymbolKind = "module"
	SymbolNamespace   SymbolKind = "namespace"
	SymbolClass       SymbolKind = "class"
	SymbolStruct      SymbolKind = "struct"
	SymbolInterface   SymbolKind = "interface"
	SymbolTrait       SymbolKind = "trait"
	SymbolEnum        SymbolKind = "enum"
	SymbolRecord      SymbolKind = "record"
	SymbolFunction    SymbolKind = "function"
	SymbolMethod      SymbolKind = "method"
	SymbolField       SymbolKind = "field"
	SymbolProperty    SymbolKind = "property"
	SymbolConstant    SymbolKind = "constant"
	SymbolVariable    SymbolKind = "variable"
	SymbolTypeAlias   SymbolKind = "type_alias"
	SymbolType        SymbolKind = "type"
	SymbolObject      SymbolKind = "object"
	SymbolConstructor SymbolKind = "constructor"
	SymbolUnion       SymbolKind = "union"
)

// canonicalKind maps the Go adapter's Kind into the canonical vocabulary.
func canonicalKind(kind Kind) SymbolKind {
	switch kind {
	case KindMethod:
		return SymbolMethod
	case KindType:
		return SymbolType
	case KindVar:
		return SymbolVariable
	case KindConst:
		return SymbolConstant
	case KindPackage, KindImport:
		return SymbolPackage
	default:
		return SymbolFunction
	}
}

// FileKind classifies a file for structural inventory.
//
// It is not evidence provenance. Evidence provenance stays with
// agent.ClassifyPath in the control plane; this classification answers graph
// questions such as "which files are Go source?".
type FileKind string

// File kinds.
const (
	FileGoSource      FileKind = "go_source"
	FileGoTest        FileKind = "go_test"
	FileSource        FileKind = "source"
	FileTest          FileKind = "test"
	FileConfig        FileKind = "config"
	FileManifest      FileKind = "manifest"
	FileDocumentation FileKind = "documentation"
	FileOther         FileKind = "other"
)

// TestKind classifies a Go test declaration.
type TestKind string

// Test declaration kinds.
const (
	TestUnit      TestKind = "test"
	TestBenchmark TestKind = "benchmark"
	TestFuzz      TestKind = "fuzz"
	TestExample   TestKind = "example"
	TestMain      TestKind = "test_main"
)

// TestDecl is one test declaration extracted in the same parse pass as the
// file's symbols.
type TestDecl struct {
	// Symbol is the declaration coordinate. Kind is KindFunc.
	Symbol Match
	// Kind is the static test shape.
	Kind TestKind
	// Framework is the test convention that proved the declaration, e.g.
	// "go-test", "jest", "junit", "xunit", "rust-test", "rspec".
	Framework string
}

// SnapshotInfo is the provenance and completeness header of one published
// structural snapshot.
type SnapshotInfo struct {
	// Root is the absolute index root.
	Root string `json:"root"`
	// Module is the Go module path, empty when there is no usable go.mod or
	// when the workspace contains several sibling modules and no single one
	// owns the snapshot.
	Module string `json:"module,omitempty"`
	// ModuleRoot is the nearest directory above Root that carries go.mod.
	// It is metadata only; the index never widens its walk to include it.
	ModuleRoot string `json:"module_root,omitempty"`
	// ModuleAmbiguous reports sibling go.mod files that no single module owns.
	// The files are still inventoried and parsed, but cross-module imports are
	// not resolved; completion must not claim a module-local graph.
	ModuleAmbiguous bool `json:"module_ambiguous,omitempty"`
	// ModuleCandidates names the sibling module roots when ambiguous.
	ModuleCandidates []string `json:"module_candidates,omitempty"`
	// Generation is process-local and monotonic.
	Generation uint64 `json:"generation"`
	// SnapshotID is deterministic identity for this published snapshot.
	SnapshotID string `json:"snapshot_id"`
	// SourceFingerprint is a cheap hash of path/size/mtime signatures.
	SourceFingerprint string `json:"source_fingerprint"`
	// ScopeFingerprint is the repository-scope rule fingerprint supplied by
	// the injected scope. It changes when a .gitignore rule changes.
	ScopeFingerprint string `json:"scope_fingerprint,omitempty"`
	// State is the current freshness.
	State Freshness `json:"state"`
	// BuiltAt is when this generation was published.
	BuiltAt time.Time `json:"built_at"`
	// ScopeComplete reports that every source-bearing path under the root was
	// either inspected or named as excluded. False means the inventory is
	// complete only for the included scope and a repository-wide absence claim
	// is unsupported.
	ScopeComplete bool `json:"scope_complete"`
	// ExcludedRoots names directories the scope did not inspect. A nested
	// repository owned by another project is included in structural scope; an
	// ordinary ignored directory is reported here instead of disappearing.
	ExcludedRoots []ExcludedRoot `json:"excluded_roots,omitempty"`
	// ExcludedSourceFiles counts source-bearing files a file-level scope rule
	// removed. A directory report is not enough: "*_test.go" can hide a test
	// file while leaving its directory in scope, and that must still block an
	// absence claim.
	ExcludedSourceFiles int `json:"excluded_source_files,omitempty"`
	// ExcludedFiles is a bounded sample of those paths.
	ExcludedFiles []ExcludedFile `json:"excluded_files,omitempty"`
	// NestedProjects records nested repository boundaries. An included boundary
	// contributes files to this same snapshot; it is not a second index.
	NestedProjects []ProjectBoundary `json:"nested_projects,omitempty"`
	// Files counts every indexed file, not only Go files.
	Files int `json:"files"`
	// GoFiles counts indexed Go source and test files, regardless of parse state.
	GoFiles int `json:"go_files"`
	// SourceFiles counts every supported source and test file.
	SourceFiles int `json:"source_files"`
	// ParsedFiles counts source files whose canonical facts are published.
	ParsedFiles int `json:"parsed_files"`
	// PendingFiles counts supported source files not parsed yet. A non-zero
	// count is normal after an overview and makes structural absence claims
	// incomplete.
	PendingFiles int `json:"pending_files"`
	// FailedFiles counts source files whose adapter reported a parse failure.
	FailedFiles int `json:"failed_files"`
	// StaleFiles counts source files whose last known declarations are
	// retained because the entry became unreadable. The facts are historical,
	// not current: they never support a lookup or a completeness claim.
	StaleFiles int `json:"stale_files"`
	// Languages reports per-language inventory and parse coverage.
	Languages []LanguageCoverage `json:"languages,omitempty"`
	// Unsupported counts observed extensions with no registered adapter.
	Unsupported []UnsupportedLanguage `json:"unsupported_languages,omitempty"`
	// InventoryComplete reports that every observed source path was mapped to
	// a language and included in the inventory.
	InventoryComplete bool `json:"inventory_complete"`
	// StructuralComplete reports that every supported source file parsed and
	// no unsupported source-bearing extension remains. CURRENT does not imply
	// this.
	StructuralComplete bool `json:"structural_complete"`
	// Activation is the depth used for the last refresh.
	Activation Activation `json:"activation,omitempty"`
	// Directories counts directories that contain indexed files.
	Directories int `json:"directories"`
	Packages    int `json:"packages"`
	Symbols     int `json:"symbols"`
	References  int `json:"references"`
	Calls       int `json:"calls"`
	// Tests counts test declarations. TestFiles counts source files classified
	// as tests; the two differ for a test file without a declaration.
	Tests       int `json:"tests"`
	TestFiles   int `json:"test_files"`
	Entrypoints int `json:"entrypoints"`
	Configs     int `json:"configs"`
	// ParseFailures counts entries the snapshot could not parse or read.
	ParseFailures int `json:"parse_failures"`
	// Partial reports that at least one observed entry is missing from the
	// snapshot. A consumer must qualify any negative claim when it is true.
	Partial bool `json:"partial"`
	// LastParsedFiles and LastReusedFiles describe the work of the last
	// update. A normal one-file change parses exactly one Go file.
	LastParsedFiles int `json:"last_parsed_files"`
	LastReusedFiles int `json:"last_reused_files"`
	// LastResolution reports whether the last update re-resolved
	// relationships. "none" means only non-Go inventory metadata changed;
	// "global_reresolve" means retained syntax was re-resolved without a
	// re-parse; "full_snapshot" means every Go file was parsed.
	LastResolution string `json:"last_resolution"`
}

// ExcludedFile is one source-bearing file a file-level scope rule removed.
type ExcludedFile struct {
	Path string `json:"path"`
	Rule string `json:"rule,omitempty"`
}

// ExcludedRoot is one directory the structural scope did not inspect.
//
// It is inventory provenance, not a second tree walk: the path was observed
// during the same scan that built the snapshot. Markers and languages are
// shallow hints read from that directory's immediate children so a caller can
// tell a generated directory from an out-of-scope source project without
// pretending the excluded contents were indexed.
type ExcludedRoot struct {
	Path             string     `json:"path"`
	Reason           string     `json:"reason"`
	Rule             string     `json:"rule,omitempty"`
	NestedRepository bool       `json:"nested_repository,omitempty"`
	Markers          []string   `json:"markers,omitempty"`
	Languages        []Language `json:"languages,omitempty"`
}

// ProjectBoundary is a nested repository root observed under the index root.
//
// Included boundaries contribute their files to the one shared snapshot.
// Excluded boundaries remain visible here with the reason they were not
// inspected, so a project overview cannot silently present one repository as
// the whole project.
type ProjectBoundary struct {
	Path     string `json:"path"`
	Included bool   `json:"included"`
	// ParentScopeRule names the enclosing ignore rule the boundary overrides,
	// when the enclosing scope would otherwise have hidden the nested project.
	ParentScopeRule string     `json:"parent_scope_rule,omitempty"`
	Reason          string     `json:"reason,omitempty"`
	Markers         []string   `json:"markers,omitempty"`
	Languages       []Language `json:"languages,omitempty"`
}

// ParseState is the structural parsing state of one inventoried file.
//
// It separates three facts that used to collapse into a bool: a file is known
// to exist, its declarations were parsed at some point, and those declarations
// still describe what is on disk. Only PARSED and PARTIAL support a current
// declaration claim.
type ParseState string

// Per-file parse states.
const (
	// ParseStateParsed means the file's declarations and relationships are in
	// the published snapshot.
	ParseStateParsed ParseState = "PARSED"
	// ParseStatePartial means the file parsed with an adapter issue. Its
	// declarations are published, but the parse is not complete.
	ParseStatePartial ParseState = "PARTIAL"
	// ParseStatePending means the file is inventoried and supported, but its
	// declarations have not been parsed yet.
	ParseStatePending ParseState = "PENDING"
	// ParseStateFailed means the adapter rejected the file. Its declarations
	// are unknown, not empty.
	ParseStateFailed ParseState = "FAILED"
	// ParseStateUnsupported means this build has no adapter for the file's
	// language. It is inventoried, never parsed.
	ParseStateUnsupported ParseState = "UNSUPPORTED"
	// ParseStateStale means the file's last parsed facts are retained because
	// the entry can no longer be observed. They are historical, not current.
	ParseStateStale ParseState = "STALE"
	// ParseStateInventory means the file is not source, so no structural parse
	// applies. Its existence is an inventory fact only.
	ParseStateInventory ParseState = "INVENTORY"
)

// Current reports whether the state describes the file as it is now.
func (s ParseState) Current() bool {
	return s == ParseStateParsed || s == ParseStatePartial
}

// FileInfo is one file fact from the structural inventory.
type FileInfo struct {
	Path     string   `json:"path"`
	Dir      string   `json:"dir"`
	Package  string   `json:"package,omitempty"`
	Language string   `json:"language,omitempty"`
	Adapter  string   `json:"adapter,omitempty"`
	Kind     FileKind `json:"kind"`
	Test     bool     `json:"test"`
	// State is the single structural-parse state. A PENDING or STALE state is
	// an inventory fact, not an empty file, and it cannot support a negative
	// declaration claim.
	State ParseState `json:"parse_state"`
	// Reason explains a non-PARSED state. It is empty for a clean parse and
	// for an inventory-only file.
	Reason string `json:"parse_reason,omitempty"`
	Size   int64  `json:"size"`
	// ModUnixNano is the observed modification time, so a consumer that also
	// keys on size (retrieval) does not have to stat the file a second time.
	ModUnixNano int64 `json:"mod_unix_nano,omitempty"`
	Symbols     int   `json:"symbols"`
	Exports     int   `json:"exports,omitempty"`
}

// PackageInfo is one Go package aggregate.
type PackageInfo struct {
	Dir       string   `json:"dir"`
	Name      string   `json:"name"`
	Packages  []string `json:"packages,omitempty"`
	Language  Language `json:"language,omitempty"`
	Languages []string `json:"languages,omitempty"`
	Files     int      `json:"files"`
	TestFiles int      `json:"test_files"`
	Symbols   int      `json:"symbols"`
	Imports   int      `json:"imports"`
	Importers int      `json:"importers"`
	Ambiguous bool     `json:"ambiguous"`
}

// Entrypoint is one entry coordinate. An adapter-proven entry (a non-test main
// function in package main) carries Verified=true. A framework route module
// discovered by filename convention carries Verified=false: the path proves a
// module exists at a recognized location, not that any code runs it.
type Entrypoint struct {
	Path          string   `json:"path"`
	Package       string   `json:"package"`
	Symbol        string   `json:"symbol"`
	QualifiedName string   `json:"qualified_name"`
	Language      Language `json:"language,omitempty"`
	NativeKind    string   `json:"native_kind,omitempty"`
	Line          int      `json:"line"`
	EndLine       int      `json:"end_line"`
	Column        int      `json:"column"`
	// Verified distinguishes an adapter-proven entry from a convention
	// discovery. A consumer that needs execution evidence must check it.
	Verified bool `json:"verified"`
}

// TestInfo is one test declaration coordinate.
type TestInfo struct {
	Path          string   `json:"path"`
	Package       string   `json:"package"`
	Symbol        string   `json:"symbol"`
	QualifiedName string   `json:"qualified_name"`
	Language      Language `json:"language,omitempty"`
	Framework     string   `json:"framework,omitempty"`
	Kind          TestKind `json:"kind"`
	Line          int      `json:"line"`
	EndLine       int      `json:"end_line"`
}

// TestAssociation is one static reference or call from a test function to a
// symbol. It is not coverage: reflection, external processes, and runtime-only
// paths are outside this model.
type TestAssociation struct {
	Test     TestInfo `json:"test"`
	Relation string   `json:"relation"` // references or calls
	Path     string   `json:"path"`
	Line     int      `json:"line"`
	Column   int      `json:"column"`
	Call     bool     `json:"call"`
}

// ConfigInfo is one configuration fact from the allowlist.
type ConfigInfo struct {
	Path      string   `json:"path"`
	Kind      string   `json:"kind"`
	Language  Language `json:"language,omitempty"`
	Framework string   `json:"framework,omitempty"`
	Value     string   `json:"value,omitempty"`
}

// OverviewResult is one bounded project summary from a single snapshot.
type OverviewResult struct {
	Snapshot    SnapshotInfo  `json:"snapshot"`
	Packages    []PackageInfo `json:"packages,omitempty"`
	Files       []FileInfo    `json:"files,omitempty"`
	Entrypoints []Entrypoint  `json:"entrypoints,omitempty"`
	Configs     []ConfigInfo  `json:"configs,omitempty"`
	// EntrypointsTotal counts every merged entrypoint before the bound was
	// applied, so a truncated overview can attribute the cut.
	EntrypointsTotal int `json:"entrypoints_total,omitempty"`
	// EntrypointsVerified and EntrypointsDiscovered split that total by
	// provenance: an adapter proved the entry, or a filename convention only
	// discovered it.
	EntrypointsVerified   int                   `json:"entrypoints_verified,omitempty"`
	EntrypointsDiscovered int                   `json:"entrypoints_discovered,omitempty"`
	Languages             []LanguageCoverage    `json:"languages,omitempty"`
	Unsupported           []UnsupportedLanguage `json:"unsupported_languages,omitempty"`
	Frameworks            []string              `json:"frameworks,omitempty"`
	// TopLevel summarises the repository root's immediate children: each
	// allowlisted root manifest and each directory with its whole subtree file
	// count. A metadata-only overview needs the layout, and the bounded file
	// list it already carries would otherwise spend its slice on the first
	// paths alphabetically.
	TopLevel []TopLevelInfo `json:"top_level,omitempty"`
	// TopLevelTruncated reports that TopLevel named fewer children than exist.
	// It is separate from Truncated because it bounds a derived summary, not a
	// snapshot query.
	TopLevelTruncated bool   `json:"top_level_truncated,omitempty"`
	Truncated         bool   `json:"truncated"`
	Reason            string `json:"reason,omitempty"`
}

// TopLevelInfo is one immediate child of the repository root.
//
// A directory carries the count of every indexed file below it. A root file is
// reported only when it is an allowlisted configuration or manifest, where the
// Config field names its role; other root files are already covered by the
// language and file totals.
type TopLevelInfo struct {
	Path   string `json:"path"`
	Files  int    `json:"files,omitempty"`
	Config string `json:"config,omitempty"`
}

// Query bounds for inventory queries. They deliberately match the existing
// structural vocabulary: a project summary must not become a whole-repository
// dump in context.
const (
	// StructureDefaultLimit is the default inventory page size.
	StructureDefaultLimit = 50
	// StructureMaxLimit is the hard inventory page ceiling.
	StructureMaxLimit = 200
)

// FileQuery selects a bounded file inventory slice.
type FileQuery struct {
	Path     string
	Package  string
	Kind     FileKind
	Language string
	Test     *bool
	Limit    int
	Skip     int
}

// FileResult is one bounded file inventory page.
type FileResult struct {
	Snapshot  SnapshotInfo `json:"snapshot"`
	Files     []FileInfo   `json:"files"`
	Total     int          `json:"total"`
	Truncated bool         `json:"truncated"`
	Reason    string       `json:"reason,omitempty"`
}

// PackageQuery selects a bounded package inventory slice.
type PackageQuery struct {
	Path  string
	Name  string
	Limit int
	Skip  int
}

// PackageResult is one bounded package inventory page.
type PackageResult struct {
	Snapshot  SnapshotInfo  `json:"snapshot"`
	Packages  []PackageInfo `json:"packages"`
	Total     int           `json:"total"`
	Truncated bool          `json:"truncated"`
	Reason    string        `json:"reason,omitempty"`
}

// EntrypointResult is the complete bounded entrypoint inventory.
type EntrypointResult struct {
	Snapshot    SnapshotInfo `json:"snapshot"`
	Entrypoints []Entrypoint `json:"entrypoints"`
	// Total counts every merged entry before the bound; Verified counts the
	// adapter-proven subset and Discovered the convention-only remainder.
	Total      int    `json:"total"`
	Verified   int    `json:"verified"`
	Discovered int    `json:"discovered"`
	Truncated  bool   `json:"truncated"`
	Reason     string `json:"reason,omitempty"`
}

// ConfigResult is the complete bounded configuration inventory.
type ConfigResult struct {
	Snapshot  SnapshotInfo `json:"snapshot"`
	Configs   []ConfigInfo `json:"configs"`
	Truncated bool         `json:"truncated"`
	Reason    string       `json:"reason,omitempty"`
}

// TestQuery asks for test declarations or static associations for one symbol.
type TestQuery struct {
	Symbol  string
	Package string
	Path    string
	Limit   int
	Skip    int
}

// TestResult is a bounded declaration or association page.
type TestResult struct {
	Snapshot     SnapshotInfo      `json:"snapshot"`
	Symbol       string            `json:"symbol,omitempty"`
	Found        bool              `json:"found"`
	Ambiguous    bool              `json:"ambiguous"`
	Candidates   []RefTarget       `json:"candidates,omitempty"`
	Tests        []TestInfo        `json:"tests,omitempty"`
	Associations []TestAssociation `json:"associations,omitempty"`
	Total        int               `json:"total"`
	Truncated    bool              `json:"truncated"`
	Reason       string            `json:"reason,omitempty"`
}

// ImpactQuery asks for the static neighbourhood of a symbol or path.
type ImpactQuery struct {
	Symbol string
	Path   string
	Depth  int
	Limit  int
}

// ImpactResult is one bounded impact projection. It is static reachability,
// not a behavioral claim.
type ImpactResult struct {
	Snapshot   SnapshotInfo    `json:"snapshot"`
	QueryType  string          `json:"query_type"`
	Selector   string          `json:"selector"`
	Found      bool            `json:"found"`
	Ambiguous  bool            `json:"ambiguous"`
	Candidates []RefTarget     `json:"candidates,omitempty"`
	Targets    []RefTarget     `json:"targets,omitempty"`
	References []ReferenceSite `json:"references,omitempty"`
	Callers    []CallEdge      `json:"callers,omitempty"`
	// Callees are the forward call edges from the target. They make the impact
	// projection usable for a flow question, which asks what a component
	// reaches rather than what reaches it.
	Callees   []CallEdge        `json:"callees,omitempty"`
	Importers []string          `json:"importers,omitempty"`
	Tests     []TestAssociation `json:"tests,omitempty"`
	Nodes     []Node            `json:"nodes,omitempty"`
	Edges     []Edge            `json:"edges,omitempty"`
	Total     int               `json:"total"`
	Truncated bool              `json:"truncated"`
	Reason    string            `json:"reason,omitempty"`
	Unknown   UnknownSummary    `json:"unknown"`
}

// itoa avoids a strconv import at every identity helper. The values are small
// line numbers and the conversion is not hot enough to justify a shared pool.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var buf [20]byte
	pos := len(buf)
	for value > 0 {
		pos--
		buf[pos] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}

// dirOf returns the repository-relative directory of a file key.
func dirOf(rel string) string {
	dir := path.Dir(rel)
	if dir == "" {
		return "."
	}
	return dir
}

// recordInPackage reports whether a file record belongs to the package a
// selector names.
//
// Go has a package clause, so the clause is the identity. Every other language
// has no repository-wide package identity; the packages projection advertises
// the directory as the package name, and the selector must accept that same
// spelling or a consumer that reads the row cannot ask for its files.
func recordInPackage(rel string, rec fileRecord, name string) bool {
	if name == "" || rec.packageName == name {
		return true
	}
	if rec.language == string(LanguageGo) || !IsSourcePath(rel) {
		return false
	}
	return dirOf(rel) == name
}

// pathInside reports whether rel is the directory dir or below it.
func pathInside(dir, rel string) bool {
	if dir == "" || dir == "." {
		return true
	}
	return rel == dir || strings.HasPrefix(rel, dir+"/")
}

// targetInPackage applies the same package identity rule to a resolved
// declaration. It exists so package-scoped symbol queries cannot accept a Go
// clause and a directory spelling inconsistently.
func targetInPackage(target RefTarget, name string) bool {
	return declarationInPackage(target.Package, target.Path, target.Language, name)
}

// MatchInPackage applies the package identity rule to one declaration. It is
// exported because the tool layer filters a package result again, and a second
// spelling of the rule would make the selector accept a name the index already
// resolved.
func MatchInPackage(match Match, name string) bool {
	return declarationInPackage(match.Package, match.Path, match.Language, name)
}

// declarationInPackage is the one package identity rule shared by record,
// declaration, and target filtering.
func declarationInPackage(pkg, path string, language Language, name string) bool {
	if name == "" || pkg == name {
		return true
	}
	if language == LanguageGo || path == "" || !IsSourcePath(path) {
		return false
	}
	return dirOf(path) == name
}
