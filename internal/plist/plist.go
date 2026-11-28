// Package plist decodes XML property lists, the format MoneyMoney's
// AppleScript exports use. Go's standard library has no plist reader, and
// MoneyMoney only ever emits the XML flavour, so this is a small decoder for
// exactly that.
//
// Values decode to map[string]any, []any, string, float64, int64, bool,
// time.Time (UTC) and []byte.
package plist

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Decode parses one XML property list document.
func Decode(data []byte) (any, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, errors.New("no <plist> element found")
			}
			return nil, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if start.Name.Local != "plist" {
			return nil, fmt.Errorf("expected <plist>, found <%s>", start.Name.Local)
		}
		valueStart, end, err := nextElement(dec)
		if err != nil {
			return nil, err
		}
		if end {
			return nil, errors.New("empty <plist>")
		}
		return value(dec, valueStart)
	}
}

// nextElement skips text and comments and returns the next start element,
// or end=true when the enclosing element closes first.
func nextElement(dec *xml.Decoder) (xml.StartElement, bool, error) {
	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return xml.StartElement{}, false, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			return t, false, nil
		case xml.EndElement:
			return xml.StartElement{}, true, nil
		case xml.CharData:
			if len(bytes.TrimSpace(t)) > 0 {
				return xml.StartElement{}, false, fmt.Errorf("unexpected text %q", string(t))
			}
		}
	}
}

// text reads the character data of a leaf element up to its end tag.
func text(dec *xml.Decoder) (string, error) {
	var sb strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return "", err
		}
		switch t := tok.(type) {
		case xml.CharData:
			sb.Write(t)
		case xml.EndElement:
			return sb.String(), nil
		case xml.StartElement:
			return "", fmt.Errorf("unexpected <%s> inside a value", t.Name.Local)
		}
	}
}

func value(dec *xml.Decoder, start xml.StartElement) (any, error) {
	switch start.Name.Local {
	case "dict":
		m := map[string]any{}
		for {
			keyStart, end, err := nextElement(dec)
			if err != nil {
				return nil, err
			}
			if end {
				return m, nil
			}
			if keyStart.Name.Local != "key" {
				return nil, fmt.Errorf("expected <key> in <dict>, found <%s>", keyStart.Name.Local)
			}
			key, err := text(dec)
			if err != nil {
				return nil, err
			}
			valStart, end, err := nextElement(dec)
			if err != nil {
				return nil, err
			}
			if end {
				return nil, fmt.Errorf("key %q has no value", key)
			}
			v, err := value(dec, valStart)
			if err != nil {
				return nil, err
			}
			m[key] = v
		}
	case "array":
		list := []any{}
		for {
			elem, end, err := nextElement(dec)
			if err != nil {
				return nil, err
			}
			if end {
				return list, nil
			}
			v, err := value(dec, elem)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
	case "true", "false":
		if err := dec.Skip(); err != nil {
			return nil, err
		}
		return start.Name.Local == "true", nil
	}

	s, err := text(dec)
	if err != nil {
		return nil, err
	}
	switch start.Name.Local {
	case "string":
		return s, nil
	case "real":
		f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return nil, fmt.Errorf("bad <real> %q", s)
		}
		return f, nil
	case "integer":
		s = strings.TrimSpace(s)
		if i, err := strconv.ParseInt(s, 0, 64); err == nil {
			return i, nil
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f, nil
		}
		return nil, fmt.Errorf("bad <integer> %q", s)
	case "date":
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("bad <date> %q", s)
		}
		return t.UTC(), nil
	case "data":
		compact := strings.Map(func(r rune) rune {
			if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
				return -1
			}
			return r
		}, s)
		b, err := base64.StdEncoding.DecodeString(compact)
		if err != nil {
			return nil, fmt.Errorf("bad <data>: %v", err)
		}
		return b, nil
	}
	return nil, fmt.Errorf("unknown plist element <%s>", start.Name.Local)
}
