# `go-build-database`

A custom append-only accounting ledger database written from scratch in Go (zero external dependencies), featuring a CRC32-verified Write-Ahead Log (WAL) with crash recovery, atomic snapshot compaction, deterministic `GBP` financial seeding, and a flat JSON/CSV HTTP reporting API designed for Power Query (Power BI / Excel).

<!-- Record assets/demo.gif using assets/CAPTURE_NOTES.md, then uncomment below:
![Demo walkthrough](assets/demo.gif)
-->

---

## Architecture

```text
                       POST /v1/transactions (single or batch)
                       POST /v1/transactions/{id}/reverse
                                        │
                                        ▼
                            ┌───────────────────────┐
                            │   internal/db.Engine  │  Validation, sign normalization,
                            │   (in-memory index)   │  append-only + reversal checks
                            └──────────┬────────────┘
                                       │
                                       ▼
                           ┌────────────────────────┐
                           │ internal/storage.Store │  CRC32 WAL + fsync durability,
                           │  ledger.wal + snapshot │  torn-tail truncation on reopen,
                           └───────────┬────────────┘  atomic rename compaction
                                       │
                                       ▼
                        GET /v1/transactions     (flat JSON)
                        GET /v1/transactions.csv (flat CSV)
                                       │
                                       ▼
                     Power Query (Power BI Desktop / Excel)
```

### WAL Binary Frame Format (`internal/storage/wal.go`)

Every record appended to `ledger.wal` (and compacted into `ledger.snapshot`) uses little-endian length-prefixed framing with an IEEE CRC32 checksum:

```text
+------------------+------------------+--------+---------------+-----------+-------------+
| payloadLen (4B)  | CRC32-IEEE (4B)  | Op (1B)| keyLen (4B)   | Key bytes | Value bytes |
+------------------+------------------+--------+---------------+-----------+-------------+
|<--------- 8-byte header ----------->|<-------------- CRC-covered payload ------------->|
```

- **Durability:** Writes call `f.Sync()` (`fsync` / `FlushFileBuffers`) before acknowledging commits.
- **Crash recovery:** On reopen, `OpenWAL` replays all valid frames sequentially. If a crash leaves a partial/torn frame at the tail, the WAL automatically truncates back to the last valid frame offset, syncs the truncation, and allows subsequent appends to continue cleanly. Checksum mismatches return `ErrCorruptFrame` by default (with an explicit opt-in `TruncateCorruptTail` repair option).
- **Atomic compaction:** `Engine.Compact()` writes live records to `ledger.snapshot.tmp`, syncs and closes it, swaps it into `ledger.snapshot` via `os.Rename`, and then resets `ledger.wal`.

---

## Ledger Semantics & Sign Normalization

- **Append-only by design:** No `PUT` or `DELETE` endpoints are exposed. Corrections are recorded as compensating **reversal** entries (`POST /v1/transactions/{id}/reverse`) referencing `reverses_id`, preventing silent history rewrites and rejecting double reversals.
- **Whole-number integer storage:** All monetary amounts are stored as signed whole `int64` integers (`amount`, in whole `GBP`)—avoiding IEEE-754 binary floating-point rounding errors.
- **Sign normalization:**
  - `revenue`: `amount > 0` (e.g. `1250` = `£1,250`)
  - `expense`: `amount < 0` (e.g. `-325` = `-£325`)
  - `reversal`: `amount == -original.amount` (e.g. `+325` to reverse `-325`)
- **Result:** `SUM(amount)` yields exact net P&L directly without conditional sign-flipping formulas.

---

## Quickstart

All commands run from inside `go-build-database/`:

### 1. Run Tests (Including WAL Crash-Recovery Suite)

```bash
go test -v ./internal/storage/...
go test ./...
```

### 2. Seed Deterministic `GBP` Transactions

```bash
go run ./cmd/seed -data-dir ./data -seed 42 -count 600 -year 2026 -currency GBP -reset
```

Deterministic output for `-seed 42 -count 600 -year 2026 -currency GBP`:

```text
Seeded ./data (seed=42, year=2026, currency=GBP)
  Transactions : 600 (revenue=290, expense=292, reversal=18)
  Gross Revenue: GBP 509342
  Gross Expense: GBP -253066
  Net Reversals: GBP -9782
  Net Total    : GBP 246494
```

### 3. Start the HTTP Server

```bash
go run ./cmd/server -addr :8080 -data-dir ./data
```

### 4. Query Endpoints

```bash
# Health & recovery stats
curl http://localhost:8080/health

# Exact integer & formatted ledger totals
curl http://localhost:8080/v1/summary

# Primary Power BI / Power Query path (flat JSON array)
curl "http://localhost:8080/v1/transactions?limit=3"

# Optional CSV export (identical columns & filters)
curl "http://localhost:8080/v1/transactions.csv?from=2026-01-01&to=2026-01-31"
```

#### Appending & Reversing via HTTP

```bash
# Append a single GBP revenue transaction (or pass a JSON array for a batch)
curl -X POST http://localhost:8080/v1/transactions \
  -H "Content-Type: application/json" \
  -d '{
    "id": "tx-manual-001",
    "date": "2026-12-20",
    "type": "revenue",
    "category": "Advisory & Consulting",
    "account": "Barclays Business Current",
    "counterparty": "Albion Capital Partners",
    "description": "Year-end advisory review",
    "currency": "GBP",
    "amount": 1500
  }'

# Reverse an existing transaction instead of deleting/editing it
curl -X POST http://localhost:8080/v1/transactions/tx-manual-001/reverse \
  -H "Content-Type: application/json" \
  -d '{"date": "2026-12-21", "description": "Invoice reissued under new PO"}'
```

Supported query parameters for `GET /v1/transactions` and `GET /v1/transactions.csv`:
`from` (`YYYY-MM-DD`), `to` (`YYYY-MM-DD`), `type` (`revenue|expense|reversal`), `category`, `account`, `currency`, `limit`, `offset`.

---

## Power Query (Power BI / Excel)

With the HTTP server running (`go run ./cmd/server -addr :8080 -data-dir ./data`), connect Power BI Desktop in under a minute:

1. On the **Home** ribbon, open the **Get data** dropdown → **Blank query** *(or **Get data** → **More…** → search `Blank Query` → **Connect**)*.
2. In the **Power Query Editor**, click **Advanced Editor** on the **Home** (or **View**) tab.
3. Replace the default code with the contents of [powerbi/transactions.pq](powerbi/transactions.pq) (flat JSON) or [powerbi/transactions_csv.pq](powerbi/transactions_csv.pq) (CSV), then click **Done**.
4. If prompted for credentials, choose **Edit Credentials** → **Anonymous** → **Connect**.
5. Rename `Query1` to `Transactions` and click **Close & Apply**.

- Full Windows, Ubuntu/WSL2 networking, parameterized `BaseUrl`, and starter DAX measures: [powerbi/SETUP.md](powerbi/SETUP.md).
- Manual GIF recording storyboard: [assets/CAPTURE_NOTES.md](assets/CAPTURE_NOTES.md).

---

## Repository Layout

```text
go-build-database/
├── go.mod                    # Standard-library-only Go module
├── cmd/
│   ├── seed/                 # Deterministic GBP accounting transaction generator
│   └── server/               # HTTP server, flat JSON/CSV DTOs, append & reversal handlers
├── internal/
│   ├── storage/              # WAL framing, fsync append, crash recovery, atomic snapshots
│   └── db/                   # Append-only ledger engine, validation, query & summary helpers
├── os_level/                 # Standalone OS durability probes (fsync, CRC32, atomic rename)
├── powerbi/                  # Parameterized .pq scripts + Windows/WSL setup notes
├── assets/                   # Demo GIF capture notes & manual demo.gif location
└── README.md
```

---

## Honest Scope & Caveats

- **Local-first, single-node engine:** This project is built to demonstrate storage-engine fundamentals (WAL framing, CRC32 verification, torn-tail crash recovery, atomic snapshot compaction) and clean BI reporting integration—not to replace PostgreSQL or SQLite in production.
- **No built-in authentication or TLS:** Bind locally (`127.0.0.1:8080` or local WSL/LAN) during development. Do not expose the raw HTTP server to the public internet without a reverse proxy providing TLS and authentication.
- **Power BI refresh scope:** Power BI Desktop and Excel refresh cleanly against `http://localhost:8080` (including from WSL2). Scheduled cloud refresh in Power BI Service requires an On-Premises Data Gateway or a hosted HTTPS endpoint.
- **In-memory read index:** All active ledger transactions are held in memory after WAL/snapshot recovery, which is fast and simple for small-to-medium SME ledgers (hundreds to hundreds of thousands of rows) but is not paged to disk via a B-tree.
