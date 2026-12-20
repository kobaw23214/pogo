import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { api } from "@/api/client";
import type { InboxItem } from "@/api/types";
import { attachmentBinding, messageAttachmentIds, uploadedFiles, type UploadedFile } from "./attachmentRefs";
import { composerOccurrenceID } from "./composerParts";
import { inboxDraftParts, inboxMessageBlocks } from "./conversationInbox";
import { useComposerAttachmentDraft } from "./page/useAttachments";
import type { Attachment, PageStateApi } from "./page/usePageState";

interface Options {
  session(): string;
  enabled(): boolean;
  t: PageStateApi["t"];
  onAdd?(chips: Attachment[]): void;
}

/** Draft attachments belong to the child conversation, including uploads
 * that finish after the panel switches to another conversation. */
export function usePeekAttachments({ session, enabled, t, onAdd }: Options) {
  const attachments = ref<Attachment[]>([]);
  const attachmentNotice = ref("");
  let generation = 0;
  let restoring = false;
  const draft = useComposerAttachmentDraft({
    attachments,
    t,
    canUse: enabled,
    unsupported() {},
    showFlash(message) { attachmentNotice.value = message; },
    roomViewer: computed(() => !enabled()),
  }, () => generation);

  watch(() => [...attachments.value], (next, previous) => {
    if (!onAdd || restoring) return;
    const existing = new Set(previous.map(chip => chip.key));
    const added = next.filter(chip => !existing.has(chip.key));
    if (added.length) onAdd(added);
  }, { flush: "sync" });
  watch(draft.folderInput, input => input?.setAttribute("webkitdirectory", ""));
  onMounted(() => {
    void api.getAttachmentPolicy().then(policy => {
      draft.attachAllowed.value = new Set(policy.allowed_exts);
      draft.attachMaxMB.value = policy.max_mb;
      if (policy.groups?.length) draft.attachGroups.value = policy.groups;
    }, () => {});
  });

  function clear(keys: readonly string[]) {
    if (!keys.length) return;
    const selected = new Set(keys);
    attachments.value = attachments.value.filter(chip => {
      if (!selected.has(chip.key)) return true;
      if (chip.preview) URL.revokeObjectURL(chip.preview);
      return false;
    });
    if (!attachments.value.length) attachmentNotice.value = "";
  }
  function reset() {
    ++generation;
    clear(attachments.value.map(chip => chip.key));
  }
  watch([session, enabled], reset, { flush: "sync" });
  onBeforeUnmount(reset);

  const pickerGeneration: Partial<Record<"files" | "folder", number>> = {};
  function pickAttach(door: "files" | "folder") {
    pickerGeneration[door] = generation;
    draft.pickAttach(door);
  }
  function pickerIsCurrent(door: "files" | "folder") {
    const ticket = pickerGeneration[door];
    delete pickerGeneration[door];
    return enabled() && (ticket === undefined || ticket === generation);
  }
  function onFilesPicked(event: Event) {
    const input = event.target as HTMLInputElement;
    if (pickerIsCurrent("files")) draft.attachFiles(Array.from(input.files ?? []));
    input.value = "";
  }
  function onFolderPicked(event: Event) {
    if (pickerIsCurrent("folder")) draft.onFolderPicked(event);
    else (event.target as HTMLInputElement).value = "";
  }

  // A confirmed withdrawal belongs to this session. Restore the chips with
  // their original references in place, without adding a second row of chips.
  function restoreQueued(item: InboxItem) {
    const ids = messageAttachmentIds(inboxMessageBlocks(item));
    const parts = inboxDraftParts(item);
    const restored = new Map<string, Attachment>();
    for (const part of parts) {
      if (part.type !== "file" || !part.path) continue;
      const chip = restored.get(part.path) ?? {
        key: composerOccurrenceID(), name: part.label, kind: draft.kindOfName(part.label), path: part.path,
        status: "ready" as const, ...attachmentBinding(session(), ids.get(part.path)),
      };
      part.key = chip.key;
      restored.set(part.path, chip);
    }
    restoring = true;
    try { attachments.value.push(...restored.values()); }
    finally { restoring = false; }
    return parts;
  }

  async function upload(sid: string, keys: readonly string[]): Promise<Map<string, UploadedFile[]> | null> {
    const ticket = generation;
    const current = () => ticket === generation && session() === sid && enabled();
    if (!current()) return null;

    const requested = new Set(keys);
    const selected = draft.sendableAttachments.value.filter(chip => requested.has(chip.key));
    if (selected.length !== requested.size) return null;
    attachmentNotice.value = "";
    const inDraft = (chip: Attachment) => current() && attachments.value.includes(chip);
    const tasks = selected.flatMap(chip => (chip.members ?? [chip]).flatMap(file => {
      if (file.path || !file.file) return [];
      const bytes = file.file;
      return [{ chip, file, bytes }];
    }));
    const pending = new Set(tasks.map(task => task.chip));
    for (const chip of pending) {
      chip.status = "uploading";
      chip.error = undefined;
      if (chip.folder) {
        chip.folder.failed = 0;
        chip.folder.done = chip.members?.filter(file => file.path).length ?? 0;
      }
    }

    // Bound concurrent uploads, as the full composer does for large folders.
    let next = 0;
    let failed = false;
    const worker = async () => {
      while (current() && next < tasks.length) {
        const { chip, file, bytes } = tasks[next++];
        if (!inDraft(chip)) continue;
        try {
          const meta = await api.uploadAttachment(sid, bytes, file.name, "dir" in file ? file.dir : undefined);
          if (!inDraft(chip)) continue;
          file.path = meta.path;
          Object.assign(file, attachmentBinding(sid, meta.attachment_id));
          if (!chip.members) {
            chip.name = meta.name || chip.name;
            chip.kind = meta.kind || chip.kind;
          }
        } catch (error) {
          if (!inDraft(chip)) continue;
          failed = true;
          if (chip.folder) chip.folder.failed++;
          else {
            chip.status = "error";
            chip.note = t("attach.failed");
            chip.error = error instanceof Error ? error.message : String(error);
          }
        }
        if (inDraft(chip) && chip.folder) chip.folder.done++;
      }
    };
    await Promise.all(Array.from({ length: Math.min(4, tasks.length) }, worker));
    for (const chip of pending) {
      if (!inDraft(chip) || chip.status !== "uploading") continue;
      chip.status = "ready";
      if (chip.folder?.failed) {
        if (chip.folder.failed >= chip.folder.total) chip.status = "error";
        chip.error = t("agentView.attach.folderPartial", { failed: chip.folder.failed, total: chip.folder.total });
      }
    }
    if (!current() || selected.some(chip => !inDraft(chip))) return null;
    if (failed) throw new Error(t("agentView.flash.uploadFailed"));

    const uploaded = new Map<string, UploadedFile[]>();
    for (const chip of selected) {
      uploaded.set(chip.key, uploadedFiles(chip, sid));
    }
    return uploaded;
  }

  return {
    ...draft,
    attachments,
    attachmentNotice,
    preparing: computed(() => attachments.value.some(chip => chip.status === "uploading")),
    pickAttach,
    onFilesPicked,
    onFolderPicked,
    upload,
    restoreQueued,
    clear,
    removeAttachment: (key: string) => clear([key]),
  };
}
