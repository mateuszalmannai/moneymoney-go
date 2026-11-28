// Package pdftext is a minimal PDF text extractor for machine-generated
// bank statements.
//
// It handles the common case: FlateDecode streams, compressed object
// streams, literal and hex strings, the Tj, TJ and ' operators, and
// per-font ToUnicode CMaps (bfchar and bfrange). Anything else degrades
// honestly: unmapped glyphs are skipped, fonts without a CMap fall back to
// cp1252, and the result says whether extraction was full, partial or
// unavailable. Only streams containing a BT (begin text) operator are read
// as page content, so images are never misread as text.
package pdftext

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
)

// Extraction is the result of Extract.
type Extraction struct {
	Text          string
	Status        string // "full", "partial" or "unavailable"
	UnmappedCodes int
	FallbackFonts []string
}

type cmap struct {
	mapping map[uint64]string
	codeLen int // longest glyph code in bytes (1 or 2)
}

var standardFonts = map[string]bool{
	"Helvetica": true, "Helvetica-Bold": true, "Helvetica-Oblique": true, "Helvetica-BoldOblique": true,
	"Times-Roman": true, "Times-Bold": true, "Times-Italic": true, "Times-BoldItalic": true,
	"Courier": true, "Courier-Bold": true, "Courier-Oblique": true, "Courier-BoldOblique": true,
}

type object struct {
	num    int
	dict   []byte
	stream []byte // nil when the object has no stream
}

// slice is b[i:j] with Python's forgiving bounds.
func slice(b []byte, i, j int) []byte {
	i = min(max(i, 0), len(b))
	j = min(max(j, 0), len(b))
	if i >= j {
		return []byte{}
	}
	return b[i:j]
}

func find(b, sub []byte, from, to int) int {
	region := slice(b, from, to)
	at := bytes.Index(region, sub)
	if at < 0 {
		return -1
	}
	return min(max(from, 0), len(b)) + at
}

func atoi(b []byte) (int, bool) {
	n, err := strconv.Atoi(string(b))
	return n, err == nil
}

var (
	reObj      = regexp.MustCompile(`(\d+)\s+\d+\s+obj\b`)
	reLength   = regexp.MustCompile(`/Length\s+(\d+)`)
	reObjHead  = regexp.MustCompile(`^\s*((?:\d+\s+\d+\s*)+)`)
	reFirst    = regexp.MustCompile(`/First\s+(\d+)`)
	reFlate    = regexp.MustCompile(`/Fl(ateDecode)?\b`)
	endMarkers = [][]byte{[]byte("\nendstream"), []byte("\r\nendstream"), []byte("\rendstream")}
)

// objects returns every object with its dictionary bytes and stream, then
// the objects embedded in compressed object streams (/ObjStm), where modern
// producers hide fonts, resources and CMaps.
func objects(raw []byte) []object {
	var top []object
	for _, m := range reObj.FindAllSubmatchIndex(raw, -1) {
		num, ok := atoi(raw[m[2]:m[3]])
		if !ok {
			continue
		}
		start := m[1]
		end := find(raw, []byte("endobj"), start, len(raw))
		if end == -1 {
			continue
		}
		streamAt := find(raw, []byte("stream"), start, end)
		if streamAt == -1 {
			top = append(top, object{num, raw[start:end], nil})
			continue
		}
		contentStart := streamAt + 6
		if eol := find(raw, []byte("\n"), streamAt, streamAt+10); eol != -1 {
			contentStart = eol + 1
		}
		dict := raw[start:streamAt]
		endAt := find(raw, []byte("endstream"), contentStart, end+9)
		var stream []byte
		// Trust /Length when it lands exactly on the endstream marker
		// (binary streams may contain "endstream" themselves); otherwise
		// fall back to searching for the marker.
		if lm := reLength.FindSubmatch(dict); lm != nil {
			length, ok := atoi(lm[1])
			want := len(raw)
			if ok && length <= len(raw) {
				want = contentStart + length
			}
			marker := slice(raw, want, want+11)
			onMarker := false
			for _, em := range endMarkers {
				onMarker = onMarker || bytes.HasPrefix(marker, em)
			}
			if onMarker || endAt == -1 {
				stream = slice(raw, contentStart, want)
			} else {
				stream = slice(raw, contentStart, endAt)
			}
		} else {
			if endAt == -1 {
				continue
			}
			stream = slice(raw, contentStart, endAt)
		}
		switch {
		case bytes.HasSuffix(stream, []byte("\r\n")):
			stream = stream[:len(stream)-2]
		case bytes.HasSuffix(stream, []byte("\n")), bytes.HasSuffix(stream, []byte("\r")):
			stream = stream[:len(stream)-1]
		}
		top = append(top, object{num, dict, stream})
	}

	all := append([]object(nil), top...)
	for _, o := range top {
		if o.stream == nil || !bytes.Contains(o.dict, []byte("/ObjStm")) {
			continue
		}
		inflated, ok := inflate(o.stream)
		if !ok {
			continue
		}
		head := reObjHead.FindSubmatchIndex(inflated)
		if head == nil {
			continue
		}
		var nums []int
		for _, f := range bytes.Fields(inflated[head[2]:head[3]]) {
			n, _ := atoi(f)
			nums = append(nums, n)
		}
		first := head[1]
		if fm := reFirst.FindSubmatch(o.dict); fm != nil {
			if n, ok := atoi(fm[1]); ok {
				first = n
			}
		}
		type pair struct{ num, offset int }
		var pairs []pair
		for i := 0; i+1 < len(nums); i += 2 {
			pairs = append(pairs, pair{nums[i], nums[i+1]})
		}
		for i, p := range pairs {
			spanEnd := len(inflated)
			if i+1 < len(pairs) {
				spanEnd = first + pairs[i+1].offset
			}
			all = append(all, object{p.num, slice(inflated, first+p.offset, spanEnd), nil})
		}
	}
	return all
}

func inflate(data []byte) ([]byte, bool) {
	r, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	defer r.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		return nil, false
	}
	return out, true
}

func decodeStream(dict, stream []byte) []byte {
	if reFlate.Match(dict) {
		out, ok := inflate(stream)
		if !ok {
			return []byte{}
		}
		return out
	}
	return stream
}

// utf16BE decodes big-endian UTF-16 strictly; ok is false on bad input.
func utf16BE(b []byte) (string, bool) {
	if len(b)%2 != 0 {
		return "", false
	}
	units := make([]uint16, len(b)/2)
	for i := range units {
		units[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	for i := 0; i < len(units); i++ {
		u := units[i]
		switch {
		case u >= 0xD800 && u < 0xDC00:
			if i+1 >= len(units) || units[i+1] < 0xDC00 || units[i+1] >= 0xE000 {
				return "", false
			}
			i++
		case u >= 0xDC00 && u < 0xE000:
			return "", false
		}
	}
	return string(utf16.Decode(units)), true
}

func decodeDst(hexstr string) string {
	b, err := hex.DecodeString(hexstr)
	if err != nil {
		return ""
	}
	s, _ := utf16BE(b)
	return s
}

func parseHex(s string) (uint64, bool) {
	n, err := strconv.ParseUint(s, 16, 64)
	return n, err == nil
}

var (
	reBfChar     = regexp.MustCompile(`(?s)beginbfchar(.*?)endbfchar`)
	reBfRange    = regexp.MustCompile(`(?s)beginbfrange(.*?)endbfrange`)
	reCodespace  = regexp.MustCompile(`(?s)begincodespacerange(.*?)endcodespacerange`)
	rePair       = regexp.MustCompile(`<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>`)
	reRangeArray = regexp.MustCompile(`(?s)<([0-9A-Fa-f]+)>\s*<[0-9A-Fa-f]+>\s*\[(.*?)\]`)
	reTriple     = regexp.MustCompile(`<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>`)
	reHexToken   = regexp.MustCompile(`<([0-9A-Fa-f]+)>`)
)

func parseCMap(text string) *cmap {
	c := &cmap{mapping: map[uint64]string{}, codeLen: 1}
	for _, block := range reBfChar.FindAllStringSubmatch(text, -1) {
		for _, m := range rePair.FindAllStringSubmatch(block[1], -1) {
			if code, ok := parseHex(m[1]); ok {
				c.mapping[code] = decodeDst(m[2])
			}
		}
	}
	for _, block := range reBfRange.FindAllStringSubmatch(text, -1) {
		for _, m := range reRangeArray.FindAllStringSubmatch(block[1], -1) {
			lo, ok := parseHex(m[1])
			if !ok {
				continue
			}
			for i, dst := range reHexToken.FindAllStringSubmatch(m[2], -1) {
				c.mapping[lo+uint64(i)] = decodeDst(dst[1])
			}
		}
		plain := reRangeArray.ReplaceAllString(block[1], "")
		for _, m := range reTriple.FindAllStringSubmatch(plain, -1) {
			rawDst, err := hex.DecodeString(m[3])
			if err != nil || len(rawDst) == 0 || len(rawDst) > 8 {
				continue
			}
			var base uint64
			for _, b := range rawDst {
				base = base<<8 | uint64(b)
			}
			start, ok1 := parseHex(m[1])
			stop, ok2 := parseHex(m[2])
			if !ok1 || !ok2 {
				continue
			}
			limit := uint64(math.MaxUint64)
			if len(rawDst) < 8 {
				limit = 1<<(8*uint(len(rawDst))) - 1
			}
			for code := start; code <= min(stop, start+10000); code++ {
				v := base + code - start
				if v > limit || v < base {
					continue
				}
				out := make([]byte, len(rawDst))
				for i := len(out) - 1; i >= 0; i-- {
					out[i] = byte(v)
					v >>= 8
				}
				if s, ok := utf16BE(out); ok {
					c.mapping[code] = s
				}
			}
		}
	}
	for _, block := range reCodespace.FindAllStringSubmatch(text, -1) {
		for _, bound := range reHexToken.FindAllStringSubmatch(block[1], -1) {
			c.codeLen = max(c.codeLen, min(len(bound[1])/2, 2))
		}
	}
	return c
}

var simpleEscapes = map[byte]byte{
	'n': '\n', 'r': '\r', 't': '\t', 'b': '\b', 'f': '\f', '(': '(', ')': ')', '\\': '\\',
}

// unescape resolves the backslash escapes of a PDF literal string.
func unescape(data []byte) []byte {
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); {
		c := data[i]
		if c != '\\' || i+1 >= len(data) {
			out = append(out, c)
			i++
			continue
		}
		next := data[i+1]
		if e, ok := simpleEscapes[next]; ok {
			out = append(out, e)
			i += 2
		} else if next == '\r' { // line continuation, with optional \n
			if i+2 < len(data) && data[i+2] == '\n' {
				i += 3
			} else {
				i += 2
			}
		} else if next == '\n' {
			i += 2
		} else if next >= '0' && next <= '7' { // octal, up to 3 digits
			v, used := 0, 0
			for used < 3 && i+1+used < len(data) && data[i+1+used] >= '0' && data[i+1+used] <= '7' {
				v = v*8 + int(data[i+1+used]-'0')
				used++
			}
			out = append(out, byte(v)) // the spec drops overflowing high bits
			i += 1 + used
		} else {
			out = append(out, next)
			i += 2
		}
	}
	return out
}

// cp1252 maps 0x80-0x9F; unassigned bytes decode to U+FFFD.
var cp1252 = [32]rune{
	'€', '�', '‚', 'ƒ', '„', '…', '†', '‡', 'ˆ', '‰', 'Š', '‹', 'Œ', '�', 'Ž', '�',
	'�', '‘', '’', '“', '”', '•', '–', '—', '˜', '™', 'š', '›', 'œ', '�', 'ž', 'Ÿ',
}

func decodeCP1252(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		if c >= 0x80 && c <= 0x9F {
			sb.WriteRune(cp1252[c-0x80])
		} else {
			sb.WriteRune(rune(c))
		}
	}
	return sb.String()
}

// decodeCodes maps glyph codes through a CMap; it returns the text and the
// number of unmapped bytes.
func decodeCodes(data []byte, c *cmap) (string, int) {
	if c == nil {
		return decodeCP1252(data), 0
	}
	sizes := []int{1}
	if c.codeLen > 1 {
		sizes = []int{c.codeLen, 1}
	}
	var sb strings.Builder
	unmapped := 0
	for i := 0; i < len(data); {
		hit := false
		for _, size := range sizes {
			var code uint64
			for _, b := range slice(data, i, i+size) {
				code = code<<8 | uint64(b)
			}
			if s, ok := c.mapping[code]; ok {
				sb.WriteString(s)
				i += size
				hit = true
				break
			}
		}
		if !hit {
			unmapped++
			i++
		}
	}
	return sb.String(), unmapped
}

var (
	reToken = regexp.MustCompile(`(?s)` +
		`/[\w\d]+\s+[\d.]+\s+Tf` + // font selection
		`|BT|ET|T\*` +
		`|[-\d.]+\s+[-\d.]+\s+T[dD]` + // line or same-line move
		`|[-\d.]+\s+[-\d.]+\s+[-\d.]+\s+[-\d.]+\s+[-\d.]+\s+[-\d.]+\s+Tm` + // absolute move
		`|\((?:\\.|[^()\\])*\)\s*Tj` + // literal string show
		`|\((?:\\.|[^()\\])*\)\s*'` + // literal string show + newline
		`|<[0-9A-Fa-f\s]+>\s*Tj` + // hex string show
		`|\[(.*?)\]\s*TJ`) // array show
	reFontOp = regexp.MustCompile(`^/([\w\d]+)\s+[\d.]+\s+Tf$`)
	reTdOp   = regexp.MustCompile(`^([-\d.]+)\s+([-\d.]+)\s+T[dD]$`)
	reTmOp   = regexp.MustCompile(`^[-\d.]+\s+[-\d.]+\s+[-\d.]+\s+[-\d.]+\s+([-\d.]+)\s+([-\d.]+)\s+Tm$`)
	reTJPart = regexp.MustCompile(`\((?:\\.|[^()\\])*\)|<[0-9A-Fa-f\s]+>`)
	reSpace  = regexp.MustCompile(`\s`)
)

func isUnassigned(r rune) bool {
	return !unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S, unicode.Z, unicode.C)
}

// looksLikeText rejects floods of mojibake from unmapped custom encodings:
// real statements are mostly letters, numbers and spaces, while misdecoded
// bytes come out as control, private-use, unassigned or symbol characters.
func looksLikeText(text string) bool {
	sample := []rune(text)
	if len(sample) > 2000 {
		sample = sample[:2000]
	}
	if len(sample) == 0 {
		return false
	}
	bad, good := 0, 0
	for _, r := range sample {
		if r != '\n' && r != '\t' && r != '\r' &&
			(unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs, unicode.So) || isUnassigned(r)) {
			bad++
		}
		if unicode.In(r, unicode.L, unicode.N, unicode.Z) {
			good++
		}
	}
	n := float64(len(sample))
	return float64(bad)/n <= 0.05 && float64(good)/n >= 0.5
}

// num parses a PDF number; garbage gives NaN, which compares unequal to
// everything, so separators fall back to newlines.
func num(b []byte) float64 {
	f, err := strconv.ParseFloat(string(b), 64)
	if err != nil {
		return math.NaN()
	}
	return f
}

const pdfSpace = " \t\n\r\f\v"

func stringBytes(token []byte) []byte {
	token = bytes.Trim(token, pdfSpace)
	if len(token) < 2 {
		return []byte{}
	}
	inner := token[1 : len(token)-1]
	if token[0] == '(' {
		return unescape(inner)
	}
	h := reSpace.ReplaceAllString(string(inner), "")
	if len(h)%2 == 1 {
		h += "0"
	}
	b, err := hex.DecodeString(h)
	if err != nil {
		return []byte{}
	}
	return b
}

var (
	reFontRef     = regexp.MustCompile(`/([\w\d]+)\s+(\d+)\s+\d+\s+R`)
	reFontDict    = regexp.MustCompile(`(?s)/Font\s*<<(.*?)>>`)
	reFontIndir   = regexp.MustCompile(`/Font\s+(\d+)\s+\d+\s+R`)
	reToUnicode   = regexp.MustCompile(`/ToUnicode\s+(\d+)\s+\d+\s+R`)
	reBaseFont    = regexp.MustCompile(`/BaseFont\s*/([A-Za-z0-9-]+)`)
	reResourceRef = regexp.MustCompile(`/Resources\s+(\d+)\s+\d+\s+R`)
)

func asciiOnly(b []byte) string {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if c < 0x80 {
			out = append(out, c)
		}
	}
	return string(out)
}

// Extract pulls the text out of one PDF file.
func Extract(raw []byte) Extraction {
	fonts := map[int]int{}        // font object -> ToUnicode object (-1: none)
	standard := map[int]bool{}    // font objects with a standard-14 encoding
	cmaps := map[int]*cmap{}      // CMap stream object -> parsed CMap
	resources := map[string]int{} // resource name (F1) -> font object
	objdicts := map[int][]byte{}
	var contents [][]byte

	fontRefs := func(region []byte) {
		for _, m := range reFontRef.FindAllSubmatch(region, -1) {
			name := asciiOnly(m[1])
			if _, seen := resources[name]; !seen {
				if target, ok := atoi(m[2]); ok {
					resources[name] = target
				}
			}
		}
	}
	fontDictOf := func(region []byte) {
		for _, m := range reFontDict.FindAllSubmatch(region, -1) {
			fontRefs(m[1])
		}
		if m := reFontIndir.FindSubmatch(region); m != nil {
			if ref, ok := atoi(m[1]); ok {
				if d, ok := objdicts[ref]; ok {
					fontRefs(d)
				}
			}
		}
	}

	objs := objects(raw)
	for _, o := range objs {
		if _, seen := objdicts[o.num]; !seen {
			objdicts[o.num] = o.dict
		}
	}
	for _, o := range objs {
		hasFont := bytes.Contains(o.dict, []byte("/Font"))
		if hasFont && bytes.Contains(o.dict, []byte("/ToUnicode")) {
			fonts[o.num] = -1
			if m := reToUnicode.FindSubmatch(o.dict); m != nil {
				if ref, ok := atoi(m[1]); ok {
					fonts[o.num] = ref
				}
			}
		} else if hasFont && bytes.Contains(o.dict, []byte("/BaseFont")) {
			if m := reBaseFont.FindSubmatch(o.dict); m != nil && standardFonts[string(m[1])] {
				standard[o.num] = true
			}
		}
		fontDictOf(o.dict)
		if m := reResourceRef.FindSubmatch(o.dict); m != nil {
			if ref, ok := atoi(m[1]); ok {
				if d, ok := objdicts[ref]; ok {
					fontDictOf(d)
				}
			}
		}
		if o.stream == nil {
			continue
		}
		decoded := decodeStream(o.dict, o.stream)
		if bytes.Contains(o.dict, []byte("ToUnicode")) || bytes.Contains(slice(decoded, 0, 4096), []byte("beginbf")) {
			cmaps[o.num] = parseCMap(asciiOnly(decoded))
		} else if bytes.Contains(decoded, []byte("BT")) {
			contents = append(contents, decoded)
		}
	}

	fontCMaps := map[int]*cmap{}
	for fontNum, ref := range fonts {
		if c, ok := cmaps[ref]; ok {
			fontCMaps[fontNum] = c
		}
	}

	var blocks []string
	var current []string
	pendingSep := ""
	lastY, haveY := 0.0, false
	font := ""
	inText := false
	unmapped := 0
	fallbacks := map[string]bool{}

	decode := func(data []byte) string {
		var c *cmap
		target, known := resources[font]
		if font != "" && known {
			c = fontCMaps[target]
		}
		if c == nil && !(known && standard[target]) {
			name := font
			if name == "" {
				name = "?"
			}
			fallbacks[name] = true
		}
		text, missed := decodeCodes(data, c)
		unmapped += missed
		return text
	}
	emit := func(text string) {
		if len(current) > 0 && pendingSep != "" {
			current = append(current, pendingSep)
		}
		current = append(current, text)
		pendingSep = ""
	}
	flush := func() {
		if len(current) > 0 {
			blocks = append(blocks, strings.Join(current, ""))
			current = nil
		}
	}

	for _, content := range contents {
		haveY = false // positions do not carry across content streams
		for _, word := range reToken.FindAll(content, -1) {
			switch {
			case bytes.Equal(word, []byte("BT")):
				current = nil
				pendingSep = ""
				inText = true
			case bytes.Equal(word, []byte("ET")):
				flush()
				pendingSep = ""
				inText = false
			case !inText:
				// show operators outside text objects (e.g. images) are noise
			case bytes.Equal(word, []byte("T*")):
				pendingSep = "\n"
			case bytes.HasSuffix(word, []byte("Tf")):
				if m := reFontOp.FindSubmatch(word); m != nil {
					font = asciiOnly(m[1])
				}
			case bytes.HasSuffix(word, []byte("Td")), bytes.HasSuffix(word, []byte("TD")):
				if m := reTdOp.FindSubmatch(word); m != nil {
					// NaN (garbage) falls through to a newline, which never
					// glues unrelated lines together.
					if num(m[2]) == 0 {
						pendingSep = " "
					} else {
						pendingSep = "\n"
					}
				}
			case bytes.HasSuffix(word, []byte("Tm")):
				if m := reTmOp.FindSubmatch(word); m != nil {
					y := num(m[2])
					if !haveY || y != lastY {
						pendingSep = "\n"
					} else {
						pendingSep = " "
					}
					lastY, haveY = y, true
				}
			case bytes.HasSuffix(word, []byte("Tj")), bytes.HasSuffix(word, []byte("TJ")), bytes.HasSuffix(word, []byte("'")):
				var inner []byte
				if bytes.HasSuffix(word, []byte("'")) {
					pendingSep = "\n"
					inner = bytes.TrimRight(word[:len(word)-1], pdfSpace)
				} else {
					inner = bytes.TrimRight(word[:len(word)-2], pdfSpace)
				}
				if bytes.HasPrefix(inner, []byte("[")) {
					var sb strings.Builder
					for _, part := range reTJPart.FindAll(inner[1:], -1) {
						sb.WriteString(decode(stringBytes(part)))
					}
					emit(sb.String())
				} else {
					emit(decode(stringBytes(inner)))
				}
			}
		}
		flush()
	}

	var kept []string
	for _, b := range blocks {
		if strings.TrimSpace(b) != "" {
			kept = append(kept, b)
		}
	}
	text := strings.Join(kept, "\n")
	if strings.TrimSpace(text) == "" || !looksLikeText(text) {
		return Extraction{Status: "unavailable"}
	}
	if len(fallbacks) > 0 || unmapped > 0 {
		names := make([]string, 0, len(fallbacks))
		for n := range fallbacks {
			names = append(names, n)
		}
		sort.Strings(names)
		return Extraction{Text: text, Status: "partial", UnmappedCodes: unmapped, FallbackFonts: names}
	}
	return Extraction{Text: text, Status: "full"}
}
