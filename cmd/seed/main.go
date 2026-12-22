package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"go-build-database/internal/db"
)

func main() {
	var (
		dataDir  = flag.String("data-dir", "./data", "directory for WAL and snapshot files")
		seedVal  = flag.Uint64("seed", 42, "deterministic PRNG seed")
		count    = flag.Int("count", 600, "total number of accounting transactions to generate")
		year     = flag.Int("year", 2026, "fiscal calendar year for generated dates")
		currency = flag.String("currency", "GBP", "3-letter ISO-4217 currency code")
		reset    = flag.Bool("reset", false, "remove existing ledger.wal and ledger.snapshot before seeding")
	)
	flag.Parse()

	if *reset {
		for _, name := range []string{"ledger.wal", "ledger.snapshot"} {
			p := filepath.Join(*dataDir, name)
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				log.Fatalf("failed to remove %s: %v", p, err)
			}
		}
	}

	eng, err := db.Open(*dataDir)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer func() {
		if err := eng.Close(); err != nil {
			log.Printf("close db warning: %v", err)
		}
	}()

	txs := Generate(SeedConfig{
		Seed:     *seedVal,
		Count:    *count,
		Year:     *year,
		Currency: *currency,
	})

	if err := eng.AppendBatch(txs); err != nil {
		log.Fatalf("seed append batch: %v (hint: pass -reset to re-seed an existing directory)", err)
	}

	sum := eng.Summary()
	fmt.Printf("Seeded %s (seed=%d, year=%d, currency=%s)\n", *dataDir, *seedVal, *year, *currency)
	fmt.Printf("  Transactions : %d (revenue=%d, expense=%d, reversal=%d)\n",
		sum.TransactionCount, sum.RevenueCount, sum.ExpenseCount, sum.ReversalCount)
	fmt.Printf("  Gross Revenue: %s %d\n", *currency, sum.GrossRevenue)
	fmt.Printf("  Gross Expense: %s %d\n", *currency, sum.GrossExpense)
	fmt.Printf("  Net Reversals: %s %d\n", *currency, sum.NetReversals)
	fmt.Printf("  Net Total    : %s %d\n", *currency, sum.NetTotal)
}
