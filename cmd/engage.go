package cmd

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"squadron/config"
	"squadron/config/vault"
	"squadron/gateway"
	"squadron/humaninput"
	"squadron/internal/browser"
	"squadron/internal/daemon"
	"squadron/internal/paths"
	squadronmcp "squadron/mcp"
	"squadron/mcphost"
	"squadron/mission"
	"squadron/notification"
	"squadron/scheduler"
	"squadron/store"
	"squadron/wsbridge"
)

var (
	engageConfigPath string
	engageHeadless   bool
	engageCCPort     int
	engageAutoInit   bool
	engageForeground bool
	engageReload     bool
)

const (
	ccGitHubOwner  = "mlund01"
	ccGitHubRepo   = "squadron-command-center"
	ccKeepAlive    = 30 // seconds
	ccPingInterval = 10 * time.Second
)

func ccBinaryName() string {
	if runtime.GOOS == "windows" {
		return "command-center.exe"
	}
	return "command-center"
}

var engageCmd = &cobra.Command{
	Use:   "engage",
	Short: "Start Squadron and connect to the command center",
	Long: `Start Squadron as a background service.

By default, Squadron launches the local command center web UI. If your
config declares a command_center block, Squadron connects outbound to
that instead. Pass --headless to skip the local UI and run without any
command center at all.

Squadron runs in the background and installs as a system service (launchd
on macOS, systemd on Linux) so it starts automatically on boot.

Use --foreground to run in the terminal instead of the background.
Use 'squadron disengage' to stop Squadron and remove the system service.`,
	Run: runEngage,
}

func init() {
	rootCmd.AddCommand(engageCmd)

	engageCmd.Flags().StringVarP(&engageConfigPath, "config", "c", ".", "Path to config file or directory")
	engageCmd.Flags().BoolVar(&engageHeadless, "headless", false, "Run without launching the local command center UI")
	engageCmd.Flags().IntVar(&engageCCPort, "cc-port", 8080, "Port for the command center")
	engageCmd.Flags().BoolVar(&engageAutoInit, "init", false, "Auto-initialize Squadron if not already initialized")
	engageCmd.Flags().BoolVar(&engageForeground, "foreground", false, "Run in foreground (default: run as background service)")
	engageCmd.Flags().BoolVarP(&engageReload, "reload", "r", false, "Reload the config of an already-running squadron (no-op if not running)")
}

func runEngage(cmd *cobra.Command, args []string) {
	// In a container, the process IS the daemon — don't double-fork.
	if isContainer() {
		engageForeground = true
	}

	if err := applyHome(engageConfigPath); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	// Only the user-invoked parent process should check IsRunning. The forked
	// child runs with --foreground and would otherwise see the PID file the
	// parent just wrote for it and bail out as "already running".
	if !engageForeground {
		running, pid := daemon.IsRunning(engageConfigPath)
		switch {
		case running && engageReload:
			reloadRunningSquadron(pid)
			return
		case running:
			fmt.Fprintf(os.Stderr, "Error: squadron is already running (PID %d).\n", pid)
			fmt.Fprintln(os.Stderr, "Use 'squadron engage -r' to reload the config, or 'squadron disengage' to stop it.")
			os.Exit(1)
		case engageReload:
			fmt.Println("Squadron is not running — ignoring -r and starting it now.")
		}
	}

	if warning, err := validateConfigDir(engageConfigPath); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	} else if warning != "" && term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprintf(os.Stderr, "Warning: %s\n\n", warning)
		if !promptYesNo("Continue anyway?") {
			return
		}
	}

	hasHCL := hasHCLFiles(engageConfigPath)
	hasSquadron := config.IsVaultInitialized()

	switch {
	case !hasSquadron && !hasHCL && term.IsTerminal(int(os.Stdin.Fd())):
		// Fresh install on an interactive terminal — run the full wizard.
		dir, err := RunQuickstart(engageConfigPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		engageConfigPath = dir
	case !hasSquadron:
		// No interactive terminal, or HCL is already present — just init the
		// vault. Any remaining setup happens through the command center UI.
		if err := EnsureInitialized(true); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	}

	if err := EnsureInitialized(engageAutoInit); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	hasRemoteCC := configHasCommandCenter(engageConfigPath)
	if engageHeadless && hasRemoteCC {
		fmt.Fprintln(os.Stderr, "Error: --headless is incompatible with a command_center block in the config. Remove one or the other.")
		os.Exit(1)
	}
	launchLocalCC := !engageHeadless && !hasRemoteCC

	if !engageForeground && term.IsTerminal(int(os.Stdout.Fd())) {
		absConfigPath, err := filepath.Abs(engageConfigPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error resolving config path: %v\n", err)
			os.Exit(1)
		}

		var extraFlags []string
		if engageHeadless {
			extraFlags = append(extraFlags, "--headless")
		}
		if engageCCPort != 8080 {
			extraFlags = append(extraFlags, "--cc-port", fmt.Sprintf("%d", engageCCPort))
		}

		daemon.ClearReady(absConfigPath)
		sp := startSpinner("Starting Squadron")

		pid, err := daemon.Fork(absConfigPath, extraFlags)
		if err != nil {
			sp.Stop()
			fmt.Fprintf(os.Stderr, "Error starting background process: %v\n", err)
			os.Exit(1)
		}

		ready := daemon.WaitReady(absConfigPath, 60*time.Second, 2*time.Second)
		sp.Stop()

		if !ready.OK {
			daemon.CleanupFailedFork(absConfigPath)
			fmt.Fprintf(os.Stderr, "Error: %s\n", ready.Error)
			os.Exit(1)
		}

		// Install as system service for boot persistence. Non-fatal: the process
		// is already running, we just won't auto-start next boot.
		if err := daemon.InstallService(absConfigPath); err != nil {
			log.Printf("Note: could not install system service: %v", err)
		}

		fmt.Printf("Squadron engaged (PID %d). Starts automatically on boot.\n", pid)
		fmt.Println("Use 'squadron disengage' to stop.")

		if launchLocalCC && ready.CCPort > 0 {
			openBrowser(fmt.Sprintf("http://localhost:%d", ready.CCPort))
		}
		return
	}

	// --- Foreground mode ---

	daemon.ClearReady(engageConfigPath)

	// Forked daemons need to clean up the PID file when they exit so the next
	// `engage` doesn't see a stale PID. (`disengage` removes it on its own
	// path, but a crash or signal-driven shutdown would otherwise leave it.)
	if os.Getenv("SQUADRON_FORKED") == "1" {
		defer daemon.ClearPid(engageConfigPath)
	}

	// Resolve the vault passphrase once at startup and keep it in memory for
	// all later var operations on this process.
	if config.IsVaultInitialized() {
		passphrase, err := vault.ResolvePassphrase("")
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error resolving vault passphrase: %v\n", err)
			os.Exit(1)
		}
		vault.CachePassphrase(passphrase)
		vault.ZeroBytes(passphrase)
	}

	var ccProc *exec.Cmd
	var ccPort int
	var pingDone chan struct{}
	var localCC bool

	type ccResult struct {
		port int
		proc *exec.Cmd
		err  error
	}
	ccReady := make(chan ccResult, 1)

	if launchLocalCC {
		go func() {
			port, proc, err := launchCommandCenter()
			ccReady <- ccResult{port, proc, err}
		}()
	} else {
		close(ccReady)
	}

	// Start the MCP host BEFORE the full config load so consumer-side
	// `mcp` blocks can self-reference http://localhost:<port>/mcp without
	// deadlocking. We parse only the variable + mcp_host blocks here
	// (expressions resolve against the vault-backed vars context), bring
	// up the listening socket, and wire its tool handlers via closures
	// over variables assigned later in startup.
	var (
		sharedClient *wsbridge.Client
		sharedStores *store.Bundle
		mcpServer    *mcphost.Server
	)
	hostCfg, hostErr := config.LoadMCPHost(engageConfigPath)
	if hostErr != nil {
		log.Printf("Warning: MCP host not started: %v", hostErr)
	}
	if hostCfg != nil && hostCfg.Enabled {
		mcpDeps := mcphost.Deps{
			Config: func() *config.Config {
				if sharedClient == nil {
					return nil
				}
				return sharedClient.GetConfig()
			},
			Stores: func() *store.Bundle { return sharedStores },
			RunURL: func(id string) string {
				if sharedClient == nil {
					return ""
				}
				return sharedClient.RunURL(id)
			},
			RunMission: func(name string, inputs map[string]string, threadID string) (string, string, error) {
				if sharedClient == nil {
					return "", "", fmt.Errorf("squadron is still starting up")
				}
				return sharedClient.RunMissionDirect(name, inputs, threadID)
			},
			ReloadConfig: func() error {
				if sharedClient == nil {
					return fmt.Errorf("squadron is still starting up")
				}
				return sharedClient.ReloadConfig()
			},
			Version:    Version,
			ConfigPath: engageConfigPath,
		}
		mcpSrv := mcphost.NewServer(mcpDeps)
		var err error
		mcpServer, err = mcphost.StartStreamableHTTP(mcpSrv, hostCfg.Port, hostCfg.Secret)
		if err != nil {
			log.Printf("Warning: MCP host failed to start: %v", err)
		}
	}

	// Best-effort load — missing vars or partial validation errors don't stop
	// startup; the command center UI lets the user fix them in place.
	cfg, cfgErr := config.LoadPartial(engageConfigPath)
	if cfgErr != nil {
		log.Println("No valid configuration yet. Use the command center UI to create or edit HCL files.")
	}

	if launchLocalCC {
		result := <-ccReady
		if result.err != nil {
			daemon.SignalFailed(engageConfigPath, fmt.Errorf("launching command center: %w", result.err))
			fmt.Fprintf(os.Stderr, "Error launching command center: %v\n", result.err)
			os.Exit(1)
		}
		ccPort = result.port
		ccProc = result.proc
		localCC = true

		pingDone = make(chan struct{})
		go keepAlivePinger(ccPort, pingDone)
	}

	// Pre-flight gateway install BEFORE signaling ready so the parent
	// CLI sees the failure (background-mode parent prints "Squadron
	// engaged" the instant ready fires; if we deferred the install until
	// after ready, a broken gateway would die invisibly post-fork).
	// The full gateway start happens later — EnsureInstalled is
	// idempotent so the cached binary is reused.
	if cfgErr == nil && cfg != nil && cfg.Gateway != nil {
		if _, err := gateway.EnsureInstalled(cfg.Gateway.Name, cfg.Gateway.Version, cfg.Gateway.Source); err != nil {
			wrapped := fmt.Errorf("gateway %q failed to install: %w", cfg.Gateway.Name, err)
			daemon.SignalFailed(engageConfigPath, wrapped)
			fmt.Fprintf(os.Stderr, "Error: %v\n", wrapped)
			os.Exit(1)
		}
	}

	daemon.SignalReady(engageConfigPath, ccPort)

	if localCC {
		cfg.CommandCenter = localCommandCenterConfig(cfg, ccPort)
	}

	storageConfig := cfg.Storage
	if storageConfig == nil {
		storageConfig = config.DefaultStorageConfig(engageConfigPath)
	}
	stores, err := store.NewBundle(storageConfig)
	if err != nil {
		daemon.SignalFailed(engageConfigPath, fmt.Errorf("could not open storage: %w", err))
		fmt.Fprintf(os.Stderr, "Error opening store: %v\n", err)
		os.Exit(1)
	}
	defer stores.Close()

	cfgErrMsg := ""
	if cfgErr != nil {
		cfgErrMsg = cfgErr.Error()
	}
	client := wsbridge.NewClient(cfg, cfgErr == nil, cfgErrMsg, engageConfigPath, stores, Version)

	// In-process notifier — gateways subscribe to it for human-input
	// events. The wsbridge ask + resolve paths publish here in
	// addition to firing wire-protocol mission events for commander.
	notifier := humaninput.New()
	client.SetHumanInputNotifier(notifier)

	// Optional gateway subprocess. The HCL block is enforced singleton
	// at parse time so cfg.Gateway is at most one Gateway. A configured
	// gateway that fails to start is fatal — `squadron verify` already
	// pre-flights install, so by the time engage runs the binary should
	// be on disk; any failure here means the user has a broken setup
	// they need to see, not a silent half-running daemon.
	var gatewayMgr *gateway.Manager
	if cfgErr == nil && cfg != nil && cfg.Gateway != nil {
		gatewayMgr = gateway.NewManager(stores, notifier, client.HumanInputListener())
		gatewayMgr.RunURL = client.RunURL
		if err := gatewayMgr.Start(context.Background(), gateway.Config{
			Name:     cfg.Gateway.Name,
			Source:   cfg.Gateway.Source,
			Version:  cfg.Gateway.Version,
			Settings: cfg.Gateway.Settings,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "Error: gateway %q failed to start: %v\n", cfg.Gateway.Name, err)
			os.Exit(1)
		}
	}
	defer func() {
		if gatewayMgr != nil {
			gatewayMgr.Stop()
		}
	}()

	// Mission-lifecycle notification dispatcher. The gateway channel is
	// wired only when a gateway is configured; the command-center channel
	// no-ops when no command center is connected.
	var gatewaySink notification.Sink
	if gatewayMgr != nil {
		gatewaySink = gateway.NewNotifySink(gatewayMgr)
		// The Manager satisfies aitools.GatewayBridge directly; only wire it
		// when a gateway exists so the tool sees a nil bridge otherwise.
		client.SetGatewayBridge(gatewayMgr)
	}
	client.SetNotifier(notification.NewDispatcher(gatewaySink, wsbridge.NewNotifySink(client)))

	sched := scheduler.New(client.RunScheduledMission)
	client.SetConcurrencyTracker(sched)
	if cfgErr == nil {
		sched.UpdateConfig(cfg)
	}

	client.OnConfigLoaded = func(newCfg *config.Config) {
		if localCC {
			newCfg.CommandCenter = localCommandCenterConfig(newCfg, ccPort)
			client.SetConfig(newCfg)
		}
		sched.UpdateConfig(newCfg)
		daemon.SignalReady(engageConfigPath, ccPort)
	}

	// Wire deferred deps now that client + stores exist. The MCP host is
	// already running (started above, before the full config load) so any
	// in-flight tool calls coming through it will start succeeding now.
	sharedClient = client
	sharedStores = stores

	// Install the shutdown handler BEFORE connectWithRetry so that SIGTERM
	// during a long connection retry (e.g. background mode, command center
	// unreachable) closes the client cleanly instead of hard-killing the
	// process and orphaning child processes.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	shutdown := make(chan struct{})
	go func() {
		<-sigs
		close(shutdown)
		client.Close()
	}()

	reloads := make(chan os.Signal, 1)
	signal.Notify(reloads, syscall.SIGHUP)
	go func() {
		for {
			select {
			case <-shutdown:
				return
			case <-reloads:
				log.Println("SIGHUP received — reloading config")
				err := client.ReloadConfig()
				if err != nil {
					log.Printf("Config reload failed: %v", err)
					daemon.SignalFailed(engageConfigPath, err)
				} else {
					log.Println("Config reload succeeded")
				}
				client.NotifyConfigReloaded(err)
			}
		}
	}()

	// Periodic sweep of expired per-run ephemeral memory directories.
	// Runs hourly; walks the filesystem so the live config isn't needed.
	go runScratchpadCleanupLoop(shutdown, stores, client, engageConfigPath)

	// Even without valid config we still try to connect — the command center
	// can show vars and config files so the user can fix things from the UI.
	if localCC {
		commanderURL := fmt.Sprintf("ws://localhost:%d/ws", ccPort)
		if err := connectWithRetry(client, commanderURL); err != nil {
			log.Printf("Connection failed: %v", err)
		} else {
			fmt.Printf("Squadron ready — http://localhost:%d\n", ccPort)
			// Forked children let the parent handle the browser so it opens
			// after the parent's spinner and ready message, not mid-spin.
			if !isContainer() && os.Getenv("SQUADRON_FORKED") != "1" {
				openBrowser(fmt.Sprintf("http://localhost:%d", ccPort))
			}
		}
	} else if cfg.CommandCenter != nil {
		if err := connectWithRetry(client, cfg.CommandCenter.URL); err != nil {
			log.Printf("Connection failed: %v (will retry when config changes)", err)
		} else {
			fmt.Printf("Squadron ready — connected to %s (instance: %s)\n",
				cfg.CommandCenter.URL, cfg.CommandCenter.InstanceName)
		}
	}

	// If SIGTERM fired during the connect retry, skip normal startup and
	// jump straight to cleanup.
	select {
	case <-shutdown:
		// fall through to shutdown below (the select at <-shutdown returns immediately)
	default:
		if cfgErr == nil {
			client.ResumeOrphanedMissions()
		} else {
			// Watch for files to appear/change so we can retry the load.
			go watchForConfigChanges(client, engageConfigPath)
		}
	}

	// Websocket watchdog: for as long as squadron is running, keep the
	// connection to the command center alive. Any drop triggers an
	// indefinite reconnect — we only exit this loop on shutdown.
	go func() {
		for {
			err := client.Run()
			// Distinguish shutdown from a natural disconnect. Run sets
			// c.connected = false in both cases, so IsConnected() can't
			// tell them apart — check the shutdown channel instead.
			select {
			case <-shutdown:
				return
			default:
			}
			if err == nil {
				// Never connected (no command_center configured yet) —
				// nothing to reconnect to. Bail out; a config reload can
				// wire things up later.
				return
			}
			log.Printf("Connection lost: %v", err)
			cfg := client.GetConfig()
			if cfg == nil || cfg.CommandCenter == nil {
				// No URL to reconnect to yet — wait for config changes.
				go watchForConfigChanges(client, engageConfigPath)
				return
			}
			log.Println("Attempting to reconnect...")
			if err := connectWithRetry(client, cfg.CommandCenter.URL); err != nil {
				// connectWithRetry only returns an error on shutdown.
				return
			}
		}
	}()

	<-shutdown
	fmt.Println("Shutting down...")
	daemon.ClearReady(engageConfigPath)

	// client.Close() was already called by the signal handler; this is a
	// no-op second call, safe to leave for clarity.
	client.Close()

	squadronmcp.CloseAll() // close MCP clients before stopping the host
	if mcpServer != nil {
		mcpServer.Shutdown()
	}
	sched.Stop()

	if pingDone != nil {
		close(pingDone)
	}
	if ccProc != nil && ccProc.Process != nil {
		ccProc.Process.Signal(os.Interrupt)
		done := make(chan error, 1)
		go func() { done <- ccProc.Wait() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			ccProc.Process.Kill()
		}
	}
}

// isContainer reports whether we're running inside a container. The official
// image sets SQUADRON_CONTAINER=1 in its ENV.
func isContainer() bool {
	return os.Getenv("SQUADRON_CONTAINER") == "1"
}

func reloadRunningSquadron(pid int) {
	absConfigPath, err := filepath.Abs(engageConfigPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error resolving config path: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Squadron is already running (PID %d). Reloading config from %s...\n", pid, absConfigPath)

	daemon.ClearReady(absConfigPath)

	if _, err := daemon.Reload(absConfigPath); err != nil {
		fmt.Fprintf(os.Stderr, "Error signaling squadron (PID %d): %v\n", pid, err)
		os.Exit(1)
	}

	sp := startSpinner("Validating and applying")
	ready := daemon.WaitReady(absConfigPath, 30*time.Second, 500*time.Millisecond)
	sp.Stop()

	if !ready.OK {
		fmt.Fprintf(os.Stderr, "Config reload failed: %s\n", ready.Error)
		fmt.Fprintf(os.Stderr, "Squadron is still running with the previous config (PID %d). Fix the error above and re-run 'squadron engage'.\n", pid)
		os.Exit(1)
	}

	fmt.Println("Config reloaded successfully.")
}

func hasHCLFiles(configPath string) bool {
	info, err := os.Stat(configPath)
	if err != nil {
		return false
	}
	if !info.IsDir() {
		return strings.HasSuffix(configPath, ".hcl")
	}
	entries, err := os.ReadDir(configPath)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".hcl") {
			return true
		}
	}
	return false
}

// validateConfigDir checks the config directory for common mistakes.
// Returns an error for hard failures, a warning string for soft issues.
func validateConfigDir(configPath string) (warning string, err error) {
	absPath, pathErr := filepath.Abs(configPath)
	if pathErr != nil {
		return "", pathErr
	}
	dir := absPath
	if info, statErr := os.Stat(absPath); statErr == nil && !info.IsDir() {
		dir = filepath.Dir(absPath)
	}

	// Error: nested .squadron directories — walk subdirectories (max 3 levels)
	// to detect projects inside projects.
	filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() {
			return nil
		}
		// Skip the root .squadron itself
		if path == filepath.Join(dir, ".squadron") {
			return filepath.SkipDir
		}
		// Skip deep traversal
		rel, _ := filepath.Rel(dir, path)
		if strings.Count(rel, string(filepath.Separator)) > 3 {
			return filepath.SkipDir
		}
		if d.Name() == ".squadron" {
			err = fmt.Errorf("nested .squadron directory found at %s — squadron projects cannot be nested", path)
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", err
	}

	// Warning: directory is too high-level (home dir, filesystem root, etc.)
	home, _ := os.UserHomeDir()
	warnDirs := []string{"/", home}
	// Add common root dirs
	for _, d := range []string{"/tmp", "/var", "/etc", "/usr"} {
		warnDirs = append(warnDirs, d)
	}
	// Add home parent dirs (e.g. /Users, /Users/maxlund, /home, /home/maxlund)
	if home != "" {
		warnDirs = append(warnDirs, filepath.Dir(home))
	}

	for _, w := range warnDirs {
		if dir == w {
			warning = fmt.Sprintf("You are running in %s — this is a high-level directory.\n"+
				"  Consider creating a project directory first, e.g.:\n"+
				"    mkdir my-project && cd my-project", dir)
			break
		}
	}

	return warning, nil
}

// configHasCommandCenter scans HCL files for an uncommented command_center block.
func configHasCommandCenter(configPath string) bool {
	var files []string
	info, err := os.Stat(configPath)
	if err != nil {
		return false
	}
	if info.IsDir() {
		entries, _ := os.ReadDir(configPath)
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".hcl") {
				files = append(files, filepath.Join(configPath, e.Name()))
			}
		}
	} else {
		files = []string{configPath}
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
				continue
			}
			if strings.HasPrefix(trimmed, "command_center") {
				return true
			}
		}
	}
	return false
}

// localCommandCenterConfig creates a command center config pointing at the local command center.
func localCommandCenterConfig(cfg *config.Config, ccPort int) *config.CommandCenterConfig {
	hostname, _ := os.Hostname()
	instanceName := hostname
	if cfg != nil && cfg.CommandCenter != nil && cfg.CommandCenter.InstanceName != "" {
		instanceName = cfg.CommandCenter.InstanceName
	}
	cc := &config.CommandCenterConfig{
		URL:               fmt.Sprintf("ws://localhost:%d/ws", ccPort),
		InstanceName:      instanceName,
		AutoReconnect:     true,
		ReconnectInterval: 3,
	}
	cc.Defaults()
	return cc
}

// watchForConfigChanges polls the config path and vars file for changes,
// triggering a config reload when modifications are detected.
func watchForConfigChanges(client *wsbridge.Client, configPath string) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	lastConfigMod := configDirModTime(configPath)
	lastVarsMod := varsFileModTime()

	for range ticker.C {
		if client.IsConnected() && client.HasConfig() {
			// Already connected with valid config — stop polling
			return
		}

		changed := false
		if t := configDirModTime(configPath); t.After(lastConfigMod) {
			lastConfigMod = t
			changed = true
		}
		if t := varsFileModTime(); t.After(lastVarsMod) {
			lastVarsMod = t
			changed = true
		}

		if changed {
			log.Println("Detected changes, reloading config...")
			if err := client.ReloadConfig(); err != nil {
				log.Printf("Config still not ready: %v", err)
			}
		}
	}
}

// configDirModTime returns the latest modification time across all .hcl files in a config path.
func configDirModTime(configPath string) time.Time {
	var latest time.Time
	info, err := os.Stat(configPath)
	if err != nil {
		return latest
	}
	if !info.IsDir() {
		return info.ModTime()
	}
	entries, err := os.ReadDir(configPath)
	if err != nil {
		return latest
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".hcl") {
			if fi, err := e.Info(); err == nil && fi.ModTime().After(latest) {
				latest = fi.ModTime()
			}
		}
	}
	return latest
}

// varsFileModTime returns the modification time of the vars file (vault or plaintext).
func varsFileModTime() time.Time {
	// Check vault first
	if vaultPath, err := config.GetVaultFilePath(); err == nil {
		if info, err := os.Stat(vaultPath); err == nil {
			return info.ModTime()
		}
	}
	// Fall back to plaintext
	path, err := config.GetVarsFilePath()
	if err != nil {
		return time.Time{}
	}
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

func connectWithRetry(client *wsbridge.Client, url string) error {
	interval := 3 * time.Second

	for attempt := 1; ; attempt++ {
		err := client.ConnectTo(url)
		if err == nil {
			return nil
		}
		log.Printf("Connection attempt %d failed: %v. Retrying in %v...", attempt, err, interval)
		select {
		case <-client.Done():
			return fmt.Errorf("shutting down: %w", err)
		case <-time.After(interval):
		}
	}
}

// launchCommandCenter ensures the command center binary is installed,
// finds a free port, launches the process, and waits for it to be ready.
func launchCommandCenter() (int, *exec.Cmd, error) {
	binaryPath, err := ensureCommandCenter()
	if err != nil {
		return 0, nil, err
	}

	port, err := findFreePort(engageCCPort)
	if err != nil {
		return 0, nil, fmt.Errorf("could not find free port: %w", err)
	}

	proc := exec.Command(binaryPath,
		"-addr", fmt.Sprintf(":%d", port),
		"-keep-alive", fmt.Sprintf("%d", ccKeepAlive),
	)

	if err := proc.Start(); err != nil {
		return 0, nil, fmt.Errorf("failed to start command center: %w", err)
	}

	// Wait for readiness
	readyURL := fmt.Sprintf("http://localhost:%d/api/instances", port)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(readyURL)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return port, proc, nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}

	// Timed out — kill and report
	proc.Process.Kill()
	return 0, nil, fmt.Errorf("command center did not become ready within 5 seconds")
}

// ensureCommandCenter checks for an installed binary, downloading if necessary.
func ensureCommandCenter() (string, error) {
	baseDir, err := commandCenterDir()
	if err != nil {
		return "", err
	}

	// Check for existing installation
	currentFile := filepath.Join(baseDir, "current")
	if data, err := os.ReadFile(currentFile); err == nil {
		version := strings.TrimSpace(string(data))
		if err := requireCompatibleRelease(version); err != nil {
			return "", fmt.Errorf("installed command center: %w", err)
		}
		binPath := filepath.Join(baseDir, version, ccBinaryName())
		if _, err := os.Stat(binPath); err == nil {
			return binPath, nil
		}
	}

	// Download latest
	fmt.Println("Downloading command center...")
	release, err := fetchLatestRelease(ccGitHubOwner, ccGitHubRepo)
	if err != nil {
		return "", fmt.Errorf("failed to fetch release: %w", err)
	}

	downloadURL, err := findAssetURL(release, ccBinaryName())
	if err != nil {
		return "", err
	}

	archivePath, err := downloadAndVerify(release, downloadURL)
	if err != nil {
		return "", fmt.Errorf("download failed: %w", err)
	}
	defer os.Remove(archivePath)

	extractedPath, err := extractBinaryFromArchive(archivePath, ccBinaryName())
	if err != nil {
		return "", fmt.Errorf("extraction failed: %w", err)
	}

	// Install to versioned directory
	version := release.TagName
	versionDir := filepath.Join(baseDir, version)
	if err := os.MkdirAll(versionDir, 0755); err != nil {
		os.Remove(extractedPath)
		return "", err
	}

	binPath := filepath.Join(versionDir, ccBinaryName())
	if err := moveFile(extractedPath, binPath); err != nil {
		os.Remove(extractedPath)
		return "", err
	}

	// Write current version
	if err := os.WriteFile(currentFile, []byte(version), 0644); err != nil {
		return "", fmt.Errorf("writing current version marker: %w", err)
	}

	fmt.Printf("Downloaded command center %s\n", version)
	return binPath, nil
}

func commandCenterDir() (string, error) {
	sqHome, err := paths.SquadronHome()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(sqHome, "command-center", paths.PlatformDir())
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	return dir, nil
}

func findFreePort(preferred int) (int, error) {
	for port := preferred; port <= preferred+10; port++ {
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err == nil {
			ln.Close()
			return port, nil
		}
	}
	return 0, fmt.Errorf("no free port found in range %d-%d", preferred, preferred+10)
}

func keepAlivePinger(port int, done chan struct{}) {
	url := fmt.Sprintf("http://localhost:%d/api/keep-alive", port)
	ticker := time.NewTicker(ccPingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			http.Post(url, "", nil)
		}
	}
}

// moveFile copies src to dst then removes src. Works across filesystem boundaries.
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return os.Remove(src)
}

func openBrowser(url string) {
	browser.Open(url)
}

// runScratchpadCleanupLoop periodically sweeps expired per-run scratchpad and
// file-input directories, plus finished mission records and CLI debug dirs
// when storage.ttl_days is set. Scratchpad/input sweeps walk the filesystem
// so they don't need the live config; mission-record TTL is read from the
// current client config so a SIGHUP reload picks up a new value. It runs
// once immediately, then hourly, and exits when shutdown is closed.
func runScratchpadCleanupLoop(shutdown <-chan struct{}, stores *store.Bundle, client *wsbridge.Client, configPath string) {
	sweep := func() {
		if _, err := mission.SweepExpiredScratchpads(); err != nil {
			log.Printf("scratchpad cleanup: %v", err)
		}
		if _, err := mission.SweepExpiredInputs(); err != nil {
			log.Printf("file-input cleanup: %v", err)
		}

		ttlDays := 0
		if client != nil {
			if cfg := client.GetConfig(); cfg != nil && cfg.Storage != nil {
				ttlDays = cfg.Storage.TTLDays
			}
		}
		if ttlDays <= 0 {
			return
		}
		n, err := mission.SweepExpiredMissionRecords(stores, ttlDays)
		if err != nil {
			log.Printf("mission record cleanup: %v", err)
		} else if n > 0 {
			log.Printf("mission record cleanup: purged %d mission(s)", n)
		}
		removed, err := mission.SweepExpiredDebugDirs(ttlDays, mission.DebugSweepRoots(configPath))
		if err != nil {
			log.Printf("debug dir cleanup: %v", err)
		} else if len(removed) > 0 {
			log.Printf("debug dir cleanup: removed %d directories", len(removed))
		}
	}

	sweep()
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-shutdown:
			return
		case <-ticker.C:
			sweep()
		}
	}
}
