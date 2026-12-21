package runtimevars

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// RedactJSON redacts known values within JSON strings while preserving object
// keys and JSON types. Callers must discard the data if an error is returned.
func RedactJSON(data []byte) ([]byte, error) { return redactJSON(data, 0) }

func redactJSON(data []byte, depth int) ([]byte, error) {
	if depth >= 32 {
		return nil, fmt.Errorf("structured data exceeds redaction depth")
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("invalid JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("decode JSON for redaction: %w", err)
	}
	changed := false
	unsafeKey := false
	var nestedErr error
	var redact func(any) any
	redact = func(value any) any {
		switch v := value.(type) {
		case string:
			if strings.Contains(v, "\\") && json.Valid([]byte(v)) {
				nested, err := redactJSON([]byte(v), depth+1)
				if err != nil {
					nestedErr = err
					return v
				}
				if string(nested) != v {
					changed = true
				}
				return string(nested)
			}
			sanitized := Redact(v)
			if sanitized != v {
				changed = true
			}
			return sanitized
		case []any:
			for i, item := range v {
				v[i] = redact(item)
			}
			return v
		case map[string]any:
			for key, item := range v {
				if ContainsProtected(key) {
					unsafeKey = true
				}
				v[key] = redact(item)
			}
			return v
		default:
			return value
		}
	}
	sanitized := redact(value)
	if nestedErr != nil {
		return nil, nestedErr
	}
	if unsafeKey {
		return nil, fmt.Errorf("structured data contains a protected key")
	}
	if !changed {
		return data, nil
	}
	encoded, err := json.Marshal(sanitized)
	if err != nil {
		return nil, fmt.Errorf("encode redacted JSON: %w", err)
	}
	return encoded, nil
}
