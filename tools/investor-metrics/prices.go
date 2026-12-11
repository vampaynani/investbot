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
)

// Stored price histories live outside the repo's tracked files, one CSV per
// ticker, in a canonical form: header "Date,Close", ISO dates (yyyy-mm-dd),
// ascending, one row per date, closes exactly as supplied. `prices` merges a
// new export into the store (upsert by date); `tsmom -ticker` reads it.

const defaultPricesDir = "../../.investor_prices"

// stdin is where `prices -file -` reads pasted values; tests replace it.
var stdin io.Reader = os.Stdin

const maxReportedUpdates = 20

type PricesReport struct {
	Ticker       string        `json:"ticker"`
	File         string        `json:"file"`
	RowsBefore   int           `json:"rows_before"`
	RowsAfter    int           `json:"rows_after"`
	FirstDate    string        `json:"first_date"`
	LastDate     string        `json:"last_date"`
	Added        int           `json:"added"`
	Updated      int           `json:"updated"`
	Unchanged    int           `json:"unchanged"`
	Written      bool          `json:"written"`
	UpdatedDates []PriceChange `json:"updated_dates,omitempty"`
	Notes        []string      `json:"notes"`
}

type PriceChange struct {
	Date string `json:"date"`
	Old  string `json:"old_close"`
	New  string `json:"new_close"`
}

func normalizeTicker(t string) (string, error) {
	t = strings.ToUpper(strings.TrimSpace(t))
	if t == "" {
		return "", errors.New("ticker is required")
	}
	for _, r := range t {
		if !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-') {
			return "", fmt.Errorf("ticker %q may only contain letters, digits, '.' and '-'", t)
		}
	}
	return t, nil
}

func storedPricesPath(dir, ticker string) (string, error) {
	t, err := normalizeTicker(ticker)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, t+".csv"), nil
}

func readStore(path string) ([]Observation, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseTSMOMCSV(f)
}

// MergePrices upserts incoming into stored by calendar date and returns the
// canonical result, the report counts, and whether the stored bytes change.
func MergePrices(stored, incoming []Observation) ([]Observation, PricesReport, error) {
	var rep PricesReport
	rep.Notes = []string{}
	seen := map[string]bool{}
	for _, o := range incoming {
		k := o.Date.Format("2006-01-02")
		if seen[k] {
			return nil, rep, fmt.Errorf("duplicate date %s in the new file", k)
		}
		seen[k] = true
	}
	byDate := map[string]Observation{}
	for _, o := range stored {
		byDate[o.Date.Format("2006-01-02")] = o
	}
	rep.RowsBefore = len(byDate)
	for _, o := range incoming {
		k := o.Date.Format("2006-01-02")
		old, exists := byDate[k]
		switch {
		case !exists:
			rep.Added++
		case old.Close.Cmp(o.Close) == 0:
			rep.Unchanged++
			continue
		default:
			rep.Updated++
			if len(rep.UpdatedDates) < maxReportedUpdates {
				rep.UpdatedDates = append(rep.UpdatedDates, PriceChange{Date: k, Old: old.Raw, New: o.Raw})
			}
		}
		byDate[k] = o
	}
	out := make([]Observation, 0, len(byDate))
	for _, o := range byDate {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date.Before(out[j].Date) })
	rep.RowsAfter = len(out)
	if len(out) > 0 {
		rep.FirstDate = out[0].Date.Format("2006-01-02")
		rep.LastDate = out[len(out)-1].Date.Format("2006-01-02")
	}
	if rep.Updated > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d existing date(s) changed value: the source may have revised or re-adjusted past closes (split/dividend adjustment); review updated_dates before relying on the history", rep.Updated))
	}
	return out, rep, nil
}

func renderStore(obs []Observation) []byte {
	var b strings.Builder
	b.WriteString("Date,Close\n")
	for _, o := range obs {
		b.WriteString(o.Date.Format("2006-01-02") + "," + o.Raw + "\n")
	}
	return []byte(b.String())
}

func runPrices(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("prices", flag.ContinueOnError)
	ticker := fs.String("ticker", "", "exchange symbol of the asset (e.g. AAPL)")
	file := fs.String("file", "", "table to merge: a CSV/TSV file, or - to read pasted values from standard input (Date and Close columns; dd/mm/yyyy or yyyy-mm-dd)")
	dir := fs.String("dir", defaultPricesDir, "directory holding stored price histories")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *ticker == "" || *file == "" {
		return errors.New("usage: investor-metrics prices -ticker AAPL -file export.csv|- [-dir ../../.investor_prices]")
	}
	path, err := storedPricesPath(*dir, *ticker)
	if err != nil {
		return err
	}
	var in io.Reader = stdin
	if *file != "-" {
		f, err := os.Open(*file)
		if err != nil {
			return err
		}
		defer f.Close()
		in = f
	}
	incoming, err := ParseTSMOMCSV(in)
	if err != nil {
		return fmt.Errorf("%s: %w", *file, err)
	}
	stored, err := readStore(path)
	if err != nil {
		return fmt.Errorf("existing store %s: %w", path, err)
	}
	merged, rep, err := MergePrices(stored, incoming)
	if err != nil {
		return err
	}
	rep.Ticker, _ = normalizeTicker(*ticker)
	rep.File = path

	content := renderStore(merged)
	current, readErr := os.ReadFile(path)
	if readErr != nil || string(current) != string(content) {
		if err := os.MkdirAll(*dir, 0o755); err != nil {
			return err
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, content, 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			return err
		}
		rep.Written = true
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}
