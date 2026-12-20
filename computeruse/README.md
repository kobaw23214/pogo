# Computer Use 协议和多机调度 · P0

> 使用实际的 Pogo Web 和 Windows 客户端请看 [P1 启动和验收](../docs/computer-use-p1.md)。本页介绍可独立复跑的 P0 模拟实验。

2026-12-17。此阶段交付可嵌入的 Go 网关、多机调度器、SQLite 账本和两种模拟程序。真实传输使用 TLS 1.3、双向证书和 WebSocket。Windows 上的程序只读写进程内的虚拟表单。**它没有桌面操作、截屏、Shell 或用户文件访问能力**，仅从指定目录读入测试连接所需的证书和私钥。没有更改 Pogo 默认启动方式或启用新端口。

[整体设计](../docs/design/computer-use-windows.md) · [协议草案](../docs/design/computer-use-protocol.md) · [联调记录](../docs/computer-use-p0-test.md)

新版 Windows 客户端的[双通道协议](../docs/design/computer-use-protocol.md#双通道客户端)在长连接上维护在线状态，按需单独建立控制连接。v4 支持[应用清单和独立应用租约](../docs/design/computer-use-protocol.md#v4-应用查询与切换)。可运行 `go test -race ./computeruse/... -run 'TestManaged|TestDesktop|TestApplications'` 复现 mTLS 回环及协议验证。下文的 P0 模拟节点继续使用兼容的合并连接。

## 快速验证

在 Go 模块目录 `pogo/` 执行。默认进程仅绑定回环地址并自动选择端口。

```sh
go run -mod=readonly ./cmd/pogo-cu-lab
go run -mod=readonly ./cmd/pogo-cu-lab -local 100 -parallel 10 -rounds 10
go test -mod=readonly -race ./computeruse/... ./internal/culabcert ./cmd/pogo-cu-lab ./cmd/pogo-cu-node
```

每轮每台有一个独立 Run。程序申请本机模拟授权，尝试重复占用，读取表单，填入含设备 ID 和轮次的中文标题，验证过期观察被拒绝，重新观察后保存一次，再次读取并核对标题和累计保存次数，最后释放控制。任一断言不成立或有未核对动作时返回非零状态。测试不调用模型。

## 从 Windows 连接到 Mac 上的临时网关

在 Mac 上构建。使用新目录，不把凭据放入工作区或安装包。

```sh
work="$(mktemp -d)"
go build -trimpath -o "$work/pogo-cu-lab" ./cmd/pogo-cu-lab
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o "$work/pogo-cu-node.exe" ./cmd/pogo-cu-node
```

把下方示例地址换成网关**本机**的局域网地址。命令会生成仅用于本轮的测试 CA，每个设备有独立证书。签发密钥和服务器私钥只在内存。执行结束后监听器自动退出。若使用预编译包，直接调用包内的 `pogo-cu-lab`。

```sh
"$work/pogo-cu-lab" -listen 192.168.1.20:0 -local 1 -external win_a -dir "$work/credentials" -parallel 2 -rounds 3 -hold 12s -timeout 5m
```

保持网关运行，按其打印的 `endpoint` 连接。通过已认证的文件传输将 `pogo-cu-node.exe`、`credentials/ca.pem`、`credentials/win_a.crt`、`credentials/win_a.key` 放入 Windows 用户独享的同一临时目录。**只给设备对应的私钥**，无需安装任何根证书。不要跨机器复用同一个身份。切到该目录执行下面的 PowerShell 示例，替换端口为网关实际输出值。

```powershell
.\pogo-cu-node.exe -dir . -devices win_a -url wss://192.168.1.20:51000/node/v1/connect -timeout 3m
```

可在网关指定 `-external win_a,win_b` 并分发到两台 PC。单台 Windows 用 `-devices win_a,win_b` 也能同时运行两个逻辑模拟节点，二者必须使用不同的身份和私钥。每次运行都使用新目录和新凭据。网关导出端要求支持 Unix 目录权限。窗口期最长 25 分钟，测试证书有效期 30 分钟。连接错主机、证书不匹配或意外断开时不会重试。清理两端本轮临时目录后，旧文件无法用于下次实验。

## 供 Pogo 后端集成

1. 打开 [ledger.Open](ledger/ledger.go) 指向独立、私有且仅单实例使用的 SQLite 文件。调用 `Register` 登记由服务端核实的账号实例、随机设备 ID 和 DER 证书 SHA-256 指纹。示例程序使用 `:memory:`，重启持久化由文件库测试单独覆盖。库不允许已吊销身份重新登记，不支持多进程同时管理一份账本。
2. 用 `computeruse.New(store)` 构造网关，在独立的 `http.Server` 上使用 [ServerTLS](gateway.go) 和该网关作为 Handler。只暴露 `GET /node/v1/connect` 的 mTLS 升级。拒绝 Cookie、网页登录凭据、未经验证的证书和非 v1 子协议。设备上线不授予控制权。
3. 由已认证的宿主调用 `Devices(principal)` 获取本人设备，按用户明确指定的设备构造 Binding。实际账号实例、Agent 版本、会话、Run、模型路由及许可范围必须由宿主提供，不能直接接受模型或网页提交的身份。`Slot="demo"` 只用于模拟器。
4. [Schedule](schedule.go) 接收并发上限和 Job 切片，每个 Job 固定一台设备与一个 Run。只排队未开始的任务意图。每个批次按输入顺序返回独立错误；不同批次共享同机和同 Run 的排他检查。拒绝掉线、重复目标或越权任务，不改投其他电脑。回调须尊重上下文，在其内部用 `Observe` 得到新引用，再用 `Act` 执行一次。`Schedule` 负责结束和取消时停控，调用低层 `Acquire` 的宿主则必须自行调用 `Lease.Stop`。
5. `ErrUnknown` 表示可能已经发生副作用。用原 action_id 调 `Reconcile`，不要重发。设备离线时原租约失效，重连仅允许查回执或重新申请。仍在执行的动作阻止并发写入。v9 管理连接上，历史未核实的回执只阻止原 Run 继续写入，新 Run 可独立取得写租约。旧协议仍按设备阻塞。跨重启的 Run 和设备绑定不可改投。仅 confirmed 的停止回执代表对端确认停控，停止等待超时不会重新允许动作。
6. 运行结束、撤权、退出时分别调用 `Lease.Stop`、`Gateway.Revoke`、`Gateway.Close`，最后再关账本。网关不会在没有宿主调用的情况下执行操作。参考[完整调用示例](../cmd/pogo-cu-lab/main.go)和[故障注入测试](fault_test.go)。

## P0 与后续边界

- [protocol](protocol/codec.go) 校验 19 类控制报文、字段和大小上限。嵌入的 Schema 必须和设计目录逐字节一致。业务层还会核对方向、连接、代次、请求关系、动作 ID、窗口、观察有效期和权限。
- [暂停与继续](../docs/design/computer-use-protocol.md#暂停与继续)仅在支持此扩展的客户端上可用。宿主先查 `DeviceStatus.LiveControl`，拿到租约后以 `Lease.SupportsControl()` 为准。已派发动作有确定结果后才能调用 `Lease.SetPaused(ctx, true)`。成功暂停后仍需保活，继续用 `Lease.SetPaused(ctx, false)`，收到确认再重新观察。控制请求失败时停止该租约。旧的模拟器保持原有行为。
- [sim](sim/node.go) 只支持 tree、set_value、invoke、scroll 的固定表单。视觉消息有格式定义，本阶段网关不签发图像权限。连接最多保存 65,536 条消息 ID，超出后拒绝以免无界占用。模拟器内存中的去重记录仅在复用同一 Node 时保留，程序结束即清空。
- 设备登记采用测试证书预置。本机弹窗、生产配对及续签、发起页保活、模型工具、真实 Windows UIA / 截图 / 键鼠、视频流、Pogo Web 设备页属于后续工作。测试 CA 和 demo 槽位不应出现在生产注册流程。
