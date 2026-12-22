# Power BI & Excel Setup Guide (`powerbi/`)

This guide connects Power BI Desktop or Excel (Power Query) to the local `go-build-database` HTTP server using the flat JSON endpoint (`GET /v1/transactions`) or optional CSV endpoint (`GET /v1/transactions.csv`).

## 1. Start the Local Database Server

From inside `go-build-database/`:

```bash
# Seed 600 deterministic GBP transactions into ./data
go run ./cmd/seed -data-dir ./data -seed 42 -count 600 -year 2026 -currency GBP -reset

# Start the HTTP server on port 8080
go run ./cmd/server -addr :8080 -data-dir ./data
```

Verify it responds before opening Power BI:

```bash
curl http://localhost:8080/health
curl "http://localhost:8080/v1/transactions?limit=3"
```

## 2. Import into Power BI Desktop (or Excel)

1. Open **Power BI Desktop** → **Home** → **Get Data** → **Blank Query**.
2. Open **Advanced Editor** and paste the contents of [transactions.pq](transactions.pq) (or [transactions_csv.pq](transactions_csv.pq) for CSV).
3. *(Recommended)* Convert `BaseUrl` into a Power Query Parameter:
   - **Home** → **Manage Parameters** → **New Parameter**
   - Name: `BaseUrl`, Type: `Text`, Current Value: `http://localhost:8080`
   - Remove the inline `BaseUrl = "http://localhost:8080",` line inside the query so it references your parameter.
4. When Power BI prompts for credentials for `http://localhost:8080`, select **Anonymous** and click **Connect**.
5. Rename the query to `Transactions` and click **Close & Apply**.

## 3. Windows vs. Ubuntu / WSL2 Networking Notes

| Setup | Recommended `-addr` | Power Query `BaseUrl` | Notes |
|---|---|---|---|
| **Windows native** | `-addr 127.0.0.1:8080` or `:8080` | `http://localhost:8080` | Works out of the box on the same Windows machine. |
| **Ubuntu inside WSL2** | `-addr :8080` (binds `0.0.0.0:8080`) | `http://localhost:8080` (or `http://<WSL-IP>:8080`) | WSL2 forwards `localhost:8080` to Windows by default (`localhostForwarding=true`). If forwarding is disabled, run `hostname -I` in Ubuntu and use `http://<ip>:8080`. |
| **Separate Ubuntu VM / LAN host** | `-addr :8080` | `http://<ubuntu-lan-ip>:8080` | Ensure Ubuntu firewall (`ufw allow 8080/tcp`) permits your Windows workstation. Local LAN only—no TLS or auth is built in. |

## 4. Sign Normalization & Starter DAX Measures

Because storage uses **signed whole-number `int64` GBP amounts** (`+` for revenue, `-` for expenses, negated original for reversals), net P&L is a direct sum with no `IF`/`SWITCH` sign flipping and zero floating-point drift:

```dax
Gross Revenue (GBP) =
CALCULATE(
    SUM(Transactions[amount]),
    Transactions[type] = "revenue"
)

Gross Expenses (GBP) =
CALCULATE(
    SUM(Transactions[amount]),
    Transactions[type] = "expense"
)

Net Reversals (GBP) =
CALCULATE(
    SUM(Transactions[amount]),
    Transactions[type] = "reversal"
)

Net Profit (GBP) =
SUM(Transactions[amount])
```

You can cross-check `Net Profit (GBP)` in Power BI directly against `GET /v1/summary` (`net_total`) to confirm an exact integer match.

## 5. Local-Only vs. Hosted Caveats

- This server is designed for **local development and Power BI Desktop refresh**.
- **Power BI Service (cloud scheduled refresh)** cannot reach `http://localhost:8080` directly without an On-Premises Data Gateway or deploying the server behind a proper HTTPS reverse proxy with authentication.
