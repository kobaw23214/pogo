# Web 服务的样例和夹具

验收脚本（[scripts/web-services/acceptance](../../scripts/web-services/acceptance/README.md)）用的样例项目和探测程序。这里的东西不会被打进 Pogo，也不参与 `go build ./...`（`testdata` 目录 Go 会跳过）。

## 样例 `samples/`

五个小而完整的项目，各带清单 `pogo-web.json`、`README.md`、`.env.example`、健康检查和测试：

| 目录 | 是什么 | 依赖锁在哪 |
| --- | --- | --- |
| `go` | `net/http`，一个第三方模块 | `go.sum` |
| `java` | Spring Boot 3.4.3、Java 17、Maven | 版本写在 `pom.xml`（Maven 没有锁文件） |
| `python` | FastAPI 加 uvicorn | `requirements.txt`，带校验值 |
| `node` | Express 加 TypeScript | `package-lock.json` |
| `mixed` | Vite 前端构建进 Java 后端的静态目录，两段构建 | `frontend/package-lock.json` |

五个都按同一套约定回答，所以一个函数就能检查任何一个：

| 路径 | 内容 |
| --- | --- |
| `GET /health` | `200`，`{"status":"ok"}` |
| `GET /api/info` | 名字、语言、`version`、`APP_MODE` 的值；密钥 `API_TOKEN` 只报有没有和它的 SHA-256 |
| `GET /api/self` | 经 `127.0.0.1` 调自己的另一个接口，成功是 `200`，连不到是 `502` |
| `GET /api/notes`、`POST /api/notes` | 便签，存在 `POGO_DATA_DIR` 里，用来看数据在不在 |
| `GET /` | 页面，地址都是相对的 |

“改成第二版”“改到编译不过”“一启动就退出”“测试不过”这几种变体不另存文件，由 `acceptlib/samples.py` 现改。

装出来和编译出来的东西（`node_modules`、`target`、`deps`、`dist` 等）不进仓库，各样例自己的 `.gitignore` 写着。

## 夹具 `fixtures/`

| 目录 | 是什么 | 哪几条用 |
| --- | --- | --- |
| `probe` | Go 写的探测程序：报告连得到哪些地址、找得到哪些像凭据的东西，或者把某一项资源用光；也可以当网站跑 | A6、A7、A8、A9 |
| `probe-python` | 同样的连通探测，只用标准库，给老式的 `python-web` 用 | A9 |
| `legacy-python`、`legacy-node` | 老式的 Python、Node 网站：标准库，没有构建 | A11、A12 |
| `logsecret` | 把一个环境变量的值写进日志的小程序 | A13 |
| `mcp-server` | 一个 MCP 服务，带会话、慢工具和可以续传的事件 | C1 到 C5 |

有问题的 zip（B2）和凭据的诱饵都是脚本现生成的，仓库里不放。
