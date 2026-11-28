// Package analytics aggregates MoneyMoney transactions and categories.
//
// Everything here is pure: functions take parsed rows and return plain
// values, so they are easy to test. Totals are always per currency; no
// exchange rates are applied here.
package analytics

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Row is one exported transaction.
type Row = map[string]any

const (
	UnknownCategory     = "Uncategorized"
	UnknownCounterparty = "Unknown"
)

// Totals maps a currency code to a sum.
type Totals = map[string]float64

// Str returns v as a string, or "" when it is not one.
func Str(v any) string {
	s, _ := v.(string)
	return s
}

// Amount reads a numeric value the way MoneyMoney exports it.
func Amount(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int64:
		return float64(t), true
	case int:
		return float64(t), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	}
	return 0, false
}

func parseDate(v any) (time.Time, bool) {
	s, ok := v.(string)
	if !ok {
		return time.Time{}, false
	}
	if len(s) > 19 {
		s = s[:19]
	}
	for _, layout := range []string{"2006-01-02", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func normName(v any) string {
	return strings.ToLower(strings.Join(strings.Fields(Str(v)), " "))
}

// currencyKey mirrors how the original tool stringified a missing currency.
func currencyKey(v any) string {
	if v == nil {
		return "None"
	}
	return fmt.Sprint(v)
}

func currency(row Row) string {
	if c := Str(row["currency"]); c != "" {
		return c
	}
	return "?"
}

// Round rounds to n decimal places, correctly for the decimal value.
func Round(v float64, n int) float64 {
	r, err := strconv.ParseFloat(strconv.FormatFloat(v, 'f', n, 64), 64)
	if err != nil {
		return v
	}
	return r
}

// clean strips float summation dust while keeping crypto precision.
func clean(v float64) float64 { return Round(v, 8) }

func cleanAll(t Totals) Totals {
	out := make(Totals, len(t))
	for k, v := range t {
		out[k] = clean(v)
	}
	return out
}

// CategoryPath is the resolved path of a row, falling back to its name.
func CategoryPath(row Row) string {
	if p := Str(row["category_path"]); p != "" {
		return p
	}
	if c := Str(row["category"]); c != "" {
		return c
	}
	return UnknownCategory
}

func indentation(v any) int {
	switch t := v.(type) {
	case int64:
		return int(t)
	case int:
		return t
	case float64:
		return int(t)
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return i
		}
	}
	return 0
}

// BuildCategoryPaths maps category UUIDs to full paths such as
// "Food > Groceries". MoneyMoney exports categories as a flat list with
// indentation levels; this rebuilds the outline with a stack.
func BuildCategoryPaths(categories []any) map[string]string {
	paths := map[string]string{}
	var stack []string
	for _, c := range categories {
		cat, ok := c.(map[string]any)
		if !ok {
			continue
		}
		level := max(indentation(cat["indentation"]), 0)
		name := Str(cat["name"])
		if name == "" {
			name = UnknownCategory
		}
		level = min(level, len(stack))
		stack = append(stack[:level:level], name)
		if uuid := Str(cat["uuid"]); uuid != "" {
			paths[uuid] = strings.Join(stack, " > ")
		}
	}
	return paths
}

// Group is one bucket of a Summary.
type Group struct {
	Key    string `json:"key"`
	Count  int    `json:"count"`
	Totals Totals `json:"totals"`
}

// Summary is the result of Summarize.
type Summary struct {
	Count  int     `json:"count"`
	Totals Totals  `json:"totals"`
	Groups []Group `json:"groups"`
}

// Summarize groups rows by "category" (resolved path) or "counterparty",
// most frequent first, with per-currency totals.
func Summarize(rows []Row, groupBy string) Summary {
	index := map[string]int{}
	groups := []Group{}
	totals := Totals{}
	for _, row := range rows {
		var key string
		if groupBy == "counterparty" {
			key = Str(row["name"])
			if key == "" {
				key = UnknownCounterparty
			}
		} else {
			key = CategoryPath(row)
		}
		i, ok := index[key]
		if !ok {
			i = len(groups)
			index[key] = i
			groups = append(groups, Group{Key: key, Totals: Totals{}})
		}
		groups[i].Count++
		if amount, ok := Amount(row["amount"]); ok {
			cur := currency(row)
			groups[i].Totals[cur] += amount
			totals[cur] += amount
		}
	}
	sort.SliceStable(groups, func(a, b int) bool { return groups[a].Count > groups[b].Count })
	for i := range groups {
		groups[i].Totals = cleanAll(groups[i].Totals)
	}
	return Summary{Count: len(rows), Totals: cleanAll(totals), Groups: groups}
}

// CompareGroup is one key of a side-by-side comparison.
type CompareGroup struct {
	Key     string `json:"key"`
	CountA  int    `json:"count_a"`
	CountB  int    `json:"count_b"`
	TotalsA Totals `json:"totals_a"`
	TotalsB Totals `json:"totals_b"`
}

// Comparison merges two summaries.
type Comparison struct {
	CountA  int            `json:"count_a"`
	CountB  int            `json:"count_b"`
	TotalsA Totals         `json:"totals_a"`
	TotalsB Totals         `json:"totals_b"`
	Groups  []CompareGroup `json:"groups"`
}

// Compare merges two summaries; keys from A come first, then new keys from B.
func Compare(a, b Summary) Comparison {
	byA := map[string]Group{}
	byB := map[string]Group{}
	var keys []string
	for _, g := range a.Groups {
		byA[g.Key] = g
		keys = append(keys, g.Key)
	}
	for _, g := range b.Groups {
		byB[g.Key] = g
		if _, seen := byA[g.Key]; !seen {
			keys = append(keys, g.Key)
		}
	}
	groups := []CompareGroup{}
	for _, k := range keys {
		ga, gb := byA[k], byB[k]
		groups = append(groups, CompareGroup{
			Key: k, CountA: ga.Count, CountB: gb.Count,
			TotalsA: orEmpty(ga.Totals), TotalsB: orEmpty(gb.Totals),
		})
	}
	return Comparison{CountA: a.Count, CountB: b.Count, TotalsA: a.Totals, TotalsB: b.Totals, Groups: groups}
}

func orEmpty(t Totals) Totals {
	if t == nil {
		return Totals{}
	}
	return t
}

// Period is one bucket of a cash-flow timeline.
type Period struct {
	Period            string   `json:"period"`
	Count             int      `json:"count"`
	Income            Totals   `json:"income"`
	Expenses          Totals   `json:"expenses"`
	Net               Totals   `json:"net"`
	ConvertedIncome   *float64 `json:"converted_income,omitempty"`
	ConvertedExpenses *float64 `json:"converted_expenses,omitempty"`
	ConvertedNet      *float64 `json:"converted_net,omitempty"`
}

// Cashflow is the result of CashflowTimeline.
type Cashflow struct {
	Periods      []Period `json:"periods"`
	UndatedCount int      `json:"undated_count"`
}

// Freqs are the valid CashflowTimeline frequencies.
var Freqs = []string{"monthly", "quarterly", "yearly"}

// CashflowTimeline sums income (positive amounts), expenses (negative) and
// net per period, oldest first. Rows without a booking date or amount are
// counted as undated.
func CashflowTimeline(rows []Row, freq string) (Cashflow, error) {
	if freq != "monthly" && freq != "quarterly" && freq != "yearly" {
		return Cashflow{}, fmt.Errorf("freq must be monthly, quarterly or yearly, got %q", freq)
	}
	periods := map[string]*Period{}
	undated := 0
	for _, row := range rows {
		day, okDay := parseDate(row["bookingDate"])
		amount, okAmount := Amount(row["amount"])
		if !okDay || !okAmount {
			undated++
			continue
		}
		var key string
		switch freq {
		case "monthly":
			key = day.Format("2006-01")
		case "quarterly":
			key = fmt.Sprintf("%d-Q%d", day.Year(), (int(day.Month())-1)/3+1)
		default:
			key = strconv.Itoa(day.Year())
		}
		p := periods[key]
		if p == nil {
			p = &Period{Period: key, Income: Totals{}, Expenses: Totals{}, Net: Totals{}}
			periods[key] = p
		}
		cur := currency(row)
		p.Count++
		if amount >= 0 {
			p.Income[cur] += amount
		} else {
			p.Expenses[cur] += amount
		}
		p.Net[cur] += amount
	}
	keys := make([]string, 0, len(periods))
	for k := range periods {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := Cashflow{Periods: []Period{}, UndatedCount: undated}
	for _, k := range keys {
		p := *periods[k]
		p.Income, p.Expenses, p.Net = cleanAll(p.Income), cleanAll(p.Expenses), cleanAll(p.Net)
		out.Periods = append(out.Periods, p)
	}
	return out, nil
}

// Budget is one budgeted category with its actual spend.
type Budget struct {
	UUID             any      `json:"uuid"`
	Path             string   `json:"path"`
	Currency         any      `json:"currency"`
	Budget           any      `json:"budget"`
	Spent            Totals   `json:"spent"`
	TransactionCount int      `json:"transaction_count"`
	ConvertedSpent   *float64 `json:"converted_spent,omitempty"`
}

// BudgetReport is the result of Budgets.
type BudgetReport struct {
	Budgets         []Budget `json:"budgets"`
	UnbudgetedCount int      `json:"unbudgeted_count"`
}

// Budgets matches each budgeted category against the expenses in rows.
// MoneyMoney's own budget (amount, available, period) passes through
// untouched; spent covers the category's whole subtree, as in MoneyMoney.
func Budgets(categories []any, rows []Row) BudgetReport {
	paths := BuildCategoryPaths(categories)
	var expenses []Row
	for _, row := range rows {
		if a, ok := Amount(row["amount"]); ok && a < 0 {
			expenses = append(expenses, row)
		}
	}
	spend := Summarize(expenses, "category")
	report := BudgetReport{Budgets: []Budget{}}
	for _, c := range categories {
		cat, ok := c.(map[string]any)
		if !ok {
			continue
		}
		budget, ok := cat["budget"].(map[string]any)
		if !ok || len(budget) == 0 {
			report.UnbudgetedCount++
			continue
		}
		path, ok := paths[Str(cat["uuid"])]
		if !ok {
			path = Str(cat["name"])
			if path == "" {
				path = UnknownCategory
			}
		}
		spent := Totals{}
		count := 0
		for _, g := range spend.Groups {
			if g.Key == path || strings.HasPrefix(g.Key, path+" > ") {
				count += g.Count
				for cur, total := range g.Totals {
					spent[cur] += total
				}
			}
		}
		report.Budgets = append(report.Budgets, Budget{
			UUID: cat["uuid"], Path: path, Currency: cat["currency"], Budget: budget,
			Spent: cleanAll(spent), TransactionCount: count,
		})
	}
	sort.SliceStable(report.Budgets, func(a, b int) bool {
		return report.Budgets[a].Path < report.Budgets[b].Path
	})
	return report
}

// TopCounterparties ranks counterparties by transaction count.
func TopCounterparties(rows []Row, n int) []Group {
	groups := Summarize(rows, "counterparty").Groups
	return groups[:min(max(n, 1), len(groups))]
}

func sameAmount(a, ref float64) bool {
	return math.Abs(a-ref) <= math.Max(0.05*math.Abs(ref), 1.0)
}

func cadence(medianDays float64) string {
	switch {
	case medianDays >= 6 && medianDays <= 8:
		return "weekly"
	case medianDays >= 13 && medianDays <= 16:
		return "biweekly"
	case medianDays >= 27 && medianDays <= 33:
		return "monthly"
	case medianDays >= 89 && medianDays <= 95:
		return "quarterly"
	case medianDays >= 179 && medianDays <= 187:
		return "semiannual"
	case medianDays >= 360 && medianDays <= 372:
		return "yearly"
	}
	return "irregular"
}

func median(values []float64) float64 {
	s := append([]float64(nil), values...)
	sort.Float64s(s)
	mid := len(s) / 2
	if len(s)%2 == 1 {
		return s[mid]
	}
	return (s[mid-1] + s[mid]) / 2
}

// Recurring is one probable subscription.
type Recurring struct {
	Name               string  `json:"name"`
	Currency           any     `json:"currency"`
	Count              int     `json:"count"`
	AvgAmount          float64 `json:"avg_amount"`
	MinAmount          float64 `json:"min_amount"`
	MaxAmount          float64 `json:"max_amount"`
	Cadence            string  `json:"cadence"`
	MedianIntervalDays float64 `json:"median_interval_days"`
	FirstDate          string  `json:"first_date"`
	LastDate           string  `json:"last_date"`
	NextExpectedDate   string  `json:"next_expected_date"`
}

type dated struct {
	row    Row
	day    time.Time
	amount float64
	name   string
	cur    string
}

// DetectRecurring finds probable subscriptions and recurring payments.
//
// Rows cluster by counterparty, currency and a stable amount (within ±5%,
// with an absolute floor of 1.0). Clusters with fewer than minOccurrences
// rows or only one distinct date are dropped. Each cluster gets a cadence
// label from the median interval and the next expected date.
func DetectRecurring(rows []Row, minOccurrences int) []Recurring {
	var items []dated
	for _, row := range rows {
		day, ok := parseDate(row["bookingDate"])
		if !ok {
			continue
		}
		amount, ok := Amount(row["amount"])
		if !ok {
			continue
		}
		items = append(items, dated{row, day, amount, normName(row["name"]), currencyKey(row["currency"])})
	}
	sort.SliceStable(items, func(a, b int) bool {
		x, y := items[a], items[b]
		if x.name != y.name {
			return x.name < y.name
		}
		if x.cur != y.cur {
			return x.cur < y.cur
		}
		return x.amount < y.amount
	})

	var clusters [][]dated
	for _, it := range items {
		if n := len(clusters); n > 0 {
			head := clusters[n-1][0]
			if head.name == it.name && head.cur == it.cur && sameAmount(it.amount, head.amount) {
				clusters[n-1] = append(clusters[n-1], it)
				continue
			}
		}
		clusters = append(clusters, []dated{it})
	}

	found := []Recurring{}
	for _, cl := range clusters {
		if len(cl) < max(minOccurrences, 2) {
			continue
		}
		days := make([]time.Time, len(cl))
		for i, it := range cl {
			days[i] = it.day
		}
		sort.Slice(days, func(a, b int) bool { return days[a].Before(days[b]) })
		if days[0].Equal(days[len(days)-1]) {
			continue
		}
		gaps := make([]float64, 0, len(days)-1)
		for i := 1; i < len(days); i++ {
			gaps = append(gaps, math.Floor(days[i].Sub(days[i-1]).Hours()/24))
		}
		medianGap := median(gaps)
		sum, lo, hi := 0.0, math.Inf(1), math.Inf(-1)
		for _, it := range cl {
			sum += it.amount
			lo, hi = math.Min(lo, it.amount), math.Max(hi, it.amount)
		}
		first := cl[0].row
		name := Str(first["name"])
		if name == "" {
			name = UnknownCounterparty
		}
		last := days[len(days)-1]
		found = append(found, Recurring{
			Name: name, Currency: first["currency"], Count: len(cl),
			AvgAmount: clean(sum / float64(len(cl))), MinAmount: lo, MaxAmount: hi,
			Cadence: cadence(medianGap), MedianIntervalDays: medianGap,
			FirstDate: days[0].Format("2006-01-02"), LastDate: last.Format("2006-01-02"),
			NextExpectedDate: last.AddDate(0, 0, int(math.RoundToEven(medianGap))).Format("2006-01-02"),
		})
	}
	sort.SliceStable(found, func(a, b int) bool { return found[a].Count > found[b].Count })
	return found
}

// CategoryTotalResult is the sum and count for one category or subtree.
type CategoryTotalResult struct {
	Count    int      `json:"count"`
	Totals   Totals   `json:"totals"`
	Total    *float64 `json:"total,omitempty"`
	Currency *string  `json:"currency,omitempty"`
}

// ErrOneSelector means neither or both of name and prefix were given.
var ErrOneSelector = errors.New("pass exactly one of category or prefix")

func segments(path string) []string {
	parts := strings.Split(path, ">")
	for i, p := range parts {
		parts[i] = strings.ToLower(strings.TrimSpace(p))
	}
	return parts
}

// CategoryTotal sums rows matching a category name (leaf or full path) or a
// path prefix. Matching is case-insensitive, and a prefix matches whole path
// segments, so "Bus" does not match "Business". Pass exactly one of the two.
func CategoryTotal(rows []Row, name, prefix string) (CategoryTotalResult, error) {
	if (name == "") == (prefix == "") {
		return CategoryTotalResult{}, ErrOneSelector
	}
	wanted := segments(prefix)
	totals := Totals{}
	count := 0
	for _, row := range rows {
		path := CategoryPath(row)
		match := false
		if name != "" {
			parts := strings.Split(path, " > ")
			leaf := parts[len(parts)-1]
			match = strings.EqualFold(leaf, name) || strings.EqualFold(path, name)
		} else {
			segs := segments(path)
			match = len(segs) >= len(wanted)
			for i := 0; match && i < len(wanted); i++ {
				match = segs[i] == wanted[i]
			}
		}
		if !match {
			continue
		}
		count++
		if amount, ok := Amount(row["amount"]); ok {
			totals[currency(row)] += amount
		}
	}
	res := CategoryTotalResult{Count: count, Totals: cleanAll(totals)}
	if len(res.Totals) == 1 {
		for cur, total := range res.Totals {
			res.Total, res.Currency = &total, &cur
		}
	}
	return res, nil
}
