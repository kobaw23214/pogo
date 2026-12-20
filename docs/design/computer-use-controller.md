# Computer Use 专用模型会话

Pogo Connect 0.5.2 · Windows 协议 `pogo-win/4`

## 决策边界

Agent 提交目标，当前任务的控制器选择允许的动作。Windows 决定本机能执行什么。每次任务只有一套设备、用户、模型路由和权限，沿用私聊的暂停、改口、接管和写入回执。普通聊天仍可使用其原有工具。电脑任务进入独立的决策模式后只能调用 `computer`。

例如用户问“这台电脑现在开着什么软件”，目标为唯一匹配的在线设备，首个命令为 `list_apps`。Agent 直接把这条命令送入现有的工具审查流程，省去一次询问模型的往返。客户端通过管理通道返回可共享应用名，模型仅根据结果回答。这个问题不申请控制租约，也不需要截图。

### 一轮决策

1. [Web 入口](../../web/computer_directory.go)依据当前用户请求、本人私聊、Agent 的有效工具、设备目录、显式选机和权限决定最大范围。明确点名失败时不能替换设备。可用 `/computer 具体任务` 主动进入电脑模式。自然语言仍有识别边界。
2. [控制器](../../web/computer_session.go)生成 `ComputerState`。每次仅开放当前阶段允许的动作。已明确的应用命令经 `agent.ComputerCommand` 交给正常工具审查和派发。普通桌面任务由模型逐步决策。授权只属于本次运行。
3. [决策适配器](../../agent/computer_driver.go)保留 Agent 的系统策略，传入当前目标、本次已接受的改口、步骤预算、已核实操作摘要和最后一条对应工具结果。模型只能返回一条符合当前阶段的结构化操作。多个动作、其他工具或错误字段整轮拒绝，禁止把文本当指令执行。
4. [命令校验](../../tools/computer_session.go)和实际执行分别校验参数、运行身份、当前状态和本地可用操作。模型使用一次性观察引用，不接触窗口句柄或连接凭据。退出时清除窗口数据。对话中保留用户消息、动作类型、回执摘要和最终回答，最终回答可以包含用户请求的应用信息。
5. `finish(text)` 被转为普通的最终回答。仅剩汇报阶段时兼容模型直接返回的最终文本。任务随运行结束自动释放控制。主动 `release` 会先清除可见窗口数据。

### 命令接口

[ComputerRequest](../../tools/computer.go) 是强类型命令，`ComputerState` 是当下的授权视图。Agent 创建 `ComputerCommand(state, req)` 仅提出一个操作，执行前仍要走工具审查。`tools.DispatchComputer(ctx, req)` 供已获授权的本机宿主在工具派发层调用，必须持有当前运行的上下文和元数据。调用方不能用这个 API 创建授权。普通聊天、MCP 导出、后台任务和跨账号调用不继承权限。

| 范围 | 可用动作 | 约束 |
| --- | --- | --- |
| 本人设备目录 | `list_devices`、`device_info`、`select_device` | 名称或别名解析，设备歧义时先让用户指明 |
| 管理通道 | `list_apps`、`list_windows`、`active_window` | 只返回应用名和活动标记，分别按应用去重、按窗口保留、仅过滤前台。没有匹配项不代表电脑空闲 |
| 独立应用控制 | `focus_window`、`launch_app` | 需要本机前台访问与操作权限。单次 invoke 后释放，禁止在同一租约继续编辑。重名或清单截断时拒绝切换。仅能启动无参数的系统记事本 |
| 目标窗口 | `connect`、`status`、`observe`、`wait_for`、`act`、`release` | `wait_for` 等待精确标签，至多观察 7 次。只把匹配的一次观察供后续操作使用。截图需另行授权 |
| 复合任务 | `fill`、`fill_cells` | 对应表单单字段、Excel 多个字面值。逐个操作取得新观察和回执，遇到失败立即终止 |
| 回答 | `finish` | 输出文本，不能执行桌面操作。每个任务最多 32 个控制器步骤 |

### Excel 示例

用户请求“用电脑编辑前台 Excel，A2 改成茉莉花茶，B2 改成 8，保存工作簿”。控制器可接受下面的高层动作。

```json
{
  "action": "fill_cells",
  "sheet": {
    "cells": [
      {"address": "A2", "text": "茉莉花茶"},
      {"address": "B2", "text": "8"}
    ],
    "save": true
  }
}
```

最多 8 个互不重复的 A1 至 D8 单元格。根据用户明确提供的地址和值匹配，保存需用户明确要求。首次写入前检查所有目标是否属于原生 Excel 适配器。每步重新获取并核对引用，按顺序验证写入，最后仅保存一次。不会自动回滚已生效操作。暂停时等在途的单步回执，废弃剩余计划。恢复后需要重新观察，再按最新改口决策。结果不明时保留账本并阻止接下来的写入。

### 客户端与性能

[本机 Rust 模块](https://github.com/kobaw23214/AwesomeDive) 只处理 Windows 顶层窗口候选与可见性。C# 继续核对会话、用户、完整性、窗口身份、应用限制、UIA 和 COM。窗口候选句柄只驻留本机。只读管理查询不传标题、路径、文档名或正文，最多返回 64 个符合条件的窗口。最小化窗口、部分浏览器、受保护窗口、其他桌面和后台进程不在清单中。

启动和切换有不同的验证条件。启动记事本后检查是否出现新的合格 Windows 记事本窗口。切换需要确认目标真正位于前台。用户在前台点击「连接并允许操作」且允许控制时，Wails 主窗口调用 [AllowSetForegroundWindow](https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-allowsetforegroundwindow)，只将本次前台切换权限传给本机已启动的执行进程。新的本机输入可能撤销这项权限。管理重连不会重新执行这一步。Windows [前台切换规则](https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-setforegroundwindow) 可能拒绝请求。不要修改前台锁定设置或伪造本机输入。获知启动成功后不可声称已切换，未确认的写入不得自动重试。

测试将设备往返次数、模型调用次数和稳定性分开看。在受控模型和模拟 Excel 适配器下，包含两个单元格和一次保存的完整任务由两次模型决策完成，仍有三条独立写入回执。尚无同任务 Rust 和 C# 的对照结果，不能据此推算语言迁移的提速比例。

### 回归

在 `pogo/` 运行下面的测试。网络测试采用独立证书和回环设备。跨语言联调需要 .NET 10 和本机 Docker 镜像。

```sh
go test -race ./computeruse/...
go test -race ./tools ./agent ./web ./internal/webgateway -run 'Computer|LiveControl|Gateway|BuiltinOptIn'
(cd windows-client && tests/documents.sh && tests/lease-link.sh && tests/management-link.sh)
(cd connect/native-desktop && cargo test --offline --locked)
(cd connect/frontend && npm test)
```
