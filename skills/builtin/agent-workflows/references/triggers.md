# MCP 事件触发（数据流工作流）

开始方式为数据流（`start_mode: dataflow`）的流程，正式运行由外部 MCP 来源推来的事件启动：
账号把某个来源的某种事件“绑定”到流程的**已启用版本**，事件字段按映射填进流程输入，
每来一条就起一次真实运行（真实模型和工具）。字段形状见 [fields.md](fields.md) 的 Event triggers。

## 谁能做什么

- 管理员：打开“MCP 事件触发”总开关、给账号授权来源。你做不了，也不要绕：
  `event_sources` 返回 `events_enabled: false` 或空列表时，照它的 `next` 告诉用户找管理员。
- 你（替当前用户、只限当前 Agent 的流程）：看来源和事件类型、建绑定、预览映射、
  启用/暂停/归档、跳过卡住的事件、看触发记录。
- 绑定的增改和启停都用 `agent_workflow_enable`，会按对话的审批模式请用户确认。
  只有用户明确要求时才建绑定或启用；启用后外部事件会自动起运行，可能产生真实效果。

## 从零配好一个事件触发

1. 流程准备好：`start_mode` 是 dataflow，草稿校验通过，按需试跑（`trial`），再 `enable`。
   用 `get` 记下 `enabled_version`（64 位哈希）和已声明的输入。
2. `agent_workflow_read {"action":"event_sources"}`：选 `available: true` 的来源，记 `source_id`。
3. `agent_workflow_read {"action":"event_types","source_id":"…"}`：选 `bindable: true` 的事件，
   按 `arguments_schema` 准备订阅参数，按 `payload_schema` 写映射。
4. 先预览，不保存：

```json
{"action":"event_preview","source_id":"SOURCE_ID","event_name":"issue.created","workflow_id":"WORKFLOW_ID","version_id":"ENABLED_VERSION",
 "arguments":{"team":"finance"},"mapping":{"topic":"/data/ticket/title","paging":"/data/paging"},
 "sample":{"data":{"ticket":{"title":"打印机坏了"},"paging":true}}}
```

   返回 `inputs` 就是这条样例会填进流程的值。必填输入要有映射；路径不存在时用流程默认值。
5. 保存为草稿绑定（还不监听）：`agent_workflow_enable` 的 `bind_event`，加 `request_id`，其余同预览（不带 sample）。
6. 用户同意后启用：`{"action":"enable_binding","binding_id":"…","binding_revision":1}`。
   `event_bindings` 里 `state` 变成 `active` 才算在监听（`pending`、`connecting` 是还在连）。

## 看状态和处理问题

`event_bindings`（可带 `workflow_id`）列出绑定。常见 `state`：

| state | 意思 | 怎么办 |
|---|---|---|
| draft | 草稿，没在监听 | 用户要用时 `enable_binding` |
| pending / connecting / active | 等待连接 / 连接中 / 监听中 | 无需处理 |
| paused | 用户暂停了 | 要恢复时 `enable_binding`（会补收可用的历史） |
| paused_version | 流程换了启用版本，绑定还指着旧版本 | `update_binding` 把 `version_id` 换成新的启用版本（映射按新版本输入重查），再 `enable_binding` |
| blocked_mapping | 某条事件映射不进流程输入，卡住了 | 看 `reason` 和 `blocked_event_id`；能改映射就 `update_binding` 改 `mapping` 再 `enable_binding`；这条事件本身坏了就 `skip_event` |
| source_disabled / requires_auth / revoked | 来源被停用、身份要重新授权、授权被撤销 | 告诉用户找管理员 |
| replay_unavailable | 来源不支持断线补收 | 告诉用户这个来源只能实时接收 |
| archived | 已归档 | 不再使用；要重新接收就新建绑定 |

`workflow_enabled_version` 出现在绑定上，表示流程现在启用的版本和绑定的不一样。

- `event_history`（`binding_id`，可带 `before` 翻页）：每条记录的 `kind`（admitted、skipped、blocked_mapping…）、
  `event_id`、`run_id`、`run_status`、重复投递数。看运行详情用 `run`（workflow_id + run_id）。
- `skip_event`：只跳过这一条 `blocked_event_id`，记下是谁、为什么跳过，其后的事件照常接收。不能用它跳过还没卡住的事件。
- `pause_binding` 停止接收新事件，不取消已在跑的运行；停掉运行用 `agent_workflow_run` 的 `cancel`。
- `archive_binding` 不可撤回；只改映射或版本用 `update_binding`。改来源、事件、参数或目标流程：新建一个绑定，再归档旧的。

## 幂等和冲突

- `bind_event` 用同一个 `request_id` 重发，返回同一个绑定；换了内容用同一个键会被拒。
- 其他改动都带 `binding_revision`。已经是那样的（再启用一个在监听的、再暂停一个已暂停的）直接返回 `unchanged: true`。
- revision 不对：先 `event_bindings` 读最新的，看清别人改了什么再决定。
