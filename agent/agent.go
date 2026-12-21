package agent

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/mlund01/squadron-wire/v2/protocol"

	"squadron/agent/internal/prompts"
	"squadron/aitools"
	"squadron/config"
	"squadron/llm"
	"squadron/mcp"
	"squadron/streamers"
)

// ChatResult represents the outcome of a chat interaction
type ChatResult struct {
	Answer       string // Final answer (if complete)
	AskCommander string // Question for commander (if agent needs input)
	Complete     bool   // True if task is done
}

// Agent represents a fully initialized agent ready to chat
type Agent struct {
	Name      string
	ModelName string
	Mode      config.AgentMode

	session          *llm.Session
	tools            map[string]aitools.Tool
	provider         llm.Provider
	ownsProvider     bool // true if we created the provider and should close it
	resultStore      *aitools.MemoryResultStore
	interceptor      *aitools.ResultInterceptor
	pruningManager   *llm.PruningManager
	compaction       *CompactionConfig // Compaction settings (nil if disabled)
	eventLogger      EventLogger
	turnLogger       *llm.TurnLogger   // Persists across Chat() calls for consistent turn numbering
	secretInfos      []SecretInfo      // Secret names and descriptions (for prompts)
	secretValues     map[string]string // Actual secret values (for tool call injection)
	onCompaction     func(inputTokens int, tokenLimit int, messagesCompacted int, turnRetention int)
	onSessionTurn    func(protocol.SessionTurnData)
	sessionLogger    SessionLogger // Optional session logger for tool result auditing
	sessionID        string        // Session ID for tool result auditing
	taskID           string        // Task ID for tool result auditing
	pricingOverrides map[string]*llm.ModelPricing
	budget           BudgetChecker
}

// CompactionConfig holds settings for context compaction
type CompactionConfig struct {
	TokenLimit    int // Trigger compaction when input tokens exceed this threshold
	TurnRetention int // Keep this many recent turns uncompacted
}

// Options for creating an agent
type Options struct {
	// ConfigPath is the path to the config directory
	ConfigPath string
	// Config is the pre-loaded configuration (optional, avoids reloading and shares plugins)
	Config *config.Config
	// AgentName is the name of the agent to load
	AgentName string
	// Mode overrides the agent's configured mode (optional)
	Mode *config.AgentMode
	// DebugFile enables debug logging to the specified file (optional)
	DebugFile string
	// DatasetStore provides access to mission datasets (optional, for mission context)
	DatasetStore aitools.DatasetStore
	// EventLogger provides structured event logging (optional, mission context only)
	EventLogger EventLogger
	// TurnLogFile enables per-turn session snapshots to the specified JSONL file (optional)
	TurnLogFile string
	// SecretInfos contains names and descriptions of available secrets (for prompts)
	SecretInfos []SecretInfo
	// SecretValues contains actual secret values for tool call injection
	SecretValues map[string]string
	// MemoryStore provides file memory access for the mission (optional)
	MemoryStore aitools.MemoryStore
	// OnCompaction is called when context compaction occurs (optional, mission context only)
	OnCompaction func(inputTokens int, tokenLimit int, messagesCompacted int, turnRetention int)
	// OnSessionTurn is called after each LLM turn with telemetry data (optional)
	OnSessionTurn func(data protocol.SessionTurnData)
	// PricingOverrides maps API model names to custom pricing (optional, from config)
	PricingOverrides map[string]*llm.ModelPricing
	// Budget is an optional per-task budget checker shared with the commander so that
	// agent turns contribute to the same cumulative totals.
	Budget BudgetChecker
	// AgentConfig is a pre-resolved agent config (optional, used for mission-scoped agents)
	AgentConfig *config.Agent
	// Provider is an optional pre-created LLM provider. When set, agent creation
	// skips the internal provider factory and uses this provider instead.
	// The caller retains ownership — the agent will NOT close it.
	Provider llm.Provider
	// HumanBridge powers the `builtins.human.ask` tool. When nil, the
	// tool is still registered but returns "[no human available]" instead of
	// blocking (e.g. standalone squadron with no commander attached).
	HumanBridge aitools.HumanInputBridge
	// GatewayBridge powers the `builtins.gateway.post` tool. When nil, the
	// tool is still registered but returns "[no gateway configured]".
	GatewayBridge     aitools.GatewayBridge
	MCPBroker         mcp.Broker
	RunAs             string
	MCPExecutionGrant string
}

// New creates a new agent from config
func New(ctx context.Context, opts Options) (*Agent, error) {
	// Use provided config or load from path
	var cfg *config.Config
	var err error
	if opts.Config != nil {
		cfg = opts.Config
	} else {
		cfg, err = config.LoadAndValidate(opts.ConfigPath)
		if err != nil {
			return nil, fmt.Errorf("loading config: %w", err)
		}
	}

	// Find the agent config
	var agentCfg *config.Agent
	if opts.AgentConfig != nil {
		agentCfg = opts.AgentConfig
	} else {
		for _, a := range cfg.Agents {
			if a.Name == opts.AgentName {
				agentCfg = &a
				break
			}
		}
	}

	if agentCfg == nil {
		return nil, fmt.Errorf("agent '%s' not found", opts.AgentName)
	}

	// Resolve model from config
	modelConfig, actualModelName, err := agentCfg.ResolveModel(cfg.Models)
	if err != nil {
		return nil, fmt.Errorf("resolving model: %w", err)
	}

	// Use injected provider or create one from config
	var provider llm.Provider
	var ownsProvider bool
	if opts.Provider != nil {
		provider = opts.Provider
		ownsProvider = false
	} else {
		if modelConfig.Provider != config.ProviderOllama && modelConfig.APIKey == "" {
			return nil, fmt.Errorf("API key not set for model '%s'", modelConfig.Name)
		}
		provider, ownsProvider, err = createProvider(ctx, modelConfig)
		if err != nil {
			return nil, fmt.Errorf("creating provider: %w", err)
		}
	}

	// Build tools map and add sanitized aliases so LLM tool calls
	// (which use API-safe names like "plugins_shell_echo") resolve correctly
	tools := config.BuildToolsMap(agentCfg.Tools, cfg.CustomTools, cfg.LoadedPlugins, cfg.LoadedMCPClients, opts.DatasetStore, opts.HumanBridge, opts.GatewayBridge)
	config.OverlayBrokeredMCPTools(ctx, tools, agentCfg.Tools, cfg.MCPServers, opts.MCPBroker, opts.RunAs, opts.MCPExecutionGrant)
	aitools.AddSanitizedAliases(tools)

	// Create result store and interceptor for large results
	resultStore := aitools.NewMemoryResultStore()
	resultConfig := aitools.LargeResultConfigWithMaxSize(agentCfg.GetToolResponseMaxBytes())
	interceptor := aitools.NewResultInterceptor(resultStore, resultConfig)

	// Add result tools to agent's tool map
	tools["result_info"] = &aitools.ResultInfoTool{Store: resultStore}
	tools["result_items"] = &aitools.ResultItemsTool{Store: resultStore}
	tools["result_get"] = &aitools.ResultGetTool{Store: resultStore}
	tools["result_keys"] = &aitools.ResultKeysTool{Store: resultStore}
	tools["result_chunk"] = &aitools.ResultChunkTool{Store: resultStore}

	// Add bridge tool if DatasetStore is available (mission context)
	if opts.DatasetStore != nil {
		tools["result_to_dataset"] = &aitools.ResultToDatasetTool{
			ResultStore:  resultStore,
			DatasetStore: opts.DatasetStore,
		}
	}

	// Add memory tools if MemoryStore is available
	if opts.MemoryStore != nil {
		tools["file_list"] = &aitools.MemoryListTool{Store: opts.MemoryStore}
		tools["file_read"] = &aitools.MemoryReadTool{Store: opts.MemoryStore}
		tools["file_view"] = &aitools.FileViewTool{Store: opts.MemoryStore}
		tools["file_create"] = &aitools.MemoryCreateTool{Store: opts.MemoryStore}
		tools["file_delete"] = &aitools.MemoryDeleteTool{Store: opts.MemoryStore}
		tools["file_search"] = &aitools.MemorySearchTool{Store: opts.MemoryStore}
		tools["file_grep"] = &aitools.MemoryGrepTool{Store: opts.MemoryStore}
		// The gateway post and edit tools resolve attachments from the same store.
		for _, tool := range tools {
			switch gt := tool.(type) {
			case *aitools.GatewayPostTool:
				gt.Store = opts.MemoryStore
			case *aitools.GatewayEditTool:
				gt.Store = opts.MemoryStore
			}
		}
	}

	// Resolve skills and add load_skill tool
	availableSkills := resolveSkills(agentCfg, cfg)
	var promptSkills []prompts.SkillInfo
	var skillMgr *aitools.SkillManager
	if len(availableSkills) > 0 {
		skillMgr = &aitools.SkillManager{
			AvailableSkills: availableSkills,
			AgentTools:      tools,
			ToolBuilder: func(toolRefs []string) map[string]aitools.Tool {
				t := config.BuildToolsMap(toolRefs, cfg.CustomTools, cfg.LoadedPlugins, cfg.LoadedMCPClients, opts.DatasetStore, opts.HumanBridge, opts.GatewayBridge)
				config.OverlayBrokeredMCPTools(ctx, t, toolRefs, cfg.MCPServers, opts.MCPBroker, opts.RunAs, opts.MCPExecutionGrant)
				aitools.AddSanitizedAliases(t)
				return t
			},
			LoadedSkills: make(map[string]*aitools.SkillState),
		}
		tools["load_skill"] = aitools.NewLoadSkillTool(skillMgr)

		for _, s := range availableSkills {
			promptSkills = append(promptSkills, prompts.SkillInfo{
				Name:        s.Name,
				Description: s.Description,
			})
		}
	}

	// Determine mode (defaults to chat, can be overridden via Options)
	mode := config.ModeChat
	if opts.Mode != nil {
		mode = *opts.Mode
	}

	// Build system prompts
	var systemPrompts []string

	// Convert SecretInfos to prompts.SecretInfo
	var promptSecrets []prompts.SecretInfo
	for _, s := range opts.SecretInfos {
		promptSecrets = append(promptSecrets, prompts.SecretInfo{
			Name:        s.Name,
			Description: s.Description,
		})
	}
	systemPrompts = append(systemPrompts, prompts.GetAgentPrompt(mode, promptSecrets, promptSkills))
	systemPrompts = append(systemPrompts,
		fmt.Sprintf("Personality: %s", agentCfg.Personality),
	)

	// Add dataset info if running in mission context
	if opts.DatasetStore != nil {
		if datasetPrompt := formatDatasetInfo(opts.DatasetStore.GetDatasetInfo()); datasetPrompt != "" {
			systemPrompts = append(systemPrompts, datasetPrompt)
		}
	}

	// Add memory context if MemoryStore is available
	if opts.MemoryStore != nil {
		if memoryPrompt := prompts.FormatMemoryContext(opts.MemoryStore); memoryPrompt != "" {
			systemPrompts = append(systemPrompts, memoryPrompt)
		}
	}

	// Create session
	session := llm.NewSession(provider, actualModelName, systemPrompts...)
	conversationCaching := modelConfig.IsPromptCachingEnabled() && (agentCfg.GetPruneOn() == 0 || (agentCfg.GetPruneOn()-agentCfg.GetPruneTo()) >= 3)
	session.SetPromptCaching(modelConfig.IsPromptCachingEnabled(), conversationCaching)

	if agentCfg.Reasoning != "" {
		if config.ModelSupportsReasoning(modelConfig, actualModelName) {
			session.SetReasoning(agentCfg.Reasoning)
		} else {
			log.Printf("[agent %q] reasoning=%q ignored — model %q does not support native reasoning", agentCfg.Name, agentCfg.Reasoning, actualModelName)
		}
	}

	// Set tools on session for native tool calling
	session.SetTools(aitools.ToolsToDefinitions(tools))

	// Wire session into skill manager for system prompt injection/removal
	if skillMgr != nil {
		skillMgr.Session = session
	}

	if opts.DebugFile != "" {
		if err := session.EnableDebug(opts.DebugFile); err != nil {
			// Non-fatal, just log warning
			fmt.Printf("Warning: could not enable debug logging: %v\n", err)
		}
	}

	// Create pruning manager tied to this session
	pruningManager := llm.NewPruningManager(
		session,
		agentCfg.GetPruneOn(),
		agentCfg.GetPruneTo(),
	)

	// Extract compaction settings from config (if present)
	var compaction *CompactionConfig
	if agentCfg.Compaction != nil {
		compaction = &CompactionConfig{
			TokenLimit:    agentCfg.Compaction.TokenLimit,
			TurnRetention: agentCfg.Compaction.TurnRetention,
		}
	}

	// Create turn logger if path provided (persists across Chat() calls)
	var turnLogger *llm.TurnLogger
	if opts.TurnLogFile != "" {
		if tl, err := llm.NewTurnLogger(opts.TurnLogFile); err == nil {
			turnLogger = tl
		}
	}

	return &Agent{
		Name:             agentCfg.Name,
		ModelName:        actualModelName,
		Mode:             mode,
		session:          session,
		tools:            tools,
		provider:         provider,
		ownsProvider:     ownsProvider,
		resultStore:      resultStore,
		interceptor:      interceptor,
		pruningManager:   pruningManager,
		compaction:       compaction,
		eventLogger:      opts.EventLogger,
		onCompaction:     opts.OnCompaction,
		onSessionTurn:    opts.OnSessionTurn,
		turnLogger:       turnLogger,
		secretInfos:      opts.SecretInfos,
		pricingOverrides: opts.PricingOverrides,
		secretValues:     opts.SecretValues,
		budget:           opts.Budget,
	}, nil
}

// RestoreAgent creates a new agent and loads persisted session messages into it.
// Used when resaturating the mission tree from stored state (e.g., mission resume).
func RestoreAgent(ctx context.Context, opts Options, msgs []llm.Message) (*Agent, error) {
	a, err := New(ctx, opts)
	if err != nil {
		return nil, err
	}
	a.session.LoadMessages(msgs)
	return a, nil
}

// LoadSessionMessages loads persisted messages into the agent's session.
func (a *Agent) LoadSessionMessages(msgs []llm.Message) {
	a.session.LoadMessages(msgs)
}

// GetSystemPrompts returns the agent's system prompts.
func (a *Agent) GetSystemPrompts() []string {
	return a.session.GetSystemPrompts()
}

// NeedsResume returns true if the agent has pending input the LLM hasn't responded to.
// This happens when the agent was interrupted mid-response or when healing injected
// a placeholder observation after an interrupted tool call.
func (a *Agent) NeedsResume() bool {
	msgs := a.session.GetHistory()
	return len(msgs) > 0 && msgs[len(msgs)-1].Role == llm.RoleUser
}

// Resume continues the agent from its current session state without adding a new user message.
// Used when a restored agent needs to pick up where it left off.
func (a *Agent) Resume(ctx context.Context, streamer streamers.ChatHandler) (ChatResult, error) {
	sessionAdapter := llm.NewSessionAdapter(a.session)
	orch := newOrchestrator(sessionAdapter, streamer, a.tools, a.interceptor, a.pruningManager, a.eventLogger, a.turnLogger, a.secretValues, a.compaction)
	orch.onCompaction = a.onCompaction
	orch.onSessionTurn = a.onSessionTurn
	orch.modelName = a.ModelName
	orch.sessionLogger = a.sessionLogger
	orch.sessionID = a.sessionID
	orch.taskID = a.taskID
	orch.pricingOverrides = a.pricingOverrides
	orch.budget = a.budget
	return orch.processTurn(ctx, "", true)
}

// EnableDebug sets up debug logging on the agent.
// Used for restored agents that were created without debug options.
func (a *Agent) EnableDebug(debugFile, turnLogFile string, eventLogger EventLogger) {
	if debugFile != "" {
		if err := a.session.EnableDebug(debugFile); err != nil {
			fmt.Printf("Warning: could not enable debug logging: %v\n", err)
		}
	}
	if turnLogFile != "" {
		if tl, err := llm.NewTurnLogger(turnLogFile); err == nil {
			a.turnLogger = tl
		}
	}
	if eventLogger != nil {
		a.eventLogger = eventLogger
	}
}

// Close releases resources held by the agent
func (a *Agent) Close() {
	if a.session != nil {
		a.session.Close()
	}
	if a.turnLogger != nil {
		a.turnLogger.Close()
	}
	if a.ownsProvider {
		if closer, ok := a.provider.(interface{ Close() }); ok {
			closer.Close()
		}
	}
}

// Chat processes a single message and returns a ChatResult
// The streamer receives real-time updates during processing
func (a *Agent) Chat(ctx context.Context, input string, streamer streamers.ChatHandler) (ChatResult, error) {
	sessionAdapter := llm.NewSessionAdapter(a.session)
	orch := newOrchestrator(sessionAdapter, streamer, a.tools, a.interceptor, a.pruningManager, a.eventLogger, a.turnLogger, a.secretValues, a.compaction)
	orch.onCompaction = a.onCompaction
	orch.onSessionTurn = a.onSessionTurn
	orch.modelName = a.ModelName
	orch.sessionLogger = a.sessionLogger
	orch.sessionID = a.sessionID
	orch.taskID = a.taskID
	orch.pricingOverrides = a.pricingOverrides
	orch.budget = a.budget
	return orch.processTurn(ctx, input, false)
}

// AnswerFollowUp handles a follow-up question using the agent's existing conversation context.
// The agent answers from memory without executing any tool calls.
func (a *Agent) AnswerFollowUp(ctx context.Context, question string) (string, error) {
	prompt := fmt.Sprintf(`<QUESTION>%s</QUESTION>

Answer this question based on your previous work. Do not use any tools.
Provide a direct, factual answer wrapped in <ANSWER> tags.`, question)

	resp, err := a.session.Send(ctx, prompt)
	if err != nil {
		return "", err
	}

	// Parse the answer from the response
	content := resp.Content
	if idx := strings.Index(content, "<ANSWER>"); idx != -1 {
		content = content[idx+8:]
		if endIdx := strings.Index(content, "</ANSWER>"); endIdx != -1 {
			content = content[:endIdx]
		}
	}

	return strings.TrimSpace(content), nil
}

// GetTools returns the agent's available tools
func (a *Agent) GetTools() map[string]aitools.Tool {
	return a.tools
}

// createProvider creates the appropriate LLM provider based on config
func createProvider(ctx context.Context, modelConfig *config.Model) (llm.Provider, bool, error) {
	switch modelConfig.Provider {
	case config.ProviderOpenAI:
		return llm.NewOpenAIProvider(modelConfig.APIKey, modelConfig.BaseURL), false, nil
	case config.ProviderAnthropic:
		return llm.NewAnthropicProvider(modelConfig.APIKey, modelConfig.BaseURL), false, nil
	case config.ProviderGemini:
		provider, err := llm.NewGeminiProvider(ctx, modelConfig.APIKey, modelConfig.BaseURL)
		if err != nil {
			return nil, false, err
		}
		return provider, true, nil // Gemini provider needs to be closed
	case config.ProviderOllama:
		return llm.NewOpenAICompatibleProvider(modelConfig.BaseURL), false, nil
	default:
		return nil, false, fmt.Errorf("unknown provider: %s", modelConfig.Provider)
	}
}

// formatDatasetInfo creates a system prompt section describing available datasets
func formatDatasetInfo(datasets []aitools.DatasetInfo) string {
	if len(datasets) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("## Available Datasets\n\n")
	sb.WriteString("You have access to the following datasets. Use the dataset tools (set_dataset, dataset_sample, dataset_count) to interact with them.\n\n")

	for _, ds := range datasets {
		sb.WriteString(fmt.Sprintf("### %s\n", ds.Name))
		if ds.Description != "" {
			sb.WriteString(fmt.Sprintf("%s\n", ds.Description))
		}
		sb.WriteString(fmt.Sprintf("Current items: %d\n", ds.ItemCount))

		if len(ds.Schema) > 0 {
			sb.WriteString("Schema:\n")
			for _, field := range ds.Schema {
				req := ""
				if field.Required {
					req = " (required)"
				}
				sb.WriteString(fmt.Sprintf("  - %s: %s%s\n", field.Name, field.Type, req))
			}
		}
		sb.WriteString("\n")
	}

	return sb.String()
}

// resolveSkills builds the map of available skills for an agent from global config + agent-local skills.
func resolveSkills(agentCfg *config.Agent, cfg *config.Config) map[string]*aitools.SkillDefinition {
	result := make(map[string]*aitools.SkillDefinition)

	// Index global skills
	globalSkills := make(map[string]*config.Skill)
	for i := range cfg.Skills {
		globalSkills[cfg.Skills[i].Name] = &cfg.Skills[i]
	}

	// Resolve skill references from agent's skills list (global + plugin skills)
	for _, ref := range agentCfg.Skills {
		name := strings.TrimPrefix(ref, "skills.")
		if s, ok := globalSkills[name]; ok {
			result[name] = &aitools.SkillDefinition{
				Name:         s.Name,
				Description:  s.Description,
				Instructions: s.Instructions,
				ToolRefs:     s.Tools,
			}
		}
	}

	// Add agent-local skills (implicitly available, no need to list in skills = [...])
	for i := range agentCfg.LocalSkills {
		s := &agentCfg.LocalSkills[i]
		result[s.Name] = &aitools.SkillDefinition{
			Name:         s.Name,
			Description:  s.Description,
			Instructions: s.Instructions,
			ToolRefs:     s.Tools,
		}
	}

	return result
}
