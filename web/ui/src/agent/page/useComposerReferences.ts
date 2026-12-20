import { onBeforeUnmount, watch } from "vue";
import { inboxDraftParts, inboxMessageBlocks } from "@/agent/conversationInbox";
import { attachmentBinding, messageAttachmentIds } from "@/agent/attachmentRefs";
import { composerOccurrenceID, composerTypedText, elementComposerPart, fileComposerPart, normalizeComposerParts, replaceComposerTypedText, type ComposerPart } from "@/agent/composerParts";
import { orderedDisplayParts, pickFromDisplay } from "@/agent/orderedInput";
import type { ElementPick } from "@/agent/elementPicker";
import type { PageStateApi } from "./usePageState";
import type { AttachmentsApi } from "./useAttachments";
import type { SessionListApi } from "./useSessionList";
import type { ComposerTokensApi } from "./useComposerTokens";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "current" | "stream" | "inboxDrafts" | "composerParts" | "composerLayout" | "input" |
    "inlineComposer" | "inputBox" | "syncingComposer" | "attachments" | "composerFileCatalog" |
    "elementPicks" | "composerComposing" | "saveComposerDraft" | "pendingWorkspace" |
    "NEW_SESSION_DRAFT_KEY" | "restoreComposerDraft" | "persistComposerDrafts" |
    "informationInsertSequence" | "informationInserting"> &
  Pick<AttachmentsApi,
    "kindOfName"> &
  Pick<SessionListApi,
    "informationSource"> &
  Pick<ComposerTokensApi,
    "composerToken" | "composerBody">;

// Keeping the composer's parts (typed text, attachments, element picks) in step, saving the
// draft per session, and focusing the composer.
export function useComposerReferences(page: Needs) {
  const {
    current, stream, inboxDrafts, composerParts, composerLayout, input, inlineComposer, inputBox,
    syncingComposer, attachments, composerFileCatalog, elementPicks, composerComposing, saveComposerDraft,
    pendingWorkspace, NEW_SESSION_DRAFT_KEY, restoreComposerDraft, persistComposerDrafts,
    informationInsertSequence, informationInserting, kindOfName, informationSource, composerToken, composerBody
  } = page;

  function restoreWithdrawnDrafts() {
    if (!current.value || stream.switching.value) return;
    const drafts = inboxDrafts.restoredMessages(current.value, stream.inbox.value);
    for (const draft of drafts) {
      if (draft.parts) {
        const restored = inboxDraftParts(draft);
        updateComposerParts([...composerParts.value, ...(composerParts.value.length ? [{ type: "text" as const, text: "\n" }] : []), ...restored],
          messageAttachmentIds(inboxMessageBlocks(draft)));
        composerLayout.value = draft.input_layout ?? "inline";
      } else input.value = [input.value, draft.text].filter(Boolean).join("\n");
    }
  }
  watch([current, () => stream.inbox.value, () => stream.switching.value], restoreWithdrawnDrafts);

  function focusComposer() {
    if (composerLayout.value === "inline" && composerToken.value?.kind !== "command") inlineComposer.value?.focus();
    else inputBox.value?.focus();
  }

  function syncComposerReferences() {
    if (syncingComposer.value) return;
    for (const file of attachments.value) composerFileCatalog.set(String(file.key), file);
    const files = new Map(attachments.value.map(file => [String(file.key), file]));
    const picks = new Map(elementPicks.value.map(pick => [pick.key, pick]));
    let next = composerParts.value.filter(part => part.type === "text" || part.type === "skill" || part.type === "mcp" || part.type === "shortcut" || part.type === "office" ||
      (part.type === "file" ? files.has(part.key) : !!part.pick && picks.has(part.pick.key)));
    next = next.map(part => {
      if (part.type !== "file") return part;
      const file = files.get(part.key)!;
      return { ...part, label: file.name, path: file.path, status: file.status, error: file.error };
    });
    const missingPicks = elementPicks.value.filter(pick => !next.some(part => part.type === "element" && part.pick?.key === pick.key));
    const missingFiles = attachments.value.filter(file => !next.some(part => part.type === "file" && part.key === String(file.key)));
    composerParts.value = normalizeComposerParts(next);
    for (const pick of missingPicks) composerParts.value = [...composerParts.value, elementComposerPart(pick)];
    for (const file of missingFiles) {
      const part = fileComposerPart({ key: String(file.key), path: file.path, label: file.name, status: file.status, error: file.error });
      if (composerLayout.value === "inline" && inlineComposer.value) inlineComposer.value.insertAttachment(part);
      else {
        const first = composerParts.value.findIndex(part => part.type !== "file");
        const index = first < 0 ? composerParts.value.length : first;
        composerParts.value = [...composerParts.value.slice(0, index), part, ...composerParts.value.slice(index)];
      }
    }
  }

  function updateComposerParts(parts: ComposerPart[], restoredIds?: ReadonlyMap<string, string>) {
    const prefix = parts.some(part => part.type === "skill" || part.type === "mcp") ? "" : composerToken.value?.prefix ?? "";
    syncingComposer.value = true;
    try {
      composerParts.value = normalizeComposerParts(parts);
      input.value = prefix + composerTypedText(composerParts.value);
      if (!composerComposing.value) composerParts.value = replaceComposerTypedText(composerParts.value, composerBody.value);
      const picks = new Map<string, ElementPick>();
      const keys = new Set<string>();
      const restoredKeys = new Map<string, string>();
      for (const part of composerParts.value) {
        if (part.type === "element") {
          const display = orderedDisplayParts([{ type: "text", text: part.text }]).find(part => part.type === "element");
          const pick = part.pick ?? (display?.type === "element" ? pickFromDisplay(display) : null);
          if (pick) { part.pick = pick; picks.set(pick.key, pick); }
        } else if (part.type === "file") {
          if (restoredKeys.has(part.key)) part.key = restoredKeys.get(part.key)!;
          keys.add(part.key);
          const candidate = composerFileCatalog.get(part.key);
          const cached = candidate && (!part.path || part.path === candidate.path) ? candidate : undefined;
          if (candidate && !cached) part.key = composerOccurrenceID();
          if (cached && !attachments.value.some(file => String(file.key) === part.key)) attachments.value.push(cached);
          if (!attachments.value.some(file => String(file.key) === part.key) && part.path) {
            const oldKey = part.key;
            const id = restoredIds?.get(part.path);
            const existing = attachments.value.find(file => file.path === part.path && (!id || file.attachmentId === id));
            const key = existing?.key ?? composerOccurrenceID();
            if (!existing) attachments.value.push({ key, name: part.label, path: part.path, kind: kindOfName(part.label), status: "ready",
              ...attachmentBinding(current.value ?? "", id) });
            part.key = String(key);
            restoredKeys.set(oldKey, part.key);
            keys.delete(oldKey); keys.add(part.key);
          }
        }
      }
      elementPicks.value = [...picks.values()];
      keys.clear();
      for (const part of composerParts.value) if (part.type === "file") keys.add(part.key);
      attachments.value = attachments.value.filter(file => keys.has(String(file.key)));
      for (const file of attachments.value) composerFileCatalog.set(String(file.key), file);
    } finally { syncingComposer.value = false; }
  }

  watch([input, composerComposing], () => {
    if (!syncingComposer.value && !composerComposing.value) composerParts.value = replaceComposerTypedText(composerParts.value, composerBody.value);
  }, { flush: "sync" });

  watch([attachments, elementPicks], syncComposerReferences, { deep: true, flush: "sync" });
  watch(current, (sid, previous) => {
    if (previous) saveComposerDraft(previous);
    else if (pendingWorkspace.value !== null) saveComposerDraft(NEW_SESSION_DRAFT_KEY);
    restoreComposerDraft(sid ?? (pendingWorkspace.value !== null ? NEW_SESSION_DRAFT_KEY : null));
  }, { flush: "sync" });
  watch(pendingWorkspace, (workspace, previous) => {
    if (previous != null) saveComposerDraft(NEW_SESSION_DRAFT_KEY);
    restoreComposerDraft(workspace !== null ? NEW_SESSION_DRAFT_KEY : current.value);
  }, { flush: "sync", immediate: true });
  watch([input, composerParts, composerLayout, attachments, elementPicks], () => saveComposerDraft(), { deep: true, flush: "post" });
  const flushDraft = () => { saveComposerDraft(); persistComposerDrafts(); };
  globalThis.addEventListener?.("pagehide", flushDraft);
  onBeforeUnmount(() => { globalThis.removeEventListener?.("pagehide", flushDraft); flushDraft(); });

  const informationDraft = () => JSON.stringify([composerParts.value, composerLayout.value]);

  watch(current, () => { informationSource.value = null; informationInsertSequence.value++; informationInserting.value = false; });

  return {
    restoreWithdrawnDrafts, focusComposer, updateComposerParts, informationDraft,
  };
}

export type ComposerReferencesApi = ReturnType<typeof useComposerReferences>;
