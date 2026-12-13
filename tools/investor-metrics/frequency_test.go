package main

import (
	"math/big"
	"strings"
	"testing"
)

// fridays builds weekly observations on consecutive Fridays from start.
func fridays(start string, closes []string) []Observation {
	d := day(start)
	var obs []Observation
	for _, c := range closes {
		r, ok := parseDecimal(c)
		if !ok {
			panic(c)
		}
		obs = append(obs, Observation{Date: d, Close: r, Raw: c})
		d = d.AddDate(0, 0, 7)
	}
	return obs
}

func weeklyHist() map[string][]Observation {
	return map[string][]Observation{
		"A": fridays("2020-01-03", strings.Fields("100 100 100 100 100 100")),
		"B": fridays("2020-01-03", strings.Fields("100 120 144 144 144 144")),
		"C": fridays("2020-01-03", strings.Fields("100 100 100 130 169 169")),
	}
}

func freqParams() FrequencyParams {
	return FrequencyParams{Top: 1, LookbackWeeks: 2, SkipWeeks: 0, LookbackMonths: 12, SkipMonths: 1, From: "2019-12", Split: "2020-01", CostsBps: []string{"0"}}
}

func TestWeekKey(t *testing.T) {
	for _, c := range []struct {
		d    string
		want int
	}{{"1970-01-05", 0}, {"1970-01-11", 0}, {"1970-01-12", 1}, {"1970-01-04", -1}, {"1969-12-29", -1}, {"1969-12-28", -2}} {
		if got := weekKey(day(c.d)); got != c.want {
			t.Fatalf("%s: got %d want %d", c.d, got, c.want)
		}
	}
	if weekFriday(weekKey(day("2026-12-01"))) != "2026-12-04" {
		t.Fatal("weekFriday")
	}
}

func TestWeeklySeriesDropsInProgressWeek(t *testing.T) {
	h := weeklyHist()
	h["D"] = append(fridays("2020-01-03", strings.Fields("10 11")), Observation{Date: day("2020-01-15"), Close: mustRat("12"), Raw: "12"})
	series, _, _, dropped := buildWeeklySeries(h)
	for _, s := range series {
		if s.ticker == "D" && len(s.close) != 2 {
			t.Fatalf("D weeks %d", len(s.close))
		}
	}
	if len(dropped) != 1 || !strings.HasPrefix(dropped[0], "D ") {
		t.Fatalf("dropped %v", dropped)
	}
}

func mustRat(s string) *big.Rat { r, _ := parseDecimal(s); return r }

// Weekly step 1 on the same numbers as the monthly rotation test gives the same result.
func TestFrequencyWeeklyMatchesHandCheck(t *testing.T) {
	rep, err := ComputeFrequency(weeklyHist(), freqParams(), []int{1, 2}, true)
	if err != nil {
		t.Fatal(err)
	}
	weekly := rep.Results[0]
	var all FreqPeriod
	for _, p := range weekly.Offsets[0].Periods {
		if p.Name == "all" {
			all = p
		}
	}
	if all.Steps != 3 || all.Strategy.CumulativePct != "30.00" || all.Bench.CumulativePct != "21.00" {
		t.Fatalf("weekly all %+v %+v", all, all.Strategy)
	}
	if rep.Results[1].Frequency != "biweekly" || len(rep.Results[1].Offsets) != 2 {
		t.Fatalf("biweekly offsets %d", len(rep.Results[1].Offsets))
	}
	// Too little data for the 12-1 monthly reference: reported as a note, not an error.
	if len(rep.Results) != 2 || len(rep.Notes) < 2 {
		t.Fatalf("results %d notes %v", len(rep.Results), rep.Notes)
	}
}

func TestFrequencyValidation(t *testing.T) {
	bad := []FrequencyParams{freqParams(), freqParams(), freqParams(), freqParams()}
	bad[0].Top = 0
	bad[1].SkipWeeks = 2
	bad[2].CostsBps = []string{"-5"}
	bad[3].From = "2020-02"
	for _, p := range bad {
		if _, err := ComputeFrequency(weeklyHist(), p, []int{1}, false); err == nil {
			t.Fatalf("%+v must fail", p)
		}
	}
	if _, err := ComputeFrequency(weeklyHist(), freqParams(), []int{0}, false); err == nil {
		t.Fatal("step 0 must fail")
	}
}
