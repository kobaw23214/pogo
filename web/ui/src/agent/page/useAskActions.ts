import { computed, nextTick, provide, ref, watch } from "vue";
import { composerDisplayText } from "@/agent/composerParts";
import { blocksComposerParts } from "@/agent/orderedInput";
import { canonicalUserSkillText, typedUserText } from "@/agent/composerTokens";
import { parseReportRequest } from "@/agent/workReport";
import type { ImageDescribe } from "@/agent/useAgentStream";
import { firstWords, type Exchange } from "@/agent/exchanges";
import { invalidateIndex, invalidateTree } from "@/components/fileTreeStore";
import { bumpWorkspaceChanges } from "@/components/changesStore";
import { confirmAction, toast } from "@/components/base";
import { redoTurnFilesKey, rewindTurnFilesKey } from "@/agent/turnResults";
import { formatRelativeTime } from "@/agent/timeText";
import { api } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import type { Block, InputLayout, LocalSend } from "@/api/types";
import type { PageStateApi } from "./usePageState";
import type { ComposerReferencesApi } from "./useComposerReferences";
import type { FilePreviewApi } from "./useFilePreview";
import type { SessionsApi } from "./useSessions";
import type { ReferenceInsertionApi } from "./useReferenceInsertion";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "locale" | "liveExchangeId" | "liveDescribes" | "copiedAsk" | "showFlash" | "t" | "input" |
    "tokenPickerQuery" | "unsupported" | "current" | "busy" | "stream" | "compacting"> &
  Pick<ComposerReferencesApi,
    "focusComposer"> &
  Pick<FilePreviewApi,
    "attachRewindDrafts"> &
  Pick<SessionsApi,
    "loadSessions"> &
  Pick<ReferenceInsertionApi,
    "restoreOrderedDraft">;

// Actions on a sent message: copy, edit, and rewind to it.
export function useAskActions(page: Needs) {
  const {
    locale, liveExchangeId, liveDescribes, copiedAsk, showFlash, t, input, tokenPickerQuery, unsupported,
    current, busy, stream, compacting, focusComposer, attachRewindDrafts, loadSessions, restoreOrderedDraft
  } = page;

  // fmtTime renders a message's send time the way every moment is written here
  // (agent/timeText.ts): 刚刚 / 5 分钟前 / 今天 18:05 / 昨天 18:05 / 11 月 12 日.
  // The date takes over once the day has passed — a bare HH:mm says nothing once
  // the transcript outlives the day it was written on.
  function fmtTime(ts: number) {
    return formatRelativeTime(ts, Date.now(), locale.value);
  }

  // Describe entries for one exchange's work area: the stream's live list while
  // it has any, else the user message's settled image alts. The live list wins
  // mid-run because it alone carries the running/failed states; the alts are the
  // settled record — and the only one a refresh has, since the snapshot rebuilds
  // them from the transcript/fold while describes reset with the stream. The
  // step belongs to the work log region — it was the run's job, not part of the
  // question.
  function exchangeDescribes(ex: Exchange): ImageDescribe[] {
    const live = ex.id === liveExchangeId.value ? liveDescribes.value : [];
    if (live.length) return live;
    const alts = ex.user?.imageAlts;
    if (!alts) return [];
    return Object.entries(alts).map(([ref, text]) => ({
      ref,
      name: ref.split("/").pop() || ref,
      status: "done" as const,
      startedAt: 0,
      text,
    }));
  }
  let copiedTimer: ReturnType<typeof setTimeout> | undefined;

  async function copyAsk(id: string, text: string, blocks?: Block[]) {
    try {
      const editable = blocks?.map(block => block.type === "text" && !block.input_element ? { ...block, text: typedUserText(block.text) } : block);
      await navigator.clipboard.writeText(editable ? composerDisplayText(blocksComposerParts(editable)) : typedUserText(text));
      copiedAsk.value = id;
      clearTimeout(copiedTimer);
      copiedTimer = setTimeout(() => (copiedAsk.value = null), 1500);
    } catch {
      showFlash(t("agentView.flash.copyFailed"), "error");
    }
  }

  // Edit refills the composer and focuses it; what happens next is the user's
  // call, same rule as the read-continuation buttons.
  function editAsk(text: string) {
    input.value = typedUserText(text);
    tokenPickerQuery.value = null;
    nextTick(() => focusComposer());
  }

  // Going back to a message (board 20): the transcript forks away from it —
  // the message itself and everything after it leaves the branch — and the
  // withdrawn text lands back in the composer for a resend. It is asked in a
  // small box beside the button (RewindConfirm), which says how many turns go
  // and which files come back, and offers to leave the files as they are. A
  // file can only come back when the message's checkpoint has a non-empty
  // diff, the same rule as Claude Code's rewind menu: no tracked changes, no
  // option. Restoring a turn's files while keeping the conversation is the
  // results card's "还原改动" (board 18).
  type AskItem = {
    id: string;
    text: string;
    images?: string[];
    files?: { path: string; name: string }[];
    orderedContent?: Block[];
    inputLayout?: InputLayout;
    /** Pending while the server does not have it yet: nothing to rewind to. */
    local?: LocalSend;
  };
  const rewindTarget = ref<AskItem | null>(null);
  /** The button that asked: the box sits beside it and focus returns to it. */
  const rewindAnchor = ref<HTMLElement | null>(null);
  const rewindPreview = ref<{
    available: boolean;
    changes: { path: string; status: string; added: number; removed: number }[];
  } | null>(null);
  const rewindRestoreFiles = ref(true);
  const rewindBusy = ref(false);

  const rewindOpen = computed({
    get: () => rewindTarget.value !== null,
    set: (v: boolean) => {
      if (!v && !rewindBusy.value) rewindTarget.value = null;
    },
  });

  // The file option's precondition: a checkpoint exists AND restoring it would
  // change something. An empty diff offers conversation-only, like Claude Code.
  const rewindChanges = computed(() => (rewindPreview.value?.available ? rewindPreview.value.changes : []));

  function rewindAsk(item: AskItem, anchor?: HTMLElement | null) {
    if (isDelegatedEmbed) return unsupported();
    if (!current.value || busy.value || item.local?.pending) return;
    rewindRestoreFiles.value = true;
    rewindPreview.value = null;
    rewindAnchor.value = anchor ?? null;
    rewindTarget.value = item;
    api
      .rewindPreview(current.value, item.id)
      .then((res) => {
        // The box may already target a different message by the time this
        // lands — a late preview must not describe the wrong rewind.
        if (rewindTarget.value?.id === item.id) rewindPreview.value = res;
      })
      .catch(() => {
        // The preview is advisory; conversation-only rewind is always offerable.
        if (rewindTarget.value?.id === item.id) rewindPreview.value = { available: false, changes: [] };
      });
  }

  // rewindDraftItems flattens the withdrawn message's attachments into the
  // path list attachRewindDrafts restores from. No bytes move anywhere: the
  // rewind leaves the uploads on disk (they are message-bound, not workspace
  // state; the session's own delete cleans them), so the chips keep their
  // workspace paths and a re-send uploads nothing.
  function rewindDraftItems(target: {
    images?: string[];
    files?: { path: string; name: string }[];
  }): { path: string; name: string }[] {
    return [
      ...(target.images ?? []).map((ref) => ({ path: ref, name: ref.split("/").pop() || ref })),
      ...(target.files ?? []),
    ];
  }

  // "从这里往后整理" and "整理到这里为止" (docs/compact-at.md): the box that
  // asks about going back offers them, and a box of its own, at the same
  // button, asks what the summary should keep. Nothing on the page goes; the
  // line the compaction leaves arrives on the stream like any other's.
  const summarizeTarget = ref<{ item: AskItem; scope: "from" | "upto" } | null>(null);
  const summarizeKeep = ref("");
  const summarizeBusy = ref(false);
  function summarizeAsk(scope: "from" | "upto") {
    const item = rewindTarget.value;
    if (!item || rewindBusy.value || compacting.value) return;
    rewindTarget.value = null;
    summarizeKeep.value = "";
    summarizeTarget.value = { item, scope };
  }
  function cancelSummarize() {
    if (!summarizeBusy.value) summarizeTarget.value = null;
  }
  // The box belongs to the conversation it was opened in.
  watch(current, () => { if (!summarizeBusy.value) summarizeTarget.value = null; });
  async function confirmSummarize() {
    const target = summarizeTarget.value;
    const sid = current.value;
    if (!target || !sid || summarizeBusy.value || compacting.value) return;
    summarizeBusy.value = true;
    // The summarising call is a compaction like "现在压缩": the page's other
    // ways of starting one wait for it, and "正在压缩上下文" is drawn from the
    // stream, at the foot of the conversation, while the box's button turns.
    compacting.value = true;
    try {
      const res = await api.compactAt(sid, target.item.id, target.scope, summarizeKeep.value);
      summarizeTarget.value = null;
      if (current.value !== sid) return;
      rewindAnchor.value?.focus();
      // The line it leaves may be a long way from the message the person is
      // at ("from here" leaves it where the part ends), so the result is said
      // once here too, in the line's own words; a screen reader hears this.
      const start = firstWords(target.item.text);
      showFlash(target.scope === "upto"
        ? t("agentView.compact.result", { before: res.before })
        : start ? t("askActions.summarizedFrom", { start }) : t("askActions.summarizedFromPlain"));
    } catch (err) {
      const e = err as Error & { status?: number; code?: string };
      // What the server could not do for a reason the person can act on is
      // said as that reason; the box closes, since asking again would get the
      // same answer.
      const known = e.status === 409 ? "summarizeBusy"
        : e.code === "already_summarized" ? "summarizeAlready"
        : e.code === "nothing_to_compact" || e.code === "not_a_turn" ? "summarizeNothing"
        : e.code === "not_smaller" ? "summarizeNotSmaller"
        : "";
      if (known) {
        showFlash(t(`askActions.${known}`), e.status === 409 ? "error" : "info");
        summarizeTarget.value = null;
      } else {
        showFlash(t("askActions.summarizeFailed", { msg: e.message }), "error");
      }
    } finally {
      summarizeBusy.value = false;
      compacting.value = false;
    }
  }

  function rewindError(err: unknown, key: string) {
    const e = err as Error & { status?: number };
    showFlash(e.status === 409 ? t("agentView.flash.rewindBusy") : t(key, { msg: e.message }), "error");
  }

  async function confirmRewind() {
    const target = rewindTarget.value;
    const sid = current.value;
    if (!target || !sid) return;
    // With nothing to restore there is no file work; a stale preview must not ask for it.
    const wantsFiles = rewindRestoreFiles.value && rewindChanges.value.length > 0;
    rewindBusy.value = true;
    try {
      const draft = rewindDraftItems(target);
      await api.rewind(sid, target.id, wantsFiles ? "both" : "chat");
      if (current.value !== sid) return;
      rewindTarget.value = null;
      // open() early-returns on an unchanged sid, so the reload goes straight
      // through the stream: the snapshot that lands is the rewound branch.
      stream.connect(sid);
      // The sidebar's count and title follow the live branch; the file tree
      // follows the restored workspace.
      await loadSessions();
      if (current.value !== sid) return;
      // An open preview reads its file again too (first-use list #17).
      if (wantsFiles) { invalidateTree(); invalidateIndex(); bumpWorkspaceChanges(); }
      if (target.orderedContent) restoreOrderedDraft(target.orderedContent, target.inputLayout);
      else {
        if (draft.length) attachRewindDrafts(draft);
        editAsk(target.text);
      }
    } catch (err) {
      rewindError(err, "agentView.flash.rewindFailed");
    } finally {
      rewindBusy.value = false;
    }
  }

  // "撤销这一轮的改动" under an answer (board 18): the files the card lists go
  // back to how they were before the turn's message, and the conversation
  // stays. It asks first — in the words the side panel's own undo uses — and
  // can be put back once until the next turn (walkthrough 19).
  const undoingTurnFiles = ref(false);
  async function undoTurnFiles(userMessageId: string, paths: string[], options: { sessionId: string; singleFile?: boolean }): Promise<boolean> {
    const sid = current.value;
    const files = paths.length;
    if (!sid || !files || options.sessionId !== sid || undoingTurnFiles.value) return false;
    const sure = await confirmAction({
      title: options.singleFile ? t("turnResults.undoFileTitle", { path: paths[0] }) : t("files.undoTitle"),
      body: t("files.undoBody", { n: files }, files),
      confirm: t("files.undoConfirm"), cancel: t("common.cancel"), danger: true,
    });
    if (!sure || current.value !== sid || undoingTurnFiles.value) return false;
    undoingTurnFiles.value = true;
    try {
      await api.rewind(sid, userMessageId, options.singleFile ? "turn-file" : "turn", paths);
      invalidateTree(); invalidateIndex(); bumpWorkspaceChanges();
      toast(t(options.singleFile ? "turnResults.fileRestored" : "files.undone"));
      return true;
    } catch (error) {
      // 409: a run is in flight. 422: no checkpoint was kept for that point.
      const status = (error as { status?: number } | null)?.status ?? 0;
      const reason = error instanceof Error ? error.message : String(error);
      toast((error as { code?: string } | null)?.code === "turn_file_changed" ? t("turnResults.changedLater") : status === 409 ? t("files.undoBusy") : status === 422 ? t("files.undoUnavailable") : t("files.undoFailed", { reason }), { tone: "error" });
      return false;
    } finally {
      undoingTurnFiles.value = false;
    }
  }
  provide(rewindTurnFilesKey, undoTurnFiles);

  // "恢复" next to "已撤销" (walkthrough 19): the files as they were just
  // before the undo. No question first — it takes back the person's own last
  // step, and the server refuses it once a turn has started since.
  async function redoTurnFiles(userMessageId: string, sessionId: string): Promise<boolean> {
    const sid = current.value;
    if (!sid || sessionId !== sid || undoingTurnFiles.value) return false;
    undoingTurnFiles.value = true;
    try {
      await api.rewind(sid, userMessageId, "redo");
      invalidateTree(); invalidateIndex(); bumpWorkspaceChanges();
      toast(t("files.redone"));
      return true;
    } catch (error) {
      // 409: a run is in flight. 422: nothing left to put back.
      const status = (error as { status?: number } | null)?.status ?? 0;
      const reason = error instanceof Error ? error.message : String(error);
      toast((error as { code?: string } | null)?.code === "turn_file_changed" ? t("turnResults.changedLater") : status === 409 ? t("files.redoBusy") : status === 422 ? t("files.redoUnavailable") : t("files.redoFailed", { reason }), { tone: "error" });
      return false;
    } finally {
      undoingTurnFiles.value = false;
    }
  }
  provide(redoTurnFilesKey, redoTurnFiles);

  // Editing a message where it stands (board 20). Text is edited in the
  // bubble; a message that carries attachments, a picked element, a shortcut,
  // an Office file, a tool or a room's context goes back to the composer instead, where those
  // can be edited too. (Every message the composer sends records its layout,
  // so ordered content alone does not mean there is more than text.)
  const editingAskId = ref<string | null>(null);
  const editSending = ref(false);
  function editsInPlace(item: AskItem) {
    if (item.images?.length || item.files?.length) return false;
    return (item.orderedContent ?? []).every(block => block.type === "text" &&
      !block.input_element && !block.input_shortcut && !block.input_office && !block.input_mcp && !block.input_room_events);
  }
  /** The text the box starts with: what was typed, a skill written the way it is typed. */
  function editDraft(item: AskItem) {
    return canonicalUserSkillText(item.text);
  }
  function startEdit(item: AskItem) {
    if (isDelegatedEmbed) return unsupported();
    // A /report request is changed in the box, as its card and words: sent
    // from there, its days are written out again (agent/workReport.ts).
    if (parseReportRequest(item.text)) return editAsk(item.text);
    if (!editsInPlace(item) || !current.value || busy.value || item.local?.pending) {
      return item.orderedContent ? restoreOrderedDraft(item.orderedContent, item.inputLayout) : editAsk(item.text);
    }
    rewindTarget.value = null;
    editingAskId.value = item.id;
  }
  function cancelEdit() {
    if (!editSending.value) editingAskId.value = null;
  }

  /** Replace a message and everything after it with `text`, sent in its place. */
  async function resend(item: AskItem, text: string, failedKey: string): Promise<boolean> {
    const sid = current.value;
    if (!sid || busy.value || editSending.value) return false;
    editSending.value = true;
    try {
      await api.rewind(sid, item.id, "chat");
      stream.connect(sid);
      await api.send(sid, text);
      void loadSessions();
      return true;
    } catch (err) {
      rewindError(err, failedKey);
      return false;
    } finally {
      editSending.value = false;
    }
  }
  async function sendEdit(item: AskItem, text: string) {
    if (await resend(item, text, "askActions.editFailed")) editingAskId.value = null;
  }
  /** Answer the same question again: the turn and everything after it is replaced. */
  function regenerate(item: AskItem) {
    if (isDelegatedEmbed) return unsupported();
    if (!editsInPlace(item)) return;
    void resend(item, canonicalUserSkillText(item.text), "askActions.regenerateFailed");
  }

  return {
    fmtTime, exchangeDescribes, copyAsk, editAsk, rewindTarget, rewindAnchor, rewindPreview, rewindRestoreFiles,
    rewindBusy, rewindOpen, rewindChanges, rewindAsk, confirmRewind,
    summarizeTarget, summarizeKeep, summarizeBusy, summarizeAsk, cancelSummarize, confirmSummarize,
    editingAskId, editSending, editsInPlace, editDraft, startEdit, cancelEdit, sendEdit, regenerate,
  };
}

export type AskActionsApi = ReturnType<typeof useAskActions>;
