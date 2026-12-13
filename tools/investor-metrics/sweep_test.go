package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"
)

var sweepCloses = strings.Fields("100 102 101 105 107 106 110 112 111 115 118 117 120 123 121 130 128 133 131 125 120 128 135 140 138 145 150 142 139 148 155 160 158 150 165 170 168 175 172 180 178 171 169 177 185 190 188 195 200 192 198 205 210 207")

func sweepHist() map[string][]Observation {
	return map[string][]Observation{"AAA": monthEnds(2020, time.January, sweepCloses)}
}

// At the fixed threshold the sweep must agree with ComputeTSMOM.
func TestSweepMatchesComputeTSMOMAtThreshold2(t *testing.T) {
	obs := sweepHist()["AAA"]
	want, err := ComputeTSMOM(obs)
	if err != nil || want.Status != "ok" {
		t.Fatalf("status=%s err=%v", want.Status, err)
	}
	rep, err := ComputeSweep(sweepHist(), []string{"2"}, "1900-01", "2100-01", true)
	if err != nil {
		t.Fatal(err)
	}
	var all SweepPeriod
	for _, p := range rep.Periods {
		if p.Name == "all" {
			all = p
		}
	}
	got := all.Results[0].PerTicker[0]
	if got.RulePct != want.Rule.CumulativeReturnPct || got.HoldPct != want.BuyAndHold.CumulativeReturnPct {
		t.Fatalf("sweep rule/hold %s/%s != tsmom %s/%s", got.RulePct, got.HoldPct, want.Rule.CumulativeReturnPct, want.BuyAndHold.CumulativeReturnPct)
	}
	if got.Months != want.Rule.Months {
		t.Fatalf("months %d != %d", got.Months, want.Rule.Months)
	}
}

func TestSweepSplitAndShortHistory(t *testing.T) {
	h := sweepHist()
	h["SHORT"] = monthEnds(2020, time.January, strings.Fields("100 101 102"))
	rep, err := ComputeSweep(h, []string{"0", "2"}, "2020-01", "2022-03", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Tickers) != 1 || len(rep.Skipped) != 1 || rep.Skipped[0].Ticker != "SHORT" {
		t.Fatalf("tickers=%v skipped=%v", rep.Tickers, rep.Skipped)
	}
	// 48 closes → 34 decision months in total; train 2020-01..2022-03 only has 2021-02..2022-03 (14 < 24).
	for _, p := range rep.Periods {
		if p.Name == "train" && p.Results[0].TickersEvaluated != 0 {
			t.Fatalf("train should have too few months, got %d tickers", p.Results[0].TickersEvaluated)
		}
	}
}

func TestSweepNextMonthLabelAndValidation(t *testing.T) {
	if nextMonthLabel("2022-06") != "2022-07" || nextMonthLabel("2022-12") != "2023-01" {
		t.Fatal("nextMonthLabel")
	}
	if validMonthLabel("2022-13") || validMonthLabel("22-1") || !validMonthLabel("2022-06") {
		t.Fatal("validMonthLabel")
	}
	if _, err := ComputeSweep(sweepHist(), []string{"x"}, "2020-01", "2022-01", false); err == nil {
		t.Fatal("bad threshold must error")
	}
	if _, err := ComputeSweep(sweepHist(), []string{"2"}, "2022-01", "2020-01", false); err == nil {
		t.Fatal("from after split must error")
	}
}

func TestSweepDeterministic(t *testing.T) {
	a, _ := ComputeSweep(sweepHist(), []string{"-1", "2"}, "1900-01", "2100-01", true)
	b, _ := ComputeSweep(sweepHist(), []string{"-1", "2"}, "1900-01", "2100-01", true)
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if !bytes.Equal(ja, jb) {
		t.Fatal("not deterministic")
	}
}

func TestMaxDrawdown(t *testing.T) {
	g := ratsOf("1.1", "1.2", "0.9", "1.0")
	if got := pct(maxDrawdown(g)); got != "-25.00" {
		t.Fatalf("got %s", got)
	}
}

func ratsOf(ss ...string) []*big.Rat {
	var out []*big.Rat
	for _, s := range ss {
		r, _ := ratFrom(s)
		out = append(out, r)
	}
	return out
}

// The train waiting cost must not use prices after the split month.
func TestSweepWaitingCostNoLookAheadAndCensoring(t *testing.T) {
	// Flat then falling, so ΔR <= 0 (OUT) everywhere in train; a rally only after the split.
	var closes []string
	for i := 0; i < 40; i++ {
		closes = append(closes, fmt.Sprintf("%d", 200-i))
	}
	closes = append(closes, strings.Fields("170 190 220 260 300 350 400 450 500 550 600 650")...)
	h := map[string][]Observation{"BBB": monthEnds(2018, time.January, closes)}
	rep, err := ComputeSweep(h, []string{"0"}, "2018-01", "2021-04", true)
	if err != nil {
		t.Fatal(err)
	}
	train := rep.Periods[0].Results[0]
	if train.TickersEvaluated != 1 {
		t.Fatalf("train tickers %d", train.TickersEvaluated)
	}
	if train.WaitingCases != 0 || train.CensoredWaitingCases == 0 || train.PooledWaitingCostPct != "N/D" {
		t.Fatalf("train must not look past the split: cases=%d censored=%d cost=%s", train.WaitingCases, train.CensoredWaitingCases, train.PooledWaitingCostPct)
	}
}

func TestMedianRat(t *testing.T) {
	if got := medianRat(ratsOf("3", "1", "2")).RatString(); got != "2" {
		t.Fatalf("odd median %s", got)
	}
	if got := medianRat(ratsOf("4", "1", "3", "2")).RatString(); got != "5/2" {
		t.Fatalf("even median %s", got)
	}
}

func TestRunSweepUnknownTicker(t *testing.T) {
	var out bytes.Buffer
	if err := runSweep([]string{"-dir", t.TempDir(), "-tickers", "ZZZ"}, &out); err == nil {
		t.Fatal("missing ticker must error")
	}
}
