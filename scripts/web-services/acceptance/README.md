# Web 服务的验收脚本

[需求文档](../../../docs/design/web-services-requirements.md)第 11 节的验收表，一条一个脚本：一期 A1–A15，二期 B1–B11，三期 C1–C6。D1–D8 不在验收表里：页面要用的接口，和需求里没有编号的 R6.6（通知）、R6.10（数据备份）、R7.6（重新构建的时间）。样例和夹具在 [testdata/web-services](../../../testdata/web-services/README.md)。

所有东西都在一套单独的环境里跑：容器、卷、网络、镜像的名字都以 `claude-accept-` 开头，端口是 29770 到 29791，网站的网段是 10.214–10.216。脚本在动 Docker 之前都先核对名字，不是自己的一律拒绝，不会碰正在运行的 Pogo（19770、19771 也写死了不用）。几条线要同时跑，见“两条线同时跑”。

## 怎么跑

先把环境起起来，跑全部，再清干净：

```bash
./up.sh --stack all
```

```bash
./run.sh
```

```bash
./down.sh
```

- 只跑几条：`./run.sh A9 B2`；只跑一期：`./run.sh A`。每条也能单独跑：`python3 checks/a09.py`；只跑其中一段：`ACCEPT_PART=in_the_product python3 checks/a05.py`（没跑的那几段记作跳过）。
- 每条的输出、`results.json` 和一张 Markdown 表在 `<temporary-directory><时间>/`（Linux 是 `/tmp/claude-accept/`；用 `ACCEPT_OUT` 换地方）。
- 退出码：0 通过，1 没过，3 跳过。
- `down.sh` 删掉这套东西建的全部容器、网络、卷、镜像。常跑的话用 `./down.sh --keep-images` 留着镜像和构建缓存。

要有的东西：

- Docker 28 以上（网关要 `gw-priority`），Python 3.11 以上（只用标准库）。有 Go 1.26 就用它编译；没有就用 `golang:1.26-bookworm` 镜像编译。
- 本机要有的镜像（不会自动拉）：带 `io.pogo.web.profile` 标签的 Python、Node 运行镜像（仓库 `pogo/Dockerfile` 的 `web-service-python`、`web-service-node`），`golang:1.26-bookworm`、`node:24-bookworm-slim`、`maven:3.9-eclipse-temurin-17`、`eclipse-temurin:17-jre`、`eclipse-temurin:21-jre`；product 那一套还要一个 `pogo:local-*` 或 `pogo:offline-*`。缺哪个就说缺哪个。
- Java 的运行镜像（Python 运行镜像加 JRE）、Python 的工具链镜像（加 pip）由脚本从上面这些拼出来。正式的镜像有了以后，带标签的会被优先用上，也可以用环境变量指定。
- 要联网的有两处：第一次跑 A2 一类要下载样例的依赖；A1、A7、D5 经依赖代理从公共仓库拿依赖（不带账号，约 96 MB；国内镜像，`ACCEPT_REPOSITORIES=official` 换成官方的，`=none` 不联网）。下载好的都放在 `ACCEPT_CACHE`，之后起的环境先从那里导入，不再重复下。这台机器上已经有一份在主检出的 `.localagent/accept-cache/`（250 MB），指过去就不用再下：

```bash
export ACCEPT_CACHE=$WORKSPACE/.localagent/accept-cache
```

### 两条线同时跑

每条线各用自己的前缀和自己的一套端口、网段，换两个变量：

```bash
export ACCEPT_PREFIX=claude-<你的线名>- ACCEPT_SHIFT=1
```

- `ACCEPT_PREFIX`：容器、卷、网络、镜像的名字，以及默认的输出目录（`<temporary-directory><你的线名>`）都跟着它。要以 `claude-` 开头、以 `-` 结尾，中间是小写字母、数字和连字符，最长 40 个字符；第二个词以后不能是脚本自己起名用的词（`gateway`、`product`、`site` 这些）。不合规矩的直接拒绝。一条线的前缀是另一条的开头（`claude-x-` 和 `claude-x-two-`）也不会互相删：脚本只认前缀后面紧跟自己那些词的名字。
- `ACCEPT_SHIFT`：0 到 3，端口每加 1 挪 100（29770 → 29870），网段第二段每加 1 挪 10（10.214 → 10.224）。覆盖 core、product、upgrade 三套的端口和网站网段、诱饵和交付包的端口、脚本自己的控制网络和自检网络。要单独换某一个，用下面表里的变量。
- `down.sh`、`run.sh` 要带着同样的变量跑；它们会打印出自己管的前缀。
- `ACCEPT_CACHE` 可以共用：已经下载好的只读，没有的才往里加。

### 两套环境

| | 有什么 | 地址 | 拿来验什么 |
| --- | --- | --- | --- |
| core | 网关、runner、`pogo-web-check` | `127.0.0.1:29770`，网站在 29771 | `web_service` 工具、runner 的接口（设计文档 4.2）、网关的管理动作（4.3） |
| product | 网关、runner、真的 `pogo -web`、两个测试账号、一个照脚本走的假模型 | `127.0.0.1:29780`，网站在 29781 | 页面用的接口 `/api/web-units`（4.4）、对话里的 Agent |

A11 自己另起一套（29790），从旧的一版原地升级。

`pogo-web-check` 是验收用的小程序，不是产品：它替脚本拿着 runner 的令牌转发请求，并且是网关唯一的控制者，所以能单独验 runner 和网关（脚本里叫 Direct）。它的 `/qa/host/…` 直接调主进程的 `Manager`（换版、退回、只构建、构建记录和输出），用来验主进程那一层（脚本里叫 `hosted.Service`）。用老提交构建它时带 `acceptbaseline` 标签，那时没有 `/qa/host`。

依赖代理（`acceptlib/proxy.py`，照部署的 `compose.deps.yml` 起）平时不起，A1、A2、A7、D5 用到时才起，两套共用一个，有两种样子：`online` 填四类公共仓库；`sealed` 没有仓库、也连不出去，只有导入的缓存。用完两套的 runner、主进程换回没有代理的样子，代理和它的缓存留到 `down.sh`。

`up.sh` 可以再跑一遍：换掉程序，网站、数据、地址都留着，和升级一样。

| 参数 | 作用 |
| --- | --- |
| `--stack core\|product\|all` | 起哪一套 |
| `--rev <提交或目录>` | 用那个提交（或者一个带 `pogo/` 的目录）的程序，不用当前检出 |
| `--java yes\|no\|broken` | 登记表里有没有 Java，或者有但镜像不在（A10 用） |

### 怎么看结果

- **通过**：这一条要求的都做到了。**没过**：有一项没做到，或者功能还没做（写明是哪个没有）。**跳过**：在这里判断不了，写明缺什么。
- 每一项前面的方括号是在哪一层验的：`runner`、`主进程`、`网关`、`工具`、`产品`、`网络`……同一条常常分几段：先按 runner 的接口单独验，再经主进程的换版验，最后按产品的接口从头到尾验。
- “（对照）”不是验收要求，是今天的行为，或者证明探测办法有效的那一半。它不过，这一条也不算过，因为后面的结论不可信。
- “!” 是提示，不影响结论。

## 每条对应哪个脚本

“现在”是 2026-11-26 中午在 arm64 的 Mac 上整套跑的：程序是 main `df279953`（runner 的数据备份、单元的通知、面板收尾都在里面）。40 条里通过 33、没过 6（C1–C6，接口没定）、跳过 1（A15，在较早版本上装回镜像判过）；1047 项里 44 项对照都过。“x86”一栏是要在 Linux x86 上重跑的。

| 编号 | 脚本 | 验什么 | 现在 | x86 |
| --- | --- | --- | --- | --- |
| A1 | `a01.py` | 五个样例经依赖代理联网构建、启动，健康检查、自调用、读写数据；管理员看得到仓库、测得了连接 | 通过：依赖代理经四类公共仓库（不带账号，缓存留着，不重复下） | 要 |
| A2 | `a02.py` | 不给网络再构建一遍：依赖在项目里；代理的缓存从能上网的机器导出、到断网的机器导入，项目原样（五种都要）；只读的 Maven 仓库卷 | 通过：依赖在项目里；缓存导出、导入到断网的代理，五种项目原样构建启动；Maven 仓库卷 | 要 |
| A3 | `a03.py` | 真实的 Java 服务，1 核 512 MB：构建、60 秒内起来、功能 | 通过（给了第 0 期量过的那个服务；不给就跳过） | 要 |
| A4 | `a04.py` | 编译不过：旧版照常，日志里有文件和行号 | 通过 | |
| A5 | `a05.py` | 一启动就退出：自动退回。runner；主进程换版（对话里的网站、四种语言的常驻服务，原因三处都有）；产品 | 通过 | |
| A6 | `a06.py` | 超时间、内存、磁盘：停掉并说清；能取消；管理员设的上限 | 通过 | 要 |
| A7 | `a07.py` | 构建脚本连外网、网关、宿主、元数据；配了依赖代理时再来一遍，另外查能不能拿它当跳板（31 种走法）、它开了哪些端口、够不够得着别的构建 | 通过：不配代理、配代理各一遍 | 要 |
| A8 | `a08.py` | 构建脚本找凭据；另外查构建之间看不看得到对方留下的东西、收结果时跟不跟链接、有问题的源码流拒不拒 | 通过 | 要 |
| A9 | `a09.py` | 运行中的程序连得到什么（四十几个地址） | 通过 | 要 |
| A10 | `a10.py` | 没配 Java、配了但镜像不在 | 通过 | |
| A11 | `a11.py` | 升级：不重启、地址不变、数据在、重启照旧 | 通过（从 `c36a03dfe`，和从线上正在用的镜像） | 要 |
| A12 | `a12.py` | 给一个服务调内存，只重启它（对话里的网站、服务单元各一遍） | 通过 | |
| A13 | `a13.py` | 密钥：日志遮住，各处搜不到；runner、产品各一遍 | 通过：对话里的 Agent 取源码、构建、看构建和运行日志，回执里都没有密钥 | |
| A14 | `a14.py` | 同样的源码复用结果，只差一个执行位也算另一份；runner、主进程各一遍 | 通过 | |
| A15 | `a15.py` | 离线包 | arm64 只判了 Web 服务那一部分，在较早版本（main `729fbb7c` 加部署线第二批）上：通过（见“装好的离线包”）；完整离线包没打；amd64 没有环境 | 要 |
| B1 | `b01.py` | 没有清单时认出类型；导入、构建、启动；真实的 Java 服务 | 通过（给了真实的服务；不给就跳过那一段） | |
| B2 | `b02.py` | 19 种有问题的 zip | 通过，验收表以外的 5 种也都拒绝 | |
| B3 | `b03.py` | 删对话，服务、数据、源码还在；删服务一起没 | 通过 | |
| B4 | `b04.py` | 杀进程、一直起不来、内存不够、控制面重启、宿主重启 | 通过；宿主重启跳过 | 要（重启那半） |
| B5 | `b05.py` | 手动停的，重启以后还是停着 | 通过；宿主重启跳过 | 要（重启那半） |
| B6 | `b06.py` | Agent 改、构建、测试、提交；不确认不换；在对话里、在面板里定；同一次提交再发一遍不再问；改不了资源和密钥 | 通过 | |
| B7 | `b07.py` | 测试不过，申请里看得到哪个用例 | 通过 | |
| B8 | `b08.py` | 两个人基于同一版改，先后提交 | 通过 | |
| B9 | `b09.py` | 退回上一版，30 秒内，数据还在；主进程、产品各一遍 | 通过 | |
| B10 | `b10.py` | 交付包：校验值、搜密钥、只用 Docker 跑起来 | 通过：Python 的公共基础镜像本机没有，用本机镜像顶替；仓库地址另用经代理构建出来的包查 | 要 |
| B11 | `b11.py` | 对话里的网站留下来：编号、地址、数据不变，能换版 | 通过 | |
| C1 | `c01.py` | MCP 来源选“我的服务” | 没过：接口没定。对照通过 | |
| C2 | `c02.py` | 重启、换版、换端口以后不改配置 | 没过：接口没定 | |
| C3 | `c03.py` | 60 秒才返回的调用 | 没过：接口没定。对照通过：今天 10 秒就断 | |
| C4 | `c04.py` | 事件长连接，中间重启一次 | 没过：接口没定。对照通过：经网关不丢不重 | |
| C5 | `c05.py` | 停着时调用的提示 | 没过：接口没定 | |
| C6 | `c06.py` | 出站白名单 | 没过：没有审批的接口。对照通过：没批准连不上 | 要 |
| D1 | `d01.py` | 在对话里看构建：列表、一条、按游标读输出、取消、推送；常驻服务的构建推给挂着它的 Agent 的对话 | 通过 | |
| D2 | `d02.py` | 保存平台设置之前的预览：列的和保存真重启的一样；调低上限列出碰到的服务 | 通过 | |
| D3 | `d03.py` | 每个账号同时能有几个构建：主进程、产品各一遍 | 通过 | |
| D4 | `d04.py` | 服务单元只有自己的账号碰得到：每一条接口按别的账号（管理员也算）试一遍 | 通过 | |
| D5 | `d05.py` | R7.6：小改动重新构建的时间，Go 15 秒、Java 30 秒，各三遍；真实的 Java 服务也量 | 通过：Go 1–2 秒（目标 15），Java 约 3 秒、真实 Java 服务约 4 秒（目标 30），机器负载 6–9 | |
| D6 | `d06.py` | 管理员停掉全部用新网络的服务：都停、不自己起来、再起地址和数据不变 | 通过 | |
| D7 | `d07.py` | R6.10：数据备份：做、下载、传到另一个服务、恢复、删；恢复前自动留一份；别人碰不到；删服务一起没 | 通过 | |
| D8 | `d08.py` | R6.6：退回、第一版起不来、停止拉起、恢复被打断各通知主人一次；重启不重复，别人看不到 | 通过 | |

### 在 Linux x86 上重跑

网络、离线包和工具链镜像只在 Docker Desktop（arm64）上量过。表里“要”的那些在 x86 的机器上照样跑：

1. 装好离线包，或者把上面列的镜像准备好（amd64 的）。运行镜像认标签，自动挑本机架构里最新的；要指定就用 `ACCEPT_PYTHON_IMAGE`、`ACCEPT_NODE_IMAGE`、`ACCEPT_JAVA17_RUN_IMAGE`。
2. `./up.sh --stack all`，然后 `./run.sh A1 A2 A3 A6 A7 A8 A9 A11 B10 C6`。B10 的公共基础镜像要本机先有（脚本不拉），缺的用 `ACCEPT_DELIVERY_BASES` 顶替。
3. A15：装好以后 `ACCEPT_INSTALLED=1 ACCEPT_REGISTRY_FILE=<装好时写出的登记表> python3 checks/a15.py`，arm64、amd64 各一遍，办法见下一节。
4. 宿主重启（B4、B5）：`ACCEPT_REBOOT=before python3 checks/b04.py`，重启这台机器，`./up.sh --stack product` 不用再跑（要看它自己回来），然后 `ACCEPT_REBOOT=after python3 checks/b04.py` 和 `ACCEPT_REBOOT=after python3 checks/b05.py`。这两步只在专门的测试机上做。
5. B10 的“没有 pogo 的机器”：脚本在本机只用 Docker 跑一遍交付包；真的换一台机器时，把 `GET …/export?kind=delivery` 下载的包拷过去，照包里的 README 跑，再 `sha256sum -c SHA256SUMS`。

## 装好的离线包

A15 要在装了离线包的机器上判。`ACCEPT_INSTALLED=1` 是说“这里装好了”；登记表和镜像用下面几个变量指给脚本（不给登记表时按镜像标签找）：

- `ACCEPT_REGISTRY_FILE`：装好时写出的登记表（`managed-web/bundle_images.py registry` 写的 `profiles.json`），runner 就用它。
- `ACCEPT_PYTHON_IMAGE`、`ACCEPT_NODE_IMAGE`、`ACCEPT_JAVA17_RUN_IMAGE`、`ACCEPT_JAVA21_RUN_IMAGE`、`ACCEPT_BUILD_*_IMAGE`、`ACCEPT_GATEWAY_IMAGE`、`ACCEPT_RUNNER_IMAGE`、`ACCEPT_PROXY_IMAGE`：装好的各个镜像。

然后 `./up.sh --stack all`，`./run.sh A15 A1 A2 A9`。2026-11-26 在 arm64 上只做了 Web 服务那一部分：用部署线的打包代码打出 12 个镜像、导出成归档和清单、从本机删掉，用包里的 `bundle_images.py load`、`registry`、`pins` 装回来，在装回的镜像上跑，四条都过。网关、runner、依赖代理三个程序是本机 Go 编好后装进镜像的（Dockerfile 里的编译步骤要联网下 Go 模块）；完整的离线包（应用、浏览器、Office）没打；amd64 没有机器。

## 环境变量

| 名字 | 默认 | 作用 |
| --- | --- | --- |
| `ACCEPT_PREFIX`、`ACCEPT_SHIFT` | `claude-accept-`、0 | 见“两条线同时跑” |
| `ACCEPT_OUT`、`ACCEPT_CACHE` | `/private/tmp/<前缀>` | 日志和结果；下载的依赖 |
| `ACCEPT_PART` | 空 | 只跑一个脚本里的几段，写函数名，逗号分隔 |
| `ACCEPT_PORT`、`ACCEPT_PRODUCT_PORT`、`ACCEPT_UPGRADE_PORT`、`ACCEPT_CANARY_PORT`、`ACCEPT_DELIVERY_PORT` | 29770、29780、29790、29779、29777，再按 `ACCEPT_SHIFT` 挪 | 端口（前三个各占两个相邻的） |
| `ACCEPT_POOL_CORE`、`ACCEPT_POOL_PRODUCT`、`ACCEPT_POOL_UPGRADE` | `10.214.0.0/16`、`10.215…`、`10.216…`，再按 `ACCEPT_SHIFT` 挪 | 网站的网段；不能和本机已有的网络重叠 |
| `ACCEPT_PRESET_MAVEN` | 空 | 预置依赖卷里另外放哪个 Maven 仓库目录（只读地拷进去），样例的依赖不够用时给，比如真实的 Java 服务 |
| `ACCEPT_PYTHON_IMAGE`、`ACCEPT_NODE_IMAGE`、`ACCEPT_JAVA17_RUN_IMAGE`、`ACCEPT_JAVA21_RUN_IMAGE` | 按标签找 | 运行镜像 |
| `ACCEPT_BUILD_GO_IMAGE`、`…_NODE_…`、`…_JAVA_…`、`…_PYTHON_IMAGE` | 见上 | 工具链镜像 |
| `ACCEPT_POGO_IMAGE` | 最新的 `pogo:local-*` | product 那一套的底 |
| `ACCEPT_REPOSITORIES`、`ACCEPT_REPOSITORIES_FRESH` | `mirrors`、空 | 依赖代理填哪四类公共仓库：`mirrors`、`official`，`none` 是不联网；`…_FRESH=1` 不从 `ACCEPT_CACHE` 导入，真的重新下一遍 |
| `ACCEPT_RUNNER_ARGS` | 空 | 另外给 runner 的参数 |
| `ACCEPT_DOCKER_API`、`ACCEPT_DOCKER_SOCKET` | `1.48`、`/var/run/docker.sock` | |
| `ACCEPT_REAL_JAVA`、`ACCEPT_REAL_JAVA_JAR`、`…_HEALTH`、`…_CHECK`、`…_CALLS`、`…_ENV` | 空 | A3、B1：需求方的真实服务，写在 `a03.py` 开头。只读，内容只进测试用的卷，跑完删掉 |
| `ACCEPT_BASELINE`、`ACCEPT_BASELINE_GATEWAY_IMAGE`、`ACCEPT_BASELINE_RUNNER_IMAGE`、`ACCEPT_TARGET` | `c36a03dfe`、空、空、当前检出 | A11：从哪一版升到哪一版 |
| `ACCEPT_REPOSITORY_URL`、`ACCEPT_REPOSITORY_PASSWORD` | 空 | A8、B10：在构建里、交付包里要搜不到的依赖仓库地址和密码 |
| `ACCEPT_EVENT_MINUTES` | 3 | C4 挂多久；验收要 60 |
| `ACCEPT_MCP_SOURCE` | 空 | C1–C5：来源里“我的服务”怎么写，见 `mcp_source.py` |
| `ACCEPT_REBOOT`、`ACCEPT_INSTALLED` | 空 | 见“在 Linux x86 上重跑”“装好的离线包” |
| `ACCEPT_REGISTRY_FILE`、`ACCEPT_GATEWAY_IMAGE`、`ACCEPT_RUNNER_IMAGE`、`ACCEPT_PROXY_IMAGE` | 空 | 装好的离线包的登记表和镜像 |
| `ACCEPT_DELIVERY_BASES` | 空 | B10：公共基础镜像名=本机镜像名，逗号分隔；缺的公共镜像脚本不拉 |

## 脚本自己对不对

`selftest.py` 不碰平台，只检查样例、夹具和脚本：

| 命令 | 查什么 |
| --- | --- |
| `./selftest.py names` | 前缀、端口、网段的规矩，互相不会认错；源码的校验值和三边说好的样例一样。不用 Docker |
| `./selftest.py samples` | 五个样例在和平台同样的限制里构建、测试、启动，功能都对 |
| `./selftest.py offline` | 同上，依赖在项目里，没有网络 |
| `./selftest.py variations` | “写错一行”“一启动就退出”“测试不过”真的按该有的样子错 |
| `./selftest.py probes` | 探测程序：开着的连得到、关着的连不到；放了凭据找得到、没放找不到 |
| `./selftest.py zips` | 有问题的 zip 真的有那个问题 |
| `./selftest.py scripts` | 用一个替身当 runner 的构建功能：好的替身脚本要过，故意弄坏的（网络开着、环境里有令牌、说错超了哪项、该复用不复用……）要看得出来 |

替身（`acceptlib/stub.py`，`ACCEPT_STUB=1`）只用来试脚本。用它跑出来的每一行都标着“（替身）”，不算验收结果。

## 写脚本时的假设

接口文档没有写到的地方，脚本按下面的理解写，和实现不一样时改这几处：

- **`/api/web-units`**：已经对着单元线的代码写（`web/web_units.go`、`webunit/view.go`），字段名集中在 `acceptlib/units.py`。还没有的（单元的构建输出、换版申请、交付包、数据备份、出站审批）照设计文档 4.4 的路径问，没有这个路由就记作没过并写明是哪一条。
- **Agent 的 `checkout`、`build`、`test`、`propose`**：照主进程第四批（`tools/web_service.go`）：`service_id` 是服务单元的号，`build`、`test`、`propose` 带 `project_root`；取出的文件夹是单元的 `slot_name`；`propose` 停在一张 `web-service-swap` 的确认上，回答里是 `state`、`service_version`、`based_on`、`build`，同一个 `operation_id` 再发一遍不再问。只有挂着服务的 Agent 才有这些动作，所以先导入、再问有没有。在 `units.py` 末尾。
- **对话里的网站的构建（D1）**：会话里的网站没有构建的动作，用 `acceptlib/planted.py` 往主进程自己的构建记录里放一条没做完的，重启主进程让它接着做。工具能给会话里的网站构建以后换成工具。
- **依赖**：经代理的照 `webdeps` 的管理接口和 runner 的 `-dependency-proxy`、`-build-pool`；只读的 Maven 仓库卷是 runner 的 `-dependencies-volume`。
- **登记表**：照设计文档 3.1，外面包一层 `{"profiles": [...]}`；runner 的参数名从 `-h` 里认。Java 的默认参数带 `-Djava.io.tmpdir=/data/.tmp`（监管脚本会建这个目录，A2 里核对）。
- **Go 的测试**：写 `go test -json ./...`，主进程读那一步的输出。
- **MCP 来源（C1–C5）、出站白名单（C6）**：接口还没有定。
