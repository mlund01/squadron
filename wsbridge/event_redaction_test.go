package wsbridge

import (
	"encoding/json"
	"github.com/mlund01/squadron-wire/v2/protocol"
	"squadron/config/runtimevars"
	"strings"
	"testing"
	"time"
)

func TestEventRedactsProtectedTextButPreservesEnvelopeIDs(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"ws_test": {Value: "event-secret-value", Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	payload, _ := json.Marshal(map[string]any{"missionId": "event-secret-value-run", "eventType": "test", "data": map[string]any{"text": "the event-secret-value"}})
	client := &Client{send: make(chan []byte, 1)}
	original := &protocol.Envelope{Type: protocol.TypeMissionEvent, RequestID: "event-secret-value-id", Timestamp: time.Now(), Payload: payload}
	if err := client.sendEnvelope(original); err != nil {
		t.Fatal(err)
	}
	var sent protocol.Envelope
	if err := json.Unmarshal(<-client.send, &sent); err != nil {
		t.Fatal(err)
	}
	if sent.RequestID != original.RequestID {
		t.Fatal("request ID changed")
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(sent.Payload, &body); err != nil {
		t.Fatal(err)
	}
	if string(body["missionId"]) != `"event-secret-value-run"` {
		t.Fatal("mission identity changed")
	}
	if strings.Contains(string(body["data"]), "event-secret-value") {
		t.Fatal("event exposed secret")
	}
	if !strings.Contains(string(original.Payload), "event-secret-value") {
		t.Fatal("input envelope mutated")
	}
}
