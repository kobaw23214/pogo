import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { describe, expect, it } from "vitest";
import { i18n, setLocale } from "@/i18n";
import type { RoomLogEntry } from "@/api/types";
import RoomLogLine from "./RoomLogLine.vue";
import RoomUnreadBadge from "./RoomUnreadBadge.vue";
import RoomNewDivider from "./RoomNewDivider.vue";

setLocale("zh-CN");

const render = (entry: RoomLogEntry, me = "alice", canRecall = false, fileUrl?: (path: string) => string) =>
  renderToString(createSSRApp({ render: () => h(RoomLogLine, { entry, me, canRecall, fileUrl }) }).use(i18n));

const base: RoomLogEntry = { seq: 4, id: "r4", ts: Date.UTC(2026, 10, 10, 8, 30), kind: "chat", author: { id: "u_b", name: "bob" }, text: "@alice 看下 @carol 的表", mentions: ["alice", "carol"] };

describe("room log lines", () => {
  it("draws another member's line on the left with their name and the mentions marked", async () => {
    const html = await render(base);
    expect(html).toContain('data-testid="room-chat-line"');
    expect(html).not.toMatch(/class="[^"]*\bmine\b[^"]*" data-testid="room-chat-line"/);
    expect(html).toContain("mentions-me");
    expect(html).toMatch(/<time class="message-sent-time"[^>]*datetime="2026-11-10T08:30:00\.000Z"[^>]*>[^<]+<\/time><div class="[^"]*\broom-line\b/);
    expect(html).toMatch(/<span class="face" aria-hidden="true"[^>]*>(<!--[^>]*-->)*B(<!--[^>]*-->)*<\/span><div class="body"[^>]*><div class="meta"[^>]*><span class="name"[^>]*>bob<\/span>/);
    expect(html.match(/<time\b/g)).toHaveLength(1);
    expect(html).toMatch(/<span class="(me mention|mention me)"[^>]*>@alice<\/span>/);
    expect(html).toMatch(/<span class="mention"[^>]*>@carol<\/span>/);
    expect(html).toContain("@了你");
    expect(html).not.toContain("room-recall");
  });

  it("draws the viewer's own line on the right, taken back from the line itself while it may be", async () => {
    const own = { ...base, author: { id: "u_a", name: "alice" }, text: "我来", mentions: [] };
    const html = await render(own, "alice", true);
    expect(html).toMatch(/class="[^"]*\bmine\b[^"]*" data-testid="room-chat-line"/);
    // The sender's own bubble keeps the centered time and skips the face and name line.
    expect(html).not.toContain('class="face"');
    expect(html).not.toContain('class="meta"');
    expect(html).toMatch(/<time class="message-sent-time"[^>]*>[^<]+<\/time><div class="[^"]*\broom-line\b/);
    expect(html).toMatch(/<div class="bubble"[^>]*>(<!--[^>]*-->)*我来(<!--[^>]*-->)*<\/div>/);
    expect(html).not.toMatch(/<div class="bubble"[^>]*data-pg-tip=/);
    expect(html).toContain('data-testid="room-recall"');
    expect(await render(own, "alice", false)).not.toContain('data-testid="room-recall"');
  });

  it("draws nothing for the answer mark of a request taken back", async () => {
    const gone = { ...base, kind: "answer" as const, agent: { id: "ag_b", name: "bob的Agent" }, text: "", mentions: [], recalled: true };
    const html = await render(gone);
    expect(html).not.toContain("room-agent-answer");
    expect(html).not.toContain("room-recalled-line");
  });

  it("shows a member's face in place of the name of their own Agent", async () => {
    const answer = { ...base, kind: "answer" as const, author: { id: "u_a", name: "alice" }, agent: { id: "ag_b", name: "bob的Agent" }, text: "你好", mentions: [] };
    const html = await renderToString(createSSRApp({ render: () => h(RoomLogLine, { entry: answer, me: "alice", owners: { ag_b: "bob" } }) }).use(i18n));
    expect(html).toContain('data-testid="member-agent-label"');
    expect(html).toContain("的Agent");
  });

  it("draws an Agent's answer without a bubble, under a line saying whose Agent answered whom", async () => {
    const answer = { ...base, kind: "answer" as const, author: { id: "u_c", name: "carol" }, agent: { id: "ag_b", name: "bob的Agent" },
      text: "## 汇总\n\n要点记在 **weekly.md** 里。", mentions: [] };
    const html = await renderToString(createSSRApp({ render: () => h(RoomLogLine, { entry: answer, me: "alice", owners: { ag_b: "bob" } }) }).use(i18n));
    expect(html).toContain('data-testid="room-agent-byline"');
    expect(html).toMatch(/class="rb-rest"[^>]*>回答 carol</);
    expect(html).toMatch(/<time class="rb-rest"[^>]*>· \d\d:\d\d<\/time>/);
    // The answer as its Markdown says, not its marks; and no bubble or box.
    expect(html).toContain("<strong>weekly.md</strong>");
    expect(html).not.toContain("**");
    expect(html).not.toContain('class="bubble"');
    expect(html).not.toContain("room-brought");
    expect(html).toContain('data-testid="room-agent-answer-open"');
    // Answering the viewer: "you".
    const mine = await renderToString(createSSRApp({ render: () => h(RoomLogLine, { entry: { ...answer, author: { id: "u_a", name: "alice" } }, me: "alice", owners: { ag_b: "bob" } }) }).use(i18n));
    expect(mine).toMatch(/class="rb-rest"[^>]*>回答你</);
  });

  it("draws a line an Agent said on its own like an answer, marked as unasked", async () => {
    const auto = { ...base, kind: "auto" as const, author: { id: "ag_b", name: "bob的Agent" }, agent: { id: "ag_b", name: "bob的Agent" }, text: "我注意到周报还缺一项。", mentions: [] };
    const html = await renderToString(createSSRApp({ render: () => h(RoomLogLine, { entry: auto, me: "alice", owners: { ag_b: "bob" } }) }).use(i18n));
    expect(html).toContain('data-testid="room-auto-line"');
    expect(html).toMatch(/class="rb-rest"[^>]*>主动发言</);
    expect(html).toContain('data-testid="member-agent-label"');
    expect(html).toMatch(/class="auto-text"[^>]*>(<!--[^>]*-->)*我注意到周报还缺一项。/);
    expect(html).not.toContain('class="bubble"');
  });

  it("shows recorded generation speed on Agent answers and unprompted lines", async () => {
    const sample = { ...base, model_output: { output_tokens: 80, generation_ms: 2000 } };
    for (const kind of ["answer", "auto"] as const) {
      expect(await render({ ...sample, kind })).toContain("40 token/s");
    }
    expect(await render(sample)).not.toContain("token/s");
    expect(await render({ ...base, kind: "answer" })).not.toContain("token/s");
  });

  it("leaves only a placeholder for a recalled line", async () => {
    const gone = { ...base, text: "", mentions: [], recalled: true };
    const html = await render(gone);
    expect(html).toContain("bob 撤回了一条消息");
    expect(html).not.toContain('class="message-sent-time"');
    expect(await render({ ...gone, author: { id: "u_a", name: "alice" } })).toContain("你撤回了一条消息");
  });

  it("shows what a room was started with, from whose private conversation", async () => {
    const html = await render({
      seq: 1, id: "r1", ts: 1, kind: "context", author: { id: "u_a", name: "alice" },
      imported: [{ role: "user", text: "先列一个提纲" }, { role: "assistant", text: "提纲：背景、数据、结论" }],
      files: [{ path: "uploads/notes.csv", name: "notes.csv", kind: "text", size: 40 }],
    }, "bob");
    expect(html).toContain('data-testid="room-context-line"');
    expect(html).toContain("alice 从自己的会话带来了 2 条消息");
    expect(html).toMatch(/brought-who[^>]*>alice<\/span>[\s\S]*先列一个提纲/);
    expect(html).toMatch(/brought-who[^>]*>Agent<\/span>[\s\S]*提纲：背景、数据、结论/);
    expect(html).toContain("notes.csv");
    // Not something to take back.
    expect(html).not.toContain("room-recall");
  });

  it("writes system lines as a sentence", async () => {
    const html = await render({ seq: 5, id: "r5", ts: 1, kind: "system", event: "participation", subject: "mention", author: { id: "u_a", name: "alice" } });
    expect(html).toContain('data-testid="room-system-line"');
    expect(html).toContain("alice 改为：只有 @Agent 的消息交给 Agent");
  });

  it("shows shared images as thumbnails and files as cards", async () => {
    const shared: RoomLogEntry = {
      ...base, text: "", mentions: [],
      files: [{ path: "uploads/shot.png", name: "shot.png", kind: "image", size: 2048 }, { path: "uploads/w45.csv", name: "w45.csv", kind: "text", size: 512 }],
    };
    const html = await render(shared, "alice", false, (path) => `/files/${path}`);
    // The thumbnail loads its bytes once mounted; on the server it is the
    // image component's placeholder, one per image.
    expect(html).toContain('data-testid="room-line-images"');
    expect(html).toContain('class="message-sent-time"');
    expect(html.match(/class="el-image shared-image"/g)).toHaveLength(1);
    expect(html).toMatch(/<button[^>]*class="shared-file"[^>]*data-pg-tip="打开 w45\.csv"/);
    expect(html).toContain("512 B");
    // The image is not also listed as a file, and a line of files alone has
    // no empty text bubble.
    expect(html).not.toMatch(/shared-file-name[^>]*>shot\.png/);
    expect(html).not.toContain('class="bubble"');

    // Without a way to load bytes the image is listed like any other file.
    const plain = await render(shared);
    expect(plain).not.toContain('data-testid="room-line-images"');
    expect(plain).toMatch(/shared-file-name[^>]*>shot\.png/);
  });

  it("marks where the unseen lines begin, in the room's small print", async () => {
    const html = await renderToString(createSSRApp({ render: () => h(RoomNewDivider) }).use(i18n));
    expect(html).toMatch(/role="separator" aria-label="以下是新消息"/);
    expect(html).toContain(">以下是新消息<");
  });

  it("counts unread lines and marks a mention", async () => {
    const html = await renderToString(createSSRApp({ render: () => h(RoomUnreadBadge, { unread: 120, mentioned: true }) }).use(i18n));
    expect(html).toContain("99+");
    expect(html).toContain("room-unread at");
    expect(html).toContain("120 条未读 · 有人@了你");
  });
});
