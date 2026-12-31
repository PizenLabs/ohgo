package tools

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// A script check with assertion=interaction runs the command with the live
// target exported, and its passing exit status carries labeled scripted
// interaction evidence: behavioral class with a "script" family target, not
// the runtime's browser-observed transition.
func TestVerifyScriptInteractionPassIsLabeledScriptedEvidence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer server.Close()

	root := t.TempDir()
	result := NewVerifyTool(root).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind":      "script",
			"assertion": "interaction",
			"url":       server.URL + "/",
			"command":   `test -n "$VERIFY_URL" && test -n "$VERIFY_PORT" && test "{url}" = "` + server.URL + `"`,
		}},
	})
	if result.IsError || !result.Verifies {
		t.Fatalf("scripted interaction check failed: %s", result.Text)
	}
	if result.Verification == nil {
		t.Fatal("passing script check carried no verification evidence")
	}
	target := result.Verification.Target
	if target.Kind != "script" || target.Modality != "interaction" || target.Primary != "/" {
		t.Fatalf("script interaction target = %+v, want script/interaction/\"\" path", target)
	}
	if !target.ProvesInteraction() {
		t.Fatalf("script target %+v does not prove interaction", target)
	}
	if result.Verification.EffectiveClass() != agent.VerificationBehavioral {
		t.Fatalf("script interaction class = %s, want BEHAVIORAL", result.Verification.EffectiveClass())
	}
	if !strings.Contains(result.Text, "scripted interaction assertion passed") {
		t.Fatalf("result does not label the scripted evidence: %s", result.Text)
	}
	details := verifyDetails(t, result)
	evidence, _ := details["evidence"].([]map[string]any)
	if len(evidence) != 1 || evidence[0]["assertion"] != "interaction" {
		t.Fatalf("verification details evidence = %#v, want assertion=interaction", details["evidence"])
	}
}

// A script that exits non-zero is a failed interaction assertion, not a tool
// error: the result carries a verification diagnosis bound to the script
// target, so a later passing run recovers the same object.
func TestVerifyScriptInteractionFailureIsDiagnosis(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer server.Close()

	result := NewVerifyTool(t.TempDir()).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind":      "script",
			"assertion": "interaction",
			"url":       server.URL + "/",
			"command":   "exit 1",
		}},
	})
	if !result.IsError || result.FailureClass != agent.ToolFailureVerification {
		t.Fatalf("failed script = %+v, want verification failure", result)
	}
	if result.Verifies {
		t.Fatal("a failed script claimed verification")
	}
	if result.Diagnosis == nil || !result.Diagnosis.Target.ProvesInteraction() {
		t.Fatalf("diagnosis = %+v, want a script interaction target", result.Diagnosis)
	}
}

// When a plan contains both a rendered-page check and a scripted interaction
// assertion, the selected evidence is the interaction proof, not whichever
// check happened to run first.
func TestVerifyPlanPrefersScriptInteractionEvidence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "<html>ok</html>")
	}))
	defer server.Close()

	result := NewVerifyTool(t.TempDir()).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{
			map[string]any{"kind": "http", "url": server.URL + "/", "status": 200},
			map[string]any{
				"kind": "script", "assertion": "interaction",
				"url": server.URL + "/", "command": "exit 0",
			},
		},
	})
	if result.IsError || !result.Verifies {
		t.Fatalf("plan failed: %s", result.Text)
	}
	if result.Verification == nil || !result.Verification.Target.ProvesInteraction() {
		t.Fatalf("selected verification = %+v, want the script interaction evidence", result.Verification)
	}
}

// The plan vocabulary is explicit: assertion is only for script checks, only
// "interaction" is defined, a script requires a command, and a declared
// interaction assertion requires a live target (url or declared service).
func TestVerifyScriptPlanValidation(t *testing.T) {
	cases := []struct {
		name  string
		check map[string]any
		want  string
	}{
		{
			name:  "assertion on non-script",
			check: map[string]any{"kind": "http", "url": "http://127.0.0.1:8080/", "assertion": "interaction"},
			want:  "assertion applies only to script checks",
		},
		{
			name:  "unknown assertion",
			check: map[string]any{"kind": "script", "url": "http://127.0.0.1:8080/", "command": "true", "assertion": "clicked"},
			want:  "unknown script assertion",
		},
		{
			name:  "script without command",
			check: map[string]any{"kind": "script", "url": "http://127.0.0.1:8080/"},
			want:  "script check requires command",
		},
		{
			name:  "interaction script without target",
			check: map[string]any{"kind": "script", "assertion": "interaction", "command": "true"},
			want:  "requires a url or a declared service",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := NewVerifyTool(t.TempDir()).ValidateArguments(map[string]any{
				"checks": []any{tc.check},
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ValidateArguments error = %v, want %q", err, tc.want)
			}
		})
	}
}

// A plain script check without an assertion declaration stays static evidence
// and never satisfies the interaction requirement.
func TestVerifyPlainScriptDoesNotProveInteraction(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer server.Close()

	result := NewVerifyTool(t.TempDir()).Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"checks": []any{map[string]any{
			"kind":    "script",
			"url":     server.URL + "/",
			"command": "exit 0",
		}},
	})
	if result.IsError || !result.Verifies {
		t.Fatalf("plain script failed: %s", result.Text)
	}
	if result.Verification == nil || result.Verification.Target.ProvesInteraction() {
		t.Fatalf("plain script evidence = %+v, want non-interaction target", result.Verification)
	}
	if result.Verification.EffectiveClass() == agent.VerificationBehavioral {
		t.Fatalf("plain script class = %s, want non-behavioral", result.Verification.EffectiveClass())
	}
}
