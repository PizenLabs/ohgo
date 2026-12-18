package contract

import "testing"

func TestDelegationCommandRejectsHelpProbes(t *testing.T) {
	for _, command := range []string{
		"ohgo run --help",
		"ohgo exec -h",
		"ohgo run --version",
		"ohgo run help",
		"ohgo run --plain 'task' > /tmp/child.log 2>&1 & echo $!",
		"grep '\"session_id\":\"2882\"' ledger.jsonl | grep -iE 'ohgo run'",
		"echo \"ohgo run --plain task\"",
		"echo 'ohgo run --plain task'",
	} {
		if DelegationCommand(command) {
			t.Fatalf("%q was treated as a delegated run", command)
		}
	}
	for _, command := range []string{
		"ohgo run --plain --workspace build --yes \"Investigate and fix\"",
		"ohgo exec --plain 'task'",
		"cat > /tmp/task.md <<'EOF'\nInvestigate and fix\nEOF\nohgo run --plain --workspace build --yes \"$(cat /tmp/task.md)\"",
		"sleep 90; ohgo run --plain --workspace build --yes 'task'",
		"cd repo && ohgo run --plain 'task'",
		"(ohgo run --plain 'task')",
		"/usr/local/bin/ohgo run --plain 'task'",
	} {
		if !DelegationCommand(command) {
			t.Fatalf("%q was not recognized as a delegated run", command)
		}
	}
}
