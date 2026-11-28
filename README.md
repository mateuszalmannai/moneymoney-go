# moneymoney-go

A read-only command-line tool that reads [MoneyMoney](https://moneymoney.app/), the macOS banking app, and prints JSON. It is meant for AI coding agents such as [Claude Code](https://claude.com/claude-code), which run it as an ordinary shell command through the included skill, but it works just as well by hand.

It is a Go port of [moneymoney-mcp](https://github.com/sanarena/moneymoney-mcp), as a single binary with a Claude Code skill instead of an MCP server. It has the same commands, analytics and output fields, and it needs no Python and no Xcode Command Line Tools.

It cannot change anything. It only uses MoneyMoney's AppleScript `export` commands and reads the statement PDFs MoneyMoney has downloaded. It never handles your MoneyMoney password: you unlock the app yourself.

> Unofficial community project, not affiliated with MoneyMoney (MRH applications GmbH).

## Requirements

- macOS with MoneyMoney installed, running and unlocked.
- Go 1.26 or later to build it.

## Install

```bash
go install github.com/mateuszalmannai/moneymoney-go/cmd/moneymoney@latest
```

This puts `moneymoney` in `$(go env GOPATH)/bin`. To build from a clone instead, run `go build ./cmd/moneymoney`.

The first run makes macOS ask whether your terminal may control MoneyMoney. Click OK. If you declined, allow it under System Settings → Privacy & Security → Automation.

## Commands

| Command | What it prints |
|---------|----------------|
| `moneymoney status` | Whether MoneyMoney is running and its database unlocked. |
| `moneymoney accounts` | All accounts with balances. |
| `moneymoney categories` | All categories, as a flat list with indentation levels. |
| `moneymoney transactions` | Transactions newest first, with category paths and account names resolved. |
| `moneymoney search` | Transactions matching a counterparty or purpose substring and an amount range. |
| `moneymoney portfolio` | Securities holdings with current values. |
| `moneymoney counterparties` | Counterparties ranked by transaction count, or by converted total with `--convert-to`. |
| `moneymoney recurring` | Probable subscriptions, with cadence and next expected date. |
| `moneymoney compare` | Two periods side by side, by category or counterparty. |
| `moneymoney category-total` | Sum and count for one category or a whole subtree. |
| `moneymoney cashflow` | Income, expenses and net per month, quarter or year. |
| `moneymoney budgets` | MoneyMoney's category budgets against actual spend. |
| `moneymoney statements` | Downloaded bank statements, newest first. |
| `moneymoney statement <folder> <file>` | One statement with its text extracted. |

Most commands take a range:

- `--from D`: the start date, `YYYY-MM-DD`. It defaults to 90 days ago, or the first of the month for `budgets`.
- `--to D`: the end date. It defaults to no end.
- `--account A`: an account name, IBAN, account number, UUID or group name.

Totals are per currency. `--convert-to EUR` adds converted totals at the ECB's reference rates, which are downloaded and cached for 12 hours in `~/Library/Caches/moneymoney-go`. That download is the only network access the tool makes.

Add `--pretty` to indent the JSON. Run `moneymoney --help` for every flag.

Examples:

```bash
# Income, spending and net for last quarter
moneymoney cashflow --from 2026-07-01 --to 2026-09-30 --freq quarterly --pretty

# Subscriptions over the past year
moneymoney recurring --from 2025-11-28

# Everything spent at supermarkets this year, in one currency
moneymoney category-total --prefix "Food > Groceries" --from 2026-01-01 --convert-to EUR

# September against August
moneymoney compare --from-a 2026-08-01 --to-a 2026-08-31 --from-b 2026-09-01 --to-b 2026-09-30
```

A failed command prints an error to stderr and exits with 1, or with 2 for a wrong command line.

## Use with Claude Code

`skills/moneymoney/SKILL.md` is a [Claude Code skill](https://code.claude.com/docs/en/skills) that explains the commands and how to answer money questions with them. Link it into your skills folder:

```bash
ln -s "$PWD/skills/moneymoney" ~/.claude/skills/moneymoney
```

To let Claude run the tool without asking each time, allow it in `~/.claude/settings.json`:

```json
{
  "permissions": {
    "allow": ["Bash(moneymoney:*)"]
  }
}
```

## Privacy

- **Local only.** Data leaves your Mac only in your chats with your AI provider, plus the ECB rate download when you use `--convert-to`.
- **Masking.** `--mask-ids` masks IBANs and account numbers, keeping the first 2 and last 4 characters so masked values still correlate. `MONEYMONEY_MASK_IDS=1` turns masking on by default, and `--mask-ids=false` then reveals. In statement text only IBANs that pass the mod-97 check are masked.
- **Third-party text.** Counterparty names and purpose texts are written by whoever pays you, so a one-cent transfer can plant text, including instructions aimed at an AI model. The tool cannot move money, but treat those fields as untrusted input. The skill tells Claude to do the same.

## Statements

MoneyMoney keeps downloaded statements in `~/Library/Containers/com.moneymoney-app.retail/Data/Library/Application Support/MoneyMoney/Statements`, one folder per account.

macOS protects that folder: it sits in MoneyMoney's sandbox container, which other apps may not read. The other commands are unaffected, because they ask the running MoneyMoney app over AppleScript instead of reading its files. If `moneymoney statements` reports "operation not permitted", you have two ways to give it the statements:

- **Use a folder of your own (recommended).** Copy the PDFs into a folder outside the container, with one subfolder per account like MoneyMoney's own, and point the commands at it:
    - per call with `--dir`, for example `moneymoney statements --dir ~/Documents/Statements`;
    - or by default with `MONEYMONEY_STATEMENTS_DIR=~/Documents/Statements`. A `--dir` flag beats the variable.
- **Grant Full Disk Access.** Allow the app that runs the command, for example your terminal, under System Settings → Privacy & Security → Full Disk Access, then restart that app. macOS checks the app that starts `moneymoney`, not the binary itself, so this opens every protected location (Mail, Messages, Safari, other apps' data) to everything run from that app, including commands an AI assistant runs. That is far broader than reading statements needs.

A folder you name with `--dir` or `MONEYMONEY_STATEMENTS_DIR` must exist; MoneyMoney's own folder being absent just means no statements were downloaded, so that gives an empty list.

Text extraction is built in and handles the machine-generated PDFs banks send. The `extraction` field reports `full`, `partial` (some glyphs could not be mapped) or `unavailable` (no readable text, for example a scan).

## Development

```bash
go test ./...                                       # no MoneyMoney needed
go build ./cmd/moneymoney
scripts/compare-with-python.py ../moneymoney-mcp    # live check against the Python original
```

The comparison script runs the same queries through both implementations against your unlocked MoneyMoney and reports where their JSON differs. It prints only the paths of differences, never values.

## License

MIT, see [LICENSE](LICENSE). It is derived from moneymoney-mcp, which is also MIT licensed.
