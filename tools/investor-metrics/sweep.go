package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// tsmom-sweep re-runs the TSMOM rule over every stored price history for a
// list of ΔR thresholds, split into a training and a test period, and reports
// pooled statistics per threshold. It is a research aid: it never changes the
// threshold used by the tsmom command. All arithmetic is exact (math/big);
// values are rounded half away from zero to 2 decimals for display only.

const (
	sweepMinMonths         = 24
	defaultSweepThresholds = "-2,0,1,2,3,4,5,5.5,6,8"
)

type SweepReport struct {
	Basis      string        `json:"basis"`
	Tickers    []string      `json:"tickers_used"`
	Skipped    []SweepSkip   `json:"tickers_skipped,omitempty"`
	From       string        `json:"from"`
	Split      string        `json:"split"`
	Thresholds []string      `json:"thresholds"`
	Periods    []SweepPeriod `json:"periods"`
	Notes      []string      `json:"missing_data_or_assumptions"`
}

type SweepSkip struct {
	Ticker string `json:"ticker"`
	Reason string `json:"reason"`
}

type SweepPeriod struct {
	Name    string           `json:"name"`
	Range   string           `json:"decision_months"`
	Results []SweepThreshold `json:"results"`
}

type SweepThreshold struct {
	Threshold              string        `json:"threshold"`
	TickersEvaluated       int           `json:"tickers_evaluated"`
	RuleBeatsHold          int           `json:"tickers_rule_beats_hold"`
	PooledWaitingCostPct   string        `json:"pooled_mean_waiting_cost_pct"`
	WaitingCases           int           `json:"waiting_cases"`
	CensoredWaitingCases   int           `json:"censored_waiting_cases"`
	TickersWaitingCostLE0  int           `json:"tickers_with_mean_waiting_cost_le_0"`
	MeanExposurePct        string        `json:"mean_exposure_pct"`
	MeanMaxDrawdownRulePct string        `json:"mean_max_drawdown_rule_pct"`
	MeanMaxDrawdownHoldPct string        `json:"mean_max_drawdown_hold_pct"`
	MeanCumulativeRulePct  string        `json:"mean_cumulative_rule_pct"`
	MeanCumulativeHoldPct  string        `json:"mean_cumulative_hold_pct"`
	MedianCumulativeRule   string        `json:"median_cumulative_rule_pct"`
	MedianCumulativeHold   string        `json:"median_cumulative_hold_pct"`
	PerTicker              []SweepTicker `json:"per_ticker,omitempty"`
}

type SweepTicker struct {
	Ticker          string `json:"ticker"`
	Months          int    `json:"months"`
	ExposurePct     string `json:"exposure_pct"`
	RulePct         string `json:"cumulative_rule_pct"`
	HoldPct         string `json:"cumulative_hold_pct"`
	MaxDDRulePct    string `json:"max_drawdown_rule_pct"`
	MaxDDHoldPct    string `json:"max_drawdown_hold_pct"`
	MeanWaitingCost string `json:"mean_waiting_cost_pct,omitempty"`
}

type sweepSeries struct {
	ticker string
	months []monthClose
	r      []*big.Rat
}

type tickerStats struct {
	months         int
	long           int
	rule, hold     *big.Rat // growth factors
	ddRule, ddHold *big.Rat // fractions <= 0
	waitSum        *big.Rat
	waitN          int
	waitCensored   int // OUT months with no LONG month up to the period end
}

func ratFrom(s string) (*big.Rat, error) {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(s))
	if !ok {
		return nil, fmt.Errorf("invalid number %q", s)
	}
	return r, nil
}

func maxDrawdown(growth []*big.Rat) *big.Rat {
	peak := big.NewRat(1, 1)
	dd := new(big.Rat)
	for _, g := range growth {
		if g.Cmp(peak) > 0 {
			peak = g
		}
		d := new(big.Rat).Quo(g, peak)
		d.Sub(d, big.NewRat(1, 1))
		if d.Cmp(dd) < 0 {
			dd = d
		}
	}
	return dd
}

// evalSeries applies one threshold to one ticker over decision months in
// [lo, hi] (YYYY-MM labels compare lexicographically). Returns nil when fewer
// than sweepMinMonths decision months with a next-month close are in range.
func evalSeries(s sweepSeries, th *big.Rat, lo, hi string) *tickerStats {
	one := big.NewRat(1, 1)
	n := len(s.months)
	long := make([]bool, n)
	for t := 13; t < n; t++ {
		d := new(big.Rat).Sub(s.r[t], s.r[t-1])
		long[t] = d.Cmp(th) > 0
	}
	st := &tickerStats{rule: big.NewRat(1, 1), hold: big.NewRat(1, 1), waitSum: new(big.Rat)}
	ruleCurve, holdCurve := []*big.Rat{}, []*big.Rat{}
	for t := 13; t < n-1; t++ {
		lab := s.months[t].label()
		if lab < lo || lab > hi {
			continue
		}
		next := new(big.Rat).Quo(s.months[t+1].close, s.months[t].close)
		st.hold.Mul(st.hold, next)
		if long[t] {
			st.rule.Mul(st.rule, next)
			st.long++
		}
		ruleCurve = append(ruleCurve, new(big.Rat).Set(st.rule))
		holdCurve = append(holdCurve, new(big.Rat).Set(st.hold))
		st.months++
		if !long[t] {
			found := false
			for j := t + 1; j < n && s.months[j].label() <= hi; j++ {
				if long[j] {
					c := new(big.Rat).Quo(s.months[j].close, s.months[t].close)
					st.waitSum.Add(st.waitSum, c.Sub(c, one))
					st.waitN++
					found = true
					break
				}
			}
			if !found {
				st.waitCensored++
			}
		}
	}
	if st.months < sweepMinMonths {
		return nil
	}
	st.ddRule, st.ddHold = maxDrawdown(ruleCurve), maxDrawdown(holdCurve)
	return st
}

func pct(r *big.Rat) string { return fmtSigned2(new(big.Rat).Mul(r, big.NewRat(100, 1))) }

func meanRat(xs []*big.Rat) *big.Rat {
	sum := new(big.Rat)
	for _, x := range xs {
		sum.Add(sum, x)
	}
	return sum.Quo(sum, big.NewRat(int64(len(xs)), 1))
}

func medianRat(xs []*big.Rat) *big.Rat {
	s := slices.Clone(xs)
	slices.SortFunc(s, func(a, b *big.Rat) int { return a.Cmp(b) })
	n := len(s)
	if n%2 == 1 {
		return new(big.Rat).Set(s[n/2])
	}
	m := new(big.Rat).Add(s[n/2-1], s[n/2])
	return m.Quo(m, big.NewRat(2, 1))
}

func growthPct(g *big.Rat) *big.Rat { return new(big.Rat).Sub(g, big.NewRat(1, 1)) }

func sweepPeriodResults(series []sweepSeries, ths []*big.Rat, thLabels []string, lo, hi string, detail bool) []SweepThreshold {
	var out []SweepThreshold
	for i, th := range ths {
		res := SweepThreshold{Threshold: thLabels[i], PooledWaitingCostPct: "N/D", MeanExposurePct: "N/D",
			MeanMaxDrawdownRulePct: "N/D", MeanMaxDrawdownHoldPct: "N/D", MeanCumulativeRulePct: "N/D",
			MeanCumulativeHoldPct: "N/D", MedianCumulativeRule: "N/D", MedianCumulativeHold: "N/D"}
		var expo, ddR, ddH, cumR, cumH []*big.Rat
		pooled := new(big.Rat)
		for _, s := range series {
			st := evalSeries(s, th, lo, hi)
			if st == nil {
				continue
			}
			res.TickersEvaluated++
			if st.rule.Cmp(st.hold) > 0 {
				res.RuleBeatsHold++
			}
			e := big.NewRat(int64(st.long), int64(st.months))
			expo = append(expo, e)
			ddR, ddH = append(ddR, st.ddRule), append(ddH, st.ddHold)
			cumR, cumH = append(cumR, growthPct(st.rule)), append(cumH, growthPct(st.hold))
			pooled.Add(pooled, st.waitSum)
			res.WaitingCases += st.waitN
			res.CensoredWaitingCases += st.waitCensored
			row := SweepTicker{Ticker: s.ticker, Months: st.months, ExposurePct: pct(e),
				RulePct: pct(growthPct(st.rule)), HoldPct: pct(growthPct(st.hold)),
				MaxDDRulePct: pct(st.ddRule), MaxDDHoldPct: pct(st.ddHold)}
			if st.waitN > 0 {
				mean := new(big.Rat).Quo(st.waitSum, big.NewRat(int64(st.waitN), 1))
				row.MeanWaitingCost = pct(mean)
				if mean.Sign() <= 0 {
					res.TickersWaitingCostLE0++
				}
			}
			if detail {
				res.PerTicker = append(res.PerTicker, row)
			}
		}
		if res.TickersEvaluated > 0 {
			res.MeanExposurePct = pct(meanRat(expo))
			res.MeanMaxDrawdownRulePct, res.MeanMaxDrawdownHoldPct = pct(meanRat(ddR)), pct(meanRat(ddH))
			res.MeanCumulativeRulePct, res.MeanCumulativeHoldPct = pct(meanRat(cumR)), pct(meanRat(cumH))
			res.MedianCumulativeRule, res.MedianCumulativeHold = pct(medianRat(cumR)), pct(medianRat(cumH))
		}
		if res.WaitingCases > 0 {
			res.PooledWaitingCostPct = pct(new(big.Rat).Quo(pooled, big.NewRat(int64(res.WaitingCases), 1)))
		}
		out = append(out, res)
	}
	return out
}

// ComputeSweep is the pure core: histories keyed by ticker.
func ComputeSweep(histories map[string][]Observation, thresholds []string, from, split string, detail bool) (SweepReport, error) {
	rep := SweepReport{Basis: "TSMOM rule R(t)=(C[t-2]/C[t-12]-1)×100, ΔR(t)=R(t)-R(t-1), LONG next month if ΔR(t) > threshold else OUT (0%); decision months split at -split (train: from..split, test: after split); waiting cost = Close(next LONG month)/Close(OUT month)-1 for every OUT month with a later LONG month inside the same period (no look-ahead past the period end); OUT months with no LONG month before the period end are counted as censored_waiting_cases and excluded from the mean; a ticker enters a period only with ≥24 decision months that have a next-month close; means and medians are taken across tickers except the pooled waiting cost; N/D when no ticker qualifies; exact rational arithmetic, rounded half away from zero to 2 decimals for display only; no costs, commissions, or taxes",
		From: from, Split: split, Thresholds: thresholds, Notes: []string{}}
	if len(thresholds) == 0 {
		return rep, errors.New("no thresholds")
	}
	ths := make([]*big.Rat, len(thresholds))
	for i, t := range thresholds {
		r, err := ratFrom(t)
		if err != nil {
			return rep, err
		}
		ths[i] = r
	}
	if from >= split {
		return rep, errors.New("-from must be before -split")
	}
	names := make([]string, 0, len(histories))
	for k := range histories {
		names = append(names, k)
	}
	sort.Strings(names)
	var series []sweepSeries
	for _, name := range names {
		obs := append([]Observation(nil), histories[name]...)
		if len(obs) == 0 {
			rep.Skipped = append(rep.Skipped, SweepSkip{name, "no observations"})
			continue
		}
		sort.SliceStable(obs, func(i, j int) bool { return obs[i].Date.Before(obs[j].Date) })
		months, _, _, reason := completeMonthlyCloses(obs)
		if reason != "" {
			rep.Skipped = append(rep.Skipped, SweepSkip{name, reason})
			continue
		}
		r := make([]*big.Rat, len(months))
		for t := 12; t < len(months); t++ {
			q := new(big.Rat).Quo(months[t-2].close, months[t-12].close)
			r[t] = new(big.Rat).Mul(q.Sub(q, big.NewRat(1, 1)), big.NewRat(100, 1))
		}
		series = append(series, sweepSeries{ticker: name, months: months, r: r})
		rep.Tickers = append(rep.Tickers, name)
	}
	if len(series) == 0 {
		return rep, errors.New("no usable price histories")
	}
	const far = "9999-12"
	periods := []struct{ name, lo, hi string }{
		{"train", from, split}, {"test", nextMonthLabel(split), far}, {"all", from, far},
	}
	for _, p := range periods {
		rng := p.lo + " .. " + p.hi
		if p.hi == far {
			rng = p.lo + " .. last"
		}
		rep.Periods = append(rep.Periods, SweepPeriod{Name: p.name, Range: rng, Results: sweepPeriodResults(series, ths, thresholds, p.lo, p.hi, detail)})
	}
	rep.Notes = append(rep.Notes, "research aid only: thresholds chosen on seen data carry selection and survivorship bias; the tsmom command keeps its fixed threshold")
	return rep, nil
}

func nextMonthLabel(l string) string {
	var y, m int
	fmt.Sscanf(l, "%d-%d", &y, &m)
	return monthLabel(y*12 + m) // key of month m+1
}

func validMonthLabel(s string) bool {
	var y, m int
	n, err := fmt.Sscanf(s, "%d-%d", &y, &m)
	return err == nil && n == 2 && len(s) == 7 && m >= 1 && m <= 12
}

func runSweep(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("tsmom-sweep", flag.ContinueOnError)
	dir := fs.String("dir", defaultPricesDir, "directory holding stored price histories")
	ths := fs.String("thresholds", defaultSweepThresholds, "comma-separated ΔR thresholds to test")
	from := fs.String("from", "2018-01", "first decision month (YYYY-MM)")
	split := fs.String("split", "2022-06", "last training decision month (YYYY-MM); test starts the month after")
	tickers := fs.String("tickers", "", "optional comma-separated tickers; default: every CSV in -dir")
	detail := fs.Bool("detail", false, "include per-ticker rows")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !validMonthLabel(*from) || !validMonthLabel(*split) {
		return errors.New("-from and -split must be YYYY-MM")
	}
	var names []string
	if *tickers != "" {
		for _, t := range strings.Split(*tickers, ",") {
			n, err := normalizeTicker(t)
			if err != nil {
				return err
			}
			names = append(names, n)
		}
	} else {
		files, err := filepath.Glob(filepath.Join(*dir, "*.csv"))
		if err != nil {
			return err
		}
		for _, f := range files {
			names = append(names, strings.TrimSuffix(filepath.Base(f), ".csv"))
		}
	}
	hist := map[string][]Observation{}
	for _, n := range names {
		p, err := storedPricesPath(*dir, n)
		if err != nil {
			return err
		}
		if *tickers != "" {
			if _, err := os.Stat(p); err != nil {
				return fmt.Errorf("no stored price history for %s at %s", n, p)
			}
		}
		obs, err := readStore(p)
		if err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
		hist[n] = obs
	}
	var labels []string
	for _, t := range strings.Split(*ths, ",") {
		labels = append(labels, strings.TrimSpace(t))
	}
	rep, err := ComputeSweep(hist, labels, *from, *split, *detail)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}
