package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "weights" {
		if err := runWeights(os.Args[2:], time.Now().UTC(), os.Stdout); err != nil {
			fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "prices" {
		if err := runPrices(os.Args[2:], os.Stdout); err != nil {
			fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "tsmom" {
		if err := runTSMOM(os.Args[2:], os.Stdout); err != nil {
			fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "momentum-frequency" {
		if err := runFrequency(os.Args[2:], os.Stdout); err != nil {
			fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "momentum-plan" {
		if err := runMomentumPlan(os.Args[2:], time.Now().UTC(), os.Stdout); err != nil {
			fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "momentum-rotation" {
		if err := runRotation(os.Args[2:], os.Stdout); err != nil {
			fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "tsmom-sweep" {
		if err := runSweep(os.Args[2:], os.Stdout); err != nil {
			fatal(err)
		}
		return
	}
	inputPath := flag.String("input", "", "path to an assumptions JSON file")
	maxPriceAge := flag.Duration("max-price-age", 24*time.Hour, "reject a quote whose price.as_of is older than this")
	flag.Parse()
	if *inputPath == "" {
		fmt.Fprintln(os.Stderr, "usage: investor-metrics -input assumptions.json [-max-price-age 24h]")
		os.Exit(2)
	}

	file, err := os.Open(*inputPath)
	if err != nil {
		fatal(err)
	}
	defer file.Close()

	var in Input
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		fatal(fmt.Errorf("decode input: %w", err))
	}
	if err := ensureEOF(decoder); err != nil {
		fatal(err)
	}

	result, err := Calculate(in, Options{Now: time.Now().UTC(), MaxPriceAge: *maxPriceAge})
	if err != nil {
		fatal(err)
	}

	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(result); err != nil {
		fatal(err)
	}
}

func ensureEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("input must contain exactly one JSON value")
		}
		return fmt.Errorf("read trailing input: %w", err)
	}
	return nil
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "investor-metrics:", err)
	os.Exit(1)
}
