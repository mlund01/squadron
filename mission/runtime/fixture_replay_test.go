package runtime

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"squadron/store"
)

// TestHarnessScenarioReplay executes versioned, synthetic scenarios through
// the durable harness. The subtest name and step number are a replay recipe.
func TestHarnessScenarioReplay(t *testing.T) {
	data, err := os.ReadFile("testdata/harness/scenarios.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures struct {
		Version   int `json:"version"`
		Scenarios []struct {
			Name  string           `json:"name"`
			Tasks []TaskDefinition `json:"tasks"`
			Steps []struct {
				Action string        `json:"action"`
				Task   string        `json:"task"`
				Tool   ToolOperation `json:"tool"`
				Error  string        `json:"error"`
				Ready  []string      `json:"ready"`
				Run    RunState      `json:"run"`
			} `json:"steps"`
		} `json:"scenarios"`
	}
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	if fixtures.Version != 1 || len(fixtures.Scenarios) == 0 {
		t.Fatal("unsupported or empty scenario fixture")
	}
	seen := make(map[string]bool)
	for _, scenario := range fixtures.Scenarios {
		if scenario.Name == "" || seen[scenario.Name] || len(scenario.Steps) == 0 {
			t.Fatalf("invalid or duplicate scenario %q", scenario.Name)
		}
		seen[scenario.Name] = true
		t.Run(scenario.Name, func(t *testing.T) {
			backend := store.NewMemoryRuntimeStore()
			runID := "fixture-" + scenario.Name
			harness, err := CreateDurableHarness(backend, runID, "fixture-commander", scenario.Tasks)
			if err != nil {
				t.Fatal(err)
			}
			attempts := make(map[string]Dispatch)
			for i, step := range scenario.Steps {
				var actionErr error
				switch step.Action {
				case "start":
					actionErr = harness.Start()
				case "dispatch":
					var dispatch Dispatch
					dispatch, actionErr = harness.DispatchTask(DispatchRequest{RequestID: fmt.Sprintf("step-%d", i), TaskName: step.Task, ReadySetRevision: harness.Snapshot().Revision, Grant: testGrant(step.Task)})
					if actionErr == nil {
						attempts[step.Task] = dispatch
					}
				case "complete":
					dispatch, ok := attempts[step.Task]
					if !ok {
						t.Fatalf("step %d: no dispatch for %s", i, step.Task)
					}
					actionErr = harness.CompleteTask(step.Task, dispatch.AttemptID, testResult(dispatch))
				case "fail":
					dispatch, ok := attempts[step.Task]
					if !ok {
						t.Fatalf("step %d: no dispatch for %s", i, step.Task)
					}
					_, actionErr = harness.FailTask(step.Task, dispatch.AttemptID, fmt.Errorf("synthetic failure"))
				case "record_tool":
					dispatch, ok := attempts[step.Task]
					if !ok || step.Tool.ToolUseID == "" {
						t.Fatalf("step %d: missing dispatch or tool identity", i)
					}
					progress := TaskAttemptProgress{AttemptID: dispatch.AttemptID, Phase: "tool_result", Tools: map[string]ToolOperation{step.Tool.ToolUseID: step.Tool}}
					actionErr = harness.SaveTaskProgress(dispatch, progress)
				case "expect_tool":
					dispatch, ok := attempts[step.Task]
					if !ok {
						t.Fatalf("step %d: no dispatch for %s", i, step.Task)
					}
					progress, found := harness.TaskProgress(dispatch.AttemptID)
					if !found || !reflect.DeepEqual(progress.Tools[step.Tool.ToolUseID], step.Tool) {
						t.Fatalf("step %d: restored tool trace differs: got %#v, want %#v", i, progress.Tools[step.Tool.ToolUseID], step.Tool)
					}
				case "restore":
					harness, _, actionErr = RestoreDurableHarness(backend, runID)
				default:
					t.Fatalf("step %d: unknown action %q", i, step.Action)
				}
				if step.Error == "" && actionErr != nil {
					t.Fatalf("step %d (%s): %v", i, step.Action, actionErr)
				}
				if step.Error != "" && (actionErr == nil || !strings.Contains(actionErr.Error(), step.Error)) {
					t.Fatalf("step %d (%s): got error %v, want %q", i, step.Action, actionErr, step.Error)
				}
				snapshot := harness.Snapshot()
				got := append([]string{}, snapshot.Ready...)
				want := append([]string{}, step.Ready...)
				sort.Strings(got)
				sort.Strings(want)
				if snapshot.RunState != step.Run || !reflect.DeepEqual(got, want) {
					t.Fatalf("step %d (%s): state=%s ready=%v; want state=%s ready=%v", i, step.Action, snapshot.RunState, got, step.Run, want)
				}
			}
		})
	}
}
