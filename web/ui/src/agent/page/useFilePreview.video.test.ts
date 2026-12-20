import { createSSRApp, effectScope, h, nextTick, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "@/api/client";
import { i18n } from "@/i18n";
import ChipVideoPreview from "@/components/ChipVideoPreview.vue";
import { useAttachments } from "./useAttachments";
import { useFilePreview } from "./useFilePreview";
import type { Attachment } from "./usePageState";

const scopes: ReturnType<typeof effectScope>[] = [];
afterEach(() => {
  for (const scope of scopes.splice(0)) scope.stop();
  vi.restoreAllMocks();
});

function page() {
  const scope = effectScope();
  scopes.push(scope);
  return scope.run(() => {
    const state = {
      current: ref("conversation"), currentWorkspace: ref("users/u/agents/a"),
      attachments: ref<Attachment[]>([]), canUse: () => true, roomViewer: ref(false),
    };
    const attachments = useAttachments(state as unknown as Parameters<typeof useAttachments>[0]);
    const preview = useFilePreview({ ...state, ...attachments } as unknown as Parameters<typeof useFilePreview>[0]);
    return { ...state, ...attachments, ...preview };
  })!;
}

describe("composer video quick look", () => {
  it.each(["MP4", "webm", "mov"])("previews a local .%s before upload, using the original file", async ext => {
    const p = page();
    const rawURL = vi.spyOn(api, "attachmentUrl");
    const file = new File(["sample"], "sample." + ext);
    p.attachFiles([file]);
    const chip = p.attachments.value[0]!;
    expect(chip.kind).toBe("video");
    await p.previewAttachment(chip);
    expect(p.chipPreview.value?.video).toBe(file);
    expect(p.chipPreviewOpen.value).toBe(true);
    expect(rawURL).not.toHaveBeenCalled();
    p.chipPreviewOpen.value = false;
    expect(p.chipPreview.value).toBeNull();
    expect(chip.file).toBe(file);
    expect(chip.path).toBeUndefined();
  });

  it("resolves path-only chips once under the current workspace and closes on session change", async () => {
    const p = page();
    const url = vi.spyOn(api, "attachmentUrl").mockImplementation(path => "raw/" + path);
    const path = "users/u/agents/a/uploads/demo.mp4";
    for (const rel of ["uploads/demo.mp4", path]) {
      await p.previewAttachment({ key: rel, name: "demo.mp4", path: rel, status: "ready", kind: "text" });
      expect(url).toHaveBeenLastCalledWith(path);
      expect(p.chipPreview.value?.video).toBe("raw/" + path);
    }
    p.current.value = "another";
    await nextTick();
    expect(p.chipPreview.value).toBeNull();
  });

  it("keeps a video open when an earlier asynchronous read finishes", async () => {
    const p = page();
    const opening = p.previewAttachment({ key: "t", kind: "text", name: "old.txt", status: "ready", file: new Blob(["old"]) });
    const video = new Blob(["new"]);
    await p.previewAttachment({ key: "v", kind: "video", name: "new.mov", status: "ready", file: video });
    await opening;
    expect(p.chipPreview.value?.video).toBe(video);
  });

  it("uses native inline controls without autoplay and leaves unsupported chips alone", async () => {
    const source = new Blob(["sample"]);
    const html = await renderToString(createSSRApp({ render: () => h(ChipVideoPreview, { name: "clip.mp4", source }) }).use(i18n));
    expect(html).toMatch(/<video[^>]+controls[^>]+playsinline[^>]+preload="metadata"/);
    expect(html).toContain("clip.mp4");
    expect(html).not.toContain("autoplay");
    const p = page();
    await p.previewAttachment({ key: "broken", name: "broken.mp4", kind: "video", status: "error", file: source });
    expect(p.chipPreview.value).toBeNull();
    await p.previewAttachment({ key: "archive", name: "test.zip", kind: "text", status: "ready", file: source });
    expect(p.chipPreview.value?.unsupported).toBe(true);
  });
});
