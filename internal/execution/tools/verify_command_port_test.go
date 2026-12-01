package tools

import "testing"

// A service that buffers its startup output must still be reachable when its
// command line names the port. This is the deterministic fallback; output
// discovery remains the first source.
func TestReadinessURLFromCommand(t *testing.T) {
	cases := []struct {
		command string
		want    string
	}{
		{"python3 -m http.server 8080 --bind 127.0.0.1", "http://127.0.0.1:8080"},
		{"npx serve -p 3000", "http://127.0.0.1:3000"},
		{"npm run dev -- --port=5173", "http://127.0.0.1:5173"},
		{"PORT=4000 node server.js", "http://127.0.0.1:4000"},
		{"python3 -m http.server 0", ""},
		{"go run ./cmd/server", ""},
		// A URL printed by the command is not ownership of the port; that
		// command must wait for its own advertisement.
		{"printf 'serving at http://127.0.0.1:8080\\n'", ""},
	}
	for _, tc := range cases {
		if got := readinessURLFromCommand(tc.command); got != tc.want {
			t.Errorf("readinessURLFromCommand(%q) = %q, want %q", tc.command, got, tc.want)
		}
	}
}
