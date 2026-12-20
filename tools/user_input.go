package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/mcpobserve"
)

const (
	RequestUserInputName       = "request_user_input"
	MaxUserInputQuestions      = 4
	MaxUserInputOptions        = 4
	MaxUserInputQuestionLength = 1000
	MaxUserInputAnswerLength   = 2000
)

// UserInputQuestion is a decision, not an authorization to run another tool.
// IDs stay stable across transports so answers cannot be attached to the wrong
// question when two prompts have similar wording.
type UserInputQuestion struct {
	ID          string            `json:"id"`
	Header      string            `json:"header"`
	Question    string            `json:"question"`
	Options     []UserInputOption `json:"options"`
	MultiSelect bool              `json:"multi_select"`
}

type UserInputOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type UserInputRequest struct {
	CallID    string              `json:"-"`
	RunID     string              `json:"-"`
	Questions []UserInputQuestion `json:"questions"`
	// Plan is set when the question is the decision on a submitted plan
	// (plan.go), so that an interface can draw the plan with it.
	Plan *PlanProposal `json:"-"`
}

// UserInputBroker is implemented only by a host with a real person attached.
// Nil in CLI children and unattended executions means no question tool exists.
type UserInputBroker interface {
	Ask(context.Context, UserInputRequest) (map[string][]string, error)
}

type UserInputResponse struct {
	Questions []UserInputQuestion `json:"questions"`
	Answers   map[string][]string `json:"answers"`
}

type UserInputDetails struct {
	RequestID string              `json:"request_id,omitempty"`
	CallID    string              `json:"call_id,omitempty"`
	Status    string              `json:"status,omitempty"`
	Async     bool                `json:"async,omitempty"`
	Questions []UserInputQuestion `json:"questions"`
	Answers   map[string][]string `json:"answers"`
}

// RequestUserInput is the one question tool. With wait (the default) it
// blocks until the person answers; with wait false it registers the questions
// and returns at once, and the answer arrives later as a host notification.
// The second form used to be a tool of its own, request_user_input_async,
// declared beside this one with the same parameters and a description of the
// same length; one tool with a switch says the same in half the bytes, on
// every request. The old name stays registered, never declared, so a
// conversation that used it still runs its calls (RequestUserInputAsync).
type RequestUserInput struct {
	Broker UserInputBroker
	// Async takes the questions of a call with wait false. Without it such a
	// call is refused with a message that says to wait instead.
	Async AsyncUserInputBroker
}

func (*RequestUserInput) Name() string { return RequestUserInputName }

func (*RequestUserInput) Description() string {
	return "Ask the user one to four structured questions. Use only when a decision is genuinely theirs; infer routine choices and verify facts yourself instead. " +
		"By default this waits for the answers: use that when the answer decides what you do next. Set wait to false for an optional preference that does not block the next step: " +
		"the questions are registered and you continue at once on a clearly stated assumption, never claiming the user chose, and the answer arrives later as a host notification tied to this call. " +
		"Prefer one question with 2-4 distinct options and a clear tradeoff in each description; put a recommended option first and suffix its label with (Recommended). " +
		"Set multi_select only when choices can be combined. The interface always offers a custom answer, so do not add an Other option. " +
		"This collects preferences, never permission to execute a command or another tool, and is not for routine progress updates."
}

func (*RequestUserInput) ExecutionMode() ExecutionMode { return Sequential }

// The parameter notes say only what the description does not: how many
// questions, what wait and multi_select mean and that no Other option is
// wanted are stated there once, and this text is sent with every request.
func (*RequestUserInput) InputSchema() map[string]any {
	return object([]string{"questions"}, map[string]any{
		"wait": prop("boolean", "Default true."),
		"questions": map[string]any{
			"type": "array", "minItems": 1, "maxItems": MaxUserInputQuestions,
			"description": "Short, independent questions.",
			"items": object([]string{"id", "header", "question", "options", "multi_select"}, map[string]any{
				"id":           prop("string", "Stable snake_case identifier used to map the answer, unique within this call."),
				"header":       prop("string", "Very short category label, at most 12 characters."),
				"question":     prop("string", "One complete, specific question in the user's language."),
				"multi_select": map[string]any{"type": "boolean"},
				"options": map[string]any{
					"type": "array", "minItems": 2, "maxItems": MaxUserInputOptions,
					"items": object([]string{"label", "description"}, map[string]any{
						"label":       prop("string", "Concise option label, preferably 1-5 words."),
						"description": prop("string", "One short sentence explaining the impact or tradeoff of this choice."),
					}),
				},
			}),
		},
	})
}

func (t *RequestUserInput) ValidateArgs(raw json.RawMessage) error {
	if err := validateAgainst(t.InputSchema(), raw, ""); err != nil {
		return err
	}
	var args struct {
		Questions []UserInputQuestion `json:"questions"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return err
	}
	_, err := NormalizeUserInputQuestions(args.Questions)
	return err
}

// NormalizeUserInputQuestions validates and copies model-originated questions
// before they cross into the host's trusted pending-request state.
func NormalizeUserInputQuestions(questions []UserInputQuestion) ([]UserInputQuestion, error) {
	if len(questions) < 1 || len(questions) > MaxUserInputQuestions {
		return nil, fmt.Errorf("questions must contain 1-%d items", MaxUserInputQuestions)
	}
	ids := make(map[string]bool, len(questions))
	out := make([]UserInputQuestion, len(questions))
	for i, original := range questions {
		q := original
		q.ID, q.Header, q.Question = strings.TrimSpace(q.ID), strings.TrimSpace(q.Header), strings.TrimSpace(q.Question)
		if !validUserInputID(q.ID) {
			return nil, fmt.Errorf("questions[%d].id must be snake_case, start with a letter and contain at most 64 characters", i)
		}
		if ids[q.ID] {
			return nil, fmt.Errorf("questions[%d].id %q is duplicated", i, q.ID)
		}
		ids[q.ID] = true
		if q.Header == "" || utf8.RuneCountInString(q.Header) > 12 {
			return nil, fmt.Errorf("questions[%d].header must contain 1-12 characters", i)
		}
		if q.Question == "" || utf8.RuneCountInString(q.Question) > MaxUserInputQuestionLength {
			return nil, fmt.Errorf("questions[%d].question must contain 1-%d characters", i, MaxUserInputQuestionLength)
		}
		if len(q.Options) < 2 || len(q.Options) > MaxUserInputOptions {
			return nil, fmt.Errorf("questions[%d].options must contain 2-%d items", i, MaxUserInputOptions)
		}
		q.Options = append([]UserInputOption(nil), q.Options...)
		labels := make(map[string]bool, len(q.Options))
		for j, option := range q.Options {
			option.Label, option.Description = strings.TrimSpace(option.Label), strings.TrimSpace(option.Description)
			if option.Label == "" || utf8.RuneCountInString(option.Label) > 80 {
				return nil, fmt.Errorf("questions[%d].options[%d].label must contain 1-80 characters", i, j)
			}
			if strings.EqualFold(option.Label, "other") || option.Label == "其他" || option.Label == "自定义" {
				return nil, fmt.Errorf("questions[%d].options[%d] must not provide the interface's built-in custom answer", i, j)
			}
			if labels[option.Label] {
				return nil, fmt.Errorf("questions[%d].options[%d].label %q is duplicated", i, j, option.Label)
			}
			labels[option.Label] = true
			if option.Description == "" || utf8.RuneCountInString(option.Description) > 500 {
				return nil, fmt.Errorf("questions[%d].options[%d].description must contain 1-500 characters", i, j)
			}
			q.Options[j] = option
		}
		out[i] = q
	}
	return out, nil
}

func validUserInputID(id string) bool {
	if len(id) == 0 || len(id) > 64 || id[0] < 'a' || id[0] > 'z' {
		return false
	}
	for _, c := range id[1:] {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// waits reports whether a call's arguments ask to wait: anything but an
// explicit false does.
func waits(raw json.RawMessage) bool {
	var args struct {
		Wait *bool `json:"wait"`
	}
	if json.Unmarshal(raw, &args) != nil || args.Wait == nil {
		return true
	}
	return *args.Wait
}

func (t *RequestUserInput) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	if !waits(raw) {
		if t.Async == nil {
			return Result{}, fmt.Errorf("%s with wait false is unavailable here; ask with wait true if the answer is needed", RequestUserInputName)
		}
		return (&RequestUserInputAsync{Broker: t.Async}).execute(ctx, raw, RequestUserInputName)
	}
	if t.Broker == nil {
		return Result{}, fmt.Errorf("%s is unavailable without an interactive user", RequestUserInputName)
	}
	if err := t.ValidateArgs(raw); err != nil {
		return Result{}, err
	}
	var args struct {
		Questions []UserInputQuestion `json:"questions"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return Result{}, err
	}
	questions, err := NormalizeUserInputQuestions(args.Questions)
	if err != nil {
		return Result{}, err
	}
	callID := mcpobserve.MetadataFrom(ctx).ToolCallID
	if callID == "" {
		return Result{}, fmt.Errorf("%s requires a host-owned tool call ID", RequestUserInputName)
	}
	answers, err := t.Broker.Ask(ctx, UserInputRequest{CallID: callID, Questions: questions})
	if err != nil {
		return Result{Text: err.Error()}, err
	}
	response := UserInputResponse{Questions: questions, Answers: answers}
	text, err := json.Marshal(response)
	if err != nil {
		return Result{}, err
	}
	return Result{Text: string(text), Details: UserInputDetails{Questions: questions, Answers: answers}}, nil
}
