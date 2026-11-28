// Package jsonobj is a JSON object that keeps its keys in insertion order,
// so command output puts the query echo and counts before the long lists.
package jsonobj

import (
	"bytes"
	"encoding/json"
)

// Obj is an ordered JSON object.
type Obj struct {
	keys []string
	vals map[string]any
}

// New returns an empty object.
func New() *Obj { return &Obj{vals: map[string]any{}} }

// Set adds or replaces a key, keeping its first position.
func (o *Obj) Set(key string, v any) *Obj {
	if _, ok := o.vals[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = v
	return o
}

// Get returns the value for key.
func (o *Obj) Get(key string) any { return o.vals[key] }

// Has reports whether key is set.
func (o *Obj) Has(key string) bool {
	_, ok := o.vals[key]
	return ok
}

// Keys returns the keys in order.
func (o *Obj) Keys() []string { return append([]string(nil), o.keys...) }

// MarshalJSON writes the keys in insertion order.
func (o *Obj) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		var vb bytes.Buffer
		enc := json.NewEncoder(&vb)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(o.vals[k]); err != nil {
			return nil, err
		}
		buf.Write(bytes.TrimRight(vb.Bytes(), "\n"))
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// Opt returns nil for an empty string, so unset options print as null.
func Opt(s string) any {
	if s == "" {
		return nil
	}
	return s
}
