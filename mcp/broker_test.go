package mcp

import (
	"context"
	"strings"
	"testing"
)

type staticBrokerTest struct {
	runAs string
	grant string
	name  string
	args  map[string]any
}

func (b *staticBrokerTest) ListTools(context.Context, string, string, string) ([]BrokerToolInfo, error) {
	return nil, nil
}
func (b *staticBrokerTest) ResolveCall(_ context.Context, _, runAs, grant string) (BrokerAuthorization, error) {
	b.runAs, b.grant = runAs, grant
	return BrokerAuthorization{Method: "static_header"}, nil
}
func (b *staticBrokerTest) CallStatic(_ context.Context, _, runAs, grant, name string, args map[string]any, _, _ string) (BrokerResult, error) {
	b.runAs, b.grant, b.name, b.args = runAs, grant, name, args
	return BrokerResult{Content: []BrokerContent{{Type: "text", Text: "done"}, {Type: "image", MIMEType: "image/png", Data: "aW1hZ2U="}}}, nil
}

func TestBrokerToolKeepsStaticCredentialInCommandCenter(t *testing.T) {
	broker := &staticBrokerTest{}
	tool, err := NewBrokerTool(broker, "linear", "service_principal:abc", "execution-grant", BrokerToolInfo{Name: "create_issue", InputSchema: []byte(`{"type":"object","properties":{"title":{"type":"string"}}}`)})
	if err != nil {
		t.Fatal(err)
	}
	text, media := tool.(*brokerTool).CallMedia(context.Background(), `{"title":"A"}`)
	if text != "done" || len(media) != 1 || media[0].MediaType != "image/png" || broker.runAs != "service_principal:abc" || broker.grant != "execution-grant" || broker.name != "create_issue" || broker.args["title"] != "A" {
		t.Fatalf("broker result text=%q media=%#v call=%#v", text, media, broker)
	}
	if strings.Contains(text, "secret") {
		t.Fatal("credential leaked into model result")
	}
}
