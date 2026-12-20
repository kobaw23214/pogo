# 便签（Go）

`net/http` 写的便签服务，只有一个第三方模块（`github.com/google/uuid`，用来验证依赖仓库）。

在本机跑：

```bash
go run .
```

打开 `http://127.0.0.1:8080/`。便签存在 `data/notes.json`，换目录用 `POGO_DATA_DIR`。

测试：

```bash
go test ./...
```

构建成一个静态的可执行文件：

```bash
CGO_ENABLED=0 go build -trimpath -o app .
```

环境变量见 `.env.example`，健康检查是 `/health`。
