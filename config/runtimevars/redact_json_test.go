package runtimevars

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactJSONPreservesTypesAndEscapedSecrets(t *testing.T) {
	secret := "password-\"quoted\"-\\-value"
	ReplaceTyped(map[string]Value{"json_redact_test": {Value: secret, Secret: true}})
	t.Cleanup(func() { Replace(nil) })
	original, err := json.Marshal(map[string]any{"text": "prefix " + secret, "nested": []any{secret, float64(3), true}})
	if err != nil {
		t.Fatal(err)
	}
	redacted, err := RedactJSON(original)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(redacted, &decoded); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(decoded["text"].(string), secret) || decoded["nested"].([]any)[0] != "[REDACTED]" || decoded["nested"].([]any)[1] != float64(3) {
		t.Fatalf("unexpected redaction: %s", redacted)
	}
	if _, err := RedactJSON([]byte(`{"oops":`)); err == nil {
		t.Fatal("invalid JSON was accepted")
	}
}

func TestRedactJSONRejectsSecretInObjectKey(t *testing.T) {
	ReplaceTyped(map[string]Value{"key_redaction_test": {Value: "private-json-key", Secret: true}})
	t.Cleanup(func() { Replace(nil) })
	data := []byte(`{"private-json-\u006bey":"value"}`)
	if result, err := RedactJSON(data); err == nil || len(result) != 0 {
		t.Fatal("protected JSON key was allowed")
	}
}

func TestNestedJSONStringRedactsEscapedValue(t *testing.T) {
	secret := `nested-"quoted"-value`
	ReplaceTyped(map[string]Value{"nested_json_test": {Value: secret, Secret: true}})
	t.Cleanup(func() { Replace(nil) })
	inner, err := json.Marshal(map[string]string{"token": secret})
	if err != nil {
		t.Fatal(err)
	}
	outer, err := json.Marshal(map[string]string{"payload": string(inner)})
	if err != nil {
		t.Fatal(err)
	}
	if !ContainsProtectedJSON(outer) {
		t.Fatal("nested escaped value was not detected")
	}
	safe, err := RedactJSON(outer)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]string
	if err = json.Unmarshal(safe, &decoded); err != nil {
		t.Fatal(err)
	}
	var nested map[string]string
	if err = json.Unmarshal([]byte(decoded["payload"]), &nested); err != nil {
		t.Fatal(err)
	}
	if nested["token"] != "[REDACTED]" {
		t.Fatalf("nested value was not redacted: %q", nested["token"])
	}
}
