package agent

import (
	"errors"
	"fmt"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// A cut-off is a reply that stopped before it was usable, after part of it had
// already been shown. Two arrive with the provider's own verdict on a delivered
// stream, and one is the stream itself breaking:
//
//   - llm.StopRepetition: the model fell into repeating itself (Zhipu's "repeat").
//   - llm.StopProviderError: the provider's inference failed partway through, after
//     output had already been shown (Zhipu's "network_error"). Before any output
//     the client replays the request itself, like a dropped connection.
//   - llm.StopInterrupted: the connection dropped, the stream ended without a
//     completion, or it went quiet until the client's watchdog gave up on it —
//     again after output had been shown, since before that the client replays
//     the request itself. The client reports this as an error, because nothing
//     was settled; interruptedReply turns it into a cut-off.
//
// Until 2026-11 all three ended the whole run as a transport error. On
// Terminal-Bench's polyglot-c-py, glm-5.3-flash spent ten turns on the task and
// then lost all of it to a single reply whose reasoning had collapsed into a
// repeated shell-quoting fragment; a provider route that dropped two connections
// in sixty requests cost a run each time one of them was mid-reply.
//
// The loop now treats a cut-off like a protocol issue: the reply is recorded
// without its effects, the model is told what happened, and the next turn runs
// under the usual budgets. Nothing is replayed by this: a cut-off reply never
// reached the tools, and every earlier call is in the history with its result,
// so asking again repeats no effect.

// NoticePrefix opens every message the loop itself puts into a conversation in
// the user's role: the checkpoint and closing reminders, the citation and
// evidence checks, and the cut-off notices below. It tells the model whose the
// message is, and it is how a transcript from before messages were marked
// (llm.Message.Origin, set by notify) is read, by the host and by the page's
// timeline alike: there, a notice without it is counted and quoted as the
// user's.
//
// It is not how the host itself tells the loop's bookkeeping from something a
// person said any more — a person can type it. That is the mark's job, and
// what reads a transcript asks session.IsNotice.
const NoticePrefix = "[pogo] "

// maxCutoffRetries is how many cut-offs in a row the model is told about and asked
// again. One retry usually recovers — sampling differs the second time, and an
// inference failure or a dropped connection is transient — so more in a row than
// this is no longer bad luck, and the run ends. All kinds count together, so
// alternating between them cannot go round for ever.
const maxCutoffRetries = 2

// cutoffKind is what the loop does about one kind of cut-off.
type cutoffKind struct {
	// notice is what the model reads after its reply was discarded.
	notice string
	// end and why are how the run ends once the retries are spent.
	end EndReason
	why string
	// backoff waits before asking again: a provider that just failed mid-reply
	// is given the same breathing room the client gives a failed request.
	backoff bool
	// retry is the kind the loop's retry event carries, so an interface can say
	// "the reply was interrupted, asking again" without reading the reason.
	retry llm.RetryKind
}

// interruptedNotice is the notice for a stream that broke. Its second sentence
// is the one that matters: the half reply the model can no longer see may have
// been its plan to call a tool it had already called, and the results above are
// the only record of what really ran.
const interruptedNotice = NoticePrefix + "Your previous reply was cut off partway through by a connection failure " +
	"between pogo and the model provider, and it has been discarded: none of its text or tool calls took effect. " +
	"Tool calls from your earlier replies did run, and their results are above; do not run them again. " +
	"Continue the task from where it stood before the interrupted reply."

var cutoffs = map[llm.StopReason]cutoffKind{
	llm.StopRepetition: {
		notice: NoticePrefix + "Your previous reply was cut off by the model provider because it had started repeating the same " +
			"output, and it has been discarded: none of its text or tool calls took effect. Continue the task from " +
			"where it stood before that reply. Do not regenerate the same output; approach that step differently, " +
			"for example by splitting it into smaller steps, or by writing long or heavily quoted content to a file " +
			"with a tool instead of spelling it out inline.",
		// Stuck rather than unlucky. Reported as stagnation for the same reason the
		// identical-results check is: a run started again from this history is
		// likely to fall into the same loop.
		end:   EndStagnation,
		why:   "the model kept repeating itself",
		retry: llm.RetryRepetition,
	},
	llm.StopProviderError: {
		notice: NoticePrefix + "Your previous reply was interrupted by an error on the model provider's side, and it has been " +
			"discarded: none of its text or tool calls took effect. Continue the task from where it stood before " +
			"that reply.",
		// The provider kept failing, which says nothing about the task: the same
		// verdict as a model call that never returned.
		end:     EndTransportError,
		why:     "the provider's inference kept failing partway through",
		backoff: true,
		retry:   llm.RetryProviderError,
	},
	llm.StopInterrupted: {
		notice: interruptedNotice,
		// The connection kept breaking, which says nothing about the task and is
		// not cured by starting the same run again: a transport error, as it was
		// when the first break ended the run outright.
		end:     EndTransportError,
		why:     "the connection to the provider kept failing partway through replies",
		backoff: true,
		retry:   llm.RetryInterrupted,
	},
}

// interruptedReply turns a stream that broke mid-reply (llm.StreamInterruptedError)
// into a cut-off reply: the reasoning that had streamed, for the record, and
// nothing that can act. The usage and timing the client observed before the
// break stay on the response. The second result is the failure itself, kept so
// that a run which ends on its third interruption can still say what broke; any
// other error comes back untouched as the third.
func interruptedReply(resp llm.Response, err error) (llm.Response, error, error) {
	var interrupted *llm.StreamInterruptedError
	if !errors.As(err, &interrupted) {
		return resp, nil, err
	}
	msg := llm.Message{Role: llm.RoleAssistant}
	if interrupted.Thinking != "" {
		msg.Content = []llm.Block{{Type: llm.BlockThinking, Text: interrupted.Thinking}}
	}
	resp.Message, resp.StopReason, resp.ProtocolIssue = msg, llm.StopInterrupted, nil
	return resp, err, nil
}

// cutoffError is how a run reports ending on too many cut-offs in a row. cause is
// the transport failure behind the last one when it was an interruption, and
// nil for the provider's own verdicts, which carry no error.
func cutoffError(n int, kind cutoffKind, cause error) error {
	if cause != nil {
		return fmt.Errorf("the provider cut off %d replies in a row: %s: %w", n, kind.why, cause)
	}
	return fmt.Errorf("the provider cut off %d replies in a row: %s", n, kind.why)
}

// cutoffBackoff is the wait before asking again after the n-th provider failure
// in a row (1-based). A variable so tests do not sleep.
var cutoffBackoff = func(n int) time.Duration { return llm.RetryDelay(n - 1) }

// keepReasoning is a cut-off reply with nothing left that could act: repeated or
// unfinished text, and tool calls that may be truncated mid-argument. The
// reasoning stays for the record; it is never replayed to a provider, and an
// assistant message with nothing else in it is not sent at all (llm/convert.go),
// so what the model sees next is its earlier history and the notice.
func keepReasoning(m llm.Message) llm.Message {
	kept := m
	kept.Content = nil
	for _, b := range m.Content {
		if b.Type == llm.BlockThinking {
			kept.Content = append(kept.Content, b)
		}
	}
	return kept
}
