package wsbridge_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mlund01/squadron-wire/v2/protocol"

	"squadron/config"
	"squadron/store"
	"squadron/wsbridge"
)

func newTestBundle(t *testing.T) *store.Bundle {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	bundle, err := store.NewSQLiteBundle(dbPath)
	if err != nil {
		t.Fatalf("create test bundle: %v", err)
	}
	t.Cleanup(func() {
		bundle.Close()
		os.RemoveAll(dir)
	})
	return bundle
}

var upgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

// mockCommander is a minimal WebSocket server that mimics a commander for
// testing. conn is the most recent client connection — it's replaced on every
// (re)connect, so access is guarded by mu.
type mockCommander struct {
	srv     *httptest.Server
	t       *testing.T
	mu      sync.Mutex
	conn    *websocket.Conn
	writeMu sync.Mutex // serializes writes — tests send from multiple goroutines
}

func newMockCommander(t *testing.T) *mockCommander {
	t.Helper()
	mc := &mockCommander{t: t}

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		mc.mu.Lock()
		mc.conn = ws
		mc.mu.Unlock()
	})
	mc.srv = httptest.NewServer(mux)

	t.Cleanup(func() {
		if c := mc.currentConn(); c != nil {
			c.Close()
		}
		mc.srv.Close()
	})

	return mc
}

func (mc *mockCommander) wsURL() string {
	return "ws" + strings.TrimPrefix(mc.srv.URL, "http") + "/ws"
}

func (mc *mockCommander) currentConn() *websocket.Conn {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	return mc.conn
}

func (mc *mockCommander) waitForConnection() {
	for i := 0; i < 50; i++ {
		if mc.currentConn() != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	mc.t.Fatal("timed out waiting for WS connection")
}

// waitForNewConnection blocks until a connection distinct from prev arrives
// (used to observe a reconnect), and returns it.
func (mc *mockCommander) waitForNewConnection(prev *websocket.Conn) *websocket.Conn {
	for i := 0; i < 200; i++ {
		if c := mc.currentConn(); c != nil && c != prev {
			return c
		}
		time.Sleep(10 * time.Millisecond)
	}
	mc.t.Fatal("timed out waiting for a new WS connection")
	return nil
}

func (mc *mockCommander) readEnvelope() *protocol.Envelope {
	mc.t.Helper()
	conn := mc.currentConn()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, msg, err := conn.ReadMessage()
	if err != nil {
		mc.t.Fatalf("read from client: %v", err)
	}
	var env protocol.Envelope
	if err := json.Unmarshal(msg, &env); err != nil {
		mc.t.Fatalf("unmarshal: %v", err)
	}
	return &env
}

func (mc *mockCommander) sendEnvelope(env *protocol.Envelope) {
	mc.t.Helper()
	data, err := json.Marshal(env)
	if err != nil {
		mc.t.Fatalf("marshal: %v", err)
	}
	mc.writeMu.Lock()
	defer mc.writeMu.Unlock()
	if err := mc.currentConn().WriteMessage(websocket.TextMessage, data); err != nil {
		mc.t.Fatalf("write: %v", err)
	}
}

func testConfig(wsURL string) *config.Config {
	return &config.Config{
		CommandCenter: &config.CommandCenterConfig{
			URL:               wsURL,
			InstanceName:      "test-instance",
			ReconnectInterval: 1,
		},
		Models: []config.Model{
			{Name: "my-model", Provider: "openai", APIKey: "k"},
		},
		Agents: []config.Agent{
			{Name: "my-agent", Model: "gpt_4o", Tools: []string{"web_search"}},
		},
		Missions: []config.Mission{
			{Name: "my-mission", Commander: &config.MissionCommander{Model: "gpt_4o"}, Agents: []string{"my-agent"}},
		},
		Variables: []config.Variable{
			{Name: "api_key", Secret: true},
		},
	}
}

func TestClientConnectAndRegister(t *testing.T) {
	mc := newMockCommander(t)
	cfg := testConfig(mc.wsURL())
	stores := newTestBundle(t)

	client := wsbridge.NewClient(cfg, true, "", ".", stores, "1.0.0")

	// Handle registration in background (mock commander side)
	go func() {
		mc.waitForConnection()

		// Read the register request
		env := mc.readEnvelope()
		if env.Type != protocol.TypeRegister {
			t.Errorf("expected register, got %s", env.Type)
			return
		}

		var payload protocol.RegisterPayload
		if err := protocol.DecodePayload(env, &payload); err != nil {
			t.Errorf("decode: %v", err)
			return
		}

		if payload.InstanceName != "test-instance" {
			t.Errorf("expected instance name 'test-instance', got %q", payload.InstanceName)
		}
		if payload.Version != "1.0.0" {
			t.Errorf("expected version '1.0.0', got %q", payload.Version)
		}
		if len(payload.Config.Models) != 1 {
			t.Errorf("expected 1 model, got %d", len(payload.Config.Models))
		}
		if len(payload.Config.Agents) != 1 {
			t.Errorf("expected 1 agent, got %d", len(payload.Config.Agents))
		}
		if len(payload.Config.Variables) != 1 {
			t.Errorf("expected 1 variable, got %d", len(payload.Config.Variables))
		}
		if !payload.Config.Variables[0].Secret {
			t.Error("expected api_key to be marked as secret")
		}

		// Send ack
		ack, _ := protocol.NewResponse(env.RequestID, protocol.TypeRegisterAck, &protocol.RegisterAckPayload{
			InstanceID: "inst-42",
			Accepted:   true,
		})
		mc.sendEnvelope(ack)
	}()

	if err := client.Connect(); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close()

	if client.InstanceID() != "inst-42" {
		t.Errorf("expected instance ID 'inst-42', got %q", client.InstanceID())
	}
	wantURL := strings.TrimSuffix(strings.Replace(mc.wsURL(), "ws://", "http://", 1), "/ws") + "/instances/inst-42/runs/run-1"
	if got := client.RunURL("run-1"); got != wantURL {
		t.Errorf("run URL = %q, want %q", got, wantURL)
	}
}

// TestClientReconnectStopsStaleWritePump exercises the reconnect path that
// previously panicked with "concurrent write to websocket connection": a
// reconnect must tear down the prior connection's pumps before the new ones
// start. Run under -race to also catch the shared-field data race.
func TestClientReconnectStopsStaleWritePump(t *testing.T) {
	mc := newMockCommander(t)
	cfg := testConfig(mc.wsURL())
	stores := newTestBundle(t)
	client := wsbridge.NewClient(cfg, true, "", ".", stores, "1.0.0")
	defer client.Close()

	// Answers one register handshake on the current connection.
	ackRegister := func() {
		env := mc.readEnvelope()
		if env.Type != protocol.TypeRegister {
			t.Errorf("expected register, got %s", env.Type)
			return
		}
		resp, _ := protocol.NewResponse(env.RequestID, protocol.TypeRegisterAck, &protocol.RegisterAckPayload{
			InstanceID: "inst-1",
			Accepted:   true,
		})
		mc.sendEnvelope(resp)
	}

	// First connection.
	go func() {
		mc.waitForConnection()
		ackRegister()
	}()
	if err := client.Connect(); err != nil {
		t.Fatalf("connect 1: %v", err)
	}
	conn1 := mc.currentConn()

	// Reconnect — a second Connect swaps in a new socket. Before the fix the
	// old writePump kept writing to the shared c.ws field (now the new conn),
	// racing the new writePump.
	go func() {
		mc.waitForNewConnection(conn1)
		ackRegister()
	}()
	if err := client.Connect(); err != nil {
		t.Fatalf("connect 2 (reconnect): %v", err)
	}
	conn2 := mc.currentConn()
	if conn2 == conn1 {
		t.Fatal("expected a new connection after reconnect")
	}

	// Give the stale pump a moment to exit on its quit signal, then drive
	// write traffic — it must flow over conn2 with no panic/race.
	time.Sleep(50 * time.Millisecond)
	for i := 0; i < 3; i++ {
		evEnv, _ := protocol.NewEvent(protocol.TypeMissionEvent, &protocol.MissionEventPayload{
			MissionID: "m",
			EventType: protocol.EventMissionStarted,
		})
		if err := client.SendEvent(evEnv); err != nil {
			t.Fatalf("send event after reconnect: %v", err)
		}
		if got := mc.readEnvelope(); got.Type != protocol.TypeMissionEvent {
			t.Errorf("expected mission_event over new connection, got %s", got.Type)
		}
	}

	// The original connection should have been closed by the reconnect.
	conn1.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := conn1.ReadMessage(); err == nil {
		t.Error("expected the old connection to be closed after reconnect")
	}
}

func TestClientHandlesGetConfig(t *testing.T) {
	mc := newMockCommander(t)
	cfg := testConfig(mc.wsURL())
	stores := newTestBundle(t)

	client := wsbridge.NewClient(cfg, true, "", ".", stores, "1.0.0")

	// Handle registration
	go func() {
		mc.waitForConnection()
		env := mc.readEnvelope()
		ack, _ := protocol.NewResponse(env.RequestID, protocol.TypeRegisterAck, &protocol.RegisterAckPayload{
			InstanceID: "inst-1",
			Accepted:   true,
		})
		mc.sendEnvelope(ack)
	}()

	if err := client.Connect(); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close()

	// Commander sends get_config request to the instance
	getConfigReq, _ := protocol.NewRequest(protocol.TypeGetConfig, &protocol.GetConfigPayload{})
	mc.sendEnvelope(getConfigReq)

	// Read the response
	resp := mc.readEnvelope()
	if resp.Type != protocol.TypeGetConfigResult {
		t.Fatalf("expected get_config_result, got %s", resp.Type)
	}
	if resp.RequestID != getConfigReq.RequestID {
		t.Errorf("expected request ID %q, got %q", getConfigReq.RequestID, resp.RequestID)
	}

	var result protocol.GetConfigResultPayload
	if err := protocol.DecodePayload(resp, &result); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if len(result.Config.Models) != 1 {
		t.Errorf("expected 1 model, got %d", len(result.Config.Models))
	}
	if result.Config.Models[0].Name != "my-model" {
		t.Errorf("expected model name 'my-model', got %q", result.Config.Models[0].Name)
	}
	if result.Config.Models[0].Provider != "openai" {
		t.Errorf("expected provider 'openai', got %q", result.Config.Models[0].Provider)
	}
}

func TestClientHandlesHeartbeat(t *testing.T) {
	mc := newMockCommander(t)
	cfg := testConfig(mc.wsURL())
	stores := newTestBundle(t)

	client := wsbridge.NewClient(cfg, true, "", ".", stores, "1.0.0")

	go func() {
		mc.waitForConnection()
		env := mc.readEnvelope()
		ack, _ := protocol.NewResponse(env.RequestID, protocol.TypeRegisterAck, &protocol.RegisterAckPayload{
			InstanceID: "inst-1",
			Accepted:   true,
		})
		mc.sendEnvelope(ack)
	}()

	if err := client.Connect(); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close()

	// Send heartbeat
	heartbeat, _ := protocol.NewRequest(protocol.TypeHeartbeat, &protocol.HeartbeatPayload{})
	mc.sendEnvelope(heartbeat)

	resp := mc.readEnvelope()
	if resp.Type != protocol.TypeHeartbeatAck {
		t.Fatalf("expected heartbeat_ack, got %s", resp.Type)
	}
}

func TestClientHandlesGetMissions(t *testing.T) {
	mc := newMockCommander(t)
	cfg := testConfig(mc.wsURL())
	stores := newTestBundle(t)

	// Create some mission records in the store
	stores.Missions.CreateMission("search-mission", "test-thread", `{"query": "test"}`, `{}`)

	client := wsbridge.NewClient(cfg, true, "", ".", stores, "1.0.0")

	go func() {
		mc.waitForConnection()
		env := mc.readEnvelope()
		ack, _ := protocol.NewResponse(env.RequestID, protocol.TypeRegisterAck, &protocol.RegisterAckPayload{
			InstanceID: "inst-1",
			Accepted:   true,
		})
		mc.sendEnvelope(ack)
	}()

	if err := client.Connect(); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close()

	// Commander requests mission history
	getMissions, _ := protocol.NewRequest(protocol.TypeGetMissions, &protocol.GetMissionsPayload{
		Limit: 10,
	})
	mc.sendEnvelope(getMissions)

	resp := mc.readEnvelope()
	if resp.Type != protocol.TypeGetMissionsResult {
		t.Fatalf("expected get_missions_result, got %s", resp.Type)
	}

	var result protocol.GetMissionsResultPayload
	if err := protocol.DecodePayload(resp, &result); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if result.Total != 1 {
		t.Errorf("expected total 1, got %d", result.Total)
	}
	if len(result.Missions) != 1 {
		t.Fatalf("expected 1 mission, got %d", len(result.Missions))
	}
	if result.Missions[0].Name != "search-mission" {
		t.Errorf("expected name 'search-mission', got %q", result.Missions[0].Name)
	}
}

func TestConfigConversion(t *testing.T) {
	cfg := &config.Config{
		Models: []config.Model{
			{Name: "m1", Provider: "anthropic", APIKey: "k"},
			{Name: "m2", Provider: "openai", APIKey: "k"},
		},
		Agents: []config.Agent{
			{Name: "agent1", Model: "claude_sonnet_4_6", Tools: []string{"tool1", "tool2"}},
		},
		Missions: []config.Mission{
			{
				Name:      "mission1",
				Commander: &config.MissionCommander{Model: "m1"},
				Models:    []string{"claude_sonnet_4_6"},
				Inputs: []config.MissionInput{
					{Name: "query", Type: "string", Description: "Search query"},
				},
				Tasks: []config.Task{
					{Name: "task1", Models: []string{"claude_sonnet_4_6"}, DependsOn: []string{}},
					{Name: "task2", DependsOn: []string{"task1"}},
				},
			},
		},
		Plugins: []config.Plugin{
			{Name: "playwright", Source: "github.com/example/playwright"},
		},
		Variables: []config.Variable{
			{Name: "api_key", Secret: true},
			{Name: "base_url", Secret: false},
		},
	}

	ic := wsbridge.ConfigToInstanceConfig(cfg)

	if len(ic.Models) != 2 {
		t.Fatalf("expected 2 models, got %d", len(ic.Models))
	}
	if ic.Models[0].Provider != "anthropic" {
		t.Errorf("expected provider 'anthropic', got %q", ic.Models[0].Provider)
	}
	if ic.Models[1].Model == "" {
		t.Errorf("expected a model key for openai, got empty string")
	}

	if len(ic.Agents) != 1 {
		t.Fatalf("expected 1 agent, got %d", len(ic.Agents))
	}
	if len(ic.Agents[0].Tools) != 2 {
		t.Errorf("expected 2 tools, got %d", len(ic.Agents[0].Tools))
	}

	if len(ic.Missions) != 1 {
		t.Fatalf("expected 1 mission, got %d", len(ic.Missions))
	}
	if len(ic.Missions[0].Tasks) != 2 {
		t.Errorf("expected 2 tasks, got %d", len(ic.Missions[0].Tasks))
	}
	if ic.Missions[0].Tasks[0].Agent != "" || len(ic.Missions[0].Tasks[0].Models) != 1 {
		t.Errorf("task should expose executor models without a managed agent: %#v", ic.Missions[0].Tasks[0])
	}

	// 3 builtin tool namespaces (http, utils, human) + 1 external plugin
	if len(ic.Plugins) != 4 {
		t.Fatalf("expected 4 plugins, got %d", len(ic.Plugins))
	}

	if len(ic.Variables) != 2 {
		t.Fatalf("expected 2 variables, got %d", len(ic.Variables))
	}
	if !ic.Variables[0].Secret {
		t.Error("expected api_key to be secret")
	}
	if ic.Variables[1].Secret {
		t.Error("expected base_url to not be secret")
	}
}
