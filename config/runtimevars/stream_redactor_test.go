package runtimevars

import "testing"

func TestStreamRedactorAllChunkBoundaries(t *testing.T) {
	for _, secret := range []string{"secret-value", "aaa", "é秘密"} {
		text := "prefix " + secret + " suffix"
		for split := 0; split <= len(text); split++ {
			r := NewStreamRedactor([]string{secret})
			got := r.Write(text[:split]) + r.Write(text[split:]) + r.Flush()
			if got != "prefix [REDACTED] suffix" {
				t.Fatalf("secret %q at byte %d: %q", secret, split, got)
			}
		}
	}
}
func TestStreamRedactorOverlappingAndPartial(t *testing.T) {
	r := NewStreamRedactor([]string{"aaa"})
	if got := r.Write("aaaa") + r.Flush(); got != "[REDACTED]a" {
		t.Fatalf("overlap: %q", got)
	}
	r = NewStreamRedactor([]string{"secret"})
	if got := r.Write("ordinary sec") + r.Flush(); got != "ordinary sec" {
		t.Fatalf("partial: %q", got)
	}
}

func TestStreamRedactorObservesNewProtectedValues(t *testing.T) {
	ReplaceTyped(nil)
	t.Cleanup(func() { Replace(nil) })
	r := NewStreamRedactor(nil)
	first := r.Write("prefixsafe ")
	ReplaceTyped(map[string]Value{"stream_rotation_test": {Value: "newly-protected-secret", Secret: true}})
	got := first + r.Write("newly-protected-secret") + r.Flush()
	if got != "prefixsafe [REDACTED]" {
		t.Fatalf("newly protected value leaked: %q", got)
	}
}
