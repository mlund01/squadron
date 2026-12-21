package mcphost

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"squadron/config"
)

func TestVariableToolsReturnMetadataWithoutValues(t *testing.T) {
	config.ReplaceRuntimeVars(map[string]string{"secret_override": "sensitive-override-value", "undeclared": "undeclared-sensitive-value", "ordinary": "ordinary-value"})
	t.Cleanup(func() { config.ReplaceRuntimeVars(nil) })
	h := &handlers{deps: Deps{Config: func() *config.Config {
		return &config.Config{Variables: []config.Variable{
			{Name: "secret_override", Secret: true, Default: "sensitive-default-value"},
			{Name: "ordinary", Secret: false},
			{Name: "secret_default", Secret: true, Default: "private-default-value"},
		}}
	}}}
	list, err := h.listVars(context.Background(), mcp.CallToolRequest{})
	if err != nil {
		t.Fatal(err)
	}
	results := []*mcp.CallToolResult{list}
	for _, name := range []string{"secret_override", "undeclared", "ordinary", "secret_default"} {
		req := mcp.CallToolRequest{}
		req.Params.Arguments = map[string]any{"name": name}
		result, err := h.getVar(context.Background(), req)
		if err != nil || result.IsError {
			t.Fatalf("get %s failed: %v", name, err)
		}
		results = append(results, result)
	}
	for _, result := range results {
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{"sensitive-override-value", "sensitive-default-value", "private-default-value", "undeclared-sensitive-value", "ordinary-value", "sens", "priv"} {
			if strings.Contains(string(data), value) {
				t.Errorf("variable value or prefix exposed in tool result")
			}
		}
	}
}
