// Package bridge talks to the MoneyMoney macOS app through its AppleScript
// API, read-only.
//
// MoneyMoney's database is encrypted, so the only supported way to read it
// from outside the app is AppleScript, which returns XML property lists. This
// package runs osascript and converts the result to plain JSON-ready values.
// The app must be running with its database unlocked.
package bridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mateuszalmannai/moneymoney-go/internal/plist"
)

const AppName = "MoneyMoney"

// Healthy exports take well under a second, so a hang means MoneyMoney is
// busy, blocked or gone, not slow. Bulk exports get extra headroom.
const (
	DefaultTimeout = 30 * time.Second
	BulkTimeout    = 60 * time.Second
)

// ErrLocked means the database must be unlocked in the app first.
var ErrLocked = errors.New("MoneyMoney database is locked. Unlock it in the MoneyMoney app and try again")

// ErrNoOsascript means this is not macOS.
var ErrNoOsascript = errors.New("osascript not found; moneymoney requires macOS")

// TimeoutError means MoneyMoney did not answer in time.
type TimeoutError struct{ After time.Duration }

func (e TimeoutError) Error() string {
	return fmt.Sprintf("MoneyMoney did not answer within %v. It may be busy (bank sync), "+
		"blocked by an open dialog, or not running; check the app and retry", e.After)
}

// Runner executes one AppleScript source and returns its stdout and stderr.
type Runner func(ctx context.Context, script string) (stdout, stderr []byte, err error)

// Client exports data from MoneyMoney.
type Client struct {
	Run Runner
}

// New returns a client that shells out to osascript.
func New() *Client { return &Client{Run: osascript} }

func osascript(ctx context.Context, script string) ([]byte, []byte, error) {
	path, err := exec.LookPath("osascript")
	if err != nil {
		return nil, nil, ErrNoOsascript
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, path, "-e", script)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// Quote escapes a string for an AppleScript double-quoted literal.
func Quote(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

// ValidateDate checks a YYYY-MM-DD date.
func ValidateDate(value, name string) error {
	if _, err := time.Parse("2006-01-02", value); err != nil {
		return fmt.Errorf("%s must be YYYY-MM-DD, got %q", name, value)
	}
	return nil
}

// AppleScript runs `tell application "MoneyMoney" to <command>`.
func (c *Client) AppleScript(command string, timeout time.Duration) ([]byte, error) {
	script := fmt.Sprintf(`tell application "%s" to %s`, AppName, command)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	stdout, stderr, err := c.Run(ctx, script)
	if errors.Is(err, ErrNoOsascript) {
		return nil, err
	}
	if ctx.Err() == context.DeadlineExceeded {
		return nil, TimeoutError{After: timeout}
	}
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(stdout))
		}
		if msg == "" {
			msg = err.Error()
		}
		// -2720 is generic (locked DB, invalid format or account, ...), so
		// only the message text identifies a locked database.
		if strings.Contains(msg, "Locked database") {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("MoneyMoney AppleScript error: %s", msg)
	}
	return stdout, nil
}

// ToValidUTF8 replaces every invalid byte with U+FFFD, one per byte.
func ToValidUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		sb.WriteRune(r) // RuneError for each invalid byte
		b = b[size:]
	}
	return sb.String()
}

var noon = 12 * time.Hour

// JSONable converts decoded plist values to JSON-ready ones: dates become
// ISO strings, data becomes text, and embedded "icon" images are dropped.
func JSONable(v any) any {
	switch t := v.(type) {
	case time.Time:
		// MoneyMoney stamps date-only fields at exactly 12:00 to defeat
		// timezone day-shifting; only a different time is a real timestamp.
		h, m, s := t.Clock()
		sinceMidnight := time.Duration(h)*time.Hour + time.Duration(m)*time.Minute +
			time.Duration(s)*time.Second + time.Duration(t.Nanosecond())
		if sinceMidnight == 0 || sinceMidnight == noon {
			return t.Format("2006-01-02")
		}
		return t.Format("2006-01-02T15:04:05")
	case []byte:
		return ToValidUTF8(t)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if k == "icon" {
				continue // binary bloat, useless to an LLM
			}
			out[k] = JSONable(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = JSONable(val)
		}
		return out
	}
	return v
}

func (c *Client) exportPlist(command string, timeout time.Duration) (any, error) {
	out, err := c.AppleScript(command, timeout)
	if err != nil {
		return nil, err
	}
	parsed, err := plist.Decode([]byte(ToValidUTF8(out)))
	if err != nil {
		return nil, fmt.Errorf("could not parse MoneyMoney response: %v", err)
	}
	return JSONable(parsed), nil
}

// Accounts lists all accounts with balances.
func (c *Client) Accounts(timeout time.Duration) (any, error) {
	return c.exportPlist("export accounts", timeout)
}

// Categories lists all categories as a flat list with indentation levels.
func (c *Client) Categories() (any, error) {
	return c.exportPlist("export categories", DefaultTimeout)
}

// TxQuery filters a transaction export. Account accepts a UUID, IBAN,
// account number, account name or group name; Category a UUID or name, with
// backslashes for nesting (Food\Groceries). Dates are YYYY-MM-DD.
type TxQuery struct {
	From, To, Account, Category string
}

// Command builds the AppleScript export command for q.
func (q TxQuery) Command() (string, error) {
	if err := ValidateDate(q.From, "from date"); err != nil {
		return "", err
	}
	parts := []string{"export transactions"}
	if q.Account != "" {
		parts = append(parts, fmt.Sprintf(`from account "%s"`, Quote(q.Account)))
	}
	if q.Category != "" {
		parts = append(parts, fmt.Sprintf(`from category "%s"`, Quote(q.Category)))
	}
	parts = append(parts, fmt.Sprintf(`from date "%s"`, q.From))
	if q.To != "" {
		if err := ValidateDate(q.To, "to date"); err != nil {
			return "", err
		}
		parts = append(parts, fmt.Sprintf(`to date "%s"`, q.To))
	}
	parts = append(parts, `as "plist"`)
	return strings.Join(parts, " "), nil
}

// Transactions exports transactions; the result is {"creator", "transactions"}.
func (c *Client) Transactions(q TxQuery) (any, error) {
	cmd, err := q.Command()
	if err != nil {
		return nil, err
	}
	return c.exportPlist(cmd, BulkTimeout)
}

// PortfolioCommand builds the AppleScript export command for holdings.
func PortfolioCommand(account string) string {
	if account == "" {
		return `export portfolio as "plist"`
	}
	return fmt.Sprintf(`export portfolio from account "%s" as "plist"`, Quote(account))
}

// Portfolio exports securities holdings; the result is {"creator", "portfolio"}.
func (c *Client) Portfolio(account string) (any, error) {
	return c.exportPlist(PortfolioCommand(account), BulkTimeout)
}
