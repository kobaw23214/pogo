# Connect a Windows PC to Pogo · 连接 Windows 电脑

**[AwesomeDive for Windows 11 x64](https://github.com/kobaw23214/AwesomeDive)** is the desktop client. It can run its own session without a server. Pair it only when you want a Pogo agent to work on this PC.

[Get the client](https://github.com/kobaw23214/AwesomeDive/releases/latest) · [中文客户端说明](https://github.com/kobaw23214/AwesomeDive/blob/main/README.zh-CN.md) · [Gateway source](../computeruse/) · [Protocol](../docs/design/computer-use-protocol.md)

## Set up the gateway

Use a trusted private network. The Windows app initiates the connection to the Pogo host. The web app and the device gateway have separate addresses.

| Pogo server setting | Purpose |
| --- | --- |
| `POGO_COMPUTER_LISTEN` | Private listen address for the device gateway, for example `192.168.1.20:8443`. Replace the example with an address on your server. |
| `POGO_COMPUTER_DIR` | Absolute, private, persistent directory outside the agent workspace. Keep it out of source control. |
| `POGO_COMPUTER_PUBLIC_URL` | When needed, the HTTPS gateway URL the Windows client can reach. |
| `POGO_COMPUTER_WINDOWS_PACKAGE` | Optional absolute path to the verified Windows ZIP, mounted read-only if running in Docker. You can also download it directly from the client release. |

Start Pogo with these settings. For containers, persist the private directory and publish the gateway port only on the intended network. Keep the gateway off the public internet.

1. In Pogo, open **Computer management → Add computer**. On Windows, finish any local session and open **Server connection**.
2. Enter the gateway URL and certificate fingerprint on the PC. Compare the fingerprint with the one shown by Pogo. Request a pairing code.
3. Complete pairing in Pogo, then verify the account and device name on Windows. Clear private windows and notifications before choosing **Connect and allow control**.
4. Enable the computer tool for the intended agent. In a private conversation, select that PC and try a read-only question about a test window.

Connected sessions can expose all displays and allow desktop input. Keep the PC under supervision. Stop from the Windows tray or press **Ctrl + Alt + F10**. For permanent removal, revoke the pairing on the server and remove the local credential on the PC.

## 中文操作

只在单台电脑上使用时，直接运行 [AwesomeDive](https://github.com/kobaw23214/AwesomeDive/blob/main/README.zh-CN.md) 即可。需要 Pogo Agent 接管这台电脑时，再进行配对。

1. 在 Pogo 服务端设置上表中的网关监听地址和独立持久化目录。设备目录使用工作区外的绝对路径，网关只对可信网络开放。网页入口和设备网关地址分开配置。
2. 在网页打开「电脑管理 → 添加电脑」。在 Windows 端结束本机会话，打开「服务器连接」。填写网关 HTTPS 地址并核对证书指纹，申请配对码。
3. 在 Pogo 中完成配对，再回到 Windows 核实账号和设备名。移开私人窗口和通知后，点击「连接并允许操作」。
4. 为指定 Agent 启用「操作电脑」工具。在私聊中选择电脑，先用测试窗口问一个只读问题。

连接期间，配对账号可以预览全部显示器并请求键鼠操作。按 **Ctrl + Alt + F10** 急停，或在托盘停止并断开。永久解绑时，请先在服务端撤销配对，再清除客户端凭据。
