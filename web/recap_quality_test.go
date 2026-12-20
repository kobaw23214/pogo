package web

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/addrscan"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// TestRecapQuality is a gauge, not a test: it calls a real model and is
// skipped unless POGO_RECAP_EVAL is set. It writes the recap of each recorded
// conversation the way writeRecap would — the same rendering, the same
// prompt, no tools — and records what came back and what the mechanical
// checks say of it (docs/recap.md).
//
//	POGO_RECAP_EVAL       gen
//	POGO_RECAP_SNAPSHOTS  JSONL of {id, kind, lang, messages} (default: the follow-up gauge's)
//	POGO_RECAP_OUT        where the lines go (JSONL)
//	POGO_RECAP_MODEL      the model id in the providers file POGO_CONFIG names
//	POGO_RECAP_LIMIT      at most this many snapshots
//	POGO_RECAP_MAX_CALLS  a hard cap on model calls, failed ones included (required)
//
// The plumbing is the follow-up gauge's (followups_quality_test.go): the key
// comes from the providers file's key_env and is never printed, there are no
// retries, the transport refuses past the cap, and each call records the model
// name the provider's answer carried.
func TestRecapQuality(t *testing.T) {
	if os.Getenv("POGO_RECAP_EVAL") != "gen" {
		t.Skip("a measurement against a real model; set POGO_RECAP_EVAL=gen to run it")
	}
	model := os.Getenv("POGO_RECAP_MODEL")
	if strings.HasPrefix(model, "glm-") {
		if h := time.Now().Hour(); (h < 1 || h >= 7) && os.Getenv("POGO_EVAL_ALI_ANYTIME") != "1" {
			t.Skip("the Aliyun line runs between 01:00 and 07:00 unless POGO_EVAL_ALI_ANYTIME=1")
		}
	}
	budget := envInt("POGO_RECAP_MAX_CALLS", 0)
	if budget <= 0 {
		t.Fatal("POGO_RECAP_MAX_CALLS is required: the cap is the stop line")
	}
	if _, err := config.Load(); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Resolve(model)
	if err != nil {
		t.Fatal(err)
	}
	served := watchServedModel()
	served.budget = budget
	client := llm.New(llm.Options{BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Model: cfg.Model, MaxTokens: cfg.MaxTokens, Timeout: cfg.Timeout,
		Headers: cfg.Headers, ExtraBody: cfg.ExtraBody, Optional: cfg.OptionalBody, Compatibility: cfg.Compatibility, MaxRetries: -1})

	path := os.Getenv("POGO_RECAP_SNAPSHOTS")
	if path == "" {
		path = "testdata/followups/snapshots.jsonl"
	}
	out, err := os.Create(os.Getenv("POGO_RECAP_OUT"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()

	calls := 0
	for _, s := range readSnapshots(t, path, envInt("POGO_RECAP_LIMIT", 0)) {
		if calls >= budget {
			t.Logf("the call budget of %d is spent; stopping", budget)
			break
		}
		calls++
		row := recapRun{ID: s.ID, Kind: s.Kind, Lang: s.Lang}
		row.PromptBytes = len(renderRecapHistory(s.Messages))
		served.reset()
		ctx, cancel := context.WithTimeout(context.Background(), recapTimeout)
		start := time.Now()
		resp, err := askRecap(ctx, client, s.Messages, recapOutcome(Event{EndReason: "completed"}))
		cancel()
		row.MS = time.Since(start).Milliseconds()
		row.Served = served.get()
		if err != nil {
			row.Error = err.Error()
			writeJSONLine(out, row)
			t.Logf("%s: failed: %v", s.ID, err)
			continue
		}
		row.Raw = resp.Message.Text()
		row.Input, row.Output, row.Reasoning = resp.Usage.Input, resp.Usage.Output, resp.Usage.Reasoning
		row.Stop = string(resp.StopReason)
		text, ok := parseRecap(row.Raw, resp.StopReason == llm.StopEndTurn)
		row.Parsed, row.Line = ok, text
		row.Runes = len([]rune(text))
		row.Checks = recapChecks(row.Raw, text, s.Messages)
		for _, f := range addrscan.Said(followupUserWords(s.Messages)...).Missing(text) {
			// The kind and the text both: this file is the gauge's own
			// output, read by whoever is judging the rule.
			row.Held = append(row.Held, string(f.Kind)+":"+f.Text)
		}
		writeJSONLine(out, row)
		t.Logf("%s: served by %s, %d in / %d out, %d ms, held=%v: %s", s.ID, row.Served, row.Input, row.Output, row.MS, row.Held, text)
	}
}

type recapRun struct {
	ID          string          `json:"id"`
	Kind        string          `json:"kind"`
	Lang        string          `json:"lang"`
	Served      string          `json:"served"`
	PromptBytes int             `json:"prompt_bytes"`
	Input       int64           `json:"input"`
	Output      int64           `json:"output"`
	Reasoning   int64           `json:"reasoning,omitempty"`
	MS          int64           `json:"ms"`
	Stop        string          `json:"stop,omitempty"`
	Raw         string          `json:"raw,omitempty"`
	Parsed      bool            `json:"parsed"`
	Line        string          `json:"line"`
	Runes       int             `json:"runes"`
	Checks      map[string]bool `json:"checks,omitempty"`
	// Held is what the address rule holds the line back for; empty: shown.
	Held  []string `json:"held,omitempty"`
	Error string   `json:"error,omitempty"`
}

func writeJSONLine(out *os.File, v any) {
	raw, _ := json.Marshal(v)
	_, _ = out.Write(append(raw, '\n'))
}

// recapChecks are the mechanical checks on one line: whether it is what was
// asked for in form. Whether it is true to the conversation is read by hand.
func recapChecks(raw, line string, msgs []llm.Message) map[string]bool {
	checks := map[string]bool{
		// One line as written, before cleanRecap joined anything.
		"one_line": !strings.Contains(strings.TrimSpace(rawRecapValue(raw)), "\n"),
		// Within the longest line shown; the prompt asks for less.
		"length":    len([]rune(rawRecapValue(raw))) <= recapMaxRunes,
		"not_empty": line != "",
		// No habit of opening with a label.
		"no_label": !strings.HasPrefix(line, "回顾") && !strings.HasPrefix(strings.ToLower(line), "recap") && !strings.HasPrefix(line, "你离开"),
	}
	// The language of the person's own messages, when the stretch has one.
	if said := strings.Join(followupUserWords(msgs), " "); said != "" && line != "" {
		checks["language"] = isMostlyCJK(said) == isMostlyCJK(line)
	}
	return checks
}

// rawRecapValue is the recap value as the model wrote it, uncleaned; "" when
// the answer does not decode.
func rawRecapValue(raw string) string {
	start, end := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}')
	if start < 0 || end <= start {
		return ""
	}
	var w recapWire
	if json.Unmarshal([]byte(raw[start:end+1]), &w) != nil || w.Recap == nil {
		return ""
	}
	return *w.Recap
}
