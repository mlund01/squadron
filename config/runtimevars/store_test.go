package runtimevars

import "testing"

func TestReplaceCopiesAndRemovesValues(t *testing.T) {
	input := map[string]string{"api_key": "first"}
	Replace(input)
	input["api_key"] = "mutated"

	value, err := Get("api_key")
	if err != nil || value != "first" {
		t.Fatalf("Get(api_key) = %q, %v; want first", value, err)
	}

	Replace(map[string]string{"region": "us-east"})
	if _, err := Get("api_key"); err == nil {
		t.Fatal("Replace retained a value absent from the new snapshot")
	}
	copy := LoadAll()
	copy["region"] = "changed"
	value, _ = Get("region")
	if value != "us-east" {
		t.Fatalf("LoadAll returned an alias; stored value is %q", value)
	}
}

func TestSensitivityPreservedAndLegacyDefaultsToSecret(t *testing.T) {
	ReplaceTyped(map[string]Value{"region": {Value: "west", Secret: false}, "token": {Value: "secret", Secret: true}})
	t.Cleanup(func() { Replace(nil) })
	flags := Sensitivity()
	if flags["region"] || !flags["token"] {
		t.Fatalf("incorrect sensitivity: %#v", flags)
	}
	flags["token"] = false
	if !Sensitivity()["token"] {
		t.Fatal("sensitivity map aliases the store")
	}
	Replace(map[string]string{"legacy": "value"})
	if !Sensitivity()["legacy"] {
		t.Fatal("legacy value was not marked sensitive")
	}
	Set("temporary", "value")
	if !Sensitivity()["temporary"] {
		t.Fatal("runtime credential was not marked sensitive")
	}
}

func TestReplaceTypedCopiesValuesAndRemovesOldEntries(t *testing.T) {
	input := map[string]Value{"token": {Value: "original", Secret: true}}
	ReplaceTyped(input)
	t.Cleanup(func() { Replace(nil) })
	input["token"] = Value{Value: "mutated", Secret: false}
	value, err := Get("token")
	if err != nil || value != "original" || !Sensitivity()["token"] {
		t.Fatal("typed snapshot was not copied")
	}
	ReplaceTyped(map[string]Value{"region": {Value: "west", Secret: false}})
	if _, err := Get("token"); err == nil {
		t.Fatal("old typed entry remained after replacement")
	}
}
