package wsbridge

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/mlund01/squadron-wire/v2/protocol"

	"squadron/streamers"
)

// WSMissionHandler implements streamers.MissionHandler by sending events over WebSocket to commander.
type WSMissionHandler struct {
	client *Client

	mu          sync.Mutex
	missionID   string
	missionIDCh chan string // signals when mission ID is available
}

// NewWSMissionHandler creates a new WebSocket-backed mission handler.
func NewWSMissionHandler(client *Client) *WSMissionHandler {
	return &WSMissionHandler{
		client:      client,
		missionIDCh: make(chan string, 1),
	}
}

// MissionID returns the mission ID (available after MissionStarted is called).
func (h *WSMissionHandler) MissionID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.missionID
}

// WaitForMissionID blocks until MissionStarted fires and the mission ID is known, or times out.
func (h *WSMissionHandler) WaitForMissionID(timeout time.Duration) (string, error) {
	select {
	case id := <-h.missionIDCh:
		return id, nil
	case <-time.After(timeout):
		return "", fmt.Errorf("timeout waiting for mission to start")
	}
}

func (h *WSMissionHandler) sendEvent(eventType protocol.MissionEventType, data interface{}) {
	h.mu.Lock()
	mid := h.missionID
	h.mu.Unlock()

	// Check if anyone is subscribed to this event
	if !h.client.subscriptions.ShouldSend(string(eventType), mid) {
		return
	}

	env, err := protocol.NewEvent(protocol.TypeMissionEvent, &protocol.MissionEventPayload{
		MissionID: mid,
		EventType: eventType,
		Data:      data,
	})
	if err != nil {
		log.Printf("WSMissionHandler: marshal event: %v", err)
		return
	}
	if err := h.client.SendEvent(env); err != nil {
		log.Printf("WSMissionHandler: send event: %v", err)
	}
}

// =============================================================================
// MissionHandler implementation
// =============================================================================

func (h *WSMissionHandler) MissionStarted(name string, missionID string, taskCount int) {
	h.mu.Lock()
	h.missionID = missionID
	h.mu.Unlock()

	// Notify anyone waiting for the mission ID
	select {
	case h.missionIDCh <- missionID:
	default:
	}

	h.sendEvent(protocol.EventMissionStarted, protocol.MissionStartedData{
		MissionName: name,
		MissionID:   missionID,
		TaskCount:   taskCount,
	})
}

func (h *WSMissionHandler) MissionCompleted(name string) {
	h.sendEvent(protocol.EventMissionCompleted, protocol.MissionCompletedData{
		MissionName: name,
	})
}

func (h *WSMissionHandler) TaskStarted(taskName string, objective string) {
	h.sendEvent(protocol.EventTaskStarted, protocol.TaskStartedData{
		TaskName:  taskName,
		Objective: objective,
	})
}

func (h *WSMissionHandler) TaskCompleted(taskName string) {
	h.sendEvent(protocol.EventTaskCompleted, protocol.TaskCompletedData{
		TaskName: taskName,
	})
}

func (h *WSMissionHandler) TaskFailed(taskName string, err error) {
	h.sendEvent(protocol.EventTaskFailed, protocol.TaskFailedData{
		TaskName: taskName,
		Error:    err.Error(),
	})
}

func (h *WSMissionHandler) TaskIterationStarted(taskName string, totalItems int, parallel bool) {
	h.sendEvent(protocol.EventTaskIterationStarted, protocol.TaskIterationStartedData{
		TaskName:   taskName,
		TotalItems: totalItems,
		Parallel:   parallel,
	})
}

func (h *WSMissionHandler) TaskIterationCompleted(taskName string, completedCount int) {
	h.sendEvent(protocol.EventTaskIterationCompleted, protocol.TaskIterationCompletedData{
		TaskName:       taskName,
		CompletedCount: completedCount,
	})
}

func (h *WSMissionHandler) IterationStarted(taskName string, index int, objective string) {
	h.sendEvent(protocol.EventIterationStarted, protocol.IterationStartedData{
		TaskName:  taskName,
		Index:     index,
		Objective: objective,
	})
}

func (h *WSMissionHandler) IterationCompleted(taskName string, index int) {
	h.sendEvent(protocol.EventIterationCompleted, protocol.IterationCompletedData{
		TaskName: taskName,
		Index:    index,
	})
}

func (h *WSMissionHandler) IterationFailed(taskName string, index int, err error) {
	h.sendEvent(protocol.EventIterationFailed, protocol.IterationFailedData{
		TaskName: taskName,
		Index:    index,
		Error:    err.Error(),
	})
}

func (h *WSMissionHandler) IterationRetrying(taskName string, index int, attempt int, maxRetries int, err error) {
	h.sendEvent(protocol.EventIterationRetrying, protocol.IterationRetryingData{
		TaskName:   taskName,
		Index:      index,
		Attempt:    attempt,
		MaxRetries: maxRetries,
		Error:      err.Error(),
	})
}

func (h *WSMissionHandler) IterationReasoning(taskName string, index int, content string) {
	h.sendEvent(protocol.EventIterationReasoning, protocol.IterationReasoningData{
		TaskName: taskName,
		Index:    index,
		Content:  content,
	})
}

func (h *WSMissionHandler) IterationAnswer(taskName string, index int, content string) {
	h.sendEvent(protocol.EventIterationAnswer, protocol.IterationAnswerData{
		TaskName: taskName,
		Index:    index,
		Content:  content,
	})
}

func (h *WSMissionHandler) CommanderReasoningStarted(taskName string) {
	h.sendEvent(protocol.EventCommanderReasoningStarted, protocol.CommanderReasoningStartedData{
		TaskName: taskName,
	})
}

func (h *WSMissionHandler) CommanderReasoningCompleted(taskName string, content string) {
	h.sendEvent(protocol.EventCommanderReasoningCompleted, protocol.CommanderReasoningCompletedData{
		TaskName: taskName,
		Content:  content,
	})
}

func (h *WSMissionHandler) CommanderAnswer(taskName string, content string) {
	h.sendEvent(protocol.EventCommanderAnswer, protocol.CommanderAnswerData{
		TaskName: taskName,
		Content:  content,
	})
}

func (h *WSMissionHandler) CommanderCallingTool(taskName string, toolCallId string, toolName string, input string) {
	h.sendEvent(protocol.EventCommanderCallingTool, protocol.CommanderCallingToolData{
		TaskName:   taskName,
		ToolCallId: toolCallId,
		ToolName:   toolName,
		Input:      input,
	})
}

func (h *WSMissionHandler) CommanderToolComplete(taskName string, toolCallId string, toolName string, result string) {
	h.sendEvent(protocol.EventCommanderToolComplete, protocol.CommanderToolCompleteData{
		TaskName:   taskName,
		ToolCallId: toolCallId,
		ToolName:   toolName,
		Result:     result,
	})
}

func (h *WSMissionHandler) Compaction(taskName string, entity string, inputTokens int, tokenLimit int, messagesCompacted int, turnRetention int) {
	h.sendEvent(protocol.EventCompaction, protocol.CompactionData{
		TaskName:          taskName,
		Entity:            entity,
		InputTokens:       inputTokens,
		TokenLimit:        tokenLimit,
		MessagesCompacted: messagesCompacted,
		TurnRetention:     turnRetention,
	})
}

func (h *WSMissionHandler) SessionTurn(data protocol.SessionTurnData) {
	h.sendEvent(protocol.EventSessionTurn, data)
}

func (h *WSMissionHandler) MissionIssue(data streamers.MissionIssueData) {
	h.sendEvent(streamers.EventMissionIssue, data)
}

func (h *WSMissionHandler) AgentStarted(taskName string, agentName string, instruction string) {
	h.sendEvent(protocol.EventAgentStarted, protocol.AgentStartedData{
		TaskName:    taskName,
		AgentName:   agentName,
		Instruction: instruction,
	})
}

func (h *WSMissionHandler) AgentHandler(taskName string, agentName string) streamers.ChatHandler {
	return &wsChatHandler{
		parent:    h,
		taskName:  taskName,
		agentName: agentName,
	}
}

func (h *WSMissionHandler) AgentCompleted(taskName string, agentName string) {
	h.sendEvent(protocol.EventAgentCompleted, protocol.AgentCompletedData{
		TaskName:  taskName,
		AgentName: agentName,
	})
}

func (h *WSMissionHandler) RouteChosen(routerTask string, targetTask string, condition string, isMission bool) {
	h.sendEvent(protocol.EventRouteChosen, protocol.RouteChosenData{
		RouterTask: routerTask,
		TargetTask: targetTask,
		Condition:  condition,
		IsMission:  isMission,
	})
}

// =============================================================================
// wsChatHandler — WebSocket ChatHandler for agent events
// =============================================================================

type wsChatHandler struct {
	parent      *WSMissionHandler
	taskName    string
	agentName   string
	reasoningBuf strings.Builder
	answerBuf    strings.Builder
}

func (c *wsChatHandler) Welcome(agentName string, modelName string) {}

func (c *wsChatHandler) AwaitClientAnswer() (string, error) {
	return "", nil
}

func (c *wsChatHandler) Goodbye() {}

func (c *wsChatHandler) Error(err error) {}

func (c *wsChatHandler) Thinking() {
	// UI indicator only — reasoning_started is the event-driven signal
}

func (c *wsChatHandler) ReasoningStarted() {
	c.parent.sendEvent(protocol.EventAgentReasoningStarted, protocol.AgentReasoningStartedData{
		TaskName:  c.taskName,
		AgentName: c.agentName,
	})
}

func (c *wsChatHandler) CallingTool(toolCallId string, toolName string, payload string) {
	c.parent.sendEvent(protocol.EventAgentCallingTool, protocol.AgentCallingToolData{
		TaskName:   c.taskName,
		AgentName:  c.agentName,
		ToolCallId: toolCallId,
		ToolName:   toolName,
		Payload:    payload,
	})
}

func (c *wsChatHandler) ToolComplete(toolCallId string, toolName string, result string) {
	c.parent.sendEvent(protocol.EventAgentToolComplete, protocol.AgentToolCompleteData{
		TaskName:   c.taskName,
		AgentName:  c.agentName,
		ToolCallId: toolCallId,
		ToolName:   toolName,
		Result:     result,
	})
}

func (c *wsChatHandler) PublishReasoningChunk(chunk string) {
	c.reasoningBuf.WriteString(chunk)
}

func (c *wsChatHandler) ReasoningCompleted() {
	content := strings.TrimSpace(c.reasoningBuf.String())
	c.reasoningBuf.Reset()
	c.parent.sendEvent(protocol.EventAgentReasoningCompleted, protocol.AgentReasoningCompletedData{
		TaskName:  c.taskName,
		AgentName: c.agentName,
		Content:   content,
	})
}

func (c *wsChatHandler) PublishAnswerChunk(chunk string) {
	c.answerBuf.WriteString(chunk)
}

func (c *wsChatHandler) FinishAnswer() {
	content := strings.TrimSpace(c.answerBuf.String())
	c.answerBuf.Reset()
	c.parent.sendEvent(protocol.EventAgentAnswer, protocol.AgentAnswerData{
		TaskName:  c.taskName,
		AgentName: c.agentName,
		Content:   content,
	})
}

func (c *wsChatHandler) AskCommander(content string) {
	c.parent.sendEvent(protocol.EventAgentAskCommander, protocol.AgentAskCommanderData{
		TaskName:  c.taskName,
		AgentName: c.agentName,
		Content:   content,
	})
}

func (c *wsChatHandler) CommanderResponse(content string) {
	c.parent.sendEvent(protocol.EventAgentCommanderResponse, protocol.AgentCommanderResponseData{
		TaskName:  c.taskName,
		AgentName: c.agentName,
		Content:   content,
	})
}
