import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, ref } from "vue";
import { usePeekAttachments } from "./usePeekAttachments";

const api = vi.hoisted(() => ({ uploadAttachment: vi.fn() }));
vi.mock("@/api/client", () => ({ api }));
vi.mock("vue", async load => ({ ...await load<typeof import("vue")>(), onMounted: vi.fn(), onBeforeUnmount: vi.fn() }));

const scopes: ReturnType<typeof effectScope>[] = [];
function composer() {
  const sid = ref("first");
  const scope = effectScope();
  scopes.push(scope);
  const draft = scope.run(() => usePeekAttachments({
    session: () => sid.value,
    enabled: () => true,
    t: (key => key) as Parameters<typeof usePeekAttachments>[0]["t"],
  }))!;
  return { ...draft, sid };
}

beforeEach(() => api.uploadAttachment.mockReset());
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); });

describe("attachments in a peeked conversation", () => {
  it("keeps picked files local and reuses successful uploads when the message must be retried", async () => {
    const draft = composer();
    const file = new File(["notes"], "notes.txt");
    draft.attachFiles([file]);
    const { key } = draft.attachments.value[0];
    expect(api.uploadAttachment).not.toHaveBeenCalled();
    api.uploadAttachment.mockResolvedValue({ path: "uploads/notes.txt" });
    const expected = new Map([[key, [{ path: "uploads/notes.txt" }]]]);
    expect(await draft.upload("first", [key])).toEqual(expected);
    expect(await draft.upload("first", [key])).toEqual(expected);
    expect(api.uploadAttachment).toHaveBeenCalledExactlyOnceWith("first", file, "notes.txt", undefined);
    draft.clear([key]);
    expect(draft.attachments.value).toEqual([]);
  });

  it("keeps the folder path and records its members as files", async () => {
    const draft = composer();
    const file = new File(["a"], "a.txt");
    Object.defineProperty(file, "webkitRelativePath", { value: "sample/sub/a.txt" });
    draft.onFolderPicked({ target: { files: [file], value: "sample" } } as unknown as Event);
    const { key, kind } = draft.attachments.value[0];
    expect(kind).toBe("folder");
    api.uploadAttachment.mockResolvedValue({ path: "uploads/sample/sub/a.txt" });
    expect(await draft.upload("first", [key])).toEqual(new Map([[key, [{ path: "uploads/sample/sub/a.txt", as_file: true }]]]));
    expect(api.uploadAttachment).toHaveBeenCalledExactlyOnceWith("first", file, "a.txt", "sample/sub");
  });

  it("discards a stale upload receipt after a session switch, even on returning to the same session", async () => {
    const draft = composer();
    const file = new File(["old"], "old.txt");
    draft.attachFiles([file]);
    let complete!: (receipt: { path: string }) => void;
    api.uploadAttachment.mockReturnValueOnce(new Promise(resolve => { complete = resolve; }));
    const pending = draft.upload("first", [draft.attachments.value[0].key]);
    draft.sid.value = "second";
    draft.sid.value = "first";
    draft.attachFiles([new File(["new"], "new.txt")]);
    complete({ path: "uploads/old.txt" });
    expect(await pending).toBeNull();
    expect(api.uploadAttachment).toHaveBeenCalledExactlyOnceWith("first", file, "old.txt", undefined);
    expect(draft.attachments.value.map(chip => [chip.name, chip.path])).toEqual([["new.txt", undefined]]);
  });
});
