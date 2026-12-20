package llm

import (
	"context"
	"log"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Host-side guards on a streaming reply (2026-11-19).
//
// A provider cuts a reply off for repeating itself only on the lines that say
// so (Zhipu's "repeat", StopRepetition); Aliyun's line streams on. And no
// provider stops a model that starts writing the other side of the
// conversation. On 11-19 a glm-5.3 reply that had just started a background
// command went on to write "等待。" for a screen, then a line "User: 查一下任务
// … 的当前状态" — a request nobody made — and spent the rest of its run, 259k
// tokens of input, carrying it out.
//
// A StreamGuard, put on a request's context by whoever owns the conversation
// (the agent loop), has the client watch the reply as it streams and cut it
// off:
//
//   - at a role line (CutRoleLine): a line of the visible text that opens with
//     "User:", "Human:" or "用户：", after a blank line and outside a code
//     block. What came before it stays; the line and everything after it, tool
//     calls included, never reach the history or a tool. The reply ends there
//     as an ordinary end of turn. A partial line that could still become one
//     is held back from the screen until it is decided.
//   - at a loop (CutRepetition): the visible text or the reasoning ending in one
//     unit with letters in it, repeated over and over, outside code blocks.
//     Reported as StopRepetition, the provider's own verdict's reason: the
//     agent loop discards the reply and asks again (agent/cutoff.go). With
//     EndOnRepetition, a loop in the visible text ends the reply where the
//     loop began instead.
//   - past a budget (CutTextBudget): more visible text than TextBudget runes,
//     for a reply that was told to end and goes on writing. Ended at the last
//     line or sentence end inside the budget.
//
// Tool-call arguments are never looked at: a file being written may repeat
// itself or hold a dialogue. Nor is a reply whose tool calls arrive as text
// (Compatibility): its envelope is not prose.
type StreamGuard struct {
	RoleLines  bool
	Repetition bool
	// EndOnRepetition ends a reply that loops in its visible text where the
	// loop began, like a role line, instead of reporting StopRepetition.
	EndOnRepetition bool
	// TextBudget, when positive, is how many runes of visible text the reply
	// may have.
	TextBudget int
	// StopWords are sent as the request's stop sequences. The field is
	// optional (optional.go): a provider that refuses it gets the request
	// again without it, and later requests leave it out.
	StopWords []string
}

// RoleStopWords are the stop sequences for a reply that is to end: the
// beginnings of a line in another speaker's voice.
var RoleStopWords = []string{"\nUser:", "\nHuman:", "\n用户："}

// CutKind says why a guard cut a reply off.
type CutKind string

const (
	CutRoleLine   CutKind = "role_line"
	CutRepetition CutKind = "repetition"
	CutTextBudget CutKind = "text_budget"
)

// Cut is a guard's cut of one reply, on Response.Cut.
type Cut struct {
	Kind CutKind
	// Thinking: the loop was in the reasoning, not in the visible text.
	Thinking bool
	// Dropped is the start of what was cut off (at most 200 runes), for the
	// record: the role line, the loop, the text past the budget.
	Dropped string
}

type streamGuardKey struct{}

// WithStreamGuard has the request made with ctx watched by g.
func WithStreamGuard(ctx context.Context, g *StreamGuard) context.Context {
	if g == nil {
		return ctx
	}
	return context.WithValue(ctx, streamGuardKey{}, g)
}

// StreamGuardFrom is the guard WithStreamGuard put on ctx, or nil.
func StreamGuardFrom(ctx context.Context) *StreamGuard {
	g, _ := ctx.Value(streamGuardKey{}).(*StreamGuard)
	return g
}

// logCut writes a cut to the server's log: what kind, never the text. A
// variable so that tests can read it.
var logCut = log.Printf

// SetCutLogger replaces where cuts are logged; nil puts the server's log back.
// For tests outside this package.
func SetCutLogger(f func(format string, args ...any)) {
	if f == nil {
		f = log.Printf
	}
	logCut = f
}

// The loop detector's measures. A loop is a unit of minUnit to maxUnit runes,
// with at least two letters in it and not one rune over and over, repeated at
// least loopRepeats(unit) times to the end of the text and covering at least
// minLoopRunes. Checked every repetitionStride bytes, on the last
// repetitionWindow bytes after the last code fence. Four repeats at the least:
// a table may repeat a pair of rows three times; nothing written for a reader
// says the same paragraph four times running.
const (
	minUnit          = 2
	maxUnit          = 400
	minLoopRunes     = 80
	repetitionStride = 32
	repetitionWindow = 8 << 10
)

func loopRepeats(unit int) int {
	return max(4, (minLoopRunes+unit-1)/unit)
}

// roleMarkers open a line in another speaker's voice.
var roleMarkers = []string{"User:", "User：", "USER:", "Human:", "Human：", "HUMAN:", "用户：", "用户:"}

// channelWatch follows one channel's lines: which part is inside a code block,
// and where a loop check last ran.
type channelWatch struct {
	scanned  int // bytes whose complete lines have been looked at
	inFence  bool
	fenceEnd int // byte just after the last fence line
	checked  int // length at the last loop check
}

// guardWatch is a guard at work on one reply.
type guardWatch struct {
	g        *StreamGuard
	text     channelWatch
	thinking channelWatch
	textOK   bool // the visible text is prose (not a text tool-call envelope)
}

func newGuardWatch(g *StreamGuard, textIsProse bool) *guardWatch {
	if g == nil || !(g.RoleLines || g.Repetition || g.TextBudget > 0) {
		return nil
	}
	return &guardWatch{g: g, textOK: textIsProse}
}

// textVerdict is what the guard says of the visible text so far: a cut, with
// how many bytes of the text are kept; or how many bytes may be shown now.
type textVerdict struct {
	cut  *Cut
	keep int
	show int
}

// onText looks at the visible text after a delta.
func (w *guardWatch) onText(text string) textVerdict {
	if w == nil || !w.textOK {
		return textVerdict{show: len(text)}
	}
	c := &w.text
	// Complete lines: fences, and role lines after a blank line.
	for {
		nl := strings.IndexByte(text[c.scanned:], '\n')
		if nl < 0 {
			break
		}
		start, end := c.scanned, c.scanned+nl
		line := text[start:end]
		c.scanned = end + 1
		if isFence(line) {
			c.inFence = !c.inFence
			c.fenceEnd = c.scanned
			continue
		}
		if w.g.RoleLines && !c.inFence && afterBlankLine(text, start) && isRoleLine(line) {
			return textVerdict{cut: w.cut(CutRoleLine, false, text[start:]), keep: start}
		}
	}
	show := len(text)
	// The line being written: a role line as soon as its marker is complete,
	// held back while it could still become one.
	if w.g.RoleLines && !c.inFence && c.scanned > 0 && afterBlankLine(text, c.scanned) {
		partial := text[c.scanned:]
		if isRoleLine(partial) {
			return textVerdict{cut: w.cut(CutRoleLine, false, partial), keep: c.scanned}
		}
		if partial != "" && rolePrefix(partial) {
			show = c.scanned
		}
	}
	if w.g.TextBudget > 0 && utf8.RuneCountInString(text) > w.g.TextBudget {
		keep := budgetCut(text, w.g.TextBudget)
		return textVerdict{cut: w.cut(CutTextBudget, false, text[keep:]), keep: keep}
	}
	if start, ok := w.loop(c, text); ok {
		if w.g.EndOnRepetition {
			return textVerdict{cut: w.cut(CutRepetition, false, text[start:]), keep: start}
		}
		return textVerdict{cut: w.cut(CutRepetition, false, text[start:]), keep: 0}
	}
	return textVerdict{show: show}
}

// finish is the last look at the visible text when the stream has ended: a
// loop in its last few bytes, which the stride skipped.
func (w *guardWatch) finish(text string) textVerdict {
	if w == nil || !w.textOK {
		return textVerdict{show: len(text)}
	}
	w.text.checked = -repetitionStride
	return w.onText(text)
}

// onThinking looks at the reasoning after a delta: a loop only.
func (w *guardWatch) onThinking(thinking string) *Cut {
	if w == nil || !w.g.Repetition {
		return nil
	}
	c := &w.thinking
	for {
		nl := strings.IndexByte(thinking[c.scanned:], '\n')
		if nl < 0 {
			break
		}
		line := thinking[c.scanned : c.scanned+nl]
		c.scanned += nl + 1
		if isFence(line) {
			c.inFence = !c.inFence
			c.fenceEnd = c.scanned
		}
	}
	if start, ok := w.loop(c, thinking); ok {
		return w.cut(CutRepetition, true, thinking[start:])
	}
	return nil
}

// loop runs the loop detector on a channel when the stride has passed.
func (w *guardWatch) loop(c *channelWatch, s string) (int, bool) {
	if !w.g.Repetition || c.inFence || len(s)-c.checked < repetitionStride {
		return 0, false
	}
	c.checked = len(s)
	from := max(c.fenceEnd, len(s)-repetitionWindow)
	for from < len(s) && !utf8.RuneStart(s[from]) {
		from++
	}
	start, ok := repeatingTail(s[from:])
	return from + start, ok
}

func (w *guardWatch) cut(kind CutKind, thinking bool, dropped string) *Cut {
	if r := []rune(dropped); len(r) > 200 {
		dropped = string(r[:200])
	}
	return &Cut{Kind: kind, Thinking: thinking, Dropped: dropped}
}

func isFence(line string) bool {
	t := strings.TrimLeft(line, " ")
	return len(line)-len(t) <= 3 && (strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~"))
}

// afterBlankLine: the line starting at start follows an empty line.
func afterBlankLine(text string, start int) bool {
	if start < 2 {
		return false
	}
	prev := strings.TrimRight(text[:start-1], " \t\r")
	return strings.HasSuffix(prev, "\n") || prev == ""
}

func isRoleLine(line string) bool {
	for _, m := range roleMarkers {
		if strings.HasPrefix(line, m) {
			return true
		}
	}
	return false
}

// rolePrefix: the line so far could still become a role line.
func rolePrefix(partial string) bool {
	for _, m := range roleMarkers {
		if strings.HasPrefix(m, partial) {
			return true
		}
	}
	return false
}

// budgetCut is where a text over budget runes ends: the last line end or
// sentence end in the budget's last 200 runes, or the budget itself.
func budgetCut(text string, budget int) int {
	at, n := 0, 0
	for i := range text {
		if n == budget {
			at = i
			break
		}
		n++
	}
	floor, n := 0, 0
	for i := range text {
		if n == max(0, budget-200) {
			floor = i
			break
		}
		n++
	}
	best := -1
	for _, mark := range []string{"\n", "。", "！", "？", ". ", "! ", "? "} {
		if i := strings.LastIndex(text[:at], mark); i >= floor && i+len(mark) > best {
			best = i + len(mark)
		}
	}
	if best > 0 {
		return best
	}
	return at
}

// repeatingTail finds a loop at the end of s and returns the byte offset where
// it begins.
func repeatingTail(s string) (int, bool) {
	r := []rune(s)
	n := len(r)
	for p := minUnit; p <= maxUnit && p*3 <= n; p++ {
		k := 0
		for k < n-p && r[n-1-k] == r[n-1-k-p] {
			k++
		}
		span := k + p
		if span < minLoopRunes || span/p < loopRepeats(p) {
			continue
		}
		if unit := r[n-p:]; !loopUnit(unit) {
			continue
		}
		// The loop begins at the first word or sentence boundary inside its
		// first repeat: the span may begin with the end of a unit that the
		// text before the loop happens to share, or in the middle of one.
		start := n - span
		for i := start; i < start+p && i < n; i++ {
			if i > 0 && (unicode.IsSpace(r[i-1]) || unicode.IsPunct(r[i-1])) {
				start = i
				break
			}
		}
		return len(string(r[:start])), true
	}
	return 0, false
}

// loopUnit: a unit worth calling a loop has two letters or more and is not
// one rune over and over (a rule of "=", a laugh).
func loopUnit(unit []rune) bool {
	letters, same := 0, true
	for i, c := range unit {
		if unicode.IsLetter(c) {
			letters++
		}
		if i > 0 && c != unit[0] {
			same = false
		}
	}
	return letters >= 2 && !same
}
