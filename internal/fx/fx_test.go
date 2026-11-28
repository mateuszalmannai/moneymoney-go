package fx

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

const sampleXML = `<?xml version="1.0" encoding="UTF-8"?>
<gesmes:Envelope xmlns:gesmes="http://www.gesmes.org/xml/2002-08-01" xmlns="http://www.ecb.int/vocabulary/2002-08-01/eurofxref">
  <Cube>
    <Cube time="2026-10-06">
      <Cube currency="USD" rate="1.1000"/>
      <Cube currency="JPY" rate="165.00"/>
      <Cube currency="MYR" rate="4.8000"/>
    </Cube>
  </Cube>
</gesmes:Envelope>
`

func TestParseExtractsTable(t *testing.T) {
	table, err := Parse([]byte(sampleXML))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(table.Rates, map[string]float64{"USD": 1.1, "JPY": 165, "MYR": 4.8}) ||
		table.AsOf != "2026-10-06" || table.Stale {
		t.Fatalf("%+v", table)
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	if _, err := Parse([]byte("<html>nope</html>")); err == nil {
		t.Fatal("want error")
	}
}

func approx(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestConvertCrossAndIdentity(t *testing.T) {
	rates := map[string]float64{"USD": 1.1, "JPY": 165}
	v, _ := Convert(110, "USD", "EUR", rates)
	approx(t, v, 100)
	v, _ = Convert(100, "EUR", "JPY", rates)
	approx(t, v, 16500)
	v, _ = Convert(110, "usd", "JPY", rates)
	approx(t, v, 16500)
	v, ok := Convert(5, "VND", "VND", rates)
	if !ok || v != 5 {
		t.Fatal(v, ok)
	}
	if _, ok := Convert(5, "VND", "EUR", rates); ok {
		t.Fatal("VND->EUR")
	}
	if _, ok := Convert(5, "EUR", "VND", rates); ok {
		t.Fatal("EUR->VND")
	}
}

func source(t *testing.T, cache []byte, age time.Duration, fetch func() ([]byte, error)) *Source {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ecb.xml")
	if cache != nil {
		if err := os.WriteFile(path, cache, 0o644); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-age)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	return &Source{CachePath: path, Fetch: fetch, Now: time.Now}
}

func offline() ([]byte, error) { return nil, errors.New("offline") }

func TestGetPrefersFreshCache(t *testing.T) {
	s := source(t, []byte(sampleXML), time.Minute, func() ([]byte, error) {
		t.Fatal("must not fetch")
		return nil, nil
	})
	table, err := s.Get()
	if err != nil || table.Rates["USD"] != 1.1 || table.Stale {
		t.Fatal(table, err)
	}
}

func TestGetServesStaleCacheWhenFetchFails(t *testing.T) {
	table, err := source(t, []byte(sampleXML), CacheTTL+time.Minute, offline).Get()
	if err != nil || !table.Stale || table.AsOf != "2026-10-06" {
		t.Fatal(table, err)
	}
}

func TestGetRefetchesCorruptFreshCacheAndWritesIt(t *testing.T) {
	s := source(t, []byte("<html>poisoned</html>"), time.Minute, func() ([]byte, error) { return []byte(sampleXML), nil })
	table, err := s.Get()
	if err != nil || table.Rates["USD"] != 1.1 || table.Stale {
		t.Fatal(table, err)
	}
	if b, _ := os.ReadFile(s.CachePath); string(b) != sampleXML {
		t.Fatal("cache not rewritten")
	}
}

func TestGetFailsWhenNothingAvailable(t *testing.T) {
	if _, err := source(t, nil, 0, offline).Get(); err == nil {
		t.Fatal("want error")
	}
}
