package privacy

import "testing"

func TestMaskIDShapes(t *testing.T) {
	cases := []struct {
		in   any
		want any
	}{
		{"DE89370400440532013000", "DE****************3000"},
		{"123456", "12**56"},
		{"1234", "****"},
		{"", ""},
		{nil, nil},
		{int64(1234567890), "12****7890"},
		{"************4242", "************4242"},
		{true, true},
	}
	for _, c := range cases {
		if got := MaskID(c.in); got != c.want {
			t.Errorf("MaskID(%#v) = %#v, want %#v", c.in, got, c.want)
		}
	}
}

func TestValidIBAN(t *testing.T) {
	for in, want := range map[string]bool{
		"DE89370400440532013000":      true,
		"GB29 NWBK 6016 1331 9268 19": true,
		"DE00370400440532013000":      false,
		"DE12 SHORT":                  false,
		"":                            false,
		"FR1420041010050500013M02606": true,
	} {
		if got := ValidIBAN(in); got != want {
			t.Errorf("ValidIBAN(%q) = %v", in, got)
		}
	}
}

func TestMaskTextOnlyMasksValidIBANs(t *testing.T) {
	cases := map[string]string{
		"Pay DE89370400440532013000 or DE00370400440532013000 now": "Pay DE****************3000 or DE00370400440532013000 now",
		"no numbers here":              "no numbers here",
		"iban de89370400440532013000!": "iban DE****************3000!",
	}
	for in, want := range cases {
		if got := MaskText(in); got != want {
			t.Errorf("MaskText(%q) = %q", in, got)
		}
	}
}

func TestEnabledPrefersExplicit(t *testing.T) {
	yes, no := true, false
	t.Setenv(EnvVar, "true")
	if !Enabled(nil) || Enabled(&no) {
		t.Fatal("env on")
	}
	t.Setenv(EnvVar, "")
	if Enabled(nil) || !Enabled(&yes) {
		t.Fatal("env off")
	}
}

func TestRecordHelpersCopyAndMaskOnlyIDs(t *testing.T) {
	account := map[string]any{"name": "Giro", "iban": "DE001234", "balance": 1.0}
	masked := MaskAccount(account)
	if masked["iban"] != "DE**1234" || account["iban"] != "DE001234" {
		t.Fatal(masked, account)
	}
	tx := map[string]any{"name": "x", "accountNumber": "987654", "purpose": "keep me"}
	mt := MaskTransaction(tx)
	if mt["accountNumber"] != "98**54" || mt["purpose"] != "keep me" {
		t.Fatal(mt)
	}
}
