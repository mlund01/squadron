package mcphost

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestDynamicHostAuthenticationFailsClosedAndRotates(t *testing.T) {
	secret := ""
	var resolveErr error
	handler := dynamicAuthMiddleware(func() (string, error) { return secret, resolveErr }, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	request := func(token string) int {
		req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response.Code
	}
	if request("") != http.StatusUnauthorized {
		t.Fatal("empty secret allowed an anonymous request")
	}
	secret = "first-host-key"
	if request(secret) != http.StatusNoContent || request("wrong") != http.StatusUnauthorized {
		t.Fatal("initial key not enforced")
	}
	secret = "rotated-host-key"
	if request("first-host-key") != http.StatusUnauthorized || request(secret) != http.StatusNoContent {
		t.Fatal("rotation did not take effect")
	}
	resolveErr = errors.New("unavailable")
	if request(secret) != http.StatusUnauthorized {
		t.Fatal("unavailable secret did not fail closed")
	}
}

func TestRunningHostUsesCurrentCredential(t *testing.T) {
	var mu sync.RWMutex
	secret := "first-runtime-key"
	resolve := func() (string, error) { mu.RLock(); defer mu.RUnlock(); return secret, nil }
	server, err := StartStreamableHTTPWithSecret(NewServer(Deps{Version: "test"}), 0, resolve)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown()
	port := server.listener.Addr().(*net.TCPAddr).Port
	address := fmt.Sprintf("http://127.0.0.1:%d/mcp", port)
	request := func(token string) int {
		req, err := http.NewRequest(http.MethodGet, address, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		return response.StatusCode
	}
	if request("wrong") != http.StatusUnauthorized || request(secret) == http.StatusUnauthorized {
		t.Fatal("initial credential was not enforced")
	}
	mu.Lock()
	secret = "rotated-runtime-key"
	mu.Unlock()
	if request("first-runtime-key") != http.StatusUnauthorized || request("rotated-runtime-key") == http.StatusUnauthorized {
		t.Fatal("running host did not rotate its credential")
	}
	mu.Lock()
	secret = ""
	mu.Unlock()
	if request("rotated-runtime-key") != http.StatusUnauthorized {
		t.Fatal("host accepted a removed credential")
	}
}
