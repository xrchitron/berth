package setup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// OrderedObject is a JSON object that preserves exact top-level key order and
// leaves untouched entries byte-equivalent when serialized back to disk.
type OrderedObject struct {
	keys   []string
	values map[string]json.RawMessage
}

// NewOrderedObject creates an empty OrderedObject.
func NewOrderedObject() *OrderedObject {
	return &OrderedObject{
		values: make(map[string]json.RawMessage),
	}
}

// ParseOrderedObject parses raw JSON bytes into an OrderedObject.
// Empty/whitespace-only input returns an empty OrderedObject.
func ParseOrderedObject(raw []byte) (*OrderedObject, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return NewOrderedObject(), nil
	}
	obj := NewOrderedObject()
	if err := obj.UnmarshalJSON(trimmed); err != nil {
		return nil, err
	}
	return obj, nil
}

// UnmarshalJSON decodes a JSON object while preserving original key order.
func (o *OrderedObject) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return fmt.Errorf("expected JSON object, got %v", tok)
	}

	o.keys = nil
	o.values = make(map[string]json.RawMessage)

	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := ktok.(string)
		if !ok {
			return fmt.Errorf("expected string key, got %T", ktok)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		if _, exists := o.values[key]; !exists {
			o.keys = append(o.keys, key)
		}
		o.values[key] = raw
	}

	end, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := end.(json.Delim); !ok || d != '}' {
		return fmt.Errorf("expected closing '}', got %v", end)
	}
	// Ensure no trailing garbage.
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("unexpected trailing JSON token")
	}
	return nil
}

// Keys returns the ordered keys currently present in the object.
func (o *OrderedObject) Keys() []string {
	return append([]string(nil), o.keys...)
}

// Len returns the number of keys in the object.
func (o *OrderedObject) Len() int {
	return len(o.keys)
}

// Get returns the raw JSON value for key.
func (o *OrderedObject) Get(key string) (json.RawMessage, bool) {
	v, ok := o.values[key]
	return v, ok
}

// SetRaw sets key to raw JSON, keeping its existing position or appending at the end.
func (o *OrderedObject) SetRaw(key string, raw json.RawMessage) {
	if _, exists := o.values[key]; !exists {
		o.keys = append(o.keys, key)
	}
	o.values[key] = raw
}

// Set marshals value and stores it under key, preserving key order.
func (o *OrderedObject) Set(key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	o.SetRaw(key, raw)
	return nil
}

// Delete removes key from the object. Returns true if it existed.
func (o *OrderedObject) Delete(key string) bool {
	if _, exists := o.values[key]; !exists {
		return false
	}
	delete(o.values, key)
	for i, k := range o.keys {
		if k == key {
			o.keys = append(o.keys[:i], o.keys[i+1:]...)
			break
		}
	}
	return true
}

// MarshalJSON encodes the object preserving exact key order.
func (o *OrderedObject) MarshalJSON() ([]byte, error) {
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
		buf.Write(o.values[k])
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// MarshalPretty formats the OrderedObject with 2-space indentation and trailing newline,
// preserving exact top-level key order.
func (o *OrderedObject) MarshalPretty() ([]byte, error) {
	compact, err := o.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, compact, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}
