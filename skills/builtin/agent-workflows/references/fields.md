# 字段速查

`agent_workflow_*` 工具的声明只列出字段名和取值，嵌套对象的形状和逐字段的规则在这里。宿主按完整的规则校验每一次调用；调用被拒时，报错会说出是哪个字段、哪条规则，回到这里查对应的一节。代码节点、graph、迭代与循环的用法另见同目录的 [code-nodes.md](code-nodes.md)、[graph.md](graph.md)、[iteration-loop.md](iteration-loop.md)。

The field notes below are the wording the tool declarations used to carry.

## Workflow definition (create, set_metadata, validate's definition)

- `start_mode` accepts `manual` (the default for new workflows) or `dataflow`. Bound events start production dataflow runs. Set the mode on create or in a `set_metadata` operation.
- `name`: internal workflow name. `description`: reusable purpose.
- `inputs[]`: see Inputs. `steps[]`: 1 to 200 steps, see Steps. `graph`: see Graph. `tool_approval_mode`: see Tool approval mode.

## Inputs

- `key` (required): stable input parameter key. `label`: user-facing label. `required`: whether a nonempty runtime value is required.
- `type`: text, boolean, select, number, integer, object or array. Omit for legacy text. boolean form values remain yes/no and become JSON booleans at code input boundaries. number/integer/object/array are typed JSON data; select requires options. Prefer choices over typed yes/no.
- `options[]`: `{value, label}` select choices; `value` is the stable nonempty choice value, not its display label. boolean may provide exactly yes/no with custom labels. Text inputs cannot have choices.
- `default`: optional default runtime string; boolean must be yes/no and select must match an option value.
- Values passed to a Run (`agent_workflow_run` and `validate`'s `inputs`): explicit values matching the declared inputs. Legacy text/select accept strings; boolean accepts yes/no (or a JSON boolean); numeric/object/array inputs accept native JSON values or JSON text. Source conversations are not copied automatically.

## Steps

- `id` (required): stable step ID; retain it during local edits. `kind` (required): agent, confirm, code, condition, parallel, join, iteration or loop. `title`: short user-facing step title.
- `task` (agent): task for the owning Agent; inputs and prior step outputs may be referenced.
- `prompt` (confirm): the question shown to the actual user at a confirm step.
- An agent step runs with this Agent's capabilities; a confirm step waits for the actual user.
- `output_file` (agent only): optional expected output file relative to the Run workspace; no absolute path or traversal. Code nodes return typed output data and cannot declare output_file. Graph workflows reserve `inputs/` for frozen materials; definitions containing iteration also reserve `iteration-results/` for copied per-item artifact inputs.
- `skills` (agent only, up to the per-step limit): authorized stable Skill IDs returned by read resources. Explicit Skill bindings; no new tool permission. An empty list removes bindings.
- `shortcuts` (agent only): authorized stable shortcut IDs returned by read resources; explicit reusable material bindings, never arbitrary paths or invented names.
- `condition`, `code`, `policy`, `iteration`, `loop`: below.
- In `update_step`, `patch` carries only the fields to change, with the same shapes; `id` cannot change. `code` is patched field by field, but a supplied `code.inputs` or `code.outputs` replaces that whole map, so include every field to retain. `condition`, `code`, `policy`, `iteration` and `loop` may be null in a patch.

## Condition

- `source` (required): exact data reference: `inputs.key(.field/index)`, a guaranteed predecessor `steps.id.summary/artifact/feedback`, or `steps.id.output(.field/index)` from code/join; no expressions or braces.
- `operator` (required): equals, not_equals, contains, not_contains, is_empty, not_empty, gt, gte, lt or lte.
- `value`: literal comparison value; numeric operators require a finite number; omit for is_empty/not_empty.

## Code

A code step runs the saved Python or JavaScript directly, without an LLM, and never receives Agent tools or credentials.

- `language` (required): python or javascript.
- `source` (required): versioned UTF-8 source, at most 64 KiB. Define `main(inputs)` returning a JSON object, with outputs exactly matching the declared fields. No implicit Agent tools, Skills, shortcuts, filesystem or network access.
- `inputs` (required): up to 64 named inputs, each `{type, source | value}` with type string, number, integer, boolean, object or array. Exactly one source or value. A source is `inputs.KEY(.field/index)` or a guaranteed upstream `steps.ID.output(.field/index)`, or summary/artifact/feedback; a join output is keyed by successful ancestor code step ID. Bind existing typed data or explicit literal samples; never interpolate values into code. Inside an iteration or loop body, sources may also be `iteration.item/index` or `loop.state/index`.
- `outputs` (required): 1 to 64 output fields and their ValueSchema. Each is required; return no extra top-level fields. Complete input/output JSON is at most 256 KiB.
- ValueSchema: `{type, items?, properties?, required?}`. `items` is required for array schemas (another ValueSchema); `properties` maps object property names to nested ValueSchemas, and undeclared object fields are rejected when properties is declared; `required` lists required nested object field names (every top-level output field is always required). Maximum schema depth is 8.
- `timeout_seconds`: host-bounded execution timeout, 1 to 60 seconds; omit or 0 uses 10.
- A literal `value` is JSON data, never an executable expression; runtime types are checked against the saved declarations.

## Policy (pure-data code only)

- `max_retries`: 0 to 2. Retry actual script failures at most twice; never retry cancellation, revoked permission or storage errors.
- `retry_delay_ms`: 0 to 5000. `on_failure`: stop or fallback.
- `fallback`: required only with `on_failure: fallback`; must exactly match the code node's declared outputs. The original failed attempt remains visible.
- Cancelled, revoked or uncertain external Agent actions are never retried automatically.

## Iteration

A bounded container mapping an array through one agent or code body; no nested control nodes. Bodies of iteration and loop count toward the node limit.

- `items` (required): `{type: "array", source | value}`: exactly one source or value, a declared `inputs.KEY` or a guaranteed upstream `steps.ID.output.FIELD`, not a local iteration/loop variable.
- `body` (required): `{id?, kind: agent | code, title?, task?, output_file?, code?, policy?, skills?, shortcuts?}`. `id` is an optional local body ID; the host attributes execution and resources to the outer container node. An Agent body's `task` may refer to `iteration.item(.field/index)`, `iteration.index` and guaranteed outer input/predecessor data; values are substituted once as data. `output_file` is relative to that item's isolated workspace, with no `inputs/`, `resources/` or `iteration-results/` path. `skills` and `shortcuts` are for Agent bodies only and grant no permission. `code` and `policy` have the same fields as a code step's.
- `concurrency`: 1 to 10, default 1; shares the Run's ten execution slots with all other nodes. `max_items`: 1 to 100, default 100; input above the limit is rejected, not truncated. `on_item_error`: stop (default) or continue, which records a failed item and places null at its original result index; it does not rerun Agent effects.
- Output: `{items: [actual output or null], errors: [{index, error}], total, completed, failed}`. Each successful item keeps the complete body output JSON object; fields are not flattened into numbers. Skip null failed items and read the declared body output field when aggregating; `failed` is a count and `errors` has the details. Aggregate JSON is at most 256 KiB.

## Loop

A bounded container repeating one code body.

- `initial` (required): `{type: "object", source | value}`, with the same source rules as iteration items.
- `body` (required): a code body, the same fields as an iteration body with `kind: code`. Its inputs may also use `loop.state/index`; each successful round's object replaces the state.
- `until` (required): `{source, operator, value}`, where source is only `loop.state(.field/index)` or `loop.index`, checked after each successful body execution (index is zero-based); the operators are the condition's; value is a literal (a finite decimal for numeric operators), no scripts or expressions.
- `max_iterations` (required): 1 to 100, a hard bound. Reaching it without satisfying until fails and retains the final state.
- Output: `{state, iterations, limit_reached}`.

## Graph

Optional. Without a graph, steps run in order. With one, edges from `__input` to `__output` control execution, with condition, parallel and join nodes; cycles are rejected. move_step does not rewire edges, so change steps and graph in one atomic patch. Read only guaranteed completed predecessors; reference join outputs for paths that may be skipped.

- `version` (required): must be 1. `edges` (required): 2 or more `{source, target, branch?}`: source is a stable step ID or `__input`, target a stable step ID or `__output`; `branch` (true or false) is required only on condition outputs and omitted on all other edges.

## Tool approval mode

standard, strict or auto: the default tool review inherited by every Agent node. standard reviews Bash and other sensitive tools; strict reviews mutations; auto skips ordinary tool reviews. Omitted keeps legacy standard; Runs and retries keep their frozen mode. Set it only for an explicit user choice, never to bypass a pending review. It never skips human-confirmation nodes or grants missing tools, files or external access.

## Archive and delete

- archive keeps versions and history.
- delete needs `workflow_id`, exact `expected_revision` and `request_id`. It hides and disables the workflow but keeps all versions, Runs and artifacts, is refused while any Run or execution is unfinished (end the Run explicitly first), and a deleted workflow cannot be edited, restored, enabled or run.

## Runs (agent_workflow_run)

- `test_node`: needs exact `expected_revision`/`expected_hash`, `step_id` and explicit `node_inputs` that exactly match the code node's `code.inputs` names and types. It records an independent trial Run, executes only that code node and skips all others, and does not activate or alter the draft. Code tests run real isolated code, not the model; inspect output, code_inputs and code_execution logs with read run. Upstream references are not executed or copied from other Runs.
- `run_saved`: run the current saved manual workflow with `workflow_id`, `request_id`, `expected_revision` and `expected_hash` from get, plus the selected inputs/files. No activation step is required. Each run keeps the definition and inputs used at admission.
- `trial`: needs exact `expected_revision`/`expected_hash` and executes a frozen draft without changing activation. `start` uses an enabled manual version, optionally a `version_id`. Both modes support an explicit trial, cancellation and retry of an eligible run.
- `files`: explicit selected files relative to the authorized Agent/source-chat workspace; the host validates them and copies them into the Run.
- `request_id`: a unique 1 to 128 character key for one unchanged execution or control intent.
- This tool cannot confirm, approve, alter identities or recursively launch workflows from an execution session.

## Reading (agent_workflow_read)

- `capabilities` returns the actual limits (max_steps, max_parallel_nodes), the supported tool_approval_modes and default_tool_approval_mode.
- `list` and `get` return definitions with their exact revision and hash. get, runs and validating a saved workflow need `workflow_id`.
- Workflows are reusable across this Agent's conversations. Use real returned IDs; the host supplies user and Agent identity.
- `item_index`: optional zero-based iteration item for artifact; the host verifies the exact recorded item snapshot, never an arbitrary path.
- `source_session_id`: optional authorized source-chat session for resources discovery; it must belong to the current Agent and user.
- `include_deleted`: only for list; includes deleted and archived workflows for read-only history.

## Versions and templates

- read `versions`: `workflow_id`, optional `before_revision` (the `next_before_revision` of the previous page). Each version has `version_id` (definition hash), `revision`, `is_current_draft` and `is_enabled`; `enabled_version` is the one in use.
- read `version`: `workflow_id`, `version_id` and `target_revision`, exactly as versions returned them.
- edit `restore`: `workflow_id`, the draft's exact `expected_revision`, `version_id`, `target_revision` and `request_id`. It saves that version as a new draft revision; the enabled version, earlier versions and Runs stay as they are, so enable the restored draft explicitly when the user wants it in use.
- read `export_template`: `workflow_id`; returns `template_json`, the workflow (definition and canvas layout) as text. To give it to the user as a file, write it unchanged.
- edit `import_template`: `request_id` and `path`, a template file relative to this conversation's workspace. It creates a new workflow; a repeated request_id returns the same one.

## Event triggers

Fields of read `event_preview` and enable `bind_event` / `update_binding`; the procedure is in [triggers.md](triggers.md).

- `source_id`: an event source granted to this account, from read `event_sources`.
- `event_name`: an event type of that source with `bindable` true, from read `event_types`.
- `version_id`: the workflow's enabled version (get's `enabled_version`); its start_mode must be dataflow.
- `arguments`: subscription arguments matching the event type's `arguments_schema`.
- `mapping`: `{input key: JSON Pointer}`. Keys are the version's declared inputs; every required input without a default needs one. Pointers start at the event: `/data/...` (RFC 6901: `~1` for `/`, `~0` for `~`, array indexes as numbers), `/eventId`, `/name` or `/timestamp`.
- `sample` (event_preview only): `{event_id?, name?, timestamp?, data}`; `data` is the event's data object, `event_id` defaults to preview and `name` to event_name. Nothing is saved or started.
- `binding_id`, `binding_revision`: from read `event_bindings`; every change of a binding needs the current binding_revision.
- `event_id`, `reason` (skip_event): the binding's `blocked_event_id` and one line on why, at most 512 bytes.
- `before` (event_history): the `next_before` of the previous page.
