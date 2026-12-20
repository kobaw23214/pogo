# 便签（JS）

Express 加 TypeScript 的便签服务，依赖锁在 `package-lock.json`。

在本机跑（Node.js 24 以上）：

```bash
npm ci
```

```bash
npm run build
```

```bash
npm start
```

打开 `http://127.0.0.1:8080/`。便签存在 `data/notes.json`，换目录用 `POGO_DATA_DIR`。

测试：

```bash
npm test
```

环境变量见 `.env.example`，健康检查是 `/health`。
