package config_test

import (
	"os"
	"squadron/aitools"
	"squadron/config"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Agent", func() {

	Describe("builtin tool wiring", func() {
		It("registers builtins.utils.current_time and resolves it to CurrentTimeTool", func() {
			Expect(config.IsBuiltinTool("builtins.utils.current_time")).To(BeTrue())
			Expect(config.BuiltinTools["utils"]).To(ContainElement("current_time"))

			tool := config.GetBuiltinTool("builtins.utils.current_time", nil, nil, nil)
			Expect(tool).NotTo(BeNil())
			Expect(tool).To(BeAssignableToTypeOf(&aitools.CurrentTimeTool{}))
			Expect(tool.ToolName()).To(Equal("current_time"))
		})

		It("loads an agent whose tools include builtins.utils.current_time and builds the tools map", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "clock" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Concise"
  role        = "Time teller"
  tools       = [builtins.utils.current_time]
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents).To(HaveLen(1))
			Expect(cfg.Agents[0].Tools).To(ConsistOf("builtins.utils.current_time"))

			tools := config.BuildToolsMap(cfg.Agents[0].Tools, nil, nil, nil, nil, nil, nil)
			Expect(tools).To(HaveKey("builtins.utils.current_time"))
			Expect(tools["builtins.utils.current_time"]).To(BeAssignableToTypeOf(&aitools.CurrentTimeTool{}))
		})
	})

	Describe("parsing", func() {
		It("parses an explicit managed-agent memory policy", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "helper" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Helpful"
  memory {
    mode           = "persistent"
    scope          = "owner"
    retention_days = 30
  }
}
`
			_, path := writeFixture("agent.hcl", hcl)
			cfg, err := config.LoadFile(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Validate()).To(Succeed())
			Expect(cfg.Agents[0].Memory).To(Equal(&config.AgentMemoryPolicy{Mode: "persistent", Scope: "owner", RetentionDays: 30}))
		})

		It("rejects unsafe managed-agent memory policies", func() {
			for _, policy := range []config.AgentMemoryPolicy{
				{Mode: "persistent", RetentionDays: 30},
				{Mode: "persistent", Scope: "owner"},
				{Mode: "session", RetentionDays: 0},
				{Mode: "disabled", Scope: "owner"},
				{Mode: "unknown"},
			} {
				Expect(policy.Validate()).NotTo(Succeed())
			}
		})

		It("retains the exact source from the loaded file even after disk changes", func() {
			rawAgent := `agent "helper" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Helpful" # original comment
}`
			_, path := writeFixture("agents.hcl", minimalVarsHCL()+minimalModelHCL()+"\n"+rawAgent)
			cfg, err := config.LoadFile(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents[0].Source).NotTo(BeNil())
			Expect(cfg.Agents[0].Source.Path).To(Equal("agents.hcl"))
			Expect(cfg.Agents[0].Source.Content).To(Equal(rawAgent))
			Expect(cfg.Agents[0].Source.FileRevision).To(HaveLen(64))
			Expect(os.WriteFile(path, []byte("# edited after config load"), 0600)).To(Succeed())
			Expect(cfg.Agents[0].Source.Content).To(Equal(rawAgent))
		})

		It("parses an agent with model reference and internal tools", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "helper" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Friendly and precise"
  tools       = [builtins.http.get, builtins.http.post]
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents).To(HaveLen(1))
			Expect(cfg.Agents[0].Name).To(Equal("helper"))
			Expect(cfg.Agents[0].Model).To(Equal("claude_sonnet_4_6"))
			Expect(cfg.Agents[0].Personality).To(Equal("Friendly and precise"))
			Expect(cfg.Agents[0].Tools).To(ConsistOf("builtins.http.get", "builtins.http.post"))
		})

		It("parses the agent role", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "helper" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Friendly"
  role        = "Answers product questions"
  tools       = [builtins.http.get]
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents).To(HaveLen(1))
			Expect(cfg.Agents[0].Personality).To(Equal("Friendly"))
			Expect(cfg.Agents[0].Role).To(Equal("Answers product questions"))
		})

		It("parses an agent with pruning block", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "pruned" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Efficient"
  tools       = [builtins.http.get]
  pruning {
    prune_on = 20
    prune_to = 10
  }
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents[0].Pruning).NotTo(BeNil())
			Expect(cfg.Agents[0].GetPruneOn()).To(Equal(20))
			Expect(cfg.Agents[0].GetPruneTo()).To(Equal(10))
		})

		It("parses an agent with compaction block", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "compacted" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Concise"
  compaction {
    token_limit    = 5000
    turn_retention = 3
  }
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents[0].Compaction).NotTo(BeNil())
			Expect(cfg.Agents[0].Compaction.TokenLimit).To(Equal(5000))
			Expect(cfg.Agents[0].Compaction.TurnRetention).To(Equal(3))
		})

		It("parses an agent with no tools", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "toolless" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Thoughtful"
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents[0].Tools).To(BeEmpty())
		})

		It("defaults pruning accessors to 0 when no pruning block", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "no_pruning" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Simple"
  tools       = [builtins.http.get]
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents[0].Pruning).To(BeNil())
			Expect(cfg.Agents[0].GetPruneOn()).To(Equal(0))
			Expect(cfg.Agents[0].GetPruneTo()).To(Equal(0))
		})

		It("parses an agent with tool_response block", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "limited" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Careful"
  tools       = [builtins.http.get]
  tool_response {
    max_tokens = 8000
  }
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents[0].ToolResponse).NotTo(BeNil())
			Expect(cfg.Agents[0].ToolResponse.MaxTokens).To(Equal(8000))
			Expect(cfg.Agents[0].GetToolResponseMaxBytes()).To(Equal(8000 * 4))
		})

		It("defaults tool response to 16000 tokens when no block", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "default_limits" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Simple"
  tools       = [builtins.http.get]
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents[0].ToolResponse).To(BeNil())
			Expect(cfg.Agents[0].GetToolResponseMaxBytes()).To(Equal(16000 * 4))
		})

		It("clamps tool response to hard max", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "huge_limit" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Greedy"
  tools       = [builtins.http.get]
  tool_response {
    max_tokens = 999999
  }
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadFile(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents[0].GetToolResponseMaxBytes()).To(Equal(64000 * 4))
		})
	})

	Describe("Validate (tool references via Config.Validate)", func() {
		It("accepts agent with valid internal plugin tool references", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "valid_tools" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "Helper"
  tools       = [builtins.http.get, builtins.http.post, builtins.http.put]
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadAndValidate(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents[0].Tools).To(HaveLen(3))
		})

		It("accepts all HTTP plugin tools", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "http_all" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "API master"
  tools       = [builtins.http.get, builtins.http.post, builtins.http.put, builtins.http.patch, builtins.http.delete]
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadAndValidate(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents[0].Tools).To(HaveLen(5))
		})

		It("accepts builtins.http.all reference", func() {
			hcl := minimalVarsHCL() + minimalModelHCL() + `
agent "all_http" {
  model       = models.anthropic.claude_sonnet_4_6
  personality = "HTTP master"
  tools       = [builtins.http.all]
}
`
			_, f := writeFixture("config.hcl", hcl)
			cfg, err := config.LoadAndValidate(f)
			Expect(err).NotTo(HaveOccurred())
			Expect(cfg.Agents[0].Tools).To(ContainElement("builtins.http.all"))
		})
	})

	Describe("ResolveModel", func() {
		It("resolves model key to the correct provider and model", func() {
			agent := config.Agent{Model: "claude_sonnet_4_6"}
			models := []config.Model{
				{
					Name:     "anthropic",
					Provider: config.ProviderAnthropic,
					APIKey:   "k",
				},
			}
			m, actualModel, err := agent.ResolveModel(models)
			Expect(err).NotTo(HaveOccurred())
			Expect(m.Name).To(Equal("anthropic"))
			Expect(actualModel).To(Equal("claude-sonnet-4-6"))
		})

		It("returns error for unknown model key", func() {
			agent := config.Agent{Model: "nonexistent"}
			models := []config.Model{
				{
					Name:     "anthropic",
					Provider: config.ProviderAnthropic,
					APIKey:   "k",
				},
			}
			_, _, err := agent.ResolveModel(models)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("nonexistent"))
		})
	})
})
