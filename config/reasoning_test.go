package config

import "testing"

func TestNormalizeReasoning(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", "", false},
		{"low", "low", false},
		{"medium", "medium", false},
		{"high", "high", false},
		{"LOW", "low", false},
		{"  High  ", "high", false},
		{"extreme", "", true},
		{"none", "", true},
		{"off", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeReasoning(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("NormalizeReasoning(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeReasoning(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestModelSupportsReasoning_FromRegistry exercises the registry-backed
// capability lookup. Adding a new model to SupportedModels with
// Reasoning: true is the only step needed for it to be picked up — there's
// no separate prefix list to keep in sync.
func TestModelSupportsReasoning_FromRegistry(t *testing.T) {
	cases := []struct {
		provider Provider
		apiName  string
		want     bool
	}{
		// Anthropic — Claude 4 family is reasoning-capable, 3.x is not.
		{ProviderAnthropic, "claude-opus-4-7", true},
		{ProviderAnthropic, "claude-sonnet-4-6", true},
		{ProviderAnthropic, "claude-haiku-4-5-20251001", true},
		{ProviderAnthropic, "claude-3-5-sonnet-20241022", false},
		{ProviderAnthropic, "claude-3-5-haiku-20241022", false},
		// Current GPT-6 and supported GPT-5 models expose reasoning.
		{ProviderOpenAI, "gpt-6.3-astra", true},
		{ProviderOpenAI, "gpt-6.2-sol", true},
		{ProviderOpenAI, "gpt-6-luna", true},
		{ProviderOpenAI, "gpt-5.5-pro", true},
		{ProviderOpenAI, "gpt-5", false},
		{ProviderOpenAI, "o1", false},
		{ProviderOpenAI, "o1-mini", false},
		{ProviderOpenAI, "gpt-4o", false},
		{ProviderOpenAI, "gpt-4.1", false},
		// Current Gemini models expose thinking; retired models do not resolve.
		{ProviderGemini, "gemini-4-neon", true},
		{ProviderGemini, "gemini-3.8-flash", true},
		{ProviderGemini, "gemini-3.1-pro-preview", true},
		{ProviderGemini, "gemini-2.5-pro", false},
		{ProviderGemini, "gemini-2.0-flash", false},
		{ProviderGemini, "gemini-1.5-pro", false},
		// Ollama — empty registry, every lookup is false.
		{ProviderOllama, "deepseek-r1", false},
		{ProviderOllama, "qwen3", false},
		// Unknown API name on a known provider — false (not registered).
		{ProviderAnthropic, "claude-7-imaginary", false},
	}
	for _, tc := range cases {
		m := &Model{Provider: tc.provider}
		if got := ModelSupportsReasoning(m, tc.apiName); got != tc.want {
			t.Errorf("ModelSupportsReasoning(%v, %q) = %v, want %v", tc.provider, tc.apiName, got, tc.want)
		}
	}
}

// TestModelInfoByAPIName_RegistryConsistency catches drift between the
// SupportedModels keys and their registered API names — every entry must be
// findable via reverse-lookup, since that's how capability checks resolve.
func TestModelInfoByAPIName_RegistryConsistency(t *testing.T) {
	for provider, models := range SupportedModels {
		m := &Model{Provider: provider}
		for hclKey, info := range models {
			got, ok := m.ModelInfoByAPIName(info.APIName)
			if !ok {
				t.Errorf("%s/%s: API name %q not findable via ModelInfoByAPIName", provider, hclKey, info.APIName)
				continue
			}
			if got.APIName != info.APIName {
				t.Errorf("%s/%s: reverse lookup APIName = %q, want %q", provider, hclKey, got.APIName, info.APIName)
			}
			if got.Reasoning != info.Reasoning {
				t.Errorf("%s/%s: reverse lookup Reasoning = %v, want %v", provider, hclKey, got.Reasoning, info.Reasoning)
			}
		}
	}
}

func TestCurrentModelLimits(t *testing.T) {
	cases := []struct {
		provider Provider
		key      string
		context  int
		output   int
	}{
		{ProviderOpenAI, "gpt_6_2_sol", 1_050_000, 128_000},
		{ProviderAnthropic, "claude_haiku_5_5", 1_000_000, 128_000},
		{ProviderGemini, "gemini_4_hydrogen", 1_048_576, 65_536},
		{ProviderGemini, "gemini_3_8_flash", 1_048_576, 65_536},
	}
	for _, tc := range cases {
		info := SupportedModels[tc.provider][tc.key]
		if info.ContextWindow != tc.context || info.MaxOutputTokens != tc.output {
			t.Errorf("%s/%s limits = %d/%d, want %d/%d", tc.provider, tc.key, info.ContextWindow, info.MaxOutputTokens, tc.context, tc.output)
		}
	}
}
