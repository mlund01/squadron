package config

import (
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"squadron/config/runtimevars"
)

func TestGeneralVariableContextExcludesSensitiveAndUndeclaredValues(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{
		"region":          {Value: "west", Secret: false},
		"token":           {Value: "private", Secret: true},
		"declared_secret": {Value: "private2", Secret: false},
		"undeclared":      {Value: "unknown", Secret: false},
	})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	variables := []Variable{{Name: "region"}, {Name: "token"}, {Name: "declared_secret", Secret: true}, {Name: "defaulted", Default: "safe"}}
	_, values := buildVarsContext(variables)
	if values["region"].AsString() != "west" || values["defaulted"].AsString() != "safe" {
		t.Fatal("ordinary variables were not preserved")
	}
	for _, name := range []string{"token", "declared_secret", "undeclared"} {
		if _, exists := values[name]; exists {
			t.Errorf("sensitive or undeclared variable %q appeared in general context", name)
		}
	}
}

func TestTaskParsingRejectsSecretBeforeExecution(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"token": {Value: "secret-value", Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	ctx, _ := buildVarsContext([]Variable{{Name: "token"}})
	file, diags := hclparse.NewParser().ParseHCL([]byte(`task "work" { objective = "Token: ${vars.token}" }`), "test.hcl")
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	content, diags := file.Body.Content(&hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "task", LabelNames: []string{"name"}}}})
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	if _, err := parseTaskBlock(content.Blocks[0], ctx); err == nil {
		t.Fatal("task referencing a secret was accepted during configuration parsing")
	}
}

func TestTaskObjectiveCannotResolveSecret(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{
		"region": {Value: "west", Secret: false},
		"token":  {Value: "secret-value", Secret: true},
	})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	_, values := buildVarsContext([]Variable{{Name: "region"}, {Name: "token"}})
	for _, test := range []struct {
		expression string
		wantError  bool
	}{
		{`"Deploy to ${vars.region}"`, false},
		{`"Token: ${vars.token}"`, true},
	} {
		expr, diags := hclsyntax.ParseExpression([]byte(test.expression), "test.hcl", hcl.InitialPos)
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		task := Task{ObjectiveExpr: expr}
		output, err := task.ResolvedObjective(values, map[string]cty.Value{})
		if (err != nil) != test.wantError {
			t.Fatalf("expression %s: output=%q err=%v", test.expression, output, err)
		}
	}
}
