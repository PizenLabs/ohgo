package security

import (
	"encoding/json"
	"strings"
	"testing"
)

func scanWithPath(path, text string) SecretScan {
	policy := DefaultSecretPolicy()
	return policy.ScanSecrets(text, SecretContext{Tool: "read", Path: path})
}

func assertNoSecret(t *testing.T, scan SecretScan, raw string) {
	t.Helper()
	if strings.Contains(scan.Text, raw) {
		t.Fatalf("raw secret %q leaked in scan text: %q", raw, scan.Text)
	}
	for i, finding := range scan.Findings {
		encoded, _ := json.Marshal(finding)
		if strings.Contains(string(encoded), raw) {
			t.Fatalf("finding %d leaked raw secret in metadata: %s", i, encoded)
		}
	}
}

func assertContainsAll(t *testing.T, text string, values ...string) {
	t.Helper()
	for _, value := range values {
		if !strings.Contains(text, value) {
			t.Fatalf("text %q is missing %q", text, value)
		}
	}
}

func TestSecretBoundaryRedactsCommonClasses(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		input      string
		wantAbsent []string
		wantPres   []string
		wantKind   SecretKind
	}{
		{
			name: "env file",
			path: ".env",
			input: "DATABASE_HOST=localhost\nDATABASE_USER=app\n" +
				"DATABASE_PASSWORD=hunter2\nOPENAI_API_KEY=sk-proj-A1b2C3d4E5f6G7h8I9j0K1l2M3n4\n",
			wantAbsent: []string{"hunter2", "sk-proj-A1b2C3d4E5f6G7h8I9j0K1l2M3n4"},
			wantPres:   []string{"DATABASE_HOST=localhost", "DATABASE_USER=app", "DATABASE_PASSWORD=", "OPENAI_API_KEY="},
			wantKind:   SecretKindDatabasePassword,
		},
		{
			name:       "json file",
			path:       "config.json",
			input:      `{"database":{"host":"localhost","password":"s3cr3tP@ssw0rd"},"name":"app"}`,
			wantAbsent: []string{"s3cr3tP@ssw0rd"},
			wantPres:   []string{`"host":"localhost"`, `"password":`, `"name":"app"`},
			wantKind:   SecretKindPassword,
		},
		{
			name: "yaml file",
			path: "deploy/config.yaml",
			input: "database:\n  host: db.internal\n  password: yaml-s3cr3t\n" +
				"  url: postgres://app:yaml-url-pass@db.internal:5432/app\n",
			wantAbsent: []string{"yaml-s3cr3t", "yaml-url-pass"},
			wantPres:   []string{"host: db.internal", "password:", "postgres://app:", "@db.internal:5432/app"},
			wantKind:   SecretKindPassword,
		},
		{
			name:       "toml file",
			path:       "config.toml",
			input:      "host = \"localhost\"\npassword = \"toml-s3cr3t\"\nport = 5432\n",
			wantAbsent: []string{"toml-s3cr3t"},
			wantPres:   []string{"host = \"localhost\"", "password =", "port = 5432"},
			wantKind:   SecretKindPassword,
		},
		{
			name:       "ini file",
			path:       "settings.ini",
			input:      "[auth]\napi_key = abcd1234efgh5678ijkl9012mnop\n",
			wantAbsent: []string{"abcd1234efgh5678ijkl9012mnop"},
			wantPres:   []string{"[auth]", "api_key ="},
			wantKind:   SecretKindAPIKey,
		},
		{
			name: "shell export",
			path: "",
			input: "export GITHUB_TOKEN=ghp_1234567890abcdefghijklmnopqrstuvwxyz\n" +
				"export DATABASE_PASSWORD=\"two words secret\"\n",
			wantAbsent: []string{"ghp_1234567890abcdefghijklmnopqrstuvwxyz", "two words secret"},
			wantPres:   []string{"export GITHUB_TOKEN=", "export DATABASE_PASSWORD="},
			wantKind:   SecretKindAccessToken,
		},
		{
			name: "source code",
			path: "internal/client/client.go",
			input: "func newClient() {\n\tpassword := \"go-s3cr3t\"\n" +
				"\tapiKey := \"sk-A1b2C3d4E5f6G7h8I9j0K1l2M3n4\"\n" +
				"\tclient := NewClient(\"https://api.example.com\", apiKey)\n}\n",
			wantAbsent: []string{"go-s3cr3t", "sk-A1b2C3d4E5f6G7h8I9j0K1l2M3n4"},
			wantPres:   []string{"password :=", "apiKey :=", "https://api.example.com"},
			wantKind:   SecretKindAPIKey,
		},
		{
			name:       "connection string",
			path:       "appsettings.json",
			input:      "Server=db.example.com;User Id=app;Password=conn-s3cr3t;Database=app;",
			wantAbsent: []string{"conn-s3cr3t"},
			wantPres:   []string{"Server=db.example.com", "User Id=app", "Password=", "Database=app"},
			wantKind:   SecretKindPassword,
		},
		{
			name:       "authorization header",
			path:       "",
			input:      "Authorization: Bearer header-token-value-1234567890\nContent-Type: application/json\n",
			wantAbsent: []string{"header-token-value-1234567890"},
			wantPres:   []string{"Authorization: Bearer ", "Content-Type: application/json"},
			wantKind:   SecretKindBearerToken,
		},
		{
			name:       "cookie header",
			path:       "",
			input:      "Cookie: session=cookie-secret-value; theme=dark-cookie-value\n",
			wantAbsent: []string{"cookie-secret-value", "dark-cookie-value"},
			wantPres:   []string{"Cookie: session=", "; theme="},
			wantKind:   SecretKindCookie,
		},
		{
			name:       "private key",
			path:       "keys/server.pem",
			input:      "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAAB\nAAAAdwAAAAdzc2gtZWQyNTUxOQ\n-----END OPENSSH PRIVATE KEY-----\n",
			wantAbsent: []string{"b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAAB", "AAAAdwAAAAdzc2gtZWQyNTUxOQ"},
			wantPres:   []string{"-----BEGIN OPENSSH PRIVATE KEY-----", "-----END OPENSSH PRIVATE KEY-----"},
			wantKind:   SecretKindSSHPrivateKey,
		},
		{
			name:       "jwt token",
			path:       "docs/example.md",
			input:      "token: eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c\n",
			wantAbsent: []string{"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"},
			wantPres:   []string{"token:"},
			wantKind:   SecretKindJWT,
		},
		{
			name:       "slack webhook",
			path:       "ci/config.yml",
			input:      "url: https://hooks.slack.com/services/T123ABC/B456DEF/aB7cD9eF1gH3iJ5kL7mN9pQ\n",
			wantAbsent: []string{"T123ABC/B456DEF/aB7cD9eF1gH3iJ5kL7mN9pQ"},
			wantPres:   []string{"https://hooks.slack.com/services/"},
			wantKind:   SecretKindWebhookSecret,
		},
		{
			name:       "netrc password",
			path:       ".netrc",
			input:      "machine api.example.com login app password netrc-s3cr3t\n",
			wantAbsent: []string{"netrc-s3cr3t"},
			wantPres:   []string{"machine api.example.com", "login app", "password "},
			wantKind:   SecretKindPassword,
		},
		{
			name:       "database url query",
			path:       ".env",
			input:      "DATABASE_URL=postgres://app:url-api-secret@db.example.com:5432/app?sslmode=require\n",
			wantAbsent: []string{"url-api-secret"},
			wantPres:   []string{"DATABASE_URL=postgres://app:", "@db.example.com:5432/app?sslmode=require"},
			wantKind:   SecretKindPassword,
		},
		{
			name:       "cloud credentials",
			path:       ".env",
			input:      "AWS_ACCESS_KEY_ID=AKIA4Q7Z9X2M8N6P1R3T\nAWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYREALKEY\n",
			wantAbsent: []string{"AKIA4Q7Z9X2M8N6P1R3T", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYREALKEY"},
			wantPres:   []string{"AWS_ACCESS_KEY_ID=", "AWS_SECRET_ACCESS_KEY="},
			wantKind:   SecretKindAWSAccessKey,
		},
		{
			name:       "client secret",
			path:       "config.json",
			input:      `{"client_secret":"client-s3cr3t-value"}`,
			wantAbsent: []string{"client-s3cr3t-value"},
			wantPres:   []string{`"client_secret":`},
			wantKind:   SecretKindClientSecret,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scan := scanWithPath(tt.path, tt.input)
			if scan.Status != SecretScanRedacted {
				t.Fatalf("status = %q, want redacted; text=%q", scan.Status, scan.Text)
			}
			if len(scan.Findings) == 0 {
				t.Fatal("no findings produced")
			}
			for _, raw := range tt.wantAbsent {
				assertNoSecret(t, scan, raw)
			}
			assertContainsAll(t, scan.Text, tt.wantPres...)
			if !strings.Contains(scan.Text, "$$SECRET") {
				t.Fatalf("no redaction marker in %q", scan.Text)
			}
			foundKind := false
			for _, finding := range scan.Findings {
				if finding.Kind == tt.wantKind {
					foundKind = true
				}
			}
			if !foundKind {
				t.Fatalf("did not classify %q; findings=%+v", tt.wantKind, scan.Findings)
			}
		})
	}
}

func TestSecretBoundaryPreservesNonSecrets(t *testing.T) {
	tests := []struct {
		name  string
		path  string
		input string
	}{
		{
			name: "normal configuration",
			path: ".env",
			input: "DATABASE_HOST=localhost\nPORT=5432\nDATABASE_URL=postgres://localhost/db\n" +
				"NODE_ENV=production\n",
		},
		{
			name:  "url without credentials",
			path:  "config.yaml",
			input: "endpoint: https://api.example.com/v1/items?limit=20&sort=name\n",
		},
		{
			name: "uuid and commit hash",
			path: ".env",
			input: "REQUEST_ID=550e8400-e29b-41d4-a716-446655440000\n" +
				"COMMIT=0123456789abcdef0123456789abcdef01234567\n",
		},
		{
			name:  "timestamp",
			path:  ".env",
			input: "STARTED_AT=2026-12-24T12:34:56Z\n",
		},
		{
			name: "public key block",
			path: "keys/public.pem",
			input: "-----BEGIN PUBLIC KEY-----\n" +
				"MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA1234567890abcdefghijklmnopqrstuvwx\n" +
				"-----END PUBLIC KEY-----\n",
		},
		{
			name: "public key env value",
			path: "config/.env",
			input: "PUBLIC_KEY=-----BEGIN PUBLIC KEY-----\n" +
				"MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA1234567890abcdefghijklmnopqrstuvwx\n" +
				"-----END PUBLIC KEY-----\n",
		},
		{
			name: "documentation examples",
			path: "docs/configuration.md",
			input: "API_KEY=your_api_key_here\nPASSWORD=example-password\n" +
				"TOKEN=<your-token>\nAPIKEY=xxxxxxxxxxxxxxxxxxxxxxxx\n",
		},
		{
			name: "normal identifiers and metadata keys",
			path: "internal/config/config.go",
			input: "PasswordFieldName := \"password\"\nSecretName = \"my-secret-name\"\n" +
				"API_KEY_HEADER := \"X-API-Key\"\nTOKEN_TTL = 3600\nPASSWORD_MIN_LENGTH = 12\n",
		},
		{
			name:  "environment paths",
			path:  "env.txt",
			input: "PWD=/Users/example/project\nSSH_AUTH_SOCK=/tmp/ssh-agent.sock\nPATH=/usr/bin:/bin\n",
		},
		{
			name:  "test fixture marker",
			path:  "testdata/config.yaml",
			input: "api_key: not-a-secret-fixture\n",
		},
		{
			name:  "credential location reference",
			path:  ".env",
			input: "GOOGLE_APPLICATION_CREDENTIALS=/etc/gcp/service-account.json\n",
		},
		{
			name: "source variable references",
			path: "internal/client/client.go",
			input: "password := lookupPassword()\napiKey := os.Getenv(\"API_KEY\")\n" +
				"secret := resolved.secretValue\n",
		},
		{
			name:  "ordinary shell configuration",
			path:  "scripts/deploy.sh",
			input: "DATABASE_HOST=localhost\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scan := scanWithPath(tt.path, tt.input)
			if scan.Status != SecretScanClean {
				t.Fatalf("status = %q findings=%+v\noutput=%q", scan.Status, scan.Findings, scan.Text)
			}
			if scan.Text != tt.input {
				t.Fatalf("text changed:\nwant=%q\ngot =%q", tt.input, scan.Text)
			}
		})
	}
}

func TestSecretBoundaryVisibilityPolicy(t *testing.T) {
	input := "DATABASE_HOST=localhost\nDATABASE_PASSWORD=hunter2\n"
	cases := []struct {
		name       string
		policy     SecretPolicy
		wantStatus SecretScanStatus
		wantVis    SecretVisibility
		wantBlock  bool
	}{
		{
			name:       "metadata only",
			policy:     SecretPolicy{Visibility: VisibilityMetadataOnly},
			wantStatus: SecretScanDetected,
			wantVis:    VisibilityMetadataOnly,
		},
		{
			name:       "human only",
			policy:     SecretPolicy{Visibility: VisibilityHumanOnly},
			wantStatus: SecretScanDetected,
			wantVis:    VisibilityHumanOnly,
		},
		{
			name:       "blocked",
			policy:     SecretPolicy{Visibility: VisibilityBlocked},
			wantStatus: SecretScanBlocked,
			wantVis:    VisibilityBlocked,
			wantBlock:  true,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			scan := tt.policy.ScanSecrets(input, SecretContext{Path: ".env"})
			if scan.Status != tt.wantStatus {
				t.Fatalf("status = %q, want %q", scan.Status, tt.wantStatus)
			}
			if scan.Visibility != tt.wantVis {
				t.Fatalf("visibility = %q, want %q", scan.Visibility, tt.wantVis)
			}
			if scan.Blocked != tt.wantBlock {
				t.Fatalf("blocked = %v, want %v", scan.Blocked, tt.wantBlock)
			}
			if strings.Contains(scan.Text, "hunter2") || strings.Contains(scan.Text, "localhost") {
				t.Fatalf("metadata view leaked content: %q", scan.Text)
			}
			assertContainsAll(t, scan.Text, "contains_secret=true", "secret_types=[database_password]")
			assertNoSecret(t, scan, "hunter2")
		})
	}

	disabled := SecretPolicy{Disabled: true}.ScanSecrets(input, SecretContext{})
	if disabled.Status != SecretScanDisabled || disabled.Text != input {
		t.Fatalf("disabled policy changed text: status=%q text=%q", disabled.Status, disabled.Text)
	}
	if got := NormalizeSecretVisibility("public"); got != VisibilityRedacted {
		t.Fatalf("unknown visibility normalized to %q, want REDACTED", got)
	}
}

func TestSecretBoundaryFailClosedOnOversizedInput(t *testing.T) {
	input := strings.Repeat("a", MaxSecretScanBytes+1)
	scan := DefaultSecretPolicy().ScanSecrets(input, SecretContext{})
	if !scan.Failed || scan.Status != SecretScanFailure || !scan.Blocked {
		t.Fatalf("oversized scan = status %q failed=%v blocked=%v, want failure/blocked", scan.Status, scan.Failed, scan.Blocked)
	}
	if strings.Contains(scan.Text, strings.Repeat("a", 64)) {
		t.Fatal("oversized input leaked content")
	}
}

func TestSecretBoundaryBareVariableOutputs(t *testing.T) {
	// printenv of a sensitive variable prints a bare value with no key.
	cmd := "printenv DATABASE_PASSWORD"
	out := "$ printenv DATABASE_PASSWORD\n\nhunter2-not-long\n\n[exit code 0, 1ms]"
	scan := DefaultSecretPolicy().ScanSecrets(out, SecretContext{Tool: "bash", Command: cmd})
	if strings.Contains(scan.Text, "hunter2-not-long") {
		t.Fatalf("bare sensitive env output leaked: %q", scan.Text)
	}
	assertContainsAll(t, scan.Text, "$ printenv DATABASE_PASSWORD", "[exit code 0, 1ms]")

	// A non-sensitive env read keeps its output useful.
	out = "$ printenv DATABASE_HOST\n\ndb.internal\n\n[exit code 0, 1ms]"
	scan = DefaultSecretPolicy().ScanSecrets(out, SecretContext{Tool: "bash", Command: "printenv DATABASE_HOST"})
	if strings.Contains(scan.Text, "$$SECRET") {
		t.Fatalf("non-sensitive env output was redacted: %q", scan.Text)
	}
}

func TestSecretFileReason(t *testing.T) {
	for _, path := range []string{
		".env", ".env.local", "deploy/prod.env", "secrets.json", "secrets.yaml",
		"credentials.json", "deploy/signing.key", ".ssh/id_rsa", "keys/server.pem",
		"config.secret", "config.secrets",
	} {
		if SecretFileReason(path) == "" {
			t.Errorf("%q was not classified as secret material", path)
		}
	}
	for _, path := range []string{
		".env.example", ".env.sample", ".env.template", ".env.dist",
		"internal/provider/creds/creds.go", "docs/security.md", "keys.go",
		"config.yaml", "keys/public.pub",
	} {
		if reason := SecretFileReason(path); reason != "" {
			t.Errorf("%q was classified as %q", path, reason)
		}
	}
}

func TestSecretContextFor(t *testing.T) {
	ctx := SecretContextFor("bash", map[string]any{
		"command": "cat .env",
		"url":     "https://example.com",
	})
	if ctx.Tool != "bash" || ctx.Command != "cat .env" || ctx.URL != "https://example.com" {
		t.Fatalf("unexpected context: %+v", ctx)
	}
	ctx = SecretContextFor("read", map[string]any{"path": ".env"})
	if ctx.Path != ".env" {
		t.Fatalf("path = %q, want .env", ctx.Path)
	}
}

func TestSecretBoundaryDetectsDollarPrefixedPasswordHash(t *testing.T) {
	raw := "$2b$10$abcdefghijklmnopqrstuv"
	scan := scanWithPath(".env", "DATABASE_PASSWORD="+raw+"\n")
	if scan.Status != SecretScanRedacted {
		t.Fatalf("status = %q, want redacted for a dollar-prefixed credential", scan.Status)
	}
	assertNoSecret(t, scan, raw)
}

// A source comparison is not a credential assignment. The assignment regex
// previously consumed the first '=' of "===" and redacted the operator tail,
// making ordinary code invisible to the model and triggering phantom edits.
func TestSecretBoundaryKeepsJavaScriptComparisons(t *testing.T) {
	text := "window.addEventListener('keydown', e => {\n" +
		"  if (e.key === ' ') e.preventDefault();\n" +
		"  if (e.key == 'p') togglePause();\n" +
		"});\n"
	scan := scanWithPath("js/game.js", text)
	if scan.Redacted || scan.Status != SecretScanClean || scan.Text != text {
		t.Fatalf("comparison scan = status %q text %q findings %+v, want clean unchanged text", scan.Status, scan.Text, scan.Findings)
	}
}

// A shell command that reads a source file emits code into an inline tool
// result without a path argument on the tool call. The source context must
// follow the command, or generic JS identifiers are masked out of the output.
func TestSecretBoundaryKeepsShellSourceOutput(t *testing.T) {
	text := "const STORAGE_KEY = 'harbor_save_v1';\n" +
		"if (e.key === 'm') { localStorage.setItem(STORAGE_KEY, 'x'); }\n"
	for _, command := range []string{
		"sed -n '1,120p' js/game.js",
		"cat js/game.js",
		"grep -n STORAGE_KEY js/game.js",
		"sed -n '1,120p' index.html",
		"git diff",
		"git diff HEAD -- js/game.js",
		"git -C repo diff",
		"grep -rn STORAGE_KEY .",
		"rg STORAGE_KEY",
		`cat "$GAME_FILE"`,
		"cat index",
		"sed -n '1,120p'",
	} {
		ctx := SecretContextFor("bash", map[string]any{"command": command})
		scan := DefaultSecretPolicy().ScanSecrets(text, ctx)
		if scan.Redacted || scan.Status != SecretScanClean || scan.Text != text {
			t.Fatalf("bash %q = status %q text %q findings %+v, want clean source text",
				command, scan.Status, scan.Text, scan.Findings)
		}
	}

	// High-confidence credentials in source output still redact.
	secret := "sk-proj-A1b2C3d4E5f6G7h8I9j0K1l2M3n4"
	api := DefaultSecretPolicy().ScanSecrets("const API_KEY = '"+secret+"';\n",
		SecretContextFor("bash", map[string]any{"command": "cat js/config.js"}))
	if api.Status != SecretScanRedacted {
		t.Fatalf("API_KEY in shell source output = status %q, want redacted", api.Status)
	}
	assertNoSecret(t, api, secret)

	// Secret-file output keeps its sensitive context.
	envText := "DATABASE_PASSWORD=hunter2\nAPI_KEY=abcd1234efgh5678ijkl9012mnop\n"
	env := DefaultSecretPolicy().ScanSecrets(envText,
		SecretContextFor("bash", map[string]any{"command": "cat .env"}))
	if env.Status != SecretScanRedacted {
		t.Fatalf("shell .env output = status %q, want redacted", env.Status)
	}
	assertNoSecret(t, env, "hunter2")
	assertNoSecret(t, env, "abcd1234efgh5678ijkl9012mnop")

	// A diff that contains a real credential still redacts it, even though the
	// same command's generic source constants are preserved.
	diffEnv := "diff --git a/js/game.js b/js/game.js\n+const STORAGE_KEY = 'harbor_save_v1';\n" +
		"diff --git a/.env b/.env\n+DATABASE_PASSWORD=" + secretBoundaryTestCanary + "\n"
	diff := DefaultSecretPolicy().ScanSecrets(diffEnv,
		SecretContextFor("bash", map[string]any{"command": "git diff"}))
	if !strings.Contains(diff.Text, "STORAGE_KEY = 'harbor_save_v1'") {
		t.Fatalf("git diff lost source constant: %q", diff.Text)
	}
	assertNoSecret(t, diff, secretBoundaryTestCanary)

	// The same reader commands targeting configuration files keep strict
	// secret context.
	config := `{"KEY": "abcd1234efgh5678ijkl9012mnop"}`
	for _, command := range []string{"cat config.json", "sed -n '1,20p' config.json"} {
		scan := DefaultSecretPolicy().ScanSecrets(config,
			SecretContextFor("bash", map[string]any{"command": command}))
		if scan.Status != SecretScanRedacted {
			t.Fatalf("bash %q config = status %q, want redacted", command, scan.Status)
		}
		assertNoSecret(t, scan, "abcd1234efgh5678ijkl9012mnop")
	}

	// A command that merely mentions git diff in its arguments is not source
	// inspection and must not gain the generic-key exception.
	echo := DefaultSecretPolicy().ScanSecrets("KEY=abcd1234efgh5678ijkl9012mnop\n",
		SecretContextFor("bash", map[string]any{"command": "echo git diff"}))
	if echo.Status != SecretScanRedacted {
		t.Fatalf("echo git diff = status %q, want redacted", echo.Status)
	}
	assertNoSecret(t, echo, "abcd1234efgh5678ijkl9012mnop")
}

const secretBoundaryTestCanary = "OHGO_UNIT_SECRET_7f3d9c1e2b3a4c5d"

// A generic application constant named KEY in source code is not a credential.
// Redacting it hides the exact anchor the model needs to edit the file, causing
// repeated invalid_mutation failures. A high-confidence API_KEY literal is
// still redacted.
func TestSecretBoundaryKeepsGenericSourceKeyConstant(t *testing.T) {
	text := "const KEY = 'sunset-sprint-v1';\nlocalStorage.getItem(KEY);\n"
	scan := scanWithPath("js/storage.js", text)
	if scan.Redacted || scan.Status != SecretScanClean || scan.Text != text {
		t.Fatalf("generic KEY constant = status %q text %q findings %+v, want clean unchanged text", scan.Status, scan.Text, scan.Findings)
	}

	secret := "sk-proj-A1b2C3d4E5f6G7h8I9j0K1l2M3n4"
	api := scanWithPath("js/config.js", "const API_KEY = '"+secret+"';\n")
	if api.Status != SecretScanRedacted {
		t.Fatalf("API_KEY scan = status %q, want redacted", api.Status)
	}
	assertNoSecret(t, api, secret)
}
