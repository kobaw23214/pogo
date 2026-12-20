package llm

import (
	"context"
	"errors"
	"strings"
)

type privateComputerKey struct{}

// WithPrivateComputer marks a model request whose body may include transient
// window content. The mark is local to this context and its descendants.
func WithPrivateComputer(ctx context.Context) context.Context {
	return context.WithValue(ctx, privateComputerKey{}, true)
}

func IsPrivateComputer(ctx context.Context) bool {
	private, _ := ctx.Value(privateComputerKey{}).(bool)
	return private
}

var errPrivateRequest = errors.New("computer model request failed")

// Rebuild the error chain from trusted classifications. Returning a wrapper
// around the original error would still expose its content through errors.As
// or Unwrap, including response bodies, URLs and interrupted reasoning.
func privateComputerError(err error) error {
	if err == nil {
		return nil
	}
	var interrupted *StreamInterruptedError
	var limit *LimitError
	var wait *RetryAfterError
	var api *APIError
	var issue *ToolProtocolIssue
	switch {
	case errors.As(err, &interrupted):
		return &StreamInterruptedError{Err: privateComputerError(interrupted.Err)}
	case errors.As(err, &limit):
		return &LimitError{Kind: limit.Kind, ResumeAt: limit.ResumeAt, Err: privateComputerError(limit.Err)}
	case errors.As(err, &wait):
		return &RetryAfterError{Wait: wait.Wait, At: wait.At, Err: privateComputerError(wait.Err)}
	case errors.As(err, &api):
		clean := &APIError{Status: api.Status, retryDenied: api.retryDenied, Message: errPrivateRequest.Error(), computerIssue: api.computerIssue}
		if api.ContextOverflow() {
			clean.Type = "context_length_exceeded"
		}
		return clean
	case errors.As(err, &issue):
		return protocolIssue("invalid_response", "The model returned an invalid tool response.")
	}
	for _, known := range []error{ErrNoResponse, ErrStreamStalled, ErrIncompleteStream, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, known) {
			return known
		}
	}
	return errPrivateRequest
}

// ComputerRequestIssue never forwards provider prose. In particular, an
// interrupted stream, account limit or failed connection is not evidence
// that the tool definition should be changed and sent again.
func ComputerRequestIssue(err error) string {
	var api *APIError
	var interrupted *StreamInterruptedError
	if !errors.As(err, &api) || errors.As(err, &interrupted) || api.ContextOverflow() {
		return ""
	}
	if _, _, limited := LimitOf(err); limited {
		return ""
	}
	return api.computerIssue
}

func classifyComputerRequest(api *APIError) string {
	if (api.Status != 400 && api.Status != 422) || api.ContextOverflow() {
		return ""
	}
	text := strings.ToLower(api.Code + " " + api.Type + " " + api.Message)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(text, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("api key", "api_key", "credential", "authentication", "unauthorized", "permission", "quota", "billing", "content_filter", "content policy", "rate limit", "model not found", "model_not_found", "余额", "鉴权", "限流"):
		return ""
	case has("tools.function.parameters", "function.parameters", "invalid_function_parameters", "tool schema", "tools schema", "function schema", "anyof", "oneof", "allof") ||
		has("schema", "parameters.properties") && has("tool", "function", "properties."):
		return "model_schema"
	case has("thinking", "reasoning_effort", "reasoning effort", "思考模式"):
		return "model_thinking"
	case has("image_url", "image input", "vision input", "images are not supported", "multimodal", "does not support image", "不支持图片", "不支持图像"):
		return "model_vision"
	case has("function calling", "tool calling", "tool_choice", "tools are not supported", "does not support tools", "不支持工具"):
		return "model_tools"
	case has("unsupported_parameter", "unknown parameter", "unrecognized request argument", "invalid parameter", "unsupported parameter", "max_tokens", "stream_options"):
		return "model_parameters"
	}
	return ""
}
