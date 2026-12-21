package runtimevars

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
)

// ContainsProtected reports exact known-value occurrences without revealing
// which value matched. Previous values are included to cover in-flight work.
func ContainsProtected(text string) bool {
	store.RLock()
	defer store.RUnlock()
	for value := range store.protectedValues {
		if strings.Contains(text, value) {
			return true
		}
	}
	return false
}

// ContainsProtectedJSON checks strings and object keys after JSON decoding so
// escaped values cannot bypass checks. Invalid JSON is checked as plain text.
func ContainsProtectedJSON(data []byte) bool { return containsProtectedJSON(data, 0) }

func containsProtectedJSON(data []byte, depth int) bool {
	if len(data) == 0 {
		return false
	}
	if ContainsProtected(string(data)) {
		return true
	}
	// Only JSON escapes can hide an exact value from the raw-byte check.
	if !bytes.ContainsRune(data, '\\') || !json.Valid(data) {
		return false
	}
	if depth >= 32 {
		return true
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return false
	}
	var check func(any) bool
	check = func(value any) bool {
		switch v := value.(type) {
		case string:
			if ContainsProtected(v) {
				return true
			}
			return containsProtectedJSON([]byte(v), depth+1)
		case []any:
			for _, item := range v {
				if check(item) {
					return true
				}
			}
		case map[string]any:
			for key, item := range v {
				if ContainsProtected(key) || check(item) {
					return true
				}
			}
		}
		return false
	}
	return check(value)
}

// ContainsProtectedStructured checks values and dynamic map keys in a Go
// structure, including escaped JSON embedded in strings. It does not scan
// fixed Go struct field names. The input must be acyclic.
func ContainsProtectedStructured(value any) bool {
	var visit func(reflect.Value) bool
	visit = func(v reflect.Value) bool {
		if !v.IsValid() {
			return false
		}
		if v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return false
			}
			return visit(v.Elem())
		}
		switch v.Kind() {
		case reflect.String:
			return ContainsProtectedJSON([]byte(v.String()))
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() && visit(v.Field(i)) {
					return true
				}
			}
		case reflect.Map:
			iter := v.MapRange()
			for iter.Next() {
				if visit(iter.Key()) || visit(iter.Value()) {
					return true
				}
			}
		case reflect.Slice:
			if v.IsNil() {
				return false
			}
			if v.Type().Elem().Kind() == reflect.Uint8 {
				data := v.Bytes()
				return ContainsProtectedJSON(data)
			}
			fallthrough
		case reflect.Array:
			for i := 0; i < v.Len(); i++ {
				if visit(v.Index(i)) {
					return true
				}
			}
		}
		return false
	}
	return visit(reflect.ValueOf(value))
}
