package workspace

import "testing"

// A technology destination is a semantic objective, never a file path. The
// ".js" spelling must not make "Next.js" a target the migration has to change
// by that name.
func TestMigrationTechnologyIsNotAPathTarget(t *testing.T) {
	for _, text := range []string{
		"ok, convert this project to Next.js help me",
		"convert this project to Next.js",
		"migrate the project to Node.js",
		"convert the project to React",
	} {
		t.Run(text, func(t *testing.T) {
			intent := BuildIntentContract(text)
			if intent.Kind != ObjectiveMutation {
				t.Fatalf("kind = %s, want mutation", intent.Kind)
			}
			for _, target := range intent.Targets {
				if target.Kind == TargetPath {
					t.Fatalf("technology became a path target: %+v", intent.Targets)
				}
			}
			var technology string
			for _, target := range intent.Targets {
				if target.Kind == TargetTechnology {
					technology = target.Value
				}
			}
			if technology == "" {
				t.Fatalf("no technology target in %+v", intent.Targets)
			}
			if intent.MutationScope.Kind != MutationScopeWorkspace {
				t.Fatalf("mutation scope = %+v, want workspace", intent.MutationScope)
			}
			if intent.Ambiguous {
				t.Fatalf("technology objective was reported ambiguous: %v", intent.Issues)
			}
		})
	}
}

// A literal path keeps its filesystem meaning and narrows the mutation scope.
func TestPathTargetStillNarrowsMutationScope(t *testing.T) {
	fileIntent := BuildIntentContract("update app/page.tsx")
	if fileIntent.MutationScope.Kind != MutationScopePaths {
		t.Fatalf("file scope = %+v, want paths", fileIntent.MutationScope)
	}
	if len(fileIntent.MutationScope.Files) != 1 || fileIntent.MutationScope.Files[0] != "app/page.tsx" {
		t.Fatalf("file scope = %+v, want app/page.tsx", fileIntent.MutationScope)
	}

	dirIntent := BuildIntentContract("add files under app/")
	if dirIntent.MutationScope.Kind != MutationScopePaths {
		t.Fatalf("directory scope = %+v, want paths", dirIntent.MutationScope)
	}
	if len(dirIntent.MutationScope.Directories) != 1 || dirIntent.MutationScope.Directories[0] != "app" {
		t.Fatalf("directory scope = %+v, want app", dirIntent.MutationScope)
	}
}

// A version or release operation is a project-level fact carried by several
// files. Naming one of them must not turn the objective into a path-bounded
// change that forbids the version markers and notes it necessarily updates.
func TestVersionReleaseObjectiveScopesTheWorkspace(t *testing.T) {
	for _, text := range []string{
		"update new version to v0.1.2 and update changelog.json",
		"bump the version to 2.0.0 and update CHANGELOG.md",
	} {
		t.Run(text, func(t *testing.T) {
			intent := BuildIntentContract(text)
			if intent.Kind != ObjectiveMutation {
				t.Fatalf("kind = %s, want mutation", intent.Kind)
			}
			if intent.MutationScope.Kind != MutationScopeWorkspace {
				t.Fatalf("mutation scope = %+v, want workspace", intent.MutationScope)
			}
			named := false
			for _, target := range intent.Targets {
				if target.Kind == TargetPath {
					named = true
				}
			}
			if !named {
				t.Fatalf("the named file disappeared from the targets: %+v", intent.Targets)
			}
		})
	}
}

// A plain file update stays path-bounded: the release rule must not widen every
// named-file mutation.
func TestPlainFileUpdateKeepsPathScope(t *testing.T) {
	intent := BuildIntentContract("update changelog.json")
	if intent.MutationScope.Kind != MutationScopePaths {
		t.Fatalf("mutation scope = %+v, want paths", intent.MutationScope)
	}
}

// A named file inside a repository migration is part of the workspace scope,
// not a boundary that makes every other migrated file unexpected.
func TestRepositoryMigrationKeepsWorkspaceScopeWithNamedFile(t *testing.T) {
	intent := BuildIntentContract("convert this project to Next.js and update package.json")
	if intent.MutationScope.Kind != MutationScopeWorkspace {
		t.Fatalf("migration scope = %+v, want workspace", intent.MutationScope)
	}
}

// An informational migration question may name the technology, but it must not
// acquire a mutable path target from the technology's spelling.
func TestInformationalMigrationKeepsSemanticTargetOnly(t *testing.T) {
	intent := BuildIntentContract("How to convert this project to Next.js?")
	if intent.Kind != ObjectiveInformational {
		t.Fatalf("kind = %s, want informational", intent.Kind)
	}
	for _, target := range intent.Targets {
		if target.Kind == TargetPath {
			t.Fatalf("question acquired a path target: %+v", intent.Targets)
		}
	}
}

// An all-caps document name is a path, not a declaration. "CAPABILITIES" is the
// stem of "CAPABILITIES.md"; treating it as a Go symbol creates a coordinate
// requirement no repository can satisfy.
func TestAllCapsDocumentNameIsNotASymbolTarget(t *testing.T) {
	intent := BuildIntentContract("Read CAPABILITIES.md and BENCHMARKS.md for deeper coverage.")
	paths := map[string]bool{}
	for _, target := range intent.Targets {
		switch target.Kind {
		case TargetSymbol, TargetPackage:
			t.Fatalf("document stem became a declaration target: %+v", intent.Targets)
		case TargetPath:
			paths[target.Value] = true
		}
	}
	for _, want := range []string{"CAPABILITIES.md", "BENCHMARKS.md"} {
		if !paths[want] {
			t.Fatalf("path target %q missing from %+v", want, intent.Targets)
		}
	}
}

// A URL path segment can look like an exported Go name. Treating an invite
// code as a declaration target made the task demand a symbol that cannot exist.
func TestURLSegmentIsNotASymbolTarget(t *testing.T) {
	for _, text := range []string{
		"update new discord link: https://discord.gg/U3ne6GqR4R",
		"update new discord link: https://discord.gg/7T9tG2RF9",
	} {
		intent := BuildIntentContract(text)
		for _, target := range intent.Targets {
			if target.Kind == TargetSymbol {
				t.Fatalf("%q produced symbol target %q", text, target.Value)
			}
		}
	}
}

// The all-caps rejection must not discard an identifier-shaped constant, and a
// CamelCase document stem must be skipped by the path rule even though it looks
// like a Go exported name.
func TestSymbolExtractionKeepsConstantsAndSkipsDocumentStems(t *testing.T) {
	if got := extractSymbolTargets("Fix MAX_RETRIES"); len(got) != 1 || got[0] != "MAX_RETRIES" {
		t.Fatalf("constant extraction = %v, want MAX_RETRIES", got)
	}
	for _, text := range []string{"Read CAPABILITIES.md", "Read GrepTool.md"} {
		if got := extractSymbolTargets(text); len(got) != 0 {
			t.Fatalf("%q produced symbol targets %v, want none", text, got)
		}
	}
}
