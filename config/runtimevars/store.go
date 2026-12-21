// Package runtimevars holds the workspace variable snapshot supplied by the
// Command Center. Values live only in process memory on the Squadron worker.
package runtimevars

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Value retains sensitivity from the workspace store alongside the runtime value.
type Value struct {
	Value  string `json:"value"`
	Secret bool   `json:"secret"`
}

var store = struct {
	sync.RWMutex
	values           map[string]Value
	protectedNames   map[string]bool
	protectedValues  map[string]bool
	protectedVersion uint64
}{values: make(map[string]Value), protectedNames: make(map[string]bool), protectedValues: make(map[string]bool)}

// Replace accepts a legacy snapshot without sensitivity metadata. Every value
// is considered secret until an authoritative sensitivity flag is available.
func Replace(values map[string]string) {
	typed := make(map[string]Value, len(values))
	for name, value := range values {
		typed[name] = Value{Value: value, Secret: true}
	}
	ReplaceTyped(typed)
}

func ReplaceTyped(values map[string]Value) {
	store.Lock()
	defer store.Unlock()
	store.values = make(map[string]Value, len(values))
	for name, value := range values {
		store.values[name] = value
		if (value.Secret || store.protectedNames[name]) && value.Value != "" {
			addProtectedLocked(value.Value)
		}
	}
}

// addProtectedLocked must be called while holding the store write lock.
func addProtectedLocked(value string) {
	if !store.protectedValues[value] {
		store.protectedValues[value] = true
		store.protectedVersion++
	}
}

// ProtectNames marks values whose declaration or absence of a declaration
// makes them sensitive, even when the synced metadata says otherwise.
func ProtectNames(names []string) {
	store.Lock()
	defer store.Unlock()
	for _, name := range names {
		store.protectedNames[name] = true
		if value, ok := store.values[name]; ok && value.Value != "" {
			addProtectedLocked(value.Value)
		}
	}
}

// Redact removes exact known protected values, including previous values
// retained after rotation. It is defense in depth, not protection against
// transformed or encoded values returned by untrusted code.
func Redact(input string) string {
	store.RLock()
	values := make([]string, 0, len(store.protectedValues))
	for value := range store.protectedValues {
		values = append(values, value)
	}
	store.RUnlock()
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	for _, value := range values {
		input = strings.ReplaceAll(input, value, "[REDACTED]")
	}
	return input
}

func LoadAll() map[string]string {
	store.RLock()
	defer store.RUnlock()
	values := make(map[string]string, len(store.values))
	for name, value := range store.values {
		values[name] = value.Value
	}
	return values
}

// Snapshot returns a consistent copy of runtime values and their sensitivity.
func Snapshot() map[string]Value {
	store.RLock()
	defer store.RUnlock()
	values := make(map[string]Value, len(store.values))
	for name, value := range store.values {
		values[name] = value
	}
	return values
}

// Sensitivity returns a copy of the sensitivity flags without returning values.
func Sensitivity() map[string]bool {
	store.RLock()
	defer store.RUnlock()
	flags := make(map[string]bool, len(store.values))
	for name, value := range store.values {
		flags[name] = value.Secret
	}
	return flags
}

func Get(name string) (string, error) {
	store.RLock()
	defer store.RUnlock()
	value, ok := store.values[name]
	if !ok {
		return "", fmt.Errorf("variable %q not found", name)
	}
	return value.Value, nil
}

// Set and Delete support short-lived runtime credentials such as an MCP OAuth
// refresh. Durable credential ownership belongs to Command Center.
func Set(name, value string) {
	store.Lock()
	defer store.Unlock()
	store.values[name] = Value{Value: value, Secret: true}
	if value != "" {
		addProtectedLocked(value)
	}
}

func Delete(name string) {
	store.Lock()
	defer store.Unlock()
	delete(store.values, name)
}
