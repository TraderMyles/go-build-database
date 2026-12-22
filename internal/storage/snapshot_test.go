package storage

import (
	"testing"
)

func TestStore_SnapshotCompactAndWALReplay(t *testing.T) {
	dir := t.TempDir()

	store, initial, _, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore initial failed: %v", err)
	}
	if len(initial) != 0 {
		t.Fatalf("expected 0 initial records, got %d", len(initial))
	}

	firstBatch := []Record{
		{Op: OpPut, Key: []byte("tx-001"), Value: []byte("10000")},
		{Op: OpPut, Key: []byte("tx-002"), Value: []byte("-2500")},
	}
	if err := store.AppendBatch(firstBatch); err != nil {
		t.Fatalf("AppendBatch failed: %v", err)
	}
	if store.WALSize() == 0 {
		t.Fatalf("expected non-zero WAL size before compact")
	}

	if err := store.Compact(firstBatch); err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
	if store.WALSize() != 0 {
		t.Fatalf("expected WAL size 0 after compact, got %d", store.WALSize())
	}

	postCompact := Record{Op: OpPut, Key: []byte("tx-003"), Value: []byte("7500")}
	if err := store.Append(postCompact); err != nil {
		t.Fatalf("Append after compact failed: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	store2, recovered, stats, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore reopen failed: %v", err)
	}
	defer store2.Close()

	if stats.SnapshotRecords != 2 || stats.WALStats.RecordsRecovered != 1 {
		t.Fatalf("unexpected recovery stats: %+v", stats)
	}
	assertRecordsEqual(t, recovered, append(firstBatch, postCompact))
}
