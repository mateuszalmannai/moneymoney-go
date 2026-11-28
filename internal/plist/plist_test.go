package plist

import (
	"reflect"
	"testing"
	"time"
)

func TestDecodeAllTypes(t *testing.T) {
	doc := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>s</key><string>Grüße &lt;3</string>
	<key>empty</key><string/>
	<key>r</key><real>-12.5</real>
	<key>i</key><integer>42</integer>
	<key>t</key><true/>
	<key>f</key><false/>
	<key>d</key><date>2026-10-01T08:30:00Z</date>
	<key>b</key><data>
	aGk=
	</data>
	<key>a</key><array><integer>1</integer><dict/></array>
</dict>
</plist>`
	got, err := Decode([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"s": "Grüße <3", "empty": "", "r": -12.5, "i": int64(42), "t": true, "f": false,
		"d": time.Date(2026, 10, 1, 8, 30, 0, 0, time.UTC), "b": []byte("hi"),
		"a": []any{int64(1), map[string]any{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestDecodeEmptyArray(t *testing.T) {
	got, err := Decode([]byte(`<plist version="1.0"><array/></plist>`))
	if err != nil || !reflect.DeepEqual(got, []any{}) {
		t.Fatal(got, err)
	}
}

func TestDecodeRejectsGarbage(t *testing.T) {
	for _, doc := range []string{"", "not xml", "<html/>", "<plist><dict><string>x</string></dict></plist>",
		"<plist><real>abc</real></plist>", "<plist><dict><key>a</key>"} {
		if _, err := Decode([]byte(doc)); err == nil {
			t.Errorf("%q: want error", doc)
		}
	}
}
