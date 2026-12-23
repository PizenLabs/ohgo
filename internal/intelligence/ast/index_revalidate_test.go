package ast

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// preserveStatRewrite rewrites a file with content of the same byte length and
// restores the exact mtime, recreating the build-cache/restore blind spot that
// stat-only freshness cannot observe.
func preserveStatRewrite(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(content)) != info.Size() {
		t.Fatalf("replacement for %s is %d bytes, want %d to preserve the stat signature", path, len(content), info.Size())
	}
	if err := os.WriteFile(path, []byte(content), info.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// fixedMtimeIndex builds an eager index after pinning every fixture file to one
// old mtime so a later rewrite can restore the exact stat signature.
func fixedMtimeIndex(t *testing.T, files map[string]string) (*Index, string, time.Time) {
	t.Helper()
	root := indexFixture(t, files)
	old := time.Now().Add(-time.Minute)
	for name := range files {
		if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(name)), old, old); err != nil {
			t.Fatal(err)
		}
	}
	return mustIndex(t, root), root, old
}

func TestIndexDefaultFreshnessCannotSeeSameSizeMtimePreservedRewrite(t *testing.T) {
	idx, root, old := fixedMtimeIndex(t, map[string]string{
		"a.go": "package main\n\nfunc alpha() {}\n",
	})
	if lookupCount(t, idx, "alpha") != 1 {
		t.Fatal("precondition: alpha is indexed")
	}

	preserveStatRewrite(t, filepath.Join(root, "a.go"), "package main\n\nfunc gamma() {}\n", old)

	// Residual contract of the cheap path: a same-size, mtime-preserving
	// rewrite still looks current, so the old symbol is served until an
	// explicit revalidation runs.
	if idx.Stale() {
		t.Fatal("Stale = true for a rewrite that preserved size and mtime; default freshness must stay stat-only")
	}
	if got := lookupCount(t, idx, "alpha"); got != 1 {
		t.Fatalf("Lookup(alpha) = %d, want the stale record served by stat-only freshness", got)
	}
	if got := lookupCount(t, idx, "gamma"); got != 0 {
		t.Fatalf("Lookup(gamma) = %d, want 0 without revalidation", got)
	}
}

func TestIndexRevalidateReparsesSameSizeMtimePreservedRewrite(t *testing.T) {
	idx, root, old := fixedMtimeIndex(t, map[string]string{
		"a.go": "package main\n\nfunc alpha() {}\n",
	})
	if lookupCount(t, idx, "alpha") != 1 {
		t.Fatal("precondition: alpha is indexed")
	}
	before := idx.Info()
	preserveStatRewrite(t, filepath.Join(root, "a.go"), "package main\n\nfunc gamma() {}\n", old)
	if idx.Stale() {
		t.Fatal("precondition: rewrite did not preserve the stat signature")
	}

	if err := idx.Revalidate(context.Background(), []string{"a.go"}); err != nil {
		t.Fatalf("Revalidate: %v", err)
	}
	if got := lookupCount(t, idx, "gamma"); got != 1 {
		t.Fatalf("Lookup(gamma) = %d, want the revalidated symbol", got)
	}
	if got := lookupCount(t, idx, "alpha"); got != 0 {
		t.Fatalf("Lookup(alpha) = %d, want the old symbol gone", got)
	}
	after := idx.Info()
	if after.Generation <= before.Generation {
		t.Fatalf("generation = %d after revalidation, want > %d", after.Generation, before.Generation)
	}
	if after.SnapshotID == before.SnapshotID {
		t.Fatalf("snapshot ID = %q after revalidation, want a new identity", after.SnapshotID)
	}
	if after.SourceFingerprint == before.SourceFingerprint {
		t.Fatalf("source fingerprint = %q after revalidation, want a new fingerprint", after.SourceFingerprint)
	}
	if after.State != FreshnessCurrent {
		t.Fatalf("state = %s after revalidation, want %s", after.State, FreshnessCurrent)
	}
}

func TestIndexRevalidateUnchangedContentIsNoOp(t *testing.T) {
	idx, _, _ := fixedMtimeIndex(t, map[string]string{
		"a.go": "package main\n\nfunc alpha() {}\n",
	})
	initial := idx.Info()
	// The first revalidation has no stored digest yet, so it parses and
	// records one.
	if err := idx.Revalidate(context.Background(), []string{"a.go"}); err != nil {
		t.Fatalf("first Revalidate: %v", err)
	}
	primed := idx.Info()
	if primed.Generation <= initial.Generation {
		t.Fatalf("generation = %d after first revalidation, want > %d", primed.Generation, initial.Generation)
	}

	if err := idx.Revalidate(context.Background(), []string{"a.go"}); err != nil {
		t.Fatalf("second Revalidate: %v", err)
	}
	after := idx.Info()
	if after.Generation != primed.Generation {
		t.Fatalf("generation = %d after unchanged revalidation, want %d", after.Generation, primed.Generation)
	}
	if after.SnapshotID != primed.SnapshotID || after.SourceFingerprint != primed.SourceFingerprint {
		t.Fatalf("snapshot identity changed for unchanged content: %+v -> %+v", primed, after)
	}
	if after.State != FreshnessCurrent {
		t.Fatalf("state = %s after unchanged revalidation, want %s", after.State, FreshnessCurrent)
	}
	if got := lookupCount(t, idx, "alpha"); got != 1 {
		t.Fatalf("Lookup(alpha) = %d after no-op revalidation, want 1", got)
	}
}

func TestIndexRevalidateAllReparsesEveryIndexedFile(t *testing.T) {
	idx, root, old := fixedMtimeIndex(t, map[string]string{
		"a.go": "package main\n\nfunc alpha() {}\n",
		"b.go": "package main\n\nfunc beta() {}\n",
	})
	if lookupCount(t, idx, "alpha") != 1 || lookupCount(t, idx, "beta") != 1 {
		t.Fatal("precondition: both files are indexed")
	}
	preserveStatRewrite(t, filepath.Join(root, "a.go"), "package main\n\nfunc gamma() {}\n", old)
	preserveStatRewrite(t, filepath.Join(root, "b.go"), "package main\n\nfunc zeta() {}\n", old)
	if idx.Stale() {
		t.Fatal("precondition: rewrites did not preserve the stat signature")
	}

	if err := idx.RevalidateAll(context.Background()); err != nil {
		t.Fatalf("RevalidateAll: %v", err)
	}
	if got := lookupCount(t, idx, "gamma"); got != 1 {
		t.Fatalf("Lookup(gamma) = %d, want the revalidated symbol from a.go", got)
	}
	if got := lookupCount(t, idx, "zeta"); got != 1 {
		t.Fatalf("Lookup(zeta) = %d, want the revalidated symbol from b.go", got)
	}
	if got := lookupCount(t, idx, "alpha"); got != 0 {
		t.Fatalf("Lookup(alpha) = %d, want the old symbol gone", got)
	}
	if got := lookupCount(t, idx, "beta"); got != 0 {
		t.Fatalf("Lookup(beta) = %d, want the old symbol gone", got)
	}
}

func TestIndexRevalidateAdaptiveParsesRevalidatedFile(t *testing.T) {
	root := indexFixture(t, map[string]string{
		"a.go": "package main\n\nfunc alpha() {}\n",
	})
	old := time.Now().Add(-time.Minute)
	path := filepath.Join(root, "a.go")
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	idx, err := NewIndexWithOptions(root, IndexOptions{Adaptive: true})
	if err != nil {
		t.Fatalf("NewIndexWithOptions: %v", err)
	}
	before := idx.Info()
	preserveStatRewrite(t, path, "package main\n\nfunc gamma() {}\n", old)

	if err := idx.Revalidate(context.Background(), []string{"a.go"}); err != nil {
		t.Fatalf("Revalidate: %v", err)
	}
	after := idx.Info()
	if after.LastParsedFiles != 1 {
		t.Fatalf("LastParsedFiles = %d, want the revalidated file parsed in adaptive mode", after.LastParsedFiles)
	}
	if after.Generation <= before.Generation {
		t.Fatalf("generation = %d after revalidation, want > %d", after.Generation, before.Generation)
	}
	if got := lookupCount(t, idx, "gamma"); got != 1 {
		t.Fatalf("Lookup(gamma) = %d, want the revalidated symbol", got)
	}
	if got := lookupCount(t, idx, "alpha"); got != 0 {
		t.Fatalf("Lookup(alpha) = %d, want the old symbol gone", got)
	}
}

func TestIndexRevalidateRejectsOutsideRoot(t *testing.T) {
	idx, _, _ := fixedMtimeIndex(t, map[string]string{
		"a.go": "package main\n\nfunc alpha() {}\n",
	})
	outside := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(outside, []byte("package main\n\nfunc outside() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := idx.Info()

	for _, raw := range []string{"../outside.go", outside, "."} {
		if err := idx.Revalidate(context.Background(), []string{raw}); err == nil {
			t.Errorf("Revalidate(%q) = nil, want a containment error", raw)
		}
	}
	if after := idx.Info(); after.Generation != before.Generation {
		t.Fatalf("generation = %d after rejected paths, want %d", after.Generation, before.Generation)
	}
	if got := lookupCount(t, idx, "alpha"); got != 1 {
		t.Fatalf("Lookup(alpha) = %d after rejected paths, want 1", got)
	}
}

func TestIndexRevalidateMissingPathDoesNotPanic(t *testing.T) {
	idx, _, _ := fixedMtimeIndex(t, map[string]string{
		"a.go": "package main\n\nfunc alpha() {}\n",
	})
	before := idx.Info()
	if err := idx.Revalidate(context.Background(), []string{"missing.go"}); err != nil {
		t.Fatalf("Revalidate(missing) = %v, want no-op", err)
	}
	after := idx.Info()
	if after.Generation != before.Generation {
		t.Fatalf("generation = %d after missing path, want unchanged %d", after.Generation, before.Generation)
	}
	if got := lookupCount(t, idx, "alpha"); got != 1 {
		t.Fatalf("Lookup(alpha) = %d after missing path, want 1", got)
	}
}

func TestIndexRevalidateDeletedFileFollowsDeletionSemantics(t *testing.T) {
	idx, root, _ := fixedMtimeIndex(t, map[string]string{
		"a.go": "package main\n\nfunc alpha() {}\n",
		"b.go": "package main\n\nfunc beta() {}\n",
	})
	if err := os.Remove(filepath.Join(root, "a.go")); err != nil {
		t.Fatal(err)
	}
	if err := idx.Revalidate(context.Background(), []string{"a.go"}); err != nil {
		t.Fatalf("Revalidate(deleted) = %v, want deletion semantics", err)
	}
	if got := lookupCount(t, idx, "alpha"); got != 0 {
		t.Fatalf("Lookup(alpha) = %d after revalidating its deleted file, want 0", got)
	}
	if got := lookupCount(t, idx, "beta"); got != 1 {
		t.Fatalf("Lookup(beta) = %d after sibling deletion, want 1", got)
	}
}

// mutatingGoAdapter rewrites the file after parsing it while preserving the
// stat signature, so only the digest check can observe the mid-parse change.
type mutatingGoAdapter struct {
	GoBackend
	mutate      bool
	replacement []byte
	mtime       time.Time
}

func (a *mutatingGoAdapter) ParseFile(path string, opts ParseOptions) (FileFacts, error) {
	facts, err := a.GoBackend.ParseFile(path, opts)
	if err != nil || !a.mutate {
		return facts, err
	}
	a.mutate = false
	if err := os.WriteFile(path, a.replacement, 0o644); err != nil {
		return FileFacts{}, err
	}
	if err := os.Chtimes(path, a.mtime, a.mtime); err != nil {
		return FileFacts{}, err
	}
	return facts, nil
}

func TestIndexRevalidateReportsContentChangeDuringParse(t *testing.T) {
	root := indexFixture(t, map[string]string{
		"a.go": "package main\n\nfunc alpha() {}\n",
	})
	old := time.Now().Add(-time.Minute)
	path := filepath.Join(root, "a.go")
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	adapter := &mutatingGoAdapter{GoBackend: GoBackend{}}
	idx, err := NewIndexWithOptions(root, IndexOptions{Adapters: []Adapter{adapter}})
	if err != nil {
		t.Fatalf("NewIndexWithOptions: %v", err)
	}
	before := idx.Info()
	adapter.mutate = true
	adapter.replacement = []byte("package main\n\nfunc gamma() {}\n")
	adapter.mtime = old

	err = idx.Revalidate(context.Background(), []string{"a.go"})
	if !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("Revalidate = %v, want ErrSourceChanged", err)
	}
	if after := idx.Info(); after.Generation != before.Generation {
		t.Fatalf("generation = %d after failed revalidation, want %d", after.Generation, before.Generation)
	}
	if got := lookupCount(t, idx, "alpha"); got != 1 {
		t.Fatalf("Lookup(alpha) = %d after failed revalidation, want the retained snapshot", got)
	}
}
