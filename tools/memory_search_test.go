package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestMemorySearchBoundedAndHostOnly(t *testing.T) {
	var calls int
	search := &MemorySearch{Lookup: func(_ context.Context, q string, limit int) (string, error) {
		calls++
		if q != "历史" || limit != 5 {
			t.Fatalf("%q %d", q, limit)
		}
		return "result", nil
	}}
	for _, args := range []string{`{}`, `{"query":" "}`, `{"query":"q","path":"/tmp"}`, `{"query":"q","agent":"another"}`, `{"query":"q","limit":0}`, `{"query":"q","limit":11}`, `{"query":"q"}{}`, `{"query":"` + strings.Repeat("据", 201) + `"}`} {
		if _, err := search.Execute(t.Context(), json.RawMessage(args)); err == nil {
			t.Fatal(args)
		}
	}
	if _, ok := New(Options{Cwd: t.TempDir()}).Get(MemorySearchName); ok || !hostPolicyName(MemorySearchName) {
		t.Fatal("missing host boundary")
	}
	r := New(Options{Cwd: t.TempDir(), ReadOnly: true, MemorySearch: search})
	tool, ok := r.Get(MemorySearchName)
	if !ok || tool != search || !search.IsReadOnly() {
		t.Fatal("read-only memory tool missing")
	}
	out, err := tool.Execute(t.Context(), json.RawMessage(`{"query":"  历史 "}`))
	if err != nil || calls != 1 || out.Text != "result" {
		t.Fatal(err, calls, out)
	}
}
