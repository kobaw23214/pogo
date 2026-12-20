import { describe, expect, it } from "vitest";
import type { Block } from "@/api/types";
import { delegatedMessage, delegatedMessageCached, delegatedView, handoffNotes } from "./assistantDelegated";

// The texts below are what web/assistant.go writes (workBriefFor,
// workFollowupText), now and in P1.1.
const brief = [
  "重启天坛网站",
  "",
  "（助理转来的任务 w3：用户在助理那里交代了这件事，请在这个会话里完成。做完后用一两句话说明结果和相关文件路径；受阻时说明卡在哪里；需要用户决定时，在回答最后单独一行写「需要你决定：」和问题。助理会读到你的回答并转告用户。）",
  "",
  "## 目标",
  "重启网站容器，确认首页能打开",
  "",
  "## 完成标准",
  "首页返回 200",
  "",
  "## 约束",
  "只动 tiantan 相关的容器",
].join("\n");

describe("messages the assistant delivers into a session", () => {
  it("are recognized by their inbox id only", () => {
    expect(delegatedMessage(undefined, brief)).toBeNull();
    expect(delegatedMessage("user-1", brief)).toBeNull();
    expect(delegatedMessage("brief-x1", brief)).toBeNull();
    expect(delegatedMessage("work-w3-r1", brief)).toBeNull();
  });

  it("show a brief as its task and sections, without the note to the model", () => {
    const m = delegatedMessage("brief-w3", brief)!;
    expect(m.kind).toBe("brief");
    expect(m.workId).toBe("w3");
    expect(m.title).toBe("重启天坛网站");
    expect(m.sections.map(s => [s.key, s.body])).toEqual([
      ["objective", "重启网站容器，确认首页能打开"],
      ["criteria", "首页返回 200"],
      ["constraints", "只动 tiantan 相关的容器"],
    ]);
    expect(JSON.stringify(m)).not.toContain("助理转来的任务");
    expect(m.body).toBe("");
  });

  it("read the P1.1 brief too", () => {
    const old = "# 工作项 w2：写周报\n\n这是协调助手交给你的一项工作。你负责把它做完；你不直接和用户对话，协调助手会转告结果。\n\n## 目标\n写本周周报\n\n## 交付方式\n完成后调用 work_report";
    const m = delegatedMessage("brief-w2", old)!;
    expect(m.title).toBe("写周报");
    expect(m.sections).toEqual([
      { key: "objective", heading: "目标", body: "写本周周报" },
      { key: null, heading: "交付方式", body: "完成后调用 work_report" },
    ]);
  });

  it("show a follow-up's kind and message, without the reminder to the model", () => {
    const changed = delegatedMessage("followup-w3-2", "【助理转来的追问：修改已有要求】首页改成春季配图\n\n这改变了任务要求。先核对已经产出的文件和中间结果，让它们符合新的要求，再继续；做完后用一两句话说明结果。")!;
    expect(changed).toMatchObject({ kind: "followup", workId: "w3", followup: "revision", body: "首页改成春季配图" });
    expect(delegatedMessage("followup-w3-3", "【助理转来的提问】现在进展到哪了？")).toMatchObject({ followup: "question", body: "现在进展到哪了？" });
    expect(delegatedMessage("followup-w1-1", "【协调助手转来的追问：补充要求】顺便压缩图片\n\n这改变了任务要求。先核对你已经产出的文件和中间结果，再继续；完成后重新调用 work_report。")).toMatchObject({ followup: "addition", body: "顺便压缩图片" });
    expect(delegatedMessage("followup-w1-2", "随便说点什么")).toMatchObject({ followup: null, body: "随便说点什么" });
  });

  it("are parsed once per message", () => {
    const first = delegatedMessageCached("brief-w3", brief);
    expect(delegatedMessageCached("brief-w3", brief)).toBe(first);
    expect(delegatedMessageCached(undefined, brief)).toBeNull();
  });
});

describe("references that came with a hand-off", () => {
  const element = '<page-element source="site" url="https://site/">\nobservation_ref: p7\nelement: button "导出"\n</page-element>';
  const withRefs = `${brief}\n\n（用户还附了技能「no-such-skill」，这个会话用不了，没有带过来。）\n\n（下面是用户随这件事附上的引用，原样转给你。）\n`;
  const blocks: Block[] = [
    { type: "text", text: withRefs },
    { type: "text", text: "[资料：写作要求]\n三段式", input_shortcut: { id: "writing-guide", title: "写作要求", text: "三段式", block_count: 1 } },
    { type: "text", text: "三段式：背景、做法、结果" },
    { type: "text", text: element, input_element: true },
  ];

  it("keep the brief clean and say what could not come", () => {
    const notes = handoffNotes(withRefs);
    expect(notes.text).toBe(brief);
    expect(notes.notes).toEqual(["用户还附了技能「no-such-skill」，这个会话用不了，没有带过来。"]);
    expect(handoffNotes(brief)).toEqual({ text: brief, notes: [] });
  });

  it("split into the brief, the references and the notes", () => {
    const view = delegatedView({ inboxId: "brief-w3", text: blocks.map(b => b.type === "text" ? b.text : "").join(""), orderedContent: blocks })!;
    expect(view.message.title).toBe("重启天坛网站");
    expect(view.message.sections.map(s => s.key)).toEqual(["objective", "criteria", "constraints"]);
    expect(view.message.sections[2].body).toBe("只动 tiantan 相关的容器"); // nothing of the notes in the last section
    expect(view.references).toEqual(blocks.slice(1));
    expect(view.notes).toHaveLength(1);
    expect(delegatedView({ inboxId: "brief-w3", text: brief })).toMatchObject({ references: [], notes: [] });
    expect(delegatedView({ text: brief, orderedContent: blocks })).toBeNull();
  });
});
