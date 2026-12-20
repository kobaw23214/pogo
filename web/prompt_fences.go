package web

import "github.com/yosukeno/pogo/internal/tagfence"

// The requests this package builds that hand a model text as data inside a
// named element, and the fence that keeps that text from closing the element
// itself (internal/tagfence): a conversation to suggest a next message for, to
// recap, or to take memory notes from; a memory and a transcript to organise;
// what a background task came back with; a question asked beside a run; a
// drawn block of an answer to write again.
//
// Each of those texts can hold what a tool read — a page, a file, a command's
// output — and with it, on purpose or not, the closing tag of the element it
// is about to be put in. One fence per request, naming every element of that
// request: a closing tag of any of them is out of place anywhere inside it.
//
// Elements whose content is written with encoding/json need none, since the
// encoding escapes angle brackets: the notifications of background commands,
// work items and standing services, a sentinel's observations.
var (
	// chatHistoryFence is for the three requests that carry a rendered
	// conversation: follow-up suggestions, the recap, memory extraction.
	chatHistoryFence = tagfence.New("chat_history", "outcome", "memory_index")
	// consolidationFence is for memory consolidation's two calls.
	consolidationFence = tagfence.New("memory", "transcript")
	// taskNotificationFence is for the message a finished background
	// subagent wakes the conversation with, which is in the user's role.
	taskNotificationFence = tagfence.New("task-notification")
	// sideQuestionFence is for the one message a side question adds.
	sideQuestionFence = tagfence.New("progress", "earlier", "side_question")
	// workflowResourceFence is for the Skills and shortcuts frozen onto a
	// workflow node, whose text goes into that node's prompt.
	workflowResourceFence = tagfence.New("bound_skill", "bound_shortcut")
	// diagramRepairFence is for the block a repair is asked to write again
	// and what a parser said of the answer before (diagram_repair.go): a
	// model wrote the block, after reading whatever the conversation read.
	diagramRepairFence = tagfence.New("drawing_block", "problem")
)
