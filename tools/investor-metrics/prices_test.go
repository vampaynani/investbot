package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runPricesJSON(t *testing.T, args ...string) PricesReport {
	t.Helper()
	var out bytes.Buffer
	if err := runPrices(args, &out); err != nil {
		t.Fatal(err)
	}
	var rep PricesReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestParseISODatesWithTime(t *testing.T) {
	obs, err := ParseTSMOMCSV(strings.NewReader("Date,Close\n2025-10-01 16:00:00,100.5\n2025-10-02,101\n"))
	if err != nil || len(obs) != 2 || obs[0].Date.Format("2006-01-02") != "2025-10-01" || obs[0].Raw != "100.5" {
		t.Fatalf("obs=%+v err=%v", obs, err)
	}
}

func TestPricesCreateMergeAndIdempotence(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "a.csv")
	writeFile(t, first, "Date,Close\n2025-10-31,100\n2025-11-28,102.50\n")
	store := filepath.Join(dir, "store")

	rep := runPricesJSON(t, "-ticker", "aapl", "-file", first, "-dir", store)
	if rep.Ticker != "AAPL" || rep.Added != 2 || rep.RowsAfter != 2 || !rep.Written {
		t.Fatalf("create: %+v", rep)
	}
	got, _ := os.ReadFile(filepath.Join(store, "AAPL.csv"))
	if string(got) != "Date,Close\n2025-10-31,100\n2025-11-28,102.50\n" {
		t.Fatalf("store = %q", got)
	}

	// Same file again: nothing changes and the file is not rewritten.
	rep = runPricesJSON(t, "-ticker", "AAPL", "-file", first, "-dir", store)
	if rep.Added != 0 || rep.Updated != 0 || rep.Unchanged != 2 || rep.Written {
		t.Fatalf("idempotent: %+v", rep)
	}

	// An update: one new date in dd/mm/yyyy, one revised value, one repeated.
	second := filepath.Join(dir, "b.csv")
	writeFile(t, second, "Date,Close\n28/11/2025,103\n31/12/2025,110\n31/10/2025,100\n")
	rep = runPricesJSON(t, "-ticker", "AAPL", "-file", second, "-dir", store)
	if rep.Added != 1 || rep.Updated != 1 || rep.Unchanged != 1 || rep.RowsAfter != 3 || rep.LastDate != "2025-12-31" || !rep.Written {
		t.Fatalf("merge: %+v", rep)
	}
	if len(rep.UpdatedDates) != 1 || rep.UpdatedDates[0].Old != "102.50" || rep.UpdatedDates[0].New != "103" || len(rep.Notes) == 0 {
		t.Fatalf("updated dates/notes: %+v", rep)
	}
	got, _ = os.ReadFile(filepath.Join(store, "AAPL.csv"))
	if string(got) != "Date,Close\n2025-10-31,100\n2025-11-28,103\n2025-12-31,110\n" {
		t.Fatalf("store = %q", got)
	}
}

func TestPricesRejectsBadInputWithoutTouchingStore(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "store")
	good := filepath.Join(dir, "g.csv")
	writeFile(t, good, "Date,Close\n2025-10-31,100\n")
	runPricesJSON(t, "-ticker", "X", "-file", good, "-dir", store)
	before, _ := os.ReadFile(filepath.Join(store, "X.csv"))

	for name, content := range map[string]string{
		"us dates":  "Date,Close\n11/30/2025,100\n",
		"duplicate": "Date,Close\n2025-11-28,1\n2025-11-28,2\n",
		"bad close": "Date,Close\n2025-11-28,abc\n",
	} {
		bad := filepath.Join(dir, "bad.csv")
		writeFile(t, bad, content)
		if err := runPrices([]string{"-ticker", "X", "-file", bad, "-dir", store}, &bytes.Buffer{}); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	after, _ := os.ReadFile(filepath.Join(store, "X.csv"))
	if string(before) != string(after) {
		t.Fatal("a rejected import modified the store")
	}
	if err := runPrices([]string{"-ticker", "../x", "-file", good, "-dir", store}, &bytes.Buffer{}); err == nil {
		t.Error("path-like ticker must be rejected")
	}
}

func TestTSMOMFromStoredTicker(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("Date,Close\n")
	for _, o := range monthEnds(2025, 1, tsmomCloses) {
		b.WriteString(o.Date.Format("2006-01-02") + "," + o.Close.FloatString(2) + "\n")
	}
	src := filepath.Join(dir, "src.csv")
	writeFile(t, src, b.String())
	store := filepath.Join(dir, "store")
	runPricesJSON(t, "-ticker", "AAPL", "-file", src, "-dir", store)

	var out bytes.Buffer
	if err := runTSMOM([]string{"-ticker", "aapl", "-dir", store}, &out); err != nil {
		t.Fatal(err)
	}
	var rep TSMOMReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || rep.Rule == nil || rep.Rule.CumulativeReturnPct != "-1.50" {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if err := runTSMOM([]string{"-ticker", "NOPE", "-dir", store}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "prices -ticker NOPE") {
		t.Fatalf("missing store error = %v", err)
	}
	if err := runTSMOM([]string{"-ticker", "AAPL", "-file", src}, &bytes.Buffer{}); err == nil {
		t.Fatal("-ticker and -file together must error")
	}
}

func TestPastedTablesFromSpreadsheets(t *testing.T) {
	cases := map[string]string{
		"tab":        "Date\tClose\n2025-10-31 16:00:00\t100\n2025-11-28 16:00:00\t102.5\n",
		"semicolon":  "Date;Close\n2025-10-31;100\n2025-11-28;102.5\n",
		"headerless": "2025-10-31\t100\n2025-11-28\t102.5\n",
		"crlf":       "Date,Close\r\n31/10/2025,100\r\n28/11/2025,102.5\r\n",
	}
	for name, paste := range cases {
		dir := t.TempDir()
		stdin = strings.NewReader(paste)
		var out bytes.Buffer
		if err := runPrices([]string{"-ticker", "AAPL", "-file", "-", "-dir", dir}, &out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, _ := os.ReadFile(filepath.Join(dir, "AAPL.csv"))
		if string(got) != "Date,Close\n2025-10-31,100\n2025-11-28,102.5\n" {
			t.Errorf("%s: store = %q", name, got)
		}
	}
	stdin = os.Stdin
}

func TestPastedLocaleDecimalCommaIsRejected(t *testing.T) {
	stdin = strings.NewReader("Date\tClose\n2025-10-31\t1.234,56\n")
	defer func() { stdin = os.Stdin }()
	if err := runPrices([]string{"-ticker", "AAPL", "-file", "-", "-dir", t.TempDir()}, &bytes.Buffer{}); err == nil {
		t.Fatal("decimal-comma values must be rejected, not guessed")
	}
}

func TestPastedSpaceSeparatedUnpaddedDatesWithTime(t *testing.T) {
	paste := "Date    Close\n1/11/2024 16:00:00    135.4\n27/11/2026 13:05:00    150.72\n4/12/2026 16:00:00    138.81\n"
	dir := t.TempDir()
	stdin = strings.NewReader(paste)
	defer func() { stdin = os.Stdin }()
	if err := runPrices([]string{"-ticker", "NVDA", "-file", "-", "-dir", dir}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "NVDA.csv"))
	if string(got) != "Date,Close\n2024-11-01,135.4\n2026-11-27,150.72\n2026-12-04,138.81\n" {
		t.Fatalf("store = %q", got)
	}
	// Month/day inputs that cannot be dd/mm are still rejected.
	stdin = strings.NewReader("Date    Close\n11/30/2024 16:00:00    1\n")
	if err := runPrices([]string{"-ticker", "NVDA", "-file", "-", "-dir", dir}, &bytes.Buffer{}); err == nil {
		t.Fatal("mm/dd dates must be rejected")
	}
}
