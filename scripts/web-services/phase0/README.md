# 第 0 期的探测脚本

这是 2026-11-25 为“Web 服务”做第 0 期验证时用的脚本，留作参照；结论在 [docs/design/web-services.md](../../../docs/design/web-services.md) 第 2 节。正式的验收脚本在 `../acceptance/`（另一条线在写）。

它们只用一次性的测试容器、卷和网络，名字都以 `claude-p0-` 开头，跑完自己删；不碰正在运行的 Pogo。

```bash
python3 extract_supervisor.py   # 从源码里原样取出监管脚本，另存一份不装禁网过滤的
python3 build_go.py             # 在没有网、不是 root、只读根目录的容器里构建 goprobe
python3 net_go_test.py          # 新旧两种网络布局下，一个服务连得到什么
```

- `harness.py`：照 `DockerRunner.Start` 的参数起一个“网站容器”（卷用不复制的方式挂、文件用和 runner 一样的归档接口放进去、监管脚本当入口），以及一个站在网关位置上的替身（它会断开服务网段来的连接）。
- `goprobe/`：一个很小的 Go 网站，`/probe` 会报告它能连到哪些地址、能不能取网卡列表、哪些目录可写。
- 需要本机有 Python 运行镜像（默认 `pogo-web-python:rebuilt-20261112-arm64`，可以用环境变量 `P0_PY_IMAGE` 换）和 `golang:1.26-bookworm`。

Java 那两个脚本（构建和运行需求方的真实服务）依赖本机的路径，没有收进来；数字在设计文档里。
