# 命令行参考

> 2026-11-01：交互 TUI（REPL、行编辑、状态栏、终端 Markdown）已移除，见 [退役记录](tui-platform-direction.md)。交互使用走 `-web`；`-p` 和管道仍可一次性运行，`-mode json -p` 仍用于平台子进程，运维命令保留。不带 prompt 运行 `pogo` 会打印用法提示并以 1 退出。

## 命令行参数

`pogo -h` 有完整的中英双语帮助（参数、一次性命令、环境变量、示例）。

| 参数 | 说明 |
|---|---|
| `-p <prompt>` | 跑一个 prompt 就退出 |
| `-model <name>` | 模型 id 或别名；默认取 providers.json 的 `default`，没写就是目录第一条 |
| `-models` | 列出已知模型并退出 |
| `-C <dir>` | 工作目录，默认当前目录 |
| `-resume <last\|path>` | 恢复会话：`last` 或 `.jsonl` 文件路径 |
| `-mode <text\|json>` | 输出模式，默认 `text`：运行结束后只打印最终回答；`json` 让 stdout 每行一个事件（见下节） |
| `-quiet` | 已无作用，为兼容旧脚本保留：`text` 模式现在只打印最终回答 |
| `-max-turns <n>` | 单次运行的轮次上限，默认 300 |
| `-soft-turns <n>` | 每 n 轮插一次检查点（模型被告知进度，然后要么收尾、要么说明还差什么），而不是静默跑到上限。默认 10，0 关闭；≥ `-max-turns` 时不会触发。web 会话固定关闭 |
| `-max-runs <n>` | 让一个任务最多跨 n 次运行（仅 `-p`）：撞 continue 类上限就 fork 会话、由新 run 从 `.pogo/handoff.md` 接着做（见「链式运行」）。默认 1 即单次运行 |
| `-evaluate` | 接受结果前过一个全新的只读 evaluator（仅 `-p`）：声称完工但没通过核验的带着发现接力下一棒；run 数用尽但活核验属实的仍算成功（见「链式运行」） |
| `-retries <n>` | 每次 LLM 调用的重试次数，默认 7（本地退避合计最多约 1 分钟），`-1` 关闭。请求发出后一直等不到响应头（默认等 2 分钟）的那种失败单独计数：同一次调用连续 2 次就失败，不占这 7 次，别的失败也不算进这 2 次 |
| `-token-budget <n>` | 本次运行的 token 上限，0 关闭。委派出去的部分也算在内。数 input+output，**不重复计入** cache_read（它是 input 的子集）和 reasoning（output 的子集） |
| `-cost-budget <f>` | 本次运行的花费上限，单位与模型声明的价格一致，0 关闭。**需要 providers.json 里给该模型声明 `price`，否则拒绝启动**（见下） |
| `-time-budget <dur>` | 本次运行的挂钟上限，0 关闭 |
| `-stagnation-threshold <n>` | 连续多少轮完全相同（调用、参数、结果都相同）就提醒模型它在重复、换办法或向用户说明；达到两倍就以 `stagnation` 结束运行。同一个调用返回了不同的结果不算。默认 3，即 3 轮提醒、6 轮结束；0 关闭；网页模式同样生效。**行为有变**：以前是第 3 轮直接结束、没有提醒，网页模式里是关着的 |
| `-tool-failure-limit <n>` | 同一个工具连续失败多少次（不论参数和报错内容）就提醒模型别再重试、换办法或向用户说明；达到两倍就以 `stagnation` 结束运行。命令正常跑完但退出码非 0 不算失败。默认 5，0 关闭；网页模式同样生效 |
| `-analyze-session <path>` | 分析一份 transcript 并退出（见「上下文构成」）；传目录或字面量 `sessions` 则报告其中所有 run 的轮次分布（见「轮次分布」） |
| `-analyze-format <text\|json>` | `-analyze-session` 的输出格式，默认 `text` |
| `-analyze-output <path>` | 把分析结果写到文件而不是 stdout |
| `-analyze-latency <dir>` | 统计目录（含子目录）下所有会话的模型调用耗时并退出；传字面量 `sessions` 表示自己的历史。按模型给出「一步（模型调用 + 它发起的工具）」「模型调用本身」「用户消息后的第一次调用」「工具」的 p50 / p75 / p90；会话记录里带调用记录的（2026-11 起），还给出首字、首个正文、请求大小和缓存命中；带前缀指纹的（2026-11-13 起），没有命中缓存的调用按原因归类：会话的第一次请求、停顿超过缓存寿命（按 5 分钟算）、换了模型、工具声明变了、系统提示变了、历史被压缩、历史被改写（清理了旧的工具结果、图片退役）、没有记录指纹、不明，并列出最近由某一层变化造成的那几次。只读时间和计数，不读消息内容。共用 `-analyze-format` 和 `-analyze-output` |
| `-analyze-days <n>` | 配合 `-analyze-latency` 或 `-analyze-tool-errors`：只统计最近 n 天，默认 0 表示全部 |
| `-analyze-cache-lifetime <时长>` | 配合 `-analyze-latency`：按服务商把提示词前缀保留多久来算，默认 `5m`。停顿超过它之后没命中缓存的调用记为“停顿”，不记到变了的那一层头上；服务商保留得更久（例如 1 小时）时改大 |
| `-analyze-tool-errors <dir>` | 统计目录（含子目录）下所有会话的工具调用报错并退出；传字面量 `sessions` 表示自己的历史。按模型、按工具给出调用数、失败数、失败率，失败按种类分列：参数不合法（不是合法 JSON 或不符合参数定义）、调用被截断（回复撞到输出上限）、工具不存在、被拒绝（含没人确认）、超时、沙箱拦截、被中止、工具自身失败。种类是按循环、确认和工具里的固定报错文案判断的；用户拒绝时自己写的理由认不出来，会落在“工具自身失败”里。只为分类读取失败结果的文字，不输出。共用 `-analyze-days`、`-analyze-format` 和 `-analyze-output` |
| `-latency-probe` | 实测 `-model` 的首字时间并退出：同一个短问题分别以「直接问」「带系统提示词」「原生声明默认工具」「工具写进提示词（文本协议）」发送，各形态交替进行，最后给出工具声明给首字增加了多少秒。会真实调用模型；进度写到 stderr，`-analyze-format json` 输出 JSON |
| `-latency-probe-rounds <n>` | 配合 `-latency-probe`：每种形态发送几次，1–20，默认 3 |
| `-latency-probe-efforts <list>` | 配合 `-latency-probe`：逗号分隔的 `reasoning_effort` 档位（如 `low,high,max`），用一个规划类请求逐档对比；默认不比 |
| `-sessions` | 列出已保存的会话并退出 |
| `-skills` | 列出已发现的 skills 并退出 |
| `-skill <path>` | 从指定路径加载 skill（文件或目录），可重复 |
| `-no-skills` | 不扫描默认 skill 目录（`-skill` 指定的仍然加载） |
| `-project-skills` | 同时加载 `./.pogo/skills`，默认关闭 |
| `-memory` | 列出 agent 的记忆笔记后退出 |
| `-no-memory` | 不给 agent 记忆目录 |
| `-project-memory` | 同时使用 `./.pogo/memory`，默认关闭 |
| `-read-root <dir>` | 只读工具（read/ls/find/grep）额外可访问的目录，在工作目录之外（工具安装、数据挂载等），可重复；与 `POGO_READ_ROOTS` 合并生效，子代理正是通过该变量继承 |
| `-checkpoints-prune` | 清理本工作区超出保留策略的撤回点并退出 |
| `-spill-prune` | 按保留策略清理过期的大输出落盘文件（spill）并退出（见「spill 目录的自动清理」） |
| `-spill-prune-days <n>` | 临时指定 `-spill-prune` 的保留天数，不写回 prefs.json |
| `-schedule` | 管理定时任务：`-schedule <list\|add\|remove\|enable\|disable\|run-now\|logs>`（见「定时任务」） |
| `-no-citations` | 不给工具结果盖来源编号，也不要求模型在回答里标注出处 |
| `-verify-finish` | 发收尾提醒，默认关。打开后：这次运行用 `write` 或 `edit` 改了文件、之后没有任何成功的命令（退出码不是检查本身的不算：`测试 | tail -5`、`测试; echo 完成`、`测试 || true` 这类写法不管测试过没过都是 0），模型准备结束时提醒一次“完成审计”（把完成当作还没被证明、逐条找证据、别靠改测试过关、做不到就写明没验证），并附上改了哪些文件、其中哪些是测试文件。一次运行最多一次，不拦任何操作；没有 `bash` 工具的会话不发。改动的文件旁边和它上面的各级目录（到工作目录为止）里既没有按文件名看是测试的文件、也没有构建或测试的清单（`go.mod`、`Makefile`、`pyproject.toml`、带 `test` 或 `build` 脚本的 `package.json` 等）时不发：那里没有东西可跑，提醒只能换来一句“我重读过了”。网页模式下，用户有消息排在这次运行后面时也不发，免得那条消息多等一轮。网页模式下这个开关对所有会话生效；单个 Agent 可以在定义里用 `verify_finish: true` 只给自己打开。默认关的依据：在六个留坑的任务上实测（`finish-v1`），结果没有变化，模型调用多了 28% |
| `-web` | 启动浏览器界面（见下节） |
| `-listen <addr>` | `-web` 的监听地址，默认 `127.0.0.1:7777` |
| `-gate-timeout <dur>` | 无人在场的运行里（定时任务、工作流、哨兵，或开了 `-unattended`），工具调用等待确认的时长，默认 5m，超时按拒绝处理。有人在场的对话（人发起的、助理交办出去的、群聊）不过期，一直等到人点了或者运行被停下；这时一批调用的确认预算不用，整次运行的时长上限也不算等人的时间 |
| `-unattended` | 网页模式下把每个对话都当作无人在场：确认卡到 `-gate-timeout` 按拒绝处理，和定时任务一样。给评测和测试用 |
| `-run-idle-timeout <dur>` | `-web` 下，一次运行连续这么久没有任何进展、且没有在等人确认或回答时就停止，默认 15m；`0` 关闭这条规则。不要设得比一条命令的最长时限（10m）短 |
| `-run-timeout <dur>` | `-web` 下一次运行的时长上限（墙钟，等人的时间也算），默认 2h |
| `-followups` | 回合结束后由模型异步生成追问建议 chips（仅 `-web`），默认开；关闭后只剩 starters.json 的规则匹配兜底 |
| `-context-edit <auto\|off\|n>` | prompt 超过这个大小就丢弃旧的工具输出，默认 `auto`（模型工作窗口的一半；工作窗口默认 20 万 token，可在 providers.json 里按模型用 `working_window` 设置，不会超过模型自己的窗口）。见「上下文清理」 |
| `-compact <off\|auto\|auto:N%\|auto:N>` | 武装自动压缩（命令行默认 `off`，即仅手动 `/compact`；`-web` 默认 `auto`）：`auto` 在运行之间阈值触发（工作窗口的九成，并且离模型上限不少于 max(16384, 窗口/20)），上下文溢出时压缩并原文重放该条 prompt，连续 3 次失败熔断。见 `docs/auto-compact.md` |
| `-compact-idle` | 只对 `-web` 有效，默认开：有人开着的对话在一次运行结束后就做自动压缩，不让下一条消息等摘要调用；`-compact-idle=false` 只保留开跑前的检查。`-compact off` 时无效。见 `docs/auto-compact.md` 第 7 节 |
| `-experiment <名字[,名字…]>` | 打开试验中的做法，默认全部关闭，只用来和默认做法在真模型上对比：`summary-prefix`、`clear-keep=N`、`clear-keep-tokens=N`、`recall-hint`、`tidy-hint`、`nested-instructions`、`memory-provenance`、`memory-outside`。命令行和 `-web` 都认，`-web` 下对每个会话生效；不认识的名字直接报错退出。每一项做什么、怎么量，见 `docs/experiments.md` |
| `-web-dev <url>` | 把非 API 路由反代到 vite 开发服务器 |
| `-web-panel <名称=url>` | 把一个外部 web 应用挂进 dock 的面板容器，可重复；应用被反代到 `/panels/<名称>/`，与页面同源（见「浏览器界面」） |
| `-hash-password` | 从 stdin 读一个密码，输出可直接粘进 users.json 的账号行后退出（见「密码登录」） |

## 给程序读的输出：`-mode json`

`-mode text`（默认）在运行结束后把最终回答（最后一条有文本的 assistant 消息）原样打印到 stdout，不显示思考过程、工具输出，也不带颜色控制符。`-mode json` 换掉的只是这个消费者：**stdout 每行一个 JSON 事件，第一行是 session 头**，其余是 loop 事件。

```bash
pogo -mode json -p "把 README 里的死链找出来" | jq -c 'select(.type=="tool_start") | {name, args}'
```

两条规则决定了它能不能被程序信任：

**stdout 只有数据。** 所有给人读的东西——`resumed` 提示、drift 告警、retry 通知——一律走 stderr。这在 `text` 模式下也成立：`resumed` 那行以前打在 stdout，`pogo -resume last -p ... | jq` 拿到的第一行不是数据，那是个 bug，顺手修掉了。

**事件名和浏览器界面用的是同一份契约**（`wire` 包）。`turn_start` / `thinking` / `token` / `message` / `tool_args` / `tool_start` / `tool_partial` / `tool_end` / `user_message` / `run_end` 这 10 个名字只有一处定义，SSE 流和 JSONL 流不会讲两种方言。工具参数即使模型发的是坏 JSON，也会被包成字符串再出去——一次坏的工具调用不该让整条流不可解析。

两种模式都需要 `-p` 或管道输入，否则打印用法提示并以 1 退出。`-quiet` 在 `json` 模式下无效并在 stderr 告警——过滤事件会让消费者拿到一份有洞的流。

### 一次运行为什么结束：`run_end.end_reason`

`run_end` 上有两个原因字段，它们回答的**不是同一个问题**：

| 字段 | 谁的词汇 | 回答什么 |
|---|---|---|
| `stop_reason` | provider 的 | 这**一次回复**为什么结束（`end_turn` / `tool_use` / `max_tokens` / `aborted` / `error`） |
| `end_reason` | pogo 自己的 | 这**一次运行**为什么结束 |

只有后者能说出「轮次上限」这种事——那是 harness 自己的决定，OpenAI 协议里没有对应的词。所以撞 `-max-turns` 的运行以前在线上是这样的：`stop_reason` 缺席，只有一句英文散文躺在 `error` 里。

```bash
pogo -mode json -p "..." | jq -r 'select(.type=="run_end") | .end_reason'
```

十个取值，以及**看到它该做什么**：

| `end_reason` | 含义 | 建议动作 |
|---|---|---|
| `completed` | 模型答完了，没有待发的插话 | 完成 |
| `turn_limit` | 撞 `-max-turns` | 继续：transcript 完好，起一个新 run 接着做 |
| `token_budget` | 撞 `-token-budget` | 继续 |
| `cost_budget` | 撞 `-cost-budget` | 继续 |
| `time_budget` | 撞 `-time-budget` | 继续 |
| `max_tokens` | 模型自己的输出上限把回复截断了 | 继续（是在接一句话，不是接一个任务） |
| `empty_reply` | 模型结束这一轮时什么都没给（没有文字也没有工具调用，只有思考也算）。第一次会提醒它一次；同一次运行里再空，或者已经没有轮数可以再问，就以这个原因结束，不记成 `completed`。有一种空回复不算：模型已经回答过，结束处的提醒（任务清单、收尾提醒、评审意见等）请它再看一遍，它没调工具、用户也没说新的话，回来的是空的，这表示没有要补充的，原来的回答成立，运行照常以 `completed` 结束，最后一条回复就是那份回答 | **介入**：没有哪项额度用完，原样重跑只是再问一遍 |
| `stagnation` | 连续 2N 轮完全相同（第 N 轮时已经提醒过模型），或同一个工具连续失败到 `-tool-failure-limit` 的两倍 | **介入**：什么都不改地重跑会在同一轮再次触发 |
| `context_overflow` | prompt 过大，而强制清理已经无可清 | **介入**：能帮上的是 `/compact`，那是另一个机制 |
| `transport_error` | 模型调用失败（网络、鉴权、5xx） | 停：这不是任务的问题 |
| `aborted` | ctx 被取消（Ctrl-C、run 超时、关服务） | 停：有人故意停的 |
| `internal_error` | 运行自己的协程上出了 panic，被接住了（宿主的缺陷，不是任务的问题）。这次运行结束，进程和别的会话不受影响；对话里没有结果的工具调用都补上了“没有完成”的结果，可以接着发消息。工具里的 panic 不算这个：那只是那一次调用失败，运行照常继续 | 停：先看服务端日志里的堆栈 |

后四个是这个字段存在的理由。「凡是不等于 completed 就重试」这个最自然的读法对它们四个都是错的，而且错法各不相同：两个会原地打转，两个会在一个没有清除的条件上反复烧钱。分类表在 `agent/endreason.go`，一条测试要求每个取值都在表里登记，所以加新取值时必须回答「驱动脚本该拿它怎么办」，不会静默继承一个默认值。

**没登记的取值一律按「停」处理。** 谨慎的方向是不对称的：一个无人值守的驱动因为读不懂而停下，代价是一个卡住的任务；继续下去，代价是无上界的运行次数。

`stop_reason` 一个字没改，也没被这个字段取代——两个都发。`end_reason` 是**追加**的，改这个字段之前写好的消费者看不出区别。

## 一次性命令

终端交互模式的斜杠命令随 TUI 一起移除。`-p` 里仍有两种斜杠写法：

| 写法 | 说明 |
|---|---|
| `-resume <path> -p /compact` | 用一份摘要替换该会话的对话。花一次模型调用；完整记录仍留在会话文件里。见「压缩」 |
| `-p "/skill:<name> [args]"` | 把某个 skill 的完整说明注入 prompt |

原来的其他命令词（`/model`、`/models`、`/usage`、`/skills`、`/auto`、`/strict`、`/standard`、`/help`、`/exit`、`/quit`）作为 `-p` 的 prompt 时会被拒绝并以 1 退出，不会当成普通文本发给模型。对应的能力用参数：`-model`、`-models`、`-skills`、`-h`；审批模式只在 `-web` 下有。

## 重试

408 / 409 / 429 / 5xx / 连接错误会自动重试，默认 3 次（`llm/retry.go` 的白名单；408/409 在名单上是因为一次请求超时或瞬时冲突不是调用方的错）。参数取自官方 SDK 的实现：

- 优先用服务端的 `Retry-After-Ms` / `Retry-After`，没有才本地退避
- 本地退避 `500ms × 2^n`，上限 8 秒，再**减去**最多 25% 抖动（保证不超上限）
- 其余 4xx 不重试（400/401/403/404 是请求本身的问题，重试只白耗额度）
- 退避期间按 Ctrl-C 立即返回，不会干等

重试会打到 stderr，限流时不会看起来像卡死：

```
… retry 1/3 in 1s: 429 Too Many Requests: rate_limit_error: concurrency limit reached
```

**一个流式场景的细节**：一旦有内容已经输出到屏幕，中途断流就不会重放请求了，否则会重复输出。通用 SDK 在 HTTP 层重试，做不到这一点。


---

<a id="english"></a>

# Command-Line Reference

## Command-Line Flags

> 2026-11-01: the interactive TUI (REPL, line editor, status dock, terminal markdown) has been removed; see the [retirement record](tui-platform-direction.md). Use `-web` for interactive work. `-p` and piped input still run one-shot, `-mode json -p` still serves platform subprocesses, and the operations flags remain. Running `pogo` without a prompt prints a usage hint and exits 1.

`pogo -h` prints the full bilingual help (flags, one-shot commands, environment variables, examples).

| Flag | Description |
|---|---|
| `-p <prompt>` | Run a single prompt and exit |
| `-model <name>` | Model id or alias; default is the providers.json `default`, or the first catalog entry when none is named |
| `-models` | List known models and exit |
| `-C <dir>` | Working directory; default is the current directory |
| `-resume <last\|path>` | Resume a session: `last` or a path to a `.jsonl` file |
| `-mode <text\|json>` | Output mode, default `text`: only the final answer, printed when the run ends; `json` makes stdout emit one event per line (see next section) |
| `-quiet` | No effect, kept so existing scripts still run: `text` mode now prints only the final answer |
| `-max-turns <n>` | Turn cap for a single run; default 300 |
| `-soft-turns <n>` | Insert a checkpoint every n turns (the model is told its progress, then either wraps up or states what's left) instead of running silently to the cap. Default 10, 0 disables; never triggers when ≥ `-max-turns`. Always off for web sessions |
| `-max-runs <n>` | Let a task span up to n runs (`-p` only): on hitting a continue-class limit, fork the session and let a new run pick up from `.pogo/handoff.md` (see "Chained runs"). Default 1, i.e. a single run |
| `-evaluate` | Run a fresh read-only evaluator before accepting the result (`-p` only): claims of "done" that fail verification hand off findings to the next leg; if runs are exhausted but live verifications still pass, it still counts as success (see "Chained runs") |
| `-retries <n>` | Retry count per LLM call; default 7 (about one minute of local backoff in all), `-1` disables. An attempt that gets no response headers (a two-minute wait by default) is counted on its own: two in a row end the call, they do not spend any of the 7, and no other failure counts toward the two |
| `-token-budget <n>` | Token cap for this run; 0 disables. Delegated work counts too. Counts input+output; **does not double-count** cache_read (a subset of input) or reasoning (a subset of output) |
| `-cost-budget <f>` | Spend cap for this run, in the same unit as the model's declared price; 0 disables. **Requires `price` to be declared for that model in providers.json, otherwise startup is refused** (see below) |
| `-time-budget <dur>` | Wall-clock cap for this run; 0 disables |
| `-stagnation-threshold <n>` | After this many identical rounds in a row (the same calls, arguments and results) the model is told it is repeating itself and should change approach or report; twice as many end the run as `stagnation`. The same call returning a different result does not count. Default 3, so a notice at 3 rounds and the end at 6; 0 disables; applies in web mode too. **Behaviour change**: it used to end the run on the third round with no notice, and was off in web mode |
| `-tool-failure-limit <n>` | After this many failed calls in a row of one tool, whatever their arguments or error text, the model is told to stop retrying and change approach or report; twice as many end the run as `stagnation`. A command that runs and exits non-zero is not a failure. Default 5, 0 disables; applies in web mode too |
| `-analyze-session <path>` | Analyze a transcript and exit (see "Context composition"); pass a directory or the literal `sessions` to report the turn distribution across all its runs (see "Turn distribution") |
| `-analyze-format <text\|json>` | Output format for `-analyze-session`; default `text` |
| `-analyze-output <path>` | Write the analysis to a file instead of stdout |
| `-analyze-latency <dir>` | Report model-call latency across every session under a directory (searched recursively) and exit; the literal `sessions` means your own history. Per model: p50 / p75 / p90 of one step (the call plus the tools it asked for), the call alone, the first call after a user message, and the tools; for transcripts that carry call records (written since 2026-11) also first token, first visible text, prompt size and cache share; for those that carry prefix fingerprints (since 2026-11-13) every call that missed the cache is filed under a cause — first call of a conversation, idle longer than the cache lifetime (taken as 5 minutes), model changed, tool declarations changed, system prompt changed, history compacted, history rewritten (old tool results cleared, an image retired), fingerprints not recorded, unknown — and the latest ones caused by a layer change are listed. Reads timings and counts only, never message text. Shares `-analyze-format` and `-analyze-output` |
| `-analyze-days <n>` | With `-analyze-latency` or `-analyze-tool-errors`: only the last n days; default 0 means everything |
| `-analyze-cache-lifetime <duration>` | With `-analyze-latency`: how long a provider is taken to keep a prompt prefix after its last use, default `5m`. A call that missed the cache after a longer pause is filed as idle rather than under whatever changed; raise it for a provider that keeps entries longer (an hour, say) |
| `-analyze-tool-errors <dir>` | Report tool-call errors across every session under a directory (searched recursively) and exit; the literal `sessions` means your own history. Per model and tool: calls, errors, error rate, and the errors by kind — invalid arguments (not valid JSON, or not fitting the schema), cut off (the reply hit its output limit), unknown tool, denied (including nobody answering), timed out, stopped by the sandbox, aborted, failed on its own. Kinds are told apart by the fixed wording the loop, the gate and the tools use; a reason a person typed when rejecting cannot be recognised and lands under failed. Reads the text of failed results only to sort them and prints none of it. Shares `-analyze-days`, `-analyze-format` and `-analyze-output` |
| `-latency-probe` | Measure `-model`'s time to first token and exit: one short question sent bare, with the system prompt, with the default tools declared natively, and with the same tools written into the prompt (text protocol), interleaved, ending with how many seconds the tool declarations add. Makes real model calls; progress goes to stderr, `-analyze-format json` prints JSON |
| `-latency-probe-rounds <n>` | With `-latency-probe`: how many times each shape is sent, 1-20; default 3 |
| `-latency-probe-efforts <list>` | With `-latency-probe`: comma-separated `reasoning_effort` values (e.g. `low,high,max`) compared on a planning request; default none |
| `-sessions` | List saved sessions and exit |
| `-skills` | List discovered skills and exit |
| `-skill <path>` | Load a skill from the given path (file or directory); repeatable |
| `-no-skills` | Do not scan default skill directories (`-skill` ones still load) |
| `-project-skills` | Also load `./.pogo/skills`; off by default |
| `-memory` | Print the agent's memory notes and exit |
| `-no-memory` | Do not give the agent a memory directory |
| `-project-memory` | Also use `./.pogo/memory`; off by default |
| `-read-root <dir>` | Extra directory the read-only tools (read/ls/find/grep) may reach, outside the working directory (tool installs, data mounts); repeatable; composed with `POGO_READ_ROOTS`, which is how subagent children inherit the roots |
| `-checkpoints-prune` | Discard this workspace's rewind points beyond the retention policy; exit |
| `-spill-prune` | Discard spilled tool output older than the retention policy; exit (see "Automatic spill cleanup") |
| `-spill-prune-days <n>` | Override `-spill-prune`'s retention in days without saving it to prefs.json |
| `-no-citations` | Do not stamp tool results with source labels, and do not ask the model to cite them |
| `-verify-finish` | Send the completion audit; off by default. When on: if a run changed files with `write` or `edit` and no command has succeeded since (a line whose exit status is not the check's own does not count: `tests | tail -5`, `tests; echo done` and `tests || true` exit 0 whatever the tests did), the model is reminded once, at the moment it tries to finish, to audit the change (treat completion as unproven, find evidence for each requirement, do not pass by editing tests, say what could not be verified), with the list of changed files and which of them are test files. At most once per run, and it blocks nothing; sessions with no `bash` tool are left alone. It is not sent where nothing near the change could be run: no test file, by its name, and no build or test manifest (`go.mod`, `Makefile`, `pyproject.toml`, a `package.json` with a `test` or `build` script, and the like) beside the changed files or in a directory above them up to the working directory. There the reminder can only buy a re-reading. In web mode it is also not sent while a message from the user is queued behind the run, so that the message does not wait a round longer. In web mode the flag turns it on for every conversation; a single Agent can turn it on for itself with `verify_finish: true` in its definition. Why off: measured on six tasks with a trap in each (`finish-v1`), it changed no outcome and cost 28% more model calls |
| `-web` | Launch the browser UI (see section below) |
| `-listen <addr>` | Listen address for `-web`; default `127.0.0.1:7777` |
| `-gate-timeout <dur>` | In a run nobody is in (a scheduled task, a workflow, a sentinel, or under `-unattended`), how long a tool call waits for confirmation; default 5m, timeout is treated as denied. A conversation a person is in (one they started, one the assistant handed on, a group) does not expire: it waits until they answer or the run is stopped, with no budget on a batch's confirmations and without counting the wait toward the run's time limit |
| `-unattended` | With `-web`, treat every conversation as one nobody is in: confirmation cards expire after `-gate-timeout` and are refused, as in a scheduled task. For evaluations and tests |
| `-run-idle-timeout <dur>` | With `-web`, stop a run that has shown no activity for this long while nobody was being waited on for an approval or an answer; default 15m, `0` turns the rule off. Do not set it below the longest a command may run (10m) |
| `-run-timeout <dur>` | With `-web`, the longest one run may last, in wall clock (time spent waiting on a person included); default 2h |
| `-followups` | Generate follow-up suggestion chips with an asynchronous model call after a run ends (`-web` only); default on. Off leaves the starters.json rule matching as the fallback |
| `-context-edit <auto\|off\|n>` | Discard older tool output once the prompt exceeds this size; default `auto` (four-fifths of the model window). See "Context cleaning" |
| `-compact <off\|auto\|auto:N%\|auto:N>` | Arm automatic compaction (default `off`: manual `/compact` only): `auto` triggers between runs at the window minus max(16384, a twentieth of the window), compacts and replays the same prompt once on context overflow, and trips a breaker after 3 consecutive failures. See `docs/auto-compact.md` |
| `-compact-idle` | `-web` only, on by default: a conversation someone has open is compacted as soon as a run ends, so the next message does not wait for the summarising call; `-compact-idle=false` keeps only the check before a run. No effect with `-compact off`. See `docs/auto-compact.md`, section 7 |
| `-experiment <name[,name…]>` | Switch on trial behaviours, all off by default and there only to be compared with the default on a real model: `summary-prefix`, `clear-keep=N`, `clear-keep-tokens=N`, `recall-hint`, `tidy-hint`, `nested-instructions`, `memory-provenance`, `memory-outside`. Taken by the command line and by `-web`, where it applies to every session; an unknown name is an error. What each does and how to measure it: `docs/experiments.md` |
| `-web-dev <url>` | Reverse-proxy non-API routes to a vite dev server |
| `-web-panel <name=url>` | Show an external web app in the dock's panel container (repeatable); reverse-proxied at `/panels/<name>/`, same origin as the page |
| `-hash-password` | Read a password from stdin, print a users.json account line, and exit (see "Password login") |

## JSON Output: `-mode json`

`-mode text` (the default) prints the final answer (the last assistant message with text) to stdout as-is once the run ends: no thinking, no tool output, no colour codes. `-mode json` only swaps that consumer: **stdout emits one JSON event per line, the first line being a session header**, the rest being loop events.

```bash
pogo -mode json -p "find dead links in the README" | jq -c 'select(.type=="tool_start") | {name, args}'
```

Two rules decide whether this can be trusted by programs:

**stdout carries only data.** Everything meant for humans — the `resumed` notice, drift warnings, retry notifications — goes to stderr. This holds in `text` mode too: the `resumed` line used to print on stdout, so `pogo -resume last -p ... | jq` got a non-data first line; that was a bug, fixed along the way.

**Event names share one contract with the browser UI** (the `wire` package). `turn_start` / `thinking` / `token` / `message` / `tool_args` / `tool_start` / `tool_partial` / `tool_end` / `user_message` / `run_end` — these 10 names have a single definition; the SSE stream and the JSONL stream do not speak two dialects. Tool arguments, even when the model emits broken JSON, are wrapped as a string before going out — one bad tool call should not make the whole stream unparseable.

Both modes require `-p` or piped input; otherwise pogo prints a usage hint and exits 1. `-quiet` is a no-op in `json` mode and warns on stderr — filtering events would hand consumers a stream with holes.

### Why a run ends: `run_end.end_reason`

`run_end` carries two reason fields, and they **do not answer the same question**:

| Field | Whose vocabulary | What it answers |
|---|---|---|
| `stop_reason` | the provider's | why **this one reply** ended (`end_turn` / `tool_use` / `max_tokens` / `aborted` / `error`) |
| `end_reason` | pogo's own | why **this one run** ended |

Only the latter can express "turn limit" — that is a harness-level decision with no counterpart in the OpenAI protocol. So a run hitting `-max-turns` used to look like this in production: `stop_reason` was absent, and only a line of English prose sat in `error`.

```bash
pogo -mode json -p "..." | jq -r 'select(.type=="run_end") | .end_reason'
```

Ten values, and **what to do when you see each**:

| `end_reason` | Meaning | Suggested action |
|---|---|---|
| `completed` | the model finished, no pending injection | done |
| `turn_limit` | hit `-max-turns` | continue: transcript is intact, start a new run to pick up |
| `token_budget` | hit `-token-budget` | continue |
| `cost_budget` | hit `-cost-budget` | continue |
| `time_budget` | hit `-time-budget` | continue |
| `max_tokens` | the model's own output cap truncated the reply | continue (you are continuing a sentence, not a task) |
| `empty_reply` | the model ended its turn with nothing (no text and no tool call; thinking alone counts as nothing). The first time it is asked once; a second empty reply in the same run, or a first one with no turn left to ask in, ends the run under this reason instead of `completed`. One empty reply is not counted: the model had already answered, a finish-time reminder (the task list, the completion audit, a reviewer's findings and the like) asked it to look again, and it came back with nothing, having called no tool and heard nothing new from the user. That means it has nothing to add, so the answer it gave stands: the run ends `completed` and its last reply is that answer | **intervene**: no allowance ran out, and re-running unchanged just asks again |
| `stagnation` | 2N identical rounds in a row (the model was told at N), or one tool failing twice `-tool-failure-limit` times in a row | **intervene**: re-running with nothing changed will trigger it again at the same turn |
| `context_overflow` | prompt too large, and forced cleaning has nothing left to clean | **intervene**: what helps is `/compact`, which is a separate mechanism |
| `transport_error` | the model call failed (network, auth, 5xx) | stop: this is not a task problem |
| `aborted` | ctx cancelled (Ctrl-C, run timeout, server shutdown) | stop: someone stopped it on purpose |
| `internal_error` | a panic on the run's own goroutine, recovered (a bug in the host, not a task problem). This run ends; the process and every other conversation go on. Tool calls left without a result are given one that says they were not completed, so the conversation can continue. A panic inside a tool is not this: it is that one call failing, and the run goes on | stop: read the stack in the server log first |

The last four are the reason this field exists. The most natural reading — "retry on anything not equal to completed" — is wrong for all four, and wrong in different ways: two spin in place, two burn money repeatedly on a condition that was never cleared. The classification table lives in `agent/endreason.go`, and one test requires every value to be registered in the table, so adding a new value forces you to answer "what should a driving script do with it" — it cannot silently inherit a default.

**Unregistered values are always treated as "stop".** The cautious direction is asymmetric: an unattended driver that stops because it cannot read a value costs one stuck task; continuing costs an unbounded number of runs.

`stop_reason` is unchanged and is not replaced by this field — both are emitted. `end_reason` is **additive**; consumers written before this field existed see no difference.

## One-Shot Commands

The slash commands of the interactive terminal mode were removed with the TUI. Two slash forms still work in `-p`:

| Form | Description |
|---|---|
| `-resume <path> -p /compact` | replace the session's conversation with a summary. Costs one model call; the full record stays in the session file. See "Compaction" |
| `-p "/skill:<name> [args]"` | inject a skill's full instructions into the prompt |

The other former command words (`/model`, `/models`, `/usage`, `/skills`, `/auto`, `/strict`, `/standard`, `/help`, `/exit`, `/quit`) are refused as a `-p` prompt with exit 1 rather than sent to the model as text. Their capabilities are flags: `-model`, `-models`, `-skills`, `-h`; approval modes exist only under `-web`.

## Retry

408 / 409 / 429 / 5xx / connection errors are retried automatically, default 3 times (the whitelist in `llm/retry.go`; 408/409 are on it because a request timeout or a transient conflict is not the caller's fault). Parameters taken from the official SDK's implementation:

- Prefer the server's `Retry-After-Ms` / `Retry-After`; fall back to local backoff only if absent
- Local backoff `500ms × 2^n`, capped at 8 seconds, then **minus** up to 25% jitter (guarantees it stays under the cap)
- Other 4xx are not retried (400/401/403/404 are problems with the request itself; retrying only burns quota)
- Ctrl-C during backoff returns immediately, no dry waiting

Retries are logged to stderr, so rate limiting doesn't look like a hang:

```
… retry 1/3 in 1s: 429 Too Many Requests: rate_limit_error: concurrency limit reached
```

**One streaming detail**: once content has already been output to the screen, a mid-stream break does not replay the request, otherwise output would be duplicated. Generic SDKs retry at the HTTP layer and cannot do this.

