package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mateuszalmannai/moneymoney-go/internal/bridge"
	"github.com/mateuszalmannai/moneymoney-go/internal/fx"
	"github.com/mateuszalmannai/moneymoney-go/internal/tools"
)

type src struct{ queries []bridge.TxQuery }

func (s *src) Accounts(time.Duration) (any, error) {
	return []any{map[string]any{"name": "Giro", "iban": "DE89370400440532013000"}}, nil
}
func (s *src) Categories() (any, error)      { return []any{}, nil }
func (s *src) Portfolio(string) (any, error) { return []any{}, nil }
func (s *src) Transactions(q bridge.TxQuery) (any, error) {
	s.queries = append(s.queries, q)
	return []any{
		map[string]any{"name": "Shop", "amount": -10.0, "currency": "EUR", "bookingDate": "2026-10-01", "purpose": "x"},
		map[string]any{"name": "Pay", "amount": 100.0, "currency": "EUR", "bookingDate": "2026-10-02", "purpose": "y"},
	}, nil
}

func call(t *testing.T, args ...string) (map[string]any, *src, error) {
	t.Helper()
	s := &src{}
	env := &tools.Env{Src: s, Now: time.Now, Rates: func() (fx.RateTable, error) {
		return fx.RateTable{}, errors.New("offline")
	}}
	var out bytes.Buffer
	err := run(args, &out, env)
	if err != nil {
		return nil, s, err
	}
	var m map[string]any
	if jerr := json.Unmarshal(out.Bytes(), &m); jerr != nil {
		t.Fatalf("%v: %s", jerr, out.String())
	}
	return m, s, nil
}

func isUsage(err error) bool {
	var u usageError
	return errors.As(err, &u)
}

func TestSearchFlagsReachTheQuery(t *testing.T) {
	body, s, err := call(t, "search", "--from", "2026-10-01", "--account", "Giro", "--max-amount", "-5", "--counterparty", "shop")
	if err != nil {
		t.Fatal(err)
	}
	if s.queries[0] != (bridge.TxQuery{From: "2026-10-01", Account: "Giro"}) {
		t.Fatalf("%+v", s.queries[0])
	}
	if body["matched_count"] != 1.0 || body["max_amount"] != -5.0 {
		t.Fatalf("%v", body)
	}
}

func TestMaskFlagIsTriState(t *testing.T) {
	t.Setenv("MONEYMONEY_MASK_IDS", "1")
	iban := func(args ...string) string {
		body, _, err := call(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		return body["accounts"].([]any)[0].(map[string]any)["iban"].(string)
	}
	if !strings.Contains(iban("accounts"), "*") {
		t.Fatal("env default should mask")
	}
	if iban("accounts", "--mask-ids=false") != "DE89370400440532013000" {
		t.Fatal("--mask-ids=false should reveal")
	}
}

func TestFxOutageStillAnswers(t *testing.T) {
	body, _, err := call(t, "cashflow", "--convert-to", "USD")
	if err != nil || body["fx_error"] != "offline" || len(body["periods"].([]any)) != 1 {
		t.Fatal(body, err)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"nope"},
		{"accounts", "--from", "2026-01-01"}, // flag not valid for this command
		{"transactions", "--from", "01.10.2026"},
		{"compare", "--from-a", "2026-01-01"},
		{"category-total"},
		{"category-total", "--category", "a", "--prefix", "b"},
		{"statement", "only-one"},
		{"status", "extra"},
	} {
		if _, _, err := call(t, args...); !isUsage(err) {
			t.Errorf("%v: want usage error, got %v", args, err)
		}
	}
}

func TestRuntimeErrorsAreNotUsageErrors(t *testing.T) {
	_, _, err := call(t, "transactions", "--limit", "0")
	if err == nil || isUsage(err) {
		t.Fatal(err)
	}
}

func TestStatementsDirFlag(t *testing.T) {
	t.Setenv("MONEYMONEY_STATEMENTS_DIR", "")
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "Giro"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Giro", "2026-10.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	body, _, err := call(t, "statements", "--dir", dir)
	if err != nil || body["total_count"] != 1.0 {
		t.Fatal(body, err)
	}
	body, _, err = call(t, "statement", "Giro", "2026-10.txt", "--dir", dir)
	if err != nil || body["extraction"] != "unavailable" {
		t.Fatal(body, err)
	}
	if _, _, err := call(t, "statements", "--dir", filepath.Join(dir, "absent")); err == nil || isUsage(err) {
		t.Fatal("missing --dir folder should be a runtime error:", err)
	}
}
