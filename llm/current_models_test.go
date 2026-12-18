package llm

import (
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"google.golang.org/genai"
)

func TestAnthropicThinkingModeByModel(t *testing.T) {
	for _, model := range []string{"claude-fable-5-2", "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"} {
		params := anthropic.MessageNewParams{MaxTokens: 8192}
		configureAnthropicThinking(&params, &ChatRequest{Model: model, Reasoning: ReasoningHigh})
		if params.Thinking.OfAdaptive == nil || params.Thinking.OfEnabled != nil {
			t.Errorf("%s should use adaptive thinking, got %#v", model, params.Thinking)
		}
		if params.OutputConfig.Effort != anthropic.OutputConfigEffortHigh {
			t.Errorf("%s effort = %q", model, params.OutputConfig.Effort)
		}
	}
	params := anthropic.MessageNewParams{MaxTokens: 8192}
	configureAnthropicThinking(&params, &ChatRequest{Model: "claude-haiku-4-5-20251001", Reasoning: ReasoningHigh})
	if params.Thinking.OfEnabled == nil || params.Thinking.OfAdaptive != nil || params.MaxTokens <= 8192 {
		t.Fatalf("legacy model should retain manual thinking and raise max tokens: %#v", params)
	}
}

func TestClaudeHaikuLongContextPricing(t *testing.T) {
	pricing := GetDefaultPricing("claude-haiku-5-5")
	short := ComputeTurnCost(pricing, 99_000, 1_000, 0, 0)
	long := ComputeTurnCost(pricing, 100_001, 1_000, 0, 0)
	if short.InputCost >= long.InputCost || long.OutputCost != 0.0025 {
		t.Fatalf("long-context tier not applied: short=%+v long=%+v", short, long)
	}
}

func TestGeminiThinkingModeByModel(t *testing.T) {
	provider := &GeminiProvider{}
	for _, model := range []string{"gemini-3.8-flash", "gemini-4-hydrogen", "gemini-4-neon", "gemini-4-carbon"} {
		newConfig := provider.buildConfig(&ChatRequest{Model: model, Reasoning: ReasoningHigh}, nil)
		if newConfig.ThinkingConfig == nil || newConfig.ThinkingConfig.ThinkingLevel != genai.ThinkingLevelHigh || newConfig.ThinkingConfig.ThinkingBudget != nil {
			t.Fatalf("%s should use thinking level: %+v", model, newConfig.ThinkingConfig)
		}
	}
	legacyConfig := provider.buildConfig(&ChatRequest{Model: "gemini-2.5-flash-lite", Reasoning: ReasoningHigh}, nil)
	if legacyConfig.ThinkingConfig == nil || legacyConfig.ThinkingConfig.ThinkingBudget == nil || legacyConfig.ThinkingConfig.ThinkingLevel != "" {
		t.Fatalf("Gemini 2.5 should use thinking budget: %+v", legacyConfig.ThinkingConfig)
	}
}

func TestCurrentModelCacheReadPricing(t *testing.T) {
	for model, want := range map[string]float64{
		"claude-fable-5-2": 0.2, "claude-opus-5-5": 0.2, "claude-sonnet-5-5": 0.1,
		"gemini-4-carbon": 0.2, "gemini-4-neon": 0.15, "gemini-4-hydrogen": 0.075,
	} {
		if got := GetDefaultPricing(model); got == nil || got.CacheRead != want {
			t.Errorf("%s cache read price = %+v, want %v", model, got, want)
		}
	}
}

func TestGeminiFlashPublishedPriceChange(t *testing.T) {
	december := defaultPricingAt("gemini-3.8-flash", time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC))
	january := defaultPricingAt("gemini-3.8-flash", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if december.Input != 0.75 || december.Output != 3.75 || january.Input != 1.5 || january.Output != 7.5 {
		t.Fatalf("unexpected Gemini 3.8 rates: December=%+v January=%+v", december, january)
	}
}
