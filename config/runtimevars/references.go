package runtimevars

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"
)

// References holds opaque placeholders for a fixed set of approved variable
// names. It does not retain their values. Create one per configuration load.
type References struct {
	tokens map[string]string // opaque token -> variable name
	names  map[string]string // variable name -> opaque token
}

func NewReferences(names []string) (*References, error) {
	refs := &References{tokens: make(map[string]string, len(names)), names: make(map[string]string, len(names))}
	for _, name := range names {
		random := make([]byte, 32)
		if _, err := rand.Read(random); err != nil {
			return nil, fmt.Errorf("create secret reference: %w", err)
		}
		token := "__squadron_secret_" + base64.RawURLEncoding.EncodeToString(random) + "__"
		refs.tokens[token] = name
		refs.names[name] = token
	}
	return refs, nil
}

// Names returns a copy of the names and opaque placeholders for HCL evaluation.
func (r *References) Names() map[string]string {
	result := make(map[string]string, len(r.names))
	for name, token := range r.names {
		result[name] = token
	}
	return result
}

// Resolve is restricted to connection transport configuration. It must never be
// applied to model-generated tool arguments or other model-visible content.
func (r *References) Resolve(input string) (string, error) {
	pairs := make([]string, 0, len(r.tokens)*2)
	for token, name := range r.tokens {
		if !strings.Contains(input, token) {
			continue
		}
		value, err := Get(name)
		if err != nil {
			return "", fmt.Errorf("secret %q is unavailable", name)
		}
		pairs = append(pairs, token, value)
	}
	return strings.NewReplacer(pairs...).Replace(input), nil
}
