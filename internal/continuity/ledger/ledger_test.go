package ledger

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), ".ohgo", FileName))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return store
}

func TestAppendReadRoundTripPreservesOrderAndFields(t *testing.T) {
	store := openTest(t)
	first := Record{Stage: StageDecision, ActionID: "a1", Tool: "bash", ActionClass: "verify", Risk: "MEDIUM", PolicyOutcome: "AUTO"}
	second := Record{Stage: StageResult, ActionID: "a1", Files: []string{"a.go"}, Verified: true}
	if err := store.Append(first); err != nil {
		t.Fatalf("append first: %v", err)
	}
	if err := store.Append(second); err != nil {
		t.Fatalf("append second: %v", err)
	}

	records, err := store.Read(0)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("got %d records, want 2", len(records))
	}
	if records[0].ActionID != "a1" || records[0].Stage != StageDecision || records[0].ActionClass != "verify" {
		t.Fatalf("decision record lost fields: %+v", records[0])
	}
	if records[1].Stage != StageResult || !records[1].Verified || len(records[1].Files) != 1 {
		t.Fatalf("result record lost fields: %+v", records[1])
	}
	if records[0].Timestamp.IsZero() {
		t.Fatal("Append did not stamp a timestamp")
	}
}

func TestReadLimitReturnsMostRecent(t *testing.T) {
	store := openTest(t)
	for _, id := range []string{"a", "b", "c", "d"} {
		if err := store.Append(Record{Stage: StageDecision, ActionID: id}); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}
	records, err := store.Read(2)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(records) != 2 || records[0].ActionID != "c" || records[1].ActionID != "d" {
		t.Fatalf("Read(2) = %+v, want c,d", records)
	}
}

func TestReadSkipsMalformedAndNewerRecords(t *testing.T) {
	store := openTest(t)
	if err := store.Append(Record{Stage: StageDecision, ActionID: "good"}); err != nil {
		t.Fatalf("append: %v", err)
	}
	// A crashed writer can leave a partial tail; a future build can leave a
	// newer schema. Neither may hide the records this build understands.
	extra := "{\"schema\":1,\"stage\":\"decision\",\"action_id\":\"partial\"\n" +
		"{\"schema\":2,\"stage\":\"decision\",\"action_id\":\"future\"}\n" +
		"{\"schema\":1,\"stage\":\"decision\",\"action_id\":\"tail\"}\n"
	f, err := os.OpenFile(store.Path(), os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open append: %v", err)
	}
	if _, err := f.WriteString(extra); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	records, err := store.Read(0)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	var ids []string
	for _, r := range records {
		ids = append(ids, r.ActionID)
	}
	if strings.Join(ids, ",") != "good,tail" {
		t.Fatalf("ids = %v, want good,tail", ids)
	}
}

func TestRotateKeepsBoundedRecentHistory(t *testing.T) {
	// A long session must not grow the file without bound, and rotation must
	// keep the newest records rather than the oldest.
	store := &Store{path: filepath.Join(t.TempDir(), FileName), maxBytes: 512, maxRecords: 5}
	for i := 0; i < 40; i++ {
		if err := store.Append(Record{Stage: StageDecision, ActionID: strings.Repeat("x", 20)}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	records, err := store.Read(0)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(records) > 5 {
		t.Fatalf("kept %d records, want at most 5", len(records))
	}
	info, err := os.Stat(store.Path())
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Size() > 1200 {
		t.Fatalf("file is %d bytes after rotation, want bounded", info.Size())
	}
}

func TestAppendIsSafeForConcurrentSubagents(t *testing.T) {
	// The gate is shared by a session and every subagent it spawns, so the
	// store must lose no record under concurrent writers.
	store := openTest(t)
	const writers, each = 8, 10
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				if err := store.Append(Record{Stage: StageDecision, ActionID: "a"}); err != nil {
					t.Errorf("append: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	records, err := store.Read(0)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(records) != writers*each {
		t.Fatalf("got %d records, want %d", len(records), writers*each)
	}
}

func TestAppendRefusesUnknownStage(t *testing.T) {
	store := openTest(t)
	if err := store.Append(Record{Stage: "thought"}); err == nil {
		t.Fatal("Append accepted a stage the reader cannot interpret")
	}
}
