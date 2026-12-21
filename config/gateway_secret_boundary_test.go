package config

import (
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"squadron/config/runtimevars"
	"strings"
	"testing"
)

func TestGatewayCredentialIsResolvedOnlyForStartup(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"token": {Value: "gateway-private", Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	vars := []Variable{{Name: "token"}}
	public, _ := buildVarsContext(vars)
	trusted, refs, err := buildTransportContext(public, vars)
	if err != nil {
		t.Fatal(err)
	}
	file, diags := hclparse.NewParser().ParseHCL([]byte(`gateway "test" {
 version = "local"
 settings = { token = vars.token }
}`), "test.hcl")
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	content, diags := file.Body.Content(&hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "gateway", LabelNames: []string{"name"}}}})
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	gateway, err := parseGatewayBlock(content.Blocks[0], public, trusted, refs)
	if err != nil {
		t.Fatal(err)
	}
	if !gateway.UsesCredentials() || strings.Contains(gateway.Settings["token"], "gateway-private") {
		t.Fatal("gateway config exposed credential")
	}
	settings, err := gateway.ResolveSettings()
	if err != nil || settings["token"] != "gateway-private" {
		t.Fatalf("gateway credential unavailable: %v", err)
	}
}

func TestGatewayPublicDefaultsRemainAvailableAfterSync(t *testing.T) {
	runtimevars.Replace(nil)
	t.Cleanup(func() { runtimevars.Replace(nil) })
	vars := []Variable{{Name: "gateway_region", Default: "west"}}
	public, _ := buildVarsContext(vars)
	trusted, refs, err := buildTransportContext(public, vars)
	if err != nil {
		t.Fatal(err)
	}
	file, diags := hclparse.NewParser().ParseHCL([]byte(`gateway "test" {
 version = "local"
 settings = { region = vars.gateway_region }
}`), "test.hcl")
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	content, diags := file.Body.Content(&hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "gateway", LabelNames: []string{"name"}}}})
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	gateway, err := parseGatewayBlock(content.Blocks[0], public, trusted, refs)
	if err != nil {
		t.Fatal(err)
	}
	if !gateway.RequiresRuntimeVars() {
		t.Fatal("gateway did not wait for variable sync")
	}
	settings, err := gateway.ResolveSettings()
	if err != nil || settings["region"] != "west" {
		t.Fatalf("public default was lost: %v", err)
	}
}
