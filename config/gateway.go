package config

import (
	"fmt"
	"squadron/config/runtimevars"
	"strings"
)

// Gateway is the parsed `gateway "name" { ... }` HCL block. Squadron
// supports at most one gateway per instance — enforced at parse time.
type Gateway struct {
	credentialRefs      *runtimevars.References
	requiresRuntimeVars bool
	Name                string            `hcl:"name,label"`
	Source              string            `hcl:"source,optional"`
	Version             string            `hcl:"version"`
	Settings            map[string]string `hcl:"-"` // parsed manually from the settings block/attribute
}

// RequiresRuntimeVars reports whether settings depend on workspace sync.
func (g *Gateway) RequiresRuntimeVars() bool { return g.requiresRuntimeVars }

// UsesCredentials reports whether a configured setting contains a secret reference.
func (g *Gateway) UsesCredentials() bool {
	if g.credentialRefs == nil {
		return false
	}
	for _, value := range g.Settings {
		for _, token := range g.credentialRefs.Names() {
			if strings.Contains(value, token) {
				return true
			}
		}
	}
	return false
}

// ResolveSettings supplies gateway credentials only when starting its process.
func (g *Gateway) ResolveSettings() (map[string]string, error) {
	result := make(map[string]string, len(g.Settings))
	for key, value := range g.Settings {
		if g.credentialRefs != nil {
			var err error
			value, err = g.credentialRefs.Resolve(value)
			if err != nil {
				return nil, fmt.Errorf("gateway %q setting %q: %w", g.Name, key, err)
			}
		}
		result[key] = value
	}
	return result, nil
}

func (g *Gateway) Validate() error {
	if g.Name == "" {
		return fmt.Errorf("gateway name is required")
	}
	if g.Source == "" && g.Version != "local" {
		return fmt.Errorf("gateway %q: source is required (unless version is 'local')", g.Name)
	}
	if g.Version == "" {
		return fmt.Errorf("gateway %q: version is required", g.Name)
	}
	if !semverRegex.MatchString(g.Version) {
		return fmt.Errorf("gateway %q: invalid version %q: must be 'local' or semantic version (e.g., v1.0.0)", g.Name, g.Version)
	}
	return nil
}

// IsLocal — version="local" skips the GitHub download path and uses
// the binary already present in the cache.
func (g *Gateway) IsLocal() bool { return g.Version == "local" }
