<script setup lang="ts">
import { PgButton, PgIconButton, type PgMenuEntry } from "@/components/base";
import { useMediaQuery } from "@vueuse/core";
import { vTip } from "@/components/base/tip";
import { vToolbar } from "@/a11y/toolbar";
import { computed, nextTick, onMounted, ref, watch } from "vue";
import { rememberPeekClosed } from "./peekFocus";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { AssistantWorkflowAction } from "@/api/platform";
import type { Block, ConversationPolicyMode, InboxItem, InputLayout, Message, MessageInputPart, RoomRole } from "@/api/types";
import { bubblesNotYetShown, createInboxDraftLedger, inboxId, mergeInboxItem, pendingInboxItems, queueOutsideConversation } from "@/agent/conversationInbox";
import { useFileDropZone } from "@/agent/fileDropZone";
import { shortcutText } from "@/agent/keyboardShortcuts";
import { composerInputParts, inputPartsBlocks } from "@/agent/orderedInput";
import { useTextareaAutosize } from "@/agent/textareaAutosize";
import { composerTypedText, fileComposerPart, normalizeComposerParts, replaceComposerTypedText, type ComposerPart, type ComposerShortcutPart } from "@/agent/composerParts";
import { usePeekAttachments } from "@/agent/usePeekAttachments";
import { usePeekComposerSettings } from "@/agent/usePeekComposerSettings";
import { submitQuestionAnswer, type QuestionAnswer } from "@/agent/sessionQuestion";
import { noteAssistantWorkChanged } from "@/agent/assistantStatus";
import type { WorkspaceFileScope } from "@/agent/workspaceFileNavigation";
import { ChevronLeft, ComposerLayout, Send, Stop } from "@/components/icons/lineIcons";
import AttachChip from "../AttachChip.vue";
import ComposerAttachMenu from "../ComposerAttachMenu.vue";
import ConversationInbox from "../ConversationInbox.vue";
import InlineComposer from "../InlineComposer.vue";
import ModelPicker from "../ModelPicker.vue";
import PolicyPicker from "../PolicyPicker.vue";
import TaskSessionResult from "../TaskSessionResult.vue";
import ShortcutReference from "../ShortcutReference.vue";
import UserInputBar from "../UserInputBar.vue";
import AssistantDriverBar from "./AssistantDriverBar.vue";
import AssistantWorkflowActions from "./AssistantWorkflowActions.vue";
import PeekContextMeter from "./PeekContextMeter.vue";

// A session seen from the assistant window (docs/assistant-mode-p0.md, step
// two; ui-details 28): its live course on the right of the assistant
// conversation, without leaving assistant mode. One row on top — back, the
// session's name, "Open in sessions" — then the conversation, then one input
// with a sentence under it saying what writing there means: what you send is
// yours, so you follow that session until its run ends.
// room/me: a group conversation, drawn as the session page draws one.
const props = defineProps<{ agentId: string; sessionId: string; title: string; room?: boolean; roomRole?: RoomRole; me?: string; agentName?: string; htmlPreviewScope?: WorkspaceFileScope | null; workflowActionsForTurn?: (sessionId: string, idleTurn?: string) => AssistantWorkflowAction[] }>();
const emit = defineEmits<{ close: []; expand: [sessionId: string] }>();
const { t } = useI18n();
const view = ref<InstanceType<typeof TaskSessionResult> | null>(null);
const questionBar = ref<InstanceType<typeof UserInputBar> | null>(null);
const composerParts = ref<ComposerPart[]>([]);
const layout = ref<InputLayout>("top");
const draft = computed({
  get: () => composerTypedText(composerParts.value),
  set: (text: string) => { composerParts.value = replaceComposerTypedText(composerParts.value, text); },
});
const sending = ref(false);
const failed = ref(false);
const resuming = ref(false);
const input = ref<HTMLTextAreaElement | null>(null);
const inlineEditor = ref<InstanceType<typeof InlineComposer> | null>(null);
const composing = ref(false);
const compact = useMediaQuery("(max-width: 599px)");
useTextareaAutosize(input, () => [draft.value, compact.value]);
// The sentence under the input describes it; one peek is on screen at a time.
const hintId = computed(() => `ap-hint-${props.sessionId}`);
const active = computed(() => !!view.value?.active);
const stopping = computed(() => !!view.value?.stopping);
const sendKeys = shortcutText("send");
const roomViewer = computed(() => !!props.room && (!props.roomRole || props.roomRole === "viewer"));
const allowSettings = computed(() => !props.room || props.roomRole === "owner");
const decisionSession = computed(() => !roomViewer.value && view.value?.canDecide && view.value.verifiedSession === props.sessionId ? props.sessionId : null);
const questionPending = ref<Record<string, boolean>>({});
const questionErrors = ref<Record<string, string>>({});
const settledRevisions = ref<Record<string, number>>({});
const questions = computed(() => decisionSession.value
  ? (view.value?.snapshot?.live?.pending_user_inputs ?? []).filter(q => settledRevisions.value[q.request_id] !== q.revision)
  : []);
const workflowActions = computed(() => {
  const sid = decisionSession.value, worker = view.value;
  if (!sid || !worker) return [];
  const idle = !active.value && !sending.value && !resuming.value && !questions.value.length && !worker.snapshot?.live?.pending_gates?.length;
  return props.workflowActionsForTurn?.(sid, idle ? worker.latestTurn : undefined) ?? [];
});

async function answerQuestion(event: QuestionAnswer) {
  const sid = decisionSession.value, agentId = props.agentId, version = sessionVersion;
  if (!sid || questionPending.value[event.requestId] || !questions.value.some(q => q.request_id === event.requestId && q.revision === event.revision)) return;
  questionPending.value[event.requestId] = true;
  delete questionErrors.value[event.requestId];
  try {
    await submitQuestionAnswer(sid, event);
    if (version === sessionVersion) settledRevisions.value[event.requestId] = event.revision;
  } catch (error) {
    if (version !== sessionVersion) return;
    const status = (error as { status?: number })?.status;
    if (status === 404 || status === 409) {
      // It expired, changed revision or was answered in another view.
      settledRevisions.value[event.requestId] = event.revision;
    } else {
      questionErrors.value[event.requestId] = t("userInput.failed", { msg: error instanceof Error ? error.message : String(error) });
    }
  } finally {
    if (version === sessionVersion) delete questionPending.value[event.requestId];
    noteAssistantWorkChanged(agentId);
  }
}

function focusQuestion(event: KeyboardEvent) {
  const target = event.target as HTMLElement | null;
  if ((target === input.value || target?.isContentEditable) && questionBar.value?.focus()) event.preventDefault();
}
const { models, model, modelLocked, policy, policyLocked, settingsError, switchModel, pickPolicy } = usePeekComposerSettings(
  () => ({ agentId: props.agentId, sessionId: props.sessionId, allowChanges: allowSettings.value }),
  () => view.value,
);

function insertParts(parts: ComposerPart[]) {
  if (roomViewer.value) return;
  if (layout.value === "inline" && inlineEditor.value) inlineEditor.value.insertParts(parts);
  else composerParts.value = normalizeComposerParts([...composerParts.value, ...parts]);
}

const {
  attachments, sendableAttachments, preparing, attachInput, folderInput, attachAccept, attachFilesDescription, attachmentNotice,
  pickAttach, onFilesPicked, onFolderPicked, attachFiles, onPaste, onDrop, folderChipTitle, removeAttachment, upload, clear, restoreQueued,
} = usePeekAttachments({
  session: () => props.sessionId,
  enabled: () => !roomViewer.value,
  t,
  onAdd: chips => insertParts(chips.map(chip => fileComposerPart({ key: chip.key, label: chip.name, status: chip.status, error: chip.error }))),
});
void [attachInput, folderInput];

watch(() => attachments.value.map(chip => ({ key: chip.key, label: chip.name, status: chip.status, error: chip.error })), chips => {
  const metadata = new Map(chips.map(chip => [chip.key, chip]));
  composerParts.value = composerParts.value.flatMap<ComposerPart>(part => {
    if (part.type !== "file") return [part];
    const chip = metadata.get(part.key);
    return chip ? [{ ...part, ...chip }] : [];
  });
});

function updateInlineParts(next: ComposerPart[]) {
  // Only files selected for this session can resolve to an upload.
  const known = new Set(attachments.value.map(chip => chip.key));
  composerParts.value = normalizeComposerParts(next.filter(part => part.type !== "file" || known.has(part.key)));
  const kept = new Set(composerParts.value.flatMap(part => part.type === "file" ? [part.key] : []));
  clear([...known].filter(key => !kept.has(key)));
}

const shortcuts = computed(() => composerParts.value.filter((part): part is ComposerShortcutPart => part.type === "shortcut"));
const hasDraft = computed(() => !!draft.value.trim() || composerParts.value.some(part => part.type !== "text" && part.type !== "file") || sendableAttachments.value.length > 0);
const sendDisabled = computed(() => roomViewer.value || !hasDraft.value || sending.value || preparing.value);
const layoutTip = computed(() => t(layout.value === "inline" ? "agentView.composer.refsTopDesc" : "agentView.composer.refsInlineDesc"));
const dropZone = useFileDropZone(() => !roomViewer.value);
function onDropped(event: DragEvent) {
  dropZone.reset();
  if (!event.dataTransfer?.types.includes("Files")) return;
  event.preventDefault();
  void onDrop(event);
}
function attachInlineFiles(files: File[]) {
  dropZone.reset();
  attachFiles(files);
}

const policyModes: readonly ConversationPolicyMode[] = ["plan", "strict", "standard", "auto"];
const compactTools = computed<PgMenuEntry[]>(() => {
  if (!compact.value) return [];
  const items: PgMenuEntry[] = [{ key: "layout", label: t("agentView.composer.refsInline"), description: layoutTip.value, icon: ComposerLayout, checked: layout.value === "inline", disabled: composing.value }];
  if (models.value.length) items.push({ separator: true }, { heading: t("modelPicker.menuLabel") }, ...models.value.map(item => ({ key: `model:${item.id}`, label: item.id, checked: item.id === model.value, disabled: modelLocked.value || !item.configured })));
  if (policy.value) items.push({ separator: true }, { heading: t("policyPicker.menuTitle") }, ...policyModes.map(mode => ({ key: `policy:${mode}`, label: t(`policyPicker.modes.${mode}.label`), checked: mode === policy.value?.mode, disabled: policyLocked.value })));
  return items;
});
function toggleLayout(event?: MouseEvent) {
  if (composing.value) return;
  const button = event?.currentTarget as HTMLButtonElement | undefined;
  const keepButtonFocus = button && document.activeElement === button;
  const selection = input.value ? [input.value.selectionStart, input.value.selectionEnd] as const : null;
  const version = sessionVersion;
  layout.value = layout.value === "top" ? "inline" : "top";
  void nextTick(() => {
    if (version !== sessionVersion) return;
    if (layout.value === "inline" && selection) inlineEditor.value?.setTextSelection(...selection);
    if (keepButtonFocus) button.focus();
    else if (layout.value === "inline") inlineEditor.value?.focus();
    else input.value?.focus();
  });
}
function onComposerTool(key: string) {
  if (key === "layout") toggleLayout();
  else if (key.startsWith("model:")) void switchModel(key.slice(6));
  else if (key.startsWith("policy:")) void pickPolicy(key.slice(7) as ConversationPolicyMode);
}

// What this peek sent and drew in the session's conversation before the
// session had it; the view leaves each out once the session shows the message
// (TaskSessionResult).
const pendingSends = ref<Message[]>([]);

// The session's queue, shown above the input as on the session page (ui-details
// 46): what was sent while the session worked waits there until the session
// starts on it, and can be said now, edited or withdrawn. The session's copy of
// each item comes with its stream; the answer to a send or a change made here
// can come first, and the later revision wins (mergeInboxItem).
const queueReceipts = ref<InboxItem[]>([]);
const queueChanging = ref<string[]>([]);
const queueErrors = ref<Record<string, string>>({});
const noItems: InboxItem[] = [];
// The queue of the conversation on screen, also while the view's stream
// reconnects (shownSession: it keeps what it showed), and never that of a view
// still showing the previous session for a moment.
const inboxItems = computed(() => {
  const worker = view.value;
  if (!worker || worker.shownSession !== props.sessionId) return noItems;
  const items = worker.snapshot?.inbox ?? noItems;
  return queueReceipts.value.length ? queueReceipts.value.reduce<InboxItem[]>(mergeInboxItem, items) : items;
});
// A bubble whose message went back to the queue (the session stopped before it
// started on it) or was withdrawn is in the queue, not the conversation, as on
// the session page (useAgentStream). With no bubble the view keeps the same
// array, and is not drawn again for every event of the session's stream.
const drawnSends = computed(() => {
  const bubbles = pendingSends.value;
  if (!bubbles.length) return bubbles;
  return bubbles.filter(bubble => {
    const item = inboxItems.value.find(entry => entry.id === bubble.inbox_id);
    return !item || !(item.status === "withdrawn" || item.status === "queued" && item.revision > 1);
  });
});
// Not what the conversation shows already: a bubble drawn here, or the
// session's own copy before its item says delivered.
const queue = computed(() => pendingInboxItems(queueOutsideConversation(inboxItems.value, view.value?.snapshot?.messages ?? [], drawnSends.value)));

// A message withdrawn here goes back in the box once the session says it was
// withdrawn, in the answer to the request or in its stream, as on the session
// page (createInboxDraftLedger, useComposerReferences): an answer lost on the
// way back still brings the words back. Once, whichever says it first; not
// for one the session went on to deliver, nor one withdrawn elsewhere.
const withdrawals = createInboxDraftLedger();
watch(inboxItems, items => {
  for (const item of withdrawals.restoredMessages(props.sessionId, items)) takeBack(item);
});

async function changeQueued(item: InboxItem, action: "steer" | "edit" | "withdraw", text?: string, parts?: MessageInputPart[], inputLayout?: InputLayout) {
  const sid = props.sessionId, version = sessionVersion;
  if (roomViewer.value || queueChanging.value.includes(item.id)) return;
  queueChanging.value = [...queueChanging.value, item.id];
  queueErrors.value = { ...queueErrors.value, [item.id]: "" };
  if (action === "withdraw") withdrawals.withdrawing(sid, item);
  try {
    const receipt = action === "steer" ? await api.inboxSteer(sid, item)
      : action === "edit" ? await api.inboxEdit(sid, item, text ?? "", parts, inputLayout)
      : await api.inboxWithdraw(sid, item);
    if (version !== sessionVersion) return;
    queueReceipts.value = mergeInboxItem(queueReceipts.value, receipt.item);
    // The withdraw button has left with the item: the box has the focus, as
    // on the session page (useSessions).
    if (action === "withdraw") focusBox();
  } catch (error) {
    if (version === sessionVersion) queueErrors.value = { ...queueErrors.value, [item.id]: t("conversationInbox.failed", { message: error instanceof Error ? error.message : String(error) }) };
  } finally {
    if (version === sessionVersion) queueChanging.value = queueChanging.value.filter(id => id !== item.id);
  }
}
// A withdrawn message goes back in the box, after anything typed there since,
// as on the session page (useComposerReferences). Uploaded files already
// belong to this same conversation and need no new upload.
function takeBack(item: InboxItem) {
  const words = item.parts ? restoreQueued(item) : [{ type: "text" as const, text: item.text }];
  if (!words.length) return;
  composerParts.value = normalizeComposerParts([...composerParts.value, ...(composerParts.value.length ? [{ type: "text" as const, text: "\n" }] : []), ...words]);
  if (item.parts) layout.value = item.input_layout ?? "inline";
}
function focusBox() {
  const version = sessionVersion;
  void nextTick(() => {
    if (version !== sessionVersion) return;
    if (layout.value === "inline") inlineEditor.value?.focus();
    else input.value?.focus();
  });
}

let sessionVersion = 0;
watch(() => [props.agentId, props.sessionId], () => {
  ++sessionVersion;
  pendingSends.value = [];
  queueReceipts.value = [];
  queueChanging.value = [];
  queueErrors.value = {};
  questionPending.value = {};
  questionErrors.value = {};
  settledRevisions.value = {};
  composerParts.value = [];
  clear(attachments.value.map(chip => chip.key));
  layout.value = "top";
  composing.value = false;
  dropZone.reset();
  failed.value = sending.value = resuming.value = false;
}, { flush: "sync" });

async function send() {
  if (sendDisabled.value) return;
  const submittedDraft = draft.value;
  const text = submittedDraft.trim();
  const sendableKeys = new Set(sendableAttachments.value.map(chip => chip.key));
  const layoutAtSend = layout.value;
  const partsAtSend = composerParts.value.filter(part => part.type !== "file" || sendableKeys.has(part.key));
  const references = partsAtSend.filter(part => part.type !== "text");
  const fileKeys = [...new Set(references.flatMap(part => part.type === "file" ? [part.key] : []))];
  const sentRefs = new Set(references.map(part => part.id));
  const parts = layoutAtSend === "inline" ? partsAtSend : [...references, ...(text ? [{ type: "text" as const, text }] : [])];
  const sid = props.sessionId, version = sessionVersion, id = inboxId();
  sending.value = true;
  failed.value = false;
  // What was sent leaves the box; anything typed or added since stays.
  const clearSent = () => {
    const unchangedText = draft.value === submittedDraft;
    composerParts.value = composerParts.value.filter(part => part.type === "text" ? !unchangedText : !sentRefs.has(part.id));
    clear(fileKeys);
  };
  // In the session's conversation the moment it is sent, as on the session
  // page (useSend), with the box free: while the session is idle and the one
  // shown here. A working session queues it: it waits in the box until the
  // server has it, then in the queue above the box, as on the session page.
  // A send with files waits in the box too, its chips with it.
  const drawn = !fileKeys.length && !active.value && view.value?.verifiedSession === sid;
  const draw = (content: Block[]) => {
    const shown = view.value?.snapshot?.messages ?? [];
    pendingSends.value = [...bubblesNotYetShown(pendingSends.value, shown),
      { id, role: "user", content, ts: Date.now(), inbox_id: id, origin: "person", ...(layoutAtSend === "inline" ? { input_layout: layoutAtSend } : {}) }];
    clearSent();
    view.value?.followLatest?.();
  };
  const undraw = () => { pendingSends.value = pendingSends.value.filter(bubble => bubble.id !== id); };
  try {
    // Queued like the composer's own sends: it starts now when the session
    // is idle and right after its current run otherwise.
    let receipt: { accepted: boolean; item?: InboxItem } | undefined;
    if (references.length || layoutAtSend === "inline") {
      const paths = fileKeys.length ? await upload(sid, fileKeys) : new Map();
      if (!paths || version !== sessionVersion || roomViewer.value) return;
      const wire = composerInputParts(parts, key => paths.get(key) ?? []);
      if (drawn) draw(inputPartsBlocks(wire));
      receipt = await api.inboxSend(sid, id, text, "queued", undefined, wire, layoutAtSend);
    } else {
      if (drawn) draw([{ type: "text", text }]);
      receipt = await api.inboxSend(sid, id, text, "queued");
    }
    if (version === sessionVersion) {
      if (receipt?.item) queueReceipts.value = mergeInboxItem(queueReceipts.value, receipt.item);
      if (!drawn) { clearSent(); view.value?.followLatest?.(); }
      // Only queued: the session turned out to be working. The message waits
      // in the queue, and the conversation shows it when the session starts on it.
      else if (receipt?.item?.status === "queued" || receipt?.item?.status === "withdrawn") undraw();
    }
  } catch {
    if (version === sessionVersion) {
      if (drawn) {
        // Not accepted: the bubble goes, and the words go back in the box,
        // ahead of anything typed since.
        undraw();
        composerParts.value = normalizeComposerParts([...partsAtSend, ...(composerParts.value.length ? [{ type: "text" as const, text: "\n" }, ...composerParts.value] : [])]);
      }
      failed.value = true;
    }
  } finally {
    if (version === sessionVersion) sending.value = false;
  }
}
// A session that stopped at a step that waited for confirmation when the
// server stopped (end_reason "unconfirmed"): the session page's notice and
// its "继续", which asks again, so the assistant window goes on from there.
const stoppedUnconfirmed = computed(() => !active.value && view.value?.snapshot?.run?.end_reason === "unconfirmed");
async function goOn() {
  const sid = props.sessionId, version = sessionVersion;
  if (roomViewer.value || resuming.value || !view.value?.canDecide) return;
  resuming.value = true;
  failed.value = false;
  try {
    // As the session page sends it (useRunRecovery): the model reads "继续",
    // the mark draws it as "重试了这一轮".
    await api.send(sid, t("runNotice.continuePrompt"), undefined, undefined, undefined, undefined, true);
  } catch {
    if (version === sessionVersion) failed.value = true;
  } finally {
    if (version === sessionVersion) resuming.value = false;
  }
}

function onKey(event: KeyboardEvent) {
  if (event.key !== "Enter" || event.shiftKey || composing.value || event.isComposing || event.keyCode === 229) return;
  event.preventDefault();
  void send();
}
/** Text for this session from elsewhere in the window (a shortcut, a panel's
 * request): it waits in the box for the user to send. */
function insert(text: string) {
  if (roomViewer.value) return;
  const value = text.trim();
  if (!value) return;
  if (layout.value === "inline" && inlineEditor.value) {
    inlineEditor.value.insertText(value);
    return;
  }
  draft.value = draft.value.trim() ? `${draft.value.trimEnd()}\n${value}` : value;
  void nextTick(() => input.value?.focus());
}
/** A shortcut for this session, already prepared for it (AgentView). */
function insertShortcut(part: ComposerShortcutPart) {
  insertParts([part]);
  void nextTick(() => input.value?.focus());
}
function removeShortcut(id: string) {
  composerParts.value = composerParts.value.filter(part => part.type === "text" || part.id !== id);
}
defineExpose({ insert, insertShortcut, decisionSession });

// The panel takes the place of the row that opened it: focus comes here, to
// the way back, rather than falling to the page. Closing sends it back to the
// row (AssistantWorkbench).
const backButton = ref<{ $el?: HTMLElement } | null>(null);
onMounted(() => {
  const active = typeof document === "undefined" ? null : document.activeElement;
  if (!active || active === document.body || !active.isConnected) backButton.value?.$el?.focus({ preventScroll: true });
});
function close() {
  rememberPeekClosed(props.sessionId);
  emit("close");
}
</script>

<template>
  <section class="assistant-peek" :aria-label="title" data-testid="assistant-peek" :data-session-id="sessionId" @keydown.esc="!$event.defaultPrevented && close()">
    <header class="ap-head">
      <PgIconButton ref="backButton" class="ap-back" :label="t('assistantMode.peekClose')" :size="28" tip-placement="bottom" data-testid="assistant-peek-back" @click="close">
        <ChevronLeft width="16" height="16" />
      </PgIconButton>
      <span v-if="room" class="ap-room" data-testid="assistant-peek-room">{{ t("rooms.title") }}</span>
      <h2 class="ap-title" v-tip="title">{{ title }}</h2>
      <PgButton class="ap-full" size="sm" data-testid="assistant-peek-expand" @click="emit('expand', sessionId)">{{ t("assistantMode.peekOpenFull") }}</PgButton>
    </header>
    <TaskSessionResult ref="view" :key="sessionId" class="ap-body" :session-id="sessionId" :agent-id="agentId" :visible="true" conversation peek hide-context-ring :room="room" :me="me" :agent-name="agentName"
      :html-preview-scope="htmlPreviewScope" :room-role="roomRole" :pending="drawnSends" />
    <ConversationInbox class="ap-queue" :items="queue" :working="active" :me="me" :room-role="roomRole" :disabled="sending" :changing="queueChanging" :errors="queueErrors"
      @steer="item => changeQueued(item, 'steer')" @edit="(item, text, parts, inputLayout) => changeQueued(item, 'edit', text, parts, inputLayout)" @withdraw="item => changeQueued(item, 'withdraw')" />
    <div v-if="stoppedUnconfirmed" class="ap-stopped" data-testid="assistant-peek-unconfirmed">
      <span role="status">{{ t("runNotice.reason.unconfirmed") }}</span>
      <PgButton v-if="!roomViewer && view?.canDecide" size="sm" :loading="resuming" data-testid="assistant-peek-go-on" @click="goOn">{{ t("runNotice.continue") }}</PgButton>
    </div>
    <p v-if="roomViewer" class="ap-hint ap-viewer" data-testid="assistant-peek-viewer" role="note">{{ t('rooms.viewerNote') }}</p>
    <AssistantWorkflowActions v-if="workflowActions.length" class="ap-decision" :agent-id="agentId" :actions="workflowActions" />
    <div v-if="questions.length" class="ap-decision">
      <UserInputBar ref="questionBar" :key="sessionId" :requests="questions" :pending="questionPending" :errors="questionErrors" @answer="answerQuestion" @skip="answerQuestion" />
    </div>
    <form v-if="!roomViewer" class="ap-compose" @submit.prevent="send">
      <AssistantDriverBar compact peek :agent-id="agentId" :enabled="true" :session-id="sessionId" />
      <div class="ap-box" :class="{ dropping: dropZone.over.value }" @keydown.shift.tab="focusQuestion" @dragenter="dropZone.onEnter" @dragover="dropZone.onOver" @dragleave="dropZone.onLeave" @drop="onDropped">
        <div v-if="dropZone.over.value" class="ap-drop" aria-hidden="true">{{ dropZone.count.value ? t('attach.drop', { n: dropZone.count.value }, dropZone.count.value) : t('attach.dropAny') }}</div>
        <div v-if="layout === 'top' && attachments.length" class="ap-attachments" data-testid="assistant-peek-attachments">
          <AttachChip v-for="chip in attachments" :key="chip.key" :name="chip.name" :kind="chip.kind" :preview="chip.preview" :status="chip.status"
            :note="chip.note" :count="chip.folder ? (chip.status === 'uploading' ? `${chip.folder.done}/${chip.folder.total}` : String(chip.folder.total)) : undefined"
            :tip="chip.folder ? folderChipTitle(chip) : chip.error || chip.name" removable @remove="removeAttachment(chip.key)" />
        </div>
        <div v-if="layout === 'top' && shortcuts.length" class="ap-shortcuts" data-testid="assistant-peek-shortcuts">
          <span v-for="part in shortcuts" :key="part.id" class="ap-shortcut">
            <ShortcutReference :title="part.title" :content="part.text" :icon="part.icon" :language="part.language" :parts="part.parts" />
            <button type="button" :aria-label="t('shortcuts.removeReference', { title: part.title })" @click="removeShortcut(part.id)">×</button>
          </span>
        </div>
        <InlineComposer v-if="layout === 'inline'" ref="inlineEditor" class="ap-input" :model-value="composerParts" :placeholder="t('agentView.composer.inlinePlaceholder')"
          :aria-label="t('assistantMode.peekPlaceholder')" :aria-describedby="hintId" @update:model-value="updateInlineParts" @submit="send"
          @compositionstart="composing = true" @compositionend="composing = false" @paste-files="attachInlineFiles" @drop-files="attachInlineFiles" />
        <textarea v-else ref="input" v-model="draft" class="ap-input" rows="1" data-testid="assistant-peek-input" :aria-label="t('assistantMode.peekPlaceholder')" :aria-describedby="hintId"
          @compositionstart="composing = true" @compositionend="composing = false" @keydown="onKey" @paste="onPaste" />
        <div class="ap-actions" role="toolbar" :aria-label="t('a11y.composerTools')" v-toolbar>
          <ComposerAttachMenu :extras="compactTools" :label="compact ? t('agentView.composer.addMore') : undefined" :files-description="attachFilesDescription" @pick="pickAttach" @extra="onComposerTool" />
          <template v-if="!compact">
            <ModelPicker :models="models" :current="model" :disabled="modelLocked" @change="switchModel" />
            <PolicyPicker v-if="policy" :mode="policy.mode" :remaining="policy.remaining_turns" :disabled="policyLocked" :rules="false" @change="pickPolicy" />
            <PeekContextMeter :session-id="sessionId" :snapshot="view?.snapshot" :verified-session="view?.verifiedSession" :can-compact="allowSettings && !!view?.canDecide" />
          </template>
          <div class="ap-spacer" />
          <button v-if="!compact" type="button" class="ap-layout" data-testid="assistant-peek-layout" :aria-pressed="layout === 'inline'"
            :aria-label="t('agentView.composer.refsInline')" v-tip="layoutTip" :disabled="composing" @mousedown.prevent @click="toggleLayout">
            <ComposerLayout :width="18" :height="18" />
          </button>
          <button v-if="active && hasDraft" type="submit" class="ap-follow-up" data-testid="assistant-peek-send" :disabled="sendDisabled" v-tip="{ text: t('conversationInbox.later'), shortcut: sendKeys }">
            <span>{{ t("conversationInbox.sendLabel") }}</span><kbd aria-hidden="true">↵</kbd>
          </button>
          <button v-if="active" type="button" class="ap-send stop" data-testid="assistant-peek-stop" :aria-label="t('assistantMode.peekStop')" v-tip="t('assistantMode.peekStop')" :disabled="stopping || !view?.canDecide" @click="view?.stop()">
            <Stop :width="compact ? 16 : 14" :height="compact ? 16 : 14" />
          </button>
          <button v-else type="submit" class="ap-send" :class="{ ready: hasDraft }" data-testid="assistant-peek-send" :aria-label="t('assistantMode.peekSend')" v-tip="{ text: t('assistantMode.peekSend'), shortcut: sendKeys }" :disabled="sendDisabled">
            <Send :width="compact ? 20 : 18" :height="compact ? 20 : 18" />
          </button>
        </div>
        <input ref="attachInput" type="file" :accept="attachAccept" multiple hidden @change="onFilesPicked" />
        <input ref="folderInput" type="file" multiple hidden @change="onFolderPicked" />
      </div>
      <p v-if="settingsError || attachmentNotice" class="ap-hint failed" role="alert">{{ settingsError || attachmentNotice }}</p>
      <p :id="hintId" class="ap-hint" :class="{ failed }" :role="failed ? 'alert' : undefined">{{ failed ? t("assistantMode.peekSendFailed") : t("assistantMode.peekHint") }}</p>
    </form>
  </section>
</template>

<style scoped lang="scss">
@use "@/styles/conversation-composer" as composer;

.assistant-peek { display: flex; flex-direction: column; min-height: 0; box-sizing: border-box; overflow: hidden; border-left: 1px solid var(--el-border-color-lighter); background: var(--el-bg-color); font-size: var(--pg-font-aux); color: var(--el-text-color-primary); }
/* One row: back, the name, and the way out to the whole session. */
.ap-head { flex: none; display: flex; align-items: center; gap: 6px; min-height: 44px; box-sizing: border-box; padding: 0 8px 0 6px; border-bottom: 1px solid var(--el-border-color-extra-light); }
.ap-back { color: var(--el-text-color-secondary); }
.ap-title { flex: 1; min-width: 0; margin: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-ui); font-weight: 600; line-height: 1.375rem; }
/* The quiet "群聊" tag of the room's own bar (ui-details 29). */
.ap-room { flex: none; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: 1.125rem; font-weight: 500; }
.ap-full { flex: none; }
.ap-body { flex: 1 1 auto; min-height: 0; overflow-y: auto; overscroll-behavior: contain; padding: 14px 16px 4px; box-sizing: border-box; }
/* In this panel the brief spans the column instead of sitting at the right
   like something said (ui-details 28), and a connection that is simply working
   is not announced: the line shows when it is being made or has dropped. */
.ap-body :deep(.tr-delegated) { max-width: none; margin: 0 0 12px; }
.ap-body :deep(.tr-connection[data-connection="live"]) { display: none; }
/* The transcript scrolls in its own box, which cut the keyboard ring of
   anything that hangs past the text (a work log's head sits 6px out). The box
   is 10px wider on each side, with the text where it was. */
.ap-body :deep(.tr-body) { margin: 0 -10px; padding-left: 10px; padding-right: 10px; }
.ap-compose { flex: none; display: flex; flex-direction: column; gap: 8px; padding: 8px 16px max(14px, env(safe-area-inset-bottom)); }
/* The queue sits over the input, in the input's width, as on the session page. */
.assistant-peek > .ap-queue { flex: none; margin: 4px 16px 0; }
.ap-decision { flex: 0 1 auto; min-height: 0; max-height: min(50dvh, 440px); overflow: auto; margin: 0 16px; }
/* Where the session stopped, and the way on, just above the input. */
.ap-stopped { flex: none; display: flex; align-items: center; gap: 8px; margin: 0 16px; padding: 6px 6px 6px 12px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); font-size: var(--pg-font-aux); line-height: 1.25rem; color: var(--el-text-color-regular); }
.ap-stopped > span { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.ap-stopped > :not(span) { flex: none; }
.ap-box {
  position: relative;
  @include composer.input-card;
  @include composer.inline-document;
}
.ap-box.dropping { border-style: dashed; border-color: var(--el-text-color-secondary); }
.ap-drop { position: absolute; inset: 0; z-index: 3; display: grid; place-items: center; border-radius: inherit; background: var(--el-bg-color-overlay); pointer-events: none; }
.ap-attachments { display: flex; flex-wrap: wrap; gap: 6px; margin: 0 0 8px; max-height: 62px; overflow-y: auto; }
.ap-shortcuts { display: flex; flex-wrap: wrap; gap: 6px; margin: 0 0 10px; }
.ap-shortcut { display: inline-flex; align-items: center; max-width: 100%; }
.ap-shortcut > button { border: 0; background: none; color: var(--el-text-color-secondary); cursor: pointer; font-size: 1rem; line-height: 1; padding: 2px 3px; }
.ap-input { min-width: 0; box-sizing: border-box; }
.ap-actions { @include composer.input-bar; }
.ap-spacer { flex: 1; }
.ap-actions :deep(.attach-add svg) { width: 18px; height: 18px; }
.ap-actions :deep(.picker-btn), .ap-actions :deep(.policy-btn) { min-width: 0; max-width: 100%; }
.ap-actions :deep(.picker-btn .name), .ap-actions :deep(.policy-btn .name) { max-width: 8rem; overflow: hidden; text-overflow: ellipsis; }
.ap-actions :deep(.sub) { min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.ap-layout { @include composer.tool-button; }
.ap-send { @include composer.send-button; }
.ap-follow-up { @include composer.follow-up-button; }
.ap-hint { margin: 0; padding: 0 16px; font-size: var(--pg-font-note); line-height: 1.125rem; color: var(--el-text-color-secondary); }
.ap-hint.failed { color: var(--pg-danger-text); }
.ap-hint.ap-viewer { margin: 8px 0 14px; }
.ap-shortcut > button:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }

@container composer (min-width: 420px) {
  .ap-actions :deep(.meter-btn:not(.mid):not(.high) .meter-text) { display: inline; }
  .ap-actions :deep(.pg-menu-anchor:has(.picker-btn, .policy-btn)) { min-width: 54px; }
}

@container composer (max-width: 419px) {
  .ap-actions :deep(.picker-btn .caret),
  .ap-actions :deep(.policy-btn .caret),
  .ap-actions :deep(.sub) { display: none; }
  .ap-actions :deep(.picker-btn .name),
  .ap-actions :deep(.policy-btn .name) { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
  .ap-actions :deep(.picker-btn),
  .ap-actions :deep(.policy-btn) { width: 32px; height: 32px; padding: 0; justify-content: center; }
}

@media (max-width: 599px) {
  .ap-compose { padding-inline: 12px; }
  .assistant-peek > .ap-queue { margin-inline: 12px; }
  .ap-box { flex-direction: row; flex-wrap: wrap; align-items: flex-end; gap: 2px; padding: 5px; }
  .ap-attachments,
  .ap-shortcuts { flex: 0 0 100%; padding: 0 8px; margin: 4px 0; box-sizing: border-box; }
  .ap-box .ap-input { flex: 1 1 0; order: 2; }
  .ap-box textarea, .ap-box :deep(.inline-composer-document) { padding: 9px 8px; }
  .ap-actions { display: contents; }
  .ap-spacer { display: none; }
  .ap-actions :deep(.pg-menu-anchor) { display: flex; flex: none; order: 1; }
  .ap-actions :deep(.attach-add) { width: 44px; height: 44px; border-radius: var(--pg-radius-bubble); }
  .ap-actions :deep(.attach-add svg) { width: 20px; height: 20px; }
  .ap-send { @include composer.compact-send-button; order: 4; }
  .ap-follow-up { order: 3; height: 44px; border-radius: var(--pg-radius-bubble); }
  .ap-follow-up kbd { display: none; }
}
</style>
