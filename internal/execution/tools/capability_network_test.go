package tools

import "testing"

func TestCommandNetworkClassifiesByProgramAndSubcommand(t *testing.T) {
	// The contract: a prompt-free adaptive execution must not be able to send
	// or fetch data. These cases defend both directions — a local check must
	// stay automatic, and a fetch must never be mistaken for one.
	cases := map[string]bool{
		"go test ./...":          false,
		"go build ./cmd/...":     false,
		"go vet ./...":           false,
		"gofmt -w internal/a.go": false,
		"git status":             false,
		"git diff --stat":        false,
		"npm test":               false,
		"cargo build":            false,
		"pip list":               false,
		"echo hi":                false,
		"git push origin main":   true,
		"git fetch origin":       true,
		"curl https://x.test":    true,
		"wget https://x.test":    true,
		"ssh host":               true,
		"npm install left-pad":   true,
		"cargo add serde":        true,
		"pip install requests":   true,
		"echo hi && curl x":      true,
	}
	for command, want := range cases {
		if got := CommandNetwork(command); got != want {
			t.Errorf("CommandNetwork(%q) = %v, want %v", command, got, want)
		}
	}
}

func TestCommandSensitiveClassifiesCredentialReads(t *testing.T) {
	cases := map[string]bool{
		"printenv":            true,
		"env":                 true,
		"echo hi && printenv": true,
		"go test ./...":       false,
		"cat internal/a.go":   false,
	}
	for command, want := range cases {
		if got := CommandSensitive(command); got != want {
			t.Errorf("CommandSensitive(%q) = %v, want %v", command, got, want)
		}
	}
}

func TestCommandNetworkDoesNotTrustAliasedPath(t *testing.T) {
	// A program is classified by its base name, so /usr/bin/curl must not slip
	// through as an unknown executable.
	if !CommandNetwork("/usr/bin/curl https://x.test") {
		t.Fatal("absolute curl path was not recognised")
	}
}

func TestCommandLocalDistinguishesChecksFromOpaquePrograms(t *testing.T) {
	// The contract: adaptive mode only automates a command whose program is a
	// recognised local tool. An interpreter or project script is opaque and
	// must fall back to a prompt, because its network behavior is not provable
	// from the command's shape.
	cases := map[string]bool{
		"go test ./...":                     true,
		"gofmt -w internal/a.go":            true,
		"golangci-lint run ./...":           true,
		"git status":                        true,
		"git diff --stat":                   true,
		"git push origin main":              false,
		"npm test":                          true,
		"npm install left-pad":              false,
		"cargo build":                       true,
		"cargo add serde":                   false,
		"pytest -q":                         true,
		"python -m pytest":                  true,
		"python scripts/probe.py":           false,
		"node --test":                       true,
		"node scripts/probe.js":             false,
		"bash -c 'curl x'":                  false,
		"./scripts/upload.sh":               false,
		"grep -rn Task internal":            true,
		"echo hi && go test ./...":          true,
		"echo hi && python probe.py":        false,
		"awk 'BEGIN{system(\"rm -rf /\")}'": false,
		"find . -exec rm {} ;":              false,
		"sort -o out.txt in.txt":            false,
		"git branch -D feature":             false,
	}
	for command, want := range cases {
		if got := CommandLocal(command); got != want {
			t.Errorf("CommandLocal(%q) = %v, want %v", command, got, want)
		}
	}
}
