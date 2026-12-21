package mcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"squadron/config/runtimevars"
	"strings"
	"testing"
)

func TestTransportResolvesOnlyConfiguredCredentials(t *testing.T) {
	received := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case received <- r.Header.Get("Authorization"):
		default:
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	calls := 0
	spec := Spec{URL: server.URL, Headers: map[string]string{"Authorization": "opaque-reference"}, ResolveCredential: func(value string) (string, error) {
		calls++
		if value != "opaque-reference" {
			t.Fatalf("unexpected credential input: %s", value)
		}
		return "Bearer private-token", nil
	}}
	_, _, _ = bringUpTransport(context.Background(), "test", spec)
	select {
	case got := <-received:
		if got != "Bearer private-token" {
			t.Fatalf("wrong header: %q", got)
		}
	default:
		t.Fatal("transport did not make a request")
	}
	if calls != 1 || spec.Headers["Authorization"] != "opaque-reference" {
		t.Fatal("configured reference was changed or not resolved exactly once")
	}
}

func TestProtectedErrorRedactsAndPreservesCause(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"error_test": {Value: "mcp-error-private", Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	cause := errors.New("server returned mcp-error-private")
	err := protectedError{cause: cause}
	if strings.Contains(err.Error(), "mcp-error-private") || !errors.Is(err, cause) {
		t.Fatal("error did not retain cause safely")
	}
}
