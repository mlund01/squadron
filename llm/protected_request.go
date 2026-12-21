package llm

import (
	"encoding/json"
	"errors"
	"squadron/config/runtimevars"
	"strings"
)

// ErrProtectedModelRequest indicates a known protected value would otherwise
// be sent to a provider. It deliberately omits the value and its location.
var ErrProtectedModelRequest = errors.New("model request contains a protected value")

// ErrProtectedModelResponse stops a turn before unsafe output is recorded or used.
var ErrProtectedModelResponse = errors.New("model response contains a protected value")

func validateProtectedResponse(response *ChatResponse) error {
	if response == nil {
		return nil
	}
	request := &ChatRequest{Messages: []Message{{Role: RoleAssistant, Content: response.Content, Parts: response.ContentBlocks}}}
	if err := validateProtectedRequest(request); err != nil {
		return ErrProtectedModelResponse
	}
	return nil
}

type protectedProviderError struct {
	cause   error
	message string
}

func (e protectedProviderError) Error() string { return e.message }
func (e protectedProviderError) Unwrap() error { return e.cause }

// protectProviderError prevents provider diagnostics from echoing a credential
// while preserving error identity for cancellation and retry handling.
func protectProviderError(err error) error {
	if err == nil {
		return nil
	}
	original := err.Error()
	safe := runtimevars.Redact(original)
	if json.Valid([]byte(original)) {
		redacted, redactErr := runtimevars.RedactJSON([]byte(original))
		if redactErr != nil {
			safe = "provider error contains protected structured data"
		} else {
			safe = string(redacted)
		}
	}
	if safe == original {
		return err
	}
	return protectedProviderError{cause: err, message: safe}
}

func validateProtectedRequest(req *ChatRequest) error {
	protected := runtimevars.ContainsProtected
	for _, message := range req.Messages {
		if runtimevars.ContainsProtectedJSON([]byte(message.Content)) {
			return ErrProtectedModelRequest
		}
		var consecutiveText strings.Builder
		flushText := func() bool {
			found := protected(consecutiveText.String())
			consecutiveText.Reset()
			return found
		}
		for _, part := range message.Parts {
			if part.Type == ContentTypeText {
				consecutiveText.WriteString(part.Text)
			} else if flushText() {
				return ErrProtectedModelRequest
			}
			if protected(part.Text) {
				return ErrProtectedModelRequest
			}
			if part.Document != nil && protected(part.Document.Filename) {
				return ErrProtectedModelRequest
			}
			if part.ToolUse != nil && (protected(part.ToolUse.Name) || runtimevars.ContainsProtectedJSON(part.ToolUse.Input)) {
				return ErrProtectedModelRequest
			}
			if part.ToolResult != nil && runtimevars.ContainsProtectedJSON([]byte(part.ToolResult.Content)) {
				return ErrProtectedModelRequest
			}
			if part.Thinking != nil && protected(part.Thinking.Text) {
				return ErrProtectedModelRequest
			}
			if part.ProviderRaw != nil && runtimevars.ContainsProtectedJSON(part.ProviderRaw.Data) {
				return ErrProtectedModelRequest
			}
		}
		if flushText() {
			return ErrProtectedModelRequest
		}
	}
	for _, tool := range req.Tools {
		if protected(tool.Name) || protected(tool.Description) || runtimevars.ContainsProtectedJSON(tool.InputSchema) || runtimevars.ContainsProtectedJSON(tool.OutputSchema) {
			return ErrProtectedModelRequest
		}
	}
	return nil
}
