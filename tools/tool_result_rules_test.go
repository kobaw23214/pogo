package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// The query rules left the declaration for the errors of refused queries.
// They must reach every refused query, and nothing else.
func TestRefusedQueriesCarryTheQueryRules(t *testing.T) {
	read := &ToolResultRead{}
	id := "R" + strings.Repeat("a", 64)
	for name, args := range map[string]string{
		"group_by without aggregate": `{"view":"query","result_id":"` + id + `","group_by":["/a"]}`,
		"a misspelled key":           `{"view":"query","result_id":"` + id + `","wehre":[]}`,
		"duplicate keys":             `{"view":"query","result_id":"` + id + `","limit":1,"limit":2}`,
	} {
		_, err := read.Execute(context.Background(), json.RawMessage(args))
		if err == nil || !strings.Contains(err.Error(), "Query rules:") {
			t.Errorf("%s: %v", name, err)
		}
		var qe *resultQueryError
		if !errors.As(err, &qe) || errors.Unwrap(err) == nil {
			t.Errorf("%s: the original error is not kept underneath", name)
		}
	}
	_, err := read.Execute(context.Background(), json.RawMessage(`{"view":"search","result_id":"`+id+`"}`))
	if err == nil || strings.Contains(err.Error(), "Query rules:") {
		t.Errorf("a refused search carries the query rules: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := read.Execute(ctx, json.RawMessage(`{"view":"query","result_id":"`+id+`","group_by":["/a"]}`)); err == nil || strings.Contains(err.Error(), "Query rules:") {
		t.Errorf("a cancelled query carries the rules: %v", err)
	}
}

// What the declaration stopped saying must still be said somewhere: every
// rule a model needs to write a query is in resultQueryRules.
func TestTheQueryRulesKeepEveryRule(t *testing.T) {
	for _, rule := range []string{
		"up to 16 ordered AND filters", "exists tests presence (null is present)", "eq needs equal JSON types",
		"ne permits differing types", "need numbers or strings", "exact array member", "nothing is coerced",
		"256 mantissa digits", "up to 32 row pointers", "cannot be combined with group_by", "before pagination",
		"count takes no pointer", "exact integer or rational strings", "counted apart",
		"include_rows defaults to false with aggregate", "groups forbid true", "up to 4 stable keys",
		"null, then missing, sort last", "ties keep row or group-key order", "requires aggregate",
		"equal numbers merge", "1,000 groups", "8,192 encoded key bytes", "boolean, number, string, null, missing",
		"offset counts groups", "/aggregate/value", "100,000 rows",
	} {
		if !strings.Contains(resultQueryRules, rule) {
			t.Errorf("the query rules lost %q", rule)
		}
	}
	desc := (&ToolResultRead{}).Description()
	for _, kept := range []string{"without repeating the original action", "never replay side effects", "not one page", "release never deletes the result"} {
		if !strings.Contains(desc, kept) {
			t.Errorf("the description lost %q", kept)
		}
	}
}
