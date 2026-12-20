# Computer Use P0 联调记录

2026-12-17 · 对应[实现与复跑方法](../computeruse/README.md)和[协议草案](design/computer-use-protocol.md)。

## 结论

同一局域网内，Windows x64 节点已主动连接 Mac arm64 测试网关。双方通过真实 TLS 1.3、双向证书认证和 WebSocket 交换控制消息。两台物理机各运行两个独立模拟节点。每个节点有自己的身份、连接和内存表单。窗口观察、写入和保存均为合成操作，未操控真实 Windows 桌面。

| 检查 | 结果 |
| --- | --- |
| 本地规模 | 100 个逻辑设备同时在线，并发上限 10，每设备 10 轮。1,000 个任务，2,000 次动作核验，1,000 次同机占用拒绝和 1,000 次旧观察拒绝。未决动作 0 |
| 局域网最终复测 | Mac 2 节点、Windows 2 节点，4 路并发，每设备 50 轮。200 个任务，400 次动作核验，200 次同机占用拒绝和 200 次旧观察拒绝。未决动作 0。两端进程均退出 0 |
| 续租与心跳 | 第一批任务持有租约 17 秒，超过 10 秒看门狗及 15 秒 Ping 周期。包含该等待的最终一轮用时 21.371 秒。不是 Windows GUI 延迟 |
| 故障注入 | 5 个独立场景各重复 200 次共 1,000 次通过。另在单次未完成动作中插入 1,000 条无关或迟到回复，只有正确关联的回执生效 |
| 格式与回归 | Schema 的 17 类控制消息覆盖 39 个正例和 21 个反例。新增 7 个 Go 包的 41 项顶层测试与 27 项子测试通过竞态检查，go vet 通过 |
| 构建 | Mac 网关与 Windows amd64 节点构建完成。Go 仓库排除本机历史 browser-runtime/eval/runs 下的 5 个独立评测快照后，其余 88 个包编译通过 |

### 验证方式

在 Mac 交叉编译并比对 Windows 临时目录内的 EXE 与源文件的 SHA-256。通过原有免密 SSH 传输程序及仅对本轮有效的设备凭据。节点直接向 Mac 局域网地址连接，未用 SSH 隧道转发协议。未修改 Windows 防火墙、信任根、系统时钟和启动项。完成后确认远端测试目录已删除、测试监听已退出。未变更生产服务。

第一次联调时双方时钟相差约 2.5 秒，直接比较墙钟导致 CLOCK_SKEW。修复后按 hello 到 welcome 的本地单调时间间隔估计服务器时间范围。动作派发前和确认接收后都以保守时间上界检查截止时间。没有放宽时钟不确定度阈值。测试覆盖正负 2.5 秒偏差、往返时间过长、续租漂移和已过期动作。

控制面另外验证了同一 Run 不得换机、越权访问、证书冒用、重复上线、撤销、只读授权、锁屏、用户接管、取消后回调尚未结束、租约失效、设备重连、SQLite 重启、矛盾回执和陈旧消息。故障注入的五个重复场景为 accepted 后断开、错误结果 ID、错误查询回执 ID、错误租约代次、未经 accepted 的结果。设备连接或执行结果不确定时，不自动重发写命令。

```sh
# 在 pogo/ 下
go test -mod=readonly -race -count=1 ./computeruse/... ./internal/culabcert ./cmd/pogo-cu-lab ./cmd/pogo-cu-node
go vet -mod=readonly ./computeruse/... ./internal/culabcert ./cmd/pogo-cu-lab ./cmd/pogo-cu-node
go test -mod=readonly ./computeruse -run '^TestFaultReconcileAfterDisconnect$' -count=200 -timeout=3m
go run -mod=readonly ./cmd/pogo-cu-lab -local 100 -parallel 10 -rounds 10
# 局域网复测需两端执行，证书分发步骤见实现说明
# 网关参数 -listen <本机内网IP>:0 -local 2 -parallel 4 -external win_a,win_b -dir <新目录> -rounds 50 -hold 17s
# Windows 参数 -dir . -devices win_a,win_b -url <网关打印的完整WSS地址> -timeout 50s
```

### 尚未验证

- 尚未使用两台不同的 Windows 物理机、跨 VLAN 网络或长期运行的生产网关。
- 尚未接入 Pogo 网页和模型。当前测试没有真实 Windows UIA、画面、键鼠、托盘弹窗或系统账号权限边界的结论。
- 专用机预授权、用户自行配对、证书自动轮换、服务端持续审计和图像数据面仍属于后续工作。P0 仅供模拟器集成，禁止把测试口令或短效实验凭据用作生产授权。
