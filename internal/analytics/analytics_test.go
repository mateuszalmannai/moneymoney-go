package analytics

import (
	"reflect"
	"sort"
	"testing"
	"time"
)

func tx(name string, amount float64, currency, date, category string) Row {
	return Row{"name": name, "amount": amount, "currency": currency, "bookingDate": date,
		"category": category, "category_path": category}
}

func eur(name string, amount float64) Row { return tx(name, amount, "EUR", "2026-01-15", "Food") }

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

func TestBuildCategoryPathsNestsByIndentation(t *testing.T) {
	cats := []any{
		map[string]any{"uuid": "a", "name": "Food", "indentation": int64(0)},
		map[string]any{"uuid": "b", "name": "Groceries", "indentation": int64(1)},
		map[string]any{"uuid": "c", "name": "Restaurants", "indentation": int64(1)},
		map[string]any{"uuid": "d", "name": "Travel", "indentation": int64(0)},
	}
	eq(t, BuildCategoryPaths(cats), map[string]string{
		"a": "Food", "b": "Food > Groceries", "c": "Food > Restaurants", "d": "Travel"})
}

func TestBuildCategoryPathsToleratesBadLevels(t *testing.T) {
	cats := []any{
		map[string]any{"uuid": "a", "name": "X", "indentation": "bogus"},
		map[string]any{"name": "orphan", "indentation": int64(5)},
		"not a dict",
	}
	eq(t, BuildCategoryPaths(cats), map[string]string{"a": "X"})
}

func TestSummarizeGroupsAndTotalsPerCurrency(t *testing.T) {
	rows := []Row{
		tx("FreshMart", -40, "EUR", "2026-01-15", "Food"),
		tx("FreshMart", -10, "EUR", "2026-01-15", "Food"),
		tx("FuelStop", -50, "USD", "2026-01-15", "Car"),
		{"name": "broken"}, // no amount: counted, not totalled
	}
	out := Summarize(rows, "category")
	eq(t, out.Count, 4)
	eq(t, out.Totals, Totals{"EUR": -50, "USD": -50})
	eq(t, out.Groups[0].Key, "Food")
	eq(t, out.Groups[0].Totals, Totals{"EUR": -50})
}

func TestSummarizeByCounterpartyKeepsRawNames(t *testing.T) {
	out := Summarize([]Row{eur("FreshMart", -40), eur("freshmart  ", -10), eur("FuelStop", -5)}, "counterparty")
	var keys []string
	for _, g := range out.Groups {
		keys = append(keys, g.Key)
	}
	eq(t, keys, []string{"FreshMart", "freshmart  ", "FuelStop"})
}

func TestCompareMergesDisjointKeys(t *testing.T) {
	a := Summarize([]Row{tx("FreshMart", -40, "EUR", "2026-01-15", "Food")}, "category")
	b := Summarize([]Row{tx("FuelStop", -50, "EUR", "2026-01-15", "Car")}, "category")
	out := Compare(a, b)
	eq(t, []int{out.CountA, out.CountB}, []int{1, 1})
	eq(t, out.TotalsA, Totals{"EUR": -40})
	eq(t, []string{out.Groups[0].Key, out.Groups[1].Key}, []string{"Food", "Car"})
	eq(t, out.Groups[0].CountB, 0)
	eq(t, out.Groups[0].TotalsB, Totals{})
}

func TestTopCounterpartiesCapsN(t *testing.T) {
	var rows []Row
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		rows = append(rows, eur(n, -1))
	}
	eq(t, len(TopCounterparties(rows, 2)), 2)
	eq(t, len(TopCounterparties(nil, 2)), 0)
}

func monthly(name string, amount float64, start string, count int) []Row {
	day, _ := time.Parse("2006-01-02", start)
	var rows []Row
	for i := range count {
		rows = append(rows, tx(name, amount, "EUR", day.AddDate(0, 0, 30*i).Format("2006-01-02"), "Food"))
	}
	return rows
}

func TestDetectRecurringLabelsMonthlyCadence(t *testing.T) {
	rows := append(monthly("Netflix", -12.99, "2026-01-05", 4), eur("once", -99))
	found := DetectRecurring(rows, 3)
	eq(t, len(found), 1)
	s := found[0]
	eq(t, []any{s.Name, s.Cadence, s.Count, s.AvgAmount, s.FirstDate, s.NextExpectedDate},
		[]any{"Netflix", "monthly", 4, -12.99, "2026-01-05", "2026-05-05"})
}

func TestDetectRecurringToleratesAmountDrift(t *testing.T) {
	rows := append(monthly("Gym", -50, "2026-01-05", 4), monthly("Gym", -52, "2026-05-05", 1)...)
	found := DetectRecurring(rows, 5)
	eq(t, len(found), 1) // -52 is within ±5% of -50
	eq(t, found[0].MinAmount, -52.0)
}

func TestDetectRecurringSplitsDistinctAmounts(t *testing.T) {
	rows := append(monthly("Shady", -50, "2026-01-05", 4), monthly("Shady", -500, "2026-05-05", 4)...)
	found := DetectRecurring(rows, 3)
	var avgs []float64
	for _, f := range found {
		avgs = append(avgs, f.AvgAmount)
	}
	sort.Float64s(avgs)
	eq(t, avgs, []float64{-500, -50})
}

func TestDetectRecurringDropsSingleDayAndRare(t *testing.T) {
	var rows []Row
	for range 4 {
		rows = append(rows, tx("ATM", -100, "EUR", "2026-03-01", "Cash"))
	}
	rows = append(rows, monthly("Odd", -7, "2026-01-05", 2)...)
	eq(t, len(DetectRecurring(rows, 3)), 0)
}

func TestDetectRecurringMarksIrregular(t *testing.T) {
	rows := []Row{
		tx("Free", -20, "EUR", "2026-01-01", "x"),
		tx("Free", -20, "EUR", "2026-01-20", "x"),
		tx("Free", -20, "EUR", "2026-06-01", "x"),
	}
	eq(t, DetectRecurring(rows, 3)[0].Cadence, "irregular")
}

func TestCategoryTotalByNameAndPrefix(t *testing.T) {
	rows := []Row{
		tx("a", -10, "EUR", "2026-01-15", "Food > Groceries"),
		tx("b", -20, "EUR", "2026-01-15", "Food > Restaurants"),
		tx("c", -30, "EUR", "2026-01-15", "Business"),
	}
	byName, _ := CategoryTotal(rows, "Groceries", "")
	eq(t, []any{byName.Count, *byName.Total}, []any{1, -10.0})
	byPrefix, _ := CategoryTotal(rows, "", "Food")
	eq(t, []any{byPrefix.Count, *byPrefix.Total}, []any{2, -30.0})
	bus, _ := CategoryTotal(rows, "", "Bus")
	eq(t, bus.Count, 0)
	lower, _ := CategoryTotal(rows, "", "food")
	eq(t, lower.Count, 2)
	full, _ := CategoryTotal(rows, "food > groceries", "")
	eq(t, full.Count, 1)
}

func TestCategoryTotalMultiCurrencyHasNoScalar(t *testing.T) {
	out, _ := CategoryTotal([]Row{tx("a", -10, "EUR", "2026-01-15", "Food"), tx("b", -10, "USD", "2026-01-15", "Food")}, "", "Food")
	eq(t, out.Totals, Totals{"EUR": -10, "USD": -10})
	if out.Total != nil || out.Currency != nil {
		t.Fatal("multi-currency total must have no scalar")
	}
}

func TestCategoryTotalNeedsExactlyOneSelector(t *testing.T) {
	if _, err := CategoryTotal(nil, "x", "x"); err == nil {
		t.Fatal("both given")
	}
	if _, err := CategoryTotal(nil, "", ""); err == nil {
		t.Fatal("none given")
	}
}

func TestTotalsHaveNoFloatDustButKeepCryptoPrecision(t *testing.T) {
	rows := []Row{
		tx("a", 0.1, "EUR", "2026-01-15", "x"),
		tx("b", 0.2, "EUR", "2026-01-15", "x"),
		tx("c", 0.00012345, "BTC", "2026-01-15", "x"),
	}
	eq(t, Summarize(rows, "counterparty").Totals, Totals{"EUR": 0.3, "BTC": 0.00012345})
}

func TestCashflowSplitsIncomeExpensesNetMonthly(t *testing.T) {
	rows := []Row{
		tx("pay", 2000, "EUR", "2026-01-15", "x"),
		tx("rent", -800, "EUR", "2026-01-05", "x"),
		tx("rent", -800, "EUR", "2026-02-05", "x"),
		tx("gift", 50, "USD", "2026-02-10", "x"),
		{"name": "nodate", "amount": -5.0},
	}
	out, err := CashflowTimeline(rows, "monthly")
	if err != nil {
		t.Fatal(err)
	}
	eq(t, []string{out.Periods[0].Period, out.Periods[1].Period}, []string{"2026-01", "2026-02"})
	eq(t, out.Periods[0].Income, Totals{"EUR": 2000})
	eq(t, out.Periods[0].Expenses, Totals{"EUR": -800})
	eq(t, out.Periods[0].Net, Totals{"EUR": 1200})
	eq(t, out.Periods[1].Net, Totals{"EUR": -800, "USD": 50})
	eq(t, out.UndatedCount, 1)
}

func TestCashflowQuarterlyAndYearlyKeys(t *testing.T) {
	rows := []Row{tx("x", -1, "EUR", "2026-05-01", "x"), tx("x", -1, "EUR", "2026-11-01", "x")}
	q, _ := CashflowTimeline(rows, "quarterly")
	eq(t, []string{q.Periods[0].Period, q.Periods[1].Period}, []string{"2026-Q2", "2026-Q4"})
	y, _ := CashflowTimeline(rows, "yearly")
	eq(t, y.Periods[0].Period, "2026")
	if _, err := CashflowTimeline(rows, "weekly"); err == nil {
		t.Fatal("weekly must fail")
	}
}

func TestBudgetsMatchPathsAndSkipEmpty(t *testing.T) {
	cats := []any{
		map[string]any{"uuid": "a", "name": "Food", "indentation": int64(0), "currency": "EUR",
			"budget": map[string]any{"amount": 500.0, "available": 200.0, "period": "month"}},
		map[string]any{"uuid": "b", "name": "Groceries", "indentation": int64(1), "currency": "EUR",
			"budget": map[string]any{"amount": 300.0, "available": 100.0, "period": "month"}},
		map[string]any{"uuid": "c", "name": "Fun", "indentation": int64(0), "budget": map[string]any{}},
	}
	rows := []Row{
		tx("r", -150, "EUR", "2026-01-15", "Food"),
		tx("r", -100, "EUR", "2026-01-15", "Food > Groceries"),
		tx("pay", 999, "EUR", "2026-01-15", "Food"),
	}
	out := Budgets(cats, rows)
	eq(t, out.UnbudgetedCount, 1)
	eq(t, []string{out.Budgets[0].Path, out.Budgets[1].Path}, []string{"Food", "Food > Groceries"})
	eq(t, out.Budgets[0].Spent, Totals{"EUR": -250}) // income excluded, subtree included
	eq(t, out.Budgets[0].TransactionCount, 2)
	eq(t, out.Budgets[0].Budget.(map[string]any)["available"], 200.0)
	eq(t, out.Budgets[1].Spent, Totals{"EUR": -100})
	eq(t, out.Budgets[1].TransactionCount, 1)
}
