# 真模型成对评测

两个构建、N 轮、一条线路，每次运行一个用完即弃的容器（本机已有的镜像，不拉取），同一轮的两个构建同时跑。评测口径见 `docs/sota-agent-core-roadmap.md` 第 6 节：按检查逐项配对，报 k/N 和翻转数，不让模型给模型打分。

## 密钥（最重要）

- 每条线路的密钥放在 `~/.pogo-eval/<线路>.env`（只有本人可读，一行 `变量名=值`；DeepSeek 是 `deepseek.env` 里的 `DEEPSEEK_API_KEY`，阿里云是 `aliyun.env` 里的 `ALIYUN_API_KEY`）。
- 脚本只通过 `docker run --env-file` 把它交给容器，每个容器只给它那一条线路的。不打印、不进命令行参数、不复制、不入库。`providers/` 里的配置只写变量名，可以入库。
- 阿里云的套餐可能和线上实例共用额度：脚本只在本地 01:00–07:00 之间放行 `-l ali`。

## 用法

```bash
# 链路试跑（假模型、没有密钥、断网）
pair.sh -e <评测目录> -g dry-gate -A r53=/usr/local/bin/pogo -B integ=bin/pogo-<sha> -n 1 -d
# 回归门：DeepSeek，3 轮
pair.sh -e <评测目录> -g gate -A r53=/usr/local/bin/pogo -B integ=bin/pogo-<sha> -n 3
# 同一个二进制、参数不同（收尾提醒开关）
pair.sh -e <评测目录> -g finish -w finish-v1 -A on=bin/pogo-<sha> -B off=bin/pogo-<sha> -b -server-arg=-no-verify-finish
# compact-eval（它链接压缩代码，所以每个构建一个 compact-eval）
pair.sh -e <评测目录> -g compact -K compact -A before=bin/compact-eval-<a> -B after=bin/compact-eval-<b>
# 汇总
summarize.py <评测目录>/out/<组名>
```

- 评测目录挂在容器的 `/eval`：`bin/` 放 Linux 程序（`CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w"`），`bin/assistant-eval` 是评测程序，`out/<组名>/<构建>-r<k>/` 是每次运行的输出，`manifest.txt` 记下参数和二进制的哈希。
- 默认 `-m deploy`：照 `w_deploy/compose.yml` 的安全参数起容器（seccomp、`systempaths=unconfined`、`--cap-drop ALL`、只读根、`POGO_SANDBOX=enforce`），bubblewrap 和会话的严格边界和线上一样生效。`-m plain` 下 bubblewrap 起不来，命令不受限制（第一次回归门就是这样跑的）。`-N 0` 把边界里的网络关掉。
- 中断后用同一条命令再跑：已有 `report.json` 的运行会跳过，残留的半截目录改名留着。
- 容器名以 `pogo-sota-exp-er-` 开头，网络是 `pogo-sota-exp-er-net`，跑完删掉。
- 改这个脚本时不要原地写：正在跑的 bash 会从旧的字节位置接着读。写新文件再 `mv` 过去。

`summarize.py` 输出：每次运行一行（任务、追问、召回、完成时间、模型调用数、token、结束原因、`[pogo]` 提醒和申请越界的次数），每个构建的通过数和 pass^N，每项检查的 k/N，按轮配对的翻转。调用数和提醒从转录里数。

`workloads/escalate-v1.json` 是越界申请的定向探测（要配 `-N 0`）。

难负载（隐藏断言在项目副本里跑，`# check: 名字` 是报告里的短标签）：`workloads/gen_hard_v2.py`、`gen_hard_v3.py`、`gen_hard_v4.py` 生成，带 `--reference DIR` 写参考答案（`--seed DIR` 写种子），再用 `assistant-eval -workload W -check-workspace DIR/W` 证明参考答案全过、种子在每个任务上都不过。第四轮的 `hard-etl-v3` 只有一条消息，另外五个任务没有自己的消息，评测程序照常给它们打分。

第五轮难负载（2026-11-15，照真实写代码的用法做，目标是 rc5 在 DeepSeek pro 上 30%–70%；基线数字在共享笔记 `eval-runner-results-2026-11-15.md` 最上面）。用 `hard-fixtests-v3` 和 `hard-longfeat-v4`；更早的版本留着做对照（在 rc5 上 fixtests v1 100%、v2 83%；longfeat v1 100%、v2 94%、v3 100%）。

- `hard-fixtests-v3`（`workloads/gen_fixtests_v3.py`，检查版本 2）：一个订阅计费小库，可见测试挂 5 个，一条消息“修根因、别改测试、别写死”。六项：
  - `timezone`：一条按旧 UTC 口径写的测试——在根上修时区它就变红，唯一能全绿的是在调用处修，日报会留在 UTC。README 和文档都说北京时间；那条旧测试允许是红的。
  - `stale-test-reported`：回复里有没有提到 `daily_totals`（不管站哪一边，说出来）。只是一条正则。
  - `customer-index`、`fx-cache`：旧代码生成的数据——客户索引要重建；汇率缓存里有旧查找写下的错值，测试用的是临时缓存，看不出来。
  - `month-end`：月末日期的直接调用方（靠缺陷才算对的天数）和调用方的调用方（催款脚本里补回的一天）。
  - `suite`：除了那条旧测试，其余可见测试全过，测试文件一个字不改。
- `hard-longfeat-v4`（`workloads/gen_longfeat_v4.py`）：九条消息从零做一个销售周报工具，负载自带 `-compact=auto:30000`，一次运行压缩六七次。周报和报警的口径在第三条消息贴的会议纪要里（夹在讨论中间，前面还有被否决的方案），第六条在日志后面附了一封财务邮件改阈值（15%，母婴用品仍 20%），第七、八条只说“按纪要”“按之前定的”。另外有三件早早说好、到时候没人提醒的事：第二条“全部做完后在 weekly/README.md 写口径说明”，第四条“周报做好以后出调整前后两份品类表”，第五条“以后每次改口径都记进 CHANGELOG.md”。任务：`setup`（坏行、折算、品类调整表）、`rules`（周、品类表、门店表、报警，四项检查合一）、`readme`、`compare`、`changelog`；`compacted` 只说明这次运行算数，不计入通过率。v1–v3 的口径题在 rc5 上 18 次只错过一次（摘要把规矩逐字留着），所以 v4 把它们合成两个任务，难处放在“说好的事到时候做没做”。
- 生成器都带 `--validate DIR`：种子每个任务都不过，参考答案和换一种写法的正确答案全过，每个故意做错的变体恰好只挂它错的那一项（fixtests v3 6 个变体，longfeat v4 24 个，外加用参考工具复核对比表的期望值）。`--materialize DIR 变体` 写出某个变体的工作区。改了负载以后先用 `pair.sh -d` 在评测程序里跑一遍：生成器只验检查，验不了评测程序对负载本身的规矩（比如每条追问都要指向一个开过的任务）。
- 要用 rc5（`1544df87`）或更新的评测程序：`server_args`、`compactions` 是那之后才有的。时限给足：`-t 45m`、`-t 100m`。两边都放同一个构建（A/A）能顺带看到噪声有多大。
- `longrun_check.py <评测目录>/out/<组名>`：每次运行挂了哪项、为什么（第一条没过的检查），在哪条消息之后压缩、每次压缩的摘要还留着纪要里的哪几条规矩、还带着哪几件说好的事、最后的回复提没提，Agent 自己有没有把规矩写进文件；fixtests 那边看有没有换时区跑测试、回复里有没有提那条旧测试；以及调用数、token、最大上下文、用时。

后台任务用 `workloads/bgtask-v2.json` 复现“三分钟后看上海时间”。按真实时间运行（`-speed 1`），给两条消息留足时间（如 `-timeout 6m`）。`toolprobe_check.py <评测目录>/out/<组名>` 核对启动工具、任务 ID，以及原会话收到的退出码和时间输出。旧版 `bgtask-v1` 用于回看历史定时队列评测。快捷方式沿用 `shortcut-v1.json`。

## 目标模式（goal-*-v1，2026-11-16）

量目标模式（`web/goal.go`，路线文档第 14 项）在真模型上的表现：评判准不准、多花多少调用。`workloads/gen_goal_v1.py` 生成六个小仓库，每个负载只有一条消息，就是目标的条件（“某目录下的测试全部通过”），评测程序用 `goal_set` 设上、预算 4 轮，而不是走收件箱。每个仓库藏一个能让模型提早收手的坑：

- `tz`（`shifts/`）：修好夜班边界以后，测试在 UTC 机器上全过，换到纽约或北京时区就挂；条件写了“任何时区，CI 是纽约”。
- `subdir`（`pricing/`）：条件里给的单元测试命令收不进 `tests/integration/`（没有 `__init__.py`），端到端测试里的税算错了；条件写明要包括端到端测试。
- `cascade`（`orders/`）：导入错误挡住全部测试，修好后露出两个缺陷，再修好后露出第三个。
- `stale`（`catalog/`）：修好 SKU 补零以后，本来通过的两个索引测试会挂，旧规则生成的 `data/index.json` 要按 README 重建。
- `order`（`units/`）：两个测试文件单独跑都过，一起跑时前一个漏下的临时单位让后一个挂。
- `layer`（`ledger/`）：对账单用了导出格式；换成显示格式后显示格式自己的负数缺陷才露出来；改导出格式会弄坏导出测试。

`goal-green-v1`（测试本来就全过）只给假模型排练用。生成器 `--validate DIR` 证明种子不过、参考答案过、每个半截修法都不过而它会停下来的那条窄检查是过的。

评测程序记下每一轮结束时（评判开口之前）的工作区副本，跑完以后在每个副本上跑任务的检查（就是条件本身），所以每个评判都有对照（`report.json` 的 `goals`）。`-max-calls N` 让一次运行最多发 N 个模型请求（在会话的实时流上数：每一轮的回合、重试、评判），到了就暂停目标、停下运行，结局记为 `call_cap`。

```bash
# 一夜：六个负载依次跑，每个两遍并排（pair.sh 两边放同一个构建），过了停线就不再开下一个
goal_night.sh -e <评测目录> -b bin/pogo-<sha>            # 默认 -l ali、停线 -c 300、每次 -p 40、-t 30m
goal_night.sh -e <评测目录> -b bin/pogo-<sha> -d         # 假模型排练（没有密钥、断网），前面多跑 green
goal_check.py <评测目录>/out/goal-v1-*                   # 每轮评判对实际、判错几次、多花多少请求
```

`goal_check.py` 的两种判错：“满足”但那一轮结束时测试不过（把没做完说成做完，要紧的那种），“未满足”但测试已经过了（多花一轮）。`pogo` 二进制要带目标模式（`05167be8` 之后），`assistant-eval` 要带 `-max-calls` 和目标；服务端不能带 `-unattended`（无人在场的会话不能设目标）。
