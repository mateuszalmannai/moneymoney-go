package bridge

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

const samplePlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<array>
	<dict>
		<key>name</key>
		<string>Girokonto &amp; Co</string>
		<key>bookingDate</key>
		<date>2026-10-01T00:00:00Z</date>
		<key>valueDate</key>
		<date>2026-10-02T12:00:00Z</date>
		<key>amount</key>
		<real>12.5</real>
		<key>accountNumber</key>
		<integer>1234567890</integer>
		<key>booked</key>
		<true/>
		<key>icon</key>
		<data>iVBORw0KGgo=</data>
		<key>budget</key>
		<dict/>
		<key>tags</key>
		<array><string>a</string></array>
	</dict>
</array>
</plist>
`

type fake struct {
	script         string
	stdout, stderr string
	err            error
	ctxErr         bool
}

func (f *fake) client() *Client {
	return &Client{Run: func(ctx context.Context, script string) ([]byte, []byte, error) {
		f.script = script
		if f.ctxErr {
			<-ctx.Done()
			return nil, nil, ctx.Err()
		}
		return []byte(f.stdout), []byte(f.stderr), f.err
	}}
}

func TestQuoteEscapesBackslashAndQuotes(t *testing.T) {
	if got := Quote(`a"b\c`); got != `a\"b\\c` {
		t.Fatalf("got %q", got)
	}
}

func TestValidateDate(t *testing.T) {
	if err := ValidateDate("2026-10-07", "from date"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"07.10.2026", "", "2026-13-01"} {
		if err := ValidateDate(bad, "from date"); err == nil || !strings.Contains(err.Error(), "YYYY-MM-DD") {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestAppleScriptWrapsCommand(t *testing.T) {
	f := &fake{stdout: "ok"}
	out, err := f.client().AppleScript("export accounts", time.Second)
	if err != nil || string(out) != "ok" {
		t.Fatal(out, err)
	}
	if f.script != `tell application "MoneyMoney" to export accounts` {
		t.Fatalf("script %q", f.script)
	}
}

func TestAppleScriptErrors(t *testing.T) {
	locked := &fake{stderr: "execution error: MoneyMoney got an error: Locked database. (-2720)", err: errors.New("exit 1")}
	if _, err := locked.client().AppleScript("x", time.Second); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked: %v", err)
	}
	// -2720 is shared by many MoneyMoney errors; only the message means locked.
	generic := &fake{stderr: "MoneyMoney got an error: Invalid file format X. (-2720)", err: errors.New("exit 1")}
	if _, err := generic.client().AppleScript("x", time.Second); errors.Is(err, ErrLocked) || !strings.Contains(err.Error(), "Invalid file format") {
		t.Fatalf("generic: %v", err)
	}
	missing := &fake{err: ErrNoOsascript}
	if _, err := missing.client().AppleScript("x", time.Second); !errors.Is(err, ErrNoOsascript) {
		t.Fatalf("missing: %v", err)
	}
}

func TestAppleScriptTimeout(t *testing.T) {
	f := &fake{ctxErr: true}
	_, err := f.client().AppleScript("x", 10*time.Millisecond)
	var te TimeoutError
	if !errors.As(err, &te) || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("got %v", err)
	}
}

func TestTimeoutsFailFast(t *testing.T) {
	if DefaultTimeout > 30*time.Second || BulkTimeout > 60*time.Second {
		t.Fatal("hangs must surface in seconds, not minutes")
	}
}

func TestExportParsesPlist(t *testing.T) {
	f := &fake{stdout: samplePlist}
	got, err := f.client().Accounts(DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	want := []any{map[string]any{
		"name": "Girokonto & Co", "bookingDate": "2026-10-01", "valueDate": "2026-10-02",
		"amount": 12.5, "accountNumber": int64(1234567890), "booked": true,
		"budget": map[string]any{}, "tags": []any{"a"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestExportRejectsGarbage(t *testing.T) {
	f := &fake{stdout: "not xml"}
	if _, err := f.client().Categories(); err == nil || !strings.Contains(err.Error(), "could not parse") {
		t.Fatalf("got %v", err)
	}
}

func TestJSONableTimesAndBytes(t *testing.T) {
	if got := JSONable(time.Date(2026, 10, 7, 14, 30, 0, 0, time.UTC)); got != "2026-10-07T14:30:00" {
		t.Fatal(got)
	}
	if got := JSONable(time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)); got != "2026-10-07" {
		t.Fatal(got)
	}
	if got := JSONable([]byte{0xff, 0xfe}); got != "��" {
		t.Fatalf("%q", got)
	}
}

func TestTransactionCommand(t *testing.T) {
	cmd, err := TxQuery{From: "2026-01-01", To: "2026-03-31", Account: `My "Bank"`, Category: `Food\Groceries`}.Command()
	if err != nil {
		t.Fatal(err)
	}
	want := `export transactions from account "My \"Bank\"" from category "Food\\Groceries" from date "2026-01-01" to date "2026-03-31" as "plist"`
	if cmd != want {
		t.Fatalf("got  %s\nwant %s", cmd, want)
	}
	cmd, _ = TxQuery{From: "2026-01-01"}.Command()
	if cmd != `export transactions from date "2026-01-01" as "plist"` {
		t.Fatal(cmd)
	}
	if _, err := (TxQuery{From: "01.01.2026"}).Command(); err == nil || !strings.Contains(err.Error(), "from date") {
		t.Fatal(err)
	}
	if _, err := (TxQuery{From: "2026-01-01", To: "tomorrow"}).Command(); err == nil || !strings.Contains(err.Error(), "to date") {
		t.Fatal(err)
	}
}

func TestPortfolioCommand(t *testing.T) {
	if PortfolioCommand("") != `export portfolio as "plist"` ||
		PortfolioCommand("Depot") != `export portfolio from account "Depot" as "plist"` {
		t.Fatal("bad portfolio command")
	}
}
