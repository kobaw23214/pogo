import { describe, expect, it } from "vitest";
import type { FileEntry } from "@/api/types";
import type { TimelineItem } from "./timeline";
import { displayPath, dropFolder, fileMarks, folderMarked, formatSize, isInternalName, listedEntries, normalPath, treePath, workspaceRelative, workspaceRootName, bigFolderCount, PAGE } from "./fileRows";

const entry = (name: string, dir = false): FileEntry => ({ name, dir, size: 1, mtime_ms: 1 });

describe("what a folder lists", () => {
  it("keeps names with a leading dot back, and counts them", () => {
    const { shown, hidden, hiddenFolders } = listedEntries([entry(".pogo", true), entry(".env"), entry("docs", true), entry("README.md")], false);
    expect(shown.map((e) => e.name)).toEqual(["docs", "README.md"]);
    expect(hidden).toBe(2);
    expect(hiddenFolders).toBe(1);
  });

  it("lists everything once asked to", () => {
    expect(listedEntries([entry(".pogo", true), entry("a")], true)).toMatchObject({ hidden: 0, hiddenFolders: 0 });
    expect(listedEntries([entry(".pogo", true), entry("a")], true).shown).toHaveLength(2);
  });

  it("hides verified legacy workflow storage and keeps ordinary folders of the same name visible", () => {
    const ordinary = entry("workflow-runs", true);
    const managed = { ...ordinary, hidden: true };
    expect(listedEntries([ordinary], false).shown).toEqual([ordinary]);
    expect(listedEntries([managed], false)).toEqual({ shown: [], hidden: 1, hiddenFolders: 1 });
    expect(listedEntries([managed], true).shown).toEqual([managed]);
  });
});

const turn = (calls: unknown[], incoming: unknown[] = []) => ({ kind: "turn", id: "t", index: 1, thinking: "", text: "", streaming: false, calls, incoming }) as unknown as TimelineItem;
const write = (path: string, created: boolean, running = false) => ({ callId: path, name: "write", args: { path }, running, orphaned: false, result: running ? undefined : { call_id: path, text: "", details: { path, created, added: 1, removed: 0, bytes: 1 } } });
const edit = (path: string) => ({ callId: `e-${path}`, name: "edit", args: { path }, running: false, orphaned: false, result: { call_id: path, text: "", details: { path, edits: 1, added: 1, removed: 1, diff: "" } } });

describe("the marks of this conversation's files", () => {
  it("tells a new file from a changed one, and keeps a file new after it is edited", () => {
    const marks = fileMarks([turn([write("src/util.go", true), edit("docs/report.md")]), turn([edit("src/util.go")])]);
    expect(marks.get("src/util.go")).toBe("new");
    expect(marks.get("docs/report.md")).toBe("changed");
  });

  it("marks a file being written right now, from the call and from its streaming arguments", () => {
    const marks = fileMarks([turn([write("a.md", false, true)], [{ call_id: "x", name: "write", head: '{"path":"./b.md","content":"…', tail: "", bytes: 30, lines: 1 }])]);
    expect(marks.get("a.md")).toBe("writing");
  });

  it("places the tools' paths, which start at the conversation's folder, in the tree", () => {
    const marks = fileMarks([turn([write("report.md", true), edit("./docs/a.md"), edit("/etc/hosts")])], "agents/ag_1");
    expect(marks.get("agents/ag_1/report.md")).toBe("new");
    expect(marks.get("agents/ag_1/docs/a.md")).toBe("changed");
    expect([...marks.keys()].some((key) => key.includes("hosts"))).toBe(false);
    expect(treePath("agents/ag_1/x.md", "agents/ag_1")).toBe("agents/ag_1/x.md");
    expect(treePath("x.md", "")).toBe("x.md");
  });

  it("lets a collapsed folder say something inside it changed", () => {
    const marks = fileMarks([turn([edit("docs/deep/report.md")])]);
    expect(folderMarked("docs", marks)).toBe(true);
    expect(folderMarked("doc", marks)).toBe(false);
    expect(folderMarked("src", marks)).toBe(false);
  });
});

describe("sizes", () => {
  it("are short, with one decimal only below ten", () => {
    expect(formatSize(150, "en")).toBe("150 B");
    expect(formatSize(2048, "en")).toBe("2 KB");
    expect(formatSize(1536, "en")).toBe("1.5 KB");
    expect(formatSize(4.2 * 1024 * 1024, "en")).toBe("4.2 MB");
    expect(formatSize(57 * 1024 * 1024, "en")).toBe("57 MB");
    expect(formatSize(1536, "de")).toBe("1,5 KB");
    expect(formatSize(-1)).toBe("");
  });
});

describe("paths", () => {
  it("land a drop in the folder, or in a file's folder", () => {
    expect(dropFolder({ path: "docs", dir: true })).toBe("docs");
    expect(dropFolder({ path: "docs/a.md", dir: false })).toBe("docs");
    expect(dropFolder({ path: "a.md", dir: false })).toBe("");
  });

  it("are shown from the workspace's name, never the server's root", () => {
    expect(displayPath("agents/ag_21922/report.md", "agents/ag_21922")).toBe("ag_21922/report.md");
    // A folder named by an internal id is called by the name handed in, as the top bar does.
    expect(displayPath("agents/ag_21922ca39220bf13/docs/report.md", "agents/ag_21922ca39220bf13", "工作区")).toBe("工作区/docs/report.md");
    expect(displayPath("users/d8be83240529275f/report.md", "users/d8be83240529275f", "工作区")).toBe("工作区/report.md");
    expect(displayPath("proj/src/a.go", "proj", "工作区")).toBe("proj/src/a.go");
    expect(isInternalName("ag_21922ca3")).toBe(true);
    expect(isInternalName("deadbeef")).toBe(false);
    expect(isInternalName("docs")).toBe(false);
    expect(workspaceRelative("agents/ag_1/docs/report.md", "agents/ag_1")).toBe("docs/report.md");
    expect(workspaceRelative("README.md", "")).toBe("README.md");
    expect(displayPath("proj/src/a.go", "proj")).toBe("proj/src/a.go");
    expect(displayPath("README.md", "")).toBe("README.md");
    expect(normalPath("./docs/")).toBe("docs");
  });

  it("call an Agent's own folder by the Agent's name on its page (first-use list #20)", () => {
    const ws = "agents/ag_18a5faaa36bbb168e81c5c0f0022839a", id = "ag_18a5faaa36bbb168e81c5c0f0022839a";
    expect(workspaceRootName(ws, id, "研究助手")).toBe("研究助手");
    expect(displayPath(`${ws}/report.md`, ws, workspaceRootName(ws, id, " 研究助手 ", "工作区"))).toBe("研究助手/report.md");
    // Not this Agent's folder, or no name to give it: the fallback.
    expect(workspaceRootName(ws, "ag_other", "研究助手", "工作区")).toBe("工作区");
    expect(workspaceRootName(`${ws}/proj`, id, "研究助手")).toBe("");
    expect(workspaceRootName(ws, id, "  ", "工作区")).toBe("工作区");
    expect(workspaceRootName(ws, "", "研究助手")).toBe("");
    expect(workspaceRootName("users/d8be83240529275f", "", "", "工作区")).toBe("工作区");
  });
});

// Board 41: a folder of 314 says "314 项" on its row once it is open, where
// its time would be; a folder that fits in one listing keeps its time.
describe("how many a folder's row says it holds", () => {
  it("only an open folder that holds more than a page lists", () => {
    expect(bigFolderCount(true, 314)).toBe(314);
    expect(bigFolderCount(true, PAGE + 1)).toBe(PAGE + 1);
    expect(bigFolderCount(true, PAGE)).toBe(0);
    expect(bigFolderCount(true, 3)).toBe(0);
    expect(bigFolderCount(false, 314)).toBe(0);
  });
  it("nothing until the folder has been listed", () => {
    expect(bigFolderCount(true, undefined)).toBe(0);
  });
});
