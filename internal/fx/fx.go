// Package fx converts currencies with the ECB's euro reference rates.
//
// Rates come from the ECB's daily XML feed and are cached for 12 hours.
// Conversion cross-multiplies through EUR. Currencies the ECB does not cover
// (it lists about 30) are reported as unconverted, never guessed.
package fx

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	ECBURL   = "https://www.ecb.europa.eu/stats/eurofxref/eurofxref-daily.xml"
	CacheTTL = 12 * time.Hour
)

// RateTable holds units per 1 EUR.
type RateTable struct {
	Rates map[string]float64
	AsOf  string // ECB reference date, YYYY-MM-DD
	Stale bool   // served from an expired cache because fetching failed
}

// Source fetches and caches rates.
type Source struct {
	CachePath string
	Fetch     func() ([]byte, error)
	Now       func() time.Time
}

// DefaultCachePath is ~/Library/Caches/moneymoney-go/ecb-daily.xml on macOS.
func DefaultCachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "moneymoney-go", "ecb-daily.xml")
}

// Default returns a source that fetches from the ECB over HTTPS.
func Default() *Source {
	return &Source{CachePath: DefaultCachePath(), Fetch: fetchECB, Now: time.Now}
}

func fetchECB() ([]byte, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Get(ECBURL)
	if err != nil {
		return nil, fmt.Errorf("could not fetch ECB rates: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("could not fetch ECB rates: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("could not fetch ECB rates: %v", err)
	}
	return body, nil
}

// Parse reads the ECB daily feed.
func Parse(payload []byte) (RateTable, error) {
	dec := xml.NewDecoder(bytes.NewReader(payload))
	t := RateTable{Rates: map[string]float64{}}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return RateTable{}, fmt.Errorf("could not parse ECB rates: %v", err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		var cur, rate string
		for _, a := range start.Attr {
			switch a.Name.Local {
			case "time":
				t.AsOf = a.Value
			case "currency":
				cur = a.Value
			case "rate":
				rate = a.Value
			}
		}
		if cur != "" && rate != "" {
			if r, err := strconv.ParseFloat(rate, 64); err == nil {
				t.Rates[strings.ToUpper(cur)] = r
			}
		}
	}
	if len(t.Rates) == 0 {
		return RateTable{}, errors.New("ECB feed contained no usable rates")
	}
	return t, nil
}

// Get returns cached or fresh rates, falling back to a stale cache when the
// ECB cannot be reached.
func (s *Source) Get() (RateTable, error) {
	cached, err := os.ReadFile(s.CachePath)
	fresh := false
	if err == nil {
		if info, err := os.Stat(s.CachePath); err == nil {
			fresh = s.Now().Sub(info.ModTime()) < CacheTTL
		}
	} else {
		cached = nil
	}
	if fresh && len(cached) > 0 {
		if t, err := Parse(cached); err == nil {
			return t, nil
		}
		cached = nil // corrupt cache: fetch again
	}
	payload, err := s.Fetch()
	var table RateTable
	if err == nil {
		table, err = Parse(payload)
	}
	if err != nil {
		if len(cached) > 0 {
			if t, perr := Parse(cached); perr == nil {
				t.Stale = true
				return t, nil
			}
		}
		return RateTable{}, err
	}
	if os.MkdirAll(filepath.Dir(s.CachePath), 0o755) == nil {
		_ = os.WriteFile(s.CachePath, payload, 0o644) // best effort
	}
	return table, nil
}

// Convert converts amount via EUR cross rates; ok is false when a currency
// is not covered.
func Convert(amount float64, from, to string, rates map[string]float64) (float64, bool) {
	src, dst := strings.ToUpper(from), strings.ToUpper(to)
	if src == dst {
		return amount, true
	}
	if src != "EUR" {
		if _, ok := rates[src]; !ok {
			return 0, false
		}
	}
	if dst != "EUR" {
		if _, ok := rates[dst]; !ok {
			return 0, false
		}
	}
	inEUR := amount
	if src != "EUR" {
		inEUR = amount / rates[src]
	}
	if dst == "EUR" {
		return inEUR, true
	}
	return inEUR * rates[dst], true
}
