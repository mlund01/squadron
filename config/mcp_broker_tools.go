package config

import (
	"context"
	"strings"

	"squadron/aitools"
	"squadron/mcp"
)

func brokeredMCPToolReference(ref string, servers []MCPServer) bool {
	for _, server := range servers {
		if !strings.HasPrefix(server.URL, "https://") {
			continue
		}
		name, ok := strings.CutPrefix(ref, "mcp."+server.Name+".")
		if ok && name != "" && !strings.ContainsAny(name, " \t\r\n") {
			return true
		}
	}
	return false
}

// OverlayBrokeredMCPTools replaces worker-global tools for remote HTTPS MCP
// connections with tools bound to the current execution identity. A missing
// authorization leaves those tools unavailable; it never exposes a shared
// client that might belong to another identity.
func OverlayBrokeredMCPTools(ctx context.Context, tools map[string]aitools.Tool, refs []string, servers []MCPServer, broker mcp.Broker, runAs, grant string) {
	if broker == nil || runAs == "" {
		return
	}
	for _, server := range servers {
		if !strings.HasPrefix(server.URL, "https://") {
			continue
		}
		prefix := "mcp." + server.Name + "."
		for ref := range tools {
			if strings.HasPrefix(ref, prefix) {
				delete(tools, ref)
			}
		}
		requested := false
		all := false
		wanted := map[string]bool{}
		for _, ref := range refs {
			if !strings.HasPrefix(ref, prefix) {
				continue
			}
			requested = true
			name := strings.TrimPrefix(ref, prefix)
			if name == "all" {
				all = true
			} else {
				wanted[name] = true
			}
		}
		if !requested {
			continue
		}
		infos, err := broker.ListTools(ctx, server.Name, runAs, grant)
		if err != nil {
			continue
		}
		for _, info := range infos {
			if !all && !wanted[info.Name] {
				continue
			}
			tool, err := mcp.NewBrokerTool(broker, server.Name, runAs, grant, info)
			if err == nil {
				tools[prefix+info.Name] = tool
			}
		}
	}
}
