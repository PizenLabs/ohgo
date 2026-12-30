// Package tools implements the built-in tool set.
//
// Every tool is a plain struct implementing agent.Tool. Tools never spawn
// shells to accomplish file work; the standard library covers it, and a shell
// would reintroduce the quoting and escaping hazards the API already avoids.
// An optional native binary is different: grep may invoke ripgrep by argv as a
// read-only fast path, with a standard-library scanner as the fallback. It is
// never launched through a shell, and the decoded results pass the same limits
// and repository scope as the fallback.
package tools

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
)

// ToolGroup is the functional group a tool belongs to. It is diagnostic
// metadata: the doctor renders groups from the tools themselves, so a new tool
// cannot silently disappear from the tool breakdown.
type ToolGroup string

// Functional tool groups.
const (
	ToolGroupFileOperations        ToolGroup = "File Operations"
	ToolGroupSearchDiscovery       ToolGroup = "Search & Discovery"
	ToolGroupCodeIntelligence      ToolGroup = "Code Intelligence"
	ToolGroupExecutionVerification ToolGroup = "Execution & Verification"
	ToolGroupWorkflowNetwork       ToolGroup = "Workflow & Network"
)

// ExternalCapabilityReporter marks a tool composed from explicit external
// configuration and reports any build-time configuration failure. The doctor
// counts configured external capabilities from this interface, not from a
// tool-name list.
type ExternalCapabilityReporter interface {
	ExternalCapability() bool
	ConfigError() string
}

// Base carries the fields every tool needs.
//
// Tools embed it and override the methods that differ. This is preferred over
// an interface-plus-adapter pair because it keeps the concrete tool type
// assignable to agent.Tool with no wrapper.
type Base struct {
	// name is the wire name.
	name string
	// description is shown to the model.
	description string
	// parameters is the argument schema.
	parameters *jsonschema.Schema
	// approval declares the capability tier.
	approval agent.Approval
	// exclusive forces the tool to run alone.
	exclusive bool
	// classes is the declared action surface. Empty means derive it from the
	// approval tier.
	classes []agent.ActionClass
	// group is the diagnostic functional group. Empty means derive it from the
	// action classes.
	group ToolGroup
	// language is the source language the tool needs, or "".
	language string
	// languages is the multi-language set, when the tool supports more than
	// one adapter.
	languages []string
	// mutations is the declared repository change surface, or nil when the
	// tool does not declare one.
	mutations []contract.ChangeOp
}

// NewBase builds a Base. A nil schema yields a schema that accepts any value,
// which is the correct default for a tool taking no parameters.
func NewBase(name, description string, schema map[string]any, approval agent.Approval) Base {
	assertProviderPortableSchema(name, schema)
	compiled, err := jsonschema.CompileMap(schema)
	if err != nil {
		// A malformed schema is a programming error at the call site, so it
		// fails loudly at construction rather than silently per call.
		panic(fmt.Sprintf("tools: compile schema for %q: %v", name, err))
	}
	return Base{name: name, description: description, parameters: compiled, approval: approval}
}

// assertProviderPortableSchema fails construction for a schema the provider
// tool API cannot represent. Function parameters must be a top-level object
// with no composition or scalar constraint keyword: opencode-go and the other
// Chat Completions gateways reject the whole request with HTTP 400 otherwise,
// before the model ever sees the tools. Nested use of those keywords is fine.
func assertProviderPortableSchema(name string, schema map[string]any) {
	if len(schema) == 0 {
		return
	}
	if typ, _ := schema["type"].(string); typ != "object" {
		panic(fmt.Sprintf("tools: schema for %q is not provider-portable: type must be \"object\", got %v", name, schema["type"]))
	}
	for _, keyword := range []string{"anyOf", "oneOf", "allOf", "not", "enum", "const"} {
		if _, ok := schema[keyword]; ok {
			panic(fmt.Sprintf("tools: schema for %q is not provider-portable: top-level %q is rejected by provider tool APIs", name, keyword))
		}
	}
}

// Name implements agent.Tool.
func (b Base) Name() string { return b.name }

// Description implements agent.Tool.
func (b Base) Description() string { return b.description }

// Parameters implements agent.Tool.
func (b Base) Parameters() *jsonschema.Schema { return b.parameters }

// Approval implements agent.Tool.
func (b Base) Approval() agent.Approval { return b.approval }

// Exclusive implements agent.Tool. Tools opt in with SetExclusive.
func (b Base) Exclusive(map[string]any) bool { return b.exclusive }

// SetExclusive marks the tool as requiring sole use of the batch.
func (b *Base) SetExclusive(value bool) { b.exclusive = value }

// ActionClasses implements agent.ActionClassifier.
func (b Base) ActionClasses() []agent.ActionClass {
	return append([]agent.ActionClass(nil), b.classes...)
}

// SetActionClasses declares the action surface a tool exposes.
func (b *Base) SetActionClasses(classes ...agent.ActionClass) {
	b.classes = append([]agent.ActionClass(nil), classes...)
}

// Group reports the diagnostic functional group.
//
// An undeclared group is derived from the live action classes, never from the
// tool name: a new read-only explorer lands in Search & Discovery without an
// edit here, and a tool that changes behaviour moves with it.
func (b Base) Group() ToolGroup {
	if b.group != "" {
		return b.group
	}
	classes := b.ActionClasses()
	if len(classes) == 0 {
		switch b.approval.Tier {
		case agent.TierWrite:
			classes = []agent.ActionClass{agent.ActionMutate}
		case agent.TierExec:
			classes = []agent.ActionClass{agent.ActionExecute}
		default:
			classes = []agent.ActionClass{agent.ActionObserve}
		}
	}
	has := func(want agent.ActionClass) bool {
		for _, class := range classes {
			if class == want {
				return true
			}
		}
		return false
	}
	switch {
	case has(agent.ActionExternal) || has(agent.ActionConfigured):
		return ToolGroupWorkflowNetwork
	case has(agent.ActionDelegate) || has(agent.ActionPlan):
		return ToolGroupWorkflowNetwork
	case has(agent.ActionExecute) || has(agent.ActionBackground):
		return ToolGroupExecutionVerification
	case has(agent.ActionMutate):
		return ToolGroupFileOperations
	case has(agent.ActionStructure) || has(agent.ActionRelationship):
		return ToolGroupCodeIntelligence
	default:
		return ToolGroupSearchDiscovery
	}
}

// SetGroup overrides the derived functional group for tools whose runtime
// classes do not name their diagnostic home.
func (b *Base) SetGroup(group ToolGroup) {
	b.group = group
}

// RequiredLanguage implements agent.LanguageReporter.
func (b Base) RequiredLanguage() string { return b.language }

// SetRequiredLanguage declares the source language a tool needs.
func (b *Base) SetRequiredLanguage(language string) { b.language = language }

// SupportedLanguages implements agent.LanguageSetReporter.
func (b Base) SupportedLanguages() []string {
	if len(b.languages) > 0 {
		return append([]string(nil), b.languages...)
	}
	if b.language != "" {
		return []string{b.language}
	}
	return nil
}

// SetSupportedLanguages declares the source languages a tool can use.
func (b *Base) SetSupportedLanguages(languages ...string) {
	b.languages = append([]string(nil), languages...)
}

// MutationOperations implements agent.MutationReporter.
func (b Base) MutationOperations() []contract.ChangeOp {
	return append([]contract.ChangeOp(nil), b.mutations...)
}

// SetMutationOperations declares the repository change operations a tool
// performs.
func (b *Base) SetMutationOperations(operations ...contract.ChangeOp) {
	b.mutations = append([]contract.ChangeOp(nil), operations...)
}

// pathArg extracts the common "path" argument.
func pathArg(args map[string]any) (string, error) {
	raw, ok := args["path"]
	if !ok {
		return "", fmt.Errorf("missing required argument %q", "path")
	}
	path, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("argument %q must be a string", "path")
	}
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("argument %q must not be empty", "path")
	}
	return path, nil
}

// argumentError reports an invocation whose arguments do not satisfy the
// tool's contract. It is request-level: the capability remains available, an
// identical repeat is refused by the failure ledger, and corrected arguments
// are eligible. Tool errors without this label would default to a capability
// fault and could lock the whole tool after one malformed call.
func argumentError(format string, args ...any) agent.Result {
	result := agent.ErrorResult(format, args...)
	result.FailureClass = agent.ToolFailureInvalidArgument
	return result
}

// targetError reports a well-formed invocation naming a coordinate this
// capability cannot use: a directory where a file is required, a binary read
// as text, a path the process may not read. The capability is healthy and
// other targets remain eligible.
func targetError(format string, args ...any) agent.Result {
	result := agent.ErrorResult(format, args...)
	result.FailureClass = agent.ToolFailureInvalidTarget
	return result
}

// strArg extracts a string argument with a default.
func strArg(args map[string]any, key, fallback string) (string, error) {
	raw, ok := args[key]
	if !ok {
		return fallback, nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("argument %q must be a string", key)
	}
	return value, nil
}

// intArg extracts an integer argument with a default.
//
// JSON numbers decode as float64, so the value is range-checked and truncated
// only after confirming it is integral.
func intArg(args map[string]any, key string, fallback int) (int, error) {
	raw, ok := args[key]
	if !ok {
		return fallback, nil
	}
	// Provider JSON decodes every number as float64, but a call may also be
	// constructed in-process (a host, a test, a subagent) with a Go integer.
	// Both spell the same JSON number; accepting only one turns a valid
	// argument into a contract error.
	var value float64
	switch number := raw.(type) {
	case float64:
		value = number
	case float32:
		value = float64(number)
	case int:
		value = float64(number)
	case int64:
		value = float64(number)
	default:
		return 0, fmt.Errorf("argument %q must be a number", key)
	}
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) {
		return 0, fmt.Errorf("argument %q must be an integer", key)
	}
	// Beyond the range float64 represents exactly, int conversion is
	// implementation-defined. Refuse there. A merely absurd number (a
	// timestamp used as an offset) stays a number here: the tool that owns the
	// target can name the real bound, which is better than a range error that
	// does not say what to correct.
	const exactFloat = 1 << 53
	if value < -exactFloat || value > exactFloat {
		return 0, fmt.Errorf("argument %q is out of range: %g", key, value)
	}
	return int(value), nil
}

// boolArg extracts a boolean argument with a default.
func boolArg(args map[string]any, key string, fallback bool) (bool, error) {
	raw, ok := args[key]
	if !ok {
		return fallback, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return false, fmt.Errorf("argument %q must be a boolean", key)
	}
	return value, nil
}

// absenceResult reports a probe that established the named path does not
// exist. It stays an error for the model — absence is not content — but it
// marks the result as an observation so completion, sufficiency, and the
// failure ledger do not treat a deliberate probe of a missing path as an
// unrecovered execution failure.
func absenceResult(format string, args ...any) agent.Result {
	return agent.Result{
		Text:            fmt.Sprintf(format, args...),
		IsError:         true,
		ObservedAbsence: true,
	}
}

// resolvePath turns a model-supplied path into an absolute path inside root.
//
// A relative path is interpreted against root. Symlinks are resolved because a
// symlink inside the workspace must not be usable to reach a file the model did
// not name. A path that does not exist yet is legitimate for writes, so the
// deepest existing ancestor is resolved and the missing segments are rejoined.
//
// The containment check lives here rather than at every tool call site: a
// caller that forgets it must fail loudly, not silently read outside Root.
// repositoryPath is the tool's canonical path metadata for a resolved target.
//
// Details carry repository-relative paths because every downstream consumer of
// tool evidence (cognition, completion, continuity) is repository-scoped. The
// model may name a target with an absolute path, but an absolute Details value
// would be unattributable evidence: the runtime could not tell that the
// observation concerned a file inside the workspace.
func repositoryPath(root, resolved, fallback string) string {
	if rel := relativeToRoot(root, resolved); rel != "" {
		return rel
	}
	return fallback
}

// workspaceRoot returns the active transaction shadow when one is open,
// otherwise the host root. Tools that resolve workspace paths through this
// helper observe one candidate workspace instead of splitting between host
// and staged bytes.
func workspaceRoot(root string, session *agenttx.Session) string {
	if session != nil {
		if active, ok := session.Active(); ok && active.ShadowRoot != "" {
			return active.ShadowRoot
		}
	}
	return root
}

// resolveWorkspacePath resolves a model-supplied path in the active workspace.
//
// The active root is a transaction shadow while a transaction is open. An
// absolute path inside the host workspace names the same repository file, so
// it is rebased into the shadow instead of being rejected as an escape. The
// containment check still runs after resolution.
func resolveWorkspacePath(hostRoot, activeRoot, raw string) (string, error) {
	path, err := resolvePath(activeRoot, raw)
	if err == nil || activeRoot == hostRoot || !filepath.IsAbs(raw) {
		return path, err
	}
	// Only an absolute path whose own spelling is inside the host workspace
	// is rebased. Checking after symlink resolution would let a path spelling
	// inside the shadow (or another tree) that links back into the host be
	// mistaken for a host path and redirected into the shadow.
	if !absolutePathWithinHost(hostRoot, raw) {
		return "", err
	}
	hostPath, hostErr := resolvePath(hostRoot, raw)
	if hostErr != nil {
		return "", err
	}
	rel, relErr := filepath.Rel(hostRoot, hostPath)
	if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", err
	}
	return resolvePath(activeRoot, rel)
}

// absolutePathWithinHost reports whether an absolute path is spelled inside
// the host root, accepting both the root's original spelling and its physical
// symlink-resolved spelling (macOS /var vs /private/var). Symlink and
// traversal containment is still enforced afterwards by resolvePath.
func absolutePathWithinHost(hostRoot, raw string) bool {
	cleaned := filepath.Clean(raw)
	rootAbs, err := filepath.Abs(hostRoot)
	if err != nil {
		return false
	}
	if withinRoot(filepath.Clean(rootAbs), cleaned) {
		return true
	}
	resolvedRoot, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return false
	}
	return withinRoot(resolvedRoot, cleaned)
}

func resolvePath(root, path string) (string, error) {
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve working directory %q: %w", root, err)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	cleaned := filepath.Clean(path)

	// pending holds the trailing segments that do not exist yet, nearest-last.
	var pending string
	current := cleaned
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			final := resolved
			if pending != "" {
				final = filepath.Join(resolved, pending)
			}
			// Checking containment after resolution is what makes a symlink
			// escape impossible: the resolved prefix is authoritative.
			if !withinRoot(resolvedRoot, final) {
				return "", fmt.Errorf("path %q escapes the working directory", path)
			}
			// Keep the workspace's original spelling for callers. On macOS,
			// /var is commonly a symlink to /private/var; returning the
			// canonical spelling would make an in-root result look outside
			// the root to callers that compare lexical paths.
			rel, err := filepath.Rel(resolvedRoot, final)
			if err != nil {
				return "", fmt.Errorf("relativize resolved path %q: %w", final, err)
			}
			return filepath.Join(root, rel), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}

		parent := filepath.Dir(current)
		if parent == current {
			// Reached the filesystem root without resolving anything.
			return "", fmt.Errorf("resolve path: no existing ancestor of %q", cleaned)
		}
		if pending == "" {
			pending = filepath.Base(current)
		} else {
			pending = filepath.Join(filepath.Base(current), pending)
		}
		current = parent
	}
}

// withinRoot reports whether an absolute path is inside root.
func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// projectStateDirs are the workspace-local directories where the runtime
// persists its own state: ohgo task state and agent-tx transaction shadows.
// They are runtime state, not project source: a model that reads them spends
// turns re-deriving context the runtime already injected, and agent-tx shadow
// copies would otherwise duplicate every source file.
var projectStateDirs = []string{".ohgo", ".agent-tx"}

// isProjectState reports whether an absolute, resolved path is inside one of
// the workspace's own state directories. Only the workspace root is state; a
// nested directory that happens to share the name is ordinary project content.
func isProjectState(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	for _, dir := range projectStateDirs {
		if rel == dir || strings.HasPrefix(rel, dir+"/") {
			return true
		}
	}
	return false
}

// projectStateRefusal is the shared policy response for a model attempting to
// read or search OHGO's own runtime state. The objective and progress are
// already projected into context; an empty workspace creation task needs a
// direct path to writing project files, not an invitation to inspect metadata.
func projectStateRefusal(raw string) agent.Result {
	return targetError("%s is this run's own task state (objective, plan, progress), not project source; "+
		"it is already in your context and must not be read or searched. "+
		"Do not inspect .ohgo: list the workspace if you need existing files, or create/write the requested project files directly.", raw)
}

// checkCancelled reports a uniform error when the context is done, so every
// tool aborts the same way instead of returning a partial result.
func checkCancelled(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("cancelled: %w", err)
	}
	return nil
}
