package agent

import (
	"strings"
	"testing"
)

func TestModelCannotInjectSecretsIntoToolArguments(t *testing.T) {
	injector := newSecretInjector(map[string]string{"token": "protected-value"})
	input := `{"value":"${secrets.token}"}`
	result, err := injector.Inject(input)
	if err == nil || strings.Contains(result, "protected-value") || strings.Contains(err.Error(), "protected-value") {
		t.Fatal("protected value exposed through tool arguments")
	}
	if result, err := injector.Inject(`{"value":"ok"}`); err != nil || result != `{"value":"ok"}` {
		t.Fatal("ordinary input rejected")
	}
}

func TestToolOutputRedactsKnownProtectedValues(t *testing.T) {
	injector := newSecretInjector(map[string]string{"token": "agent-private-value"})
	output := injector.Sanitize("response: agent-private-value")
	if strings.Contains(output, "agent-private-value") || !strings.Contains(output, "[REDACTED]") {
		t.Fatalf("protected output not redacted: %q", output)
	}
}
