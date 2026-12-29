package edit

import "testing"

func TestSyntaxDriftRefusesDroppedClosingBrace(t *testing.T) {
	before := "function boot() {\n  run();\n}\nboot();\n"
	after := "function boot() {\n  run();\nboot();\n"
	if got := SyntaxDrift("game.js", before, after); got == "" {
		t.Fatal("dropping a closing brace was accepted")
	}
}

// JS regex literals and escaped template-literal backticks must not be
// mistaken for delimiters; refusing them would force the user to bypass the
// edit tool with a shell fallback.
func TestSyntaxDriftAllowsJavaScriptRegexAndEscapedTemplateLiterals(t *testing.T) {
	before := "const value = 1;\n"
	cases := map[string]string{
		"regex closing brace": "const value = 1;\nconst close = /}/;\n",
		"regex slash class":   "const value = 1;\nconst path = /a\\/b/;\n",
		"template backtick":   "const value = 1;\nconst note = `escaped \\` backtick`;\n",
		"division expression": "const value = 1;\nconst ratio = value / 2 / 1;\n",
	}
	for name, after := range cases {
		if got := SyntaxDrift("game.js", before, after); got != "" {
			t.Errorf("%s: optional syntax was refused: %s", name, got)
		}
	}
}

func TestSyntaxDriftAllowsGoRawStringsAndJsonValidity(t *testing.T) {
	before := "package a\n\nvar s = `raw`\n"
	after := "package a\n\nvar s = `raw } string`\n"
	if got := SyntaxDrift("main.go", before, after); got != "" {
		t.Fatalf("Go raw string was misread as delimiters: %s", got)
	}
	if got := SyntaxDrift("data.json", `{"a":1}`, `{"a":}`); got == "" {
		t.Fatal("invalid JSON replacement was accepted")
	}
}
