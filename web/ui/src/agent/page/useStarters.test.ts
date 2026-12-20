import { beforeEach, describe, expect, it, vi } from "vitest";
import { ref } from "vue";
import type { MessageInputPart, Starters } from "@/api/types";
import { fileComposerPart, officeComposerPart, shortcutComposerPart, type ComposerPart } from "@/agent/composerParts";
import type { StarterDraftFile } from "@/agent/starterDraftFiles";
import { starterCardComposerParts, type StarterDraft } from "@/components/starterCardDraft";
import starterMessages from "@/i18n/messages/starterCards";

const host = vi.hoisted(() => ({ upload: vi.fn(), saveAssets: vi.fn(), starters: vi.fn() }));
vi.mock("@/api/client", () => ({ api: { uploadAttachment: host.upload, saveStarterAssets: host.saveAssets, starters: host.starters }, authHeaders: () => ({}) }));
import { useStarters } from "./useStarters";

function mount() {
  const page = {
    current: ref<string | null>(null), viewClosed: ref(false), sending: ref(false), savingStarterDraft: ref(false), composerComposing: ref(false),
    composerParts: ref<ComposerPart[]>([]), composerLayout: ref<"top" | "inline">("inline"), attachments: ref<StarterDraftFile[]>([]),
    composerToken: ref(null), canEditStarters: ref(true), citationFavicons: new Map(),
    starterCardsDialog: ref({ openAdd: vi.fn<(draft: StarterDraft) => void>() }), starterDialogOpen: ref(false),
    isStudio: false, starters: ref<Starters | null>(null), showFlash: vi.fn(), focusAfterStarterPick: ref(false), focusComposer: vi.fn(),
    t: vi.fn((key: string) => (starterMessages.messages.en as Record<string, string>)[key.replace(/^starterCards\./, "")] ?? key),
  };
  const starters = useStarters(page as unknown as Parameters<typeof useStarters>[0]);
  return { page, starters };
}

const textDraft = (): StarterDraft => ({ parts: starterCardComposerParts({ title: "Edited title", prompt: "Edited prompt" }), inputLayout: "inline" });
const fileDraft = (path?: string): StarterDraft => ({ parts: [fileComposerPart({ key: "file-1", label: "report.csv", status: "ready", ...(path ? { path } : {}) })], inputLayout: "inline" });
function material(parts: MessageInputPart[]): StarterDraft {
  return { parts: [shortcutComposerPart({ id: "material", title: "Material", content: "Snapshot", parts })], inputLayout: "top" };
}
async function captureDraft({ page, starters }: ReturnType<typeof mount>) {
  const file = new Blob(["report"]);
  page.current.value = "source";
  page.composerParts.value = fileDraft().parts;
  page.attachments.value = [{ key: "file-1", name: "report.csv", status: "ready", file }];
  await starters.saveCurrentStarterDraft();
  expect(page.starterCardsDialog.value.openAdd).toHaveBeenCalledTimes(1);
  return { draft: page.starterCardsDialog.value.openAdd.mock.calls[0][0], file };
}
function expectNoAssetCalls() {
  expect(host.upload).not.toHaveBeenCalled();
  expect(host.saveAssets).not.toHaveBeenCalled();
}
beforeEach(() => {
  host.upload.mockReset().mockResolvedValue({ path: "uploads/report.csv" });
  host.saveAssets.mockReset().mockImplementation(async (_sid: string, input: { parts: MessageInputPart[]; input_layout: string }) => ({ ...input, prompt: "Saved prompt" }));
  host.starters.mockReset().mockResolvedValue({ starters: { cards: [] } });
});

describe("preparing starter cards", () => {
  it("saves edits to an existing text card without an open conversation or a composer draft", async () => {
    const { page, starters } = mount();
    await expect(starters.prepareStarterDraft(textDraft())).resolves.toEqual({
      parts: [{ type: "text", text: "Edited prompt" }], input_layout: "inline", prompt: "Edited prompt",
    });
    expect(page.savingStarterDraft.value).toBe(false);
    expectNoAssetCalls();
  });

  it("uploads captured attachments and saves them in the source conversation without changing the live composer", async () => {
    const mounted = mount();
    const { page, starters } = mounted;
    const { draft, file } = await captureDraft(mounted);
    const saved = { parts: [{ type: "file" as const, path: "starter-assets/snapshot/report.csv" }], input_layout: "inline", prompt: "Report" };
    host.saveAssets.mockResolvedValue(saved);
    await expect(starters.prepareStarterDraft(draft)).resolves.toEqual(saved);
    expect(host.upload).toHaveBeenCalledExactlyOnceWith("source", file, "report.csv", undefined);
    expect(host.saveAssets).toHaveBeenCalledExactlyOnceWith("source", { parts: [{ type: "file", path: "uploads/report.csv" }], input_layout: "inline" });
    expect(page.composerParts.value[0]).not.toHaveProperty("path");
    expect(page.attachments.value[0]).toMatchObject({ file, status: "ready" });
    expect(page.attachments.value[0]).not.toHaveProperty("path");
    expect(page.savingStarterDraft.value).toBe(false);
  });

  it.each(["closed", "no longer selected", "another conversation"])("rejects captured files when the source is %s with the starter-specific message", async state => {
    const mounted = mount();
    const { draft } = await captureDraft(mounted);
    if (state === "closed") mounted.page.viewClosed.value = true;
    else mounted.page.current.value = state === "another conversation" ? "other" : null;
    await expect(mounted.starters.prepareStarterDraft(draft)).rejects.toThrow(starterMessages.messages.en.needsConversation);
    expect(mounted.page.t).toHaveBeenCalledWith("starterCards.needsConversation");
    expect(mounted.page.t).not.toHaveBeenCalledWith("nativeBrowser.noSession");
    expectNoAssetCalls();
  });

  it.each(["starter-assets/", "shortcut-assets/"])("keeps existing %s files, including nested material files, without a conversation", async prefix => {
    const { starters } = mount();
    const path = `${prefix}snapshot/report.csv`;
    const nested: MessageInputPart[] = [{ type: "shortcut", shortcut_id: "inner", title: "Inner", text: "Snapshot", parts: [{ type: "file", path, as_file: true }] }];
    await expect(starters.prepareStarterDraft(fileDraft(path))).resolves.toMatchObject({ parts: [{ type: "file", path }] });
    await expect(starters.prepareStarterDraft(material(nested))).resolves.toMatchObject({ parts: [{ parts: nested }], input_layout: "top" });
    expectNoAssetCalls();
  });

  it.each(["direct", "nested material"])("requires a conversation for %s workspace files even without captured uploads", async kind => {
    const { page, starters } = mount();
    const path = "uploads/report.csv";
    const draft = kind === "direct" ? fileDraft(path) : material([{ type: "shortcut", shortcut_id: "inner", title: "Inner", text: "Snapshot", parts: [{ type: "file", path }] }]);
    await expect(starters.prepareStarterDraft(draft)).rejects.toThrow(starterMessages.messages.en.needsConversation);
    expectNoAssetCalls();
    page.current.value = "source";
    await starters.prepareStarterDraft(draft);
    expect(host.saveAssets).toHaveBeenCalledOnce();
    expect(host.saveAssets.mock.calls[0][0]).toBe("source");
    expect(host.upload).not.toHaveBeenCalled();
  });

  it("does not copy paths mentioned by page observations or Office snapshots", async () => {
    const { starters } = mount();
    const draft: StarterDraft = { inputLayout: "inline", parts: [
      { type: "element", id: "element", label: "Page", text: "File: uploads/report.csv" },
      officeComposerPart({ editor: "word", path: "uploads/report.docx", title: "Report", text: "Selected text", canvas_version: "v1", source_session: "source" }),
    ] };
    await expect(starters.prepareStarterDraft(draft)).resolves.toMatchObject({ parts: [{ type: "element" }, { type: "office" }] });
    expectNoAssetCalls();
  });

  it("does not require the source conversation after all captured attachments are removed from this card", async () => {
    const mounted = mount();
    await captureDraft(mounted);
    mounted.page.current.value = null;
    await expect(mounted.starters.prepareStarterDraft(textDraft())).resolves.toMatchObject({ prompt: "Edited prompt" });
    await expect(mounted.starters.prepareStarterDraft(fileDraft("starter-assets/existing/report.csv"))).resolves.toMatchObject({ parts: [{ type: "file", path: "starter-assets/existing/report.csv" }] });
    expectNoAssetCalls();
  });

  it.each(["onStarterDialogClosed", "resetStarterDraft", "openStarterCards"] as const)("clears the remembered conversation and files on %s before editing an existing card", async reset => {
    const mounted = mount();
    const { page, starters } = mounted;
    await captureDraft(mounted);
    await starters[reset]();
    page.current.value = null;
    await expect(starters.prepareStarterDraft(textDraft())).resolves.toMatchObject({ prompt: "Edited prompt" });
    expectNoAssetCalls();
    // Reuse the old upload key to catch both leaked bytes and a leaked sid.
    page.current.value = "other";
    await starters.prepareStarterDraft(fileDraft("uploads/existing.csv"));
    expect(host.upload).not.toHaveBeenCalled();
    expect(host.saveAssets).toHaveBeenCalledExactlyOnceWith("other", { parts: [{ type: "file", path: "uploads/existing.csv" }], input_layout: "inline" });
  });

  it("uses the starter-specific error if the conversation closes while assets are being saved", async () => {
    const { page, starters } = mount();
    page.current.value = "source";
    host.saveAssets.mockImplementation(async () => { page.viewClosed.value = true; return { parts: [], prompt: "" }; });
    await expect(starters.prepareStarterDraft(fileDraft("uploads/report.csv"))).rejects.toThrow(starterMessages.messages.en.needsConversation);
    expect(page.savingStarterDraft.value).toBe(false);
    expect(page.t).not.toHaveBeenCalledWith("nativeBrowser.noSession");
  });

  it("stops before copying assets if the conversation closes during an upload", async () => {
    const mounted = mount();
    const { draft } = await captureDraft(mounted);
    host.upload.mockImplementation(async () => { mounted.page.current.value = null; return { path: "uploads/report.csv" }; });
    await expect(mounted.starters.prepareStarterDraft(draft)).rejects.toThrow(starterMessages.messages.en.needsConversation);
    expect(host.saveAssets).not.toHaveBeenCalled();
    expect(mounted.page.savingStarterDraft.value).toBe(false);
  });
});
