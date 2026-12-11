# Investbot

Investbot is an OpenCode and Claude Code configuration for evidence-based stock research and portfolio reviews. It combines focused research agents, slash commands, reusable skills, and a local Go calculator. The tools organize analysis; they do not provide financial advice or place trades.

## What it does

- Analyzes a company's business quality, valuation, analyst expectations, and investment risks as separate research tasks.
- Produces a profile-based investment view from verified evidence and keeps analyst consensus distinct from fundamental valuation.
- Tracks follow-up notes by ticker in `.investor_evaluator/`.
- Reviews a user-supplied portfolio snapshot in `.investor_portfolio/positions.json`. It fetches quotes when the snapshot is created or updated and calculates position weights locally.
- Computes valuation scenarios and portfolio weights with a deterministic Go command.

Research results depend on the sources and assumptions available for each run. Check source dates, currency, and assumptions before using a result.

## Requirements

- [OpenCode](https://opencode.ai/) or [Claude Code](https://claude.com/claude-code) with this repository's configuration available in the project.
- [Go](https://go.dev/dl/) to build and test the scenario calculator.
- Network access for research and quote retrieval. The calculator itself runs locally.

## Get started

1. Clone the repository and open it in OpenCode or Claude Code.
2. Use `/investor-today` to review a portfolio snapshot, or ask for an evaluation of a ticker.
3. Use `/investor-opportunities` to find candidates from brokerage picks and other supported discovery inputs.
4. Review the result's cited sources, dates, assumptions, and unresolved questions before acting on it.

Portfolio and ticker records are local project data. `.investor_portfolio/` is ignored by Git, but it is not encrypted. Its contents enter the model context when used. Do not store credentials or other secrets in these files.

## Commands

| Command | Purpose |
| --- | --- |
| `/investor-today` | Quickly scans portfolio positions first, then other tickers evaluated before, to spot material changes and candidates for a full review. |
| `/investor-portfolio` | Creates or updates the local portfolio snapshot from information you provide, then fetches quotes and recalculates weights. |
| `/investor-opportunities` | Prioritizes candidates from recognized brokerage picks and supported ticker, sector, theme, firm, or list inputs. It does not make a final Buy recommendation. |

`/investor-today` prioritizes current holdings and scans up to 20 tickers per run, plus any additional current positions. It is a screening pass, not a new full evaluation. Commands do not run background monitoring. No portfolio snapshot means holdings are unknown, not zero. Portfolio context remains separate from a company's fundamental recommendation.

## OpenCode configuration

Agent, command, and skill definitions live in `.opencode/`.

### Agents

| Agent | Role |
| --- | --- |
| `investor-evaluator` | Coordinates company research, handles analyst-consensus verification and relevant macro and industry context, and prepares a profile-based recommendation. |
| `investor-business-quality` | Assesses the business model, competitive advantage, management, capital allocation, and durability. |
| `investor-valuation` | Compares price with earnings, cash flow, and growth over a three-to-five-year holding period. |
| `investor-risk-killer` | Stress-tests the thesis, downside, concentration risk, and invalidation conditions. |
| `investor-tsmom` | Deterministic time-series-momentum calculator for one asset's price history. Reports numbers only; no recommendation. The evaluator runs it in `/investor-evaluate` as the entry-timing gate (`LARGO` / `FUERA`). |

The evaluator keeps facts separate from interpretation, cites sources, and avoids unsupported figures. It reconciles its recommendation with the base-case return, downside, valuation, investor profile, and unresolved thesis tests. Analyst ratings and 12-month consensus targets are separate lenses; any conflict with the longer-term view needs an explanation.

### Claude Code

`.opencode/` is the source of truth. `.claude/` is generated from it by `node scripts/sync-claude.mjs`; re-run the script after changing an agent, command, or skill definition, and commit both directories.

- `.claude/agents/` translates each agent's frontmatter (`permission: deny` becomes `disallowedTools`).
- `.claude/commands/` makes the main session take on the `investor-evaluator` role and delegate to the specialists, because Claude Code subagents cannot spawn other subagents.
- `.claude/skills` is a symlink to `.opencode/skills`.

To run a whole session as the evaluator, start it with `claude --agent investor-evaluator`.

### Skills and report format

Skills in `.opencode/skills/` provide research workflows and reusable guidance. The [investor report template](docs/investor-report-template.md) describes the standard report structure and consistency checks.

Ticker follow-up records live in `.investor_evaluator/`. Full evaluations read and update these records. `/investor-opportunities` reads them for context but does not write ticker or portfolio records.

Use `/investor-evaluate <TICKER>` to run a full evaluation and create or update a record.

Price histories for the TSMOM signal live in `.investor_prices/<TICKER>.csv` (git-ignored). Load or refresh one by merging a CSV export with `go run . prices -ticker <TICKER> -file export.csv` from `tools/investor-metrics`; see that folder's README.

## Scenario calculator

The `tools/investor-metrics/` Go command computes scenario returns, asymmetry ratios, optional probability-weighted returns, sensitivity grids, reverse-valuation growth requirements, and portfolio weights. It does not verify input data or make recommendations.

Run its tests from the calculator directory:

```sh
cd tools/investor-metrics
go test ./...
```

See [`tools/investor-metrics/README.md`](tools/investor-metrics/README.md) for input formats, data-source requirements, and command examples. Use verified financial inputs and a separately verified quote; the calculator does not validate them for you.

## Contributing

Contributions are welcome. Open an issue to discuss a change before submitting a pull request. Keep financial claims tied to verifiable sources, avoid adding personal holdings or secrets, and include relevant tests or documentation with changes.

## License

This project is licensed under the [MIT License](LICENSE).
