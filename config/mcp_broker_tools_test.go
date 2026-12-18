package config

import "testing"

func TestBrokeredMCPToolReference(t *testing.T) {
	servers := []MCPServer{{Name: "linear", URL: "https://mcp.linear.app/mcp"}, {Name: "local", Command: "./local"}}
	for _, tc := range []struct {
		ref  string
		want bool
	}{
		{"mcp.linear.create_issue", true},
		{"mcp.linear.", false},
		{"mcp.linear.create issue", false},
		{"mcp.local.read", false},
		{"mcp.other.read", false},
	} {
		if got := brokeredMCPToolReference(tc.ref, servers); got != tc.want {
			t.Errorf("%q: got %v, want %v", tc.ref, got, tc.want)
		}
	}
}
