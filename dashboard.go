package main

import (
	"encoding/json"
	"log"
	"net/http"
	"time"
)

type DashboardSummary struct {
	OutstandingPrincipal  float64 `json:"outstanding_principal"`
	InterestEarnedSoFar   float64 `json:"interest_earned_so_far"`
	TotalInterestReceived float64 `json:"total_interest_received"`
	ActiveBondCount       int     `json:"active_bond_count"`
	CompletedBondCount    int     `json:"completed_bond_count"`
}

// dailyInterestRate converts a note's stored rate into a fraction of
// principal owed per day, per the agreed convention:
//   - monthly_per_hundred: the rate is a per-month, per-100 figure — a month
//     is treated as 30 days
//   - yearly_per_hundred / percentage: the rate is a per-year, per-100 figure
//     (percentage is treated as annual) — a year is treated as 365 days
func dailyInterestRate(interestType string, rate float64) float64 {
	switch interestType {
	case "monthly_per_hundred":
		return rate / 100 / 30
	case "yearly_per_hundred", "percentage":
		return rate / 100 / 365
	default:
		return 0
	}
}

// dashboard summary api — aggregate stats across all of the user's bonds.
// Interest earned is recalculated from each bond's outstanding principal and
// elapsed whole days (note_date -> today, in UTC) on every request — never
// cached, never stored — so it's always correct as of "now".
func (a *app) dashboardHandler(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r)
	if !ok {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	rows, err := a.db.QueryContext(r.Context(),
		`SELECT n.principal_amount, n.interest_rate, n.interest_type, n.note_date,
			COALESCE(SUM(l.amount) FILTER (WHERE l.log_type = 'payment' AND l.payment_type = 'principal'), 0) AS principal_paid,
			COALESCE(SUM(l.amount) FILTER (WHERE l.log_type = 'payment' AND l.payment_type = 'interest'), 0) AS interest_paid
		 FROM notes n
		 LEFT JOIN note_logs l ON l.note_id = n.id
		 WHERE n.user_id = $1 AND n.is_completed = false
		 GROUP BY n.id`,
		userID,
	)
	if err != nil {
		log.Printf("dashboard active bonds: %v", err)
		http.Error(w, "failed to load dashboard", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	today := time.Now().UTC().Truncate(24 * time.Hour)

	var summary DashboardSummary
	for rows.Next() {
		var (
			principalAmount float64
			interestRate    float64
			interestType    string
			noteDate        time.Time
			principalPaid   float64
			interestPaid    float64
		)
		if err := rows.Scan(&principalAmount, &interestRate, &interestType, &noteDate, &principalPaid, &interestPaid); err != nil {
			log.Printf("scan dashboard bond: %v", err)
			http.Error(w, "failed to load dashboard", http.StatusInternalServerError)
			return
		}

		outstanding := principalAmount - principalPaid
		if outstanding < 0 {
			outstanding = 0
		}

		daysElapsed := today.Sub(noteDate).Hours() / 24
		if daysElapsed < 0 {
			daysElapsed = 0
		}

		// Net out interest already paid on this note, so a bond that's been
		// kept current doesn't inflate the total with interest that's no
		// longer actually owed.
		interestEarned := outstanding*dailyInterestRate(interestType, interestRate)*daysElapsed - interestPaid
		if interestEarned < 0 {
			interestEarned = 0
		}

		summary.OutstandingPrincipal += outstanding
		summary.InterestEarnedSoFar += interestEarned
		summary.ActiveBondCount++
	}
	if err := rows.Err(); err != nil {
		log.Printf("dashboard active bonds rows: %v", err)
		http.Error(w, "failed to load dashboard", http.StatusInternalServerError)
		return
	}

	if err := a.db.QueryRowContext(r.Context(),
		`SELECT COUNT(*) FROM notes WHERE user_id = $1 AND is_completed = true`,
		userID,
	).Scan(&summary.CompletedBondCount); err != nil {
		log.Printf("dashboard completed count: %v", err)
		http.Error(w, "failed to load dashboard", http.StatusInternalServerError)
		return
	}

	if err := a.db.QueryRowContext(r.Context(),
		`SELECT COALESCE(SUM(l.amount), 0)
		 FROM note_logs l
		 JOIN notes n ON n.id = l.note_id
		 WHERE n.user_id = $1 AND l.log_type = 'payment' AND l.payment_type = 'interest'`,
		userID,
	).Scan(&summary.TotalInterestReceived); err != nil {
		log.Printf("dashboard interest received: %v", err)
		http.Error(w, "failed to load dashboard", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(summary)
}
