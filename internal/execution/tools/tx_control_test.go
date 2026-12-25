package tools

import "testing"

func TestParseTxControlCommand(t *testing.T) {
	cases := []struct {
		command string
		wantOK  bool
		sub     string
		txID    string
		dryRun  bool
		help    bool
	}{
		{"tx commit tx-1", true, "commit", "tx-1", false, false},
		{"cd /workspace && tx commit tx-2 2>&1", true, "commit", "tx-2", false, false},
		{"agent-tx abort tx-3", true, "abort", "tx-3", false, false},
		{"tx commit --dry-run tx-4", true, "commit", "tx-4", true, false},
		{"agent-tx commit --help 2>&1", true, "commit", "", false, true},
		{"agent-tx status tx-5 --json", true, "status", "", false, false},
		{"echo hi && tx commit tx-6", false, "", "", false, false},
		{"go test ./...", false, "", "", false, false},
	}
	for _, tc := range cases {
		got, ok := parseTxControlCommand(tc.command)
		if ok != tc.wantOK {
			t.Errorf("parseTxControlCommand(%q) ok=%v, want %v", tc.command, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if got.Subcommand != tc.sub || got.TxID != tc.txID || got.DryRun != tc.dryRun || got.Help != tc.help {
			t.Errorf("parseTxControlCommand(%q) = %+v, want sub=%q tx=%q dry=%v help=%v",
				tc.command, got, tc.sub, tc.txID, tc.dryRun, tc.help)
		}
	}
}
