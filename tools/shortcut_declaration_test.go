package tools

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/shortcuts"
	"github.com/yosukeno/pogo/skills"
)

// The four shortcut tools declare what a call may carry without describing
// every field: the two grouped ones name the union of what their actions
// accept, and what a field means beyond its name is in the description once,
// or comes back with the refusal of a call that got it wrong. These checks
// need no model. The declarations name exactly what each action is validated
// against, with the same types, values and bounds; a replacement graph works
// in the declared form and in the older one; and each refusal carries the
// rule the declaration left out.

func shortcutToolsForTest() (*ShortcutQuery, *ShortcutManage, *shortcutManagementFixture) {
	backend := &shortcutManagementFixture{}
	return &ShortcutQuery{Backend: backend, Management: backend}, &ShortcutManage{Backend: backend, Management: backend}, backend
}

func TestShortcutDeclarationsNameWhatEachActionAccepts(t *testing.T) {
	query, manage, _ := shortcutToolsForTest()
	for _, group := range []struct {
		name     string
		declared map[string]any
		actions  map[string]Tool
	}{
		{ShortcutQueryName, query.InputSchema(), query.actionTools()},
		{ShortcutManageName, manage.InputSchema(), manage.actionTools()},
	} {
		declared := group.declared["properties"].(map[string]any)
		if group.declared["additionalProperties"] != false {
			t.Errorf("%s: the declaration must stay closed", group.name)
		}
		accepted := map[string]bool{"action": true}
		for action, tool := range group.actions {
			signature := shortcutActionSignatures[action]
			if signature == "" {
				t.Errorf("%s %s has no signature for a refusal to give", group.name, action)
			}
			props := tool.InputSchema()["properties"].(map[string]any)
			for name, raw := range props {
				if name == "graph" {
					// Declared as create declares it: root_id and nodes.
					for _, field := range []string{"root_id", "nodes"} {
						accepted[field] = true
						if !strings.Contains(signature, field) {
							t.Errorf("%s: the signature of %s does not name %s", group.name, action, field)
						}
					}
					continue
				}
				accepted[name] = true
				if !strings.Contains(signature, name) {
					t.Errorf("%s: the signature of %s does not name %s, which it accepts", group.name, action, name)
				}
				want := raw.(map[string]any)
				got, ok := declared[name].(map[string]any)
				if !ok {
					t.Errorf("%s does not declare %s, which %s accepts", group.name, name, action)
					continue
				}
				if got["type"] != want["type"] || !slices.Equal(enumValues(got), enumValues(want)) {
					t.Errorf("%s.%s is declared %v %v; %s checks %v %v", group.name, name, got["type"], enumValues(got), action, want["type"], enumValues(want))
				}
				for _, bound := range []string{"minItems", "maxItems"} {
					if want[bound] != nil && got[bound] != want[bound] {
						t.Errorf("%s.%s declares %s %v; %s allows %v", group.name, name, bound, got[bound], action, want[bound])
					}
				}
			}
			for _, required := range requiredNames(tool.InputSchema()) {
				if required != "graph" && !strings.Contains(signature, required) {
					t.Errorf("%s: the signature of %s does not name the required %s", group.name, action, required)
				}
			}
		}
		for name := range declared {
			if !accepted[name] {
				t.Errorf("%s declares %s, which none of its actions accepts", group.name, name)
			}
		}
		if got, want := enumValues(declared["action"].(map[string]any)), len(group.actions); len(got) != want {
			t.Errorf("%s declares actions %v; %d are available", group.name, got, want)
		}
	}
	// The description's own line for an action names what it requires, apart
	// from the request key and the revision, which it states once for all.
	for action, tool := range manage.actionTools() {
		line := shortcutManageLines[action]
		for _, required := range requiredNames(tool.InputSchema()) {
			if required == "request_id" || required == "expected_revision" {
				continue
			}
			if !mentions(line, required) {
				t.Errorf("the description gives %s as %q, without the %s it requires", action, line, required)
			}
		}
	}
	if _, nested := manage.InputSchema()["properties"].(map[string]any)["graph"]; nested {
		t.Error("shortcut_manage declares the card graph a second time, as graph")
	}
}

// The description and the action list follow what the Agent was granted.
func TestShortcutManageDeclaresOnlyGrantedActions(t *testing.T) {
	backend := &shortcutManagementFixture{}
	for _, tc := range []struct {
		actions         []string
		revision        string
		absent, present []string
	}{
		{nil, "Every action except create also needs expected_revision", nil, []string{"create(", "update(", "folder_create(", "folder_rename(", "move("}},
		{[]string{"create"}, "", []string{"expected_revision", "update(", "move(", "folder_"}, []string{"create("}},
		{[]string{"move", "folder_rename"}, "Every action also needs expected_revision", []string{"create(", "update(", "folder_create("}, []string{"move(", "folder_rename("}},
	} {
		tool := &ShortcutManage{Backend: backend, Management: backend, Actions: tc.actions}
		description := tool.Description()
		if tc.revision != "" && !strings.Contains(description, tc.revision) {
			t.Errorf("%v: the description does not say %q", tc.actions, tc.revision)
		}
		for _, absent := range tc.absent {
			if strings.Contains(description, absent) {
				t.Errorf("%v: the description mentions %q, which was not granted", tc.actions, absent)
			}
		}
		for _, present := range tc.present {
			if !strings.Contains(description, present) {
				t.Errorf("%v: the description lost %q", tc.actions, present)
			}
		}
		props := tool.InputSchema()["properties"].(map[string]any)
		if _, declared := props["expected_revision"]; declared != (tc.revision != "") {
			t.Errorf("%v: expected_revision declared = %v", tc.actions, declared)
		}
		if _, declared := props["nodes"]; declared != (tc.actions == nil || slices.Contains(tc.actions, "create") || slices.Contains(tc.actions, "update")) {
			t.Errorf("%v: nodes declared = %v", tc.actions, declared)
		}
	}
}

// update takes a replacement graph as root_id and nodes, the way create does
// and the declaration says, and still as the graph object it once declared.
func TestShortcutUpdateTakesTheGraphInEitherForm(t *testing.T) {
	g := shortcutCreateFixture().Graph
	nodes, _ := json.Marshal(g.Nodes)
	root, _ := json.Marshal(g.RootID)
	graph, _ := json.Marshal(g)
	run := func(id string, body string) (shortcuts.UpdateRequest, error) {
		_, manage, backend := shortcutToolsForTest()
		raw := json.RawMessage(`{"action":"update","request_id":"` + id + `","expected_revision":3,"id":"card",` + body + `}`)
		if err := ValidateArgs(manage, raw); err != nil {
			return shortcuts.UpdateRequest{}, err
		}
		if _, err := manage.Execute(context.Background(), raw); err != nil {
			return shortcuts.UpdateRequest{}, err
		}
		return backend.last.(shortcuts.UpdateRequest), nil
	}
	declared, err := run("same", `"root_id":`+string(root)+`,"nodes":`+string(nodes))
	if err != nil {
		t.Fatalf("update with root_id and nodes: %v", err)
	}
	older, err := run("same", `"graph":`+string(graph))
	if err != nil {
		t.Fatalf("update with graph: %v", err)
	}
	if !reflect.DeepEqual(declared, older) || declared.Graph == nil || !reflect.DeepEqual(*declared.Graph, g) {
		t.Fatalf("the two forms reached the host differently:\n%+v\n%+v", declared, older)
	}
	for name, body := range map[string]string{
		"both forms":         `"root_id":` + string(root) + `,"nodes":` + string(nodes) + `,"graph":` + string(graph),
		"metadata and graph": `"title":"New","root_id":` + string(root) + `,"nodes":` + string(nodes),
		"half a graph":       `"root_id":` + string(root),
	} {
		if _, err := run("refused", body); err == nil {
			t.Errorf("%s: the update was accepted", name)
		}
	}
}

// What the declarations leave out comes back with the call that needed it.
func TestShortcutRefusalsSayWhatTheDeclarationLeftOut(t *testing.T) {
	usage := shortcutGraphUsage()
	for _, field := range []string{"local_id", "title", "parts", "icon", "language", "kind", "text", "ref_id", "node_id", "root_id", "nodes"} {
		if !mentions(usage, field) {
			t.Errorf("the graph usage does not mention %s", field)
		}
	}
	for _, limit := range []string{"5 levels", "512 nodes", "256 KiB", "120 characters"} {
		if !strings.Contains(usage, limit) {
			t.Errorf("the graph usage does not give the limit %q", limit)
		}
	}
	for _, language := range shortcutLanguages {
		if !mentions(usage, language) || !skills.ValidShortcutLanguage(language) {
			t.Errorf("language %q: named in the usage %v, accepted %v", language, mentions(usage, language), skills.ValidShortcutLanguage(language))
		}
	}

	_, manage, backend := shortcutToolsForTest()
	good := shortcutCreateFixture()
	create := func(mutate func(*shortcuts.CreateRequest), extra string) error {
		r := shortcutCreateFixture()
		if mutate != nil {
			mutate(&r)
		}
		raw := string(shortcutRequestJSON(t, r))
		raw = `{"action":"create",` + strings.TrimPrefix(strings.TrimSuffix(raw, "}"), "{") + extra + `}`
		if err := ValidateArgs(manage, json.RawMessage(raw)); err != nil {
			return err
		}
		_, err := manage.Execute(context.Background(), json.RawMessage(raw))
		return err
	}
	if err := create(nil, ""); err != nil {
		t.Fatalf("the fixture graph %+v was refused: %v", good.Graph.RootID, err)
	}
	before := backend.createCalls
	for name, refused := range map[string]error{
		"a field of another action": create(nil, `,"ids":["card"]`),
		"an unknown language":       create(func(r *shortcuts.CreateRequest) { r.Nodes[0].Language = "javascript" }, ""),
		"a cycle": create(func(r *shortcuts.CreateRequest) {
			r.Nodes[1].Parts = []shortcuts.Part{{Kind: "node", NodeID: r.RootID}}
		}, ""),
	} {
		if refused == nil {
			t.Errorf("%s was accepted", name)
			continue
		}
		for _, want := range []string{"512 nodes", "markdown", "kind:\"node\""} {
			if !strings.Contains(refused.Error(), want) {
				t.Errorf("%s: the refusal does not carry the graph rules (%q missing):\n%s", name, want, refused)
			}
		}
	}
	if backend.createCalls != before {
		t.Error("a refused create reached the host")
	}
	var invalid *shortcuts.ValidationError
	if err := create(func(r *shortcuts.CreateRequest) {
		r.Nodes[1].Parts = []shortcuts.Part{{Kind: "node", NodeID: r.RootID}}
	}, ""); !errors.As(err, &invalid) || invalid.Code != "CYCLE" {
		t.Errorf("the graph refusal lost its code: %v", err)
	}
	if err := create(nil, `,"ids":["card"]`); err == nil || !strings.Contains(err.Error(), shortcutActionSignatures["create"]) {
		t.Errorf("a field of another action is not answered with what create takes: %v", err)
	}

	call := func(args string) error {
		raw := json.RawMessage(args)
		if err := ValidateArgs(manage, raw); err != nil {
			return err
		}
		_, err := manage.Execute(context.Background(), raw)
		return err
	}
	for args, want := range map[string]string{
		`{"action":"folder_create","request_id":"bad id!","expected_revision":1,"name":"x"}`:                           "1-160 letters, digits, underscores or hyphens",
		`{"action":"folder_create","request_id":"ok","expected_revision":1,"name":"` + strings.Repeat("x", 121) + `"}`: "at most 120 characters",
		`{"action":"update","request_id":"ok","expected_revision":1,"id":"card","language":"javascript"}`:              "markdown",
		`{"action":"folder_rename","request_id":"ok","expected_revision":1}`:                                           shortcutActionSignatures["folder_rename"],
		`{"action":"rename","request_id":"ok"}`:                                                                        "available: create, folder_create, folder_rename, move, update",
		`{"request_id":"ok"}`:                                                                                          "one of create, folder_create, folder_rename, move, update",
	} {
		if err := call(args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want a refusal saying %q, got %v", args, want, err)
		}
	}
}

// What the four tools declare, measured as a request carries it. 9,550 bytes
// before the declarations stopped repeating themselves (2026-11-14), 4,990
// after; the ceiling sits just above, so growth is a decision.
func TestShortcutToolDeclarationsStaySmall(t *testing.T) {
	const ceiling = 5150
	backend := &shortcutManagementFixture{}
	r := New(Options{Cwd: t.TempDir(), Shortcuts: backend, ShortcutManagement: backend})
	var schemas []llm.ToolSchema
	for _, name := range []string{ShortcutQueryName, ShortcutManageName, ShortcutDeleteName, ShortcutMergeName} {
		tool, ok := r.Get(name)
		if !ok {
			t.Fatalf("%s is not registered", name)
		}
		s := llm.ToolSchema{Name: tool.Name(), Description: tool.Description(), InputSchema: tool.InputSchema()}
		one, _ := llm.ToolsWireJSON([]llm.ToolSchema{s})
		t.Logf("%-16s %5d bytes (description %d)", name, len(one), len(s.Description))
		schemas = append(schemas, s)
	}
	wire, err := llm.ToolsWireJSON(schemas)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the four shortcut tools declare %d bytes (ceiling %d)", len(wire), ceiling)
	if len(wire) > ceiling {
		t.Errorf("the four shortcut tools declare %d bytes, over the %d ceiling. Raise it deliberately and say what the new text buys", len(wire), ceiling)
	}
}
