# Web 服务：改代码像文件工作区一样实时（提案）

2026-11-26，Claude 写，给接手的人。第 1、2 节记录提案时 main（`3cfca038`）的行为。第 4.1 节已选 D1，当前工具范围见 [Web 服务设计第 3.7 节](web-services.md#37-agent-能做什么)。A+B 的操作与权限见第 4.3 节，C 的工作区预览见第 4.4 节，E 的代码编辑器见第 4.5 节。

## 0. 一句话

用户要的是：改服务代码和在 Pogo 文件工作区里改文件一样实时、顺手。Agent 其实已经在文件工作区里改（先把服务取出一份到工作区）；不顺在三处：人和 Agent 各改各的两个地方；改完到看见效果要构建、存版、换版，没有预览；对话中途建的服务，这个对话的 Agent 改不了。方案是：**编辑和预览做成实时，正式服务仍按“版本 + 换版确认”换。**

## 1. 现在能做什么

### 1.1 主人在面板里（接口在 `web/web_units.go`）

- 新建、导入（`POST /api/web-units/import`，再确认）、导出交付包（`GET /{id}/export`）。
- 启动、停止、重启、打开（`POST /{id}/start|stop|restart|open`），改名、移给别的 Agent（`PATCH /{id}`），删除。
- 配置和密钥（`/{id}/config`、`/{id}/secrets/{name}`）。
- 版本：列表、单版、文件、对比、复制、换上和退回（`/{id}/versions…`，`activate`）。
- 改文件：“文件”页只能改最新一版，编辑框是纯文本框（`FileView.vue`）。改动先留在面板里（`useWebServicesPanel.ts` 的 `drafts`），点“存成新版本”（`SaveVersionDialog.vue` → `POST /{id}/versions`）才存，存完构建。
- 构建：看步骤、看输出、取消（`/{id}/builds…`）。Agent 的换版申请：同意或拒绝（`/{id}/requests/{rid}/accept|decline`）。
- 概览页：状态、用量、健康检查、日志、数据备份和恢复。

### 1.2 Agent 用 `web_service` 工具（`tools/web_service.go`、`web/web_units_agent.go`、`webunit/agent.go`）

- `list`、`status`、`logs`、`open`。
- `checkout`：把某一版拷进会话工作区的一个文件夹（默认用服务名），写下来源标记 `.pogo/origin.json`（哪个服务、基于第几版）。文件夹里已有改动时不覆盖（`CHECKOUT_CONFLICT`）。
- 用普通的文件工具改：和改别的文件一样，文件面板实时刷新。
- `build`、`test`：按 `pogo-web.json` 在构建容器里对这份副本跑，不动正在跑的服务。
- `propose`：把副本存成下一版并弹出换版卡（`web-service-swap`），哪一档都要问；基于的不是最新版时被拒，回执里列出期间改过的文件。
- 只有主人能做：启动、停止、配置、密钥、删除、决定跑哪一版。
- 这六个动作只在对话开始时“平台协商成功、这个 Agent 有常驻服务”才出现在工具表里（`WebService.Standing()` → `webUnitLayer.StandingServices()` → `Host.Standing(owner, agent)`）。设计文档 `web-services.md` 第 3.7 节记着当时的取舍：没有常驻服务的会话，参数表、说明、提示词一个字不变（有校验值钉住）；有的提示词多 2.1–2.2 KB。

### 1.3 对话网站

`start` 从工作区源码直接起（标准运行时，不构建、不装依赖），有租期；改了文件要 `restart` 才生效。真实项目要装依赖、要构建，用不了它。

## 2. 和文件工作区比，差在哪

| | 文件工作区 | 服务代码（现在） |
|---|---|---|
| 在哪改 | 一份文件，人和 Agent 改的是同一份 | 两处：面板“文件”页的草稿，和 Agent 取到工作区的副本，互相看不见，到 `propose` 才发现冲突 |
| 多久看到效果 | 存了就是 | 构建 → 存版 → 换版卡 → 新容器过健康检查。没有“改完先看一眼” |
| 谁能接着改 | 任何对话 | 只有对话开始时这个 Agent 已经有服务；面板会提示“开一个新对话”（`UnitPage.vue` 的 `freshService`） |
| 编辑器 | 纯文本框（`FilePreview.vue`） | 纯文本框（`FileView.vue`） |

文件工作区顺，主要靠三点，不是编辑器本身：Agent 改完文件后目录马上刷新（`fileTreeStore.ts` 的 `invalidateTree`）；能看这次改了什么；编辑时文件被别人改了会提示（`filePreview.pathChanged`）。

构建和启动的实测数字（`web-services.md` 第 1 节）：Go 冷构建 5.7 秒；Java 依赖在缓存里时 `mvn -o package` 3.1 秒、`mvn -o test` 22.7 秒；Java 服务启动后 2.7–3.1 秒能访问。

## 3. 目标和不做的

目标：

- 人和 Agent 改的是同一份，彼此的改动马上看得到。
- 存了就能在预览里看到效果，秒级。
- 任何对话里都能接着改。

不做：

- 不让正在跑的正式服务边改边变。别人在用，出了错要能一键退回，安全复核也依赖这一层。正式服务仍按“版本 + 换版”换，Agent 的 `propose` 照样弹卡。

## 4. 方案

### 4.1 D：任何对话都能改服务（先做）

当时评估了两种改法，已选 D1。

- **D1（已选）**。平台协商成功、账号能建常驻服务时，个人对话从首轮就能看到六个动作。对话中途增删或移交服务，工具表保持固定。原先没有服务的 Agent 每次请求增加 3,892–3,960 字节，明细见 [Web 服务设计第 3.7 节](web-services.md#37-agent-能做什么)。合并前要用真模型走一遍（`pogo/scripts/web-services/walkthrough/walk.py`）。
- **D2（便宜）**：不放宽。面板那句提示旁加一个按钮“在新对话里接着改”：在同一个工作区开新对话，输入框里预先填好“改一下服务 X：”。

### 4.2 A：服务代码只在工作区里改

- 一个服务在一个工作区里只留一份副本（靠 `.pogo/origin.json` 认）。同一个工作区的对话共用它；同一个 Agent 的对话默认在同一个工作区。
- 面板“文件”页保留看旧版本和对比；“编辑”改成“在工作区打开”：
  - 当前对话的工作区里已经有这个服务的副本：直接在文件面板打开那个文件夹。
  - 还没有：以主人的身份取一份（新接口，复用 `Host.Checkout`，`Work` 里填这个会话和它的工作区），再打开。
  - 没有打开的对话：提示先开一个（或者用 D2 的按钮）。
- 去掉面板里的草稿（`drafts`、`FileView` 的编辑、`SaveVersionDialog` 从草稿存版）。
- 副本落后于最新版时（主人在别处换上了新版），服务栏写“基于第 N 版，最新是第 M 版”，列出两边都改过的文件。第一期只提示和列出，合并由人或 Agent 来做；以后再考虑一键三方合并。
- 两边同时改同一个文件：沿用文件工作区现有的做法（编辑中文件被改会提示）。

### 4.3 B：文件面板上的服务栏

- 文件面板当前所在的文件夹是一份服务副本时（往上找 `.pogo/origin.json`），顶上出一条栏：服务名、基于第几版、改了几个文件，按钮是构建、测试、预览（4.4）、存成新版本、存成新版本并换上。
- 新接口给主人和“谁能改”里的人用，带 `session_id` 和 `project_root`：构建、测试复用 `Host.BuildCopy`；存版复用 `Host.Propose` 的存储部分。主人自己存版不弹卡（主人就是拍板的人）；“并换上”再走 `activate`。构建或测试没过时，“换上”要再确认一次。
- 步骤和输出沿用面板已有的组件（`BuildSteps.vue`、`BuildOutput.vue`）。
- Agent 那边不变：`build`、`test`、`propose` 照旧，`propose` 照样弹卡。

#### A+B 的操作与权限

1. 主人在服务概览的“谁能改”里选择协作者。对方从自己的 Web 服务面板打开共享服务，源码进入对方当前个人对话的工作区。同一工作区的对话共用副本，其他工作区各有一份。再次打开会保留未存版的改动。升级前已有多份副本时，可以指定要继续用的目录。
2. 在“文件”面板编辑并保存文件，Agent 使用普通文件工具读写同一路径。已存版本可在服务面板查看和对比。正在编辑的文件若被另一方修改，文件面板提示重新核对。协作者可以构建、测试、查看相应输出、存候选版；主人决定正式换版。
3. 服务栏显示副本基点、最新版本和改动数。基点落后时，可查看最新版源码和双方都改过的路径，手动合并后再存候选版。合并期间又有人存版，服务端会要求对照刚产生的最新版。合并结果与最新版相同时只更新副本基点。
4. 主人使用“存成新版本并换上”时，同一份源码最近的构建或测试失败会触发二次确认。换版失败时保留候选版，并显示实际在用版本。撤销协作者后，服务端收回继续取源码、构建和存版的权限；对方已取到自己工作区的文件仍由对方持有。

工作区接口如下。写请求均需个人会话的 `session_id` 和重试时保持不变的 `operation_id`。

| 接口 | 调用者与用途 |
|---|---|
| `GET/PUT /api/web-units/{id}/editors` | 主人读取或按名单修订号更新稳定账号 ID 列表 |
| `POST /api/web-units/{id}/workspace/open` | 主人或协作者取出或打开副本，返回文件面板路径与基点 |
| `GET /api/sessions/{sid}/web-service-copy` | 按会话相对路径 `path` 或文件面板路径 `panel_path` 查询副本、冲突和可用操作 |
| `POST /api/web-units/{id}/workspace/builds` | 主人或协作者提交 `project_root` 和 `purpose=build` 或 `test`，返回构建 ID 与状态 |
| `POST /api/web-units/{id}/workspace/versions` | 主人或协作者提交相对目录、`based_on` 和说明，可指定已手动合并的 `resolved_against`。只允许主人请求 `activate`。回执含存入版本、在用版本以及换版状态 |

### 4.4 C：工作区私有预览

在当前服务副本的文件面板点“预览”。主人和已获授权的协作者可以直接打开，也可以把同一地址转给另一位有权查看的人。访问者须用自己的 Pogo 身份登录；撤销编辑权会中断已打开的预览。需要签入功能以及支持 `workspace-preview` 的 runner 和支持私有预览的网关。缺少条件时，文件面板隐藏入口。

- **保存和更新。** 人或 Agent 正常保存后，主进程观察副本源码，合并短时间内的连续改动，每份副本只保留最新待构建的内容。新版在独立的运行环境通过健康检查后，网关把原地址切到新版，已打开的页面会刷新。构建或健康检查失败时，服务栏显示错误；有诊断输出时可展开本次失败的脱敏片段。上一份健康预览仍可用。
- **额度和数据。** 同一副本共用一个预览，计入副本所属账号的运行额度及平台总额度。管理员可在 Web 服务限额里设置每账号同时预览数，默认 2。查看或修改源码时续租；空闲 30 分钟、手动停止、撤权或删除副本后回收。每一代预览使用独立临时数据，重建可能重置这些数据。预览只使用源码清单中声明的非密钥环境默认值。正式版本、正式数据和已配置的密钥独立保存。
- **浏览器。** 网关提供稳定的主站入口 `/_pogo/workspace/{preview_id}/`。可信页面负责验证访问账号和取资源，应用在隔离的框架中运行。应用可使用本服务的脚本、样式、图片、表单、fetch、异步 XHR、EventSource 和 WebSocket。首版浏览器限制包括 Service Worker、第三方外部资源、同步 XHR 和运行时计算地址的模块导入。
- **接口。** `POST /api/web-units/{id}/workspace/preview` 创建或复用，`DELETE` 停止；请求体均含 `session_id, project_root, operation_id`。`GET` 同路径按 `session_id, project_root` 取状态，不延长租期。回执含状态、是否存在可用预览、构建编号、到期时间、当前代与脱敏错误，就绪后带同源 `preview_url`。管理员通过现有 `GET/PUT /api/web-services/settings` 查看或更新 `max_previews_per_user`。
- **验证。** 真实产品栈的四语言浏览器流程在 `pogo/scripts/trial/web-service-preview.py`。Go 测试还覆盖并发限额、租期、撤权、构建失败、服务重启和旧组件混用。

### 4.5 E：工作区代码编辑器

在文件面板里打开工作区的文本文件（服务副本里的源码也一样），点“编辑”就进 CodeMirror 6 编辑器：
- 行号。
- 语法高亮：Go、Java、JS/TS/JSX/TSX、Python、HTML、CSS，其余按纯文本。
- 查找替换：Cmd/Ctrl+F，面板文字有八种语言。
- 缩进跟着文件走：用 tab 还是几个空格从文件里看，文件里还没缩进时按语言的习惯。
- Cmd/Ctrl+S 保存。

阅读视图、面板里已存的服务版本（只读）、预览、授权都没变。代码在 `web/ui/src/components/code-editor/`。

- **读取、保存、冲突沿用原来的。** 只换掉 `FilePreview.vue` 里编辑时的文本框。
  - 保存仍是 `PUT /api/files/content`（`path, text, base_mtime_ms, force`），接口和权限都没变。
  - 返回 409 时出冲突条，可以选覆盖或放弃。
  - 编辑时 Agent 改了同一个文件，同样出冲突条，草稿保留。
- **换行。** 全是 CRLF（或全是 CR）的文件按原样存回；原来的文本框会把 CRLF 存成 LF。混用几种换行的文件仍用文本框，存后统一成 LF，面板上写明。
- **大文件。** 读的时候就被截断的（超过 256 KB 或 5,000 行）照旧不能编辑。完整读到、但超过 128 KB 或有一行超过 1 万个字符的，用原来的文本框，面板写明原因。编辑器的分块加载不下来时，也退回文本框。
- **按需加载。** 编辑器连同 CodeMirror 在单独的分块里，第一次点“编辑”才下载，压缩后约 123 KB。每种语言另成一块：第一次打开 Java 文件再下约 27 KB，Go 约 21 KB。首屏没变（只多 101 字节）。
- **键盘和读屏（规格 45–46 节）。**
  - 进入编辑时，光标放进编辑器。
  - Tab 缩进，Shift+Tab 反缩进。先按 Esc 再按 Tab 可以离开编辑器（CodeMirror 自带，2 秒内有效）；Ctrl+M（Mac 上是 Shift+Alt+M）把 Tab 切成只移焦点。
  - 编辑器和查找面板的每个控件都有名字，查找面板的控件至少 24 px 高。
  - 编辑器有焦点时，四周内嵌 2px 强调色的环。
  - 输入法组字时按 Cmd/Ctrl+S 不保存。
- **依赖。** 新增 `@codemirror/search` 6.7.2、`@codemirror/lang-java` 6.0.2、`@codemirror/lang-go` 6.0.1；`@lezer/java` 用 `overrides` 钉在 1.1.5。都选发布满两周的版本。
- **验证。**
  - 单测：`components/code-editor/*.test.ts`。
  - 试用实例上的浏览器流程：`pogo/scripts/trial/walks/code-editor.cjs`。
  - 真实产品栈：`pogo/scripts/trial/web-service-preview.py --via-editor`，四种语言都在编辑器里查找替换后按 Cmd/Ctrl+S，看预览在原地址更新。11-27 实测：从按下保存到已打开的页面更新，Go 3.4 秒、Python 4.9 秒、JS 6.1 秒、Java 8.2 秒；Java 用的是预置 Maven 依赖（`stack.up(..., preset=True)`，`up.sh` 没有这个参数）。
  - 没验的：用 VoiceOver 真听一遍（只做了可访问树和按键脚本）；Chromium 以外的浏览器。
- **待定。** 函数名的颜色是全站共用的 `--pg-syn-func`（`#9f721c`），白底上只有 4.29:1，低于正文要求的 4.5:1。回答里的代码块也用它，所以这次没改。建议调成 `#94691a`（白底 4.89:1）。其他着色在白底上都在 5:1 以上；当前行用最浅的底色，字符串和数字也都过 4.5:1。

## 5. 先后、工作量、怎么验

工作量都是估计。

| 顺序 | 做什么 | 工作量 | 怎么验 |
|---|---|---|---|
| 1 | D1 | 1–2 天 | 校验工具文本，量每次请求的增量，用真模型走一遍 |
| 2 | A + B | 约 1 周 | `go test ./webunit ./web`，新接口分主人、“谁能改”里的人、别人三种身份测；试用实例上的 e2e（`pogo/scripts/trial`）：从面板打开 → 在文件面板改 → 构建 → 存版换上；Agent 同时在改时，两边互相看得到 |
| 3 | C | 1.5–2 周 | 真实 Docker 测试（`-tags dockerit`）：四种语言各改一次，看预览更新；构建失败时保持上一个；租期到了会停；删副本会删预览。混用检查：老 runner 不显示预览。验收脚本加几条 |
| 4 | E | 2–3 天 | vitest；键盘和读屏 |

每一步合进 main 前，照交接第 3 节的全套验法跑一遍。上线照两步发布的规矩，要用户点头。

## 6. 已定的选择

1. **副本放在对话的工作区里（方案 a）。** 同一工作区的对话共用一份。
2. **预览免确认。** 只向主人和“谁能改”里的人开放，并设租期。
3. **采用 D1。** 平台协商成功、账号可创建常驻服务时，开启“网站服务”的个人对话从首轮起就有六个动作。
4. **预览计入账号额度。** 管理员可以在设置页另设上限。
5. **主人指定协作者。** 协作者可编辑、构建、测试和存候选版。正式换版由主人决定。

## 7. 代码位置

- 工具：`pogo/tools/web_service.go`（`Standing()`、动作和参数）。
- Agent 那一层：`pogo/web/web_units_agent.go`（`StandingServices()`，`checkout`、`build`、`propose` 的执行）、`pogo/web/web_services.go`（`webServiceStandingUse`，常驻服务那段提示词）。
- 副本和版本：`pogo/webunit/agent.go`（`Checkout`、`BuildCopy`、`Propose`）、`pogo/webunit/copy.go`（副本的规矩）、`pogo/webunit/tree.go`（`OriginFile = ".pogo/origin.json"`）。
- 共享副本、存版本与授权：`pogo/webunit/workspace.go`、`workspace_binding.go`、`workspace_versions.go`、`editors.go`。接口在 `pogo/web/web_unit_workspaces.go`。
- 面板：`pogo/web/ui/src/components/web-services/`（`FilesTab.vue`、`FileView.vue`、`SaveVersionDialog.vue`、`UnitPage.vue`、`useWebServicesPanel.ts`）。
- 文件工作区：`pogo/web/ui/src/components/FilesPanel.vue`、`FilePreview.vue`、`fileTreeStore.ts`。
- 设计：`pogo/docs/design/web-services.md` 第 3.7 节（Agent 的动作和当时的取舍）、第 1 节（实测数字）；总交接 `web-services-handover.md`。
