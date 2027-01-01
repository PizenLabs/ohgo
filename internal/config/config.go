// Package config loads and saves ohgo settings.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/PizenLabs/ohgo/internal/state"
)

// ErrNotFound means no configuration file exists at the expected location.
var ErrNotFound = errors.New("config: not found")

// Role names a model profile: which model, and optionally which thinking
// effort, serves a particular purpose.
//
// ASK, FUZZ and BUILD correspond to the three execution authorities
// (workspace.Workspace); SUP, COMMIT and RESEARCH are model roles with no
// authority of their own. The role vocabulary lives here because a role is a
// configuration concept — "which model serves this purpose" — not a runtime
// boundary.
type Role string

// The six roles. The first three mirror the workspaces; the rest are
// deliberately not workspaces (a role must never be mistaken for an
// authority).
const (
	// RoleAsk is the read-only reasoning role.
	RoleAsk Role = "ask"
	// RoleFuzz is the exploratory role.
	RoleFuzz Role = "fuzz"
	// RoleBuild is the mutation-authority role.
	RoleBuild Role = "build"
	// RoleSup is the ephemeral support role (not a workspace).
	RoleSup Role = "sup"
	// RoleCommit is the commit-authoring role (not a workspace).
	RoleCommit Role = "commit"
	// RoleResearch is the read-only auxiliary model used by specialized
	// subagents (research, critique, ideation). It carries no authority: the
	// child's tool set still decides what it can observe.
	RoleResearch Role = "research"
)

// RoleNames returns every role in canonical display order.
func RoleNames() []Role {
	return []Role{RoleAsk, RoleFuzz, RoleBuild, RoleSup, RoleCommit, RoleResearch}
}

// NormalizeRole lowercases and trims a role name for lookup, so "BUILD" and
// " build " address the same profile.
func NormalizeRole(name string) Role {
	return Role(strings.ToLower(strings.TrimSpace(name)))
}

// ValidRole reports whether name is a known role.
func ValidRole(name Role) bool {
	switch name {
	case RoleAsk, RoleFuzz, RoleBuild, RoleSup, RoleCommit, RoleResearch:
		return true
	}
	return false
}

// Profile is one role's durable model selection.
//
// A profile is deliberately a value, not a pointer: an absent role is the zero
// Profile and falls through to the next precedence layer, which is the same
// meaning as an empty field.
type Profile struct {
	// Model is the "provider/id" reference bound to the role. Empty means the
	// role inherits the next layer (legacy workspace override, then global).
	Model string `json:"model,omitempty"`
	// Effort is the thinking effort level for the role. Empty with Auto
	// false means the global ReasoningEffort applies. It is only meaningful
	// when the bound model actually exposes that effort; it is stored
	// verbatim and validated against catalog metadata at the seam that owns
	// that knowledge.
	Effort string `json:"effort,omitempty"`
	// Auto selects the thinking effort from the work's demand instead of a
	// fixed level. It is a role mode, not an effort name: Auto and Effort are
	// mutually exclusive, and an explicit level clears Auto. This is distinct
	// from an empty Effort, which inherits the global policy.
	Auto bool `json:"auto,omitempty"`
}

// UserDefaults is the machine-global human-defaults layer.
//
// It is not a project worker identity: a worker belongs to a project, and the
// authoritative value lives in `<project>/.ohgo/project.yml`. Its Name is a
// convenience default the initialization gate may offer when it asks for the
// project worker name; the confirmed value is persisted project-locally.
// Nothing in the initialization flow writes this field. It is never an
// authorization credential and is never sent to providers.
type UserDefaults struct {
	// Name is the machine-wide default display name. Empty means unset.
	Name string `json:"name,omitempty"`
}

// Theme preferences. The stored value is a preference, never an effective
// appearance: "auto" follows the system and is resolved at render time.
const (
	// ThemeAuto follows the system appearance and is the default.
	ThemeAuto = "auto"
	// ThemeDark forces the Midnight Slate appearance.
	ThemeDark = "dark"
	// ThemeLight forces the Warm Porcelain appearance.
	ThemeLight = "light"
	// DefaultThemePreference is what an unset or invalid preference resolves
	// to. Auto keeps a new installation aligned with its environment.
	DefaultThemePreference = ThemeAuto
)

// NormalizeThemePreference maps a stored value to a known preference.
//
// Unknown and empty values degrade to Auto rather than failing or silently
// pinning a palette: the user asked for no choice, so following the system is
// the deterministic reading of that state.
func NormalizeThemePreference(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case ThemeDark:
		return ThemeDark
	case ThemeLight:
		return ThemeLight
	case ThemeAuto:
		return ThemeAuto
	}
	return DefaultThemePreference
}

// Settings is the user-facing configuration.
//
// Every field is optional: a zero Settings is a valid configuration that uses
// the built-in defaults.
type Settings struct {
	// UserDefaults holds machine-wide human defaults. The JSON key stays
	// "identity" so settings written by an earlier build remain readable; the
	// value is only ever a suggested default, never a project's worker
	// identity.
	UserDefaults UserDefaults `json:"identity,omitempty"`
	// Model is the default model as "provider/id", e.g. "anthropic/claude-sonnet-4-5".
	Model string `json:"model,omitempty"`
	// Models maps a workspace name ("ask", "fuzz", "build") to a
	// "provider/id" override for that authority. A workspace with no entry
	// falls back to Model, so configuring one workspace does not require
	// configuring all three (§11, §12, I7).
	//
	// It predates Roles and remains the legacy read path: a file that only
	// sets Models still resolves exactly as before. New writes go to Roles.
	Models map[string]string `json:"models,omitempty"`
	// Roles maps a role name to its model profile. It is the model-control
	// plane's durable store and the canonical place interactive /model
	// changes land. A role with no entry falls back to Models (legacy
	// workspace overrides), then Model.
	Roles map[string]Profile `json:"roles,omitempty"`
	// Endpoints declares user-owned OpenAI-compatible providers: local
	// servers, internal gateways, and hosted services without a bundled
	// transport. The map key is the provider half of a "<key>/<model>"
	// reference. See Endpoint for why the facts are explicit.
	Endpoints map[string]Endpoint `json:"endpoints,omitempty"`
	// MaxTokens caps each completion.
	MaxTokens int `json:"maxTokens,omitempty"`
	// VerificationBoundaryTurns caps turns spent waiting for a required check
	// after a change. Zero uses the built-in default (3 turns). A smaller bound
	// stops an environment-blocked verification loop sooner; a larger bound
	// gives an expensive check more attempts.
	VerificationBoundaryTurns int `json:"verificationBoundaryTurns,omitempty"`
	// FinalSyntax configures the completion-time source syntax check. Absence
	// keeps external JS/TS fallbacks disabled; compiled tree-sitter checks and
	// Go/JSON parsing remain automatic.
	FinalSyntax *FinalSyntaxSettings `json:"finalSyntax,omitempty"`
	// Reasoning enables extended thinking by default.
	Reasoning bool `json:"reasoning,omitempty"`
	// ReasoningEffort is the default effort level.
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	// Approvals maps a tool name to its approval policy.
	Approvals map[string]string `json:"approvals,omitempty"`
	// AutoApprove lists the tools that never prompt.
	AutoApprove []string `json:"autoApprove,omitempty"`
	// SystemPrompt is appended to the built-in system prompt.
	SystemPrompt string `json:"systemPrompt,omitempty"`
	// Theme stores the appearance preference: "auto" (default, follow the
	// system), "dark", or "light". The effective palette is resolved by the
	// renderer; this field is never overwritten with the currently resolved
	// value. Any other value behaves as auto, so a typo follows the system
	// rather than pinning an unrelated palette.
	Theme string `json:"theme,omitempty"`
	// TaskRail enables the contextual task rail for execution tasks with open
	// todos. Absence means enabled; the rail still stays hidden until such a
	// task is open.
	TaskRail *bool `json:"taskRail,omitempty"`
	// Cleanup configures session retention. Absence keeps automatic pruning
	// off and retains the default number of recent sessions for manual runs.
	Cleanup *CleanupSettings `json:"cleanup,omitempty"`
	// Mouse selects how the full-screen UI receives the wheel.
	//
	// "report" (the default) asks the terminal for minimal SGR mouse events
	// (?1000 + ?1006), so the wheel works in native terminals, tmux, and SSH.
	// The cost is the terminal's own selection: drag-select needs a modifier
	// (Shift, or Option on macOS).
	//
	// "select" never requests mouse reporting, so the terminal keeps text
	// selection and drag-copy; the wheel reaches the UI through alternate
	// scroll mode (1007), which terminals that do not implement it — and
	// multiplexers such as tmux, which consume the wheel for their own
	// copy-mode — never provide.
	//
	// Any other value behaves as "select", so a typo keeps copy working.
	Mouse string `json:"mouse,omitempty"`
	// Search configures external search providers. Absence disables search;
	// presence with no providers is a configuration error surfaced by the
	// tool builder rather than a silent no-op.
	Search *SearchSettings `json:"search,omitempty"`
	// MCP configures external MCP servers. Absence disables the MCP tools.
	MCP *MCPSettings `json:"mcp,omitempty"`
	// Browser configures the bounded read/navigation browser. Absence
	// disables the browser tool.
	Browser *BrowserSettings `json:"browser,omitempty"`
	// Compaction configures context reduction. A nil pointer means "use the
	// built-in defaults", which is distinct from "disabled".
	Compaction *Compaction `json:"compaction,omitempty"`
	// Update controls automatic release observation. Absence means enabled:
	// the check is local-first, background, and never installs anything.
	Update *UpdateSettings `json:"update,omitempty"`
	// IntelligentSuggestions selects the adaptive next-step suggestion mode:
	// "off", "auto" (default; turns that executed something), or "always".
	// Any other value behaves as auto, so a typo does not silently disable a
	// feature whose cost the user also controls through the SUP role.
	IntelligentSuggestions string `json:"intelligentSuggestions,omitempty"`
	// SandboxIsolation confines BUILD shell commands to writes inside the
	// workspace root plus the documented temporary and build-cache directories,
	// using the platform's OS sandbox. It defaults to false so the historical
	// BUILD shell behaviour is unchanged. Read-only authority is enforced with
	// the read-only sandbox regardless of this setting. On a platform without
	// an enforceable boundary the command is refused rather than run unguarded.
	SandboxIsolation bool `json:"sandboxIsolation,omitempty"`
	// AgentTx routes shell execution through the external `agent-tx` (`tx`)
	// CLI: `tx run --json` executes in a shadow workspace and returns the
	// schema_version 1 receipt. It defaults to disabled so a missing binary
	// never changes shell behaviour.
	AgentTx *AgentTxSettings `json:"agentTx,omitempty"`
	// Security configures control-plane security boundaries. Absence keeps
	// the safe defaults: the model secret boundary is enabled and redacts.
	Security *SecuritySettings `json:"security,omitempty"`
}

// Agent-tx task-selection policies. Selection and Mode answer different
// questions: Selection chooses which turns use the agent-tx boundary, while
// Mode decides how a missing or broken tx binary behaves for a selected turn.
const (
	// AgentTxSelectionDisabled keeps every shell command on the native path.
	AgentTxSelectionDisabled = "disabled"
	// AgentTxSelectionAuto evaluates once at run start: read-only/explanation
	// turns and narrow single-file edits stay native, while multi-file changes
	// and script-driven batch mutations run in a shadow transaction.
	AgentTxSelectionAuto = "auto"
	// AgentTxSelectionEnabled routes every selected turn through agent-tx.
	AgentTxSelectionEnabled = "enabled"
)

// NormalizeAgentTxSelection maps a stored task-selection policy to a known
// value. Unknown and empty values degrade to disabled: agent-tx is opt-in and
// a typo must never widen the execution boundary.
func NormalizeAgentTxSelection(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case AgentTxSelectionAuto:
		return AgentTxSelectionAuto
	case AgentTxSelectionEnabled:
		return AgentTxSelectionEnabled
	default:
		return AgentTxSelectionDisabled
	}
}

// FinalSyntaxSettings configures host-side parser checks at completion.
//
// ExternalJSFallback is opt-in and only matters when the compiled tree-sitter
// JS/TS adapters are unavailable (for example a non-cgo build). When enabled,
// ohgo runs node --check for JavaScript and tsc --noEmit for TypeScript only
// if the binary is discoverable; a missing binary is skipped, never treated as
// a syntax failure. Per-edit refusal is unchanged.
type FinalSyntaxSettings struct {
	ExternalJSFallback bool `json:"externalJSFallback,omitempty"`
}

// AgentTxSettings configures the opt-in agent-tx execution boundary.
//
// The shell tool invokes the configured binary as `tx run --json` and consumes
// the returned receipt. Selection is the task-selection policy (disabled,
// auto, or enabled); the legacy Enabled boolean remains readable so an older
// settings file still resolves to the same on/off boundary. Binary defaults to
// "tx" when a policy may use the boundary. Policy and Backend are passed
// through verbatim when set.
//
// Mode selects the missing-binary contract: "auto" (default) falls back
// silently to the native shell when tx cannot be resolved, while "strict"
// fails closed if tx is missing or broken. AutoApply opts into applying shadow
// changes to the host with `tx commit`; it defaults to false, which leaves
// workspace changes in an active transaction for an explicit human apply.
type AgentTxSettings struct {
	// Selection is the tri-state task-selection policy. When unset, the
	// legacy Enabled boolean is consulted; no legacy value means disabled.
	Selection string `json:"selection,omitempty"`
	// Enabled is the pre-selection boolean, kept for backwards-compatible
	// reads. New writes store Selection and clear this field.
	Enabled   *bool  `json:"enabled,omitempty"`
	Binary    string `json:"binary,omitempty"`
	Policy    string `json:"policy,omitempty"`
	Backend   string `json:"backend,omitempty"`
	Mode      string `json:"mode,omitempty"`
	AutoApply bool   `json:"autoApply,omitempty"`
}

// SelectionPolicy resolves the task-selection policy, accepting the legacy
// enabled boolean when no explicit selection was stored.
func (s *AgentTxSettings) SelectionPolicy() string {
	if s == nil {
		return AgentTxSelectionDisabled
	}
	if value := strings.ToLower(strings.TrimSpace(s.Selection)); value != "" {
		return NormalizeAgentTxSelection(value)
	}
	if s.Enabled != nil && *s.Enabled {
		return AgentTxSelectionEnabled
	}
	return AgentTxSelectionDisabled
}

// IsEnabled reports whether agent-tx execution was explicitly enabled. Auto
// resolves per turn at run start, so it is not "enabled" here.
func (s *AgentTxSettings) IsEnabled() bool {
	return s.SelectionPolicy() == AgentTxSelectionEnabled
}

// IsAuto reports whether task selection is evaluated per run.
func (s *AgentTxSettings) IsAuto() bool {
	return s.SelectionPolicy() == AgentTxSelectionAuto
}

// IsStrict reports whether a missing or broken tx binary must fail closed.
func (s *AgentTxSettings) IsStrict() bool {
	return s != nil && strings.EqualFold(strings.TrimSpace(s.Mode), "strict")
}

// SecuritySettings groups security boundary configuration.
type SecuritySettings struct {
	// Secrets configures the model-visible secret boundary.
	Secrets *SecretBoundarySettings `json:"secrets,omitempty"`
}

// SecretBoundarySettings configures how detected secrets are exposed.
//
// The boundary is enabled unless explicitly disabled, and the default
// visibility is REDACTED. A raw secret is never exposed by configuration; the
// accepted visibility values are redacted, metadata_only, human_only, and
// blocked. An unknown value resolves to redacted (fail-safe).
type SecretBoundarySettings struct {
	// Enabled turns the secret boundary on or off. Omitted means enabled.
	Enabled *bool `json:"enabled,omitempty"`
	// Visibility names the handling for detected secrets: redacted (default),
	// metadata_only, human_only, or blocked.
	Visibility string `json:"visibility,omitempty"`
}

// SecretBoundaryEnabled reports whether the model secret boundary is active.
// An omitted setting keeps the safe default (enabled).
func (s Settings) SecretBoundaryEnabled() bool {
	if s.Security == nil || s.Security.Secrets == nil || s.Security.Secrets.Enabled == nil {
		return true
	}
	return *s.Security.Secrets.Enabled
}

// SecretBoundaryVisibility returns the configured visibility ceiling, or
// "REDACTED" when unset. The security boundary normalizes unknown values.
func (s Settings) SecretBoundaryVisibility() string {
	if s.Security == nil || s.Security.Secrets == nil {
		return "REDACTED"
	}
	return s.Security.Secrets.Visibility
}

// Suggestion modes. They select when a post-turn suggestion may be requested;
// the SUP role supplies the model and the TUI owns the presentation.
const (
	// SuggestionOff disables the adaptive suggestion request entirely, leaving
	// the ordinary history completion in place.
	SuggestionOff = "off"
	// SuggestionAuto requests a suggestion only after a turn that executed a
	// tool, so a pure answer spends no extra request.
	SuggestionAuto = "auto"
	// SuggestionAlways requests a suggestion after every settled turn.
	SuggestionAlways = "always"
)

// DefaultSuggestionMode is the mode an omitted or unrecognised value resolves
// to. Auto keeps the feature useful without taxing conversational turns.
const DefaultSuggestionMode = SuggestionAuto

// NormalizeSuggestionMode maps a stored value to a known mode.
func NormalizeSuggestionMode(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case SuggestionOff:
		return SuggestionOff
	case SuggestionAlways:
		return SuggestionAlways
	case SuggestionAuto:
		return SuggestionAuto
	default:
		return DefaultSuggestionMode
	}
}

// SuggestionMode resolves the configured adaptive suggestion mode.
func (s Settings) SuggestionMode() string {
	return NormalizeSuggestionMode(s.IntelligentSuggestions)
}

// UpdateSettings configures the background release observation.
//
// It deliberately has no channel, endpoint, or install switch. Installation is
// always an explicit `ohgo update`, and the release source is part of the
// build so a settings file cannot redirect verification.
type UpdateSettings struct {
	// Enabled turns automatic checks on or off. An omitted value is enabled.
	// OHGO_UPDATE_CHECK=off overrides it. The explicit `ohgo update` command
	// is unaffected: a human asking for an update is the authority.
	Enabled *bool `json:"enabled,omitempty"`
}

// CleanupSettings configures transcript retention.
//
// Protection tags are enforced by the session store, not by this structure:
// no retention value can delete a protected session.
type CleanupSettings struct {
	// AutoPrune enables a retention pass at interactive startup. Absence is
	// off, so housekeeping never deletes history without an explicit choice.
	AutoPrune *bool `json:"autoPrune,omitempty"`
	// KeepRecent is the number of unprotected sessions retained besides any
	// protected ones. Zero or negative resolves to DefaultKeepRecent.
	KeepRecent *int `json:"keepRecent,omitempty"`
}

// DefaultKeepRecent is the fallback retention count. It mirrors the session
// store's default so settings and direct `ohgo clean` agree.
const DefaultKeepRecent = 10

// AutoPruneEnabled reports whether startup may prune unprotected sessions.
func (s Settings) AutoPruneEnabled() bool {
	return s.Cleanup != nil && s.Cleanup.AutoPrune != nil && *s.Cleanup.AutoPrune
}

// KeepRecentSessions resolves the configured retention count.
func (s Settings) KeepRecentSessions() int {
	if s.Cleanup == nil || s.Cleanup.KeepRecent == nil || *s.Cleanup.KeepRecent <= 0 {
		return DefaultKeepRecent
	}
	return *s.Cleanup.KeepRecent
}

// SetCleanup records the retention preferences. It allocates the enclosing
// pointer so a caller can persist a first change from a zero Settings value.
func (s *Settings) SetCleanup(autoPrune bool, keepRecent int) {
	if s.Cleanup == nil {
		s.Cleanup = &CleanupSettings{}
	}
	s.Cleanup.AutoPrune = &autoPrune
	s.Cleanup.KeepRecent = &keepRecent
}

// SearchSettings is the external search configuration.
//
// Credentials are named environment variables, never literal values: a
// settings file is readable by other local processes and must never contain a
// secret.
type SearchSettings struct {
	// DefaultProvider is used when the model names none. Empty uses the first
	// configured provider.
	DefaultProvider string `json:"defaultProvider,omitempty"`
	// Providers are the configured search providers.
	Providers []SearchProvider `json:"providers,omitempty"`
}

// SearchProvider configures one external search provider.
type SearchProvider struct {
	// Name is the model-facing provider name.
	Name string `json:"name"`
	// Kind is the wire shape: "brave" or "tavily".
	Kind string `json:"kind"`
	// Endpoint is the provider URL. Production requires https.
	Endpoint string `json:"endpoint"`
	// APIKeyEnv names the environment variable holding the credential.
	APIKeyEnv string `json:"apiKeyEnv,omitempty"`
	// TimeoutSeconds bounds one request.
	TimeoutSeconds int `json:"timeoutSeconds,omitempty"`
	// MaxResults bounds the page size.
	MaxResults int `json:"maxResults,omitempty"`
	// MaxBytes bounds one response body.
	MaxBytes int `json:"maxBytes,omitempty"`
	// Retries is the number of extra bounded attempts.
	Retries int `json:"retries,omitempty"`
}

// MCPSettings is the external MCP configuration.
type MCPSettings struct {
	// Servers are the configured MCP servers.
	Servers []MCPServer `json:"servers,omitempty"`
}

// MCPServer configures one MCP server.
//
// Command and Args are human configuration, never model input. Env passes only
// the named environment variables; the server does not inherit the rest of the
// process environment.
type MCPServer struct {
	Name string `json:"name"`
	// Transport is "stdio" (default) or "streamable-http".
	Transport string   `json:"transport,omitempty"`
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	// URL is the streamable-HTTP endpoint. It is required for that transport.
	URL string `json:"url,omitempty"`
	// HeaderEnv maps an HTTP header name to the environment variable that
	// holds its value. The secret is never stored in configuration.
	HeaderEnv map[string]string `json:"headerEnv,omitempty"`
	// Dir is the child working directory. Empty uses the agent's workspace
	// root, so a repository-aware server starts where the agent is working.
	Dir string   `json:"dir,omitempty"`
	Env []string `json:"env,omitempty"`
	// Trust is human provenance metadata: local, external, or untrusted. It is
	// not authority.
	Trust string `json:"trust,omitempty"`
	// Enabled defaults to true when omitted. A disabled server contributes no
	// capabilities and is never connected.
	Enabled *bool `json:"enabled,omitempty"`
	// Tools is the explicit safety classification: read, execute, interact,
	// mutate, or unknown. A tool not listed is unknown and fails closed.
	Tools map[string]string `json:"tools,omitempty"`
	// Resources optionally bounds readable resource URI prefixes.
	Resources []string `json:"resources,omitempty"`
	// AllowMutation permits execute/interaction/mutation calls at all. It is
	// false by default; authority and human approval still apply when true.
	AllowMutation bool `json:"allowMutation,omitempty"`
	// TimeoutSeconds bounds one JSON-RPC exchange.
	TimeoutSeconds int `json:"timeoutSeconds,omitempty"`
	// CacheTTLSeconds bounds discovery-snapshot reuse.
	CacheTTLSeconds int `json:"cacheTtlSeconds,omitempty"`
	// MaxBytes bounds one response and one exchange's cumulative bytes.
	MaxBytes int `json:"maxBytes,omitempty"`
	// MaxItems bounds content items and discovered capabilities.
	MaxItems int `json:"maxItems,omitempty"`
	// MaxTextChars bounds one tool/resource text result.
	MaxTextChars int `json:"maxTextChars,omitempty"`
	// MaxDepth bounds parsed argument and schema nesting.
	MaxDepth int `json:"maxDepth,omitempty"`
	// MaxArgumentBytes bounds encoded tool arguments.
	MaxArgumentBytes int `json:"maxArgumentBytes,omitempty"`
	// IdleTimeoutSeconds kills an idle server process.
	IdleTimeoutSeconds int `json:"idleTimeoutSeconds,omitempty"`
}

// IsEnabled reports whether the server contributes capabilities. An omitted
// value is enabled so an existing configuration keeps working.
func (s MCPServer) IsEnabled() bool {
	return s.Enabled == nil || *s.Enabled
}

// BrowserSettings bounds the GET browser and the persistent live-browser
// capability.
//
// The GET browser is registered only when this block exists, because it
// needs an explicit host trust decision. The live browser is registered in
// every session: its default target class is a loopback dev server, and a
// public page requires an AllowedHosts entry. The GET browser has no
// interaction surface (a page is fetched only with GET; forms, clicks,
// JavaScript, and non-GET methods fail closed), while the live browser
// drives real browser input under its own approval boundary. See
// docs/architecture/BROWSER_CAPABILITY.md.
type BrowserSettings struct {
	// AllowedHosts is the exact host allowlist. For the GET browser an empty
	// list pins the first host opened. For the live browser an empty list
	// restricts it to loopback dev servers; a listed host may be driven and
	// must resolve to a public (or loopback) address.
	AllowedHosts []string `json:"allowedHosts,omitempty"`
	// MaxNavigations bounds network navigations per session.
	MaxNavigations int `json:"maxNavigations,omitempty"`
	// MaxRedirects bounds redirects per navigation.
	MaxRedirects int `json:"maxRedirects,omitempty"`
	// MaxBytes bounds one response body.
	MaxBytes int `json:"maxBytes,omitempty"`
	// MaxChars bounds extracted page text.
	MaxChars int `json:"maxChars,omitempty"`
	// MaxLinks bounds extracted links.
	MaxLinks int `json:"maxLinks,omitempty"`
	// MaxSessions bounds live sessions.
	MaxSessions int `json:"maxSessions,omitempty"`
	// TimeoutSeconds bounds one request.
	TimeoutSeconds int `json:"timeoutSeconds,omitempty"`
	// SessionTTLSeconds bounds a session's lifetime.
	SessionTTLSeconds int `json:"sessionTtlSeconds,omitempty"`
	// BrowserPath optionally overrides the headless browser binary. Empty
	// uses the standard discovery (env overrides, then PATH candidates).
	BrowserPath string `json:"browserPath,omitempty"`
	// Headed shows a real browser window for the live session so the human can
	// inspect it. Nil means the interactive host decides (headed when a window
	// server is available); false keeps every session headless.
	Headed *bool `json:"headed,omitempty"`
	// AllowLoopback permits the GET browser to reach loopback/private
	// targets. The live browser already defaults to loopback; it refuses
	// private-network addresses even when a host is listed in AllowedHosts.
	// Production leaves this false so the GET browser cannot reach internal
	// services or cloud metadata endpoints.
	AllowLoopback bool `json:"allowLoopback,omitempty"`
}

// Compaction settings as configured by the user.
//
// A nil field means "use the built-in default", which is how a sparse JSON
// document can override one knob without restating the others.
type Compaction struct {
	// Enabled turns compaction on. The built-in default is on.
	Enabled *bool `json:"enabled,omitempty"`
	// Strategy selects how context is reduced.
	Strategy string `json:"strategy,omitempty"`
	// KeepRecent is the number of trailing messages preserved verbatim.
	KeepRecent *int `json:"keepRecent,omitempty"`
	// ThresholdPercent triggers compaction at this fraction of the window.
	ThresholdPercent *float64 `json:"thresholdPercent,omitempty"`
	// MaxContextTokens caps the threshold derived from ThresholdPercent or the
	// window reserve for large-window models. Zero disables the cap; nil uses
	// the built-in evidence-compaction cap.
	MaxContextTokens *int `json:"maxContextTokens,omitempty"`
	// KeepRecentToolResults is the number of trailing tool results retained
	// exactly during deterministic trimming.
	KeepRecentToolResults *int `json:"keepRecentToolResults,omitempty"`
	// ExpectedOutputTokens is the completion budget included in the projected
	// request size. Zero derives it from the window.
	ExpectedOutputTokens *int `json:"expectedOutputTokens,omitempty"`
	// SafetyMarginPercent is held back from the window for estimator error.
	SafetyMarginPercent *float64 `json:"safetyMarginPercent,omitempty"`
	// MonitorPercent is the band where the runtime starts measuring pressure.
	MonitorPercent *float64 `json:"monitorPercent,omitempty"`
	// PreparePercent is the band where a compaction projection is prepared.
	PreparePercent *float64 `json:"preparePercent,omitempty"`
	// MaxAttempts bounds context rewrites in one turn.
	MaxAttempts *int `json:"maxAttempts,omitempty"`
}

// Default returns the built-in settings.
func Default() Settings {
	return Settings{
		// Zero means "use the resolved model's output ceiling". A flat default
		// here would silently cap every model at that value, which truncates a
		// large file write mid-tool-call before the model can split it. The
		// resolved budget is computed per run in cmd/ohgo/resolveMaxTokens.
		MaxTokens:              0,
		Reasoning:              false,
		ReasoningEffort:        "medium",
		Approvals:              map[string]string{},
		Roles:                  map[string]Profile{},
		Theme:                  DefaultThemePreference,
		Compaction:             defaultCompaction(),
		Cleanup:                defaultCleanup(),
		IntelligentSuggestions: DefaultSuggestionMode,
	}
}

// defaultCleanup keeps automatic pruning off while recording the default
// retention count, so an explicit manual run has a stable configured value.
func defaultCleanup() *CleanupSettings {
	autoPrune := false
	keepRecent := DefaultKeepRecent
	return &CleanupSettings{AutoPrune: &autoPrune, KeepRecent: &keepRecent}
}

// defaultCompaction returns the built-in compaction settings.
func defaultCompaction() *Compaction {
	enabled := true
	keepRecent := 8
	threshold := 80.0
	return &Compaction{
		Enabled:          &enabled,
		KeepRecent:       &keepRecent,
		ThresholdPercent: &threshold,
	}
}

// Load reads the configuration file for root.
//
// A missing file is not an error: Default is returned with ErrNotFound so
// callers can distinguish "no config" from "malformed config".
func Load(root string) (Settings, error) {
	path, err := Path(root)
	if err != nil {
		return Default(), err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Default(), ErrNotFound
		}
		return Default(), fmt.Errorf("config: read %s: %w", path, err)
	}

	settings := Default()
	if err := json.Unmarshal(data, &settings); err != nil {
		return settings, fmt.Errorf("config: parse %s: %w", path, err)
	}
	if settings.Approvals == nil {
		settings.Approvals = map[string]string{}
	}
	if settings.Roles == nil {
		settings.Roles = map[string]Profile{}
	}
	return settings, nil
}

// Path returns the configuration file path for root.
//
// The root parameter is vestigial: settings are machine-scoped, so the file is
// always ~/.ohgo/settings.json regardless of which project loaded it. It is
// kept so callers that pass a root keep compiling, but no project-local
// settings file exists.
func Path(root string) (string, error) {
	return state.Path("settings.json")
}

// Dir returns the directory that holds ohgo state.
func Dir() (string, error) {
	return state.Dir()
}

// Save writes settings to the configuration file for root.
//
// The write is atomic: data lands in a temporary file in the same directory and
// is renamed over the destination. A crash or a concurrent reader therefore sees
// either the old file or the new one, never a half-written document — which
// matters because /model rewrites this file while a human may be editing it.
func Save(settings Settings) error {
	path, err := Path("")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("config: create %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("config: encode: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".settings-*.json")
	if err != nil {
		return fmt.Errorf("config: create temp file: %w", err)
	}
	tmpName := tmp.Name()
	// Remove the temp file if anything below fails, so a failed save never
	// leaves droppings in ~/.ohgo.
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("config: write temp file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("config: set mode on temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("config: close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return fmt.Errorf("config: replace %s: %w", path, err)
	}
	return nil
}

// GlobalName returns the trimmed machine-wide default display name, or "" when
// unset.
//
// It is a suggested default for the initialization gate's worker prompt, never
// authoritative project worker identity.
func (s Settings) GlobalName() string {
	return strings.TrimSpace(s.UserDefaults.Name)
}

// ThemePreference resolves the stored theme field to a known preference.
// It is the single parser for the persisted format; the UI must not invent a
// second interpretation of "auto", "dark", or "light".
func (s Settings) ThemePreference() string {
	return NormalizeThemePreference(s.Theme)
}

// TaskRailEnabled reports whether the contextual task rail may appear.
//
// The preference defaults to enabled: an omitted value keeps the rail
// available for execution tasks with open todos. The rail's own lifecycle
// still keeps it hidden when no such task is open.
func (s Settings) TaskRailEnabled() bool {
	return s.TaskRail == nil || *s.TaskRail
}

// ApprovalFor reports the approval policy for a tool.
//
// The explicit AutoApprove list wins over Approvals, and AutoApprove takes
// precedence over a deny so a user can force a tool on without editing the
// per-tool policy map.
func (s Settings) ApprovalFor(tool string) (string, bool) {
	for _, name := range s.AutoApprove {
		if strings.EqualFold(strings.TrimSpace(name), tool) {
			return "allow", true
		}
	}
	policy, ok := s.Approvals[tool]
	return policy, ok
}

// ModelID splits the configured model into provider and id.
//
// It returns ok=false when the value is not in "provider/id" form, so the
// caller can fall back to the default model rather than guessing a provider.
func (s Settings) ModelID() (provider, id string, ok bool) {
	return splitModel(s.Model)
}

// ModelFor returns the effective model reference for a workspace.
//
// Precedence within configuration is workspace-specific, then global default
// (§12). An unknown or unconfigured workspace falls back to the global model,
// so the presence of a workspace-specific model never has to be complete.
func (s Settings) ModelFor(workspace string) (provider, id string, ok bool) {
	if workspace != "" {
		if value, found := s.Models[normalizeWorkspaceKey(workspace)]; found {
			if provider, id, ok := splitModel(value); ok {
				return provider, id, true
			}
		}
	}
	return splitModel(s.Model)
}

// RoleModel returns the effective model reference and thinking effort for a
// role, plus a source label naming which layer won.
//
// Precedence is role profile, then legacy workspace override, then the global
// default. The source label is what lets the UI show the user *why* a role
// resolves the way it does instead of hiding the layering:
//
//	"role"      the roles map carries this role
//	"workspace" the legacy models map carries this role's workspace name
//	"default"   the global model applies
//	"builtin"   nothing configured; the caller falls back to the catalog default
//
// A role entry that carries only an effort contributes that effort while the
// model still resolves through the lower layers, so setting effort alone never
// silently unbinds a model.
func (s Settings) RoleModel(role string) (model, effort, source string) {
	key := strings.ToLower(strings.TrimSpace(role))
	if key != "" {
		if profile, found := s.Roles[key]; found {
			profileEffort := strings.TrimSpace(profile.Effort)
			if model := strings.TrimSpace(profile.Model); model != "" {
				return model, profileEffort, "role"
			}
			// No model on the profile: an effort-only entry keeps its effort
			// while the model resolves through the layers below.
			if m, _, _, ok := s.lowerLayerModel(key); ok {
				return m, profileEffort, "role"
			}
		}
	}
	if model, _, _, ok := s.lowerLayerModel(key); ok {
		if _, found := s.Models[key]; found {
			return model, "", "workspace"
		}
		return model, "", "default"
	}
	return "", "", "builtin"
}

// lowerLayerModel resolves the model below the role layer: the legacy
// workspace override, then the global default.
func (s Settings) lowerLayerModel(key string) (model, provider, id string, ok bool) {
	if key != "" {
		if value, found := s.Models[key]; found {
			if p, i, ok := splitModel(value); ok {
				return value, p, i, true
			}
		}
	}
	if p, i, ok := splitModel(s.Model); ok {
		return s.Model, p, i, true
	}
	return "", "", "", false
}

// AssignRole records a role's model reference and thinking effort.
//
// An empty model leaves the existing model binding untouched, so changing only
// the effort never unbinds a role; an empty effort clears it, returning the
// role to the global default.
func (s *Settings) AssignRole(role, model, effort string) {
	key := strings.ToLower(strings.TrimSpace(role))
	if key == "" {
		return
	}
	if s.Roles == nil {
		s.Roles = map[string]Profile{}
	}
	profile := s.Roles[key]
	if trimmed := strings.TrimSpace(model); trimmed != "" {
		profile.Model = trimmed
	}
	profile.Effort = strings.TrimSpace(effort)
	profile.Auto = false
	s.Roles[key] = profile
}

// AssignAuto records a role's model (when supplied) and marks the role as
// demand-driven. An explicit level and Auto are mutually exclusive, so the
// stored effort is cleared.
func (s *Settings) AssignAuto(role, model string) {
	key := strings.ToLower(strings.TrimSpace(role))
	if key == "" {
		return
	}
	if s.Roles == nil {
		s.Roles = map[string]Profile{}
	}
	profile := s.Roles[key]
	if trimmed := strings.TrimSpace(model); trimmed != "" {
		profile.Model = trimmed
	}
	profile.Effort = ""
	profile.Auto = true
	s.Roles[key] = profile
}

// RoleAuto reports whether the role is explicitly demand-driven.
//
// An inconsistent profile that carries both Auto and a fixed effort is read
// as explicit: the level is the more specific claim and must not be hidden by
// a stale mode bit.
func (s Settings) RoleAuto(role string) bool {
	key := strings.ToLower(strings.TrimSpace(role))
	if key == "" {
		return false
	}
	profile, found := s.Roles[key]
	return found && profile.Auto && strings.TrimSpace(profile.Effort) == ""
}

// SetRoleModel binds a role to a model while preserving its configured effort
// and Auto mode.
//
// It is the switch-a-model path (the plain REPL's /model): changing which model
// answers must not silently clear a thinking effort or a demand mode the user
// chose.
func (s *Settings) SetRoleModel(role, model string) {
	key := strings.ToLower(strings.TrimSpace(role))
	trimmed := strings.TrimSpace(model)
	if key == "" || trimmed == "" {
		return
	}
	if s.Roles == nil {
		s.Roles = map[string]Profile{}
	}
	profile := s.Roles[key]
	profile.Model = trimmed
	s.Roles[key] = profile
}

// normalizeWorkspaceKey lowercases and trims a workspace name for lookup, so
// "ASK" and "ask" address the same model.
func normalizeWorkspaceKey(workspace string) string {
	return strings.ToLower(strings.TrimSpace(workspace))
}

// splitModel parses a "provider/id" reference.
func splitModel(value string) (provider, id string, ok bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", "", false
	}
	provider, id, ok = strings.Cut(value, "/")
	if !ok || provider == "" || id == "" {
		return "", "", false
	}
	return provider, id, true
}
