package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/big"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// momentum-frequency compares rebalance frequencies of the momentum rotation
// on the same weekly price data, holding the signal horizon fixed:
//
//	weekly grid:  score = Close(w - skipWeeks) / Close(w - lookbackWeeks) - 1
//	              rebalanced every 1, 2 or 4 weeks; every phase (offset) of a
//	              multi-week cycle is run, because the start week changes results
//	calendar:     the monthly rule of momentum-rotation (12-1 months)
//
// Weekly closes are the last observation of each Monday-based week. A
// ticker's final week is dropped when its last date is not a Friday (an
// in-progress week). A ticker missing a needed week is not eligible that
// week. Exact rational arithmetic for returns, costs and drawdowns;
// annualized return and volatility in float64.

var epochMonday = time.Date(1970, 1, 5, 0, 0, 0, 0, time.UTC)

func weekKey(d time.Time) int {
	days := int(d.Sub(epochMonday).Hours() / 24)
	if days < 0 {
		return -((-days + 6) / 7)
	}
	return days / 7
}

func weekFriday(k int) string { return epochMonday.AddDate(0, 0, k*7+4).Format("2006-01-02") }

type FrequencyReport struct {
	Basis   string          `json:"basis"`
	Tickers []string        `json:"tickers_used"`
	Params  FrequencyParams `json:"params"`
	Results []FreqResult    `json:"results"`
	Notes   []string        `json:"missing_data_or_assumptions"`
}

type FrequencyParams struct {
	Top            int      `json:"top"`
	LookbackWeeks  int      `json:"lookback_weeks"`
	SkipWeeks      int      `json:"skip_weeks"`
	LookbackMonths int      `json:"lookback_months"`
	SkipMonths     int      `json:"skip_months"`
	From           string   `json:"from"`
	Split          string   `json:"split"`
	CostsBps       []string `json:"costs_bps"`
}

type FreqResult struct {
	Frequency string        `json:"frequency"`
	StepWeeks int           `json:"step_weeks,omitempty"`
	Summary   []FreqSummary `json:"summary"`
	Offsets   []FreqOffset  `json:"offsets,omitempty"`
}

// FreqSummary aggregates the offsets of one frequency for a period and cost.
type FreqSummary struct {
	Period            string `json:"period"`
	CostBps           string `json:"cost_bps"`
	Offsets           int    `json:"offsets"`
	StrategyMeanPct   string `json:"strategy_annualized_mean_pct"`
	StrategyMinPct    string `json:"strategy_annualized_min_pct"`
	StrategyMaxPct    string `json:"strategy_annualized_max_pct"`
	BenchMeanPct      string `json:"benchmark_annualized_mean_pct"`
	MaxDDMeanPct      string `json:"strategy_max_drawdown_mean_pct"`
	AnnualTurnoverPct string `json:"annual_turnover_mean_pct"`
}

type FreqOffset struct {
	Offset        int          `json:"offset"`
	FirstDecision string       `json:"first_decision"`
	Periods       []FreqPeriod `json:"periods"`
}

type FreqPeriod struct {
	Name     string        `json:"name"`
	CostBps  string        `json:"cost_bps"`
	Steps    int           `json:"rebalances"`
	Strategy *RotationPerf `json:"strategy,omitempty"`
	Bench    *RotationPerf `json:"equal_weight_benchmark,omitempty"`
}

func buildWeeklySeries(histories map[string][]Observation) (series []rotationSeries, minKey, maxKey int, dropped []string) {
	names := make([]string, 0, len(histories))
	for k := range histories {
		names = append(names, k)
	}
	sort.Strings(names)
	minKey, maxKey = math.MaxInt, math.MinInt
	for _, name := range names {
		obs := append([]Observation(nil), histories[name]...)
		if len(obs) == 0 {
			continue
		}
		sort.SliceStable(obs, func(i, j int) bool { return obs[i].Date.Before(obs[j].Date) })
		cl := map[int]*big.Rat{}
		for _, o := range obs {
			cl[weekKey(o.Date)] = o.Close
		}
		last := obs[len(obs)-1].Date
		if last.Weekday() != time.Friday {
			delete(cl, weekKey(last))
			dropped = append(dropped, fmt.Sprintf("%s week of %s", name, last.Format("2006-01-02")))
		}
		if len(cl) == 0 {
			continue
		}
		for k := range cl {
			minKey, maxKey = min(minKey, k), max(maxKey, k)
		}
		series = append(series, rotationSeries{name, cl})
	}
	return series, minKey, maxKey, dropped
}

func pct2(f float64) string { return fmtFloat2(f) }

func summarize(period, cost string, perfs []*RotationPerf, benches []*RotationPerf, perYear float64) FreqSummary {
	s := FreqSummary{Period: period, CostBps: cost, Offsets: len(perfs), StrategyMeanPct: "N/D", StrategyMinPct: "N/D",
		StrategyMaxPct: "N/D", BenchMeanPct: "N/D", MaxDDMeanPct: "N/D", AnnualTurnoverPct: "N/D"}
	if len(perfs) == 0 {
		return s
	}
	mn, mx, sum, bsum, ddsum, tsum := math.Inf(1), math.Inf(-1), 0.0, 0.0, 0.0, 0.0
	for i, p := range perfs {
		mn, mx, sum = math.Min(mn, p.annual), math.Max(mx, p.annual), sum+p.annual
		bsum += benches[i].annual
		dd, _ := new(big.Rat).SetString(p.MaxDDPct)
		f, _ := dd.Float64()
		ddsum += f
		tsum += p.turnoverMean * perYear * 100
	}
	n := float64(len(perfs))
	s.StrategyMeanPct, s.StrategyMinPct, s.StrategyMaxPct = pct2(sum/n), pct2(mn), pct2(mx)
	s.BenchMeanPct, s.MaxDDMeanPct, s.AnnualTurnoverPct = pct2(bsum/n), pct2(ddsum/n), pct2(tsum/n)
	return s
}

// ComputeFrequency is the pure core.
func ComputeFrequency(histories map[string][]Observation, fp FrequencyParams, steps []int, detail bool) (FrequencyReport, error) {
	rep := FrequencyReport{Params: fp, Notes: []string{},
		Basis: "same universe, equal-weight top N, ties by ticker name; weekly grid uses the last close of each Monday-based week and score Close(w-skip_weeks)/Close(w-lookback_weeks)-1, rebalanced every step_weeks with every phase (offset) of the cycle reported; calendar monthly uses momentum-rotation (score Close(t-skip_months)/Close(t-lookback_months)-1 on month-end closes); a ticker needs closes at the score dates, the decision date and the next rebalance date; turnover = traded value at each rebalance, cost = turnover × cost_bps/10000; benchmark = equal weight of all eligible tickers at the same frequency, no costs; drawdowns are measured on each frequency's own rebalance path, so a monthly path hides intra-month drops that a weekly path shows; periods split by decision date (train: from .. end of split month); exact math/big for returns and drawdowns, float64 for annualized figures and summaries; no taxes"}
	if fp.Top < 1 || fp.LookbackWeeks < 2 || fp.SkipWeeks < 0 || fp.SkipWeeks >= fp.LookbackWeeks || len(fp.CostsBps) == 0 {
		return rep, errors.New("need top >= 1, lookback_weeks >= 2, 0 <= skip_weeks < lookback_weeks and at least one cost")
	}
	if !validMonthLabel(fp.From) || !validMonthLabel(fp.Split) || fp.From >= fp.Split {
		return rep, errors.New("-from and -split must be YYYY-MM with from < split")
	}
	costs := make([]*big.Rat, len(fp.CostsBps))
	for i, c := range fp.CostsBps {
		r, err := ratFrom(c)
		if err != nil || r.Sign() < 0 {
			return rep, fmt.Errorf("invalid cost %q", c)
		}
		costs[i] = r.Quo(r, big.NewRat(10000, 1))
	}
	series, _, maxW, dropped := buildWeeklySeries(histories)
	if len(series) == 0 {
		return rep, errors.New("no usable price histories")
	}
	for _, s := range series {
		rep.Tickers = append(rep.Tickers, s.ticker)
	}
	if len(dropped) > 0 {
		rep.Notes = append(rep.Notes, "in-progress final weeks dropped: "+strings.Join(dropped, "; "))
	}
	fromDate, _ := time.Parse("2006-01", fp.From)
	splitEnd, _ := time.Parse("2006-01", fp.Split)
	splitEnd = splitEnd.AddDate(0, 1, -1)
	startW := weekKey(fromDate)
	if fromDate.Weekday() != time.Monday {
		startW++ // first full week starting on or after -from
	}
	splitW := weekKey(splitEnd)
	rp := RotationParams{Top: fp.Top, Lookback: fp.LookbackWeeks, Skip: fp.SkipWeeks, CostBps: "0"}

	periods := []struct {
		name string
		keep func(int) bool
	}{
		{"train", func(k int) bool { return k <= splitW }},
		{"test", func(k int) bool { return k > splitW }},
		{"all", func(int) bool { return true }},
	}
	for _, step := range steps {
		if step < 1 {
			return rep, fmt.Errorf("invalid step %d", step)
		}
		perYear := 365.25 / 7 / float64(step)
		name := map[int]string{1: "weekly", 2: "biweekly"}[step]
		if name == "" {
			name = fmt.Sprintf("every %d weeks", step)
		}
		res := FreqResult{Frequency: name, StepWeeks: step}
		type acc struct{ s, b []*RotationPerf }
		agg := map[string]*acc{}
		for off := 0; off < step; off++ {
			var starts []int
			for w := startW + off; w+step <= maxW; w += step {
				starts = append(starts, w)
			}
			if len(starts) == 0 {
				continue
			}
			fo := FreqOffset{Offset: off, FirstDecision: weekFriday(starts[0])}
			for ci, cost := range costs {
				stps, _ := simulateRotation(series, nil, starts, step, rp, cost)
				for _, per := range periods {
					var sel []rotationStep
					for _, s := range stps {
						if per.keep(s.key) {
							sel = append(sel, s)
						}
					}
					fpp := FreqPeriod{Name: per.name, CostBps: fp.CostsBps[ci], Steps: len(sel)}
					if len(sel) > 0 {
						fpp.Strategy = perf(sel, func(s rotationStep) *big.Rat { return s.strat }, true, perYear)
						fpp.Bench = perf(sel, func(s rotationStep) *big.Rat { return s.bench }, false, perYear)
						k := per.name + "|" + fp.CostsBps[ci]
						if agg[k] == nil {
							agg[k] = &acc{}
						}
						agg[k].s, agg[k].b = append(agg[k].s, fpp.Strategy), append(agg[k].b, fpp.Bench)
					}
					fo.Periods = append(fo.Periods, fpp)
				}
			}
			if detail {
				res.Offsets = append(res.Offsets, fo)
			}
		}
		for _, per := range periods {
			for _, c := range fp.CostsBps {
				a := agg[per.name+"|"+c]
				if a == nil {
					a = &acc{}
				}
				res.Summary = append(res.Summary, summarize(per.name, c, a.s, a.b, perYear))
			}
		}
		rep.Results = append(rep.Results, res)
	}

	// Calendar-monthly reference from momentum-rotation.
	monthly := FreqResult{Frequency: "calendar monthly"}
	for _, c := range fp.CostsBps {
		mr, err := ComputeRotation(histories, nil, RotationParams{Top: fp.Top, Lookback: fp.LookbackMonths, Skip: fp.SkipMonths, CostBps: c, From: fp.From, Split: fp.Split}, false)
		if err != nil {
			rep.Notes = append(rep.Notes, "calendar monthly reference unavailable: "+err.Error())
			monthly.Summary = nil
			break
		}
		for _, p := range mr.Periods {
			var s, b []*RotationPerf
			if p.Strategy != nil {
				s, b = []*RotationPerf{p.Strategy}, []*RotationPerf{p.Bench}
			}
			monthly.Summary = append(monthly.Summary, summarize(p.Name, c, s, b, 12))
		}
	}
	sort.SliceStable(monthly.Summary, func(i, j int) bool {
		order := map[string]int{"train": 0, "test": 1, "all": 2}
		return order[monthly.Summary[i].Period] < order[monthly.Summary[j].Period]
	})
	if len(monthly.Summary) > 0 {
		rep.Results = append(rep.Results, monthly)
	}
	rep.Notes = append(rep.Notes, "universe = stored histories chosen with hindsight; compare frequencies with each other, not with what the rule would have earned")
	return rep, nil
}

func runFrequency(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("momentum-frequency", flag.ContinueOnError)
	dir := fs.String("dir", defaultPricesDir, "directory holding stored price histories")
	top := fs.Int("top", 5, "number of tickers held")
	lbw := fs.Int("lookback-weeks", 52, "score lookback in weeks (52 ≈ 12 months)")
	skw := fs.Int("skip-weeks", 4, "most recent weeks skipped in the score (4 ≈ 1 month)")
	lbm := fs.Int("lookback", 12, "calendar-monthly lookback in months")
	skm := fs.Int("skip", 1, "calendar-monthly skip in months")
	stepsFlag := fs.String("steps", "1,2,4", "rebalance steps in weeks")
	costs := fs.String("costs-bps", "0,10,20", "comma-separated costs in basis points per unit of turnover")
	from := fs.String("from", "2018-01", "first decision month (YYYY-MM)")
	split := fs.String("split", "2022-06", "last training month (YYYY-MM)")
	detail := fs.Bool("detail", false, "include every offset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var steps []int
	for _, s := range strings.Split(*stepsFlag, ",") {
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n); err != nil {
			return fmt.Errorf("invalid step %q", s)
		}
		steps = append(steps, n)
	}
	var cs []string
	for _, c := range strings.Split(*costs, ",") {
		cs = append(cs, strings.TrimSpace(c))
	}
	files, err := filepath.Glob(filepath.Join(*dir, "*.csv"))
	if err != nil {
		return err
	}
	hist := map[string][]Observation{}
	for _, f := range files {
		obs, err := readStore(f)
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		hist[strings.TrimSuffix(filepath.Base(f), ".csv")] = obs
	}
	rep, err := ComputeFrequency(hist, FrequencyParams{Top: *top, LookbackWeeks: *lbw, SkipWeeks: *skw, LookbackMonths: *lbm, SkipMonths: *skm, From: *from, Split: *split, CostsBps: cs}, steps, *detail)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}
