package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/execution/mcp"
	"github.com/PizenLabs/ohgo/internal/external/knowledge"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func doctorMCPSettings(servers ...config.MCPServer) config.Settings {
	settings := config.Default()
	settings.MCP = &config.MCPSettings{Servers: servers}
	return settings
}

// Configured servers are reported without connecting. The default doctor
// check never turns a lazy configuration into a live health claim.
func TestDoctorMCPReportsConfiguredServersWithoutProbe(t *testing.T) {
	disabled := false
	settings := doctorMCPSettings(
		config.MCPServer{Name: "gry", Command: "/bin/echo", Trust: "local"},
		config.MCPServer{Name: "memory", Command: "/bin/echo", Enabled: &disabled},
	)
	report, detail := collectMCPDoctorReport(settings, options{}, "", false, nil)
	if report.Status != doctorStatusOK {
		t.Fatalf("status = %s, want OK: %s", report.Status, report.Detail)
	}
	if !strings.Contains(report.Detail, "2 MCP server(s) configured") || !strings.Contains(report.Detail, "gry") {
		t.Fatalf("detail = %q, want configured server names", report.Detail)
	}
	if len(detail.Servers) != 2 {
		t.Fatalf("servers = %+v, want two configured rows", detail.Servers)
	}
	if detail.Servers[0].State != "configured" || detail.Servers[0].Transport != "stdio" || detail.Servers[0].Trust != "local" {
		t.Fatalf("enabled row = %+v", detail.Servers[0])
	}
	if detail.Servers[1].State != "disabled" || detail.Servers[1].Enabled {
		t.Fatalf("disabled row = %+v", detail.Servers[1])
	}
	if strings.Contains(report.Detail, "healthy") {
		t.Fatalf("default report claimed health without probing: %q", report.Detail)
	}

	noMCP := config.Default()
	report, _ = collectMCPDoctorReport(noMCP, options{}, "", false, nil)
	if report.Status != doctorStatusOptional || !strings.Contains(report.Detail, "no MCP servers configured") {
		t.Fatalf("absent MCP = %+v, want OPTIONAL", report)
	}

	empty := config.Default()
	empty.MCP = &config.MCPSettings{}
	report, _ = collectMCPDoctorReport(empty, options{}, "", false, nil)
	if report.Status != doctorStatusWarn || !strings.Contains(report.Detail, "no servers") {
		t.Fatalf("empty MCP block = %+v, want WARN", report)
	}

	malformed := doctorMCPSettings(config.MCPServer{Name: "bad", Command: "/bin/echo", Transport: "htp"})
	report, detail = collectMCPDoctorReport(malformed, options{}, "mcp: server \"bad\": unknown transport \"htp\"", false, nil)
	if report.Status != doctorStatusWarn || !strings.Contains(report.Detail, "configuration error") {
		t.Fatalf("malformed MCP = %+v, want WARN configuration error", report)
	}
	if detail.Servers[0].State != "misconfigured" || detail.Servers[0].Error == "" {
		t.Fatalf("malformed row = %+v, want misconfigured with detail", detail.Servers[0])
	}
}

// A live probe classifies each server independently: one healthy server and
// one authentication failure must not collapse into a generic health flag.
func TestDoctorMCPProbeClassifiesHealthyAndFailedServers(t *testing.T) {
	settings := doctorMCPSettings(
		config.MCPServer{Name: "gry", Command: "/bin/echo", Trust: "local"},
		config.MCPServer{Name: "memory", Command: "/bin/echo", Trust: "external"},
	)
	manager, err := mcp.NewManager([]mcp.ServerConfig{
		{Name: "gry", Command: "/bin/echo"},
		{Name: "memory", Command: "/bin/echo"},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	runtime := &mcpRuntime{}
	runtime.set(manager)
	opts := options{settings: settings, mcpRuntime: runtime}
	probe := func(_ context.Context, manager *mcp.Manager, server string) (mcp.Discovery, error) {
		if manager == nil {
			t.Error("probe received no manager")
		}
		switch server {
		case "gry":
			return mcp.Discovery{Capabilities: []mcp.Capability{{}, {}}}, nil
		case "memory":
			return mcp.Discovery{}, knowledge.Fail(knowledge.FailureAuthentication, false, "credential rejected")
		default:
			return mcp.Discovery{}, knowledge.Fail(knowledge.FailureUnknownCapability, false, "unknown %s", server)
		}
	}
	report, detail := collectMCPDoctorReport(settings, opts, "", true, probe)
	if report.Status != doctorStatusWarn {
		t.Fatalf("status = %s, want WARN: %s", report.Status, report.Detail)
	}
	if !strings.Contains(report.Detail, "1 of 2 enabled MCP server(s) healthy") || !strings.Contains(report.Detail, "memory") {
		t.Fatalf("detail = %q, want healthy/failed counts and failed name", report.Detail)
	}
	if detail.Servers[0].State != "healthy" || detail.Servers[0].Capabilities != 2 {
		t.Fatalf("healthy row = %+v", detail.Servers[0])
	}
	if detail.Servers[1].State != "unauthorized" ||
		detail.Servers[1].FailureClass != string(knowledge.FailureAuthentication) ||
		detail.Servers[1].Error == "" {
		t.Fatalf("failed row = %+v, want unauthorized with class and bounded error", detail.Servers[1])
	}
}

// A discovery timeout or unavailable server is reported with the matching
// capability state; an unsupported feature is not mislabeled as unavailable.
func TestDoctorMCPProbeFailureTaxonomy(t *testing.T) {
	cases := []struct {
		class     knowledge.FailureClass
		wantState string
	}{
		{knowledge.FailureUnavailable, "unavailable"},
		{knowledge.FailureAuthentication, "unauthorized"},
		{knowledge.FailureUnsupported, "unsupported"},
		{knowledge.FailureNotConfigured, "misconfigured"},
		{knowledge.FailureTimeout, "failed"},
		{knowledge.FailureProtocol, "failed"},
	}
	for _, tc := range cases {
		state, class, _ := mcpProbeFailure(knowledge.Fail(tc.class, false, "probe failed"))
		if state != tc.wantState || class != string(tc.class) {
			t.Errorf("class %s -> state %q class %q, want state %q", tc.class, state, class, tc.wantState)
		}
	}
}

// The --mcp drill-down renders configured servers and structured JSON; the
// default view does not include it. Details never echo a configured URL.
func TestDoctorMCPDrilldownRendersAndSerializes(t *testing.T) {
	view, err := parseDoctorViewArgs([]string{"--mcp", "--json"})
	if err != nil {
		t.Fatalf("parseDoctorViewArgs: %v", err)
	}
	if !view.MCP || !view.JSON || view.compact() {
		t.Fatalf("view = %+v, want non-compact MCP JSON", view)
	}
	detail := doctorMCP{Servers: []doctorMCPServer{{
		Name: "gry", Enabled: true, Transport: "stdio", Trust: "local",
		State: "healthy", Capabilities: 21,
	}, {
		Name: "remote", Enabled: true, Transport: "streamable-http", Trust: "external",
		State: "unauthorized", FailureClass: "authentication_failure", Error: "credential rejected",
	}}}
	diagnosis := doctorDiagnosis{
		Reports: []doctorReport{{Section: doctorSectionIntelligence, Name: "mcp", Status: doctorStatusWarn, Detail: "one failed"}},
		MCP:     detail,
	}
	var text bytes.Buffer
	renderDoctorMCPDetails(&text, detail)
	for _, want := range []string{"MCP Servers (2)", "gry", "healthy", "21", "remote", "unauthorized", "credential rejected"} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("MCP text omitted %q:\n%s", want, text.String())
		}
	}

	var without bytes.Buffer
	if err := renderDoctorJSON(&without, diagnosis, doctorView{JSON: true}); err != nil {
		t.Fatalf("renderDoctorJSON: %v", err)
	}
	var plain doctorJSON
	if err := json.Unmarshal(without.Bytes(), &plain); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if plain.MCP != nil {
		t.Fatalf("mcp detail appeared without --mcp: %+v", plain.MCP)
	}
	var with bytes.Buffer
	if err := renderDoctorJSON(&with, diagnosis, view); err != nil {
		t.Fatalf("renderDoctorJSON(--mcp): %v", err)
	}
	var document doctorJSON
	if err := json.Unmarshal(with.Bytes(), &document); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if document.MCP == nil || len(document.MCP.Servers) != 2 || document.MCP.Servers[0].Capabilities != 21 {
		t.Fatalf("mcp detail = %+v, want the requested structured rows", document.MCP)
	}
}

// The CLI composition creates the shared MCP manager and passes it to the
// probe seam. The model flag is deliberately invalid so this focused test
// does not touch a provider endpoint.
func TestDoctorMCPProbeUsesLiveComposition(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OHGO_HISTORY_FILE", "")
	settings := doctorMCPSettings(config.MCPServer{
		Name: "gry", Command: "/bin/echo", Trust: "local",
	})
	if err := config.Save(settings); err != nil {
		t.Fatalf("config.Save: %v", err)
	}
	root := t.TempDir()
	probed := false
	diagnosis := collectDiagnosisWith("anthropic/no-such-model-for-mcp-test", ai.NewRegistry(), root,
		doctorDiagnosisOptions{
			probeMCP: true,
			mcpProbe: func(_ context.Context, manager *mcp.Manager, server string) (mcp.Discovery, error) {
				if manager != nil && server == "gry" {
					probed = true
				}
				return mcp.Discovery{Capabilities: []mcp.Capability{{}}}, nil
			},
		})
	if !probed {
		t.Fatal("live composition did not pass the configured server to the probe")
	}
	if len(diagnosis.MCP.Servers) != 1 || diagnosis.MCP.Servers[0].State != "healthy" {
		t.Fatalf("diagnosis MCP = %+v, want one healthy server", diagnosis.MCP)
	}
	for _, report := range diagnosis.Reports {
		if report.Name == "mcp" {
			if report.Status != doctorStatusOK || !strings.Contains(report.Detail, "healthy") {
				t.Fatalf("mcp report = %+v, want healthy detail", report)
			}
			return
		}
	}
	t.Fatal("doctor omitted the mcp check")
}
