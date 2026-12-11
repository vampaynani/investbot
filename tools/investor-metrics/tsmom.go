package main

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"sort"
	"strings"
	"time"
)

// TSMOM implements a fixed time-series-momentum rule on one asset:
//
//	R(t)  = (Close(t-2) / Close(t-12) - 1) × 100        (month t-1 is skipped)
//	ΔR(t) = R(t) - R(t-1)
//	signal(t) = LONG for month t+1 if ΔR(t) > 5.5, otherwise OUT (cash)
//
// All arithmetic is exact (math/big rationals); values are rounded only when
// rendered, to 2 decimals, half away from zero. The comparison with the
// threshold uses the exact value, never the rounded one. There are no short
// positions, costs, commissions, or taxes.

const (
	tsmomThreshold = "5.5"
	tsmomBasis     = "monthly close = last observation of each calendar month; R(t) = (C[t-2]/C[t-12]-1)×100; ΔR(t) = R(t)-R(t-1); LONG for month t+1 if ΔR(t) > 5.5 else OUT (0% return, no shorts); rule result and buy-and-hold are compounded over the same months that have a next-month close; exact rational arithmetic, rounded half away from zero to 2 decimals for display only; no costs, commissions, or taxes"
)

// Observation is one raw (date, close) row.
type Observation struct {
	Date  time.Time
	Close *big.Rat
}

// TSMOMReport is the deterministic outcome of one computation.
type TSMOMReport struct {
	Status        string       `json:"status"` // "ok" or "unavailable"
	Reasons       []string     `json:"reasons,omitempty"`
	Basis         string       `json:"basis,omitempty"`
	Observations  int          `json:"observations,omitempty"`
	FirstDate     string       `json:"first_date,omitempty"`
	LastDate      string       `json:"last_date,omitempty"`
	MonthsUsed    int          `json:"complete_months_used,omitempty"`
	ExcludedMonth string       `json:"excluded_incomplete_month,omitempty"`
	Rows          []TSMOMRow   `json:"rows,omitempty"`
	Rule          *TSMOMTotals `json:"rule,omitempty"`
	BuyAndHold    *TSMOMTotals `json:"buy_and_hold,omitempty"`
	Current       *TSMOMNow    `json:"current_signal,omitempty"`
	Notes         []string     `json:"missing_data_or_assumptions"`
}

type TSMOMRow struct {
	DecisionMonth string `json:"decision_month"` // YYYY-MM
	CloseDate     string `json:"close_date"`
	Close         string `json:"close"`
	RPct          string `json:"r_pct"`
	DeltaR        string `json:"delta_r"`
	Signal        string `json:"signal"` // LARGO or FUERA
	NextMonth     string `json:"next_month,omitempty"`
	NextReturnPct string `json:"next_return_pct,omitempty"`
	PositionPct   string `json:"position_return_pct,omitempty"`
}

type TSMOMTotals struct {
	CumulativeReturnPct string `json:"cumulative_return_pct"`
	Months              int    `json:"months"`
	LongMonths          int    `json:"long_months,omitempty"`
}

type TSMOMNow struct {
	DecisionMonth string `json:"decision_month"`
	AppliesTo     string `json:"applies_to_month"`
	RPct          string `json:"r_pct"`
	DeltaR        string `json:"delta_r"`
	Signal        string `json:"signal"`
}

type monthClose struct {
	year  int
	month time.Month
	date  time.Time
	close *big.Rat
}

func (m monthClose) key() int { return m.year*12 + int(m.month) - 1 }
func (m monthClose) label() string {
	return fmt.Sprintf("%04d-%02d", m.year, int(m.month))
}

func monthLabel(key int) string { return fmt.Sprintf("%04d-%02d", key/12, key%12+1) }

// ComputeTSMOM never guesses: when a needed month is missing it returns
// status "unavailable" with the reasons and no numbers.
func ComputeTSMOM(obs []Observation) (TSMOMReport, error) {
	report := TSMOMReport{Basis: tsmomBasis, Notes: []string{}}
	unavailable := func(reasons ...string) (TSMOMReport, error) {
		report.Status = "unavailable"
		report.Reasons = reasons
		return report, nil
	}
	if len(obs) == 0 {
		return TSMOMReport{}, errors.New("no observations")
	}
	sorted := append([]Observation(nil), obs...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Date.Before(sorted[j].Date) })
	for i := 1; i < len(sorted); i++ {
		if sorted[i].Date.Equal(sorted[i-1].Date) {
			return TSMOMReport{}, fmt.Errorf("duplicate date %s", sorted[i].Date.Format("02/01/2006"))
		}
	}
	for i := range obs {
		if i > 0 && obs[i].Date.Before(obs[i-1].Date) {
			report.Notes = append(report.Notes, "input rows were not in ascending date order; sorted ascending before computing")
			break
		}
	}
	report.Observations = len(sorted)
	report.FirstDate = sorted[0].Date.Format("2006-01-02")
	report.LastDate = sorted[len(sorted)-1].Date.Format("2006-01-02")

	// Step 1: last observation of each calendar month.
	var months []monthClose
	for _, o := range sorted {
		m := monthClose{year: o.Date.Year(), month: o.Date.Month(), date: o.Date, close: o.Close}
		if n := len(months); n > 0 && months[n-1].key() == m.key() {
			months[n-1] = m
		} else {
			months = append(months, m)
		}
	}

	// Exclude the in-progress month if the last date is not the last
	// business day (Mon–Fri) of that month. Holidays are not modelled.
	last := months[len(months)-1]
	if !isLastWeekdayOfMonth(last.date) {
		report.ExcludedMonth = last.label()
		months = months[:len(months)-1]
		report.Notes = append(report.Notes, fmt.Sprintf("month %s excluded as incomplete: last date %s is not the last weekday of that month (exchange holidays are not modelled)", last.label(), last.date.Format("2006-01-02")))
	}
	if len(months) == 0 {
		return unavailable("no complete month available")
	}
	report.MonthsUsed = len(months)

	// A missing calendar month stops the computation.
	var missing []string
	for i := 1; i < len(months); i++ {
		for k := months[i-1].key() + 1; k < months[i].key(); k++ {
			missing = append(missing, monthLabel(k))
		}
	}
	if len(missing) > 0 {
		return unavailable("missing calendar months with no observation: " + strings.Join(missing, ", "))
	}
	if len(months) < 14 {
		return unavailable(fmt.Sprintf("need at least 14 complete monthly closes to compute the first ΔR (have %d)", len(months)))
	}

	// Steps 2-3: R(t) from index 12, ΔR(t) from index 13.
	one := big.NewRat(1, 1)
	hundred := big.NewRat(100, 1)
	r := make([]*big.Rat, len(months))
	for t := 12; t < len(months); t++ {
		q := new(big.Rat).Quo(months[t-2].close, months[t-12].close)
		r[t] = new(big.Rat).Mul(q.Sub(q, one), hundred)
	}
	threshold, _ := new(big.Rat).SetString(tsmomThreshold)

	ruleGrowth, holdGrowth := big.NewRat(1, 1), big.NewRat(1, 1)
	totalMonths, longMonths := 0, 0
	for t := 13; t < len(months); t++ {
		delta := new(big.Rat).Sub(r[t], r[t-1])
		long := delta.Cmp(threshold) > 0
		signal := "FUERA"
		if long {
			signal = "LARGO"
		}
		row := TSMOMRow{
			DecisionMonth: months[t].label(),
			CloseDate:     months[t].date.Format("2006-01-02"),
			Close:         months[t].close.FloatString(4),
			RPct:          fmtSigned2(r[t]),
			DeltaR:        fmtSigned2(delta),
			Signal:        signal,
		}
		if t+1 < len(months) {
			next := new(big.Rat).Quo(months[t+1].close, months[t].close)
			next.Sub(next, one)
			nextPct := new(big.Rat).Mul(next, hundred)
			posPct := new(big.Rat)
			if long {
				posPct.Set(nextPct)
				longMonths++
			}
			row.NextMonth = months[t+1].label()
			row.NextReturnPct = fmtSigned2(nextPct)
			row.PositionPct = fmtSigned2(posPct)
			holdGrowth.Mul(holdGrowth, new(big.Rat).Add(one, next))
			posFrac := new(big.Rat).Quo(posPct, hundred)
			ruleGrowth.Mul(ruleGrowth, new(big.Rat).Add(one, posFrac))
			totalMonths++
		} else {
			report.Current = &TSMOMNow{
				DecisionMonth: months[t].label(),
				AppliesTo:     monthLabel(months[t].key() + 1),
				RPct:          row.RPct,
				DeltaR:        row.DeltaR,
				Signal:        signal,
			}
		}
		report.Rows = append(report.Rows, row)
	}

	report.Status = "ok"
	report.Rule = &TSMOMTotals{CumulativeReturnPct: fmtSigned2(totalReturnPct(ruleGrowth)), Months: totalMonths, LongMonths: longMonths}
	report.BuyAndHold = &TSMOMTotals{CumulativeReturnPct: fmtSigned2(totalReturnPct(holdGrowth)), Months: totalMonths}
	if totalMonths == 0 {
		report.Rule, report.BuyAndHold = nil, nil
		report.Notes = append(report.Notes, "no decision month has a next-month close; cumulative results are not available")
	}
	if report.Current == nil && len(report.Rows) > 0 {
		report.Notes = append(report.Notes, "current signal unavailable: last complete month has no computable ΔR")
	}
	return report, nil
}

func totalReturnPct(growth *big.Rat) *big.Rat {
	g := new(big.Rat).Sub(growth, big.NewRat(1, 1))
	return g.Mul(g, big.NewRat(100, 1))
}

func isLastWeekdayOfMonth(d time.Time) bool {
	if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		return false
	}
	for n := d.AddDate(0, 0, 1); n.Month() == d.Month(); n = n.AddDate(0, 0, 1) {
		if n.Weekday() != time.Saturday && n.Weekday() != time.Sunday {
			return false
		}
	}
	return true
}

// fmtSigned2 renders r to 2 decimals, rounding half away from zero. A value
// that rounds to zero is printed as "0.00", never "-0.00".
func fmtSigned2(r *big.Rat) string {
	neg := r.Sign() < 0
	abs := new(big.Rat).Abs(r)
	scaled := abs.Mul(abs, big.NewRat(100, 1))
	scaled.Add(scaled, big.NewRat(1, 2))
	floor := new(big.Int).Quo(scaled.Num(), scaled.Denom())
	out := new(big.Rat).SetFrac(floor, big.NewInt(100)).FloatString(2)
	if neg && floor.Sign() != 0 {
		return "-" + out
	}
	return out
}

// ParseTSMOMCSV reads a Date,Close table. Dates are dd/mm/yyyy. Other
// columns are ignored. Closes are plain decimals using "." as the separator.
func ParseTSMOMCSV(in io.Reader) ([]Observation, error) {
	cr := csv.NewReader(in)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	records, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read csv: %w", err)
	}
	if len(records) < 2 {
		return nil, errors.New("csv needs a header row and at least one data row")
	}
	dateCol, closeCol := -1, -1
	for i, h := range records[0] {
		switch strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff"))) {
		case "date":
			dateCol = i
		case "close":
			closeCol = i
		}
	}
	if dateCol < 0 || closeCol < 0 {
		return nil, errors.New("header must contain Date and Close columns")
	}
	var obs []Observation
	for n, rec := range records[1:] {
		line := n + 2
		if len(rec) <= dateCol || len(rec) <= closeCol {
			return nil, fmt.Errorf("line %d: missing Date or Close", line)
		}
		d, err := time.Parse("02/01/2006", strings.TrimSpace(rec[dateCol]))
		if err != nil {
			return nil, fmt.Errorf("line %d: date %q is not dd/mm/yyyy", line, rec[dateCol])
		}
		c, ok := parseDecimal(rec[closeCol])
		if !ok || c.Sign() <= 0 {
			return nil, fmt.Errorf("line %d: close %q is not a positive plain decimal", line, rec[closeCol])
		}
		obs = append(obs, Observation{Date: d, Close: c})
	}
	return obs, nil
}

func runTSMOM(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("tsmom", flag.ContinueOnError)
	path := fs.String("file", "", "path to a CSV with Date (dd/mm/yyyy) and Close columns for one asset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *path == "" {
		return errors.New("usage: investor-metrics tsmom -file prices.csv")
	}
	f, err := os.Open(*path)
	if err != nil {
		return err
	}
	defer f.Close()
	obs, err := ParseTSMOMCSV(f)
	if err != nil {
		return err
	}
	report, err := ComputeTSMOM(obs)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}
