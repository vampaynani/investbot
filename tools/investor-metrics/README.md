# Investor Metrics (Go)

Deterministic scenario arithmetic for the evaluator. From supplied inputs it computes the current per-share multiple, three- and five-year scenario returns (price and total), annualized figures, scenario asymmetry, optional probability-weighted returns, a growth/multiple sensitivity grid, and reverse-valuation growth requirements.

It does **not** make a `Buy`/`Hold`/`Sell` recommendation, does not assign a valuation level, does not verify sources, and does not claim its assumptions are forecasts.

When capex conversion is material to the thesis, one input may also include exactly two optional `synthetic_fcf_bases` (e.g. `partial_conversion` and `strong_conversion`). Each entry contains a name, an explicitly normalized/synthetic `financial_base`, and its own conservative/base/optimistic scenarios. The same run returns `synthetic_fcf_results` with current implied P/FCF, 3-/5-year scenarios, asymmetry, sensitivity, and reverse-valuation results for each alternative, alongside the primary scenario output. These are supplemental hypotheses and must never be confused with reported FCF or replace the primary evidence-based valuation.

## Portfolio weights

`investor-metrics weights` computes `weight_pct` for `.investor_portfolio/positions.json`, used by `/investor-portfolio` on every update.

```sh
go run . weights -file ../../.investor_portfolio/positions.json            # report only
go run . weights -file ../../.investor_portfolio/positions.json -write     # also write weight_pct
go run . weights -file ... -write -base USD -fx MXN=0.054                  # mixed currencies
```

- Weight = `shares × price` ÷ sum of `shares × price` over the listed positions × 100, in exact decimal arithmetic (no floats), rounded half up to 2 decimals. Same file and date give byte-identical output; a second `-write` is a no-op. Rounded weights may sum to 100.00 ± 0.01.
- Quotes (`price`, `price_as_of`) must already be in the file, verified by the caller. The program is offline. It rejects a quote older than `-max-price-age-days` (default 3, which covers a weekend) or dated in the future.
- If any quote is missing, stale, or future-dated, or currencies are mixed without `-base` and an `-fx` rate for each other currency, no weight can be trusted: every `weight_pct` is written as `null`, the output is `status: "unavailable"` with the reasons, and the exit code is 0. A malformed file (unknown field, bad decimal, duplicate listing, unsupported schema) exits 1 and writes nothing.
- Weights are over the listed positions only; with `coverage: partial` they are not weights of the whole portfolio.

## Stored price histories

`investor-metrics prices` keeps one price history per ticker in `.investor_prices/<TICKER>.csv` (git-ignored), so a CSV export only has to be supplied again when the history needs refreshing.

```sh
go run . prices -ticker AAPL -file ~/Downloads/aapl.csv     # create or update from a file
go run . prices -ticker AAPL -file - <<'EOF'                # or paste the values on standard input
Date	Close
2026-12-10	341.43
EOF
go run . tsmom -ticker AAPL                                   # use the stored history
```

- Pasted values (`-file -`) are read from standard input. The separator is detected from the first line: tab (what copying a range out of Google Sheets or Excel produces), semicolon, comma, or runs of spaces (a pasted table whose tabs became spaces; the close is the last token and the date, with an optional time, is everything before it). Dates may be unpadded (`1/11/2024`). The header row may be omitted when there are exactly two columns (date, close). Values with a decimal comma or thousands separators (`1.234,56`) are rejected, not guessed.
- Input CSV: `Date` and `Close` columns; other columns are ignored. Dates may be `dd/mm/yyyy` or ISO `yyyy-mm-dd` (an optional time is dropped). Slash dates that cannot be proven to be dd/mm/yyyy (for example a US-locale `mm/dd/yyyy` export, or a file with no day above 12) are rejected rather than guessed; export dates as `yyyy-mm-dd` to avoid it. `Close` is a positive plain decimal, split-adjusted by the caller.
- The store is canonical: `Date,Close`, ISO dates ascending, one row per date, closes exactly as supplied. A new file is merged by date: new dates are added, a repeated date with a different close replaces the stored one, and identical rows are left alone. The output lists counts and any changed dates; a changed past close may mean the source re-adjusted history (split or dividend), so review it before trusting the signal.
- Merging the same file twice is a no-op and does not rewrite the store. A file with a bad row or a duplicate date is rejected and leaves the store untouched.
- Avoid including an intraday row for the current day when it is also the month's last weekday: it would be taken as that month's close.
- `-dir` overrides the store directory (default `../../.investor_prices`).

## Time-series momentum (TSMOM)

`investor-metrics tsmom` applies a fixed momentum rule to one asset's price history, used by the `investor-tsmom` agent.

```sh
go run . tsmom -file prices.csv      # or: tsmom -ticker AAPL for the stored history
```

- Input: a CSV (or the stored history) with `Date` and `Close` columns, daily or weekly. Other columns are ignored. `Close` is a positive plain decimal (`.` separator, no thousands separators).
- Monthly close = last observation of each calendar month. The last month is dropped if its last date is not the last weekday of the month (exchange holidays are not modelled).
- `R(t) = (Close(t-2) / Close(t-12) - 1) × 100`, `ΔR(t) = R(t) - R(t-1)`. Signal `LARGO` for month t+1 if `ΔR(t) > 2`, otherwise `FUERA` (cash); no shorts, no costs, commissions, or taxes.
- Rule result and buy-and-hold are compounded over the same months that have a next-month close. The current signal is the last complete month's, even without a next month.
- Arithmetic is exact (rationals), rounded half away from zero to 2 decimals for display only. The threshold test uses the exact value. The output is byte-identical for the same file.
- Any missing calendar month, fewer than 14 complete months, a bad date, a non-positive close, or a duplicate date stops the run: a missing month gives `status: "unavailable"` with the reasons; malformed input exits 1.

### Barrido de umbral (`tsmom-sweep`)

Herramienta de investigación: repite la regla TSMOM sobre todos los historiales de `.investor_prices/` con una lista de umbrales de ΔR y los separa en entrenamiento y prueba. No cambia el umbral fijo del comando `tsmom`.

```bash
./investor-metrics tsmom-sweep [-dir ../../.investor_prices] [-thresholds -2,0,1,2,3,4,5,5.5,6,8] [-from 2018-01] [-split 2022-06] [-tickers AAPL,NVDA] [-detail]
```

Por umbral y periodo (`train` = `-from`..`-split`, `test` = después de `-split`, `all`) reporta: tickers evaluados (≥24 meses de decisión), cuántos tickers la regla supera a comprar y mantener, costo medio de esperar (cierre del siguiente mes `LARGO` / cierre del mes `FUERA` − 1, agrupado; solo busca el `LARGO` dentro del mismo periodo, y los meses `FUERA` sin `LARGO` posterior se cuentan aparte como `censored_waiting_cases`), tickers con costo ≤ 0, exposición media, retorno acumulado medio y mediano, y drawdown máximo medio de regla y buy-and-hold. Sin tickers válidos, los campos dicen `N/D`. Aritmética exacta, redondeo solo al mostrar. Un umbral elegido sobre datos ya vistos tiene sesgo de selección y de supervivencia.

### Rotación por momentum (`momentum-rotation`)

Backtest de investigación: cada mes ordena los tickers elegibles por `Close(t-skip)/Close(t-lookback) − 1`, compra los `top` con mayor puntaje a partes iguales para el mes siguiente y desempata por nombre. Lo compara contra la cartera equiponderada de todos los elegibles, rebalanceada cada mes. No forma parte de `/investor-evaluate`.

```bash
./investor-metrics momentum-rotation [-dir ../../.investor_prices] [-universe universo.csv] [-top 5] [-lookback 12] [-skip 1] [-absolute] [-cost-bps 0] [-from 2018-01] [-split 2022-06] [-detail]
```

- `-universe`: CSV `ticker,from,to` en `YYYY-MM` (`to` vacío = sigue en el índice). Un ticker solo es elegible en los meses en que pertenecía. Los miembros sin historial se listan en `tickers_skipped`. Sin este archivo el universo son todos los historiales guardados, elegidos con retrospectiva, y el reporte lo advierte: el resultado sobreestima lo que la regla habría ganado.
- `-absolute`: si un seleccionado tiene puntaje ≤ 0 se queda en efectivo (momentum dual).
- `-cost-bps`: costo por unidad de valor operado (compras + ventas; el primer mes compra desde efectivo).
- Reporta entrenamiento, prueba y todo el periodo: retorno acumulado (exacto), anualizado y volatilidad (float64, por las raíces), drawdown máximo y rotación media; y la selección vigente para el mes siguiente.

### Plan mensual de momentum (`momentum-plan`)

Operación mensual de la rotación, usada por `/investor-momentum`. Calcula el mes de reajuste a partir de la fecha UTC: es el último mes cuyo último día hábil (lunes a viernes, sin feriados) ya pasó. Lo compara con `.investor_momentum/state.json` y devuelve `status`:

- `not_due`: ya se registró el plan de ese mes. Da el próximo mes, su fecha de cierre y los días que faltan, sin leer precios.
- `stale_data`: los precios guardados no llegan al cierre del mes de reajuste. Lista los tickers atrasados.
- `due`: lista los candidatos ordenados por momentum (`-pool`, por defecto 10, más los que ya están en el plan) y marca el top N.
- `committed`: con `-commit -holdings T1,...` guarda el plan del mes. Rechaza tickers fuera de la lista, duplicados, más de `-top` o un segundo registro en el mes sin `-force`.

```bash
./investor-metrics momentum-plan [-state ../../.investor_momentum/state.json] [-universe archivo.csv] [-top 5] [-pool 10] [-lookback 12] [-skip 1]
./investor-metrics momentum-plan -commit -holdings MU,KO,...
```

El estado solo guarda mes, fecha y tickers; nunca cantidades. El filtro de fundamentales no está en la herramienta: lo aplica el evaluador antes de `-commit`.

### Frecuencia de reajuste (`momentum-frequency`)

Compara la rotación con reajuste semanal, quincenal y cada 4 semanas sobre cierres semanales (score `Close(w-4)/Close(w-52) − 1`, el mismo horizonte 12-1), más la referencia mensual de calendario de `momentum-rotation`. Para los ciclos de varias semanas corre todas las fases (offsets), porque la semana de inicio cambia el resultado, y resume media, mínimo y máximo por periodo y costo. El drawdown se mide en el camino de cada frecuencia: el mensual oculta caídas dentro del mes que el semanal sí registra.

```bash
./investor-metrics momentum-frequency [-steps 1,2,4] [-costs-bps 0,10,20] [-top 5] [-lookback-weeks 52] [-skip-weeks 4] [-from 2018-01] [-split 2022-06] [-detail]
```

## Folder convention

```
tools/investor-metrics/
├── fixtures/          # verified input assumptions (tracked in git)
│   └── <ticker>_assumptions.json
├── evals/             # dated evaluation outputs (ignored, regenerable)
│   └── <ticker>_eval_YYYYMMDD.json
├── examples/          # synthetic placeholders, not investment data
│   └── sample.json
├── main.go, metrics.go, weights.go, *_test.go
└── go.mod
```

- **`fixtures/`**: inputs de supuestos verificados para una empresa. Son parte del proyecto y se rastrean en git. Un agente o skill que necesite un archivo de entrada para una empresa existente lo lee desde aquí; uno nuevo se crea aquí con nombre `<ticker>_assumptions.json`.
- **`evals/`**: salidas con fecha de corridas de evaluación (escenarios, FCF sintéticos, bases sintéticas). Son resultado regenerable, no se rastrean en git (`tools/investor-metrics/evals/` está en `.gitignore`). Los agentes escriben sus resultados aquí con nombre `<ticker>_eval_YYYYMMDD.json` (o similar con fecha).
- **`examples/`**: placeholders sintéticos, nunca datos de inversión reales.

## Data sources

The program is offline: it reads a JSON file and makes no network requests. You fill in each value from a source you have checked.

- **Fundamentals, U.S. issuers only.** SEC EDGAR filings are the regulatory source for U.S. domestic filers. Use `"source_type": "sec_filing"`, which requires a `filed_at` date and a `source_url` on `sec.gov`. EDGAR does not cover most non-U.S. listings (e.g. `005930.KS`, `WALMEX`, `AMXB`, `CEMEXCPO`, `BIMBOA`, `GCARSOA1`, `KOFUBL`, `TLEVISACPO`, `VOLAR`, `ASURB`). For those, and for any analyst-normalized figure, use `"source_type": "analyst_normalized"`. This requires a `normalization_note` listing every adjustment from the reported figures and a `source_url` for the underlying documents. The filing date is optional.
- **Share price.** Provide a separately verified quote with `as_of` (RFC 3339), `source_url`, and currency. EDGAR is not a quote source. The program rejects a quote older than `-max-price-age` (default 24h) and any quote dated in the future, so a stale price cannot silently pass as current. A rejected quote means the valuation must be marked `N/D` until a current quote is obtained.
- Price and financial base must refer to the same issuer, share class, currency, and split-adjusted basis.

SEC API reference: <https://www.sec.gov/edgar/sec-api-documentation>.

## Run

```sh
cd tools/investor-metrics
go test ./...
go run . -input examples/sample.json
go run . -input examples/sample.json -max-price-age 2h
```

The sample numbers and quote are synthetic placeholders, **not investment data**. Its `as_of` will eventually be older than 24 hours, and the program will then refuse it. That is intended.

## Return definitions

- **Price return:** ending price / current price − 1, cumulative and annualized.
- **Dividend income:** `annual_dividend_yield_pct × years`, a simple sum on the initial price. Dividends are **not reinvested**, so this understates compounding when the yield is material. Taxes, fees, and FX are excluded.
- **Total return:** price return + dividend income. Asymmetry ratios and probability-weighted figures use total return.
- Sensitivity grid rows report total return using `sensitivity.annual_dividend_yield_pct`. Reverse valuation is **price-only**: it gives the per-share growth required for a target annualized price return at each assumed exit multiple.

## Input rules

- Exactly three scenarios, in order: `conservative`, `base`, `optimistic`.
- Optional `synthetic_fcf_bases`: if present, it must contain exactly two uniquely named alternatives. Each requires a positive per-share financial base with a full normalization note and exactly three scenarios in the required order. Label hypothetical values as synthetic in both `basis` and `normalization_note`.
- Growth is annual **per-share metric** growth. Reflect dilution or buybacks in this assumption.
- The exit multiple applies to the chosen per-share metric (EPS with P/E, FCF/share with P/FCF).
- The financial base must be positive. If earnings or FCF are negative or distorted, choose a positive normalized basis and say so, or do not use this simple multiple model.
- Optional probabilities must be given for all three scenarios, sum to 100%, and include a `probability_basis` and a `probability_source_url`. The program checks completeness and arithmetic only; it **cannot validate that probabilities are evidence-based or calibrated**. Omit them when no defensible basis exists.
- Output values are rounded to four decimals.

The tool returns calculations, not a valuation level or action. The analyst still judges business quality, permanent-loss risk, plausibility of the assumptions, and whether the return compensates for the downside.

## Known limits

- The probability-weighted annualized figure is the weighted average of scenario CAGRs, not the CAGR of the weighted cumulative return. The output labels this.
- Earnings-based scenarios assume the chosen metric is a usable proxy. Accounting distortions (investment gains, one-offs, stock-based compensation) must be handled in the normalization note, not by the program.
