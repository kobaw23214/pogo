import { computed, nextTick, onBeforeUnmount, ref, watch } from "vue";
import { scrollMotion } from "@/agent/reducedMotion";
import type { InboxItem } from "@/api/types";
import { invalidateTree } from "@/components/fileTreeStore";
import { applySearchHighlight, findAnchorMessages, firstHighlightRangeIn } from "@/agent/searchHighlight";
import { worklogRevealId } from "@/agent/worklogPrefs";
import { api, sessionExportMarkdownURL } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import { emptyLive } from "@/api/types";
import type { InputLayout, MessageInputPart, SearchBlock, SessionHit, RoomSearchHit, SessionInfo } from "@/api/types";
import { platformApi } from "@/api/platform";
import { STUDIO_LAST_SESSION } from "@/agent/studioContext";
import { resumeKinds, resumePlans } from "@/agent/sessionGroups";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { StudioEntryApi } from "./useStudioEntry";
import type { RailApi } from "./useRail";
import type { SessionListApi } from "./useSessionList";
import type { CatalogsApi } from "./useCatalogs";
import type { ComposerReferencesApi } from "./useComposerReferences";
import type { HubApi } from "./useHub";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "cwd" | "isStudio" | "studioAgentId" | "viewClosed" | "sessions" | "adoptActivity" | "adoptWaiting" | "adoptResuming" | "t" |
    "studioError" | "showFlash" | "current" | "stream" | "scroller" | "stickToBottom" |
    "pendingWorkspace" | "storeKey" | "conversationPath" | "canUse" | "unsupported" | "draftPolicyMode" | "draftModel" |
    "draftPolicyDefault" | "draftPolicyChosen" | "sending" | "inboxChanges" | "inboxErrors" |
    "inboxDrafts" | "discardComposerDrafts"> &
  Pick<RoomApi,
    "startRoomFrom"> &
  Pick<StudioEntryApi,
    "tokenRejected" | "studioEntryLoading" | "initialWebsiteLink" | "studioEntry"> &
  Pick<RailApi,
    "convInner" | "scheduleRailCompute"> &
  Pick<SessionListApi,
    "wsOf" | "pendingRoomLocate" | "doLocateRoom" | "pendingLocate" | "isFoldedAway" | "revealSignal" |
    "sessionQuery"> &
  Pick<CatalogsApi,
    "loadSkills" | "loadMcpMethods"> &
  Pick<ComposerReferencesApi,
    "restoreWithdrawnDrafts" | "focusComposer"> &
  Pick<HubApi,
    "websiteLinkRevealed">;

// Creating, opening, renaming, deleting, exporting and importing sessions; loading the list.
export function useSessions(page: Needs) {
  const {
    cwd, isStudio, studioAgentId, viewClosed, sessions, adoptActivity, adoptWaiting, adoptResuming, t, studioError, showFlash, current,
    stream, scroller, stickToBottom, pendingWorkspace, storeKey, conversationPath, canUse, unsupported,
    draftPolicyMode, draftModel, draftPolicyDefault, draftPolicyChosen, sending, inboxChanges, inboxErrors, inboxDrafts,
    startRoomFrom, tokenRejected, studioEntryLoading, initialWebsiteLink, studioEntry, convInner,
    scheduleRailCompute, wsOf, pendingRoomLocate, doLocateRoom, pendingLocate, isFoldedAway, revealSignal,
    sessionQuery, loadSkills, loadMcpMethods, restoreWithdrawnDrafts, focusComposer, websiteLinkRevealed
  } = page;

  let catalogRequest: AbortController | undefined;
  let latestCatalog: Promise<boolean>;
  onBeforeUnmount(() => catalogRequest?.abort());

  function loadSessions(): Promise<boolean> {
    // A refresh following an edit must see that edit. Earlier callers (including
    // the initial session pick) follow the newer request's result.
    catalogRequest?.abort();
    const request = new AbortController();
    catalogRequest = request;
    latestCatalog = readCatalog(request);
    return latestCatalog;
  }

  async function readCatalog(request: AbortController): Promise<boolean> {
    const timeout = setTimeout(() => request.abort(), 15_000);
    try {
      // A failed Agent-scoped catalog must never fall back to the account list.
      const res = isStudio
        ? await platformApi.sessions(studioAgentId, request.signal)
        : await api.sessions(request.signal);
      if (viewClosed.value) return false;
      if (catalogRequest !== request) return latestCatalog;
      if (request.signal.aborted) throw new Error();
      sessions.value = res.sessions;
      if (res.cwd !== undefined) cwd.value = res.cwd;
      adoptActivity(res.sessions.filter(s => s.busy).map(s => s.id));
      adoptWaiting(res.sessions.filter(s => s.waiting).map(s => s.id));
      adoptResuming(resumePlans(res.sessions), resumeKinds(res.sessions));
      return true;
    } catch (err) {
      if (viewClosed.value) return false;
      if (catalogRequest !== request) return latestCatalog;
      if ((err as { status?: number }).status === 401 || (isDelegatedEmbed && (err as { status?: number }).status === 403)) {
        tokenRejected.value = true;
        return false;
      }
      const detail = request.signal.aborted ? t("uiCoverage.connection.requestTimedOut") : (err as Error).message;
      const message = t("agentView.flash.loadSessionsFailed", { msg: detail });
      if (isStudio && studioEntryLoading.value) studioError.value = message;
      else showFlash(message, "error");
      return false;
    } finally {
      clearTimeout(timeout);
    }
  }

  function locateRoomHit(h: RoomSearchHit) {
    pendingRoomLocate.value = { sid: h.session_id, seq: h.seq };
    if (h.session_id !== current.value) open(h.session_id);
    else void doLocateRoom();
  }

  function locateBlock(h: SessionHit, b: SearchBlock) {
    pendingLocate.value = { sid: h.id, anchor: b.anchor };
    if (h.id !== current.value) {
      open(h.id);
      return;
    }
    void nextTick(doLocate);
  }

  watch(
    () => stream.switching.value,
    (sw) => {
      if (!sw && pendingLocate.value) void nextTick(doLocate);
    },
  );

  function doLocate() {
    const p = pendingLocate.value;
    pendingLocate.value = null;
    if (!p || p.sid !== current.value) return;
    const body = scroller.value;
    if (!body || !convInner.value) return;
    // The same words can appear twice — narrated mid-work and repeated in the
    // conclusion. Walk every match and land on the first one that is actually
    // showing: the text is identical either way, and a folded duplicate reads
    // as "the locate missed" even when it scrolled to the right string.
    let el: HTMLElement | null = null;
    for (const mid of findAnchorMessages(stream.messages.value, p.anchor)) {
      const cand = convInner.value.querySelector<HTMLElement>(`[data-prose-mid="${CSS.escape(mid)}"]`) ??
        convInner.value.querySelector<HTMLElement>(`[data-mid="${CSS.escape(mid)}"]`);
      if (!cand) continue;
      el ??= cand;
      if (!isFoldedAway(cand)) {
        el = cand;
        break;
      }
    }
    // No match at all means the message left the live branch (rewound) — there
    // is nothing to land on.
    if (!el) return;
    // Locating pulls the reader up the page, so the stream must stop dragging
    // them back down: the stick-to-bottom watch would win the next tick.
    stickToBottom.value = false;
    // Only a hidden target needs a local reveal. Searching visible prose leaves
    // the reader's process disclosure choices untouched.
    const wl = el.closest<HTMLElement>(".worklog[data-xid]");
    const concealed = isFoldedAway(el);
    if (concealed && wl) revealSignal(worklogRevealId, wl.dataset.revealId || wl.dataset.xid || "");
    // The event opens the precise thinking/tool group; it does not execute it.
    if (concealed) el.dispatchEvent(new CustomEvent("pogo-reveal-tool", { bubbles: true }));
    const jump = () => {
      // Paint before measuring, so the keyword's own range exists to land on:
      // when the located element is taller than the viewport (a long
      // conclusion), scrolling the element's TOP to the scroller's top leaves
      // the keyword itself below the fold — found, but not on screen. Newly
      // unfolded rows are fresh DOM either way, so the repaint belongs here.
      if (sessionQuery.value.trim()) applySearchHighlight(convInner.value, sessionQuery.value);
      const where = () => {
        const kw = firstHighlightRangeIn(el)?.getBoundingClientRect();
        return (kw ? kw.top : el.getBoundingClientRect().top) - body.getBoundingClientRect().top + body.scrollTop;
      };
      body.scrollTo({ top: Math.max(0, where() - 12), behavior: scrollMotion() });
      scheduleRailCompute();
      // Turns passed on the way that had never been drawn take their real
      // height as they come near (content-visibility), which can move the
      // target after the scroll set off: land on it again where it is now.
      const settle = () => {
        clearTimeout(fallback);
        body.removeEventListener("scrollend", settle);
        if (!el.isConnected) return;
        const top = Math.max(0, where() - 12);
        if (Math.abs(body.scrollTop - top) > 4) body.scrollTop = top;
      };
      body.addEventListener("scrollend", settle, { once: true });
      const fallback = setTimeout(settle, 1500);
    };
    // Activity groups have no completion-time height animation. Wait only for
    // the local reveal to paint before measuring the matching text.
    if (concealed) void nextTick(jump);
    else jump();
  }

  function open(sid: string) {
    if (viewClosed.value) return;
    if (current.value === sid) return;
    // Studio connects only to sessions the bound Agent actually owns: every
    // caller passes an id from the agent-scoped list, and this guard is what
    // keeps a stray id (a stale schedule row, a forged ?c=) from ever
    // reaching the stream.
    if (isStudio && !sessions.value.some((s) => s.id === sid)) return;
    pendingWorkspace.value = null;
    current.value = sid;
    stream.connect(sid);
    if (isStudio) {
      // Remembered per Agent, and the deep link stays honest: /a/{id}?c={sid}.
      localStorage.setItem(storeKey(STUDIO_LAST_SESSION), sid);
      const websiteQuery = initialWebsiteLink.present && !websiteLinkRevealed.value && sid === initialWebsiteLink.sessionId && initialWebsiteLink.serviceId;
      const target = new URL(conversationPath(sid), location.origin);
      if (websiteQuery) target.searchParams.set("web_service", initialWebsiteLink.serviceId!);
      history.replaceState(null, "", target.pathname + target.search);
    }
    stickToBottom.value = true;
    // The rail's dots are measured from the DOM, so they have to wait for the
    // new session's first render.
    void nextTick(scheduleRailCompute);
  }

  // A new session starts as a local draft at the workspace root. The real session
  // is created only after the first question is accepted, so no empty transcript
  // appears just because someone clicked the button. The workspace choice stays explicit.
  const pickerOpen = ref(false);
  // A new conversation is started to say something in it: focus goes to the
  // message box, whichever button started it and with the mouse or a key
  // (ui-details 45). After the workspace picker, once it has let go of focus.
  // Not when the person has gone on to something else in the frame this waits
  // for — focus has left the button that started it, or a key or the pointer
  // was pressed, or another text field has the focus (typed straight into the
  // sidebar's search): the box would take the focus from under them.
  //
  // The same for a conversation picked from the list with the pointer
  // (walkthrough 5): it was picked to say something in it. The box is inert
  // while a conversation switches in, so this waits for it to be on screen.
  function typeInComposer(from?: Element | null) {
    let acted = false;
    const act = () => { acted = true; };
    const listen = typeof window !== "undefined";
    if (listen) {
      window.addEventListener("keydown", act, { capture: true, once: true });
      window.addEventListener("pointerdown", act, { capture: true, once: true });
    }
    const unlisten = () => {
      if (!listen) return;
      window.removeEventListener("keydown", act, true);
      window.removeEventListener("pointerdown", act, true);
    };
    const go = () => {
      unlisten();
      if (viewClosed.value) return;
      const now = typeof document === "undefined" ? null : document.activeElement;
      const elsewhere = !!now && now !== document.body && now.isConnected && !now.closest(".input-card");
      if (acted || (elsewhere && ((from && now !== from) || now.matches("input, textarea, [contenteditable]:not([contenteditable=false])")))) return;
      focusComposer();
    };
    const nextFrame = () => (typeof requestAnimationFrame === "function" ? requestAnimationFrame(go) : go());
    void nextTick(() => {
      if (!stream.switching.value) return nextFrame();
      // A conversation that never arrives is not waited for past a few seconds.
      const giveUp = setTimeout(() => { stop(); unlisten(); }, 4000);
      const stop = watch(() => stream.switching.value, (switching) => {
        if (switching) return;
        clearTimeout(giveUp);
        stop();
        nextFrame();
      });
    });
  }
  function startNewSession() {
    if (!canUse("conversation") || studioEntryLoading.value) return;
    if (!isStudio && canUse("workspaces")) pickerOpen.value = true;
    else {
      const from = typeof document === "undefined" ? null : document.activeElement;
      void createSession().then(() => typeInComposer(from));
    }
  }
  // Shared models and extension libraries are managed in Studio. The dock's
  // Skill sheet only inspects the capabilities selected for this conversation.

  async function onCreateWorkspace(workspace: string) {
    if (!canUse("workspaces")) return unsupported();
    pickerOpen.value = false;
    await createSession(workspace);
    typeInComposer();
  }

  async function createSession(workspace = pendingWorkspace.value ?? "") {
    if (viewClosed.value || !canUse("conversation")) return;
    current.value = null;
    pendingWorkspace.value = workspace;
    draftPolicyMode.value = draftPolicyDefault.value();
    draftPolicyChosen.value = false;
    draftModel.value = null;
    stream.disconnect();
    stream.pendingUser.value = [];
    stream.uploads.value = [];
    stream.apply({ seq: 0, type: "snapshot", ts: Date.now(), snapshot: {
      seq: 0, messages: [], results: {}, live: emptyLive(), run: { active: false },
      policy: { mode: "standard" }, usage: { input: 0, output: 0 }, context_tokens: 0,
    } });
    studioEntry.finishWithoutSession();
    if (isStudio) history.replaceState(null, "", conversationPath());
  }

  async function createSessionForFirstMessage(): Promise<string | null> {
    if (current.value) return current.value;
    const workspace = pendingWorkspace.value;
    if (workspace === null) return null;
    const approvalMode = draftPolicyChosen.value ? draftPolicyMode.value : undefined;
    // The model chosen on the draft (walkthrough 8), else the Agent's default.
    const model = draftModel.value ?? undefined;
    sending.value = true;
    try {
      const sid = isStudio
        ? (await platformApi.createSession(studioAgentId, {
          ...(workspace ? { workspace } : {}),
          ...(approvalMode ? { approvalMode } : {}),
          ...(model ? { model } : {}),
        })).id
        : (await api.createSession(model, workspace, approvalMode)).session_id;
      draftModel.value = null;
      // A mode picked on the draft is the user's choice like any other: it
      // becomes the Agent's default for their next conversation (web/approval.go).
      if (isStudio && approvalMode) void api.setPolicy(sid, approvalMode).catch(() => {});
      if (viewClosed.value || current.value || pendingWorkspace.value !== workspace) return null;
      await loadSessions();
      if (viewClosed.value || current.value || pendingWorkspace.value !== workspace) return null;
      open(sid);
      return sid;
    } catch (err) {
      if ((err as { status?: number }).status === 401 || (isDelegatedEmbed && (err as { status?: number }).status === 403)) {
        tokenRejected.value = true;
        return null;
      }
      showFlash(t("agentView.flash.createFailed", { msg: (err as Error).message }), "error");
      return null;
    } finally {
      sending.value = false;
    }
  }

  async function removeSession(sid: string) {
    // Deleting removes the JSONL transcript, which is the only record of the
    // conversation. There is no undo, so it gets a confirmation naming what goes.
    const row = sessions.value.find((s) => s.id === sid);
    // A group conversation is dissolved: its first conversation goes, and the
    // room with every conversation in it (the members' own Agents' included).
    if (row?.room) {
      deleteTarget.value = { sid: row.room.primary || sid, title: row.title ?? "", room: true, rows: sessions.value.filter((s) => s.room?.id === row.room?.id).map((s) => s.id) };
      return;
    }
    deleteTarget.value = { sid, title: row?.title ?? "" };
  }

  const deleteTarget = ref<{ sid: string; title: string; room?: boolean; rows?: string[] } | null>(null);
  const deleteBusy = ref(false);

  const deleteOpen = computed({
    get: () => deleteTarget.value !== null,
    set: (v: boolean) => {
      if (!v && !deleteBusy.value) deleteTarget.value = null;
    },
  });

  async function confirmDelete() {
    const target = deleteTarget.value;
    if (!target) return;
    deleteBusy.value = true;
    try {
      await api.deleteSession(target.sid);
      // The delete collects the session's unreferenced uploads in the
      // workspace; the tree should not keep showing files that just went away.
      invalidateTree();
      deleteTarget.value = null;
      if (current.value === target.sid || (current.value && target.rows?.includes(current.value))) {
        stream.disconnect();
        current.value = null;
        if (isStudio) {
          // The remembered session just died with the delete; the deep link
          // goes back to the bare Agent URL until the next open() re-arms it.
          localStorage.removeItem(storeKey(STUDIO_LAST_SESSION));
          history.replaceState(null, "", conversationPath());
        }
      }
      page.discardComposerDrafts([target.sid, ...(target.rows ?? [])]);
      await loadSessions();
      // The next one the list shows: never a group conversation.
      const next = sessions.value.find((s) => !s.room);
      if (!current.value && next) open(next.id);
    } catch (err) {
      const e = err as Error & { status?: number };
      showFlash(
        e.status === 409
          ? t("agentView.flash.deleteBusy")
          : t("agentView.flash.deleteFailed", { msg: e.message }),
        "error",
      );
    } finally {
      deleteBusy.value = false;
    }
  }

  // The ⋮ menu per sidebar item. Its button is hover-revealed, so while the menu
  // is open we remember which item it belongs to — otherwise the button would
  // vanish under the cursor the moment the menu opened.
  const menuOpenFor = ref("");

  // Pinning returns its promise: the row moves when the list reloads, and the
  // sidebar puts focus back on it there.
  function onSessionMenu(cmd: string, s: SessionInfo): Promise<void> | void {
    if (cmd === "pin") return pinSession(s);
    else if (cmd === "archive" || cmd === "unarchive") return archiveSession(s, cmd === "archive");
    else if (cmd === "copy") return copySession(s);
    else if (cmd === "rename") renamingId.value = s.id;
    else if (cmd === "export") exportSession(s);
    else if (cmd === "startRoom") startRoomFrom(s);
    else if (cmd === "delete") void removeSession(s.id);
  }

  // Renaming happens in the row itself (board 07): Enter keeps the new name,
  // Esc or leaving an unchanged or empty field keeps the old one.
  const renamingId = ref("");
  async function commitRename(s: SessionInfo, value: string) {
    if (renamingId.value !== s.id) return;
    renamingId.value = "";
    const name = value.trim();
    if (!name || name === s.title) return;
    try {
      await api.updateSession(s.id, { title: name });
      await loadSessions();
    } catch (err) {
      showFlash(t("agentView.flash.renameFailed", { msg: (err as Error).message }), "error");
    }
  }

  async function pinSession(s: SessionInfo) {
    if (isDelegatedEmbed) return unsupported();
    try {
      await api.updateSession(s.id, { pinned: !s.pinned });
      await loadSessions();
    } catch (err) {
      showFlash(t("agentView.flash.pinFailed", { msg: (err as Error).message }), "error");
    }
  }

  // The archive (parity 10): a finished conversation is put away, its row
  // leaves the list for 已归档 at the list's end, and nothing else about it
  // changes. The note says where it went.
  async function archiveSession(s: SessionInfo, archived: boolean) {
    if (isDelegatedEmbed) return unsupported();
    try {
      await api.updateSession(s.id, { archived });
      await loadSessions();
      showFlash(t(archived ? "agentView.sidebar.archivedNote" : "agentView.sidebar.unarchivedNote"));
    } catch (err) {
      showFlash(t("agentView.sidebar.archiveFailed", { msg: (err as Error).message }), "error");
    }
  }

  // A copy of a conversation (the sidebar's "复制到新会话"): a new one of the
  // same Agent holding this one's history, which opens at once to go on in.
  async function copySession(s: SessionInfo) {
    if (isDelegatedEmbed) return unsupported();
    try {
      const { id } = await api.copySession(s.id, t("agentView.sidebar.copyTitle", { title: s.title || t("agentView.sidebar.emptySession") }));
      await loadSessions();
      open(id);
      showFlash(t("agentView.sidebar.copiedNote"));
    } catch (err) {
      showFlash(t("agentView.sidebar.copyFailed", { msg: (err as Error).message }), "error");
    }
  }

  // ── Session import/export ──────────────────────────────────────────────────
  // Export is the ⋮ menu's "导出会话": the server renders the whole live branch
  // (envelope, every message with its blocks, per-turn stats, totals) as one
  // Markdown document. A plain anchor click is enough — the endpoint answers
  // with Content-Disposition: attachment so the browser saves instead of
  // navigating, and the token rides the query the way every other download
  // URL in the app does. Import below is the way back.
  function exportSession(s: SessionInfo) {
    if (isDelegatedEmbed) return unsupported();
    const a = document.createElement("a");
    a.href = sessionExportMarkdownURL(s.id);
    a.download = "";
    document.body.appendChild(a);
    a.click();
    a.remove();
  }

  // Import is the group header's other hover button: pick the file a previous
  // "导出会话" produced and the conversation comes back as a NEW session inside
  // that project — the original file is never touched. The Markdown reading
  // copy is the format the ⋮ menu hands out, so it is the default; a ".json"
  // portable backup takes the verbatim-records path instead.
  const importInput = ref<HTMLInputElement | null>(null);
  // The project the picker was opened for, root-relative ("" = the root):
  // settled at click time because the file dialog outlives the hover.
  const importWorkspace = ref("");

  function importSession() {
    // Import creates an account-wide session, which no Agent can own — Studio's
    // answer to "bring a transcript in" is therefore "not here", same as the
    // delegated embed's. It lands in the workspace of the conversation on screen.
    if (isDelegatedEmbed || isStudio) return unsupported();
    const s = sessions.value.find((x) => x.id === current.value);
    importWorkspace.value = s ? wsOf(s) : "";
    importInput.value?.click();
  }

  async function onImportFile(ev: Event) {
    if (isDelegatedEmbed || isStudio) return unsupported();
    const input = ev.target as HTMLInputElement;
    const file = input.files?.[0];
    input.value = ""; // picking the same file twice must fire "change" again
    if (!file) return;
    try {
      const text = await file.text();
      const res = file.name.toLowerCase().endsWith(".json")
        ? await api.importSessions(text)
        : await api.importSessionMarkdown(text, importWorkspace.value);
      await loadSessions();
      if (res.session_ids.length > 0) open(res.session_ids[0].id);
      showFlash(t("agentView.flash.imported", { n: res.imported }));
      if (res.skipped?.length) {
        showFlash(t("agentView.flash.importSkipped", { n: res.skipped.length }));
      }
    } catch (err) {
      if ((err as { status?: number }).status === 401 || (isDelegatedEmbed && (err as { status?: number }).status === 403)) {
        tokenRejected.value = true;
        return;
      }
      showFlash(t("agentView.flash.importFailed", { msg: (err as Error).message }), "error");
    }
  }

  // Reload the conversation's effective catalog after imports or configuration changes.
  function onSkillsChanged(event?: Event) {
    const agentId = (event as CustomEvent<{ agentId?: string }> | undefined)?.detail?.agentId;
    if (agentId && agentId !== studioAgentId) return;
    void loadSkills();
    void loadMcpMethods();
  }

  async function changeInbox(item: InboxItem, action: "steer" | "edit" | "withdraw", text?: string, parts?: MessageInputPart[], layout?: InputLayout) {
    const sid = current.value;
    if (!sid || isDelegatedEmbed || inboxChanges.value.includes(item.id)) return;
    inboxChanges.value = [...inboxChanges.value, item.id];
    inboxErrors.value = { ...inboxErrors.value, [item.id]: "" };
    if (action === "withdraw") inboxDrafts.withdrawing(sid, item);
    try {
      const receipt = action === "steer" ? await api.inboxSteer(sid, item)
        : action === "edit" ? await api.inboxEdit(sid, item, text ?? "", parts, layout)
        : await api.inboxWithdraw(sid, item);
      if (current.value !== sid) return;
      stream.acceptInboxItem(receipt.item);
      if (action === "withdraw") {
        restoreWithdrawnDrafts();
        await nextTick(); focusComposer();
      }
    } catch (error) {
      if (current.value !== sid) return;
      inboxErrors.value = { ...inboxErrors.value, [item.id]: t("conversationInbox.failed", { message: (error as Error).message }) };
      // Another tab may have edited or delivered the item already. Reconcile
      // without replacing live messages or accepting an older receipt.
      try {
        const fresh = await api.session(sid);
        if (current.value === sid) for (const entry of fresh.snapshot.inbox ?? []) stream.acceptInboxItem(entry);
      } catch { /* Keep the actionable error and the last known pending item. */ }
      if (current.value === sid) {
        restoreWithdrawnDrafts();
        if (action !== "withdraw" || !stream.inbox.value.some(entry => entry.id === item.id && entry.status === "withdrawn")) {
          showFlash(t("conversationInbox.failed", { message: (error as Error).message }), "error");
        }
      }
    } finally {
      if (current.value === sid) inboxChanges.value = inboxChanges.value.filter(id => id !== item.id);
    }
  }

  return {
    loadSessions, locateRoomHit, locateBlock, open, typeInComposer, pickerOpen, startNewSession, onCreateWorkspace,
    createSession, createSessionForFirstMessage, deleteTarget, deleteBusy, deleteOpen, confirmDelete,
    menuOpenFor, onSessionMenu, renamingId, commitRename, importInput, importSession, onImportFile, onSkillsChanged, changeInbox,
  };
}

export type SessionsApi = ReturnType<typeof useSessions>;
