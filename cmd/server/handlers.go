package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go-build-database/internal/db"
)

const maxRequestBodyBytes = 10 << 20 // 10 MiB

// TransactionDTO is the flat reporting representation consumed by Power Query
// (Power BI / Excel) and API clients.
type TransactionDTO struct {
	ID           string `json:"id"`
	Date         string `json:"date"`
	OccurredAt   string `json:"occurred_at"`
	Type         string `json:"type"`
	Category     string `json:"category"`
	Account      string `json:"account"`
	Counterparty string `json:"counterparty"`
	Description  string `json:"description"`
	Currency     string `json:"currency"`
	Amount       int64  `json:"amount"`
	ReversesID   string `json:"reverses_id"`
}

func toDTO(tx db.Transaction) TransactionDTO {
	return TransactionDTO{
		ID:           tx.ID,
		Date:         tx.Date,
		OccurredAt:   tx.OccurredAt.UTC().Format(time.RFC3339),
		Type:         tx.Type,
		Category:     tx.Category,
		Account:      tx.Account,
		Counterparty: tx.Counterparty,
		Description:  tx.Description,
		Currency:     tx.Currency,
		Amount:       tx.Amount,
		ReversesID:   tx.ReversesID,
	}
}

type Server struct {
	engine *db.Engine
	mux    *http.ServeMux
}

func NewServer(engine *db.Engine) *Server {
	s := &Server{
		engine: engine,
		mux:    http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /health", s.handleHealth)
	s.mux.HandleFunc("GET /v1/summary", s.handleSummary)
	s.mux.HandleFunc("GET /v1/transactions", s.handleListTransactionsJSON)
	s.mux.HandleFunc("GET /v1/transactions.csv", s.handleListTransactionsCSV)
	s.mux.HandleFunc("POST /v1/transactions", s.handleAppendTransactions)
	s.mux.HandleFunc("POST /v1/transactions/{id}/reverse", s.handleReverseTransaction)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	sum := s.engine.Summary()
	rec := s.engine.RecoveryStats()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":            "ok",
		"transaction_count": sum.TransactionCount,
		"net_total":         sum.NetTotal,
		"currencies":        sum.Currencies,
		"recovery": map[string]any{
			"snapshot_records":      rec.SnapshotRecords,
			"wal_records_recovered": rec.WALStats.RecordsRecovered,
			"wal_truncated_bytes":   rec.WALStats.TruncatedBytes,
		},
	})
}

func (s *Server) handleSummary(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.engine.Summary())
}

func (s *Server) handleListTransactionsJSON(w http.ResponseWriter, r *http.Request) {
	filter, err := parseQueryFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	txs := s.engine.Query(filter)
	dtos := make([]TransactionDTO, 0, len(txs))
	for _, tx := range txs {
		dtos = append(dtos, toDTO(tx))
	}
	writeJSON(w, http.StatusOK, dtos)
}

func (s *Server) handleListTransactionsCSV(w http.ResponseWriter, r *http.Request) {
	filter, err := parseQueryFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	txs := s.engine.Query(filter)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `inline; filename="transactions.csv"`)
	w.WriteHeader(http.StatusOK)

	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"id",
		"date",
		"occurred_at",
		"type",
		"category",
		"account",
		"counterparty",
		"description",
		"currency",
		"amount",
		"reverses_id",
	})
	for _, tx := range txs {
		_ = cw.Write([]string{
			tx.ID,
			tx.Date,
			tx.OccurredAt.UTC().Format(time.RFC3339),
			tx.Type,
			tx.Category,
			tx.Account,
			tx.Counterparty,
			tx.Description,
			tx.Currency,
			strconv.FormatInt(tx.Amount, 10),
			tx.ReversesID,
		})
	}
	cw.Flush()
}

func (s *Server) handleAppendTransactions(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	if len(body) > maxRequestBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds 10 MiB limit")
		return
	}

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		writeError(w, http.StatusBadRequest, "request body must be a JSON object or array")
		return
	}

	var txs []db.Transaction
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &txs); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON array: %v", err))
			return
		}
		if len(txs) == 0 {
			writeError(w, http.StatusBadRequest, "transaction batch cannot be empty")
			return
		}
	} else {
		var single db.Transaction
		if err := json.Unmarshal(trimmed, &single); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON object: %v", err))
			return
		}
		txs = []db.Transaction{single}
	}

	if err := s.engine.AppendBatch(txs); err != nil {
		writeEngineError(w, err)
		return
	}

	created := make([]TransactionDTO, 0, len(txs))
	for _, tx := range txs {
		if stored, ok := s.engine.Get(strings.TrimSpace(tx.ID)); ok {
			created = append(created, toDTO(stored))
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"inserted":     len(created),
		"transactions": created,
	})
}

type reverseRequestBody struct {
	ID          string `json:"id"`
	Date        string `json:"date"`
	OccurredAt  string `json:"occurred_at"`
	Description string `json:"description"`
}

func (s *Server) handleReverseTransaction(w http.ResponseWriter, r *http.Request) {
	origID := r.PathValue("id")
	if strings.TrimSpace(origID) == "" {
		writeError(w, http.StatusBadRequest, "transaction id is required")
		return
	}

	var req reverseRequestBody
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON body: %v", err))
			return
		}
	}

	var occurredAt time.Time
	if strings.TrimSpace(req.OccurredAt) != "" {
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(req.OccurredAt))
		if err != nil {
			writeError(w, http.StatusBadRequest, "occurred_at must be RFC3339")
			return
		}
		occurredAt = parsed
	}

	rev, err := s.engine.Reverse(origID, db.ReverseOptions{
		ID:          req.ID,
		Date:        req.Date,
		OccurredAt:  occurredAt,
		Description: req.Description,
	})
	if err != nil {
		writeEngineError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, toDTO(rev))
}

func parseQueryFilter(r *http.Request) (db.QueryFilter, error) {
	q := r.URL.Query()
	f := db.QueryFilter{
		From:     strings.TrimSpace(q.Get("from")),
		To:       strings.TrimSpace(q.Get("to")),
		Type:     strings.TrimSpace(q.Get("type")),
		Category: strings.TrimSpace(q.Get("category")),
		Account:  strings.TrimSpace(q.Get("account")),
		Currency: strings.TrimSpace(q.Get("currency")),
	}
	if f.From != "" {
		if _, err := time.Parse("2006-01-02", f.From); err != nil {
			return db.QueryFilter{}, errors.New("query parameter 'from' must be YYYY-MM-DD")
		}
	}
	if f.To != "" {
		if _, err := time.Parse("2006-01-02", f.To); err != nil {
			return db.QueryFilter{}, errors.New("query parameter 'to' must be YYYY-MM-DD")
		}
	}
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n < 0 {
			return db.QueryFilter{}, errors.New("query parameter 'limit' must be a non-negative integer")
		}
		f.Limit = n
	}
	if rawOffset := strings.TrimSpace(q.Get("offset")); rawOffset != "" {
		n, err := strconv.Atoi(rawOffset)
		if err != nil || n < 0 {
			return db.QueryFilter{}, errors.New("query parameter 'offset' must be a non-negative integer")
		}
		f.Offset = n
	}
	return f, nil
}

func writeEngineError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrInvalidTransaction):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, db.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, db.ErrDuplicateID),
		errors.Is(err, db.ErrAlreadyReversed),
		errors.Is(err, db.ErrCannotReverse):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
