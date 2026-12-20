package agent

import (
	"errors"
	"strings"

	"github.com/yosukeno/pogo/llm"
)

// An empty reply is not an answer.
//
// A model sometimes ends its turn with nothing in it: no tool call and no text,
// or thinking alone. The loop used to take that for the model being finished, so
// the run was reported as completed: a person saw a run stop without a word, and
// a driver saw a success it could build on.
//
// The first empty reply of a run now earns the model one notice asking for an
// answer, the next tool call, or what is in the way. A second one, anywhere in
// the same run, ends it as EndEmptyReply. So does a first one when there is no
// turn left to ask in. The notice is spent once per run, like the tool-protocol
// correction: a model that keeps going quiet is not fixed by being asked again,
// and without a turn limit (the web app sets none) asking every time has no end.
//
// One empty reply is an answer: the one that follows a reminder sent because
// the model had finished. The loop's reminders at the end of a run (the task
// list, the completion audit, the reviewer's findings and the rest) ask a model
// that has just answered to look again. If it comes back with nothing, having
// called no tool and heard nothing new from the user, it has nothing to add and
// the answer it gave stands: the loop restores that answer as the reply and
// the run ends completed. Treating it as an empty reply reported a run that
// had answered as unfinished, with nothing where its answer should be.
//
// A reply the provider's output cap cut short is not this: that is max_tokens,
// with its own continuation and its own end reason.

// emptyReply reports a reply that holds nothing for anyone: no tool call and no
// visible text. Thinking does not count; it is not the answer, and the request
// that follows does not carry it as one.
func emptyReply(m llm.Message) bool {
	if len(m.ToolCalls()) != 0 {
		return false
	}
	for _, b := range m.Content {
		switch b.Type {
		case llm.BlockText:
			if strings.TrimSpace(b.Text) != "" {
				return false
			}
		case llm.BlockThinking:
		default:
			// An image or a file is content, whatever the text says.
			return false
		}
	}
	return true
}

const emptyReplyNotice = NoticePrefix + "Your previous reply was empty: it had no text and no tool call, so nothing " +
	"reached the user. If the task is finished, give your final answer now: what you did and what you found. If it " +
	"is not, continue with the next tool call. If something is in the way, say what it is. Another empty reply will " +
	"end the run as unfinished."

var (
	errEmptyReplyAgain = errors.New("the model ended its turn with an empty reply (no text and no tool call) " +
		"again, after being asked for an answer")
	errEmptyReplyLast = errors.New("the model ended its turn with an empty reply (no text and no tool call) " +
		"and no turn was left to ask again")
)
