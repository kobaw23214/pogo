import { describe, expect, it } from "vitest";
import type { Exchange } from "./exchanges";
import type { TimelineCall } from "./timeline";
import { fileKindLabel, legacyChangeLines, resultLayout, turnResultFiles } from "./turnResults";

const write = (path: string, created: boolean, added: number, extra: Partial<TimelineCall> = {}): TimelineCall => ({
  callId: `w-${path}-${added}`, name: "write", args: { path, content: "x" }, running: false,
  result: { call_id: "w", text: "ok", details: { path: `/work/${path}`, bytes: 10, created, added, removed: 0 } }, ...extra,
} as TimelineCall);
const edit = (path: string, added: number, removed: number): TimelineCall => ({
  callId: `e-${path}`, name: "edit", args: { path, oldText: "a", newText: "b" }, running: false,
  result: { call_id: "e", text: "ok", details: { path: `/work/${path}`, edits: 1, diff: "", patch: "", added, removed } },
} as TimelineCall);
const exchange = (...calls: TimelineCall[]): Exchange => ({
  id: "u1", turns: [{ kind: "turn", id: "m1", index: 1, thinking: "", text: "", streaming: false, calls }],
  notices: [], finished: true, stats: { calls: calls.length, failed: 0, files: 0, tools: {} },
} as unknown as Exchange);

describe("what a turn left in the workspace", () => {
  it("lists new and changed files with what the tools recorded", () => {
    const files = turnResultFiles(exchange(write("report.md", true, 5), edit("README.md", 14, 2)));
    expect(files).toEqual([
      { path: "report.md", name: "report.md", status: "added", added: 5, removed: 0, statsKnown: true, page: false },
      { path: "README.md", name: "README.md", status: "modified", added: 14, removed: 2, statsKnown: true, page: false },
    ]);
  });

  it("merges every change to one file, new if any write created it", () => {
    const files = turnResultFiles(exchange(write("notes/plan.md", true, 5), edit("notes/plan.md", 2, 1)));
    expect(files).toEqual([{ path: "notes/plan.md", name: "plan.md", status: "added", added: 7, removed: 1, statsKnown: true, page: false }]);
  });

  it("keeps one-sided numstats and does not turn a missing receipt count into zero", () => {
    const path = "report.md";
    const savedWrite = (stats: Record<string, unknown>) => write(path, false, 0, {
      result: { call_id: "w", text: "ok", details: { path, bytes: 40, created: false, too_big: true, ...stats } },
    });
    const removedOnly = turnResultFiles(exchange(savedWrite({ removed: 8 })));
    expect(removedOnly).toMatchObject([{ added: 0, removed: 8, statsKnown: true }]);
    const incomplete = turnResultFiles(exchange(savedWrite({ added: 7 }), savedWrite({})));
    expect(incomplete).toMatchObject([{ path, statsKnown: false }]);
  });

  it("recovers line counts from complete new-file text in older receipts", () => {
    const path = "notes.txt";
    const text = "一\n二\n";
    const oldWrite = (bytes: number, content: string) => write(path, true, 0, {
      args: { path, content }, result: { call_id: "w", text: "ok", details: { path, bytes, created: true } },
    });
    expect(turnResultFiles(exchange(oldWrite(8, text)))[0]).toMatchObject({ added: 2, removed: 0, statsKnown: true });
    expect(turnResultFiles(exchange(oldWrite(800, text)))[0]?.statsKnown).toBe(false);
    expect(turnResultFiles(exchange(oldWrite(0, "")))[0]).toMatchObject({ added: 0, removed: 0, statsKnown: true });
  });

  it("opens all recorded steps merged under the first spelling of a path", () => {
    const first = write("./notes.md", true, 1);
    const next = edit("notes.md", 1, 1);
    Object.assign(next.result!.details!, { patch: "@@ -1 +1 @@\n-x\n+y\n" });
    const ex = exchange(first, next);
    expect(turnResultFiles(ex)).toMatchObject([{ path: "./notes.md", added: 2, removed: 1, statsKnown: true }]);
    expect(legacyChangeLines(ex, "./notes.md")).toHaveLength(2);
  });

  it("leaves out calls that failed, are still running, or are not writes", () => {
    const failed = write("a.md", true, 3, { result: { call_id: "w", text: "denied", is_error: true } } as Partial<TimelineCall>);
    const running = write("b.md", true, 3, { running: true });
    const read = { callId: "r", name: "read", args: { path: "c.md" }, running: false, result: { call_id: "r", text: "x" } } as TimelineCall;
    expect(turnResultFiles(exchange(failed, running, read))).toEqual([]);
  });

  it("leaves out a file written again with what it already said", () => {
    // The tool leaves zero counts and an empty diff out of the record.
    const same = { ...write("report.md", false, 0), result: { call_id: "w", text: "ok", details: { path: "/work/report.md", bytes: 3, created: false } } } as TimelineCall;
    expect(turnResultFiles(exchange(same))).toEqual([]);
    expect(turnResultFiles(exchange(edit("a.md", 0, 0)))).toEqual([]);
    // A change the tool recorded only as a diff still counts.
    const diffOnly = { ...write("old.md", false, 0), result: { call_id: "w", text: "ok", details: { path: "/work/old.md", bytes: 3, created: false, diff: "-a\n+b" } } } as TimelineCall;
    expect(turnResultFiles(exchange(diffOnly)).map(file => file.name)).toEqual(["old.md"]);
  });

  it("leaves out a file whose record is a patch with nothing in it: the same text written over itself", () => {
    // What the server keeps for a rewrite that changed nothing: no counts, and a patch that is only its two header lines.
    const same = write("Makefile", false, 0);
    (same.result!.details as unknown as Record<string, unknown>).patch = "--- a/Makefile\n+++ b/Makefile\n";
    delete (same.result!.details as unknown as Record<string, unknown>).added;
    delete (same.result!.details as unknown as Record<string, unknown>).removed;
    expect(turnResultFiles(exchange(same))).toEqual([]);
    // With a hunk it is a change, even when the counts were not recorded.
    const changed = write("Makefile", false, 0);
    (changed.result!.details as unknown as Record<string, unknown>).patch = "--- a/Makefile\n+++ b/Makefile\n@@ -1 +1 @@\n-a\n+b\n";
    expect(turnResultFiles(exchange(changed)).map(file => file.name)).toEqual(["Makefile"]);
  });

  it("knows a page", () => {
    expect(turnResultFiles(exchange(write("看板.html", true, 1)))[0]?.page).toBe(true);
  });
});

describe("how the card lays a turn's files out", () => {
  const files = (list: TimelineCall[]) => turnResultFiles(exchange(...list));
  it("is one card for one file, and a list for several", () => {
    expect(resultLayout(files([write("report.md", true, 5)])).kind).toBe("one");
    expect(resultLayout(files([write("a.md", true, 1), edit("b.md", 1, 0)])).kind).toBe("list");
  });
  it("is one line when the turn only changed files that were there", () => {
    expect(resultLayout(files([edit("a.md", 1, 0), edit("b.md", 2, 1)]))).toMatchObject({ kind: "changes", pages: [] });
  });
  it("gives a new page a card of its own", () => {
    const layout = resultLayout(files([write("看板.html", true, 1)]));
    expect(layout.kind).toBe("none");
    expect(layout.pages.map(page => page.name)).toEqual(["看板.html"]);
    expect(resultLayout(files([write("看板.html", true, 1), write("a.md", true, 1)]))).toMatchObject({ kind: "one" });
  });
  it("is nothing for a turn that wrote nothing", () => {
    expect(resultLayout([])).toEqual({ pages: [], kind: "none", files: [] });
  });
});

describe("the kind of a file, under its name", () => {
  const translate = (key: string) => `<${key}>`;
  it("names languages and formats by their own names", () => {
    expect(fileKindLabel("report.md", translate)).toBe("Markdown");
    expect(fileKindLabel("app.PY", translate)).toBe("Python");
    expect(fileKindLabel("Makefile", translate)).toBe("Makefile");
  });
  it("says what anything else is to a reader", () => {
    expect(fileKindLabel("看板.html", translate)).toBe("<turnResults.kind.page>");
    expect(fileKindLabel("chart.png", translate)).toBe("<turnResults.kind.image>");
    expect(fileKindLabel("notes", translate)).toBe("<turnResults.kind.file>");
    expect(fileKindLabel("data.parquet", translate)).toBe("<turnResults.kind.file>");
    expect(fileKindLabel("deps.lock", translate)).toBe("LOCK");
  });
});
