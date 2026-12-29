package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/execution/mcp"
	"github.com/PizenLabs/ohgo/internal/external/knowledge"
	"github.com/PizenLabs/ohgo/internal/security"
)

// MaxMCPDiscoveryChars bounds one discovery answer published to the model.
const MaxMCPDiscoveryChars = 32_000

// MaxMCPInputSchemaChars bounds one advertised input schema. The model needs
// property names, required fields, and enums; a pathological schema must not
// crowd out the rest of the discovery answer.
const MaxMCPInputSchemaChars = 4096

// MCPManager is the bounded MCP boundary the tools consume. It is an interface
// so tests can assert the exact mode a tool requests without starting a
// subprocess; production supplies *mcp.Manager.
type MCPManager interface {
	Names() []string
	Configured(name string) bool
	Discover(ctx context.Context, name string, meter mcp.Meter) (mcp.Discovery, error)
	Refresh(ctx context.Context, name string, meter mcp.Meter) (mcp.Discovery, error)
	Classify(name, tool string) (mcp.Classification, bool)
	ReadResource(ctx context.Context, name, uri string, meter mcp.Meter) (mcp.ResourceResult, error)
	GetPrompt(ctx context.Context, name, prompt string, args map[string]any, meter mcp.Meter) (mcp.PromptResult, error)
	CallTool(ctx context.Context, name, tool string, args map[string]any, mode mcp.Mode, meter mcp.Meter) (mcp.ToolResult, error)
	Close() error
}

// mcpMeter charges every MCP exchange to the root grant.
//
// Initialization, discovery, schema lookup, and the actual call are separate
// exchanges. Each one is charged and byte-bounded, so a server cannot multiply
// work or flood context through the protocol.
func mcpMeter(ctx agent.Context) mcp.Meter {
	return mcp.Meter{
		Before: func(context.Context, string) (int, error) {
			if err := checkCancelled(ctx.Ctx); err != nil {
				return 0, knowledge.Fail(knowledge.FailureCancelled, false, "mcp call cancelled")
			}
			if err := admitExternal(ctx); err != nil {
				return 0, err
			}
			return externalByteAllowance(ctx, mcp.DefaultMaxBytes)
		},
		After: func(_ context.Context, bytes int) error {
			return chargeExternalBytes(ctx, bytes)
		},
		Progress: func(progress mcp.Progress) {
			if ctx.OnProgress == nil {
				return
			}
			text := strings.TrimSpace(progress.Message)
			if text == "" && progress.Total > 0 {
				text = fmt.Sprintf("%.0f/%.0f", progress.Progress, progress.Total)
			}
			if text == "" {
				return
			}
			text, _ = knowledge.BoundText(text, 240)
			ctx.OnProgress(agent.Result{Text: "mcp: " + singleLine(text)})
		},
	}
}

// MCPListTool discovers configured MCP capabilities.
//
// Discovery is description only. It never grants authority, never changes a
// classification, and never makes a mutating tool callable.
type MCPListTool struct {
	Base
	Manager   MCPManager
	ConfigErr string
}

// NewMCPListTool returns the discovery tool.
func NewMCPListTool(manager MCPManager) *MCPListTool {
	tool := &MCPListTool{Manager: manager}
	tool.Base = NewBase("mcp_list",
		"List the tools, resources, and prompt templates a configured MCP "+
			"server advertises, with each stable server:capability identity, "+
			"the runtime's explicit read/execute/interact/mutate/unknown "+
			"classification, each tool's bounded input schema, and the "+
			"server's own usage instructions. Use the schema to build "+
			"mcp_read arguments. Discovery is not authorization: an advertised "+
			"capability is not a permitted one, and an unknown classification "+
			"fails closed. This tool starts the configured server process or "+
			"connects to its URL; both are human configuration, never model "+
			"input.",
		map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"server": map[string]any{
					"type":      "string",
					"minLength": 1,
					"description": "Configured server name; omitted lists every " +
						"configured server.",
				},
				"schema": map[string]any{
					"type": "string",
					"enum": []string{"summary", "full", "none"},
					"description": "Input-schema detail: summary (default) keeps " +
						"required fields, types, enums and bounds; full adds the " +
						"server's property descriptions; none omits schemas.",
				},
				"refresh": map[string]any{
					"type": "boolean",
					"description": "Bypass the capability cache and observe the " +
						"server again.",
				},
			},
		},
		agent.Approval{Tier: agent.TierRead, Reason: "lists a configured MCP server's advertised capabilities"},
	)
	// Configured keeps the tool in the candidate surface for ordinary tasks.
	// Without it, task-shape narrowing hides every MCP capability unless the
	// prompt happens to ask for web knowledge, which makes a repository
	// intelligence server unusable for normal code questions.
	tool.SetActionClasses(agent.ActionExternal, agent.ActionConfigured)
	return tool
}

// SecurityCapability implements agent.CapabilityNamer.
func (t *MCPListTool) SecurityCapability() security.Capability {
	return security.CapabilityExternalMCPRead
}

// ExternalCapability implements ExternalCapabilityReporter.
func (t *MCPListTool) ExternalCapability() bool { return true }

// ConfigError reports the build-time MCP configuration failure, if any.
func (t *MCPListTool) ConfigError() string { return t.ConfigErr }

// Execute implements agent.Tool.
func (t *MCPListTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	started := time.Now()
	return withAudit(t.execute(ctx, args), started, ctx)
}

// execute performs discovery and returns an unaudited result.
func (t *MCPListTool) execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return externalCancelledResult(ctx, map[string]any{"capability": string(knowledge.CapabilityMCPDiscovery)})
	}
	if err := validateClosedArgs(args, "server", "schema", "refresh"); err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	if t.Manager == nil {
		return externalFailureResult(mcpNotConfigured(t.ConfigErr), nil)
	}
	server, err := strArg(args, "server", "")
	if err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	schemaMode, err := strArg(args, "schema", "summary")
	if err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	switch schemaMode {
	case "", "summary":
		schemaMode = "summary"
	case "full", "none":
	default:
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false,
			"schema must be summary, full, or none"), nil)
	}
	refresh, err := boolArg(args, "refresh", false)
	if err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	names := t.Manager.Names()
	if strings.TrimSpace(server) != "" {
		if !t.Manager.Configured(server) {
			return externalFailureResult(knowledge.Fail(knowledge.FailureNotConfigured, false,
				"mcp server %q is not configured", server), nil)
		}
		names = []string{server}
	}
	details := map[string]any{
		"capability":         string(knowledge.CapabilityMCPDiscovery),
		"operation":          string(knowledge.OpRead),
		"discovery_only":     true,
		"grants_authority":   false,
		"configured_servers": len(names),
	}
	meter := mcpMeter(ctx)
	body := &strings.Builder{}
	total := 0
	failures := 0
	truncated := false
	truncationReason := ""
	for _, name := range names {
		if err := checkCancelled(ctx.Ctx); err != nil {
			return externalCancelledResult(ctx, details)
		}
		var discovery mcp.Discovery
		var err error
		if refresh {
			discovery, err = t.Manager.Refresh(ctx.Ctx, name, meter)
		} else {
			discovery, err = t.Manager.Discover(ctx.Ctx, name, meter)
		}
		if err != nil {
			failures++
			if ctx.Ctx.Err() != nil {
				return externalErrorResult(ctx, err, details)
			}
			var failure knowledge.Failure
			if !errors.As(err, &failure) {
				failure = knowledge.Fail(knowledge.FailureUnavailable, true, "%v", err)
			}
			message, _ := knowledge.BoundText(failure.Message, 500)
			fmt.Fprintf(body, "server: %s\ndiscovery: failed (%s)\n",
				name, failure.Class)
			if strings.TrimSpace(message) != "" {
				fmt.Fprintf(body, "reason: %s\n", singleLine(message))
			}
			body.WriteString("\n")
			continue
		}
		capabilities := discovery.Capabilities
		// Tools first even if the manager returned an older ordering. A
		// truncated excerpt must expose callable contracts before prompts.
		ordered := make([]mcp.Capability, 0, len(capabilities))
		for _, want := range []mcp.CapabilityKind{mcp.KindTool, mcp.KindResource, mcp.KindPrompt} {
			for _, capability := range capabilities {
				if capability.Kind == want {
					ordered = append(ordered, capability)
				}
			}
		}
		for _, capability := range capabilities {
			switch capability.Kind {
			case mcp.KindTool, mcp.KindResource, mcp.KindPrompt:
				continue
			}
			ordered = append(ordered, capability)
		}
		capabilities = ordered
		truncated = truncated || discovery.Truncated
		if discovery.Truncated && truncationReason == "" {
			truncationReason = discovery.Reason
		}
		total += len(capabilities)
		fmt.Fprintf(body, "server: %s\ndisclosed: %d\n", name, len(capabilities))
		if discovery.CacheHit {
			body.WriteString("cache: hit\n")
		}
		if discovery.Truncated {
			fmt.Fprintf(body, "truncated: true (%s)\n", discovery.Reason)
		}
		if discovery.Instructions != "" {
			instructions, _ := knowledge.BoundText(discovery.Instructions, 8000)
			fmt.Fprintf(body, "instructions:\n%s\n", strings.TrimRight(instructions, "\n"))
		}
		// A compact index keeps every callable name and its required arguments
		// visible even when the detailed schemas are excerpted downstream.
		if len(capabilities) > 0 {
			body.WriteString("capability_index:\n")
			for _, capability := range capabilities {
				if capability.Kind != mcp.KindTool {
					continue
				}
				fmt.Fprintf(body, "  - tool: %s(%s)\n",
					singleLine(capability.Name), requiredArgs(capability.SchemaRaw))
			}
			for _, capability := range capabilities {
				if capability.Kind != mcp.KindPrompt {
					continue
				}
				fmt.Fprintf(body, "  - prompt: %s\n", singleLine(capability.Name))
			}
		}
		for _, capability := range capabilities {
			authority := capability.Authority
			if authority == "" {
				authority = capability.Classification.Authority()
			}
			trust := capability.Trust
			if trust == "" {
				trust = mcp.TrustUntrusted
			}
			fmt.Fprintf(body, "  - kind: %s\n", capability.Kind)
			id, _ := knowledge.BoundText(singleLine(capability.ID()), 300)
			name, _ := knowledge.BoundText(singleLine(capability.Name), 200)
			fmt.Fprintf(body, "    id: %s\n", id)
			fmt.Fprintf(body, "    name: %s\n", name)
			fmt.Fprintf(body, "    classification: %s\n", capability.Classification)
			fmt.Fprintf(body, "    authority: %s\n", authority)
			fmt.Fprintf(body, "    trust: %s\n", trust)
			if capability.URI != "" {
				uri, _ := knowledge.BoundText(singleLine(capability.URI), 300)
				fmt.Fprintf(body, "    uri: %s\n", uri)
			}
			if capability.MIMEType != "" {
				mime, _ := knowledge.BoundText(singleLine(capability.MIMEType), 100)
				fmt.Fprintf(body, "    mime_type: %s\n", mime)
			}
			if capability.Description != "" {
				description, _ := knowledge.BoundText(capability.Description, 300)
				fmt.Fprintf(body, "    description: %s\n", singleLine(description))
			}
			if schemaMode != "none" && len(capability.SchemaRaw) > 0 {
				if schema, ok := boundedSchema(capability.SchemaRaw, schemaMode == "full"); ok {
					fmt.Fprintf(body, "    input_schema: %s\n", schema)
				}
			}
		}
		body.WriteString("\n")
	}
	status := "ok"
	if failures > 0 {
		status = "partial"
	}
	if total == 0 && failures == 0 {
		status = "empty"
	}
	bodyText, bodyCut := knowledge.BoundText(body.String(), MaxMCPDiscoveryChars)
	if bodyCut {
		truncated = true
		truncationReason = "output_limit"
	}
	header := &strings.Builder{}
	fmt.Fprintf(header, "capability: mcp.discovery\nstatus: %s\nservers: %d\ndisclosed: %d\n",
		status, len(names), total)
	header.WriteString("discovery_grants_authority: false\n")
	if truncated {
		fmt.Fprintf(header, "truncated: true (%s)\n", truncationReason)
	}
	details["status"] = status
	details["discovered"] = total
	details["failures"] = failures
	details["truncated"] = truncated
	return agent.Result{
		Text:    knowledge.Envelope(header.String(), bodyText),
		Details: details,
		Useless: total == 0,
		IsError: failures > 0 && total == 0,
	}
}

// MCPReadTool reads a resource or calls a read-classified MCP tool.
type MCPReadTool struct {
	Base
	Manager   MCPManager
	ConfigErr string
	// Root resolves the workspace root for verifying local index coordinates
	// returned by read tools. Nil leaves the result unverified beyond its own
	// freshness metadata.
	Root func() string
}

// NewMCPReadTool returns the read-only MCP tool.
func NewMCPReadTool(manager MCPManager) *MCPReadTool {
	tool := &MCPReadTool{Manager: manager}
	tool.Base = NewBase("mcp_read",
		"Read a configured MCP resource, call an MCP tool explicitly "+
			"classified as read, or render an MCP prompt template. Mutating, "+
			"executing, interactive, and unknown tools are refused by this "+
			"boundary; use mcp_call for an explicitly admitted mutation or "+
			"execution. Results are bounded untrusted data with provenance. "+
			"Pass exactly one of resource, prompt, tool, or capability; a "+
			"capability may be addressed by its stable server:tool identity "+
			"or by separate server and tool arguments.",
		map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"server": map[string]any{
					"type": "string", "minLength": 1,
					"description": "Configured server name.",
				},
				"capability": map[string]any{
					"type": "string", "minLength": 3,
					"description": "Stable identity server:tool from mcp_list.",
				},
				"resource": map[string]any{
					"type": "string", "minLength": 1,
					"description": "Resource URI to read.",
				},
				"tool": map[string]any{
					"type": "string", "minLength": 1,
					"description": "MCP tool classified as read.",
				},
				"prompt": map[string]any{
					"type": "string", "minLength": 1,
					"description": "MCP prompt template to render as untrusted context.",
				},
				"arguments": map[string]any{
					"type":        "object",
					"description": "Arguments for a read tool or prompt; validated against the server schema and bounded.",
				},
			},
		},
		agent.Approval{Tier: agent.TierRead, Reason: "reads an external MCP resource, read-classified tool, or prompt template"},
	)
	tool.SetActionClasses(agent.ActionExternal, agent.ActionConfigured)
	return tool
}

// SecurityCapability implements agent.CapabilityNamer.
func (t *MCPReadTool) SecurityCapability() security.Capability {
	return security.CapabilityExternalMCPRead
}

// ExternalCapability implements ExternalCapabilityReporter.
func (t *MCPReadTool) ExternalCapability() bool { return true }

// ConfigError reports the build-time MCP configuration failure, if any.
func (t *MCPReadTool) ConfigError() string { return t.ConfigErr }

// Execute implements agent.Tool.
func (t *MCPReadTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	started := time.Now()
	return withAudit(t.execute(ctx, args), started, ctx)
}

// execute performs a read and returns an unaudited result.
func (t *MCPReadTool) execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return externalCancelledResult(ctx, map[string]any{"capability": string(knowledge.CapabilityMCPReadTool)})
	}
	if err := validateClosedArgs(args, "server", "capability", "resource", "tool", "prompt", "arguments"); err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	if t.Manager == nil {
		return externalFailureResult(mcpNotConfigured(t.ConfigErr), nil)
	}
	server, err := strArg(args, "server", "")
	if err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	resource, err := strArg(args, "resource", "")
	if err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	prompt, err := strArg(args, "prompt", "")
	if err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	toolName, err := strArg(args, "tool", "")
	if err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	capability, err := strArg(args, "capability", "")
	if err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	if strings.TrimSpace(capability) != "" {
		if strings.TrimSpace(toolName) != "" {
			return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false,
				"capability and tool are mutually exclusive"), nil)
		}
		capServer, capTool, ok := splitCapability(capability)
		if !ok {
			return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false,
				"capability must be server:tool, for example github:search_code"), nil)
		}
		if strings.TrimSpace(server) != "" && strings.TrimSpace(server) != capServer {
			return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false,
				"capability server conflicts with the server argument"), nil)
		}
		server, toolName = capServer, capTool
	}
	targets := 0
	if strings.TrimSpace(resource) != "" {
		targets++
	}
	if strings.TrimSpace(prompt) != "" {
		targets++
	}
	if strings.TrimSpace(toolName) != "" {
		targets++
	}
	if targets != 1 {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false,
			"exactly one of resource, prompt, tool, or capability is required"), nil)
	}
	if strings.TrimSpace(server) == "" {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "server is required"), nil)
	}
	arguments, err := objectArg(args, "arguments")
	if err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	if strings.TrimSpace(resource) != "" && len(arguments) > 0 {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false,
			"arguments apply only to a tool or prompt"), nil)
	}
	meter := mcpMeter(ctx)
	if strings.TrimSpace(resource) != "" {
		requestID := knowledge.Hash("mcp-resource\x00" + server + "\x00" + resource)
		details := mcpDetails(server, knowledge.CapabilityMCPResource, resource, requestID)
		details["id"] = mcpID(server, "resource/"+resource)
		details["classification"] = string(mcp.ClassRead)
		details["authority"] = string(mcp.AuthorityRead)
		result, err := t.Manager.ReadResource(ctx.Ctx, server, resource, meter)
		if err != nil {
			return externalErrorResult(ctx, err, details)
		}
		return publishMCPResource(ctx, details, requestID, server, result)
	}
	if strings.TrimSpace(prompt) != "" {
		requestID := knowledge.Hash("mcp-prompt\x00" + server + "\x00" + prompt)
		details := mcpDetails(server, knowledge.CapabilityMCPPrompt, prompt, requestID)
		details["id"] = mcpID(server, "prompt/"+prompt)
		details["classification"] = string(mcp.ClassRead)
		details["authority"] = string(mcp.AuthorityRead)
		result, err := t.Manager.GetPrompt(ctx.Ctx, server, prompt, arguments, meter)
		if err != nil {
			return externalErrorResult(ctx, err, details)
		}
		return publishMCPPrompt(ctx, details, requestID, server, prompt, result)
	}
	requestID := knowledge.Hash("mcp-tool\x00" + server + "\x00" + toolName)
	details := mcpDetails(server, knowledge.CapabilityMCPReadTool, toolName, requestID)
	details["id"] = mcpID(server, toolName)
	details["classification"] = string(mcp.ClassRead)
	details["authority"] = string(mcp.AuthorityRead)
	result, err := t.Manager.CallTool(ctx.Ctx, server, toolName, arguments, mcp.ModeRead, meter)
	if err != nil {
		return externalErrorResult(ctx, err, details)
	}
	return publishMCPTool(ctx, details, requestID, server, toolName, knowledge.CapabilityMCPReadTool, result, mcpRoot(t.Root))
}

// MCPCallTool performs an explicitly admitted MCP interaction or mutation.
type MCPCallTool struct {
	Base
	Manager   MCPManager
	ConfigErr string
	// Root resolves the workspace root for verifying local index coordinates
	// returned by call tools. Nil leaves the result unverified beyond its own
	// freshness metadata.
	Root func() string
}

// NewMCPCallTool returns the mutation-boundary MCP tool.
func NewMCPCallTool(manager MCPManager) *MCPCallTool {
	tool := &MCPCallTool{Manager: manager}
	tool.Base = NewBase("mcp_call",
		"Call a configured MCP tool explicitly classified as execute, interact, "+
			"or mutate. This boundary is unavailable in a read-only authority, "+
			"requires an explicit server configuration, and prompts for approval. "+
			"A tool classified read, unknown, or unclassified is refused. The "+
			"call may run a remote operation or change external state; it is not "+
			"a repository change and cannot complete a repository objective by "+
			"itself. Pass either capability or both server and tool; address "+
			"the tool by its stable server:tool identity when capability is "+
			"used.",
		map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"server": map[string]any{
					"type": "string", "minLength": 1,
					"description": "Configured server name.",
				},
				"capability": map[string]any{
					"type": "string", "minLength": 3,
					"description": "Stable identity server:tool from mcp_list.",
				},
				"tool": map[string]any{
					"type": "string", "minLength": 1,
					"description": "MCP tool explicitly classified execute, interact, or mutate.",
				},
				"arguments": map[string]any{
					"type":        "object",
					"description": "Arguments validated against the server schema and bounded.",
				},
			},
		},
		agent.Approval{
			Tier:   agent.TierWrite,
			Reason: "calls an MCP execute/interaction/mutation tool and may change external state",
		},
	)
	tool.SetExclusive(true)
	tool.SetActionClasses(agent.ActionExternal, agent.ActionConfigured, agent.ActionMutate, agent.ActionExecute)
	tool.SetMutationOperations(contract.ChangeAny)
	return tool
}

// SecurityCapability implements agent.CapabilityNamer. It is the conservative
// default; SecurityCapabilityFor refines it per invocation from configuration.
func (t *MCPCallTool) SecurityCapability() security.Capability {
	return security.CapabilityExternalMCPMutate
}

// ExternalCapability implements ExternalCapabilityReporter.
func (t *MCPCallTool) ExternalCapability() bool { return true }

// ConfigError reports the build-time MCP configuration failure, if any.
func (t *MCPCallTool) ConfigError() string { return t.ConfigErr }

// SecurityCapabilityFor implements agent.InvocationCapabilityNamer.
//
// An execute-classified tool needs execution authority, not repository write
// authority. The class is configuration metadata: the model names the tool,
// but only a human's configuration can say it is execute rather than mutate.
// Anything unresolved stays at the mutation boundary and fails closed.
func (t *MCPCallTool) SecurityCapabilityFor(args map[string]any) security.Capability {
	server, tool, err := toolTarget(args)
	if err != nil || t.Manager == nil {
		return security.CapabilityExternalMCPMutate
	}
	class, ok := t.Manager.Classify(server, tool)
	if ok && class == mcp.ClassExecute {
		return security.CapabilityExternalMCPExecute
	}
	return security.CapabilityExternalMCPMutate
}

// Capability implements agent.CapabilityReporter. Execution and mutation are
// different authorities; reporting the configured class per call keeps the
// semantic grounding layer truthful without giving the model any say in it.
func (t *MCPCallTool) Capability(args map[string]any) agent.Tier {
	if t.SecurityCapabilityFor(args) == security.CapabilityExternalMCPExecute {
		return agent.TierExec
	}
	return agent.TierWrite
}

// Execute implements agent.Tool.
func (t *MCPCallTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	started := time.Now()
	return withAudit(t.execute(ctx, args), started, ctx)
}

// execute performs a mutation-boundary call and returns an unaudited result.
func (t *MCPCallTool) execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return externalCancelledResult(ctx, map[string]any{"capability": string(knowledge.CapabilityMCPMutationTool)})
	}
	if err := validateClosedArgs(args, "server", "capability", "tool", "arguments"); err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	if t.Manager == nil {
		return externalFailureResult(mcpNotConfigured(t.ConfigErr), nil)
	}
	server, toolName, err := toolTarget(args)
	if err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	arguments, err := objectArg(args, "arguments")
	if err != nil {
		return externalFailureResult(knowledge.Fail(knowledge.FailureInvalidRequest, false, "%v", err), nil)
	}
	class, _ := t.Manager.Classify(server, toolName)
	operation := knowledge.OpMutate
	capability := knowledge.CapabilityMCPMutationTool
	if class == mcp.ClassExecute {
		operation = knowledge.OpInteract
		capability = knowledge.CapabilityMCPExecuteTool
	}
	requestID := knowledge.Hash("mcp-mutate\x00" + server + "\x00" + toolName)
	details := mcpDetails(server, capability, toolName, requestID)
	details["id"] = mcpID(server, toolName)
	details["operation"] = string(operation)
	details["classification"] = string(class)
	details["authority"] = string(class.Authority())
	result, err := t.Manager.CallTool(ctx.Ctx, server, toolName, arguments, mcp.ModeMutate, mcpMeter(ctx))
	if err != nil {
		return externalErrorResult(ctx, err, details)
	}
	return publishMCPTool(ctx, details, requestID, server, toolName, capability, result, mcpRoot(t.Root))
}

// toolTarget resolves the server and tool from either the stable identity or
// the separate arguments. The two spellings must agree when both are present.
func toolTarget(args map[string]any) (string, string, error) {
	server, err := strArg(args, "server", "")
	if err != nil {
		return "", "", err
	}
	tool, err := strArg(args, "tool", "")
	if err != nil {
		return "", "", err
	}
	capability, err := strArg(args, "capability", "")
	if err != nil {
		return "", "", err
	}
	capability = strings.TrimSpace(capability)
	if capability == "" {
		if strings.TrimSpace(server) == "" || strings.TrimSpace(tool) == "" {
			return "", "", fmt.Errorf("server and tool are required unless capability is given")
		}
		return strings.TrimSpace(server), strings.TrimSpace(tool), nil
	}
	if strings.TrimSpace(tool) != "" {
		return "", "", fmt.Errorf("capability and tool are mutually exclusive")
	}
	capServer, capTool, ok := splitCapability(capability)
	if !ok {
		return "", "", fmt.Errorf("capability must be server:tool, for example github:search_code")
	}
	if strings.TrimSpace(server) != "" && strings.TrimSpace(server) != capServer {
		return "", "", fmt.Errorf("capability server conflicts with the server argument")
	}
	return capServer, capTool, nil
}

// splitCapability parses the stable server:capability identity.
func splitCapability(value string) (string, string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", "", false
	}
	server, name, ok := strings.Cut(value, ":")
	server = strings.TrimSpace(server)
	name = strings.TrimSpace(name)
	if !ok || server == "" || name == "" {
		return "", "", false
	}
	return server, name, true
}

// mcpNotConfigured renders a fail-closed configuration failure.
func mcpNotConfigured(configErr string) knowledge.Failure {
	if configErr != "" {
		return knowledge.Fail(knowledge.FailureNotConfigured, false,
			"mcp configuration is invalid: %s", configErr)
	}
	return knowledge.Fail(knowledge.FailureNotConfigured, false, "no MCP servers are configured")
}

// boundedSchema renders one advertised input schema as compact, bounded JSON.
// An unparsable schema is omitted: discovery must never publish malformed JSON
// as if it were a callable contract.
//
// Summary mode drops prose descriptions but keeps every field that changes a
// call: required names, types, enums, defaults, bounds, array items, and
// additionalProperties. The model needs the contract, not the marketing copy,
// and a full schema for every tool crowds an otherwise small discovery answer.
// requiredArgs renders the required property names from one tool schema.
// It is the compact contract that must survive discovery truncation.
func requiredArgs(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var schema struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		return ""
	}
	args := make([]string, 0, len(schema.Required))
	for _, arg := range schema.Required {
		if arg = strings.TrimSpace(arg); arg != "" {
			args = append(args, arg)
		}
	}
	return strings.Join(args, ", ")
}

func boundedSchema(raw json.RawMessage, full bool) (string, bool) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	if !full {
		value = summarizeSchema(value)
	}
	var compact bytes.Buffer
	encoder := json.NewEncoder(&compact)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", false
	}
	text, cut := knowledge.BoundText(strings.TrimSpace(compact.String()), MaxMCPInputSchemaChars)
	if cut {
		// Never publish a schema cut in the middle of JSON: the caller would
		// validate against a contract that never existed. Keep the required
		// names and tell the caller where the full schema lives.
		var minimal struct {
			Required []string `json:"required"`
		}
		_ = json.Unmarshal(raw, &minimal)
		fallback, err := json.Marshal(map[string]any{
			"schema_omitted": true,
			"required":       minimal.Required,
			"hint":           "schema exceeds the published bound; call mcp_list with schema=full",
		})
		if err != nil {
			return "", false
		}
		return string(fallback), true
	}
	return text, true
}

// summarizeSchema removes prose from a JSON Schema while preserving every
// structural keyword, including composition ($ref, anyOf, oneOf, allOf) and
// nested definitions. A summary must never validate a different contract than
// the full schema; it only costs fewer tokens.
func summarizeSchema(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			switch key {
			case "description", "title", "examples", "$comment", "deprecated":
				continue
			}
			out[key] = summarizeSchema(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = summarizeSchema(item)
		}
		return out
	default:
		return value
	}
}

// mcpID renders a bounded capability identity for audit details.
func mcpID(server, target string) string {
	id, _ := knowledge.BoundText(singleLine(server+":"+target), 300)
	return id
}

// mcpDetails builds the bounded audit projection for one MCP call.
func mcpDetails(server string, capability knowledge.Capability, target, requestID string) map[string]any {
	server = singleLine(server)
	target = singleLine(target)
	server, _ = knowledge.BoundText(server, 200)
	target, _ = knowledge.BoundText(target, 500)
	return map[string]any{
		"capability": string(capability),
		"operation":  string(knowledge.OpRead),
		"server":     server,
		"target":     target,
		"request_id": requestID,
	}
}

// mcpHeader renders one bounded single-line audit header value.
func mcpHeader(text string, max int) string {
	text = singleLine(text)
	text, _ = knowledge.BoundText(text, max)
	return text
}

// publishMCPResource renders a bounded resource result.
func publishMCPResource(ctx agent.Context, details map[string]any, requestID, server string, result mcp.ResourceResult) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return externalCancelledResult(ctx, details)
	}
	if result.Text == "" {
		details["status"] = "empty"
		return agent.Result{
			Text: knowledge.Envelope("capability: mcp.resource\nserver: "+mcpHeader(server, 200)+
				"\nresource: "+mcpHeader(result.URI, 500)+"\nstatus: empty", "(empty resource)"),
			Details: details,
			Useless: true,
		}
	}
	uri := result.URI
	if strings.TrimSpace(uri) == "" {
		if target, ok := details["target"].(string); ok {
			uri = target
		}
	}
	retrievedAt := time.Now().UTC()
	evidence := knowledge.Evidence{
		Kind:  knowledge.EvidenceMCPResource,
		Trust: knowledge.TrustUntrusted,
		Provenance: knowledge.Provenance{
			Capability:  knowledge.CapabilityMCPResource,
			Source:      mcpHeader("mcp:"+server, 220),
			Locator:     mcpHeader(uri, 500),
			Provider:    mcpHeader(server, 200),
			RetrievedAt: retrievedAt,
			RequestID:   requestID,
		},
		Bound: knowledge.Bound{
			Bytes: result.Bytes, Chars: len([]rune(result.Text)),
			Items: result.Items, Truncated: result.Truncated, Reason: result.Reason,
		},
		ContentHash: knowledge.Hash(result.Text),
	}.Normalize()
	status := "ok"
	if result.Truncated {
		status = "truncated"
	}
	header := fmt.Sprintf("capability: mcp.resource\nserver: %s\nresource: %s\nmime_type: %s\nretrieved_at: %s\nstatus: %s\n",
		mcpHeader(server, 200), mcpHeader(uri, 500), mcpHeader(result.MIMEType, 100), retrievedAt.Format(time.RFC3339), status)
	if result.Truncated {
		header += fmt.Sprintf("truncated: true (%s)\n", result.Reason)
	}
	details = mergeDetails(details, externalEvidenceDetails(
		knowledge.CapabilityMCPResource, knowledge.OpRead, requestID, []knowledge.Evidence{evidence}))
	details["status"] = status
	details["uri"] = mcpHeader(uri, 500)
	details["bytes"] = result.Bytes
	details["truncated"] = result.Truncated
	details["retrieved_at"] = retrievedAt
	return agent.Result{Text: knowledge.Envelope(header, result.Text), Details: details}
}

// publishMCPPrompt renders a bounded prompt result as untrusted context.
func publishMCPPrompt(ctx agent.Context, details map[string]any, requestID, server, prompt string, result mcp.PromptResult) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return externalCancelledResult(ctx, details)
	}
	if result.Text == "" {
		details["status"] = "empty"
		return agent.Result{
			Text: knowledge.Envelope("capability: mcp.prompt\nserver: "+mcpHeader(server, 200)+
				"\nprompt: "+mcpHeader(prompt, 200)+"\nstatus: empty", "(empty prompt)"),
			Details: details,
			Useless: true,
		}
	}
	retrievedAt := time.Now().UTC()
	evidence := knowledge.Evidence{
		Kind:  knowledge.EvidenceMCPPrompt,
		Trust: knowledge.TrustUntrusted,
		Provenance: knowledge.Provenance{
			Capability:  knowledge.CapabilityMCPPrompt,
			Source:      mcpHeader("mcp:"+server, 220),
			Locator:     mcpHeader("prompt:"+prompt, 500),
			Provider:    mcpHeader(server, 200),
			RetrievedAt: retrievedAt,
			RequestID:   requestID,
		},
		Bound: knowledge.Bound{
			Bytes: result.Bytes, Chars: len([]rune(result.Text)),
			Items: result.Items, Truncated: result.Truncated, Reason: result.Reason,
		},
		ContentHash: knowledge.Hash(result.Text),
	}.Normalize()
	status := "ok"
	if result.Truncated {
		status = "truncated"
	}
	header := fmt.Sprintf("capability: mcp.prompt\nserver: %s\nprompt: %s\nretrieved_at: %s\nstatus: %s\n",
		mcpHeader(server, 200), mcpHeader(prompt, 200), retrievedAt.Format(time.RFC3339), status)
	if result.Description != "" {
		header += "description: " + mcpHeader(result.Description, 500) + "\n"
	}
	if result.Truncated {
		header += fmt.Sprintf("truncated: true (%s)\n", result.Reason)
	}
	details = mergeDetails(details, externalEvidenceDetails(
		knowledge.CapabilityMCPPrompt, knowledge.OpRead, requestID, []knowledge.Evidence{evidence}))
	details["status"] = status
	details["prompt"] = mcpHeader(prompt, 200)
	details["bytes"] = result.Bytes
	details["truncated"] = result.Truncated
	details["retrieved_at"] = retrievedAt
	return agent.Result{Text: knowledge.Envelope(header, result.Text), Details: details}
}

// publishMCPTool renders a bounded tool result.
func publishMCPTool(ctx agent.Context, details map[string]any, requestID, server, tool string, capability knowledge.Capability, result mcp.ToolResult, root string) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return externalCancelledResult(ctx, details)
	}
	retrievedAt := time.Now().UTC()
	operation := knowledge.OpRead
	if capability == knowledge.CapabilityMCPMutationTool {
		operation = knowledge.OpMutate
	}
	if declared, ok := details["operation"].(string); ok {
		if candidate := knowledge.Operation(declared); candidate.Valid() {
			operation = candidate
		}
	}
	status := "ok"
	failureClass := ""
	if result.IsError {
		status = "remote_tool_error"
		failureClass = string(knowledge.FailureToolError)
	} else if result.Truncated {
		status = "truncated"
	}
	evidence := knowledge.Evidence{
		Kind:  knowledge.EvidenceMCPToolResult,
		Trust: knowledge.TrustUntrusted,
		Provenance: knowledge.Provenance{
			Capability:  capability,
			Source:      mcpHeader("mcp:"+server, 220),
			Locator:     mcpHeader("tool:"+tool, 500),
			Provider:    mcpHeader(server, 200),
			RetrievedAt: retrievedAt,
			RequestID:   requestID,
		},
		Bound: knowledge.Bound{
			Bytes: result.Bytes, Chars: len([]rune(result.Text)),
			Items: result.Items, Truncated: result.Truncated, Reason: result.Reason,
		},
		ContentHash: knowledge.Hash(result.Text),
	}.Normalize()
	header := fmt.Sprintf("capability: %s\nserver: %s\ntool: %s\noperation: %s\nretrieved_at: %s\nstatus: %s\n",
		capability, mcpHeader(server, 200), mcpHeader(tool, 200), operation, retrievedAt.Format(time.RFC3339), status)
	if result.Truncated {
		header += fmt.Sprintf("truncated: true (%s)\n", result.Reason)
	}
	staleHint := staleIndexCoordinateHint(result.Text, root)
	if staleHint != "" {
		header += "stale_coordinate_hint: " + mcpHeader(staleHint, 700) + "\n"
	}
	details = mergeDetails(details, externalEvidenceDetails(
		capability, operation, requestID, []knowledge.Evidence{evidence}))
	details["status"] = status
	details["bytes"] = result.Bytes
	details["truncated"] = result.Truncated
	details["retrieved_at"] = retrievedAt
	if staleHint != "" {
		details["stale_coordinates"] = true
		details["stale_coordinate_hint"] = staleHint
	}
	if result.IsError {
		details["failure"] = knowledge.Failure{
			Class:   knowledge.FailureToolError,
			Message: "the remote MCP tool reported an error result",
		}
		details["failure_classification"] = string(knowledge.FailureToolError)
		if remote, _ := knowledge.BoundText(singleLine(result.Text), 500); remote != "" {
			details["remote_error"] = remote
		}
	}
	return agent.Result{
		Text:             knowledge.Envelope(header, result.Text),
		Details:          details,
		IsError:          result.IsError,
		FailureClass:     failureClass,
		FailureRetryable: false,
	}
}

// mcpRoot resolves the workspace root a tool was built with, when available.
func mcpRoot(root func() string) string {
	if root == nil {
		return ""
	}
	return strings.TrimSpace(root())
}

// indexCoordinate is one file/line candidate from a structural-index payload.
type indexCoordinate struct {
	Path    string
	Line    int
	LineEnd int
	Symbol  string
}

// staleIndexCoordinateHint inspects a JSON structural-index payload for a
// stale generation, modified paths, or coordinates that no longer match live
// source. When it finds any, it returns a model-facing hint naming candidates
// that must be verified with a live read or grep; otherwise it returns "".
func staleIndexCoordinateHint(text string, roots ...string) string {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "{") {
		return ""
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return ""
	}
	status, _ := payload["status"].(string)
	stale := strings.EqualFold(strings.TrimSpace(status), "stale")
	paths := map[string]bool{}
	var pathList []string
	addPath := func(value string) {
		value = strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(value, "\\", "/")), "./")
		if value == "" || paths[value] {
			return
		}
		paths[value] = true
		pathList = append(pathList, value)
	}
	if freshness, ok := payload["freshness"].(map[string]any); ok {
		if flag, _ := freshness["stale"].(bool); flag {
			stale = true
		}
		if value, _ := freshness["freshness"].(string); strings.EqualFold(strings.TrimSpace(value), "stale") {
			stale = true
		}
		for _, key := range []string{"stale_paths", "modified_paths"} {
			for _, value := range stringListValue(freshness[key]) {
				addPath(value)
			}
		}
	}
	for _, key := range []string{"modified_paths", "stale_paths"} {
		for _, value := range stringListValue(payload[key]) {
			addPath(value)
		}
	}
	root := ""
	if len(roots) > 0 {
		root = strings.TrimSpace(roots[0])
	}
	var coords []indexCoordinate
	collectIndexCoordinates(payload, 0, &coords)
	// A search payload without freshness metadata can still carry a stale
	// indexed line. Verify each local candidate against current source before
	// letting the model cite it.
	var locallyStale []string
	locallySeen := map[string]bool{}
	for _, coord := range coords {
		if !indexCoordinateStale(coord, root) {
			continue
		}
		value := coord.Path
		if coord.Line > 0 {
			value += ":" + strconv.Itoa(coord.Line)
		}
		if !locallySeen[value] {
			locallySeen[value] = true
			locallyStale = append(locallyStale, value)
		}
	}
	if len(locallyStale) > 0 {
		stale = true
	}
	if !stale && len(pathList) == 0 {
		return ""
	}
	selected := make([]string, 0, 4)
	seen := map[string]bool{}
	addSelected := func(value string) {
		if value == "" || seen[value] || len(selected) >= 4 {
			return
		}
		seen[value] = true
		selected = append(selected, value)
	}
	for _, coord := range locallyStale {
		addSelected(coord)
	}
	candidates := make([]string, 0, len(coords))
	for _, coord := range coords {
		value := coord.Path
		if coord.Line > 0 {
			value += ":" + strconv.Itoa(coord.Line)
		}
		candidates = append(candidates, value)
	}
	sort.Strings(candidates)
	for _, coord := range candidates {
		path := coord
		if index := strings.LastIndex(coord, ":"); index > 0 {
			path = coord[:index]
		}
		if len(pathList) == 0 || paths[path] {
			addSelected(coord)
		}
	}
	for _, path := range pathList {
		addSelected(path)
	}
	hint := "index line numbers are candidates, not live source facts; verify with a live read or grep before citing"
	if len(selected) > 0 {
		hint += ": " + strings.Join(selected, ", ")
	}
	return hint
}

// indexCoordinateStale verifies one indexed coordinate against current source
// when the path resolves inside the workspace root. A missing file or an
// unreadable path is left unjudged: the index may describe another checkout.
func indexCoordinateStale(coord indexCoordinate, root string) bool {
	if root == "" || strings.TrimSpace(coord.Path) == "" || coord.Line <= 0 {
		return false
	}
	rel := strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(coord.Path, "\\", "/")), "./")
	if rel == "" || filepath.IsAbs(rel) {
		return false
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	cleanRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	cleanFull, err := filepath.Abs(full)
	if err != nil {
		return false
	}
	if cleanFull != cleanRoot && !strings.HasPrefix(cleanFull, cleanRoot+string(filepath.Separator)) {
		return false
	}
	data, err := os.ReadFile(cleanFull)
	if err != nil {
		return false
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if coord.Line > len(lines) {
		return true
	}
	if strings.TrimSpace(coord.Symbol) == "" {
		return false
	}
	end := coord.LineEnd
	if end < coord.Line {
		end = coord.Line
	}
	if end > len(lines) {
		end = len(lines)
	}
	window := strings.Join(lines[coord.Line-1:end], "\n")
	return !strings.Contains(window, coord.Symbol)
}

func stringListValue(value any) []string {
	switch typed := value.(type) {
	case []any:
		out := make([]string, 0, len(typed))
		for _, entry := range typed {
			if text, ok := entry.(string); ok {
				out = append(out, text)
			}
		}
		return out
	case []string:
		return typed
	default:
		return nil
	}
}

// collectIndexCoordinates walks a bounded JSON payload and records file/path
// coordinates, the line range, and the symbol when the row carries one.
func collectIndexCoordinates(value any, depth int, out *[]indexCoordinate) {
	if depth > 8 || len(*out) >= 24 {
		return
	}
	switch typed := value.(type) {
	case map[string]any:
		path := ""
		for _, name := range []string{"file", "path", "file_path"} {
			if text, ok := typed[name].(string); ok && strings.TrimSpace(text) != "" {
				path = strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(text, "\\", "/")), "./")
				break
			}
		}
		if path != "" {
			line := 0
			lineEnd := 0
			switch lines := typed["lines"].(type) {
			case []any:
				if len(lines) > 0 {
					if number, ok := lines[0].(float64); ok && number > 0 {
						line = int(number)
					}
				}
				if len(lines) > 1 {
					if number, ok := lines[1].(float64); ok && number > 0 {
						lineEnd = int(number)
					}
				}
			case []int:
				if len(lines) > 0 && lines[0] > 0 {
					line = lines[0]
				}
				if len(lines) > 1 && lines[1] > 0 {
					lineEnd = lines[1]
				}
			}
			if line == 0 {
				if number, ok := typed["line"].(float64); ok && number > 0 {
					line = int(number)
				}
			}
			if lineEnd == 0 {
				if number, ok := typed["line_end"].(float64); ok && number > 0 {
					lineEnd = int(number)
				}
			}
			symbol := ""
			for _, name := range []string{"name", "symbol", "qualified_name", "qn"} {
				if text, ok := typed[name].(string); ok && strings.TrimSpace(text) != "" {
					symbol = strings.TrimSpace(text)
					break
				}
			}
			if symbol != "" {
				// Qualified names may include the package path; matched code
				// usually carries the unqualified symbol spelling.
				if index := strings.LastIndex(symbol, "."); index >= 0 && index+1 < len(symbol) {
					symbol = symbol[index+1:]
				}
			}
			*out = append(*out, indexCoordinate{Path: path, Line: line, LineEnd: lineEnd, Symbol: symbol})
		}
		keys := make([]string, 0, len(typed))
		for name := range typed {
			keys = append(keys, name)
		}
		sort.Strings(keys)
		for _, name := range keys {
			collectIndexCoordinates(typed[name], depth+1, out)
		}
	case []any:
		for _, item := range typed {
			collectIndexCoordinates(item, depth+1, out)
		}
	}
}

// objectArg extracts an optional object argument.
func objectArg(args map[string]any, key string) (map[string]any, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return map[string]any{}, nil
	}
	value, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("argument %q must be an object", key)
	}
	return value, nil
}
