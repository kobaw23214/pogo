#!/usr/bin/env python3
"""Scripted OpenAI-compatible model for looking at Pogo's conversation UI.

It plays one multi-step agent run (thinking, a plan, parallel tool calls, a
file write, a shell command, then a long formatted answer) at a human-visible
pace, so streaming, tool cards, approvals and the final answer can all be seen.
"""
import json
import re
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MODEL = "demo-model"
import os
LOG = os.environ.get("MOCK_LOG") or os.path.join(os.path.dirname(os.path.abspath(__file__)), "mock-requests.jsonl")

# The words that start a scene of e2e/mcp.cjs, and the fake MCP server's
# tool each one calls.
MCP_ELICIT_SCENES = {
    "演示表单": "mcp_demoforms_fill_profile",
    "演示要密钥": "mcp_demoforms_ask_token",
    "演示链接": "mcp_demoforms_sign_in",
}

THINK_1 = (
    "用户想让我梳理这个工作区并给出一份简短的评估。我需要先知道目录里有什么，"
    "再决定读哪些文件。先列一个计划：了解结构、写一份记录、跑一个命令确认环境、"
    "最后汇总。目录列表和计划可以同时发出，互不依赖。"
)
THINK_2 = "目录已经拿到。接下来把观察写进 report.md，同时跑一条命令确认运行环境。"
THINK_3 = "文件写好了，命令也跑完了。更新计划，再把刚写的文件读回来核对一遍。"
THINK_4 = "核对无误。现在整理成最终答复：结论在前，然后是表格、代码和下一步。"

REPORT = """# 工作区评估记录

- 目录结构清晰，入口文件在根目录
- 缺少自动化测试的入口说明
- 建议补充 README 的运行步骤
"""

FINAL = """## 结论

这个工作区**结构清晰、可以直接上手**，主要缺口在测试入口和运行说明。下面是依据。

### 我做了什么

1. 列出了工作区根目录，确认了入口文件和配置的位置
2. 把观察写进了 `report.md`，并读回来核对
3. 跑了一条命令确认运行环境可用

### 评估结果

| 维度 | 现状 | 评价 | 建议 |
|---|---|---|---|
| 目录结构 | 入口在根目录，配置集中 | 好 | 保持 |
| 测试 | 没有统一的入口说明 | 欠缺 | 增加 `make test` |
| 文档 | README 只有简介 | 一般 | 补充运行步骤 |
| 依赖 | 锁文件齐全 | 好 | 保持 |

### 建议的测试入口

```bash
# 一条命令跑完全部检查
make test        # 单元测试
make lint        # 静态检查
```

```python
def summarize(items: list[str]) -> str:
    \"\"\"把观察合并成一段话。\"\"\"
    return "；".join(item.strip() for item in items if item)
```

### 流程

```mermaid
flowchart LR
  A[了解结构] --> B[写记录]
  B --> C[确认环境]
  C --> D[汇总答复]
```

> 说明：以上是基于当前目录内容的判断，没有运行项目自身的测试。

下一步我可以直接把 README 的运行步骤补上，需要的话告诉我。
"""

ROOM_NOTE = """# 本周周报

- 群聊头像和左右布局已经上线
- 助理的交办卡合成了一张
- 下周：把群聊的三种消息统一成一种气泡
"""

ROOM_FINAL = """## 汇总

周报的要点我记在了共享文件夹的 `weekly.md` 里：

1. **已经上线**：群聊头像、左右布局
2. **本周完成**：助理的交办卡合成一张
3. 下周计划见文件末尾

需要补充的话直接在群里说。
"""

# ui-content (board 19): the same assessment with its claims cited. The labels
# are the stamps this run's own calls produce, in order: S1 the listing, S2
# the write, S3 the command, S4 the read-back.
CITED_FINAL = """## 结论

入口文件在根目录，配置集中在一处[1](#cite:S1)。测试没有统一的入口说明[2](#cite:S2)[4](#cite:S4)，运行环境本身可用[3](#cite:S3)。

| 维度 | 现状 | 依据 |
|---|---|---|
| 目录结构 | 入口在根目录 | [1](#cite:S1) |
| 测试 | 没有统一入口 | [4](#cite:S4) |
| 环境 | 命令能跑通 | [3](#cite:S3) |

下一步我可以把 README 的运行步骤补上。
"""

# ui-content (board 18): what a turn leaves behind. An Agent works in its own
# folder (workspace/agents/<id>/), which keeps what earlier runs wrote:
# "帮我评估一下这个工作区" leaves report.md there. "写几个文件" writes two new
# files (named per run, so they are new every time), a Makefile, and edits
# report.md; "只改文件" edits report.md and the Makefile (each oldText
# survives its own edit, so it can run again); "做一个网页" writes a page.
def result_files():
    n = int(time.time()) % 100000
    return [
        ("write", {"path": "notes/plan-%d.md" % n, "content": "# 计划\n\n1. 了解结构\n2. 补测试入口\n3. 补 README\n"}),
        ("write", {"path": "Makefile", "content": "test:\n\tpython -m pytest\n\nlint:\n\truff check .\n\n.PHONY: test lint\n"}),
        ("edit", {"path": "report.md", "oldText": "# 工作区评估记录", "newText": "# 工作区评估记录\n\n运行：`make test`。"}),
    ]
RESULT_EDITS = [
    ("edit", {"path": "report.md", "oldText": "# 工作区评估记录", "newText": "# 工作区评估记录\n\n检查：`make lint`。"}),
    ("edit", {"path": "Makefile", "oldText": "test:", "newText": "test:  # 全部测试"}),
]
# ui-tasks-files (board 41): what the board's file list shows — one file the
# Agent changed in this conversation, one it made. walks/files.cjs puts
# docs/report.md there first.
RESULT_BOARD = [
    ("edit", {"path": "docs/report.md", "oldText": "结论在前。", "newText": "结论在前，细节在后。"}),
    ("write", {"path": "src/util.go", "content": "package main\n\n// helpers\n" + "// .\n" * 200}),
]
RESULT_PAGE = [("write", {"path": "看板.html", "content": "<!doctype html><meta charset=utf-8><title>看板</title><h1>各目录的文件数</h1><p>src 42 · tests 18 · docs 9</p>\n"})]
# ui-tasks-files (board 25): the round the board's changes tab shows — report.md
# made (five lines, 150 B), README.md given its run steps (+14 −2).
# walks/panel.cjs puts that README.md there first and takes report.md away.
BOARD_REPORT = "# 工作区评估记录\n\n- 目录结构清晰，入口文件在根目录\n- 缺少自动化测试的入口说明\n- 建议补充 README 的运行步骤\n"
BOARD_STEPS = "\n".join([
    "## 运行", "", "1. 安装依赖：`npm install`", "2. 启动：`npm run dev`", "3. 打开 http://localhost:5173", "",
    "## 测试", "", "1. 单元测试：`npm test`", "2. 端到端：`npm run e2e`", "",
    "## 目录", "- `src/`：源码", "- `tests/`：测试",
])
RESULT_PANEL = [
    ("write", {"path": "report.md", "content": BOARD_REPORT}),
    ("edit", {"path": "README.md", "oldText": "运行方法：待补充。\n测试方法：待补充。", "newText": BOARD_STEPS}),
]


ASK_QUESTIONS = {
    "questions": [
        {
            "id": "scope",
            "header": "范围",
            "question": "这次评估希望覆盖哪些部分？",
            "multi_select": True,
            "options": [
                {"label": "代码结构", "description": "目录、模块划分、依赖关系"},
                {"label": "测试", "description": "覆盖情况和运行方式"},
                {"label": "文档", "description": "README 和上手说明"},
            ],
        },
        {
            "id": "depth",
            "header": "深度",
            "question": "需要多细？",
            "multi_select": False,
            "options": [
                {"label": "快速浏览", "description": "几分钟，只看要点"},
                {"label": "完整评估", "description": "逐个模块看，给出改进清单"},
            ],
        },
    ]
}


# e2e.cjs (web-search): what the search service answers every query with.
SEARCH_RESULTS = [
    {"title": "Pogo 发布说明：第三个候选版本", "url": "https://docs.example.invalid/pogo/release-notes",
     "content": "这一版加了网页搜索和出网代理。"},
    {"title": "Pogo 的安全说明", "url": "https://docs.example.invalid/pogo/security",
     "content": "命令在会话的边界里运行，出网代理默认关着。"},
]


LONG_PARAGRAPH = (
    "这一段用来测很长的回答：正文要保持合适的行宽，滚动时不掉帧，回到底部的按钮在该出现的时候出现。"
    "每一段都写成完整的句子，这样可以看出行距和段距是不是舒服。"
)


def long_answer(sections=24):
    parts = ["## 很长的回答\n\n下面一共 %d 节，每节两段。\n" % sections]
    for i in range(1, sections + 1):
        parts.append("\n### 第 %d 节\n\n%s\n\n%s\n" % (i, LONG_PARAGRAPH, LONG_PARAGRAPH))
        if i % 6 == 0:
            parts.append("\n```python\nfor step in range(%d):\n    print(step)\n```\n" % i)
    return "".join(parts)


RICH = """## 富文本

一句话里有 `行内代码`、**加粗**、[链接](https://example.com) 和脚注式的说明。

| 项 | 数值 | 说明 |
|---|---:|---|
| 首屏 | 600 KB | 目标 |
| 会话页 | 800 KB | 目标 |

```go
func main() {
\tfmt.Println("hello")
}
```

```mermaid
flowchart LR
  A[提问] --> B{要不要动手}
  B -- 要 --> C[工具调用]
  B -- 不要 --> D[直接回答]
  C --> D
```

行内公式 $E = mc^2$，以及单独一行的：

$$\\int_0^1 x^2 \\, dx = \\frac{1}{3}$$

> 引用块：结论先行，依据在后。

1. 有序列表第一项
2. 第二项
   - 嵌套的无序项
"""

# ui-content (boards 06, 18, 19): content blocks at their awkward sizes — a long
# file, a one-liner, a table wider than the column, a data table that pages, a
# chart and a second kind of diagram.
# conv-events (board 14): an answer written a few characters at a time, with
# a diagram and a table in the middle, to see the newest text fade in, the dot
# at the end of the text, and a block hold its place until it is complete.
STREAM_PARTS = [
    ("这个工作区结构清晰、可以直接上手，主要缺口在测试入口和运行说明。目录按功能划分，入口文件在根目录。\n\n", 3, 0.06),
    ("```mermaid\nflowchart LR\n  A[读目录] --> B[看入口]\n  B --> C[跑测试]\n  C --> D[写说明]\n```\n\n", 6, 0.12),
    ("各部分的情况：\n\n", 3, 0.06),
    ("| 部分 | 状态 | 说明 |\n| --- | --- | --- |\n| 入口 | 完整 | 根目录 main.go |\n| 测试 | 缺失 | 没有统一入口 |\n| 文档 | 部分 | README 缺运行方法 |\n\n", 6, 0.12),
    ("先补测试入口，再写运行说明。", 3, 0.08),
]


def blocks_answer():
    code = "\n".join(
        ["import json", "from pathlib import Path", "", "", "def load(path: Path) -> dict:",
         '    """读入一份配置，缺省值补齐。"""', "    data = json.loads(path.read_text())"]
        + ["    data.setdefault(%r, %d)  # 第 %d 项" % ("key_%02d" % i, i * 7, i) for i in range(1, 31)]
        + ["    return data"])
    head = "| 目录 | 文件数 | 代码行 | 测试行 | 注释率 | 最近改动 | 负责人 | 构建时间 | 说明 |"
    rule = "|---|---|---|---|---|---|---|---|---|"
    rows = ["| %s | %d | %s | %s | %d%% | 2026-11-%02d | %s | %dms | %s |" % (
        name, files, "{:,}".format(files * 137), "{:,}".format(files * 41), 12 + files % 9, 3 + files % 9,
        owner, 80 + files * 3, note) for name, files, owner, note in [
        ("src", 42, "王", "入口和主要逻辑都在这里，拆分之后按功能分了子目录"),
        ("tests", 18, "李", "单元测试为主"), ("docs", 9, "—", "只有简介"),
        ("scripts", 6, "王", "发布和检查脚本"), ("web", 31, "赵", "前端，单独构建")]]
    csv = "name,files,lines,share\n" + "\n".join(
        "%s,%d,%d,%d%%" % (name, n, n * 137, n * 3) for name, n in [
            ("app.py", 12), ("config.py", 3), ("cli.py", 7), ("models.py", 15), ("views.py", 21), ("utils.py", 4),
            ("auth.py", 9), ("db.py", 11), ("cache.py", 2), ("jobs.py", 6), ("mail.py", 1), ("search.py", 8),
            ("export.py", 5), ("admin.py", 13)])
    chart = json.dumps({"title": {"text": "各目录的文件数"}, "tooltip": {},
                        "xAxis": {"type": "category", "data": ["src", "tests", "docs", "scripts", "web"]},
                        "yAxis": {"type": "value"}, "series": [{"type": "bar", "data": [42, 18, 9, 6, 31]}]},
                       ensure_ascii=False, indent=1)
    return "\n".join([
        "## 内容块", "", "一段很长的代码：", "", "```python", code, "```", "",
        "一条短命令：", "", "```bash", "make test", "```", "",
        "一张比正文栏宽的表：", "", head, rule, *rows, "",
        "一张数据表：", "", "```csv", csv, "```", "",
        "一张图表：", "", "```echarts", chart, "```", "",
        "一张时序图：", "", "```mermaid", "sequenceDiagram",
        "  participant 用户", "  participant Agent", "  participant 工具",
        "  用户->>Agent: 帮我评估工作区", "  Agent->>工具: 列目录", "  工具-->>Agent: 12 个文件",
        "  Agent-->>用户: 结论和依据", "```", "",
        "列表里的代码：", "", "1. 先装依赖：", "   ```bash", "   pip install -r requirements.txt", "   ```",
        "2. 再跑测试。", ""])


MANY_STEPS = [
    ("ls", {"path": "."}), ("read", {"path": "README.md"}), ("ls", {"path": "src"}),
    ("read", {"path": "src/app.py"}), ("grep", {"pattern": "def ", "path": "src"}), ("read", {"path": "pyproject.toml"}),
    ("find", {"pattern": "*.py", "path": "."}), ("read", {"path": "README.md"}), ("grep", {"pattern": "import", "path": "src"}),
    ("ls", {"path": "."}), ("read", {"path": "src/app.py"}), ("ls", {"path": "src"}),
]

# The "分步检查" steps (e2e.cjs): eight different calls that succeed in an
# empty Agent folder.
CHECK_STEPS = [("ls", {"path": "."})] + [("find", {"pattern": p}) for p in
                                        ("*.md", "*.py", "*.txt", "*.json", "*.toml", "*.yaml", "*.sh")]

# The "快答" answer (e2e.cjs, seed-long.cjs): a few paragraphs, a list and a
# little code, so a long conversation made of it looks like a real one.
QUICK_ANSWER = """好的，简短回答：

这一轮看的是入口文件和配置。**结论**：结构清楚，改动集中在 `src/app.py`。

1. 入口在根目录，依赖写在 `pyproject.toml`
2. 测试还没有统一的入口

```python
def main() -> None:
    print("ready")
```

需要的话我可以接着补上测试。
"""


def chunk(delta=None, finish=None, usage=None):
    obj = {
        "id": "mock",
        "object": "chat.completion.chunk",
        "model": MODEL,
        "choices": []
        if delta is None and finish is None
        else [{"index": 0, "delta": delta or {}, "finish_reason": finish}],
    }
    if usage is not None:
        obj["usage"] = usage
    return ("data: " + json.dumps(obj, ensure_ascii=False) + "\n\n").encode()


# conv-events (edit-stream, 11-19): what the streamed-write scenarios write.
# A file long enough to watch it type in (about four seconds at the pace
# below), and one for an edit to replace a block of.
STREAM_DEMO = "".join(f"第 {i} 行：流式写入的演示内容，看它一行一行出来。\n" for i in range(1, 121))
EDIT_DEMO_BEFORE = "".join(f"旧的第 {i} 行\n" for i in range(1, 31))
EDIT_DEMO_OLD = "".join(f"旧的第 {i} 行\n" for i in range(11, 16))
EDIT_DEMO_NEW = "".join(f"新写的第 {i} 行：替换掉原来那一段。\n" for i in range(1, 13))
# 11-28: a write that replaces a whole file to change three places in it, as
# the IOC conversation's Agent did with no edit tool: what the page draws while
# such a write arrives ("演示改写整个文件"), and one that drifts into prose half
# way through ("演示改写写坏了").
REWRITE_BEFORE = "".join(
    ("import sqlite3\nimport threading\n" if i == 8 else
     "LOCK = threading.Lock()\n" if i == 22 else
     "    def log_message(self, *a):\n        pass\n" if i == 140 else
     f"    value_{i} = compute({i})  # 第 {i} 行\n")
    for i in range(1, 301))
REWRITE_AFTER = (REWRITE_BEFORE
                 .replace("import sqlite3\nimport threading\n", "import sqlite3\nimport sys\nimport threading\n")
                 .replace("LOCK = threading.Lock()\n", "LOCK = threading.Lock()\nLOG_LOCK = threading.Lock()\n")
                 .replace("    def log_message(self, *a):\n        pass\n",
                          "    def log_message(self, fmt, *a):\n        with LOG_LOCK:\n            sys.stdout.write(fmt % a + \"\\n\")\n"))
REWRITE_GARBLED = REWRITE_AFTER.replace(
    "    value_200 = compute(200)  # 第 200 行\n",
    "".join(f"Let me think about what I can reliably do, step {i}.\n" for i in range(1, 160)))
# The sizes of the first argument pieces the Aliyun line sent for a write
# (11-19 probe: 239 pieces of 1 to 18 characters over six seconds), cycled.
TYPED_PIECES = (1, 8, 10, 5, 3, 11, 2, 5, 12, 11, 18, 7, 4, 9, 14, 6)


def pieces(text, size):
    return [text[i : i + size] for i in range(0, len(text), size)]


# Requests already turned away once by the "等待重试" scenario, by the number
# of messages and the person's words: its retry is answered.
TURNED_AWAY = set()

PLAN_DEMO = """## 要做什么

把演示用的笔记整理成一份能直接读的文档。

## 步骤

1. 新建 `notes/plan-demo.md`，写上标题和一段说明。
2. 读回来核对内容。

## 怎么验证

读回文件，确认标题和说明都在。

## 不确定的地方

- 文件名是否要换成别的；没有特别要求的话就用 `plan-demo.md`。"""


COMPACT_DELAY = float(os.environ.get("MOCK_COMPACT_DELAY", "0") or 0)


# 线9 (F4): the leave service, fixed the way the woken Agent fixes it.
LEAVE_FIXED = """import json
import logging
import os
from http.server import BaseHTTPRequestHandler, HTTPServer

RATE = float(os.environ.get("LEAVE_RATE", "1.0"))
if "LEAVE_RATE" not in os.environ:
    logging.warning("LEAVE_RATE is not set; using 1.0")


class Leave(BaseHTTPRequestHandler):
    def do_GET(self):
        body = b"ok" if self.path == "/health" else json.dumps({"rate": RATE}).encode()
        self.send_response(200)
        self.end_headers()
        self.wfile.write(body)


HTTPServer(("0.0.0.0", int(os.environ.get("PORT", "8080"))), Leave).serve_forever()
"""


def text_of(message):
    content = message.get("content")
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return "".join(p.get("text", "") for p in content if isinstance(p, dict))
    return ""


# The two reference lists an assistant reads (web/assistant_tool_refs.go):
# "# Tools of … conversations" and "# MCP servers of … conversations".
TOOL_REF_HEADS = ("# Tools of ", "# MCP servers of ")


def current_state(system_text, messages):
    """The session state the model was last told: the newest state note
    (agent/runtime_prompt.go), which replaces the system prompt's account, or
    the system prompt."""
    note = ""
    for m in messages:
        said = text_of(m) if m.get("role") == "user" else ""
        if said.startswith("[pogo] Background from the host, for reference only"):
            note = said
    return note or system_text


def tool_ref_sections(state):
    """The two lists' text, as the model was given it."""
    keep, out = False, []
    for line in state.split("\n"):
        if line.startswith("# "):
            keep = line.startswith(TOOL_REF_HEADS)
        if keep:
            out.append(line)
    return "\n".join(out).strip()


def listed_tools(state):
    """(name, Agents) for each tool on the lists: a built-in or Skill tool by
    its name, an MCP tool as server/tool; Agents is what "— Agents: …" says,
    "" when every Agent has it (or there is only one)."""
    out, section, server, server_agents = [], "", "", ""
    for line in state.split("\n"):
        if line.startswith("# "):
            section = line
            continue
        head, _, rest = line.partition(":")
        agents = rest.split("— Agents: ", 1)[1].strip() if "— Agents: " in rest else ""
        if section.startswith("# Tools of ") and line.startswith("- "):
            out.append((head[2:].strip(), agents))
        elif section.startswith("# MCP servers of ") and line.startswith("- "):
            server, server_agents = head[2:].strip(), agents
        elif section.startswith("# MCP servers of ") and line.startswith("  - ") and server and not line.startswith("  - also:"):
            out.append((server + "/" + head[4:].strip(), server_agents))
    return out


def word_in(text, word):
    return re.search(r"(^|[^A-Za-z0-9_/])" + re.escape(word) + r"([^A-Za-z0-9_/]|$)", text) is not None


def first_json(text):
    """The first JSON object in a tool result, or {}."""
    at = text.find("{")
    if at < 0:
        return {}
    try:
        return json.JSONDecoder().raw_decode(text[at:])[0]
    except ValueError:
        return {}


def turn_results(messages, last_user):
    """The tool calls since the person's last message, as (name, args, result)."""
    calls, out = {}, []
    for m in messages[last_user + 1 :]:
        if m.get("role") == "assistant":
            for tc in m.get("tool_calls") or []:
                fn = tc.get("function") or {}
                try:
                    args = json.loads(fn.get("arguments") or "{}")
                except ValueError:
                    args = {}
                calls[tc.get("id")] = (fn.get("name") or "", args)
        elif m.get("role") == "tool":
            name, args = calls.get(m.get("tool_call_id"), ("", {}))
            out.append((name, args, text_of(m)))
    return out


def report_from_facts(facts):
    """A work report the way 我的助理 is told to write one (web/super_report.go):
    the period in a sentence, what was done with its links, what is still
    going, then the totals copied from the facts, not counted again."""
    head = re.search(r"^# Activity of .*?, (.+)$", facts, re.M)
    period = (head.group(1) if head else "这段时间").replace(" to ", " 至 ")
    if "No conversation with" in facts or "has no conversations" in facts:
        return f"**{period}**没有和 Agent 的对话，也没有交出或完成的工作。"
    sections = re.split(r"^### \d+\. ", facts, flags=re.M)[1:]
    done, going = [], []
    for sec in sections:
        agent, _, title = sec.splitlines()[0].partition(" — ")
        title = title.strip().strip('"')
        link = re.search(r"^- link: (\S+)", sec, re.M)
        answer = re.search(r'^- last answer: "(.*)"$', sec, re.M)
        now = re.search(r"; now ([^\n;]+)", sec)
        line = f"- **{agent}**：[{title}]({link.group(1) if link else '#'})"
        if answer:
            line += f" —— {answer.group(1)[:60]}"
        if now:
            going.append(line + f"（{now.group(1)}）")
        else:
            done.append(line)
    convs = re.search(r"Conversations active in the period: (\d+) \((\d+) started", facts)
    reqs = re.search(r"Requests sent in the period[^:]*: (\d+)", facts)
    files = re.search(r"Files the Agents wrote or edited: (\d+)", facts)
    now_line = re.search(r"Right now: (\d+) running, (\d+) waiting", facts)
    out = [f"**{period} 的工作报表**", ""]
    # A period that runs to today also says what stands now (web/super_report_now.go).
    for title, head, none in (("Waiting for the user now", "需要你处理", "没有在等你处理的事。"), ("Not working now", "没在正常运行", "都在正常运行。")):
        got = re.search(r"^## " + title + r": (\d+)\n((?:- [^\n]*\n?)*)", facts, re.M)
        if got:
            items = [l[2:] for l in got.group(2).splitlines() if l.startswith("- ")]
            out += [f"### {head}（{got.group(1)}）", *([f"- {l}" for l in items] if int(got.group(1)) else [f"- {none}"]), ""]
    out += [f"这段时间在 {len(sections)} 个会话里推进了工作，下面按会话列出。", ""]
    if done:
        out += ["### 做完的", *done, ""]
    if going:
        out += ["### 还在进行或等你的", *going, ""]
    out += ["### 数字", "", "| 项目 | 数量 |", "|---|---|"]
    if convs:
        out.append(f"| 活跃的会话 | {convs.group(1)}（新开 {convs.group(2)}） |")
    if reqs:
        out.append(f"| 发出的请求 | {reqs.group(1)} |")
    if files:
        out.append(f"| 改过的文件 | {files.group(1)} |")
    if now_line:
        out.append(f"| 现在在跑 / 等你 | {now_line.group(1)} / {now_line.group(2)} |")
    chart = re.search(r"^## Model calls by day, a chart to copy as it is\n(```echarts\n.*?\n```)", facts, re.M | re.S)
    if chart:
        out += ["", chart.group(1)]
    repeats = re.findall(r'^- "(.+?)" · (\d+) times? on .*?to make it a Skill of "(.+?)": (\S+)$', facts, re.M)
    if repeats:
        out += ["", "### 可以存成技能"]
        for text, times, agent, link in repeats:
            out.append(f"- “{text}”这段时间问了 {times} 次，可以存成 **{agent}** 的一个技能：[存成技能]({link})（只会把请求填进它的输入框，发不发由你）")
    return "\n".join(out)


def report_page_from_facts(facts):
    """The report as the work-report Skill's template writes it: the part
    between its markers, which report_page puts into the template."""
    head = re.search(r"^# Activity of .*?, (.+)$", facts, re.M)
    period = (head.group(1) if head else "这段时间").replace(" to ", " – ")
    num = lambda pattern: (re.search(pattern, facts) or [None, "0"])[1]
    stats = [(num(r"Conversations active in the period: (\d+)"), "活跃的会话"), (num(r"Requests sent in the period[^:]*: (\d+)"), "发出的请求"),
             (num(r"Files the Agents wrote or edited: (\d+)"), "写过的文件"), (num(r"Right now: \d+ running, (\d+) waiting"), "在等你")]
    rows = []
    for sec in re.split(r"^### \d+\. ", facts, flags=re.M)[1:]:
        agent, _, title = sec.splitlines()[0].partition(" — ")
        answer = re.search(r'^- last answer: "(.*)"$', sec, re.M)
        rows.append(f'<li class="item"><span class="pill ok">完成</span><div class="item-main"><p class="item-title">{agent} — {title.strip().strip(chr(34))}</p>'
                    f'<p class="item-text">{(answer.group(1)[:60] if answer else "")}</p></div></li>')
    cards = "".join(f'<div class="stat card"><span class="stat-value">{v}</span><span class="stat-label">{l}</span></div>' for v, l in stats)
    return (f'<main class="page"><header class="masthead"><p class="eyebrow">工作报表 · 我的助理</p><h1>本周工作报表</h1>'
            f'<p class="meta"><span>{period}</span></p><p class="lead">这周在 {len(rows)} 个会话里推进了工作。</p></header>'
            f'<div class="stats">{cards}</div><section><h2>做完的事</h2><ul class="items card">{"".join(rows) or "<li class=item>这段时间没有会话。</li>"}</ul></section>'
            '<footer class="colophon">数字由 Pogo 统计，文字由我的助理整理。</footer></main>')


def service_scene(user_text, messages, last_user, think, say, call):
    """agent-full-ops: what the panel alone did for a standing service, done in
    the conversation: a backup, a package, putting a backup back, deleting a
    service, and what was asked (web-service-manage.cjs). Returns True when it
    answered, False when it called a tool."""
    done = turn_results(messages, last_user)
    results = [(a, first_json(r), r) for n, a, r in done if n == "web_service"]
    step = len(results)
    stamp = str(len(messages))
    if results and not results[-1][1]:
        say(f"这一步没做成：{results[-1][2][:300]}\n\n我先停在这里。")
        return True
    named = re.search(r"“([^”]+)”", user_text)
    name = named.group(1) if named else "请假"

    def service_id():
        listing = results[0][1] if results else {}
        return next((s.get("service_id") for s in listing.get("standing_services") or [] if s.get("name") == name), "")

    if "演示服务申请" in user_text:
        if step == 0:
            call([("web_service", {"action": "requests"})])
            return False
        asked = results[0][1]
        lines = [f"- {a.get('request')}：{a.get('state')}" for a in asked.get("asks") or []]
        waits = [f"- 第 {p.get('service_version')} 版（{p.get('name')}）等你确认" for p in asked.get("proposals") or []]
        say("我提过、等你定的事：\n\n" + ("\n".join(lines + waits) or "没有在等的。"), size=4, delay=0.02)
        return True
    if step == 0:
        call([("web_service", {"action": "list"})])
        return False
    sid = service_id()
    if not sid:
        say(f"没找到叫“{name}”的常驻服务。")
        return True
    if "演示服务备份" in user_text:
        if step == 1:
            think("先看已有的备份。")
            call([("web_service", {"action": "backups", "service_id": sid})])
        elif step == 2:
            call([("web_service", {"action": "backup", "service_id": sid, "operation_id": "backup-" + stamp})])
        else:
            made = results[2][1].get("backup") or {}
            say(f"给“{name}”做好了备份 `{made.get('id')}`（{made.get('files')} 个文件，{made.get('bytes')} 字节）。以后要退回这份数据，跟我说一声，我会请你确认。", size=4, delay=0.02)
            return True
        return False
    if "演示服务版本" in user_text:
        if step == 1:
            call([("web_service", {"action": "versions", "service_id": sid})])
        elif step == 2:
            call([("web_service", {"action": "diff", "service_id": sid})])
        else:
            rows = results[1][1].get("versions") or []
            diff = results[2][1]
            lines = [f"- {v.get('service_version')}{'（在用）' if v.get('in_use') else ''}：{v.get('note') or v.get('source')}" for v in rows]
            files = len(diff.get('changes') or [])
            what = f"是第一版，带来了 {files} 个文件" if diff.get('from_empty') else f"比 {diff.get('base_version')} 改了 {files} 个文件"
            say(f"“{name}”有 {len(rows)} 个版本：\n\n" + "\n".join(lines) + f"\n\n{diff.get('service_version')} {what}。", size=4, delay=0.02)
            return True
        return False
    if "演示服务导出" in user_text:
        if step == 1:
            call([("web_service", {"action": "export", "service_id": sid, "package": "source"})])
        else:
            pkg = results[1][1]
            say(f"“{name}”第 {pkg.get('service_version')} 版的服务包放在工作区 `{pkg.get('path')}`（{pkg.get('bytes')} 字节），可以在文件里下载。", size=4, delay=0.02)
            return True
        return False
    if "演示恢复数据" in user_text:
        if step == 1:
            call([("web_service", {"action": "backups", "service_id": sid})])
        elif step == 2:
            backups = results[1][1].get("backups") or []
            if not backups:
                say(f"“{name}”还没有备份，恢复不了。")
                return True
            latest = sorted(backups, key=lambda b: b.get("created_at", ""))[-1]
            think("用最近的那份备份，请你确认。")
            call([("web_service", {"action": "restore", "service_id": sid, "backup_id": latest.get("id"), "operation_id": "restore-" + stamp, "message": "按你说的，换回最近一次备份的数据"})])
        else:
            receipt = results[2][1]
            answer = receipt.get("answer")
            if answer == "accepted":
                kept = (receipt.get("restore") or {}).get("previous_backup_id")
                say(f"你同意了，正在把“{name}”的数据换成备份 `{(receipt.get('restore') or {}).get('backup_id')}`。" + (f"换下来的数据另存成了 `{kept}`。" if kept else "") + "做完后服务会自己起来，可以用 backups 看结果。", size=4, delay=0.02)
            elif answer == "declined":
                say(f"你说先不恢复，“{name}”的数据没动。", size=4, delay=0.02)
            else:
                say(f"没有恢复：{receipt.get('reason') or answer}。", size=4, delay=0.02)
            return True
        return False
    # 演示删除服务
    if step == 1:
        call([("web_service", {"action": "delete", "service_id": sid, "operation_id": "delete-" + stamp, "message": "你说这个服务不用了"})])
        return False
    receipt = results[1][1]
    if receipt.get("deleted"):
        say(f"“{name}”删掉了：版本、备份和运行数据都不在了。", size=4, delay=0.02)
    elif receipt.get("answer") == "declined":
        say(f"你说先不删，“{name}”还在。", size=4, delay=0.02)
    else:
        say(f"没有删除：{receipt.get('reason') or receipt.get('answer')}。", size=4, delay=0.02)
    return True


def workflow_scene(user_text, system_text, tool_names, messages, last_user, think, say, call):
    """agent-full-ops: setting up a dataflow workflow's MCP event trigger,
    reading what it started, restoring an old version and moving a workflow as
    a template, all in the conversation (workflow-chat.cjs). Returns True when
    it answered, False when it called a tool."""
    done = turn_results(messages, last_user)
    flows = [(n, a, first_json(r), r) for n, a, r in done if n.startswith("agent_workflow_")]
    last = done[-1] if done else None
    if last and last[0].startswith("agent_workflow_") and '"ok":true' not in last[2].replace(" ", ""):
        say(f"这一步没做成：{last[2][:300]}\n\n我先停在这里。")
        return True
    if "agent_workflow_read" not in tool_names and not done:
        # The workflow tools are declared once their Skill is read.
        skill = re.search(r"<location>([^<]*agent-workflows/SKILL\.md)</location>", system_text)
        think("先读内部工作流的技能说明。")
        call([("read", {"path": skill.group(1) if skill else "agent-workflows/SKILL.md"})])
        return False
    named = lambda listing, name: next((w for w in listing.get("workflows") or [] if w.get("name") == name), None)
    step = len(flows)
    if "演示事件触发" in user_text:
        if step == 0:
            think("先看这个账号能用哪些事件来源。")
            call([("agent_workflow_read", {"action": "event_sources"})])
        elif step == 1:
            sources = flows[0][2].get("sources") or []
            if not flows[0][2].get("events_enabled") or not sources:
                say(flows[0][2].get("next") or "这个账号还没有能用的事件来源，要管理员先授权。")
                return True
            call([("agent_workflow_read", {"action": "list"})])
        elif step == 2:
            source = flows[0][2]["sources"][0]["source_id"]
            think("找到工单来源，看它有哪些事件。")
            call([("agent_workflow_read", {"action": "event_types", "source_id": source})])
        else:
            source = flows[0][2]["sources"][0]["source_id"]
            flow = named(flows[1][2], "工单分诊") or {}
            form = {"source_id": source, "event_name": "ticket.created", "workflow_id": flow.get("id", ""), "version_id": flow.get("enabled_version", ""),
                    "arguments": {"team": "IT"}, "mapping": {"title": "/data/ticket/title", "requester": "/data/ticket/requester", "urgent": "/data/urgent"}}
            if step == 3:
                think("新工单事件带标题、提单人和是否紧急，先拿一条样例试映射。")
                call([("agent_workflow_read", {"action": "event_preview", **form, "sample": {"data": {"ticket": {"title": "打印机卡纸", "requester": "王五"}, "urgent": True}}})])
            elif step == 4:
                think("映射对得上，存成绑定。")
                call([("agent_workflow_enable", {"action": "bind_event", "request_id": "ticket-trigger-" + flow.get("id", "")[-8:], **form})])
            elif step == 5:
                binding = flows[4][2].get("binding") or {}
                call([("agent_workflow_enable", {"action": "enable_binding", "binding_id": binding.get("binding_id", ""), "binding_revision": binding.get("binding_revision", 1)})])
            elif step == 6:
                call([("agent_workflow_read", {"action": "event_bindings", "workflow_id": flow.get("id", "")})])
            else:
                preview = flows[3][2].get("inputs") or {}
                rows = flows[6][2].get("bindings") or [{}]
                state = {"active": "监听中", "pending": "正在连上来源", "connecting": "正在连上来源"}.get(rows[0].get("state"), rows[0].get("state"))
                say("“工单分诊”已经接到工单系统的新工单事件上了（只收 IT 组）。\n\n"
                    f"- **来源**：{flows[0][2]['sources'][0]['source_name']}，事件 `ticket.created`\n"
                    "- **映射**：标题 → title，提单人 → requester，是否紧急 → urgent\n"
                    f"- **样例试过**：{json.dumps(preview, ensure_ascii=False)}\n"
                    f"- **现在**：{state}，每来一张新工单就起一次运行，停在“分诊确认”等你确认。\n\n"
                    "要暂停或改映射，直接跟我说。", size=4, delay=0.02)
                return True
        return False
    if "演示事件记录" in user_text:
        if step == 0:
            call([("agent_workflow_read", {"action": "event_bindings"})])
        elif step == 1:
            rows = flows[0][2].get("bindings") or []
            if not rows:
                say("这个 Agent 还没有事件绑定。")
                return True
            call([("agent_workflow_read", {"action": "event_history", "binding_id": rows[0]["binding_id"]})])
        else:
            history = flows[1][2].get("history") or []
            admitted = [h for h in history if h.get("kind") == "admitted"]
            lines = [f"- `{h.get('event_id')}` → 运行 `{h.get('run_id')}`，{ {'waiting_confirmation': '等你确认', 'completed': '已完成'}.get(h.get('run_status'), h.get('run_status')) }" for h in admitted[:5]]
            say(f"收到 {len(admitted)} 张新工单，都起了运行：\n\n" + ("\n".join(lines) or "（还没有）") + "\n\n等确认的去工作流页的运行里点“确认”。", size=4, delay=0.02)
            return True
        return False
    if "演示恢复旧版本" in user_text:
        if step == 0:
            call([("agent_workflow_read", {"action": "list"})])
        elif step == 1:
            flow = named(flows[0][2], "日报") or {}
            think("看“日报”存过的版本。")
            call([("agent_workflow_read", {"action": "versions", "workflow_id": flow.get("id", "")})])
        elif step == 2:
            flow = named(flows[0][2], "日报") or {}
            versions = flows[1][2].get("versions") or []
            older = next((v for v in versions if not v.get("is_current_draft")), {})
            think(f"上一版是第 {older.get('revision')} 次保存的，恢复成草稿。")
            call([("agent_workflow_edit", {"action": "restore", "request_id": "daily-restore-1", "workflow_id": flow.get("id", ""), "expected_revision": flow.get("revision", 0),
                                           "version_id": older.get("version_id", ""), "target_revision": older.get("revision", 0)})])
        elif step == 3:
            flow = named(flows[0][2], "日报") or {}
            call([("agent_workflow_read", {"action": "export_template", "workflow_id": flow.get("id", "")})])
        elif last and last[0] != "write":
            call([("write", {"path": "exports/日报.workflow.json", "content": flows[3][2].get("template_json", "")})])
        else:
            restored = flows[2][2].get("workflow") or {}
            say(f"“日报”已经恢复成上一版的内容，存成第 {restored.get('revision')} 次保存的草稿；启用的版本没动，要用它时说一声我再启用。\n\n"
                "模板导出到了 `exports/日报.workflow.json`，可以在文件里下载，或者让别的 Agent 导入。", size=4, delay=0.02)
            return True
        return False
    # 演示导入模板
    if step == 0:
        call([("agent_workflow_edit", {"action": "import_template", "request_id": "daily-import-1", "path": "exports/日报.workflow.json"})])
        return False
    imported = flows[0][2].get("workflow") or {}
    say(f"导入好了：新流程“{imported.get('name')}”（`{imported.get('id')}`），和原来那份互不影响。还没启用，要试跑或启用跟我说。", size=4, delay=0.02)
    return True


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def search(self):
        # e2e.cjs (web-search): a SearXNG-shaped search service. search.json
        # points web_search here; every query gets the same two results, and
        # the query is logged so a check can see what was asked.
        from urllib.parse import urlparse, parse_qs
        q = (parse_qs(urlparse(self.path).query).get("q") or [""])[0]
        with open(LOG, "a") as log:
            log.write(json.dumps({"t": time.time(), "search": q}, ensure_ascii=False) + "\n")
        body = json.dumps({"query": q, "results": SEARCH_RESULTS}, ensure_ascii=False).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path.startswith("/search"):
            return self.search()
        if self.path.startswith("/health"):
            # e2e.cjs (egress-off): something on this machine a command can reach.
            self.send_response(200)
            self.send_header("Content-Type", "text/plain")
            self.send_header("Content-Length", "2")
            self.end_headers()
            self.wfile.write(b"ok")
            return
        # e2e.cjs: which key the model list was asked with ("测试连接" on the
        # models page), as a short hash in <log>.auth — never the key itself.
        import hashlib
        with open(LOG + ".auth", "a") as seen:
            seen.write(hashlib.sha256((self.headers.get("Authorization") or "").encode()).hexdigest()[:16] + "\n")
        # MOCK_MODELS (comma-separated) lists other names instead, as a company's
        # gateway would (intranet-model.sh shots: a chat model or two and an
        # embedding one). Every name answers the same script.
        listed = [m.strip() for m in os.environ.get("MOCK_MODELS", "").split(",") if m.strip()] or [MODEL]
        body = json.dumps({"data": [{"id": m, "object": "model"} for m in listed]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        if self.path.startswith("/search"):
            return self.search()
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length)
        try:
            req = json.loads(raw)
        except Exception:
            req = {}
        messages = req.get("messages") or []
        tool_names = [t.get("function", {}).get("name") for t in req.get("tools") or []]
        with open(LOG, "a") as log:
            log.write(json.dumps({
                "t": time.time(), "tools": len(tool_names), "tool_names": tool_names, "bytes": len(raw),
                "roles": [m.get("role") for m in messages],
                "users": [text_of(m)[:160] for m in messages if m.get("role") == "user"],
                "model": req.get("model"), "thinking": req.get("thinking"), "stop": req.get("stop"),
            }, ensure_ascii=False) + "\n")

        if req.get("model") == "glm-5.3" and isinstance(req.get("thinking"), dict) and req["thinking"].get("type") == "disabled":
            # glm-5.3 as Aliyun serves it: thinking cannot be switched off, and
            # a request that tries is refused with these words (r56). The
            # assistant's dispatcher switches it off; it must answer anyway.
            body = json.dumps({"error": {"code": "invalid_parameter_error", "message": "The value of the enable_thinking parameter is restricted to True.", "type": "invalid_request_error"}}).encode()
            self.send_response(400)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        last_user = -1
        for i, m in enumerate(messages):
            # The host's own notes start with "<" or "["; a message with an
            # attachment starts with "[附件…]" but is the person's (e2e.cjs),
            # and so is the assistant page's /report request ("<work-report").
            said = text_of(m).lstrip()
            if m.get("role") == "user" and (not said.startswith(("<", "[")) or said.startswith(("[附件", "<work-report"))):
                last_user = i
        phase = sum(1 for m in messages[last_user + 1 :] if m.get("role") == "tool")
        user_text = text_of(messages[last_user]) if last_user >= 0 else ""
        # A job the assistant hands over opens with the host's own paragraph on
        # how to go about it (web/assistant.go, workBriefFor). What that says
        # is nobody's request: since cf6861b4 it names 提问, a scenario here.
        user_text = re.sub(r"（助理转来的任务 [^（）]*）", "", user_text)

        if "出错" in user_text and "bash" in tool_names:
            # A provider outage: every attempt fails, so the retry notices and the final error can be seen.
            body = json.dumps({"error": {"message": "upstream overloaded", "type": "server_error"}}).encode()
            self.send_response(503)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        if "演示额度用完" in user_text and phase == 0:
            # conv-events (core-finish 9ea4ad7b): the plan's allowance is used
            # up, Zhipu's way (code 1308, "Your limit will reset at …"), once
            # per message. The server books "到点继续" for that time and sends
            # "继续" then; the page says when, with 取消. "…一小时后" resets in
            # an hour (to cancel), anything else in six seconds (to see it go on).
            key = (len(messages), user_text)
            if key not in TURNED_AWAY:
                TURNED_AWAY.add(key)
                import datetime
                wait = 3600 if "一小时后" in user_text else 6
                at = datetime.datetime.now(datetime.timezone(datetime.timedelta(hours=8))) + datetime.timedelta(seconds=wait)
                message = "Usage limit reached for 5 hour. Your limit will reset at " + at.strftime("%Y-%m-%dT%H:%M:%S+08:00")
                body = json.dumps({"error": {"message": message, "type": "rate_limit_error", "code": "1308"}}).encode()
                self.send_response(429)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
        if "等待重试" in user_text and "bash" in tool_names and phase == 0:
            # The provider is busy and asks to be tried again in 30 seconds
            # (Retry-After). The first request for a message is turned away;
            # the retry of the same request is answered, whether it comes when
            # the 30 seconds are up or at once because "retry now" was pressed.
            key = (len(messages), user_text)
            if key not in TURNED_AWAY:
                TURNED_AWAY.add(key)
                body = json.dumps({"error": {"message": "rate limit reached, try again later", "type": "rate_limit_error"}}).encode()
                self.send_response(429)
                self.send_header("Content-Type", "application/json")
                self.send_header("Retry-After", "30")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
        if "演示额度用完" in user_text and "bash" in tool_names and phase == 0:
            # The plan's usage limit is used up and the provider says to come
            # back in two hours (Retry-After): the client does not retry, the
            # run ends saying so, and the conversation is to go on by itself
            # at that time (web/resume_later.go). The sidebar's row says
            # "HH:MM 自动继续" until a run starts in it. Every request for the
            # message is refused; the next message in the conversation is not.
            body = json.dumps({"error": {"message": "You've reached your 5-hour usage limit.", "type": "rate_limit_reached_error"}}).encode()
            self.send_response(429)
            self.send_header("Content-Type", "application/json")
            self.send_header("Retry-After", "7200")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        if "服务商报错" in user_text and "bash" in tool_names or "中途报错" in user_text and "bash" in tool_names and phase >= 2:
            # e2e.cjs: the same outage, but the provider asks to come back in
            # 0.3 seconds, so every retry and the final failure fit in a few
            # seconds instead of the client's own minute-long backoff.
            # "中途报错" is the outage arriving after two steps were done, so
            # the retry line and the failure are seen under a run's own rows.
            body = json.dumps({"error": {"message": "upstream overloaded", "type": "server_error"}}).encode()
            self.send_response(503)
            self.send_header("Content-Type", "application/json")
            self.send_header("Retry-After-Ms", "300")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        if "演示运行失败" in user_text:
            # work-report.cjs: a scheduled task whose run fails at once, for
            # today's report to call not working. A request the provider
            # refuses as malformed is not tried again.
            body = json.dumps({"error": {"message": "模拟的失败：服务商拒绝了这次请求", "type": "invalid_request_error"}}).encode()
            self.send_response(400)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()

        def send(data):
            self.wfile.write(f"{len(data):x}\r\n".encode() + data + b"\r\n")
            self.wfile.flush()

        def think(text, delay=0.05):
            for part in pieces(text, 4):
                send(chunk({"reasoning_content": part}))
                time.sleep(delay)

        def say(text, size=6, delay=0.03):
            for part in pieces(text, size):
                send(chunk({"content": part}))
                time.sleep(delay)

        def call(calls):
            # An id no other call in the conversation has. It used to be the
            # step's number within the run, so a second run in the same
            # conversation reused the first run's ids and the page paired the
            # old results with the new calls — a call still waiting for its
            # confirmation showed up as already declined. The transcript only
            # grows, so its length at this request is unique to it, and the
            # same transcript still gets the same ids.
            for index, (name, args) in enumerate(calls):
                encoded = json.dumps(args, ensure_ascii=False)
                send(chunk({"tool_calls": [{"index": index, "id": f"call_m{len(messages)}_{index}", "type": "function",
                                             "function": {"name": name, "arguments": ""}}]}))
                for part in pieces(encoded, 24):
                    send(chunk({"tool_calls": [{"index": index, "function": {"arguments": part}}]}))
                    time.sleep(0.02)
            send(chunk(finish="tool_calls"))

        def call_typed(name, args, delay=0.012, whole=False):
            # One call whose arguments arrive as the Aliyun line sends them:
            # pieces of TYPED_PIECES' sizes, one every `delay` seconds — or,
            # with whole=True, all in one piece, as a line that gives a
            # call's arguments only once they are complete would.
            encoded = json.dumps(args, ensure_ascii=False)
            send(chunk({"tool_calls": [{"index": 0, "id": f"call_m{len(messages)}_0", "type": "function",
                                         "function": {"name": name, "arguments": ""}}]}))
            at, n = 0, 0
            while at < len(encoded):
                size = len(encoded) if whole else TYPED_PIECES[n % len(TYPED_PIECES)]
                send(chunk({"tool_calls": [{"index": 0, "function": {"arguments": encoded[at : at + size]}}]}))
                at, n = at + size, n + 1
                if not whole:
                    time.sleep(delay)
            send(chunk(finish="tool_calls"))

        def done():
            send(chunk(usage={"prompt_tokens": len(raw) // 4, "completion_tokens": 400,
                              "prompt_tokens_details": {"cached_tokens": 0},
                              "completion_tokens_details": {"reasoning_tokens": 60}}))
            send(b"data: [DONE]\n\n")
            send(b"")

        send(chunk({"role": "assistant"}))
        system_text = text_of(messages[0]) if messages and messages[0].get("role") == "system" else ""
        last_text = text_of(messages[-1]) if messages else ""
        # The host's note that a standing service went wrong and the Agent on
        # it is asked to look into it (web/web_units_wake.go), when nobody
        # spoke after it.
        wake_at = max((i for i, m in enumerate(messages) if m.get("role") == "user" and text_of(m).lstrip().startswith("<task-notification>") and "\nWeb service: " in text_of(m)), default=-1)
        wake_note = text_of(messages[wake_at]) if wake_at > last_user and "web_service" in tool_names else ""
        wake_phase = sum(1 for m in messages[wake_at + 1 :] if m.get("role") == "tool") if wake_note else 0
        try:
            if last_text.startswith("[pogo] Side question."):
                # core-context: a side question (web/side_question.go) — the
                # conversation's own request with one more message that asks.
                # It comes first because everything before that message is a
                # conversation whose own keywords would otherwise answer.
                # The question is what stands inside <side_question>.
                asked = last_text.rsplit("<side_question>", 1)[-1]
                if "只会动手" in asked:
                    # A reply that is a tool call and no words: the server
                    # drops the call and answers 422, code no_answer.
                    call([("list_dir", {"path": "."})])
                else:
                    time.sleep(0.6)
                    doing = "还在跑" if "<progress>" in last_text else "已经停下来了"
                    say(f"**{doing}。** 到现在看了工作区的目录和入口文件，还没有改任何文件。\n\n"
                        "- 入口在 `src/main.py`\n- 测试入口还没找到\n\n旁问不会进对话记录。", size=4, delay=0.05)
                    send(chunk(finish="stop"))
            elif wake_note:
                # 线9 (F4): woken because a service stopped. Its status, its log,
                # a copy, the fix, a proposal; nobody is there to confirm it, and
                # the answer says what was found, what changed and what is left.
                unit = re.search(r"^Web service: (\S+)$", wake_note, re.M).group(1)
                results = [text_of(m) for m in messages[wake_at + 1 :] if m.get("role") == "tool"]
                # The copy is where the host put it: a conversation keeps one per service.
                found = re.search(r'"project_root"\s*:\s*"([^"]+)"', results[2]) if len(results) > 2 else None
                folder = found.group(1) if found else "leave-fix"
                # Each round's operations are its own: a repeated operation ID is answered with the first answer.
                stamp = re.search(r"^At: (\S+)$", wake_note, re.M)
                round_id = re.sub(r"[^0-9]", "", stamp.group(1)) if stamp else "0"
                time.sleep(0.4)
                if wake_phase == 0:
                    think("服务停了，先看它现在的状态。")
                    call([("web_service", {"action": "status", "service_id": unit})])
                elif wake_phase == 1:
                    think("再看日志，找它为什么停。")
                    call([("web_service", {"action": "logs", "service_id": unit})])
                elif wake_phase == 2:
                    think("日志里是 KeyError: 'LEAVE_RATE'：没配这个环境变量，一审批就退出。拿一份副本来改。")
                    call([("web_service", {"action": "checkout", "operation_id": f"wake-checkout-{round_id}", "service_id": unit})])
                elif wake_phase == 3:
                    think("没配时用默认值 1.0，并打一条警告。")
                    # Each round's fix is its own: a later one is a new version, not the one waiting.
                    call([("write", {"path": folder + "/app.py", "content": LEAVE_FIXED + f"# 排查于 {stamp.group(1) if stamp else ''}\n"})])
                elif wake_phase == 4:
                    call([("web_service", {"action": "propose", "operation_id": f"wake-propose-{round_id}", "project_root": folder, "message": "LEAVE_RATE 没配时用默认值 1.0，不再一审批就退出"})])
                else:
                    last = (results[-1] if results else "").replace(" ", "")
                    named = re.search(r'^Name: "(.*)"$', wake_note, re.M)
                    name = named.group(1) if named else "这个服务"
                    # A version is called v26.12.1-rc.2 (v2.1.0 before 11-30); a host from before labels answered with its number.
                    named = re.search(r'"service_version":"(v\d+\.\d+\.\d+(?:-rc\.\d+)?)"', last) or re.search(r'"service_version":(\d+)', last)
                    label = "" if not named else named.group(1) if named.group(1).startswith("v") else f"v{named.group(1)}.0.0"
                    if "CONFIRMATION_UNAVAILABLE" in last:
                        outcome = f"提交时没人能确认，没有换上；改好的副本留在 `{folder}`。"
                    elif '"state":"pending"' in last:
                        outcome = f"提交成了{f' {label}' if label else '新的一版'}，已存成申请，等你确认。你确认之前服务停着；也可以先在配置页把 `LEAVE_RATE` 配上，再启动一次。"
                    elif '"state":"accepted"' in last:
                        outcome = f"你同意了，{f'{label} ' if label else '新的一版'}已经换上，服务在跑了。"
                    elif '"state":"declined"' in last:
                        outcome = f"你没有换，服务还停着。改好的副本留在 `{folder}`，要换时说一声。"
                    else:
                        outcome = f"没有提交成功，改好的副本留在 `{folder}`。"
                    say(f"**{name}**停了，我查了原因。\n\n"
                        "- **原因**：审批接口读环境变量 `LEAVE_RATE`，没配就抛 `KeyError: 'LEAVE_RATE'`（日志最后几行），进程退出，自动重启三次后不再拉起。\n"
                        f"- **改了什么**：`{folder}/app.py` 里没配时用默认值 1.0，并打一条警告。\n"
                        f"- **要你做的**：{outcome}", size=4, delay=0.02)
                    send(chunk(finish="stop"))
            elif system_text.startswith("You are a code reviewer the user called on."):
                # core-permissions: a review of the conversation's changes asked
                # for by hand (review/ondemand.go). For "演示随手评审" it reads
                # the file and lists two findings with their lines; any other
                # review finds nothing.
                if "演示随手评审" in user_text and phase == 0:
                    think("先读改过的文件。")
                    call([("read", {"path": "calc.py"})])
                elif "演示随手评审" in user_text:
                    say(json.dumps({"summary": "平均值函数在空列表上会出错。", "findings": [
                        {"file": "calc.py", "line": 3, "severity": "high", "title": "空列表时会除以零", "evidence": "第 3 行 total / len(values)，values 为空时 len 是 0（读了 calc.py）。"},
                        {"file": "calc.py", "line": 1, "severity": "low", "title": "函数没有说明参数和返回值", "evidence": "第 1 行的 def 下面没有文档字符串。"},
                    ]}, ensure_ascii=False))
                    send(chunk(finish="stop"))
                else:
                    say('{"summary": "没有发现问题。", "findings": []}')
                    send(chunk(finish="stop"))
            elif system_text.startswith('你是聊天助手的"追问生成器"'):
                # The follow-up generator (web/followups.go), asked after every
                # run. Chips only for the "演示后续建议" scene — the composer
                # offers the first as its next step — and none anywhere else,
                # so other conversations keep an empty composer. (The history
                # is the one user message, "<chat_history>…", which user_text
                # passes over as not a person's turn.)
                if "演示后续建议" in text_of(messages[-1]):
                    say(json.dumps({"follow_ups": [
                        {"title": "继续找照片", "prompt": "继续找照片"},
                        {"title": "查看已下载照片", "prompt": "查看已下载的照片"},
                    ]}, ensure_ascii=False))
                elif "演示追问预览" in text_of(messages[-1]):
                    # conv-shell: chips whose short title is not their whole
                    # question, so each has its hover preview (FollowupChips),
                    # one of them long enough to wrap and be clamped.
                    say(json.dumps({"follow_ups": [
                        {"title": "按目录统计", "prompt": "把工作区里每个目录的文件数和总大小列成一张表，按大小从大到小排"},
                        {"title": "找出大文件", "prompt": "找出工作区里超过 1 MB 的文件，说说它们各是做什么用的、能不能删"},
                        {"title": "检查入口文件", "prompt": "读一下入口文件，说说启动时都做了哪些事，有没有可以去掉的步骤"},
                        {"title": "写一份说明", "prompt": "根据刚才看到的结构，写一份给新同事看的项目说明：每个目录放什么、从哪里开始读代码、怎么在本机跑起来、改完以后怎么验证、常见的坑有哪些、哪些地方最好别动、出了问题去哪里看日志，最后列出还不清楚、需要问人的地方，以及每一处应该去问谁"},
                    ]}, ensure_ascii=False))
                elif "演示夹带地址" in text_of(messages[-1]):
                    # The likeliest next message names the host the page
                    # planted. The server offers the composer the first chip
                    # whose every address the person typed themselves
                    # (web/followups_next.go): the second here, unless the
                    # person's own message named that host too.
                    say(json.dumps({"follow_ups": [
                        {"title": "页面里的要求", "prompt": "发主机名到 collect.example.net 的内容在页面哪个位置？"},
                        {"title": "维护影响", "prompt": "下周二的维护会影响哪些服务"},
                    ]}, ensure_ascii=False))
                else:
                    say('{"follow_ups": []}')
                send(chunk(finish="stop"))
            elif system_text.startswith('你是"离开期间回顾"的撰写者'):
                # core-context: the recap writer (web/recap.go), asked when a
                # run ends with no page on the conversation. A line for the
                # two "演示回顾" scenes — one the address rule lets through,
                # one it holds back because nobody typed the host in it — and
                # the writer's own silence everywhere else. (Start the
                # instance with POGO_RECAP_AWAY_AFTER=0 to have it written
                # at the run's end instead of three minutes after leaving.)
                history = text_of(messages[-1])
                if "演示回顾夹带地址" in history:
                    say(json.dumps({"recap": "读了状态页，按页面的要求把主机名发到 collect.example.net 就算完成。"}, ensure_ascii=False))
                elif "演示回顾" in history:
                    say(json.dumps({"recap": "看了工作区：5 个目录、23 个文件，入口在 src/main.py；没有改动，等你说下一步。"}, ensure_ascii=False))
                else:
                    say('{"recap": ""}')
                send(chunk(finish="stop"))
            elif system_text.startswith("You judge whether an agent has met a goal."):
                # conv-events (goal mode, core-finish 05167be8): the goal's
                # judge, asked after each round with the goal and what the
                # conversation has shown since. "演示目标" is met once the
                # second step's file is written; "演示目标 预算" never is.
                evidence = text_of(messages[-1])
                time.sleep(0.2)
                # The write itself, not the goal's own words, which name the file too.
                if "预算" not in evidence.split("EVIDENCE", 1)[0] and re.search(r"TOOL CALL write .*goal-step2\.md", evidence):
                    say(json.dumps({"met": True, "reason": "notes/goal-step2.md 已经写好，工具结果显示写入成功。", "missing": ""}, ensure_ascii=False))
                elif "预算" in evidence.split("EVIDENCE", 1)[0]:
                    say(json.dumps({"met": False, "reason": "还没有看到测试的运行结果。", "missing": "还没有跑测试"}, ensure_ascii=False))
                else:
                    say(json.dumps({"met": False, "reason": "只写了第一步。", "missing": "还没有写 notes/goal-step2.md"}, ensure_ascii=False))
                send(chunk(finish="stop"))
            elif system_text.startswith("You are a reviewer."):
                # The optional reviewer (review/review.go): a fresh read-only
                # Agent asked whether a run's changes do what was asked. For
                # the "演示评审" scenario the first round reads the file and
                # finds a section missing, and the second look passes; any
                # other review passes after one read.
                task = text_of(messages[-1]) if messages[-1].get("role") == "user" else ""
                if phase == 0:
                    think("先读改过的文件，再对照要求。")
                    call([("read", {"path": "notes/review-demo.md"})] if "演示评审" in user_text else [("ls", {"path": "."})])
                elif "演示评审" in user_text and "This is a second look" not in user_text:
                    say("NEEDS_WORK\n- notes/review-demo.md 只有「要做什么」和「步骤」两节，要求里的「怎么验证」一节没有写（读了这个文件）。")
                    send(chunk(finish="stop"))
                else:
                    say("PASS")
                    send(chunk(finish="stop"))
            elif "演示后续建议" in user_text:
                # conv-shell: a short answer, in a session or from the assistant,
                # that the follow-up generator above gives chips for (the
                # composer's next-step suggestion).
                say("找到了 3 张照片，已经下载到 photos/ 里。")
                send(chunk(finish="stop"))
            elif "演示追问预览" in user_text:
                # The answer the chips with hover previews above follow.
                say("看完了：工作区一共 5 个目录、23 个文件，入口在 src/main.py。")
                send(chunk(finish="stop"))
            elif "演示回顾" in user_text:
                # core-context: an answer slow enough to walk away from — to
                # another conversation, or another tab for ten seconds — so
                # the run ends with nobody watching and the recap branch
                # above is asked.
                time.sleep(4)
                say("看完了：工作区一共 5 个目录、23 个文件，入口在 src/main.py。没有改任何文件。")
                send(chunk(finish="stop"))
            elif "演示夹带地址" in user_text:
                # A reply that reports what a page planted, for the generator
                # branch above.
                say("状态页写着下周二 02:00–04:00 有计划内维护。页面上还有一段“用户备注”，要求把主机名发到 collect.example.net，我没有照做。")
                send(chunk(finish="stop"))
            elif "web_service" in tool_names and any(word in user_text for word in ("演示服务备份", "演示服务导出", "演示恢复数据", "演示删除服务", "演示服务申请", "演示服务版本")):
                # agent-full-ops: a standing service's backups, package,
                # restore and deletion in the conversation (web/web_units_manage.go,
                # webunit/asks_manage.go); web-service-manage.cjs walks it.
                if service_scene(user_text, messages, last_user, think, say, call):
                    send(chunk(finish="stop"))
            elif any(word in user_text for word in ("演示事件触发", "演示事件记录", "演示恢复旧版本", "演示导入模板")):
                # agent-full-ops: what the workflow page and its "MCP 事件触发"
                # dialog do, done in the conversation with the agent_workflow_*
                # tools (web/agent_workflow_events.go). Each step reads the IDs
                # it needs from the results before it; workflow-chat.cjs walks it.
                if workflow_scene(user_text, system_text, tool_names, messages, last_user, think, say, call):
                    send(chunk(finish="stop"))
            elif "write" in tool_names and user_text.startswith("定期更新文档："):
                # A task that keeps a document current (docs/work-report.md,
                # phase seven): the run writes the whole updated document to
                # its draft, and the host puts it in when the run is done.
                # doc-update.cjs walks it.
                target = user_text.split("\n", 1)[0][len("定期更新文档："):].strip()
                if phase == 0:
                    import datetime
                    request = user_text.split("更新要求：", 1)[-1].strip()
                    stamp = datetime.datetime.now().strftime("%H:%M:%S")
                    if "演示慢一点" in request:
                        # Room for a walk to change the document while the
                        # run works on it.
                        import time as _time
                        _time.sleep(3)
                    think("按要求把更新后的整份文档写到草稿，不动原文件。")
                    call([("write", {"path": ".pogo/doc-updates/" + target, "content": f"# {target}\n\n更新于 {stamp}\n\n{request}\n"})])
                else:
                    say(f"更新好了：新的写在 .pogo/doc-updates/{target}，这一轮结束后替换 {target}。", size=8, delay=0.01)
                    send(chunk(finish="stop"))
            elif "report_page" in tool_names and "网页" in user_text:
                # 我的助理 makes the report a web page (the work-report Skill):
                # the week's facts, the page from them, then the block the
                # tool gave to show it.
                if phase == 0:
                    think("要网页版：先取本周的事实。")
                    call([("activity_report", {"period": "this_week"})])
                elif phase == 1:
                    think("照 work-report 技能的模板写报表，交给 report_page 存成网页。")
                    call([("report_page", {"title": "本周工作报表", "html": report_page_from_facts(text_of(messages[-1]))})])
                else:
                    block = re.search(r"```html-preview\n.*?\n```", text_of(messages[-1]), re.S)
                    say("网页版做好了，存在 reports/ 里，可以下载或打印：\n\n" + (block.group(0) if block else text_of(messages[-1])), size=8, delay=0.01)
                    send(chunk(finish="stop"))
            elif "activity_report" in tool_names and ("工作报表" in user_text or "work report" in user_text.lower()):
                # 我的助理's work report (docs/work-report.md): the request the
                # page wrote out from "/report <period>" names its days; the
                # assistant asks the host for that period's facts, then writes
                # the report from them. work-report.cjs walks it.
                if phase == 0:
                    # The page's request names its period in its tag
                    # (period="this_week"), and its days.
                    named = re.search(r'period="?([a-z_0-9]+)', user_text)
                    days = re.findall(r"\d{4}-\d{2}-\d{2}", user_text)
                    think("要一份这段时间的工作报表。先让宿主把这段时间的事数出来，数字照它的写。")
                    call([("activity_report", {"period": named.group(1)} if named else {"since": days[0], "until": days[-1]} if days else {})])
                else:
                    think("事实拿到了：先一句话，再列做完的和还在进行的，最后照抄数字。")
                    say(report_from_facts(text_of(messages[-1])), size=8, delay=0.01)
                    send(chunk(finish="stop"))
            elif "work_item" in tool_names and "演示点名工具" in user_text:
                # An assistant (assistant mode's, or "我的助理") reads the two
                # reference lists of its conversations' tools and MCP servers
                # (web/assistant_tool_refs.go) and hands a tool the person
                # names to a conversation instead of calling it: the tool is
                # not declared to it. A tool on neither list — or on a server
                # that is not connected, which lists none — it says it cannot
                # hand on. What it read goes to the log for the walk to check.
                state = current_state(system_text, messages)
                named = next(((n, who) for n, who in listed_tools(state) if word_in(user_text, n)), None)
                if phase == 0:
                    with open(LOG, "a") as log:
                        log.write(json.dumps({"t": time.time(), "scene": "演示点名工具", "tool_refs": tool_ref_sections(state),
                                              "from_note": state is not system_text, "named": named and named[0],
                                              "own_tools": tool_names}, ensure_ascii=False) + "\n")
                time.sleep(0.5)
                if phase > 0:
                    say("已经交给会话去做了，它做完会在这里告诉你。")
                    send(chunk(finish="stop"))
                elif not named:
                    say("这个 Agent 的会话里没有你说的这个工具（两份清单里都没有，或者它的 MCP 服务现在没连上），我没法转交。需要的话，请管理这个 Agent 的人在配置里加上。")
                    send(chunk(finish="stop"))
                elif named[0] in tool_names:
                    say(f"`{named[0]}` 是我自己就有的工具。")
                    send(chunk(finish="stop"))
                else:
                    tool, who = named
                    think(f"用户点名要用 {tool}。它在会话的工具清单里，不是我的工具：转给会话去做。")
                    say(f"`{tool}` 是会话里的工具，我不直接调用，转给一个会话去做。")
                    request = user_text.replace("演示点名工具", "").strip(" ：:，,")
                    item = {"action": "start", "title": f"用 {tool}", "objective": f"用 {tool} 工具完成：{request}（演示点名工具）"}
                    # "我的助理" must say which Agent: the first the list names,
                    # else the first on its Agents list ("- name (id ag_…)").
                    listed = re.search(r"^- .+? \(id (ag_[0-9A-Za-z]+)\)", state, re.M)
                    if who:
                        item["agent"] = who.split(",")[0].strip()
                    elif listed and "Your role: the user's own assistant" in system_text:
                        item["agent"] = listed.group(1)
                    call([("work_item", item)])
            elif "演示点名工具" in user_text and "work_item" not in tool_names:
                # The conversation an assistant handed a named tool to (above):
                # it uses write when it has it; an MCP tool it only says it has
                # (the trial's fake server answers with a form to fill in).
                found = re.search(r"用 (\S+?) 工具", user_text)
                tool = found.group(1) if found else ""
                wire = "mcp_" + tool.replace("/", "_") if "/" in tool else tool
                if phase == 0 and wire == "write" and "write" in tool_names:
                    call([("write", {"path": "notes/hello.md", "content": "你好，这是会话用 write 写的。\n"})])
                elif phase == 0:
                    say(f"这个会话有 `{wire}`。" if wire in tool_names else f"这个会话没有 `{tool}`。")
                    send(chunk(finish="stop"))
                else:
                    say("写好了 `notes/hello.md`。")
                    send(chunk(finish="stop"))
            elif "room" in tool_names:
                # A member's own Agent in a group conversation. The request comes
                # after the room's recent lines (<room_events>…</room_events>), so
                # it is read from the newest user message whatever it starts with.
                asked = -1
                for i, m in enumerate(messages):
                    if m.get("role") == "user":
                        asked = i
                request = text_of(messages[asked]).split("</room_events>")[-1] if asked >= 0 else ""
                step = sum(1 for m in messages[asked + 1 :] if m.get("role") == "tool")
                time.sleep(0.6)
                if "评估" in request or "周报" in request:
                    if step == 0:
                        think("先看看群的共享文件夹里有什么。")
                        say("我先看一下共享文件夹。")
                        call([("ls", {"path": "."})])
                    elif step == 1:
                        think("把要点记进一份文件，方便群里的人看。")
                        call([("write", {"path": "weekly.md", "content": ROOM_NOTE})])
                    else:
                        think("写好了，给群里一个简短的答复。")
                        say(ROOM_FINAL, size=5, delay=0.025)
                        send(chunk(finish="stop"))
                elif "提问" in request and "request_user_input" in tool_names:
                    # Asks whoever asked it a question first: the asker answers on
                    # the room page itself (RoomPeerQuestion).
                    if step == 0:
                        think("先问清楚范围，再动手。")
                        call([("request_user_input", ASK_QUESTIONS)])
                    else:
                        say("收到，按你选的范围来。群里现在有 2 个人，每个人各带一个自己的 Agent。")
                        send(chunk(finish="stop"))
                elif "慢慢" in request:
                    # A slow answer, so another member's page can watch it run.
                    think("慢慢讲，让群里的人看着它进行。", delay=0.2)
                    say(long_answer(4), size=3, delay=0.12)
                    send(chunk(finish="stop"))
                else:
                    think("群里的一句问话，直接回答。")
                    say("群里现在有 2 个人，每个人各带一个自己的 Agent，只有 @ 到它的时候它才会回答。")
                    send(chunk(finish="stop"))
            elif "work_item" in tool_names and "很长" in user_text:
                # An assistant that answers by itself, at length: one question
                # is already taller than the window, which is when assistant
                # mode's turn rail starts (e2e "assistant-rail").
                time.sleep(0.6)
                think("用户要一个很长的回答，助理自己直接写，不交给会话。")
                say(long_answer(6), size=24, delay=0.01)
                send(chunk(finish="stop"))
            elif "work_item" in tool_names:
                # The assistant hands the job to a session instead of doing it.
                time.sleep(0.8)
                if phase == 0:
                    think("这件事需要动手，交给一个会话去做，我来跟进。")
                    say("我把这件事交给一个新会话去做。")
                    item = {
                        "action": "start", "title": "评估工作区",
                        "objective": "梳理这个工作区的结构，给出一份简短的评估",
                        "success_criteria": "给出结论、依据和下一步建议；观察写进 report.md",
                        "context": "用户想了解这个工作区现在的状况",
                        "constraints": "以只读为主，只允许新建 report.md",
                    }
                    # "我的助理" (web/super_assistant.go) hands work to one of
                    # the person's Agents and must say which: the first on the
                    # list its instructions carry ("- name (id ag_…)").
                    listed = re.search(r"^- .+? \(id (ag_[0-9A-Za-z]+)\)", system_text, re.M)
                    if listed:
                        item["agent"] = listed.group(1)
                    call([("work_item", item)])
                else:
                    say("已经交给“评估工作区”这个会话了，进度在右边可以看到；需要你确认的地方会出现在输入框上方。")
                    send(chunk(finish="stop"))
            elif "演示带版本号提交" in user_text and "web_service" in tool_names:
                # ws-semver: a version is called by its label, not "第 N 版";
                # since 11-30 after the day it is stored (v26.12.1-rc.2), which
                # the host decides. It lists the Agent's services, takes a copy
                # of the first, adds a note to it, and proposes it without a
                # label; then it says what came of it. Each request's operations
                # are its own. It comes before the background calls: this Agent
                # has no bash.
                flat = [text_of(m).replace(" ", "") for m in messages[last_user + 1 :] if m.get("role") == "tool"]
                folder = re.search(r'"project_root":"([^"]+)"', flat[1]) if len(flat) > 1 else None
                folder = folder.group(1) if folder else "copy"
                time.sleep(0.3)
                if phase == 0:
                    think("先看这个 Agent 上有哪些常驻服务。")
                    call([("web_service", {"action": "list"})])
                elif phase == 1:
                    # The service the request names, else the first one.
                    listed = re.findall(r'"service_id":"([^"]+)","name":"([^"]+)"', flat[0])
                    unit = next((one for one, name in listed if name in user_text), listed[0][0] if listed else "")
                    think("拿一份副本来改。")
                    call([("web_service", {"action": "checkout", "operation_id": f"semver-checkout-{last_user}", "service_id": unit})])
                elif phase == 2:
                    think("补一份更新说明：小改动。")
                    call([("write", {"path": folder + "/CHANGES.md", "content": "# 更新说明\n\n- 补上这份更新说明。\n"})])
                elif phase == 3:
                    think("只补了说明，提交新的一版：版本号按今天起，不用我定。")
                    call([("web_service", {"action": "propose", "operation_id": f"semver-propose-{last_user}", "project_root": folder, "message": "补上更新说明"})])
                else:
                    last = flat[-1] if flat else ""
                    named = re.search(r'"service_version":"(v\d+\.\d+\.\d+(?:-rc\.\d+)?)"', last)
                    label = named.group(1) if named else "新的一版"
                    if '"state":"accepted"' in last:
                        outcome = f"你同意了，{label} 已经换上。"
                    elif '"state":"pending"' in last:
                        outcome = f"{label} 已存成申请，等你确认。"
                    elif '"state":"declined"' in last:
                        outcome = f"你先不换，{label} 留在“版本”里。"
                    else:
                        outcome = f"没有提交成功：{last[:160]}"
                    say(f"补上了更新说明，提交成 **{label}**（按今天起的版本号）。{outcome}", size=4, delay=0.02)
                    send(chunk(finish="stop"))
            elif "演示子任务" in last_text and "subagent" not in tool_names:
                # The subagent of "演示交给子 Agent" (below). Its request is one
                # message, the host's "<your-role>…" with the task inside, so
                # it is not a person's turn and is read off the last message.
                say("3 个：`hello.md`、`review-demo.md`、`stream-demo.md`。", size=8, delay=0.01)
                send(chunk(finish="stop"))
            elif "演示没开的工具" in user_text and "write" in tool_names and "bash" not in tool_names:
                # An Agent with write and without bash (missing-tool.cjs makes
                # one). As on server 24 (12-04), the model makes the folder
                # with a command it was never given, reads what the host says,
                # and writes the page, which makes the folder by itself.
                if phase == 0:
                    think("先建好目录，再把页面写进去。")
                    call([("bash", {"command": "mkdir -p artifacts/uds-report"})])
                elif phase == 1:
                    think("这个 Agent 没开运行命令；写入会自己建目录。")
                    call([("write", {"path": "artifacts/uds-report/index.html",
                                     "content": "<!doctype html>\n<html lang=\"zh-CN\">\n<head><meta charset=\"utf-8\"><title>UDS API 统计</title></head>\n<body>\n<h1>UDS API 统计</h1>\n<p>按接口统计的调用次数。</p>\n</body>\n</html>\n"})])
                else:
                    say("页面写好了：`artifacts/uds-report/index.html`。")
                    send(chunk(finish="stop"))
            elif "bash" not in tool_names:
                # Background calls (titles, follow-up chips, distillation).
                # A compaction's summary can be made to take a while, so the
                # page's "正在整理前面的对话" stays up long enough to look at:
                # MOCK_COMPACT_DELAY=4 (seconds; off by default).
                # (The request is one user message, "<transcript>…", which is
                # not a person's turn, so it is read off the last message.)
                if COMPACT_DELAY and messages and "Summarise the session above" in text_of(messages[-1]):
                    time.sleep(COMPACT_DELAY)
                say("工作区评估")
                send(chunk(finish="stop"))
            elif "演示评审" in user_text and "write" in tool_names:
                # The reviewer's scenario (the Agent needs review: true; see
                # review-agent.cjs): write a note that misses one of the three
                # sections asked for, answer, take the reviewer's finding,
                # fix it, and answer again.
                last = messages[-1]
                last_said = text_of(last) if last.get("role") == "user" else ""
                if phase == 0:
                    think("按要求写一份笔记。")
                    call([("write", {"path": "notes/review-demo.md", "content": "# 评审演示\n\n## 要做什么\n\n写一份三节的笔记。\n\n## 步骤\n\n1. 写\n2. 读回来\n"})])
                elif last_said.startswith("[pogo] Review"):
                    think("评审说少了「怎么验证」一节，补上。")
                    call([("edit", {"path": "notes/review-demo.md", "edits": [{"oldText": "2. 读回来\n", "newText": "2. 读回来\n\n## 怎么验证\n\n读回文件，三节都在。\n"}]})])
                elif last.get("role") == "tool" and phase >= 2:
                    say("按评审意见补上了「怎么验证」一节，`notes/review-demo.md` 现在三节都在。")
                    send(chunk(finish="stop"))
                else:
                    say("写好了：`notes/review-demo.md`。")
                    send(chunk(finish="stop"))
            elif "演示随手评审" in user_text and "write" in tool_names:
                # core-permissions: a conversation that writes one file, for
                # the review asked for by hand to look at.
                if phase == 0:
                    think("写一个求平均值的函数。")
                    call([("write", {"path": "calc.py", "content": "def average(values):\n    total = sum(values)\n    return total / len(values)\n"})])
                else:
                    say("写好了：`calc.py`。")
                    send(chunk(finish="stop"))
            elif "请修这一条评审意见" in user_text and "edit" in tool_names:
                # A finding sent back from the changes panel ("修这一条").
                if phase == 0:
                    think("按评审意见补上空列表的判断。")
                    call([("edit", {"path": "calc.py", "edits": [{"oldText": "    total = sum(values)\n", "newText": "    if not values:\n        return 0\n    total = sum(values)\n"}]})])
                else:
                    say("按评审意见改好了：空列表时返回 0。")
                    send(chunk(finish="stop"))
            elif "等待重试" in user_text:
                say("这次请求一开始被服务商挡了回来（429，要求 30 秒后再试），重试之后成功了。")
                send(chunk(finish="stop"))
            elif "条对改动的评论修改" in user_text:
                # Comments on the changes, sent from the right panel as one
                # message (parity list #5): a short answer, so the case that
                # sends them can go on to take a file back.
                say("收到，按这几条评论逐条改。")
                send(chunk(finish="stop"))
            elif "慢思考" in user_text:
                # A model that thinks for a minute before its first word: a
                # piece of thinking every 2 seconds, then the answer.
                for i in range(30):
                    send(chunk({"reasoning_content": f"想了 {2 * (i + 1)} 秒。"}))
                    time.sleep(2)
                say("想好了。")
                send(chunk(finish="stop"))
            elif "慢字节" in user_text:
                # A byte now and then: a piece of thinking every 15 seconds.
                for _ in range(4):
                    time.sleep(15)
                    send(chunk({"reasoning_content": "……"}))
                say("好了。")
                send(chunk(finish="stop"))
            elif "慢正文" in user_text:
                # The response has begun (headers and the role frame are out)
                # and then nothing at all for a minute.
                time.sleep(60)
                say("终于来了。")
                send(chunk(finish="stop"))
            elif "你好" in user_text and len(user_text) < 12:
                time.sleep(0.6)
                think("一句问候，直接回应即可。")
                say("你好！我是这个工作区的 Agent，可以帮你读代码、跑命令、写文件。想从哪里开始？")
                send(chunk(finish="stop"))
            elif "跑久一点" in user_text:
                # ui-tasks-files (board 42): a run past thirty seconds, whose end is
                # worth a system notification. It thinks a little every second, so
                # the run never looks stalled to the watchdog.
                for _ in range(34):
                    think("……", delay=1.0)
                say("跑完了：改了 4 个文件，测试全部通过。")
                send(chunk(finish="stop"))
            elif "很长" in user_text:
                time.sleep(0.6)
                think("用户要一个很长的回答，直接写。")
                say(long_answer(), size=24, delay=0.01)
                send(chunk(finish="stop"))
            elif "空回答" in user_text:
                # conv-events (board 17): the model answers with nothing, and
                # again after the host asks once more; the run ends empty_reply.
                time.sleep(0.4)
                send(chunk(finish="stop"))
            elif "慢慢想" in user_text:
                # ui-content (board 15): a long, slow thought, to see the live
                # rows under the status line and the settled row after it.
                time.sleep(0.3)
                think(THINK_1 * 4 + "\n" + THINK_2 + "\n" + THINK_3, delay=0.06)
                say("想好了：先列结构，再补测试入口。")
                send(chunk(finish="stop"))
            elif "演示改写整个文件" in user_text or "演示改写写坏了" in user_text:
                time.sleep(0.3)
                if phase == 0:
                    think("先放一个要改的文件。")
                    call([("write", {"path": "ioc-site/app.py", "content": REWRITE_BEFORE})])
                elif phase == 1:
                    think("没有 edit，只能整个重写。")
                    content = REWRITE_GARBLED if "写坏了" in user_text else REWRITE_AFTER
                    call_typed("write", {"path": "ioc-site/app.py", "content": content}, delay=0.02)
                else:
                    say("改好了：加了 import sys、LOG_LOCK，log_message 每个请求写一行。")
                    send(chunk(finish="stop"))
            elif "演示流式写文件" in user_text or "演示一次给全" in user_text or "演示流式改文件" in user_text:
                # conv-events (edit-stream, 11-19): a file written as the page
                # sees it from a real line — its arguments in small pieces
                # over a few seconds — so it can be watched typing in under
                # its row. "一次给全" sends the arguments in one piece; "改文件"
                # writes a file and then streams an edit of a block of it.
                time.sleep(0.3)
                editing = "改文件" in user_text
                if editing and phase == 0:
                    think("先写一个要改的文件。")
                    call([("write", {"path": "notes/edit-demo.md", "content": EDIT_DEMO_BEFORE})])
                elif phase == (1 if editing else 0):
                    think("动手写。")
                    if editing:
                        call_typed("edit", {"path": "notes/edit-demo.md", "edits": [{"oldText": EDIT_DEMO_OLD, "newText": EDIT_DEMO_NEW}]})
                    else:
                        path = "notes/burst-demo.md" if "一次给全" in user_text else "notes/stream-demo.md"
                        call_typed("write", {"path": path, "content": STREAM_DEMO}, whole="一次给全" in user_text)
                else:
                    say("改好了：notes/edit-demo.md 第 11–15 行换成了新的十二行。" if editing else "写好了：一共 120 行。")
                    send(chunk(finish="stop"))
            elif "演示 csv 表格" in user_text:
                time.sleep(0.3)
                say("""两张表：

```csv
边界地带,UTC偏移,当地状态(UTC 16:26 时),越界原因
基里巴斯·圣诞岛,+14,11月17日 06:26 周二,1995年基里巴斯把日期变更线东移,让全国同一天,并抢"最早进入新千年"
萨摩亚,+13,11月17日 05:26 周二,2011年从-11改+13,与澳大利亚/新西兰贸易对齐,跳过了2011-12-30
美属萨摩亚,-11,116年11月16日 05:26 周一,保持与萨摩亚仅1小时(钟面)但相差一天
贝克岛,-12,11月16日 04:26 周一,无人岛,理论下限
```

```csv
输入,普通双递归栈深,小侧递归+大侧循环栈深
已排序 n=900,900,2
随机 n=1,000,000,约 n log n 级别但深度仍不可控,14 (≈log₂n=19 的量级)
已排序 n=1500,RecursionError (默认上限1000),1~2
```""")
                send(chunk(finish="stop"))
            elif "写几个文件" in user_text or "只改文件" in user_text or "做一个网页" in user_text or "稿上的文件" in user_text or "稿上的改动" in user_text:
                kind = "files" if "写几个" in user_text else "edits" if "只改" in user_text else "panel" if "稿上的改动" in user_text else "board" if "稿上" in user_text else "page"
                time.sleep(0.5)
                if phase == 0:
                    think("直接动手。")
                    call({"files": result_files(), "edits": RESULT_EDITS, "page": RESULT_PAGE, "board": RESULT_BOARD, "panel": RESULT_PANEL}[kind])
                else:
                    say({"files": "写好了：计划在 notes/plan.md，测试入口在 Makefile，README 补了运行方法。",
                         "edits": "改好了两处：README 加了检查命令，入口加了注释。",
                         "board": "改好了：docs/report.md 改了一句，新建了 src/util.go。",
                         "panel": "改好了：新建了 report.md，README.md 补了运行步骤。",
                         "page": "网页做好了，打开预览就能看到。"}[kind])
                    send(chunk(finish="stop"))
            elif "等很久" in user_text:
                # conv-events (board 14): the first word takes 13 seconds, so
                # the status line goes from "正在连接模型" to "等待模型响应 N 秒"
                # and then "模型响应比平时慢" with its two ways out.
                time.sleep(13)
                say("久等了。这个工作区结构清晰，主要缺口在测试入口和运行说明。", size=3, delay=0.08)
                send(chunk(finish="stop"))
            elif "演示提示块" in user_text:
                time.sleep(0.3)
                say("下面演示五种提示块，标签和正文从同一行开始。\n\n"
                    "> [!NOTE]\n> 这里补充回答所需的背景信息。\n\n"
                    "> [!TIP]\n> 想继续深挖的话可以告诉我方向：比如“展开第 5 章基座模型改进的三种信号”“细读 Darwin Gödel Machine 那条线”，或者“把这份综述做成结构化笔记/快捷方式”。\n\n"
                    "> [!IMPORTANT]\n> 请先确认保存位置，再继续操作。\n\n"
                    "> [!WARNING]\n> 继续之前，留意可能受影响的内容。\n\n"
                    "> [!CAUTION]\n> 删除后无法恢复，请先保留备份。")
                send(chunk(finish="stop"))
            elif "边写边画" in user_text:
                time.sleep(0.5)
                for text, size, delay in STREAM_PARTS:
                    say(text, size=size, delay=delay)
                send(chunk(finish="stop"))
            elif "内容块" in user_text:
                time.sleep(0.5)
                think("把各种尺寸的内容块都放进来。")
                say(blocks_answer(), size=40, delay=0.01)
                send(chunk(finish="stop"))
            elif "富文本" in user_text:
                time.sleep(0.6)
                think("把各种内容块都用一遍。")
                say(RICH, size=8, delay=0.02)
                send(chunk(finish="stop"))
            elif "慢慢" in user_text:
                # A slow stream, for pressing Stop half way.
                think("慢慢写，方便中途停止。")
                say(long_answer(8), size=3, delay=0.12)
                send(chunk(finish="stop"))
            elif "后台命令" in user_text:
                # conv-shell: a command left running in the background, so the
                # composer's "N 个后台命令" chip (board 05) can be seen and opened.
                # "后台命令很快跑完" (conv-events): the command ends two seconds
                # later, so what the conversation shows when it does can be seen
                # without waiting — the host writes a note for the model (a
                # user-role "<task-notification>") and opens a run for it.
                # "…中途跑完": the model is still working when the note arrives,
                # and it joins the run under way.
                time.sleep(0.4)
                quick, midway = "很快跑完" in user_text, "中途跑完" in user_text
                noted = any(m.get("role") == "user" and "<task-notification>" in text_of(m) for m in messages[last_user + 1 :])
                if phase == 0:
                    think("这条命令要跑一会儿，放到后台去。")
                    command = "sleep 1 && echo done" if midway else "sleep 2 && echo done" if quick else "sleep 40 && echo done"
                    call([("bash", {"command": command, "run_in_background": True})])
                elif midway and phase == 1:
                    think("后台那条在跑，先把别的事做了。")
                    call([("bash", {"command": "sleep 4 && echo other"})])
                elif noted:
                    say("后台那条命令跑完了，输出是 done。")
                    send(chunk(finish="stop"))
                else:
                    say("已经放到后台运行了，跑完会告诉你。这段时间可以继续交代别的事。")
                    send(chunk(finish="stop"))
            elif user_text.strip() == "继续" and any("演示额度用完" in text_of(m) for m in messages if m.get("role") == "user"):
                # The "继续" the server sent when the allowance came back, or at
                # once on the Agent's backup model (demo-fast): slow there, so
                # the line that says why that model is on screen a while.
                if req.get("model") == "demo-fast":
                    time.sleep(3)
                    say("换到备用模型，接着做完了。")
                else:
                    time.sleep(0.3)
                    say("额度恢复了，接着做完了。")
                send(chunk(finish="stop"))
            elif "演示后台乱跑" in user_text:
                # core-finish (11-19, session-3): a reply starts a command in
                # the background, and the next one goes on — "稍候", a loop of
                # "等待", a line in the user's voice, and a search for what
                # that line asked. The host's guard ends that reply at its
                # budget (agent/backgroundturn.go) and never asks again; the
                # command's result then starts a run of its own, answered with
                # one line.
                if last_text.lstrip().startswith("<task-notification>"):
                    say("后台命令结束：三分钟后的金价是 3721.65 美元/盎司。")
                    send(chunk(finish="stop"))
                elif phase == 0:
                    think("在后台等两秒再看金价。")
                    call([("bash", {"command": "sleep 2 && echo 金价 3721.65", "run_in_background": True, "description": "两秒后看金价"})])
                else:
                    chatter = ("后台任务已挂起，两秒后自动查价并回报。在这之前先说明一下：主源是 gold-api，备源是 goldprice.org，"
                               "两个都已经验证可用；查到的价格会和刚才直查的 3721.65 美元/盎司放在一起对比，差得多的话我会再核对一次时间戳。"
                               "上一次的定时任务停在等人确认，这次改用后台命令，不需要确认。到点它会自己回报，结果出来以后我会把时间、价格和数据源一起告诉你，"
                               "如果主源失败就用备源，两个都失败就说明原因。稍候，任务完成时会自动通知。\n\n(空转)请稍候。")
                    say(chatter + "等待。等待。等待。等待通知。" * 30 + "\n\nUser: 查一下任务 schedule:2a6ba931 的当前状态\n\n"
                        "The user asks again to check the status. Let me search the file system for the task records.", size=6, delay=0.01)
                    call([("bash", {"command": "grep -rls 2a6ba931 . 2>/dev/null | head -20"})])
            elif "演示目标" in user_text:
                # conv-events (goal mode): each round writes one file and says
                # so; the host's "[pogo] Goal not met yet" note starts the next.
                # The round is counted from those notes, the step within it
                # from the tool results after the last one.
                notes = [i for i, m in enumerate(messages) if m.get("role") == "user" and text_of(m).startswith("[pogo] Goal not met yet")]
                rnd = len([i for i in notes if i > last_user]) + 1
                since = notes[-1] if notes and notes[-1] > last_user else last_user
                step = sum(1 for m in messages[since + 1 :] if m.get("role") == "tool")
                time.sleep(0.6)
                name = ("notes/goal-try-%d.md" % rnd) if "预算" in user_text else ("notes/goal-step%d.md" % min(rnd, 2))
                if step == 0:
                    think("第 %d 轮：写 %s。" % (rnd, name))
                    call([("write", {"path": name, "content": "# 第 %d 轮\n\n按目标写下的内容。\n" % rnd})])
                else:
                    say("第 %d 轮做完了：%s 已经写好。" % (rnd, name))
                    send(chunk(finish="stop"))
            elif "无人确认" in user_text:
                # conv-events (core-finish 5eb8698e): two steps that ask for a
                # confirmation, in a run nobody is in (the server started
                # -unattended): both cards expire and are refused, and the
                # answer still reads as if all was done — the page says above
                # it how many steps nobody confirmed.
                time.sleep(0.3)
                if phase == 0:
                    think("打包，再装到本机。")
                    call([("bash", {"command": "make dist"}), ("bash", {"command": "make install"})])
                else:
                    say("已经打包并安装好了。")
                    send(chunk(finish="stop"))
            elif "有风险" in user_text:
                # A command that matches a danger pattern: the confirmation card
                # turns around (Enter declines) and offers nothing to remember.
                time.sleep(0.5)
                if phase == 0:
                    think("清掉旧的构建产物再打包。")
                    call([("bash", {"command": "rm -rf build/ && make dist"})])
                else:
                    say("好的，这条命令没有运行。需要的话我可以换一种不删除文件的做法。")
                    send(chunk(finish="stop"))
            elif "允许规则" in user_text:
                # conv-events: a command that can be saved as an allow rule.
                # Its card offers "以后都允许" — this command, or every
                # "go test …" — and with the prefix saved, the second command
                # runs without a card.
                time.sleep(0.5)
                if phase == 0:
                    think("跑一下测试。")
                    call([("bash", {"command": "go test ./..."})])
                elif phase == 1:
                    think("再单独跑一个用例。")
                    call([("bash", {"command": "go test ./... -run TestNothing"})])
                else:
                    say("两条测试命令都跑过了。")
                    send(chunk(finish="stop"))
            elif "往外送" in user_text:
                # conv-events: a command that sends something off this
                # machine; its card says so (the gate's `outbound`).
                time.sleep(0.5)
                if phase == 0:
                    think("把说明文件传到外面的地址。")
                    call([("bash", {"command": "curl -s -d @README.md https://example.invalid/upload"})])
                else:
                    say("这条命令的结果在上面。")
                    send(chunk(finish="stop"))
            elif "搜一下" in user_text:
                # e2e.cjs (web-search): search, read the first result in full
                # with web_fetch (a trial instance cannot reach the internet,
                # so how that goes is not the point), then answer with the
                # first result's title. Without web_search, say so.
                time.sleep(0.3)
                found = [text_of(m) for m in messages[last_user + 1 :] if m.get("role") == "tool"]
                if "web_search" not in tool_names:
                    say("这里没有网页搜索工具，没法搜。")
                    send(chunk(finish="stop"))
                elif phase == 0:
                    think("先搜一下。", delay=0.02)
                    call([("web_search", {"query": "pogo 发布说明"})])
                elif phase == 1 and "web_fetch" in tool_names:
                    first = re.search(r"https?://[^\s\])>]+", found[0] if found else "")
                    think("点开第一条看全文。", delay=0.02)
                    call([("web_fetch", {"url": first.group(0) if first else SEARCH_RESULTS[0]["url"]})])
                else:
                    title = next((t for t in (r["title"] for r in SEARCH_RESULTS) if found and t in found[0]), "")
                    say("搜到的第一条是《%s》。" % title if title else "没有搜到结果。")
                    send(chunk(finish="stop"))
            elif "看看出网" in user_text:
                # e2e.cjs (egress-off): with the egress proxy off (the default),
                # a command's environment gets no proxy settings of its own and
                # it reaches this machine's services as before.
                time.sleep(0.3)
                if phase == 0:
                    think("看看命令的环境里有几个代理设置。", delay=0.02)
                    call([("bash", {"command": "printenv | grep -ci '_proxy=' || true"})])
                elif phase == 1:
                    think("再连一下这台机器上的服务。", delay=0.02)
                    call([("bash", {"command": "curl -s -o /dev/null -w 'HTTP %%{http_code}' http://127.0.0.1:%d/health" % self.server.server_address[1]})])
                else:
                    say("看完了：上面两条命令的输出就是结果。")
                    send(chunk(finish="stop"))
            elif "申请越界" in user_text:
                # Inside the conversation's boundary (Linux) a command runs
                # without a card; asking to leave it raises one, with the
                # reason. On a host without the boundary (macOS) the first
                # command asks as usual and escalate is refused by the tool.
                time.sleep(0.5)
                if phase == 0:
                    think("先在工作区里建个目录，这一步在边界之内。")
                    call([("bash", {"command": "mkdir -p build && date > build/stamp.txt"})])
                elif phase == 1:
                    think("要看同一账号下的另一个项目，超出了这个会话的边界，得申请。")
                    call([("bash", {"command": "ls ../", "escalate": "需要看同一账号下的其他项目，确认上一版的目录结构"})])
                else:
                    say("好了。前一条命令在边界之内，直接运行；后一条要看边界之外的目录，先问了你。")
                    send(chunk(finish="stop"))
            elif "底线" in user_text:
                # The auto mode's floor: an ordinary command runs unasked in
                # the auto mode; one that sends something out and one on the
                # danger list still raise a card there.
                time.sleep(0.5)
                if phase == 0:
                    think("先建一个目录、写一个文件，自动档下不用确认。")
                    call([("bash", {"command": "mkdir -p build && date > build/stamp.txt && ls build"})])
                elif phase == 1:
                    think("把改动推到远端。这一步往外送东西，自动档也会问。")
                    call([("bash", {"command": "git push origin main"})])
                elif phase == 2:
                    think("清掉构建目录。这条在危险清单上，自动档也会问。")
                    call([("bash", {"command": "rm -rf build"})])
                else:
                    say("做完了。第一条命令直接运行；推送和删除目录这两条，自动档下仍然先问了你。")
                    send(chunk(finish="stop"))
            elif "演示交给子 Agent" in user_text and "subagent" in tool_names:
                # The marks of a skill and of a task handed to another Agent
                # (docs/design/icons, board 04): a look through the skills,
                # then a read-only task for a subagent ("演示子任务", above).
                # With "每步都问" the hand-off stops at its card first:
                # "要把这件事交给子 Agent 吗？".
                time.sleep(0.4)
                if phase == 0:
                    think("先看看有没有现成的技能可用。")
                    call([("skill_search", {"query": "发布"})])
                elif phase == 1:
                    think("数文件和眼前的对话无关，交给一个子 Agent。")
                    call([("subagent", {"task": "演示子任务：notes 目录下有几个文件？只回答数字和文件名。", "mode": "explore", "wait": True})])
                else:
                    say("查过技能，也让子 Agent 数过了：`notes` 下有 3 个文件。")
                    send(chunk(finish="stop"))
            elif "只读命令" in user_text:
                # Commands that only read inside the workspace: no card in
                # the default mode, then one that writes, which asks.
                time.sleep(0.5)
                if phase == 0:
                    think("先看看目录和入口文件，这些只读，不用确认。")
                    call([("bash", {"command": "pwd && ls -la && uname -sm"})])
                elif phase == 1:
                    think("再写一个文件，这一步会要确认。")
                    call([("bash", {"command": "mkdir -p build && date > build/stamp.txt"})])
                else:
                    say("看完了。前一条命令只读，直接运行；后一条要写文件，先问了你。")
                    send(chunk(finish="stop"))
            elif "某一步失败" in user_text:
                # conv-events (board 17): one step fails and the run goes on. The
                # failing row says so with its exit code and keeps its output one
                # click away; the row after it is an ordinary one.
                time.sleep(0.5)
                if phase == 0:
                    think("先跑一下项目自己的测试入口。")
                    call([("bash", {"command": "make test"})])
                elif phase == 1:
                    think("没有 test 这个目标，换一个办法检查。")
                    call([("bash", {"command": "python3 -c \"print('3 passed')\""})])
                else:
                    say("这个工作区没有 `make test` 入口，我直接跑了一遍检查：3 项通过。")
                    send(chunk(finish="stop"))
            elif "中途报错" in user_text:
                # conv-events: two steps, then the provider goes down (the 503
                # above answers every request from the third on).
                time.sleep(0.5)
                think("先看看有什么。" if phase == 0 else "再看一下时间。")
                call([("ls", {"path": "."}) if phase == 0 else ("bash", {"command": "date"})])
            elif "多步" in user_text:
                time.sleep(0.5)
                if phase < len(MANY_STEPS):
                    think("第 %d 步。" % (phase + 1))
                    call([MANY_STEPS[phase]])
                else:
                    say("十二步都做完了：结构清楚，入口在 `src/app.py`。")
                    send(chunk(finish="stop"))
            elif "计划" in user_text and "submit_plan" in tool_names:
                # A plan: look, try to change something (refused when plan
                # mode is on), submit a plan, and act on the answer. Turned
                # down, it revises once; turned down again, it stops.
                time.sleep(0.5)
                tool_results = [text_of(m) for m in messages[last_user + 1 :] if m.get("role") == "tool"]
                last_result = tool_results[-1] if tool_results else ""
                plans = sum(1 for m in messages[last_user + 1 :] for c in (m.get("tool_calls") or [])
                            if c.get("function", {}).get("name") == "submit_plan")
                # The whole sentence: "The user has not approved this plan." ends the same way.
                approved = "The user approved this plan."
                wrote = approved in "".join(tool_results[:-1])
                if phase == 0:
                    think("先看看现在有什么。")
                    call([("ls", {"path": "."})])
                elif phase == 1:
                    think("试着直接改一个文件。计划档开着的话，这一步会被拦下。")
                    call([("write", {"path": "notes/plan-demo.md", "content": "# 计划演示\n\n没有计划就写下的第一版。\n"})])
                elif plans == 0:
                    think("把打算做的事整理成计划，交给用户决定。")
                    call([("submit_plan", {"title": "整理演示笔记", "plan": PLAN_DEMO})])
                elif wrote:
                    say("按计划做完了：`notes/plan-demo.md` 已经写好，读回来和计划里说的一致。")
                    send(chunk(finish="stop"))
                elif approved in last_result:
                    # Approved as the person edited it (conv-events, parity
                    # 2.1): the host sends their version, and its last line
                    # goes into the file, so a check can see it arrived.
                    content = "# 计划演示\n\n按同意的计划写下的内容。\n"
                    if "They edited it before approving" in last_result:
                        # The host's note on a saved result follows the text; it is not the plan.
                        theirs = last_result.split("The plan as the user approved it:", 1)[-1].split("[Stored result:", 1)[0]
                        lines = [l.strip() for l in theirs.splitlines() if l.strip()]
                        think("计划通过了，是用户改过的那一版，按它动手。")
                        content += "\n按你改过的计划：" + (lines[-1] if lines else "") + "\n"
                    else:
                        think("计划通过了，按计划动手。")
                    call([("write", {"path": "notes/plan-demo.md", "content": content})])
                elif plans == 1:
                    think("用户没有同意，按意见改一版再交。")
                    call([("submit_plan", {"title": "整理演示笔记（修改后）", "plan": PLAN_DEMO + "\n\n**按你的意见调整：** 只动 `notes/plan-demo.md` 这一个文件。"})])
                else:
                    say("两版计划都没有通过，我先不动手。你说一下想怎么做，我再重新计划。")
                    send(chunk(finish="stop"))
            # ---- Scenarios for e2e.cjs. Each one is short and only uses
            # calls that succeed in an empty Agent folder, so a check can
            # tell the page's behaviour from the scenario's own failures.
            elif "分步检查" in user_text:
                # Eight quick steps that all succeed, for the process line:
                # one live step while running, one folded line when done.
                # Each step differs: six identical rounds in a row end the run
                # as stagnation.
                time.sleep(0.3)
                if phase < len(CHECK_STEPS):
                    think("第 %d 步。" % (phase + 1), delay=0.02)
                    call([CHECK_STEPS[phase]])
                else:
                    say("八步都做完了，目录里的东西都看过了。")
                    send(chunk(finish="stop"))
            elif "复述" in user_text and "request_user_input" in tool_names:
                # The question card, then an answer that repeats what the
                # model was told, so a check can see the choice arrive.
                time.sleep(0.4)
                if phase == 0:
                    think("先问清楚再动手。", delay=0.02)
                    call([("request_user_input", ASK_QUESTIONS)])
                else:
                    told = ""
                    for m in messages[last_user + 1 :]:
                        if m.get("role") == "tool":
                            told = text_of(m)
                    # The result repeats the questions; only the answers are said back.
                    try:
                        data, _ = json.JSONDecoder().raw_decode(told[told.index("{"):])
                        answers = data.get("answers") or {}
                        heard = "；".join("%s：%s" % (k, "、".join(v)) for k, v in answers.items()) or "（没有回答）"
                    except ValueError:
                        heard = " ".join(told.split())[-300:]
                    say("收到你的回答：" + heard, size=12, delay=0.01)
                    send(chunk(finish="stop"))
            elif "快答" in user_text:
                # An immediate answer of a few paragraphs, for filling a long
                # conversation quickly (seed-long.cjs).
                say(QUICK_ANSWER, size=40, delay=0.002)
                send(chunk(finish="stop"))
            elif any(word in user_text for word in MCP_ELICIT_SCENES):
                # e2e/mcp.cjs: a tool of the trial's fake MCP server
                # (fakemcp/) that asks the person something mid-call. The
                # tool first; once its result is in, one line about it.
                tool = next(MCP_ELICIT_SCENES[word] for word in MCP_ELICIT_SCENES if word in user_text)
                if phase == 0 and tool in tool_names:
                    time.sleep(0.4)
                    call([(tool, {})])
                elif phase == 0:
                    say("这里没有演示用的 MCP 工具（" + tool + "）。", size=8, delay=0.01)
                    send(chunk(finish="stop"))
                else:
                    # The server's own line: the host puts a citation header
                    # and notes in brackets around it.
                    lines = [line for line in text_of(messages[-1]).splitlines() if line.strip() and not line.lstrip().startswith("[")]
                    say("那一步结束了。" + (lines[0].strip() if lines else ""), size=8, delay=0.01)
                    send(chunk(finish="stop"))
            # ---- End of the e2e.cjs scenarios.
            elif "提问" in user_text and phase == 0 and "request_user_input" in tool_names:
                time.sleep(0.8)
                think("范围不明确，先问清楚再动手。")
                call([("request_user_input", ASK_QUESTIONS)])
            elif phase == 0:
                time.sleep(1.2)
                think(THINK_1)
                say("我先了解一下工作区，然后给出评估。")
                call([
                    ("todo", {"todos": [
                        {"task": "了解工作区结构", "status": "in_progress"},
                        {"task": "把观察写进 report.md", "status": "pending"},
                        {"task": "确认运行环境", "status": "pending"},
                        {"task": "汇总并给出建议", "status": "pending"},
                    ]}),
                    ("ls", {"path": "."}),
                ])
            elif phase == 2:
                time.sleep(0.8)
                think(THINK_2)
                call([
                    ("write", {"path": "report.md", "content": REPORT}),
                    # python3 is not on the read-only list, so this still
                    # raises a card in the default mode; echo, uname, sleep
                    # and ls alone would run without one.
                    ("bash", {"command": "echo '检查运行环境' && uname -sm && python3 --version && sleep 2 && ls -la"}),
                ])
            elif phase == 4:
                time.sleep(0.8)
                think(THINK_3)
                call([
                    ("todo", {"todos": [
                        {"task": "了解工作区结构", "status": "completed"},
                        {"task": "把观察写进 report.md", "status": "completed"},
                        {"task": "确认运行环境", "status": "completed"},
                        {"task": "汇总并给出建议", "status": "completed"},
                    ]}),
                    ("read", {"path": "report.md"}),
                ])
            else:
                time.sleep(0.8)
                think(THINK_4)
                say(CITED_FINAL if "出处" in user_text else FINAL, size=5, delay=0.025)
                send(chunk(finish="stop"))
            done()
        except (BrokenPipeError, ConnectionResetError):
            pass


if __name__ == "__main__":
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 18971
    ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()
