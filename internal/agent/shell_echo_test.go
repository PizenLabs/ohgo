package agent

import "testing"

// TestShellEchoOnlyClassifier keeps the model-echo boundary narrow: only
// commands that cannot read or change repository state are echoes.
func TestShellEchoOnlyClassifier(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    bool
	}{
		{"echo StockReserver is implemented", true},
		{"printf '%s\\n' done", true},
		{"true", true},
		{"env FOO=1 echo hi", true},
		{"echo one && echo two", true},
		{"echo hi > file.txt", false},
		{"cat file.txt", false},
		{"echo hi | cat", false},
		{"echo $(cat file.txt)", false},
		{"go test ./...", false},
		{"", false},
	} {
		if got := ShellEchoOnly(tc.command); got != tc.want {
			t.Errorf("ShellEchoOnly(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}
