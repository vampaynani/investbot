package main

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// momentum-rotation backtests a cross-sectional momentum rotation:
//
//	score(i, t) = Close(i, t-skip) / Close(i, t-lookback) - 1
//	at each decision month t, hold the `top` eligible tickers with the highest
//	score, equal weight, for month t+1; ties break by ticker name.
//
// A ticker is eligible in month t when it is a universe member in t (when a
// universe file is given) and has monthly closes at t-lookback, t-skip, t and
// t+1. With -absolute, a selected ticker whose score is <= 0 is replaced by
// cash (dual momentum). The benchmark is the equal-weight portfolio of every
// eligible ticker, rebalanced monthly. Cumulative returns, turnover costs and
// drawdowns use exact rationals; annualized return and volatility involve
// roots, so they are computed in float64 from the exact monthly values.

type RotationReport struct {
	Basis            string           `json:"basis"`
	Universe         string           `json:"universe"`
	Tickers          []string         `json:"tickers_used"`
	Skipped          []SweepSkip      `json:"tickers_skipped,omitempty"`
	Params           RotationParams   `json:"params"`
	Periods          []RotationPeriod `json:"periods"`
	CurrentSelection *RotationPick    `json:"current_selection,omitempty"`
	Months           []RotationMonth  `json:"months,omitempty"`
	Notes            []string         `json:"missing_data_or_assumptions"`
}

type RotationParams struct {
	Top      int    `json:"top"`
	Lookback int    `json:"lookback_months"`
	Skip     int    `json:"skip_months"`
	Absolute bool   `json:"absolute_filter"`
	CostBps  string `json:"cost_bps_per_turnover"`
	From     string `json:"from"`
	Split    string `json:"split"`
}

type RotationPeriod struct {
	Name     string        `json:"name"`
	Range    string        `json:"decision_months"`
	Months   int           `json:"months"`
	Strategy *RotationPerf `json:"strategy,omitempty"`
	Bench    *RotationPerf `json:"equal_weight_benchmark,omitempty"`
}

type RotationPerf struct {
	CumulativePct string `json:"cumulative_return_pct"`
	AnnualizedPct string `json:"annualized_return_pct"`
	VolatilityPct string `json:"annualized_volatility_pct"`
	MaxDDPct      string `json:"max_drawdown_pct"`
	TurnoverPct   string `json:"mean_monthly_turnover_pct,omitempty"`
	annual        float64
	turnoverMean  float64
}

type RotationPick struct {
	DecisionMonth string   `json:"decision_month"`
	AppliesTo     string   `json:"applies_to_month"`
	Eligible      int      `json:"eligible"`
	Holdings      []string `json:"holdings"`
	Scores        []string `json:"scores_pct"`
	CashSlots     int      `json:"cash_slots,omitempty"`
}

type RotationMonth struct {
	DecisionMonth string   `json:"decision_month"`
	Eligible      int      `json:"eligible"`
	Holdings      []string `json:"holdings"`
	CashSlots     int      `json:"cash_slots,omitempty"`
	StrategyPct   string   `json:"strategy_return_pct"`
	BenchPct      string   `json:"benchmark_return_pct"`
	TurnoverPct   string   `json:"turnover_pct"`
}

// UniverseSpan is one membership interval, months inclusive; To "" = open.
type UniverseSpan struct {
	Ticker, From, To string
}

type rotationSeries struct {
	ticker string
	close  map[int]*big.Rat // month key -> close
}

type rotationStep struct {
	key            int
	strat, bench   *big.Rat // monthly simple returns (fractions)
	turnover       *big.Rat
	eligible, cash int
	holdings       []string
}

func monthKey(label string) int {
	var y, m int
	fmt.Sscanf(label, "%d-%d", &y, &m)
	return y*12 + m - 1
}

func isMember(spans map[string][]UniverseSpan, ticker string, key int) bool {
	if spans == nil {
		return true
	}
	for _, s := range spans[ticker] {
		if key >= monthKey(s.From) && (s.To == "" || key <= monthKey(s.To)) {
			return true
		}
	}
	return false
}

type scored struct {
	ticker string
	score  *big.Rat
}

// rank returns the eligible tickers at month key, best score first.
func rank(series []rotationSeries, spans map[string][]UniverseSpan, key, lookback, skip, next int) []scored {
	var out []scored
	for _, s := range series {
		if !isMember(spans, s.ticker, key) {
			continue
		}
		c0, cs, ct := s.close[key-lookback], s.close[key-skip], s.close[key]
		if c0 == nil || cs == nil || ct == nil {
			continue
		}
		if next > 0 && s.close[key+next] == nil {
			continue
		}
		q := new(big.Rat).Quo(cs, c0)
		out = append(out, scored{s.ticker, q.Sub(q, big.NewRat(1, 1))})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if c := out[i].score.Cmp(out[j].score); c != 0 {
			return c > 0
		}
		return out[i].ticker < out[j].ticker
	})
	return out
}

func perf(steps []rotationStep, pick func(rotationStep) *big.Rat, withTurnover bool, perYear float64) *RotationPerf {
	if len(steps) == 0 {
		return nil
	}
	g := big.NewRat(1, 1)
	var curve []*big.Rat
	var fl []float64
	turn := new(big.Rat)
	for _, s := range steps {
		r := pick(s)
		g.Mul(g, new(big.Rat).Add(big.NewRat(1, 1), r))
		curve = append(curve, new(big.Rat).Set(g))
		f, _ := r.Float64()
		fl = append(fl, f)
		if withTurnover {
			turn.Add(turn, s.turnover)
		}
	}
	gf, _ := g.Float64()
	n := float64(len(steps))
	mean := 0.0
	for _, f := range fl {
		mean += f
	}
	mean /= n
	v := 0.0
	for _, f := range fl {
		v += (f - mean) * (f - mean)
	}
	p := &RotationPerf{
		CumulativePct: pct(growthPct(g)),
		AnnualizedPct: fmtFloat2((math.Pow(gf, perYear/n) - 1) * 100),
		VolatilityPct: fmtFloat2(math.Sqrt(v/n) * math.Sqrt(perYear) * 100),
		MaxDDPct:      pct(maxDrawdown(curve)),
	}
	p.annual = (math.Pow(gf, perYear/n) - 1) * 100
	if withTurnover {
		turn.Quo(turn, big.NewRat(int64(len(steps)), 1))
		p.TurnoverPct = pct(turn)
		p.turnoverMean, _ = turn.Float64()
	}
	return p
}

func fmtFloat2(f float64) string {
	r := new(big.Rat)
	if math.IsNaN(f) || math.IsInf(f, 0) || r.SetFloat64(f) == nil {
		return "N/D"
	}
	return fmtSigned2(r)
}

// ComputeRotation is the pure core.
func ComputeRotation(histories map[string][]Observation, spans map[string][]UniverseSpan, p RotationParams, detail bool) (RotationReport, error) {
	rep := RotationReport{Params: p, Notes: []string{},
		Basis: "score = Close(t-skip)/Close(t-lookback)-1 on monthly closes (last observation of each calendar month, in-progress month dropped); hold the top N eligible tickers by score, equal weight, for month t+1, ties broken by ticker name; with absolute_filter a selected ticker with score <= 0 is held as cash at 0%; turnover = traded value Σ|target weight - drifted weight| over securities (cash excluded; the first month buys from cash, a full switch A→B counts 2 × weight), cost = turnover × cost_bps/10000 deducted that month; benchmark = equal weight of every eligible ticker, rebalanced monthly, no costs; cumulative return, turnover and drawdown exact (math/big), annualized return and volatility in float64; rounded half away from zero to 2 decimals for display; no taxes or dividends beyond what the closes include"}
	if p.Top < 1 || p.Lookback < 2 || p.Skip < 0 || p.Skip >= p.Lookback {
		return rep, errors.New("need top >= 1, lookback >= 2 and 0 <= skip < lookback")
	}
	cost, err := ratFrom(p.CostBps)
	if err != nil || cost.Sign() < 0 {
		return rep, fmt.Errorf("invalid cost_bps %q", p.CostBps)
	}
	cost.Quo(cost, big.NewRat(10000, 1))
	if p.From >= p.Split {
		return rep, errors.New("-from must be before -split")
	}
	if spans == nil {
		rep.Universe = "every stored price history (chosen by the user): selection and survivorship bias are not controlled"
		rep.Notes = append(rep.Notes, "no point-in-time universe given: tickers were chosen with hindsight, so results likely overstate what the rule would have earned")
	} else {
		rep.Universe = "point-in-time membership file"
	}

	series, minKey, maxKey, skipped := buildRotationSeries(histories)
	rep.Skipped = append(rep.Skipped, skipped...)
	for _, sr := range series {
		rep.Tickers = append(rep.Tickers, sr.ticker)
	}
	if len(series) == 0 {
		return rep, errors.New("no usable price histories")
	}
	if spans != nil {
		var missing []string
		for t := range spans {
			if _, ok := histories[t]; !ok {
				missing = append(missing, t)
			}
		}
		sort.Strings(missing)
		for _, t := range missing {
			rep.Skipped = append(rep.Skipped, SweepSkip{t, "universe member without price history"})
		}
		if len(missing) > 0 {
			rep.Notes = append(rep.Notes, fmt.Sprintf("%d universe members have no price history and were left out: survivorship bias remains for them", len(missing)))
		}
	}

	var starts []int
	for key := max(minKey, monthKey(p.From)); key < maxKey; key++ {
		starts = append(starts, key)
	}
	steps, short := simulateRotation(series, spans, starts, 1, p, cost)
	if len(steps) == 0 {
		return rep, errors.New("no decision month has enough history for the lookback")
	}
	if short > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d decision months had fewer eligible tickers than top=%d and held all eligible ones", short, p.Top))
	}

	splitKey := monthKey(p.Split)
	periods := []struct {
		name string
		keep func(int) bool
	}{
		{"train", func(k int) bool { return k <= splitKey }},
		{"test", func(k int) bool { return k > splitKey }},
		{"all", func(int) bool { return true }},
	}
	for _, per := range periods {
		var sel []rotationStep
		for _, s := range steps {
			if per.keep(s.key) {
				sel = append(sel, s)
			}
		}
		rp := RotationPeriod{Name: per.name, Months: len(sel)}
		if len(sel) > 0 {
			rp.Range = monthLabel(sel[0].key) + " .. " + monthLabel(sel[len(sel)-1].key)
			rp.Strategy = perf(sel, func(s rotationStep) *big.Rat { return s.strat }, true, 12)
			rp.Bench = perf(sel, func(s rotationStep) *big.Rat { return s.bench }, false, 12)
		} else {
			rp.Range = "N/D"
		}
		rep.Periods = append(rep.Periods, rp)
	}

	// Current selection: last complete month, no next close needed.
	if cur := rank(series, spans, maxKey, p.Lookback, p.Skip, 0); len(cur) > 0 {
		n := min(p.Top, len(cur))
		pick := &RotationPick{DecisionMonth: monthLabel(maxKey), AppliesTo: monthLabel(maxKey + 1), Eligible: len(cur)}
		for _, sc := range cur[:n] {
			if p.Absolute && sc.score.Sign() <= 0 {
				pick.CashSlots++
				continue
			}
			pick.Holdings = append(pick.Holdings, sc.ticker)
			pick.Scores = append(pick.Scores, pct(sc.score))
		}
		rep.CurrentSelection = pick
	}
	if detail {
		for _, s := range steps {
			rep.Months = append(rep.Months, RotationMonth{DecisionMonth: monthLabel(s.key), Eligible: s.eligible,
				Holdings: s.holdings, CashSlots: s.cash, StrategyPct: pct(s.strat), BenchPct: pct(s.bench), TurnoverPct: pct(s.turnover)})
		}
	}
	return rep, nil
}

func orZero(r *big.Rat) *big.Rat {
	if r == nil {
		return new(big.Rat)
	}
	return r
}

// ParseUniverse reads CSV rows "ticker,from,to" (YYYY-MM, to may be empty).
func ParseUniverse(in io.Reader) (map[string][]UniverseSpan, error) {
	r := csv.NewReader(in)
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	out := map[string][]UniverseSpan{}
	for i, row := range rows {
		if i == 0 && len(row) > 0 && strings.EqualFold(strings.TrimSpace(row[0]), "ticker") {
			continue
		}
		if len(row) < 2 || len(row) > 3 {
			return nil, fmt.Errorf("universe line %d: want ticker,from[,to]", i+1)
		}
		t, err := normalizeTicker(row[0])
		if err != nil {
			return nil, fmt.Errorf("universe line %d: %w", i+1, err)
		}
		from := strings.TrimSpace(row[1])
		to := ""
		if len(row) == 3 {
			to = strings.TrimSpace(row[2])
		}
		if !validMonthLabel(from) || (to != "" && (!validMonthLabel(to) || to < from)) {
			return nil, fmt.Errorf("universe line %d: months must be YYYY-MM with from <= to", i+1)
		}
		out[t] = append(out[t], UniverseSpan{t, from, to})
	}
	if len(out) == 0 {
		return nil, errors.New("universe file is empty")
	}
	return out, nil
}

func runRotation(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("momentum-rotation", flag.ContinueOnError)
	dir := fs.String("dir", defaultPricesDir, "directory holding stored price histories")
	universe := fs.String("universe", "", "optional CSV ticker,from,to (YYYY-MM) with point-in-time index membership")
	top := fs.Int("top", 5, "number of tickers held")
	lookback := fs.Int("lookback", 12, "momentum lookback in months")
	skip := fs.Int("skip", 1, "most recent months skipped in the score")
	abs := fs.Bool("absolute", false, "hold cash instead of a selected ticker whose score is <= 0")
	costBps := fs.String("cost-bps", "0", "cost in basis points per unit of turnover")
	from := fs.String("from", "2018-01", "first decision month (YYYY-MM)")
	split := fs.String("split", "2022-06", "last training decision month (YYYY-MM)")
	detail := fs.Bool("detail", false, "include month-by-month holdings")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !validMonthLabel(*from) || !validMonthLabel(*split) {
		return errors.New("-from and -split must be YYYY-MM")
	}
	var spans map[string][]UniverseSpan
	var names []string
	if *universe != "" {
		f, err := os.Open(*universe)
		if err != nil {
			return err
		}
		spans, err = ParseUniverse(f)
		f.Close()
		if err != nil {
			return err
		}
		for t := range spans {
			names = append(names, t)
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
	sort.Strings(names)
	hist := map[string][]Observation{}
	for _, n := range names {
		p, err := storedPricesPath(*dir, n)
		if err != nil {
			return err
		}
		if _, err := os.Stat(p); err != nil {
			continue // reported as "universe member without price history"
		}
		obs, err := readStore(p)
		if err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
		hist[n] = obs
	}
	rep, err := ComputeRotation(hist, spans, RotationParams{Top: *top, Lookback: *lookback, Skip: *skip, Absolute: *abs, CostBps: *costBps, From: *from, Split: *split}, *detail)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}

// buildRotationSeries turns raw histories into complete monthly closes keyed
// by month. Tickers with gaps are skipped; short histories are kept (they just
// never qualify for a long lookback).
func buildRotationSeries(histories map[string][]Observation) (series []rotationSeries, minKey, maxKey int, skipped []SweepSkip) {
	names := make([]string, 0, len(histories))
	for k := range histories {
		names = append(names, k)
	}
	sort.Strings(names)
	minKey, maxKey = math.MaxInt, math.MinInt
	for _, name := range names {
		obs := append([]Observation(nil), histories[name]...)
		if len(obs) == 0 {
			skipped = append(skipped, SweepSkip{name, "no price history"})
			continue
		}
		sort.SliceStable(obs, func(i, j int) bool { return obs[i].Date.Before(obs[j].Date) })
		months, _, _, reason := completeMonthlyCloses(obs)
		if reason != "" && !strings.HasPrefix(reason, "need at least") {
			skipped = append(skipped, SweepSkip{name, reason})
			continue
		}
		cl := map[int]*big.Rat{}
		for _, m := range months {
			cl[m.key()] = m.close
			minKey, maxKey = min(minKey, m.key()), max(maxKey, m.key())
		}
		if len(cl) == 0 {
			skipped = append(skipped, SweepSkip{name, "no complete month"})
			continue
		}
		series = append(series, rotationSeries{name, cl})
	}
	return series, minKey, maxKey, skipped
}

// simulateRotation rebalances at each start key and holds until key+step.
// Starts must be ascending and step apart for the turnover to be meaningful.
func simulateRotation(series []rotationSeries, spans map[string][]UniverseSpan, starts []int, step int, p RotationParams, cost *big.Rat) (steps []rotationStep, short int) {
	one := big.NewRat(1, 1)
	byTicker := map[string]rotationSeries{}
	for _, s := range series {
		byTicker[s.ticker] = s
	}
	prev := map[string]*big.Rat{} // drifted weights after the last holding period ("" = cash)
	for _, key := range starts {
		ranked := rank(series, spans, key, p.Lookback, p.Skip, step)
		if len(ranked) == 0 {
			continue
		}
		n := min(p.Top, len(ranked))
		if n < p.Top {
			short++
		}
		slot := big.NewRat(1, int64(n))
		target := map[string]*big.Rat{}
		st := rotationStep{key: key, eligible: len(ranked), strat: new(big.Rat), bench: new(big.Rat), turnover: new(big.Rat)}
		ret := func(t string) *big.Rat {
			s := byTicker[t]
			r := new(big.Rat).Quo(s.close[key+step], s.close[key])
			return r.Sub(r, one)
		}
		for _, sc := range ranked[:n] {
			if p.Absolute && sc.score.Sign() <= 0 {
				st.cash++
				target[""] = new(big.Rat).Add(orZero(target[""]), slot)
				continue
			}
			st.holdings = append(st.holdings, sc.ticker)
			target[sc.ticker] = slot
			st.strat.Add(st.strat, new(big.Rat).Mul(slot, ret(sc.ticker)))
		}
		for _, sc := range ranked {
			st.bench.Add(st.bench, ret(sc.ticker))
		}
		st.bench.Quo(st.bench, big.NewRat(int64(len(ranked)), 1))
		// Turnover against drifted previous weights; first month counts as buying from cash.
		if len(prev) == 0 {
			prev = map[string]*big.Rat{"": big.NewRat(1, 1)}
		}
		keys := map[string]bool{}
		for k := range prev {
			keys[k] = true
		}
		for k := range target {
			keys[k] = true
		}
		for k := range keys {
			if k == "" {
				continue // traded value counts securities only
			}
			d := new(big.Rat).Sub(orZero(target[k]), orZero(prev[k]))
			st.turnover.Add(st.turnover, d.Abs(d))
		}
		st.strat.Sub(st.strat, new(big.Rat).Mul(st.turnover, cost))
		// Drift to the end of the holding period.
		grow := new(big.Rat).Add(one, st.strat)
		grow.Add(grow, new(big.Rat).Mul(st.turnover, cost)) // gross growth before cost
		prev = map[string]*big.Rat{}
		for k, w := range target {
			v := new(big.Rat).Set(w)
			if k != "" {
				v.Mul(v, new(big.Rat).Add(one, ret(k)))
			}
			prev[k] = v.Quo(v, grow)
		}
		steps = append(steps, st)
	}
	return steps, short
}
