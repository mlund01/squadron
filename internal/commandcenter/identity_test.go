package commandcenter

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mlund01/squadron-wire/v2/workeridentity"
)

func localTLSTestServer(t *testing.T, handler http.Handler) (*httptest.Server, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "local worker test"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	server.StartTLS()
	return server, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestExplicitLocalHTTPEnrollmentAndReconnect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/internal/worker/enroll":
			var body struct {
				Secret string `json:"enrollmentSecret"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Secret != "worker-code" {
				t.Error("wrong pairing code")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"workerId": "worker-1", "selectedProtocolVersion": 1})
		case "/internal/worker/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "test-access-token", "token_type": "DPoP", "expires_in": 300})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	workerURL := "ws://" + strings.TrimPrefix(server.URL, "http://") + "/ws"
	home := t.TempDir()
	profile, err := EnrollLocal(context.Background(), home, workerURL, "worker-code")
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(home, profile); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(home)
	if err != nil || !loaded.InsecureLocal {
		t.Fatalf("saved local profile: %#v, %v", loaded, err)
	}
	identity, err := NewIdentity(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identity.Headers(context.Background(), http.MethodGet, server.URL+"/ws"); err != nil {
		t.Fatalf("local reconnect: %v", err)
	}
}

func TestPinnedLocalCertificateEnrollmentAndReconnect(t *testing.T) {
	t.Setenv("SQUADRON_COMMAND_CENTER_CA_FILE", "")
	server, certificatePEM := localTLSTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/internal/worker/enroll":
			_ = json.NewEncoder(w).Encode(map[string]any{"workerId": "worker-1", "selectedProtocolVersion": 1})
		case "/internal/worker/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "test-access-token", "token_type": "DPoP", "expires_in": 300})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	workerURL := "wss://" + strings.TrimPrefix(server.URL, "https://") + "/ws"
	home := t.TempDir()
	profile, err := EnrollWithPinnedCertificate(context.Background(), home, workerURL, "one-time-secret", certificatePEM)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(home, profile); err != nil {
		t.Fatal(err)
	}
	profile, err = Load(home)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := NewIdentity(profile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identity.Headers(context.Background(), http.MethodGet, server.URL+"/ws"); err != nil {
		t.Fatalf("saved certificate did not verify after restart: %v", err)
	}
	other, otherCertificatePEM := localTLSTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("untrusted server received request") }))
	defer other.Close()
	if _, err := EnrollWithPinnedCertificate(context.Background(), t.TempDir(), "wss://"+strings.TrimPrefix(other.URL, "https://")+"/ws", "one-time-secret", certificatePEM); err == nil {
		t.Fatal("a different local server certificate was accepted")
	}
	if _, err := EnrollWithPinnedCertificate(context.Background(), t.TempDir(), "wss://remote.example/ws", "one-time-secret", otherCertificatePEM); err == nil {
		t.Fatal("pinned certificate was accepted for a remote server")
	}
}

func TestEnrollmentRetryKeepsWorkerKeyAndRequestID(t *testing.T) {
	requests := 0
	firstID := ""
	firstKey := ""
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			RequestID                 string          `json:"requestId"`
			PublicJWK                 json.RawMessage `json:"publicJwk"`
			SupportedProtocolVersions []int           `json:"supportedProtocolVersions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		if len(input.SupportedProtocolVersions) != 1 || input.SupportedProtocolVersions[0] != 1 {
			t.Error("missing protocol version")
		}
		requests++
		if requests == 1 {
			firstID, firstKey = input.RequestID, string(input.PublicJWK)
			http.Error(w, "lost response", 503)
			return
		}
		if input.RequestID != firstID || string(input.PublicJWK) != firstKey {
			t.Error("retry changed worker identity")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"workerId": "worker-1", "selectedProtocolVersion": 1})
	}))
	defer server.Close()
	home := t.TempDir()
	workerURL := "wss://" + strings.TrimPrefix(server.URL, "https://") + "/ws"
	if _, err := EnrollWithHTTPClient(context.Background(), home, workerURL, "one-time-secret", server.Client()); err == nil {
		t.Fatal("first attempt unexpectedly succeeded")
	}
	if _, err := os.Stat(home + "/command-center-enrollment.json"); err != nil {
		t.Fatal("pending key not saved")
	}
	profile, err := EnrollWithHTTPClient(context.Background(), home, workerURL, "one-time-secret", server.Client())
	if err != nil || profile.WorkerID != "worker-1" || requests != 2 {
		t.Fatalf("retry: profile=%#v requests=%d error=%v", profile, requests, err)
	}
	if err := Save(home, profile); err != nil {
		t.Fatal(err)
	}
	if err := ClearPendingEnrollment(home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home + "/command-center-enrollment.json"); !os.IsNotExist(err) {
		t.Fatalf("pending key retained: %v", err)
	}
}

func TestEnrollmentRejectsUntrustedCertificate(t *testing.T) {
	t.Setenv("SQUADRON_COMMAND_CENTER_CA_FILE", "")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Fatal("untrusted server received enrollment request") }))
	defer server.Close()
	workerURL := "wss://" + strings.TrimPrefix(server.URL, "https://") + "/ws"
	if _, err := Enroll(context.Background(), t.TempDir(), workerURL, "test-invitation"); err == nil {
		t.Fatal("untrusted certificate accepted")
	}
}

func TestEnrollmentTrustsConfiguredCA(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/internal/worker/enroll":
			_ = json.NewEncoder(w).Encode(map[string]any{"workerId": "worker-1", "workspaceId": "workspace-1", "selectedProtocolVersion": 1})
		case "/internal/worker/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "test-access-token", "token_type": "DPoP", "expires_in": 300})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	caPath := t.TempDir() + "/ca.pem"
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SQUADRON_COMMAND_CENTER_CA_FILE", caPath)
	workerURL := "wss://" + strings.TrimPrefix(server.URL, "https://") + "/ws"
	home := t.TempDir()
	profile, err := Enroll(context.Background(), home, workerURL, "test-invitation")
	if err != nil || profile.WorkerID != "worker-1" {
		t.Fatalf("trusted CA enrollment: %#v %v", profile, err)
	}
	if profile.CAFile != caPath {
		t.Fatalf("CA file was not retained in worker profile: %q", profile.CAFile)
	}
	if err := Save(home, profile); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SQUADRON_COMMAND_CENTER_CA_FILE", "")
	profile, err = Load(home)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := NewIdentity(profile)
	if err != nil {
		t.Fatalf("saved worker profile cannot load CA file: %v", err)
	}
	if _, err := identity.Headers(context.Background(), http.MethodGet, server.URL+"/ws"); err != nil {
		t.Fatalf("saved worker profile cannot reach token endpoint: %v", err)
	}
}

func TestIdentityUsesClientAssertionAndFreshDPoPProof(t *testing.T) {
	key, err := workeridentity.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	public, err := workeridentity.PublicJWK(key)
	if err != nil {
		t.Fatal(err)
	}
	thumbprint, err := workeridentity.Thumbprint(public)
	if err != nil {
		t.Fatal(err)
	}
	private, err := workeridentity.MarshalPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/worker/token" || r.Method != http.MethodPost {
			t.Errorf("unexpected token request %s %s", r.Method, r.URL.Path)
			http.Error(w, "not found", 404)
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
			return
		}
		if r.PostForm.Get("grant_type") != "client_credentials" {
			t.Error("missing client credentials grant")
		}
		assertionID, err := workeridentity.VerifyClientAssertion(r.PostForm.Get("client_assertion"), "worker-1", server.URL+r.URL.Path, &key.PublicKey, time.Now())
		if err != nil || assertionID == "" {
			t.Errorf("invalid client assertion: %v", err)
		}
		if _, err := workeridentity.VerifyDPoPProof(r.Header.Get("DPoP"), http.MethodPost, server.URL+r.URL.Path, "", thumbprint, time.Now()); err != nil {
			t.Errorf("invalid token proof: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "test-access-token", "token_type": "DPoP", "expires_in": 300})
	}))
	defer server.Close()
	profile := Profile{URL: "wss://" + strings.TrimPrefix(server.URL, "https://") + "/ws", WorkerID: "worker-1", PrivateKey: base64.RawStdEncoding.EncodeToString(private)}
	identity, err := NewIdentityWithHTTPClient(profile, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	requestURL := server.URL + "/ws"
	first, err := identity.Headers(context.Background(), http.MethodGet, requestURL)
	if err != nil {
		t.Fatal(err)
	}
	second, err := identity.Headers(context.Background(), http.MethodGet, requestURL)
	if err != nil {
		t.Fatal(err)
	}
	if first.Get("Authorization") != "DPoP test-access-token" || first.Get("DPoP") == second.Get("DPoP") {
		t.Fatal("missing token or reused request proof")
	}
	if _, err := workeridentity.VerifyDPoPProof(first.Get("DPoP"), http.MethodGet, requestURL, "test-access-token", thumbprint, time.Now()); err != nil {
		t.Fatal(err)
	}
}
