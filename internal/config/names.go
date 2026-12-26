package config

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

// UnknownNames lists the names in the JSON object b that decoding it into a
// value of v's type, a struct, leaves out: mistyped ones, most likely, which a
// file's loader ignores without a word (#605). One inside another object of the
// struct is given with its path ("menubar.styl"). The names known are the
// struct's own, matched as encoding/json does, whatever the case.
func UnknownNames(b []byte, v any) []string {
	return unknownNames(b, reflect.TypeOf(v), "")
}

func unknownNames(b []byte, t reflect.Type, prefix string) []string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(b, &obj) != nil {
		return nil // no object; the loader says so
	}
	var unknown []string
	for name, value := range obj {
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
	return unknown
}
