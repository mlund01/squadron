package config_test

import (
	"squadron/config"
	"squadron/config/runtimemodels"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Model", func() {

	Describe("parsing", func() {
		It("resolves the current stable provider model keys", func() {
			runtimemodels.Replace(map[string]runtimemodels.Connection{
				"openai":    {Provider: "openai", APIKey: "test-key"},
				"anthropic": {Provider: "anthropic", APIKey: "test-key"},
				"gemini":    {Provider: "gemini", APIKey: "test-key"},
			})
			DeferCleanup(func() { runtimemodels.Replace(nil) })
			_, f := writeFixture("config.hcl", `
model_provider "openai" { models = ["gpt_6_2_sol"] }
model_provider "anthropic" { models = ["claude_haiku_5_5"] }
model_provider "gemini" { models = ["gemini_3_8_flash", "gemini_4_hydrogen"] }
storage { backend = "sqlite" }
`)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Models).To(HaveLen(3))
			Expect(cfg.Models[0].AvailableModels()["gpt_6_2_sol"]).To(Equal("gpt-6.2-sol"))
			Expect(cfg.Models[1].AvailableModels()["claude_haiku_5_5"]).To(Equal("claude-haiku-5-5"))
			Expect(cfg.Models[2].AvailableModels()["gemini_3_8_flash"]).To(Equal("gemini-3.8-flash"))
			Expect(cfg.Models[2].AvailableModels()["gemini_4_hydrogen"]).To(Equal("gemini-4-hydrogen"))
		})

		It("rejects retired built-in keys with a replacement", func() {
			runtimemodels.Replace(map[string]runtimemodels.Connection{"openai": {Provider: "openai", APIKey: "test-key"}})
			DeferCleanup(func() { runtimemodels.Replace(nil) })
			_, f := writeFixture("config.hcl", `
model_provider "openai" { models = ["gpt_5"] }
storage { backend = "sqlite" }
`)
			_, err := config.LoadFile(f)
			Expect(err).To(MatchError(ContainSubstring(`model "gpt_5" is retired for provider "openai"; use "gpt_6_2_sol"`)))
		})

		It("reserves explicit mappings for OpenAI-compatible connections", func() {
			runtimemodels.Replace(map[string]runtimemodels.Connection{"openai": {Provider: "openai", APIKey: "test-key"}})
			DeferCleanup(func() { runtimemodels.Replace(nil) })
			_, f := writeFixture("config.hcl", `
model_provider "openai" { models = { old = "gpt-5" } }
storage { backend = "sqlite" }
`)
			_, err := config.LoadFile(f)
			Expect(err).To(MatchError(ContainSubstring("key-to-model mappings are only for OpenAI-compatible connections")))
		})

		It("parses a model_provider allow-list from its Command Center connection", func() {
			runtimemodels.Replace(map[string]runtimemodels.Connection{"anthropic": {Provider: "anthropic", APIKey: "runtime-key", PromptCaching: true}})
			DeferCleanup(func() { runtimemodels.Replace(nil) })
			hcl := `
model_provider "anthropic" {
  models = ["claude_haiku_4_5"]
}
storage { backend = "sqlite" }
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Models).To(HaveLen(1))
			Expect(cfg.Models[0].APIKey).To(Equal("runtime-key"))
			Expect(cfg.Models[0].AvailableModels()).To(Equal(map[string]string{"claude_haiku_4_5": "claude-haiku-4-5-20251001"}))
		})

		It("parses explicit model mappings for OpenAI-compatible connections", func() {
			runtimemodels.Replace(map[string]runtimemodels.Connection{"local": {Provider: "openai_compatible", BaseURL: "http://localhost:11434/v1"}})
			DeferCleanup(func() { runtimemodels.Replace(nil) })
			hcl := `
model_provider "local" {
  models = { llama_3 = "llama3:70b" }
}
storage { backend = "sqlite" }
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Models[0].AvailableModels()).To(Equal(map[string]string{"llama_3": "llama3:70b"}))
		})

		It("parses a model with valid provider and models", func() {
			hcl := minimalVarsHCL() + `
model "anthropic" {
  provider       = "anthropic"
  api_key        = vars.test_api_key
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Models).To(HaveLen(1))
			Expect(cfg.Models[0].Name).To(Equal("anthropic"))
			Expect(cfg.Models[0].Provider).To(Equal(config.ProviderAnthropic))
			Expect(cfg.Models[0].APIKey).To(Equal("test-key-123"))
		})

		It("parses models for all three providers", func() {
			hcl := `
variable "key" { default = "k" }
model "openai" {
  provider       = "openai"
  api_key        = vars.key
}
model "gemini" {
  provider       = "gemini"
  api_key        = vars.key
}
model "anthropic" {
  provider       = "anthropic"
  api_key        = vars.key
}
storage {
  backend = "sqlite"
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Models).To(HaveLen(3))
		})

		It("resolves api_key from variable reference", func() {
			hcl := `
variable "mykey" { default = "resolved-key" }
model "test" {
  provider       = "openai"
  api_key        = vars.mykey
}
storage {
  backend = "sqlite"
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Models[0].APIKey).To(Equal("resolved-key"))
		})
	})

	Describe("ollama parsing", func() {
		It("parses an ollama model block with aliases and base_url", func() {
			hcl := `
variable "unused" { default = "x" }
model "local" {
  provider = "ollama"
  base_url = "http://localhost:11434/v1"
  aliases = {
    gemma4 = "gemma4"
  }
}
storage {
  backend = "sqlite"
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Models).To(HaveLen(1))
			Expect(cfg.Models[0].Name).To(Equal("local"))
			Expect(cfg.Models[0].Provider).To(Equal(config.ProviderOllama))
			Expect(cfg.Models[0].BaseURL).To(Equal("http://localhost:11434/v1"))
			Expect(cfg.Models[0].APIKey).To(Equal(""))
			Expect(cfg.Models[0].Aliases).To(HaveKeyWithValue("gemma4", "gemma4"))
		})

		It("parses ollama aliases with colon model names", func() {
			hcl := `
variable "unused" { default = "x" }
model "local" {
  provider = "ollama"
  base_url = "http://localhost:11434/v1"
  aliases = {
    gemma4_26b = "gemma4:26b"
    nemotron   = "nemotron-cascade-2:30b"
  }
}
storage {
  backend = "sqlite"
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Models[0].Aliases).To(HaveKeyWithValue("gemma4_26b", "gemma4:26b"))
			Expect(cfg.Models[0].Aliases).To(HaveKeyWithValue("nemotron", "nemotron-cascade-2:30b"))
		})
	})

	Describe("Validate", func() {
		It("rejects unsupported provider", func() {
			hcl := minimalVarsHCL() + `
model "bad" {
  provider       = "llama"
  api_key        = vars.test_api_key
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			err = cfg.Validate()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("unsupported provider"))
		})

		It("accepts cloud provider", func() {
			m := config.Model{
				Name:     "openai",
				Provider: config.ProviderOpenAI,
				APIKey:   "k",
			}
			Expect(m.Validate()).To(Succeed())
		})

		It("accepts ollama provider with aliases and base_url", func() {
			m := config.Model{
				Name:     "local",
				Provider: config.ProviderOllama,
				Aliases:  map[string]string{"gemma4": "gemma4", "nemotron": "nemotron-cascade-2:30b"},
				BaseURL:  "http://localhost:11434/v1",
			}
			Expect(m.Validate()).To(Succeed())
		})

		It("rejects ollama provider without base_url", func() {
			m := config.Model{
				Name:     "local",
				Provider: config.ProviderOllama,
				Aliases:  map[string]string{"gemma4": "gemma4"},
			}
			err := m.Validate()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("base_url is required"))
		})

		It("rejects ollama provider without aliases", func() {
			m := config.Model{
				Name:     "local",
				Provider: config.ProviderOllama,
				BaseURL:  "http://localhost:11434/v1",
			}
			err := m.Validate()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("models are required"))
		})

		It("rejects cloud provider without api_key", func() {
			m := config.Model{
				Name:     "openai",
				Provider: config.ProviderOpenAI,
			}
			err := m.Validate()
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("api_key is required"))
		})
	})

	Describe("AvailableModels", func() {
		It("returns all supported models for cloud providers", func() {
			m := config.Model{
				Name:     "openai",
				Provider: config.ProviderOpenAI,
				APIKey:   "k",
			}
			available := m.AvailableModels()
			Expect(available).To(HaveKey("gpt_4o"))
			Expect(available).To(HaveKey("gpt_6_2_sol"))
			Expect(available["gpt_4o"]).To(Equal("gpt-4o"))
		})

		It("returns aliases for ollama provider", func() {
			m := config.Model{
				Name:     "ollama",
				Provider: config.ProviderOllama,
				BaseURL:  "http://localhost:11434/v1",
				Aliases: map[string]string{
					"gemma4_26b": "gemma4:26b",
					"nemotron":   "nemotron-cascade-2:30b",
				},
			}
			available := m.AvailableModels()
			Expect(available).To(HaveLen(2))
			Expect(available["gemma4_26b"]).To(Equal("gemma4:26b"))
			Expect(available["nemotron"]).To(Equal("nemotron-cascade-2:30b"))
		})

		It("aliases override internal mappings", func() {
			m := config.Model{
				Name:     "anthropic",
				Provider: config.ProviderAnthropic,
				APIKey:   "k",
				Aliases: map[string]string{
					"claude_sonnet_4_6": "my-custom-sonnet",
				},
			}
			available := m.AvailableModels()
			Expect(available["claude_sonnet_4_6"]).To(Equal("my-custom-sonnet"))
		})
	})

	Describe("ResolveModel with aliases", func() {
		It("resolves agent model through aliases", func() {
			models := []config.Model{
				{
					Name:     "ollama",
					Provider: config.ProviderOllama,
					BaseURL:  "http://localhost:11434/v1",
					Aliases:  map[string]string{"gemma4_26b": "gemma4:26b"},
				},
			}
			a := config.Agent{Model: "gemma4_26b"}
			m, apiName, err := a.ResolveModel(models)
			Expect(err).NotTo(HaveOccurred())
			Expect(m.Name).To(Equal("ollama"))
			Expect(apiName).To(Equal("gemma4:26b"))
		})

		It("resolves cloud model from internal map", func() {
			models := []config.Model{
				{
					Name:     "openai",
					Provider: config.ProviderOpenAI,
					APIKey:   "k",
				},
			}
			a := config.Agent{Model: "gpt_4o"}
			m, apiName, err := a.ResolveModel(models)
			Expect(err).NotTo(HaveOccurred())
			Expect(m.Name).To(Equal("openai"))
			Expect(apiName).To(Equal("gpt-4o"))
		})

		It("fails for unknown model key", func() {
			models := []config.Model{
				{
					Name:     "openai",
					Provider: config.ProviderOpenAI,
					APIKey:   "k",
				},
			}
			a := config.Agent{Model: "nonexistent"}
			_, _, err := a.ResolveModel(models)
			Expect(err).To(HaveOccurred())
		})
	})
})
