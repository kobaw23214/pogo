import { describe, expect, it, vi } from "vitest";
import { reactive } from "vue";
import { attachmentReady, createDraftFiles, prepareDraftImage } from "./composerDraftFiles";
import type { Attachment } from "./page/usePageState";

type Store = NonNullable<Parameters<typeof createDraftFiles>[3]>;
const chip = (extra: Partial<Attachment> = {}) => reactive<Attachment>({
  key: "a", name: "note.txt", kind: "file", status: "ready", ...extra,
});
const drafts = (attachment: Attachment) => new Map([["s1", { attachments: [attachment] }]]);
const missing = () => "Reattach the file";

function fixture() {
  const data = new Map<string, Awaited<ReturnType<Store["read"]>>>();
  const storage: Store = {
    read: vi.fn(async key => data.get(key)),
    write: vi.fn(async (key, value) => {
      if (value) data.set(key, structuredClone(value));
      else data.delete(key);
    }),
  };
  const warn = vi.fn();
  const open = (scope = "agent:alice") => createDraftFiles(scope, missing, warn, storage);
  return { storage, open, data, warn };
}

describe("local composer files", () => {
  it("persists bytes once, restores only for the owning account, Agent and session, and clears on removal", async () => {
    const { storage, open, data } = fixture();
    const first = open();
    const local = chip({ file: new File(["input bytes"], "note.txt") });
    first.sync(drafts(local));
    await Promise.resolve();
    first.sync(drafts(local));
    first.dispose();
    expect(storage.write).toHaveBeenCalledTimes(1);
    for (const [scope, sid] of [["agent:bob", "s1"], ["other:alice", "s1"], ["agent:alice", "s2"]]) {
      const account = open(scope);
      const other = chip();
      account.track(sid, other);
      await account.restore(sid, other);
      expect(other.file).toBeUndefined();
      expect(other.status).toBe("error");
      expect(other.note).toBe(missing());
    }

    const second = open();
    const restored = chip();
    second.track("s1", restored);
    const loading = second.restore("s1", restored);
    expect(restored.status).toBe("uploading");
    expect(attachmentReady(restored)).toBe(false);
    await loading;
    expect(attachmentReady(restored)).toBe(true);
    expect(await restored.file?.text()).toBe("input bytes");
    second.sync(drafts(restored));
    expect(storage.write).toHaveBeenCalledTimes(1);
    second.sync(new Map());
    expect(data.size).toBe(0);
  });

  it("keeps server paths and restores all remaining folder members, never a partial folder", async () => {
    const { open, data } = fixture();
    const folder = () => chip({ kind: "folder", members: [
      { name: "old.txt", dir: "root", path: "uploads/root/old.txt" },
      { name: "note.txt", dir: "root/sub" },
    ] });
    const source = folder();
    source.members![1].file = new File(["folder bytes"], "note.txt");
    open().sync(drafts(source));
    await Promise.resolve();
    const second = open();
    const restored = folder();
    second.track("s1", restored);
    await second.restore("s1", restored);
    expect(attachmentReady(restored)).toBe(true);
    expect(restored.members![0].path).toBe("uploads/root/old.txt");
    expect(await restored.members![1].file?.text()).toBe("folder bytes");
    data.clear();
    const partial = folder();
    await second.restore("s1", partial);
    expect(attachmentReady(partial)).toBe(false);
    expect(partial.status).toBe("error");
  });

  it("keeps an image being prepared across immediate re-entry even without disk storage", async () => {
    const { storage, open, warn } = fixture();
    vi.mocked(storage.write).mockRejectedValueOnce(new Error("quota"));
    const image = () => chip({ kind: "image", name: "input.png", status: "uploading" });
    const first = open();
    const local = image();
    const preparing = prepareDraftImage(local, new Blob(["image bytes"], { type: "image/png" }));
    first.sync(drafts(local));
    first.dispose();
    await preparing;
    expect(warn).toHaveBeenCalledOnce();
    const restored = image();
    const next = open();
    next.track("s1", restored);
    await next.restore("s1", restored);
    expect(attachmentReady(restored)).toBe(true);
    expect(await restored.file?.text()).toBe("image bytes");
    expect(restored.preview).toMatch(/^blob:/);
    URL.revokeObjectURL(restored.preview!);
    next.sync(new Map());
  });

  it("does not rehydrate disposed views or fetch path-only attachments", async () => {
    const { storage, open } = fixture();
    const page = open();
    const remote = chip({ path: "uploads/remote.txt" });
    page.track("s1", remote);
    await page.restore("s1", remote);
    expect(storage.read).not.toHaveBeenCalled();
    expect(attachmentReady(remote)).toBe(true);
    vi.mocked(storage.read).mockResolvedValue({ file: new Blob(["old"]) });
    const old = chip();
    page.track("s1", old);
    const loading = page.restore("s1", old);
    page.dispose();
    await loading;
    expect(old.file).toBeUndefined();
  });
});
