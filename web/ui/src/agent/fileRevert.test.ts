import { beforeEach, describe, expect, it, vi } from "vitest";

// "还原这个文件" (parity list #5): one file back to before a round, through
// the restore a rewind already does for a list of paths — asked first, and
// sent with the restore's own name for the file.

const calls = vi.hoisted(() => ({
  preview: vi.fn(),
  rewind: vi.fn(),
  confirm: vi.fn(),
  toast: vi.fn(),
  bump: vi.fn(),
  tree: vi.fn(),
  index: vi.fn(),
}));
vi.mock("@/api/client", () => ({ api: { turnChanges: calls.preview, rewind: calls.rewind } }));
vi.mock("@/components/base", () => ({ confirmAction: calls.confirm, toast: calls.toast }));
vi.mock("@/components/changesStore", () => ({ bumpWorkspaceChanges: calls.bump }));
vi.mock("@/components/fileTreeStore", () => ({ invalidateTree: calls.tree, invalidateIndex: calls.index }));

import { revertFile, type RevertRequest } from "./fileRevert";

const t = (key: string, named?: Record<string, unknown>) => `${key}${named ? JSON.stringify(named) : ""}`;
const request = (over: Partial<RevertRequest> = {}): RevertRequest => ({
  sessionId: "s1", userId: "u2", path: "src/a.ts", ask: "", ...over,
});

beforeEach(() => {
  for (const fn of Object.values(calls)) fn.mockReset();
  calls.confirm.mockResolvedValue(true);
  calls.rewind.mockResolvedValue({ rewound: true });
});

describe("turn restore boundaries", () => {
  it.each([
    {path: "other/src/a.ts", source: "tool", canUndo: true},
    {path: "src/a.ts", source: "workspace", canUndo: true},
    {path: "src/a.ts", source: "tool", canUndo: false},
  ])("requires the exact attributed path and an unchanged postimage", async file => {
    calls.preview.mockResolvedValue({available: true, files: [file]});
    expect(await revertFile(request(), t)).toBe(false);
    expect(calls.confirm).not.toHaveBeenCalled();
    expect(calls.rewind).not.toHaveBeenCalled();
  });
});

describe("taking one file back", () => {
  it("asks in the round's words, restores only that file by the restore's own path, and has the workspace read again", async () => {
    calls.preview.mockResolvedValue({ available: true, files: [{ path: "src/a.ts", status: "M", canUndo: true, source: "tool" }, { path: "b.ts", status: "M", canUndo: true, source: "tool" }] });
    expect(await revertFile(request(), t)).toBe(true);
    expect(calls.preview).toHaveBeenCalledWith("s1", "u2");
    const asked = calls.confirm.mock.calls[0][0];
    expect(asked.title).toBe('review.revertTitle{"name":"a.ts"}');
    expect(asked.body).toBe('review.revertBodyLatest{"name":"a.ts"}');
    expect(asked.danger).toBe(true);
    expect(calls.rewind).toHaveBeenCalledWith("s1", "u2", "turn-file", ["src/a.ts"]);
    expect([calls.tree, calls.index, calls.bump].every((fn) => fn.mock.calls.length === 1)).toBe(true);
    expect(calls.toast).toHaveBeenCalledWith('review.reverted{"name":"a.ts"}');
  });

  it("names a safely restorable earlier round by its prompt", async () => {
    calls.preview.mockResolvedValue({ available: true, files: [{ path: "src/a.ts", status: "M", canUndo: true, source: "tool" }] });
    await revertFile(request({ ask: "把登录接口拆成两个函数，并且补上测试和文档" }), t);
    expect(calls.confirm.mock.calls[0][0].body).toBe('review.revertBodyEarlier{"name":"a.ts","ask":"把登录接口拆成两个函数，并且补上测试和文档"}');
    calls.confirm.mockClear();
    await revertFile(request({ ask: "一".repeat(40) }), t);
    expect(calls.confirm.mock.calls[0][0].body).toBe(`review.revertBodyEarlier{"name":"a.ts","ask":"${"一".repeat(30)}…"}`);
  });

  it("says plainly that a file the round made is deleted", async () => {
    calls.preview.mockResolvedValue({ available: true, files: [{ path: "report.md", status: "A", canUndo: true, source: "tool" }] });
    expect(await revertFile(request({ path: "report.md" }), t)).toBe(true);
    const asked = calls.confirm.mock.calls[0][0];
    expect([asked.title, asked.body, asked.confirm]).toEqual(['review.revertCreatedTitle{"name":"report.md"}', 'review.revertCreatedBody{"name":"report.md"}', "review.revertCreatedConfirm"]);
    expect(calls.toast).toHaveBeenCalledWith('review.removedFile{"name":"report.md"}');
  });

  it("changes nothing when it is not confirmed, when the file is as it was, or when no checkpoint was kept", async () => {
    calls.preview.mockResolvedValue({ available: true, files: [{ path: "src/a.ts", status: "M", canUndo: true, source: "tool" }] });
    calls.confirm.mockResolvedValue(false);
    expect(await revertFile(request(), t)).toBe(false);
    calls.preview.mockResolvedValue({ available: true, files: [{ path: "b.ts", status: "M", canUndo: true, source: "tool" }] });
    expect(await revertFile(request(), t)).toBe(false);
    expect(calls.toast).toHaveBeenLastCalledWith("turnResults.changedLater", { tone: "error" });
    calls.preview.mockResolvedValue({ available: false, files: [] });
    expect(await revertFile(request(), t)).toBe(false);
    expect(calls.toast).toHaveBeenLastCalledWith("review.revertUnavailable", { tone: "error" });
    expect(calls.rewind).not.toHaveBeenCalled();
    expect(calls.bump).not.toHaveBeenCalled();
  });

  it("says why when the restore is refused: a run in flight, no checkpoint, or anything else", async () => {
    calls.preview.mockResolvedValue({ available: true, files: [{ path: "src/a.ts", status: "M", canUndo: true, source: "tool" }] });
    calls.rewind.mockRejectedValueOnce(Object.assign(new Error("busy"), { status: 409 }));
    expect(await revertFile(request(), t)).toBe(false);
    expect(calls.toast).toHaveBeenLastCalledWith("review.revertBusy", { tone: "error" });
    calls.rewind.mockRejectedValueOnce(Object.assign(new Error("gone"), { status: 422 }));
    await revertFile(request(), t);
    expect(calls.toast).toHaveBeenLastCalledWith("review.revertUnavailable", { tone: "error" });
    calls.rewind.mockRejectedValueOnce(new Error("disk full"));
    await revertFile(request(), t);
    expect(calls.toast).toHaveBeenLastCalledWith('review.revertFailed{"reason":"disk full"}', { tone: "error" });
    expect(calls.bump).not.toHaveBeenCalled();
  });
});
