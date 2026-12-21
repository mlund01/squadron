package runtimevars

import (
	"strings"
	"testing"
)

func TestReferencesResolveAtUseAndDoNotRecursivelySubstitute(t *testing.T) {
	ReplaceTyped(map[string]Value{"first": {Value: "first", Secret: true}, "second": {Value: "second", Secret: true}})
	t.Cleanup(func() { Replace(nil) })
	refs, err := NewReferences([]string{"first", "second"})
	if err != nil {
		t.Fatal(err)
	}
	tokens := refs.Names()
	Set("first", tokens["second"])
	got, err := refs.Resolve("Bearer " + tokens["first"])
	if err != nil || got != "Bearer "+tokens["second"] {
		t.Fatalf("unexpected resolution: %q %v", got, err)
	}
	Set("first", "rotated")
	got, err = refs.Resolve(tokens["first"])
	if err != nil || got != "rotated" {
		t.Fatalf("rotation not applied: %q %v", got, err)
	}
	Delete("first")
	if _, err := refs.Resolve(tokens["first"]); err == nil || strings.Contains(err.Error(), "rotated") {
		t.Fatal("missing credential was not rejected safely")
	}
}

func TestRedactRetainsRotatedSecretValues(t *testing.T) {
	ReplaceTyped(map[string]Value{"rotate_test": {Value: "private-before-rotation", Secret: true}})
	t.Cleanup(func() { Replace(nil) })
	ReplaceTyped(map[string]Value{"rotate_test": {Value: "private-after-rotation", Secret: true}})
	result := Redact("private-before-rotation private-after-rotation")
	if strings.Contains(result, "private-before-rotation") || strings.Contains(result, "private-after-rotation") {
		t.Fatal("rotated secret appeared in output")
	}
}
