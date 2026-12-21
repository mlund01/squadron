package store

import (
	"path/filepath"
	"squadron/config/runtimevars"
	"strings"
	"testing"
	"time"
)

func TestSessionStoreRedactsTextAndToolArguments(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"store_test": {Value: `store-secret-"quoted"`, Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	bundle, err := NewSQLiteBundle(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer bundle.Close()
	session, err := bundle.Sessions.CreateChatSession("example", "model")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	secret := `store-secret-"quoted"`
	input := `{"credential":"store-secret-\"quoted\""}`
	parts := []MessagePart{{Type: "text", Text: "echo " + secret}, {Type: "tool_use", ToolUseID: "id-1", ToolName: "lookup", ToolInputJSON: input}}
	if err := bundle.Sessions.AppendStructuredMessage(session, "assistant", "echo "+secret, parts, now, now); err != nil {
		t.Fatal(err)
	}
	messages, err := bundle.Sessions.GetStructuredMessages(session)
	if err != nil || len(messages) != 1 {
		t.Fatalf("message read failed: %v", err)
	}
	if strings.Contains(messages[0].Content, secret) || strings.Contains(messages[0].Parts[0].Text, secret) || strings.Contains(messages[0].Parts[1].ToolInputJSON, "store-secret") {
		t.Fatal("session persisted protected value")
	}
	if messages[0].Parts[1].ToolUseID != "id-1" || parts[0].Text != "echo "+secret {
		t.Fatal("protocol ID or source was changed")
	}
}

func TestSessionStoreRejectsProtectedJSONKey(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"key_store_test": {Value: "private-persisted-key", Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	bundle, err := NewSQLiteBundle(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer bundle.Close()
	session, err := bundle.Sessions.CreateChatSession("example", "model")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	err = bundle.Sessions.AppendStructuredMessage(session, "assistant", "safe", []MessagePart{{Type: "tool_use", ToolUseID: "call", ToolName: "tool", ToolInputJSON: `{"private-persisted-\u006bey":"value"}`}}, now, now)
	if err == nil {
		t.Fatal("protected JSON key was persisted")
	}
	messages, err := bundle.Sessions.GetStructuredMessages(session)
	if err != nil || len(messages) != 0 {
		t.Fatal("rejected message changed session history")
	}
}
