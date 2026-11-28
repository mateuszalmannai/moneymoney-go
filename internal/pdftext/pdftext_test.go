package pdftext

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"reflect"
	"regexp"
	"testing"
)

func pdf(objs ...[]byte) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.5\n")
	for i, body := range objs {
		fmt.Fprintf(&b, "%d 0 obj\n", i+1)
		b.Write(body)
		b.WriteString("\nendobj\n")
	}
	return b.Bytes()
}

func cat(parts ...string) []byte {
	var b bytes.Buffer
	for _, p := range parts {
		b.WriteString(p)
	}
	return b.Bytes()
}

func deflate(data []byte) []byte {
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	w.Write(data)
	w.Close()
	return b.Bytes()
}

const helvetica = "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"
const page3 = "<< /Type /Page /Resources << /Font << /F1 1 0 R >> >> /Contents 3 0 R >>"
const page4 = "<< /Type /Page /Resources << /Font << /F1 1 0 R >> >> /Contents 4 0 R >>"
const customFont = "<< /Type /Font /Subtype /Type0 /BaseFont /ABCDEF+Custom /ToUnicode 2 0 R >>"

const cmapText = "/CIDInit /ProcSet findresource begin\n" +
	"begincodespacerange\n<00> <FF>\nendcodespacerange\n" +
	"beginbfchar\n<01> <0048>\n<02> <0069>\nendbfchar\n" +
	"beginbfrange\n<10> <12> <0061>\n<20> <21> [<006C> <006F>]\nendbfrange\n" +
	"end\n"

func cmapObj() []byte {
	return cat(fmt.Sprintf("<< /Length %d >>\nstream\n", len(cmapText)), cmapText, "endstream")
}

func plain() []byte {
	return pdf([]byte(helvetica), []byte(page3),
		[]byte("<< /Length 90 >>\nstream\nBT /F1 12 Tf (Hello \\(World\\) \\101) Tj ET\nendstream"))
}

func custom() []byte {
	return pdf([]byte(customFont), cmapObj(), []byte(page4), []byte(
		"<< /Length 200 >>\nstream\n"+
			"BT /F1 12 Tf (\x01\x02) Tj ET\n"+
			"BT [(\x10) 120 (\x11\x12)] TJ ET\n"+
			"BT <01> Tj ET\n"+
			"BT (\x20\x21) Tj ET\n"+
			"endstream"))
}

var reStream = regexp.MustCompile(`(?s)<< /Length \d+ >>\nstream\n(.*?)endstream`)

func compressed(p []byte) []byte {
	return reStream.ReplaceAllFunc(p, func(m []byte) []byte {
		body := reStream.FindSubmatch(m)[1]
		return cat("<< /Filter /FlateDecode >>\nstream\n", string(deflate(body)), "\nendstream")
	})
}

func expect(t *testing.T, got Extraction, status, text string) {
	t.Helper()
	if got.Status != status || got.Text != text {
		t.Fatalf("got %+v, want status %q text %q", got, status, text)
	}
}

func TestPlainHelveticaIsFull(t *testing.T) {
	expect(t, Extract(plain()), "full", "Hello (World) A")
}

func TestCustomCMapDecodesTjHexAndArrays(t *testing.T) {
	expect(t, Extract(custom()), "full", "Hi\nabc\nH\nlo")
}

func TestCompressedStreamsDecodeIdentically(t *testing.T) {
	expect(t, Extract(compressed(custom())), "full", "Hi\nabc\nH\nlo")
}

func TestUnknownFontFallsBackAndReportsPartial(t *testing.T) {
	out := Extract(pdf([]byte("<< /Type /Font /Subtype /TrueType /BaseFont /XYZ+Custom >>"), []byte(page3),
		[]byte("<< /Length 40 >>\nstream\nBT /F1 12 Tf (Gr\\374\\337e) Tj ET\nendstream")))
	expect(t, out, "partial", "Grüße")
	if !reflect.DeepEqual(out.FallbackFonts, []string{"F1"}) {
		t.Fatal(out.FallbackFonts)
	}
}

func TestUnmappedCodesAreSkippedAndCounted(t *testing.T) {
	out := Extract(pdf([]byte(customFont), cmapObj(), []byte(page4),
		[]byte("<< /Length 60 >>\nstream\nBT /F1 12 Tf (\x01\xFF) Tj ET\nendstream")))
	expect(t, out, "partial", "H")
	if out.UnmappedCodes != 1 {
		t.Fatal(out.UnmappedCodes)
	}
}

func TestBinaryWithoutTextIsUnavailable(t *testing.T) {
	expect(t, Extract([]byte("%PDF-1.5\n1 0 obj\n<< /Type /XObject >>\nstream\n\x00\x01\x02\nendstream\nendobj\n")), "unavailable", "")
}

func TestGarbageDoesNotCrash(t *testing.T) {
	expect(t, Extract([]byte("not a pdf at all \x00\xff\xfe Tj BT ET")), "unavailable", "")
	Extract(nil)
	Extract([]byte("1 0 obj << /Length 99999999999999999999 >> stream\nBT (x) Tj ET endobj"))
}

func TestUnescapeOctalAndContinuation(t *testing.T) {
	if got := unescape([]byte("a\\\nb\\101\\n\\(")); string(got) != "abA\n(" {
		t.Fatalf("%q", got)
	}
}

func TestShowsOutsideTextObjectsAreIgnored(t *testing.T) {
	out := Extract(pdf([]byte(helvetica), []byte(page3),
		[]byte("<< /Length 60 >>\nstream\n(Noise) Tj BT /F1 12 Tf (Signal) Tj ET (More) Tj\nendstream")))
	expect(t, out, "full", "Signal")
}

func TestMalformedNumbersDoNotCrash(t *testing.T) {
	out := Extract(pdf([]byte(helvetica), []byte(page3),
		[]byte("<< /Length 80 >>\nstream\nBT /F1 12 Tf (A) Tj 1.2.3 4.5.6 Td (B) Tj ET\nendstream")))
	expect(t, out, "full", "A\nB")
}

func TestLengthWinsOverEmbeddedEndstreamMarker(t *testing.T) {
	body := "BT /F1 12 Tf (keep endstream together) Tj ET"
	raw := cat("%PDF-1.5\n",
		"1 0 obj\n", helvetica, "\nendobj\n",
		"2 0 obj\n<< /Type /Page /Resources << /Font << /F1 1 0 R >> >> /Contents 3 0 R >>\nendobj\n",
		fmt.Sprintf("3 0 obj\n<< /Length %d >>\nstream\n", len(body)), body, "\nendstream\nendobj\n")
	expect(t, Extract(raw), "full", "keep endstream together")
}

func TestObjectStreamAndIndirectResourcesResolve(t *testing.T) {
	font := "<< /Type /Font /Subtype /Type0 /BaseFont /X /ToUnicode 1 0 R >>"
	res := "<< /Font << /F1 6 0 R >> >>"
	header := fmt.Sprintf("6 0 7 %d ", len(font))
	embedded := deflate([]byte(header + font + res))
	raw := pdf(cmapObj(),
		cat(fmt.Sprintf("<< /Type /ObjStm /N 2 /First %d /Filter /FlateDecode >>\nstream\n", len(header)), string(embedded), "\nendstream"),
		[]byte("<< /Type /Page /Resources 7 0 R /Contents 4 0 R >>"),
		[]byte("<< /Length 40 >>\nstream\nBT /F1 12 Tf (\x01\x02) Tj ET\nendstream"))
	expect(t, Extract(raw), "full", "Hi")
}

func TestSpacingFollowsPositioningNotStrings(t *testing.T) {
	out := Extract(pdf([]byte(helvetica), []byte(page3), []byte(
		"<< /Length 200 >>\nstream\n"+
			"BT /F1 12 Tf (H) Tj (i) Tj ET\n"+
			"BT (Hello) Tj 10 0 Td (World) Tj ET\n"+
			"BT (line1) Tj T* (line2) Tj ET\n"+
			"BT 1 0 0 1 50 700 Tm (A) Tj 1 0 0 1 60 700 Tm (B) Tj 1 0 0 1 60 680 Tm (C) Tj ET\n"+
			"endstream")))
	expect(t, out, "full", "Hi\nHello World\nline1\nline2\nA B\nC")
}

func TestGarbageGateRejectsMojibake(t *testing.T) {
	out := Extract(pdf([]byte("<< /Type /Font /Subtype /TrueType /BaseFont /XYZ+Custom >>"), []byte(page3),
		[]byte("<< /Length 60 >>\nstream\nBT /F1 12 Tf (\x00\x01\x02\x03\x04\x05\x06\x07) Tj ET\nendstream")))
	expect(t, out, "unavailable", "")
}

func TestTwoByteCMapWithSurrogates(t *testing.T) {
	cm := "begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n" +
		"beginbfrange\n<0001> <0002> <D835DC00>\nendbfrange\n" +
		"beginbfchar\n<0003> <00660066>\nendbfchar\n"
	c := parseCMap(cm)
	text, missed := decodeCodes([]byte{0, 1, 0, 2, 0, 3}, c)
	if text != "𝐀𝐁ff" || missed != 0 || c.codeLen != 2 {
		t.Fatalf("%q %d %d", text, missed, c.codeLen)
	}
}
