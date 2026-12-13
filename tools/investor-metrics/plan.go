package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// momentum-plan turns the momentum rotation into a monthly operating schedule.
// It decides whether a rebalance is due, ranks the candidates when it is, and
// records the holdings the user finally adopts. It never chooses holdings on
// fundamentals: that filter is applied by the evaluator before -commit.
//
// Schedule: the rebalance month is the latest calendar month whose last
// weekday (Mon–Fri, exchange holidays not modelled) is on or before today
// (UTC). A rebalance is due when the stored prices include that month's close
// and the state file has not yet recorded it. Otherwise the next rebalance is
// the last weekday of the following month.

const defaultMomentumState = "../../.investor_momentum/state.json"

type MomentumState struct {
	LastDecisionMonth string   `json:"last_decision_month"`
	AppliedOn         string   `json:"applied_on"`
	Holdings          []string `json:"holdings"`
	Top               int      `json:"top"`
	Lookback          int      `json:"lookback_months"`
	Skip              int      `json:"skip_months"`
}

type MomentumPlan struct {
	Status             string              `json:"status"` // due | not_due | stale_data | no_data | committed
	Today              string              `json:"today"`
	Params             PlanParams          `json:"params"`
	RebalanceMonth     string              `json:"rebalance_month"` // month whose close drives the decision now
	RebalanceCloseDate string              `json:"rebalance_close_date"`
	DataDecisionMonth  string              `json:"data_latest_complete_month,omitempty"`
	LastRebalance      *MomentumState      `json:"last_rebalance,omitempty"`
	NextRebalanceMonth string              `json:"next_rebalance_month,omitempty"`
	NextRebalanceDate  string              `json:"next_rebalance_close_date,omitempty"`
	DaysUntilNext      *int                `json:"days_until_next_rebalance,omitempty"`
	Candidates         []MomentumCandidate `json:"candidates,omitempty"`
	StaleTickers       []string            `json:"stale_tickers,omitempty"`
	Skipped            []SweepSkip         `json:"tickers_skipped,omitempty"`
	Universe           string              `json:"universe"`
	Notes              []string            `json:"missing_data_or_assumptions"`
}

type PlanParams struct {
	Top      int  `json:"top"`
	Pool     int  `json:"pool"`
	Lookback int  `json:"lookback_months"`
	Skip     int  `json:"skip_months"`
	Absolute bool `json:"absolute_filter"`
}

type MomentumCandidate struct {
	Rank     int    `json:"rank"`
	Ticker   string `json:"ticker"`
	ScorePct string `json:"score_pct"`
	InTopN   bool   `json:"in_top_n"`
	Held     bool   `json:"currently_held"`
}

func lastWeekdayOfKey(key int) time.Time {
	y, m := key/12, time.Month(key%12+1)
	d := time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC)
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		d = d.AddDate(0, 0, -1)
	}
	return d
}

// rebalanceMonthKey is the latest month whose last weekday is <= today.
func rebalanceMonthKey(today time.Time) int {
	k := today.Year()*12 + int(today.Month()) - 1
	if today.Before(lastWeekdayOfKey(k)) {
		k--
	}
	return k
}

func daysBetween(a, b time.Time) int { return int(b.Sub(a).Hours() / 24) }

func readMomentumState(path string) (*MomentumState, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st MomentumState
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return nil, fmt.Errorf("state %s: %w", path, err)
	}
	if !validMonthLabel(st.LastDecisionMonth) {
		return nil, fmt.Errorf("state %s: invalid last_decision_month %q", path, st.LastDecisionMonth)
	}
	return &st, nil
}

func writeMomentumState(path string, st MomentumState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".state-*.json")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ComputeMomentumPlan is the pure core. state may be nil (never rebalanced).
func ComputeMomentumPlan(histories map[string][]Observation, spans map[string][]UniverseSpan, p PlanParams, state *MomentumState, today time.Time) (MomentumPlan, error) {
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	plan := MomentumPlan{Today: today.Format("2006-01-02"), Params: p, LastRebalance: state, Notes: []string{}}
	if p.Top < 1 || p.Lookback < 2 || p.Skip < 0 || p.Skip >= p.Lookback || p.Pool < p.Top {
		return plan, errors.New("need top >= 1, lookback >= 2, 0 <= skip < lookback and pool >= top")
	}
	if spans == nil {
		plan.Universe = "every stored price history (chosen by the user): selection and survivorship bias are not controlled"
	} else {
		plan.Universe = "point-in-time membership file"
	}
	rk := rebalanceMonthKey(today)
	plan.RebalanceMonth = monthLabel(rk)
	plan.RebalanceCloseDate = lastWeekdayOfKey(rk).Format("2006-01-02")

	setNext := func(fromKey int) {
		nk := fromKey + 1
		d := lastWeekdayOfKey(nk)
		days := daysBetween(today, d)
		plan.NextRebalanceMonth = monthLabel(nk)
		plan.NextRebalanceDate = d.Format("2006-01-02")
		plan.DaysUntilNext = &days
	}

	if state != nil {
		if state.Top != p.Top || state.Lookback != p.Lookback || state.Skip != p.Skip {
			plan.Notes = append(plan.Notes, fmt.Sprintf("parameters changed since the last rebalance (top %d→%d, lookback %d→%d, skip %d→%d)", state.Top, p.Top, state.Lookback, p.Lookback, state.Skip, p.Skip))
		}
		sk := monthKey(state.LastDecisionMonth)
		if sk >= rk {
			if sk > rk {
				plan.Notes = append(plan.Notes, "state records a rebalance month later than today's rebalance month; check the system clock or the state file")
			}
			plan.Status = "not_due"
			setNext(max(sk, rk))
			return plan, nil
		}
	}

	series, _, maxKey, skipped := buildRotationSeries(histories)
	plan.Skipped = skipped
	if len(series) == 0 {
		plan.Status = "no_data"
		plan.Notes = append(plan.Notes, "no usable price history in the store")
		return plan, nil
	}
	plan.DataDecisionMonth = monthLabel(maxKey)
	for _, s := range series {
		last := 0
		for k := range s.close {
			last = max(last, k)
		}
		if last < rk {
			plan.StaleTickers = append(plan.StaleTickers, s.ticker)
		}
	}
	sort.Strings(plan.StaleTickers)
	if maxKey < rk {
		plan.Status = "stale_data"
		plan.Notes = append(plan.Notes, fmt.Sprintf("stored prices end at %s; the %s rebalance needs closes through %s for every universe ticker", monthLabel(maxKey), monthLabel(rk), plan.RebalanceCloseDate))
		return plan, nil
	}
	if len(plan.StaleTickers) > 0 {
		plan.Notes = append(plan.Notes, fmt.Sprintf("%d tickers lack the %s close and are not eligible this month: %s", len(plan.StaleTickers), monthLabel(rk), strings.Join(plan.StaleTickers, ", ")))
	}

	ranked := rank(series, spans, rk, p.Lookback, p.Skip, 0)
	if len(ranked) == 0 {
		plan.Status = "no_data"
		plan.Notes = append(plan.Notes, "no ticker has enough history for the lookback at the rebalance month")
		return plan, nil
	}
	held := map[string]bool{}
	if state != nil {
		for _, h := range state.Holdings {
			held[h] = true
		}
	}
	for i, sc := range ranked {
		inTop := i < p.Top && !(p.Absolute && sc.score.Sign() <= 0)
		if i >= p.Pool && !held[sc.ticker] {
			continue
		}
		plan.Candidates = append(plan.Candidates, MomentumCandidate{Rank: i + 1, Ticker: sc.ticker, ScorePct: pct(sc.score), InTopN: inTop, Held: held[sc.ticker]})
	}
	if len(ranked) < p.Top {
		plan.Notes = append(plan.Notes, fmt.Sprintf("only %d eligible tickers for top=%d", len(ranked), p.Top))
	}
	plan.Status = "due"
	setNext(rk)
	return plan, nil
}

// CommitMomentum validates the final holdings against a due plan and returns the new state.
func CommitMomentum(plan MomentumPlan, holdings []string, force bool) (MomentumState, error) {
	if plan.Status != "due" && !(force && len(plan.Candidates) > 0) {
		return MomentumState{}, fmt.Errorf("cannot commit: rebalance status is %q", plan.Status)
	}
	if len(holdings) > plan.Params.Top {
		return MomentumState{}, fmt.Errorf("%d holdings exceed top=%d", len(holdings), plan.Params.Top)
	}
	eligible := map[string]bool{}
	for _, c := range plan.Candidates {
		eligible[c.Ticker] = true
	}
	seen := map[string]bool{}
	var out []string
	for _, h := range holdings {
		t, err := normalizeTicker(h)
		if err != nil {
			return MomentumState{}, err
		}
		if seen[t] {
			return MomentumState{}, fmt.Errorf("duplicate holding %s", t)
		}
		if !eligible[t] {
			return MomentumState{}, fmt.Errorf("%s is not among this month's ranked candidates", t)
		}
		seen[t] = true
		out = append(out, t)
	}
	return MomentumState{LastDecisionMonth: plan.RebalanceMonth, AppliedOn: plan.Today, Holdings: out,
		Top: plan.Params.Top, Lookback: plan.Params.Lookback, Skip: plan.Params.Skip}, nil
}

func runMomentumPlan(args []string, now time.Time, stdout io.Writer) error {
	fs := flag.NewFlagSet("momentum-plan", flag.ContinueOnError)
	dir := fs.String("dir", defaultPricesDir, "directory holding stored price histories")
	statePath := fs.String("state", defaultMomentumState, "state file with the last rebalance")
	universe := fs.String("universe", "", "optional CSV ticker,from,to (YYYY-MM) with point-in-time membership")
	top := fs.Int("top", 5, "number of tickers held")
	pool := fs.Int("pool", 10, "ranked candidates reported, so the fundamental filter can replace excluded names")
	lookback := fs.Int("lookback", 12, "momentum lookback in months")
	skip := fs.Int("skip", 1, "most recent months skipped in the score")
	abs := fs.Bool("absolute", false, "a top-N ticker with score <= 0 is not marked in_top_n")
	todayFlag := fs.String("today", "", "override today's date (YYYY-MM-DD, UTC) for testing")
	commit := fs.Bool("commit", false, "record -holdings as this month's rebalance")
	holdings := fs.String("holdings", "", "comma-separated final holdings for -commit (may be fewer than top)")
	force := fs.Bool("force", false, "allow -commit when the rebalance is not due (overwrites the month's record)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	today := now.UTC()
	if *todayFlag != "" {
		t, err := time.Parse("2006-01-02", *todayFlag)
		if err != nil {
			return fmt.Errorf("-today: %w", err)
		}
		today = t
	}
	state, err := readMomentumState(*statePath)
	if err != nil {
		return err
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
	hist := map[string][]Observation{}
	for _, n := range names {
		p, err := storedPricesPath(*dir, n)
		if err != nil {
			return err
		}
		if _, err := os.Stat(p); err != nil {
			continue
		}
		obs, err := readStore(p)
		if err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
		hist[n] = obs
	}
	params := PlanParams{Top: *top, Pool: *pool, Lookback: *lookback, Skip: *skip, Absolute: *abs}
	planState := state
	if *commit && *force && state != nil && state.LastDecisionMonth == monthLabel(rebalanceMonthKey(today)) {
		planState = nil // recompute the month being overwritten
	}
	plan, err := ComputeMomentumPlan(hist, spans, params, planState, today)
	if err != nil {
		return err
	}
	if *commit {
		var hs []string
		if strings.TrimSpace(*holdings) != "" {
			hs = strings.Split(*holdings, ",")
		}
		st, err := CommitMomentum(plan, hs, *force)
		if err != nil {
			return err
		}
		if err := writeMomentumState(*statePath, st); err != nil {
			return err
		}
		plan.Status = "committed"
		plan.LastRebalance = &st
		plan.Candidates = nil
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(plan)
}
