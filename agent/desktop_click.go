package agent

import (
	"encoding/json"
	"strings"

	strict "github.com/go-json-experiment/json"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/tools"
)

// Click status is out-of-band decision metadata. It is never inferred
// from an answer, nor passed to the desktop tool, history, or speech.
func clickFinish(raw []byte) (string, string, bool) {
	var f struct {
		Action  string          `json:"action"`
		Text    string          `json:"text"`
		Outcome json.RawMessage `json:"outcome"`
	}
	if len(raw) > protocol.MaxBytes || strict.Unmarshal(raw, &f, strict.RejectUnknownMembers(true)) != nil ||
		f.Action != "finish" || strings.TrimSpace(f.Text) == "" {
		return "", "", false
	}
	var value string
	if json.Unmarshal(f.Outcome, &value) != nil || (value != "completed" && value != "needs_target" && value != "failed") {
		value = "needs_target"
	}
	return f.Text, value, true
}

// A readback has no tools. Extract exactly one JSON answer, accepting a
// Markdown fence from providers that use it. Never turn text into a click.
func clickAnswer(text string) (string, string) {
	payload := strings.TrimSpace(text)
	if strings.HasPrefix(payload, "```") && strings.HasSuffix(payload, "```") && len(payload) >= 6 {
		payload = strings.TrimSpace(strings.TrimPrefix(payload[3:len(payload)-3], "json"))
	}
	if !strings.HasPrefix(payload, "{") {
		return text, "needs_target"
	}
	if reply, value, ok := clickFinish([]byte(payload)); ok {
		return reply, value
	}
	// Never render a malformed action envelope as user-visible speech.
	return "", "needs_target"
}

func singleClickPolicy(s tools.ComputerState) string {
	const answer = `Use {"action":"finish","text":"<concise reply in the user's language>","outcome":"<status>"} in this order. Status: completed only for a visibly verified result; needs_target if unclear, wrong target or missing result (ask one short locating question); failed for a definite blocker. Never ask to restart.`
	if s.Phase != "react" || !s.HasOperation("click") {
		return "Read only. Use the latest overview, detail and popup labels to verify the requested result. Report visible names or count only if supported. A click receipt proves delivery only. " + WindowEvidence + " Return JSON text only, no tools or Markdown fences. " + answer
	}
	intro := ""
	if s.ClarifiedClick {
		intro = "The latest correction supersedes all earlier positions. Locate the target afresh. "
	}
	return intro + `One single click at most. For a collapsed window group near search or an edge, match a dock button by label and nearby landmarks, not desktop shortcuts. Check its reported center [x,y] against this overview and detail. Never count pinned icons as open windows. Only for one unmistakable visible target use {"action":"act","op":{"kind":"click","x":X,"y":Y}} at the target center in integer OVERVIEW pixels from top left. Never use crop-relative coordinates. Return only that computer call. Host checks the result. If already satisfied, ambiguous or blocked, finish without a click. ` + answer
}
