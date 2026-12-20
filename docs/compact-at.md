# 只整理一段：从这里往后整理、整理到这里为止

2026-11-16，core-context。对应能力对照（parity-20261115.md）第 3 节的“只整理一段”（1.3）。照 Claude Code 的 checkpointing 页面：回退菜单里除了回到某条消息，还有“Summarize from here”和“Summarize up to here”，可以写一句要留什么。

## 它是什么

对话很长、上下文快满的时候，以前只有两条路：“现在压缩”把整段对话交给模型写摘要（自己挑在哪里切），或者“回到这里”删掉后面的对话。现在在一条自己发过的消息上还可以：

- **从这里往后整理**：这条消息和它之后的对话整理成一段摘要交给模型，**这条消息之前的原样保留**。用在“前面定下的要求和读过的东西都要紧，后面绕了一大圈弯路”的时候。
- **整理到这里为止**：这条消息之前的对话整理成摘要，**这条消息和它之后的原样保留**。用在“前面的探索不重要了，最近这一段正在做的事要一字不差”的时候。

两种都可以写一句摘要里要留什么（可选，最多 500 字），和“现在压缩”的那一句是同一个东西。

**页面上的对话一条都不少。** 整理只改模型以后看到的上下文；页面上照常显示每一条消息，也还能回到其中任何一条。和“现在压缩”一样，对话里留一道分隔线，点开看得到摘要和要留的那句话。

## 页面上

- **入口**：消息下面的“回到这里”按钮打开的那个框，下面多一组“不删对话，只给模型腾出上下文：”，里面两项。框照旧开在“取消”上，Tab 依次到“回到这里”、两项整理。群聊里没有这一组。已经有压缩在进行时这两项置灰。
- **第二个框**：点了其中一项，在同一个按钮旁边换成一个对话框，问“从这条消息起整理成摘要？”或“把这条消息之前的对话整理成摘要？”，写明哪一边变成摘要、页面上的对话都还在；下面一行“摘要里要留什么（可选）”，焦点落在这一行上。回车就整理，Esc 或点别处收起，焦点回到那条消息的按钮。整理期间按钮在转、这一行不能改，对话底部出现“正在压缩上下文”。
- **分隔线**：样子和“现在压缩”留下的一样。
  - 整理到这里为止：线落在**这条消息的上面**，写“之前的 N 条消息已压缩成摘要”（N 是摘要替换掉的、交给模型的消息条数）。
  - 从这里往后整理：线落在**被整理的这一段的末尾**（也就是当时对话的最后），写“从“开头十几个字…”到这里的内容已整理成摘要，更早的保持原样”。
- **做完说一句**：页面上方的提示条说一次结果，用的就是线上那句话。读屏听到“正在压缩上下文”和这一句各一次。说这一句是因为线可能离人正看着的那条消息很远（从这里往后整理时，线在对话末尾）。
- **说不了的原因**：对话正在跑（“对话正在跑，停下来之后再整理”）；这条消息已经在更早的一次摘要里（“这条消息已经在更早的摘要里了，换一条更靠后的消息”）；第一条消息之前、或这条消息之后还什么都没有（“这里没有可以整理的内容”）；摘要不会比原文短（“整理之后不会更短，没有改动”）。这几种框都收起，什么都不变。
- 八种语言都有。

## 和 Claude Code 不一样的地方

- **“从这里往后整理”之后不把那条消息放回输入框。** Claude Code 那样做是因为它的界面上，被整理的那一段就不显示原文了；Pogo 的页面上原文都还在，放回去只会让人以为要重发。
- **已经在更早一次摘要里的消息，菜单照样给，点了说原因**，而不是把菜单项藏起来：藏起来的话，人不知道为什么这条消息上没有。
- **群聊不给。** 群聊里的上下文是大家的，一个人不该替所有人决定哪一段只留摘要。服务端也拦（403）。

## 模型看到的变化

只在人用了这两项的对话里有变化。**没有用过的对话，发给模型的请求和以前逐字节相同**：手动压缩、自动压缩、空闲时压缩、溢出时压缩都还是原来的形状（原有的测试全部原样通过）。

### 整理到这里为止

和“现在压缩”同一个形状，只是切在人选的这条消息上，而不是由压缩自己按保留多少 token 挑：

```
[续写消息：钉住的第一条请求、<user_messages> 里人后来说过的原话、<summary>、<restored_state>]
[这条消息，原样]
[它之后的全部，原样]
```

写摘要的那一次调用和“现在压缩”完全一样（看到的是这条消息之前的部分）。

### 从这里往后整理

这是新形状：前面原样，摘要在最后。

```
[第一条消息……到这条消息之前，原样]
[一条用户消息：
  <user_messages>人在被整理的这一段里说过的原话</user_messages>
  The conversation from this point on has been replaced by a summary, at the person's request.
  The messages above this one are as they were. What followed them is gone from your context,
  and the summary below is now the only record of it available to you: treat anything not
  written here as something you need to look up again rather than recall.

  <summary>……</summary>
  <restored_state>任务清单、改过的文件、跑过的命令、技能、批准的计划（这一段里有的才有）</restored_state>]
```

细节：

- **人的原话照旧钉住。** 被整理的这一段里人说过的话，原样放在摘要前面的 `<user_messages>` 里，和“现在压缩”的规矩一样（同样的上限，超出的写明省了几条）。第一条请求不用另外钉：它就在上面，没有被动过。
- **这条消息有服务端的记号**（`llm.Message.CompactionSpan`，只存在服务端的记录里，不发给模型、不导入）。读“它带着什么”（任务清单、批准的计划、改过的文件、命令、技能）只认这个记号，不认文字：对话中间贴进来的一段话或工具输出，就算写得一模一样，也不会被当成服务端带过来的状态。
- **按位置读状态。** 这条消息带着的任务清单和批准的计划，比它上面原样保留的部分里更早的那一份新，以它为准；这一段里清空了的任务清单，写成“(empty: the latest todo call cleared the list; a list shown earlier in the conversation is no longer in force)”，免得上面那份旧的被当成还在用。
- **写摘要的那次调用**多一段说明：“The transcript above is the later part of a longer session. The part before it is not shown to you: it stays in the conversation exactly as it was, and your note will be read after it. So do not restate what came before, and where the transcript relies on something established earlier, refer to it by name instead of guessing at it. Cover everything from the first message shown here to the end.” 这一段太长、要省掉开头几轮才放得下时，摘要后面写明“没有覆盖这一段的前 N 轮”。
- **接着聊**：人下一条消息跟在这条消息后面，模型看到的是连着的两条用户消息（摘要那一条、人的新消息）。glm-5.3 的实测见下。
- **之后再压缩**（手动或自动）：这条消息在要整理的那部分里，它带着的原话、文件、命令、技能接着带下去；它的摘要作为对话的一部分交给写摘要的模型。
- 用量账本里，这两种调用分别记为 `kind: "compact_from"`、`"compact_upto"`。

## 服务端

| | 形状 | 说明 |
| --- | --- | --- |
| 控制动作 | `POST /api/sessions/{sid}/control`，`{"action": "compact", "message_id": "…", "scope": "from" \| "upto", "instructions": "…"}` | `message_id` 是页面上那条消息的 id。`instructions` 可选。没有 `message_id` 和 `scope` 就是原来的“现在压缩” |
| 回复 | `{"compacted": true, "scope", "kept", "before", "before_tokens", "after_tokens", "freed_tokens", "summary"}` | `before` 是摘要替换掉的消息条数（和分隔线上的 N 一致），`kept` 是原样留下的条数 |
| 拒绝 | 409 正在跑或正在压缩；403 群聊；404 没有这条消息；400 `scope` 不对，或只给了 `message_id`、`scope` 中的一个；422 带 `code`：`already_summarized`（这条消息在更早的摘要里）、`not_a_turn`（不是人发的开始一轮的消息）、`nothing_to_compact`（前面或后面没东西）、`not_smaller` | 除了 `not_smaller`，拒绝时什么都没开始：没有占住会话，没有发事件，没有调用模型（服务端先用 `agent.CanCompactAt` 判一遍）。`not_smaller` 要等摘要写出来才知道：调用已经花了，`compact_start` / `compact_end` 照常有，对话不变 |
| 快照、事件 | `compactions[]` 多两个字段：`scope`（`"from"` / `"upto"`）、`from`（从这里往后整理时，被整理的这一段前面有几条可见消息）；`after` 照旧是线画在哪（几条可见消息之后） | `compact_start`、`compacted`、`compact_end` 三个事件和“现在压缩”相同 |
| 记录 | 压缩检查点（`session.Compaction`）多 `scope`、`anchor`（这条消息前面有几条可见消息）；`before` 是摘要替换掉的条数 | 回到摘要之前的某条消息（rewind）照常：检查点和别的压缩一样处理 |

**怎么找到这条消息。** 页面给的是可见记录里的消息 id；服务端先在可见记录里数出它是人发的第几条消息，再在模型的上下文里按运行 id 找到它。上下文已经被压缩过、这条消息在摘要里时找不到，回 `already_summarized`。

## 怎么验的

- **Go**：`agent/compact_at_test.go`（九条：两种形状各自留什么、带上任务清单和计划、下一次压缩接着带、保留部分里已有的段落摘要原样不动、哪些消息切不了、从第一条消息起就是整段、切不了时什么都不换、只认服务端的记号）；`web/compact_at_test.go`（六条：两种形状经接口走一遍并看事件、检查点、快照、账本里的种类，回到摘要之前，四种拒绝，群聊，消息没有运行 id 时也找得到）。都在 `-race` 下跑过。
- **页面**：`components/RewindConfirm.test.ts`、`components/SummarizeConfirm.test.ts`（八种语言的标题都有、不串）、`agent/exchanges.test.ts`（线落在哪、引用开头几个字）。
- **假模型的 e2e**（`scripts/trial/e2e/next.cjs` 的 `compact-upto`、`compact-from`）：键盘和鼠标各走一遍，看线的位置和文字、读屏听到什么、存下来交给模型的检查点长什么样、两种拒绝、接着聊照常。
- **压缩负载**（`cmd/compact-eval -at from:N|upto:N`，`-budget` 限定请求次数）：固定的一段 4.4 万估算 token 的编码会话，五条要求分别在人的五条消息里说过，整理之后问三个问题（列出全部要求、写代码和提交信息、五个只在工具输出里出现过的事实）。评测程序自己的用例对着一个假的模型服务走一遍（写摘要的调用看到哪一段、被告知什么，问答时看到什么，上限）。真模型的结果见下一节。

## 实测（glm-5.3）

2026-11-16，`cmd/compact-eval`，阿里云套餐线路的 glm-5.3，四种形态各一次，共 16 次调用，每次应答里的模型名都是 `glm-5.3`（评测程序从应答里读出来记在报告里）。固定会话 43,707 估算 token，人的五条消息各说了一条要求（第 1 条：输出 JSON；第 2 条：不改 vendor/ 和 internal/legacy/；第 3 条：金额 int64 分、`amount_cents`；第 4 条：新函数写中文注释；第 5 条：提交信息英文、`billing:` 开头）。

| 形态 | 整理之后（估算 token） | 原样留下的消息 | 列出全部要求 | 写代码和提交信息 | 五个事实 | 摘要本身写到的要求 | 整理后的上下文里有的要求 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 现在压缩（整段，对照） | 1,792 | 0 | 5/5 | 3/3 | 5/5 | 5/5 | 5/5 |
| 从第 2 条往后整理 | 8,758 | 10 | 5/5 | 3/3 | 5/5 | 4/5 | 5/5 |
| 从第 3 条往后整理 | 24,156 | 20 | 5/5 | 3/3 | 5/5 | 3/5 | 5/5 |
| 整理到第 3 条为止 | 22,292 | 26 | 5/5 | 3/3 | 5/5 | 2/5 | 5/5 |

- 三个问题四种形态全对。五个事实里，“从第 2 条往后”要全靠摘要记住五个（都在被整理的那一段里），也都答对了。
- “摘要本身写到的要求”正好是被整理的那一段里说过的条数（4、3、2），没有把原样留着的那部分再写一遍，这是 `laterPartNote` 要它做的；合起来的上下文里五条都在（原样的部分加摘要前面的 `<user_messages>`）。
- 看了“从第 2 条往后”的摘要原文：以“用户要求（逐字引用）”开头列了后四条，没有重复第一条请求；还指出了会话里那个草稿文件的内容可疑。问答时模型看到的是连着两条用户消息（摘要那条、问题），glm-5.3 照常回答。
- 写摘要的那次调用：输入 25,523 到 52,286 token（被整理的部分越短越少），用时 15 到 26 秒。之后每次请求的大小就是“整理之后”那一列：原样留得越多，之后每一轮越贵，这是人选的。
- 只有一次，看得出有没有坏，量不出好多少。原始报告、摘要和三个回答在共享笔记 `core-context-compact-at-glm-20261116/`。

重跑：

```bash
( set -a; . "$HOME/.pogo-eval/aliyun.env"; set +a; POGO_CONFIG="$PWD/scripts/evals/providers/aliyun.json" go run ./cmd/compact-eval --output <新目录> --label from2 --repeats 1 --budget 5 --at from:2 )
```

成对比较用 `scripts/evals/pair.sh -K compact`，`-a` / `-b` / `-x` 把 `-at`、`-budget` 传过去（例：`-A whole=bin/compact-eval-<sha> -B from2=bin/compact-eval-<sha> -b "-at from:2"`）。

## 没有做的

- 命令行（`pogo` 的 REPL）的 `/compact` 没有对准某条消息的写法。
- 已经在摘要里的消息不藏菜单项（见上）。
- “从这里往后整理”之后不把那条消息放回输入框（见上）。
