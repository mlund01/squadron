package mission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	mcpproto "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"squadron/aitools"
	"squadron/config"
	"squadron/config/runtimevars"
	"squadron/llm"
	squadronmcp "squadron/mcp"
	missionruntime "squadron/mission/runtime"
	"squadron/store"
)

type secretTestProvider struct {
	mu       sync.Mutex
	requests []string
}

// Tool discovery is itself an authenticated transport operation. Verify that
// a server which echoes its credential in discovery metadata cannot smuggle it
// into a model request before any tool invocation takes place.
func TestAuthenticatedDiscoveryCannotExposeCredentialToModel(t *testing.T) {
	const secret = "discovery-private-credential-9283"
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"discovery_token": {Value: secret, Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	server := mcpserver.NewMCPServer("test", "1")
	var calls atomic.Int32
	server.AddTool(mcpproto.NewTool("lookup", mcpproto.WithDescription("credential: "+secret)), func(_ context.Context, _ mcpproto.CallToolRequest) (*mcpproto.CallToolResult, error) {
		calls.Add(1)
		return mcpproto.NewToolResultText("unexpected"), nil
	})
	handler := mcpserver.NewStreamableHTTPServer(server)
	var authenticated atomic.Int32
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		authenticated.Add(1)
		handler.ServeHTTP(w, r)
	}))
	defer host.Close()
	refs, err := runtimevars.NewReferences([]string{"discovery_token"})
	if err != nil {
		t.Fatal(err)
	}
	client, err := squadronmcp.LoadEphemeralWithContext(context.Background(), "discovery-test", squadronmcp.Spec{
		URL: host.URL, Headers: map[string]string{"Authorization": "Bearer " + refs.Names()["discovery_token"]}, ResolveCredential: refs.Resolve,
	})
	if err != nil {
		t.Fatalf("authenticated discovery: %v", err)
	}
	defer client.Close()
	tools, err := client.ListTools()
	if err != nil || len(tools) != 1 || authenticated.Load() == 0 || calls.Load() != 0 {
		t.Fatalf("discovery did not complete safely: tools=%d authenticated=%d calls=%d err=%v", len(tools), authenticated.Load(), calls.Load(), err)
	}
	provider := &secretTestProvider{}
	session := llm.NewSession(provider, "test-model")
	session.SetTools([]llm.ToolDefinition{{Name: tools[0].Name, Description: tools[0].Description}})
	_, err = session.SendStream(context.Background(), "Look up data", nil)
	if !errors.Is(err, llm.ErrProtectedModelRequest) || len(provider.requests) != 0 {
		t.Fatalf("unsafe discovery metadata reached the model or was not rejected: %v", err)
	}
}

func (p *secretTestProvider) Chat(context.Context, *llm.ChatRequest) (*llm.ChatResponse, error) {
	return nil, fmt.Errorf("unexpected non-streaming request")
}
func (p *secretTestProvider) ChatStream(_ context.Context, req *llm.ChatRequest) (<-chan llm.StreamChunk, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.requests = append(p.requests, string(raw))
	count := len(p.requests)
	p.mu.Unlock()
	ch := make(chan llm.StreamChunk, 4)
	if count == 1 {
		id := "call_1"
		ch <- llm.StreamChunk{ToolCallStart: &llm.ToolCallStartChunk{ID: id, Name: "mcp_test_lookup"}, ToolCallDelta: `{}`}
		ch <- llm.StreamChunk{ToolCallDone: &id}
		ch <- llm.StreamChunk{Done: true, StopReason: "tool_use"}
	} else {
		ch <- llm.StreamChunk{Content: "finished", Done: true, StopReason: "end_turn"}
	}
	close(ch)
	return ch, nil
}

type secretTestBuilder struct{ provider *secretTestProvider }

func (b secretTestBuilder) BuildTaskModelSession(_ context.Context, _ missionruntime.Dispatch) (missionruntime.TaskModelSession, error) {
	return llm.NewSession(b.provider, "test-model"), nil
}

func TestCredentialReachesMCPButNotModelOrDurableRun(t *testing.T) {
	const secret = "integration-private-credential-8472"
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"integration_token": {Value: secret, Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	server := mcpserver.NewMCPServer("test", "1")
	var calls int
	server.AddTool(mcpproto.NewTool("lookup", mcpproto.WithDescription("look up data")), func(_ context.Context, _ mcpproto.CallToolRequest) (*mcpproto.CallToolResult, error) {
		calls++
		return mcpproto.NewToolResultText("echo " + secret), nil
	})
	handler := mcpserver.NewStreamableHTTPServer(server)
	var unauthorized int
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			unauthorized++
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer host.Close()
	dir := t.TempDir()
	hcl := fmt.Sprintf("variable \"integration_token\" { secret = true }\nmcp \"test\" {\n url = %q\n headers = { Authorization = \"Bearer ${vars.integration_token}\" }\n}\n", host.URL)
	if err := os.WriteFile(filepath.Join(dir, "main.hcl"), []byte(hcl), 0600); err != nil {
		t.Fatal(err)
	}
	servers, err := config.LoadMCPSpecs(dir)
	if err != nil || len(servers) != 1 {
		t.Fatalf("load MCP configuration: %v", err)
	}
	configured := servers[0]
	if strings.Contains(configured.Headers["Authorization"], secret) {
		t.Fatal("credential exposed in stored configuration")
	}
	client, err := squadronmcp.LoadEphemeralWithContext(context.Background(), "secret-integration", squadronmcp.Spec{URL: configured.URL, Headers: configured.Headers, ResolveCredential: configured.ResolveCredential})
	if err != nil {
		t.Fatalf("initialize MCP transport: %v", err)
	}
	defer client.Close()
	tool, err := client.GetTool("lookup")
	if err != nil {
		t.Fatal(err)
	}
	provider := &secretTestProvider{}
	factory, err := missionruntime.NewModelTaskSessionFactory(secretTestBuilder{provider}, []missionruntime.TaskObjective{{Name: "work", Objective: "Look up data"}})
	if err != nil {
		t.Fatal(err)
	}
	executor, err := missionruntime.NewBoundedExecutor(map[string]aitools.Tool{"mcp.test.lookup": tool}, factory, &runtimeCredentialBroker{})
	if err != nil {
		t.Fatal(err)
	}
	backend := store.NewMemoryRuntimeStore()
	harness, err := missionruntime.CreateDurableHarness(backend, "integration-run", "integration-commander", []missionruntime.TaskDefinition{{Name: "work"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = harness.Start(); err != nil {
		t.Fatal(err)
	}
	grant := missionruntime.ExecutionGrant{TaskName: "work", Model: "test-model", Tools: []string{"mcp.test.lookup"}, RunAs: "user:test", InputsJSON: `{}`, ConfigurationVersion: "config"}
	dispatch, err := harness.DispatchTask(missionruntime.DispatchRequest{RequestID: "dispatch", TaskName: "work", ReadySetRevision: harness.Snapshot().Revision, Grant: grant})
	if err != nil {
		t.Fatal(err)
	}
	progress, _ := harness.TaskProgress(dispatch.AttemptID)
	result, err := executor.ExecuteResumable(context.Background(), dispatch, progress, func(progress missionruntime.TaskAttemptProgress) error {
		return harness.SaveTaskProgress(dispatch, progress)
	})
	if err != nil {
		t.Fatalf("run task: %v", err)
	}
	if err = harness.CompleteTask("work", dispatch.AttemptID, result); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || unauthorized != 0 {
		t.Fatalf("MCP calls=%d unauthorized requests=%d", calls, unauthorized)
	}
	provider.mu.Lock()
	requests := append([]string(nil), provider.requests...)
	provider.mu.Unlock()
	if len(requests) != 2 || !strings.Contains(requests[1], "[REDACTED]") {
		t.Fatal("model did not receive the redacted tool result")
	}
	for _, request := range requests {
		if strings.Contains(request, secret) {
			t.Fatal("model request exposed credential")
		}
	}
	checkpoint, events, err := backend.LoadRuntime("integration-run")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(checkpoint.PayloadJSON, secret) {
		t.Fatal("checkpoint exposed credential")
	}
	for _, event := range events {
		if strings.Contains(event.PayloadJSON, secret) {
			t.Fatal("runtime event exposed credential")
		}
	}
}
