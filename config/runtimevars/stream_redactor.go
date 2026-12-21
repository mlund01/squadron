package runtimevars

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// StreamRedactor withholds any suffix that could be the start of a known
// protected value. Use separate instances for independent output streams.
// Call Flush when a stream ends. It protects exact values, not transformations.
type StreamRedactor struct {
	pending     string
	additional  map[string]bool
	values      []string
	version     uint64
	initialized bool
}

func NewStreamRedactor(additional []string) *StreamRedactor {
	r := &StreamRedactor{additional: make(map[string]bool, len(additional))}
	for _, value := range additional {
		if value != "" {
			r.additional[value] = true
		}
	}
	return r
}

func (r *StreamRedactor) Write(chunk string) string { r.pending += chunk; return r.drain(false) }
func (r *StreamRedactor) Flush() string             { return r.drain(true) }

func (r *StreamRedactor) drain(final bool) string {
	store.RLock()
	if !r.initialized || r.version != store.protectedVersion {
		values := make([]string, 0, len(store.protectedValues)+len(r.additional))
		for value := range store.protectedValues {
			values = append(values, value)
		}
		for value := range r.additional {
			values = append(values, value)
		}
		sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
		r.values, r.version, r.initialized = values, store.protectedVersion, true
	}
	store.RUnlock()
	values := r.values
	var out strings.Builder
	offset := 0
	for offset < len(r.pending) {
		remaining := r.pending[offset:]
		matched, partial := false, false
		for _, value := range values {
			if !final && len(remaining) < len(value) && strings.HasPrefix(value, remaining) {
				partial = true
				break
			}
			if strings.HasPrefix(remaining, value) {
				out.WriteString("[REDACTED]")
				offset += len(value)
				matched = true
				break
			}
		}
		if partial {
			break
		}
		if matched {
			continue
		}
		if !final && !utf8.FullRuneInString(remaining) {
			break
		}
		_, size := utf8.DecodeRuneInString(remaining)
		if size == 0 {
			break
		}
		out.WriteString(remaining[:size])
		offset += size
	}
	r.pending = r.pending[offset:]
	return out.String()
}
