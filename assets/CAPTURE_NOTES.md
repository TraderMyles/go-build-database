# Demo GIF Capture Notes (`assets/demo.gif`)

Use this 35–45 second storyboard when recording `assets/demo.gif` manually (e.g., with ScreenToGif on Windows or `peek` / `vhs` on Ubuntu) so the README walkthrough shows real behavior end-to-end.

## Recommended Recording Steps

1. **Terminal — Run the WAL crash-recovery & full test suite (~8s):**
   ```bash
   go test -v ./internal/storage/...
   go test ./...
   ```
2. **Terminal — Seed deterministic GBP ledger (~6s):**
   ```bash
   go run ./cmd/seed -data-dir ./data -seed 42 -count 600 -year 2026 -currency GBP -reset
   ```
   Pause 2 seconds on the printed totals (`Transactions`, `Gross Revenue`, `Gross Expense`, `Net Total`).
3. **Terminal — Start server & query flat JSON + CSV (~10s):**
   ```bash
   go run ./cmd/server -addr :8080 -data-dir ./data
   ```
   In a second pane:
   ```bash
   curl -s http://localhost:8080/v1/summary
   curl -s "http://localhost:8080/v1/transactions?limit=2"
   curl -s "http://localhost:8080/v1/transactions.csv?limit=3"
   ```
4. **Power BI Desktop / Excel (~12s):**
   - Show the `Transactions` table loaded via `powerbi/transactions.pq` (`BaseUrl = http://localhost:8080`).
   - Click **Refresh** and show KPI cards matching `GET /v1/summary` exactly.

## Export Tips
- Target width: `1000px–1200px`, `12–15 fps`, under `5 MB` so GitHub renders `assets/demo.gif` smoothly inline in `README.md`.
