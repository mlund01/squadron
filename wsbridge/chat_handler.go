package wsbridge

import (
	"log"
	"strings"
	"sync"

	"github.com/mlund01/squadron-wire/v2/protocol"
)

// WSChatHandler implements streamers.ChatHandler by streaming every chunk
// over the WebSocket connection to commander in real-time.
type WSChatHandler struct {
	client    *Client
	sessionID string
	mu        sync.Mutex
	answer    strings.Builder // accumulates answer chunks for persistence
}

// NewWSChatHandler creates a new WebSocket-backed chat handler for interactive agent chat.
func NewWSChatHandler(client *Client, sessionID string) *WSChatHandler {
	return &WSChatHandler{
		client:    client,
		sessionID: sessionID,
	}
}

func (h *WSChatHandler) sendChatEvent(eventType protocol.ChatEventType, data interface{}) {
	// Scoped conversations poll their authenticated state (including partial
	// answers); do not leave their events in legacy unscoped SSE buffers.
	if strings.HasPrefix(h.sessionID, "cc_") {
		return
	}
	env, err := protocol.NewEvent(protocol.TypeChatEvent, &protocol.ChatEventPayload{
		SessionID: h.sessionID,
		EventType: eventType,
		Data:      data,
	})
	if err != nil {
		log.Printf("WSChatHandler: marshal event: %v", err)
		return
	}
	if err := h.client.SendEvent(env); err != nil {
		log.Printf("WSChatHandler: send event: %v", err)
	}
}

func (h *WSChatHandler) Welcome(agentName string, modelName string) {}

func (h *WSChatHandler) AwaitClientAnswer() (string, error) {
	return "", nil
}

func (h *WSChatHandler) Goodbye() {}

func (h *WSChatHandler) Error(err error) {
	h.sendChatEvent(protocol.ChatEventError, protocol.ChatErrorData{
		Message: err.Error(),
	})
}

func (h *WSChatHandler) Thinking() {
	h.sendChatEvent(protocol.ChatEventThinking, nil)
}

func (h *WSChatHandler) CallingTool(toolCallId string, toolName string, payload string) {
	h.sendChatEvent(protocol.ChatEventCallingTool, protocol.ChatToolData{
		ToolName: toolName,
		Payload:  payload,
	})
}

func (h *WSChatHandler) ToolComplete(toolCallId string, toolName string, result string) {
	h.sendChatEvent(protocol.ChatEventToolComplete, protocol.ChatToolData{
		ToolName: toolName,
		Result:   result,
	})
}

func (h *WSChatHandler) PublishReasoningChunk(chunk string) {
	h.sendChatEvent(protocol.ChatEventReasoningChunk, protocol.ChatChunkData{
		Content: chunk,
	})
}

func (h *WSChatHandler) ReasoningStarted() {
	// Chat mode doesn't need this — the Thinking() spinner is the UI indicator
}

func (h *WSChatHandler) ReasoningCompleted() {
	h.sendChatEvent(protocol.ChatEventReasoningDone, nil)
}

func (h *WSChatHandler) PublishAnswerChunk(chunk string) {
	h.mu.Lock()
	h.answer.WriteString(chunk)
	h.mu.Unlock()
	h.sendChatEvent(protocol.ChatEventAnswerChunk, protocol.ChatChunkData{
		Content: chunk,
	})
}

func (h *WSChatHandler) FinishAnswer() {
	h.sendChatEvent(protocol.ChatEventAnswerDone, nil)
}

func (h *WSChatHandler) AskCommander(content string) {}

func (h *WSChatHandler) CommanderResponse(content string) {}

// FullAnswer returns the accumulated answer text for persistence.
func (h *WSChatHandler) FullAnswer() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.answer.String()
}
