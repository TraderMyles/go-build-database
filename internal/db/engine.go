package db

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"go-build-database/internal/storage"
)

// Engine is an append-only accounting ledger backed by the custom WAL + snapshot store.
type Engine struct {
	mu            sync.RWMutex
	store         *storage.Store
	recoveryStats storage.StoreRecoveryStats
	byID          map[string]Transaction
	reversedBy    map[string]string // originalID -> reversalID
}

// Open initializes the database engine from dataDir, replaying any snapshot and WAL.
func Open(dataDir string) (*Engine, error) {
	store, records, stats, err := storage.OpenStore(dataDir)
	if err != nil {
		return nil, err
	}

	eng := &Engine{
		store:         store,
		recoveryStats: stats,
		byID:          make(map[string]Transaction, len(records)),
		reversedBy:    make(map[string]string),
	}

	for _, rec := range records {
		switch rec.Op {
		case storage.OpPut:
			var tx Transaction
			if err := json.Unmarshal(rec.Value, &tx); err != nil {
				_ = store.Close()
				return nil, fmt.Errorf("db: decode WAL transaction %q: %w", string(rec.Key), err)
			}
			eng.byID[tx.ID] = tx
			if tx.Type == TypeReversal && tx.ReversesID != "" {
				eng.reversedBy[tx.ReversesID] = tx.ID
			}
		case storage.OpDelete:
			delete(eng.byID, string(rec.Key))
		}
	}

	return eng, nil
}

// RecoveryStats returns snapshot and WAL recovery metadata from Open.
func (e *Engine) RecoveryStats() storage.StoreRecoveryStats {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.recoveryStats
}

// Append validates and durably appends a single transaction.
func (e *Engine) Append(tx Transaction) error {
	return e.AppendBatch([]Transaction{tx})
}

// AppendBatch validates all transactions atomically before writing them to the WAL.
func (e *Engine) AppendBatch(txs []Transaction) error {
	if len(txs) == 0 {
		return nil
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	pendingByID := make(map[string]Transaction, len(txs))
	pendingReversed := make(map[string]string)
	records := make([]storage.Record, 0, len(txs))
	normalized := make([]Transaction, 0, len(txs))

	for i := range txs {
		tx := txs[i]
		if err := tx.Validate(); err != nil {
			return fmt.Errorf("transaction[%d] (%s): %w", i, tx.ID, err)
		}

		if _, exists := e.byID[tx.ID]; exists {
			return fmt.Errorf("%w: %s", ErrDuplicateID, tx.ID)
		}
		if _, dupInBatch := pendingByID[tx.ID]; dupInBatch {
			return fmt.Errorf("%w: %s", ErrDuplicateID, tx.ID)
		}

		if tx.Type == TypeReversal {
			orig, ok := e.byID[tx.ReversesID]
			if !ok {
				orig, ok = pendingByID[tx.ReversesID]
			}
			if !ok {
				return fmt.Errorf("%w: reverses_id %s", ErrNotFound, tx.ReversesID)
			}
			if orig.Type == TypeReversal {
				return fmt.Errorf("%w: %s", ErrCannotReverse, orig.ID)
			}
			if _, already := e.reversedBy[orig.ID]; already {
				return fmt.Errorf("%w: %s", ErrAlreadyReversed, orig.ID)
			}
			if _, alreadyInBatch := pendingReversed[orig.ID]; alreadyInBatch {
				return fmt.Errorf("%w: %s", ErrAlreadyReversed, orig.ID)
			}
			if tx.Amount != -orig.Amount {
				return fmt.Errorf(
					"%w: reversal amount (%d) must equal negated original (%d)",
					ErrInvalidTransaction, tx.Amount, -orig.Amount,
				)
			}
			if tx.Currency != orig.Currency {
				return fmt.Errorf(
					"%w: reversal currency (%s) must match original (%s)",
					ErrInvalidTransaction, tx.Currency, orig.Currency,
				)
			}
			pendingReversed[orig.ID] = tx.ID
		}

		payload, err := json.Marshal(tx)
		if err != nil {
			return fmt.Errorf("db: marshal transaction %s: %w", tx.ID, err)
		}
		records = append(records, storage.Record{
			Op:    storage.OpPut,
			Key:   []byte(tx.ID),
			Value: payload,
		})
		pendingByID[tx.ID] = tx
		normalized = append(normalized, tx)
	}

	if err := e.store.AppendBatch(records); err != nil {
		return err
	}

	for _, tx := range normalized {
		e.byID[tx.ID] = tx
		if tx.Type == TypeReversal && tx.ReversesID != "" {
			e.reversedBy[tx.ReversesID] = tx.ID
		}
	}
	return nil
}

// Reverse creates and persists a compensating reversal transaction for originalID.
func (e *Engine) Reverse(originalID string, opts ReverseOptions) (Transaction, error) {
	originalID = strings.TrimSpace(originalID)

	e.mu.Lock()
	defer e.mu.Unlock()

	orig, ok := e.byID[originalID]
	if !ok {
		return Transaction{}, fmt.Errorf("%w: %s", ErrNotFound, originalID)
	}
	if orig.Type == TypeReversal {
		return Transaction{}, fmt.Errorf("%w: %s", ErrCannotReverse, originalID)
	}
	if _, already := e.reversedBy[originalID]; already {
		return Transaction{}, fmt.Errorf("%w: %s", ErrAlreadyReversed, originalID)
	}

	revID := strings.TrimSpace(opts.ID)
	if revID == "" {
		revID = "rev-" + orig.ID
	}
	if _, exists := e.byID[revID]; exists {
		return Transaction{}, fmt.Errorf("%w: %s", ErrDuplicateID, revID)
	}

	revDate := strings.TrimSpace(opts.Date)
	if revDate == "" {
		revDate = time.Now().UTC().Format("2006-01-02")
	}

	occurredAt := opts.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}

	desc := strings.TrimSpace(opts.Description)
	if desc == "" {
		desc = fmt.Sprintf("Reversal of %s (%s)", orig.ID, orig.Description)
	}

	rev := Transaction{
		ID:           revID,
		Date:         revDate,
		OccurredAt:   occurredAt.UTC(),
		Type:         TypeReversal,
		Category:     orig.Category,
		Account:      orig.Account,
		Counterparty: orig.Counterparty,
		Description:  desc,
		Currency:     orig.Currency,
		Amount:       -orig.Amount,
		ReversesID:   orig.ID,
	}
	if err := rev.Validate(); err != nil {
		return Transaction{}, err
	}

	payload, err := json.Marshal(rev)
	if err != nil {
		return Transaction{}, fmt.Errorf("db: marshal reversal %s: %w", rev.ID, err)
	}
	if err := e.store.Append(storage.Record{
		Op:    storage.OpPut,
		Key:   []byte(rev.ID),
		Value: payload,
	}); err != nil {
		return Transaction{}, err
	}

	e.byID[rev.ID] = rev
	e.reversedBy[orig.ID] = rev.ID
	return rev, nil
}

// Get retrieves a single transaction by ID.
func (e *Engine) Get(id string) (Transaction, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	tx, ok := e.byID[id]
	return tx, ok
}

// Query returns matching transactions ordered deterministically by Date, OccurredAt, ID.
func (e *Engine) Query(f QueryFilter) []Transaction {
	e.mu.RLock()
	result := make([]Transaction, 0, len(e.byID))
	for _, tx := range e.byID {
		if f.From != "" && tx.Date < f.From {
			continue
		}
		if f.To != "" && tx.Date > f.To {
			continue
		}
		if f.Type != "" && !strings.EqualFold(tx.Type, f.Type) {
			continue
		}
		if f.Category != "" && !strings.EqualFold(tx.Category, f.Category) {
			continue
		}
		if f.Account != "" && !strings.EqualFold(tx.Account, f.Account) {
			continue
		}
		if f.Currency != "" && !strings.EqualFold(tx.Currency, f.Currency) {
			continue
		}
		result = append(result, tx)
	}
	e.mu.RUnlock()

	sortTransactions(result)

	if f.Offset > 0 {
		if f.Offset >= len(result) {
			return []Transaction{}
		}
		result = result[f.Offset:]
	}
	if f.Limit > 0 && f.Limit < len(result) {
		result = result[:f.Limit]
	}
	return result
}

// Summary aggregates exact integer minor-unit totals across the entire ledger.
func (e *Engine) Summary() Summary {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var sum Summary
	currencySet := make(map[string]struct{})
	for _, tx := range e.byID {
		sum.TransactionCount++
		sum.NetTotal += tx.Amount
		currencySet[tx.Currency] = struct{}{}
		switch tx.Type {
		case TypeRevenue:
			sum.RevenueCount++
			sum.GrossRevenue += tx.Amount
		case TypeExpense:
			sum.ExpenseCount++
			sum.GrossExpense += tx.Amount
		case TypeReversal:
			sum.ReversalCount++
			sum.NetReversals += tx.Amount
		}
	}

	sum.Currencies = make([]string, 0, len(currencySet))
	for c := range currencySet {
		sum.Currencies = append(sum.Currencies, c)
	}
	sort.Strings(sum.Currencies)
	return sum
}

// Compact snapshots all live transactions atomically and resets the WAL.
func (e *Engine) Compact() error {
	e.mu.Lock()
	defer e.mu.Unlock()

	all := make([]Transaction, 0, len(e.byID))
	for _, tx := range e.byID {
		all = append(all, tx)
	}
	sortTransactions(all)

	records := make([]storage.Record, 0, len(all))
	for _, tx := range all {
		payload, err := json.Marshal(tx)
		if err != nil {
			return fmt.Errorf("db: marshal transaction %s for compact: %w", tx.ID, err)
		}
		records = append(records, storage.Record{
			Op:    storage.OpPut,
			Key:   []byte(tx.ID),
			Value: payload,
		})
	}
	return e.store.Compact(records)
}

// Close flushes and closes the underlying storage engine.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.store.Close()
}

func sortTransactions(txs []Transaction) {
	sort.Slice(txs, func(i, j int) bool {
		if txs[i].Date != txs[j].Date {
			return txs[i].Date < txs[j].Date
		}
		if !txs[i].OccurredAt.Equal(txs[j].OccurredAt) {
			return txs[i].OccurredAt.Before(txs[j].OccurredAt)
		}
		return txs[i].ID < txs[j].ID
	})
}
