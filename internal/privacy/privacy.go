// Package privacy masks IBANs and account numbers in output.
//
// Counterparty names and purposes are content and stay verbatim; only
// identifiers are masked. Masking keeps the first 2 and last 4 characters,
// so masked values still correlate across calls.
package privacy

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// EnvVar turns masking on by default when set to 1, true, yes or on.
const EnvVar = "MONEYMONEY_MASK_IDS"

// Grouped 4-character blocks (the printed form). Only the country code is
// case-insensitive, so a lowercase word after an IBAN is never swallowed.
var ibanCandidate = regexp.MustCompile(`\b(?i:[A-Z]{2})\d{2}(?: ?[A-Z0-9]{4}){2,7} ?[A-Z0-9]{0,4}\b`)

var ibanShape = regexp.MustCompile(`^[A-Z]{2}\d{2}[A-Z0-9]{11,30}$`)

// Enabled reports whether to mask: an explicit flag wins, otherwise the
// environment decides (off by default).
func Enabled(explicit *bool) bool {
	if explicit != nil {
		return *explicit
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvVar))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// MaskID masks an IBAN or account number. Integers are masked as strings;
// other non-strings are returned unchanged.
func MaskID(v any) any {
	var s string
	switch t := v.(type) {
	case string:
		s = t
	case int64:
		s = strconv.FormatInt(t, 10)
	case int:
		s = strconv.Itoa(t)
	default:
		return v
	}
	return maskString(s)
}

func maskString(s string) string {
	r := []rune(s)
	n := len(r)
	switch {
	case n == 0:
		return s
	case n <= 4:
		return strings.Repeat("*", n)
	case n <= 6:
		return string(r[:2]) + strings.Repeat("*", n-4) + string(r[n-2:])
	}
	return string(r[:2]) + strings.Repeat("*", n-6) + string(r[n-4:])
}

func maskKeys(m map[string]any, keys ...string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	for _, k := range keys {
		if v, ok := out[k]; ok {
			out[k] = MaskID(v)
		}
	}
	return out
}

// MaskAccount returns a copy of an account with iban and accountNumber masked.
func MaskAccount(account map[string]any) map[string]any {
	return maskKeys(account, "iban", "accountNumber")
}

// MaskTransaction returns a copy of a transaction with accountNumber masked.
func MaskTransaction(tx map[string]any) map[string]any {
	return maskKeys(tx, "accountNumber")
}

func compact(s string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s))
}

// ValidIBAN runs the ISO 13616 mod-97 check.
func ValidIBAN(s string) bool {
	c := compact(s)
	if !ibanShape.MatchString(c) {
		return false
	}
	rearranged := c[4:] + c[:4]
	rem := 0
	for _, ch := range rearranged {
		if ch >= 'A' && ch <= 'Z' {
			v := int(ch - 'A' + 10)
			rem = (rem*100 + v) % 97
		} else {
			rem = (rem*10 + int(ch-'0')) % 97
		}
	}
	return rem == 1
}

// MaskText masks valid IBANs inside free text such as statement bodies.
func MaskText(text string) string {
	return ibanCandidate.ReplaceAllStringFunc(text, func(candidate string) string {
		if !ValidIBAN(candidate) {
			return candidate
		}
		return maskString(compact(candidate))
	})
}
