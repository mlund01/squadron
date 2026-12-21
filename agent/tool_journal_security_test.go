package agent

import (
	"context"
	"errors"
	"squadron/aitools"
	"squadron/llm"
	"squadron/store"
	"testing"
	"time"
)

type failingToolJournal struct {
	SessionLogger
	failStart, failComplete bool
}

func (*failingToolJournal) AppendStructuredMessage(string, string, string, []store.MessagePart, time.Time, time.Time) error {
	return nil
}
func (j *failingToolJournal) StartToolCall(string, string, string, string, string) (string, error) {
	if j.failStart {
		return "", errors.New("journal unavailable")
	}
	return "record", nil
}
func (j *failingToolJournal) CompleteToolCall(string, string) error {
	if j.failComplete {
		return errors.New("journal unavailable")
	}
	return nil
}

type journalTestTool struct{ calls int }

func (*journalTestTool) ToolName() string        { return "lookup" }
func (*journalTestTool) ToolDescription() string { return "lookup" }
func (*journalTestTool) ToolPayloadSchema() aitools.Schema {
	return aitools.Schema{Type: aitools.TypeObject}
}
func (tool *journalTestTool) Call(context.Context, string) string { tool.calls++; return "ok" }

func TestOrchestratorStopsWhenToolJournalFails(t *testing.T) {
	for _, test := range []struct {
		name            string
		start, complete bool
		wantCalls       int
	}{
		{name: "before execution", start: true, wantCalls: 0},
		{name: "after execution", complete: true, wantCalls: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			session := &fakeSession{responses: []*llm.ChatResponse{toolUseResponse("call", "lookup", `{}`, "tool_use")}}
			tool := &journalTestTool{}
			orchestrator := newTestOrchestrator(session, &mockStreamer{})
			orchestrator.tools["lookup"] = tool
			orchestrator.sessionLogger = &failingToolJournal{failStart: test.start, failComplete: test.complete}
			orchestrator.sessionID = "session"
			if _, err := orchestrator.processTurn(context.Background(), "go", false); err == nil {
				t.Fatal("journal failure was ignored")
			}
			if tool.calls != test.wantCalls {
				t.Fatalf("tool calls = %d, want %d", tool.calls, test.wantCalls)
			}
			if len(session.toolResults) != 0 {
				t.Fatal("tool result was sent to model despite a journal failure")
			}
		})
	}
}
