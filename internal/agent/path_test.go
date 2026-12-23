package agent

import "testing"

// The path classifier is the shared evidence-class boundary. Its categories
// must keep documentation, manifests, configuration, source, and generated
// content distinct.
func TestClassifyPath(t *testing.T) {
	cases := map[string]PathClass{
		"README.md":                  PathDocumentation,
		"docs/architecture.md":       PathDocumentation,
		"docs":                       PathDocumentation,
		"LICENSE":                    PathDocumentation,
		"go.mod":                     PathManifest,
		"package.json":               PathManifest,
		"docs/requirements.txt":      PathManifest,
		"docker-compose.yml":         PathConfiguration,
		"backend/docker-compose.yml": PathConfiguration,
		"backend/docker/Dockerfile":  PathConfiguration,
		"backend/k8s":                PathConfiguration,
		"main.go":                    PathSource,
		"internal/agent/loop.go":     PathSource,
		"vendor/lib/client.go":       PathGenerated,
		"api/service.pb.go":          PathGenerated,
		"web/app.min.js":             PathGenerated,
		// Authored build tooling is source of truth even under an output
		// directory name; a generated artifact name stays generated.
		"build/githubPagesPlugin.ts":  PathSource,
		"build/postsPlugin.ts":        PathSource,
		"build/app.min.js":            PathGenerated,
		"node_modules/lib/index.ts":   PathGenerated,
		"backend/internal":            PathUnknown,
		"config/settings.yaml":        PathConfiguration,
		"internal/agent/loop_test.go": PathSource,
	}
	for path, want := range cases {
		if got := ClassifyPath(path); got != want {
			t.Errorf("ClassifyPath(%q) = %s, want %s", path, got, want)
		}
	}
}

// The manifest language mapping is shared with the cognition provenance layer
// so a manifest is classified and interpreted by one owner.
func TestBuildArtifactPathClassification(t *testing.T) {
	artifacts := []string{
		"out/proxy.html", "out/proxy.js", "dist/proxy.js", "build/app.js",
		"tsconfig.tsbuildinfo", "web/tsconfig.tsbuildinfo",
		"node_modules/pkg/proxy.js", "coverage/index.html",
		"app/__pycache__/proxy.cpython-311.pyc", ".next/server/proxy.js",
	}
	for _, path := range artifacts {
		if !IsBuildArtifactPath(path) {
			t.Errorf("IsBuildArtifactPath(%q) = false, want generated artifact", path)
		}
	}
	source := []string{
		"src/proxy.go", "app/proxy.tsx", "internal/agent/outbox.go",
		"docs/out.md", "README.md", "",
	}
	for _, path := range source {
		if IsBuildArtifactPath(path) {
			t.Errorf("IsBuildArtifactPath(%q) = true, want authored content", path)
		}
	}
}

func TestManifestLanguage(t *testing.T) {
	cases := map[string]string{
		"backend/go.mod":   "go",
		"package.json":     "javascript",
		"pyproject.toml":   "python",
		"cargo.toml":       "rust",
		"pom.xml":          "",
		"internal/main.go": "",
	}
	for path, want := range cases {
		if got := ManifestLanguage(path); got != want {
			t.Errorf("ManifestLanguage(%q) = %q, want %q", path, got, want)
		}
	}
}

// Test-path detection is the boundary between a test coordinate and test
// behavior. A production file whose name contains a test-like word must not
// become test evidence.
func TestIsTestPath(t *testing.T) {
	cases := map[string]bool{
		"internal/agent/loop_test.go":                     true,
		"backend/internal/order/handler/zz_probe_test.go": true,
		"web/src/__tests__/Button.test.tsx":               true,
		"web/src/components/Button.spec.ts":               true,
		"tests/integration/order.go":                      true,
		"service/src/test/java/OrderTest.java":            true,
		"scripts/check_test.py":                           true,
		"service/tests/test_order.py":                     true,
		"internal/agent/claims.go":                        false,
		"web/src/contest.ts":                              false,
		"docs/testing.md":                                 false,
	}
	for path, want := range cases {
		if got := IsTestPath(path); got != want {
			t.Errorf("IsTestPath(%q) = %v, want %v", path, got, want)
		}
	}
}
