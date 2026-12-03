package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// Provider tool APIs accept a plain object schema. A top-level composition
// keyword or a non-object type is rejected upstream with HTTP 400 before the
// model ever sees the tools, so the defect must fail at construction.
func TestNewBaseRejectsProviderIncompatibleSchema(t *testing.T) {
	cases := map[string]map[string]any{
		"anyOf":               {"type": "object", "anyOf": []any{map[string]any{"required": []string{"a"}}}},
		"oneOf":               {"type": "object", "oneOf": []any{map[string]any{"required": []string{"a"}}}},
		"allOf":               {"type": "object", "allOf": []any{map[string]any{"required": []string{"a"}}}},
		"not":                 {"type": "object", "not": map[string]any{"required": []string{"a"}}},
		"enum":                {"type": "object", "enum": []any{map[string]any{}}},
		"const":               {"type": "object", "const": map[string]any{}},
		"missing object type": {"properties": map[string]any{"a": map[string]any{"type": "string"}}},
		"non-object type":     {"type": "string"},
	}
	for name, schema := range cases {
		t.Run(name, func(t *testing.T) {
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatal("NewBase accepted a schema provider tool APIs reject")
				}
				if !strings.Contains(recovered.(string), "provider") {
					t.Fatalf("panic = %q, want a provider-compatibility diagnostic", recovered)
				}
			}()
			NewBase("wire_probe", "probe", schema, agent.Approval{})
		})
	}
}

// The MCP tool schemas are the ones that reached the provider in the failure
// this guards: top-level anyOf made opencode-go reject the whole request.
func TestMCPToolSchemasAreProviderPortable(t *testing.T) {
	for _, tool := range []agent.Tool{
		NewMCPListTool(nil),
		NewMCPReadTool(nil),
		NewMCPCallTool(nil),
	} {
		var schema map[string]any
		if err := json.Unmarshal(tool.Parameters().RawJSON(), &schema); err != nil {
			t.Fatalf("%s: decode advertised schema: %v", tool.Name(), err)
		}
		if schema["type"] != "object" {
			t.Errorf("%s: schema type = %v, want object", tool.Name(), schema["type"])
		}
		for _, keyword := range []string{"anyOf", "oneOf", "allOf", "not", "enum", "const"} {
			if _, ok := schema[keyword]; ok {
				t.Errorf("%s: schema has top-level %q, which provider tool APIs reject", tool.Name(), keyword)
			}
		}
	}
}
