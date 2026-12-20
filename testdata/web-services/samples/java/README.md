# 便签（Java）

Spring Boot 3.4、Java 17、Maven 的便签服务。`/api/self` 会经 `127.0.0.1` 调自己的 `/api/info`，用来验证服务连得到自己。

在本机跑（要有 JDK 17 以上和 Maven）：

```bash
mvn spring-boot:run
```

打开 `http://127.0.0.1:8080/`。便签存在 `data/notes.json`，换目录用 `POGO_DATA_DIR`；端口用 `SERVER_PORT`。

测试：

```bash
mvn -B test
```

打成一个可执行的 jar：

```bash
mvn -B -DskipTests package
```

环境变量见 `.env.example`，健康检查是 `/health`。
