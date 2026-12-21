package config

import (
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"squadron/config/runtimevars"
)

func TestMCPSecretsOnlyInCredentialFields(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"token": {Value: "secret-value", Secret: true}, "region": {Value: "west"}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	vars := []Variable{{Name: "token"}, {Name: "region"}}
	public, _ := buildVarsContext(vars)
	trusted, refs, err := buildTransportContext(public, vars)
	if err != nil {
		t.Fatal(err)
	}
	parse := func(src string) (*MCPServer, error) {
		file, diags := hclparse.NewParser().ParseHCL([]byte(src), "test.hcl")
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		content, diags := file.Body.Content(&hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "mcp", LabelNames: []string{"name"}}}})
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		return parseMCPServerBlock(content.Blocks[0], public, trusted, refs)
	}
	srv, err := parse(`mcp "example" {
  url = "https://example.com"
  headers = { Authorization = "Bearer ${vars.token}" }
  env = { TOKEN = vars.token, REGION = vars.region }
  client_id = "client"
  client_secret = vars.token
 }`)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{srv.Headers["Authorization"], srv.Env["TOKEN"], srv.ClientSecret} {
		if strings.Contains(value, "secret-value") {
			t.Fatal("credential leaked into stored config")
		}
		resolved, err := srv.ResolveCredential(value)
		if err != nil || !strings.Contains(resolved, "secret-value") {
			t.Fatalf("credential not resolved: %v", err)
		}
	}
	if srv.Env["REGION"] != "west" {
		t.Fatal("ordinary variable not preserved")
	}
	for _, src := range []string{
		`mcp "example" { url = vars.token }`,
		`mcp "example" { command = vars.token }`,
		`mcp "example" { headers = { (vars.token) = "value" } }`,
	} {
		if _, err := parse(src); err == nil {
			t.Errorf("accepted secret in forbidden field: %s", src)
		}
	}
}

func TestMCPHostSecretIsResolvedOnlyForStartup(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"token": {Value: "host-private", Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	vars := []Variable{{Name: "token"}}
	public, _ := buildVarsContext(vars)
	trusted, refs, err := buildTransportContext(public, vars)
	if err != nil {
		t.Fatal(err)
	}
	parse := func(src string) (*MCPHostConfig, error) {
		file, diags := hclparse.NewParser().ParseHCL([]byte(src), "host.hcl")
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		content, diags := file.Body.Content(&hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "mcp_host"}}})
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		return parseMCPHostBlock(content.Blocks[0], public, trusted, refs)
	}
	cfg, err := parse(`mcp_host {
  enabled = true
  secret = vars.token
 }`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cfg.Secret, "host-private") {
		t.Fatal("host config contains secret")
	}
	resolved, err := cfg.ResolveSecret()
	if err != nil || resolved != "host-private" {
		t.Fatalf("host secret not resolved: %v", err)
	}
	runtimevars.Delete("token")
	if _, err := cfg.ResolveSecret(); err == nil {
		t.Fatal("missing secret was accepted")
	}
	if _, err := parse(`mcp_host { port = vars.token }`); err == nil {
		t.Fatal("secret accepted in host port")
	}
}

func TestMCPHostReferenceWaitsForSyncAndTracksRotation(t *testing.T) {
	runtimevars.Replace(nil)
	t.Cleanup(func() { runtimevars.Replace(nil) })
	vars := []Variable{{Name: "host_token", Default: "unsafe-default"}}
	public, _ := buildVarsContext(vars)
	trusted, refs, err := buildHostSecretContext(public, vars)
	if err != nil {
		t.Fatal(err)
	}
	file, diags := hclparse.NewParser().ParseHCL([]byte(`mcp_host {
  enabled = true
  secret = vars.host_token
 }`), "test.hcl")
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	body, diags := file.Body.Content(&hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "mcp_host"}}})
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	host, err := parseMCPHostBlock(body.Blocks[0], public, trusted, refs)
	if err != nil {
		t.Fatal(err)
	}
	if !host.RequiresRuntimeVars() || !host.RequiresAuthentication() {
		t.Fatal("host did not declare sync and auth dependencies")
	}
	if _, err = host.ResolveSecret(); err == nil {
		t.Fatal("host used an unsynced default for authentication")
	}
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"host_token": {Value: "first-key", Secret: false}})
	if got, err := host.ResolveSecret(); err != nil || got != "first-key" {
		t.Fatalf("initial secret: %v", err)
	}
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"host_token": {Value: "rotated-key", Secret: true}})
	if got, err := host.ResolveSecret(); err != nil || got != "rotated-key" {
		t.Fatalf("rotated secret: %v", err)
	}
	runtimevars.Replace(nil)
	if _, err = host.ResolveSecret(); err == nil {
		t.Fatal("removed secret still resolved")
	}
}
