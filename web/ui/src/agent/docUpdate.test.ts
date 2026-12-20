import { describe, expect, it } from "vitest";
import { DOC_UPDATE_MARKER, defaultDocUpdate, docUpdateBody, docUpdatePath, docUpdatePrompt } from "./docUpdate";

const t = (key: string, values?: Record<string, unknown>) => `${key}${values ? " " + JSON.stringify(values) : ""}`;
const now = new Date(2026, 11, 3, 10, 30);

describe("a document kept current", () => {
  it("is a text document inside the Agent's workspace", () => {
    expect(docUpdatePath(" notes/weekly.md ")).toBe("notes/weekly.md");
    expect(docUpdatePath("./周报.MD")).toBe("周报.MD");
    expect(docUpdatePath("site/index.html")).toBe("site/index.html");
    for (const bad of ["", "/etc/hosts.txt", "../x.md", "notes/../x.md", "notes//x.md", ".pogo/memory/MEMORY.md", "notes\\x.md", "report.docx", "notes/", "noext", "a/.md"]) {
      expect(docUpdatePath(bad), bad).toBeNull();
    }
  });

  it("has a prompt that opens with the line the server reads back", () => {
    const prompt = docUpdatePrompt("notes/weekly.md", "  补上这周的进展 ");
    const lines = prompt.split("\n");
    expect(lines[0]).toBe(`${DOC_UPDATE_MARKER}notes/weekly.md`);
    expect(lines[1]).toContain("写到 .pogo/doc-updates/notes/weekly.md；不要改 notes/weekly.md 本身");
    expect(lines.slice(2)).toEqual(["更新要求：", "补上这周的进展"]);
  });

  it("makes a task that opens a new conversation every Monday at nine", () => {
    const choice = { ...defaultDocUpdate("Asia/Shanghai"), path: "notes/weekly.md", request: "补上进展" };
    const body = docUpdateBody(choice, { agentId: "ag_w", sessionId: "s1" }, t, now);
    expect(body).toMatchObject({ agent_id: "ag_w", source_session_id: "s1", continue_session: false, kind: "cron", cron: "0 9 * * 1", timezone: "Asia/Shanghai" });
    expect(body.title).toContain('tasks.docUpdateTaskTitle {"name":"weekly.md"');
    expect(body.prompt.startsWith(`${DOC_UPDATE_MARKER}notes/weekly.md\n`)).toBe(true);
    expect(body.expires_at).toBe(new Date(now.getTime() + 90 * 86_400_000).toISOString());
    expect(docUpdateBody({ ...choice, frequency: "daily", time: "18:00", expiry: "never" }, { agentId: "ag_w", sessionId: "s1" }, t, now)).toMatchObject({ cron: "0 18 * * *", expires_at: "" });
  });

  it("refuses a path that is not one, and a task with nothing to do", () => {
    const choice = { ...defaultDocUpdate("UTC"), path: "../x.md", request: "补上进展" };
    expect(() => docUpdateBody(choice, { agentId: "ag_w", sessionId: "s1" }, t, now)).toThrow("tasks.docUpdatePathInvalid");
    expect(() => docUpdateBody({ ...choice, path: "notes/x.md", request: "  " }, { agentId: "ag_w", sessionId: "s1" }, t, now)).toThrow("tasks.docUpdateRequestMissing");
  });
});
