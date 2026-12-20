package session

import (
	"os"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// That a conversation has read content from outside it is kept in the
// transcript, like its approval mode: what it is asked about afterwards
// depends on it, and that must be the same after a restart.
func TestExternalInputIsKeptInTheTranscript(t *testing.T) {
	dir := t.TempDir()
	store, err := Create(dir, dir, "model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendAll([]llm.Message{llm.UserText("look this up")}); err != nil {
		t.Fatal(err)
	}
	if store.ExternalInput() {
		t.Fatal("a new conversation says it has read outside content")
	}
	// Other meta records say nothing about it.
	if err := store.AppendMeta(&Meta{ApprovalMode: "auto"}); err != nil {
		t.Fatal(err)
	}
	if store.ExternalInput() {
		t.Fatal("a record of the approval mode was read as the mark")
	}
	if err := store.AppendMeta(&Meta{ExternalInput: true}); err != nil {
		t.Fatal(err)
	}
	if !store.ExternalInput() {
		t.Fatal("the mark was written and is not reported")
	}
	// A later record that says nothing about it does not take it back, and
	// the mark changes nothing else the meta records say.
	if err := store.AppendMeta(&Meta{ApprovalMode: "standard"}); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(store.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.ExternalInput() {
		t.Error("the mark did not survive reopening the transcript")
	}
	if mode, _ := reopened.LastApprovalMode(); mode != "standard" {
		t.Errorf("approval mode %q after reopening, want standard", mode)
	}
	if meta := reopened.Meta(); meta == nil || meta.Cwd != dir || meta.Model != "model" {
		t.Errorf("the creation record changed: %+v", meta)
	}
	if got := len(reopened.Messages("")); got != 1 {
		t.Errorf("%d messages after reopening, want 1", got)
	}
}

// A transcript without the mark is byte for byte what it was before the
// field existed: the field is left out of every record that does not set it.
func TestExternalInputIsNotWrittenUnlessSet(t *testing.T) {
	dir := t.TempDir()
	store, err := Create(dir, dir, "model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMeta(&Meta{ApprovalMode: "auto"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "external_input") {
		t.Errorf("the field is written where nothing set it:\n%s", raw)
	}
}
