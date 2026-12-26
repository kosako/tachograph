package config

import (
	"bytes"
	"encoding/json"
	"iter"
	"reflect"
	"slices"
	"strings"
)

// UnknownNames lists the names in the JSON object b that decoding it into a
// value of v's type, a struct, leaves out: mistyped ones, most likely, which a
// file's loader ignores without a word (#605). One inside another object of the
// struct is given with its path ("menubar.styl"). The names known are the
// struct's own, matched as encoding/json does, whatever the case; it reads every
// object given for a repeated name, not only the last.
func UnknownNames(b []byte, v any) []string {
	return unknownNames(b, reflect.TypeOf(v), "")
}

func unknownNames(b []byte, t reflect.Type, prefix string) []string {
	var unknown []string
	for name, value := range Members(b) {
		field, ok := t.FieldByNameFunc(func(goName string) bool {
			f, _ := t.FieldByName(goName)
			key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			return f.IsExported() && strings.EqualFold(key, name)
		})
		switch {
		case !ok:
			unknown = append(unknown, prefix+name)
		case field.Type.Kind() == reflect.Struct:
			unknown = append(unknown, unknownNames(value, field.Type, prefix+name+".")...)
		}
	}
	slices.Sort(unknown)
	return slices.Compact(unknown)
}

// Members goes through the names in the JSON object b and their values as they
// are written, a repeated name each time, where a map keeps only its last value.
// There are none in anything else: its loader says what is wrong with it.
func Members(b []byte) iter.Seq2[string, json.RawMessage] {
	return func(yield func(string, json.RawMessage) bool) {
		if !json.Valid(b) {
			return
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		if open, _ := dec.Token(); open != json.Delim('{') {
			return
		}
		for dec.More() {
			token, _ := dec.Token()
			name, _ := token.(string)
			var value json.RawMessage
			if dec.Decode(&value) != nil || !yield(name, value) {
				return
			}
		}
	}
}
