package web

import (
	"context"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	json "github.com/go-json-experiment/json"
	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Display-only presence is independent of the one-use control ticket. It can
// neither create a lease nor extend the lifetime of an existing one.
const displayTTL = 12 * time.Second

type diveDisplays struct {
	mu     sync.Mutex
	active map[activityKey]*diveConversation
}

type displayPulse struct {
	ID       string `json:"display_id"`
	Agent    string `json:"agent"`
	Sequence int64  `json:"sequence"`
	Phase    string `json:"phase"`
}

// The browser reports microphone state only. Text comes from the selected
// run's plain user message, accepted edits and public assistant replies.
func (s *Server) diveDisplay(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.computerOwner(w, r)
	if !ok {
		return
	}
	var q displayPulse
	if json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 1024), &q, json.RejectUnknownMembers(true)) != nil ||
		len(q.ID) != 32 || q.Sequence < 1 || q.Agent == "" ||
		(q.Phase != "listening" && q.Phase != "speaking" && q.Phase != "talking" && q.Phase != "muted" && q.Phase != "off") {
		writeErr(w, 400, cu.ErrDenied)
		return
	}
	if _, err := hex.DecodeString(q.ID); err != nil {
		writeErr(w, 400, cu.ErrDenied)
		return
	}
	if q.Phase != "off" {
		a, ok := s.mgr.studio.get(q.Agent)
		if !ok || a.Status != "ready" || a.Deleted || !s.authorsStudioAgent(r, a.ID) || !toolSelected(a.Tools, tools.ComputerName) {
			writeErr(w, 403, cu.ErrDenied)
			return
		}
	}
	key := activityKey{owner.AccountID, r.PathValue("device")}
	if !s.diveDisplays.update(key, q, s.mgr.cfg.Computers.Gateway) {
		writeErr(w, 409, cu.ErrDenied)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

type diveConversation struct {
	registry           *diveDisplays
	key                activityKey
	id, agent, session string
	device             *cu.DiveDisplay
	wake               chan struct{}
	// All fields below, including the task generation, are protected by
	// registry.mu. Only the writer goroutine touches the websocket.
	sequence                 int64
	expires, hide            time.Time
	timer                    *time.Timer
	phase, run, user, answer string
	referenceGoal            string // Direct user text, never included in display packets.
	paused                   bool
	// Snapshots can coalesce, dialogue lines cannot. No full transcript
	// remains in the gateway once the connection writer consumes the queue.
	history   bool
	nextIndex int64
	pending   []protocol.DiveHistoryEntry
}

func (r *diveDisplays) update(key activityKey, q displayPulse, gateway *cu.Gateway) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.active[key]
	if d != nil && !time.Now().Before(d.expires) {
		d.closeLocked()
		d = nil
	}
	if d == nil {
		if q.Phase == "off" {
			return true
		}
		// A heartbeat from a retired tab cannot reopen a dialogue.
		if q.Sequence != 1 {
			return false
		}
		sink, err := gateway.OpenDiveDisplay(key.principal, key.device)
		if err != nil {
			return false
		}
		if r.active == nil {
			r.active = make(map[activityKey]*diveConversation)
		}
		d = &diveConversation{registry: r, key: key, id: q.ID, agent: q.Agent, device: sink, history: sink.SupportsHistory(), wake: make(chan struct{}, 1)}
		r.active[key] = d
		d.timer = time.AfterFunc(displayTTL, d.expire)
		go d.write()
	}
	if d.id != q.ID || d.agent != q.Agent || q.Sequence <= d.sequence {
		return false
	}
	if q.Phase == "off" {
		d.closeLocked()
		return true
	}
	d.phase, d.sequence = q.Phase, q.Sequence
	d.expires = time.Now().Add(displayTTL)
	d.timer.Reset(displayTTL)
	d.notify()
	return true
}

func (r *diveDisplays) lookup(key activityKey, agent, sid, id string) *diveConversation {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.active[key]
	if d == nil || d.id != id || d.agent != agent || (d.session != "" && d.session != sid) || !time.Now().Before(d.expires) {
		return nil
	}
	d.session = sid
	return d
}

func (r *diveDisplays) revoke(owner, device string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, d := range r.active {
		if key.principal == owner && (device == "" || key.device == device) {
			d.closeLocked()
		}
	}
}

func (d *diveConversation) expire() {
	d.registry.mu.Lock()
	defer d.registry.mu.Unlock()
	if d.registry.active[d.key] == d && !time.Now().Before(d.expires) {
		d.closeLocked()
	}
}

func (d *diveConversation) closeLocked() {
	delete(d.registry.active, d.key)
	d.timer.Stop()
	d.phase, d.run, d.user, d.answer = "off", "", "", ""
	d.referenceGoal = ""
	d.pending = nil
	d.notify()
}

func (d *diveConversation) notify() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Slow display updates never hold up model inference, pause or device I/O.
// Send the latest preview together with the next ordered transcript fragment.
func (d *diveConversation) write() {
	for range d.wake {
		d.registry.mu.Lock()
		if !d.history && !time.Now().Before(d.hide) {
			d.user, d.answer = "", ""
		}
		phase, user, answer := d.phase, d.user, d.answer
		if d.run != "" && phase != "speaking" && phase != "talking" {
			if d.paused {
				phase = "paused"
			} else {
				phase = "working"
			}
		}
		var entry *protocol.DiveHistoryEntry
		if len(d.pending) > 0 {
			next := d.pending[0]
			entry = &next
			d.pending[0] = protocol.DiveHistoryEntry{}
			d.pending = d.pending[1:]
			if len(d.pending) > 0 {
				d.notify()
			} else {
				d.pending = nil
			}
		}
		d.registry.mu.Unlock()
		err := d.device.ShowEntry(context.Background(), phase, user, answer, entry)
		if phase == "off" {
			return
		}
		if err != nil {
			d.registry.mu.Lock()
			if d.registry.active[d.key] == d {
				d.closeLocked()
			}
			d.registry.mu.Unlock()
			return
		}
	}
}

func bubbleText(text string) string {
	var b strings.Builder
	const limit = protocol.MaxDiveTextBytes
	space := false
	for _, c := range text {
		if unicode.Is(unicode.Cf, c) {
			continue
		}
		if unicode.IsSpace(c) || unicode.IsControl(c) {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(c)
		if b.Len() > limit {
			s := b.String()
			n := limit - len("…")
			for !utf8.RuneStart(s[n]) {
				n--
			}
			return strings.TrimSpace(s[:n]) + "…"
		}
	}
	return b.String()
}

func (d *diveConversation) change(run string, begin bool, apply func()) {
	if d == nil || run == "" {
		return
	}
	r := d.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[d.key] != d || !time.Now().Before(d.expires) || (!begin && d.run != run) {
		return
	}
	apply()
	d.notify()
}

func (d *diveConversation) begin(run, prompt string) {
	d.change(run, true, func() {
		d.referenceGoal = ""
		d.run, d.user, d.answer, d.paused = run, bubbleText(prompt), "", false
		d.appendLine("user", prompt)
		d.hide = time.Now().Add(displayTTL)
	})
}
func (d *diveConversation) pause(run string, paused bool) {
	d.change(run, false, func() { d.paused = paused })
}
func (d *diveConversation) edit(run, text string) {
	d.change(run, false, func() {
		d.user, d.answer = bubbleText(text), ""
		d.appendLine("user", text)
		d.hide = time.Now().Add(displayTTL)
	})
}
func (d *diveConversation) reply(run string, e Event) {
	if e.Type != EvMessage || e.Role != "assistant" || (e.RunID != "" && e.RunID != run) {
		return
	}
	var parts []string
	for _, block := range e.Content {
		if block.Type == llm.BlockToolUse || block.Type == llm.BlockToolResult {
			return
		}
		if block.Type == llm.BlockText {
			parts = append(parts, block.Text)
		}
	}
	public := strings.Join(parts, "\n")
	text := bubbleText(public)
	if text == "" {
		return
	}
	d.change(run, false, func() {
		d.answer = text
		d.appendLine("assistant", public)
		d.hide = time.Now().Add(displayTTL)
	})
}
func (d *diveConversation) end(run string, clear bool) {
	d.change(run, false, func() {
		d.run, d.paused = "", false
		if clear {
			d.user, d.answer = "", ""
		}
	})
}

// appendLine is called under the registry lock. UTF-8 is cut only at rune
// boundaries. Blank lines inside an answer and repeated messages are kept.
func (d *diveConversation) appendLine(role, raw string) {
	if !d.history {
		return
	}
	const maxLine = 1 << 20
	text := strings.TrimSpace(strings.Map(func(c rune) rune {
		switch c {
		case '\n', '\u2028', '\u2029':
			return '\n'
		case '\t':
			return ' '
		}
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			return -1
		}
		return c
	}, strings.ReplaceAll(raw, "\r\n", "\n")))
	if text == "" {
		return
	}
	if len(text) > maxLine {
		text = "本条消息过长，请在 Pogo 网页查看全文。"
	}
	d.nextIndex++
	for part := int64(1); len(text) > 0; part++ {
		n := min(len(text), protocol.MaxDivePartBytes)
		for n < len(text) && !utf8.RuneStart(text[n]) {
			n--
		}
		d.pending = append(d.pending, protocol.DiveHistoryEntry{Index: d.nextIndex, Role: role, Text: text[:n], Part: part, Last: n == len(text)})
		text = text[n:]
	}
}
