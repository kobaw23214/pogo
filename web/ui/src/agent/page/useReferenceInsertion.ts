import { nextTick, watch } from "vue";
import { resolveInformationEntry, type InformationEntry } from "@/api/information";
import { informationComposerParts, informationInsertionCurrent } from "@/agent/informationComposer";
import { shortcutAssetsApi, resolveStarterShortcut, type ShortcutSnapshot } from "@/api/shortcuts";
import { cloneInputParts, inputPartsHaveFiles, validateInputParts } from "@/agent/shortcutStructure";
import { officeComposerPart } from "@/agent/composerParts";
import type { OfficeReferenceSnapshot } from "@/api/types";
import { elementComposerPart, shortcutComposerPart, replaceComposerTypedText, type ComposerReferencePart } from "@/agent/composerParts";
import { blocksComposerParts } from "@/agent/orderedInput";
import { messageAttachmentIds } from "@/agent/attachmentRefs";
import { composerDraftWithToken, typedUserText } from "@/agent/composerTokens";
import { planIntent } from "@/agent/composerIntent";
import type { ElementPick } from "@/agent/elementPicker";
import { isDelegatedEmbed } from "@/api/delegated";
import type { Block, InputLayout } from "@/api/types";
import type { InformationInsertionOrigin } from "@/agent/page/usePageState";
import type { PageStateApi } from "./usePageState";
import type { DockApi } from "./useDock";
import type { CatalogsApi } from "./useCatalogs";
import type { ComposerTokensApi } from "./useComposerTokens";
import type { ComposerReferencesApi } from "./useComposerReferences";
import type { FilePreviewApi } from "./useFilePreview";
import type { HubApi } from "./useHub";
import type { EntryNavigationApi } from "./useEntryNavigation";
import type { AssistantModeApi } from "./useAssistantMode";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "composerComposing" | "composerLayout" | "inputBox" | "inlineComposer" | "attachments" |
    "shortcutPreview" | "officePreview" | "editingMcpID" | "editingSkillID" | "tokenPickerQuery" |
    "tokenPickerFocused" | "tokenPickerComposing" | "tokenPickerInput" | "composerParts" | "input" |
    "current" | "stream" | "showFlash" | "t" | "informationInserting" | "informationInsertSequence" |
    "viewClosed" | "elementPicks"> &
  Pick<DockApi,
    "hubMaximized" | "activeSheet"> &
  Pick<CatalogsApi,
    "loadMcpMethods"> &
  Pick<ComposerTokensApi,
    "composerToken" | "updateInlineSelection" | "composerBody"> &
  Pick<ComposerReferencesApi,
    "focusComposer" | "updateComposerParts" | "informationDraft"> &
  Pick<FilePreviewApi,
    "previewAttachment"> &
  Pick<HubApi,
    "workflowCanvasActive" | "restoreFloatingConversation"> &
  Pick<EntryNavigationApi,
    "setWorkflowConversationOpen"> &
  Pick<AssistantModeApi,
    "peekComposer" | "assistantPeek">;

// Inserting references into the composer: dock information, shortcuts, office references
// and element picks.
export function useReferenceInsertion(page: Needs) {
  const {
    composerComposing, composerLayout, inputBox, inlineComposer, attachments, shortcutPreview, officePreview,
    editingMcpID, editingSkillID, tokenPickerQuery, tokenPickerFocused, tokenPickerComposing, tokenPickerInput,
    composerParts, input, current, stream, showFlash, t, informationInserting, informationInsertSequence,
    viewClosed, elementPicks, hubMaximized, activeSheet, loadMcpMethods, composerToken, updateInlineSelection,
    composerBody, focusComposer, updateComposerParts, informationDraft, previewAttachment, workflowCanvasActive,
    restoreFloatingConversation, setWorkflowConversationOpen, peekComposer, assistantPeek
  } = page;

  // A dock panel asked the conversation something. Unlike a starter card this
  // always fills and never sends, whatever the deployment configured: a panel is
  // content the server hands out without the token because it is content, and
  // content that could spend a model call on its own would stop being that.
  //
  // A hub returns to the normal conversation; the workflow opens the same
  // conversation as a floating panel while retaining its canvas and selection.
  function onPanelIntent(text: string) {
    const plan = planIntent({ text });
    if (plan.kind === "rejected") return;
    const peek = peekComposer();
    if (peek) { peek.insert(plan.text); return; }
    if (workflowCanvasActive.value) setWorkflowConversationOpen(true);
    else hubMaximized.value = false;
    restoreFloatingConversation(false);
    suggest(plan.text);
  }

  // A panel has something for the person to ask (a Web service's build that
  // missed dependencies: ui-details 59). It goes after what is typed already,
  // on a line of its own, and is not sent: the person reads it first. The same
  // words twice are one.
  function onPanelDraft(text: string) {
    const plan = planIntent({ text });
    if (plan.kind === "rejected") return;
    const peek = peekComposer();
    if (peek) { peek.insert(plan.text); return; }
    if (workflowCanvasActive.value) setWorkflowConversationOpen(true);
    else hubMaximized.value = false;
    restoreFloatingConversation(false);
    const typed = input.value.replace(/\s+$/, "");
    if (!typed) input.value = plan.text;
    else if (!typed.includes(plan.text)) input.value = `${typed}\n${plan.text}`;
    focusComposer();
  }

  function toggleComposerLayout() {
    if (composerComposing.value) return;
    const selection = composerLayout.value === "top" ? { from: inputBox.value?.selectionStart ?? 0, to: inputBox.value?.selectionEnd ?? 0 } : null;
    composerLayout.value = composerLayout.value === "top" ? "inline" : "top";
    void nextTick(() => {
      if (selection && composerLayout.value === "inline") inlineComposer.value?.setTextSelection(selection.from, selection.to);
      focusComposer();
    });
  }

  function activateComposerReference(part: ComposerReferencePart) {
    if (part.type === "file") {
      const attachment = attachments.value.find(file => String(file.key) === part.key);
      if (attachment) previewAttachment(attachment);
    } else if (part.type === "shortcut") {
      shortcutPreview.value = { id: part.shortcutId, title: part.title, content: part.text, icon: part.icon, language: part.language, ...(part.parts ? { parts: cloneInputParts(part.parts) } : {}) };
    } else if (part.type === "office") {
      officePreview.value = { ...part.office, ...(part.office.locator ? { locator: { ...part.office.locator } } : {}) };
    } else if (part.type === "skill") {
      editingMcpID.value = null;
      editingSkillID.value = part.id;
      tokenPickerQuery.value = ""; tokenPickerFocused.value = true; tokenPickerComposing.value = false;
      void nextTick(() => tokenPickerInput.value?.focus());
    } else if (part.type === "mcp") {
      editingSkillID.value = null;
      editingMcpID.value = part.id;
      tokenPickerQuery.value = ""; tokenPickerFocused.value = true; tokenPickerComposing.value = false;
      void loadMcpMethods();
      void nextTick(() => tokenPickerInput.value?.focus());
    }
  }

  watch([composerLayout, composerToken, composerComposing], () => {
    const token = composerToken.value;
    if (!token || token.kind === "command" || token.kind === "report" || composerComposing.value) return;
    // Keep a manually typed plugin's structured identity in both layouts.
    if (composerLayout.value !== "inline" && !token.mcp?.plugin_id) return;
    // The selected prefix becomes a movable atom exactly once. Text/file/page
    // positions already in the draft stay anchored when changing presentation.
    updateComposerParts(composerDraftWithToken(replaceComposerTypedText(composerParts.value, token.body), token));
    if (composerLayout.value === "inline") void nextTick(updateInlineSelection);
  }, { flush: "post" });

  function restoreOrderedDraft(blocks: Block[], layout: InputLayout = "inline") {
    const parts = blocksComposerParts(blocks);
    composerLayout.value = layout;
    // Expanded skill documents become the editable invocation, never prompt text.
    if (parts[0]?.type === "text") parts[0].text = typedUserText(parts[0].text);
    input.value = "";
    updateComposerParts(parts, messageAttachmentIds(blocks));
    composerParts.value = replaceComposerTypedText(composerParts.value, composerBody.value);
    void nextTick(focusComposer);
  }

  async function insertDockInformation(entry: InformationEntry) {
    if (isDelegatedEmbed || !current.value || stream.switching.value || composerComposing.value || activeSheet.value !== "shortcuts") return;
    if (composerToken.value?.kind === "command" || composerToken.value?.kind === "report") { showFlash(t("shortcuts.exitCommand"), "error"); return; }
    const origin = { session: current.value, draft: informationDraft(), selection: inlineComposer.value?.getSelection() };
    await insertInformationAt(entry, origin, () => activeSheet.value === "shortcuts");
  }
  async function insertInformationAt(entry: InformationEntry, origin: InformationInsertionOrigin, sourceCurrent: () => boolean) {
    if (informationInserting.value || entry.kind === "folder" || !sourceCurrent()) return;
    const ticket = ++informationInsertSequence.value;
    informationInserting.value = true;
    try {
      if (!informationInsertionCurrent(origin, current.value, informationDraft(), viewClosed.value) || stream.switching.value) {
        showFlash(t("nestedShortcuts.changedDraft")); return;
      }
      const resolved = await resolveInformationEntry(origin.session, entry.id, entry.version);
      if (ticket !== informationInsertSequence.value || !sourceCurrent() || !informationInsertionCurrent(origin, current.value, informationDraft(), viewClosed.value) || stream.switching.value) {
        if (!viewClosed.value) showFlash(t("nestedShortcuts.changedDraft")); return;
      }
      const parts = informationComposerParts(resolved.parts, resolved.attachments);
      restoreFloatingConversation(false);
      if (composerLayout.value === "inline" && inlineComposer.value) {
        if (origin.selection) inlineComposer.value.setSelection(origin.selection);
        inlineComposer.value.insertParts(parts);
      } else updateComposerParts([...composerParts.value, ...parts]);
      void nextTick(focusComposer);
    } catch (error) {
      if (!viewClosed.value && current.value === origin.session) showFlash(t("nestedShortcuts.insertFailed", { message: error instanceof Error ? error.message : String(error) }), "error");
    } finally { if (ticket === informationInsertSequence.value) informationInserting.value = false; }
  }

  let shortcutInsertSequence = 0;
  /** A shortcut for the session open beside the assistant: prepared as the
   * composer prepares one, its files copied into that session, then handed to
   * the peek's box. */
  async function insertShortcutForPeek(value: ShortcutSnapshot) {
    const sid = assistantPeek.value;
    if (!sid) return;
    const snapshot = { ...value, ...(value.parts ? { parts: cloneInputParts(value.parts) } : {}) };
    if (snapshot.parts?.length) {
      const error = validateInputParts(snapshot.parts, [snapshot.id]);
      if (error) { showFlash(t(`nestedShortcuts.${error}`), "error"); return; }
      if (inputPartsHaveFiles(snapshot.parts)) {
        try {
          const resolved = snapshot.source === "starter"
            ? await resolveStarterShortcut(sid, snapshot)
            : await shortcutAssetsApi.resolve(sid, { parts: snapshot.parts, input_layout: "inline" });
          snapshot.parts = resolved.parts;
        } catch (error) {
          if (!viewClosed.value && assistantPeek.value === sid) showFlash(t("nestedShortcuts.insertFailed", { message: error instanceof Error ? error.message : String(error) }), "error");
          return;
        }
      }
    }
    // The files went to that session only: drop the shortcut if the peek has
    // moved on meanwhile.
    if (viewClosed.value || assistantPeek.value !== sid) return;
    peekComposer()?.insertShortcut(shortcutComposerPart(snapshot));
  }

  async function insertShortcut(value: ShortcutSnapshot) {
    if (isDelegatedEmbed) return;
    // With a session open beside the assistant, the shortcut is for that
    // session, whole, as the composer would take it.
    if (peekComposer()) {
      await insertShortcutForPeek(value);
      return;
    }
    if (composerToken.value?.kind === "command" || composerToken.value?.kind === "report") { showFlash(t("shortcuts.exitCommand"), "error"); return; }
    const ticket = ++shortcutInsertSequence;
    const snapshot = { ...value, ...(value.parts ? { parts: cloneInputParts(value.parts) } : {}) };
    if (snapshot.parts?.length) {
      const error = validateInputParts(snapshot.parts, [snapshot.id]);
      if (error) { showFlash(t(`nestedShortcuts.${error}`), "error"); return; }
      if (inputPartsHaveFiles(snapshot.parts)) {
        const sid = current.value;
        if (!sid) { showFlash(t("nestedShortcuts.sessionRequired"), "error"); return; }
        const before = JSON.stringify([composerParts.value, composerLayout.value]);
        try {
          const resolved = snapshot.source === "starter"
            ? await resolveStarterShortcut(sid, snapshot)
            : await shortcutAssetsApi.resolve(sid, { parts: snapshot.parts, input_layout: "inline" });
          if (viewClosed.value || ticket !== shortcutInsertSequence || current.value !== sid) return;
          // Resolving files must never replace later typing or retarget a caret.
          if (before !== JSON.stringify([composerParts.value, composerLayout.value])) { showFlash(t("nestedShortcuts.changedDraft")); return; }
          snapshot.parts = resolved.parts;
        } catch (error) { if (!viewClosed.value && current.value === sid) showFlash(t("nestedShortcuts.insertFailed", { message: error instanceof Error ? error.message : String(error) }), "error"); return; }
      }
    }
    const part = shortcutComposerPart(snapshot);
    restoreFloatingConversation(false);
    if (composerLayout.value === "inline" && inlineComposer.value) inlineComposer.value.insertReference(part);
    else updateComposerParts([...composerParts.value, part]);
    nextTick(focusComposer);
  }

  function onOfficeReference(snapshot: OfficeReferenceSnapshot) {
    if (isDelegatedEmbed || !current.value || stream.switching.value) return;
    if (snapshot.source_session && snapshot.source_session !== current.value) {
      showFlash(t("officeEditor.selection.conversationChanged"), "error");
      return;
    }
    if (composerToken.value?.kind === "command" || composerToken.value?.kind === "report") { showFlash(t("shortcuts.exitCommand"), "error"); return; }
    const part = officeComposerPart(snapshot);
    restoreFloatingConversation(false);
    if (composerLayout.value === "inline" && inlineComposer.value) inlineComposer.value.insertReference(part);
    else updateComposerParts([...composerParts.value, part]);
    nextTick(focusComposer);
  }

  function onElementPick(p: ElementPick) {
    restoreFloatingConversation(false);
    if (composerLayout.value === "inline") {
      if (inlineComposer.value) inlineComposer.value.insertElement(p);
      else updateComposerParts([...composerParts.value, elementComposerPart(p)]);
      nextTick(focusComposer);
      return;
    }
    const at = elementPicks.value.findIndex((x) => x.key === p.key);
    // Clicking the same element again takes it back out — the toggle is cheaper
    // than a "you already picked this" message and needs no extra UI.
    if (at >= 0) elementPicks.value.splice(at, 1);
    else elementPicks.value.push(p);
    // The pick click happened inside the iframe; focus stays there, and a
    // Backspace typed then never reaches the composer's handler. Hand focus back
    // so the chip convention (below) and typing both work from the first
    // keystroke after a pick.
    nextTick(focusComposer);
  }

  function suggest(text: string) {
    input.value = text;
    focusComposer();
  }

  return {
    onPanelIntent, onPanelDraft, toggleComposerLayout, activateComposerReference, restoreOrderedDraft, insertDockInformation,
    insertShortcut, onOfficeReference, onElementPick, suggest,
  };
}

export type ReferenceInsertionApi = ReturnType<typeof useReferenceInsertion>;
