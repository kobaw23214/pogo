package agent

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// A preview is ephemeral and scoped to the controlling page. Never publish
// computer deltas to the transcript, the event hub or the device history.
type divePreviewer interface {
	DivePreviewEnabled() bool
	DivePreview(context.Context, string)
}

var finishPrefix = regexp.MustCompile(`^\s*\{\s*"action"\s*:\s*"finish"\s*,\s*"text"\s*:\s*"`)

func finishPreview(raw string) string {
	loc := finishPrefix.FindStringIndex(raw)
	if loc == nil {
		return ""
	}
	s := raw[loc[1]-1:]
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			tail := strings.TrimSpace(s[i+1:])
			if tail != "" && tail != "}" {
				return ""
			}
			s = s[:i]
			i = len(s)
		}
	}
	var text string
	if !utf8.ValidString(s) || json.Unmarshal([]byte(s+`"`), &text) != nil {
		return ""
	}
	return strings.TrimSuffix(text, "\uFFFD")
}

func diveDeltas(ctx context.Context, driver tools.ComputerController, st tools.ComputerState, readback bool) func(llm.Delta) {
	dst, ok := driver.(divePreviewer)
	if !ok || !dst.DivePreviewEnabled() || st.InventoryScope != "" || !st.FullDesktop || !st.Realtime || !slices.Contains(st.Actions, "finish") {
		return nil
	}
	var raw strings.Builder
	var id, last string
	var blocked, started bool
	checkTotal := foregroundItems(st) != ""
	return func(d llm.Delta) {
		if blocked || ctx.Err() != nil {
			return
		}
		var text string
		switch d.Kind {
		case llm.DeltaToolCallStart:
			blocked = readback || started || d.ToolName != tools.ComputerName || d.ToolID == ""
			id, started = d.ToolID, true
		case llm.DeltaToolCallArgs:
			if readback || !started || d.ToolID != id {
				blocked = true
				break
			}
			if raw.Len()+len(d.Text) > 32<<10 {
				blocked = true
				break
			}
			raw.WriteString(d.Text)
			text = finishPreview(raw.String())
			if text == "" {
				return
			}
		case llm.DeltaText:
			if !readback {
				return
			}
			if raw.Len()+len(d.Text) > 16<<10 {
				blocked = true
				break
			}
			raw.WriteString(d.Text)
			text = raw.String()
			if st.OneClick() {
				// Only the text property can stream. Never voice a status,
				// control envelope or code fence from a partial response.
				text = finishPreview(text)
				if text == "" {
					return
				}
				break
			}
			// A serialized final tool envelope is parsed only when
			// complete. Don't read the transport JSON to the user.
			if strings.HasPrefix(strings.TrimSpace(text), "{") {
				return
			}
		default:
			return
		}
		// Keep streaming ordinary speech. A status-bar number must not
		// reach TTS before it has been reconciled with the final answer.
		if checkTotal {
			if label := statusLabel.FindStringIndex(text); label != nil {
				if i := strings.IndexAny(text[label[1]:], "0123456789"); i >= 0 {
					text = text[:label[1]+i]
				}
			}
		}
		if !blocked && (utf8.RuneCountInString(text) > 4096 || !strings.HasPrefix(text, last)) {
			blocked = true
		}
		if blocked {
			text = ""
		}
		if text != last {
			last = text
			dst.DivePreview(ctx, text)
		}
	}
}
