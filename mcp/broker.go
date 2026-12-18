package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	mcpproto "github.com/mark3labs/mcp-go/mcp"

	"squadron/aitools"
)

// Broker is the worker's identity-scoped link to Command Center. It never
// exposes a stored static key. OAuth access tokens are requested only at the
// instant of a tool call and are not persisted with mission state.
type Broker interface {
	ListTools(context.Context, string, string, string) ([]BrokerToolInfo, error)
	ResolveCall(context.Context, string, string, string) (BrokerAuthorization, error)
	CallStatic(context.Context, string, string, string, string, map[string]any, string, string) (BrokerResult, error)
}

type BrokerToolInfo struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	ReplaySafe  bool            `json:"replaySafe"`
}

type BrokerAuthorization struct {
	Method      string `json:"method"`
	URL         string `json:"url"`
	AccessToken string `json:"accessToken"`
}

type BrokerContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
}

type BrokerResult struct {
	Content []BrokerContent `json:"content"`
	IsError bool            `json:"isError"`
}

type brokerTool struct {
	broker     Broker
	connection string
	runAs      string
	grant      string
	info       BrokerToolInfo
	schema     aitools.Schema
}

func NewBrokerTool(broker Broker, connection, runAs, grant string, info BrokerToolInfo) (aitools.Tool, error) {
	var input mcpproto.ToolInputSchema
	if err := json.Unmarshal(info.InputSchema, &input); err != nil {
		return nil, fmt.Errorf("invalid brokered MCP tool schema: %w", err)
	}
	return &brokerTool{broker: broker, connection: connection, runAs: runAs, grant: grant, info: info, schema: convertSchema(input)}, nil
}

func (t *brokerTool) ToolName() string                  { return t.info.Name }
func (t *brokerTool) ToolDescription() string           { return t.info.Description }
func (t *brokerTool) ToolPayloadSchema() aitools.Schema { return t.schema }
func (t *brokerTool) ToolReplaySafe() bool              { return t.info.ReplaySafe }
func (t *brokerTool) Call(ctx context.Context, input string) string {
	text, _ := t.CallMedia(ctx, input)
	return text
}

func (t *brokerTool) CallMedia(ctx context.Context, input string) (string, []aitools.MediaBlock) {
	var args map[string]any
	if strings.TrimSpace(input) != "" {
		if err := json.Unmarshal([]byte(input), &args); err != nil {
			return "error: invalid MCP tool arguments", nil
		}
	}
	metadata, _ := aitools.InvocationMetadataFromContext(ctx)
	authorization, err := t.broker.ResolveCall(ctx, t.connection, t.runAs, t.grant)
	if err != nil {
		return "error: connector authorization unavailable", nil
	}
	if authorization.Method == "static_header" {
		result, err := t.broker.CallStatic(ctx, t.connection, t.runAs, t.grant, t.info.Name, args, metadata.ToolUseID, metadata.IdempotencyKey)
		if err != nil {
			return "error: MCP tool call unavailable", nil
		}
		return brokerResultContent(result)
	}
	if authorization.Method != "authorization_code" && authorization.Method != "client_credentials" && authorization.Method != "anonymous" {
		return "error: unsupported connector authorization", nil
	}
	if authorization.URL == "" || (authorization.Method != "anonymous" && authorization.AccessToken == "") {
		return "error: connector authorization unavailable", nil
	}
	headers := map[string]string{}
	if authorization.AccessToken != "" {
		headers["Authorization"] = "Bearer " + authorization.AccessToken
	}
	client, err := LoadEphemeralWithContext(ctx, t.connection, Spec{URL: authorization.URL, Headers: headers})
	if err != nil {
		return "error: MCP transport unavailable", nil
	}
	defer client.Close()
	tool, err := client.GetTool(t.info.Name)
	if err != nil {
		return "error: MCP tool unavailable", nil
	}
	mediaTool, ok := tool.(aitools.MediaTool)
	if ok {
		return mediaTool.CallMedia(ctx, input)
	}
	return tool.Call(ctx, input), nil
}

func brokerResultContent(result BrokerResult) (string, []aitools.MediaBlock) {
	var out strings.Builder
	var media []aitools.MediaBlock
	for _, content := range result.Content {
		switch content.Type {
		case "text":
			if out.Len() > 0 {
				out.WriteByte('\n')
			}
			out.WriteString(content.Text)
		case "image":
			media = append(media, aitools.MediaBlock{Kind: aitools.MediaKindImage, MediaType: content.MIMEType, Data: content.Data})
		}
	}
	text := out.String()
	if result.IsError {
		return "error: " + text, nil
	}
	return text, media
}
