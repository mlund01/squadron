package store

import (
	"encoding/json"
	"squadron/config/runtimevars"
	"time"
)

// redactingSessionStore is a defense-in-depth boundary for text persisted as
// conversation messages and tool calls. Protocol identifiers and binary
// provider signatures remain unchanged so sessions can be resumed.
type redactingSessionStore struct{ SessionStore }

func redactSessionString(value string) (string, error) {
	if json.Valid([]byte(value)) {
		safe, err := runtimevars.RedactJSON([]byte(value))
		if err != nil {
			return "", err
		}
		return string(safe), nil
	}
	return runtimevars.Redact(value), nil
}

func (s *redactingSessionStore) AppendMessage(sessionID, role, content string, createdAt, completedAt time.Time) error {
	safe, err := redactSessionString(content)
	if err != nil {
		return err
	}
	return s.SessionStore.AppendMessage(sessionID, role, safe, createdAt, completedAt)
}
func (s *redactingSessionStore) AppendStructuredMessage(sessionID, role, content string, parts []MessagePart, createdAt, completedAt time.Time) error {
	safeContent, err := redactSessionString(content)
	if err != nil {
		return err
	}
	safe := append([]MessagePart(nil), parts...)
	for i := range safe {
		if safe[i].Text, err = redactSessionString(safe[i].Text); err != nil {
			return err
		}
		if safe[i].ToolInputJSON, err = redactSessionString(safe[i].ToolInputJSON); err != nil {
			return err
		}
		if safe[i].ProviderDataJSON, err = redactSessionString(safe[i].ProviderDataJSON); err != nil {
			return err
		}
		if safe[i].DocumentFilename, err = redactSessionString(safe[i].DocumentFilename); err != nil {
			return err
		}
	}
	return s.SessionStore.AppendStructuredMessage(sessionID, role, safeContent, safe, createdAt, completedAt)
}
func (s *redactingSessionStore) StoreToolResult(taskID, sessionID, toolCallID, toolName, input, output string, startedAt, finishedAt time.Time) error {
	safeInput, err := redactSessionString(input)
	if err != nil {
		return err
	}
	safeOutput, err := redactSessionString(output)
	if err != nil {
		return err
	}
	return s.SessionStore.StoreToolResult(taskID, sessionID, toolCallID, toolName, safeInput, safeOutput, startedAt, finishedAt)
}
func (s *redactingSessionStore) StartToolCall(taskID, sessionID, toolCallID, toolName, input string) (string, error) {
	safe, err := redactSessionString(input)
	if err != nil {
		return "", err
	}
	return s.SessionStore.StartToolCall(taskID, sessionID, toolCallID, toolName, safe)
}
func (s *redactingSessionStore) CompleteToolCall(id, output string) error {
	safe, err := redactSessionString(output)
	if err != nil {
		return err
	}
	return s.SessionStore.CompleteToolCall(id, safe)
}
