# Web 服务：四种后端语言、构建与换版

状态：第 0 期做完（2026-11-25），接口已定，代码还没动。依据是 r79（`9bb554606`），文中的行号以它为准。

- 要什么：[web-services-requirements.md](web-services-requirements.md)，需求方写的原文。文中的 R1 到 R9、验收表 A/B/C 都指它。
- 长什么样：界面细节设计 第十六章，49 到 56 号稿。
- 这份文档管三件事：第 0 期量出来的事实、据此定下的做法、各部分之间的接口。实现时接口以这里为准；要改接口先改这里。

## 1. 一句话的结构

```
源码（会话工作区，或者服务自己存的某一版）
   │ 快照（带真实的修改时间）
   ▼
构建容器 ── 工具链镜像；没有网，或者只通依赖代理；没有任何密钥
   │ 构建结果（按内容取校验值，留在 runner 管的卷里）
   ▼
运行容器 ── 只有运行环境；只连得到自己；密钥在启动时从控制卷读入
   ▲
网关（只主动连服务，不接受从服务网段来的连接）
```

pogo 主进程仍然不碰 Docker：构建容器、运行容器、卷和网络都由 runner 建。

## 2. 第 0 期：量出来的

环境：这台 Mac，Docker 29.9.3（Docker Desktop，arm64，内核 7.0）。用的都是一次性的测试容器和网络（名字以 `claude-p0-` 开头，已删），没有碰线上的那一套。脚本和原始输出在 `.localagent/checks/web-services-phase0-20261125/`。运行容器照 `DockerRunner.Start` 的参数起：监管脚本是从源码里原样取出来的，只读根目录、去掉全部能力、UID 1000、1 核、512 MB、128 个进程、`/tmp` 不可执行。

### 2.1 运行

| 测了什么 | 结果 |
|---|---|
| 真实的 Java 服务（Spring Boot 3.4.3，55 个源文件，jar 21.9 MB），JRE 17 | 2.7 到 3.1 秒可访问；启动后 159 MiB，调用一次后 173 到 180 MiB；线程 31 个，调用一次后 48 到 66 个 |
| 同一个 jar，JRE 21 | 2.5 到 2.8 秒；158 到 182 MiB；线程 30 到 68 个 |
| 同上，内存上限降到 256 MB | 照常：2.5 秒，180 MiB |
| 今天的禁网过滤下调它的 `exp_enrich`（它会经 `127.0.0.1` 调自己的 16 个模拟接口） | 16 个全部失败，“上游不可达” |
| 去掉过滤、换新的网络布局后再调 | 0 个失败。代码一行没改，只给了两个环境变量：`SERVER_PORT`、`EXPAND_DATA_DIR` |
| 运行镜像 = 现有 Python 运行镜像 + JRE | JRE 17 多 137 MB，JRE 21 多 159 MB |
| Go 静态二进制（1.26，`CGO_ENABLED=0`，8.0 MB） | 0.05 秒可访问，11 MiB，5 个线程；流式返回正常 |
| Go 在今天的过滤下取网卡列表 | 失败（`netlinkrib: operation not permitted`）；去掉过滤后正常 |
| 二进制没有执行位（今天快照一律 0644） | 起不来：`PermissionError: Permission denied` |

结论：运行这一侧，Java 17、21 和 Go 都没有意外。Java 的进程数上限要比 128 高（一次调用就到 70 个线程，Tomcat 默认最多 200 个工作线程），登记表里 Java 默认给 384。

### 2.2 网络

| 布局 | 服务连得到什么 |
|---|---|
| 今天的：Docker 自己挑网段的内部网络 + 禁网过滤 | 什么都连不到，包括自己 |
| 今天的网络，只去掉过滤（**不能这样上线**） | 自己；**宿主**（网桥地址的 22 端口有应答）；**网关的公开端口，并经它到主站**（返回了 200） |
| 新的：见 3.2 | 自己（回环和本机地址）；网关的端口能连上但立刻被断开，一个字节也拿不到；宿主、别的服务、网关对外的那一面、外网、云元数据地址全部“网络不可达”；外部域名解析失败 |

另外三件：

- 每个内部网络默认占 Docker 地址池里的一整段（/16 或 /20）。这台机器上 172.17 到 172.31 已经用完，只剩 192.168.x.0/20 的十几段。常驻的服务多了会建不出网络。
- 从专用的网段里切 /29（6 个地址）：40 个网络 0.9 秒建完，不占 Docker 的默认地址池；申请已经在用的一段会被 Docker 明确拒绝（`Pool overlaps`），runner 可以据此换下一段。
- 网络上的 IPv6 本来就是关的（`eth0` 上 `disable_ipv6 = 1`）。

这些只在 Docker Desktop 上量过。Linux x86 上要原样再跑一遍（验收 A9、A15）。

### 2.3 构建

构建容器的参数：没有网（`--network none`）、UID 1000、只读根目录、去掉全部能力、2 核、2 GB、512 个进程、`/tmp` 可执行。

| 测了什么 | 结果 |
|---|---|
| Go：`go build -trimpath`，冷缓存 | 5.7 秒，8.0 MB，执行位保留 |
| Java：`mvn -o -DskipTests package`，依赖在缓存里，从干净的 `target` 起 | 3.1 秒（编译 55 个文件、复制 12 个资源、打 jar） |
| Java：`mvn -o test`，同样没有网 | 22.7 秒，56 个测试全过（测试里自己起回环上的 HTTP 服务，没有网也能跑） |
| Maven 的只读“尾仓库”（`-Dmaven.repo.local.tail`） | 可用：把一份现成的本地仓库只读挂进去，构建读得到、改不了；缺的 14 个 jar（11 MB）落进这次构建自己的仓库 |

三个要记住的坑：

1. **快照里文件的修改时间是 0 时，Maven 不复制资源文件，而且不报错。** 构建显示成功，jar 里少了 `world.json` 和静态页面，服务一启动就挂。今天的快照不写修改时间（`snapshot.go:226` 的 tar 头没有 `ModTime`）。给构建用的快照必须带真实的修改时间。
2. **卷要用“不复制”的方式挂。** 普通的 `-v` 挂法在容器设了工作目录时，会把卷的根目录改成 root 的，进程就写不了自己的目录。runner 现在用的是 `NoCopy: true`，新加的卷（构建、缓存、构建结果）都要照这个来。
3. **构建容器的临时目录要能执行。** `go test`、Maven 的一些插件会在临时目录里放可执行的东西。运行容器的 `/tmp` 仍然不可执行。

## 3. 定下来的做法

### 3.1 类型登记表

runner 启动时读一份登记表（文件，管理员配置；镜像都钉摘要）。每一项：

```json
{
  "profile": "java-web", "version": "17",
  "build_image": "sha256:…", "run_image": "sha256:…",
  "supervisor_python": "/usr/bin/python3",
  "run_commands": ["java"], "build_commands": ["mvn"],
  "default_build": [["mvn", "-B", "-DskipTests", "package"]],
  "default_test": [["mvn", "-B", "test"]],
  "default_start": ["java", "-jar", "{{ARTIFACT}}"],
  "default_env": {"JAVA_TOOL_OPTIONS": "-XX:MaxRAMPercentage=60 -Djava.io.tmpdir=/data/.tmp"},
  "port_env": ["SERVER_PORT"],
  "default_pids": 384, "arch": "arm64"
}
```

- 四种类型：`java-web`（17、21）、`go-web`（1.26）、`python-web`（3.11）、`node-web`（24）。Go 的运行镜像就是 Python 那个。
- 没配镜像、镜像不在、标签对不上（沿用 `io.pogo.web.*` 的核对）的项不算可用。可用的项通过 `capabilities` 给主进程；不可用的不出现在工具、接口和页面里，硬传报 `PROFILE_UNAVAILABLE` 并说缺什么。
- 代码里写死的 `python-web`、`node-web`（7 个文件，十几处）全部改成查这张表。没有登记表文件时，按现在的两个命令行参数生成等价的两项，老部署不用改配置。
- 第一版 Java 只做 Maven；JS 的构建镜像带 npm 和固定版本的 pnpm；Gradle、yarn 以后再说。
- `port_env`：平台除了 `PORT` 之外再用这些名字各给一份端口。Spring Boot 认 `SERVER_PORT`，所以现成的 Java 服务不用改代码。

模板：`{{HOST}}`、`{{PORT}}`、`{{DATA_DIR}}`、`{{ARTIFACT}}` 可以出现在一个参数的中间（如 `--server.port={{PORT}}`），别的 `{{…}}` 仍然拒绝。今天只认整段的 `{{HOST}}`、`{{PORT}}`（`manager.go` 的 `normalizeSpecWithPolicy`、`docker_runner.go` 的 `argvFor`）。

### 3.2 网络

新的布局，三处一起才成立：

1. **服务的网络**：runner 从一个专用网段（参数 `-website-pool`，默认 `10.213.0.0/16`）里给每个服务切一个 /29，建成内部网络，并带上 `com.docker.network.bridge.inhibit_ipv4=true`，宿主在这个网络里就没有地址。申请被拒（网段撞了）就换下一段。
2. **网关**：参数 `-website-pool` 给同一个网段。两个对外的监听在接受连接之后、读任何内容之前，对端地址落在这个网段里的直接关掉。网关仍然可以主动去连服务（健康检查、转发）。
3. **运行容器**：监管脚本不再装禁网过滤。

次序上的保险：主进程只有在 runner 和网关都报告了同一个网段、并且网关报告“会断开服务网段来的连接”时，才让服务用新布局（见 4.2、4.3 的 `capabilities`）。任一条不满足就照旧：老网络、过滤开着、只支持不需要回环的服务。升级前已经在跑的服务不动，重启以后才换到新布局。

出站白名单（R5 的第二步）放在最后一期，做法到时再定。

### 3.3 构建

- 构建是 runner 一侧的后台任务，不是一次问答。主进程调 runner 的普通请求 2 分钟超时（`NewRunnerRPCClient`），而一次构建默认给 10 分钟。
- 一次构建：一个源码卷、这个服务自己的缓存卷、一个结果卷。按步骤顺序起容器，每一步用自己的工具链镜像（前端一步用 Node，后端一步用 Maven）。
- 每一步的容器：UID 1000、只读根目录、去掉全部能力、不许提权、不挂 Docker、可执行的 `/tmp`、限 CPU、内存、时间、磁盘。环境里没有任何凭据。
- 网络：runner 没给 `-dependency-proxy` 时是 `none`。给了的话，每次带步骤的构建建一个 /29 的内部网络，里面只有依赖代理（别名 `pogo-deps`，只有 TCP 8090）和这一步的容器，构建结束前拆掉；代理里配没配仓库不影响，没配就只有它缓存里的。代理是一个新的小服务，四类仓库各一个路径，账号由它带上，自己带缓存。
- 缓存分两层：全站一份只读的（代理的缓存，或者管理员导入的预置包），加每个服务一份可写的。构建只能读前者、写后者，所以一个服务的构建改不了别的服务会用到的东西。Maven 用尾仓库（第 0 期试过）；Go 可以把只读的那一层当成 `file://` 的模块代理，自己的缓存放 `GOMODCACHE`；npm 和 pip 的分层办法在第三批开头定。
- 源码怎么进去：主进程把快照做成 tar，直接流给 runner，不再整包放在内存里、也不走 JSON。tar 里带真实的修改时间和执行位。上限默认 200 MB、2 万个文件。
- 结果怎么出来：一个可信的小容器按清单里的 `include` 把文件从源码卷拷进结果卷。只收普通文件和目录，不跟链接；保留执行位，去掉其它特殊位；属主改成 1000；算出每个文件和整体的 SHA-256。`entry` 必须正好对上一个文件。
- 复用：源码校验值、构建步骤、工具链镜像摘要都一样时，直接用上一次的结果，不重新构建（A14）。
- 日志：每一步单独存，最多 5 MB，超出的从中间截掉，头尾保留；能边跑边按游标取。
- 测试是同一套东西，只是不收结果：跑完把清单里 `report` 对上的报告文件交回主进程，由主进程解析出通过、没过、跳过的数和没过的用例。

第二批做完后补的（2026-11-25）：

- 复用只在同一个服务里：构建能往这个服务自己的缓存里写东西，下一次的结果可能因此不同，别的服务不该依赖它。
- 一个服务的构建缓存超过 4 GiB，在构建结束后清空；这个服务一次构建记录都不剩了也清。
- 源码的校验值带执行位：可执行的文件（任一执行位），清单那一行在换行前多一段 `\x00x`；没有可执行文件的项目校验值和以前一样。runner 新旧两种写法都认；老式网站的快照不变，仍只看属主的执行位、不进校验值。
- 同时跑的构建默认 2 个；同一个服务的构建不同时跑；没结束的最多 64 个。
- 没有网络时工具链马上说缺什么，不等超时：Maven 带 `-o`，Go 是 `GOPROXY=off`，npm 是 `offline`，pip 是 `PIP_NO_INDEX`。依赖要么在项目里，要么在管理员给的只读仓库卷里（`-dependencies-volume`，现在只有 Maven 用）。
- 磁盘上限是量出来的，不是配额：至少隔 0.3 秒量一次（项目大的时候隔“量一次所花时间的三倍”），加上内核对单个文件大小的限制。写得极快的步骤会超出去一些才被停；这台机器的盘至少留 512 MiB。

第四批和依赖代理的接线做完后补的（2026-11-26）：

- 依赖分两层：全站只读的一层就是代理的缓存；每个服务可写的一层是工具自己的缓存目录，在这个服务的 `/cache` 卷里（npm、pnpm、pip、Maven、Go 各一个）。`-dependencies-volume` 还能用，和代理不冲突。
- 给了代理就不再设“马上说缺什么”的那几个变量：代理对没有的东西立刻答（没配仓库又没缓存是 424，四种工具都不重试），原因写在工具的输出里；pip 的原因由 runner 从它的日志里摘出来补上。
- 每个步骤的 DNS 指到一个没有人的地址，`/etc/hosts` 里只有 `pogo-deps`，没有别的往外的路。
- 代理不在、没在跑：构建失败，`RUNNER_UNAVAILABLE`、可重试。零个步骤的构建不受影响。
- 有代理时 Maven 的来源账换了文件名（`_pogo.repositories`），项目自带的本地仓库照样能用；项目自己的 `mvn -s` 不起作用。
- 校验库先固定关着（`GOSUMDB=off`）：有 `go.sum` 的项目用不到。

### 3.4 运行与换版

- 从结果启动：runner 新建这一代的工作卷，用一个小容器把结果卷里的东西拷进去（所以服务仍然可以写自己的目录，结果卷本身不变），再照现在的办法起运行容器。没有构建步骤的会话网站照旧用快照；没有构建步骤的常驻服务也走结果（零个步骤，第四批）。
- 环境变量在清单和“配置”里设。密钥不进容器的环境配置，也不进标签：runner 把它们写进控制卷的一个只有 root 能读的文件，监管脚本读出来交给子进程。日志里出现密钥的值时，runner 取日志时遮掉。
- 换版：先停旧的，再起新的（允许短暂中断，需求里明确可以）。新的在等待时间内没通过健康检查，就停掉它，用上一个能用的版本的结果再起一次，并记下原因。
- 自己恢复：进程退出由监管脚本拉起，间隔递增；10 分钟内连续 5 次起不来就不再试，状态里写明。容器带重启策略，宿主或 Docker 重启后自己回来。人手停的不回来。被内存上限杀掉的要认得出来（读 cgroup 的 `memory.events`），不和普通退出混在一起。
- 每个服务自己的 CPU、内存、进程数、启动等待；不设用登记表和全局的默认值；超不过管理员的上限。改一个只重启这一个。

### 3.5 服务是怎么存的

- 现在一个网站的身份是“账号 + 会话 + 服务号”：容器名、数据卷名、访问地址都由它们算出（`docker_runner.go:358` 的 `names`、`access_state.go:137` 的 `leaseAccessKey`）。删会话就删网站（`manager.go:1538`）。
- 常驻的服务不跟会话走：记录上多一个“属于哪个服务单元”的字段。新建的服务，“会话”那一栏填一个固定的编号（`unit:` 加单元号）；从会话里“留下来”的，原来的值不动，所以容器名、数据卷、地址都不变。删会话时跳过这类记录。
- 源码和版本存在主进程这边，新的包 `pogo/webunit`：元数据用 SQLite（仓库里已经有 `modernc.org/sqlite`），文件按内容的校验值存一份，每一版是一张“路径 → 校验值 + 是否可执行”的表。不用 git：不需要在别人给的内容上跑 git，两版之间比文件就是比两张表。
- 不收链接和特殊文件；`node_modules`、`target`、`.venv`、`.git` 这类目录导入时跳过并列出来。
- `registry.json` 仍然只放运行中的记录（它有 16 MB 的上限），不往里加版本和构建。

### 3.6 服务包

一个 zip，根上固定四样，其余是源码：

```
pogo-web.json        清单（必需）。schema、名字、类型和版本、构建步骤、测试步骤、
                     构建结果（include、entry）、启动命令、健康检查、启动等待、
                     想要的资源、环境变量（密钥只写名字）、想连的外部地址
README.md            做什么、怎么在本机跑
.env.example         环境变量的名字和示例
.pogo/origin.json    来源标记：单元号、第几版、导出时间、内容校验值
```

- 源码包就是这些。交付包再加 `artifacts/`、`Dockerfile`、`MANIFEST.json`、`SHA256SUMS`，源码挪到 `source/` 下。
- 导入时认来源标记：单元还在、又是同一个账号的，就是“更新”，否则是“新建”。没有清单时按文件猜一份（`pom.xml` → Java，`go.mod` → Go，`package.json` → JS，`requirements.txt`、`pyproject.toml`、`*.py` → Python），也看下一层目录。
- 检查：路径里的 `..`、绝对路径、链接、解开后超过上限（默认压缩后 200 MB、解开 1 GB、2 万个文件）都拒绝，并说是哪个文件。

单元线做完后补的（2026-11-26）：

- 跳过并列出来的：版本控制目录、装出来和编译出来的目录、`.env`、`*.pem`、`*.key`、`id_rsa` 这类私密文件（运行时本来也看不到）；`.env.example` 照收。
- 来源标记 `.pogo/origin.json`：`{schema, unit, name, version, exported_at, digest}`。单元还在、是同一个账号的才是“更新”；导入时可以带 `?unit=` 指定更新哪一个（打包时以点开头的文件常常漏掉）。按来源的那一版比对，列出改了哪些、期间别的版本也改过的（冲突）。
- 导出前在源码里搜密钥的值（12 字节以上），搜到就拒绝并列出文件和密钥名。版本最多留 20 个，在用的和正在换的不删。
- 没有清单时按文件猜一份；Go 的测试步骤是 `go test -json ./...`。

### 3.7 Agent 能做什么

仍然是 `web_service` 这一个工具，加六个动作，不另开工具（工具表在一个会话里是固定的，多一个工具就多占一份）。参数和回执以 `webservice` 包和工具的测试为准；另外两个是 `builds`（看构建）和 `cancel_build`：

- `checkout`：把一个服务的某一版放进会话工作区的同名文件夹，并写下基于第几版。
- `build`、`test`：对工作区里的那份跑清单里的步骤，在构建容器里跑。回执里是结果、每一步用了多久、出错的那几行；全文用 `builds` 按游标取。
- `propose`：把工作区里的那份存成新的一版并申请换上。基于的版本已经不是最新时被拒，回执里列出这期间改过的文件。

`propose` 就是确认卡问的那件事：工具调用停在那里等人点（沿用现有的确认机制），哪一档“什么时候问我”都要问，除非这个服务自己开了“测试全过就自动换上”。人也可以在面板里点；会话没了，申请还在，仍然可以在面板里定。Agent 改不了资源上限、密钥的值和“连到外面”，只能提出申请。

工具说明和 `agent/prompt.go` 里现在写着“只支持标准库、不能发起连接”，要重写。这会影响所有带这个工具的会话，合并前要用真模型走一遍。

常驻服务的工具和权限约定：

- 平台协商成功、账号可创建常驻服务时，开启“网站服务”的个人对话从首轮起就有六个动作。新建、导入或移入当前 Agent 的服务会出现在同一对话的 `list` 中，移走或删除后即消失。未绑定 Agent 的个人对话也能看到六个动作，常驻服务列表为空。每次操作都校验账号和 Agent 的归属。创建额度已满仍可操作已有服务。
- 与 `addbb329` 比较，固定工具集、消息和历史，用本机 HTTP 接收端量 OpenAI 兼容请求的 UTF-8 JSON 正文。原先没有常驻服务的 Agent，在隔离构建配置下每请求增加 3,892 字节，支持回环时增加 3,923 字节，回环加依赖代理时增加 3,960 字节。带代理时，系统提示增加 2,215 字节，工具说明增加 498 字节，参数表增加 1,247 字节。原先已有服务的 Agent 使用精简后的工具说明，带代理时正文比基点少 64 字节，另外两种配置少 10 字节。两轮消息的差值一致。未协商的平台增量为 0。
- Agent 按清单中实际配置的步骤测试。用户要求配置密钥时，Agent 在工作区清单中声明密钥名，主人在服务面板填写值。一次性查日志时，即使运行中的服务仍返回后续游标，已有足够证据就汇报异常；需要继续跟随时，才用游标读取后续输出。
- 在符合上述条件的个人 Web 会话中，主进程按用户本条消息的文字匹配当前账号和 Agent 的可用服务名。唯一匹配完整名称时，在本轮发给模型的用户消息末尾附加 `service_id`。显式给了 ID、多义或没有匹配时，沿用原文。排队消息实际交付时再查归属，随后的工具操作仍各自校验。用户的聊天记录只保存原文。实测该附注给带匹配的请求正文增加 41 字节，未匹配时增加 0 字节。
- `checkout` 不写版本给最新的一版（`propose` 要求基于最新的）。
- `propose` 停在一张 `web-service-swap` 的确认卡上：哪一档、给过什么“不再问”都照样问，计划模式拒绝，子 Agent 不能发起。没有人能答的运行（定时续跑、工作流、哨兵、MCP 客户端起的、后台结果叫醒而没人接话的、整台无人值守）在存版本以前就失败，报 `CONFIRMATION_UNAVAILABLE`。开了“测试全过就自动换上”也一样，没有人的运行里仍然失败。
- MCP 客户端的 `agent_task_approve` 不能点换版卡（第五批做）。
- 常驻服务的 `status`、`logs`、`open` 也给 Agent（第五批）：改 Bug 要看运行日志。
- `status` 带用量（11-27，线8）：常驻服务和对话网站的 `status` 多一块 `usage`，读数就是面板用量曲线那份（主进程每次健康检查拿一次，约 5 秒，在内存里留一小时；主进程重启就从头记）。
  - `cpus`（核数，和 `resources` 一样算）、`memory_mib`、`pids` 各有：`now`，服务在跑、读数不超过 30 秒时才有；`limit`，这次运行的上限，runner 量到的优先，量不到用记录里的；`max`、`avg`，最近 5、15、60 分钟的最高和平均，和更短的窗口读数一样多的不重复给，没有读数的不给。
  - 读数不满一小时时带 `history_minutes`，说往回有几分钟；`0` 是没有历史（只有现在这一次读数，或一次都还没有）。主进程刚重启、服务还在核对（`reconciling`）时就是 `{"history_minutes":0}`。
  - runner 不报用量的平台，以及没在跑、也不在启动或核对、最近一小时又没有读数的服务，不给 `usage`。`list` 不带。
  - 一小时读数都在时，`status` 多 326 字节；只有一次读数时多 127 字节；工具说明和参数不变。
- 有依赖代理时，说明里“没有网络、缺依赖就报”那一句要换（第五批）；这几处合起来只用真模型走一遍。

### 3.8 版本号（2026-11-30）

用户要的是“v1.0.0 这样三个数字来确定版本”，不是“第一版”。

- 写法：`v` 加三个不带前导 0 的整数（`v2.1.0`），每段最多 9 位；输入时 `v` 可以省、前后空格会去掉，存的都是 `vX.Y.Z`。`v0.x.y` 可以用。
- 默认：一个服务的第一版是 `v1.0.0`，之后每存一版默认是“现有最高版本号的第一位加一”（`v2.0.0`、`v3.0.0`…；`v2.1.0` 之后是 `v3.0.0`）。存的人可以改成任意合法的版本号。
- 规矩：新版本号必须比这个服务现有的所有版本号都高（按数字比，`v2.10.0` > `v2.9.0`），所以版本号不会重复；重复的报 `VERSION_LABEL_TAKEN`，不够高的报 `VERSION_LABEL_NOT_HIGHER`，写法不对报 `VERSION_LABEL_INVALID`（400）。被“保留几个版本”清掉的旧版本号也不再用。
- 旧版本：有版本号以前存的第 N 版叫 `vN.0.0`，正好和新的默认规则接上（旧的第 3 版是 `v3.0.0`，下一版默认 `v4.0.0`）。
- 内部编号不变：版本仍按原来的整数编号存、按编号找、按编号排序和清理，接口路径（`/versions/{n}`）也不变；版本号只是每个编号“叫什么”。
- 存法：`units.db` 里新加一张 `version_labels`（单元、编号、三段数字），**不是**结构步骤里的一步，结构版本号仍是 11。新版本每次打开库时 `CREATE TABLE IF NOT EXISTS`，并给没有版本号的版本补上（按编号从小到大：`vN.0.0` 比已有的都高就用它，否则用下一个大版本）。旧版本（如 r87）打开同一个库照常（它只认结构版本号），不碰这张表；它删服务时外键会连带删掉版本号；它在退回期间新存的版本，下次新版本打开库时补号。所以**发布和退回都不用降库**。版本号跟着单元走，不跟着版本行走：版本被清掉以后，构建记录、通知里提到它时还能说出它原来的版本号；只有“没人能问、撤回的提交”会连版本号一起删，因为那个编号会再给出去。
- 接口：凡是带版本编号的字段，旁边多一个同名加 `_label` 的字段（`current_version_label`、`latest_version_label`、`service_version_label`、`based_on_label`、版本行的 `label` / `base_label`、详情的 `compared_label`、通知的 `version_label` / `restored_version_label` 等），服务、版本列表、工作副本、导入检查还给 `next_version_label`（下一版默认叫什么）。存版本的几个接口都收 `label`：`POST /api/web-units`（新建的第一版）、`POST …/versions`、`POST …/versions/{n}/copy`、`POST …/import/{token}/confirm`、`POST …/workspace/versions`、留下来 `POST /api/sessions/{sid}/web-services/{id}/keep`；不给就用默认。
- Agent：`web_service` 的 `service_version` 改成字符串版本号（`checkout`、`activate` 用它指版本，`propose` 用它给新版本起号，不给就是下一个大版本）；说明里写了怎么按改动大小选位（大改动或不兼容改第一位，加功能改第二位，修小问题改第三位）。旧对话里传数字照样认（当内部编号）。Agent 看到的 `list`、`checkout`、`status`、`propose` 回执、换版申请回执、出错详情、叫醒通知里，版本一律是版本号，不再出现内部编号。工具参数表因此多了约 110 字节（`TestWebServiceShowsStandingActionsOnlyWhereSupported` 的上限从 1800 调到 1950），参数表的哈希换了：按本节开头的规矩，发布前要用真模型走一遍。
- 页面：所有“第 N 版”都改成版本号，八种语言一起改（德、法、西有 8 + 1 + 2 条为了后面的代词保留了“Version/la version/la versión”这个词）。存版本的地方（新建服务、导入包、面板里存一版、以某版为准再存一版、工作区里存成新的一版）都有一个“版本号”输入框，默认填好下一个大版本，下面写怎么选位，不合规矩时直接说为什么、按钮变灰。“留下来”是一键操作，第一版用默认的 `v1.0.0`（接口收 `label`，页面没加输入框）。Webhook 通知也写版本号。
- 导出的包：文件名用版本号（`<slot>-v2.1.0-source.zip`、`<slot>-v2.1.0-delivery.zip`，原来是内部编号 `-v3-`）；源码包的 `.pogo-origin.json` 多一个 `label`（给人看；导入更新时仍按 `version` 编号找基础版本，旧版本 Pogo 读到多的字段照常）；交付包 `MANIFEST.json` 多一个 `label`，`Dockerfile` 和 `README.md` 开头写版本号，不再写“第 N 版”。
- 试用和走查脚本跟着改了：`scripts/trial/e2e/web-services.cjs`（假接口仍只给编号，页面按 `vN.0.0` 显示，正好走一遍“旧数据”那条路；以某版为准再存一版改成先过版本号对话框）、`web-service-phone.cjs`、`walkthrough/second-phase-shots.cjs`；走查的判定（`walklib/judge.py` 的 `labels_in`、`label_of`）按版本号比 Agent 说的对不对，数“一共几版”时先去掉版本号；假模型的写好的回答也改成版本号。

### 3.9 版本号按日子（2026-11-30 晚，替换 3.8 的写法和默认）

用户说 `v1.0.0` 不好懂，要按日期：`v26.11.30` 这样，同一天的多版放在 rc 后面。应用自己的版本号也照这个规矩（见 `w_deploy/LOCAL_RELEASE.md`）。

- 写法：`v` + 年份后两位 + 月 + 日（都不带前导 0，保持合法的 semver）+ `-rc.` + 这个服务当天第几版：`v26.12.1-rc.2`。输入时 `v` 可以省，月日可以带前导 0，`rc` 后的点可以省、大小写不论，存的都是规范写法。新存的版本号必须是真实存在的日子、`rc` 至少是 1。
- 日子按北京时间（`POGO_VERSION_TIME_ZONE` 可以换别的 IANA 时区）：容器默认是 UTC，按 UTC 算的话北京早上 8 点以前存的会算到前一天。
- 默认：当天还没有版本就是当天的 `rc.1`；当天已经有（或者最高的那个版本号是更晚的日子：时钟往回拨过、或者有人填过以后的日子）就是那一天的下一个 `rc`。永远比现有的都高，所以 3.8 的“新版本号必须比现有的都高”照旧，`VERSION_LABEL_*` 三个错误码照旧。
- 比较：先比日子，再按数字比 `rc`（`rc.10` > `rc.9`）；没有 `rc` 的旧号比同一天带 `rc` 的高（和 semver 一样）。
- 页面：框里默认填下一版；**没改就不把版本号发给服务器**，由服务器按真正存下的那一刻起名（页面开着过了零点、或者 Agent 刚存过一版，都不会用错号）。提示和错误的话八种语言都改了。
- 存法：`version_labels` 多一列 `rc`，唯一约束带上它（同一天能有多版），表重建，仍然不是结构步骤，`units.db` 还是第 11 版。打开库时：表没有 `rc` 列就重建（原有的行 `rc` 记 0）；然后凡是没有版本号的版本、和 `rc` 是 0 的旧号，按各版 `created_at` 的日子（北京时间）、按编号从小到大重新起名，比前一个低就接着前一个的日子加 `rc`；已经被清掉的版本跟着前一版的日子，第一版就跟最早留着的那版。
- 退回 r88：r88 只读年月日三列，看到的同一天几版都叫 `v26.12.1`；它新存的版本叫下一个大版本（`v27.0.0`）、`rc` 记 0；再升上来时按存的那天改成新写法。Agent 在 r88 上按版本号点名，同一天的几版会分不清（退回期间的已知问题）。
- 旧对话里出现的 `v2.0.0` 这类旧号照样能解析，查不到时回答“没有这一版，留着的是……”并列出新号。

### 3.10 运行日志按“一次运行”分段（2026-12-04）

用户说每次运行从开始到关闭或重启是一段日志，不要都打在一份里，历史最多留 1 份，便于 Agent 分层看。定下的（都按推荐）：

- 一段 = 一次运行：从程序启动到它停止或再次启动。新的一代（重启、换版、退回）开一段；监管脚本在同一个容器里把程序拉起（崩了、Docker 或宿主重启后容器回来、租期到了又续上）也开一段。
- 按服务算：每个对话网站、常驻服务、预览各自只留当前这段和上一段。更早的看不到，存下的文件也删掉。
- 放多久照旧：一代停掉以后存下的日志 7 天后清；还在跑的容器里的上一段跟着容器走。
- 切法：监管脚本每次启动程序之前，把开始时间记进控制卷的 `status.json`（`starts`，只留最近两次；只有 root 能写，程序改不了）。runner 带 `timestamps=1` 读 Docker 日志，按 Docker 的时间戳切。不按日志里的文字切，程序打印什么都冒充不了分段。守护程序那句“程序退出（代码 1），2 秒后再启动”落在上一段的末尾。没有 `starts` 的容器（老 runner 起的、网站用的老监管脚本）整份算一段，Docker 请求和以前一样（`TestLegacyWebsitesSendExactlyTheSameDockerRequests`）。
- 存法：一代停掉时 `<名字>-g<N>.log.json` 只存它最后两段，`runs` 记每段在 `text` 里从哪开始、几点开始；`text` 合计仍不超过 10 MiB（先保最后一段），老 runner 照样能读（当成整份）。新的一代起来时，更早的代只留最近那一代的最后一段，其余删掉；当前这代有了第二段，更早的代全删。
- 读法：runner 的 `logs` 多一个 `run`（`previous`）；不带就是当前这段。每页多回 `run`、`started_at`（这段几点开始）和当前段的 `has_previous`。游标只在自己那段里有效，进了新的一段旧游标报 `INVALID_LOG_CURSOR`，页面从新一段的第一行重读。
- Agent：runner 报了 `log-runs` 时，`web_service` 的 logs 用 `previous: true` 读上一段，`generation` 不再出现在参数表里（传了照样收）；没报时参数表一字不变。预览只读当前这段。工具说明改了，上线前要用真模型走一遍。
- 页面：日志栏左边有“这次 / 上一次”两档，只有服务端说有上一段时才出现；看上一段时不跟随，底栏写这段几点开始。11-28 定的“不选启动”只放开到这一步。

### 3.11 日志先读最后 200 行，往上翻再读（2026-12-05）

用户说：“日志默认加载最新的200行就行 如果用户向上翻再进行动态加载”。以前页面打开日志要从第一行起按 64 KB 一页读到最后（最多 400 页，页面只留 1.5 MB、只画最后 1500 行），runner 每回一页都要把整份 Docker 日志读一遍。

- runner 多一个能力 `log-tail`：`logs` 可带 `lines`（读这段最后几行）和 `before`（读这个游标之前的几行），只发给报了它的 runner（老的 runner 用 `DisallowUnknownFields` 解码，不认识就拒绝）。从末尾读的页多回 `tail: true`、`from_cursor`（这页从哪开始）、`before_cursor`（再往前读用它；空就是这段的开头，`truncated` 说开头有没有被截掉）。一页是整行，最多 `limit` 字节；一行比一页还长时从能放下的地方开始，不切开一个字。
- 带 `lines` 又带 `cursor`：游标后面的放得下一页就回游标后面的（`from_cursor` 就是这个游标）；放不下就回最后几行（`from_cursor` 不一样，页面就整段换成它，不去拼中间缺的）。
- 从末尾读时，游标对不上现在这段（换了一段、或开头被 Docker 轮转掉了）一律报 `INVALID_LOG_CURSOR`，页面从末尾重读，不像从头读那样回到开头再给一遍。
- 游标的校验值改成“这段开头到游标处的前 64 字节”的摘要（原来是“现在这段的前 64 字节”，不到 64 字节的日志一长就变）：以前页面开着等服务打第一行，之后会误报“日志太长”并把第一行再拼一遍，现在不会了。老 runner 发的游标在偏移 64 字节以后和新的一样，换 runner 时开着的页面照常往下读。
- 应用：只有页面的接口能要 `tail`/`before`（`GET …/logs?tail=200&before=…`），放在 `Request` 不进 JSON 的字段上，Agent 工具的参数和请求体都要不到；工具的 logs 参数表、说明、返回都不变。runner 没报 `log-tail` 时应用忽略 `tail`，照以前从头回第一页（页里没有 `tail`），`before` 报 `INVALID_LOG_CURSOR`；应用每 30 秒重问一次能力清单。
- 页面（`useBuildOutput.ts` 的 `useOutput`、`OutputView.vue`、`LogsTab.vue`）：先要最后 200 行；回来的页说 `tail` 就照这个读，不说就和以前一样从头读完。往上滚到离顶部半屏以内（至少 240 像素）就要前 200 行，插在上面，看着的那行不动（自己算位置，浏览器的滚动锚点关掉了）。跟着最新输出时只在内容不满一屏时往前读。顶上一行写“加载更早的日志”“正在加载更早的日志…”“已经是这次运行的开头”（上一次运行写“上一次运行的开头”）、“更早的输出超出了保留的上限，没有留下来”或“更早的还有，页面上放不下了”，这一行各状态一样高。页面最多留 1.5 MB：跟着输出越过上限时，从开头按读来的页让掉，让掉的部分往上翻还能再读。查找只在读到的里找，没读完时搜索框下写“只在已加载的日志里找 · 全部加载”（全部加载每次要 2000 行，读到开头或 1.5 MB 为止）。复制和下载不变（下载仍从头读全）。
- 构建输出不改：一次构建分几步上下排在同一个框里，每步从第一行读、最多留 5 MB（头尾各一半），步骤结束就不长了；从末尾读要每一步各自往前读，是另一种界面。等用户要再做。

### 3.12 版本只给要用的留文件，其余只留记录（2026-12-05）

用户说：版本最多保留历史的一版，这是对的，但要记下全部历史版本号；除了能退回的那一版，其余只记很简单的元信息。定下的（都按推荐）：

- 留文件（文件清单、文件内容、构建结果、完整的服务说明）的：在用的、上一版（换版时自动记下，就是能退回的那一版）、最新的、等主人确认的版本之外最新的一版、正在换上的、等主人确认的（最多 10 个）。平时就是“在用 + 上一版”两版。另外正在被读的版本（换上、以它为准再存一版、导出、检出到工作区；以及改代码、Agent 提交、工作区存版时所基于的最新一版）在内存里钉住，读完放开。
- 其余版本挪进 `version_records`，只留：版本号（`version_labels`）、基于哪一版、来源、备注、内容校验值、文件数、大小、改了几个文件（新增 / 修改 / 删除）、类型（profile、版本、有没有构建步骤）、创建时间和谁、第一次启动成功的时间、换上的结果（去掉构建输出那一段和错误的细节）、什么时候只剩记录。文件清单跟着删，没有别的版本用的内容由 `collect` 清掉，构建结果由 `hold` 放掉。
- 什么时候清：存新版本时（在 `then` 之后，所以刚提交、等确认的版本算在内），以及“在用的 / 上一版 / 正在换上的”变了的时候（`update` 的同一个事务里）。启动时不清：发布的保全检查要“各库行数不变”。
- 全部版本号：列表从最新列到第 1 版。从这次起每一版至少有记录；这之前被删掉的老版本只剩版本号，列成“只记得版本号”。版本号仍然不重用。
- 存法：`version_records` 和 `version_labels` 一样在打开库时 `CREATE TABLE IF NOT EXISTS`，不算结构步骤，`units.db` 还是第 11 版。`versions` 里从此只有留文件的版本，原来“那一版已经不在了”的处理（比较改动当成没有底版、检出报 `base-unavailable`、导入提示和最新的比）都照旧生效。
- 留文件的里多了“等确认的之外最新的一版”，是为了撤回：没人可问时 Agent 的提交会被撤回、编号让出来（`withdraw`）。有了这一条，最新的、不等确认的那一版总留着文件，撤回后“最新”回到它，记录的编号都在它下面，新编号不会撞上记录（旧应用退回期间也一样）。
- 只留记录的版本：页面和 Agent 都看得到，不能换上、退回、看文件、比较、以它为准再存一版、导出、检出；接口报 `VERSION_RECORD_ONLY`（410，细节带 `version_label`、`kept`、`versions`：留文件的版本号）。底版只留记录的版本，版本页写“只留了记录，比不出具体改了哪些文件”，改了几个文件照记下的数说。
- 设置页“每个服务保留几个版本”（5–100）去掉，换成只读的一行“每个服务的版本：在用的和上一版留着文件，能退回；其余只留记录”。`/api/web-units/settings`、`POGO_WEB_UNITS_VERSIONS` 一起去掉；库里原来存的数字不删（退回旧应用时它还用）。
- Agent：`web_service` 的参数说明一字不改，固定开销不变。`versions` 的回答每一项多 `kept`（`files` / `record`），顶上多 `with_files`（留文件的全部版本号）和一句说明；`total` 是这个服务有过的全部版本数。点到只留记录的版本报 `VERSION_RECORD_ONLY`，带留文件的版本号。改了 Agent 读到的回答，上线前要用真模型走一遍。
- 退回旧版本（r97/r98）：不用降库；旧应用不认识 `version_records`，原样留着，只留记录的版本在它那里就是已经删掉的旧版本，原有处理照旧。旧应用照它自己的规矩（库里的版本数，默认 20）存、删版本；它删掉的版本，升回来以后只剩版本号。
- 2026-12-07 补（r99 上线前评审记下的四处，保留规则不变；同一天第二轮评审又改了几处，已写进下面各条）：
  - 两人从同一最新版 N 改（比如主人在面板、Agent 在工作区），先存的存成 N+1，N 就只剩记录。后存的照旧报 `VERSION_STALE`，原有字段都在：
    - 面板里改代码存版、以旧的一版为准再存（`Store.stale`）：N 已经没有文件可比，`changed` 为空；细节新加 `base_kept`（`record` / `name`），英文说明末尾加一句“只留记录，改了哪些文件说不出”。面板存版框说“vN 只留了记录，比不出具体改了哪些文件。”（只记得版本号的说“已经不在了”），不再说“改的不是同一些文件，可以接着存”。框里的两个版本号按拒绝里的 `base_label`、`latest_label` 叫，面板刷新、不再知道 N 叫什么以后也不会变成 vN.0.0。
    - 工作区（Agent 提交、面板工作区栏存版，`workspaceStale`）：工作副本的绑定记着 N 的整份文件清单（`workspace_copies.files`）。副本还在这个文件夹、还是从 N 开始的，`changed` 就用这份清单和最新版比出来（照旧最多列 `conflictFiles` 个，余数在 `omitted`），不加 `based_on_kept`，说明也不加那一句；对不上的（比如同一文件夹里另一场对话已经存过一版，绑定换成了那一版）才说比不出，细节叫 `based_on_kept`（和 `based_on` 一样改名）。说明在查过绑定以后才拼。对话里 Agent 那一步按 `based_on_kept`（没有就 `base_kept`）说上面那句话。
  - 导出框：点“导出”的那一版，等版本列表回来时已只留记录（或已经不在了），照旧改选在用的（没有就最新的），框里多一行“vN 只留了记录，导不出来，已改选 vM。”；换选别的版本后这一行不显示，再换回 vM 又会显示（vN 本身不在可选的里面）。
  - 文件页：地址里的版本只留记录（比如从它的一个文件退回来），版本列表回来之前请求它的文件被拒（410 `VERSION_RECORD_ONLY`），当作“没有这一版”，直接按原来的回落规则显示在用的（没有就最新的），不闪红色报错和“重试”；列表回来以后就按列表定，列表说它留着文件就再要一次它的文件。列表回来以后才被拒的（列表是文件删掉之前拿的，比如从选单里选了它）：重新要一次版本列表，选单里就没有它了，按回落规则显示在用的；重新要的列表还说它留着文件、或者没要到，照旧报错。重新要的时候面板自己也在要列表（服务一变面板就会再要，删掉文件时正好会变），就等面板那次的列表回来再定，中间不闪报错。被拒的是在用的那一版本身时照旧报错。
  - 版本页带“对比”打开（申请卡片的“看改动”）：比较被拒是 `VERSION_RECORD_ONLY`（这一版或对比的那一版只留记录）时，照常显示这一版（或它的记录页），改动处写“vN 只留了记录，比不出具体改了哪些文件。”（只记得版本号的写“已经不在了”）；比较的别的错误照旧整页报错。被拒的是对比的那一版时，整页都按拒绝里的 `version_label` 叫它（服务只知道在用、最新、上一版等几版叫什么，别的会被叫成 v7.0.0 这样）；比不出来时标题行只写这一版有几个文件，不写“和 vN 比”，免得读成比较的结果。
  - 还没做的（r100 评审记下，都不常见）：
    - 同一文件夹两场 Agent 对话都从 N 开始，先存的一场把绑定换到了 N+1、N 只剩记录：后一场照样说比不出，其实绑定的 `previous_files` 还记着 N 的文件，能比出来。要做的话 `binding()` 一起读 `previous_files`（用 `previous_digest` 校验，可能为空），`b.previousBase == base` 时用它比；`conflicts` 是相对 `b.files` 算的，这种情况要另想。
    - 地址同时指了一个只留记录的版本和其中一个文件（比如刷新正在看旧版本文件的页面）：文件那一栏先报 410，等文件页定下回落版本后再悄悄换成在用版本里同一路径的文件。
    - 工作区路径上 N 只留记录、绑定对得上时，最新版的文件清单会读两次（`workspaceStale` 一次、`describeCopy` 一次），只是多读一次。
  - Agent 读到的 `VERSION_STALE` 变了：英文说明末尾可能多那一句，细节多 `based_on_kept`（Agent 只走工作区那条路，读不到 `base_kept`），工作区里 N 只留记录时 `changed` 也照样列出。按本节“改了 Agent 读到的回答，上线前要用真模型走一遍”的规矩，上线前要用真模型走一遍；走不走由用户定，这次没有跑。

## 4. 接口

### 4.1 共用的类型（`webservice/types.go`）

新字段都带 `omitempty`：老的 runner 和老的网关都用 `DisallowUnknownFields` 解码记录，主进程只要不给老式的网站填这些字段，新主进程配老的 runner、网关仍然能用。`types_contract_test.go` 把老式网站的 JSON 和两个校验值钉住了（它们是容器的标签，变了就认不出已经在跑的容器）。类型已经在 `webservice/types.go` 和 `policy.go` 里，以代码为准。

```go
type Spec struct {
    // 现有：Name DisplayName ProjectRoot Profile StartArgv BuildArgv HealthPath LeaseSeconds
    Version  string      `json:"version,omitempty"`   // 类型的主版本，如 "17"
    Build    []BuildStep `json:"build,omitempty"`     // 多步构建；BuildArgv 等于只有一步
    Test     []BuildStep `json:"test,omitempty"`
    Artifact *ArtifactSpec `json:"artifact,omitempty"`
    Env      []EnvVar    `json:"env,omitempty"`       // 不含密钥
    Secrets  []string    `json:"secrets,omitempty"`   // 只有名字
    StartTimeoutSeconds int `json:"start_timeout_seconds,omitempty"`
}
type BuildStep struct {
    Toolchain string   `json:"toolchain"`             // "java" "go" "python" "node"
    Workdir   string   `json:"workdir,omitempty"`     // 相对项目根
    Argv      []string `json:"argv"`
    Report    string   `json:"report,omitempty"`      // 只在 Test 里用
}
type ArtifactSpec struct {
    Include []string `json:"include"`
    Entry   string   `json:"entry,omitempty"`
}
type EnvVar struct{ Name, Value string }

type RuntimeConfig struct {
    // 现有：InternalPort CPUs MemoryMiB
    PidsLimit int    `json:"pids_limit,omitempty"`
    Network   string `json:"network,omitempty"`       // "" 老布局；"loopback" 新布局
    Restart   string `json:"restart,omitempty"`       // "" 退出就算失败（今天的行为）；"on-failure" 监管脚本拉起
}

type Scope struct {
    // 现有：Owner Session Workspace
    Unit string `json:"-"`                            // 由主进程填；Session 是 "unit:<单元号>" 或原来的会话号
}

type Record struct {
    // 现有字段不变
    Unit     string       `json:"unit,omitempty"`      // 属于哪个服务单元；空 = 会话里的临时网站
    Artifact *ArtifactRef `json:"artifact,omitempty"`  // 这一代是从哪个构建结果起的
}
type ArtifactRef struct{ BuildID, Digest, Entry string }

type Launch struct {
    Record  Record            `json:"record"`
    Archive []byte            `json:"archive,omitempty"` // 没有构建结果时照旧
    Secrets map[string]string `json:"secrets,omitempty"` // runner 不落盘到自己的状态目录，只写进控制卷
}

type RuntimeStatus struct {
    // 现有字段不变
    Restarts   int    `json:"restarts,omitempty"`      // 监管脚本拉起过几次
    GaveUp     bool   `json:"gave_up,omitempty"`       // 连续起不来，已经不再试
    ExitReason string `json:"exit_reason,omitempty"`   // "oom" "exit" "signal"
    Usage      *Usage `json:"usage,omitempty"`         // CPU、内存、进程数
}
```

### 4.2 runner（`POST /v1/runner/…`，鉴权不变）

| 路径 | 入 | 出 |
|---|---|---|
| `capabilities` | — | `{profiles: [登记表的全部项，能不能用看每一项的 run、build、reason], features: [...], website_pool, build_limits, build_concurrency}` |
| `build-create` | `{build: BuildRequest}` | 整个 `Build`（`state` 可能直接是 `succeeded`）；同一个 `build_id` 再发一次返回现状 |
| `build-source/{id}` | `PUT`，`application/x-tar` 流 | `{files, bytes, digest}`；校验值和 `BuildRequest.SourceDigest` 不一样就拒绝 |
| `build-status` | `{build_id}` | `Build` |
| `build-logs` | `{build_id, step, cursor, limit}` | 现有的 `LogPage` |
| `build-reports` | `{build_id}` | 测试报告文件，合计不超过 5 MB |
| `build-cancel` | `{build_id}` | `Build` |
| `artifact-delete` | `{owner, digest}` | — |
| `artifact-list` | `{owner, cursor, limit}`（`owner` 为空是所有人的） | `{artifacts: [{owner, digest, bytes, files, created_at}], next}` |
| `start` `inspect` `stop` `renew` `logs` `delete-data` `preflight` `profiles` | 不变（`logs` 可带 `run: "previous"`，只发给报了 `log-runs` 的 runner，见 3.10；可带 `lines`、`before`，只发给报了 `log-tail` 的 runner，见 3.11） | `start` 认 `Record.Artifact` 和 `Launch.Secrets`；`inspect` 多回上面几个字段；`logs` 多回 `run`、`started_at`、`has_previous`，从末尾读的页多回 `tail`、`before_cursor` |

```go
type BuildRequest struct {
    BuildID, Owner, Scope, ServiceID string   // Scope 就是记录里的 Session；用来打标签、定缓存卷
    Purpose      string       // "artifact" | "test"
    Profile, Version string
    Steps        []BuildStep
    Artifact     *ArtifactSpec
    SourceDigest string
    Limits       BuildLimits  // CPUs MemoryMiB Seconds DiskMiB
}
type Build struct {
    BuildID, State string      // waiting-source queued running succeeded failed timed-out cancelled
    Reused   bool              // 复用了以前的结果
    Step     int               // 正在跑第几步
    Steps    []BuildStepState  // Name State ExitCode StartedAt FinishedAt LogBytes
    Artifact *ArtifactInfo     // Digest Bytes Files Entry
    Error    *Error            // 超了哪一项写在 Details 里
    Toolchains map[string]string // 工具链 → 镜像摘要
}
```

`features` 里的名字：`build`、`artifact-launch`、`loopback-network`、`secrets-file`、`restart-loop`、`usage`、`source-artifact`、`artifact-list`、`dependencies`；第五批再加 `artifact-content`（把一份结果流出来，给交付包用）和 `data-backup`（数据的备份和恢复，见 `types.go` 的 `DataBackuper`）。老 runner 没有 `capabilities`（404），主进程当作一个都没有，并沿用 `profiles`。

新的错误码：`BUILD_FAILED`、`BUILD_TIMEOUT`、`BUILD_LIMIT_EXCEEDED`（`Details.limit` = `memory` | `disk` | `time`）、`BUILD_NOT_FOUND`、`ARTIFACT_INVALID`、`NETWORK_POOL_EXHAUSTED`。

一期第一批做完后补的（2026-11-25，runner 线）：

- 回答了 `capabilities` 的 runner 认得 4.1 的全部字段。现在报的 `features` 是 `loopback-network`、`secrets-file`、`restart-loop`、`usage`；构建还没有，所有项的 `Build` 都是 false。带 `Record.Artifact` 的启动报 `ARTIFACT_INVALID`，带构建步骤又没有构建结果的报 `PROFILE_UNAVAILABLE`。
- 登记表文件用 `-profiles-file` 给：一个 JSON 数组，或 `{"profiles": [...]}`。多一个不认识的字段就不启动。文件不存在等于没有登记表，按 `-image`、`-node-image` 生成两项（版本写作 3.11 和 24）。`-image`、`-python` 仍然必填，runner 自己的小容器用它。镜像要带的标签写在 `webservice/registry.go` 顶上。
- 记录省略版本时，runner 取登记表里这个类型的第一项，不管它可不可用。所以主进程在一个类型有多项时，把版本钉进记录。
- `Runtime.PidsLimit` 为 0 时用这一项的 `default_pids`，没有就是 128。
- 服务自己的环境变量只给程序，不进容器的环境（容器的环境也是 root 监管脚本和管理员 exec 的环境）。`HOST`、`PORT`、`POGO_DATA_DIR` 和 `port_env` 里的名字不许设。
- 密钥写在控制卷里只有 root 能读的 `secrets.json`，监管脚本每次启动时交给程序。取日志时把密钥的各种写法遮住；读不到要遮的值就不给日志。
- `inspect` 的 `Running` 指程序在不在跑：两次拉起之间、放弃以后、租期过了都是 false。拉起的间隔是 1、2、4、8 秒；10 分钟内第 5 次退出就放弃（`GaveUp`），容器留着等主进程来停。`Restarts` 只数失败后的拉起。
- 新布局：每个服务从网段里拿一个 /29，网站的地址固定是第 3 个，网关从后半段拿；建网络时写明不开 IPv6，接网关之前再核对一遍布局。
- 用到新字段的服务，启动记录存成 `<名字>.service.json`，老 runner 不读它；老式网站仍是 `.launch.json`。

一期第二批做完后补的（2026-11-25，runner 线）：

- `features` 多了 `build`、`artifact-launch`。`capabilities` 带 `build_limits`：一次构建不写上限时用的那一组，默认 2 核、2048 MiB、600 秒、4096 MiB。登记表每一项的 `build` 如实报：构建镜像在、架构对、写了 `build_commands`，给了 `-dependencies-volume` 的话那个卷也要在。能跑但不能构建的，`reason` 写 `cannot build: …`。
- 状态依次是 `waiting-source`、`queued`（源码收完且校验值对上）、`running`，然后以 `succeeded`、`failed`、`timed-out`、`cancelled` 之一结束。同样的源码、步骤、收什么、工具链镜像以前在这个服务里成功过而且结果还在，`build-create` 直接答 `succeeded`、`reused: true`，不用发源码。
- `build-source` 失败时构建仍在等源码，可以重发；从 `build-create` 那一刻起 30 分钟没等到就失败（正在收的时候不算）。同时收源码最多 4 份。
- `build-cancel`：没开始的立刻取消；在跑的停掉容器，最多等 10 秒。答 `succeeded` 就是没赶上，结果已经留着。
- 构建结束时它的容器已经全部不在了。
- runner 重启：在跑的构建以 `BUILD_FAILED`（可重试，`details.reason: runner-restarted`）结束；排队的接着排；等源码的接着等。
- 请求里的上限写 0 的项用 runner 的默认。runner 只按绝对范围检查（最多 64 核、256 GiB、24 小时、1 TiB），不拿自己的默认值当上限：给多少由主进程按管理员的设置夹住。
- 步骤：`toolchain` 是类型名去掉 `-web`；`argv[0]` 要在登记表那一项的 `build_commands` 里；每一步的容器是 UID 1000、只读根目录、没有网络、512 个进程。
- `include`、`entry`、`report` 的写法：`*`、`?` 不跨 `/`，`**` 是任意多层目录；`include` 里写的是目录名就收整个目录。链接和特殊文件不收，在最后一步的日志末尾写明漏了几个。
- 结果的校验值是它的清单（收下的目录的名字，和每个文件的路径、大小、SHA-256、能不能执行）的 SHA-256。同一个账号里内容相同的结果只存一份，`artifact-delete` 删的是这份内容。
- 从结果启动：按“账号 + 校验值”找结果，用一个小容器拷进这一代的工作卷，逐个文件核对；`{{ARTIFACT}}` 是 `/workspace/<entry>`。结果比运行时的存储上限（默认 1 GiB）还大就拒绝。
- 测试不复用、不收结果；报告合计最多 5 MB、2000 个文件。
- 日志每步留头 2.5 MB、尾 2.5 MB；`pogo: ` 开头的行是 runner 写的。
- 记录和日志每个服务留最近 50 次、最多 90 天、合计 1 GiB。结果不随记录删，只由 `artifact-delete` 删。
- `delete-data` 连这个服务的构建缓存和构建记录一起删，在跑的构建会被取消；结果不删。
- 新布局的服务，接网关之前核对网关容器的启动参数里有同一个 `-website-pool`：没有就报 `FEATURE_UNAVAILABLE`，什么都不建；网关重建后不满足就不接回去。参数是从容器的启动参数里读的，所以网关容器的入口要是 `pogo-web-gateway` 自己，不能再包一层 shell。

### 4.3 网关（管理口，Unix socket）

- 新参数 `-website-pool`。
- 管理口多一个 `capabilities`：`{website_pool, drops_website_peers: true}`。老网关没有这个动作，主进程当作 `false`。
- `-website-pool` 要是一个私有 IPv4 网段、规范写法（`10.213.0.1/16` 这种带主机位的拒绝），不能包住主站上游、`-main-hosts`、`-public-origin`、`-preview-origin` 里写死的地址，否则不启动。老网关不认这个参数，会直接退出。
- 两个对外监听在接受连接之后、读任何内容之前就断开网段里的对端，用的是复位。日志只写地址和条数，每分钟最多一行。
- `drops_website_peers` 报的是事实：真的包住了监听才是 `true`。
- 记录的 `runtime.network` 是 `loopback` 时，上游必须在网段里，否则 `INVALID_ROUTE`；不认识的值也拒绝。
- 老网关对 `capabilities` 的答复是 `INVALID_REQUEST`，没有副作用。
- 其余不变。给 MCP 用的内部转发、可配的等待时间放在最后一期。

### 4.4 主进程给页面的接口

前缀 `/api/web-units`，都按登录账号过滤；`agent` 参数只列挂在这个 Agent 上的。

| 做什么 | 接口 |
|---|---|
| 列表、详情 | `GET /api/web-units?agent=…`、`GET /api/web-units/{id}` |
| 新建（骨架） | `POST /api/web-units` `{name, profile, version, agent}` |
| 导入 | `POST /api/web-units/import`（zip）→ 检查结果和一个凭据；`POST /api/web-units/import/{token}/confirm` `{mode: new|update, name, start, health}` |
| 导出 | `GET /api/web-units/{id}/export?kind=source|delivery&version=N` |
| 启动、停止、重启 | `POST /api/web-units/{id}/{action}` |
| 配置 | `GET/PATCH /api/web-units/{id}/config`；密钥 `PUT /api/web-units/{id}/secrets/{name}`，只写不读 |
| 版本 | `GET …/versions`、`GET …/versions/{n}`、`GET …/versions/{n}/files`、`GET …/versions/{n}/diff?base=M`、`POST …/versions`（面板里改了文件存成新的一版）、`POST …/versions/{n}/activate`（换上或退回） |
| 构建 | `GET …/builds/{id}`、`GET …/builds/{id}/logs?step=&cursor=`、`POST …/builds/{id}/cancel` |
| 换版申请 | `GET …/requests`、`POST …/requests/{rid}/{accept|decline}` |
| 日志、用量 | `GET …/logs?start=current|previous&cursor=`（`previous` 是上一段运行，见 3.10；`tail=200` 读最后几行、再带 `before=<before_cursor>` 读之前的，见 3.11）、`GET …/usage`；会话网站是 `GET /api/sessions/{sid}/web-services/{id}/logs?previous=true`（同样认 `tail`、`before`） |
| 数据 | `POST …/data/backup`、`GET …/data/backups/{bid}`、`POST …/data/restore` |
| 留下来 | `POST /api/sessions/{sid}/web-services/{serviceID}/keep` → 新的单元 |
| 删除 | `DELETE /api/web-units/{id}` |
| 管理员 | `GET/PUT /api/web-services/settings`（现有，扩充）、`GET /api/web-services/capabilities`、`GET/POST /api/web-services/approvals` |

状态变化沿用现在的推送（`ManagedWebServiceChanged`），多带单元号。现有的 `/api/sessions/{sid}/web-services…` 不变。

一期第一批已经有的（2026-11-25，主进程线）：

- `GET /api/web-services/capabilities`（管理员）：`{profiles, features, negotiated, loopback, loopback_reason, website_pool, build_limits, notes}`。`profiles` 是 runner 报的全部项，`run` 为真的才能用，不能用的带 `reason`。
- `GET/PUT /api/sessions/{sid}/web-services/{serviceID}/config`：一个网站自己的 CPU、内存、进程数、启动等待。`PUT` 是四项一起替换，0 表示不设；只重启这一个。
- `GET /api/web-services/settings` 的 `state` 多了 `limits`（六个上限，已填默认值）和 `usage.services`；六个 `max_*` 只有管理员明确设过才出现在 `settings` 里。
- 留下来以后，这个服务不再出现在会话的列表里；推送里的记录多一个 `unit`。常驻服务没有会话，它的状态变化要用 `Manager.Subscribe` 听（单元线接）。
- 新的错误码：`FEATURE_UNAVAILABLE`（要用新字段但 runner 或网关是老的）、`BUILD_UNAVAILABLE`、`SECRETS_UNAVAILABLE`、`SERVICE_RESTARTING`（在自己恢复，不算失败）、`SERVICE_RESTART_GAVE_UP`、`SERVICE_OUT_OF_MEMORY`、`INVALID_ROUTE`；`QUOTA_EXCEEDED` 多一种 `scope: "services"`。
- `webservice` 包里给别的线用的入口（`Capabilities`、`ServiceConfig`、`SetServiceConfig`、`SetSecretSource`、`AdoptService`、`Subscribe`、`Runtime`，以及常驻服务的 `Scope` 怎么填）见 `webservice/manager.go` 和 `policy.go` 里各自的注释。

一期第二批主进程已经有的（2026-11-25）。都是 Go 方法，在 `webservice/manager_builds.go`，还没有 HTTP 路由：

- 带构建步骤的服务，`start` 和 `restart` 由一条“构建记录”来做，回执和 `status` 的回执多一个 `build` 对象。服务记录照旧只说正在跑的那一代：第一次启动时是 `state: preparing`、`phase: build`；给在跑的服务换版时，记录一直是原来那一代的 `ready`，到停旧起新才变。
- `build.state` 依次是 `preparing`（取源码）、`queued`、`building`、`testing`、`activating`（停旧起新），然后以 `succeeded`、`failed`、`timed-out`、`cancelled` 之一结束。
- `build.steps` 一步一行，`kind` 是 `source`、`build`、`test`、`start`，正好是 52 号稿要的那几行。没成功时有 `error`（`details.step` 指向出错的那一步）和 `excerpt`（那一步输出的最后几行）；测试结果在 `tests`；退回了有 `rollback`。
- 入口：`Deploy`（构建并换上）、`ActivateResult`（不构建，换上还留着的结果）、`Build`（只构建或只测试，不动任何服务）、`BuildRun`、`BuildRuns`、`BuildRunLogs`（按游标取日志，`step` 是 `build.steps` 的下标）、`CancelBuildRun`（开始停旧起新之前都能取消）、`SubscribeBuildRuns`、`HoldResults`、`Results`。
- 新的错误码：`TESTS_FAILED`、`BUILD_NOT_CANCELLABLE`、`START_INTERRUPTED`、`SOURCE_CHANGED`（源码边发边改）；`QUOTA_EXCEEDED` 的 `scope: "total"` 现在也会报给常驻服务。runner 的 `BUILD_FAILED`、`BUILD_TIMEOUT`、`BUILD_LIMIT_EXCEEDED`、`ARTIFACT_INVALID`、`BUILD_NOT_FOUND`、`RUNNER_CAPACITY` 原样带出来。
- 工具 `web_service` 没有变：`start` 仍然不收 `build`、`test`、`artifact`，会话里的 Agent 现在走不到构建，走得到的只有 Go 调用方（单元线）。
- 单元的 scope 不带 `Workspace` 时，`stop`、`renew`、`open`、`revoke` 和 `ActivateResult` 可以直接调（它们不读源码）。

一期第三批主进程已经有的（2026-11-25）：

- 设置的 `state` 多了 `build_limits`（下一个构建实际会用的四个数，runner 不会构建的平台没有这一项）、`limits.max_builds_per_user`；`settings` 里可以有 `max_builds_per_user` 和 `build_cpus`、`build_memory_mib`、`build_seconds`、`build_disk_mib`，管理员明确设过才出现。
- `POST /api/web-services/settings/preview`（管理员，正文同保存）：只算不存，回 `restarts`（保存会立刻重启的会话网站）和 `over_limit`（被这次调低的上限碰到的服务）。预览和保存用同一段代码算。
- `GET …/web-services/{serviceID}/builds`、`…/builds/{buildID}`、`…/builds/{buildID}/logs?step=&cursor=&limit_bytes=`、`POST …/builds/{buildID}/cancel`：会话里的网站自己的构建。一条构建只能在它所属的服务下面读。
- 推送 `web_service_build_changed`：事件的 `web_service` 是 `{"service_id", "build"}`，只在看的人会看到不一样时发，一步的输出变长不发。常驻服务的由单元线用同一个事件发给开着的会话。
- 每个账号没结束的构建默认最多 4 个（`max_builds_per_user`），超了是 `QUOTA_EXCEEDED`、`scope: "builds"`、可重试。
- 取消构建时看 runner 的回答：没赶上而且成功的，结果登记下来按规矩删；结局不知道的记进 `services.json` 的 `abandoned`，每轮维护再问，最多一天。

单元线已经有的（2026-11-26）：4.4 表里的列表、详情、新建、导入（两步，另有 `DELETE …/import/{token}`）、导出源码包、启动、停止、重启、`open`、配置、密钥、版本（列表、单版、文件、差异、面板里改文件、换上或退回）、日志、用量、留下来、删除。构建、换版申请、数据备份、交付包还没有路由。删 Agent 后单元留着；群聊里的网站不能留下来。

runner 第四批（2026-11-26）：零个步骤的 `artifact` 构建（`source-artifact`）、`artifact-list`、`build_concurrency`。

换版申请（单元线第二批第二部分，2026-11-26）：

- `GET /api/web-units/{id}/requests[?state=]`、`POST …/requests/{rid}/accept`、`…/decline`（可带 `{"reason"}`）→ 整个单元另带 `request`。改动一律和正在用的那一版比。一个服务最多 10 个没定的申请。
- 单元多 `pending_requests`、`previous_version`，配置多 `swap_when_tested`（默认关；测试正好是存下来的这份源码、至少过了一个、一个没过的都没有、清单没改，才自动换上）。
- 对话里的卡是 `web-service-swap` 的普通确认卡；卡和面板点哪边都行，另一边跟着消失。

单元线第二批第一部分、主进程第四批（2026-11-26）：

- `GET /api/web-units?detached=1`：主人够得着的 Agent 里没有一个显示它的单元（删 Agent 以后留下的）；`PATCH /api/web-units/{id}` `{agent}` 挂到另一个。
- `GET …/{id}/builds`、`…/builds/{buildID}`、`…/logs?step=&cursor=&limit_bytes=`、`POST …/cancel`；每条多一个 `service_version`，版本多一个 `build_id`。
- 换上一个还留着结果的版本不构建、不读源码；结果丢了就重新构建，同一次请求里完成。
- 删账号时先停服务、删服务，再删它的单元（源码、密钥、没确认的包）；停不下来就一个都不动。
- 设置的 `state` 和 `capabilities` 多一个只读的 `build_concurrency`。
- 面板里还有：`POST …/{id}/open`（访问地址）、`DELETE …/import/{token}`（放弃一次导入）、`POST …/versions` 的正文是 `{base, files: [{path, content|delete}], note}`。

依赖代理（2026-11-26，`cmd/pogo-web-deps`、`internal/webdeps`，类型在 `webdeps/types.go`），都只有管理员能调，前缀 `/api/web-services/dependencies`：

- `GET`（四类仓库和缓存）、`PUT …/repositories/{kind}`、`POST …/repositories/{kind}/test`、`GET …/problems`、`GET …/cache/export?kind=`、`POST …/cache/import`（正文是那个 tar）、`POST …/cache/clean`。
- 没配代理是 503 `FEATURE_DISABLED`，连不上是 503 `DEPENDENCIES_UNAVAILABLE`。账号只进不出；换了协议、主机、端口而没重填账号是 409 `ACCOUNT_FOR_ANOTHER_ADDRESS`。
- 主进程和代理只靠一个私有卷里的 Unix 套接字说话（`POGO_WEB_SERVICE_DEPS_URL`、`POGO_WEB_SERVICE_DEPS_TOKEN_FILE`），不配就和现在一样。

### 4.5 新旧混用和退回

- 新主进程 + 老 runner、老网关：没有 `capabilities`，新功能全部藏起来，老的两种类型照常。只要 runner 和网关有一个是老的，就不能发出带新字段的记录（包括“属于哪个服务单元”），所以服务单元也要等两边都是新的才开。
- 新 runner、新网关 + 老主进程：新字段都不出现，行为和现在一样。
- 退回到老主进程以后：带新字段的服务不归老主进程管，暂时不能重启、不能换版，可能访问不了；数据不丢，升回来以后不用人手处理就恢复。要做到这一条，带新字段的记录不能放在老主进程会改写的 `registry.json` 里（老主进程读它时会丢掉不认识的字段，再写回去就没了，容器的标签也就对不上了）。主进程这条线定具体放哪，单独存一个文件是首选。这一条要写进发布说明。
- 这次上线要换网关和 runner 的镜像、加工具链镜像和依赖代理，不是只换主进程。升级和退回的步骤单独排练（现在的本机发布流程只换主进程）。

一期第一批做完后定下的（2026-11-25）：

- 主进程把“当前记录用到任何新字段”的服务连同它的历史存在 `services.json`（和 `registry.json` 同目录，0600）。每个服务自己的设置、策略里的六个新上限也在里面。没用新功能的部署不会有这个文件，`registry.json` 和 r79 写出来的逐字节相同。
- 哪些算用到新字段：常驻服务；带版本、环境变量、密钥名、启动等待、进程数上限的；以及两边都支持新布局以后新启动或重启的任何网站。
- 退回老主进程：它不认识也不碰 `services.json`，这些服务看不到、管不了，容器和数据不会被删。升回来照平常“重新接管”的流程恢复。退回期间不要删 `services.json`；备份 `registry.json` 的地方要一起备份它。
- runner 那边同理：新式服务的启动记录在 `.service.json`，r79 的 runner 不读，老网站照管；升回来自动接手。
- **退回或改网段的次序**：先停掉所有用新布局的服务，再去掉 `-website-pool` 或换回老网关镜像。runner 会把重建过的网关自动接回正在跑的网站网络，不先停的话，没有过滤的服务就能经老网关连到主站。第二批 runner 要加一道保险：接网关之前核对网关容器的启动参数里有同一个 `-website-pool`，没有就不接。
- 换了网段以后，老网段上的服务照跑，但网关重建后不会再接上去，要重启这个服务。新布局的一代连续三轮被网关以 `INVALID_ROUTE` 拒绝时，主进程停掉它并写明原因。
- 平台失去协商（runner 或网关被换成老的）以后，带新字段的服务不再被重启，在跑的一代留着不动；`restart` 报 `FEATURE_UNAVAILABLE`。
- 不要从 `c36a03dfe` 到这次合并之间的 main 打网关镜像：那一段认识 `network` 字段却不核对、也不断开。
- 实测过的组合（本机，隔离的测试环境）：新主进程配线上那一版的网关和 runner，老式 Python、Node 网站启动、重启、数据都正常，带新字段的启动报 `FEATURE_UNAVAILABLE`，不出现 `services.json`；再原地换上新网关和 runner，网站不重启、地址不变。

第二批主进程做完后补充（2026-11-25）：

- 构建记录一条一个文件，在主进程私有目录的 `builds/` 下（`bld_<32 位十六进制>.json`，0600），不进 `registry.json`，也不进 `services.json`。没有任何构建的部署不会有这个目录。
- `services.json` 多三样：每个服务最新两个通过过健康检查的结果（`releases`）、调用方托住的结果（`held`）、runner 上现有的结果（`artifacts`）。`registry.json` 仍然和 r79 写的一样。
- 第三批又多一样：结局不明的构建（`abandoned`）；策略的新字段也在 `services.json` 的 `policy` 里。老式的设置页保存一次，新字段全部回到“不设”。
- 主进程重启时正好有人在构建：源码已经交给 runner 的，接着问，构建完照常换上；没交完的，换一个编号重发；正在停旧起新的接着做，不会多建一代。
- 退回老主进程：它不读 `builds/`，带构建结果的服务它看不到。升回来以后记录、结果、构建记录都在。
- runner 重启：在跑的构建以 `BUILD_FAILED`（可重试）结束，旧的一代照常跑。runner 连续十分钟问不到，这次构建记为 `RUNNER_UNAVAILABLE`。
- 这一批合并后重新实测过：新主进程配线上那一版的网关和 runner，结果和上面那一条一样；老式网站的快照和合并前逐字节相同。

第二批 runner 做完后补充（2026-11-25）：

- runner 的状态目录多了 `builds/` 和 `artifacts/`，要和原来的一起备份。Docker 里多了名字带 `-build-…-src`、`-tmp`、`-out` 和 `-cache-…` 的卷。
- 结果就在 `-out` 卷里，平时没有容器用着它。所以在装了新 runner 的机器上不要跑 `docker volume prune -a`：会把结果删掉。删了以后是 `ARTIFACT_INVALID`，重新构建就好，正在跑的服务不受影响。
- 登记表里要能构建的项要写 `build_image`（钉摘要，本机要有）和 `build_commands`。
- 新参数都可以不写：`-build-concurrency`、`-build-cpus`、`-build-memory-mib`、`-build-seconds`、`-build-disk-mib`、`-build-cache-mib`、`-build-source-mib`、`-build-source-files`、`-dependencies-volume`。老 runner 不认这些参数，退回老镜像时要一起拿掉。
- 构建的步骤用 Docker 的 `--init`，宿主要有 `docker-init`。
- 三版 runner 来回换实测过（线上那一版、第一批、这一版）：老式网站、新式服务、从结果启动的服务都不重启，半截的构建收场，结果还能用。老 runner 不认识也不碰 `builds/`、`artifacts/` 和构建的卷。

镜像与部署线做完后补充（2026-11-26）：

- 升级和退回照 `w_deploy/managed-web/WEB_SERVICES_UPGRADE.md`，排练脚本是同目录的 `rehearse.py`（75 项，本机 arm64 全过）。
- compose 里的新参数只有设了对应变量才有，所以老镜像配新 compose 文件照常能起；设了变量就只能配新镜像，预检按镜像标签 `io.pogo.web.options` 拦。给网关或 runner 加新参数的线，要在 `pogo/Dockerfile` 那一行标签里加上名字（有测试核对）。
- 合进 main 以后，不带 `--no-deps` 的 `compose up` 会把网关和 runner 重建一次（定义变了，镜像不变）。
- 登记表由 `w_deploy/managed-web/profile_registry.py` 按本机镜像写出来；JDK 21 用 Debian 13 的 `openjdk-21-jdk-headless`。
- 退回以后，升级后重启过的老式网站要停再同名启动，数据在、地址会变。管理员还没有“停掉用新网络的服务”的入口。
- 单元的存储在应用数据的 `.pogo/web-units/`（`POGO_WEB_UNITS_DIR` 可改）：元数据 `units.db`，文件内容按 SHA-256 存在 `objects/`。密钥的值用 AES-256-GCM 逐个加密、绑定账号和单元和名字，钥匙是 registry 卷里的 `unit-secrets.key`，两处要一起备份（备份 `.pogo/web-units/` 时主进程要停着，整个目录一起拷）。每个账号的源码总量默认最多 10 GiB。

运行日志分段做完后补充（2026-12-04，见 3.10）：

- 要换应用和 runner 两个镜像（监管脚本打在 runner 里）；网关不动；库结构不变。
- 新应用 + 老 runner：runner 不报 `log-runs`，工具参数表不变，“上一段”退回成上一代，和以前一样。老应用 + 新 runner：当前这段只是这一段，老页面看不到上一段。
- 退回老 runner：新写的 `.log.json` 它照样读（多出的 `runs` 不认、不报错，整份算一代的日志），`status.json` 多出的 `starts` 也不认、不报错；更早那几代的日志已经删了，老页面看那几代会说日志不可用。没有要手动处理的东西。
- 升级时正在跑的服务用的还是老监管脚本，要到下一次启动（重启或上新版）才开始分段，在那之前整份算一段。

日志从末尾读做完后补充（2026-12-05，见 3.11）：

- 要换应用和 runner 两个镜像（读法在 runner 里）；网关不动；库结构不变；正在跑的服务不用重启。
- 新应用 + 老 runner：runner 不报 `log-tail`，页面和以前一样从头读完。老应用 + 新 runner：老应用不带 `lines`，runner 照以前回。runner 换回老的以后，应用最多 30 秒内还会发 `lines`，这期间日志栏报错、自己重试，之后从头读。
- 退回老应用或老 runner：没有存下来的东西要处理（只改了读法）。

### 4.6 一期第一批定下的默认值

- 每个服务的上限默认：2 核、2048 MiB、512 个进程、启动等待 300 秒；每个账号最多 10 个常驻服务；常驻服务默认不过期，管理员可以设最长多久。
- 进程数上限默认是 512，不是 55 号稿上画的 256：Java 的默认是 384，上限不能比默认小。界面按 512 做。
- 进程数和启动等待的“全局默认值”先不做成管理员可配：进程数用类型的默认值，启动等待是 60 秒。
- 改平台默认值不会自动重启常驻服务，下次启动才用新值；会话里的网站仍像现在一样自动重启。
- 常驻服务在跑的时候计入平台总数 `max_total`（保护这台机器的是总数）；“每个会话”“每个账号”的网站名额不占。第二批主进程做。
- 协商成功以后，`web_service` 工具的参数表多三项（`version`、`env`、`start_timeout_seconds`）；没协商时参数表和整段说明一个字都不变。所以只换主进程的发布不影响模型看到的内容；换上新网关和 runner 之前，要用真模型走一遍。

### 4.7 一期第二批（主进程）定下的规矩

换版和退回：

- 构建或测试没过，什么都不停，旧的照常跑。构建好了才停旧的、起新的；地址、数据、到期时间都不变。
- 新的一代没起来，就停掉它，用这个服务“最新的、通过过健康检查的结果”连同它当时的清单再起一代。CPU、内存这些用现在的设置。原因记在三处：失败那一代的历史、操作的结果、构建记录的 `rollback`。
- 一代从来没通过过健康检查、又退出过两次，就当没起来，不等监管脚本试满五次（第五批）。只用在有上一版可退的换版和从没跑起来过的第一次启动；通过过的、把这一版原样重启的，照旧 10 分钟内五次。
- 三种情形不退回：正在跑的版本原样重启却起不来（不退到更老的版本，那样会悄悄换掉用户选的版本）；第一版就起不来；上一代是直接跑源码、没有构建结果的。
- 没有构建步骤的会话网站换版失败时，主进程不留源码，退不了：停在 `failed`，要人再换回上一版。没有构建步骤的常驻服务从第四批起也有结果，按同一套规矩自动退回。
- 从来没有构建结果的老式网站不受影响，重启失败和以前一样。

构建结果留多久：

- 留着的：正在跑的那一代用的；每个服务最新的两个通过过健康检查的；调用方用 `HoldResults` 托住的；还没结束的构建的；“只构建、没换上”的最近一次（留一天）。
- 其余的在下一轮维护（每分钟）从 runner 删掉。服务删了，它的结果全删。
- 一个账号还有构建没结束时，这一轮不删它的任何结果。

其它：

- 管理员改平台默认值时，正在构建新版的服务不被重启，新的一代会用新值。
- runner 没有空位（`RUNNER_CAPACITY`）时主进程不排队，这次构建直接失败、可重试。
- 常驻服务不带源码的 `restart`：用现在这份结果原样再起一代，不读源码。
- 单元托着的结果：最近 5 版、正在用的和上一次在用的（第二批第二部分改；现在是 20 版）。换上更老的版本要重新构建。
- 换上还留着的结果不要求这个类型现在能构建（第五批）：工具链镜像被拿掉以后也能退回。

第四批定的（2026-11-25，方案在主进程线的交接里）：

- 没有构建步骤的常驻服务也有结果：主进程照样下一次构建，步骤数是 0，runner 收到源码就收文件、存成结果，收的时候做今天“从快照启动”会做的检查。大小上限沿用网站的（50 MiB、5000 个文件），会话里的网站不走这条路。特性名 `source-artifact`。
- 主进程用 `artifact-list` 对账 runner 上的结果：没有任何引用、又超过一天的先登记再按规矩删，不直接删；runner 没有了的从表里去掉。
- 工具的新动作 `checkout`、`build`、`test`、`builds`、`cancel_build`、`propose`：构建步骤、测试步骤、收哪些文件只认清单文件 `pogo-web.json`；`build`、`test` 默认等到结束，最多 `wait_seconds`（默认 120，最多 600）；`propose` 不强制先测。对话的适用范围见第 3.7 节，改了工具说明要用真模型走一遍。
- 构建用多少 CPU、内存、时间、磁盘：管理员设了用管理员的，没设用 runner 报的那一组；超过绝对范围（64 核、256 GiB、24 小时、1 TiB）的保存时拒绝。runner 的 `-build-*` 只是默认值，不是上限；界面的下拉只给到 8 核、16 GiB、60 分钟、32 GiB。

原来排在第二批收尾和第三批要改的，都已做完（2026-11-26 核对）：

- 第三批给工具加取日志、取消这些动作时，`Request` 要加 `build_id` 和 `step`（`types.go`，统筹改）。
- 主进程放弃了的构建（runner 十分钟问不到）如果后来在 runner 上构建完了，会留下一个没人登记的结果。第三批给 runner 加“列出某个账号的结果”，主进程对账：没有任何引用、又超过一天的删掉。runner 自己不按“多久没人用”删，它不知道哪些版本还要退回。

## 5. 分工

每条线一个会话，各自从 main 开分支；下面是各线能改的文件，别的线的文件不动。`webservice/types.go` 是接口，只由统筹改。

| 线 | 管什么 | 文件 |
|---|---|---|
| runner | 登记表、网段分配、新布局的网络、构建任务、从结果启动、密钥文件、监管脚本（重启、用量、内存被杀） | `webservice/docker_runner*.go`、新的 `webservice/registry.go` `netpool.go` `build*.go`、`webservice/runner_rpc.go`、`cmd/pogo-web-runner` |
| 网关 | 断开服务网段来的连接、`capabilities` | `internal/webgateway`、`cmd/pogo-web-gateway` |
| 主进程 | 能力协商、模板、每个服务的资源和环境变量、换版与自动退回、构建的编排、工具的新动作和说明 | `webservice/manager.go` `manager_*.go` `policy.go` `snapshot.go`、`tools/web_service.go`、`web/web_services.go`、`agent/prompt.go` 里这个工具的部分 |
| 单元 | 单元和版本的存储、服务包的导入导出、`/api/web-units` | 新的 `pogo/webunit`、新的 `web/web_units*.go` |
| 镜像与部署 | 工具链镜像和 Java 运行镜像、依赖代理的镜像、compose、预检、离线包、升级和退回的步骤 | `Dockerfile`、`w_deploy/managed-web`、打包脚本 |
| 界面 | 49 到 56 号稿 | `web/ui/src` 里新的组件、`DockArea.vue`、语言包 |
| 验收 | 五个样例项目、把验收表写成能跑的脚本、安全探测 | 新的 `pogo/scripts/web-services/`、`pogo/testdata/web-services/` |

先后：

1. 统筹把 4.1 的类型提交进 main。
2. 第一批同时开：runner（登记表、网络、从结果启动、密钥、监管脚本）、网关、主进程（能力协商、模板、资源和环境变量）、镜像、验收（先写会失败的脚本）、单元（存储和服务包，先接现有的两种类型）、界面（列表和单个服务，先接现有的两种类型）。
3. 第二批：runner 的构建任务（先 Go，再 Java，没有网）；主进程的构建编排和换版退回。
4. 第三批：依赖代理和缓存；Python、JS 装依赖；工具的新动作；界面的版本、构建、确认卡。
5. 最后一期：网站当 MCP 来源、出站白名单。

进度：

- 2026-11-25：第一批里的 runner、网关、主进程、验收四条线做完并合进 main。合并前在合并后的代码上跑过：相关包的单元测试、Linux 带 `-race`、runner 的真实 Docker 测试 12 组、验收脚本 A9–A13 和 B4（要整套产品环境的几项跳过）、新主进程配线上版网关和 runner 的混用检查、Go 全量（Mac 上 `internal/webgateway` 有三条因为套接字路径太长本来就不过，Linux 上是过的）。这一批没有改前端文件，前端的检查和 e2e 没有重跑。
- 接着开：镜像与部署、单元、第二批的 runner（构建任务）和主进程（构建编排、换版退回）。界面等单元的接口出来再开。
- 2026-11-25 晚：第二批的主进程（常驻服务计入总数、构建的编排、换版与自动退回、测试报告）合进 main。合并前在合并后的代码上跑过：`webservice`、`tools`、网关和验收用的命令的单元测试，`web` 整包，Linux 带 `-race`，新主进程配线上版网关和 runner 的混用检查 14 项，老式网站的快照和合并前逐字节相同。它的测试用的都是假 runner：真的构建要等 runner 第二批合进来以后再验（runner 的真实 Docker 测试、验收脚本 A1–A8 和 A14、两边真实代码的联合测试）。
- 同一天开了单元、镜像与部署两条线。
- 2026-11-25 深夜：第二批的 runner（接网关前的核对、构建任务、从结果启动）合进 main。合并前在合并后的代码上跑过，都过：相关包的单元测试和根包，`web` 整包，Linux 带 `-race`，runner 的真实 Docker 测试 41 个子项（Go 和 Maven 的构建、超限、取消、复用，以及主进程和 runner 两边真实代码的联合测试），验收脚本 A2、A4、A6–A14 和 B4 共 12 条（要整套产品环境的几项跳过），新主进程配线上版网关和 runner 的混用检查 14 项。
- 两条联合测试进了仓库：`webservice/seam_test.go`（假 Docker）和 `seam_it_test.go`（真 Docker，`-tags dockerit`）。以后改源码流、校验值、构建的回报，这两条要一直过。合并时把一条机器忙时会失败的测试改稳了（量磁盘的那条，读到的是文件还没写完时的读数）。
- 验收脚本下载的样例依赖放在 `.localagent/accept-cache/`（`ACCEPT_CACHE` 指过去，约 160 MB）。它是测试要用的东西，清理时留着，否则重跑构建测试要再联网。
- 2026-11-26 凌晨：runner 第三批（校验值两种写法、网关参数表有测试钉住）、主进程第三批（构建数上限、管理员可配的构建上限、保存前的预览、会话里看构建、校验值带执行位、结局不明的构建会再问）、镜像与部署合进 main。合并后的代码上都过：单元测试和根包、`web` 整包、Linux `-race`、真实 Docker 测试（含两边联合测试）、混用检查 14 项、部署脚本的单元测试 170 项。真实 Docker 测试的名字和网段能用 `POGO_IT_PREFIX`、`POGO_IT_NET` 换，几条线可以同时跑。
- 2026-11-26 凌晨（续）：设置页、单元第一批、runner 第四批前三件、右栏面板（旧弹层已删）、主进程第四批、单元第二批第一部分、依赖代理的 runner 接线合进 main。三批一起合并后的代码上都过：单元测试和根包、`web` 整包、Linux `-race`、真实 Docker 测试、混用检查 14 项；面板那批另有类型检查和全量 vitest。runner 接线里带着两处修复，其中“量磁盘的容器删晚了会卡住停服务、删服务”线上的 runner 也有。
- 2026-11-26 04:00：依赖代理、面板第二部分（看构建的输出、取消构建、原来的 Agent 已删除那一组）、main 上原来不过的 5 条 e2e 的修复合进 main。合并后的代码上都过：单元测试和根包、`web` 整包、Linux `-race`、真实 Docker 测试（含真的 runner、真的代理和四种真工具）、类型检查和全量 vitest。
- 2026-11-26 05:40：验收第二批、runner 第五批的结果流出（`artifact-content`）、主进程第五批 1–6、单元第二批第二部分（Agent 的动作、换版申请）合进 main。合并后的代码上都过：单元测试和根包、`web` 整包、Linux `-race`、混用检查 14 项、真实 Docker 测试（一条“内存不够被杀的原因”机器忙时红过一次，单独三遍都过，交给 runner 线查）。两边真实代码的联合测试 `web/web_service_seam_agent_test.go` 进了仓库。验收在合并前的 main 上整套：36 条通过 24，没过的都是当时功能还没接上的。
- 2026-11-26 08:57（机器重启后）：主进程第五批全部（停掉全部用新网络的服务、退回后老式网站地址不变、读托着的结果、数据备份、管理员接口带账号名）、单元第三批（交付包、数据备份、起不来的通知、版本保留个数可配、下单时带设置）、面板懒加载、设置页两处小修、部署第二批（依赖代理进镜像、compose、预检、离线包，升级分两步）合进 main。合并后的代码上都过：单元测试和根包、`web` 整包、Linux `-race`、真实 Docker 测试（三组全过）、混用检查 14 项、类型检查和全量 vitest（609 个文件）。
- 2026-11-26 10:40：面板的换版申请、导出交付包、数据备份、起不来的通知，对话里的构建、测试和换版确认卡（54 号稿），单元线收尾（以第 N 版为准再存一版、没有清单时的默认构建步骤按依赖代理补齐），验收第三批，部署第三批（退回的说明对着真主进程核对过）合进 main。合并后的代码上都过：单元测试和根包、`web` 整包、Linux `-race`、真实 Docker 三组、混用检查 14 项、类型检查、全量 vitest（615 个文件）、前端打包。验收在合并前的 main 上整套：一期 15 条里 14 条通过，A15 只验了 arm64 上网站服务那一部分（逐条表在共享笔记 `ws-accept-b3-phase1-table.md`）。
- 2026-11-26 11:11–12:53：runner 第五批第二部分、恢复被打断的通知、面板第七次、常驻服务走查工具、恢复做到哪一步的答复、用户用 Codex 做的工作流 r80/r81、使用说明、Agent 拿常驻服务地址前每次都问、换版卡片里最新版只说一次、验收最终批（备份和通知）合进 main（到 `702b2a01`）。一期、二期验收通过，表在共享笔记 `ws-accept-final-tables.md`。
- 2026-11-26 13:14 r82（只换应用）、13:20 r83 加新网关、runner 和依赖代理上线；之后用户在线上导入一个 Go 样例，构建、打开、健康检查都正常。现状和接手看 `web-services-handover.md`。
- 2026-11-26 13:30：设置页“每个服务保留几个版本”（5–100，默认 20）合进 main（`c51ac7bf`，只动前端，下次发版带上）。合并后的代码上类型检查、全量 vitest（616 个文件）都过，接口字段对着 `web/web_units.go` 核对过。
- 第五批：runner（结果流出、数据备份）、主进程（上面标了第五批的几条、停掉全部用新网络的服务、退回时保住老式网站的地址）、部署（依赖代理的镜像、compose、预检、升级文档）、设置页（依赖仓库和缓存两节、main 上没过的 5 条 e2e）。

每一批合进 main 前：Go 全量、`webservice` 在 Linux 上带 `-race`、前端的类型检查和单元测试、e2e、这一批对应的验收脚本。工具说明改动那一批另加真模型的一遍。

- 2026-11-30：版本号改成三段（§3.8），分支 `claude/ws-semver`，没合进 main、没发布。

## 6. 还没定的

- Linux x86 上的网络和离线包没有量过，要一台真机。
- 依赖代理：经公司出口代理才能上网的部署、yarn、Gradle 没做；缓存上限先只是启动参数。
- 需求 R4.3（管理员给单个网站的页面放开下载、弹窗）还没做，和出站白名单的“等你批准”一起放到最后一期：用的是同一套申请和批准。
- 需求 R6.6 的“起不来时通知”、R6.10 的数据备份（主进程和单元那一半已在 main，runner 那一半在做）、R8 的交付包（已在 main，验收 B10 四种语言过）。界面已接（面板）。数据备份要等 runner 那一半进来才能真的用。
- 密钥用什么钥匙加密、放在哪。
- 出站白名单的做法。
- 独立端口先不做；导入的现成项目要用相对路径。
- cgroup v1、真的重启 Docker 或宿主，都还没测过（用“杀掉监管脚本由 Docker 拉起”和 `docker restart` 代替了）。
- 密钥存储还没有：主进程留了 `SetSecretSource`，单元线来接。声明了但没有值的密钥不拦启动，存储报错才拦。
- 验收脚本的登记表里先去掉了 Java 的 `-Djava.io.tmpdir=/data/.tmp`（验收线当时测到带着它起不来）；runner 的真实 Docker 测试里带着它是过的（监管脚本会建这个目录）。验收线要恢复这个默认值重测。
- 构建结果占的磁盘没有按账号的上限：每个服务自己留两个，调用方最多再托 200 个。
- 主进程第二批的构建、换版、退回都只用假 runner 测过，真的 Docker 还没跑过。
- 上一条在 runner 第二批合并时补上了：主进程和 runner 两边真实代码在真的 Docker 上走过带构建的启动、带测试的换版、编译不过、测试没过、一启动就退出而退回、复用、取消。
- 构建的磁盘上限要根治，得给 Docker 的卷开配额，或者把构建放在单独的盘上。
- 网关以后加不带值的参数时，runner 读网关启动参数的那张表要跟着改，已经有测试钉住（`go test ./webservice/ -run TestGateway`）：改网关参数的人要连 `webservice` 的测试一起跑。
