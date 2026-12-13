package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Hand-checked series, lookback 2, skip 0 (score = C[t]/C[t-2]-1):
//
//	A flat; B jumps early; C jumps late.
func rotHist() map[string][]Observation {
	return map[string][]Observation{
		"A": monthEnds(2020, time.January, strings.Fields("100 100 100 100 100 100")),
		"B": monthEnds(2020, time.January, strings.Fields("100 120 144 144 144 144")),
		"C": monthEnds(2020, time.January, strings.Fields("100 100 100 130 169 169")),
	}
}

func rotParams() RotationParams {
	return RotationParams{Top: 1, Lookback: 2, Skip: 0, CostBps: "0", From: "2020-01", Split: "2020-03"}
}

func period(t *testing.T, rep RotationReport, name string) RotationPeriod {
	t.Helper()
	for _, p := range rep.Periods {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("no period %s", name)
	return RotationPeriod{}
}

func TestRotationKnownSeries(t *testing.T) {
	rep, err := ComputeRotation(rotHist(), nil, rotParams(), true)
	if err != nil {
		t.Fatal(err)
	}
	// 2020-03 hold B (0%), 2020-04 hold C (+30%), 2020-05 hold C (0%).
	var got [][]string
	for _, m := range rep.Months {
		got = append(got, append([]string{m.DecisionMonth}, m.Holdings...))
	}
	want := [][]string{{"2020-03", "B"}, {"2020-04", "C"}, {"2020-05", "C"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("holdings %v", got)
	}
	all := period(t, rep, "all")
	if all.Strategy.CumulativePct != "30.00" || all.Bench.CumulativePct != "21.00" {
		t.Fatalf("strategy %s bench %s", all.Strategy.CumulativePct, all.Bench.CumulativePct)
	}
	// Turnover: buy B from cash (1), switch B→C (2), keep C (0): mean 100%.
	if all.Strategy.TurnoverPct != "100.00" {
		t.Fatalf("turnover %s", all.Strategy.TurnoverPct)
	}
	if rep.CurrentSelection == nil || rep.CurrentSelection.AppliesTo != "2020-07" ||
		!reflect.DeepEqual(rep.CurrentSelection.Holdings, []string{"C"}) || rep.CurrentSelection.Scores[0] != "30.00" {
		t.Fatalf("current %+v", rep.CurrentSelection)
	}
	if p := period(t, rep, "train"); p.Months != 1 || p.Range != "2020-03 .. 2020-03" {
		t.Fatalf("train %+v", p)
	}
	if p := period(t, rep, "test"); p.Months != 2 {
		t.Fatalf("test months %d", p.Months)
	}
}

func TestRotationCosts(t *testing.T) {
	p := rotParams()
	p.CostBps = "100"
	rep, err := ComputeRotation(rotHist(), nil, p, false)
	if err != nil {
		t.Fatal(err)
	}
	// (1 - 0.01) × (1 + 0.30 - 0.02) × 1 = 1.2672.
	if got := period(t, rep, "all").Strategy.CumulativePct; got != "26.72" {
		t.Fatalf("cumulative with costs %s", got)
	}
}

func TestRotationTiesAndAbsoluteFilter(t *testing.T) {
	p := rotParams()
	p.Top = 2
	rep, _ := ComputeRotation(rotHist(), nil, p, true)
	// 2020-03: B 44%, then A and C tie at 0% → A by name.
	if h := rep.Months[0].Holdings; !reflect.DeepEqual(h, []string{"B", "A"}) {
		t.Fatalf("tie break %v", h)
	}
	p.Absolute = true
	rep, _ = ComputeRotation(rotHist(), nil, p, true)
	if m := rep.Months[0]; !reflect.DeepEqual(m.Holdings, []string{"B"}) || m.CashSlots != 1 {
		t.Fatalf("absolute filter %+v", m)
	}
}

func TestRotationUniverseMembership(t *testing.T) {
	spans := map[string][]UniverseSpan{
		"A": {{"A", "2020-01", ""}},
		"B": {{"B", "2020-01", "2020-03"}}, // leaves the index after 2020-03
		"C": {{"C", "2020-04", ""}},        // joins in 2020-04
		"D": {{"D", "2020-01", ""}},        // no price history
	}
	rep, err := ComputeRotation(rotHist(), spans, rotParams(), true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Months[0].Eligible != 2 || rep.Months[1].Eligible != 2 {
		t.Fatalf("eligible %d %d", rep.Months[0].Eligible, rep.Months[1].Eligible)
	}
	found := false
	for _, s := range rep.Skipped {
		if s.Ticker == "D" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing member not reported: %v", rep.Skipped)
	}
}

func TestRotationValidation(t *testing.T) {
	for _, p := range []RotationParams{
		{Top: 0, Lookback: 2, CostBps: "0", From: "2020-01", Split: "2020-03"},
		{Top: 1, Lookback: 2, Skip: 2, CostBps: "0", From: "2020-01", Split: "2020-03"},
		{Top: 1, Lookback: 2, CostBps: "-1", From: "2020-01", Split: "2020-03"},
		{Top: 1, Lookback: 2, CostBps: "0", From: "2020-03", Split: "2020-01"},
	} {
		if _, err := ComputeRotation(rotHist(), nil, p, false); err == nil {
			t.Fatalf("params %+v must fail", p)
		}
	}
}

func TestParseUniverse(t *testing.T) {
	u, err := ParseUniverse(strings.NewReader("ticker,from,to\naapl,2018-01,\nXYZ,2018-01,2020-06\nXYZ,2022-01\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(u["AAPL"]) != 1 || len(u["XYZ"]) != 2 || u["XYZ"][0].To != "2020-06" {
		t.Fatalf("parsed %+v", u)
	}
	for _, bad := range []string{"AAPL\n", "AAPL,2018-13\n", "AAPL,2020-01,2019-01\n", "ticker,from,to\n"} {
		if _, err := ParseUniverse(strings.NewReader(bad)); err == nil {
			t.Fatalf("%q must fail", bad)
		}
	}
}

func TestRunRotationEndToEnd(t *testing.T) {
	dir := t.TempDir()
	for name, obs := range rotHist() {
		for i := range obs {
			obs[i].Raw = obs[i].Close.RatString() // integer closes
		}
		if err := os.WriteFile(filepath.Join(dir, name+".csv"), renderStore(obs), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var a, b bytes.Buffer
	args := []string{"-dir", dir, "-top", "1", "-lookback", "2", "-skip", "0", "-from", "2020-01", "-split", "2020-03"}
	if err := runRotation(args, &a); err != nil {
		t.Fatal(err)
	}
	if err := runRotation(args, &b); err != nil || !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatalf("not deterministic: %v", err)
	}
	var rep RotationReport
	if err := json.Unmarshal(a.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if period(t, rep, "all").Strategy.CumulativePct != "30.00" {
		t.Fatal("end-to-end mismatch")
	}
}
