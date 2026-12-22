package main

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"time"

	"go-build-database/internal/db"
)

// SeedConfig controls deterministic accounting dataset generation.
type SeedConfig struct {
	Seed     uint64
	Count    int
	Year     int
	Currency string
}

type categoryTemplate struct {
	category       string
	account        string
	counterparties []string
	descriptions   []string
	minAmount      int64
	maxAmount      int64
}

var revenueTemplates = []categoryTemplate{
	{
		category:       "SaaS Subscription",
		account:        "Stripe UK Clearing",
		counterparties: []string{"Northbridge Retail Ltd", "Thames Logistics PLC", "Caledonia BioTech", "Severn Manufacturing", "Brighton Media Group"},
		descriptions:   []string{"Monthly platform subscription", "Pro tier seat expansion", "Annual plan instalment"},
		minAmount:      180,
		maxAmount:      1650,
	},
	{
		category:       "Advisory & Consulting",
		account:        "Barclays Business Current",
		counterparties: []string{"Albion Capital Partners", "Midlands Energy Co", "Kent Healthcare Trust", "Yorkshire Foods Ltd"},
		descriptions:   []string{"Data architecture workshop", "Financial analytics advisory", "Quarterly review retainer"},
		minAmount:      850,
		maxAmount:      3800,
	},
	{
		category:       "Implementation Services",
		account:        "Barclays Business Current",
		counterparties: []string{"Thames Logistics PLC", "Hampshire Marine Ltd", "Bristol Aero Systems"},
		descriptions:   []string{"Ledger onboarding sprint", "BI pipeline integration", "Custom connector setup"},
		minAmount:      1100,
		maxAmount:      3400,
	},
	{
		category:       "Support Retainer",
		account:        "Stripe UK Clearing",
		counterparties: []string{"Northbridge Retail Ltd", "Caledonia BioTech", "Brighton Media Group", "Sussex Legal LLP"},
		descriptions:   []string{"Managed SLA support", "Priority engineering retainer"},
		minAmount:      350,
		maxAmount:      1250,
	},
}

var expenseTemplates = []categoryTemplate{
	{
		category:       "Cloud Hosting",
		account:        "Corporate Amex UK",
		counterparties: []string{"AWS EMEA SARL", "Cloudflare UK", "Google Cloud UK"},
		descriptions:   []string{"Production compute & storage", "CDN and DNS usage", "Backup snapshot storage"},
		minAmount:      180,
		maxAmount:      1200,
	},
	{
		category:       "Payroll & Contractors",
		account:        "Barclays Business Current",
		counterparties: []string{"UK Payroll Clearing", "Alder Data Contractors", "Pennine Engineering Ltd"},
		descriptions:   []string{"Monthly engineering contractor", "Payroll disbursement", "QA & DevOps contract invoice"},
		minAmount:      1150,
		maxAmount:      3600,
	},
	{
		category:       "Software & Tools",
		account:        "Corporate Amex UK",
		counterparties: []string{"GitHub UK", "Linear Orbit", "Notion Labs", "Xero UK Ltd"},
		descriptions:   []string{"Team seat licence", "Accounting software subscription", "CI/CD minutes overage"},
		minAmount:      35,
		maxAmount:      420,
	},
	{
		category:       "Marketing & Ads",
		account:        "Corporate Amex UK",
		counterparties: []string{"LinkedIn Ireland", "Google Ads UK", "London Tech Events"},
		descriptions:   []string{"Sponsored search campaign", "B2B lead generation spend", "Industry meetup sponsorship"},
		minAmount:      120,
		maxAmount:      880,
	},
	{
		category:       "Office & Co-Working",
		account:        "Barclays Business Current",
		counterparties: []string{"Shoreditch Workspace Ltd", "BT Business UK"},
		descriptions:   []string{"Monthly studio desk pass", "Fibre broadband & utilities"},
		minAmount:      320,
		maxAmount:      1100,
	},
	{
		category:       "Professional Fees",
		account:        "Barclays Business Current",
		counterparties: []string{"Harrow Chartered Accountants", "Bishopsgate Legal LLP"},
		descriptions:   []string{"Monthly bookkeeping & VAT filing", "Commercial contract review"},
		minAmount:      250,
		maxAmount:      950,
	},
}

// Generate produces a deterministic slice of whole-integer GBP accounting
// transactions (revenue, expense, and compensating reversals) across cfg.Year.
func Generate(cfg SeedConfig) []db.Transaction {
	if cfg.Count <= 0 {
		return nil
	}
	if cfg.Year == 0 {
		cfg.Year = 2026
	}
	if cfg.Currency == "" {
		cfg.Currency = "GBP"
	}

	rng := rand.New(rand.NewPCG(cfg.Seed, cfg.Seed^0x9e3779b97f4a7c15))

	// Reserve ~3% of slots for deterministic reversals when count is large enough.
	reversalCount := 0
	if cfg.Count >= 20 {
		reversalCount = cfg.Count * 3 / 100
		if reversalCount == 0 {
			reversalCount = 1
		}
	}
	baseCount := cfg.Count - reversalCount

	yearStart := time.Date(cfg.Year, 1, 1, 0, 0, 0, 0, time.UTC)
	yearEnd := time.Date(cfg.Year, 12, 31, 23, 59, 0, 0, time.UTC)
	daysInYear := int(yearEnd.Sub(yearStart).Hours()/24) + 1

	base := make([]db.Transaction, 0, baseCount)
	for i := 0; i < baseCount; i++ {
		dayOffset := rng.IntN(daysInYear)
		hour := 8 + rng.IntN(11) // 08:00 - 18:59 UTC
		minute := rng.IntN(60)
		occurred := yearStart.AddDate(0, 0, dayOffset).Add(time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute)
		month := int(occurred.Month())

		// Roughly 52% revenue, 48% expense with modest seasonal growth toward Q4.
		isRevenue := rng.IntN(100) < 52
		var tmpl categoryTemplate
		var txType string
		if isRevenue {
			tmpl = revenueTemplates[rng.IntN(len(revenueTemplates))]
			txType = db.TypeRevenue
		} else {
			tmpl = expenseTemplates[rng.IntN(len(expenseTemplates))]
			txType = db.TypeExpense
		}

		span := tmpl.maxAmount - tmpl.minAmount
		amount := tmpl.minAmount + rng.Int64N(span+1)
		if isRevenue {
			// Gentle 0% -> +18% seasonal lift across the year.
			seasonalFactor := 100 + (month-1)*18/11
			amount = (amount * int64(seasonalFactor)) / 100
		}
		if amount < 1 {
			amount = 1
		}
		if !isRevenue {
			amount = -amount
		}

		counterparty := tmpl.counterparties[rng.IntN(len(tmpl.counterparties))]
		description := tmpl.descriptions[rng.IntN(len(tmpl.descriptions))]

		base = append(base, db.Transaction{
			ID:           fmt.Sprintf("tx-%04d-%04d", cfg.Year, i+1),
			Date:         occurred.Format("2006-01-02"),
			OccurredAt:   occurred,
			Type:         txType,
			Category:     tmpl.category,
			Account:      tmpl.account,
			Counterparty: counterparty,
			Description:  description,
			Currency:     cfg.Currency,
			Amount:       amount,
		})
	}

	// Sort base entries chronologically before assigning sequential IDs and picking reversals.
	sort.Slice(base, func(i, j int) bool {
		if base[i].Date != base[j].Date {
			return base[i].Date < base[j].Date
		}
		if !base[i].OccurredAt.Equal(base[j].OccurredAt) {
			return base[i].OccurredAt.Before(base[j].OccurredAt)
		}
		return base[i].ID < base[j].ID
	})
	for i := range base {
		base[i].ID = fmt.Sprintf("tx-%04d-%04d", cfg.Year, i+1)
	}

	// Pick distinct base entries deterministically for reversals.
	reversals := make([]db.Transaction, 0, reversalCount)
	if reversalCount > 0 && len(base) > 0 {
		perm := rng.Perm(len(base))
		for k := 0; k < reversalCount; k++ {
			orig := base[perm[k]]
			delayDays := 1 + rng.IntN(10)
			revTime := orig.OccurredAt.AddDate(0, 0, delayDays)
			if revTime.After(yearEnd) {
				revTime = yearEnd
			}

			reason := "Credit note / customer refund"
			if orig.Type == db.TypeExpense {
				reason = "Vendor billing correction / refund"
			}

			reversals = append(reversals, db.Transaction{
				ID:           "rev-" + orig.ID,
				Date:         revTime.Format("2006-01-02"),
				OccurredAt:   revTime,
				Type:         db.TypeReversal,
				Category:     orig.Category,
				Account:      orig.Account,
				Counterparty: orig.Counterparty,
				Description:  fmt.Sprintf("%s (%s)", reason, orig.ID),
				Currency:     orig.Currency,
				Amount:       -orig.Amount,
				ReversesID:   orig.ID,
			})
		}
	}

	// Return base transactions before reversals so AppendBatch resolves ReversesID in order.
	all := make([]db.Transaction, 0, len(base)+len(reversals))
	all = append(all, base...)
	all = append(all, reversals...)
	return all
}
