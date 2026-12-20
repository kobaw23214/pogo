package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

// fingerprintHistory is one message of every shape convert.go knows how to
// send, so that a mutation of any field has something to land on.
func fingerprintHistory() []Message {
	return []Message{
		{Role: RoleUser, Content: []Block{
			{Type: BlockText, Text: "look at this"},
			{Type: BlockImage, ImageRef: "uploads/a.png", ImageName: "a.png", ImageAlt: "a chart", DataURL: "data:image/png;base64,AAAA"},
			{Type: BlockFile, FilePath: "uploads/r.pdf", FileName: "r.pdf", FileKind: "pdf", FileSize: 2048},
		}},
		{Role: RoleAssistant, Content: []Block{
			{Type: BlockThinking, Text: "which file first"},
			{Type: BlockText, Text: "reading"},
			{Type: BlockToolUse, ID: "c1", Name: "read", Input: json.RawMessage(`{"path":"a.go"}`)},
		}},
		{Role: RoleUser, Content: []Block{
			{Type: BlockToolResult, ToolUseID: "c1", Text: "package a", Images: []Block{
				{Type: BlockImage, ImageRef: "shots/1.png", ImageAlt: "the page"},
			}},
		}},
		{Role: RoleAssistant, Content: []Block{{Type: BlockText, Text: "done"}}},
	}
}

func cloneHistory(msgs []Message) []Message {
	out := make([]Message, len(msgs))
	for i, m := range msgs {
		out[i] = m
		out[i].Content = make([]Block, len(m.Content))
		for j, b := range m.Content {
			out[i].Content[j] = b
			out[i].Content[j].Images = append([]Block(nil), b.Images...)
		}
	}
	return out
}

// wireOf is the request body's message list, with thinking replayed: the most
// a provider can receive of a history.
func wireOf(t *testing.T, msgs []Message) string {
	t.Helper()
	b, err := json.Marshal(toWireMessagesWithReasoning("", msgs, true))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The fingerprint is a stand-in for the bytes a provider keys its cache on, so
// the two have to move together: whatever changes the request changes the
// fingerprint, and what cannot reach a request does not.
func TestHistoryFingerprintMovesWithTheWireAndOnlyWithIt(t *testing.T) {
	base := fingerprintHistory()
	baseWire := wireOf(t, base)
	baseFP, _ := HistoryFingerprints(base, -1)

	cases := []struct {
		name   string
		mutate func(m []Message)
	}{
		// Sent.
		{"user text", func(m []Message) { m[0].Content[0].Text += "!" }},
		{"image pixels", func(m []Message) { m[0].Content[1].DataURL = "data:image/png;base64,BBBB" }},
		{"image without pixels", func(m []Message) { m[0].Content[1].DataURL = "" }},
		{"file note", func(m []Message) { m[0].Content[2].FilePath = "uploads/other.pdf" }},
		{"thinking", func(m []Message) { m[1].Content[0].Text = "which file last" }},
		{"assistant text", func(m []Message) { m[1].Content[1].Text = "reading it" }},
		{"tool call arguments", func(m []Message) { m[1].Content[2].Input = json.RawMessage(`{"path":"b.go"}`) }},
		{"tool call name", func(m []Message) { m[1].Content[2].Name = "grep" }},
		{"tool result text", func(m []Message) { m[2].Content[0].Text = "[cleared]" }},
		{"tool result image description", func(m []Message) { m[2].Content[0].Images[0].ImageAlt = "another page" }},
		{"tool result image retired", func(m []Message) { m[2].Content[0].Images[0].ImageNote = "[an earlier screenshot, no longer sent]" }},
		{"page element mark", func(m []Message) { m[0].Content[0].InputElement = true }},
		{"a message dropped", func(m []Message) { m[3].Content = nil }},
		// Not sent.
		{"tool details", func(m []Message) { m[2].Content[0].Details = json.RawMessage(`{"diff":"x"}`) }},
		{"citation stamp", func(m []Message) { m[2].Content[0].Source = json.RawMessage(`{"label":"S1"}`) }},
		{"durations", func(m []Message) { m[2].Content[0].DurationMS = 900; m[1].Content[0].DurationMS = 40 }},
		{"error flag", func(m []Message) { m[2].Content[0].IsError = true }},
		{"saved result handle", func(m []Message) { m[2].Content[0].ResultID = "res_1" }},
		{"tool provenance", func(m []Message) { m[1].Content[2].ToolOrigin = "mcp" }},
		{"call record", func(m []Message) { m[1].Call = &CallStats{Model: "m", TotalMS: 5} }},
		{"receipts", func(m []Message) { m[0].InboxID, m[0].RunID, m[0].Steering = "in1", "run1", true }},
		{"author", func(m []Message) { m[0].Author = &Author{ID: "u1", Name: "A"} }},
		{"image dimensions", func(m []Message) { m[0].Content[1].ImageW, m[0].Content[1].ImageH = 800, 600 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := cloneHistory(base)
			tc.mutate(m)
			wireChanged := wireOf(t, m) != baseWire
			fp, _ := HistoryFingerprints(m, -1)
			if fpChanged := fp != baseFP; fpChanged != wireChanged {
				t.Errorf("request changed: %v, fingerprint changed: %v — they must agree", wireChanged, fpChanged)
			}
		})
	}
}

// The head fingerprint of a request is the whole fingerprint of the request
// before it, for as long as nothing in front of the new messages is touched.
func TestHeadFingerprintIsTheEarlierRequestsWhole(t *testing.T) {
	msgs := fingerprintHistory()
	// The first request carried the prompt; its reply is msgs[1].
	first, none := HistoryFingerprints(msgs[:1], -1)
	if none != "" {
		t.Errorf("head fingerprint = %q with no earlier request, want empty", none)
	}
	// The second carried three messages; the earlier request ended at index 1.
	whole, head := HistoryFingerprints(msgs[:3], 1)
	if head != first {
		t.Errorf("head = %q, want the first request's whole %q", head, first)
	}
	if whole == head {
		t.Error("the whole history and its head must differ once messages were added")
	}

	// Clearing the first prompt's image is a rewrite in front of the reply.
	edited := cloneHistory(msgs)
	edited[0].Content[1].DataURL = ""
	if _, head := HistoryFingerprints(edited[:3], 1); head == first {
		t.Error("a rewritten head kept the earlier request's fingerprint")
	}
	// A change behind the head is not.
	appended := cloneHistory(msgs)
	appended[2].Content[0].Text = "something else"
	if _, head := HistoryFingerprints(appended[:3], 1); head != first {
		t.Error("a change after the head moved the head fingerprint")
	}

	// A head past the end is not a position in this history.
	if _, head := HistoryFingerprints(msgs[:2], 5); head != "" {
		t.Errorf("head = %q for a position outside the history, want empty", head)
	}
	// Each message on its own, for comparing two views position by position.
	per := MessageFingerprints(msgs)
	if len(per) != len(msgs) || per[0] == per[1] {
		t.Fatalf("per-message fingerprints = %v", per)
	}
	if again := MessageFingerprints(edited); again[0] == per[0] || again[1] != per[1] {
		t.Errorf("an edit to message 0 must move its fingerprint and no other: %v vs %v", again, per)
	}
}

// Two fields that run into each other must not read as one.
func TestHistoryFingerprintKeepsFieldsApart(t *testing.T) {
	c := []Message{{Role: RoleAssistant, Content: []Block{{Type: BlockToolUse, ID: "c1", Name: "read", Input: json.RawMessage(`{}`)}}}}
	d := []Message{{Role: RoleAssistant, Content: []Block{{Type: BlockToolUse, ID: "c", Name: "1read", Input: json.RawMessage(`{}`)}}}}
	fc, _ := HistoryFingerprints(c, -1)
	fd, _ := HistoryFingerprints(d, -1)
	if fc == fd {
		t.Error("a call id and a tool name that concatenate alike produced one fingerprint")
	}
}

// An image payload is sampled, not hashed whole; the sample has to catch the
// ways a payload really changes.
func TestHistoryFingerprintSamplesLargeImages(t *testing.T) {
	body := strings.Repeat("A", 1<<20)
	image := func(url string) []Message {
		return []Message{{Role: RoleUser, Content: []Block{{Type: BlockImage, ImageRef: "a.png", DataURL: url}}}}
	}
	base, _ := HistoryFingerprints(image("data:image/png;base64,"+body), -1)
	for name, url := range map[string]string{
		"another format": "data:image/jpeg;base64," + body[:len(body)-1],
		"a longer file":  "data:image/png;base64," + body + "AAAA",
		"another ending": "data:image/png;base64," + body[:len(body)-4] + "BBBB",
	} {
		if fp, _ := HistoryFingerprints(image(url), -1); fp == base {
			t.Errorf("%s: fingerprint did not move", name)
		}
	}
	if again, _ := HistoryFingerprints(image("data:image/png;base64,"+body), -1); again != base {
		t.Error("the same payload gave two fingerprints")
	}
}

func TestToolsFingerprint(t *testing.T) {
	schema := func(name, desc string) ToolSchema {
		return ToolSchema{Name: name, Description: desc, InputSchema: map[string]any{"type": "object"}}
	}
	base := []ToolSchema{schema("read", "Read a file."), schema("bash", "Run a command.")}
	fp := ToolsFingerprint(base)
	if len(fp) != 2*fingerprintBytes {
		t.Fatalf("fingerprint %q is not %d hex characters", fp, 2*fingerprintBytes)
	}
	if again := ToolsFingerprint([]ToolSchema{schema("read", "Read a file."), schema("bash", "Run a command.")}); again != fp {
		t.Error("the same declarations gave two fingerprints")
	}
	for name, tools := range map[string][]ToolSchema{
		"one description edited": {schema("read", "Read one file."), schema("bash", "Run a command.")},
		"order":                  {schema("bash", "Run a command."), schema("read", "Read a file.")},
		"one more tool":          append(append([]ToolSchema(nil), base...), schema("grep", "Search.")),
		"none":                   nil,
	} {
		if got := ToolsFingerprint(tools); got == fp || got == "" {
			t.Errorf("%s: fingerprint %q, want a different non-empty one", name, got)
		}
	}
	// What is fingerprinted is the request's own serialisation.
	wire, err := ToolsWireJSON(base)
	if err != nil {
		t.Fatal(err)
	}
	if Fingerprint(wire) != fp {
		t.Error("ToolsFingerprint is not the fingerprint of ToolsWireJSON")
	}
}
