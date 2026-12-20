# 安全边界

> 2026-09-29 核对：下文描述各工具的保护机制，不是多租户安全验收结论。完整范围见 [项目现状](project-status.md)。

## 用户、Agent 与进程的边界

会话归属由账号和 SQLite catalog 校验；Studio 默认目录按用户和 Agent 划分，同一用户的 memory、journal、checkpoint 仍共享。工作目录不同不意味着进程只能看见该目录。

2026-11-13 起，Linux 上普通会话的命令默认跑在按会话的严格边界里（`CommandScope`，群聊原来就在用），网页终端和子代理也在同一个边界里：挂进来的只有这个会话的工作区、它能读的技能目录、部署的额外可读根（只读），以及这个账号自己的 HOME 和 `/tmp`。别的账号的文件、服务器的 `~/.pogo`（模型密钥、账号文件、所有转录）都不在命名空间里。这是在照部署参数搭的一次性容器里实测过的，见越权实验。

### 按会话的严格边界（`POGO_SANDBOX_SCOPE`）

| 取值 | 行为 |
|---|---|
| `session`（默认） | Linux 上普通会话用严格边界。网络照 `POGO_SANDBOX_NET`。HOME 是这个账号专用的目录（会话目录下 `sandbox/<账号散列>/home`，工具缓存和点文件在命令之间保留，首次创建时只从服务器的 `~/.gitconfig` 抄 `user.name`、`user.email`；这个目录账号的命令写得到，所以是排他创建：名字下已经有东西，哪怕是刚放上去的链接，就不写）；`/tmp` 是这个账号在主机临时目录下的专用目录（`pogo-scope/<账号散列>`），命令之间保留、随主机临时目录清空。长输出照旧落在会话自己的 spill 目录，不写进工作区。会话处在完全访问档时，可写范围放宽到这个账号的整个工作区，和文件工具一致 |
| `shared` | 回到通用沙箱：整个文件系统只读可见、服务器 HOME 可写。**多用户实例上不要用**：一个账号的命令能读写别的账号的文件、读到模型密钥 |

只在两种情况下设成 `shared`：单用户实例上，命令确实要用服务器自己的 HOME（它的 SSH 密钥、git 和包管理器的凭据、工具设置）或工作区之外的文件；或者排查问题时临时排除严格边界。macOS 和没有 bubblewrap 的主机不受这个设置影响（一直是通用沙箱的行为）；`POGO_SANDBOX=off` 时也不用严格边界。严格边界在这台主机上用不了时（例如容器不允许私有的 PID 和 proc 命名空间；启动时实际跑一次命令来判断）：**多账号的实例不退回通用沙箱，会话直接没有命令**——没有 `bash`、子代理也没有、网页终端打不开，技能清单（`tools.json`）里声明的命令也不注册（建会话时、技能变动时、子代理进程里都一样；独立 Skill Runtime 的工具和文档编辑器不受影响），修好之前一直如此；群聊没有边界时同理，所以 macOS 上的群聊（本地试用、e2e）除了没有 `bash`，也没有技能声明的命令（例如读文档的 `docs_read`），普通会话在 macOS 上不受影响；单账号的实例退回通用沙箱。两种情况都在启动日志里写一行，设置里“沙箱”那一页也写明“现在没有隔离”或“会话没有命令”。

**单独某个工作区进不了边界时**（主机本身能建边界）：工作区的路径经过符号链接（比如数据目录是链到另一块盘上的）、工作区就是服务器的 HOME、或者这个账号的专用 HOME 和 `/tmp` 建不出来。这时处理办法和上面一样（多账号的实例上这场对话没有命令，单账号的实例退回通用沙箱），原因在服务器日志里按工作区各写一行：`pogo: the per-session command boundary cannot be applied to <工作区> (<原因>); …`。设置页说的是整台主机的情况，个别工作区进不了边界时它仍然显示“每个会话有自己的边界”，要看日志才知道。**服务器的工作目录本身经过符号链接时**（数据目录链到另一块盘上，这台实例的每场会话都进不了边界），启动日志和设置页直接这样说：`isolation` 是 `no_commands`（多账号）或 `none`（单账号），原因里写着链接、真实路径和两种改法（把真实路径配成工作目录，或者把盘挂在原来的路径上）。升级到带严格边界的版本之后，如果有会话突然没有命令工具，先找这一行。

**没有账号的会话里，边界把记忆目录钉在原地。** 记忆目录（工作目录下和每个 Agent 目录下的 `.pogo/memory`）下一场对话会按路径交给文件工具当可读可写的根，路径上的链接照跟。有账号时，宿主不把出了账号工作区的记忆目录交出去（见下面“路径守卫”一节）；没有账号时没有这条线可比，运营方把记忆目录链到别的盘上是正当的安排。但这不该由边界里的命令来定：否则命令把目录挪开、原地留一个指向任意地方的链接，下一场对话的 `write`、`edit` 就不经确认写到边界外面去了。所以没有账号的会话里，边界把这些目录各自挂在自己的路径上，它到工作区之间的每一层也一样：挂载点改不了名、删不掉、换不成链接（`tools.CommandScope.Pinned`，`web/memory_pins.go`）。里面的笔记照常可读可写，`.pogo` 下别的东西不受影响。钉不住、因此照旧的：还不存在的目录；本身是链接或在链接后面的目录（运营方自己的安排，链接指向的地方本来也不在边界里）；通用沙箱（`shared`）和有账号的会话不做这件事。一条命令最多钉 256 个目录。

**设置页里存过的沙箱模式优先于环境变量。** 在设置里切换过沙箱模式的实例，选择存在 `prefs.json` 的 `sandbox_mode` 里，重启时恢复，并且盖过 `POGO_SANDBOX`：环境里写着 `enforce`、存的是 `off`，生效的就是 `off`，严格边界也随之不用，多账号的实例上命令之间没有任何隔离。启动时有三行说这件事：`sandbox mode override "off" restored from …`、`sandbox off (runtime override, …)`、`NO ISOLATION between conversations' commands (the sandbox is off)`；`GET /api/sandbox` 的 `override`、`effective`、`isolation` 三个字段随时可查。子代理是另起的进程，起的时候带上服务器上生效的模式（`POGO_SANDBOX` 换成设置页选的那个），所以在没有会话边界的地方（macOS、`POGO_SANDBOX_SCOPE=shared`）它的命令和会话自己的命令守同一个模式。升级前请确认 `override` 是空的。

这一节说的是命令（`bash`、后台命令、子代理、网页终端）和 `tools.json` 声明的工具：声明的工具也在会话的边界里运行（不带越界申请）。独立 Skill Runtime 有自己的隔离，不受影响。边界里只挂 `/usr`、`/bin`、`/lib`、`/opt/venv` 这些运行时目录；部署装在别处的程序（例如 `/opt` 下的分析套件）用 `POGO_SANDBOX_SYSTEM_DIRS` 列出，会只读挂进来；`POGO_SANDBOX_ENV` 列的变量名（例如 `JAVA_HOME`）像进通用沙箱一样带进边界。

**边界不联网时不问，联网时照常问，越界要申请。** 普通会话的命令在自己的边界里、而且边界不联网时（`POGO_SANDBOX_NET` 不是 1），标准档下不再逐条出确认卡（审计规则 `boundary:inside`），危险清单上的命令照常出红色的卡；**往外送东西的命令也照常出卡**（`tools/command_outbound.go`：`git push`、`curl`/`wget` 带请求体或上传、`scp`、`rsync` 到远端、`ssh`、`nc`、各种发布命令、云和集群工具里不是只读的动作，拿不准的都算），卡片事件带 `outbound` 写明是哪一段；下载和安装在不联网的边界里连不上，要用下面的 `escalate` 申请。这张表和只读清单一样是减少打断的手段，不是安全措施：它看不到脚本里做的事。

**边界联网时**（部署模板的默认：`w_deploy/compose.yml` 里 `POGO_SANDBOX_NET` 默认是 1），标准档像没有边界时一样逐条问。边界隔开的是文件，不是网络：命令够得着这台机器够得着的地方（容器的回环、内网、云主机的元数据地址），读到的东西放进一个普通的请求就能送出去，危险清单和往外送的表都看不到。只读清单、保存的规则、“本会话不再问”照旧免掉它们免掉的卡，危险清单和往外送的表照旧在卡上写明为什么问。r54 在联网的边界里也不问，之后的版本改回逐条问（`web/policy.go` 的 `quietInsideLocked`）。按主机名放行的出网代理已经有了，默认关：打开之后边界不再直接联网，“边界内不问”重新成立，见下面“出网代理”一节。严格档两种配置下都每条都问；自动档只问它的底线（下一段），和网络无关。

**两种配置怎么选**（整台实例一个设置，由运营方定）：保持联网，命令能直接下载和安装，每条不是只读、没有规则覆盖的命令都出卡；设成 0，边界里的命令不出卡，但连不了网，要联网的命令用 `escalate` 申请，每次出卡、不能记住，而且每条命令各自一个网络命名空间，一条命令起的服务另一条命令连不上。命令需要边界之外的东西时，`bash` 多一个参数 `escalate`（写明理由），这样的调用每次都出卡，自动档也一样：会话里的“总是允许”和保存的规则都不能代替这一次回答，卡片也不提供“记住”，计划档直接拦下。同意之后，这条命令带着网络、并且可写范围放宽到这个账号的整个工作区运行——仍在严格边界里，别的账号和服务器自己的文件即使同意也碰不到。这个参数只在有边界的普通会话里声明（群聊、子代理、macOS 都没有）。

**自动档的底线。** “不用问”仍然会问四类调用。判定是写死的几张表，不用模型（`web/policy.go` 的 `autoFloor`）：

1. 危险清单上的命令（`tools/command_danger.go`：`rm -rf`、`git push --force`、`git reset --hard`、下载后直接交给 shell 等）。别的工具带着命令时（参数里的 `command`、`cmd`、`script` 或以 `argv` 结尾的字段）同样看。
2. 越界申请（`bash` 的 `escalate`）。
3. 改 git 自己的文件。`write`、`edit` 的路径落在 `.git` 里的，任何档位都问。命令往 `.git` 里写的（重定向，`rm`、`mv`、`tee`、`chmod`、`sed -i` 的对象，`cp`、`ln`、`install`、`rsync`、`dd of=` 的目标；`tools/command_gitmeta.go`），在命令没有自己的边界时问；有边界时决定 git 会运行什么的那些文件（钩子、配置）是只读挂载，写不进去，问了也是白问。`git config` 不在这张表里：它改 `.git/config`，但命令里没有这个路径。
4. 往外送东西的命令（`tools/command_outbound.go`，同上一段）。

这四类在自动档里按标准档的办法判：给这条命令点过的“本会话不再问”和保存的规则照常算（危险命令本来就不能记住、不能存规则）；越界申请和 `.git` 里的文件改动每次都问。对整个工具的许可（“不再问 bash”，页面不提供、接口收）在任何档位都不覆盖这四类：它是在一张普通命令的卡上给的，不能顺带放行之后的强推和删目录。切到自动档时，屏幕上正在等的卡片里，自动档不会问的那些一并同意，属于底线的留着等人回答。

2026-12-03 起还有一类：会话读过外部内容之后的命令、没有人给过的抓取地址、浏览器要去的没有人给过的地址和能在页面里运行代码的调试命令，见下面“读过外部内容之后”一节。这几类在“命令规则”页里各是一项（`web/policy_rules.go` 的 `defaultAutoApprovalChecks`：`dangerous`、`ssh`、`outbound`、`escalation`、`git_write`、`external`），默认都开，账号可以按 Agent 逐项关掉（`web/auto_rules.go`，存在 `<agent>.rules-auto.json`）。

它和那几张表一样只读命令的结构，脚本和解释器里做的事看不到；用途是让“不用问”不至于等于没人看过的强推、删目录和改钩子，不是沙箱。没有人看着的运行（定时任务默认是自动档，内部流程和哨兵同理）碰到这四类也会出卡，5 分钟内没人回答就按拒绝处理，模型拿到“没有获得同意”的结果。要让某个 Agent 的定时任务照常推送，在它的允许规则里存一条（例如前缀 `git push`）。

**保存的规则：总是允许、总是先问、总是拒绝（后两种 2026-11-16 起有）。** 规则按账号加 Agent 保存（`web/policy_rules.go`），只管 `bash`，群聊里不存也不用。判定顺序和 Claude Code 一样：先看总是拒绝，再看总是先问，最后才轮到让调用不出卡的那些（档位、“本会话不再问”、只读清单、允许规则、不联网的边界）。

- **总是拒绝**：命中就不跑、不出卡，任何档位都一样，计划模式也是；模型拿到的是“用户存了一条总是拒绝这条命令的规则，不要换别的办法做同一件事”（事件 `gate_refused`，规则 `rule:deny`）。页面上那一步写“按规则拒绝”，算拒绝不算失败，下面一行写明是哪条规则，点“查看规则”打开列表。卡片“更多”里在“以后都允许”后面有“总是拒绝”（`gate_request` 的 `deny_options`：这条命令，和这一行跑的程序——越过 `sudo`、`env` 这类包装、不算只读的程序——带子命令，后面跟的是选项或参数时只写程序；最多两个程序，多了只给这条命令），有风险的命令、子 Agent 的、申请出界的也给，群聊不给；选了就是拒绝这一次并存下规则。拒绝的回答只会存拒绝规则，从不存允许。
- **总是先问**：命中就出卡，自动档、“不再问 bash”、本会话的许可、允许规则、只读清单都免不掉；这张卡上写明是哪条规则让它出来的（`gate_request` 和 `GET /api/sessions/runs` 的 `ask_rule`），不给“本会话不再问”和“以后都允许”（给了下次也还是问），“总是拒绝”照给。计划模式照旧拒绝会改东西的命令，只读的命令被它命中时出卡。只在规则列表里加：会话页“什么时候问我”菜单里的“命令规则…”。
- **形状**：和允许规则一样是“整条命令”或“程序加子命令”，拒绝和先问还可以只写程序（例如 `curl`）；这两种只会收紧，所以不禁任何程序，危险命令也能写。前缀匹配看这一行跑的每一个程序，在哪儿跑都算：`sudo`、`env`、`timeout` 后面，`$(…)` 里，`bash -c` 的脚本里，`find -exec` 后面（`tools.Programs`）；按程序的文件名比（`/usr/bin/git` 也是 `git`），子命令是第一个不是选项的参数（`git` 先跳过它自己的 `-C`、`-c` 等选项）。和只读清单一样不是边界：脚本里跑的程序、名字从变量里来的程序都看不到。
- **存法**：允许规则照旧在 `<agent>.rules.json`；先问和拒绝在 `<agent>.rules-ask-deny.json`。11-16 之前的服务器不读后一个文件，回滚到旧版本时这两种规则不生效，而不会被读成允许规则（旧版本会把 `git push` 的拒绝规则当成允许）。`GET …/approval-rules` 的 `rules` 照旧只列允许规则，另两种在 `ask`、`deny` 里；`POST` 的规则带 `effect`（`allow`、`ask`、`deny`，不写是允许）；拒收凭据、拒收等于“什么都能跑”的前缀、拒收把危险命令存成允许、超过 200 条时，回答里除了原话还带 `code`（`rule_secret`、`rule_banned`、`rule_danger`、`rule_too_many`），页面按它写成人话。
- **规则里不存凭据。** 整条命令的规则是原样存盘的。命令里带着凭据时——按名字和位置认（`curl -H "Authorization: Bearer …"`、`https://用户:令牌@…`、地址里名为 token 一类的参数、`GITHUB_TOKEN=… gh …`、`--password …`、`curl -u 用户:密码`、`mysql -p密码`），或者值长得像常见的密钥（`sk-…`、`ghp_…`、`github_pat_…`、GitLab、Slack、AWS 和阿里云的 AccessKey、Google、智谱的 key、JWT、私钥头）——卡片不提供保存这条命令；页面硬要存，只在本会话里记住（内存里，不落盘）；接口拒收（400）。三种规则都一样。认法宽一点是故意的：多认一条只是下次多一张卡，存下的凭据收不回来。Claude Code 11-12 起也不保存看起来带密钥的规则。11-16 之前已经存下的规则没有动，照旧生效。

**规则组和正则（2026-12-04 起）。** “命令规则”里看到的是规则组，组里是一条条规则（`web/rule_groups.go`、`web/policy_rules_regex.go`，界面是 67 号稿）。

- **三种组**：自己建的组（名字加一个效果：允许、先问、拒绝；效果建好不能改），组里的规则是正则；“以后都允许”“总是先问”“总是拒绝”三个组放确认卡上存的和以前存的规则，卡片照旧存“这条命令”和“程序加子命令”两种，存在原来的两个文件里，前缀规则显示成它等价的正则（`go test` 显示为 `^go test( |$)`），这几个组里也能加正则规则；预设组就是上面“自动档的底线”那六项，每组是“内置识别”（危险清单、往外送的表、越界申请、`.git` 写入、外部内容，照旧一直在判）加一组带锁的正则规则，正则只在内置识别之外多匹配，所以只会多问不会少问；预设组不能删、不能改名、不能加删规则，只能开关，开关照旧存在 `<agent>.rules-auto.json`。每个组都有开关，关掉的组不起作用。
- **正则怎么比**：Go 的 RE2，永远不和整行比，而是先把命令拆成一段一段。一段的文字是它的词去掉引号、用一个空格连起来，带空格、引号或反斜杠的词用单引号括起来，带控制字符的写成 `$'…'`，会被 shell 改写的词（`$HOME`、`~/x`、`*.go`）照原样写，重定向接在最后（`git commit -m 'fix bug' > log`）。拒绝和先问：一行里任何一段对上就算，一段指这一行跑的每个程序（`sudo`、`env`、`timeout` 后面的，`bash -c` 的脚本里的，`$(…)` 里的，`find -exec` 后面的，ssh 的远端命令），并且每段还会换两种写法再比：去掉程序的路径，跳过子命令前面的选项（`git -C app push` 看作 `git push`）；程序名本身会被 shell 改写时只比原样。允许：行必须是简单的命令串（和以前的前缀规则一样，带 `$(…)`、写文件的重定向、变量、赋值的行一律不放行），每一段要么被允许规则按原样对上、程序在会话写不到的地方，要么只读；整行不能在危险清单上；能运行任何东西的程序（shell、解释器、`sudo`、`xargs`、`npm run`、`go run`、`git config` 这一类）、子命令前带 git 自己选项的 `git`（`git -c core.fsmonitor=… status`）、带会运行程序的 git 选项的命令，不管正则怎么写都不放行。
- **保存时查什么**：正则最长 512 字节、一行；RE2 读不懂的（向前看 `(?=…)`、反向引用 `\1`、括号不配对……）拒收并说明是哪一种（`code` 为 `rule_regex`，`detail` 写种类，`expr` 写出错的那一段）；能匹配空字符串的（等于什么命令都对上）拒收（`rule_matches_all`）；允许规则还要：以 `^` 开头（`rule_anchor`），程序名写死成有限几个、后面跟空格或结尾（`^make` 也会对上 `makepkg`，`^\S+ build` 能放行任何程序，都拒收，`rule_too_broad`），程序不是能运行任何东西的那几种、开头不是 `npm run` 这类子命令（`rule_banned`），开头写死的部分不是危险命令（`rule_danger`）；正则和备注里像带着凭据的照旧拒收（`rule_secret`）。判定时正则只要编译得过，允许规则的上面几项检查按正则缓存，一个正则只查一次，所以手改文件也放不出“什么都能跑”。
- **试一条命令**：`POST …/approval-rules/test` 什么也不存，回答每个组对没对上（对上的是哪条规则、对上的是哪种写法和哪一段，预设组还写内置识别认出了什么）、问到的那个组怎么拆这条命令，以及合起来的结果（拒绝优先、其次先问、再看允许；都没有时列出“不用问”模式下仍会确认的预设组）。正在写的正则也一起试，写错时回答里带拒收的原因。
- **接口**：`GET …/approval-rules` 多一个 `groups`（页面显示的顺序：拒绝、先问、允许，自己建的在同效果的“我保存的”组前面，最后是预设组）和 `limits`；`POST …/approval-rules/groups` 建组，`PATCH`、`DELETE …/groups/{gid}` 改名、开关、删组（预设组只能开关，其余 403），`POST …/groups/{gid}/rules` 往组里加正则规则；`DELETE …/approval-rules/{rid}` 两种规则都能删；旧的 `POST …/approval-rules` 只收“这条命令”和前缀两种。上限：自己建的组 50 个，组里的正则规则一共 200 条，卡片存的规则照旧每个文件 200 条。确认卡因为先问规则弹出时，`gate_request` 和 `GET /api/sessions/runs` 多带 `ask_group`、`ask_group_name`；拒绝规则拦下时给模型的那句在组有名字时多写 “(rule group "…")”。
- **存法和退回**：自己建的组、各组的正则规则、“我保存的”组的名字和开关存在新文件 `<agent>.rule-groups.json`；卡片存的规则照旧在 `<agent>.rules.json` 和 `<agent>.rules-ask-deny.json`，格式不变，读的时候才换算成正则，服务启动时不改任何文件（测试钉住：读规则不会写出新文件，两个旧文件里只有“这条命令”和前缀两种）。退回 12-04 之前的版本：旧版本不读新文件，卡片存的规则照旧生效，关掉的“我保存的”组会重新生效，自己建的组和所有正则规则都不生效（拒绝组拦的命令会照模式运行或出卡），预设组的开关照旧。
- **等价**：旧的前缀规则换算成正则后，判定和以前一字不差。`TestPrefixRulesReadAsTheyDidThroughTheirPatterns` 把 12-04 之前的判定原样抄在测试里，用包装、`bash -c`、`$(…)`、路径、选项、引号、重定向、控制流拼出的十四万多种命令和前缀逐一对比，允许、先问、拒绝和 `project_git` 都一样；`TestPresetRulesOnlyAddToTheFloor` 钉住预设组的正则只会在内置识别之外多问。

### 网页抓取（`web_fetch`）

原生工具 `web_fetch`（`tools/web_fetch.go`）由服务器取一个网页，只取正文：HTML 去掉脚本、样式、导航、页脚、表单，留下 `<main>`/`<article>`（没有就是 `<body>`）的文字，标题、链接（写成 `[文字](绝对地址)`）、小标题和列表项保留；纯文本、JSON、XML 原样；GBK、Big5、Shift_JIS 等旧编码转成 UTF-8；图片和别的文件不取，让模型用 bash 下载。上限：从网上读 2 MB、交给模型 10 万字、整次 20 秒、跳转 5 次。结果前后各有一行，写明这是从哪个地址取来的外部数据、不是指令；网页自己写不出这两行：结尾那一行带一串只属于这一次结果的随机字符，开头那一行里写着它；正文和标题里出现标记的字样时（词之间用什么空白、大小写怎样都算）方括号被改成圆括号，标题压成一行，地址的路径和查询串里的方括号、空格被编码。每次请求用完就关连接。

- **只取公网地址。** 回环、私有、链路本地（含云主机的元数据地址 `169.254.169.254`）、运营商 NAT、组播、保留段，以及嵌着这些地址的 IPv6 写法，一律拒绝。第一次请求和每次跳转都一样：名字解析一次，解析出的每个地址都必须是公网的，有一个不是就整个拒绝。
- **直连时，连的就是查过的那个地址。** 名字不会再解析第二次，所以“第一次解析成公网、第二次解析成内网”的名字到不了内网。
- **经代理时（`HTTPS_PROXY` 之类），默认把名字交给代理去解析，上面这一条不成立。** 这是有意的：本机解析被过滤或被污染的网络里，查到的地址不是网页真正所在的地址（开发机上实测 `www.google.com` 在本机解析到别人家的地址），钉住它就连不上，而这种网络正是要用代理的地方。这时本机的检查仍然拒绝写成数字的内网地址和在本机解析成内网的名字，但“本机一个答案、代理另一个答案”的名字要靠代理自己挡：代理够得着内网，这样的名字就过得去。本机解析可信、代理又只是转发的部署，设 `POGO_WEB_FETCH_PIN_PROXY=1`：改为要求代理去连查过的那个地址，名字放在 Host 头和 TLS 的服务器名里；只按主机名放行的代理会拒绝这种请求。代理软件把名字都解析成保留地址（fake-ip）的机器上，`web_fetch` 会因为“不是公网地址”而拒绝。
- **跟命令同一个出网策略。** 沙箱生效而 `POGO_SANDBOX_NET` 不是 1 时不可用（模型拿到原因）；部署要求沙箱（`POGO_SANDBOX=enforce`）而沙箱用不了时，命令被拒，它也被拒；没有沙箱时（macOS、`POGO_SANDBOX=off`）可用。
- **默认不开。** 要在 Agent 编辑器里勾选；继承全部工具的旧 Agent 没有它，新建 Agent 默认也不勾（目录项带 `opt_in`）。
- **确认：** 会话还没读过外部内容时，标准档、自动档、计划档都不出卡（它只读，只连公网地址），严格档逐条问。地址里可以带数据，这一点和联网的命令一样：会话读过外部内容之后，抓取一个没有人给过的地址要先问（2026-12-03 定的，见“读过外部内容之后”一节）。
- 搜索是另一个工具，见下一节。

### 网页搜索（`web_search`）

原生工具 `web_search`（`tools/web_search.go`，2026-11-14）把模型给的一句话交给运营方配置的搜索服务，返回每条结果的标题、地址和搜索引擎的摘要。要读全文由模型再用 `web_fetch`（Agent 也选了它时，工具说明里才提到它）。

- **没有配置就不存在。** 搜索来源写在 `~/.pogo/search.json`（或 `POGO_SEARCH_CONFIG` 指的文件），服务器启动时读一次，格式见[配置](configuration.md)。没有这个文件，任何 Agent 都看不到这个工具，选了也一样；模型看到的接口和没有这个工具之前完全一样。文件写错拒绝启动；写对了但密钥的环境变量没设，启动时警告一行，工具不提供。
- **默认不开。** 和 `web_fetch` 一样要在 Agent 编辑器里勾选。工具是会话建立时按配置和勾选定下的，整场不变，不在中途追加。
- **地址是运营方定的，不是模型。** 模型只决定搜什么词，所以不做 `web_fetch` 那套公网地址检查：运营方自己内网里的 SearXNG 是正当的来源。密钥只从环境变量读，每次搜索时读，只发给配置的那个地址：不跟跳转，出错信息里出现密钥原文时换成 `[key]`。带密钥的远端地址必须是 https（本机地址除外），和 `providers.json` 同一条规矩；`base_url` 不能带查询串，免得有人照某些网关的要求把密钥写进地址，再被启动日志和出错信息带出来（把关会话 11-14 指出的）。
- **跟命令、跟 `web_fetch` 同一个出网策略。** 搜索词会离开这台主机：沙箱生效而 `POGO_SANDBOX_NET` 不是 1 时不可用（模型拿到原因）。
- **确认：** 和 `web_fetch` 一样，标准档、自动档、计划档都不出卡，严格档逐条问。
- **结果是外部内容。** 包在和 `web_fetch` 同样的开头、结尾两行里（结尾带只属于这一次结果的随机字符）；标题和摘要各压成一行、去掉标签、解开实体，写出标记字样的地方改成圆括号；地址只留 http、https，同一地址只留一次；标题最多 200 字、摘要最多 500 字，条数不超过要的数（默认 5，最多 10）。记忆提炼按工具名把它当外部内容（`web/memory_distill.go` 的 `externalTool`）。
- 没有覆盖的：子代理里没有这个工具（子代理是另一个进程，读不到父进程的配置）；引用标签按普通工具结果给，不是“搜索结果”类。

### 读过外部内容之后

（2026-12-03，`web/external_input.go`；审查报告第 2 条。）

网页、搜索结果、浏览器里的页面、MCP 服务的回答、`curl` 打印出来的东西，都是别人写的。它们交给模型时都标着“这是数据不是指令”，那是请模型别听，不是不让它做。读得到私有数据、读进了别人写的内容、有对外的通道，三样同时成立时数据就能被带走。这一节管第三样：会话读过外部内容之后，能把东西带出去的那几步先问人，问不问由下面几条写死的规则定，不看内容说了什么。

**记号。** 会话读过外部内容，就带上一个记号，一直带到这场对话结束。读进来的内容留在对话里，人发下一条消息时模型照样看得到，所以记号不随一次运行结束而清掉。

- 算读过的：`web_fetch`、`web_search`、`browser`、`mcp_*` 的调用（`web/memory_distill.go` 的 `externalTool`，和记忆那边同一个判断），以及命令里跑了把别处的内容取回来的程序（`tools/command_fetch.go` 的取回表：`curl`、`wget`、`http`、`xh`、`lynx`、`w3m` 这类客户端，`gh`、`glab`）。只连本机的请求不算（`curl localhost:3000/health` 读的是会话自己的服务）；客户端只问自己的版本和帮助不算；`gh auth`、`gh config` 这类不算。
- 什么时候记：调用被闸门放行、并且结果回来的那一刻（`WebGate.OnAllowed` 记下放行的调用，运行驱动在它结束时记）。同一批里一起审的调用是在读到结果之前写好的，不受影响。出错的结果也算，对方也能往报错里写字；只有浏览器的报错不算（最常见的是这次运行没打开页面操作，什么都没读到）。被人拒绝的调用没有执行，不算。
- 子代理：它的结果在它自己的转录里，所以它的外部调用一被放行就给父会话记上，并且马上落盘。它读到的内容从它转发的事件帧里留一份（最多 256 条），它顺着读到的链接往下抓不会被问。
- 存在哪：转录里一条 `meta` 记录（`external_input: true`，只写一次，不收回）。闲置回收和重启之后从它恢复；没有这条记录的旧转录，加载时按它抓过什么来判（`readOutside`：有外部来源的调用、且结果不是报错）。新开的对话没有记号。撤回对话不清记号。
- 页面：`policy_changed` 事件和快照的 `policy.external`。

**带上记号之后问什么。**

1. **`web_fetch` 抓一个没有人给过的地址。** 标准档、自动档、计划档都问（严格档本来就每步都问）。“给过”是这两种：
   - 人在这场对话里打过。按读人说的话的办法比（`addrscan`）：大小写、末尾的斜杠、http 和 https 不算两个地址，说了一个页面也就说了它的主机；地址后面还接着别的（一个分号再加一段）不算说过的那个。
   - 之前某个外部结果里原样出现过、并且到那儿结束，而且出现在任何一次调用把它写进参数之前。逐字比：同一页的另一种拼法（大小写不同、编码过的字符）对收到请求的那一方是两个请求。只有“路径为空”和“路径是一个斜杠”算同一个。模型先写过的地址，之后再被带回来也不算：搜索把查询词原样写在结果第一行、回显请求的接口、打进网页输入框后下一次快照里的 `value="…"`、先写进文件再经别的工具读回来，都是这样（2026-12-03 第二轮收紧：第一轮只排除同一次调用自己写的，浏览器里先打字再读快照就能绕过）。不读外部内容的工具的结果不算（文件、命令的输出：那是模型自己能写字的地方）。子代理读到的结果按同样的先后判：它的调用在闸门放行时记下带了什么，结果在结束时记下，两者在一个顺序里；会话自己的调用和子代理的调用之间没有共同的先后，所以一方写过的地址，另一方读回来不算。已经判为给过的地址一直算给过（走过去不会让它变回没给过）。
   
   卡片上写明原因（`gate_request` 的 `external`：`{"kind":"address","host":…}`），“更多”里是“本会话不再问 <主机>”：答的是这个主机，这场对话里它上面的地址都不再问；别的主机照问。对整个工具的许可盖不住这一条。子代理的卡不能记住。`web_fetch` 自己会拒绝的参数（不是 http/https、带用户名密码）不问，本来就发不出去。
2. **浏览器去一个没有人给过的地址。** 浏览器按任务授权一次（`/skill:browser-use` 或第一次调用弹出的授权卡），之后每个动作照旧不问，只有这一条和下一条例外，授权与否都问。看的是调用自己写明要去的地址（`tools/browser_destinations.go` 的 `BrowserDestinations`）：`navigate` 的 `url`、新开标签页带的 `url`、`open_pages` 的 `urls`、`batch` 里这两种步骤、`devtools` 的 `Page.navigate`。“给过”和上一条完全一样（同一个判断）；按主机记住的也是同一份清单，在浏览器卡上答过的主机抓取不再问，反过来也一样（2026-12-03 用户定的）。地址自己说不清去哪儿的（相对地址由运行时按当前页面解析，`//主机` 开头的，不是 http/https 的，带反斜杠、空白、控制或格式字符、`"<>` 这类不能原样出现在地址里的字符——Chromium 和 Go 可能读出两个主机）一律问，卡上没有可记住的主机；一张卡上的新地址分在几个主机上时也不提供记住。卡片原因同上一条（`{"kind":"address","host":…}`），标题是“要让浏览器打开 <主机> 上的网址吗？”。浏览器还没授权时，第一步就去新地址会先出这张卡、再出授权卡，一共两张。
3. **能在页面里运行代码的调试命令。** `devtools` 里能运行代码或改动页面的方法（`tools.BrowserDevToolsChangesPage`：`Runtime.evaluate`、`callFunctionOn`、改 DOM 和样式、`Page.addScriptToEvaluateOnNewDocument`、带脚本的 `Page.reload`、带条件的断点、改请求头和 UA、带 `referrer` 的 `Page.navigate` 等）问：脚本里一个请求就能去任何主机，这里看不出去哪儿。只读的不问：运行时自己的六个查询（`help`、`network.list` 等）、`get…`/`query…`/`describe…`/`search…`/`capture…`/`take…` 开头的方法、只读的域（`Accessibility`、`DOMSnapshot`、`Performance`、`Profiler`、`HeapProfiler`、`Log`、`Schema`）、各域的 `enable`/`disable`、调试器的单步和不带条件的断点、只改请求方式的几个网络设置；清单里没有的方法都按“会改页面”算。卡片原因 `{"kind":"devtools"}`，“更多”里是“本会话不再问这类调试命令”：答了之后这场对话里这类命令都不再问，浏览器要去的地址照问（2026-12-03 用户定的范围）。
4. **自动档里的命令。** 带上记号之后，“不用问”档里的 `bash` 照标准档的办法判：只读清单、保存的允许规则、给这条命令点过的“本会话不再问”、“不再问 bash”照旧免卡，其余出卡，卡片上写明原因（`{"kind":"command"}`）。会话的边界没有自己的网络时（`POGO_SANDBOX_NET` 不是 1，或者开了出网代理）和标准档一样不问：命令到不了别处。自动档本来就问的那几类（危险命令、往外送、越界、改 git）照旧，原因也照旧。标准档对命令的判法没有变。

**开关。** 自动档下这四条都是规则页的第六项 `external`（“读过外部内容之后”），默认开，账号可以按 Agent 关；关掉以后自动档和以前一样。标准档、严格档、计划档里问新地址的两条和调试命令那一条不归这个开关管，只能按主机（或按“这类调试命令”）记住。计划档本来就不让用浏览器。

**没有人看着的运行。** 定时任务默认是自动档。先读外部内容、再跑命令（或者再让浏览器去新地址、运行调试命令）的任务会停在卡上，账号的通知照发，5 分钟没人答按拒绝处理。要让它照常跑，在这个 Agent 的允许规则里把那几条命令存上，或者把第六项关掉。

**它不管的。**

- 浏览器里不是调用写明的跳转不问：点链接、按回车、提交表单、选下拉项引起的跳转，重定向，页面自己开的窗口和发出的请求。去哪儿由页面定，宿主在调用的参数里看不到，只有浏览器运行时（`browser-runtime/`）拦得住；要在运行时里按主机拦下导航再回来问人，还要处理“点了一半的点击不能重放”，这一轮没做。页面上已经写出的链接本来就算给过，所以点链接不问和照着链接 `navigate` 不问是一回事。
- 打进页面的字和传给页面的文件不问：`type`、`upload` 送到的是当前页面的主人，不是新主机。页面的主人就是写这段外部内容的人时，读进来的指示可以让模型把东西打进他的输入框；能写的公共页面（评论框、工单）提交之后也是一条对外的路。
- MCP 调用带上记号之后不另外问（2026-12-03 定：这一轮不做）：MCP 的结果本身是外部内容，要是也问，没标 `trust` 的服务会从第二次调用起每次出卡，无人值守的工作流会停住。`tools.json` 声明的工具在自动档里也不另外问。
- `web_search` 不另外问：查询词只到运营方配置的那个搜索服务。`web_service` 起的网站、写进记忆和技能的内容也不另外问：前者是另一条对外的路（常驻服务的改动本来就由主人确认，对话里的临时网站没有），后者是审查第 3 条的事。
- 别人写的文件不算外部内容：克隆下来的仓库、别人传来的文档、命令下载下来再用 `read` 读的文件。`git clone`、`git pull` 和各种包管理器不在取回表里（它们带回来的是文件，算上的话几乎每场对话都带记号）。脚本和解释器里做的抓取看不到。
- 一个页面列出许多地址时，抓哪一个本身能说出几个比特，这条规则挡不住；模型把地址写进一个会解码再回显的外部工具的参数里，回显出来的那个也挡不住。
- 取回表按结构认地址：`curl -o result.md localhost:3000` 这种把一个像主机名的文件名和本机地址写在一起的命令，会被当成去了别处（多一个记号，不少一个）。
- 命令行模式没有确认闸门，这一节对它不适用。

**测试。** `web/external_input_test.go`（每条规则在策略上的正例和反例；地址怎样算打过、怎样算出现过；卡片的原因和按主机的回答；子代理）、`web/external_input_run_test.go`（脚本化的模型加本机的假搜索服务，走完整的运行：记号进转录并在重新加载后还在、旧转录、自动档里命令先不问后问、被拒绝的抓取不记、新地址出卡而搜到的和打过的不出）、`web/external_input_browser_test.go`（浏览器的五种带地址的写法在标准、自动、严格三档的正反例；相对地址和几个主机；和抓取共用的主机清单；调试命令的卡和它的回答；自动档的开关；先写后显不算给过，包括子代理两边；脚本化的模型加假浏览器走完整的运行）、`tools/command_fetch_test.go`、`tools/web_fetch_address_test.go`、`tools/browser_destinations_test.go`、`session/external_input_test.go`、`web/ui/src/agent/externalAsk.test.ts`、`web/ui/src/agent/externalBrowserAsk.test.ts`。

### 输入框里的下一句建议

一轮答完，输入框里灰色显示一条后续建议，按 Tab 填入。这一条是模型在读过本轮的网页、文件和工具结果之后写的，而且用户不细看就会用，所以服务端只在建议里的每个 URL、主机名、邮箱、IP 和像密钥的串都是用户自己在这场对话里打过的时候，才把它交给输入框（`followups` 事件的 `next_step`）；否则往后找下一条合格的，都不合格就不给。回答下面那排按钮不受影响。判断是 `addrscan` 包里的纯函数，不靠提示词。规则、在真实输出上的结果和管不到的情形见 [docs/followups.md](followups.md)。

### 放进标签里的数据不能自己把标签关掉

有几种请求是把一段文字当数据交给模型，包在一个带名字的标签里：要做摘要的对话记录（`<transcript>`）、要整理的记忆（`<memory>`）、追问和回顾用的最近对话（`<chat_history>`）、后台子代理带回来的结果（`<task-notification>`，这一条是用户角色的消息）、旁问（`<progress>` 等）、工作流节点上绑定的 Skill 和快捷方式（`<bound_skill>`、`<bound_shortcut>`）。配套的提示词都说了同一句话：标签里面的是数据，不是指令。这句话成立的前提是“里面”的范围由宿主说了算。工具结果里什么都可能有，其中要是带着这个标签的结束标记，对读它的模型来说标签就在那里结束了，后面的字读起来像是宿主在说话。

所以这些内容在放进标签之前先过一遍 `internal/tagfence`：把能被读成“这个标签的结束标记”的写法（大小写不限，斜杠两边带空白也算）开头的 `<` 写成 `&lt;`，别的一个字不动。没有这种标记的内容（几乎全部）逐字节不变，所以评测过的请求没有变。工作区说明文件早就是这样处理的（`agent/project_instructions.go`），做法相同。

不需要过这一遍的有三类：内容是用 JSON 编码写进去的（后台命令、工作项、常驻服务的通知，哨兵的观察；JSON 编码本来就会转义尖括号）；内容全部转义了的（群聊记录、技能和记忆的目录）；内容是宿主自己写的。

哪个标签属于哪一类，登记在 `internal/tagfence/inventory_test.go` 的表里。这张表同时是一条测试：扫描 `agent`、`llm`、`memory`、`session`、`skills`、`tools`、`web` 里所有带结束标记的字符串，表里没有的就失败。往提示词里加一个新标签时，这条测试会要求先想清楚它里面的内容从哪来。

表里标成“未处理”（`open`）的有五个标签，都是宿主自己会按标记把内容再读回来的：压缩留下的那条消息里的 `<summary>` 和 `<original_request>`，压缩带回的 `<restored_state>` 和 `<approved_plan>`，以及载入对话的 Skill 正文外面的 `<skill>`。处理它们要连读回来的那一头一起改，这次没有动。

### 出网代理（`POGO_EGRESS_PROXY`，默认关）

`POGO_EGRESS_PROXY=1` 时，普通会话的边界一律断网（不再看 `POGO_SANDBOX_NET`），只留一条路：服务器进程里的出网代理（`tools/egress_proxy.go`），它在每个边界外面。代理的套接字只读绑进边界；命令由服务器自己的程序当作桥启动（`tools/egress_bridge.go`），桥在边界里的 `127.0.0.1:3128` 听，`HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY`（大小写各一份）指着它，`NO_PROXY` 留给回环。关着的时候一切和以前一样。

- **只连放行清单上的主机。** 默认是包仓库、代码托管和常用镜像（`tools.DefaultEgressAllow`：PyPI、npm、Go 模块代理、crates.io、GitHub、GitLab、阿里云和清华的镜像、npmmirror、goproxy.cn），端口只有 80 和 443。部署用 `POGO_EGRESS_ALLOW` 追加，逗号分隔：`git.example.com`（这一个主机）、`.example.com` 或 `*.example.com`（连同子域名）、`host:8443`（指定端口），也可以写地址。
- **内网一律不连，清单也盖不过。** 代理把名字解析一次，解析出的每个地址都必须是公网的（和 `web_fetch` 同一个判断：回环、私有、链路本地也就是云主机元数据、运营商 NAT、组播、保留段，以及它们的 IPv6 写法都不算），并且只连查过的那个地址。代理自己不跟跳转：跳转后的下一个请求由命令再发一次，代理再查一次。
- **隧道里只能是这个主机的 TLS。** `CONNECT` 打开的隧道，开头必须是 TLS 握手，握手里的服务器名必须就是隧道说的那个主机：同一个 CDN 上的别的站点靠服务器名分流，名字不一致就关掉隧道，日志写一行。80 和 443 端口上的隧道不许跑明文（明文请求的 Host 头可以写成同一地址上的任何站点）。清单里写明了端口的条目（比如 `host:22`）不要求 TLS，那个端口上跑什么由运营方定。
- **清单外的主机直接拒，并说明原因，不出卡。** `CONNECT` 的回答是 `403 Forbidden by pogo egress proxy: <主机:端口> not on the allowlist`（多数客户端只打印这一行）；普通请求的回答正文里写着原因和 `POGO_EGRESS_ALLOW`。不出卡的理由：代理挂住连接等人回答时，客户端会先超时重试，每次重试又是一张卡；而“这一次要连别的主机”已经有现成的问法：命令带 `escalate` 申请，每次出卡，同意后这一条命令不经代理、直接联网（所以也够得着内网，这是人看过理由之后的决定）。
- **确认。** 代理开着并且起得来时，边界没有自己的网络，标准档的“边界内不问”重新成立；危险清单、往外送的命令、越界申请照旧出卡。代理起不来时，服务器日志说一次原因，网络照 `POGO_SANDBOX_NET`，标准档照常问。这时模型看到的 bash 说明写着：只能连放行的主机，别的主机会得到 403，要别的主机用 `escalate`。
- **怎么开。** 在部署的环境里加 `POGO_EGRESS_PROXY=1`（需要的话再加 `POGO_EGRESS_ALLOW`），重启服务。部署模板没有改，默认仍是关。
- **限制。** 不认代理变量的程序连不出去（ssh、`git://`、一部分语言自带的下载器），失败是关着的；边界里没有可用的域名解析，先自己解析再连接的程序也会失败。服务器自己要经上游代理才能出网的部署，这一版不会把请求转给上游代理，打开之后命令连不出去。群聊的边界不在其内（照旧联网、照旧逐条问）。`web_fetch` 不经这个代理，仍用它自己的公网检查。
- **它做不到的。** TLS 里面的东西看不到：服务器名对、里面的 Host 头写成同一个 CDN 上的别的站点（域前置），能不能到达取决于 CDN 自己拒不拒名字不一致的请求。放行的主机里有能上传的（`github.com` 能推送，`registry.npmjs.org` 能发布）：拿到令牌的命令可以借它们把东西送出去，“往外送”的表只认得它见过的命令写法，脚本里做的看不见。开着代理的边界里能看到并运行 pogo 程序本身（它在那里当桥），边界里没有服务器的密钥（HOME 是账号自己的）；只有绑进边界的那个路径、带着桥的环境变量启动时它才当桥，服务器的环境里碰巧有这个变量不会让服务器起不来。
- **验证。** 正反例在 `tools/egress_proxy_test.go`：清单的读法、放行、跳转之后再拒、非公网地址一律拒、桥作为单独的进程运行。照线上参数在一次性容器里跑的是 `TestCommandScopeLinuxEgressOnlyThroughTheProxy`（真实边界里：放行的主机经代理连得上，别的主机得到 403，主机的回环直连不上；申请越界的命令直连、没有代理变量）和 `web` 包的 `TestRealBoundaryBehindTheEgressProxy`（会话拿到代理后面的边界，`pip install` 不出卡，`git push` 出卡）。容器没有外网，pip、npm、git 经代理连真实主机这一步没有试过。

## 安全边界

路径守卫防手滑，bash 走 OS 沙箱：

- `read` / `ls` / `find` / `grep` / `write` / `edit` 的路径被限制在工作目录内，`../` 逃逸会被拒。两组额外根，不对称是有意的：已加载的 **skill 目录只读**（四个读工具能进，`write` / `edit` 进不去——模型改不了自己的指令），**记忆目录可写**（六个都能进，因为它必须能修正自己的笔记）。两者是 `tools.Options` 上两个**不同的字段**，所以没有哪个调用方能靠传错一个布尔把 skill bundle 变成可写的。逃逸检查在记忆目录里照样生效
- 判定先解析符号链接再比对前缀，所以「root 内的链接指向外部」拦得住。**目标还不存在的链接，按它指向的地方判（2026-11-15 起）。** 打开这样的链接去写，系统会在链接指向的地方把文件建出来，所以它不是“还不存在的文件名”。以前把它当文件名算：工作区里留一个链接，指向外面某个还不存在的文件，`write` 就通过检查、在工作区外把文件建了出来，不需要拼时机。现在解析不下去时逐层跟着链接走，`..` 按走到的地方算，直到真的不存在的那一层为止；落点在工作区外就拒绝，落点在工作区里照常能写（`tools/tool.go` 的 `followMissing`）。网页文件面板等处用的 `tools.Resolve` 是同一个判定。**大小写不敏感的卷（macOS / Windows 默认）上会多问文件系统一次**：那里 `/Users/x` 和 `/users/x` 是同一个目录的两种拼法，而解析符号链接并不规范化大小写，所以拼法不同的合法路径曾经被拒。现在字节比对不中时，再用 device+inode 确认两个拼法是不是同一个目录——**折叠的是比对，不是判定**，因为大小写敏感的卷上 `/tmp/Foo` 和 `/tmp/foo` 确实是两个目录，把它们当成一个才是真开了洞
- **多账号的实例上，工作目录本身也要留在账号的工作区里（2026-11-15 起）。** 上面的判定是拿「解开链接后的路径」和「解开链接后的工作目录」比，所以工作目录自己是个链接、或者在一个链接下面时，判定的范围会跟着链接走；而账号自己的命令能在它的工作区里留下链接。以前这样能让一场对话的文件工具读写别的账号的文件和服务器自己的文件。现在有账号时：新建或导入对话时，工作区解开链接后出了账号目录就拒绝；加载时这样的对话放回账号根目录；已加载的对话每次取用时再核一遍，出界就回 409，直到那个目录恢复成普通目录；一轮运行里的每次工具调用、文件工具的每次执行（子代理进程里也一样）都再核。附件同理：附件路径解开链接后出了工作区就不读、不删，上传不经链接写。记忆目录也同理（账号根下和每个 Agent 目录下的 `.pogo/memory`）：它是文件工具可读可写的目录，同样在账号自己的工作区里；解开链接后出了账号的工作区，就不交给文件工具，笔记也不经它读、写、删，每次用到时都核。宿主自己放在 `uploads/.cache` 下的账本和缓存，从工作目录的目录句柄读写，名字下的链接一概不跟，这一条有没有账号都一样。**没有账号的实例其余不变**：链到别处的项目目录、链到别处的记忆目录是运营方自己的选择，照旧可用。
- **经自己的 MCP 入口调用的 Agent，对话被握在这个 Agent 自己的目录里（2026-11-15 起）。** 这种对话没有账号，谁拿着这个 Agent 的令牌谁就能驱动它。以前它被当成运营方自己的对话，“工作区”是服务器的整个根目录：MCP 的确认档设成自动时，它的文件工具能读写整个根目录，命令的可写范围也是整个根目录（有账号的实例上，那里面是每个账号的工作区），申请越界获准后也一样；服务器自己的记忆笔记在它的提示词里，也是它的可写根。现在它握在 `agents/<id>` 里，和有账号的对话握在账号工作区里是同一套检查：完全访问和越界都只放宽到这个目录，等于不放宽；交给它的记忆只有这个目录里的，也就是这个 Agent 自己的那一层；目录通到别处时拒绝（409，每次工具调用也拒）；记录里的工作目录不在里面时放回去；不经链接创建；删除时不经链接清理附件。这个目录必须是它自己路径上的真目录，中间哪一层是链接都不行，指向根目录里面的也不行（否则可以链到别的账号的工作区）。没有账号的普通对话不变。
- **查和打开之间的空当，文件工具和宿主按工作目录读写的这一头关上了（2026-11-16 起默认开；`POGO_FILE_HANDLES=0` 退回按路径打开，这条退路留一版）。** 上面的判定都是“先看路径、再按路径打开”。两步之间，旁边的一条命令可以把路上的某个目录换成链接，打开就跟着链接出去了；不停来回换的命令理论上能赢。现在有命令边界的对话里（没有边界的地方本来就没有命令在旁边跑），六个文件工具改成从目录句柄做事（`tools/file_ops_held.go`）：路径照旧先解开链接、照旧比对，然后不按路径打开，而是从锚点目录的句柄往下打开“解开后的路径”。解开后的路径里已经没有链接，中途要是被换了，由系统来判：换成留在锚点里面的链接照跟（判定本来就放行那里），通到锚点外面的一律拒绝。锚点是放行这条路径的目录里最宽的那个：工作目录、记忆目录，完全访问时是整个账号工作区。（最初锚点一律是账号工作区，换成指向账号里别处——别的 Agent 的目录、账号根下的文件——的相对链接也会照跟；core-review 审句柄版时查出来，11-16 改成现在这样。）账号工作区里的锚点从账号工作区的句柄一层一层打开：锚点也是解开后的路径，路上不该有链接，哪一层是链接、或者在“看”和“开”之间换成了链接或别的目录，就拒绝。账号工作区之外的目录（技能目录、溢出目录、部署配置的只读目录，以及没有账号时运营方链到别处的项目或记忆目录）按路径打开，这些路径命令写不到。子代理是另起的进程，从同一个环境变量和同一个边界自己判断，和父进程一致。
  - **模型看到的不变，只有一处例外。** 没有另写一套工具，是同一套工具换了一层文件操作，报错的写法和标准库的保持一致。对照测试（`tools/file_ops_compare_test.go`）在两份一样的工作区上跑同一批一百五十多条调用，逐条比结果、空结果的说明、报错、给页面的详情、改动日志和最后的文件树。唯一不同：`ls` 不再给“指向工作目录和各个根之外的链接”加目录的斜杠。按路径时它会去问链接指向的东西是不是目录，不管那在哪儿；从句柄做事时外面的东西一概不看。
  - **绝对链接不用取舍。** 目录句柄本身不跟目标是绝对路径的链接，哪怕它指向工作区里面。但这里路径是先解开、再交给句柄的，句柄根本见不到那个链接，所以模型给的路径里有链接（相对的、绝对的）都和按路径时一样能用。
  - **网页这一侧也一样。** 宿主自己按工作目录读写文件的地方也从句柄做事（`tools.FilesIn`，锚点是这场对话握着的那个工作区）：附件（上传、浏览器存的截图、带进群聊的文件、发给模型的图片和它的描述、消息附件和给技能的副本、附件列表、群里撤回时删文件）、文件面板（列目录、读、存、建文件夹、上传）、检查点按路径恢复时删掉检查点之后才有的文件、改动视图读文件的当前内容、MCP 的 `agent_task_file`、记忆笔记（`memory` 包的打开、列出、建目录改走可替换的函数，网页层换成从账号工作区的句柄往下打开）。这一侧不看对话有没有命令边界：开关是运营方的，开着就都用。每一处都有一条用例，在“查过、还没打开”的那一刻把路上的目录换成链接：按路径的对照组能出界，走句柄的都出不去。
  - **没有关上的。** 设了 `POGO_FILE_HANDLES=0` 时空当还在，和 11-16 之前一样。文件面板列目录时每一项的大小和修改时间是按路径取的（只是元数据）；检查点整体恢复和按路径恢复里的 `git checkout` 交给 git，git 自己不往链接后面写。没有账号时，运营方链到别处的工作目录和记忆目录照旧跟着链接走（那是运营方的安排，分不清是谁放的链接），这一类靠上面“边界把记忆目录钉在原地”挡。
- `bash` **没有**这个限制（它就是个 shell），受的是 OS 级沙箱的约束（Linux 上是 bubblewrap，见下节），并有可调超时（前台默认 120 秒、上限 600 秒，显式后台默认最多 600 秒，可[配置显式后台命令的上限](background-tasks.md)）和输出截断
- **输出被截断时全文落盘，而落盘目录是可读根之一。** 适用于所有「跑了才有输出」的工具——`bash`、`tools.json` 声明的工具、`browser`、`subagent`——因为命令已经跑过了，砍掉的部分不重跑一次就拿不回来。`read` / `ls` / `find` / `grep` **刻意不落盘**：源还在那儿，read 提示用 `offset` 续读、grep 收窄 pattern 就行，而给它们落盘会造出一条「读 spill 文件→又被截断→又落盘」的级联。目录默认 `~/.pogo/spill`（`POGO_SPILL_DIR` 可改），由 `tools.New` 在算可读根时一并并进去——**这一点是结构保证而不是部署纪律**：note 让模型去 read 那个路径，而 `read` 拒绝可读根之外的一切，所以设了 `POGO_READ_ROOTS` 的部署曾经拿到的是死链。文件名按内容寻址（`{工具}-{sha256前缀}.log`），所以同样的输出只占一个文件，而且 note 逐字稳定——否则每次调用一个新的随机文件名会让停滞检测永远不触发。**只在整份都落盘之后才报路径**，写失败时明说「存不下来」而不是给一个指向空文件的路径
- 命令字符串作为单个 argv 传给 `bash -c`，不做字符串拼接，没有注入面
- 取消会杀掉整个进程组，不只是 `bash` 本身。否则 `(sleep 60; ...) &` 这样的子孙进程会活下来被 init 收养——取消一轮的目的本来就是停掉它启动的 `go test`
- `-web` 默认只绑 `127.0.0.1`，`/api/*` 一律要凭据（token 或密码登录的会话 cookie，见「密码登录」），跨域请求一律拒绝；`bash` 在 `standard` 模式下需要人工批准

`bash` 能做的事和你自己在终端里一样。Linux 上有 bubblewrap 沙箱兜底（下节）；macOS / Windows 没有对应实现，放到不受信任的环境里跑之前，请自己加隔离（容器、专用用户）。审批闸门是给人留一道确认，不是安全边界——尤其别指望它拦住什么，`auto` 模式下它完全不在场。

### bash 的 OS 沙箱（Linux）

Linux 上 `bash` 与 `tools.json` 声明的命令都跑在 [bubblewrap](https://github.com/containers/bubblewrap) 里：可写只有工作区、`HOME` 和 `TMPDIR`，**默认断网**（文件系统圈住了、网络没圈，等于把「读到凭据」放行成「传出凭据」，所以网络这半默认关），环境变量只带 shell 活下去所需的最小集（`PATH`/`HOME`/`TMPDIR`/`LANG`/`LC_ALL`/`TERM`/`TZ`）——**没有任何 `*_API_KEY`**，这正是沙箱的意义。启动时探测一次 bwrap 是否存在且真的能跑（`tools/sandbox_linux.go`）。

三档模式（`POGO_SANDBOX`，默认 `degrade`）：

| 模式 | 行为 |
|---|---|
| `enforce` | 沙箱不可用就**拒绝执行**命令。生产档位：想要隔离的部署静默失去隔离，比响亮地失败更糟——前者靠事故才发现 |
| `degrade`（默认） | 沙箱可用就用，不可用带警告跑在圈外。默认档，因为 pogo 也跑在 macOS 和关了非特权 userns 的 Linux 上，把它们变成硬失败是伪装成安全改进的破坏性变更 |
| `off` | 从不沙箱。显式逃生门，让「关掉」是一个被记录的决定 |

三个细调变量：`POGO_SANDBOX_NET=1` 放行沙箱内网络；`POGO_SANDBOX_ENV=JAVA_HOME,CAPA_RULES` 追加带入的环境变量名（部署工具链需要自己的变量——这个包不该认识 Ghidra 才能让部署用上它）；`POGO_SANDBOX_WRITABLE` 追加可写目录（os.PathListSeparator 分隔）。

公司自己的 CA：`POGO_COMPANY_CA_DIR`（默认 `/etc/pogo-ca`，离线包把 `init/ca` 只读挂在这里）里有证书时，`-web` 启动时把系统证书和它拼成一份、它自己另存一份，写进 `POGO_COMPANY_CA_BUNDLE_DIR`（默认 `/run/pogo-ca`，离线包给主服务的一个小 tmpfs），给之后起的命令设 `SSL_CERT_FILE`、`REQUESTS_CA_BUNDLE`、`PIP_CERT`、`GIT_SSL_CAINFO` 和 `NODE_EXTRA_CA_CERTS`（只放公司的），并把这五个名字加进 `POGO_SANDBOX_ENV`、把这个目录加进 `POGO_SANDBOX_SYSTEM_DIRS`，两种沙箱里的命令都认。部署者自己设过的变量保留。没有证书时什么都不改。主进程自己的证书在改环境之前已经加载，仍按 Compose 设的 `SSL_CERT_DIR` 读（`tools/company_ca.go`）。

沙箱还承载着一条审批规则：**`tools.json` 里声明 `readOnlyHint: true` 的工具免审，前提就是命令在沙箱内跑。** 设置对话框可以在运行时切换沙箱（`PUT /api/sandbox`，改动持久化进 prefs.json 且每次变更都打日志）——而免审优待是按**生效模式**计算的：把边界关掉的那一刻，免审跟着收回、审批卡回来，不会留一个静默的洞（`web/sandboxapi.go`）。定时任务是无人值守的全自动 agent，只要沙箱可用就**强制 `enforce`**（`schedule/exec.go`）——没有人在看，降级等于没有边界。

绑定到非 loopback 地址时的启动警告也按沙箱状态措辞（`serve.go`）：沙箱活着就说命令「跑在沙箱内（工作区/HOME/TMPDIR 可写、断网）」，不活着才说「未沙箱」——一句过时的安抚比没有信息更糟。

### 单条命令的资源上限（2026-12-04）

（`tools/command_limits.go`、`tools/command_supervisor_linux.go`；审查报告第 7 条。）

容器只有一个总的内存上限和进程数上限（部署模板里是 4 GiB 和 768 个），服务本身、所有对话、所有命令共用。一条越长越大的构建或者一个不停分叉的循环，会把整个容器的份额吃掉，最先撑不住的是服务本身：容器里的内存杀手挑最大的进程，可能就是服务；Go 程序起不了新线程就直接退出。

现在模型跑的每一条命令（`bash` 工具，包括后台命令，和 `tools.json` 声明的工具）在沙箱里多了两个上限：

| 上限 | 怎么管 | 默认 | 变量 |
|---|---|---|---|
| 进程和线程数 | 硬上限：在命令自己的沙箱里设 `RLIMIT_NPROC`，内核只数这个沙箱的进程；超过时新的进程起不来，命令自己看到 “Resource temporarily unavailable” | 容器进程上限的三分之一（768 → 256），至少 128；容器没设时 1024 | `POGO_COMMAND_TASKS` |
| 内存 | 抽样：每 100 毫秒把这条命令所有进程的常驻内存加起来，超了就把这条命令的全部进程停掉，状态 137，输出末尾写明用了多少、上限多少 | 容器内存上限的一半（4 GiB → 2048 MiB），至少 256 MiB；容器没设时用机器内存的一半 | `POGO_COMMAND_MEMORY_MIB` |

变量设 0 就关掉那一项，两项都是 0 时命令和以前完全一样。core dump 同时关掉。启动时“sandbox on”那一行会写出生效的上限。

**怎么做的。** 沙箱里最先起的是一个监督程序，就是 pogo 自己（和出网代理的桥一样：普通沙箱里经只读的 `/` 看得到它，严格边界里绑到 `/run/pogo/command-supervisor`），每条命令多花约 8 毫秒。它让 bash 先给命令设好上限再 `exec` 成命令本身，所以上限只压在命令和它起的进程上，监督程序自己不受影响——否则命令把名额用光时，监督程序连停它要用的线程都起不来。停命令用的是 `kill(-1)`，内核把它限在沙箱自己的进程命名空间里。

**实测（2026-12-04，和部署一样配置的容器：同一个 seccomp、只读根、不给能力、4 GiB、768 个进程）：** 沙箱外同一用户已有 80 个进程时，沙箱里设 64 照样能起 62 个；叉子炸弹设 256，0.04 秒停在 254 个，容器外照样能起新进程；在沙箱外面设这个上限则行不通，它会把这个用户在整个容器里的进程都算上。

**不管的。** 人在页面里开的终端、哨兵自己的采集脚本（`sentinelexec`，它有自己更紧的上限）都不加。群聊里模型跑的命令在严格边界里（`web/room_shell.go`），一样有这两个上限。沙箱和容器共用 `/proc` 的部署（探测不到私有 `/proc` 时）只有进程数上限，内存不抽样。100 毫秒之内涨上去的内存抓不住，由容器自己的上限兜底。CPU 没有限。同一个账号或整个服务同时跑几条命令见下面“同时在跑的命令数”。

**测试。** `tools/command_limits_test.go`（默认值、变量、启动参数、怎么认出进程数用尽）；`tools/command_limits_linux_test.go`（超内存被停、状态和输出照旧、退出码和信号照旧、分叉被挡、严格边界里一样、只有模型的命令有监督程序、进程数用尽时的说明、声明式工具也受限）。Linux 上的测试要在部署镜像里跑：`pogo/scripts/test-linux.sh ./tools/`。

### 同时在跑的命令数（2026-12-04）

（`tools/command_slots.go`；审查报告第 7 条的另一半。）

单条命令有了上限，但同时在跑几条还没人管：一个对话的几个并行工具调用、同一个账号的其它对话、定时任务、工作流的步骤都在跑命令，一个账号可以在只装得下两条构建的容器里同时开十条。

现在模型的每条前台命令（`bash` 工具的，和 `tools.json` 声明的工具的）开跑前先从服务共用的调度器拿一个名额：

| 层级 | 默认 | 变量 |
|---|---|---|
| 同一个账号（所有对话加起来） | 4 条 | `POGO_COMMAND_ACCOUNT_CONCURRENCY` |
| 同一个对话 | 和账号一样 | 同上 |
| 整个服务 | 16 条 | `POGO_COMMAND_CONCURRENCY` |

变量设 0 就是不限这一层。拿不到名额的命令按先来后到排队，排队的最多 64 条，再多就直接告诉模型等前面的跑完。排队时工具卡的实时输出里有一行，说是在等哪一层（这个对话、这个账号还是整个服务已经有几条在跑），开跑时再说一句等了多久；这两行只在实时输出里，命令的结果里没有。等的时间不算进命令自己的超时；人按停止，等待也跟着停。

**不算在内的。** 后台命令有自己的调度器（每账号 4、每对话 4、全服务 16），一条跑一小时的后台命令不该占着前台的名额；前台命令到时限被转成后台任务时，前台名额随即还回去，改占后台的。工作流步骤、定时任务、哨兵触发的运行这些托管运行没有后台运行时，但前台名额照样要拿；哨兵自己的采集脚本（`sentinelexec`）不经过这个调度器。子代理在自己的进程里跑命令，不经过这个调度器（子代理本身有并发上限）。人开的终端不算。群聊的对话属于群聊自己（`identity.RoomScope`，不属于哪个成员），所以一个群聊单独算一个账号：同时 4 条，不占成员各自账号的名额，算进全服务的 16 条。命令行模式没有调度器，命令照旧直接跑。

**测试。** `tools/command_slots_test.go`（几个变量、等待和说明、停止等待和排队上限、bash 工具里等的时间不算超时、后台命令不占名额和转后台时还名额、声明式工具也排队、两条建工具集的路径都带名额）；`web/command_slots_test.go`（各个对话共用服务的调度器、同一账号的两个对话互相等）。

### spill 目录的自动清理

spill 文件只增不减会无限长大，所以 `-web` 进程带一个定时清扫：**启动时扫一次，之后每 6 小时扫一次**，把 mtime 超过保留天数的 `*.log` 删掉；写入中途崩溃留下的 `.partial-*` 残骸超过 1 小时一律删（与保留天数无关）。保留策略只看 **mtime 年龄**——文件名按内容寻址、跨会话共享去重，没有「哪个会话还在引用它」的计数可做，所以引用计数从设计上就不存在。

- **设置项**：`prefs.json` 里的 `spill_retention_days`，默认 **7**，**0 = 不自动清理**（目录会一直长，直到手动清理），上限 3650。文件在 `~/.pogo/prefs.json`（`POGO_PREFS_FILE` 可改）；浏览器设置对话框的「存储」一节可以直接改，并显示当前目录占用（文件数/字节数）和上次清扫结果。
- **手动清理**：CLI 无常驻进程，不做后台清扫（和 `-checkpoints-prune` 同一个理由），手动跑 `pogo -spill-prune`，与自动清扫读同一个 prefs.json；`-spill-prune-days N` 临时指定保留天数、不写回设置。
- **失败规则**：prefs.json 存在但读不出来（坏 JSON、值越界）时，自动清扫**暂停并打一行告警**，`-spill-prune` 直接报错——绝不退回默认值去删文件，删多是唯一不可恢复的方向。
- **死链行为**：transcript 里的落盘路径只是文本，没人解引用；文件被清掉后，旧会话里那条路径再读就是 ENOENT，和「当初就没落盘成功」等价，回放与 `-resume` 都不受影响。


---

<a id="english"></a>

# Security Boundary

Reviewed on 2026-09-29. Account/API ownership and per-Agent default directories are implemented, but strict cross-user process containment has not been accepted. Ordinary Bash and terminal entrypoints do not currently receive the available strict `CommandScope`; the generic sandbox exposes the filesystem read-only and opens writable roots including HOME. Private Skill-store masking is a separate protection. The mechanisms below must not be read as a tenant-isolation guarantee. See [project status](project-status.md).

## Security Boundary

The path guard is slip-proofing; bash runs in an OS sandbox:

- Paths of `read` / `ls` / `find` / `grep` / `write` / `edit` are confined to the working directory; `../` escapes are refused. Two extra roots, asymmetrically, on purpose: a loaded **skill directory is read-only** (the four read tools enter, `write` / `edit` cannot — the model cannot rewrite its own instructions); the **memory directory is writable** (all six enter, because it must be able to correct its own notes). These are two **different fields** on `tools.Options`, so no caller can turn a skill bundle writable by passing the wrong boolean. The escape check still applies inside the memory directory.
- The check resolves symlinks before comparing prefixes, so "a link inside root pointing outside" is caught. **On case-insensitive volumes (macOS / Windows default) it asks the filesystem one more question**: there, `/Users/x` and `/users/x` are two spellings of the same directory, and resolving symlinks does not normalize case, so legitimately different spellings of the same path used to be refused. Now, when byte comparison fails, device+inode is used to confirm whether two spellings are the same directory — **what's folded is the comparison, not the judgment**, because on case-sensitive volumes `/tmp/Foo` and `/tmp/foo` really are two directories, and treating them as one would be an actual hole.
- **On a host with accounts, the working directory itself must stay inside the account's workspace (since 2026-11-15).** The check above compares a path with its links followed against the working directory with its links followed, so a working directory that is a link, or lies under one, moves the check to wherever the link leads — and an account's own commands can leave a link in its workspace. That used to let a conversation's file tools read and write other accounts' files and the server's own. With accounts: a conversation is not created or imported in a workspace that leaves the account's directory once links are followed; one found that way when loaded is put back at the account's root; a loaded one is checked again each time it is fetched and answers 409 until the directory is a real one again; every tool call of a run and every execution of a file tool (in a subagent's process too) checks again. Attachments likewise: a path that leaves the workspace through a link is not read or deleted, and an upload is not written through one. The memory directories likewise (`.pogo/memory` under the account's root and under each Agent's directory): they are directories the file tools may read and write, and they too are in the account's own workspace; one that leaves it once links are followed is not handed to the file tools, and notes are not read, written or deleted through it — asked each time it is used. What the host keeps under `uploads/.cache`, the ledgers and the caches, is read and written through the working directory's own handle, and a link under a name there is never followed; that part holds with or without accounts. **A host without accounts is otherwise unchanged**: a linked project directory, or a linked memory directory, is the operator's own choice. **Between the check and the open** there is a short window that a command swapping links back and forth could win by path. It is closed (on by default since 2026-11-16; `POGO_FILE_HANDLES=0` goes back to opening by path, a way back kept for one release): in a conversation with a command boundary the six file tools, and the host's own reads and writes by a conversation's directory (attachments, the file panel, a checkpoint's path restore, the changes view, `agent_task_file`, memory notes), check the path as before and then open it beneath a directory handle (`tools/file_ops_held.go`) instead of by its path. The anchor is the widest directory the check let this path into — the working directory, a memory directory, in full access the whole account workspace — so a link swapped in that leads anywhere else, out of the account or beside the working directory in it, is refused (at first the anchor was always the account workspace, and a relative link to another Agent's directory was followed; found by core-review, changed 2026-11-16). An anchor inside the account workspace is opened from the workspace's handle one name at a time, refusing a name that is a link or changed between its look and its open. The model sees the same results and errors (`tools/file_ops_compare_test.go`), except that `ls` no longer marks a link to a directory outside the working directory and its roots as a directory. Links in the paths the model gives, absolute ones included, work as before: the path is resolved before the handle sees it.
- `bash` **does not** have this restriction (it is a shell); what confines it is the OS-level sandbox (bubblewrap on Linux — see the section below), plus an adjustable timeout (foreground default 120s and ceiling 600s, explicit background default up to 600s, [configurable ceiling for explicit managed background commands](background-tasks.md)) and output truncation.
- **Truncated output is spilled to a file, and the spill directory is one of the readable roots.** This covers every tool whose output only exists because something ran — `bash`, tools declared in a `tools.json`, `browser`, `subagent` — because the command has already happened and the part that was cut cannot be had again without paying for the whole run. `read` / `ls` / `find` / `grep` are **deliberately not spilled**: the source is still there, so read's `offset` hint and a narrower grep pattern are the recovery path, and spilling them would set up a truncate-spill-read-truncate cascade. The directory defaults to `~/.pogo/spill` (`POGO_SPILL_DIR` overrides) and `tools.New` folds it into the readable roots as it computes them — **a structural guarantee rather than a deployment discipline**: the note tells the model to read that path, `read` refuses everything outside the roots, and any deployment setting `POGO_READ_ROOTS` used to get a dead link. Filenames are content-addressed (`{tool}-{sha256 prefix}.log`), so identical output occupies one file and the note is byte-stable — a fresh random name per call is what kept stagnation detection from ever firing. **The path is reported only once the whole thing is on disk**; on write failure it says plainly "could not be saved" rather than handing back a path to an empty file.
- The command string is passed as a single argv to `bash -c`, no string concatenation, no injection surface.
- Cancellation kills the whole process group, not just `bash` itself. Otherwise grandchildren like `(sleep 60; ...) &` would survive and be reaped by init — and the point of cancelling a turn was to stop the `go test` it started.
- `-web` binds to `127.0.0.1` only by default, `/api/*` always requires a credential (the token or a password-login session cookie — see "Password login"), cross-origin requests are always refused; `bash` requires human approval under `standard` mode.

What `bash` can do is what you could do yourself in a terminal. On Linux the bubblewrap sandbox is the backstop (next section); macOS / Windows have no counterpart, so before running in an untrusted environment there, add isolation yourself (container, dedicated user). The approval gate is there to give a human one confirmation step, not a security boundary — in particular, do not expect it to stop anything; under `auto` mode it is not present at all.

### The bash OS sandbox (Linux)

On Linux, `bash` and every command declared in a `tools.json` run inside [bubblewrap](https://github.com/containers/bubblewrap): only the workspace, `HOME`, and `TMPDIR` are writable, **the network is off by default** (confining the filesystem while leaving the network reachable would be approving "read a credential" as "exfiltrate a credential"), and the environment carries only the minimum a shell needs (`PATH`/`HOME`/`TMPDIR`/`LANG`/`LC_ALL`/`TERM`/`TZ`) — **no `*_API_KEY` of any kind**, which is the point. bwrap's presence and actual working-ness are probed once at startup (`tools/sandbox_linux.go`).

Three modes (`POGO_SANDBOX`, default `degrade`):

| Mode | Behavior |
|---|---|
| `enforce` | **Refuses to run commands** when the sandbox is unavailable. The production setting: a deployment that wanted containment and silently stopped having it is worse off than one that fails loudly — the first kind is discovered by an incident. |
| `degrade` (default) | Uses the sandbox when it works, falls back to running unconfined with a warning when it does not. The default, because pogo also runs on macOS and on Linux hosts with unprivileged user namespaces switched off, and turning those into hard failures would be a breaking change dressed up as a security improvement. |
| `off` | Never sandboxes. An explicit escape hatch, so "turn it off" is a recorded decision. |

Three tuning variables: `POGO_SANDBOX_NET=1` leaves the network reachable from inside; `POGO_SANDBOX_ENV=JAVA_HOME,CAPA_RULES` names extra environment variables to carry in (a deployment's tool chain needs its own — this package should not have to know about Ghidra to let a deployment use it); `POGO_SANDBOX_WRITABLE` names extra writable directories (os.PathListSeparator separated).

A company's own CA: when `POGO_COMPANY_CA_DIR` (default `/etc/pogo-ca`, where the offline bundle mounts its `init/ca` read-only) holds certificates, `-web` writes the system's bundle followed by them, and theirs alone, into `POGO_COMPANY_CA_BUNDLE_DIR` (default `/run/pogo-ca`, a small tmpfs of the bundle's main service), gives the commands it starts `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE`, `PIP_CERT`, `GIT_SSL_CAINFO` and `NODE_EXTRA_CA_CERTS` (the company's only), and adds those names to `POGO_SANDBOX_ENV` and the directory to `POGO_SANDBOX_SYSTEM_DIRS`, so both sandboxes carry them. A variable the deployment set itself stays. With no certificate nothing changes. The main process loads its own certificates before the environment changes, so it keeps reading the `SSL_CERT_DIR` Compose sets (`tools/company_ca.go`).

The sandbox also carries an approval rule: **a `tools.json` tool declared `readOnlyHint: true` is auto-allowed precisely because its command runs inside the sandbox.** The settings dialog can switch the sandbox at runtime (`PUT /api/sandbox`, persisted to prefs.json and logged on every change) — and the auto-allow is computed from the **effective mode**: the moment the override takes the boundary away, the exemption collapses and the approval cards come back instead of leaving a silent hole (`web/sandboxapi.go`). Scheduled tasks are unattended fully-automatic agents; whenever the sandbox is available they **pin `enforce`** (`schedule/exec.go`) — nobody is watching, and degrade means no boundary.

The startup warning for non-loopback binds is also worded by sandbox state (`serve.go`): with the sandbox alive it says commands run "inside a sandbox (workspace, HOME and TMPDIR writable, no network)", and only says "not sandboxed" when that is true — a stale reassurance is worse than no message.

### Automatic spill cleanup

Spill files only ever grow otherwise, so the `-web` process runs a timed sweep: **once at startup, then every 6 hours**, deleting `*.log` files whose mtime exceeds the retention; `.partial-*` debris from a write that crashed mid-rename goes after one hour regardless of the retention. Retention is by **mtime age alone** — filenames are content-addressed and shared across sessions, so there is no reference count to consult and none is attempted.

- **The setting**: `spill_retention_days` in `prefs.json`, default **7**; **0 disables automatic cleanup** (the directory then grows until pruned by hand); 3650 at most. The file is `~/.pogo/prefs.json` (`POGO_PREFS_FILE` overrides); the settings dialog's "Storage" section edits it and shows the directory's current usage (files/bytes) and the last sweep's outcome.
- **Manual cleanup**: the CLI has no daemon and runs no background sweep (same reason as `-checkpoints-prune`), so by hand it is `pogo -spill-prune`, reading the same prefs.json; `-spill-prune-days N` overrides the retention for one run without writing it back.
- **Failure rule**: when prefs.json exists but cannot be read (bad JSON, an out-of-range value), the sweep **pauses with a one-line warning** and `-spill-prune` errors out — it never falls back to the default to delete with, because deleting too much is the one unrecoverable direction.
- **Dead-link behaviour**: the path in a transcript is plain text nothing dereferences; once its file is pruned, reading it back is ENOENT, the same answer a failed spill gives — replay and `-resume` are unaffected.

