package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go-build-database/internal/db"
)

func TestServer_FlatJSON_CSV_BatchPost_AndReversal(t *testing.T) {
	dir := t.TempDir()
	eng, err := db.Open(dir)
	if err != nil {
		t.Fatalf("Open db failed: %v", err)
	}
	defer eng.Close()

	srv := NewServer(eng)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Batch POST two whole-GBP transactions (positive revenue, negative expense).
	batchBody := `[
		{
			"id": "tx-001",
			"date": "2026-02-01",
			"occurred_at": "2026-02-01T09:15:00Z",
			"type": "revenue",
			"category": "SaaS Subscription",
			"account": "Stripe UK Clearing",
			"counterparty": "Northbridge Retail Ltd",
			"description": "February subscription",
			"currency": "GBP",
			"amount": 1250
		},
		{
			"id": "tx-002",
			"date": "2026-02-03",
			"occurred_at": "2026-02-03T11:30:00Z",
			"type": "expense",
			"category": "Cloud Hosting",
			"account": "Corporate Amex UK",
			"counterparty": "AWS EMEA SARL",
			"description": "Compute bill",
			"currency": "GBP",
			"amount": -325
		}
	]`

	resp, err := http.Post(ts.URL+"/v1/transactions", "application/json", strings.NewReader(batchBody))
	if err != nil {
		t.Fatalf("POST /v1/transactions failed: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Duplicate POST must return 409 Conflict.
	dupResp, err := http.Post(ts.URL+"/v1/transactions", "application/json", strings.NewReader(batchBody))
	if err != nil {
		t.Fatalf("duplicate POST failed: %v", err)
	}
	if dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for duplicate, got %d", dupResp.StatusCode)
	}
	dupResp.Body.Close()

	// PUT/DELETE must not be exposed (ledger append-only).
	reqDel, _ := http.NewRequest(http.MethodDelete, ts.URL+"/v1/transactions", nil)
	delResp, err := http.DefaultClient.Do(reqDel)
	if err != nil {
		t.Fatalf("DELETE request failed: %v", err)
	}
	if delResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 Method Not Allowed for DELETE, got %d", delResp.StatusCode)
	}
	delResp.Body.Close()

	// 2. Reverse tx-002 via POST /v1/transactions/tx-002/reverse.
	revResp, err := http.Post(
		ts.URL+"/v1/transactions/tx-002/reverse",
		"application/json",
		strings.NewReader(`{"date":"2026-02-05","description":"Refunded duplicate compute bill"}`),
	)
	if err != nil {
		t.Fatalf("POST reverse failed: %v", err)
	}
	if revResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created for reversal, got %d", revResp.StatusCode)
	}
	var revDTO TransactionDTO
	if err := json.NewDecoder(revResp.Body).Decode(&revDTO); err != nil {
		t.Fatalf("decode reversal DTO failed: %v", err)
	}
	revResp.Body.Close()
	if revDTO.ReversesID != "tx-002" || revDTO.Amount != 325 {
		t.Fatalf("unexpected reversal response: %+v", revDTO)
	}

	// 3. Verify flat JSON array on GET /v1/transactions.
	getResp, err := http.Get(ts.URL + "/v1/transactions")
	if err != nil {
		t.Fatalf("GET /v1/transactions failed: %v", err)
	}
	var rows []TransactionDTO
	if err := json.NewDecoder(getResp.Body).Decode(&rows); err != nil {
		t.Fatalf("decode flat JSON array failed: %v", err)
	}
	getResp.Body.Close()

	if len(rows) != 3 {
		t.Fatalf("expected 3 rows in JSON, got %d", len(rows))
	}
	if rows[0].Amount != 1250 || rows[1].Amount != -325 || rows[2].Amount != 325 {
		t.Fatalf("unexpected integer amounts: %d, %d, %d", rows[0].Amount, rows[1].Amount, rows[2].Amount)
	}

	// 4. Verify CSV parity on GET /v1/transactions.csv.
	csvResp, err := http.Get(ts.URL + "/v1/transactions.csv")
	if err != nil {
		t.Fatalf("GET /v1/transactions.csv failed: %v", err)
	}
	var csvBuf bytes.Buffer
	_, _ = csvBuf.ReadFrom(csvResp.Body)
	csvResp.Body.Close()

	records, err := csv.NewReader(&csvBuf).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV failed: %v", err)
	}
	// Header + 3 rows = 4 lines.
	if len(records) != 4 {
		t.Fatalf("expected 4 CSV lines (header + 3 rows), got %d", len(records))
	}
	if records[1][0] != "tx-001" || records[1][9] != "1250" {
		t.Fatalf("unexpected first CSV row: %v", records[1])
	}
	if records[2][0] != "tx-002" || records[2][9] != "-325" {
		t.Fatalf("unexpected second CSV row: %v", records[2])
	}

	// 5. Verify filtering by type=expense.
	expResp, err := http.Get(ts.URL + "/v1/transactions?type=expense")
	if err != nil {
		t.Fatalf("GET filtered failed: %v", err)
	}
	var expRows []TransactionDTO
	if err := json.NewDecoder(expResp.Body).Decode(&expRows); err != nil {
		t.Fatalf("decode filtered rows failed: %v", err)
	}
	expResp.Body.Close()
	if len(expRows) != 1 || expRows[0].ID != "tx-002" {
		t.Fatalf("expected only tx-002 for type=expense, got %+v", expRows)
	}
}
