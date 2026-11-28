package jsonobj

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestKeepsInsertionOrderAndSkipsHTMLEscaping(t *testing.T) {
	o := New().Set("z", 1).Set("a", "<b>&").Set("m", nil).Set("z", 2)
	var b bytes.Buffer
	enc := json.NewEncoder(&b) // as the CLI prints
	enc.SetEscapeHTML(false)
	if err := enc.Encode(o); err != nil {
		t.Fatal(err)
	}
	if got := b.String(); got != `{"z":2,"a":"<b>&","m":null}`+"\n" {
		t.Fatal(got)
	}
	if Opt("") != nil || Opt("x") != "x" {
		t.Fatal("Opt")
	}
}
