package mcphost

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"squadron/config"
	"squadron/store"
)

// Deps holds all dependencies needed by the MCP server. Every getter is a
// function so the host can be wired up before the rest of the squadron
// runtime exists — the cmd/serve.go startup uses this to spin up the
// listening socket first, allowing consumer-side `mcp` blocks declared in
// the same config to dial localhost without deadlocking on themselves.
type Deps struct {
	// RunURL resolves the link returned with a newly started run.
	RunURL func(string) string
	// Config returns the current config snapshot (may be hot-reloaded).
	Config func() *config.Config
	// Stores returns the active store bundle. May return nil before the full
	// startup completes; tool handlers must check.
	Stores func() *store.Bundle
	// Version is the squadron CLI version string.
	Version string
	// ConfigPath is the path to the config directory.
	ConfigPath string
	// RunMission starts a run in the supplied mission thread, or a new one
	// when empty. Returns the run ID and mission thread ID. Nil before startup.
	RunMission func(name string, inputs map[string]string, threadID string) (string, string, error)
	// ReloadConfig re-reads and validates config from disk, swapping it in if
	// valid. May be nil before the full startup completes.
	ReloadConfig func() error
}

// Server wraps the MCP server and its Streamable HTTP transport.
type Server struct {
	streamable *server.StreamableHTTPServer
	httpSrv    *http.Server
	listener   net.Listener
}

// NewServer creates a configured MCP server with all squadron tools registered.
func NewServer(deps Deps) *server.MCPServer {
	srv := server.NewMCPServer(
		"squadron",
		deps.Version,
		server.WithToolCapabilities(true),
	)

	h := &handlers{deps: deps}
	registerTools(srv, h)

	return srv
}

// StartStreamableHTTP starts an MCP server over the modern Streamable HTTP
// transport on the given port. Both GET and POST are served at `/mcp`.
//
// If secret is non-empty, requests must provide it as a Bearer token header
// or as a `?token=` query parameter. Returns a Server handle (for shutdown)
// and any startup error.
func StartStreamableHTTP(srv *server.MCPServer, port int, secret string) (*Server, error) {
	if secret == "" {
		return startStreamableHTTP(srv, port, nil)
	}
	return startStreamableHTTP(srv, port, func() (string, error) { return secret, nil })
}

// StartStreamableHTTPWithSecret resolves the current secret on every request.
// An unavailable or empty secret always denies the request.
func StartStreamableHTTPWithSecret(srv *server.MCPServer, port int, resolve func() (string, error)) (*Server, error) {
	if resolve == nil {
		return nil, fmt.Errorf("mcp host secret resolver is required")
	}
	return startStreamableHTTP(srv, port, resolve)
}

func startStreamableHTTP(srv *server.MCPServer, port int, resolve func() (string, error)) (*Server, error) {
	addr := fmt.Sprintf(":%d", port)
	streamable := server.NewStreamableHTTPServer(srv)
	mux := http.NewServeMux()
	var handler http.Handler = streamable
	if resolve != nil {
		handler = dynamicAuthMiddleware(resolve, handler)
	}
	mux.Handle("/mcp", handler)
	httpSrv := &http.Server{Addr: addr, Handler: mux}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("mcp host failed to start on %s: %w", addr, err)
	}
	go func() { _ = httpSrv.Serve(listener) }()
	return &Server{streamable: streamable, httpSrv: httpSrv, listener: listener}, nil
}

// Shutdown gracefully shuts down the MCP host.
func (s *Server) Shutdown() error {
	if s == nil {
		return nil
	}
	ctx := context.Background()
	if s.httpSrv != nil {
		s.httpSrv.Shutdown(ctx)
	}
	return nil
}

// authMiddleware wraps an HTTP handler with Bearer token / query param authentication.
func authMiddleware(secret string, next http.Handler) http.Handler {
	return dynamicAuthMiddleware(func() (string, error) { return secret, nil }, next)
}

func dynamicAuthMiddleware(resolve func() (string, error), next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secret, err := resolve()
		if err != nil || secret == "" {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		token := ""
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			token = strings.TrimPrefix(auth, "Bearer ")
		}
		if token == "" {
			token = r.URL.Query().Get("token")
		}
		if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(secret)) != 1 {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// toolResult is a convenience for creating JSON tool results.
func toolResult(data any) (*mcp.CallToolResult, error) {
	return mcp.NewToolResultJSON(data)
}
