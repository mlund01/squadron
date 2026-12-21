package wsbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mlund01/squadron-wire/v2/protocol"
	commandcenter "squadron/internal/commandcenter"

	"squadron/agent"
	"squadron/aitools"
	"squadron/config"
	"squadron/config/runtimevars"
	"squadron/humaninput"
	"squadron/notification"
	"squadron/store"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 60 * time.Second
	pingPeriod     = (pongWait * 9) / 10
	requestTimeout = 30 * time.Second
)

// runningMission tracks a running mission's stop handles.
type runningMission struct {
	cancel context.CancelFunc // hard cancel (context)
	drain  func()             // graceful drain signal
}

// Client manages the WebSocket connection from a squadron instance to commander.
type Client struct {
	cfg                     *config.Config // may be partial until full load succeeds
	cfgReady                bool           // true when config is fully loaded and validated
	cfgError                string         // non-empty when config failed to load
	cfgMu                   sync.RWMutex
	configPath              string
	stores                  *store.Bundle
	version                 string
	workerIdentity          *commandcenter.Identity
	workerCAFile            string
	workerServerCertificate string
	workerInsecureLocal     bool
	httpClient              *http.Client
	// Successfully acknowledged releases need no retry during this process.
	releasedMCPGrants sync.Map

	// connMu guards the per-connection handles (ws/done/connQuit) so a
	// reconnect can atomically tear down the previous connection's pumps
	// before swapping in the new socket. Each pump captures its own conn,
	// so a stale pump never touches the replacement socket — which is what
	// gorilla/websocket's single-reader / single-writer rule requires.
	connMu   sync.Mutex
	ws       *websocket.Conn
	connQuit chan struct{} // closed to stop the current connection's pumps

	send      chan []byte
	connected bool // true after successful Connect + register

	mu               sync.Mutex
	pending          map[string]chan *protocol.Envelope // requestID → response channel
	commandCenterURL string
	instanceID       string // assigned by commander on register

	// Incoming request handlers
	handlers map[protocol.MessageType]RequestHandler

	// Active chat sessions
	chatMu         sync.Mutex
	chatSessions   map[string]*chatSession // sessionID → session
	conversationMu sync.Mutex
	conversations  map[string]*agentConversation

	// Running missions (for stop/cancel)
	missionMu       sync.Mutex
	runningMissions map[string]*runningMission // missionID → mission handle
	resumingWaits   map[string]bool            // missionID → auto-resume in progress

	// Event subscriptions — controls what gets sent to commander
	subscriptions *SubscriptionManager

	// Concurrency tracker for mission max_parallel enforcement
	concurrency ConcurrencyTracker

	// Per-tool-call listener registry — AskHuman registers a channel
	// before sending; resolutions route back through it.
	humanInputs *humanInputListeners

	// In-process notifier for human-input events; nil = no-op.
	humanInputNotifier *humaninput.Notifier

	// Dispatcher for mission-lifecycle notifications; nil = no-op.
	notifier *notification.Dispatcher

	// Gateway bridge powering builtins.gateway.post on mission agents; nil
	// when no gateway is configured.
	gatewayBridge aitools.GatewayBridge

	// Lifecycle
	done chan struct{}
	ctx  context.Context
	stop context.CancelFunc

	// Callback fired when config loads successfully for the first time (or reloads)
	OnConfigLoaded func(cfg *config.Config)
	// OnConfigPrepared initializes dependencies before publishing a new config.
	OnConfigPrepared func(cfg *config.Config) error
	// OnVariablesSynced can initialize local dependencies before config reload.
	OnVariablesSynced func() error
}

func (c *Client) ConfigureWorkerIdentity(profile commandcenter.Profile) error {
	identity, err := commandcenter.NewIdentity(profile)
	if err != nil {
		return err
	}
	tlsConfig, err := commandcenter.TLSClientConfig(profile.CAFile, profile.ServerCertificate)
	if err != nil {
		return err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsConfig
	c.workerIdentity = identity
	c.workerCAFile = profile.CAFile
	c.workerServerCertificate = profile.ServerCertificate
	c.workerInsecureLocal = profile.InsecureLocal
	c.httpClient = &http.Client{Timeout: 2 * time.Minute, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return nil
}

// chatSession holds an active chat agent.
type chatSession struct {
	agent *agent.Agent
}

// ConcurrencyTracker manages mission concurrency limits (max_parallel).
type ConcurrencyTracker interface {
	NotifyMissionStarted(missionName string) bool
	NotifyMissionDone(missionName string)
}

// noopConcurrency is the default tracker when none is configured — always allows.
type noopConcurrency struct{}

func (noopConcurrency) NotifyMissionStarted(string) bool { return true }
func (noopConcurrency) NotifyMissionDone(string)         {}

// RequestHandler processes an incoming request from commander and returns a response payload.
type RequestHandler func(env *protocol.Envelope) (*protocol.Envelope, error)

// NewClient creates a wsbridge client. cfgReady=false means partial
// config (vars/plugins only) and cfgError carries the load failure.
// Wire human-input notifier after construction via SetHumanInputNotifier.
func NewClient(cfg *config.Config, cfgReady bool, cfgError string, configPath string, stores *store.Bundle, version string) *Client {
	ctx, stop := context.WithCancel(context.Background())
	c := &Client{
		cfg:             cfg,
		cfgReady:        cfgReady,
		cfgError:        cfgError,
		configPath:      configPath,
		stores:          stores,
		version:         version,
		httpClient:      &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		send:            make(chan []byte, 256),
		pending:         make(map[string]chan *protocol.Envelope),
		handlers:        make(map[protocol.MessageType]RequestHandler),
		chatSessions:    make(map[string]*chatSession),
		conversations:   make(map[string]*agentConversation),
		runningMissions: make(map[string]*runningMission),
		resumingWaits:   make(map[string]bool),
		subscriptions:   NewSubscriptionManager(),
		concurrency:     noopConcurrency{},
		humanInputs:     newHumanInputListeners(),
		done:            make(chan struct{}),
		ctx:             ctx,
		stop:            stop,
	}
	c.registerHandlers()
	return c
}

// SetHumanInputNotifier wires the in-process pub/sub. Calling it also
// subscribes the client and translates every resolved event into a
// wire event — so resolutions from gateways (which never touch the
// wire protocol) still push the commander UI. Pass nil to disable.
func (c *Client) SetHumanInputNotifier(n *humaninput.Notifier) {
	c.humanInputNotifier = n
	if n == nil {
		return
	}
	events, cancel := n.Subscribe()
	go func() {
		defer cancel()
		for {
			select {
			case <-c.ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				if ev.Kind == humaninput.EventKindResolved {
					c.emitHumanInputResolved(ev.Record)
					go c.resumeReadyHumanInputMission(ev.Record.MissionID)
				} else if ev.Kind == humaninput.EventKindCanceled {
					c.emitHumanInputCanceled(ev.Record)
				}
			}
		}
	}()
}

// HumanInputListener exposes the listener registry as a
// humaninput.Listener so gateways can wake blocking AskHuman calls.
func (c *Client) HumanInputListener() humaninput.Listener {
	return c.humanInputs
}

// ConnectTo dials a specific command center URL, registers, and starts read/write pumps.
// It is retained for callers that supply a URL outside the worker profile.
func (c *Client) ConnectTo(commanderURL string) error {
	return c.connectToURL(commanderURL)
}

// Connect dials the command center WebSocket endpoint from config, registers, and starts read/write pumps.
func (c *Client) Connect() error {
	cfg := c.getConfig()
	if cfg == nil || cfg.CommandCenter == nil {
		return fmt.Errorf("config not loaded")
	}
	return c.connectToURL(cfg.CommandCenter.URL)
}

func (c *Client) connectToURL(url string) error {
	headers := make(http.Header)
	if c.workerIdentity != nil {
		base, err := commandcenter.HTTPBase(url, c.workerInsecureLocal)
		if err != nil {
			return err
		}
		headers, err = c.workerIdentity.Headers(c.ctx, http.MethodGet, base+"/ws")
		if err != nil {
			return fmt.Errorf("authorize Command Center connection: %w", err)
		}
	}
	tlsConfig, err := commandcenter.TLSClientConfig(c.workerCAFile, c.workerServerCertificate)
	if err != nil {
		return fmt.Errorf("Command Center TLS: %w", err)
	}
	dialer := *websocket.DefaultDialer
	dialer.TLSClientConfig = tlsConfig
	ws, _, err := dialer.Dial(url, headers)
	if err != nil {
		return fmt.Errorf("dial command center: %w", err)
	}

	// Tear down any previous connection's pumps before swapping in the new
	// socket: signal them to stop and close the old conn so a lingering
	// readPump/writePump can't keep operating on a shared field that now
	// points at the new socket (which caused "concurrent write to websocket
	// connection" panics on reconnect).
	c.connMu.Lock()
	if c.connQuit != nil {
		close(c.connQuit)
	}
	if c.ws != nil {
		c.ws.Close()
	}
	quit := make(chan struct{})
	done := make(chan struct{})
	c.ws = ws
	c.connQuit = quit
	c.done = done
	c.connected = true
	c.connMu.Unlock()

	// Each pump captures its own conn + quit so it only ever touches the
	// connection it was started for. Start pumps first — register() needs
	// them to send/receive messages.
	go c.readPump(ws, done)
	go c.writePump(ws, quit)

	// Register with commander. If registration fails, tear down just the
	// socket — do NOT call Close(), which would cancel c.ctx and prevent
	// any future reconnect attempts on this client.
	if err := c.register(url); err != nil {
		c.connMu.Lock()
		if c.ws == ws {
			c.connected = false
		}
		c.connMu.Unlock()
		ws.Close()
		return fmt.Errorf("register: %w", err)
	}
	// A completed run may have been persisted while Command Center was
	// unavailable, leaving its connector grant bound. Retry that release on
	// every connection, including reconnects after an outage.
	go c.ReconcileCompletedMissionMCPExecutionGrants()

	return nil
}

// IsConnected returns whether the client has an active commander connection.
func (c *Client) IsConnected() bool {
	c.connMu.Lock()
	defer c.connMu.Unlock()
	return c.connected
}

// Done returns a channel that is closed when the client is shut down via Close().
// Useful for retry loops that should abort on shutdown.
func (c *Client) Done() <-chan struct{} {
	return c.ctx.Done()
}

// HasConfig returns whether the client has a fully loaded and validated config.
func (c *Client) HasConfig() bool {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	return c.cfgReady
}

// Run blocks until the connection is closed or the context is cancelled.
func (c *Client) Run() error {
	c.connMu.Lock()
	connected, done := c.connected, c.done
	c.connMu.Unlock()
	if !connected {
		// Not connected yet — just block until context is cancelled
		<-c.ctx.Done()
		return nil
	}
	select {
	case <-done:
		c.connMu.Lock()
		if c.done == done {
			c.connected = false
		}
		c.connMu.Unlock()
		return fmt.Errorf("connection closed")
	case <-c.ctx.Done():
		return nil
	}
}

// SetConcurrencyTracker sets the concurrency tracker used to enforce max_parallel.
func (c *Client) SetConcurrencyTracker(ct ConcurrencyTracker) {
	c.concurrency = ct
}

// Close shuts down the client.
func (c *Client) Close() {
	c.stop()
	c.closeConversations()
	c.connMu.Lock()
	c.connected = false
	if c.connQuit != nil {
		close(c.connQuit)
		c.connQuit = nil
	}
	if c.ws != nil {
		c.ws.Close()
	}
	c.connMu.Unlock()
}

// InstanceID returns the ID assigned by commander.
func (c *Client) InstanceID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.instanceID
}

// getConfig returns the current config, safe for concurrent access.
func (c *Client) getConfig() *config.Config {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	return c.cfg
}

// GetConfig returns the current config (exported for use by serve command).
func (c *Client) GetConfig() *config.Config {
	return c.getConfig()
}

// SetConfig replaces the current config without reloading from disk.
func (c *Client) SetConfig(cfg *config.Config) {
	c.cfgMu.Lock()
	c.cfg = cfg
	c.cfgMu.Unlock()
}

// NotifyConfigReloaded pushes the result of a squadron-initiated reload to
// the command center as an unsolicited TypeReloadConfigResult event so the CC
// view stays in sync without polling. No-op if not connected. Skip this from
// CC-initiated reloads — they already receive the result as a response.
func (c *Client) NotifyConfigReloaded(reloadErr error) {
	if !c.IsConnected() {
		return
	}
	payload := &protocol.ReloadConfigResultPayload{}
	if reloadErr != nil {
		payload.Success = false
		payload.Error = reloadErr.Error()
	} else {
		payload.Success = true
		payload.Config = ConfigToInstanceConfig(c.getConfig())
	}
	env, err := protocol.NewEvent(protocol.TypeReloadConfigResult, payload)
	if err != nil {
		log.Printf("build reload notification: %v", err)
		return
	}
	if err := c.SendEvent(env); err != nil {
		log.Printf("notify command center of config reload: %v", err)
	}
}

// ReloadConfig re-reads the config from disk, validates it, and swaps it in.
// On failure the old config stays active. The caller (commander) updates its
// registry from the returned config — no re-register needed.
func (c *Client) ReloadConfig() error {
	newCfg, err := config.LoadAndValidate(c.configPath)
	if err != nil {
		return fmt.Errorf("config validation failed: %w", err)
	}
	if c.OnConfigPrepared != nil {
		if err := c.OnConfigPrepared(newCfg); err != nil {
			return fmt.Errorf("prepare configuration: %w", err)
		}
	}

	c.cfgMu.Lock()
	oldCfg := c.cfg
	wasReady := c.cfgReady
	if oldCfg != nil && oldCfg.CommandCenter != nil {
		// Command Center credentials are owned by the local worker profile,
		// not the project HCL that was just reloaded.
		newCfg.CommandCenter = oldCfg.CommandCenter
	}
	c.cfg = newCfg
	c.cfgReady = true
	c.cfgError = ""
	c.cfgMu.Unlock()

	// Close plugin clients that were removed in the new config
	if wasReady && oldCfg != nil {
		closeRemovedPlugins(oldCfg, newCfg)
	}

	log.Println("Config reloaded successfully")

	if c.OnConfigLoaded != nil {
		c.OnConfigLoaded(newCfg)
	}

	return nil
}

// closeRemovedPlugins shuts down plugin clients that exist in old but not in new config.
func closeRemovedPlugins(oldCfg, newCfg *config.Config) {
	newPlugins := make(map[string]bool, len(newCfg.Plugins))
	for _, p := range newCfg.Plugins {
		newPlugins[p.Name] = true
	}
	for name, client := range oldCfg.LoadedPlugins {
		if !newPlugins[name] {
			client.Close()
		}
	}
}

func (c *Client) register(commandCenterURL string) error {
	cfg := c.getConfig()
	instanceConfig := ConfigToInstanceConfig(cfg) // handles nil cfg

	instanceName := ""
	if cfg != nil && cfg.CommandCenter != nil {
		instanceName = cfg.CommandCenter.InstanceName
	}
	if instanceName == "" {
		instanceName, _ = os.Hostname()
	}

	c.cfgMu.RLock()
	cfgError := c.cfgError
	c.cfgMu.RUnlock()

	req, err := protocol.NewRequest(protocol.TypeRegister, &protocol.RegisterPayload{
		SupportedProtocolVersions: []int{1},
		Capabilities:              []string{"worker-dpop", "mcp-broker", "sensitive-variables-v1"},
		InstanceName:              instanceName,
		Version:                   c.version,
		ConfigReady:               c.HasConfig(),
		ConfigError:               cfgError,
		Config:                    instanceConfig,
	})
	if err != nil {
		return err
	}

	resp, err := c.sendRequest(req)
	if err != nil {
		return err
	}

	var ack protocol.RegisterAckPayload
	if err := protocol.DecodePayload(resp, &ack); err != nil {
		return fmt.Errorf("decode register ack: %w", err)
	}

	if !ack.Accepted {
		return fmt.Errorf("registration rejected: %s", ack.Reason)
	}
	if c.workerIdentity != nil && ack.SelectedProtocolVersion != 1 {
		return fmt.Errorf("unsupported Command Center protocol version")
	}
	if c.workerIdentity != nil {
		proofEnabled := false
		variableProtectionEnabled := false
		for _, capability := range ack.EnabledCapabilities {
			if capability == "worker-dpop" {
				proofEnabled = true
			}
			if capability == "sensitive-variables-v1" {
				variableProtectionEnabled = true
			}
		}
		if !proofEnabled || ack.WorkspaceID == "" {
			return fmt.Errorf("Command Center did not confirm worker identity")
		}
		if !variableProtectionEnabled {
			return fmt.Errorf("Command Center does not support protected workspace variables")
		}
	}

	c.mu.Lock()
	c.instanceID = ack.InstanceID
	c.commandCenterURL = commandCenterURL
	c.mu.Unlock()
	return nil
}

func (c *Client) readPump(ws *websocket.Conn, done chan struct{}) {
	defer func() {
		close(done)
		ws.Close()
	}()

	ws.SetReadDeadline(time.Now().Add(pongWait))
	ws.SetPongHandler(func(string) error {
		ws.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})

	for {
		_, message, err := ws.ReadMessage()
		if err != nil {
			c.connMu.Lock()
			current := c.connected && c.ws == ws
			c.connMu.Unlock()
			if current && websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				log.Printf("WebSocket read error: %v", err)
			}
			return
		}

		var env protocol.Envelope
		if err := json.Unmarshal(message, &env); err != nil {
			log.Printf("Invalid message from commander: %v", err)
			continue
		}

		c.dispatch(&env)
	}
}

func (c *Client) writePump(ws *websocket.Conn, quit <-chan struct{}) {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		ws.Close()
	}()

	for {
		select {
		case message, ok := <-c.send:
			ws.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				ws.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := ws.WriteMessage(websocket.TextMessage, message); err != nil {
				return
			}
		case <-ticker.C:
			ws.SetWriteDeadline(time.Now().Add(writeWait))
			if err := ws.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case <-quit:
			// Connection replaced by a reconnect — stop before we can race
			// the new connection's writePump.
			return
		case <-c.ctx.Done():
			return
		}
	}
}

func (c *Client) dispatch(env *protocol.Envelope) {
	// Check if this is a response to a pending request
	if env.RequestID != "" {
		c.mu.Lock()
		ch, ok := c.pending[env.RequestID]
		c.mu.Unlock()
		if ok {
			ch <- env
			return
		}
	}

	// Handlers that work without a loaded config
	configFreeHandlers := map[protocol.MessageType]bool{
		protocol.TypeReloadConfig:         true,
		protocol.TypeGetConfig:            true,
		protocol.TypeSyncVariables:        true,
		protocol.TypeSyncModelConnections: true,
		protocol.TypeListConfigFiles:      true,
		protocol.TypeGetConfigFile:        true,
		protocol.TypeWriteConfigFile:      true,
		protocol.TypeValidateConfig:       true,
		// Human-in-the-loop endpoints operate purely against the
		// store, which exists independently of the HCL config.
		protocol.TypeGetHumanInputs:    true,
		protocol.TypeGetHumanInput:     true,
		protocol.TypeResolveHumanInput: true,
	}

	// Handle incoming requests from commander
	switch env.Type {
	case protocol.TypeHeartbeat:
		ack, _ := protocol.NewResponse(env.RequestID, protocol.TypeHeartbeatAck, &protocol.HeartbeatAckPayload{})
		c.sendEnvelope(ack)
	default:
		handler, ok := c.handlers[env.Type]
		if !ok {
			log.Printf("Unhandled message type from commander: %s", env.Type)
			return
		}
		// Guard: most handlers need a fully loaded config
		if !c.HasConfig() && !configFreeHandlers[env.Type] {
			errResp, _ := protocol.NewError(env.RequestID, "config_not_ready", "configuration is not loaded yet — set required variables or fix config errors")
			c.sendEnvelope(errResp)
			return
		}
		resp, err := handler(env)
		if err != nil {
			errResp, _ := protocol.NewError(env.RequestID, "handler_error", err.Error())
			c.sendEnvelope(errResp)
			return
		}
		if resp != nil {
			c.sendEnvelope(resp)
		}
	}
}

func (c *Client) sendEnvelope(env *protocol.Envelope) error {
	safeEnvelope := *env
	if env.Type == protocol.TypeMissionEvent || env.Type == protocol.TypeChatEvent {
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(env.Payload, &payload); err != nil {
			return fmt.Errorf("decode event for redaction: %w", err)
		}
		if data, ok := payload["data"]; ok {
			redacted, err := runtimevars.RedactJSON(data)
			if err != nil {
				return fmt.Errorf("redact event: %w", err)
			}
			payload["data"] = redacted
		}
		var err error
		safeEnvelope.Payload, err = json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("encode event for redaction: %w", err)
		}
	}
	data, err := json.Marshal(&safeEnvelope)
	if err != nil {
		return err
	}
	c.send <- data
	return nil
}

// SendEvent sends a one-way event to commander (no response expected).
func (c *Client) SendEvent(env *protocol.Envelope) error {
	return c.sendEnvelope(env)
}

// SetNotifier attaches the mission-lifecycle notification dispatcher.
func (c *Client) SetNotifier(n *notification.Dispatcher) {
	c.notifier = n
}

// SetGatewayBridge attaches the gateway bridge that powers
// builtins.gateway.post on mission agents.
func (c *Client) SetGatewayBridge(b aitools.GatewayBridge) {
	c.gatewayBridge = b
}

// dispatchNotification fans a mission-lifecycle notification out to the
// channels the mission opted into. No-op when no dispatcher is attached or the
// mission declared no notification config.
func (c *Client) dispatchNotification(cfg *config.NotificationConfig, rec notification.Record) {
	if c.notifier == nil {
		return
	}
	c.notifier.Dispatch(context.Background(), cfg, rec)
}

func (c *Client) sendRequest(env *protocol.Envelope) (*protocol.Envelope, error) {
	ch := make(chan *protocol.Envelope, 1)

	c.mu.Lock()
	c.pending[env.RequestID] = ch
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, env.RequestID)
		c.mu.Unlock()
	}()

	if err := c.sendEnvelope(env); err != nil {
		return nil, err
	}

	select {
	case resp := <-ch:
		return resp, nil
	case <-time.After(requestTimeout):
		return nil, fmt.Errorf("request timed out")
	}
}
