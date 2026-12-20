package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/yosukeno/pogo/shortcuts"
)

const (
	ShortcutQueryName  = "shortcut_query"
	ShortcutManageName = "shortcut_manage"
)

var shortcutManageVerbs = []struct{ action, legacy string }{
	{"create", ShortcutCreateName},
	{"update", ShortcutUpdateName},
	{"folder_create", ShortcutFolderCreateName},
	{"folder_rename", ShortcutFolderRenameName},
	{"move", ShortcutMoveName},
}

// ShortcutManageActions resolves both the current grouped grant and older
// per-operation grants without widening an existing Agent's permissions.
// Delete and merge are deliberately independent capabilities.
func ShortcutManageActions(enabled *[]string) []string {
	actions := []string{}
	all := enabled == nil || slices.Contains(*enabled, ShortcutManageName)
	for _, verb := range shortcutManageVerbs {
		if all || slices.Contains(*enabled, verb.legacy) {
			actions = append(actions, verb.action)
		}
	}
	return actions
}

// IsLegacyShortcutBuiltin accepts persisted configuration names without
// advertising those older verbs as separate model-facing tools.
func IsLegacyShortcutBuiltin(name string) bool {
	switch name {
	case ShortcutSearchName, ShortcutReadName, ShortcutListName:
		return true
	}
	for _, verb := range shortcutManageVerbs {
		if name == verb.legacy {
			return true
		}
	}
	return false
}

type ShortcutQuery struct {
	Backend    ShortcutBackend
	Management ShortcutManagementBackend
}

type ShortcutManage struct {
	Backend    ShortcutBackend
	Management ShortcutManagementBackend
	// nil is the host's full available action set, not a model-controlled grant.
	Actions []string
}

func (*ShortcutQuery) Name() string                  { return ShortcutQueryName }
func (*ShortcutQuery) IsReadOnly() bool              { return true }
func (*ShortcutQuery) ExecutionMode() ExecutionMode  { return Parallel }
func (*ShortcutManage) Name() string                 { return ShortcutManageName }
func (*ShortcutManage) IsReadOnly() bool             { return false }
func (*ShortcutManage) ExecutionMode() ExecutionMode { return Sequential }

func (t *ShortcutQuery) actionTools() map[string]Tool {
	out := map[string]Tool{}
	if shortcutBackendAvailable(t.Backend) {
		out["search"] = &ShortcutSearch{Backend: t.Backend}
		out["read"] = &ShortcutRead{Backend: t.Backend}
	}
	if shortcutManagementBackendAvailable(t.Management) {
		out["list"] = &ShortcutList{Backend: t.Management}
	}
	return out
}

func (t *ShortcutManage) actionTools() map[string]Tool {
	out := map[string]Tool{}
	allowed := func(action string) bool { return t.Actions == nil || slices.Contains(t.Actions, action) }
	if allowed("create") && shortcutBackendAvailable(t.Backend) {
		out["create"] = &ShortcutCreate{Backend: t.Backend}
	}
	if shortcutManagementBackendAvailable(t.Management) {
		for action, tool := range map[string]Tool{
			"update":        &ShortcutUpdate{Backend: t.Management},
			"folder_create": &ShortcutFolderCreate{Backend: t.Management},
			"folder_rename": &ShortcutFolderRename{Backend: t.Management},
			"move":          &ShortcutMove{Backend: t.Management},
		} {
			if allowed(action) {
				out[action] = tool
			}
		}
	}
	return out
}

func (t *ShortcutManage) withSelection(enabled *[]string) *ShortcutManage {
	copy := *t
	copy.Actions = ShortcutManageActions(enabled)
	return &copy
}

// The two grouped declarations are written here rather than joined from the
// per-action tools' own. Joined, they repeated what every action shares (the
// request key, the revision, the read-only sources) once per action and
// spelled the card graph out twice: 7.5 KB of the 9.5 KB the four shortcut
// tools sent with every request. Each call is still validated against its
// action's complete schema (shortcutGroupedDispatch), so a declaration can
// name a field without describing it; what it leaves out comes back with the
// refusal of a call that got it wrong (shortcutActionUsage, shortcutGraphUsage).

func (*ShortcutQuery) Description() string {
	return "Query this Agent's shortcuts and authorized reference sources. " +
		"search(query?, source?, parent_id?) finds scoped metadata and opaque ref_id handles across shortcuts, quick cards, information, the current message, browser, Office, workspace files and enabled Skills; an empty query lists candidates, and parent_id narrows the shortcut source to one private folder. " +
		"read(ref_id) reads one handle as a frozen ordered snapshot, including an editable graph for authorized management. " +
		"list(parent_id?) browses one folder with breadcrumbs and the current whole-library revision; an empty parent_id is the private root, and @information (or @information/<folder-id>) and @quick-cards are read-only sources. " +
		"Page with offset and limit (default 30, at most 100). No query changes sources, enables Skills or grants permissions."
}

// shortcutManageLines is what the description says of each action: what it
// takes besides the request key and the revision, and the rules of its own.
var shortcutManageLines = map[string]string{
	"create":        "create(root_id, nodes, parent_id?): one new private shortcut from a flat graph of new cards. Only the root is published; inline children stay snapshots inside it, and referenced files are copied. It never updates an existing shortcut or grants a referenced Skill.",
	"update":        "update(id, then title/icon/language or root_id+nodes, never both): metadata alone keeps the full ordered content; a complete graph from shortcut_query action=read replaces it. The ID stays; preserve reference handles and nesting order.",
	"folder_create": "folder_create(name, parent_id?).",
	"folder_rename": "folder_rename(id, name): the contents do not move.",
	"move":          "move(ids, parent_id; empty is the root): 1-512 shortcuts or folders, descendants included; a cycle or an invalid target rejects the whole move.",
}

func (t *ShortcutManage) Description() string {
	actions := t.actionTools()
	var b strings.Builder
	b.WriteString("Manage this Agent's private shortcuts and folders with the actions below; deleting and merging duplicates are separate tools with their own grants. " +
		"request_id is required: reuse it only to retry the identical call. ")
	revised := 0
	for action := range actions {
		if action != "create" {
			revised++
		}
	}
	switch {
	case revised > 0 && revised < len(actions):
		b.WriteString("Every action except create also needs expected_revision, the whole-library revision from shortcut_query action=list; after a conflict, list again. ")
	case revised > 0:
		b.WriteString("Every action also needs expected_revision, the whole-library revision from shortcut_query action=list; after a conflict, list again. ")
	}
	b.WriteString("Read-only sources (the Information Repository, Quick Cards) cannot be changed.")
	for _, verb := range shortcutManageVerbs {
		if _, ok := actions[verb.action]; ok {
			b.WriteString(" " + shortcutManageLines[verb.action])
		}
	}
	b.WriteString(" A refused call names what it broke and what the action takes; for a graph, also its shape and limits.")
	return b.String()
}

// shortcutActionSignatures name every argument an action accepts, for the
// refusal of a call that named a wrong one.
var shortcutActionSignatures = map[string]string{
	"search":        "search(query?, source?, parent_id?, offset?, limit?)",
	"read":          "read(ref_id)",
	"list":          "list(parent_id?, offset?, limit?)",
	"create":        "create(request_id, root_id, nodes, parent_id?)",
	"update":        "update(request_id, expected_revision, id, then title?/icon?/language? or root_id+nodes)",
	"folder_create": "folder_create(request_id, expected_revision, name, parent_id?)",
	"folder_rename": "folder_rename(request_id, expected_revision, id, name)",
	"move":          "move(request_id, expected_revision, ids, parent_id)",
}

// shortcutUsageError is a refusal with what the declaration left out added
// to it.
type shortcutUsageError struct {
	err   error
	usage string
}

func (e *shortcutUsageError) Error() string { return e.err.Error() + "\n" + e.usage }
func (e *shortcutUsageError) Unwrap() error { return e.err }

// shortcutActionUsage adds to a refused action what the action takes, and for
// the two that carry a card graph, the graph's shape and limits.
func shortcutActionUsage(action string, err error) error {
	if err == nil {
		return nil
	}
	usage := "Arguments: " + shortcutActionSignatures[action] + "."
	if action == "create" || action == "update" {
		usage += " " + shortcutGraphUsage()
	}
	return &shortcutUsageError{err: err, usage: usage}
}

// shortcutDeclaredProperty is a validated property as a declaration names it:
// its type, its allowed values and its list bounds, without the description.
func shortcutDeclaredProperty(schema map[string]any) map[string]any {
	out := map[string]any{"type": schema["type"]}
	if values, ok := schema["enum"]; ok {
		out["enum"] = values
	}
	if items, ok := schema["items"].(map[string]any); ok {
		out["items"] = map[string]any{"type": items["type"]}
	}
	for _, bound := range []string{"minItems", "maxItems"} {
		if v, ok := schema[bound]; ok {
			out[bound] = v
		}
	}
	return out
}

// shortcutNodesDeclared says what a card is, once, for create and update.
const shortcutNodesDeclared = "New cards in one flat list, root_id being the local_id of the one to publish: {local_id, title, parts, icon?, language?}; a part is {kind:\"text\", text}, {kind:\"ref\", ref_id} or {kind:\"node\", node_id}, the local_id of an inline child"

// shortcutGroupedSchema declares the union of what the available actions
// accept, taken from the schemas they are validated against so the two cannot
// drift. update's graph is declared as create's root_id and nodes: one shape
// for a card graph instead of two (shortcutGroupedDispatch folds them back).
func shortcutGroupedSchema(order []string, actions map[string]Tool, mutation bool) map[string]any {
	props := map[string]any{}
	verbs := []string{}
	for _, action := range order {
		tool, ok := actions[action]
		if !ok {
			continue
		}
		verbs = append(verbs, action)
		for name, property := range tool.InputSchema()["properties"].(map[string]any) {
			if name == "graph" {
				graph := property.(map[string]any)["properties"].(map[string]any)
				for _, field := range []string{"root_id", "nodes"} {
					if _, exists := props[field]; !exists {
						props[field] = shortcutDeclaredProperty(graph[field].(map[string]any))
					}
				}
				continue
			}
			if _, exists := props[name]; !exists {
				props[name] = shortcutDeclaredProperty(property.(map[string]any))
			}
		}
	}
	if nodes, ok := props["nodes"].(map[string]any); ok {
		nodes["description"] = shortcutNodesDeclared
	}
	props["action"] = map[string]any{"type": "string", "enum": verbs}
	required := []string{"action"}
	if mutation {
		required = append(required, "request_id")
	}
	return shortcutObject(required, props)
}

func (t *ShortcutQuery) InputSchema() map[string]any {
	return shortcutGroupedSchema([]string{"search", "read", "list"}, t.actionTools(), false)
}
func (t *ShortcutManage) InputSchema() map[string]any {
	return shortcutGroupedSchema([]string{"create", "update", "folder_create", "folder_rename", "move"}, t.actionTools(), true)
}

// Dispatch validates the exact action schema before approval or execution.
// In particular, the union of grouped fields cannot relax an individual
// operation's required fields or accept another action's private arguments.
// A refusal says what the action takes (shortcutActionUsage).
func shortcutGroupedDispatch(raw json.RawMessage, actions map[string]Tool) (Tool, json.RawMessage, error) {
	if len(raw) > 2<<20 {
		return nil, nil, fmt.Errorf("shortcut arguments exceed 2 MiB")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, nil, fmt.Errorf("shortcut arguments must be an object")
	}
	var action string
	if json.Unmarshal(fields["action"], &action) != nil || action == "" {
		return nil, nil, fmt.Errorf("shortcut action is required: one of %s", strings.Join(shortcutActionNames(actions), ", "))
	}
	tool, ok := actions[action]
	if !ok {
		return nil, nil, fmt.Errorf("shortcut action %q is unavailable or not authorized; available: %s", action, strings.Join(shortcutActionNames(actions), ", "))
	}
	delete(fields, "action")
	if action == "update" {
		if err := shortcutFoldGraph(fields); err != nil {
			return nil, nil, shortcutActionUsage(action, err)
		}
	}
	props := tool.InputSchema()["properties"].(map[string]any)
	for name := range fields {
		if _, ok := props[name]; !ok {
			return nil, nil, shortcutActionUsage(action, fmt.Errorf("field %q is not valid for shortcut action %q", name, action))
		}
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		return nil, nil, err
	}
	if err := ValidateArgs(tool, payload); err != nil {
		return nil, nil, shortcutActionUsage(action, err)
	}
	return tool, payload, nil
}

// shortcutActionNames lists the available actions in a fixed order.
func shortcutActionNames(actions map[string]Tool) []string {
	names := make([]string, 0, len(actions))
	for name := range actions {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// shortcutFoldGraph turns an update's root_id and nodes, which is how the
// declaration asks for a replacement graph, into the graph object the update
// is validated and executed with. A call that sends graph itself, as the
// declaration once asked, is left as it is.
func shortcutFoldGraph(fields map[string]json.RawMessage) error {
	root, hasRoot := fields["root_id"]
	nodes, hasNodes := fields["nodes"]
	if !hasRoot && !hasNodes {
		return nil
	}
	if _, both := fields["graph"]; both {
		return fmt.Errorf("give the replacement graph once: root_id and nodes, without graph")
	}
	graph := map[string]json.RawMessage{}
	if hasRoot {
		graph["root_id"] = root
	}
	if hasNodes {
		graph["nodes"] = nodes
	}
	folded, err := json.Marshal(graph)
	if err != nil {
		return err
	}
	delete(fields, "root_id")
	delete(fields, "nodes")
	fields["graph"] = folded
	return nil
}

func (t *ShortcutQuery) ValidateArgs(raw json.RawMessage) error {
	_, _, err := shortcutGroupedDispatch(raw, t.actionTools())
	return err
}
func (t *ShortcutManage) ValidateArgs(raw json.RawMessage) error {
	_, _, err := shortcutGroupedDispatch(raw, t.actionTools())
	return err
}
func (t *ShortcutQuery) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	tool, payload, err := shortcutGroupedDispatch(raw, t.actionTools())
	if err != nil {
		return Result{}, err
	}
	return tool.Execute(ctx, payload)
}
func (t *ShortcutManage) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	tool, payload, err := shortcutGroupedDispatch(raw, t.actionTools())
	if err != nil {
		return Result{}, err
	}
	result, err := tool.Execute(ctx, payload)
	// The graph checks run inside the action, after the schema's: a graph
	// they refuse is answered with the shape and limits too.
	var invalid *shortcuts.ValidationError
	if errors.As(err, &invalid) {
		return result, &shortcutUsageError{err: err, usage: shortcutGraphUsage()}
	}
	return result, err
}
