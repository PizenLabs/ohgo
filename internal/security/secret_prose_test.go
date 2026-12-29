package security

import (
	"strings"
	"testing"
)

// Documentation prose describing credential presence is not a credential
// value. Session 3445's grep/index result contained "when its API key is
// present" and the boundary replaced "present" with $$SECRET1$$, which the
// model then copied into its reasoning and answer.
func TestSecretPhraseStatusProseIsNotRedacted(t *testing.T) {
	scan := DefaultSecretPolicy().ScanSecrets(
		"// defaultModelWithCredential prefers the catalog default when its API key is present",
		SecretContext{Tool: "mcp_read"})
	if scan.Status != SecretScanClean || scan.Redacted {
		t.Fatalf("prose status word was classified as a secret: status=%s text=%q", scan.Status, scan.Text)
	}
	if strings.Contains(scan.Text, "$$SECRET") {
		t.Fatalf("prose scan emitted a redaction marker: %q", scan.Text)
	}

	secret := DefaultSecretPolicy().ScanSecrets(
		"DATABASE_PASSWORD=OHGO_TEST_SECRET_7f3d9c1e2b3a4c5d6e7f8091",
		SecretContext{Path: ".env"})
	if secret.Status != SecretScanRedacted || strings.Contains(secret.Text, "OHGO_TEST_SECRET") {
		t.Fatalf("real credential was not redacted: status=%s text=%q", secret.Status, secret.Text)
	}
}
