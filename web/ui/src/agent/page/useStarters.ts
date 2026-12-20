import { computed, nextTick } from "vue";
import { inputPartsHaveFiles } from "@/agent/shortcutStructure";
import { cloneStarterDraft, prepareStableStarterDraft, starterCardComposerParts, type StarterDraft, type PreparedStarterDraft } from "@/components/starterCardDraft";
import { captureStarterFiles, prepareStarterFileParts, type StarterDraftFile } from "@/agent/starterDraftFiles";
import { composerOccurrenceID, type ComposerPart } from "@/agent/composerParts";
import { snapshotComposerElementIcons } from "@/agent/orderedInput";
import { composerDraftWithToken } from "@/agent/composerTokens";
import { BROWSER_VIEW_ID, readBookmarks } from "@/agent/browserBookmarks";
import { planIntent } from "@/agent/composerIntent";
import { trackFollowup } from "@/agent/followupTelemetry";
import { api } from "@/api/client";
import type { MessageInputPart, StarterCard } from "@/api/types";
import { platformApi } from "@/api/platform";
import type { PlatformAgentInput } from "@/agent/platformTypes";
import { starterToWire } from "@/agent/studioPresentation";
import { studioStarters } from "@/agent/studioContext";
import { reportHere, withReportStarters } from "@/agent/workReport";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { AttachmentsApi } from "./useAttachments";
import type { StudioEntryApi } from "./useStudioEntry";
import type { DockApi } from "./useDock";
import type { ComposerTokensApi } from "./useComposerTokens";
import type { ComposerReferencesApi } from "./useComposerReferences";
import type { HubApi } from "./useHub";
import type { AssistantModeApi } from "./useAssistantMode";
import type { CommandsApi } from "./useCommands";
import type { ComputerControls } from "./useComputer";
import type { SendApi } from "./useSend";

/** What this area reads from the ones before it. */
type Needs = { computer?: ComputerControls } & Pick<PageStateApi,
    "current" | "sending" | "savingStarterDraft" | "composerComposing" | "composerParts" |
    "attachments" | "isStudio" | "studioAgent" | "studioAgentId" | "showFlash" | "starterDialogOpen" |
    "composerLayout" | "viewClosed" | "starterCardsDialog" | "t" | "starters" | "input" |
    "focusAfterStarterPick" | "pickingStarter" | "composerFileCatalog" | "followupPick" | "superAgent" |
    "timeline" | "stream"> &
  Pick<RoomApi,
    "currentRoomBrief" | "roomHasLines"> &
  Pick<AttachmentsApi,
    "kindOfName"> &
  Pick<StudioEntryApi,
    "canEditStarters"> &
  Pick<DockApi,
    "citationFavicons" | "hubAt" | "activeSheet"> &
  Pick<ComposerTokensApi,
    "composerToken"> &
  Pick<ComposerReferencesApi,
    "focusComposer" | "updateComposerParts"> &
  Pick<HubApi,
    "addHubTab" | "floatingConversationActive"> &
  Pick<AssistantModeApi,
    "assistantLayout" | "modeSwapShows"> &
  Pick<CommandsApi,
    "conversationLoading"> &
  Pick<SendApi,
    "send">;

// Match savedInputAssets in web/starter_assets.go: only file parts are
// copied, including nested material files. Captured uploads have no durable
// handle yet. Page observations and Office snapshots do not copy their paths.
function starterPartsNeedConversation(parts: readonly (ComposerPart | MessageInputPart)[]): boolean {
  return parts.some(part => part.type === "file"
    ? !part.path?.startsWith("starter-assets/") && !part.path?.startsWith("shortcut-assets/")
    : part.type === "shortcut" && !!part.parts && starterPartsNeedConversation(part.parts));
}

// Starter cards and saved shortcuts: showing, picking and saving them.
export function useStarters(page: Needs) {
  const {
    current, sending, savingStarterDraft, composerComposing, composerParts, attachments, isStudio, studioAgent,
    studioAgentId, showFlash, starterDialogOpen, composerLayout, viewClosed, starterCardsDialog, t, starters,
    input, focusAfterStarterPick, pickingStarter, composerFileCatalog, followupPick, kindOfName, canEditStarters,
    citationFavicons, hubAt, activeSheet, composerToken, focusComposer, updateComposerParts, addHubTab, send,
    superAgent, timeline, stream, currentRoomBrief, roomHasLines, floatingConversationActive, assistantLayout,
    modeSwapShows, conversationLoading
  } = page;

  // The empty page (board 09): an Agent's conversation with nothing in it yet
  // shows the Agent, the composer and its suggestions together in the middle
  // of the column; the first message sends the composer back to the bottom.
  // Not in a room (a member's Agent has its own empty note), not while a
  // conversation is loading or a mode is sliding in, not in a floating window.
  const welcomeShown = computed(() =>
    isStudio && !(superAgent.value && currentRoomBrief.value) && !assistantLayout.value && !floatingConversationActive.value
    && !conversationLoading.value && !modeSwapShows.value && !stream.switching.value
    && !timeline.value.length && !stream.compactions.value.length && !roomHasLines.value);

  let starterDraftSession: string | null = null;
  let starterDraftFiles = new Map<string, StarterDraftFile>();
  const canSaveStarterDraft = computed(() => !!current.value && canEditStarters.value && !sending.value && !savingStarterDraft.value && !composerComposing.value
    && composerToken.value?.kind !== "command" && composerParts.value.some(part => part.type !== "text" || part.text.trim())
    && !attachments.value.some(file => file.status !== "ready"));

  async function openStarterCards() {
    resetStarterDraft();
    try {
      if (isStudio) studioAgent.value = await platformApi.agent(studioAgentId);
      await loadStarters();
    } catch (error) { showFlash(error instanceof Error ? error.message : String(error), "error"); return; }
    starterDialogOpen.value = true;
  }

  async function saveCurrentStarterDraft() {
    if (!canSaveStarterDraft.value) return;
    const draft = cloneStarterDraft({ inputLayout: composerLayout.value, parts: [
      ...composerDraftWithToken(composerParts.value, composerToken.value),
    ] });
    const sid = current.value;
    const files = captureStarterFiles(draft.parts, attachments.value);
    savingStarterDraft.value = true;
    try {
      draft.parts = await snapshotComposerElementIcons(draft.parts, citationFavicons);
      if (viewClosed.value || current.value !== sid) return;
      starterDraftSession = sid;
      starterDraftFiles = files;
      starterCardsDialog.value?.openAdd(draft);
    } finally { savingStarterDraft.value = false; }
  }

  async function prepareStarterDraft(draft: StarterDraft): Promise<PreparedStarterDraft> {
    if (!starterPartsNeedConversation(draft.parts)) return prepareStableStarterDraft(draft);
    const files = starterDraftFiles;
    const sid = starterDraftSession ?? current.value;
    if (!sid || viewClosed.value || current.value !== sid) throw new Error(t("starterCards.needsConversation"));
    savingStarterDraft.value = true;
    try {
      const iconParts = await snapshotComposerElementIcons(draft.parts, current.value === sid ? citationFavicons : null);
      if (viewClosed.value || current.value !== sid) throw new Error(t("starterCards.needsConversation"));
      const parts = await prepareStarterFileParts(iconParts, files, (file, name, dir) => api.uploadAttachment(sid, file, name, dir));
      if (viewClosed.value || current.value !== sid) throw new Error(t("starterCards.needsConversation"));
      // Assets are copied into the shortcut's own durable scope; the live draft
      // keeps its bytes and is neither sent nor cleared by this save.
      const saved = await api.saveStarterAssets(sid, { parts, input_layout: draft.inputLayout });
      if (viewClosed.value || current.value !== sid) throw new Error(t("starterCards.needsConversation"));
      return { parts: saved.parts, input_layout: saved.input_layout ?? draft.inputLayout, prompt: saved.prompt };
    } finally { savingStarterDraft.value = false; }
  }

  async function loadStarters() {
    // Studio's welcome belongs to the Agent definition — its description as
    // the heading, its starter prompts as cards — not the deployment-wide
    // starter file, so the server fetch is skipped entirely here.
    if (isStudio) {
      const own = studioAgent.value ? studioStarters(studioAgent.value) : null;
      // The account's own assistant's empty page offers the work report
      // among its suggestions (agent/workReport.ts).
      starters.value = own && reportHere({ superAgent: superAgent.value, room: !!currentRoomBrief.value })
        ? { ...own, cards: withReportStarters(own.cards, t) } : own;
      return;
    }
    try {
      const res = await api.starters();
      const s = res.starters;
      starters.value = s && (s.cards?.length || s.followups?.length) ? s : null;
    } catch {
      // Non-fatal: the empty state falls back to its built-in hint.
    }
  }

  // StarterCards' save hook for an Agent's own set. The PATCH replaces the
  // whole definition under a revision lock, so the write refetches first and
  // changes starters alone — description keeps carrying the heading, and a 409
  // surfaces through the caller's ordinary save-failed toast.
  async function saveStudioStarters(cards: StarterCard[]) {
    const fresh = await platformApi.agent(studioAgentId);
    if (JSON.stringify(fresh.starters) !== JSON.stringify(studioAgent.value?.starters)) throw new Error(t("shortcuts.starterConflict"));
    const input: PlatformAgentInput = {
      name: fresh.name,
      description: fresh.description,
      instructions: fresh.instructions,
      model: fresh.model,
      models: fresh.models,
      skills: fresh.skills,
      mcp_servers: fresh.mcp_servers,
      tools: fresh.tools,
      color: fresh.color,
      icon: fresh.icon,
      category: fresh.category,
      // The Agent wire shape has no panel action; studio cards are prompts.
      starters: cards.map((c) => starterToWire({ title: c.title, label: c.label ?? "", icon: c.icon ?? "", prompt: c.prompt ?? "",
        ...(c.parts ? { parts: c.parts } : {}), ...(c.input_layout ? { input_layout: c.input_layout } : {}) })),
      status: fresh.status,
    };
    const updated = await platformApi.update(studioAgentId, input, fresh.revision);
    // The update answers with the definition only; ownership has not changed.
    studioAgent.value = { ...updated, can_edit: fresh.can_edit };
  }

  // A starter card does one of two things, and neither of them is "run something
  // the user did not read". A panel card navigates; a prompt card goes through
  // planIntent, which fills the composer unless the deployment opted into sending.
  async function onStarter(c: StarterCard) {
    if (c.panel) {
      let bookmark;
      try { bookmark = readBookmarks(localStorage).find(card => card.id === `legacy-panel:${c.panel}`); }
      catch (err) { showFlash(t("nativeBrowser.migrationFailed", { message: String(err) })); return; }
      let url = bookmark && !bookmark.needsRepair ? bookmark.url : undefined;
      if (url && c.at) { const target = new URL(url); target.hash = c.at; url = target.href; }
      addHubTab({ id: BROWSER_VIEW_ID, kind: "browser", label: t("agentView.dock.browser"), url, closable: true });
      showFlash(t(url ? "nativeBrowser.bookmarkTakeover" : "nativeBrowser.bookmarkRepairHint"));
      hubAt.value = null;
      activeSheet.value = "hub";
      return;
    }
    if (c.parts?.length) {
      const filled = await fillSavedStarter(c, false);
      if (filled?.allowSend && starters.value?.send && !page.computer?.choice.value) void send();
      return;
    }
    // The server validated this already; re-checking here keeps the composer's
    // one entry point authoritative rather than trusting the wire.
    const plan = planIntent({ text: c.prompt ?? "", send: starters.value?.send });
    if (plan.kind === "rejected") return;
    input.value = plan.text;
    if (plan.kind === "send" && !page.computer?.choice.value) void send();
    else nextTick(() => focusComposer());
  }

  // Reusing a shortcut is a draft action, including during an active run. Keep
  // existing text and leave sending to the composer, even for send-enabled sets.
  async function onShortcutPick(c: StarterCard) {
    if (c.panel) {
      starterDialogOpen.value = false;
      onStarter(c);
      return;
    }
    if (c.parts?.length) {
      if (!await fillSavedStarter(c, true)) return;
      focusAfterStarterPick.value = true;
      starterDialogOpen.value = false;
      return;
    }
    const plan = planIntent({ text: c.prompt ?? "" });
    if (plan.kind === "rejected") return;
    input.value = input.value.trim() ? `${input.value}\n\n${plan.text}` : plan.text;
    focusAfterStarterPick.value = true;
    starterDialogOpen.value = false;
  }

  async function fillSavedStarter(card: StarterCard, append: boolean): Promise<{ allowSend: boolean } | null> {
    const sid = current.value;
    if (!sid || pickingStarter.value || !card.parts?.length) return null;
    const initialDraft = JSON.stringify([input.value, composerParts.value, composerLayout.value]);
    pickingStarter.value = true;
    try {
      const resolved = inputPartsHaveFiles(card.parts)
        ? await api.resolveStarterAssets(sid, { prompt: card.prompt, parts: card.parts, input_layout: card.input_layout })
        : { parts: card.parts, attachments: [] };
      if (viewClosed.value || current.value !== sid) return null;
      const restored = starterCardComposerParts({ ...card, parts: resolved.parts });
      const metadata = new Map(resolved.attachments.map(file => [file.path, file]));
      const keys = new Map<string, string>();
      for (const part of restored) {
        if (part.type !== "file" || !part.path) continue;
        const existing = attachments.value.find(file => file.path === part.path);
        const key = keys.get(part.path) ?? existing?.key ?? composerOccurrenceID();
        keys.set(part.path, key);
        part.key = key;
        const file = metadata.get(part.path);
        part.label = file?.name || part.label;
        composerFileCatalog.set(key, existing ?? { key, name: part.label, kind: file?.kind || kindOfName(part.label), status: "ready", path: part.path });
      }
      const draftChanged = initialDraft !== JSON.stringify([input.value, composerParts.value, composerLayout.value]);
      const keepDraft = append || draftChanged;
      const existingParts = keepDraft ? composerDraftWithToken(composerParts.value, composerToken.value) : [];
      const gap = existingParts.length ? [{ type: "text" as const, text: "\n\n" }] : [];
      // File copies may take a moment: append to the latest draft rather than
      // overwriting typing that happened while the request was in flight.
      if (!keepDraft) input.value = "";
      composerLayout.value = existingParts.length && composerLayout.value === "inline" ? "inline" : card.input_layout ?? "inline";
      updateComposerParts([...existingParts, ...gap, ...restored]);
      void nextTick(focusComposer);
      // An explicit send-enabled welcome card cannot also send text entered
      // while its assets were being copied. Leave that combined draft editable.
      return { allowSend: !draftChanged };
    } catch (err) {
      showFlash(t("starterCards.restoreFailed", { msg: err instanceof Error ? err.message : String(err) }), "error");
      return null;
    } finally { pickingStarter.value = false; }
  }

  function resetStarterDraft() {
    starterDraftSession = null;
    starterDraftFiles = new Map();
  }

  function onStarterDialogClosed() {
    resetStarterDraft();
    // Wait for the dialog's focus trap to release before returning to the draft.
    if (!focusAfterStarterPick.value) return;
    focusAfterStarterPick.value = false;
    focusComposer();
  }

  // A picked chip only fills the composer, never sends: a follow-up sits under an
  // answer the user just read, and a click there is "put this where I can edit
  // it", not "spend a model call". The starters' send flag governs the empty-state
  // cards alone. The handler stays separate so the cards sharing onStarter never
  // count as follow-up picks.
  function onFollowupPick(c: StarterCard) {
    const pick = followupPick.value;
    if (pick) {
      const index = pick.chips.indexOf(c);
      trackFollowup("followup.pick", { source: pick.source, index: index >= 0 ? index : undefined });
    }
    const plan = planIntent({ text: c.prompt ?? "" });
    if (plan.kind === "rejected") return;
    input.value = plan.text;
    nextTick(() => focusComposer());
  }

  return {
    canSaveStarterDraft, openStarterCards, saveCurrentStarterDraft, prepareStarterDraft, loadStarters,
    saveStudioStarters, onStarter, onShortcutPick, resetStarterDraft, onStarterDialogClosed, onFollowupPick, welcomeShown,
  };
}

export type StartersApi = ReturnType<typeof useStarters>;
