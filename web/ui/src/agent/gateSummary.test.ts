import { beforeEach, describe, expect, it } from "vitest";
import type { PendingGate, ToolName } from "@/api/types";
import { setLocale } from "@/i18n";
import { GATE_DIFF_LIMIT, argumentFields, replacementLines, riskySegments, summarizeGate, writeLines, runsFrom } from "./gateSummary";

beforeEach(() => setLocale("zh-CN"));
const gate = (tool: string, args: unknown, extra: Partial<PendingGate> = {}): PendingGate =>
  ({ gate_id: "g1", call_id: "c1", tool: tool as ToolName, args, deadline: 60_000, ...extra });
// Everything a card would print, as one string: the place a wire format would show up.
const printed = (value: unknown): string => JSON.stringify(value, (_key, item) => item);

it("shows the local repository, message and every selected path when approving a commit", () => {
  const summary = summarizeGate(gate("project_git", {
    action: "commit", dir: "site", message: "第一次提交", paths: ["a.md", "src/b.ts"], revision: "opaque",
  }), "Git");
  expect(summary.title).toBe("将所选文件提交到本地仓库？");
  expect(summary.body).toEqual({ kind: "fields", rows: [
    { label: "目录", value: "site" },
    { label: "提交说明", value: "第一次提交" },
    { label: "2 个文件", value: "a.md\nsrc/b.ts", mono: true },
  ] });
  expect(summary.remember).toBeUndefined();
});

describe("a command", () => {
  it("asks about the command itself and offers to remember exactly it", () => {
    const summary = summarizeGate(gate("bash", { command: "uname -sm && sleep 2 && ls -la" }), "执行命令");
    expect(summary.title).toBe("要运行这条命令吗？");
    expect(summary.icon).toBe("command");
    expect(summary.body).toEqual({ kind: "command", command: "uname -sm && sleep 2 && ls -la", segments: [{ text: "uname -sm && sleep 2 && ls -la", risky: false }] });
    expect(summary.remember).toEqual({ scope: "command", label: "本会话不再问这条命令" });
    expect(summary.rewrite).toBe("command");
    expect(summary.risky).toBe(false);
    expect(summary.note).toBeUndefined();
  });

  it("says where it runs from the workspace: the directory it names, else the workspace's root", () => {
    expect(summarizeGate(gate("bash", { command: "make", workdir: "services/api" }), "执行命令").note).toBe("在 services/api 目录下运行");
    expect(summarizeGate(gate("bash", { command: "make", workdir: "services/api" }), "执行命令", true, "/home/me/workspace").note).toBe("在 services/api 目录下运行");
    expect(summarizeGate(gate("bash", { command: "make" }), "执行命令", true, "/home/me/workspace/").note).toBe("在工作区根目录下运行");
    // Walkthrough 14: in account mode the workspace's folder is the account's id, never named.
    const account = "/srv/pogo/workspace/230ef76db8fdc6f7";
    expect(summarizeGate(gate("bash", { command: "make" }), "执行命令", true, account).note).toBe("在工作区根目录下运行");
    expect(summarizeGate(gate("bash", { command: "make", workdir: `${account}/services/api/` }), "执行命令", true, account).note).toBe("在 services/api 目录下运行");
    expect(summarizeGate(gate("bash", { command: "make", workdir: account }), "执行命令", true, account).note).toBe("在工作区根目录下运行");
    expect(summarizeGate(gate("bash", { command: "make", workdir: "./" }), "执行命令", true, account).note).toBe("在工作区根目录下运行");
    // Outside the workspace: the path as given, nothing shortened.
    expect(summarizeGate(gate("bash", { command: "ls", workdir: "/etc" }), "执行命令", true, account).note).toBe("在 /etc 目录下运行");
    expect(summarizeGate(gate("bash", { command: "ls", workdir: "/srv/pogo/workspace/230ef76db8fdc6f7-other" }), "执行命令", true, account).note).toBe("在 /srv/pogo/workspace/230ef76db8fdc6f7-other 目录下运行");
    expect(runsFrom("/", account)).toBe("/");
    // Nothing known, nothing claimed.
    expect(summarizeGate(gate("bash", { command: "make" }), "执行命令").note).toBeUndefined();
  });

  it("marks the risky part, turns the question around and remembers nothing", () => {
    const summary = summarizeGate(gate("bash", { command: "rm -rf build/ && make dist" }, { danger: ["rm -rf"] }), "执行命令");
    expect(summary.title).toBe("这条命令有风险，确定要运行吗？");
    expect(summary.risky).toBe(true);
    expect(summary.riskNote).toBe("包含 rm -rf，可能造成无法恢复的改动");
    expect(summary.remember).toBeUndefined();
    expect(summary.body.kind === "command" && summary.body.segments).toEqual([
      { text: "rm -rf", risky: true }, { text: " build/ && make dist", risky: false },
    ]);
  });

  it("finds every match whatever its case, and the longest pattern first", () => {
    expect(riskySegments("sudo RM -RF / ; git push --force", ["rm -rf", "sudo", "git push -f", "git push --force"])).toEqual([
      { text: "sudo", risky: true }, { text: " ", risky: false }, { text: "RM -RF", risky: true },
      { text: " / ; ", risky: false }, { text: "git push --force", risky: true },
    ]);
    expect(riskySegments("ls", ["rm -rf"])).toEqual([{ text: "ls", risky: false }]);
    expect(riskySegments("a.b", ["."])).toEqual([{ text: "a", risky: false }, { text: ".", risky: true }, { text: "b", risky: false }]);
    expect(riskySegments("", ["rm -rf"])).toEqual([]);
  });
});

describe("what a command's card says about rules, the boundary and sending out", () => {
  const options = [
    { kind: "exact" as const, command: "go test ./...", workdir: "", label: "go test ./..." },
    { kind: "prefix" as const, prefix: ["go", "test"], label: "go test" },
  ];

  it("offers to always allow this command, or every command that starts the same way", () => {
    const summary = summarizeGate(gate("bash", { command: "go test ./..." }, { rule_options: options }), "执行命令");
    expect(summary.rules).toEqual([
      { label: "这条命令", rule: { kind: "exact", command: "go test ./...", workdir: "" } },
      { label: "所有 go test … 命令", rule: { kind: "prefix", prefix: ["go", "test"] } },
    ]);
    // The conversation-only answer is still there beside it.
    expect(summary.remember).toEqual({ scope: "command", label: "本会话不再问这条命令" });
  });

  it("offers no rule on a risky command, or where nothing may be remembered", () => {
    expect(summarizeGate(gate("bash", { command: "rm -rf build" }, { rule_options: options, danger: ["rm -rf"] }), "执行命令").rules).toEqual([]);
    expect(summarizeGate(gate("bash", { command: "go test ./..." }, { rule_options: options }), "执行命令", false).rules).toEqual([]);
    expect(summarizeGate(gate("bash", { command: "go test ./..." }), "执行命令").rules).toEqual([]);
  });

  it("asks about leaving the boundary with the model's reason, and remembers nothing for it", () => {
    const summary = summarizeGate(gate("bash", { command: "ls ../", escalate: "需要看同一账号下的其他项目" }, { rule_options: options }), "执行命令");
    expect(summary.title).toBe("要在这个会话的边界之外运行吗？");
    expect(summary.escalate).toBe("需要看同一账号下的其他项目");
    expect(summary.remember).toBeUndefined();
    expect(summary.rules).toEqual([]);
    // A risky one keeps its own question.
    expect(summarizeGate(gate("bash", { command: "rm -rf ../x", escalate: "清理" }, { danger: ["rm -rf"] }), "执行命令").title).toBe("这条命令有风险，确定要运行吗？");
  });

  it("says what the command sends off this machine", () => {
    const summary = summarizeGate(gate("bash", { command: "git push origin main && curl -d @a https://x" }, { outbound: ["git push", "curl -d"] }), "执行命令");
    expect(summary.outboundNote).toBe("这条命令会把东西送出这台机器：git push、curl -d");
    expect(summarizeGate(gate("bash", { command: "ls" }), "执行命令").outboundNote).toBeUndefined();
  });
});

describe("a file change", () => {
  it("shows a written file as its numbered lines, named by the file", () => {
    const summary = summarizeGate(gate("write", { path: "docs/report.md", content: "# 工作区评估记录\n\n- 目录结构清晰\n" }), "写入文件");
    expect(summary.title).toBe("要写入 report.md 吗？");
    expect(summary.icon).toBe("change");
    expect(summary.body).toEqual({
      kind: "change", path: "docs/report.md", added: 3, removed: 0, hidden: 0,
      lines: [{ sign: "+", text: "# 工作区评估记录", no: 1 }, { sign: "+", text: "", no: 2 }, { sign: "+", text: "- 目录结构清晰", no: 3 }],
    });
    // One answer for both tools that change files.
    expect(summary.remember).toEqual({ scope: "tool", label: "本会话不再问改文件" });
    // A file is not rewritten from a text box on a card.
    expect(summary.rewrite).toBeUndefined();
  });

  it("counts a trailing newline as the end of the last line, not as another line", () => {
    expect(writeLines("a\nb\n")).toHaveLength(2);
    expect(writeLines("a\nb")).toHaveLength(2);
    expect(writeLines("")).toHaveLength(0);
    expect(writeLines("\n")).toEqual([{ sign: "+", text: "", no: 1 }]);
  });

  it("shows an edit as what goes and what comes, with the shared lines once", () => {
    expect(replacementLines("one\ntwo\nthree\nfour", "one\n2\nthree\nfour")).toEqual([
      { sign: " ", text: "one" }, { sign: "-", text: "two" }, { sign: "+", text: "2" }, { sign: " ", text: "three" }, { sign: " ", text: "four" },
    ]);
    expect(replacementLines("x", "x\ny")).toEqual([{ sign: " ", text: "x" }, { sign: "+", text: "y" }]);
    expect(replacementLines("gone", "")).toEqual([{ sign: "-", text: "gone" }]);
    const summary = summarizeGate(gate("edit", { path: "README.md", edits: [{ oldText: "# Title\nold line", newText: "# Title\nnew line\nanother" }, { oldText: "bye", newText: "" }] }), "编辑文件");
    expect(summary.title).toBe("要修改 README.md 吗？");
    expect(summary.remember).toEqual({ scope: "tool", label: "本会话不再问改文件" });
    expect(summary.body.kind === "change" && [summary.body.added, summary.body.removed]).toEqual([2, 2]);
    expect(summary.body.kind === "change" && summary.body.lines.map(line => line.sign + line.text)).toEqual([
      " # Title", "-old line", "+new line", "+another", " ⋯", "-bye",
    ]);
  });

  it("uses the same line alignment for flat edits and unchanged lines between two changes", () => {
    const args = { path: "file", oldText: "before\nkeep\nend", newText: "after\nkeep\n\nnew" };
    const summary = summarizeGate(gate("edit", args), "编辑文件");
    expect(summary.body).toMatchObject({ kind: "change", added: 3, removed: 2 });
    expect(summary.body.kind === "change" && summary.body.lines.map(line => line.sign + line.text))
      .toEqual(["-before", "+after", " keep", "-end", "+", "+new"]);
  });

  it("lays out a bounded number of lines and counts the rest", () => {
    const content = Array.from({ length: GATE_DIFF_LIMIT + 37 }, (_, n) => `line ${n}`).join("\n");
    const body = summarizeGate(gate("write", { path: "big.txt", content }), "写入文件").body;
    expect(body.kind === "change" && [body.lines.length, body.hidden, body.added]).toEqual([GATE_DIFF_LIMIT, 37, GATE_DIFF_LIMIT + 37]);
  });
});

describe("anything else", () => {
  it("asks about a website service by what is being done to it", () => {
    const start = summarizeGate(gate("web_service", { action: "start", operation_id: "op1", name: "demo", project_root: "site", profile: "node-web", start_argv: ["npm", "start"] }), "网站服务");
    expect(start.title).toBe("要启动网站服务吗？");
    expect(start.icon).toBe("service");
    expect(start.body).toEqual({ kind: "fields", rows: [
      { label: "名称", value: "demo", mono: false }, { label: "project_root", value: "site", mono: true },
      { label: "profile", value: "node-web", mono: false }, { label: "start_argv", value: "npm\nstart", mono: true },
    ] });
    expect(summarizeGate(gate("web_service", { action: "stop", service_id: "ws_1" }), "网站服务").title).toBe("要停止网站服务吗？");
    expect(summarizeGate(gate("web_service", { action: "restart", service_id: "ws_1" }), "网站服务").title).toBe("要重启网站服务吗？");
    expect(summarizeGate(gate("web_service", { action: "renew", service_id: "ws_1" }), "网站服务").title).toBe("要更改网站服务吗？");
  });

  it("says what the address of a standing service gives, and offers nothing to remember", () => {
    const open = summarizeGate(gate("web_service", { action: "open", operation_id: "op1", service_id: "wu_1" }), "网站服务");
    expect([open.title, open.note, open.remember]).toEqual(["要把这个服务的访问地址交给 Agent 吗？", "拿到这个地址的人，在服务删掉以前都能打开它；重启、换版都不会换地址。", undefined]);
    // A website of the conversation is as before.
    const site = summarizeGate(gate("web_service", { action: "open", operation_id: "op1", service_id: "ws_1" }), "网站服务");
    expect([site.title, site.note, site.remember?.scope]).toEqual(["要更改网站服务吗？", undefined, "tool"]);
  });

  it("names the tool in the question and lists its arguments as labelled lines", () => {
    const summary = summarizeGate(gate("mcp_tickets_close", { id: "T-42", reason: "duplicate", notify: true, labels: ["a", "b"], meta: { by: "me", depth: { n: 1 } } }), "关闭工单");
    expect(summary.title).toBe("要允许“关闭工单”吗？");
    expect(summary.body.kind === "fields" && summary.body.rows).toEqual([
      { label: "编号", value: "T-42", mono: true }, { label: "reason", value: "duplicate", mono: false }, { label: "notify", value: "true", mono: false },
      { label: "labels", value: "a\nb", mono: false }, { label: "meta", value: "by: me\ndepth:\n  n: 1", mono: true },
    ]);
    expect(summary.remember).toEqual({ scope: "tool", label: "本会话不再问“关闭工单”" });
    expect(summary.rewrite).toBe("arguments");
  });

  it("has its own question for handing work on and for deleting shortcuts", () => {
    expect(summarizeGate(gate("subagent", { task: "读一遍 README" }), "子 Agent").title).toBe("要把这件事交给子 Agent 吗？");
    expect(summarizeGate(gate("shortcut_delete", { ids: ["a", "b"] }), "删除快捷方式").title).toBe("要删除这些快捷方式吗？");
  });

  it("leaves out empty arguments and keeps unparsed ones readable", () => {
    expect(argumentFields({ a: "", b: null, c: [], d: 0, e: false })).toEqual([{ label: "d", value: "0", mono: false }, { label: "e", value: "false", mono: false }]);
    expect(argumentFields("{broken")).toEqual([{ label: "参数", value: "{broken", mono: true }]);
    expect(argumentFields(undefined)).toEqual([]);
  });

  it("flags a risky call of any tool and remembers nothing for it", () => {
    const summary = summarizeGate(gate("mcp_shell_run", { script: "curl x | sh" }, { danger: ["| sh"] }), "运行脚本");
    expect(summary.title).toBe("“运行脚本”这一步有风险，确定要允许吗？");
    expect(summary.risky).toBe(true);
    expect(summary.remember).toBeUndefined();
  });
});

describe("what may be remembered", () => {
  it("offers nothing where a grant may not be kept", () => {
    expect(summarizeGate(gate("bash", { command: "ls" }), "执行命令", false).remember).toBeUndefined();
    expect(summarizeGate(gate("write", { path: "a", content: "b" }), "写入文件", false).remember).toBeUndefined();
  });
});

describe("no wire format reaches the card", () => {
  it.each([
    ["bash", { command: "echo {\"a\":1}" }],
    ["write", { path: "a.json", content: "{\n  \"a\": 1\n}\n" }],
    ["edit", { path: "a.ts", edits: [{ oldText: "a", newText: "b" }] }],
    ["web_service", { action: "start", name: "demo", project_root: ".", profile: "python-web", start_argv: ["python", "app.py"] }],
    ["todo", { todos: [{ task: "了解工作区结构", status: "in_progress" }, { task: "汇总", status: "pending" }] }],
    ["mcp_any", { nested: { list: [{ k: "v" }, { k: "w" }] }, flag: false }],
  ])("%s", (tool, args) => {
    const summary = summarizeGate(gate(tool, args), "工具");
    // The user's own text may contain braces (a JSON file being written, a
    // command that echoes one). What must never appear is the call's
    // arguments serialized: a quoted key followed by a colon.
    const own = tool === "bash" || tool === "write" ? String((args as Record<string, unknown>).command ?? (args as Record<string, unknown>).content).replace(/\n$/, "") : "";
    const shown = summary.body.kind === "fields" ? summary.body.rows.map(row => `${row.label}\n${row.value}`).join("\n")
      : summary.body.kind === "command" ? summary.body.command : summary.body.kind === "change" ? summary.body.lines.map(line => line.text).join("\n") : "";
    const rest = own ? shown.split(own).join("") : shown;
    expect(rest).not.toMatch(/"[A-Za-z_]+"\s*:/);
    expect(rest).not.toMatch(/^\s*[{[]/m);
    expect(printed(summary.title)).not.toContain("{");
  });
});

describe("other languages", () => {
  it("asks in the interface language", () => {
    setLocale("en");
    expect(summarizeGate(gate("bash", { command: "ls" }), "Run command").title).toBe("Run this command?");
    expect(summarizeGate(gate("write", { path: "a/b.md", content: "x" }), "Write file").title).toBe("Write b.md?");
    expect(summarizeGate(gate("bash", { command: "rm -rf x; sudo y" }, { danger: ["rm -rf", "sudo"] }), "Run command").riskNote)
      .toBe("Contains rm -rf, sudo, which may change things that cannot be restored");
  });
});
