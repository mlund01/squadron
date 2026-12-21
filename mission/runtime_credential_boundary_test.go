package mission

import (
	"context"
	missionruntime "squadron/mission/runtime"
	"strings"
	"testing"
)

func TestModelCannotSelectProtectedInputForTool(t *testing.T) {
	broker := runtimeCredentialBroker{secrets: map[string]string{"key": "private-value"}}
	for _, input := range []string{`{"token":"${secrets.key}"}`, `{"nested":{"value":"prefix ${secrets.key}"}}`} {
		result, err := broker.AuthorizeToolInput(context.Background(), missionruntime.ToolCallAuthorization{InputJSON: input})
		if err == nil || strings.Contains(result, "private-value") || strings.Contains(err.Error(), "private-value") {
			t.Fatal("model-controlled tool input exposed a protected value")
		}
	}
	const normal = `{"query":"hello"}`
	if got, err := broker.AuthorizeToolInput(context.Background(), missionruntime.ToolCallAuthorization{InputJSON: normal}); err != nil || got != normal {
		t.Fatalf("ordinary tool call changed: %q %v", got, err)
	}
}

func TestToolOutputRedactsProtectedMissionInputs(t *testing.T) {
	broker := runtimeCredentialBroker{secrets: map[string]string{"key": "mission-private-value"}}
	output := broker.SanitizeToolOutput("credential: mission-private-value")
	if strings.Contains(output, "mission-private-value") || !strings.Contains(output, "[REDACTED]") {
		t.Fatalf("protected output not redacted: %q", output)
	}
}
