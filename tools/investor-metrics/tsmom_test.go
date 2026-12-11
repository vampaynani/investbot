package main

import (
	"bytes"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// monthEnds builds one observation per month starting at (year, month), each
// dated on the last weekday of its month, with the given closes.
func monthEnds(year int, month time.Month, closes []string) []Observation {
	var obs []Observation
	for i, c := range closes {
		d := time.Date(year, month+time.Month(i)+1, 0, 0, 0, 0, 0, time.UTC)
		for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			d = d.AddDate(0, 0, -1)
		}
		r, ok := parseDecimal(c)
		if !ok {
			panic("bad decimal " + c)
		}
		obs = append(obs, Observation{Date: d, Close: r})
	}
	return obs
}

var tsmomCloses = strings.Fields("100 102 101 105 107 106 110 112 111 115 118 117 120 123 121 130 128 133 131")

func TestTSMOMKnownSeries(t *testing.T) {
	// Expected values were computed independently with Python fractions.
	rep, err := ComputeTSMOM(monthEnds(2025, time.January, tsmomCloses))
	if err != nil || rep.Status != "ok" {
		t.Fatalf("status=%s reasons=%v err=%v", rep.Status, rep.Reasons, err)
	}
	type want struct{ month, r, d, sig, next string }
	wants := []want{
		{"2026-02", "14.71", "-3.29", "FUERA", "-1.63"},
		{"2026-03", "18.81", "4.11", "FUERA", "7.44"},
		{"2026-04", "17.14", "-1.67", "FUERA", "-1.54"},
		{"2026-05", "13.08", "-4.06", "FUERA", "3.91"},
		{"2026-06", "22.64", "9.56", "LARGO", "-1.50"},
		{"2026-07", "16.36", "-6.28", "FUERA", ""},
	}
	if len(rep.Rows) != len(wants) {
		t.Fatalf("rows = %d, want %d", len(rep.Rows), len(wants))
	}
	for i, w := range wants {
		got := rep.Rows[i]
		if got.DecisionMonth != w.month || got.RPct != w.r || got.DeltaR != w.d || got.Signal != w.sig || got.NextReturnPct != w.next {
			t.Errorf("row %d = %+v, want %+v", i, got, w)
		}
	}
	if rep.Rule.CumulativeReturnPct != "-1.50" || rep.BuyAndHold.CumulativeReturnPct != "6.50" {
		t.Errorf("rule=%s buy&hold=%s", rep.Rule.CumulativeReturnPct, rep.BuyAndHold.CumulativeReturnPct)
	}
	if rep.Rule.Months != 5 || rep.Rule.LongMonths != 1 {
		t.Errorf("rule months=%d long=%d", rep.Rule.Months, rep.Rule.LongMonths)
	}
	if rep.Current == nil || rep.Current.DecisionMonth != "2026-07" || rep.Current.AppliesTo != "2026-08" || rep.Current.Signal != "FUERA" {
		t.Errorf("current = %+v", rep.Current)
	}
}

func TestTSMOMThresholdIsExact(t *testing.T) {
	// R(t-1)=0 and R(t)=5.5 exactly at t=13 → ΔR = 5.5, which is not > 5.5.
	build := func(c11 string) []Observation {
		c := make([]string, 15)
		for i := range c {
			c[i] = "100"
		}
		c[11] = c11
		return monthEnds(2025, time.January, c)
	}
	rep, err := ComputeTSMOM(build("105.5"))
	if err != nil || rep.Rows[0].DeltaR != "5.50" || rep.Rows[0].Signal != "FUERA" {
		t.Fatalf("at threshold: %+v err=%v", rep.Rows, err)
	}
	rep, _ = ComputeTSMOM(build("105.51"))
	if rep.Rows[0].Signal != "LARGO" {
		t.Fatalf("just above threshold: %+v", rep.Rows[0])
	}
	// 5.504 displays as 5.50 but is above the threshold: comparison is exact.
	rep, _ = ComputeTSMOM(build("105.504"))
	if rep.Rows[0].DeltaR != "5.50" || rep.Rows[0].Signal != "LARGO" {
		t.Fatalf("rounded display must not affect the signal: %+v", rep.Rows[0])
	}
}

func TestTSMOMExcludesIncompleteMonth(t *testing.T) {
	obs := monthEnds(2025, time.January, tsmomCloses)
	// Replace the last month's observation with a mid-month date.
	last := &obs[len(obs)-1]
	last.Date = time.Date(2026, time.July, 15, 0, 0, 0, 0, time.UTC)
	rep, err := ComputeTSMOM(obs)
	if err != nil || rep.Status != "ok" {
		t.Fatalf("status=%s err=%v", rep.Status, err)
	}
	if rep.ExcludedMonth != "2026-07" || rep.MonthsUsed != 18 {
		t.Fatalf("excluded=%q months=%d", rep.ExcludedMonth, rep.MonthsUsed)
	}
	if got := rep.Rows[len(rep.Rows)-1].DecisionMonth; got != "2026-06" {
		t.Fatalf("last decision month = %s", got)
	}
	if rep.Current == nil || rep.Current.DecisionMonth != "2026-06" || rep.Current.AppliesTo != "2026-07" {
		t.Fatalf("current = %+v", rep.Current)
	}
}

func TestTSMOMDailyDataUsesLastObservationOfMonth(t *testing.T) {
	obs := monthEnds(2025, time.January, tsmomCloses)
	// Add an earlier mid-month row with a wildly different close in every month.
	var withDaily []Observation
	for _, o := range obs {
		withDaily = append(withDaily, Observation{Date: o.Date.AddDate(0, 0, -7), Close: big.NewRat(1, 1)}, o)
	}
	a, _ := ComputeTSMOM(obs)
	b, err := ComputeTSMOM(withDaily)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Rows, b.Rows) {
		t.Fatal("extra intra-month rows changed the result")
	}
}

func TestTSMOMMissingMonthStops(t *testing.T) {
	obs := monthEnds(2025, time.January, tsmomCloses)
	obs = append(obs[:5], obs[6:]...) // drop 2025-06
	rep, err := ComputeTSMOM(obs)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != "unavailable" || len(rep.Rows) != 0 || rep.Rule != nil {
		t.Fatalf("report = %+v", rep)
	}
	if !strings.Contains(strings.Join(rep.Reasons, " "), "2025-06") {
		t.Fatalf("reasons = %v", rep.Reasons)
	}
}

func TestTSMOMTooShort(t *testing.T) {
	rep, _ := ComputeTSMOM(monthEnds(2025, time.January, tsmomCloses[:13]))
	if rep.Status != "unavailable" {
		t.Fatalf("status = %s", rep.Status)
	}
}

func TestTSMOMDeterministicAndUnsortedInput(t *testing.T) {
	obs := monthEnds(2025, time.January, tsmomCloses)
	rev := make([]Observation, len(obs))
	for i, o := range obs {
		rev[len(obs)-1-i] = o
	}
	a, _ := ComputeTSMOM(obs)
	b, _ := ComputeTSMOM(rev)
	c, _ := ComputeTSMOM(obs)
	if !reflect.DeepEqual(a.Rows, b.Rows) || !reflect.DeepEqual(a, c) {
		t.Fatal("same inputs produced different outputs")
	}
	if len(b.Notes) == 0 {
		t.Fatal("unsorted input must be noted")
	}
}

func TestTSMOMDuplicateDateIsError(t *testing.T) {
	obs := monthEnds(2025, time.January, tsmomCloses)
	obs = append(obs, obs[len(obs)-1])
	if _, err := ComputeTSMOM(obs); err == nil {
		t.Fatal("expected duplicate-date error")
	}
}

func TestFmtSigned2(t *testing.T) {
	cases := map[string]string{"1/200": "0.01", "-1/200": "-0.01", "-1/300": "0.00", "5/2": "2.50", "-7/3": "-2.33", "0/1": "0.00"}
	for in, want := range cases {
		r, _ := new(big.Rat).SetString(in)
		if got := fmtSigned2(r); got != want {
			t.Errorf("fmtSigned2(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestParseTSMOMCSV(t *testing.T) {
	good := "\ufeffDate,Close,Volume\n31/01/2025,100.5,10\n28/02/2025,101,11\n"
	obs, err := ParseTSMOMCSV(strings.NewReader(good))
	if err != nil || len(obs) != 2 || obs[0].Date.Format("2006-01-02") != "2025-01-31" || obs[0].Close.FloatString(1) != "100.5" {
		t.Fatalf("obs=%+v err=%v", obs, err)
	}
	for name, bad := range map[string]string{
		"us date":     "Date,Close\n01/31/2025,100\n",
		"ambiguous":   "Date,Close\n01/02/2025,100\n03/02/2025,101\n",
		"bad iso":     "Date,Close\n2025-13-01,100\n",
		"comma close": "Date,Close\n31/01/2025,\"1,000.5\"\n",
		"zero close":  "Date,Close\n31/01/2025,0\n",
		"no close":    "Date,Price\n31/01/2025,100\n",
		"empty":       "Date,Close\n",
	} {
		if _, err := ParseTSMOMCSV(strings.NewReader(bad)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestRunTSMOMEndToEnd(t *testing.T) {
	var csvText strings.Builder
	csvText.WriteString("Date,Close\n")
	for _, o := range monthEnds(2025, time.January, tsmomCloses) {
		csvText.WriteString(o.Date.Format("02/01/2006") + "," + o.Close.FloatString(2) + "\n")
	}
	path := filepath.Join(t.TempDir(), "p.csv")
	if err := os.WriteFile(path, []byte(csvText.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	var out1, out2 bytes.Buffer
	if err := runTSMOM([]string{"-file", path}, &out1); err != nil {
		t.Fatal(err)
	}
	_ = runTSMOM([]string{"-file", path}, &out2)
	if !bytes.Equal(out1.Bytes(), out2.Bytes()) {
		t.Fatal("output is not byte-identical across runs")
	}
	var rep TSMOMReport
	if err := json.Unmarshal(out1.Bytes(), &rep); err != nil || rep.Rule == nil || rep.Rule.CumulativeReturnPct != "-1.50" {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if err := runTSMOM(nil, &out1); err == nil {
		t.Fatal("missing -file must error")
	}
}
