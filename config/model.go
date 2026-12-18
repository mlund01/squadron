package config

import "fmt"

type Provider string

const (
	ProviderOpenAI           Provider = "openai"
	ProviderGemini           Provider = "gemini"
	ProviderAnthropic        Provider = "anthropic"
	ProviderOpenAICompatible Provider = "openai_compatible"
	// ProviderOllama remains as a source-compatible name for the OpenAI-compatible adapter.
	ProviderOllama Provider = ProviderOpenAICompatible
)

// ModelInfo describes a single registered model: the wire-name sent to the
// provider and the capability flags Squadron needs to know about.
//
// To register a new model: add an entry to SupportedModels (keyed by the
// HCL-friendly identifier the user references, e.g. `models.openai.gpt_6_2_sol`)
// with the API name and any capability flags. New capability flags should
// be added as additional fields here, not as side tables.
type ModelInfo struct {
	// APIName is the wire identifier sent in the provider's request body.
	APIName string
	// ContextWindow and MaxOutputTokens are published provider limits. Zero
	// means Squadron has not verified a limit for this older model.
	ContextWindow   int
	MaxOutputTokens int

	// Reasoning is true when the model supports native provider-side
	// reasoning (Anthropic extended thinking, OpenAI Responses reasoning,
	// Gemini ThinkingConfig). Setting `reasoning = "..."` on an agent
	// whose resolved model has this false logs a warning at startup and
	// the session runs without reasoning.
	Reasoning bool
}

// SupportedModels is the registry of every model Squadron ships built-in
// support for. Provider → HCL-friendly key → ModelInfo.
//
// HCL refs (`models.openai.gpt_6_2_sol`) resolve through this table.
// OpenAI-compatible connections keep an empty map because their HCL block
// explicitly maps stable keys to provider-specific wire model names.
var SupportedModels = map[Provider]map[string]ModelInfo{
	ProviderOpenAI: {
		// Reasoning models in the currently available GPT-6 and GPT-5 families.
		"gpt_6_3_astra": {APIName: "gpt-6.3-astra", Reasoning: true, ContextWindow: 1_050_000, MaxOutputTokens: 128_000},
		"gpt_6_2_sol":   {APIName: "gpt-6.2-sol", Reasoning: true, ContextWindow: 1_050_000, MaxOutputTokens: 128_000},
		"gpt_6_1_terra": {APIName: "gpt-6.1-terra", Reasoning: true, ContextWindow: 1_050_000, MaxOutputTokens: 128_000},
		"gpt_6_luna":    {APIName: "gpt-6-luna", Reasoning: true, ContextWindow: 1_050_000, MaxOutputTokens: 128_000},
		"gpt_5_5":       {APIName: "gpt-5.5", Reasoning: true},
		"gpt_5_5_pro":   {APIName: "gpt-5.5-pro", Reasoning: true},
		"gpt_5_4":       {APIName: "gpt-5.4", Reasoning: true},
		"gpt_5_4_mini":  {APIName: "gpt-5.4-mini", Reasoning: true},
		"gpt_5_4_nano":  {APIName: "gpt-5.4-nano", Reasoning: true},
		"gpt_5_4_pro":   {APIName: "gpt-5.4-pro", Reasoning: true},
		"gpt_5_3_codex": {APIName: "gpt-5.3-codex", Reasoning: true},
		"gpt_5_2":       {APIName: "gpt-5.2", Reasoning: true},
		// Non-reasoning chat models.
		"gpt_4_1":      {APIName: "gpt-4.1"},
		"gpt_4_1_mini": {APIName: "gpt-4.1-mini"},
		"gpt_4o":       {APIName: "gpt-4o"},
		"gpt_4o_mini":  {APIName: "gpt-4o-mini"},
	},
	ProviderGemini: {
		// Gemini 4 text models support GenerateContent, function calls, and thinking.
		"gemini_4_carbon":   {APIName: "gemini-4-carbon", Reasoning: true, ContextWindow: 1_048_576, MaxOutputTokens: 65_536},
		"gemini_4_neon":     {APIName: "gemini-4-neon", Reasoning: true, ContextWindow: 1_048_576, MaxOutputTokens: 65_536},
		"gemini_4_hydrogen": {APIName: "gemini-4-hydrogen", Reasoning: true, ContextWindow: 1_048_576, MaxOutputTokens: 65_536},
		// Stable Gemini 3.8 Flash supports the same core capabilities.
		"gemini_3_8_flash": {APIName: "gemini-3.8-flash", Reasoning: true, ContextWindow: 1_048_576, MaxOutputTokens: 65_536},
		// Gemini 2.5+ and 3.x support thinking.
		"gemini_3_1_pro_preview": {APIName: "gemini-3.1-pro-preview", Reasoning: true},
		"gemini_3_flash_preview": {APIName: "gemini-3-flash-preview", Reasoning: true},
		"gemini_2_5_flash_lite":  {APIName: "gemini-2.5-flash-lite", Reasoning: true},
	},
	ProviderAnthropic: {
		// Claude 5.x uses adaptive thinking, configured by the provider adapter.
		"claude_fable_5_2":  {APIName: "claude-fable-5-2", Reasoning: true, ContextWindow: 1_000_000, MaxOutputTokens: 128_000},
		"claude_opus_5_5":   {APIName: "claude-opus-5-5", Reasoning: true, ContextWindow: 1_000_000, MaxOutputTokens: 128_000},
		"claude_sonnet_5_5": {APIName: "claude-sonnet-5-5", Reasoning: true, ContextWindow: 1_000_000, MaxOutputTokens: 128_000},
		"claude_haiku_5_5":  {APIName: "claude-haiku-5-5", Reasoning: true, ContextWindow: 1_000_000, MaxOutputTokens: 128_000},
		// Available Claude 4.x models support extended thinking.
		"claude_opus_4_7":   {APIName: "claude-opus-4-7", Reasoning: true},
		"claude_opus_4_6":   {APIName: "claude-opus-4-6", Reasoning: true},
		"claude_opus_4_5":   {APIName: "claude-opus-4-5-20251101", Reasoning: true},
		"claude_sonnet_4_6": {APIName: "claude-sonnet-4-6", Reasoning: true},
		"claude_haiku_4_5":  {APIName: "claude-haiku-4-5-20251001", Reasoning: true},
	},
	// OpenAI-compatible models are explicitly mapped in each model_provider block.
	// Capability flags can't be inferred and aren't currently surfaced —
	// `reasoning = "..."` on an OpenAI-compatible agent is a no-op + warning.
	ProviderOllama: {},
}

// RetiredModelReplacements provides actionable errors for built-in model keys
// whose provider endpoints have shut down or now route to a different model.
var RetiredModelReplacements = map[Provider]map[string]string{
	ProviderOpenAI: {
		"gpt_5": "gpt_6_2_sol", "gpt_5_mini": "gpt_6_1_terra", "gpt_5_nano": "gpt_6_luna",
		"o3": "gpt_6_2_sol", "o4_mini": "gpt_6_1_terra", "o3_mini": "gpt_6_luna",
		"gpt_4_1_nano": "gpt_6_luna", "gpt_4_turbo": "gpt_6_2_sol", "o1": "gpt_6_2_sol",
	},
	ProviderGemini: {
		"gemini_3_1_flash_lite_preview": "gemini_3_8_flash",
		"gemini_2_5_pro":                "gemini_3_8_flash", "gemini_2_5_flash": "gemini_3_8_flash",
		"gemini_2_0_flash": "gemini_3_8_flash", "gemini_2_0_flash_lite": "gemini_3_8_flash",
		"gemini_2_0_flash_exp": "gemini_3_8_flash",
	},
	ProviderAnthropic: {
		"claude_sonnet_4_5": "claude_sonnet_5_5", "claude_sonnet_4": "claude_sonnet_5_5",
		"claude_opus_4": "claude_opus_5_5",
	},
}

// BuildPricingOverrides builds a map of API model name → pricing from all
// model configs. Only includes models that have explicit pricing blocks.
func BuildPricingOverrides(models []Model) map[string]*ModelPricingConfig {
	overrides := make(map[string]*ModelPricingConfig)
	for _, m := range models {
		if m.Pricing == nil {
			continue
		}
		available := m.AvailableModels()
		for hclName, pc := range m.Pricing {
			if apiName, ok := available[hclName]; ok {
				overrides[apiName] = pc
			} else {
				overrides[hclName] = pc
			}
		}
	}
	return overrides
}

type Model struct {
	Name          string                         `hcl:"name,label"`
	Provider      Provider                       `hcl:"provider"`
	Aliases       map[string]string              `hcl:"-"` // HCL key → API model name (parsed manually)
	APIKey        string                         `hcl:"api_key,optional"`
	BaseURL       string                         `hcl:"base_url,optional"`
	PromptCaching *bool                          `hcl:"prompt_caching,optional"`
	Pricing       map[string]*ModelPricingConfig `json:"-"` // model name → pricing override
	Restricted    bool                           `hcl:"-"`  // true when HCL explicitly supplied models
}

// AvailableModels returns all HCL keys available for this provider mapped to
// their API name. Combines built-in SupportedModels entries with any user
// Aliases (the Aliases map wins on conflict).
func (m *Model) AvailableModels() map[string]string {
	result := make(map[string]string)
	if !m.Restricted {
		if supported, ok := SupportedModels[m.Provider]; ok {
			for key, info := range supported {
				result[key] = info.APIName
			}
		}
	}
	for key, apiName := range m.Aliases {
		result[key] = apiName
	}
	return result
}

// ModelInfoByAPIName looks up the registered ModelInfo for a given API name
// on this model's provider. Returns ok=false if the API name isn't registered
// (e.g. a mapped OpenAI-compatible model). Linear scan; the registry is small and
// this is only called at agent construction.
func (m *Model) ModelInfoByAPIName(apiName string) (ModelInfo, bool) {
	if supported, ok := SupportedModels[m.Provider]; ok {
		for _, info := range supported {
			if info.APIName == apiName {
				return info, true
			}
		}
	}
	return ModelInfo{}, false
}

// ModelPricingConfig holds per-million-token cost overrides for a model.
type ModelPricingConfig struct {
	Input      float64 `hcl:"input"`
	Output     float64 `hcl:"output"`
	CacheRead  float64 `hcl:"cache_read,optional"`
	CacheWrite float64 `hcl:"cache_write,optional"`
}

// IsPromptCachingEnabled returns whether prompt caching is enabled (defaults to true).
func (m *Model) IsPromptCachingEnabled() bool {
	if m.PromptCaching == nil {
		return true
	}
	return *m.PromptCaching
}

func (m *Model) Validate() error {
	if _, ok := SupportedModels[m.Provider]; !ok {
		return fmt.Errorf("unsupported provider '%s'", m.Provider)
	}

	if m.Provider == ProviderOpenAICompatible {
		if m.BaseURL == "" {
			return fmt.Errorf("base_url is required for provider '%s'", m.Provider)
		}
		if len(m.Aliases) == 0 {
			return fmt.Errorf("models are required for provider '%s' — define mappings like: models = { llama_3 = \"llama3:latest\" }", m.Provider)
		}
		return nil
	}

	if m.APIKey == "" {
		return fmt.Errorf("api_key is required for provider '%s'", m.Provider)
	}

	return nil
}

func getKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
