// Command moneymoney reads data from the MoneyMoney banking app and prints
// JSON. It is read-only: it uses MoneyMoney's AppleScript export commands
// and reads downloaded statements, and cannot move, change or create
// anything.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/mateuszalmannai/moneymoney-go/internal/statements"
	"github.com/mateuszalmannai/moneymoney-go/internal/tools"
)

const usage = `moneymoney reads the MoneyMoney banking app and prints JSON. It never changes anything.
MoneyMoney must be running with its database unlocked.

Usage:
  moneymoney status
  moneymoney accounts [--mask-ids]
  moneymoney categories
  moneymoney transactions [range] [--category C] [--limit N] [--mask-ids]
  moneymoney search [range] [--category C] [--counterparty S] [--purpose S]
                    [--min-amount X] [--max-amount X] [--limit N] [--mask-ids]
  moneymoney portfolio [--account A]
  moneymoney counterparties [range] [--top N] [--convert-to CUR]
  moneymoney recurring [range] [--min-occurrences N]
  moneymoney compare --from-a D --to-a D --from-b D --to-b D [--account A] [--by category|counterparty]
  moneymoney category-total (--category NAME | --prefix PATH) [range] [--convert-to CUR]
  moneymoney cashflow [range] [--freq monthly|quarterly|yearly] [--convert-to CUR]
  moneymoney budgets [--from D] [--to D] [--convert-to CUR]
  moneymoney statements [--dir DIR] [--account FOLDER] [--since D] [--limit N]
  moneymoney statement <account folder> <file name> [--dir DIR] [--max-chars N] [--mask-ids]
  moneymoney version

Range:
  --from D       start date, YYYY-MM-DD (default: 90 days ago; budgets: first of this month)
  --to D         end date, YYYY-MM-DD (default: open end)
  --account A    account UUID, IBAN, number, name or group name

--category takes a UUID or name, with a backslash for nesting (Food\Groceries);
for category-total it is a leaf name or full path (Food > Groceries).
--convert-to converts totals at ECB reference rates (fetched online, cached 12h).
--mask-ids masks IBANs and account numbers; --mask-ids=false reveals them when
MONEYMONEY_MASK_IDS=1 makes masking the default.
--dir reads statements from DIR (one subfolder per account) instead of
MoneyMoney's own folder, which macOS blocks without Full Disk Access;
MONEYMONEY_STATEMENTS_DIR sets a default. --pretty indents the JSON.
`

func main() {
	if err := run(os.Args[1:], os.Stdout, tools.Default()); err != nil {
		var u usageError
		if errors.As(err, &u) {
			fmt.Fprintf(os.Stderr, "moneymoney: %v\n\n%s", err, usage)
			os.Exit(2)
		}
		fmt.Fprintf(os.Stderr, "moneymoney: %v\n", err)
		os.Exit(1)
	}
}

type usageError struct{ error }

func usagef(format string, a ...any) error { return usageError{fmt.Errorf(format, a...)} }

// triBool is a boolean flag that remembers whether it was given at all.
type triBool struct{ v *bool }

func (t *triBool) String() string {
	if t == nil || t.v == nil {
		return ""
	}
	return strconv.FormatBool(*t.v)
}
func (t *triBool) Set(s string) error {
	b, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	t.v = &b
	return nil
}
func (t *triBool) IsBoolFlag() bool { return true }

// optFloat is a number flag that remembers whether it was given.
type optFloat struct{ v *float64 }

func (o *optFloat) String() string {
	if o == nil || o.v == nil {
		return ""
	}
	return strconv.FormatFloat(*o.v, 'f', -1, 64)
}
func (o *optFloat) Set(s string) error {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	o.v = &f
	return nil
}

// parseInterleaved parses flags that may come before, between or after
// positional arguments, and returns the positional arguments.
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

// spec lists which flags each command accepts.
var spec = map[string][]string{
	"status":         {},
	"accounts":       {"mask-ids"},
	"categories":     {},
	"transactions":   {"from", "to", "account", "category", "limit", "mask-ids"},
	"search":         {"from", "to", "account", "category", "limit", "mask-ids", "counterparty", "purpose", "min-amount", "max-amount"},
	"portfolio":      {"account"},
	"counterparties": {"from", "to", "account", "top", "convert-to"},
	"recurring":      {"from", "to", "account", "min-occurrences"},
	"compare":        {"from-a", "to-a", "from-b", "to-b", "account", "by"},
	"category-total": {"from", "to", "account", "category", "prefix", "convert-to"},
	"cashflow":       {"from", "to", "account", "freq", "convert-to"},
	"budgets":        {"from", "to", "convert-to"},
	"statements":     {"dir", "account", "since", "limit"},
	"statement":      {"dir", "max-chars", "mask-ids"},
}

type options struct {
	from, to, account, category, counterparty, purpose, prefix string
	convertTo, by, freq, since, dir                            string
	fromA, toA, fromB, toB                                     string
	limit, top, minOcc, maxChars                               int
	mask                                                       triBool
	minAmount, maxAmount                                       optFloat
}

func run(args []string, out io.Writer, env *tools.Env) error {
	if len(args) == 0 {
		return usagef("no command given")
	}
	cmd, args := args[0], args[1:]
	switch cmd {
	case "-h", "--help", "help":
		fmt.Fprint(out, usage)
		return nil
	case "version", "--version":
		fmt.Fprintln(out, version())
		return nil
	}
	allowed, ok := spec[cmd]
	if !ok {
		return usagef("unknown command %q", cmd)
	}

	var o options
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	pretty := fs.Bool("pretty", false, "")
	defaultLimit := tools.DefaultLimit
	if cmd == "statements" {
		defaultLimit = 100
	}
	all := map[string]func(){
		"from":            func() { fs.StringVar(&o.from, "from", "", "") },
		"to":              func() { fs.StringVar(&o.to, "to", "", "") },
		"account":         func() { fs.StringVar(&o.account, "account", "", "") },
		"category":        func() { fs.StringVar(&o.category, "category", "", "") },
		"limit":           func() { fs.IntVar(&o.limit, "limit", defaultLimit, "") },
		"mask-ids":        func() { fs.Var(&o.mask, "mask-ids", "") },
		"counterparty":    func() { fs.StringVar(&o.counterparty, "counterparty", "", "") },
		"purpose":         func() { fs.StringVar(&o.purpose, "purpose", "", "") },
		"min-amount":      func() { fs.Var(&o.minAmount, "min-amount", "") },
		"max-amount":      func() { fs.Var(&o.maxAmount, "max-amount", "") },
		"top":             func() { fs.IntVar(&o.top, "top", 10, "") },
		"convert-to":      func() { fs.StringVar(&o.convertTo, "convert-to", "", "") },
		"min-occurrences": func() { fs.IntVar(&o.minOcc, "min-occurrences", 3, "") },
		"from-a":          func() { fs.StringVar(&o.fromA, "from-a", "", "") },
		"to-a":            func() { fs.StringVar(&o.toA, "to-a", "", "") },
		"from-b":          func() { fs.StringVar(&o.fromB, "from-b", "", "") },
		"to-b":            func() { fs.StringVar(&o.toB, "to-b", "", "") },
		"by":              func() { fs.StringVar(&o.by, "by", "category", "") },
		"prefix":          func() { fs.StringVar(&o.prefix, "prefix", "", "") },
		"freq":            func() { fs.StringVar(&o.freq, "freq", "monthly", "") },
		"since":           func() { fs.StringVar(&o.since, "since", "", "") },
		"dir":             func() { fs.StringVar(&o.dir, "dir", "", "") },
		"max-chars":       func() { fs.IntVar(&o.maxChars, "max-chars", statements.DefaultMaxChars, "") },
	}
	for _, name := range allowed {
		all[name]()
	}
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return usageError{err}
	}
	wantPos := 0
	if cmd == "statement" {
		wantPos = 2
	}
	if len(pos) != wantPos {
		if wantPos == 0 {
			return usagef("%s takes no arguments, got %q", cmd, pos)
		}
		return usagef("statement needs an account folder and a file name (see `moneymoney statements`)")
	}
	dates := map[string]string{"from": o.from, "to": o.to, "since": o.since,
		"from-a": o.fromA, "to-a": o.toA, "from-b": o.fromB, "to-b": o.toB}
	for name, v := range dates {
		if v == "" {
			continue
		}
		if _, err := time.Parse("2006-01-02", v); err != nil {
			return usagef("--%s must be a date like 2026-10-01, got %q", name, v)
		}
	}

	rng := tools.RangeParams{From: o.from, To: o.to, Account: o.account}
	tx := tools.TxParams{From: o.from, To: o.to, Account: o.account, Category: o.category, Limit: o.limit, Mask: o.mask.v}
	var result any
	switch cmd {
	case "status":
		result, err = env.Status()
	case "accounts":
		result, err = env.Accounts(o.mask.v)
	case "categories":
		result, err = env.Categories()
	case "transactions":
		result, err = env.Transactions(tx)
	case "search":
		result, err = env.Search(tools.SearchParams{TxParams: tx, Counterparty: o.counterparty,
			Purpose: o.purpose, MinAmount: o.minAmount.v, MaxAmount: o.maxAmount.v})
	case "portfolio":
		result, err = env.Portfolio(o.account)
	case "counterparties":
		result, err = env.Counterparties(rng, o.top, o.convertTo)
	case "recurring":
		result, err = env.Recurring(rng, o.minOcc)
	case "compare":
		if o.fromA == "" || o.toA == "" || o.fromB == "" || o.toB == "" {
			return usagef("compare needs --from-a, --to-a, --from-b and --to-b")
		}
		result, err = env.Compare(tools.CompareParams{FromA: o.fromA, ToA: o.toA, FromB: o.fromB,
			ToB: o.toB, Account: o.account, GroupBy: o.by})
	case "category-total":
		if (o.category == "") == (o.prefix == "") {
			return usagef("category-total needs exactly one of --category and --prefix")
		}
		result, err = env.CategoryTotal(o.category, o.prefix, rng, o.convertTo)
	case "cashflow":
		result, err = env.Cashflow(rng, o.freq, o.convertTo)
	case "budgets":
		result, err = env.Budgets(o.from, o.to, o.convertTo)
	case "statements":
		result, err = env.Statements(o.dir, o.account, o.since, o.limit)
	case "statement":
		result, err = env.Statement(o.dir, pos[0], pos[1], o.maxChars, o.mask.v)
	}
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	if *pretty {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(result)
}
