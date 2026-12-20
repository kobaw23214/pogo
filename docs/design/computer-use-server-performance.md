# Computer Use 服务端性能复测

2026-12-18，本机 Apple M5 Max，Go 1.26.5，darwin/arm64。以下数值来自同一工作区优化前后各三轮的中位数。使用脚本模型、回环网关和模拟设备，未连接 Windows 或调用模型服务。回归测试断言行为和计数，耗时只作诊断。

## 实测结果

| 测量范围 | 优化前 | 优化后 |
| --- | ---: | ---: |
| 新画面在决策期间已稳定，脚本返回 watch 到模拟设备回复第二帧 | 453.53 ms | 3.11 ms |
| wait_for 在前一帧返回后约 10 ms 收到变更，从发送通知到模拟设备回复匹配帧 | 65.96 ms | 0.58 ms |
| 连续模式，跨应用五步，从首次观察前到回复停止 | 3.639 s | 3.018 s |
| 256 KiB 决策帧，网关校验后准备输入的内存分配 | 1,058,926 B | 355,302 B |
| 256 KiB 短序列中间帧，相同范围 | 1,059,222 B | 1,326 B |
| 复选框画面的决策指令及工具定义 | 3,114 B | 1,593 B |
| 跨应用编辑画面的决策指令及工具定义 | 3,646 B | 3,169 B |
| 只读连续观察的决策指令及工具定义 | 1,497 B | 1,228 B |

- 五步模拟执行切窗、输入、按键、插入、点击。每次动作回执后模拟设备立即发出新版本通知，约 125 ms 后提供下一帧。两组均为 3 次模型决策、6 次有效观察、5 次操作、3 个后续步骤。约 17% 的节省依赖通知提前到达，普通非连续模式没有这段稳定等待。
- [连续观察](../../web/computer_continuous.go)按服务端收到同一版本通知的单调时钟计算已稳定时长。没有匹配通知时仍等满 450 ms，后续重绘重新计时。暂停清空基准。通知只能唤醒等待，所有动作仍需当前授权、完整新观察、控件复核和独立回执。若未发生像素变化，wait_for 仍按原有间隔重新取帧匹配控件。
- [短序列](../../web/computer.go)在成功重新绑定目标后跳过该中间帧的模型图像编码。最终画面、只读复核和绑定失败后的报告仍按原路径处理。分配量仅测单个控件的服务端输入准备，未包含 Windows 截图、上传、PNG 校验或模型请求。
- [决策指令](../../agent/realtime.go)和[工具定义](../../tools/computer_session.go)按当前可用的操作与剩余步数裁剪。字节数取指令长度与本机 JSON 序列化工具定义之和，不含桌面图像、用户目标、Agent 指令和供应商封装。实际 token 数、模型首字延迟和任务正确率需单独验证。
- [终止处理](../../agent/computer_driver.go)在实时任务只剩报告且回执为 not_executed、dispatched 或 unknown 时直接报告结果。切窗拒绝用例只发生 1 次决策、1 次操作，没有重发。未确认的写入仍须由本人核对。

## 复跑

在 pogo 模块目录运行。使用物理临时目录，避免 macOS 上的符号链接路径触发私有存储检查。排除会访问真实模型的预检。

```sh
export TMPDIR="$(cd "${TMPDIR:-/tmp}" && pwd -P)"
go test -mod=readonly -count=3 -v -run '^(TestComputerContinuousNoticeDuringDecision|TestComputerRealtimeLabelNotice|TestComputerWorkspaceFullRun)$' ./web
go test -mod=readonly -run '^$' -bench '^BenchmarkComputer(Frame|DecisionSpec)$' -benchmem -benchtime=200ms -count=3 ./agent ./web
go test -mod=readonly -race -count=1 -skip '^TestComputerVisionLive' -run 'Computer|Realtime' ./agent ./tools ./web
go test -mod=readonly -race -count=1 ./computeruse/...
go vet -mod=readonly ./agent ./tools ./web ./computeruse/...
```

## 真机验收口径

0.8.3 的 WatchPanel 样本耗时 15,411 ms，其中三次模型请求合计 9,551 ms，首请求到首个 token 为 6,332 ms。两次跨应用样本均停在切窗未执行，不能作为成功耗时基线。不要把本地节省的毫秒数直接从这些样本中扣除。

复测时按同一版本、模型、提示和窗口分组，保留失败次数和未决回执。先对照目标程序的独立日志验证读数、顺序、操作次数，再汇总成功样本的中位数与 P95。单独列出首次请求、已热身请求及失效请求。画面自行变色的等待可能与模型推理重叠。

控制状态的 realtime 新增三个累计字段，值为零时省略。

| 字段 | 含义 |
| --- | --- |
| captures | 已返回的实时取帧调用次数，含失败和后续丢弃的候选帧。与 observations、samples 分开看 |
| capture_ms | 上述调用耗时，包含设备处理、传输和网关校验 |
| wait_ms | 等待事件、画面稳定和控件复查的耗时，不含取帧本身。与 capture_ms 都包含在相应工具耗时内，不要重复累加 |
