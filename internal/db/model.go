package db

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	TypeRevenue  = "revenue"
	TypeExpense  = "expense"
	TypeReversal = "reversal"
)

var (
	ErrInvalidTransaction = errors.New("db: invalid transaction")
	ErrDuplicateID        = errors.New("db: duplicate transaction id")
	ErrNotFound           = errors.New("db: transaction not found")
	ErrAlreadyReversed    = errors.New("db: transaction already reversed")
	ErrCannotReverse      = errors.New("db: cannot reverse a reversal transaction")
)

// Transaction is a single append-only accounting ledger entry.
//
// Monetary storage & sign normalization convention:
//   - Amount is stored as a signed whole integer (int64) in major currency units (GBP).
//   - revenue:  Amount > 0  (e.g., +1250 = £1,250)
//   - expense:  Amount < 0  (e.g.,  -450 = -£450)
//   - reversal: Amount == -original.Amount, with ReversesID set.
//
// Summing Amount across all rows yields exact net P&L with zero floating-point drift.
type Transaction struct {
	ID           string    `json:"id"`
	Date         string    `json:"date"`
	OccurredAt   time.Time `json:"occurred_at"`
	Type         string    `json:"type"`
	Category     string    `json:"category"`
	Account      string    `json:"account"`
	Counterparty string    `json:"counterparty"`
	Description  string    `json:"description"`
	Currency     string    `json:"currency"`
	Amount       int64     `json:"amount"`
	ReversesID   string    `json:"reverses_id"`
}

// Validate checks schema integrity and enforces the sign-normalization policy.
func (tx *Transaction) Validate() error {
	tx.ID = strings.TrimSpace(tx.ID)
	tx.Date = strings.TrimSpace(tx.Date)
	tx.Type = strings.ToLower(strings.TrimSpace(tx.Type))
	tx.Category = strings.TrimSpace(tx.Category)
	tx.Account = strings.TrimSpace(tx.Account)
	tx.Counterparty = strings.TrimSpace(tx.Counterparty)
	tx.Description = strings.TrimSpace(tx.Description)
	tx.Currency = strings.ToUpper(strings.TrimSpace(tx.Currency))
	tx.ReversesID = strings.TrimSpace(tx.ReversesID)

	if tx.ID == "" {
		return fmt.Errorf("%w: id is required", ErrInvalidTransaction)
	}
	parsedDate, err := time.Parse("2006-01-02", tx.Date)
	if err != nil {
		return fmt.Errorf("%w: date must be YYYY-MM-DD", ErrInvalidTransaction)
	}
	if tx.OccurredAt.IsZero() {
		tx.OccurredAt = parsedDate.UTC()
	} else {
		tx.OccurredAt = tx.OccurredAt.UTC()
	}

	if len(tx.Currency) != 3 {
		return fmt.Errorf("%w: currency must be a 3-letter ISO-4217 code", ErrInvalidTransaction)
	}
	if tx.Category == "" {
		return fmt.Errorf("%w: category is required", ErrInvalidTransaction)
	}
	if tx.Account == "" {
		return fmt.Errorf("%w: account is required", ErrInvalidTransaction)
	}
	if tx.Counterparty == "" {
		return fmt.Errorf("%w: counterparty is required", ErrInvalidTransaction)
	}

	switch tx.Type {
	case TypeRevenue:
		if tx.Amount <= 0 {
			return fmt.Errorf("%w: revenue amount must be > 0 (got %d)", ErrInvalidTransaction, tx.Amount)
		}
		if tx.ReversesID != "" {
			return fmt.Errorf("%w: revenue cannot set reverses_id", ErrInvalidTransaction)
		}
	case TypeExpense:
		if tx.Amount >= 0 {
			return fmt.Errorf("%w: expense amount must be < 0 (got %d)", ErrInvalidTransaction, tx.Amount)
		}
		if tx.ReversesID != "" {
			return fmt.Errorf("%w: expense cannot set reverses_id", ErrInvalidTransaction)
		}
	case TypeReversal:
		if tx.Amount == 0 {
			return fmt.Errorf("%w: reversal amount cannot be 0", ErrInvalidTransaction)
		}
		if tx.ReversesID == "" {
			return fmt.Errorf("%w: reversal requires reverses_id", ErrInvalidTransaction)
		}
	default:
		return fmt.Errorf("%w: type must be revenue, expense, or reversal (got %q)", ErrInvalidTransaction, tx.Type)
	}

	return nil
}

// QueryFilter selects a subset of ledger transactions.
type QueryFilter struct {
	From     string // Inclusive YYYY-MM-DD
	To       string // Inclusive YYYY-MM-DD
	Type     string // revenue | expense | reversal
	Category string // Case-insensitive exact match
	Account  string // Case-insensitive exact match
	Currency string // Case-insensitive exact match
	Limit    int
	Offset   int
}

// ReverseOptions provides optional overrides when creating a reversal entry.
type ReverseOptions struct {
	ID          string
	Date        string
	OccurredAt  time.Time
	Description string
}

// Summary contains exact whole-integer ledger totals.
type Summary struct {
	TransactionCount int      `json:"transaction_count"`
	RevenueCount     int      `json:"revenue_count"`
	ExpenseCount     int      `json:"expense_count"`
	ReversalCount    int      `json:"reversal_count"`
	GrossRevenue     int64    `json:"gross_revenue"`
	GrossExpense     int64    `json:"gross_expense"`
	NetReversals     int64    `json:"net_reversals"`
	NetTotal         int64    `json:"net_total"`
	Currencies       []string `json:"currencies"`
}
