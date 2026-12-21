package wsbridge

import (
	"encoding/base64"
	"encoding/json"
	"github.com/mlund01/squadron-wire/v2/workeridentity"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	commandcenter "squadron/internal/commandcenter"
	"strings"
	"sync/atomic"
	"testing"

	"squadron/config"
	missionruntime "squadron/mission/runtime"
	"squadron/store"
)

func TestCompletedMissionGrantReleaseRetriesAfterCommandCenterOutage(t *testing.T) {
	bundle, err := store.NewSQLiteBundle(filepath.Join(t.TempDir(), "worker.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer bundle.Close()
	create := func(name, status, grant string) {
		t.Helper()
		id, err := bundle.Missions.CreateMission(name, name+"-thread", `{}`, `{}`)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := missionruntime.CreateDurableHarnessWithConnectorGrant(bundle.Runtime, id, id+":commander", []missionruntime.TaskDefinition{{Name: "work"}}, 1, "user:owner", grant); err != nil {
			t.Fatal(err)
		}
		if err := bundle.Missions.UpdateMissionStatus(id, status); err != nil {
			t.Fatal(err)
		}
	}
	create("finished", "completed", "finished-grant")
	create("paused", "stopped", "paused-grant")
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/worker/token" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"test-token","token_type":"DPoP","expires_in":300}`))
			return
		}
		if r.URL.Path != "/internal/worker/mcp/release" || r.Header.Get("Authorization") != "DPoP test-token" || r.Header.Get("DPoP") == "" {
			t.Errorf("unexpected release request %s %q", r.URL.Path, r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var body struct {
			ExecutionGrant string `json:"executionGrant"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ExecutionGrant != "finished-grant" {
			t.Errorf("wrong grant released: %q, %v", body.ExecutionGrant, err)
		}
		if requests.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"released":true}`))
	}))
	defer server.Close()
	key, err := workeridentity.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	private, err := workeridentity.MarshalPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	workerURL := "wss" + strings.TrimPrefix(server.URL, "https") + "/ws"
	identity, err := commandcenter.NewIdentityWithHTTPClient(commandcenter.Profile{URL: workerURL, WorkerID: "worker-1", PrivateKey: base64.RawStdEncoding.EncodeToString(private)}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(&config.Config{}, true, "", "", bundle, "test")
	client.workerIdentity = identity
	client.httpClient = server.Client()
	client.commandCenterURL = workerURL
	client.ReconcileCompletedMissionMCPExecutionGrants()
	client.ReconcileCompletedMissionMCPExecutionGrants()
	client.ReconcileCompletedMissionMCPExecutionGrants()
	if requests.Load() != 2 {
		t.Fatalf("release requests = %d, want one retry for completed run only", requests.Load())
	}
}
