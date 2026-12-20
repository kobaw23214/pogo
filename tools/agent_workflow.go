package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	af "github.com/yosukeno/pogo/agentworkflow"
)

const (
	AgentWorkflowReadName   = "agent_workflow_read"
	AgentWorkflowEditName   = "agent_workflow_edit"
	AgentWorkflowEnableName = "agent_workflow_enable"
	AgentWorkflowRunName    = "agent_workflow_run"
)

// AgentWorkflowBackend is issued for one authenticated user's bound Agent
// conversation. The host supplies identity and rechecks live capability grants.
// The host binds all reads and mutations to that same private scope.
type AgentWorkflowBackend interface {
	AgentWorkflowCall(context.Context, string, json.RawMessage) (json.RawMessage, error)
}

type agentWorkflowTool struct {
	backend AgentWorkflowBackend
	group   string
}

func NewAgentWorkflowTools(backend AgentWorkflowBackend) []Tool {
	if !agentWorkflowBackendAvailable(backend) {
		return nil
	}
	result := make([]Tool, 0, 4)
	for _, group := range []string{"read", "edit", "enable", "run"} {
		result = append(result, &agentWorkflowTool{backend: backend, group: group})
	}
	return result
}

func agentWorkflowBackendAvailable(backend AgentWorkflowBackend) bool {
	if backend == nil {
		return false
	}
	v := reflect.ValueOf(backend)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return !v.IsNil()
	}
	return true
}

func (t *agentWorkflowTool) Name() string     { return "agent_workflow_" + t.group }
func (t *agentWorkflowTool) IsReadOnly() bool { return t.group == "read" }
func (t *agentWorkflowTool) ExecutionMode() ExecutionMode {
	if t.IsReadOnly() {
		return Parallel
	}
	return Sequential
}

func (t *agentWorkflowTool) Description() string {
	// Declared on every request once the agent-workflows Skill is read, so each
	// says what the tool does, what it needs and the rules a call must not
	// break. Field shapes and the longer rules are in the Skill's
	// references/fields.md; every call is checked against the complete schema
	// (validationSchema), and a refusal names the field.
	switch t.group {
	case "read":
		return "Read this Agent's private internal workflows. action: capabilities (limits, tool_approval_modes and the default); " +
			"resources (this Agent's authorized Skill, shortcut and source-file catalog, optionally for source_session_id: bind the returned stable resource IDs to agent steps, never invented IDs or names in task prose; a binding does not grant tools or external access); " +
			"list (include_deleted adds archived history); get; validate (a saved workflow_id, or a definition, with expected_revision when both; optional inputs; nothing runs or saves); runs; run (BOTH workflow_id and run_id); " +
			"artifact (workflow_id, run_id, step_id, and zero-based item_index for an iteration Agent item; never a path). " +
			"versions; version (version_id, target_revision from versions); export_template (template_json). " +
			"Event triggers: event_sources, event_types, event_bindings, event_preview, event_history; see references/triggers.md. " +
			"workflow_id is workflow.id or run.workflow_id, run_id is run.id, step_id is step.id or run.steps[].step_id: not interchangeable. " +
			"Queued, waiting_confirmation and interrupted are not successful completion."
	case "edit":
		return "Edit private internal workflows (200 nodes, 10 concurrent Agent nodes per Run). " +
			"create: name, steps, request_id. patch: workflow_id, expected_revision (from read/validate), request_id and atomic operations: add_step(step,index?), update_step(step_id,patch), remove_step(step_id), move_step(step_id,index), set_metadata(name?,description?,inputs?,tool_approval_mode?,start_mode?), set_graph(graph). " +
			"Keep step IDs stable. Steps run in order unless edges specify execution; move_step preserves edges. Patch graph and steps together. " +
			"Only agent steps and iteration Agent bodies take skills/shortcuts, as IDs from read resources; a binding never grants tools. " +
			"Reuse request_id for unchanged intent. Stale revisions fail. Saves do not enable or run. " +
			"Set tool_approval_mode only on an explicit user choice; it never skips confirm steps or grants anything. " +
			"archive/delete need workflow_id, expected_revision and request_id. Both keep history and artifacts. Delete is final and requires all Runs to finish. " +
			"restore makes an old version (version_id, target_revision from read versions) the draft; import_template creates one from path, a workspace template file. " +
			"See references/fields.md."
	case "enable":
		return "Enable or disable the exact reviewed version of this Agent's internal workflow, given workflow_id, expected_revision and the 64-character expected_hash from read/validate. " +
			"enable freezes and selects that saved version; disable stops new normal starts without cancelling existing Runs. " +
			"Internal activation only: not platform publication, external embedding or a permission grant. If the draft changed, read and review it again first. Report validation and actual trial results separately. " +
			"Event triggers (references/triggers.md): bind_event saves a draft binding to the enabled dataflow version; update_binding changes mapping or version_id; " +
			"it, enable_binding, pause_binding, archive_binding and skip_event (a blocked_event_id) take binding_id and binding_revision from read event_bindings."
	case "run":
		return "Run private workflows with real tools and models. Manual: run_saved (draft) or start (enabled). Dataflow: bound events only. Use trial for an explicit test. " +
			"run_saved, trial and test_node need exact expected_revision and expected_hash from read/validate; test_node also needs step_id and node_inputs and runs only that code node, in an independent trial Run. For start, version_id can pin the enabled version. " +
			"Supply workflow_id, request_id, inputs for the declared inputs and files relative to the authorized workspace. cancel and retry need run_id; retry makes a linked new Run and may repeat earlier effects. " +
			"Follow the Run receipt with agent_workflow_read. Only the actual user confirms human steps, in the workflow panel; this tool cannot confirm, approve or launch workflows from inside a Run."
	}
	return ""
}

func agentWorkflowInputSchema() map[string]any {
	return closedObject([]string{"key"}, map[string]any{
		"key": prop("string", "Stable input parameter key"), "label": prop("string", "User-facing label"), "required": prop("boolean", "Whether a nonempty runtime value is required"),
		"type":    map[string]any{"type": "string", "enum": []string{"text", "boolean", "select", "number", "integer", "object", "array"}, "description": "Omit for legacy text. boolean form values remain yes/no and become JSON booleans at code input boundaries. number/integer/object/array are typed JSON data; select requires options."},
		"options": map[string]any{"type": "array", "maxItems": af.MaxInputOptions, "items": closedObject([]string{"value"}, map[string]any{"value": prop("string", "Stable nonempty choice value, not its display label"), "label": prop("string", "User-facing choice label")}), "description": "Select choices; boolean may provide exactly yes/no with custom labels. Text inputs cannot have choices."},
		"default": prop("string", "Optional default runtime string; boolean must be yes/no and select must match an option value"),
	})
}

// The declaration's shapes. Each names every field the matching complete
// shape accepts (TestAgentWorkflowDeclarationsNameEveryAcceptedField), and
// the rules once written into every field's description are in the Skill's
// references/fields.md: declaring them cost 26 KB on every request of a
// conversation that read the Skill. The complete shapes below them are what
// each call is checked against, and their descriptions are not sent.

const agentWorkflowInputsDeclared = "Each {key, label?, required?, type?: text|boolean|select|number|integer|object|array (omit for text), options?: [{value, label?}] (select only), default?}"

const agentWorkflowGraphDeclared = "{version: 1, edges: [{source: step ID or __input, target: step ID or __output, branch?: \"true\" or \"false\", only on a condition's edges}]}"

func agentWorkflowStepDeclaration() map[string]any {
	str, obj := map[string]any{"type": "string"}, map[string]any{"type": "object"}
	ids := map[string]any{"type": "array", "maxItems": af.MaxStepResources, "items": str}
	step := closedObject([]string{"id", "kind"}, map[string]any{
		"kind": map[string]any{"type": "string", "enum": []string{"agent", "confirm", "code", "condition", "parallel", "join", "iteration", "loop"}},
		"id":   str, "title": str, "task": str, "prompt": str, "output_file": str, "skills": ids, "shortcuts": ids,
		"condition": obj, "code": obj, "policy": obj, "iteration": obj, "loop": obj,
	})
	step["description"] = "By kind. agent: task, output_file?, skills?, shortcuts?. confirm: prompt. " +
		"condition: condition {source, operator, value?}. code: code {language, source, inputs, outputs, timeout_seconds?}, policy?. " +
		"iteration: iteration {items, body, concurrency?, max_items?, on_item_error?}. loop: loop {initial, body, until, max_iterations}."
	return step
}

func agentWorkflowOperationDeclaration(approval map[string]any) map[string]any {
	str, obj := map[string]any{"type": "string"}, map[string]any{"type": "object"}
	operation := closedObject([]string{"op"}, map[string]any{
		"op":      map[string]any{"type": "string", "enum": []string{"set_metadata", "add_step", "update_step", "remove_step", "move_step", "set_graph"}},
		"step_id": str, "index": map[string]any{"type": "integer"}, "step": obj, "patch": obj,
		"name": str, "description": str, "inputs": map[string]any{"type": "array"}, "tool_approval_mode": approval, "start_mode": agentWorkflowStartModeSchema(), "graph": obj,
	})
	operation["description"] = "step: a complete steps[] item; patch: only the fields to change, not id (a supplied code.inputs or code.outputs replaces that whole map); index: zero-based; inputs and graph: complete replacements."
	return operation
}

func agentWorkflowJSONValueSchema() map[string]any {
	return map[string]any{"type": []string{"string", "number", "integer", "boolean", "object", "array", "null"}, "description": "Literal JSON data, never executable expressions. Runtime types are checked against the saved workflow/code declarations."}
}

func agentWorkflowCodeSchema(patch bool) map[string]any {
	kinds := []string{"string", "number", "integer", "boolean", "object", "array"}
	valueSchema := closedObject([]string{"type"}, map[string]any{
		"type":       map[string]any{"type": "string", "enum": kinds},
		"items":      map[string]any{"type": "object", "description": "Required for array schemas; another ValueSchema with type, optional items/properties/required. Maximum schema depth is 8."},
		"properties": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "object"}, "description": "Object property names to nested ValueSchema declarations. Undeclared object fields are rejected when properties is declared."},
		"required":   stringArraySchema("Required nested object field names; every top-level Code outputs field is always required"),
	})
	schema := closedObject([]string{"language", "source", "inputs", "outputs"}, map[string]any{
		"language": map[string]any{"type": "string", "enum": []string{"python", "javascript"}},
		"source":   prop("string", "Versioned UTF-8 source, at most 64 KiB. Define main(inputs) returning a JSON object, with outputs exactly matching the declared fields. No implicit Agent tools, Skills, shortcuts, filesystem or network access."),
		"inputs": map[string]any{"type": "object", "additionalProperties": closedObject([]string{"type"}, map[string]any{
			"type":   map[string]any{"type": "string", "enum": kinds},
			"source": prop("string", "Exactly one source or value. Source is inputs.KEY(.field/index) or guaranteed upstream steps.ID.output(.field/index), or summary/artifact/feedback. A join output is keyed by successful ancestor code step ID."),
			"value":  agentWorkflowJSONValueSchema(),
		}), "description": "Up to 64 named inputs; bind existing typed data or explicit literal samples, never interpolate values into code."},
		"outputs":         map[string]any{"type": "object", "minProperties": 1, "additionalProperties": valueSchema, "description": "1–64 output fields and their ValueSchema. Each is required; return no extra top-level fields. Complete input/output JSON is at most 256 KiB."},
		"timeout_seconds": prop("integer", "Host-bounded execution timeout, 1–60 seconds; omit/0 uses 10 seconds"),
	})
	if patch {
		schema["type"] = []string{"object", "null"}
		delete(schema, "required")
	}
	return schema
}

// The model-facing declaration and the validation schema share these builders.
// ValidateArgs always checks the complete closed schema (compact=false). The
// declaration (compact=true) states each nested shape once and refers back to
// it elsewhere: a 17 KB step schema used to be declared four times across the
// tools, and the code schema three times inside every step.
func agentWorkflowShapeRef(description string) map[string]any {
	return map[string]any{"type": "object", "description": description}
}

func agentWorkflowStepSchema(patch, compact bool) map[string]any {
	condition := closedObject([]string{"source", "operator"}, map[string]any{
		"source":   prop("string", "Exact data reference: inputs.key(.field/index), a guaranteed predecessor steps.id.summary/artifact/feedback, or steps.id.output(.field/index) from code/join; no expressions or braces"),
		"operator": map[string]any{"type": "string", "enum": []string{"equals", "not_equals", "contains", "not_contains", "is_empty", "not_empty", "gt", "gte", "lt", "lte"}},
		"value":    prop("string", "Literal comparison value; numeric operators require a finite number; omit for is_empty/not_empty"),
	})
	if patch {
		condition["type"] = []string{"object", "null"}
	}
	properties := map[string]any{
		"kind":        map[string]any{"type": "string", "enum": []string{"agent", "confirm", "code", "condition", "parallel", "join", "iteration", "loop"}},
		"title":       prop("string", "Short user-facing step title"),
		"task":        prop("string", "Task for the owning Agent; inputs and prior step outputs may be referenced"),
		"prompt":      prop("string", "Question shown to the actual user at a confirm step"),
		"output_file": prop("string", "Agent nodes only: optional expected output file relative to the Run workspace; no absolute path or traversal. Code nodes return typed output data and cannot declare output_file. Graph workflows reserve inputs/ for frozen materials. Definitions containing iteration also reserve iteration-results/ for copied per-item artifact inputs."),
		"condition":   condition,
		"code":        agentWorkflowCodeSchema(patch),
		"iteration":   agentWorkflowRepeatSchema("iteration", patch, compact),
		"loop":        agentWorkflowRepeatSchema("loop", patch, compact),
		"policy":      agentWorkflowCodePolicySchema(patch),
		"skills":      map[string]any{"type": "array", "maxItems": af.MaxStepResources, "items": prop("string", "Authorized stable Skill ID returned by read resources"), "description": "Agent nodes only. Explicit Skill bindings; no new tool permission. Empty list removes bindings."},
		"shortcuts":   map[string]any{"type": "array", "maxItems": af.MaxStepResources, "items": prop("string", "Authorized stable shortcut ID returned by read resources"), "description": "Agent nodes only. Explicit reusable material bindings; never arbitrary paths or invented names."},
	}
	if patch {
		return closedObject(nil, properties)
	}
	properties["id"] = prop("string", "Stable step ID; retain it during local edits")
	return closedObject([]string{"id", "kind"}, properties)
}

func agentWorkflowCodePolicySchema(nullable bool) map[string]any {
	schema := closedObject(nil, map[string]any{
		"max_retries":    map[string]any{"type": "integer", "minimum": 0, "maximum": 2, "description": "Pure-data code only. Retry actual script failures at most twice; never retry cancellation, revoked permission or storage errors."},
		"retry_delay_ms": map[string]any{"type": "integer", "minimum": 0, "maximum": 5000},
		"on_failure":     map[string]any{"type": "string", "enum": []string{"stop", "fallback"}},
		"fallback":       map[string]any{"type": "object", "additionalProperties": agentWorkflowJSONValueSchema(), "description": "Required only with on_failure=fallback; must exactly match this code node's declared outputs. The original failed attempt remains visible."},
	})
	if nullable {
		schema["type"] = []string{"object", "null"}
	}
	return schema
}

func agentWorkflowRepeatSchema(kind string, nullable, compact bool) map[string]any {
	bindingKind := "array"
	if kind == "loop" {
		bindingKind = "object"
	}
	binding := closedObject([]string{"type"}, map[string]any{"type": map[string]any{"type": "string", "enum": []string{bindingKind}}, "source": prop("string", "Exactly one source or value: declared inputs.KEY or guaranteed upstream steps.ID.output.FIELD; not a local iteration/loop variable."), "value": agentWorkflowJSONValueSchema()})
	bodyKinds := []string{"agent", "code"}
	if kind == "loop" {
		bodyKinds = []string{"code"}
	}
	code, policy := agentWorkflowCodeSchema(false), agentWorkflowCodePolicySchema(false)
	if compact {
		code = agentWorkflowShapeRef("Same fields as step.code; required for a code body")
		policy = agentWorkflowShapeRef("Same fields as step.policy; code bodies only")
	}
	body := closedObject([]string{"kind"}, map[string]any{
		"id": prop("string", "Optional local body ID; the host attributes execution/resources to the outer container node."), "kind": map[string]any{"type": "string", "enum": bodyKinds}, "title": prop("string", "Body title"),
		"task":        prop("string", "Agent iteration task. May refer to iteration.item(.field/index), iteration.index and guaranteed outer input/predecessor data; values are substituted once as data."),
		"output_file": prop("string", "Optional Agent iteration artifact relative to that item's isolated workspace; no inputs/, resources/ or iteration-results/ path."),
		"code":        code, "policy": policy,
		"skills": stringArraySchema("Authorized stable Skill IDs discovered with read resources; Agent iteration bodies only; no new permission."), "shortcuts": stringArraySchema("Authorized stable shortcut IDs; Agent iteration bodies only."),
	})
	properties := map[string]any{"body": body}
	required := []string{"body"}
	if kind == "iteration" {
		properties["items"] = binding
		required = append(required, "items")
		properties["concurrency"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 10, "description": "Defaults to 1; shares the Run's ten execution slots with all other nodes."}
		properties["max_items"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "Defaults to 100; input above the limit is rejected, not truncated."}
		properties["on_item_error"] = map[string]any{"type": "string", "enum": []string{"stop", "continue"}, "description": "stop is default. continue records a failed item and places null at its original result index; it does not rerun Agent effects."}
	} else {
		properties["initial"] = binding
		required = append(required, "initial", "until", "max_iterations")
		properties["max_iterations"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "Required hard bound. Reaching it without satisfying until fails and retains the final state."}
		properties["until"] = closedObject([]string{"source", "operator"}, map[string]any{"source": prop("string", "Only loop.state(.field/index) or loop.index. Checked after each successful body execution; index is zero-based."), "operator": map[string]any{"type": "string", "enum": []string{"equals", "not_equals", "contains", "not_contains", "is_empty", "not_empty", "gt", "gte", "lt", "lte"}}, "value": prop("string", "Literal comparison; finite decimal for numeric operators. No scripts or expressions.")})
	}
	schema := closedObject(required, properties)
	schema["description"] = "A bounded container with a single Agent/code body for iteration, and code-only body for loop; no nested control nodes. Body code input sources additionally support iteration.item/index or loop.state/index. Iteration output is {items:[actual output or null],errors:[{index,error}],total,completed,failed}; loop output is {state,iterations,limit_reached}. Each successful iteration item retains the complete body output JSON object; fields are not flattened into numbers. Skip null failed items and read the declared body output field when aggregating; failed is a count and errors contains details. Aggregate JSON <=256KiB."
	if compact && kind == "iteration" {
		schema["description"] = "Bounded container mapping an array through one agent or code body; no nested control nodes; body inputs may also use iteration.item/index. Output {items:[complete body output object or null],errors:[{index,error}],total,completed,failed}: skip null items and read the body's declared field when aggregating. Aggregate JSON <=256KiB."
	} else if compact {
		schema["description"] = "Bounded container repeating one code body; body inputs may also use loop.state/index, and each successful round's object replaces the state. Output {state,iterations,limit_reached}."
	}
	if nullable {
		schema["type"] = []string{"object", "null"}
	}
	return schema
}

func agentWorkflowGraphSchema() map[string]any {
	return closedObject([]string{"version", "edges"}, map[string]any{
		"version": prop("integer", "Graph schema version; must be 1"),
		"edges": map[string]any{"type": "array", "minItems": 2, "maxItems": af.MaxSteps * 3, "items": closedObject([]string{"source", "target"}, map[string]any{
			"source": prop("string", "Stable step ID or __input"),
			"target": prop("string", "Stable step ID or __output"),
			"branch": map[string]any{"type": "string", "enum": []string{"true", "false"}, "description": "Required only for condition outputs; omit on all other edges"},
		})},
	})
}

func agentWorkflowStartModeSchema() map[string]any {
	return map[string]any{"type": "string", "enum": []string{af.StartManual, af.StartDataflow}}
}

func agentWorkflowToolApprovalModeSchema() map[string]any {
	return map[string]any{"type": "string", "enum": []string{af.ToolApprovalStandard, af.ToolApprovalStrict, af.ToolApprovalAuto}, "description": "Default tool review behavior inherited by every Agent node: standard reviews Bash and other sensitive tools; strict reviews mutations; auto skips ordinary tool reviews. Omitted keeps legacy standard. This never skips human-confirmation nodes or grants missing capabilities. Only set an explicitly requested user choice."}
}

func agentWorkflowDefinitionSchema() map[string]any {
	return closedObject([]string{"name", "steps"}, map[string]any{
		"name": prop("string", "Internal workflow name"), "description": prop("string", "Reusable purpose"),
		"inputs":             map[string]any{"type": "array", "items": agentWorkflowInputSchema()},
		"steps":              map[string]any{"type": "array", "minItems": 1, "maxItems": af.MaxSteps, "items": agentWorkflowStepSchema(false, false)},
		"graph":              agentWorkflowGraphSchema(),
		"tool_approval_mode": agentWorkflowToolApprovalModeSchema(),
		"start_mode":         agentWorkflowStartModeSchema(),
	})
}

// agentWorkflowEventFields are the fields of an event binding, as read's
// event_preview and enable's bind_event and update_binding take them.
func agentWorkflowEventFields(props map[string]any, compact bool) {
	props["source_id"] = prop("string", "Event source ID from read event_sources")
	props["event_name"] = prop("string", "Event type name from read event_types")
	props["binding_id"] = prop("string", "Binding ID from read event_bindings")
	props["arguments"] = map[string]any{"type": "object", "description": "Subscription arguments matching the event type's arguments_schema"}
	props["mapping"] = map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Declared workflow input key to a JSON Pointer into the event: /data/..., /eventId, /name or /timestamp"}
	if compact {
		for _, name := range []string{"source_id", "event_name", "binding_id", "arguments", "mapping"} {
			props[name] = map[string]any{"type": props[name].(map[string]any)["type"]}
		}
	}
}

// InputSchema is the declaration the model and MCP clients see. Every call is
// still checked against validationSchema, so a compact reference never widens
// what the host accepts.
func (t *agentWorkflowTool) InputSchema() map[string]any { return agentWorkflowSchema(t.group, true) }

func (t *agentWorkflowTool) validationSchema() map[string]any {
	return agentWorkflowSchema(t.group, false)
}

func agentWorkflowSchema(group string, compact bool) map[string]any {
	id := prop("string", "Workflow ID returned by this Agent's private workflow service")
	revision := prop("integer", "Exact saved draft revision returned by read/validate")
	hash := prop("string", "Exact 64-character lowercase definition hash returned by read/validate")
	inputs := map[string]any{"type": "object", "additionalProperties": agentWorkflowJSONValueSchema(), "description": "Explicit values matching declared inputs. Legacy text/select accept strings; boolean accepts yes/no (or a JSON boolean); numeric/object/array inputs accept native JSON values or JSON text. Source conversations are not copied automatically."}
	approval := agentWorkflowToolApprovalModeSchema()
	inputList := map[string]any{"type": "array", "items": agentWorkflowInputSchema()}
	graph := agentWorkflowGraphSchema()
	if compact {
		id, revision, hash = map[string]any{"type": "string"}, map[string]any{"type": "integer"}, map[string]any{"type": "string"}
		inputs = map[string]any{"type": "object"}
		approval = map[string]any{"type": "string", "enum": []string{af.ToolApprovalStandard, af.ToolApprovalStrict, af.ToolApprovalAuto}}
		inputList = map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": agentWorkflowInputsDeclared}
		graph = agentWorkflowShapeRef(agentWorkflowGraphDeclared)
	}
	props := map[string]any{"workflow_id": id}
	positive := func(description string) map[string]any {
		return map[string]any{"type": "integer", "minimum": 1, "description": description}
	}
	switch group {
	case "read":
		props["action"] = map[string]any{"type": "string", "enum": []string{"capabilities", "resources", "list", "get", "validate", "runs", "run", "artifact", "versions", "version", "export_template", "event_sources", "event_types", "event_bindings", "event_preview", "event_history"}}
		props["include_deleted"] = prop("boolean", "list: include deleted/archived workflows")
		props["source_session_id"] = prop("string", "resources: a source-chat session of this Agent and user")
		props["run_id"], props["step_id"] = prop("string", "Run ID"), prop("string", "Step ID")
		props["item_index"] = map[string]any{"type": "integer", "minimum": 0, "maximum": af.MaxRepeatItems - 1, "description": "artifact: zero-based iteration item"}
		props["expected_revision"], props["definition"], props["inputs"] = revision, agentWorkflowDefinitionSchema(), inputs
		props["before_revision"] = positive("versions: next_before_revision of the previous page")
		props["target_revision"] = positive("version: the revision versions returns with version_id")
		props["version_id"] = prop("string", "version: a saved version's 64-character definition hash; event_preview: the enabled version")
		props["before"] = positive("event_history: next_before of the previous page")
		props["sample"] = closedObject([]string{"data"}, map[string]any{
			"event_id":  prop("string", "Sample event ID, preview by default"),
			"name":      prop("string", "Event name, event_name by default"),
			"timestamp": prop("string", "ISO 8601 event time"),
			"data":      map[string]any{"type": "object", "description": "The event's data object"},
		})
		agentWorkflowEventFields(props, compact)
		if compact {
			props["definition"] = agentWorkflowShapeRef("The fields agent_workflow_edit create takes")
			props["sample"] = agentWorkflowShapeRef("event_preview: {event_id?, name?, timestamp?, data}")
			for _, name := range []string{"include_deleted", "source_session_id", "run_id", "step_id", "item_index", "before_revision", "target_revision", "version_id", "before"} {
				props[name] = map[string]any{"type": props[name].(map[string]any)["type"]}
			}
		}
		return closedObject([]string{"action"}, props)
	case "edit":
		props["action"] = map[string]any{"type": "string", "enum": []string{"create", "patch", "archive", "delete", "restore", "import_template"}}
		props["request_id"], props["expected_revision"] = prop("string", "Unique 1-128 character key for one unchanged edit intent"), revision
		props["version_id"] = prop("string", "restore: the version's 64-character definition hash from read versions")
		props["target_revision"] = positive("restore: the revision read versions returns with version_id")
		props["path"] = prop("string", "import_template: a template file relative to this conversation's workspace")
		if compact {
			props["version_id"], props["target_revision"], props["path"] = map[string]any{"type": "string"}, map[string]any{"type": "integer"}, map[string]any{"type": "string"}
		}
		props["name"], props["description"] = prop("string", "Workflow name"), prop("string", "Reusable purpose")
		props["inputs"], props["graph"], props["tool_approval_mode"] = inputList, graph, approval
		props["start_mode"] = agentWorkflowStartModeSchema()
		step, operation := agentWorkflowStepSchema(false, false), closedObject([]string{"op"}, map[string]any{
			"op":   map[string]any{"type": "string", "enum": []string{"set_metadata", "add_step", "update_step", "remove_step", "move_step", "set_graph"}},
			"name": prop("string", "Replacement name for set_metadata"), "description": prop("string", "Replacement description for set_metadata"),
			"tool_approval_mode": approval,
			"start_mode":         agentWorkflowStartModeSchema(),
			"inputs":             inputList,
			"step":               agentWorkflowStepSchema(false, false), "step_id": prop("string", "Existing stable step ID"),
			"patch": agentWorkflowStepSchema(true, false), "index": prop("integer", "Zero-based insertion or destination index"),
			"graph": graph,
		})
		if compact {
			step, operation = agentWorkflowStepDeclaration(), agentWorkflowOperationDeclaration(approval)
			props["request_id"] = prop("string", "1-128 characters")
			props["name"], props["description"] = map[string]any{"type": "string"}, map[string]any{"type": "string"}
		}
		props["steps"] = map[string]any{"type": "array", "minItems": 1, "maxItems": af.MaxSteps, "items": step}
		props["operations"] = map[string]any{"type": "array", "minItems": 1, "maxItems": af.MaxPatchOperations, "items": operation}
		return closedObject([]string{"action", "request_id"}, props)
	case "enable":
		props["action"] = map[string]any{"type": "string", "enum": []string{"enable", "disable", "bind_event", "update_binding", "enable_binding", "pause_binding", "archive_binding", "skip_event"}}
		props["expected_revision"], props["expected_hash"] = revision, hash
		props["request_id"] = prop("string", "bind_event: unique 1-128 character key for this binding")
		props["version_id"] = prop("string", "bind_event, update_binding: the workflow's enabled version, read get's enabled_version")
		props["binding_revision"] = positive("binding_revision from read event_bindings")
		props["event_id"] = prop("string", "skip_event: the binding's blocked_event_id")
		props["reason"] = prop("string", "skip_event: why the event is skipped, at most 512 bytes")
		agentWorkflowEventFields(props, compact)
		if compact {
			for _, name := range []string{"request_id", "version_id", "binding_revision", "event_id", "reason"} {
				props[name] = map[string]any{"type": props[name].(map[string]any)["type"]}
			}
		}
		return closedObject([]string{"action"}, props)
	case "run":
		props["action"] = map[string]any{"type": "string", "enum": []string{"run_saved", "trial", "test_node", "start", "cancel", "retry"}}
		props["request_id"], props["run_id"] = prop("string", "Unique 1-128 character key for this unchanged execution/control intent"), prop("string", "cancel/retry: the original Run ID")
		props["expected_revision"], props["expected_hash"], props["version_id"], props["inputs"] = revision, hash, hash, inputs
		props["files"] = stringArraySchema("Files relative to the authorized Agent/source-chat workspace")
		props["step_id"] = prop("string", "test_node: the saved code step ID")
		props["node_inputs"] = map[string]any{"type": "object", "additionalProperties": agentWorkflowJSONValueSchema(), "description": "Explicit code function sample arguments for test_node, not workflow inputs. Must exactly match code.inputs names/types; upstream references are not executed or copied from other Runs."}
		if compact {
			props["request_id"], props["version_id"] = prop("string", "1-128 characters"), prop("string", "start: a saved version's definition hash")
			props["node_inputs"] = map[string]any{"type": "object", "description": "test_node: arguments exactly matching that code node's inputs"}
			props["run_id"], props["step_id"], props["files"] = map[string]any{"type": "string"}, map[string]any{"type": "string"}, map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
		}
		return closedObject([]string{"action", "workflow_id", "request_id"}, props)
	}
	return closedObject(nil, nil)
}

func (t *agentWorkflowTool) ValidateArgs(raw json.RawMessage) error {
	if len(raw) > af.MaxRequestBytes {
		return errors.New("internal workflow arguments exceed 4 MiB")
	}
	if err := validateClosedValue(t.validationSchema(), raw, ""); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	get := func(key string) string { var v string; _ = json.Unmarshal(fields[key], &v); return v }
	allowFields := func(names ...string) error {
		allowed := map[string]bool{"action": true}
		for _, name := range names {
			allowed[name] = true
		}
		for name := range fields {
			if !allowed[name] {
				return fmt.Errorf("%s does not accept %s", get("action"), name)
			}
		}
		return nil
	}
	require := func(keys ...string) error {
		for _, key := range keys {
			v, exists := fields[key]
			if !exists || jsonKind(v) == "null" || jsonKind(v) == "string" && strings.TrimSpace(get(key)) == "" {
				return fmt.Errorf("missing required field %q", key)
			}
		}
		return nil
	}
	for _, key := range []string{"expected_hash", "version_id"} {
		if _, exists := fields[key]; exists && (len(get(key)) != 64 || strings.Trim(get(key), "0123456789abcdef") != "") {
			return fmt.Errorf("%s must be an exact 64-character lowercase definition hash", key)
		}
	}
	if value, exists := fields["expected_revision"]; exists {
		var n int
		if json.Unmarshal(value, &n) != nil || n < 1 {
			return errors.New("expected_revision must be a positive saved revision")
		}
	}
	if value, exists := fields["item_index"]; exists {
		var index int
		if json.Unmarshal(value, &index) != nil || index < 0 || index >= af.MaxRepeatItems {
			return errors.New("item_index must be a zero-based item index from 0 to 99")
		}
	}
	for _, key := range []string{"before_revision", "target_revision", "before", "binding_revision"} {
		if value, exists := fields[key]; exists {
			var n int64
			if json.Unmarshal(value, &n) != nil || n < 1 {
				return fmt.Errorf("%s must be a positive number this tool returned", key)
			}
		}
	}
	if _, exists := fields["request_id"]; exists && !skillRequestID(get("request_id")) {
		return errors.New("request_id must be 1-128 letters/digits/underscore/dot/colon/hyphen and start with a letter or digit")
	}
	if _, exists := fields["workflow_id"]; exists {
		if err := require("workflow_id"); err != nil {
			return err
		}
	}
	switch t.group {
	case "read":
		switch get("action") {
		case "capabilities":
			return allowFields()
		case "list":
			return allowFields("include_deleted")
		case "resources":
			if err := allowFields("source_session_id", "workflow_id"); err != nil {
				return err
			}
			if _, exists := fields["source_session_id"]; exists {
				return require("source_session_id")
			}
			return nil
		case "get", "runs":
			if err := allowFields("workflow_id"); err != nil {
				return err
			}
			return require("workflow_id")
		case "run":
			if err := allowFields("workflow_id", "run_id"); err != nil {
				return err
			}
			return require("workflow_id", "run_id")
		case "artifact":
			if err := allowFields("workflow_id", "run_id", "step_id", "item_index"); err != nil {
				return err
			}
			return require("workflow_id", "run_id", "step_id")
		case "validate":
			if err := allowFields("workflow_id", "definition", "expected_revision", "inputs"); err != nil {
				return err
			}
			if _, exists := fields["expected_revision"]; exists && get("workflow_id") == "" {
				return errors.New("expected_revision requires a saved workflow_id")
			}
			if _, exists := fields["definition"]; !exists && get("workflow_id") == "" {
				return errors.New("validate needs a workflow_id or a proposed definition")
			}
			if _, exists := fields["definition"]; exists && get("workflow_id") != "" {
				return require("expected_revision")
			}
		case "versions":
			if err := allowFields("workflow_id", "before_revision"); err != nil {
				return err
			}
			return require("workflow_id")
		case "version":
			if err := allowFields("workflow_id", "version_id", "target_revision"); err != nil {
				return err
			}
			return require("workflow_id", "version_id", "target_revision")
		case "export_template":
			if err := allowFields("workflow_id"); err != nil {
				return err
			}
			return require("workflow_id")
		case "event_sources":
			return allowFields()
		case "event_types":
			if err := allowFields("source_id"); err != nil {
				return err
			}
			return require("source_id")
		case "event_bindings":
			return allowFields("workflow_id")
		case "event_history":
			if err := allowFields("binding_id", "before"); err != nil {
				return err
			}
			return require("binding_id")
		case "event_preview":
			if err := allowFields("binding_id", "source_id", "event_name", "workflow_id", "version_id", "arguments", "mapping", "sample"); err != nil {
				return err
			}
			if err := require("sample"); err != nil {
				return err
			}
			if _, saved := fields["binding_id"]; saved {
				return require("binding_id")
			}
			return require("source_id", "event_name", "workflow_id", "version_id")
		}
	case "edit":
		if mode, supplied := fields["tool_approval_mode"]; supplied {
			var value string
			if json.Unmarshal(mode, &value) != nil || value == "" || !af.ValidToolApprovalMode(value) {
				return errors.New("tool_approval_mode needs standard, strict or auto")
			}
		}
		action := get("action")
		switch action {
		case "import_template":
			if err := allowFields("request_id", "path"); err != nil {
				return err
			}
			if err := require("path"); err != nil {
				return err
			}
			if path := get("path"); strings.HasPrefix(path, "/") || strings.Contains(path, "\\") || slices.Contains(strings.Split(path, "/"), "..") {
				return errors.New("path must be a template file relative to this conversation's workspace")
			}
			return nil
		case "restore":
			if err := allowFields("request_id", "workflow_id", "expected_revision", "version_id", "target_revision"); err != nil {
				return err
			}
			return require("workflow_id", "expected_revision", "version_id", "target_revision")
		}
		for _, key := range []string{"version_id", "target_revision", "path"} {
			if _, exists := fields[key]; exists {
				return fmt.Errorf("%s does not accept %s", action, key)
			}
		}
		if action == "create" {
			if err := require("name", "steps"); err != nil {
				return err
			}
			for _, key := range []string{"workflow_id", "expected_revision", "operations"} {
				if _, exists := fields[key]; exists {
					return fmt.Errorf("create does not accept %s", key)
				}
			}
			return nil
		}
		if err := require("workflow_id", "expected_revision"); err != nil {
			return err
		}
		for _, key := range []string{"name", "description", "steps", "inputs", "graph", "tool_approval_mode", "start_mode"} {
			if _, exists := fields[key]; exists {
				return fmt.Errorf("%s uses operations, not top-level %s", action, key)
			}
		}
		if action == "archive" || action == "delete" {
			if _, exists := fields["operations"]; exists {
				return fmt.Errorf("%s does not accept operations", action)
			}
			return nil
		}
		var ops []map[string]json.RawMessage
		if err := json.Unmarshal(fields["operations"], &ops); err != nil || len(ops) < 1 || len(ops) > af.MaxPatchOperations {
			return fmt.Errorf("patch needs 1-%d local operations", af.MaxPatchOperations)
		}
		for _, op := range ops {
			if err := validateAgentWorkflowOperation(op); err != nil {
				return err
			}
		}
	case "enable":
		switch get("action") {
		case "enable", "disable":
			if err := allowFields("workflow_id", "expected_revision", "expected_hash"); err != nil {
				return err
			}
			return require("workflow_id", "expected_revision", "expected_hash")
		case "bind_event":
			if err := allowFields("request_id", "source_id", "event_name", "workflow_id", "version_id", "arguments", "mapping"); err != nil {
				return err
			}
			return require("request_id", "source_id", "event_name", "workflow_id", "version_id")
		case "update_binding":
			if err := allowFields("binding_id", "binding_revision", "version_id", "mapping"); err != nil {
				return err
			}
			if err := require("binding_id", "binding_revision"); err != nil {
				return err
			}
			if fields["version_id"] == nil && fields["mapping"] == nil {
				return errors.New("update_binding changes mapping or version_id; to change the source, event, arguments or workflow, bind_event a new binding and archive_binding this one")
			}
		case "enable_binding", "pause_binding", "archive_binding":
			if err := allowFields("binding_id", "binding_revision"); err != nil {
				return err
			}
			return require("binding_id", "binding_revision")
		case "skip_event":
			if err := allowFields("binding_id", "binding_revision", "event_id", "reason"); err != nil {
				return err
			}
			if err := require("binding_id", "binding_revision", "event_id", "reason"); err != nil {
				return err
			}
			if len(get("reason")) > 512 {
				return errors.New("reason must be at most 512 bytes")
			}
		}
	case "run":
		switch get("action") {
		case "test_node":
			if err := allowFields("workflow_id", "request_id", "expected_revision", "expected_hash", "step_id", "node_inputs"); err != nil {
				return err
			}
			return require("expected_revision", "expected_hash", "step_id", "node_inputs")
		case "trial", "run_saved":
			if err := allowFields("workflow_id", "request_id", "expected_revision", "expected_hash", "inputs", "files"); err != nil {
				return err
			}
			return require("expected_revision", "expected_hash")
		case "start":
			return allowFields("workflow_id", "request_id", "version_id", "inputs", "files")
		case "cancel", "retry":
			if err := require("run_id"); err != nil {
				return err
			}
			for _, key := range []string{"inputs", "files", "expected_revision", "expected_hash", "version_id", "step_id", "node_inputs"} {
				if _, exists := fields[key]; exists {
					return fmt.Errorf("%s retains the original Run inputs; it does not accept %s", get("action"), key)
				}
			}
		}
	}
	return nil
}

func validateAgentWorkflowOperation(op map[string]json.RawMessage) error {
	var name string
	_ = json.Unmarshal(op["op"], &name)
	allowed := map[string]bool{"op": true}
	required := []string{}
	switch name {
	case "set_metadata":
		if mode, supplied := op["tool_approval_mode"]; supplied {
			var value string
			if json.Unmarshal(mode, &value) != nil || value == "" || !af.ValidToolApprovalMode(value) {
				return errors.New("tool_approval_mode needs standard, strict or auto")
			}
		}
		allowed["name"], allowed["description"], allowed["inputs"], allowed["tool_approval_mode"], allowed["start_mode"] = true, true, true, true, true
		if len(op) == 1 {
			return errors.New("set_metadata needs name, description, inputs, start_mode or tool_approval_mode")
		}
	case "add_step":
		allowed["step"], allowed["index"] = true, true
		required = []string{"step"}
	case "update_step":
		allowed["step_id"], allowed["patch"] = true, true
		required = []string{"step_id", "patch"}
		var patch map[string]json.RawMessage
		if json.Unmarshal(op["patch"], &patch) != nil || len(patch) == 0 {
			return errors.New("update_step needs a nonempty patch without id")
		}
	case "remove_step":
		allowed["step_id"] = true
		required = []string{"step_id"}
	case "move_step":
		allowed["step_id"], allowed["index"] = true, true
		required = []string{"step_id", "index"}
	case "set_graph":
		allowed["graph"] = true
		required = []string{"graph"}
	}
	for key := range op {
		if !allowed[key] {
			return fmt.Errorf("%s does not accept %s", name, key)
		}
	}
	for _, key := range required {
		v, exists := op[key]
		var text string
		if !exists || jsonKind(v) == "null" || jsonKind(v) == "string" && (json.Unmarshal(v, &text) != nil || strings.TrimSpace(text) == "") {
			return fmt.Errorf("%s needs %s", name, key)
		}
	}
	if value, exists := op["index"]; exists {
		var n int
		if json.Unmarshal(value, &n) != nil || n < 0 {
			return errors.New("step index must be a zero-based nonnegative integer")
		}
	}
	return nil
}

func (t *agentWorkflowTool) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if !agentWorkflowBackendAvailable(t.backend) {
		return Result{}, errors.New("internal workflow tools are unavailable in this conversation")
	}
	if err := t.ValidateArgs(raw); err != nil {
		return Result{}, err
	}
	out, err := t.backend.AgentWorkflowCall(ctx, t.group, raw)
	if err != nil {
		return Result{}, err
	}
	if len(out) > 2<<20 {
		return Result{}, errors.New("internal workflow host response exceeds 2 MiB")
	}
	var value map[string]any
	if err := json.Unmarshal(out, &value); err != nil || value == nil {
		return Result{}, errors.New("internal workflow host returned an invalid JSON object")
	}
	var request struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(raw, &request)
	result := Result{Text: string(out), Payload: &ResultPayload{Text: string(out), Structured: append(json.RawMessage(nil), out...), Format: "json"}, Details: map[string]any{"type": "agent_workflow", "group": t.group, "action": request.Action, "result": value}}
	if ok, exists := value["ok"].(bool); exists && !ok {
		message := "Internal workflow operation failed; read structured diagnostics"
		if failure, yes := value["error"].(map[string]any); yes {
			if text, yes := failure["message"].(string); yes && text != "" {
				message = text
			}
		}
		return result, errors.New(message)
	}
	return result, nil
}
