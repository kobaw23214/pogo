# Pogo 文档入口

[Pogo 项目首页](../README.md) · [连接 Windows 电脑](../connect/README.md) · [AwesomeDive 客户端](https://github.com/kobaw23214/AwesomeDive)

工作区支持按目录启用本地 Git。使用入口、提交范围和旧版 worktree 接口的迁移记录见[工作区 Git 管理](git-retirement.md)。

浏览器在服务端运行，用户可通过[网页实时接管](browser-web-live.md)。当前实现见 [Wayland 浏览器运行时](browser-wayland.md)。

## 当前使用与边界

| 需要了解 | 阅读 |
| --- | --- |
| 项目当前能做什么、哪些有验证、哪些有缺口 | [项目现状](project-status.md) |
| 平台化后如何处理 TUI 和 CLI | [TUI 退役分析](tui-platform-direction.md)，仅建议，未实施 |
| 身份、账号、会话归属 | [多用户说明](multiuser.md) |
| 几个账号一起指挥一个 Agent、成员之间聊天（群聊） | [群聊](group-chat.md)；规划 [第二期](group-chat-phase2.md)、[第三期](group-chat-phase3.md)、[第四期](group-chat-phase4.md)；行为评测 [room-eval](../cmd/room-eval/README.md) |
| 工作空间共用资料、目录树、快捷方式与 Agent 读取 | [信息库](information-library.md) |
| 文件、Shell、Skill 沙箱的实际边界 | [安全边界](security.md) |
| Agent 对话建流、画布、版本、本人确认与运行记录 | [Agent 内部工作流](agent-internal-workflows.md) |
| 后台执行、定时计划与条件监听 | [后台任务](background-tasks.md)、[定时任务](automation.md) |
| Skill ZIP、私有运行声明、安装和迁移 | [Skill 包](skill-packages-2026-09-24.md)、[组合语义](agent-runtime-composition-2026-09-24.md)、[运行规范](skill-runtime-v1/README.md) |
| 模型和工具调用协议兼容 | [配置](configuration.md)、[工具协议兼容](tool-protocol-compatibility-2026-09-29.md) |
| MCP 目录刷新、监控、配置导出 | [刷新](mcp-client-refresh.md)、[监控](mcp-monitoring.md)、[导出](mcp-export.md) |
| CLI、子进程与定时任务 | [CLI](cli.md)、[子 Agent](subagent.md)、[自动化](automation.md) |
| 对话前端与上下文 | [Web](web-ui.md)、[会话](sessions.md)、[自动压缩](auto-compact.md)、[只整理一段](compact-at.md) |
| 运行结束后另调模型的两件事，和不进对话的提问 | [下一句建议](followups.md)、[回来时的一行回顾](recap.md)、[旁问](side-question.md) |
| 随手叫一次评审（只读评审者看这场对话的改动，给带位置的清单） | [code-review.md](code-review.md) |
| 从 Agent 私聊控制 Windows 电脑 | [配对与授权](../connect/README.md) · [AwesomeDive 客户端与原生执行器](https://github.com/kobaw23214/AwesomeDive) |
| 局域网多台 Windows 电脑接入（P0 模拟节点） | [运行说明](../computeruse/README.md) · [联调记录](computer-use-p0-test.md) · [Computer Use 方案](design/computer-use-windows.md) · [协议 v1](design/computer-use-protocol.md) · 调研对比 |
| 单一浏览器执行路径、旧入口退役与数据迁移 | [原生浏览器单一路径](browser-native-only.md) |
| Docker Web 主路线、连续画面、拖动与输入、引用和候选验收边界 | [Docker Web 浏览器实时接管](browser-web-live.md) |
| 无网站反代的浏览器执行、画面和人工接管 | [原生浏览器运行时](native-browser-runtime.md) |
| 通用 CDP、多目标 iframe/worker、Network/Console、调试恢复与旧方式融合 | [浏览器调试协议与迁移](browser-devtools.md)，已实现并完成本机执行层验证 |
| 通用浏览器取证、断点恢复、单次提交的独立任务验收 | [Browser Use v2 验收](../browser-runtime/eval/browser-use-v2/README.md)，受控网站对照与真实模型运行入口 |
| 内置浏览器与完整 DevTools 的竞品调研、选型和迁移 | [DevTools 调研报告（2026-10-06）](browser-devtools-research-2026-10-06.md)，完整目标调研，当前实现见上项 |
| 接手 browser-use 改造、代码入口、部署与后续优化 | [Browser-use 交接文档（2026-10-01）](browser-use-handoff-2026-10-01.md) |
| 真实模型的浏览器任务成功率与失败回放 | [浏览器任务评测 v1](browser-evaluation.md) |

## 历史记录怎么读

`agent-studio-*-2026-09-23.md`、`agent-platform-research-2026-09-22.md`、各 phase validation 和设计调研文档记录当时的设计或验收。保留其中的时间、镜像和验证结果用于追溯；不能据此认定当前工作区或当前服务已经通过同一验收。

[harness-design.md](harness-design.md) 保留核心机制及设计演进，不能代替平台功能清单。`text-tool-call-compat-2026-09-29.md` 是问题提案，实际实现以工具协议兼容文档及源码为准。

维护规则：能力变化同步更新主题文档和现状表；缺陷修复后附对应验证再关闭限制；部署记录必须独立记载镜像标识及验收范围。不要用旧测试数量、旧依赖数量或示例配置推断当前状态。
