package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/charmbracelet/x/ansi"
)

// A bash call without agent-tx metadata must keep the exact historical default:
// raw stdout collapsed, one compact outcome, and no tx child block.
func TestBashWithoutTxPreviewStaysCollapsed(t *testing.T) {
	forceFadeRendering(t)

	now := time.Now().Add(-2 * time.Second)
	raw := "$ make bump-version\n\nstdout unique marker\n\n[exit code 0, 1ms]"
	s := New()
	s.Apply(TerminalResized{Width: 100, Height: 40})
	s.Apply(ToolStarted{ID: "bash-1", Name: "bash", Summary: "bash make bump-version", At: now})
	s.Apply(ToolFinished{
		ID: "bash-1", Text: raw, Summary: CompactResultSummary(raw, false),
		At: now.Add(time.Second),
	})
	tool := s.tool("bash-1")
	if tool == nil {
		t.Fatal("bash tool entry missing")
	}
	if tool.Expanded {
		t.Fatal("raw bash stdout expanded by default")
	}
	if tool.TxPreview != nil {
		t.Fatalf("non-tx bash gained a preview: %+v", tool.TxPreview)
	}
	collapsed := ansi.Strip(Render(s))
	if !strings.Contains(collapsed, "bash make bump-version") {
		t.Fatalf("collapsed bash row lost invocation:\n%s", collapsed)
	}
	if !strings.Contains(collapsed, "ctrl+o to expand") {
		t.Fatalf("collapsed bash row lost expand hint:\n%s", collapsed)
	}
	if strings.Contains(collapsed, "stdout unique marker") {
		t.Fatalf("collapsed bash row leaked raw stdout:\n%s", collapsed)
	}
	if strings.Contains(collapsed, "[tx-preview]") {
		t.Fatalf("non-tx bash rendered a tx preview:\n%s", collapsed)
	}

	s.Apply(ToolToggled{ID: "bash-1"})
	expanded := ansi.Strip(Render(s))
	if !strings.Contains(expanded, "stdout unique marker") {
		t.Fatalf("expanded bash row lost raw stdout:\n%s", expanded)
	}
	if strings.Contains(expanded, "[tx-preview]") {
		t.Fatalf("non-tx expanded bash rendered a tx preview:\n%s", expanded)
	}
}

// A staged agent-tx preview renders as a child block directly below the bash
// row, stays visible while raw stdout is collapsed, keeps the turn order, and
// uses the shared unified-diff renderer without raw [tx-shadow] prefixes.
func TestBashTxPreviewRendersChildBlockInOrder(t *testing.T) {
	forceFadeRendering(t)
	now := time.Now().Add(-2 * time.Second)

	raw := "$ make bump-version V=1.0.8\n" +
		"\n" +
		"bumping version\n" +
		"raw stdout unique marker\n" +
		"\n" +
		"[exit code 0, 2ms]\n" +
		"[agent-tx] changes held in transaction tx-abc (not applied to host): modify CHANGELOG.md, modify VERSION.\n" +
		"[tx-shadow] 2 file(s) staged: +2/-2\n" +
		"[tx-shadow] markers: CHANGELOG.md +1/-1, VERSION +1/-1\n" +
		"[tx-shadow] diff CHANGELOG.md:\n" +
		"[tx-shadow]   @@ -1 +1 @@\n" +
		"[tx-shadow]   -old marker line\n" +
		"[tx-shadow]   +new marker line\n" +
		"[tx-shadow] diff VERSION:\n" +
		"[tx-shadow]   @@ -1 +1 @@\n" +
		"[tx-shadow]   -0.1.7\n" +
		"[tx-shadow]   +0.1.8\n"
	preview := &agent.TxPreview{
		TxID: "tx-abc",
		Files: []agent.TxPreviewFile{
			{Path: "CHANGELOG.md", Op: "modify", Added: 1, Removed: 1,
				Diff: "@@ -1 +1 @@\n-old marker line\n+new marker line\n"},
			{Path: "VERSION", Op: "modify", Added: 1, Removed: 1,
				Diff: "@@ -1 +1 @@\n-0.1.7\n+0.1.8\n"},
		},
	}
	details := map[string]any{
		"command":  "make bump-version V=1.0.8",
		"agent_tx": map[string]any{"tx_id": "tx-abc", "preview": preview},
	}
	extracted, display := extractTxPreview(details, raw)
	if extracted == nil || extracted.TxID != "tx-abc" || len(extracted.Files) != 2 {
		t.Fatalf("structured extraction = %+v", extracted)
	}
	if strings.Contains(display, "[tx-shadow]   @@") || strings.Contains(display, "[tx-shadow]   +new marker line") {
		t.Fatalf("raw stdout kept duplicated tx-shadow diff lines:\n%s", display)
	}
	if !strings.Contains(display, "raw stdout unique marker") {
		t.Fatalf("raw stdout lost ordinary output:\n%s", display)
	}
	fallback, _ := extractTxPreview(nil, raw)
	if fallback == nil || fallback.TxID != "tx-abc" || len(fallback.Files) != 2 {
		t.Fatalf("raw-text fallback = %+v, want reconstructed preview", fallback)
	}

	s := New()
	s.Apply(TerminalResized{Width: 100, Height: 50})
	s.Apply(UserSubmitted{Text: "bump version", At: now, Seq: 1})
	s.Apply(ToolStarted{ID: "bash-1", Name: "bash", Summary: "bash make bump-version V=1.0.8", At: now, Seq: 1})
	s.Apply(ToolFinished{
		ID: "bash-1", Text: display, Summary: CompactResultSummary(display, false),
		TxPreview: extracted, At: now.Add(time.Second), Seq: 1,
	})
	// A second adjacent tool must stay below the child preview; placing the
	// preview at the end of the turn would put it after this row instead.
	s.Apply(ToolStarted{ID: "read-1", Name: "read", Summary: "read VERSION", At: now.Add(2 * time.Second), Seq: 1})
	s.Apply(ToolFinished{
		ID: "read-1", Text: "read raw body line\nsecond\n", Summary: "2 lines",
		At: now.Add(3 * time.Second), Seq: 1,
	})

	tool := s.tool("bash-1")
	if tool == nil {
		t.Fatal("bash tool entry missing")
	}
	if tool.Expanded {
		t.Fatal("tx preview expanded the bash row's raw stdout")
	}
	out := Render(s)
	plain := ansi.Strip(out)
	for _, want := range []string{
		"bash make bump-version V=1.0.8",
		"[tx-preview] tx-abc · staged only (not applied to host) · 2 file(s) (+2/-2)",
		"Update (CHANGELOG.md)",
		"1 - old marker line",
		"1 + new marker line",
		"Update (VERSION)",
		"1 - 0.1.7",
		"1 + 0.1.8",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("rendered tx preview missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "raw stdout unique marker") || strings.Contains(plain, "read raw body line") {
		t.Fatalf("collapsed tool bodies leaked into the transcript:\n%s", plain)
	}
	for _, bad := range []string{"[tx-shadow]   @@", "[tx-shadow]   -old marker line", "[tx-shadow]   +new marker line"} {
		if strings.Contains(plain, bad) {
			t.Fatalf("raw [tx-shadow] hunk leaked into preview:\n%s", plain)
		}
	}
	bashAt := strings.Index(plain, "bash make bump-version V=1.0.8")
	previewAt := strings.Index(plain, "[tx-preview] tx-abc")
	hunkAt := strings.Index(plain, "1 + new marker line")
	readAt := strings.Index(plain, "read VERSION")
	if bashAt < 0 || previewAt < 0 || hunkAt < 0 || readAt < 0 {
		t.Fatalf("missing ordering anchors:\n%s", plain)
	}
	if bashAt >= previewAt || previewAt >= hunkAt || hunkAt >= readAt {
		t.Fatalf("tx preview left timeline order: bash=%d preview=%d hunk=%d read=%d\n%s",
			bashAt, previewAt, hunkAt, readAt, plain)
	}
	for _, tint := range []string{
		"48;2;" + rgbSeq(DarkTokens().DiffAddBackground),
		"48;2;" + rgbSeq(DarkTokens().DiffDeleteBackground),
	} {
		if !strings.Contains(out, tint) {
			t.Errorf("tx preview lost standard diff tint %s", tint)
		}
	}

	// Raw stdout expands independently; the duplicated [tx-shadow] diff lines
	// stay removed and only the brief reference line remains.
	s.Apply(ToolNodeToggled{ID: "bash-1"})
	expanded := ansi.Strip(Render(s))
	if !strings.Contains(expanded, "raw stdout unique marker") {
		t.Fatalf("expanded bash row lost raw stdout:\n%s", expanded)
	}
	if strings.Contains(expanded, "[tx-shadow]   +new marker line") {
		t.Fatalf("expanded bash row leaked duplicated diff hunk:\n%s", expanded)
	}
	if !strings.Contains(expanded, "[tx-shadow] 2 file(s) staged (+2/-2) — rendered in [tx-preview]") {
		t.Fatalf("expanded bash row missing brief tx reference:\n%s", expanded)
	}
	if !strings.Contains(expanded, "[tx-preview] tx-abc") {
		t.Fatalf("expanding bash stdout hid the tx preview:\n%s", expanded)
	}
}

// A multi-file transaction keeps earlier source/config diffs visible even when
// a later lockfile is classified as bulk; the lockfile stays a compact stat
// line until the block is expanded.
func TestTxPreviewMultiFileBulkDoesNotTruncateEarlierFiles(t *testing.T) {
	forceFadeRendering(t)
	now := time.Now().Add(-2 * time.Second)

	var changelog strings.Builder
	changelog.WriteString("@@ -1,0 +1,12 @@\n")
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&changelog, "+- release note %02d\n", i)
	}
	preview := &agent.TxPreview{
		TxID: "tx-multi",
		Files: []agent.TxPreviewFile{
			{Path: "CHANGELOG.md", Op: "modify", Added: 12, Diff: changelog.String()},
			{Path: "Cargo.toml", Op: "modify", Added: 1, Removed: 1,
				Diff: "@@ -1 +1 @@\n-version = \"0.1.0\"\n+version = \"0.1.1\"\n"},
			{Path: "Cargo.lock", Op: "modify", Added: 7, Removed: 7, Bulk: true,
				Diff: "@@ -1 +1 @@\n-old lock line\n+new lock line\n"},
		},
	}
	s := New()
	s.Apply(TerminalResized{Width: 100, Height: 60})
	s.Apply(ToolStarted{ID: "bash-1", Name: "bash", Summary: "bash make bump", At: now})
	s.Apply(ToolFinished{
		ID: "bash-1", Text: "$ make bump\n\noutput\nmore\n\n[exit code 0, 1ms]", Summary: "4 lines",
		TxPreview: preview, At: now.Add(time.Second),
	})
	if s.tool("bash-1").Expanded {
		t.Fatal("bash raw stdout expanded by default")
	}
	plain := ansi.Strip(Render(s))
	for _, want := range []string{
		"CHANGELOG.md",
		"+ - release note 01",
		"+ - release note 12",
		"Update (Cargo.toml)",
		"+ version = \"0.1.1\"",
		"Cargo.lock (+7/-7) · bulk (ctrl+o to expand)",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("multi-file preview missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "old lock line") || strings.Contains(plain, "new lock line") {
		t.Fatalf("collapsed bulk file leaked its hunk:\n%s", plain)
	}

	// ctrl+o expands the bash body and discloses the bulk stat line.
	s.Apply(ToolToggled{ID: "bash-1"})
	expanded := ansi.Strip(Render(s))
	if !strings.Contains(expanded, "old lock line") || !strings.Contains(expanded, "new lock line") {
		t.Fatalf("expanded bulk file lost its diff:\n%s", expanded)
	}
	if !strings.Contains(expanded, "Update (Cargo.lock)") {
		t.Fatalf("expanded bulk file lost standard diff header:\n%s", expanded)
	}
}
