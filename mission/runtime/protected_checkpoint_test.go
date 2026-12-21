package runtime

import (
	"errors"
	"squadron/config/runtimevars"
	persistence "squadron/store"
	"strings"
	"testing"
)

func TestCheckpointRejectsSecretWithoutChangingRecoveryState(t *testing.T) {
	const secret = "checkpoint-sensitive-value"
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"checkpoint_test": {Value: secret, Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	backend := persistence.NewMemoryRuntimeStore()
	harness, err := CreateDurableHarness(backend, "secure-run", "secure-commander", []TaskDefinition{{Name: "work"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = harness.Start(); err != nil {
		t.Fatal(err)
	}
	dispatch, err := harness.DispatchTask(DispatchRequest{RequestID: "dispatch", TaskName: "work", ReadySetRevision: harness.Snapshot().Revision, Grant: testGrant("work")})
	if err != nil {
		t.Fatal(err)
	}
	progress := TaskAttemptProgress{AttemptID: dispatch.AttemptID, Phase: "tool_calls_received", Tools: map[string]ToolOperation{
		"call": {ToolUseID: "call", ToolName: "lookup", InputJSON: `{}`, Status: ToolOperationInFlight},
	}}
	if err = harness.SaveTaskProgress(dispatch, progress); err != nil {
		t.Fatal(err)
	}
	before, eventsBefore, err := backend.LoadRuntime("secure-run")
	if err != nil {
		t.Fatal(err)
	}
	progress.Tools["call"] = ToolOperation{ToolUseID: "call", ToolName: "lookup", InputJSON: `{}`, Status: ToolOperationCompleted, Result: "response " + secret}
	err = harness.SaveTaskProgress(dispatch, progress)
	if !errors.Is(err, ErrProtectedRuntimeState) || strings.Contains(err.Error(), secret) {
		t.Fatalf("unsafe checkpoint not rejected safely: %v", err)
	}
	after, eventsAfter, err := backend.LoadRuntime("secure-run")
	if err != nil {
		t.Fatal(err)
	}
	if before.Revision != after.Revision || before.PayloadJSON != after.PayloadJSON || len(eventsBefore) != len(eventsAfter) {
		t.Fatal("rejected transition changed durable state")
	}
	restored, _, err := RestoreDurableHarness(backend, "secure-run")
	if err != nil {
		t.Fatal(err)
	}
	saved, ok := restored.TaskProgress(dispatch.AttemptID)
	if !ok || saved.Tools["call"].Status != ToolOperationInFlight {
		t.Fatal("recovery lost the in-flight tool state")
	}
}

func TestCheckpointRejectsEscapedProtectedContentAndMapKeys(t *testing.T) {
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"checkpoint_encoded_test": {Value: "escaped-checkpoint-secret", Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	for name, checkpoint := range map[string]Checkpoint{
		"embedded JSON":   {CommanderMessages: []CommanderMessage{{Parts: []persistence.MessagePart{{Type: "tool_use", ToolInputJSON: `{"value":"escaped-checkpoint-\u0073ecret"}`}}}}},
		"dynamic map key": {TaskStates: map[string]TaskState{"escaped-checkpoint-secret": TaskState("pending")}},
	} {
		if _, _, err := encodeCommit(checkpoint, nil); !errors.Is(err, ErrProtectedRuntimeState) {
			t.Errorf("%s was not rejected: %v", name, err)
		}
	}
}

func TestCheckpointGuardRejectsSecretInEventAndMemoryWrite(t *testing.T) {
	const secret = "memory-write-sensitive"
	runtimevars.ReplaceTyped(map[string]runtimevars.Value{"memory_guard_test": {Value: secret, Secret: true}})
	t.Cleanup(func() { runtimevars.Replace(nil) })
	checkpoint := Checkpoint{RunID: "run"}
	if _, _, err := encodeCommit(checkpoint, []Event{{Error: "connector error " + secret}}); !errors.Is(err, ErrProtectedRuntimeState) {
		t.Fatalf("protected event accepted: %v", err)
	}
	harness := &DurableHarness{store: persistence.NewMemoryRuntimeStore()}
	writes := []persistence.MissionMemoryWrite{{MissionName: "demo", Key: "output", ValueJSON: `{"data":"memory-write-\u0073ensitive"}`}}
	if err := harness.commitWithMemory(0, checkpoint, nil, writes); !errors.Is(err, ErrProtectedRuntimeState) {
		t.Fatalf("protected memory write was not rejected: %v", err)
	}
}
