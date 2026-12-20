package tools

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The agent_workflow_* declarations are short: they name every field but
// spell out few, and the rules once written into each field's description are
// in the agent-workflows Skill's references/fields.md. These checks are what
// make that safe without a model. The declaration names exactly the fields the
// host accepts, at the top level and in a step or patch operation, with the
// same required lists, enums and list bounds; every field it leaves unspelled
// is described in fields.md, with its allowed values; and the tool
// descriptions say where that file is.

const agentWorkflowFieldReference = "../skills/builtin/agent-workflows/references/fields.md"

func TestAgentWorkflowDeclarationsNameEveryAcceptedField(t *testing.T) {
	for _, tool := range NewAgentWorkflowTools(&agentWorkflowFixture{}) {
		wf := tool.(*agentWorkflowTool)
		declared, accepted := wf.InputSchema(), wf.validationSchema()
		compareWorkflowDeclaration(t, wf.Name(), declared, accepted)
		if wf.group != "edit" {
			continue
		}
		for _, list := range []string{"steps", "operations"} {
			compareWorkflowDeclaration(t, wf.Name()+"."+list+"[]",
				schemaAt(declared, "properties", list, "items"), schemaAt(accepted, "properties", list, "items"))
		}
	}
}

func compareWorkflowDeclaration(t *testing.T, at string, declared, accepted map[string]any) {
	t.Helper()
	if declared == nil || accepted == nil {
		t.Fatalf("%s: missing schema (declared %v, accepted %v)", at, declared != nil, accepted != nil)
	}
	if declared["additionalProperties"] != false {
		t.Errorf("%s: the declaration must stay closed like the schema the host checks", at)
	}
	dp, _ := declared["properties"].(map[string]any)
	ap, _ := accepted["properties"].(map[string]any)
	if got, want := sortedNames(dp), sortedNames(ap); !slices.Equal(got, want) {
		t.Errorf("%s declares %v; the host accepts %v", at, got, want)
	}
	if got, want := sortedCopy(requiredNames(declared)), sortedCopy(requiredNames(accepted)); !slices.Equal(got, want) {
		t.Errorf("%s declares required %v; the host requires %v", at, got, want)
	}
	for name, raw := range ap {
		a, _ := raw.(map[string]any)
		d, _ := dp[name].(map[string]any)
		if d == nil {
			continue
		}
		if !slices.Equal(enumValues(d), enumValues(a)) {
			t.Errorf("%s.%s declares values %v; the host accepts %v", at, name, enumValues(d), enumValues(a))
		}
		if d["type"] != nil && a["type"] != nil && typeName(d["type"]) != typeName(a["type"]) {
			t.Errorf("%s.%s is declared %v; the host checks %v", at, name, d["type"], a["type"])
		}
		for _, bound := range []string{"minItems", "maxItems"} {
			if a[bound] != nil && d[bound] != a[bound] {
				t.Errorf("%s.%s declares %s %v; the host allows %v", at, name, bound, d[bound], a[bound])
			}
		}
	}
}

func TestAgentWorkflowFieldReferenceDescribesWhatTheDeclarationsLeaveOut(t *testing.T) {
	body, err := os.ReadFile(filepath.FromSlash(agentWorkflowFieldReference))
	if err != nil {
		t.Fatal(err)
	}
	reference := string(body)
	missing := map[string]bool{}
	for _, tool := range NewAgentWorkflowTools(&agentWorkflowFixture{}) {
		wf := tool.(*agentWorkflowTool)
		walkUndeclared(wf.InputSchema(), wf.validationSchema(), wf.Name(), func(at, word string) {
			if !mentions(reference, word) {
				missing[at+": "+word] = true
			}
		})
	}
	if len(missing) > 0 {
		t.Errorf("references/fields.md does not describe these accepted fields or values the declarations leave out:\n%s",
			strings.Join(sortedNames(boolsToAny(missing)), "\n"))
	}
	edit := internalFlowTool(t, &agentWorkflowFixture{}, "edit")
	if !strings.Contains(edit.Description(), "references/fields.md") {
		t.Error("agent_workflow_edit no longer says where the field shapes are")
	}
	skill, err := os.ReadFile(filepath.FromSlash("../skills/builtin/agent-workflows/SKILL.md"))
	if err != nil || !strings.Contains(string(skill), "(references/fields.md)") {
		t.Error("the agent-workflows Skill does not link references/fields.md", err)
	}
}

// walkUndeclared calls report for each field name, and each allowed value, that
// the accepted schema has below a point where the declaration stops spelling
// the shape out. declared is nil once that point is passed.
func walkUndeclared(declared, accepted map[string]any, at string, report func(at, word string)) {
	if accepted == nil {
		return
	}
	if declared == nil {
		for _, value := range enumValues(accepted) {
			report(at, value)
		}
	}
	if props, ok := accepted["properties"].(map[string]any); ok {
		var dp map[string]any
		if declared != nil {
			dp, _ = declared["properties"].(map[string]any)
		}
		for name, raw := range props {
			child, _ := raw.(map[string]any)
			var declaredChild map[string]any
			if dp != nil {
				declaredChild, _ = dp[name].(map[string]any)
			}
			if declaredChild == nil {
				report(at, name)
			}
			walkUndeclared(declaredChild, child, at+"."+name, report)
		}
	}
	if items, ok := accepted["items"].(map[string]any); ok {
		var declaredItems map[string]any
		if declared != nil {
			declaredItems, _ = declared["items"].(map[string]any)
		}
		walkUndeclared(declaredItems, items, at+"[]", report)
	}
	if values, ok := accepted["additionalProperties"].(map[string]any); ok {
		var declaredValues map[string]any
		if declared != nil {
			declaredValues, _ = declared["additionalProperties"].(map[string]any)
		}
		walkUndeclared(declaredValues, values, at+".*", report)
	}
}

// mentions reports whether word appears in text as a whole word.
func mentions(text, word string) bool {
	return regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(word) + `([^A-Za-z0-9_]|$)`).MatchString(text)
}

func schemaAt(schema map[string]any, path ...string) map[string]any {
	for _, key := range path {
		next, _ := schema[key].(map[string]any)
		if next == nil {
			return nil
		}
		schema = next
	}
	return schema
}

func typeName(v any) string {
	if list, ok := v.([]string); ok {
		return strings.Join(list, "|")
	}
	s, _ := v.(string)
	return s
}

func sortedNames(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for name := range m {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func sortedCopy(list []string) []string {
	out := append([]string(nil), list...)
	sort.Strings(out)
	return out
}

func boolsToAny(m map[string]bool) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
