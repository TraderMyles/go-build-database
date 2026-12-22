package db

import (
	"errors"
	"testing"
	"time"
)

func TestEngine_AppendReverseReopenAndSummary(t *testing.T) {
	dir := t.TempDir()

	eng, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	batch := []Transaction{
		{
			ID:           "tx-0001",
			Date:         "2026-01-10",
			OccurredAt:   time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC),
			Type:         TypeRevenue,
			Category:     "SaaS Subscription",
			Account:      "Barclays Operating",
			Counterparty: "Northbridge Ltd",
			Description:  "Annual plan renewal",
			Currency:     "GBP",
			Amount:       2400, // £2,400
		},
		{
			ID:           "tx-0002",
			Date:         "2026-01-12",
			OccurredAt:   time.Date(2026, 1, 12, 14, 30, 0, 0, time.UTC),
			Type:         TypeExpense,
			Category:     "Cloud Hosting",
			Account:      "Corporate Card",
			Counterparty: "AWS UK",
			Description:  "January compute",
			Currency:     "GBP",
			Amount:       -450, // -£450
		},
	}

	if err := eng.AppendBatch(batch); err != nil {
		t.Fatalf("AppendBatch failed: %v", err)
	}

	// Duplicate ID must be rejected.
	if err := eng.Append(batch[0]); !errors.Is(err, ErrDuplicateID) {
		t.Fatalf("expected ErrDuplicateID, got %v", err)
	}

	// Sign normalization must reject positive expenses and negative revenue.
	badExpense := batch[1]
	badExpense.ID = "tx-bad-expense"
	badExpense.Amount = 450
	if err := eng.Append(badExpense); !errors.Is(err, ErrInvalidTransaction) {
		t.Fatalf("expected ErrInvalidTransaction for positive expense, got %v", err)
	}

	// Reverse the expense and confirm double-reversal is rejected.
	rev, err := eng.Reverse("tx-0002", ReverseOptions{
		Date:        "2026-01-15",
		OccurredAt:  time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
		Description: "Duplicate charge refunded",
	})
	if err != nil {
		t.Fatalf("Reverse failed: %v", err)
	}
	if rev.Amount != 450 || rev.ReversesID != "tx-0002" || rev.Type != TypeReversal {
		t.Fatalf("unexpected reversal record: %+v", rev)
	}
	if _, err := eng.Reverse("tx-0002", ReverseOptions{}); !errors.Is(err, ErrAlreadyReversed) {
		t.Fatalf("expected ErrAlreadyReversed, got %v", err)
	}

	// Compact and close, then reopen and verify exact recovery.
	if err := eng.Compact(); err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	eng2, err := Open(dir)
	if err != nil {
		t.Fatalf("Reopen failed: %v", err)
	}
	defer eng2.Close()

	sum := eng2.Summary()
	if sum.TransactionCount != 3 || sum.NetTotal != 2400 {
		t.Fatalf("unexpected summary after reopen: %+v", sum)
	}

	filtered := eng2.Query(QueryFilter{From: "2026-01-12", To: "2026-01-15"})
	if len(filtered) != 2 || filtered[0].ID != "tx-0002" || filtered[1].ID != rev.ID {
		t.Fatalf("unexpected filtered query result: %+v", filtered)
	}
}
