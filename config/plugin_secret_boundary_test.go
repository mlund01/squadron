package config

import (
	"errors"
	"squadron/config/runtimevars"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
)

type credentialPlugin struct {
	allowed    []string
	configured map[string]string
	failure    error
}

func (p *credentialPlugin) CredentialSettings() ([]string, error) { return p.allowed, nil }
func (p *credentialPlugin) Configure(settings map[string]string) error {
	p.configured = settings
	return p.failure
}

func TestPluginSecretRequiresDeclaredCredentialSetting(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"token": {Value: "plugin-private", Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	refs, err := runtimevars.NewReferences([]string{"token"})
	if err != nil {
		t.Fatal(err)
	}
	settings := map[string]string{"api_key": refs.Names()["token"], "region": "west"}
	plugin := &credentialPlugin{}
	if err := configurePluginCredentials(plugin, "example", settings, refs); err == nil || plugin.configured != nil {
		t.Fatal("undeclared credential reached plugin")
	}
	plugin.allowed = []string{"api_key"}
	if err := configurePluginCredentials(plugin, "example", settings, refs); err != nil {
		t.Fatal(err)
	}
	if plugin.configured["api_key"] != "plugin-private" || plugin.configured["region"] != "west" {
		t.Fatal("declared credential not passed correctly")
	}
	if strings.Contains(settings["api_key"], "plugin-private") {
		t.Fatal("stored config contains secret")
	}
	plugin.failure = errors.New("plugin-private")
	if err := configurePluginCredentials(plugin, "example", settings, refs); err == nil || strings.Contains(err.Error(), "plugin-private") {
		t.Fatal("plugin error exposed secret")
	}
}

func TestPluginSecretReferenceOnlyInSettings(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"token": {Value: "plugin-credential-private", Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	public, _ := buildVarsContext([]Variable{{Name: "token"}})
	trusted, _, err := buildTransportContext(public, []Variable{{Name: "token"}})
	if err != nil {
		t.Fatal(err)
	}
	parse := func(source string) (*Plugin, error) {
		file, d := hclparse.NewParser().ParseHCL([]byte(source), "test.hcl")
		if d.HasErrors() {
			t.Fatal(d)
		}
		content, d := file.Body.Content(&hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "plugin", LabelNames: []string{"name"}}}})
		if d.HasErrors() {
			t.Fatal(d)
		}
		return parsePluginBlock(content.Blocks[0], public, trusted)
	}
	plugin, err := parse(`plugin "test" {
  version = "local"
  settings { api_key = vars.token }
 }`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plugin.Settings["api_key"], "plugin-credential-private") {
		t.Fatal("stored settings contain protected value")
	}
	if _, err := parse(`plugin "test" { version = vars.token }`); err == nil {
		t.Fatal("secret accepted in plugin version")
	}
}
