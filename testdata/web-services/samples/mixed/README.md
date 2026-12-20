# 便签（Vite + Java）

前端是 Vite，构建进 Java 后端的静态目录（`src/main/resources/static`），所以构建分两段：先 Node，再 Maven。

在本机跑（要有 Node.js 24、JDK 17 以上和 Maven）：

```bash
cd frontend && npm ci && npm run build
```

```bash
mvn spring-boot:run
```

打开 `http://127.0.0.1:8080/`。便签存在 `data/notes.json`，换目录用 `POGO_DATA_DIR`；端口用 `SERVER_PORT`。

测试：

```bash
cd frontend && npm test
```

```bash
mvn -B test
```

环境变量见 `.env.example`，健康检查是 `/health`。
