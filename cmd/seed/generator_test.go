package main

import (
	"reflect"
	"testing"

	"go-build-database/internal/db"
)

func TestGenerate_DeterministicAndValidGBP(t *testing.T) {
	cfg := SeedConfig{
		Seed:     42,
		Count:    600,
		Year:     2026,
		Currency: "GBP",
	}

	run1 := Generate(cfg)
	run2 := Generate(cfg)

	if len(run1) != 600 {
		t.Fatalf("expected 600 transactions, got %d", len(run1))
	}
	if !reflect.DeepEqual(run1, run2) {
		t.Fatalf("expected identical output for identical seed")
	}

	dir := t.TempDir()
	eng, err := db.Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if err := eng.AppendBatch(run1); err != nil {
		t.Fatalf("AppendBatch failed: %v", err)
	}

	sum := eng.Summary()
	if sum.TransactionCount != 600 {
		t.Fatalf("expected 600 stored transactions, got %d", sum.TransactionCount)
	}
	if sum.RevenueCount == 0 || sum.ExpenseCount == 0 || sum.ReversalCount == 0 {
		t.Fatalf("expected non-zero revenue, expense, and reversal counts: %+v", sum)
	}
	if len(sum.Currencies) != 1 || sum.Currencies[0] != "GBP" {
		t.Fatalf("expected GBP-only dataset, got %v", sum.Currencies)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Reopen and verify exact summary parity.
	eng2, err := db.Open(dir)
	if err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	defer eng2.Close()

	sum2 := eng2.Summary()
	if !reflect.DeepEqual(sum, sum2) {
		t.Fatalf("summary changed across reopen: before=%+v after=%+v", sum, sum2)
	}
}
