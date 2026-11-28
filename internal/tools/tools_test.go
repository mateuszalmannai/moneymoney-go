package tools

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mateuszalmannai/moneymoney-go/internal/bridge"
	"github.com/mateuszalmannai/moneymoney-go/internal/fx"
	"github.com/mateuszalmannai/moneymoney-go/internal/privacy"
	"github.com/mateuszalmannai/moneymoney-go/internal/statements"
)

type fakeSource struct {
	accounts, categories, portfolio any
	accountsErr, categoriesErr      error
	tx                              func(q bridge.TxQuery) (any, error)
	queries                         []bridge.TxQuery
	portfolioAccount                string
}

func (f *fakeSource) Accounts(time.Duration) (any, error) { return f.accounts, f.accountsErr }
func (f *fakeSource) Categories() (any, error)            { return f.categories, f.categoriesErr }
func (f *fakeSource) Portfolio(a string) (any, error) {
	f.portfolioAccount = a
	return f.portfolio, nil
}
func (f *fakeSource) Transactions(q bridge.TxQuery) (any, error) {
	f.queries = append(f.queries, q)
	if f.tx == nil {
		return []any{}, nil
	}
	return f.tx(q)
}

func rows(r ...map[string]any) func(bridge.TxQuery) (any, error) {
	list := make([]any, len(r))
	for i, m := range r {
		list[i] = m
	}
	return func(bridge.TxQuery) (any, error) { return list, nil }
}

var today = time.Date(2026, 11, 28, 10, 0, 0, 0, time.Local)

func env(src *fakeSource) *Env {
	return &Env{Src: src, Now: func() time.Time { return today },
		Rates: func() (fx.RateTable, error) {
			return fx.RateTable{Rates: map[string]float64{"USD": 1.1}, AsOf: "d"}, nil
		}}
}

// decode round-trips a payload through JSON, as the CLI prints it.
func decode(t *testing.T, v any, err error) map[string]any {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

func tx(name string, amount float64, currency string, extra ...string) map[string]any {
	m := map[string]any{"name": name, "amount": amount, "currency": currency,
		"bookingDate": "2026-02-15", "purpose": "ref"}
	for i := 0; i+1 < len(extra); i += 2 {
		m[extra[i]] = extra[i+1]
	}
	return m
}

func TestAccountsAndCategoriesEnvelopes(t *testing.T) {
	src := &fakeSource{accounts: []any{map[string]any{"name": "Giro", "balance": 10.0}},
		categories: []any{map[string]any{"name": "Food"}}}
	e := env(src)
	out, err := e.Accounts(nil)
	eq(t, decode(t, out, err), map[string]any{"accounts": []any{map[string]any{"name": "Giro", "balance": 10.0}}})
	out, err = e.Categories()
	eq(t, decode(t, out, err), map[string]any{"categories": []any{map[string]any{"name": "Food"}}})
}

func TestAccountsMasking(t *testing.T) {
	t.Setenv(privacy.EnvVar, "")
	src := &fakeSource{accounts: []any{map[string]any{"iban": "DE001234", "name": "G"}}}
	e := env(src)
	iban := func(mask *bool) any {
		out, err := e.Accounts(mask)
		return decode(t, out, err)["accounts"].([]any)[0].(map[string]any)["iban"]
	}
	yes := true
	eq(t, iban(nil), "DE001234")
	eq(t, iban(&yes), "DE**1234")
	t.Setenv(privacy.EnvVar, "1")
	eq(t, iban(nil), "DE**1234")
}

func TestPortfolioUnwrapsAndPassesAccount(t *testing.T) {
	src := &fakeSource{portfolio: map[string]any{"creator": "MoneyMoney", "portfolio": []any{map[string]any{"name": "AAPL"}}}}
	out, err := env(src).Portfolio("Depot")
	eq(t, decode(t, out, err), map[string]any{"account": "Depot", "positions": []any{map[string]any{"name": "AAPL"}}})
	eq(t, src.portfolioAccount, "Depot")
	out, err = env(src).Portfolio("")
	eq(t, decode(t, out, err)["account"], nil)
}

func TestTransactionsDefaultTo90Days(t *testing.T) {
	src := &fakeSource{}
	out, err := env(src).Transactions(TxParams{Limit: DefaultLimit})
	body := decode(t, out, err)
	eq(t, src.queries[0].From, "2026-08-30")
	eq(t, body["from_date"], "2026-08-30")
	eq(t, body["total_count"], 0.0)
	eq(t, body["truncated"], false)
	eq(t, body["transactions"], []any{})
}

func TestTransactionsTruncateWithCounts(t *testing.T) {
	var list []map[string]any
	for i := range 5 {
		list = append(list, map[string]any{"id": float64(i)})
	}
	out, err := env(&fakeSource{tx: rows(list...)}).Transactions(TxParams{From: "2026-01-01", Limit: 2})
	body := decode(t, out, err)
	eq(t, body["total_count"], 5.0)
	eq(t, body["truncated"], true)
	eq(t, body["transactions"], []any{map[string]any{"id": 0.0}, map[string]any{"id": 1.0}})
}

func TestTransactionsRejectBadLimit(t *testing.T) {
	for _, l := range []int{0, MaxLimit + 1} {
		if _, err := env(&fakeSource{}).Transactions(TxParams{Limit: l}); err == nil {
			t.Fatal(l)
		}
	}
}

func TestTransactionsUnwrapAndJoinCategories(t *testing.T) {
	src := &fakeSource{
		tx: func(bridge.TxQuery) (any, error) {
			return map[string]any{"creator": "MoneyMoney", "transactions": []any{
				map[string]any{"id": 1.0, "categoryUuid": "uuid-food"},
				map[string]any{"id": 2.0, "categoryUuid": "uuid-unknown"},
				map[string]any{"id": 3.0},
			}}, nil
		},
		categories: []any{map[string]any{"uuid": "uuid-food", "name": "Food"}},
	}
	out, err := env(src).Transactions(TxParams{From: "2026-01-01", Limit: 10})
	list := decode(t, out, err)["transactions"].([]any)
	eq(t, list[0].(map[string]any)["category"], "Food")
	eq(t, list[0].(map[string]any)["category_path"], "Food")
	if _, ok := list[1].(map[string]any)["category"]; ok {
		t.Fatal("unknown uuid must stay unresolved")
	}
}

func TestJoinsAreBestEffortAndNeverOverwrite(t *testing.T) {
	src := &fakeSource{tx: rows(map[string]any{"categoryUuid": "c1", "accountUuid": "u1"}),
		categoriesErr: errors.New("nope"), accountsErr: errors.New("down")}
	out, err := env(src).Transactions(TxParams{From: "2026-01-01", Limit: 10})
	eq(t, decode(t, out, err)["transactions"], []any{map[string]any{"categoryUuid": "c1", "accountUuid": "u1"}})

	src = &fakeSource{
		tx: rows(map[string]any{"accountUuid": "u1", "account": "orig", "categoryUuid": "c1",
			"category": "orig", "category_path": "orig"}, map[string]any{"accountUuid": "u1"}),
		accounts:   []any{map[string]any{"uuid": "u1", "name": "Giro"}},
		categories: []any{map[string]any{"uuid": "c1", "name": "Food", "indentation": int64(0)}},
	}
	out, err = env(src).Transactions(TxParams{From: "2026-01-01", Limit: 10})
	list := decode(t, out, err)["transactions"].([]any)
	first := list[0].(map[string]any)
	eq(t, []any{first["account"], first["category"], first["category_path"]}, []any{"orig", "orig", "orig"})
	eq(t, list[1].(map[string]any)["account"], "Giro")
}

func TestTransactionsMaskRows(t *testing.T) {
	t.Setenv(privacy.EnvVar, "")
	yes := true
	out, err := env(&fakeSource{tx: rows(map[string]any{"accountNumber": "987654"})}).
		Transactions(TxParams{Limit: 10, Mask: &yes})
	eq(t, decode(t, out, err)["transactions"].([]any)[0].(map[string]any)["accountNumber"], "98**54")
}

func TestSearchFiltersTextAndAmount(t *testing.T) {
	src := &fakeSource{tx: rows(
		tx("FreshMart Market", -40, "EUR", "purpose", "groceries"),
		tx("FuelStop", -50, "EUR", "purpose", "fuel"),
		tx("FreshMart Express", -5, "EUR", "purpose", "snack"),
	)}
	f := func(v float64) *float64 { return &v }
	search := func(p SearchParams) map[string]any {
		p.Limit = DefaultLimit
		out, err := env(src).Search(p)
		return decode(t, out, err)
	}
	body := search(SearchParams{Counterparty: "freshmart", MinAmount: f(-10)})
	eq(t, body["matched_count"], 1.0)
	eq(t, body["transactions"].([]any)[0].(map[string]any)["name"], "FreshMart Express")
	eq(t, search(SearchParams{Purpose: "FUEL"})["matched_count"], 1.0)
	eq(t, search(SearchParams{MaxAmount: f(-45)})["matched_count"], 1.0)
}

func TestCounterpartiesRankAndConvert(t *testing.T) {
	src := &fakeSource{tx: rows(tx("A-shop", -10, "EUR"), tx("A-shop", -10, "EUR"), tx("Big", -100, "USD"))}
	names := func(body map[string]any) []string {
		var n []string
		for _, c := range body["counterparties"].([]any) {
			n = append(n, c.(map[string]any)["name"].(string))
		}
		return n
	}
	out, err := env(src).Counterparties(RangeParams{}, 5, "")
	eq(t, names(decode(t, out, err)), []string{"A-shop", "Big"})
	out, err = env(src).Counterparties(RangeParams{}, 5, "eur")
	body := decode(t, out, err)
	eq(t, names(body), []string{"Big", "A-shop"})
	eq(t, body["counterparties"].([]any)[0].(map[string]any)["converted_total"], -90.91)
	eq(t, body["unconverted_currencies"], []any{})
	eq(t, body["convert_to"], "EUR")
	if _, err := env(src).Counterparties(RangeParams{}, 0, ""); err == nil {
		t.Fatal("top 0")
	}
}

func TestCounterpartiesReportUnconvertedAndSurviveOutage(t *testing.T) {
	e := env(&fakeSource{tx: rows(tx("x", -5, "VND"))})
	e.Rates = func() (fx.RateTable, error) {
		return fx.RateTable{Rates: map[string]float64{"USD": 1.1}, AsOf: "d", Stale: true}, nil
	}
	out, err := e.Counterparties(RangeParams{}, 10, "EUR")
	body := decode(t, out, err)
	eq(t, body["unconverted_currencies"], []any{"VND"})
	eq(t, body["rates_stale"], true)

	e.Rates = func() (fx.RateTable, error) { return fx.RateTable{}, errors.New("offline") }
	out, err = e.Counterparties(RangeParams{}, 10, "EUR")
	body = decode(t, out, err)
	eq(t, body["fx_error"], "offline")
	eq(t, body["counterparties"].([]any)[0].(map[string]any)["name"], "x")
}

func TestRecurringPassesThrough(t *testing.T) {
	var list []map[string]any
	for _, d := range []string{"2026-01-01", "2026-02-01", "2026-03-01", "2026-04-01"} {
		m := tx("Sub", -9, "EUR")
		m["bookingDate"] = d
		list = append(list, m)
	}
	out, err := env(&fakeSource{tx: rows(list...)}).Recurring(RangeParams{}, 3)
	sub := decode(t, out, err)["subscriptions"].([]any)[0].(map[string]any)
	eq(t, []any{sub["name"], sub["cadence"]}, []any{"Sub", "monthly"})
	if _, err := env(&fakeSource{}).Recurring(RangeParams{}, 1); err == nil {
		t.Fatal("min 1")
	}
}

func TestCompareMerges(t *testing.T) {
	src := &fakeSource{tx: func(q bridge.TxQuery) (any, error) {
		if q.To == "2026-01-31" {
			return []any{tx("s", -1, "EUR", "category", "Food")}, nil
		}
		return []any{tx("s", -2, "EUR")}, nil
	}}
	out, err := env(src).Compare(CompareParams{FromA: "2026-01-01", ToA: "2026-01-31",
		FromB: "2026-02-01", ToB: "2026-02-28", GroupBy: "category"})
	body := decode(t, out, err)
	eq(t, []any{body["count_a"], body["count_b"]}, []any{1.0, 1.0})
	eq(t, body["totals_a"], map[string]any{"EUR": -1.0})
	eq(t, len(body["groups"].([]any)), 2)
	if _, err := env(src).Compare(CompareParams{GroupBy: "x"}); err == nil {
		t.Fatal("group by x")
	}
}

func TestCategoryTotalWithConversion(t *testing.T) {
	src := &fakeSource{tx: rows(tx("s", -110, "USD", "category", "Food"))}
	out, err := env(src).CategoryTotal("", "Food", RangeParams{}, "EUR")
	body := decode(t, out, err)
	eq(t, body["count"], 1.0)
	if math.Abs(body["converted_total"].(float64)+100) > 1e-9 {
		t.Fatal(body["converted_total"])
	}
	eq(t, body["total"], -110.0)
	if _, err := env(src).CategoryTotal("", "", RangeParams{}, ""); err == nil {
		t.Fatal("none")
	}
	if _, err := env(src).CategoryTotal("a", "b", RangeParams{}, ""); err == nil {
		t.Fatal("both")
	}
}

func TestCashflowReportsPeriods(t *testing.T) {
	src := &fakeSource{tx: rows(
		map[string]any{"bookingDate": "2026-01-10", "amount": 100.0, "currency": "EUR"},
		map[string]any{"bookingDate": "2026-01-20", "amount": -40.0, "currency": "EUR"},
	)}
	out, err := env(src).Cashflow(RangeParams{From: "2026-01-01", To: "2026-01-31"}, "monthly", "")
	eq(t, decode(t, out, err)["periods"], []any{map[string]any{"period": "2026-01", "count": 2.0,
		"income": map[string]any{"EUR": 100.0}, "expenses": map[string]any{"EUR": -40.0}, "net": map[string]any{"EUR": 60.0}}})
	out, err = env(src).Cashflow(RangeParams{}, "monthly", "USD")
	p := decode(t, out, err)["periods"].([]any)[0].(map[string]any)
	eq(t, p["converted_net"], 66.0)
	if _, err := env(src).Cashflow(RangeParams{}, "daily", ""); err == nil {
		t.Fatal("daily")
	}
}

func TestBudgetsDefaultToCurrentMonth(t *testing.T) {
	src := &fakeSource{categories: []any{map[string]any{"uuid": "a", "name": "Food", "currency": "EUR",
		"budget": map[string]any{"amount": 500.0, "available": 200.0, "period": "month"}}}}
	out, err := env(src).Budgets("", "", "")
	body := decode(t, out, err)
	eq(t, body["from_date"], "2026-11-01")
	b := body["budgets"].([]any)[0].(map[string]any)
	eq(t, b["path"], "Food")
	eq(t, b["spent"], map[string]any{})
	src.categories = map[string]any{"oops": 1.0}
	if _, err := env(src).Budgets("", "", ""); err == nil {
		t.Fatal("bad categories")
	}
}

func TestStatusStates(t *testing.T) {
	out, err := env(&fakeSource{accounts: []any{map[string]any{}, map[string]any{}}}).Status()
	eq(t, decode(t, out, err), map[string]any{"moneymoney_running": true, "database_unlocked": true, "account_count": 2.0})
	out, err = env(&fakeSource{accountsErr: bridge.ErrLocked}).Status()
	eq(t, decode(t, out, err), map[string]any{"moneymoney_running": true, "database_unlocked": false})
	out, err = env(&fakeSource{accountsErr: bridge.TimeoutError{After: time.Second}}).Status()
	body := decode(t, out, err)
	eq(t, []any{body["moneymoney_running"], body["database_unlocked"]}, []any{true, nil})
	out, err = env(&fakeSource{accountsErr: errors.New("Application isn't running")}).Status()
	eq(t, decode(t, out, err)["moneymoney_running"], false)
}

func TestStatementsTruncateAndMask(t *testing.T) {
	base := t.TempDir()
	t.Setenv(statements.EnvVar, base)
	t.Setenv(privacy.EnvVar, "")
	dir := filepath.Join(base, "A")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pdf := "%PDF-1.5\n1 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n" +
		"2 0 obj\n<< /Length 60 >>\nstream\nBT /F1 12 Tf (IBAN DE89370400440532013000) Tj ET\nendstream\nendobj\n"
	for _, n := range []string{"1.pdf", "2.pdf", "3.pdf"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(pdf), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e := env(&fakeSource{})
	out, err := e.Statements("", "", "", 2)
	body := decode(t, out, err)
	eq(t, body["total_count"], 3.0)
	eq(t, body["truncated"], true)
	if _, ok := body["statements"].([]any)[0].(map[string]any)["path"]; ok {
		t.Fatal("paths must not leak")
	}
	if _, err := e.Statements("", "", "", 0); err == nil {
		t.Fatal("limit 0")
	}

	text := func(mask *bool) string {
		st, err := e.Statement("", "A", "1.pdf", 8000, mask)
		return decode(t, st, err)["text"].(string)
	}
	yes, no := true, false
	if !strings.Contains(text(nil), "DE89370400440532013000") || !strings.Contains(text(&yes), "DE****") {
		t.Fatal("mask on request")
	}
	t.Setenv(privacy.EnvVar, "1")
	if !strings.Contains(text(nil), "DE****") || !strings.Contains(text(&no), "DE89370400440532013000") {
		t.Fatal("env default and reveal")
	}
	if _, err := e.Statement("", "A", "missing.pdf", 10, nil); err == nil {
		t.Fatal("missing")
	}
}
