# Pogo 在没有互联网的内网里：断网体检、接内网模型、Agent 装包

2026-11-27，线5（断网体检）写。对应计划 `offline-plan-20261127.md` 的 D1、C1 和 D2 的设计草稿；同日晚第二轮（计划第 10 节）加了 65 号稿“首次使用”的页面部分、D3 的设计（第 6 节）和 D5 的说明（第 7 节）。

## 0. 结论

- **页面**：主要页面和功能逐个点了一遍（34 步），所有发往本机以外的请求都拦下记录。只有一处真的会连外网：输入框工具行“N 个后台任务”的终端图标，按名字向 `api.iconify.design` 和它的两个公共镜像取图。已改成随包带，并把整个图标库换成不联网的版本，加了防回退测试。改后 34 步 0 个外部请求。字体（KaTeX）、图表、流程图、代码编辑器、终端、表格预览本来就随包带。
- **后端和运行镜像**：没有检查更新、没有遥测（OTLP 不配不发）、浏览器关了后台联网。会连外网的都是“配了才用”的功能，断网时多数安静降级；有三处要注意，见第 2.2 节。
- **内网模型（C1）**：Linux 容器里跑 Pogo，假模型放在内部主机名 `llm.corp.internal` 上、用公司自签 CA 的 HTTPS，从页面加接口、测试、加模型、对话，13 项检查全过。自签证书用 `SSL_CERT_DIR` 交给 Pogo，不用改代码。离线包里线2 已把 `init/ca` 接到主服务、依赖代理、Agent 跑的命令和浏览器面板，装机的人只要放证书、重启（4.4）。手册见第 4 节。
- **两条启动规矩**（装机模板要注意，B3 相关）：`providers.json` 一个模型都没有，或者默认模型的密钥环境变量没设，Pogo 都会拒绝启动。
- **D2**：建议依赖代理多开一个只读的 Unix 套接字，由主进程桥进 Agent 的命令边界，和现在的“出网代理”同一个办法。主镜像里没有 npm，要先定带不带。见第 5 节。
- **首次使用（65 号稿，第二轮）**：装机模板的占位接口带 `"placeholder": true`，Pogo 就当“还没连接模型”——模型列表里报“没连上”、发消息直接拒绝（不去等一个不存在的地址）、首页清单第一步是“连接公司的模型”、输入框上方一条琥珀色说明、模型页把它单独标“占位”。登录页写出 `init/admin-credentials.txt`。模型页：密钥的环境变量名挪到密钥旁边，测试连通后就地列出模型，证书问题分三种说，服务器上的变量空着时说清重启以后会怎样（只说空不空）。见 4.2、4.5、4.6。
- **D3**（只出设计）：`web_fetch`、通知 Webhook、MCP 推送允许管理员列出的内网地址。建议一张“内网地址”清单，按用途勾选，名字和解析出的地址都要对上，Pogo 自己的网络和元数据地址永远不放。见第 6 节。
- **D5**：stdio 类型的 MCP 用 `npx -y` / `uvx` 时，每次启动都要去公网下载，断网起不来；主镜像里也没有 `npx`。内网用 http 类型的 MCP，或把程序装好、填完整路径。见第 7 节。

## 1. 怎么查的

| 查什么 | 办法 | 复现 |
|---|---|---|
| 页面 | 试用实例（假模型），Playwright 在浏览器上下文里拦下所有不是 `127.0.0.1`、`localhost`、`::1` 的请求（页面、iframe、worker、service worker、WebSocket 都算），按“没有网络”中止并记录；每步截图、记下 5xx 和有没有横向滚动 | `node pogo/scripts/trial/offline-audit.cjs <端口基数> <工作目录> <输出目录>` |
| 前端包 | 扫构建产物里所有 `http(s)://` 地址，逐个看是请求还是文字 | 见第 2.1 节末 |
| 后端和镜像 | 读 `pogo/` 的 Go 代码里所有发 HTTP 的地方、写死的外部地址、各镜像的 Dockerfile 和启动参数 | — |
| 内网模型 | Docker 网络里模拟内网：Pogo（Linux 构建）+ 假模型（HTTPS，公司 CA），页面走一遍 | `pogo/scripts/trial/intranet-model.sh <端口基数> <工作目录>` |

## 2. 体检结果

### 2.1 页面

改前改后都是同一份走查，34 步（1440×900；改前 33 步，后来补了登录页）。

| 页面或功能 | 走到哪里 | 改前请求的外部地址 | 改后 |
|---|---|---|---|
| Studio：我的 Agent、新建 Agent（含模板）、信息库、模型（添加接口、配置文件）、MCP（添加连接、导入导出、对外提供、调用记录）、技能（详情、调用监控、上传）、记忆与偏好、用量、我的账号、账号与安全、群聊列表、设置四个页签、登录页 | 打开、点开对话框 | 无 | 无 |
| 会话：助理模式、普通会话、富文本（Mermaid、公式、代码高亮）、各种内容块（ECharts 图表、时序图、分页表格）、网页产物卡片 | 让假模型回答 | 无 | 无 |
| 输入框工具行“N 个后台任务” | 假模型放一条后台命令 | `https://api.iconify.design/lucide.json?icons=terminal`，以及 `api.unisvg.com`、`api.simplesvg.com` 的同一路径 | 无 |
| 输入框的添加文件、模型、“什么时候问我”菜单、斜杠命令、命令面板 | 点开 | 无（同一 Agent 有后台命令时也会带出上一条） | 无 |
| 工作区文件预览、代码编辑器（Go 文件） | 打开、进编辑 | 无 | 无 |
| Office：打开 xlsx、docx | 打开 | 无。试用实例没有 Office 服务，页面说“当前部署尚未配置 Office 编辑服务。”，编辑器本身见 2.2 | 无 |
| 浏览器与终端 | 开终端、开浏览器 | 无。试用实例没有浏览器服务 | 无 |
| 快捷方式（三个页签）、新建快捷方式、来源面板（信息库、网页、Office、技能）、制作网页引用 | 点开 | 无：这几处的图标早已换成自带的 `ShortcutEditorIcon` | 无 |
| 后台任务、工作流 | 打开 | 无 | 无 |
| Web 服务面板 | — | 本次试用实例没开 Web 服务，跳过；静态看没有外部地址 | — |

前端包里出现的其他外部地址都是文字，不会被请求：库的报错里的文档链接（chevrotain、langium、mermaid、exceljs、jszip、gsap、prosemirror、core-js）、XML 命名空间（w3.org、openxmlformats、purl）、表单里的占位和预设（依赖代理的镜像源预设 npmmirror、阿里云、goproxy.cn、sum.golang.org；通知的飞书、钉钉、企业微信地址格式；模型示例 `open.bigmodel.cn` 和 `http://10.0.0.1:8080/...`；MCP 示例 `http://127.0.0.1:7778/mcp`）。

随内容而定的：模型回答里写了外部图片地址（`![](https://...)`），浏览器会照地址去取，内网里显示成坏图；链接只在点了以后才打开。这是内容本身的事，不改。

### 2.2 后端和运行镜像

**必须外网**（内网里要换成内网的东西）：

| 什么 | 说明 | 内网怎么办 |
|---|---|---|
| 模型服务 | `providers.json` 里填什么就连什么；`config/file.go` 的示例是公网智谱 | 接公司自己的模型服务，见第 4 节 |
| 依赖代理的上游仓库 | Maven Central、npm、PyPI、Go 模块代理 | 基础库、导入、补齐（线1、3、4）；或者指向公司的 Nexus；自签证书放进 `init/ca/`（离线包里代理也认），或用 `POGO_WEB_DEPS_CA_FILE`，两样都认 |
| 打镜像、打离线包 | Dockerfile 里的 apt、npm ci、go mod download、pip、ClickHouse 源，`build-offline.py` | 只在能上网的机器上做；装机不需要 |

**可选，断网时安静降级**（不配就不出现，或用到时报错，不卡别的）：

| 什么 | 断网时 | 备注 |
|---|---|---|
| `web_search` | 没有 `search.json` 就不提供这个工具 | 内网可以接自建 SearXNG：`{"backend": "searxng", "base_url": "http://<内网>/search"}` |
| `web_fetch` | 调用时报错 | **只取公网地址**（防 SSRF，`tools/web_fetch.go`）：内网页面也取不到，设计如此 |
| 通知 Webhook | 发送失败，设置里显示原因 | 飞书、钉钉、企业微信只认它们的公网地址；通用 Webhook 也**只发公网地址**（`tools.PublicHTTP`）。内网 IM 收不到 |
| MCP | http 类型指向内网地址可以用；stdio 类型用 `npx -y`、`uvx` 的每次启动都去下载，断网起不来 | 主镜像里本来就没有 npx。内网用 http 类型的 MCP，或把程序装好后填完整路径。示例模板里的 npx 是停用的示例 |
| Office 编辑器（OnlyOffice 9.4） | 打开、编辑、保存都走本机 | 编辑器的“插件”页里自带的插件和插件管理器点开才会连公网（`office_http.go` 为了 Pogo 自己的插件开着 `plugins: true`）。**没实测**：本线没起 Office 镜像 |
| 浏览器运行镜像（Chromium 153） | 起始页 `about:blank`；启动参数关了后台联网、组件更新、同步（`browser-runtime/src/wayland.js`） | Chromium 用自己的证书库，不读 `SSL_CERT_DIR`。离线包里浏览器服务启动时把 `init/ca` 导入每个会话的证书库（线2 `ae0cbba7`），内网自签的网站能打开；没放证书时照旧报证书错 |
| OTLP 追踪 | 只在设了 `OTEL_EXPORTER_OTLP_*` 时发 | — |
| 模型的看图探测、模型列表探测 | 只连已配置的模型服务 | — |
| 技能 | 上传的包自带内容；技能运行时 `network: none`；校验 schema 不下载远程引用 | — |
| Service worker | 不缓存、不推送、不连浏览器厂商的推送服务 | 和断网无关：浏览器只在 HTTPS 或 localhost 下给 service worker 和系统通知，内网用 `http://<IP>:19770` 打开时这两样都没有 |
| Agent 命令里的 `pip install`、`npm install`、`git clone` | 失败 | 见第 5 节（D2） |

没有发现：检查更新、遥测、统计上报、启动时拉镜像（Web 服务的 runner 只用本机镜像）、公共 STUN/TURN（浏览器画面的 ICE 服务器默认空，中继走 Pogo 自己的）。

**断网会坏或装机会卡住**：

| 什么 | 现象 | 处理 |
|---|---|---|
| 输入框“后台任务”图标 | 向 api.iconify.design 取图，断网时是空白 | **已修**（第 3 节） |
| `providers.json` 没有模型 | Pogo 拒绝启动：“declares no models” | 装机模板里至少放一个占位模型（第 4.5 节） |
| 默认模型的 `key_env` 变量没设 | Pogo 拒绝启动：“XXX is not set; export it to use …” | 占位接口不写 `key_env`，或安装时把变量设上（第 4.5 节） |
| stdio MCP 用 `npx -y` 拉包 | 那个 MCP 连不上 | 见上表 |

## 3. 这次修了什么

1. `views/agent/ComposerInputBar.vue`：“N 个后台任务”的图标从按名字取的 `lucide:terminal` 换成应用自己的线条图标 `Terminal`（新加在 `components/icons/lineIcons.ts`，24 格、1.75 线宽，和同一行的其他图标一致）。
2. 29 个组件从 `@iconify/vue` 换成 `@iconify/vue/offline`。它们传的本来都是图标数据，不是名字；离线版不带取图的代码，以后谁再按名字用，图标画不出来，但不会去连外网。图标库那一块从约 18 KB 变成约 6 KB，包里不再有 Iconify 的公网地址。
3. `src/offlineAssets.test.ts`：不许从 `@iconify/vue` 引入；用离线版时不许按名字给图标；源码、`public/`、`index.html` 里不许出现公共字体服务、CDN、图标服务的地址；`index.html` 不许从别的机器加载样式和脚本。在旧代码上它会报出那一处。
4. 走查脚本：
   - `scripts/trial/offline-audit.cjs`：本节第 2.1 节的走查，拦下并列出外部请求，每步截图。
   - `scripts/trial/intranet-model.sh`、`intranet-model.cjs`、`intranet-model-server.py`：第 4 节的模拟内网。

验证：

- 全量 vitest 622 个文件、32,699 个用例全过，退出码 0，没有 Errors 行；`vue-tsc --noEmit` 通过。
- 改后走查，1440 宽和 390 宽各 34 步：0 个外部请求、0 步出错、没有一步横向滚动。
  - 390 宽下文件预览、代码编辑器、快捷方式编辑器三步没点到：那个宽度下右侧面板收在抽屉里。1440 宽那遍覆盖了这三步。
  - 手机宽度下输入框是紧凑形态，本来就不显示“N 个后台任务”。
  - 两遍里只有试用实例没开的功能回 503（Web 服务、浏览器服务）。

## 4. 手册：接公司自己的模型服务（C1）

### 4.1 先向公司要三样东西

1. **地址**：OpenAI 兼容的接口地址，通常以 `/v1` 结尾，例如 `https://llm.corp.internal/v1` 或 `http://10.20.30.40:8000/v1`。Pogo 会请求 `<地址>/chat/completions` 和 `<地址>/models`。
2. **模型名**：调用时 `model` 字段要填的名字，例如 `qwen3-72b-instruct`。要和服务那边一字不差。服务提供 `/v1/models` 时，在页面上“测试连接”就能列出来，点一下加进去，不用手打。
3. **密钥**（有的话）和**证书**：服务用公司自己签的 HTTPS 证书时，要那张 CA 证书（`.pem` 或 `.crt`，只要公钥证书，不要私钥）。

### 4.2 在页面上配

管理员进 Studio → **模型**（离线包刚装好时，首页清单第一步和输入框上方的说明条都有“去连接模型”）：

1. **添加接口**（离线包装好时，展开占位的 `intranet` 也有“添加公司的接口”）：
   - 名称：给自己看的名字，例如“公司模型”。
   - 接口地址：上面的地址。
   - 密钥：粘贴进去。
   - 旁边的**重启以后从哪里读密钥**：环境变量名，例如 `CORP_LLM_KEY`。
2. 点**测试连接**。
   - 显示“连接正常，找到 N 个模型”：下面就地列出找到的模型，一行一个**添加**。向量、重排模型写着“对话用不了”。
   - 显示“连不上：公司自己签的证书，这台服务器还不认”：下面展开三步，见 4.4。其余的结果和下一步见 4.6。
3. 在模型列表里把它**设为默认**，按页头的**保存**（轻提示“已保存，即时生效”）。占位的接口和它的 `intranet-model` 可以删掉。

要知道的：

- 页面上粘贴的密钥只在这次运行的内存里有效，不写进 `providers.json`。**重启以后从“重启以后从哪里读密钥”那个变量读**，所以要把同名变量写进 `deploy.env`（见 4.3），否则重启后这个模型不能用。服务器启动时那个变量是空的，页面会在接口下面用琥珀色一条说出来（只说空不空，不回显值；服务端 `GET /api/config/key-env?name=…`，只给管理员）。
- 保存会写 `providers.json`（容器里是 `/home/pogo/.pogo/providers.json`，来自安装目录的 `init/providers.json`），即时生效，不用重启。
- 服务要求别的请求头（例如 `X-Api-Key`）或请求体里多带参数时，在**高级**里填。请求头的值会存在 `providers.json` 里（页面上打码显示）。

### 4.3 在文件里配

`init/providers.json`（装机时放好，或者装好后在页面上点“配置文件”直接改）：

```json
{
  "default": "qwen3-72b-instruct",
  "providers": {
    "corp": {
      "base_url": "https://llm.corp.internal/v1",
      "key_env": "CORP_LLM_KEY"
    }
  },
  "models": [
    { "id": "qwen3-72b-instruct", "provider": "corp", "context_window": 131072, "max_tokens": 8192 }
  ]
}
```

`deploy.env` 里加一行（值由安装的人填，不进提交）：

```sh
CORP_LLM_KEY=<公司给的密钥>
```

字段说明：

- `base_url`：
  - `https://` 都可以。
  - `http://` 只在地址是本机（`127.0.0.1`、`localhost`）或私有网段的 **IP**（`10.x`、`172.16–31.x`、`192.168.x`）时直接放行。
  - 用 **主机名** 加 `http://`（例如 `http://llm.corp.local/v1`）会被拒绝：检查时不查 DNS，判断不了是不是内网。要么改用 https，要么在这个接口上加 `"allow_insecure_http": true`。
- `base_url_env`（可选）：例如 `"base_url_env": "CORP_LLM_URL"`，那么 `deploy.env` 里的 `CORP_LLM_URL` 有值时用它代替 `base_url`。适合装机脚本只改 `deploy.env`。
- `key_env`：放密钥的**环境变量名**，不是密钥本身。服务不要密钥就不写。
- `context_window`、`max_tokens`：按服务的实际上限填。不知道时先写 131072 和 8192。
- 网关慢的时候：`timeout_seconds`、`response_header_timeout_seconds`、`stream_idle_timeout_seconds`。

### 4.4 公司自签的证书

**离线包里已经接好**（线2：`eef7f972`、`3fb480e8`、`ae0cbba7`）。装机的人只要把公司的 CA 证书（PEM，只要公钥证书，不要私钥）放进安装目录的 `init/ca/`，例如 `init/ca/company-ca.pem`，再 `bash deploy.sh restart`。包里的 compose 把 `init/ca` 只读挂到容器里的 `/etc/pogo-ca`，四处都认它：

- **主服务**连模型、连内网的 http 类型 MCP：Pogo 是 Go 程序，在 Linux 里按 `SSL_CERT_DIR=/etc/ssl/certs:/etc/pogo-ca` 找信任的 CA（前一半是镜像自带的公共证书，后一半是公司的）。
- **Agent 跑的命令**：主服务启动时把系统证书和公司的拼成一份，写在 tmpfs `/run/pogo-ca`，给命令设 `SSL_CERT_FILE`、`REQUESTS_CA_BUNDLE`、`PIP_CERT`、`GIT_SSL_CAINFO`、`NODE_EXTRA_CA_CERTS`（curl、Python、requests、pip、git、Node），两种沙箱都带进去（`tools/company_ca.go`）。
- **浏览器面板**：浏览器服务启动时把它导入 Chromium 的证书库，每个会话一份（`browser-runtime/src/company-ca.js`）。
- **依赖代理**连内部仓库：包里的 `managed-web/compose.deps.yml` 给代理只读挂 `init/ca`、设 `SSL_CERT_DIR`；`POGO_WEB_DEPS_CA_FILE` 照旧能用，两样都认。

`deploy.sh` 重启前会先查一遍 `init/ca/`：不是 PEM 证书的、带私钥的、容器里读不到的都会指出来。拿到的是 DER 格式（二进制）的先转：`openssl x509 -inform der -in company-ca.cer -out init/ca/company-ca.pem`。`init/ca/` 里没有证书时什么都不变。

开发检出和线上用的 `w_deploy/compose.yml` 不挂这个目录，只有包里的挂。不用离线包、自己部署时，至少给 `pogo` 服务加挂载和变量（这只管主服务；命令、浏览器、依赖代理要照包里的 compose 另加：主服务的 tmpfs `/run/pogo-ca`、浏览器和代理的挂载）：

```yaml
    volumes:
      - ./init/ca:/etc/pogo-ca:ro
    environment:
      - SSL_CERT_DIR=/etc/ssl/certs:/etc/pogo-ca
```

不要用“跳过证书校验”的办法：Pogo 没有这个开关，也不建议加。模型页上测试连接遇到公司自签的证书时，展开的三步说的就是这些（65 号稿）。

### 4.5 装机模板的两条规矩（给 B3）

Pogo 启动时：

1. `providers.json` 里 `models` 至少要有一项，否则拒绝启动（`config/file.go`：declares no models）。
2. 默认模型所属接口如果写了 `key_env`，那个环境变量必须有值，否则拒绝启动（`web/manager.go` 启动时解析默认模型）。

所以“包里不带密钥、装好后在页面上填”的模板要这样写：一个占位接口，**不写 `key_env`**，在接口一级（和 `base_url` 并列，不在 `models` 里）**加 `"placeholder": true`**（和线2 约定的字段名，画布第 40 版第 9 条），挂一个占位模型并设为默认。地址写一个永远解析不到的 `.invalid` 名字：占位的接口从来不连，这样也碰不到内网里真有的机器。线2 的离线包就是这一份（`config/file_test.go` 的 `TestOfflinePackageTemplateLoadsAsAPlaceholder` 原样钉着它）：

```json
{
  "providers": { "intranet": { "base_url": "https://model.invalid/v1", "placeholder": true } },
  "models": [ { "id": "intranet-model", "provider": "intranet", "context_window": 131072, "max_tokens": 8192 } ],
  "default": "intranet-model"
}
```

Pogo 看到 `"placeholder": true`（`config/file.go`）：

- 照样能起来：默认模型能解析，不要密钥。
- `/api/models` 里这个接口的模型 `configured: false`、`placeholder: true`；子 Agent、写后续建议也不会挑它。
- 在它上面发消息直接拒绝（HTTP 409，“no model is connected yet…”），不去连那个地址。
- 页面：首页清单、输入框上方的说明条、模型页的“占位”标记，都按“还没连接模型”说（65 号稿）。
- 页面保存时原样写回 `placeholder`，删掉占位接口才没有。
- 占位期间打开过的“我的助理”，记下的模型是占位的那个。它的模型本来就是“服务器的模型”，所以模型页保存以后（以及再打开它时），它记的模型不在了或还是占位的、而服务器已经有真模型，就换到服务器现在的模型上（启动时的模型；那个也是占位或不在了，就用默认模型）。别人自己建的 Agent 不动：它们的模型是主人选的。

装好后管理员按 4.2 加真的接口和模型、设为默认、保存。占位的可以删。安装时就问模型地址和密钥的话，直接按 4.3 写好即可，不要占位。

### 4.6 常见情况

测试连接写的、下面接着写的（65 号稿的表；证书三种由服务端按错误的类型分，不靠英文原文）：

| 页面上看到 | 下面接着写的 | 原因和怎么办 |
|---|---|---|
| 连不上：公司自己签的证书，这台服务器还不认 | 展开“公司自己签的证书，怎么让 Pogo 认”：要 CA、放进 `init/ca/`、`bash deploy.sh restart` | 4.4 |
| 连不上：证书已经过期 | 请管公司模型服务的人换证书 | — |
| 连不上：证书上的名字和这个地址对不上 | 地址里的主机名要和证书上的一样，比如用 `llm.corp.internal`，不要用 IP | 证书按名字签发，用 IP 访问对不上 |
| 连不上：找不到这个地址 | Pogo 所在的服务器查不到这个名字。用 IP，或者请装机的人让它能查公司的 DNS | compose 的 `dns:` 或 `extra_hosts:` |
| 连不上：这个地址上没有服务在运行 / 等了很久没有回应 | 看看端口、防火墙，或者服务有没有起来。可以在服务器上试 `curl <地址>/models` | — |
| 密钥不对，或者没有权限（HTTP 401/403） | 检查密钥；重启过的话，看 `deploy.env` 里那个变量有没有值 | — |
| 不加密的 http 只能连内网 IP 或本机 | 改用 https，或者在“高级”里勾上“允许不加密的 http 地址” | 测之前就说，不把密钥发出去；保存时服务端的英文报错也换成这句 |
| 连接正常，找到 N 个模型 | 就地列出模型，点“添加” | — |
| 重启后起不来：… is not set | （不在页面上） | 默认模型的 `key_env` 没值：补上变量，或换默认模型 |

### 4.7 怎么验证（模拟内网）

```sh
pogo/scripts/trial/intranet-model.sh 5846 /private/tmp/l5c1
```

- Pogo（Linux 构建）跑在容器 `claude-l5-pogo` 里；假模型在容器 `claude-l5-model` 里，网络别名 `llm.corp.internal`，用一张一次性的“公司 CA”签的证书提供 HTTPS。
- 走两遍：
  - 先不给 CA，测试连接报“对方的证书有问题”；
  - 再挂上 CA、设 `SSL_CERT_DIR`、把密钥放进环境变量重启，然后测试连接、加模型、设默认、保存、建 Agent、对话。
- 13 项检查都过（2026-11-27）；第二轮按新的模型页改了脚本，15 项都过。
- 截图在 `<工作目录>/shots/`。跑完删掉容器和网络（`--keep` 留着）。
- 第三个参数写 `shots`，走 65 号稿：装机模板带 `"placeholder": true`，先不给 CA（登录页、首页清单、说明条、占位接口、证书不认），再挂 CA、不给密钥变量、加一个普通账号 `member` 重启（普通账号看到的、重新粘贴密钥、就地列出的模型、琥珀色的那条、删掉占位、配好以后），每处桌面和手机宽度各一张：`firstrun-shots.cjs`。

## 5. D2 设计草稿：Agent 命令里的装包走依赖代理

只是设计，没改代码。

### 5.1 现在

- Web 服务的构建已经用依赖代理：runner 把代理放进每次构建的网络，给构建步骤设 `PIP_INDEX_URL`、`npm_config_registry`、`GOPROXY`、Maven 的 settings（`webservice/build_dependencies.go`）。代理在构建端口上“对谁都一样、什么都不能改”，没有的东西立刻拒绝。
- 代理只在构建的网络和它自己出网的网络上（`compose.deps.yml`：“It must be on no other”）。主进程只通过管理套接字管它，自己连不到它的包接口（8090）。
- Agent 的命令在 bwrap 边界里跑：
  - `POGO_SANDBOX_NET=1`（现在的默认）：命令直接用 Pogo 容器的网络。
  - `POGO_EGRESS_PROXY=1`：边界没有自己的网络（`--unshare-net`），只能经一个 Unix 套接字找主进程里的出网代理。出网代理只放白名单上的主机，而且**只连公网地址，白名单也不能放行私有地址**（`tools/egress_proxy.go`）。
- 主镜像里：
  - Python 在 `/opt/venv`，根文件系统只读，`pip install` 要装进工作区的 venv 或用 `--target`；
  - **只有 node，没有 npm**（Dockerfile 只拷了 node）；
  - 没有 Go、JDK。

所以内网里 Agent 的 `pip install` 无处可去；`npm install` 连命令都没有。

### 5.2 网络怎么通（推荐）

**依赖代理多开一个只给 Agent 用的只读 Unix 套接字，主进程把它桥进命令边界。**

```
Agent 命令（边界内）
  pip / npm 读环境变量 → http://127.0.0.1:3129/pypi/simple/ …
        │ 边界内的小桥（同 egress_bridge 的做法）
        ▼ /run/pogo/deps.sock（绑进边界的 Unix 套接字）
Pogo 主进程（边界外）：只转 GET/HEAD，只转包的路径
        ▼ /run/pogo-web-deps-agent/packages.sock（共享卷，和管理套接字分开）
pogo-web-deps：只读的包接口，和构建端口同一套路由
```

- 不新增任何 Docker 网络成员关系：代理还是只在构建网络和出网网络上，Pogo 容器不加入它们。
- 不走出网代理：出网代理“只连公网”的规矩不动。
- 两种沙箱网络都能用：
  - 边界有自己的网络时（`--unshare-net`），每个边界一个小桥，监听边界里的 `127.0.0.1:3129`；
  - 和容器共用网络时（`POGO_SANDBOX_NET=1`），由主进程在容器回环上开一个监听。不能每个边界各开一个，因为端口会撞。
- 边界里给的环境变量，和构建用的一样：
  - Python：`PIP_INDEX_URL=http://127.0.0.1:3129/pypi/simple/`、`PIP_TRUSTED_HOST=127.0.0.1`；
  - npm：`npm_config_registry=http://127.0.0.1:3129/npm/` 和 `replace_registry_host`；
  - Go：`GOPROXY=http://127.0.0.1:3129/go`、`GOSUMDB=off`；
  - Maven：一份 settings 文件。
  - `NO_PROXY` 里留着 `127.0.0.1`。

另一个更省事、但弱的办法：Pogo 容器和代理同在一张新网络上，命令直接连 `http://pogo-deps:8090`。问题有三个：只在命令共用容器网络时管用（关了网络的边界用不了）；代理多了一张网；Pogo 的 7777 端口对代理所在的网络也露出来。不推荐。

### 5.3 和现在的隔离有什么冲突

| 冲突 | 说明 | 处理 |
|---|---|---|
| “关了网络的边界”多了一条路 | 管理员关掉命令联网，本意是命令不能往外送东西。包接口只读、只给包，送不出东西，但确实是一条新路 | 单独一个开关“Agent 命令可以从依赖代理装包”，默认关，和“命令能不能联网”分开；设置页写明 |
| 出网代理“只连公网” | 代理在私有地址上，白名单放不进去，这是故意的 | 不走它，另开 5.2 的通道 |
| 代理“只在构建网络上” | 设计上不让别处连它 | 套接字方案不改网络 |
| 主进程的权限面 | 主进程多转发一种请求 | 只转 `GET`/`HEAD`、只转 `/maven/`、`/npm/`、`/pypi/`、`/go/` 前缀、不跟随跳转、限大小和并发、不转 `CONNECT` |

### 5.4 要改哪些部件

1. `cmd/pogo-web-deps`：
   - 加一个监听，例如 `-agent-listen unix:/run/pogo-web-deps-agent/packages.sock`，路由和构建端口一样，只读；
   - 单独的并发和速率上限；
   - 没有的东西照样立刻拒绝，并记进“缺的清单”，标明来自 Agent。
2. `w_deploy/managed-web/compose.deps.yml`：
   - 新卷 `web-deps-agent`，代理和 `pogo` 都挂；
   - **不要**放进现在的管理卷：那里有管理令牌，边界永远不能看到。
3. `tools/`（沙箱）：
   - 开关打开、套接字存在时，把套接字绑进边界（只读路径 `/run/pogo/deps.sock`），起小桥；
   - 设 5.2 的环境变量；
   - 共用网络时改由主进程在容器回环上开一个监听。
   - 可以和 `egress_bridge.go` 共用桥的程序。
4. `web/`：设置里加开关（管理员），读写和现在的沙箱设置一样；设置页和“依赖缓存”卡片上写明 Agent 也在用。语言包八种。
5. 主镜像（要用户定）：
   - 要不要带 npm（从 node 镜像拷 npm 目录，十几 MB）；
   - `pip install` 要提示装进工作区的 venv（Agent 的提示词或技能里写一句）。
6. 依赖代理的“缺的清单”和“补齐”：把 Agent 装包缺的也列进去，管理员在能上网的那台补齐。
7. 测试：
   - 沙箱的参数和环境变量单元测试；
   - 代理新监听只读、前缀、拒绝 `CONNECT` 的测试；
   - 在 Linux 上真起 bwrap，`pip install` 一个基础库里有的包、一个没有的包（立刻失败，进缺的清单）；
   - 关着开关时边界里没有套接字。

估计 2 到 3 天，不含 npm 进镜像的决定和发布。

### 5.5 风险

| 风险 | 说明 | 减轻 |
|---|---|---|
| 权限变大 | 代理里配了带账号的公司私有仓库时，所有能用 Agent 的人都能装到那些私有包；现在只有建 Web 服务的人能 | 默认关；仓库上加“Agent 也可以用”的勾，只给勾了的；设置页写明 |
| 缓存被挤 | 有网时 Agent 装的包也进共享缓存，可能把构建要的挤掉（基础库不会被挤） | Agent 来的请求另算额度，或离线安装里只给已有的、不去上游 |
| 抢资源 | Agent 大量装包和构建抢代理 | 新监听单独限并发和速率 |
| 新的攻击面 | 主进程和边界里多一个转发 | 转发尽量小：只读、限前缀、限大小、不跟随跳转、有超时；套接字权限 0600，挂进边界只读 |
| 体验 | 断网时缺包，`pip` 报“找不到”，Agent 可能反复试 | 代理拒绝时回一句能看懂的原因（“内网依赖库里没有 X，请管理员补齐”），进缺的清单 |
| 供应链 | Agent 装的包和构建同源，校验也一样（npm 的 integrity、Go 的 go.sum） | 不比构建更差；离线时只有管理员导入的 |

### 5.6 要用户定的

1. 做不做 D2，默认开还是关（建议默认关、管理员打开）。
2. 主镜像带不带 npm（不带的话 D2 只管 Python）。
3. 私有仓库要不要“Agent 也可以用”的单独勾。

## 6. D3 设计：`web_fetch`、通知 Webhook 允许管理员设的内网地址

只出设计，没改代码（计划第 10 节）。

### 6.1 现在

Pogo 主进程替人往“别人给的地址”发请求的地方有四处，都只连公网地址：

| 什么 | 现在怎么拦 | 代码 |
|---|---|---|
| `web_fetch`（Agent 读网页） | 名字解析一次，所有地址都要是公网的；直连时把查过的地址交给拨号，不再解析名字（防 DNS 重绑定）；跟随跳转时每一跳重查 | `tools/web_fetch.go`、`tools/public_http.go`（`PublicHTTP`、`webFetchPublic`） |
| 通知 Webhook | 同一个 `PublicHTTP`（`PinProxy`）；飞书、钉钉、企业微信只认各自的公网域名，通用 Webhook 只有管理员能填 | `web/notify_webhook.go`（`checkWebhookURL`） |
| MCP 推送（调用方给的回调地址） | 只收 https，存的时候解析一次、地址要是公网的；**投递时重新解析，不钉住** | `web/mcp.go`（`checkWebhookURL`、`deliverWebhook`） |
| Agent 命令的出网代理 | 白名单加“只连公网” | `tools/egress_proxy.go` |

“公网”的判断（`webFetchPublic`）不放：回环、私有网段、链路本地（含 `169.254.169.254` 这类云元数据地址）、组播、未指定、CGNAT、保留段，以及几种内嵌 IPv4 的 IPv6 形式。

在没有互联网的内网里，这四处的“公网”一个也连不到：Agent 读不了公司 wiki，通知发不到内网 IM，内网的调用方收不到 MCP 推送。

### 6.2 要什么

管理员列出可以去的内网地址，并且说清每一条给谁用。没列的照旧只连公网（在内网里就是哪儿也去不了）。不做“允许所有内网地址”的总开关。

### 6.3 设计

**一张“内网地址”清单**，存在服务器上（例如 `~/.pogo/intranet.json`，和 `providers.json` 同一个可信度：只有管理员能改，不从工作目录读）。每一条：

| 字段 | 说明 |
|---|---|
| 地址 | 主机名（`wiki.corp.internal`）、带一层通配的后缀（`*.corp.internal`），或 IP / 网段（`10.20.0.0/16`） |
| 端口 | 默认 443 和 80；可以写具体的 |
| 解析到 | 主机名那一条可以再限定解析出的地址必须落在哪些网段里（建议填） |
| 用途 | 三个勾：Agent 读网页（`web_fetch`）、通知、MCP 推送。默认都不勾 |
| 允许 http | 默认不允许，只 https；内网常见 http，单独勾，和模型接口的“允许不加密的 http 地址”一个意思 |
| 备注 | 给人看 |

**匹配规则**（所有用途一样）：

1. 先照旧解析一次名字，得到地址。
2. 地址全是公网的：照旧放行（清单不影响公网）。
3. 有不是公网的地址：要找到一条用途勾上的条目，**名字对得上**（或条目本身是 IP / 网段）、**每一个解析出的地址都在允许的网段里**、端口对得上、协议允许，才放行；否则照旧拒绝，报错里说“不在内网地址清单里”。
4. **永远不放**，清单里写了也不放：回环；链路本地（`169.254.0.0/16`、`fe80::/10`，元数据地址在这里）；组播、未指定；Pogo 容器自己的地址，和它直接连着的那几张 Docker 网络的网段（依赖代理的管理口、浏览器运行时、Office、网关都在这些网络上）。后一条在启动时读自己的网卡算出来。
5. 拨号仍然只用查过的地址（`PublicHTTP` 现在的做法），跳转的每一跳重新走 1–4。

**改动**：

1. `tools/public_http.go`：`AllowAddr` 现在只给测试用，换成生产也用的 `Allow(host string, ip net.IP, port int, scheme string) bool`，默认等于“是公网”；永远不放的那几类在它前面判断，清单改不了。
2. `tools/web_fetch.go`：用清单里勾了“读网页”的条目构造 `Allow`；工具说明里的“只取公网地址”跟着改成“公网地址和管理员列出的内网地址”。
3. `web/notify_webhook.go`：通用 Webhook 可以填清单里勾了“通知”的地址；飞书、钉钉、企业微信的预设仍然只认它们的公网域名。私有化部署的 IM 用通用 Webhook 填。
4. `web/mcp.go`：推送地址按清单检查，并且**投递时也走 `PublicHTTP` 钉住地址**，顺手补上现在“存时检查、投递时重新解析”的空当。内网调用方常用 http，按条目的“允许 http”。
5. 设置页（管理员）：“设置 › 内网地址”，一行一条，加“试一下”：解析给谁看、落在哪个网段、会不会放行，不真的发请求。八种语言。
6. 记录：每次因为清单放行的请求记一行（谁、哪个用途、哪个地址），在审计或用量里能查到。
7. 出网代理（Agent 命令）**不在这里**：命令要连内网，是另一个口子，走 D2 的依赖代理或单独定。

**测试**：匹配规则的单元测试（名字对上但解析到别的网段、通配只一层、端口、http）；永远不放的几类写进清单也不放；DNS 重绑定（第二次解析换地址）够不着；`web_fetch` 跳转到清单外的私有地址被拒；推送投递时钉住地址；设置页只有管理员能读写。

估计 2 到 3 天，不含设置页的设计稿。

### 6.4 风险

- 放开的正是 SSRF 防线防的东西：Agent 读到的网页里可能有指令，让它去读清单里的内网页面，再把内容带到别处。缓解：清单要窄（具体主机、具体网段），`web_fetch` 只发 GET，不带 Pogo 的任何凭据；放行的请求都有记录。
- 内网 DNS 被人改了：要求主机名条目填“解析到”的网段，才挡得住。
- 通配写得太宽（`*.corp.internal` 加 `10.0.0.0/8`）几乎等于全开：设置页在保存时提示条目覆盖了多大范围。

### 6.5 要用户定的

1. 做不做 D3。
2. 每条是否允许 http（建议单独勾，默认不允许）。
3. 飞书、钉钉、企业微信的私有化部署是走通用 Webhook（建议），还是给预设加“自定义域名”。

## 7. D5 说明：MCP 用 `npx` 时断网起不来

**现象**：stdio 类型的 MCP，命令写成 `npx -y @某某/mcp-server` 或 `uvx mcp-server-某某` 的，在没有互联网的内网里起不来，连接一直失败。

**原因**：

- `npx -y` 每次启动都会去 npm 公共仓库查这个包（没有缓存时还要下载），`uvx` 同样会去 PyPI。断网时它们卡在联网上，等到超时报错，MCP 进程没起来。
- Pogo 的主镜像里本来就**没有 `npx`**，只有 `node`（D2 第 5.4 节第 5 条要定带不带 npm）。所以照着公共文档写的 `npx` 命令，在离线包里一开始就不成立。
- 依赖代理（`pogo-web-deps`）帮不上：stdio MCP 由 Pogo 主进程在主容器里启动，主容器不在依赖代理所在的构建网络上。

**内网里怎么办**：

1. **用 http 类型的 MCP**（推荐）：MCP 服务在内网另一台机器上以 Streamable HTTP 方式跑着，Pogo 填它的地址。内网地址可以直接用；公司自签的证书照 4.4 放进 `init/ca/`（主服务发出的所有 HTTPS 都认它）。
2. **把程序先装好，填完整路径**：在能上网的机器上把 MCP 程序连同依赖装进一个目录，拷进安装目录挂进容器，命令写完整路径，不经过 `npx`：
   - Node 写的：`npm install --prefix ./mcp/github @某某/mcp-server`，命令填 `node`，参数填 `/work/mcp/github/node_modules/@某某/mcp-server/dist/index.js`（以包里实际的入口为准）。
   - Python 写的：在同样的 Linux 和 Python 版本下建好 venv 装进去，命令填 venv 里的可执行文件；或者带上 `pip download` 下来的包，在内网 `pip install --no-index --find-links` 装。
   - 只用纯 Go、Rust 编出来的单个可执行文件最省事。
3. 不要在内网里写 `npx`、`uvx`、`pipx run`、`bunx` 这类“现用现下”的启动方式。

**页面上**（11-27 晚第三轮做了，`McpConnectionDialog.vue`、`McpClientPage.vue`、`mcpPresentation.ts`，八种语言）：

- 命令一栏的示例从 `npx` 换成 `node`，参数的示例是装好的脚本的完整路径；说明写“装好的程序的完整路径，或者 node、python 这类命令加脚本路径”。
- 命令填的是现用现下的启动器（`npx`、`uvx`、`bunx`、`pnpx`，以及 `pipx run`、`pnpm dlx`、`yarn dlx`、`npm exec`、`bun x`）时，一栏下面就有琥珀色一条：“npx 每次启动都要联网下载，连不上外网就起不来。内网里请改用“远程地址”连接，或者填装好的程序的完整路径。”（“远程地址”就是 http 类型在页面上的叫法。）
- 这样的连接没连上时，状态直接写“没连上：npx 每次启动都要联网下载”，下面一行写内网里怎么办；进程自己的报错（比如主镜像里根本没有 `npx`）留在悬停的详情里。服务器上那台机器能上网、只是别的原因没连上时，这句话也成立：它确实每次都要联网，原因看详情。

## 8. 没做的和建议的后续

- **Office 编辑器没实测**：本线没起 OnlyOffice 镜像。建议线2 做 B1 隔离安装时，把装好的那套放在不能出网的网络里，打开一次 Office 编辑器和它的“插件”页。如果要关掉自带插件和插件管理器，要在 Office 镜像里删掉不用的插件或改 `customization`，得配真实的 Office 走查，单独做。
- **部署模板**（线2，画布第 40 版第 9 条已定，**已做**）：
  - 包里的 compose 把 `init/ca` 挂进主服务、浏览器和依赖代理，Agent 跑的命令也认（见 4.4），安装的人只要放文件；
  - 不带密钥的 `providers.json` 模板照 4.5 写，带 `"placeholder": true`。
- **65 号稿的收尾**（11-27 晚第三轮）：
  - “接了真的模型但连不上”时，这一轮末尾的出错卡片加了“去看模型设置”，只有管理员有（`RunNotice.vue`）。哪些算：连不上、一直没有响应、服务答 401、403、404（密钥、权限、地址或模型名不对）；服务太忙、出错（5xx）、额度用完、对话自己的问题都不算。
  - MCP 的 `npx` 示例和起不来时的提示：做了，见第 7 节末。
  - “等了很久没有回应”的后半句：**已定：不加**等待时间的控件（统筹 11-27 晚定）。测试连接照旧固定等 25 秒，后半句照旧和“没有服务在运行”写成一样；网关本来就慢的，在配置文件里给接口写 `response_header_timeout_seconds`。
- **内网白名单**（安全取舍，要用户定）：设计见第 6 节（D3）。
- **浏览器面板访问内网自签网站**：线2 已做（`ae0cbba7`），浏览器服务启动时把 `init/ca` 导入每个会话的 Chromium 证书库，见 4.4。
- 顺带看到（和断网无关）：Web 服务没开时，会话页还会请求 `/api/web-units` 和 `/api/sessions/<id>/web-services`，服务端回 503，浏览器控制台里每次进会话都有三条报错。

## 9. 复现

```sh
# 页面体检
pogo/scripts/trial/up.sh 5840 /private/tmp/l5trial
node pogo/scripts/trial/offline-audit.cjs 5840 /private/tmp/l5trial /private/tmp/l5trial/audit
node pogo/scripts/trial/offline-audit.cjs 5840 /private/tmp/l5trial /private/tmp/l5trial/audit-390 --viewport 390x844
pogo/scripts/trial/down.sh 5840

# 内网模型
pogo/scripts/trial/intranet-model.sh 5846 /private/tmp/l5c1

# 首次使用（65 号稿）走查和截图
pogo/scripts/trial/intranet-model.sh 5846 /private/tmp/l5shots shots

# 之后会遇到的两处：公司模型连不上时的出错卡片、用 npx 的 MCP
pogo/scripts/trial/intranet-model.sh 5846 /private/tmp/l5hints hints

# 前端
cd pogo/web/ui && npx vitest run src/offlineAssets.test.ts
```
