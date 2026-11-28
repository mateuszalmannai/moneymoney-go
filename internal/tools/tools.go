// Package tools implements each command: it fetches from MoneyMoney, joins
// names, runs the analytics and builds the JSON payload. Every command is
// read-only.
package tools

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/mateuszalmannai/moneymoney-go/internal/analytics"
	"github.com/mateuszalmannai/moneymoney-go/internal/bridge"
	"github.com/mateuszalmannai/moneymoney-go/internal/fx"
	"github.com/mateuszalmannai/moneymoney-go/internal/jsonobj"
	"github.com/mateuszalmannai/moneymoney-go/internal/privacy"
	"github.com/mateuszalmannai/moneymoney-go/internal/statements"
)

const (
	DefaultRangeDays = 90
	DefaultLimit     = 200
	MaxLimit         = 2000
	StatusTimeout    = 15 * time.Second
)

// Source is where MoneyMoney data comes from; *bridge.Client in production.
type Source interface {
	Accounts(timeout time.Duration) (any, error)
	Categories() (any, error)
	Transactions(q bridge.TxQuery) (any, error)
	Portfolio(account string) (any, error)
}

// Env holds the dependencies of every command.
type Env struct {
	Src   Source
	Rates func() (fx.RateTable, error)
	Now   func() time.Time
}

// Default wires the real MoneyMoney bridge and ECB rates.
func Default() *Env {
	return &Env{Src: bridge.New(), Rates: fx.Default().Get, Now: time.Now}
}

type obj = jsonobj.Obj

var opt = jsonobj.Opt

func (e *Env) defaultStart() string {
	return e.Now().AddDate(0, 0, -DefaultRangeDays).Format("2006-01-02")
}

func (e *Env) firstOfMonth() string {
	now := e.Now()
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).Format("2006-01-02")
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// unwrap pulls the list out of an export ({"transactions": [...]}).
func unwrap(data any, key string) []any {
	switch t := data.(type) {
	case map[string]any:
		list, _ := t[key].([]any)
		if list == nil {
			return []any{}
		}
		return list
	case []any:
		return t
	case nil:
		return []any{}
	}
	return []any{data}
}

func rowsOf(list []any) []analytics.Row {
	rows := make([]analytics.Row, 0, len(list))
	for _, v := range list {
		if m, ok := v.(map[string]any); ok {
			rows = append(rows, m)
		}
	}
	return rows
}

// addCategoryNames resolves categoryUuid to category and category_path.
// Best effort: if categories cannot be read, rows keep their UUIDs.
func (e *Env) addCategoryNames(rows []analytics.Row) {
	uuids := map[string]bool{}
	for _, r := range rows {
		if u := analytics.Str(r["categoryUuid"]); u != "" {
			uuids[u] = true
		}
	}
	if len(uuids) == 0 {
		return
	}
	data, err := e.Src.Categories()
	if err != nil {
		return
	}
	cats, ok := data.([]any)
	if !ok {
		return
	}
	names := map[string]any{}
	for _, c := range cats {
		if m, ok := c.(map[string]any); ok && uuids[analytics.Str(m["uuid"])] {
			names[analytics.Str(m["uuid"])] = m["name"]
		}
	}
	paths := analytics.BuildCategoryPaths(cats)
	for _, r := range rows {
		u := analytics.Str(r["categoryUuid"])
		name, ok := names[u]
		if !ok {
			continue
		}
		if _, has := r["category"]; !has {
			r["category"] = name
		}
		if p, ok := paths[u]; ok {
			if _, has := r["category_path"]; !has {
				r["category_path"] = p
			}
		}
	}
}

// addAccountNames resolves accountUuid to account, best effort.
func (e *Env) addAccountNames(rows []analytics.Row) {
	uuids := map[string]bool{}
	for _, r := range rows {
		if u := analytics.Str(r["accountUuid"]); u != "" {
			uuids[u] = true
		}
	}
	if len(uuids) == 0 {
		return
	}
	data, err := e.Src.Accounts(bridge.DefaultTimeout)
	if err != nil {
		return
	}
	accounts, ok := data.([]any)
	if !ok {
		return
	}
	names := map[string]any{}
	for _, a := range accounts {
		if m, ok := a.(map[string]any); ok && uuids[analytics.Str(m["uuid"])] {
			names[analytics.Str(m["uuid"])] = m["name"]
		}
	}
	for _, r := range rows {
		if name, ok := names[analytics.Str(r["accountUuid"])]; ok {
			if _, has := r["account"]; !has {
				r["account"] = name
			}
		}
	}
}

func (e *Env) fetchRows(q bridge.TxQuery) ([]analytics.Row, error) {
	data, err := e.Src.Transactions(q)
	if err != nil {
		return nil, err
	}
	rows := rowsOf(unwrap(data, "transactions"))
	e.addCategoryNames(rows)
	e.addAccountNames(rows)
	return rows, nil
}

// convertTotals converts per-currency totals into one currency.
func convertTotals(totals analytics.Totals, target string, rates map[string]float64, unconverted map[string]bool) float64 {
	sum := 0.0
	for _, cur := range sortedKeys(totals) {
		if part, ok := fx.Convert(totals[cur], cur, target, rates); ok {
			sum += part
		} else {
			unconverted[cur] = true
		}
	}
	return sum
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func round2(v float64) *float64 {
	r := analytics.Round(v, 2)
	return &r
}

// withRates runs fn with fresh rates, recording fx metadata on payload. When
// rates are unavailable it records fx_error instead and skips fn.
func (e *Env) withRates(payload *obj, convertTo string, fn func(target string, rates map[string]float64, unconverted map[string]bool)) {
	table, err := e.Rates()
	if err != nil {
		payload.Set("fx_error", err.Error())
		return
	}
	target := strings.ToUpper(convertTo)
	unconverted := map[string]bool{}
	fn(target, table.Rates, unconverted)
	payload.Set("convert_to", target)
	payload.Set("rates_as_of", table.AsOf)
	payload.Set("rates_stale", table.Stale)
	payload.Set("unconverted_currencies", sortedKeys(unconverted))
}

// Status checks whether MoneyMoney runs and its database is unlocked.
func (e *Env) Status() (*obj, error) {
	data, err := e.Src.Accounts(StatusTimeout)
	out := jsonobj.New()
	var timeout bridge.TimeoutError
	switch {
	case errors.Is(err, bridge.ErrLocked):
		return out.Set("moneymoney_running", true).Set("database_unlocked", false), nil
	case errors.As(err, &timeout):
		return out.Set("moneymoney_running", true).Set("database_unlocked", nil).
			Set("note", "MoneyMoney did not answer in time; it may be busy."), nil
	case err != nil:
		return out.Set("moneymoney_running", false).Set("database_unlocked", nil).
			Set("detail", err.Error()), nil
	}
	var count any
	if list, ok := data.([]any); ok {
		count = len(list)
	}
	return out.Set("moneymoney_running", true).Set("database_unlocked", true).
		Set("account_count", count), nil
}

// Accounts lists all accounts with their balances.
func (e *Env) Accounts(mask *bool) (*obj, error) {
	data, err := e.Src.Accounts(bridge.DefaultTimeout)
	if err != nil {
		return nil, err
	}
	if list, ok := data.([]any); ok && privacy.Enabled(mask) {
		masked := make([]any, len(list))
		for i, a := range list {
			if m, ok := a.(map[string]any); ok {
				masked[i] = privacy.MaskAccount(m)
			} else {
				masked[i] = a
			}
		}
		data = masked
	}
	return jsonobj.New().Set("accounts", data), nil
}

// Categories lists all categories.
func (e *Env) Categories() (*obj, error) {
	data, err := e.Src.Categories()
	if err != nil {
		return nil, err
	}
	return jsonobj.New().Set("categories", data), nil
}

// TxParams selects transactions.
type TxParams struct {
	From, To, Account, Category string
	Limit                       int
	Mask                        *bool
}

func checkLimit(limit, maxLimit int) error {
	if limit < 1 || limit > maxLimit {
		return fmt.Errorf("limit must be between 1 and %d, got %d", maxLimit, limit)
	}
	return nil
}

func maskRows(rows []analytics.Row, mask *bool) []analytics.Row {
	if !privacy.Enabled(mask) {
		return rows
	}
	out := make([]analytics.Row, len(rows))
	for i, r := range rows {
		out[i] = privacy.MaskTransaction(r)
	}
	return out
}

// Transactions returns transactions, newest first.
func (e *Env) Transactions(p TxParams) (*obj, error) {
	if err := checkLimit(p.Limit, MaxLimit); err != nil {
		return nil, err
	}
	start := orDefault(p.From, e.defaultStart())
	rows, err := e.fetchRows(bridge.TxQuery{From: start, To: p.To, Account: p.Account, Category: p.Category})
	if err != nil {
		return nil, err
	}
	rows = maskRows(rows, p.Mask)
	return jsonobj.New().
		Set("from_date", start).Set("to_date", opt(p.To)).
		Set("account", opt(p.Account)).Set("category", opt(p.Category)).
		Set("total_count", len(rows)).Set("truncated", len(rows) > p.Limit).
		Set("transactions", rows[:min(p.Limit, len(rows))]), nil
}

// SearchParams narrows transactions by text and amount.
type SearchParams struct {
	TxParams
	Counterparty, Purpose string
	MinAmount, MaxAmount  *float64
}

func optFloat(f *float64) any {
	if f == nil {
		return nil
	}
	return *f
}

// Search filters transactions by counterparty or purpose substring
// (case-insensitive) and an amount range, newest first.
func (e *Env) Search(p SearchParams) (*obj, error) {
	if err := checkLimit(p.Limit, MaxLimit); err != nil {
		return nil, err
	}
	start := orDefault(p.From, e.defaultStart())
	rows, err := e.fetchRows(bridge.TxQuery{From: start, To: p.To, Account: p.Account, Category: p.Category})
	if err != nil {
		return nil, err
	}
	cp, purpose := strings.ToLower(p.Counterparty), strings.ToLower(p.Purpose)
	matched := []analytics.Row{}
	for _, r := range rows {
		if cp != "" && !strings.Contains(strings.ToLower(fmt.Sprint(orEmpty(r["name"]))), cp) {
			continue
		}
		if purpose != "" && !strings.Contains(strings.ToLower(fmt.Sprint(orEmpty(r["purpose"]))), purpose) {
			continue
		}
		if p.MinAmount != nil || p.MaxAmount != nil {
			amount, ok := analytics.Amount(r["amount"])
			if !ok {
				continue
			}
			if p.MinAmount != nil && amount < *p.MinAmount {
				continue
			}
			if p.MaxAmount != nil && amount > *p.MaxAmount {
				continue
			}
		}
		matched = append(matched, r)
	}
	matched = maskRows(matched, p.Mask)
	return jsonobj.New().
		Set("from_date", start).Set("to_date", opt(p.To)).
		Set("account", opt(p.Account)).Set("category", opt(p.Category)).
		Set("counterparty", opt(p.Counterparty)).Set("purpose", opt(p.Purpose)).
		Set("min_amount", optFloat(p.MinAmount)).Set("max_amount", optFloat(p.MaxAmount)).
		Set("matched_count", len(matched)).Set("truncated", len(matched) > p.Limit).
		Set("transactions", matched[:min(p.Limit, len(matched))]), nil
}

func orEmpty(v any) any {
	if v == nil {
		return ""
	}
	return v
}

// Portfolio returns securities holdings with current values.
func (e *Env) Portfolio(account string) (*obj, error) {
	data, err := e.Src.Portfolio(account)
	if err != nil {
		return nil, err
	}
	return jsonobj.New().Set("account", opt(account)).Set("positions", unwrap(data, "portfolio")), nil
}

// RangeParams is a date range on one account or all.
type RangeParams struct {
	From, To, Account string
}

func (e *Env) rangeRows(r RangeParams, defaultStart string) (string, []analytics.Row, error) {
	start := orDefault(r.From, defaultStart)
	rows, err := e.fetchRows(bridge.TxQuery{From: start, To: r.To, Account: r.Account})
	return start, rows, err
}

type counterparty struct {
	Name           string           `json:"name"`
	Count          int              `json:"count"`
	Totals         analytics.Totals `json:"totals"`
	ConvertedTotal *float64         `json:"converted_total,omitempty"`
}

// Counterparties ranks counterparties by transaction count. With convertTo,
// totals are converted at ECB rates and the ranking uses them instead.
func (e *Env) Counterparties(r RangeParams, n int, convertTo string) (*obj, error) {
	if n < 1 || n > 100 {
		return nil, fmt.Errorf("top must be between 1 and 100, got %d", n)
	}
	start, rows, err := e.rangeRows(r, e.defaultStart())
	if err != nil {
		return nil, err
	}
	list := []counterparty{}
	for _, g := range analytics.TopCounterparties(rows, n) {
		list = append(list, counterparty{Name: g.Key, Count: g.Count, Totals: g.Totals})
	}
	payload := jsonobj.New().
		Set("from_date", start).Set("to_date", opt(r.To)).Set("account", opt(r.Account)).
		Set("n", n).Set("convert_to", opt(strings.ToUpper(convertTo)))
	if convertTo != "" {
		e.withRates(payload, convertTo, func(target string, rates map[string]float64, unconverted map[string]bool) {
			for i := range list {
				list[i].ConvertedTotal = round2(convertTotals(list[i].Totals, target, rates, unconverted))
			}
			sort.SliceStable(list, func(a, b int) bool {
				return math.Abs(*list[a].ConvertedTotal) > math.Abs(*list[b].ConvertedTotal)
			})
		})
	}
	return payload.Set("counterparties", list), nil
}

// Recurring detects subscriptions and other recurring payments.
func (e *Env) Recurring(r RangeParams, minOccurrences int) (*obj, error) {
	if minOccurrences < 2 || minOccurrences > 100 {
		return nil, fmt.Errorf("min occurrences must be between 2 and 100, got %d", minOccurrences)
	}
	start, rows, err := e.rangeRows(r, e.defaultStart())
	if err != nil {
		return nil, err
	}
	return jsonobj.New().
		Set("from_date", start).Set("to_date", opt(r.To)).Set("account", opt(r.Account)).
		Set("min_occurrences", minOccurrences).
		Set("subscriptions", analytics.DetectRecurring(rows, minOccurrences)), nil
}

// CompareParams are two date ranges to compare.
type CompareParams struct {
	FromA, ToA, FromB, ToB, Account, GroupBy string
}

// Compare puts two date ranges side by side, grouped by category or
// counterparty.
func (e *Env) Compare(p CompareParams) (*obj, error) {
	if p.GroupBy != "category" && p.GroupBy != "counterparty" {
		return nil, fmt.Errorf(`by must be "category" or "counterparty", got %q`, p.GroupBy)
	}
	rowsA, err := e.fetchRows(bridge.TxQuery{From: p.FromA, To: p.ToA, Account: p.Account})
	if err != nil {
		return nil, err
	}
	rowsB, err := e.fetchRows(bridge.TxQuery{From: p.FromB, To: p.ToB, Account: p.Account})
	if err != nil {
		return nil, err
	}
	c := analytics.Compare(analytics.Summarize(rowsA, p.GroupBy), analytics.Summarize(rowsB, p.GroupBy))
	return jsonobj.New().
		Set("period_a", jsonobj.New().Set("from_date", p.FromA).Set("to_date", p.ToA)).
		Set("period_b", jsonobj.New().Set("from_date", p.FromB).Set("to_date", p.ToB)).
		Set("account", opt(p.Account)).Set("group_by", p.GroupBy).
		Set("count_a", c.CountA).Set("count_b", c.CountB).
		Set("totals_a", c.TotalsA).Set("totals_b", c.TotalsB).
		Set("groups", c.Groups), nil
}

// CategoryTotal sums one category (leaf name or full path) or a subtree
// (path prefix). Pass exactly one of category and prefix.
func (e *Env) CategoryTotal(category, prefix string, r RangeParams, convertTo string) (*obj, error) {
	if (category == "") == (prefix == "") {
		return nil, analytics.ErrOneSelector
	}
	start, rows, err := e.rangeRows(r, e.defaultStart())
	if err != nil {
		return nil, err
	}
	res, err := analytics.CategoryTotal(rows, category, prefix)
	if err != nil {
		return nil, err
	}
	payload := jsonobj.New().
		Set("category", opt(category)).Set("prefix", opt(prefix)).
		Set("from_date", start).Set("to_date", opt(r.To)).Set("account", opt(r.Account)).
		Set("count", res.Count).Set("totals", res.Totals)
	if res.Total != nil {
		payload.Set("total", *res.Total).Set("currency", *res.Currency)
	}
	if convertTo != "" {
		e.withRates(payload, convertTo, func(target string, rates map[string]float64, unconverted map[string]bool) {
			payload.Set("converted_total", *round2(convertTotals(res.Totals, target, rates, unconverted)))
		})
	}
	return payload, nil
}

// Cashflow reports income, expenses and net per period, oldest first.
func (e *Env) Cashflow(r RangeParams, freq, convertTo string) (*obj, error) {
	if freq != "monthly" && freq != "quarterly" && freq != "yearly" {
		return nil, fmt.Errorf("freq must be monthly, quarterly or yearly, got %q", freq)
	}
	start, rows, err := e.rangeRows(r, e.defaultStart())
	if err != nil {
		return nil, err
	}
	cf, err := analytics.CashflowTimeline(rows, freq)
	if err != nil {
		return nil, err
	}
	payload := jsonobj.New().
		Set("from_date", start).Set("to_date", opt(r.To)).Set("account", opt(r.Account)).
		Set("freq", freq)
	if convertTo != "" {
		e.withRates(payload, convertTo, func(target string, rates map[string]float64, unconverted map[string]bool) {
			for i := range cf.Periods {
				p := &cf.Periods[i]
				p.ConvertedIncome = round2(convertTotals(p.Income, target, rates, unconverted))
				p.ConvertedExpenses = round2(convertTotals(p.Expenses, target, rates, unconverted))
				p.ConvertedNet = round2(convertTotals(p.Net, target, rates, unconverted))
			}
		})
	}
	return payload.Set("periods", cf.Periods).Set("undated_count", cf.UndatedCount), nil
}

// Budgets compares each category budget with actual spend, by default for
// the current month.
func (e *Env) Budgets(from, to, convertTo string) (*obj, error) {
	start, rows, err := e.rangeRows(RangeParams{From: from, To: to}, e.firstOfMonth())
	if err != nil {
		return nil, err
	}
	data, err := e.Src.Categories()
	if err != nil {
		return nil, err
	}
	cats, ok := data.([]any)
	if !ok {
		return nil, errors.New("MoneyMoney returned an unexpected category list")
	}
	report := analytics.Budgets(cats, rows)
	payload := jsonobj.New().Set("from_date", start).Set("to_date", opt(to))
	if convertTo != "" {
		e.withRates(payload, convertTo, func(target string, rates map[string]float64, unconverted map[string]bool) {
			for i := range report.Budgets {
				b := &report.Budgets[i]
				b.ConvertedSpent = round2(convertTotals(b.Spent, target, rates, unconverted))
			}
		})
	}
	return payload.Set("budgets", report.Budgets).Set("unbudgeted_count", report.UnbudgetedCount), nil
}

// Statements lists downloaded bank statements, newest first. dir overrides
// the statements folder (see statements.BaseDir).
func (e *Env) Statements(dir, account, since string, limit int) (*obj, error) {
	if err := checkLimit(limit, 1000); err != nil {
		return nil, err
	}
	found, err := statements.List(dir, account, since)
	if err != nil {
		return nil, err
	}
	return jsonobj.New().
		Set("account", opt(account)).Set("since", opt(since)).
		Set("total_count", len(found)).Set("truncated", len(found) > limit).
		Set("statements", found[:min(limit, len(found))]), nil
}

// Statement reads one statement with its extracted text. Masking applies
// to valid IBANs in the text.
func (e *Env) Statement(dir, account, name string, maxChars int, mask *bool) (statements.Statement, error) {
	st, err := statements.Get(dir, account, name, maxChars)
	if err != nil {
		return st, err
	}
	if privacy.Enabled(mask) && st.Text != "" {
		st.Text = privacy.MaskText(st.Text)
	}
	return st, nil
}
