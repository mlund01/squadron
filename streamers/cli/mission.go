package cli

import (
	"fmt"
	"strings"
	"sync"

	"github.com/mlund01/squadron-wire/v2/protocol"
	"squadron/config/runtimevars"
	"squadron/streamers"
)

// MissionHandler implements streamers.MissionHandler for CLI output
type MissionHandler struct {
	mu sync.Mutex
}

// NewMissionHandler creates a new CLI mission handler
func NewMissionHandler() *MissionHandler {
	return &MissionHandler{}
}

func (s *MissionHandler) MissionStarted(name string, missionID string, taskCount int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("\n%s%s=== Mission: %s ===%s\n", ColorBold, ColorCyan, name, ColorReset)
	fmt.Printf("%sMission ID: %s%s\n", ColorGray, missionID, ColorReset)
	fmt.Printf("%sTasks: %d%s\n\n", ColorGray, taskCount, ColorReset)
}

func (s *MissionHandler) MissionCompleted(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("\n%s%s=== Mission '%s' completed ===%s\n", ColorBold, ColorGreen, name, ColorReset)
}

func (s *MissionHandler) TaskStarted(taskName string, objective string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("\n%s%s--- Task: %s ---%s\n", ColorBold, ColorCyan, taskName, ColorReset)
	fmt.Printf("%sObjective: %s%s\n\n", ColorGray, objective, ColorReset)
}

func (s *MissionHandler) TaskCompleted(taskName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("\n%s%s[Task '%s' completed]%s\n", ColorBold, ColorGreen, taskName, ColorReset)
}

func (s *MissionHandler) TaskFailed(taskName string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("\n%s%s[Task '%s' FAILED: %s]%s\n", ColorBold, ColorRed, taskName, runtimevars.Redact(fmt.Sprint(err)), ColorReset)
}

func (s *MissionHandler) CommanderReasoningStarted(taskName string) {
	// CLI doesn't need a separate start indicator
}

func (s *MissionHandler) CommanderReasoningCompleted(taskName string, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("[%s] Thinking: %s\n", taskName, truncate(content, 100))
}

func (s *MissionHandler) CommanderAnswer(taskName string, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("[%s] Answer:\n%s\n", taskName, content)
}

func (s *MissionHandler) CommanderCallingTool(taskName string, toolCallId string, toolName string, input string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("[%s] Calling: %s\n", taskName, toolName)
}

func (s *MissionHandler) CommanderToolComplete(taskName string, toolCallId string, toolName string, result string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("[%s] %s complete\n", taskName, toolName)
}

func (s *MissionHandler) AgentStarted(taskName string, agentName string, instruction string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("%s[%s] Running agent '%s'...%s\n", ColorLightBrown, taskName, agentName, ColorReset)
}

func (s *MissionHandler) AgentHandler(taskName string, agentName string) streamers.ChatHandler {
	return &agentHandler{
		taskName:  taskName,
		agentName: agentName,
		mu:        &s.mu,
	}
}

func (s *MissionHandler) AgentCompleted(taskName string, agentName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("%s[%s] Agent '%s' finished%s\n", ColorLightBrown, taskName, agentName, ColorReset)
}

func (s *MissionHandler) Compaction(taskName string, entity string, inputTokens int, tokenLimit int, messagesCompacted int, turnRetention int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("%s[%s] Context compacted (%s): %d tokens > %d limit, %d messages compacted%s\n",
		ColorYellow, taskName, entity, inputTokens, tokenLimit, messagesCompacted, ColorReset)
}

func (s *MissionHandler) SessionTurn(data protocol.SessionTurnData) {
	// No-op for CLI — telemetry is primarily for the web UI
}

func (s *MissionHandler) MissionIssue(data streamers.MissionIssueData) {
	s.mu.Lock()
	defer s.mu.Unlock()
	color := ColorYellow
	label := "WARN"
	switch data.Severity {
	case streamers.IssueError:
		color = ColorRed
		label = "ERROR"
	case streamers.IssueFatal:
		color = ColorRed
		label = "FATAL"
	}
	scope := ""
	if data.TaskName != "" {
		scope = fmt.Sprintf(" [%s]", data.TaskName)
	}
	retrying := ""
	if data.Retrying {
		retrying = " (retrying)"
	}
	fmt.Printf("%s%s%s %s%s: %s%s%s\n",
		ColorBold, color, label, data.Category, scope, data.Message, retrying, ColorReset)
}

func (s *MissionHandler) RouteChosen(routerTask string, targetTask string, condition string, isMission bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if isMission {
		fmt.Printf("%s[%s] Route chosen → mission:%s (condition: %s)%s\n", ColorCyan, routerTask, targetTask, condition, ColorReset)
	} else {
		fmt.Printf("%s[%s] Route chosen → %s (condition: %s)%s\n", ColorCyan, routerTask, targetTask, condition, ColorReset)
	}
}

// Task iteration events

func (s *MissionHandler) TaskIterationStarted(taskName string, totalItems int, parallel bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mode := "sequential"
	if parallel {
		mode = "parallel"
	}
	fmt.Printf("\n%s%s--- Task: %s (iterating %d items, %s) ---%s\n", ColorBold, ColorCyan, taskName, totalItems, mode, ColorReset)
}

func (s *MissionHandler) TaskIterationCompleted(taskName string, completedCount int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("\n%s%s[Task '%s' iterations completed: %d]%s\n", ColorBold, ColorGreen, taskName, completedCount, ColorReset)
}

func (s *MissionHandler) IterationStarted(taskName string, index int, objective string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("\n  [%s][%d] Starting: %s\n", taskName, index, truncate(objective, 80))
}

func (s *MissionHandler) IterationCompleted(taskName string, index int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("  [%s][%d] Completed\n", taskName, index)
}

func (s *MissionHandler) IterationFailed(taskName string, index int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("  [%s][%d] FAILED: %s\n", taskName, index, runtimevars.Redact(fmt.Sprint(err)))
}

func (s *MissionHandler) IterationRetrying(taskName string, index int, attempt int, maxRetries int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("  [%s][%d] Retrying (%d/%d): %s\n", taskName, index, attempt, maxRetries, runtimevars.Redact(fmt.Sprint(err)))
}

func (s *MissionHandler) IterationReasoning(taskName string, index int, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("  [%s][%d] Thinking: %s\n", taskName, index, truncate(content, 80))
}

func (s *MissionHandler) IterationAnswer(taskName string, index int, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("  [%s][%d] Answer: %s\n", taskName, index, truncate(content, 100))
}

// truncate shortens a string to max length, adding ellipsis if needed
func truncate(s string, max int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}

// agentHandler implements streamers.ChatHandler for mission agent calls
// Shows agent output in light brown with agent name prefix
type agentHandler struct {
	taskName         string
	agentName        string
	mu               *sync.Mutex
	reasoningStarted bool
	answerBuffer     strings.Builder
}

func (s *agentHandler) Welcome(agentName, modelName string) {
	// Not used in mission context
}

func (s *agentHandler) AwaitClientAnswer() (string, error) {
	// Not used in mission context - agents run autonomously
	return "", nil
}

func (s *agentHandler) Goodbye() {
	// Not used in mission context
}

func (s *agentHandler) Error(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("%s    [%s/%s] Error: %s%s\n", ColorLightBrown, s.taskName, s.agentName, runtimevars.Redact(fmt.Sprint(err)), ColorReset)
}

func (s *agentHandler) Thinking() {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("%s    [%s/%s] Thinking...%s\n", ColorLightBrown, s.taskName, s.agentName, ColorReset)
}

func (s *agentHandler) CallingTool(toolCallId, toolName, payload string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("%s    [%s/%s] Calling %s...%s\n", ColorLightBrown, s.taskName, s.agentName, toolName, ColorReset)
}

func (s *agentHandler) ToolComplete(toolCallId string, toolName string, result string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Printf("%s    [%s/%s] %s complete%s\n", ColorLightBrown, s.taskName, s.agentName, toolName, ColorReset)
}

func (s *agentHandler) ReasoningStarted() {
	// CLI display handled in PublishReasoningChunk on first chunk
}

func (s *agentHandler) PublishReasoningChunk(chunk string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.reasoningStarted {
		fmt.Printf("%s    [%s/%s] Reasoning: ", ColorLightBrown, s.taskName, s.agentName)
		s.reasoningStarted = true
	}
	// Stream reasoning inline in light brown italic
	fmt.Printf("%s%s", ColorItalic, chunk)
}

func (s *agentHandler) ReasoningCompleted() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reasoningStarted {
		fmt.Printf("%s\n", ColorReset)
		s.reasoningStarted = false
	}
}

func (s *agentHandler) PublishAnswerChunk(chunk string) {
	// Buffer the answer
	s.answerBuffer.WriteString(chunk)
}

func (s *agentHandler) FinishAnswer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	answer := s.answerBuffer.String()
	if answer != "" {
		// Show a truncated version of the answer
		truncated := truncate(answer, 200)
		fmt.Printf("%s    [%s/%s] Answer: %s%s\n", ColorLightBrown, s.taskName, s.agentName, truncated, ColorReset)
	}
	s.answerBuffer.Reset()
}

func (s *agentHandler) AskCommander(content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	truncated := truncate(content, 200)
	fmt.Printf("%s    [%s/%s] Ask Commander: %s%s\n", ColorLightBrown, s.taskName, s.agentName, truncated, ColorReset)
}

func (s *agentHandler) CommanderResponse(content string) {}
