package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func day(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func planParams() PlanParams { return PlanParams{Top: 1, Pool: 1, Lookback: 2, Skip: 0} }

func TestRebalanceMonthKey(t *testing.T) {
	for _, c := range []struct{ today, want string }{
		{"2026-12-13", "2026-11"},
		{"2026-12-31", "2026-12"}, // Thursday, the last weekday
		{"2026-05-29", "2026-05"}, // Friday; May 31 is a Sunday
		{"2026-05-28", "2026-04"},
		{"2026-01-02", "2025-12"},
	} {
		if got := monthLabel(rebalanceMonthKey(day(c.today))); got != c.want {
			t.Fatalf("%s: got %s want %s", c.today, got, c.want)
		}
	}
}

func TestMomentumPlanDue(t *testing.T) {
	plan, err := ComputeMomentumPlan(rotHist(), nil, planParams(), nil, day("2020-07-10"))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != "due" || plan.RebalanceMonth != "2020-06" || plan.RebalanceCloseDate != "2020-06-30" {
		t.Fatalf("plan %+v", plan)
	}
	if len(plan.Candidates) != 1 || plan.Candidates[0].Ticker != "C" || !plan.Candidates[0].InTopN || plan.Candidates[0].ScorePct != "30.00" {
		t.Fatalf("candidates %+v", plan.Candidates)
	}
	if plan.NextRebalanceDate != "2020-07-31" || plan.DaysUntilNext == nil || *plan.DaysUntilNext != 21 {
		t.Fatalf("next %s %v", plan.NextRebalanceDate, plan.DaysUntilNext)
	}
}

func TestMomentumPlanNotDueSkipsPrices(t *testing.T) {
	st := &MomentumState{LastDecisionMonth: "2020-06", Holdings: []string{"C"}, Top: 1, Lookback: 2}
	// No histories at all: a not-due run must not need them.
	plan, err := ComputeMomentumPlan(nil, nil, planParams(), st, day("2020-07-10"))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != "not_due" || plan.NextRebalanceMonth != "2020-07" || *plan.DaysUntilNext != 21 || plan.Candidates != nil {
		t.Fatalf("plan %+v", plan)
	}
}

func TestMomentumPlanStaleData(t *testing.T) {
	plan, err := ComputeMomentumPlan(rotHist(), nil, planParams(), nil, day("2020-08-05"))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != "stale_data" || plan.RebalanceMonth != "2020-07" || len(plan.StaleTickers) != 3 || plan.Candidates != nil {
		t.Fatalf("plan %+v", plan)
	}
}

func TestMomentumPlanKeepsHeldOutsidePool(t *testing.T) {
	st := &MomentumState{LastDecisionMonth: "2020-05", Holdings: []string{"B"}, Top: 1, Lookback: 2}
	plan, _ := ComputeMomentumPlan(rotHist(), nil, planParams(), st, day("2020-07-10"))
	var got []string
	for _, c := range plan.Candidates {
		got = append(got, c.Ticker)
	}
	// C ranks 1; A and B tie at 0% (A first by name); B is held so it is reported.
	if !reflect.DeepEqual(got, []string{"C", "B"}) || !plan.Candidates[1].Held || plan.Candidates[1].Rank != 3 {
		t.Fatalf("candidates %+v", plan.Candidates)
	}
}

func TestCommitMomentum(t *testing.T) {
	p := planParams()
	p.Top, p.Pool = 2, 3
	plan, _ := ComputeMomentumPlan(rotHist(), nil, p, nil, day("2020-07-10"))
	st, err := CommitMomentum(plan, []string{"c", "a"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if st.LastDecisionMonth != "2020-06" || st.AppliedOn != "2020-07-10" || !reflect.DeepEqual(st.Holdings, []string{"C", "A"}) {
		t.Fatalf("state %+v", st)
	}
	if st, err := CommitMomentum(plan, nil, false); err != nil || len(st.Holdings) != 0 {
		t.Fatalf("all-cash commit: %v %+v", err, st)
	}
	for _, bad := range [][]string{{"C", "C"}, {"C", "A", "B"}, {"ZZZ"}} {
		if _, err := CommitMomentum(plan, bad, false); err == nil {
			t.Fatalf("%v must fail", bad)
		}
	}
	notDue := MomentumPlan{Status: "not_due", Params: p}
	if _, err := CommitMomentum(notDue, []string{"C"}, false); err == nil {
		t.Fatal("commit when not due must fail")
	}
}

func TestRunMomentumPlanEndToEnd(t *testing.T) {
	dir := t.TempDir()
	for name, obs := range rotHist() {
		for i := range obs {
			obs[i].Raw = obs[i].Close.RatString()
		}
		if err := os.WriteFile(filepath.Join(dir, name+".csv"), renderStore(obs), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	state := filepath.Join(dir, "m", "state.json")
	base := []string{"-dir", dir, "-state", state, "-top", "1", "-pool", "2", "-lookback", "2", "-skip", "0"}
	now := day("2020-07-10")
	run := func(extra ...string) (MomentumPlan, error) {
		var out bytes.Buffer
		err := runMomentumPlan(append(append([]string{}, base...), extra...), now, &out)
		var p MomentumPlan
		if err == nil {
			err = json.Unmarshal(out.Bytes(), &p)
		}
		return p, err
	}
	if p, err := run(); err != nil || p.Status != "due" {
		t.Fatalf("first run %v %+v", err, p)
	}
	if p, err := run("-commit", "-holdings", "C"); err != nil || p.Status != "committed" {
		t.Fatalf("commit %v %+v", err, p)
	}
	if p, err := run(); err != nil || p.Status != "not_due" || p.LastRebalance == nil || p.LastRebalance.Holdings[0] != "C" {
		t.Fatalf("second run %v %+v", err, p)
	}
	if _, err := run("-commit", "-holdings", "A"); err == nil {
		t.Fatal("second commit in the same month must fail without -force")
	}
	if p, err := run("-commit", "-holdings", "A", "-force"); err != nil || p.LastRebalance.Holdings[0] != "A" {
		t.Fatalf("forced commit %v %+v", err, p)
	}
	if _, err := run("-today", "2020-13-01"); err == nil {
		t.Fatal("bad -today must fail")
	}
}
