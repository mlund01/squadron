package llm

import (
	"os"
	"path/filepath"
	"squadron/config/runtimevars"
	"strings"
	"testing"
)

func TestTurnLoggerRedactsBeforeTruncation(t *testing.T) {
	secret := "turn-logger-long-secret"
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"logger_test": {Value: secret, Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	path := filepath.Join(t.TempDir(), "turns.jsonl")
	logger, err := NewTurnLogger(path)
	if err != nil {
		t.Fatal(err)
	}
	logger.LogTurn("test", []Message{NewTextMessage(RoleUser, strings.Repeat("x", 195)+secret)})
	logger.Close()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(contents), "turn-") {
		t.Fatal("a secret prefix was written into the preview")
	}
}

func TestSessionDebugLogRedactsProtectedValues(t *testing.T) {
	secret := "session-debug-private"
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"session_log_test": {Value: secret, Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	path := filepath.Join(t.TempDir(), "debug.log")
	session := NewSession(nil, "test", "system "+secret)
	if err := session.EnableDebug(path); err != nil {
		t.Fatal(err)
	}
	session.logMessage("test", "payload "+secret)
	session.Close()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(contents), secret) || !strings.Contains(string(contents), "[REDACTED]") {
		t.Fatal("debug log exposed protected value")
	}
}
