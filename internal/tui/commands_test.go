package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	tea "github.com/charmbracelet/bubbletea"
)

// Unknown commands suggest neighbours instead of burning a turn.

func TestUnknownCommandSuggests(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	Command{Name: "modle"}.runOn(p)
	found := false
	for _, entry := range p.state.Entries {
		if entry.Kind == EntryNotice && strings.Contains(entry.Notice, "/model") {
			found = true
		}
	}
	if !found {
		t.Errorf("entries = %+v, want a did-you-mean hint", p.state.Entries)
	}
}

func TestUnknownCommandWithoutNeighbourStaysPlain(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	Command{Name: "xyzzy"}.runOn(p)
	for _, entry := range p.state.Entries {
		if entry.Kind == EntryNotice && strings.Contains(entry.Notice, "did you mean") {
			t.Errorf("entries = %+v, want no suggestion for a distant word", p.state.Entries)
		}
	}
}

func TestSuggestCommandThreshold(t *testing.T) {
	if near, ok := SuggestCommand("modle"); !ok || near != "model" {
		t.Errorf("SuggestCommand(modle) = (%q, %v), want (model, true)", near, ok)
	}
	if _, ok := SuggestCommand("zzzqqq"); ok {
		t.Error("a distant word must not suggest")
	}
}

// The API-key modal masks and never becomes a prompt.

func TestConnectKeyEntryMasksInput(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Apply(ConnectKeyOpened{View: ConnectKeyView{Provider: ProviderRow{ID: "openrouter", Name: "OpenRouter"}}})
	keyPress(p, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("sk-secret")})
	out := Render(p.state)
	if strings.Contains(out, "sk-secret") {
		t.Errorf("rendered %q: the key must never appear", out)
	}
	if !strings.Contains(out, "••••") {
		t.Errorf("rendered %q: want the mask", out)
	}
}

func TestConnectKeySubmitReachesHandlerNotHistory(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	var mu sync.Mutex
	validated := ""
	p.SetConnectHooks(ConnectHooks{
		Validate: func(ctx context.Context, provider, key string) ([]string, string, error) {
			mu.Lock()
			defer mu.Unlock()
			validated = key
			return []string{"m/1"}, "ok", nil
		},
	})
	p.flow = &connectFlow{provider: "openrouter"}
	p.state.Apply(ConnectKeyOpened{View: ConnectKeyView{Provider: ProviderRow{ID: "openrouter", Name: "OpenRouter"}}})
	keyPress(p, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("sk-1")})
	keyPress(p, tea.KeyMsg{Type: tea.KeyEnter})
	// Validation runs async: poll rather than asserting before it lands.
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := validated
		mu.Unlock()
		if got != "" || !time.Now().Before(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if validated != "sk-1" {
		t.Errorf("validated key = %q, want the secret delivered to the flow", validated)
	}
	if len(p.history) != 0 {
		t.Error("a secret reached the conversation history")
	}
	if p.state.ConnectKey == nil || !p.state.ConnectKey.Validating {
		t.Error("the key modal must stay open and show the check in flight")
	}
}

func TestConnectKeyCancelAbandons(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.flow = &connectFlow{provider: "openrouter"}
	p.state.Apply(ConnectKeyOpened{View: ConnectKeyView{Provider: ProviderRow{ID: "openrouter"}}})
	keyPress(p, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("sk-")})
	keyPress(p, tea.KeyMsg{Type: tea.KeyEsc})
	if p.state.ConnectKey != nil {
		t.Error("escape must close the key modal")
	}
	if p.flow != nil {
		t.Error("escape must abandon the setup flow")
	}
}

// Connect flow: provider → API key → validate → model → save.

func stubConnectHooks() ConnectHooks {
	return ConnectHooks{
		Providers: func() []ProviderRow {
			return []ProviderRow{{
				ID:         "openrouter",
				Name:       "OpenRouter",
				Driver:     "OpenAI Chat",
				KeyDetail:  "environment (OPENROUTER_API_KEY)",
				Configured: true,
			}}
		},
		Validate: func(ctx context.Context, provider, key string) ([]string, string, error) {
			if key == "bad" {
				return nil, "", errors.New("rejected")
			}
			return []string{"m/one", "m/two"}, "2 models listed", nil
		},
	}
}

func TestConnectFullFlowSaves(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	var savedProvider, savedKey, savedModel string
	hooks := stubConnectHooks()
	hooks.Save = func(provider, key, model string) error {
		savedProvider, savedKey, savedModel = provider, key, model
		return nil
	}
	p.SetConnectHooks(hooks)
	p.SetModelSwitcher(func(id string) error { return nil }, func() string { return "openrouter/m/one" })

	Command{Name: "connect"}.runOn(p)
	if p.state.ConnectModal == nil {
		t.Fatal("no provider manager opened")
	}
	if p.state.Picker != nil {
		t.Error("the provider manager must not fall back to the flat picker")
	}
	keyPress(p, tea.KeyMsg{Type: tea.KeyEnter}) // choose openrouter
	if p.state.ConnectModal != nil {
		t.Error("the provider manager must close after choosing")
	}
	if p.state.ConnectKey == nil {
		t.Fatal("no API-key modal after provider choice")
	}
	keyPress(p, tea.KeyMsg{Type: tea.KeyEnter}) // validate the detected credential
	// Validation runs async: drain events until the model picker opens or the
	// deadline passes.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p.state.Picker != nil && p.state.Picker.Kind == "connect-models" {
			break
		}
		select {
		case event := <-p.events:
			p.state.Apply(event)
			if result, ok := event.(ValidationFinished); ok {
				p.onValidationFinished(result)
			}
		case <-time.After(20 * time.Millisecond):
		}
	}
	if p.state.Picker == nil || p.state.Picker.Kind != "connect-models" {
		t.Fatalf("no model picker: %+v", p.state.Picker)
	}
	keyPress(p, tea.KeyMsg{Type: tea.KeyEnter})
	if savedProvider != "openrouter" || savedKey != "" || savedModel != "m/one" {
		t.Errorf("saved = %s/%s/%s, want the detected credential and chosen model", savedProvider, savedKey, savedModel)
	}
}

func TestConnectValidationFailureReportsInPlace(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.SetConnectHooks(stubConnectHooks())
	p.flow = &connectFlow{provider: "openrouter", key: "bad"}
	p.state.Apply(ConnectKeyOpened{View: ConnectKeyView{Provider: ProviderRow{ID: "openrouter"}}})
	p.state.Apply(ConnectKeyValidating{})
	p.startValidation("openrouter", "bad", true)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case event := <-p.events:
			p.state.Apply(event)
			if result, ok := event.(ValidationFinished); ok {
				p.onValidationFinished(result)
			}
			goto checked
		case <-time.After(100 * time.Millisecond):
		}
	}
checked:
	if p.state.ConnectKey == nil {
		t.Fatal("the key modal closed on a rejected credential")
	}
	if !strings.Contains(p.state.ConnectKey.Error, "rejected") {
		t.Errorf("modal error = %q, want the rejection named in place", p.state.ConnectKey.Error)
	}
	if p.state.ConnectKey.Validating {
		t.Error("a finished check left the field locked")
	}
	if p.flow == nil {
		t.Error("a rejected key must keep the flow so it can be fixed and retried")
	}
}

func TestConnectStaleValidationDropped(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.SetConnectHooks(stubConnectHooks())
	p.flow = &connectFlow{provider: "openrouter"}
	// A result for a provider the user already left must not open a picker.
	p.onValidationFinished(ValidationFinished{Provider: "other", Models: []string{"m/x"}})
	if p.state.Picker != nil {
		t.Error("a stale validation opened a picker for an abandoned flow")
	}
}

// Providers, status, usage, doctor, retry, compact, disconnect.

// /providers is retired: its roster lives in the /usage inspector now, so the
// old command must not remain as a shadow path with its own output format.
func TestProvidersCommandRetired(t *testing.T) {
	if _, ok := LookupCommand("providers"); ok {
		t.Fatal("/providers is still registered")
	}
	p := NewProgram(nil, "test", 0)
	Command{Name: "providers"}.runOn(p)
	var text string
	for _, entry := range p.state.Entries {
		if entry.Kind == EntryNotice {
			text += entry.Notice
		}
	}
	if !strings.Contains(text, "unknown command /providers") {
		t.Errorf("notice = %q, want the command reported unknown", text)
	}
}

// /status opens a modal card instead of printing a transcript notice, and the
// card reports the local facts the session observed.
func TestStatusOpensTheCard(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Status.Model = "groq/m"
	p.state.Status.Cwd = "/work/proj"
	p.state.Status.Workspace = "BUILD"
	p.state.Status.GitBranch = "main"
	p.state.Status.GitKnown = true
	p.state.Status.GitUntracked = 5
	p.state.SessionIn = 1000
	p.state.SessionOut = 2000

	Command{Name: "status"}.runOn(p)

	if p.state.StatusModal == nil {
		t.Fatal("/status did not open the modal")
	}
	for _, entry := range p.state.Entries {
		if entry.Kind == EntryNotice {
			t.Errorf("status leaked into the transcript: %q", entry.Notice)
		}
	}
	out := stripANSI(Render(p.state))
	for _, want := range []string{"WORKSPACE STATUS", "groq/m", "/work/proj", "main · dirty", "5 untracked", "BUILD · Interactive", "↑1k"} {
		if !strings.Contains(out, want) {
			t.Errorf("status card = %q, want %q", out, want)
		}
	}
}

// /usage opens the inspector rather than printing a transcript notice, and the
// card reports the ledger and the provider roster in one surface.
func TestUsageOpensInspector(t *testing.T) {
	p := NewProgram(nil, "test", 200_000)
	p.state.Status.Model = "openrouter/anthropic/claude-sonnet-4-5"
	p.SetProvidersFunc(func() []ProviderRow {
		return []ProviderRow{
			{ID: "openrouter", Name: "OpenRouter", Configured: true},
			{ID: "gemini", Name: "Gemini"},
		}
	})
	log := &agent.UsageLog{}
	log.SetPricing(ai.Cost{Input: 3, Output: 15, CacheRead: 0.3, CacheWrite: 3.75}, true)
	log.Add([]agent.Turn{{Assistant: ai.AssistantMessage{Usage: ai.Usage{
		Input: 1_000_000, Output: 1_000_000, CacheRead: 1_000_000, CacheWrite: 1_000_000, Total: 3_000_000,
	}}}})
	p.SetUsageLog(log)

	Command{Name: "usage"}.runOn(p)

	if p.state.UsageModal == nil {
		t.Fatal("/usage did not open the inspector")
	}
	for _, entry := range p.state.Entries {
		if entry.Kind == EntryNotice {
			t.Errorf("usage leaked into the transcript: %q", entry.Notice)
		}
	}
	out := stripANSI(Render(p.state))
	for _, want := range []string{
		"USAGE & PROVIDER INSPECTOR",
		"USAGE INSPECTOR",
		"openrouter/anthropic/claude-sonnet-4-5",
		"200k",
		"Last Input", "Last Output", "Cache Read", "Cache Write", "Total Tokens",
		"Total Cost", "Session Cost",
		"PROVIDER STATUS",
		"[✓] openrouter — configured (active)",
		"[×] gemini — missing API key",
		"Provider switching is automatic via /models.",
		"Esc / q", "close modal",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("usage card = %q, want %q", out, want)
		}
	}
}

// A missing ledger still opens the inspector: the provider roster is useful
// without token telemetry, and the usage block must say so rather than panic
// or fabricate zeros.
func TestUsageInspectorWithoutLedger(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Status.Model = "groq/llama"
	p.SetProvidersFunc(func() []ProviderRow {
		return []ProviderRow{{ID: "groq", Name: "Groq", Configured: true}}
	})
	Command{Name: "usage"}.runOn(p)

	if p.state.UsageModal == nil {
		t.Fatal("/usage did not open the inspector without a ledger")
	}
	out := stripANSI(Render(p.state))
	for _, want := range []string{"USAGE INSPECTOR", "no requests measured yet", "[✓] groq — configured (active)"} {
		if !strings.Contains(out, want) {
			t.Errorf("usage card = %q, want %q", out, want)
		}
	}
}

func TestDoctorPrintsRows(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.SetDoctorFunc(func(args []string) []DoctorLine {
		if len(args) != 0 {
			t.Fatalf("args = %v, want none", args)
		}
		return []DoctorLine{
			{Section: "Workspace & Storage", Name: "config", Status: "OK", Detail: "loaded"},
			{Section: "Model & Provider", Name: "credentials", Status: "ERROR", Detail: "set X"},
			{Section: "Recommendations", Name: "gopls", Status: "OPTIONAL", Detail: "go install gopls", Informational: true},
		}
	})
	Command{Name: "doctor"}.runOn(p)
	var text string
	for _, entry := range p.state.Entries {
		if entry.Kind == EntryNotice {
			text += entry.Notice
		}
	}
	for _, want := range []string{"Workspace & Storage", "ERROR", "Recommendations", "1 of 2 checks failed"} {
		if !strings.Contains(text, want) {
			t.Errorf("doctor = %q, want %q", text, want)
		}
	}
}

// Drill-down rows and the footer hint must not inflate the check tally, and
// the raw JSON form must survive unchanged in the notice surface.
func TestDoctorRendersDrillDownsAndHint(t *testing.T) {
	text := RenderDoctorLines([]DoctorLine{
		{Section: "Checks", Name: "config", Status: "OK", Detail: "loaded"},
		{Section: "Tools · File Operations", Name: "read", Status: "read-only", Detail: "built-in · Read a file.", Informational: true},
		{Hint: true, Informational: true, Detail: "--tools shows tool bindings"},
	})
	for _, want := range []string{"Tools · File Operations", "read-only", "hint: --tools shows tool bindings"} {
		if !strings.Contains(text, want) {
			t.Errorf("rendered doctor = %q, want %q", text, want)
		}
	}
	if strings.Contains(text, "checks failed") {
		t.Errorf("informational rows inflated the tally: %q", text)
	}

	raw := RenderDoctorLines([]DoctorLine{{Raw: true, Detail: `{"ok":true}`}})
	if raw != `{"ok":true}` {
		t.Errorf("raw row = %q, want the exact JSON", raw)
	}
}

// The slash command must forward its option words to the shared doctor, not
// silently drop them at the UI boundary.
func TestDoctorForwardsDrillDownArgs(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	var got []string
	p.SetDoctorFunc(func(args []string) []DoctorLine {
		got = append([]string(nil), args...)
		return nil
	})
	Command{Name: "doctor", Args: []string{"--tools", "--intelligence"}}.runOn(p)
	if strings.Join(got, " ") != "--tools --intelligence" {
		t.Fatalf("doctor args = %v, want the option words", got)
	}
}

func TestRetryResendsLastPrompt(t *testing.T) {
	p := NewProgram(scriptedLoop(t, "again"), "test", 0)
	p.history = []agent.Message{agent.UserMessage{Text: "original"}}
	retryCmd := p.runCommand(Command{Name: "retry"})
	if retryCmd == nil {
		t.Fatal("no retry command produced")
	}
	retryCmd() // runs the turn synchronously
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case event := <-p.events:
			if user, ok := event.(UserSubmitted); ok {
				if user.Text != "original" {
					t.Fatalf("retried %q, want the last prompt", user.Text)
				}
				return
			}
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("the retried prompt never submitted")
		}
	}
}

func TestRetryWithNoHistoryReports(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	Command{Name: "retry"}.runOn(p)
	found := false
	for _, entry := range p.state.Entries {
		if entry.Kind == EntryNotice && strings.Contains(entry.Notice, "nothing to retry") {
			found = true
		}
	}
	if !found {
		t.Errorf("entries = %+v, want the empty history reported", p.state.Entries)
	}
}

func TestCompactNeedsHistory(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.SetCompactor(func(ctx context.Context, req CompactionRequest) (agent.CompactResult, error) {
		t.Fatal("the compactor ran for an empty transcript")
		return agent.CompactResult{}, nil
	})
	Command{Name: "compact"}.runOn(p)
	found := false
	for _, entry := range p.state.Entries {
		if entry.Kind == EntryNotice && strings.Contains(entry.Notice, "nothing to compact") {
			found = true
		}
	}
	if !found {
		t.Errorf("entries = %+v, want the empty transcript reported", p.state.Entries)
	}
}

func TestCompactReplacesHistory(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.history = []agent.Message{agent.UserMessage{Text: "old"}}
	p.SetCompactor(func(ctx context.Context, req CompactionRequest) (agent.CompactResult, error) {
		if len(req.History) != 1 {
			t.Errorf("compactor got %d messages, want the full history", len(req.History))
		}
		return agent.CompactResult{
			Messages:     []agent.Message{agent.UserMessage{Text: "summary-handover"}},
			BeforeTokens: 1000,
			AfterTokens:  100,
			Mode:         agent.ModeReconstructed,
		}, nil
	})
	compactCmd := p.runCommand(Command{Name: "compact"})
	if compactCmd == nil {
		t.Fatal("no compact command produced")
	}
	compactCmd() // runs synchronously; publishes replay + notice
	if len(p.history) != 1 {
		t.Fatalf("history = %d messages, want the compacted one", len(p.history))
	}
	var replayed, noticed bool
	timeout := time.After(2 * time.Second)
	for !replayed || !noticed {
		select {
		case event := <-p.events:
			switch event.(type) {
			case HistoryReplaced:
				replayed = true
			case Notice:
				noticed = true
			}
		case <-timeout:
			t.Fatalf("replayed = %v noticed = %v, want both published", replayed, noticed)
		}
	}
}

func TestDisconnectRemovesFileCredentials(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Status.Model = "groq/m"
	var deleted string
	p.SetCredentialDeleter(func(provider string) (string, error) {
		deleted = provider
		return "removed the saved groq credential", nil
	})
	Command{Name: "disconnect"}.runOn(p)
	if deleted != "groq" {
		t.Errorf("deleted = %q, want the current provider by default", deleted)
	}
	found := false
	for _, entry := range p.state.Entries {
		if entry.Kind == EntryNotice && strings.Contains(entry.Notice, "removed") {
			found = true
		}
	}
	if !found {
		t.Errorf("entries = %+v, want the outcome confirmed", p.state.Entries)
	}
}

// Header and narrow mode.

func TestHeaderShowsModelAndConnection(t *testing.T) {
	s := New()
	s.Status.Model = "groq/m"
	header := firstLine(Render(s))
	if !strings.Contains(header, "ohgo") || !strings.Contains(header, "groq/m") {
		t.Errorf("header missing: %q", header)
	}
	if strings.Contains(header, "not checked") || strings.Contains(header, "checking") {
		t.Errorf("header = %q, want an unknown connection hidden", header)
	}
	s.Apply(ProbeStarted{})
	if header := firstLine(Render(s)); !strings.Contains(header, "checking") {
		t.Errorf("header = %q, want the in-flight probe named", header)
	}
	s.Apply(ProbeFinished{OK: true, Detail: "3 models listed"})
	header = firstLine(Render(s))
	if !strings.Contains(header, "3 models listed") {
		t.Errorf("header = %q, want the probe outcome", header)
	}
	if strings.Contains(header, "checking") {
		t.Errorf("header = %q, want the finished probe state", header)
	}
}

func firstLine(out string) string {
	lines := strings.Split(out, "\n")
	if len(lines) == 0 {
		return ""
	}
	return lines[0]
}

func TestNarrowStatusStaysOneLine(t *testing.T) {
	s := New()
	s.Status.Model = "groq/some-long-model-name"
	s.Status.ContextUsed = 10
	s.Status.ContextWindow = 100
	s.Apply(WorkspaceUpdated{Cwd: "/home/user/project", HasCwd: true, Session: "#7", HasSession: true})
	s.Apply(TerminalResized{Width: 40, Height: 24})
	out := Render(s)
	lines := strings.Split(out, "\n")
	// Identity lives in the header; the footer keeps workspace context and
	// must not spend narrow rows repeating the model or the budget prefix.
	header := lines[0]
	if !strings.Contains(header, "groq/some-long-model-name") {
		t.Errorf("header = %q, want the model kept there", header)
	}
	status := findStatusLine(t, out, "#7")
	if strings.Contains(status, "context") {
		t.Errorf("narrow status = %q, want the compact form", status)
	}
	if strings.Contains(status, "groq/some-long-model-name") {
		t.Errorf("narrow status = %q, want identity de-duplicated out of the footer", status)
	}
	if !strings.Contains(status, "project") {
		t.Errorf("narrow status = %q, want the working directory kept", status)
	}
}

// findStatusLine locates the footer by its session marker. The composer is
// a multi-row block (rules, input, suggestions), so the status line is no
// longer at a fixed offset from the end.
func findStatusLine(t *testing.T, out, marker string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, marker) {
			return line
		}
	}
	t.Fatalf("no status line containing %q in %q", marker, out)
	return ""
}

// TestCompactCommandSurface proves only /compact is user-facing.
func TestCompactCommandSurface(t *testing.T) {
	found := false
	for _, command := range Commands {
		if command.Name == "compaction" {
			t.Fatal("/compaction is still registered")
		}
		if command.Name == "compact" {
			found = true
		}
	}
	if !found {
		t.Fatal("/compact is not registered")
	}
	for _, command := range filterCommands("compaction") {
		if command.Name == "compaction" {
			t.Fatal("help/autocomplete still exposes /compaction")
		}
	}
}

// TestCompactUsesProjectionAndConciseResult proves the command supplies the
// authoritative projection and shows one concise outcome.
func TestCompactUsesProjectionAndConciseResult(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Status.Workspace = "ASK"
	p.history = []agent.Message{agent.UserMessage{Text: strings.Repeat("a", 4000)}}
	evidence := cognition.NewEvidenceState()
	p.SetTaskHooks(TaskHooks{
		Current: func() (TaskResume, bool) {
			return TaskResume{Objective: "fix the store", ObjectiveState: "NEEDS_REVIEW", Role: "ask"}, true
		},
		Context: func() []string {
			return []string{"Objective: fix the store", "Authority: ASK (read)", "Hypotheses: the cache is stale"}
		},
		Evidence: func() *cognition.EvidenceState { return evidence },
	})
	p.SetCompactor(func(ctx context.Context, req CompactionRequest) (agent.CompactResult, error) {
		if !req.HasProjection {
			t.Fatal("the command did not supply the authoritative projection")
		}
		if req.Projection.Objective != "fix the store" || !strings.Contains(req.Projection.Authority, "ask") {
			t.Fatalf("projection = %+v, want the durable objective and ASK authority", req.Projection)
		}
		return agent.CompactResult{
			Messages:     []agent.Message{agent.UserMessage{Text: "reconstructed"}},
			BeforeTokens: 27928,
			AfterTokens:  365,
			Mode:         agent.ModeReconstructed,
			Compacted:    3,
			Metrics: agent.CompactionMetrics{
				Trigger:             agent.PressureCompact,
				EvidencePreserved:   2,
				StateItemsPreserved: 4,
			},
		}, nil
	})
	cmd := p.runCommand(Command{Name: "compact"})
	if cmd == nil {
		t.Fatal("no compact command produced")
	}
	cmd()
	var notices []string
	timeout := time.After(2 * time.Second)
	for {
		select {
		case event := <-p.events:
			if n, ok := event.(Notice); ok {
				notices = append(notices, n.Text)
			}
		case <-timeout:
			if len(notices) == 0 {
				t.Fatal("no compaction result published")
			}
			goto checked
		}
	}
checked:
	if len(notices) != 1 {
		t.Fatalf("notices = %v, want one coherent result", notices)
	}
	notice := notices[0]
	for _, want := range []string{
		"Context compacted",
		"Task state preserved",
		"Evidence preserved (2 items)",
		"Conversation context rebuilt from task state",
		"Redundant history removed",
		"27,928", "365", "98.69% reduced",
		"Ready to continue.",
	} {
		if !strings.Contains(notice, want) {
			t.Fatalf("result = %q, want %q", notice, want)
		}
	}
	for _, forbidden := range []string{"NORMAL", "COMPACT", "summarizer", "ContextProjection", "MeasureRequest", "Tier 0"} {
		if strings.Contains(notice, forbidden) {
			t.Fatalf("result leaked implementation detail %q: %s", forbidden, notice)
		}
	}
	if len(p.history) != 1 || p.history[0].(agent.UserMessage).Text != "reconstructed" {
		t.Fatalf("history = %+v, want the reconstructed context", p.history)
	}
}

// TestCompactFailureIsUserFacing proves the typed summarizer failure becomes a
// concise message and leaves the working history untouched.
func TestCompactFailureIsUserFacing(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.history = []agent.Message{agent.UserMessage{Text: "old"}}
	p.SetCompactor(func(ctx context.Context, req CompactionRequest) (agent.CompactResult, error) {
		return agent.CompactResult{}, agent.ErrEmptySummary
	})
	cmd := p.runCommand(Command{Name: "compact"})
	if cmd == nil {
		t.Fatal("no compact command produced")
	}
	cmd()
	var failure string
	timeout := time.After(2 * time.Second)
	for failure == "" {
		select {
		case event := <-p.events:
			if n, ok := event.(Notice); ok && strings.Contains(n.Text, "compaction incomplete") {
				failure = n.Text
			}
		case <-timeout:
			t.Fatal("no failure notice published")
		}
	}
	for _, want := range []string{"Context compaction incomplete", "no valid compaction summary", "Task state was not modified", "conversation left unchanged"} {
		if !strings.Contains(failure, want) {
			t.Fatalf("failure = %q, want %q", failure, want)
		}
	}
	if strings.Contains(failure, "agent:") || strings.Contains(failure, "summarizer returned") || strings.Contains(failure, "Context compacted\n") {
		t.Fatalf("failure leaked an internal error or claimed success: %q", failure)
	}
	if len(p.history) != 1 || p.history[0].(agent.UserMessage).Text != "old" {
		t.Fatalf("history changed on failure: %+v", p.history)
	}
}

// TestCompactFallsBackWithoutProjection proves the command does not invent a
// durable projection: with no task layer it asks the shared pipeline for the
// semantic fallback and still publishes one concise result.
func TestCompactFallsBackWithoutProjection(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.history = []agent.Message{agent.UserMessage{Text: "old"}}
	p.SetCompactor(func(ctx context.Context, req CompactionRequest) (agent.CompactResult, error) {
		if req.HasProjection {
			t.Fatal("a projection was supplied without a durable task")
		}
		return agent.CompactResult{
			Messages:     []agent.Message{agent.UserMessage{Text: "summarised"}},
			BeforeTokens: 1000,
			AfterTokens:  200,
			Mode:         agent.ModeSummarized,
			Metrics:      agent.CompactionMetrics{Trigger: agent.PressureCompact},
		}, nil
	})
	cmd := p.runCommand(Command{Name: "compact"})
	if cmd == nil {
		t.Fatal("no compact command produced")
	}
	cmd()
	var notices []string
	activitySeen := false
	timeout := time.After(2 * time.Second)
	for {
		select {
		case event := <-p.events:
			switch event := event.(type) {
			case CompactionChanged:
				if event.Phase == CompactionRunning {
					activitySeen = true
				}
			case Notice:
				notices = append(notices, event.Text)
			}
		case <-timeout:
			if len(notices) == 0 {
				t.Fatalf("notices = %v, want a result", notices)
			}
			goto checked
		}
	}
checked:
	if !activitySeen {
		t.Fatal("no compaction activity was published")
	}
	if len(notices) != 1 {
		t.Fatalf("notices = %v, want one terminal result", notices)
	}
	result := notices[0]
	for _, want := range []string{
		"Context compacted with reduced continuity",
		"semantic summary was used",
		"Conversation context rebuilt from the summary",
		"1,000", "200", "80.00% reduced",
		"Ready to continue.",
	} {
		if !strings.Contains(result, want) {
			t.Fatalf("result = %q, want %q", result, want)
		}
	}
	if strings.Contains(result, "Task state preserved") {
		t.Fatalf("result claimed durable state that did not exist: %q", result)
	}
}
