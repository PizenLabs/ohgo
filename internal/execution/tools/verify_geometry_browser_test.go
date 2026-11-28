package tools

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// The production probe emulates the requested viewport through DevTools. The
// headless CLI alone cannot go below its 500 CSS pixel window floor, so this
// test pins the exact mobile width and the centered desktop width from real
// Chrome. A machine without a browser skips; the probe is optional.
func TestVerifyToolGeometryMeasuresRealLayout(t *testing.T) {
	if testing.Short() {
		t.Skip("real browser measurement")
	}
	tool := NewVerifyTool(t.TempDir())
	binary, err := tool.browserBinary()
	if err != nil {
		t.Skip(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><head><style>
body{margin:0}
.page{width:1200px;margin:0 auto}
.row{width:100%;height:10px;background:red}
@media(max-width:600px){.page{width:100%}}
</style></head><body><div class="page"><div class="row">x</div></div></body></html>`)
	}))
	defer server.Close()
	tool.BrowserPath = binary
	result := tool.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind": "browser",
			"url":  server.URL,
			"viewports": []any{
				map[string]any{"width": float64(390), "height": float64(844)},
				map[string]any{"width": float64(1280), "height": float64(800)},
			},
			"geometry": []any{
				map[string]any{"selector": ".row", "edge": "left", "relativeTo": ".page"},
				map[string]any{"selector": ".row", "edge": "right", "relativeTo": ".page", "relativeEdge": "right"},
				map[string]any{"selector": ".row", "within": ".page"},
			},
		}},
	})
	if result.IsError {
		// A browser binary can exist and still fail to launch (a container
		// without the namespaces Chrome's zygote needs). The tool treats that
		// as an absent capability, so the optional real-measurement test skips
		// instead of pinning the environment's inability to run Chrome.
		if result.FailureClass == agent.ToolFailureInsufficient {
			t.Skipf("real browser geometry unavailable: %s", result.Text)
		}
		t.Fatalf("real geometry check failed: %s", result.Text)
	}
	details := verifyDetails(t, result)
	evidence := details["evidence"].([]map[string]any)
	measurements := evidence[0]["geometry"].([]map[string]any)
	for _, measurement := range measurements {
		rect := measurement["rect"].(map[string]float64)
		viewport := measurement["viewport"].(string)
		switch viewport {
		case "390x844":
			if rect["width"] != 390 {
				t.Fatalf("390 viewport row width = %v, want 390: %#v", rect["width"], measurement)
			}
		case "1280x800":
			if rect["width"] != 1200 || rect["left"] != 40 {
				t.Fatalf("1280 viewport row rect = %v, want x=40 width=1200: %#v", rect, measurement)
			}
		}
	}
}
