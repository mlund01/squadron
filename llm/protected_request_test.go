package llm

import (
	"context"
	"encoding/json"
	"errors"
	"squadron/config/runtimevars"
	"strings"
	"testing"
)

func TestModelRequestRejectsProtectedDataBeforeProvider(t *testing.T) {
	secret := "llm-guard-sensitive"
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"llm_test": {Value: secret, Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	tests := []struct {
		name     string
		messages []Message
		tools    []ToolDefinition
	}{
		{name: "system text", messages: []Message{{Role: RoleSystem, Content: "hidden " + secret}}},
		{name: "split adjacent text", messages: []Message{{Role: RoleUser, Parts: []ContentBlock{{Type: ContentTypeText, Text: "llm-guard-"}, {Type: ContentTypeText, Text: "sensitive"}}}}},
		{name: "tool result", messages: []Message{{Role: RoleUser, Parts: []ContentBlock{{Type: ContentTypeToolResult, ToolResult: &ToolResultBlock{Content: "returned " + secret}}}}}},
		{name: "escaped tool input", messages: []Message{{Role: RoleAssistant, Parts: []ContentBlock{{Type: ContentTypeToolUse, ToolUse: &ToolUseBlock{Name: "lookup", Input: json.RawMessage(`{"key":"llm-guard-\u0073ensitive"}`)}}}}}},
		{name: "schema key", tools: []ToolDefinition{{Name: "tool", InputSchema: json.RawMessage(`{"properties":{"llm-guard-sensitive":{"type":"string"}}}`)}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			provider := &failingProvider{}
			session := NewSession(provider, "model")
			session.LoadMessages(test.messages)
			session.SetTools(test.tools)
			_, err := session.ContinueStream(context.Background(), nil)
			if !errors.Is(err, ErrProtectedModelRequest) || provider.callCount != 0 {
				t.Fatalf("provider was reached or wrong error: calls=%d err=%v", provider.callCount, err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatal("error exposed protected value")
			}
		})
	}
}

func TestModelRequestAllowsOrdinaryData(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"ordinary_test": {Value: "public-zone", Secret: false}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	provider := &failingProvider{}
	session := NewSession(provider, "model")
	if _, err := session.SendStream(context.Background(), "use public-zone", nil); err != nil || provider.callCount != 1 {
		t.Fatalf("ordinary input failed: calls=%d err=%v", provider.callCount, err)
	}
}

func TestProviderErrorRedactsAndPreservesIdentity(t *testing.T) {
	secret := "provider-error-secret-8524"
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"provider_error_test": {Value: secret, Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	cause := errors.New("provider rejected " + secret)
	err := protectProviderError(cause)
	if strings.Contains(err.Error(), secret) || !errors.Is(err, cause) {
		t.Fatal("provider error leaked a secret or lost its identity")
	}
}

type secretResponseProvider struct{ text string }

func (p secretResponseProvider) Chat(context.Context, *ChatRequest) (*ChatResponse, error) {
	return &ChatResponse{Content: p.text}, nil
}
func (p secretResponseProvider) ChatStream(context.Context, *ChatRequest) (<-chan StreamChunk, error) {
	ch := make(chan StreamChunk, 1)
	ch <- StreamChunk{Content: p.text, Done: true}
	close(ch)
	return ch, nil
}

func TestProtectedModelResponseIsNotAddedToHistory(t *testing.T) {
	secret := "provider-response-private-3487"
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"response_guard_test": {Value: secret, Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	for _, stream := range []bool{false, true} {
		session := NewSession(secretResponseProvider{text: "output " + secret}, "model")
		var err error
		if stream {
			_, err = session.SendStream(context.Background(), "hello", nil)
		} else {
			_, err = session.Send(context.Background(), "hello")
		}
		if !errors.Is(err, ErrProtectedModelResponse) || len(session.SnapshotMessages()) != 0 {
			t.Fatal("protected model response was accepted or added to history")
		}
	}
}
