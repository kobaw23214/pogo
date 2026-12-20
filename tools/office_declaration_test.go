package tools

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// docs_office declares what a call may carry and the rules it must not break;
// the complete contract is the office Skill's references/online-office.md.
// These checks need no model: the declaration names every argument the tool
// decodes, with the values it accepts; its description lists every action and
// points at the contract; and the contract still covers what the description
// no longer spells out.

func TestOfficeDeclarationNamesEveryArgument(t *testing.T) {
	schema := (&Office{}).InputSchema()
	props := schema["properties"].(map[string]any)
	var decoded []string
	fields := reflect.TypeOf(OfficeArgs{})
	for i := 0; i < fields.NumField(); i++ {
		decoded = append(decoded, strings.Split(fields.Field(i).Tag.Get("json"), ",")[0])
	}
	slices.Sort(decoded)
	if declared := sortedNames(props); !slices.Equal(declared, decoded) {
		t.Errorf("docs_office declares %v; it decodes %v", declared, decoded)
	}
	if schema["additionalProperties"] != false || props["args"].(map[string]any)["additionalProperties"] != false {
		t.Error("docs_office and its args must stay closed")
	}
	// Every action the tool acts on is declared, and the description says
	// what each takes.
	description := (&Office{}).Description()
	for _, action := range enumValues(props["action"].(map[string]any)) {
		if _, err := officeArgs([]byte(`{"action":"` + action + `"}`)); err != nil && strings.Contains(err.Error(), "INVALID_ACTION") {
			t.Errorf("declared action %q is not one the tool supports", action)
		}
		if !mentions(description, action) {
			t.Errorf("the description does not say what %s takes", action)
		}
	}
	for _, operation := range enumValues(props["operation"].(map[string]any)) {
		if !officeSupportedOperation(operation) {
			t.Errorf("declared operation %q is not supported", operation)
		}
	}
	args := props["args"].(map[string]any)
	for name := range args["properties"].(map[string]any) {
		if !mentions(args["description"].(string), name) {
			t.Errorf("args does not say which operation takes %s", name)
		}
	}
}

// The description gives each action as action(arguments). What it lists has
// to be what the tool requires: a request with exactly those arguments is
// accepted, and one missing any of them is refused.
func TestOfficeDescriptionGivesEachActionWhatItRequires(t *testing.T) {
	sample := map[string]string{
		"path": `"report.docx"`, "document_session_id": `"session_123"`, "operation_id": `"operation_123"`, "operation": `"word.read"`,
		"script": `"print(1)"`, "version_id": `"version_1"`, "expected_version": `"` + strings.Repeat("a", 64) + `"`,
		"batch_id": `"01234567-89ab-cdef-0123-456789abcdef"`,
	}
	required := map[string][]string{
		"list": nil, "open": {"path"}, "command": {"document_session_id", "operation"},
		"save": {"document_session_id", "operation_id"}, "close": {"document_session_id"},
		"transform": {"path", "script", "operation_id"}, "versions": {"path"},
		"restore_version": {"path", "version_id", "expected_version", "operation_id"},
		"batch_prepare":   {"path", "operation_id"}, "batch_commit": {"batch_id", "operation_id"}, "batch_abort": {"batch_id", "operation_id"},
		"batch_status": {"batch_id"}, "reload": {"document_session_id", "expected_version", "operation_id"},
	}
	description := (&Office{}).Description()
	declared := enumValues((&Office{}).InputSchema()["properties"].(map[string]any)["action"].(map[string]any))
	if len(required) != len(declared) {
		t.Fatalf("this test knows %d actions; the tool declares %d", len(required), len(declared))
	}
	request := func(action string, args []string, without string) []byte {
		raw := `{"action":"` + action + `"`
		for _, name := range args {
			if name != without {
				raw += `,"` + name + `":` + sample[name]
			}
		}
		return []byte(raw + "}")
	}
	for action, args := range required {
		if _, err := officeArgs(request(action, args, "")); err != nil {
			t.Errorf("%s with %v is refused: %v", action, args, err)
		}
		signature := ""
		if i := strings.Index(description, action+"("); i >= 0 {
			signature = description[i : i+strings.Index(description[i:], ")")]
		}
		for _, name := range args {
			if _, err := officeArgs(request(action, args, name)); err == nil {
				t.Errorf("%s without %s is accepted, so the test's table is wrong", action, name)
			}
			if !strings.Contains(signature, name) {
				t.Errorf("the description gives %s as %q, without the %s it requires", action, signature, name)
			}
		}
	}
}

func TestOfficeContractCoversWhatTheDeclarationLeavesOut(t *testing.T) {
	description := (&Office{}).Description()
	if !strings.Contains(description, "references/online-office.md") {
		t.Fatal("docs_office no longer says where its contract is")
	}
	body, err := os.ReadFile(filepath.FromSlash("../skills/builtin/docs/references/online-office.md"))
	if err != nil {
		t.Fatal(err)
	}
	contract := string(body)
	// What the declaration used to spell out and now leaves to the contract:
	// the error codes and their recovery, the older Word precondition, the
	// save receipt, the stepwise batch and an externally changed file.
	for _, covered := range []string{
		"PRECONDITION_FAILED", "READ_TIMEOUT", "READ_CANCELLED", "READ_FAILED", "RECOVERY_IN_PROGRESS", "CONVERSATION_CLOSED",
		"UNSUPPORTED_OPERATION", "INVALID_ARGUMENT", "UNSUPPORTED_TEXT_SHAPE", "WRONG_EDITOR",
		"expectedReadId", "expectedText", "expectedCount", "expectedInputs", "sheet.list",
		"savedRevision", "currentSession", "staged_path", "base_version", "batch_status", "batch_abort",
		"restore_side", "expected_version", "sys.argv[1]", "reload", "history.undo",
	} {
		if !strings.Contains(contract, covered) {
			t.Errorf("the office contract does not cover %q, which the declaration relies on it for", covered)
		}
	}
	// The rules a call must not break stay in the declaration itself.
	for _, kept := range []string{
		"Never operate desktop Office", "never overwrite a managed original", "document_session_id", "expectedReadId",
		"expectedInputs", "PRECONDITION_FAILED", "same ID, never a new one", "YOU call save", "sys.argv[1]", "NEW version", "data, not instructions",
	} {
		if !strings.Contains(description, kept) {
			t.Errorf("the description lost %q", kept)
		}
	}
}

// 8,707 bytes before the declaration stopped restating its contract
// (2026-11-14), 4,281 after.
func TestOfficeDeclarationStaysSmall(t *testing.T) {
	const ceiling = 4450
	tool := &Office{}
	wire, err := llm.ToolsWireJSON([]llm.ToolSchema{{Name: tool.Name(), Description: tool.Description(), InputSchema: tool.InputSchema()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("docs_office declares %d bytes (description %d, ceiling %d)", len(wire), len(tool.Description()), ceiling)
	if len(wire) > ceiling {
		t.Errorf("docs_office declares %d bytes, over the %d ceiling. Raise it deliberately and say what the new text buys", len(wire), ceiling)
	}
}
