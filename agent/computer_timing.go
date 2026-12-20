package agent

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// ComputerDecisionSample is one Stream invocation, including a rejected
// proposal or a correction. StartedAt and EndedAt span the client call,
// including any wrappers. Timing's content offsets use its final HTTP
// attempt. Accepted means valid for review, not dispatched or verified.
// No prompt, model output, tool argument, provider text or provider ID is included.
type ComputerDecisionSample struct {
	StartedAt, EndedAt time.Time
	Model              string
	CallID             string // host-issued cu_ identifier, only on accepted tool proposals
	Attempt            int    // 1 for an initial decision, 2 for a same-view correction
	Outcome            string // accepted, finish, rejected, cancelled, error
	Reason             string // host-issued category only
	HTTPStatus         int
	Timing             llm.Timing
	Usage              llm.Usage
	UsageReported      bool
}

var computerModelName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)

// Snapshot counters before the decision loop folds a rejected attempt's
// usage into its replacement. The hook receives one value per response,
// never a reference to the private response or the controller's view.
func computerDecisionReporter(driver tools.ComputerController, client llm.Client, attempt int, start, end time.Time, resp llm.Response, err error) func(string, string, ...string) {
	monitor, ok := driver.(interface{ ComputerDecisionTiming(ComputerDecisionSample) })
	if !ok {
		return func(string, string, ...string) {}
	}
	sample := ComputerDecisionSample{
		StartedAt: start, EndedAt: end, Attempt: attempt, Timing: resp.Timing,
		HTTPStatus: resp.Timing.HTTPStatus, Usage: resp.Usage,
		UsageReported: resp.Timing.UsageReported || resp.Usage != (llm.Usage{}),
	}
	if name := client.Model(); computerModelName.MatchString(name) && !strings.Contains(name, "://") {
		sample.Model = name
	}
	if sample.HTTPStatus == 0 {
		var api *llm.APIError
		if errors.As(err, &api) {
			sample.HTTPStatus = api.Status
		}
	}
	return func(outcome, reason string, hostID ...string) {
		sample.Outcome, sample.Reason = outcome, reason
		if outcome == "accepted" && len(hostID) == 1 && strings.HasPrefix(hostID[0], "cu_") {
			sample.CallID = hostID[0]
		}
		monitor.ComputerDecisionTiming(sample)
	}
}

func computerStreamFailure(ctx context.Context, err error) (string, string) {
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "cancelled", "deadline"
		}
		return "cancelled", "cancelled"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled", "cancelled"
	}
	if issue := llm.ComputerRequestIssue(err); issue != "" {
		return "error", issue
	}
	var api *llm.APIError
	var interrupted *llm.StreamInterruptedError
	var protocol *llm.ToolProtocolIssue
	switch {
	case errors.Is(err, llm.ErrNoResponse):
		return "error", "no_response"
	case errors.Is(err, llm.ErrStreamStalled):
		return "error", "stream_stalled"
	case errors.Is(err, context.DeadlineExceeded):
		return "error", "timeout"
	case errors.As(err, &protocol):
		return "error", "protocol"
	case errors.As(err, &interrupted), errors.Is(err, llm.ErrIncompleteStream):
		return "error", "interrupted"
	case llm.IsContextOverflow(err):
		return "error", "context_overflow"
	case errors.As(err, &api):
		return "error", "http"
	default:
		return "error", "transport"
	}
}
