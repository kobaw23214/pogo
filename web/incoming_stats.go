package web

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/yosukeno/pogo/diff"
)

const (
	incomingStatsIntervalMS = 1000
	maxIncomingStatsBytes   = 256 << 10
	// writePreviewIntervalMS is how often a write replacing a file is compared
	// with it again: often enough that a change shows while it is typed.
	writePreviewIntervalMS = 400
	// maxWritePreviewRows is how many rows of the change so far an event carries.
	maxWritePreviewRows = 40
	// maxWriteBasePathBytes is how far into a write's arguments its path is
	// looked for, to read the file it replaces.
	maxWriteBasePathBytes = 4 << 10
)

func updateIncomingPreviewStats(call *IncomingCall, ts int64) (int, int) {
	if call.Name != "write" && call.Name != "edit" {
		return 0, 0
	}
	if len(call.raw) > maxIncomingStatsBytes {
		return call.PreviewAdded, call.PreviewRemoved
	}
	interval := int64(incomingStatsIntervalMS)
	if call.base != nil {
		interval = writePreviewIntervalMS
	}
	if call.statAt != 0 && ts-call.statAt < interval {
		return call.PreviewAdded, call.PreviewRemoved
	}
	call.statAt = ts
	if call.Name == "write" {
		content, _ := partialJSONField(call.raw, "content")
		if call.base != nil {
			// A write replacing a file: the change so far, not every line typed
			// counted as new (11-28: "+406" for a three-line change).
			typed := content[:strings.LastIndexByte(content, '\n')+1]
			pv, ok := diff.Streaming(*call.base, typed, 2, maxWritePreviewRows)
			next := &WritePreview{Base: pv.Base, Reached: pv.Reached, Over: !ok}
			if ok {
				call.PreviewAdded, call.PreviewRemoved = pv.Added, pv.Removed
				next.Diff, next.Earlier = pv.Body, pv.Earlier
			}
			if call.WritePreview == nil || *call.WritePreview != *next {
				call.WritePreview, call.previewChanged = next, true
			}
			return call.PreviewAdded, call.PreviewRemoved
		}
		call.PreviewAdded, call.PreviewRemoved = diff.Stat("", content)
		return call.PreviewAdded, call.PreviewRemoved
	}
	oldValues := partialJSONFields(call.raw, "oldText")
	newValues := partialJSONFields(call.raw, "newText")
	call.PreviewAdded, call.PreviewRemoved = 0, 0
	for i, oldText := range oldValues {
		newText := ""
		if i < len(newValues) {
			newText = newValues[i]
		}
		added, removed := diff.FragmentStat(oldText, newText)
		call.PreviewAdded += added
		call.PreviewRemoved += removed
	}
	return call.PreviewAdded, call.PreviewRemoved
}

func partialJSONFields(raw, key string) []string {
	var out []string
	for offset := 0; offset < len(raw); {
		value, end, ok := partialJSONFieldAt(raw, key, offset)
		if !ok {
			break
		}
		out = append(out, value)
		if end <= offset {
			break
		}
		offset = end
	}
	return out
}

func partialJSONField(raw, key string) (string, bool) {
	value, _, ok := partialJSONFieldAt(raw, key, 0)
	return value, ok
}

// closedJSONField is a string field whose closing quote has arrived: a path
// read before it has is part of one.
func closedJSONField(raw, key string) (string, bool) {
	value, _, ok, closed := partialJSONFieldState(raw, key, 0)
	return value, ok && closed
}

func partialJSONFieldAt(raw, key string, offset int) (string, int, bool) {
	value, end, ok, _ := partialJSONFieldState(raw, key, offset)
	return value, end, ok
}

// partialJSONFieldState is partialJSONFieldAt saying also whether the value's
// closing quote has arrived.
func partialJSONFieldState(raw, key string, offset int) (string, int, bool, bool) {
	pattern := regexp.MustCompile(`"` + regexp.QuoteMeta(key) + `"\s*:\s*"`)
	match := pattern.FindStringIndex(raw[offset:])
	if match == nil {
		return "", offset, false, false
	}
	start := offset + match[1]
	escaped := false
	closed := false
	end := len(raw)
	var encoded strings.Builder
	for i := start; i < len(raw); i++ {
		char := raw[i]
		if escaped {
			encoded.WriteByte('\\')
			encoded.WriteByte(char)
			escaped = false
			continue
		}
		if char == '\\' {
			escaped = true
			continue
		}
		if char == '"' {
			closed = true
			end = i + 1
			break
		}
		encoded.WriteByte(char)
	}
	if escaped {
		encoded.WriteByte('\\')
	}
	value := encoded.String()
	if !closed {
		value = trimDanglingJSONEscape(value)
	}
	if decoded, ok := decodeJSONString(value); ok {
		return decoded, end, true, closed
	}
	return decodeJSONStringBestEffort(value), end, true, closed
}

func decodeJSONString(value string) (string, bool) {
	var decoded string
	if err := json.Unmarshal([]byte(`"`+value+`"`), &decoded); err != nil {
		return "", false
	}
	return decoded, true
}

var danglingJSONUnicode = regexp.MustCompile(`\\u[0-9a-fA-F]{0,3}$`)

func trimDanglingJSONEscape(value string) string {
	value = danglingJSONUnicode.ReplaceAllString(value, "")
	if len(value) > 0 && value[len(value)-1] == '\\' {
		value = value[:len(value)-1]
	}
	return value
}

func decodeJSONStringBestEffort(value string) string {
	return strings.NewReplacer(
		`\n`, "\n",
		`\r`, "\r",
		`\t`, "\t",
		`\"`, `"`,
		`\\`, `\`,
	).Replace(value)
}
