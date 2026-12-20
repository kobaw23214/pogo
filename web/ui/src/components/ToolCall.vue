<script setup lang="ts">
import { computerStepKey } from "@/agent/computerFailure";
import { diveRows, formatDiveMs } from "@/agent/diveTiming";
import { computed, defineAsyncComponent, inject, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { failureExcerpt, inFolder } from "@/agent/resultText";
import { skillNameById } from "@/agent/skillDisplay";
import { workDirKey } from "@/agent/workDir";
import AnsiText from "./AnsiText.vue";
import AnswerText from "./AnswerText.vue";
import BashResult from "./tools/BashResult.vue";
import WebFetchResult from "./tools/WebFetchResult.vue";
import WebFetchFailure from "./tools/WebFetchFailure.vue";
import WebSearchResult from "./tools/WebSearchResult.vue";
import { isWebFetchDetails, isWebSearchDetails, webFetchFailure } from "@/agent/webTools";
import EditResult from "./tools/EditResult.vue";
import LsResult from "./tools/LsResult.vue";
import McpResult from "./tools/McpResult.vue";
import ReadManyResult from "./tools/ReadManyResult.vue";
import ReadResult from "./tools/ReadResult.vue";
import SearchResult from "./tools/SearchResult.vue";
import SkillResult from "./tools/SkillResult.vue";
import SubagentResult from "./tools/SubagentResult.vue";
import TodoResult from "./tools/TodoResult.vue";
import UserInputResult from "./tools/UserInputResult.vue";
import PlanResult from "./tools/PlanResult.vue";
import { planLine } from "@/agent/planDecision";
import WriteResult from "./tools/WriteResult.vue";
import ShortcutResult from "./tools/ShortcutResult.vue";
import ShortcutMutationResult from "./tools/ShortcutMutationResult.vue";
import SkillSavedResult from "./tools/SkillSavedResult.vue";
import AgentWorkflowResult from "./tools/AgentWorkflowResult.vue";
import { isAgentWorkflowDetails } from "@/agent/agentWorkflowNavigation";
import { isSavedSkillDetails } from "@/agent/skillAuthoringReceipt";
import { isSavedShortcutDetails, isShortcutMutationDetails } from "@/agent/shortcutReceipt";
import { shortcutCallTool } from "@/agent/shortcutToolNames";
import CodeBlock from "./CodeBlock.vue";
import ToolCallHeader from "./ToolCallHeader.vue";
import IncomingArgsView from "./tools/IncomingArgs.vue";
import LiveFileBody from "./tools/LiveFileBody.vue";
import { receiptCounts, receiptDiff } from "@/agent/displayDiff";
import { isLiveFileTool, type LiveFileTool } from "@/agent/liveFileArgs";
import { presentToolCall, readNamedDirectory, toolCallState, toolControlOutcome } from "@/agent/toolPresentation";
import { allowRulesMounted, deniedByRule, deniedByRuleGroup, openAllowRules, ruleLabelFor } from "@/agent/allowRules";
import { useFullContent } from "@/agent/fullContent";
import { useToolIdentityCatalog } from "@/agent/toolIdentity";
import { useCardDisclosureState } from "@/agent/cardDisclosure";
import { approvalUiKey } from "@/agent/approvalState";
import { gateDecision } from "@/agent/gateDecisions";
import type { IncomingArgs } from "@/api/types";
import { extractPath } from "@/agent/argsPreview";
import {
  formatDuration,
  isBashDetails,
  isEditDetails,
  isLsDetails,
  isMCPDetails,
  isReadDetails,
  isReadManyDetails,
  isSearchDetails,
  isSkillDetails,
  isSubagentDetails,
  isTodoDetails,
  isWriteDetails,
  matchSkillFile,
  matchSkillRead,
  type TimelineCall,
} from "@/agent/timeline";
import type { OpenFileTarget, OpenSheetRequest } from "./dockSheets";
import { ROOM_GATE_POLICY } from "@/agent/roomGate";
import { serviceError, webServiceFailed, webServiceMissing, webServiceNotes, webServiceOutcome } from "@/agent/webServiceSteps";

// What is drawn under a Web service's step (board 54): fetched with the first one.
const WebServiceNotes = defineAsyncComponent(() => import("./web-service-steps/WebServiceNotes.vue"));
const WebServiceDetails = defineAsyncComponent(() => import("./web-service-steps/WebServiceDetails.vue"));

const props = defineProps<{
  call: TimelineCall;
  runActive: boolean;
  skills?: { name: string; path: string }[];
  cwd?: string;
  /** headerless drops the name + args line: a containing row (the work log's
   * command row) already carries the command as its own label — one that
   * completes from clipped to full on open — so repeating it here would say
   * the same thing twice. The body (output, gate, error) is unaffected. */
  headerless?: boolean;
  serverOffset?: number | null;
  /** Opt-in so standalone tools, receipts and child transcripts keep their
   * established presentation until their containing view enables layering. */
  layered?: boolean;
  fullDetails?: boolean;
  reveal?: boolean;
  defaultExpanded?: boolean;
  /** The same call host survives argument generation and tool_start. */
  incoming?: IncomingArgs;
  /** Folded live work (ActivityRuns' currentOnly): the run's status line says what this step is, so a file typing in shows only its lines under it. */
  bare?: boolean;
}>();

const emit = defineEmits<{
  suggest: [string];
  decide: [{ gateId: string; allow: boolean; args?: unknown; remember?: "tool" | "command" }];
  freeze: [string];
  thaw: [string];
  "open-sheet": [OpenSheetRequest];
  "open-file": [OpenFileTarget];
}>();

const { t } = useI18n();
const catalog = useToolIdentityCatalog();
const disclosure = useCardDisclosureState();
const bodyId = `call-details-${useId()}`;
const callEl = ref<HTMLElement | null>(null);
const localChoices = ref(new Map<string, boolean>());
const locallyRevealed = ref(false);
const revealDismissed = ref(false);
const disclosureKey = () => `call:${props.call.callId}:details`;
const choice = computed(() => disclosure?.available() ? disclosure.choice(disclosureKey()) : localChoices.value.get(props.call.callId));
// A plan update is one row in the work log (board 03), wherever it is drawn. It
// opens like the rows around it, on the list as that update left it and what
// the update changed (TodoResult); a clear with no list before it has nothing
// to show, and stays a plain row.
const todoDetails = computed(() => {
  const value = props.call.result?.details;
  return props.call.name === "todo" && !props.call.inputInvalid && isTodoDetails(value) ? value : undefined;
});
const todoLine = computed(() => !!todoDetails.value);
const todoBody = computed(() => !!todoDetails.value && (!!todoDetails.value.todos?.length || !!props.call.previousTodos?.length));
// A row the reader opens and closes: a step in the opened work, or a plan update.
const rowLike = computed(() => props.layered || todoLine.value);
// A pending confirmation does not open the row: the question and its buttons
// are above the composer (ApprovalBar), and this step only says it is waiting.
// A build that did not get its dependencies opens by itself: the list is what to read (ui-details 60, F2).
const opensItself = computed(() => webServiceMissing(props.call));
const detailsOpen = computed(() => !rowLike.value || props.headerless || props.fullDetails || props.reveal && !revealDismissed.value || locallyRevealed.value || props.call.inputInvalid === true || (choice.value ?? (props.defaultExpanded || opensItself.value)));
// What the person answered, while this page remembers it (agent/gateDecisions.ts).
const approval = inject(approvalUiKey, undefined);
const allowed = computed(() => !props.call.gate && gateDecision(approval?.sessionId.value, props.call.callId) === "allowed");
const bodyMounted = ref(false);
watch(detailsOpen, open => { if (open) bodyMounted.value = true; }, { immediate: true, flush: "sync" });
watch(() => props.call.callId, () => { locallyRevealed.value = false; revealDismissed.value = false; bodyMounted.value = !!detailsOpen.value; });
// A lite snapshot shortened this call's output (agent/fullContent.ts): the
// body waits for the whole text rather than draw the shortened one.
const fullContent = useFullContent();
const resultClipped = computed(() => !!props.call.result && !!fullContent?.resultClipped(props.call.callId));
const fullFailed = ref(false);
function loadFull() {
  if (!fullContent) return;
  fullFailed.value = false;
  fullContent.complete({ calls: [props.call.callId] }).catch(() => { fullFailed.value = true; });
}
watch([bodyMounted, resultClipped], ([mounted, clipped]) => { if (mounted && clipped) loadFull(); }, { immediate: true });
watch(() => props.reveal, value => { revealDismissed.value = false; if (!value) locallyRevealed.value = false; });
function dismissReveal() { revealDismissed.value = true; locallyRevealed.value = false; }
function toggleDetails() {
  if (!rowLike.value || (todoLine.value && !todoBody.value) || props.fullDetails || props.call.gate || props.call.inputInvalid) return;
  if (typeof window !== "undefined" && window.getSelection?.()?.toString()) return;
  // A finished write's typed lines give way to the reader's own choice.
  if (props.call.result) liveFileOn.value = false;
  const open = !detailsOpen.value;
  dismissReveal();
  if (disclosure?.available()) disclosure.set(disclosureKey(), open);
  else localChoices.value = new Map(localChoices.value).set(props.call.callId, open);
}
function revealDetails() { revealDismissed.value = false; locallyRevealed.value = true; }
function focusDisclosure() {
  const target = callEl.value?.querySelector?.<HTMLButtonElement>("button.tool-label") ?? callEl.value;
  target?.focus?.();
}

const inputInvalid = computed(() => props.call.inputInvalid === true);
// A call to a tool the conversation does not have: its row says why it was
// skipped, and there is nothing under it to open (toolPresentation.ts).
const missingTool = computed(() => toolControlOutcome(props.call) === "missing-tool");
// Some native tools encode failure in structured details (browser.ok or a
// command exit code), so disclosure and the shared header use one verdict.
// Invalid arguments and control receipts have their own non-execution UI.
const failed = computed(() => !inputInvalid.value && toolCallState(props.call) === "error" && !toolControlOutcome(props.call));
const rawArguments = computed(() => typeof props.call.args === "string" ? props.call.args : "");
const isSubagent = computed(() => props.call.name === "subagent");

const state = computed(() => toolCallState(props.call));
// A write or an edit this page saw being produced: its lines type in under
// the row while the arguments arrive (LiveFileBody), and stay where they were
// typed through the call's start and end — the start no longer swaps them for
// an empty row, the end no longer folds them away — until the reader opens or
// closes the row. A step drawn already finished is the usual row.
const liveFileName = computed<LiveFileTool | null>(() => {
  const name = props.incoming?.name ?? props.call.name;
  return isLiveFileTool(name) ? name : null;
});
const liveFileOn = ref(false);
const liveStats = ref<{ added: number; removed: number } | null>(null);
const liveSettled = ref(false);
watch(() => [liveFileName.value, !!props.incoming, props.call.running, !!props.call.result, !!props.call.gate] as const, ([name, incoming, running, result, gate]) => {
  if (name && (incoming || (running && !result && !gate))) liveFileOn.value = true;
}, { immediate: true });
// Open details show the finished result instead, once the typing is done.
const hostsLiveFile = computed(() => !!liveFileName.value && liveFileOn.value && !inputInvalid.value && !props.call.gate && !failed.value
  && !(detailsOpen.value && !!props.call.result && liveSettled.value));
// Folded, only the lines: no row repeating what the status line above says.
const bareLive = computed(() => !!props.bare && hostsLiveFile.value);
// A Web service's step: its row says what was done to which service and how it went; under it, what a row cannot say.
const serviceCall = computed(() => props.call.name === "web_service" && !props.call.inputInvalid);
const serviceNotes = computed(() => serviceCall.value ? webServiceNotes(props.call) : "");
// Folded live work: a build's steps under the status line, as a file's lines are.
const bareService = computed(() => !!props.bare && serviceNotes.value === "progress");
const bareRow = computed(() => bareLive.value || bareService.value);
// What the row's own words say already is not said again under it.
const serviceSaysWhy = computed(() => serviceCall.value && (!!serviceError(props.call) || webServiceFailed(props.call)));
const roomGate = inject(ROOM_GATE_POLICY, null);
const now = ref(Date.now());
let clock: ReturnType<typeof setInterval> | undefined;
watch(() => [props.layered, props.call.running, props.call.startedAt, props.incoming] as const, ([layered, running, started, incoming]) => {
  if (clock) clearInterval(clock);
  clock = undefined;
  if (layered && running && started !== undefined && !incoming && typeof window !== "undefined") {
    now.value = Date.now();
    clock = setInterval(() => { now.value = Date.now(); }, 1000);
  }
}, { immediate: true });
onBeforeUnmount(() => { if (clock) clearInterval(clock); });
const computerRows = inject(diveRows, undefined);
const presentation = computed(() => {
  const recorded = presentToolCall(props.call, catalog.value);
  const row = props.call.name === "computer" && computerRows?.value.get(props.call.callId);
  if (row) {
    const model = row.modelMs > 0 ? t("diveTiming.modelShort") + " " + formatDiveMs(row.modelMs) : "";
    const execution = t(row.kind === "observe" ? "diveTiming.observe" : "diveTiming.execShort") + " " + formatDiveMs(row.executionMs);
    return { ...recorded, name: row.label, meta: [model, execution].filter(Boolean).join(" · ") };
  }
  // Between the call's start and its result the row keeps the +N −M of the
  // lines typed under it, rather than dropping it until the result counts.
  const typed = hostsLiveFile.value && !props.call.result ? liveStats.value : null;
  let value = typed ? { ...recorded, change: typed.added + typed.removed > 0 ? typed : undefined } : recorded;
  // In a group conversation the card may be someone else's to answer: the row says whose.
  const waitingFor = roomGate?.value.waitingFor;
  if (serviceCall.value && props.call.gate && waitingFor) value = { ...value, outcome: webServiceOutcome(props.call, waitingFor)?.text ?? value.outcome };
  // A proposal waiting on its card is a person's time, not the step's.
  if (props.layered && props.call.running && props.call.startedAt !== undefined && !props.call.gate) {
    const elapsed = now.value + (props.serverOffset ?? 0) - props.call.startedAt;
    if (Number.isFinite(elapsed) && elapsed >= 3000) return { ...value, meta: formatDuration(elapsed) };
  }
  return value;
});
// Under a failed step's row, what it said (board 17): the end of it, where
// the reason is. A failed command that printed nothing has only its code,
// which the row carries; any other step with no words gets the plain line.
const workDir = inject(workDirKey, null);
// A page that could not be read says why in the reader's words when the reason is a common one (walkthrough 43).
const fetchFailure = computed(() => props.call.name === "web_fetch" && props.call.result?.is_error ? webFetchFailure(props.call.result.text ?? "") : undefined);
const computerFailure = computed(() => {
  if (props.call.name !== "computer" || !props.call.result?.is_error) return;
  const key = computerStepKey(props.call.result.text ?? "");
  return key ? t("runNotice.reason." + key) : undefined;
});
const errorSummary = computed(() => computerFailure.value || fetchFailure.value
  || failureExcerpt(props.call.result?.text ?? "", { workDir: workDir?.value }) || (isBashDetails(details.value) ? "" : t("toolDisclosure.errorSummary")));
// A step a saved "always deny" rule refused: which rule, under its row.
const deniedCommand = computed(() => {
  const args = props.call.args;
  return typeof args === "object" && args ? String((args as { command?: unknown }).command ?? "") : "";
});
const deniedRule = computed(() => {
  const label = toolControlOutcome(props.call) === "rule-denied" ? deniedByRule(props.call.result?.text ?? "") : undefined;
  return label ? ruleLabelFor(label, deniedCommand.value) : "";
});
/** The rule group that refused it, when a person named it (board 67). */
const deniedGroup = computed(() => deniedRule.value ? deniedByRuleGroup(props.call.result?.text ?? "") ?? "" : "");
/** 查看规则: the list, with this step's command tried, and the group that refused it open when it is named. */
function viewDeniedRule() {
  openAllowRules({ command: deniedCommand.value, ...(deniedGroup.value ? { groupName: deniedGroup.value } : {}) });
}
const liveText = ref(props.call.liveOutput ?? "");
const liveTail = computed(() => liveText.value.split("\n").slice(-5).join("\n"));
const hadLiveOutput = ref(!!props.call.liveOutput);
const liveHeld = ref(false);
const fileTarget = computed<OpenFileTarget | undefined>(() => {
  const { name, result } = props.call;
  // The target may not exist until the tool finishes writing it.
  if ((name === "write" || name === "edit") && (!result || result.is_error || state.value !== "done")) return undefined;
  // A read that named a directory: its link opens the folder in the files tree,
  // where a preview could only say a folder is not a file.
  const folder = name === "read" && readNamedDirectory(result) ? { folder: true } : {};
  if (typeof props.call.args === "string") {
    if (!["read", "write", "edit"].includes(props.call.name)) return undefined;
    const path = extractPath(props.call.args);
    if (!path?.trim()) return undefined;
    return { path, name: path.split(/[\\/]/).pop() || path, ...folder };
  }
  if (typeof props.call.args !== "object" || props.call.args === null || Array.isArray(props.call.args)) return undefined;
  if (props.call.name === "analyze_image") {
    const details = props.call.result?.details;
    const resolved = details && "path" in details && typeof details.path === "string" ? details.path : "";
    const input = (props.call.args as { image?: unknown }).image;
    const path = resolved || (typeof input === "string" && /[\\/]/.test(input) ? input : "");
    if (!path) return undefined;
    return { path, name: path.split(/[\\/]/).pop() || path };
  }
  if (!["read", "write", "edit"].includes(props.call.name)) return undefined;
  const args = props.call.args as { path?: unknown; attachment_id?: unknown };
  const path = name === "read" && args.attachment_id
    ? result?.details && "path" in result.details ? result.details.path : undefined
    : args.path;
  if (typeof path !== "string" || !path.trim()) return undefined;
  const skill = matchSkillFile(props.call.name, props.call.args, props.skills ?? [], props.cwd ?? "");
  return { path, name: path.split(/[\\/]/).pop() || path, ...folder, ...(skill ?? {}) };
});

const details = computed(() => props.call.result?.details);
// Both edits and writes settle on the same receipt as the row and the
// expanded result. The last streamed sample may predate several edits.
const liveFileResult = computed(() => {
  const value = details.value;
  if (!value || typeof value !== "object") return null;
  if (liveFileName.value === "edit" && isEditDetails(value)) {
    return { path: value.path, diff: receiptDiff(value), ...receiptCounts(value) };
  }
  if (liveFileName.value === "write" && isWriteDetails(value)) {
    return { path: value.path, created: value.created, diff: receiptDiff(value), ...receiptCounts(value) };
  }
  return null;
});
const shortcutTool = computed(() => shortcutCallTool(props.call.name, props.call.args));

// A read that lands on a SKILL.md is the agent loading a skill. Labelling the
// read itself, rather than emitting a separate event, keeps one fact in one place
// on the timeline.
const skillName = computed(() =>
  matchSkillRead(props.call.name, props.call.args, props.skills ?? [], props.cwd ?? ""),
);

// Live output is a terminal: new lines belong at the bottom and the view should
// follow them. Only while it is the newest content, though — scrolling up to read
// something must not be undone on the next fragment, which is the usual way an
// auto-scrolling log becomes unusable.
const liveEl = ref<HTMLElement | null>(null);
let followingLive = true;
let selectingLive = false;
let liveInteractionVersion = 0;
function selectedLiveText(): boolean {
  const selection = typeof window !== "undefined" ? window.getSelection?.() : undefined;
  return !!(selection?.toString() && (
    selection.anchorNode && liveEl.value?.contains?.(selection.anchorNode) ||
    selection.focusNode && liveEl.value?.contains?.(selection.focusNode)));
}
function readingLive(): boolean {
  return !!props.layered && (selectingLive || !followingLive || selectedLiveText() ||
    typeof document !== "undefined" && !!document.activeElement && !!liveEl.value?.contains?.(document.activeElement));
}
function syncLiveText() {
  if (props.call.liveOutput) hadLiveOutput.value = true;
  const reading = readingLive();
  if (!reading && props.call.liveOutput !== undefined) liveText.value = props.call.liveOutput;
  liveHeld.value = hadLiveOutput.value && props.call.liveOutput === undefined && reading;
}
function onLiveScroll() {
  if (!liveEl.value || !detailsOpen.value) return;
  const el = liveEl.value;
  followingLive = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
  liveInteractionVersion++;
  syncLiveText();
}
function onLiveWheel(event: WheelEvent) {
  if (props.layered && detailsOpen.value && event.deltaY < 0) { followingLive = false; liveInteractionVersion++; }
}
function onLiveKey(event: KeyboardEvent) {
  if (["ArrowUp", "PageUp", "Home"].includes(event.key)) { followingLive = false; liveInteractionVersion++; }
}
function startLiveSelection() { if (props.layered) selectingLive = true; }
function finishLiveSelection() { if (!selectingLive) return; selectingLive = false; liveInteractionVersion++; syncLiveText(); }
function viewSettledResult() {
  if (selectedLiveText()) window.getSelection?.()?.removeAllRanges();
  followingLive = true; selectingLive = false; liveHeld.value = false;
  if (disclosure?.available()) disclosure.set(disclosureKey(), true);
  else localChoices.value = new Map(localChoices.value).set(props.call.callId, true);
  nextTick(focusDisclosure);
}
watch(() => [props.call.liveOutput, props.call.result] as const, syncLiveText, { flush: "sync" });
watch(() => props.call.callId, () => { followingLive = true; selectingLive = false; liveHeld.value = false; hadLiveOutput.value = !!props.call.liveOutput; liveText.value = props.call.liveOutput ?? ""; });
let mounted = false;
let listening = false;
function bindLiveReading() {
  if (typeof document === "undefined") return;
  const needed = mounted && !!props.layered && hadLiveOutput.value && (!props.call.result || liveHeld.value);
  if (needed === listening) return;
  listening = needed;
  if (needed) {
    document.addEventListener?.("selectionchange", syncLiveText);
    document.addEventListener?.("pointerup", finishLiveSelection);
    document.addEventListener?.("pointercancel", finishLiveSelection);
  } else {
    document.removeEventListener?.("selectionchange", syncLiveText);
    document.removeEventListener?.("pointerup", finishLiveSelection);
    document.removeEventListener?.("pointercancel", finishLiveSelection);
  }
}
watch([() => props.layered, hadLiveOutput, () => props.call.result, liveHeld], bindLiveReading, { flush: "post" });
onMounted(() => { mounted = true; bindLiveReading(); });
onBeforeUnmount(() => { mounted = false; bindLiveReading(); });
watch(
  liveText,
  async () => {
    const el = liveEl.value;
    if (!el) return;
    const atBottom = !detailsOpen.value || el.scrollHeight - el.scrollTop - el.clientHeight < 24;
    const version = liveInteractionVersion;
    if (!atBottom) return;
    await nextTick();
    if (version === liveInteractionVersion && !readingLive() && liveEl.value === el) el.scrollTop = el.scrollHeight;
  },
);
</script>

<template>
  <!-- data-cite is the anchor an answer's citation chips jump to (agent/
       citeJump.ts); absent when the call carried no stamp. -->
  <div ref="callEl" class="call" :class="[state, { layered, 'one-row': todoLine, 'details-open': detailsOpen, bare: bareRow }]" :tabindex="layered ? -1 : undefined" :data-call-id="call.callId" :data-reading-output="liveHeld || undefined" :data-cite="call.result?.source?.label" @pogo-reveal-tool="revealDetails">
    <IncomingArgsView v-if="incoming && !bareRow" :incoming="incoming" :compact="layered" :body="!hostsLiveFile" :change="hostsLiveFile && liveStats ? liveStats : undefined" @open-file="emit('open-file', $event)" />
    <!-- A task-list update is one line among the steps (boards 02, 03): drawn as a row like them, and opened like them. -->
    <ToolCallHeader v-else-if="!incoming && !bareRow && !headerless && (!isSubagent || inputInvalid)" :presentation="presentation" :file-target="fileTarget" :layered="layered || todoLine"
      :expandable="(todoLine ? todoBody : layered) && !fullDetails && !call.gate && !inputInvalid && !missingTool" :open="detailsOpen" :controls="bodyId"
      @toggle="toggleDetails" @open-file="emit('open-file', $event)">
      <span v-if="skillName" class="badge skill">{{ t("toolCall.skillBadge", { name: skillNameById(skillName) }) }}</span>
      <span v-if="allowed" class="badge allowed" data-testid="gate-allowed">{{ t("toolCall.allowed") }}</span>
    </ToolCallHeader>
    <!-- A file being written, typed in where it will stay: one component from
         the first argument to the end of the call, outside the switch above,
         so the call starting does not draw it again (LiveFileBody). -->
    <LiveFileBody v-if="hostsLiveFile" key="live-file" :name="liveFileName ?? 'write'" :incoming="incoming" :args="call.args" :result="liveFileResult" :call-id="call.callId" live
      @stats="liveStats = $event" @settled="liveSettled = $event" />
    <!-- Under a Web service's step: why it did not work, how a build goes, the tests that did not pass. -->
    <WebServiceNotes v-if="serviceNotes && !incoming && !bareLive" :call="call" :kind="serviceNotes" :bare="bareService" :layered="layered" />
    <template v-if="!incoming && !bareRow">

    <!-- The correction hint is a heuristic (same tool, same target, succeeded
         after a failure), so it stays a soft note rather than a claim. -->
    <div v-if="call.corrects" class="corrects">↳ {{ t("toolCall.correctsHint") }}</div>

    <!-- Live content stays outside result disclosure: collapsing a row never
         conceals the running work. Expanding changes only the shown window. -->
    <div v-if="hadLiveOutput && !inputInvalid && !isSubagent" v-show="!!call.liveOutput || call.running || liveHeld" class="body live-body">
      <div ref="liveEl" class="live" :class="{ tail: layered && !detailsOpen }" @scroll="onLiveScroll" @wheel.passive="onLiveWheel" @keydown="onLiveKey" @pointerdown="startLiveSelection" @pointerup="finishLiveSelection" @pointercancel="finishLiveSelection"><AnsiText :text="layered && !detailsOpen ? liveTail : liveText" wrap /></div>
      <div v-if="liveHeld" class="retained-live-note">{{ t("toolDisclosure.outputEnded") }} <button type="button" @click="viewSettledResult">{{ t("toolDisclosure.viewResult") }}</button></div>
    </div>
    <div v-else-if="layered && call.running && !call.result && !call.gate && !inputInvalid && !isSubagent && !hostsLiveFile && !serviceCall" class="running-empty">{{ t("toolDisclosure.runningNoOutput") }}</div>
    <div v-if="layered && failed && !inputInvalid && !detailsOpen && errorSummary && !serviceSaysWhy" class="error-summary" data-testid="step-failure-reason">{{ errorSummary }}</div>
    <div v-if="deniedRule" class="rule-refused" data-testid="step-rule-refused">{{ deniedGroup ? t("allowRules.refusedLineGroup", { group: deniedGroup, rule: deniedRule }) : t("allowRules.refusedLine", { rule: deniedRule }) }} <button v-if="allowRulesMounted > 0" type="button" class="link" @click="viewDeniedRule">{{ t("allowRules.viewRules") }}</button></div>

    <!-- Mount once when needed; v-show keeps a reviewed result and its internal
         scroll state alive across folds, mode changes and later calls. -->
    <div v-show="detailsOpen && !liveHeld && !hostsLiveFile && (!todoLine || todoBody)" :id="bodyId" class="call-details">
    <template v-if="bodyMounted">
    <!-- A subagent owns the whole body, running or settled: it is another agent's
         run, not output, so it does not switch representation halfway through the
         way a command does. -->
    <div v-if="isSubagent && !inputInvalid" class="body">
      <SubagentResult
        :call-id="call.callId"
        :frames="call.liveFrames"
        :result="call.result"
        :args="call.args"
        :details="isSubagentDetails(details) ? details : undefined"
        :running="call.running"
        :bg-task="call.bgTask"
        :started-at="call.startedAt"
        :gates="[...(call.gate ? [call.gate] : []), ...(call.childGates ?? [])]"
        :notice="call.taskNotice"
        :orphaned="call.orphaned"
        :server-offset="serverOffset"
        @open-sheet="emit('open-sheet', $event)"
      />
    </div>

    <div v-if="inputInvalid" class="body argument-error" data-testid="invalid-tool-arguments">
      <p>{{ t("toolCall.invalidArgumentsHint") }}</p>
      <div v-if="call.inputError" class="argument-reason">{{ call.inputError }}</div>
      <details v-if="rawArguments" :open="layered || undefined" class="raw-arguments">
        <summary>{{ t("toolCall.originalArguments") }}</summary>
        <pre>{{ rawArguments }}</pre>
      </details>
    </div>
    <!-- A call waiting for confirmation has no body: the header carries the one
         line of status, and the card is above the composer. -->
    <template v-else-if="call.gate" />
    <!-- A skipped call to a tool the conversation does not have: its row is the whole of it. -->
    <template v-else-if="missingTool" />

    <!-- A Web service's step opened: the lines that failed, each step, the reply the Agent read. -->
    <div v-else-if="serviceCall && call.result && !resultClipped" class="body">
      <WebServiceDetails :call="call" />
    </div>

    <!-- A subagent's own card renders its result, including the failure, so these
         two branches skip it rather than showing it a second time. -->
    <div v-else-if="failed && !isSubagent" class="body">
      <!-- An MCP failure carries its details like a bash one does, and the
           card's own error bar says what the generic line would — so the card
           replaces the line rather than repeating it. -->
      <UserInputResult v-if="call.name === 'request_user_input' || call.name === 'request_user_input_async'" :args="call.args" :result="call.result" />
      <AgentWorkflowResult v-else-if="call.name.startsWith('agent_workflow_') && isAgentWorkflowDetails(details)" :details="details" />
      <McpResult v-else-if="isMCPDetails(details)" :result="call.result!" :details="details" :args="call.args" headerless />
      <!-- A failed skill call still carries its capability identity, so it
           renders as a skill card (arguments included) rather than a bare
           error line. -->
      <SkillResult v-else-if="isSkillDetails(details)" :result="call.result!" :details="details" :args="call.args" headerless />
      <!-- A command that failed carries its output, which is the failure said in
           full: shown once, as output. Any other failure is its own words. -->
      <BashResult v-else-if="isBashDetails(details)" :result="call.result!" :details="details" :row-says-code="layered" />
      <!-- A page that could not be read, for a common reason: said in the reader's words, the tool's text behind the details. -->
      <WebFetchFailure v-else-if="fetchFailure" :reason="fetchFailure" :text="call.result?.text ?? ''" />
      <!-- The whole message, with the conversation's own folder left out of its paths. -->
      <div v-else-if="computerFailure" class="error-text" data-testid="computer-step-reason">{{ computerFailure }}</div>
      <div v-else class="error-text">{{ inFolder(call.result?.text ?? "", workDir ?? undefined) }}</div>
    </div>

    <div v-else-if="call.result && !isSubagent && resultClipped" class="body loading-full" role="status" data-testid="tool-full-loading">
      <template v-if="fullFailed">{{ t("toolDisclosure.loadFullFailed") }} <button type="button" class="load-full-retry" @click="loadFull">{{ t("toolDisclosure.loadFullRetry") }}</button></template>
      <template v-else>{{ t("toolDisclosure.loadingFull") }}</template>
    </div>
    <div v-else-if="call.result && !isSubagent" class="body">
      <UserInputResult v-if="call.name === 'request_user_input' || call.name === 'request_user_input_async'" :args="call.args" :result="call.result" />
      <PlanResult v-else-if="call.name === 'submit_plan' && planLine(call)" :details="planLine(call)!" />
      <AgentWorkflowResult v-else-if="call.name.startsWith('agent_workflow_') && isAgentWorkflowDetails(details)" :details="details" />
      <SkillSavedResult v-else-if="call.name === 'skill_save' && isSavedSkillDetails(details)" :details="details" :live="runActive" />
      <ShortcutResult v-else-if="isSavedShortcutDetails(details) && shortcutTool === `shortcut_${details.action}`" :details="details" />
      <ShortcutMutationResult v-else-if="isShortcutMutationDetails(details, shortcutTool)" :details="details" />
      <ReadResult
        v-else-if="call.name === 'read' && isReadDetails(details)"
        :result="call.result"
        :details="details"
        @suggest="emit('suggest', $event)"
      />
      <!-- After the single-file branch, matching the guards' own discrimination:
           ReadManyDetails deliberately has no total_lines, so the two cannot both
           match and the order is a statement of intent rather than a dependency. -->
      <ReadManyResult
        v-else-if="call.name === 'read' && isReadManyDetails(details)"
        :result="call.result"
        :details="details"
        @suggest="emit('suggest', $event)"
      />
      <!-- A read whose path named a directory got ls's listing, and ls's details
           marked directory, so it is drawn as one (Read.readDirectory). -->
      <LsResult
        v-else-if="(call.name === 'ls' || call.name === 'read') && isLsDetails(details)"
        :result="call.result"
        :details="details"
        @suggest="emit('suggest', $event)"
      />
      <SearchResult
        v-else-if="(call.name === 'find' || call.name === 'grep') && isSearchDetails(details)"
        :result="call.result"
        :details="details"
        :kind="call.name"
        @suggest="emit('suggest', $event)"
      />
      <EditResult v-else-if="call.name === 'edit' && isEditDetails(details)" :details="details" />
      <WriteResult v-else-if="call.name === 'write' && isWriteDetails(details)" :result="call.result" :details="details" />
      <div v-else-if="call.name === 'analyze_image'" class="analyze-image-result">
        <AnswerText :source="call.result.text" passive />
      </div>
      <BashResult v-else-if="call.name === 'bash' && isBashDetails(details)" :result="call.result" :details="details" />
      <WebSearchResult v-else-if="call.name === 'web_search' && isWebSearchDetails(details)" :details="details" />
      <WebFetchResult v-else-if="call.name === 'web_fetch' && isWebFetchDetails(details)" :text="call.result.text" :details="details" />
      <!-- MCP is a family, not a name: the guard on the details' server+tool
           pair is the discriminator, not the (possibly hash-truncated) wire
           name. Calls old enough to carry no details keep the CodeBlock
           fallback below. -->
      <McpResult v-else-if="isMCPDetails(details)" :result="call.result" :details="details" :args="call.args" headerless />
      <!-- Same details-shape discrimination as MCP: a RuntimeSkill call's
           CallResult keys mark the family; the wire name is display only. -->
      <SkillResult v-else-if="isSkillDetails(details)" :result="call.result" :details="details" :args="call.args" headerless />
      <TodoResult v-else-if="call.name === 'todo' && isTodoDetails(details)" :details="details" :previous="call.previousTodos" />
      <div v-else-if="layered && !call.result.text && !details" class="empty-result">{{ t("toolDisclosure.emptyResult") }}</div>
      <CodeBlock v-else :code="call.result.text" />
    </div>
    <div v-else-if="layered && !isSubagent && !call.running && !call.result && !call.gate && !inputInvalid" class="body waiting-result">{{ t("toolDisclosure.waitingResult") }}</div>
    </template>
    </div>
    </template>
  </div>
</template>

<style scoped lang="scss">
/* Folded live work: a file's lines under the run's status line, indented to its text as thinking's are (ThinkingBlock). */
.call.bare :deep(.live-file) { margin: 2px 0 6px 23px; }

.call {
  margin: 7px 0;
  /* The citation jump's landing spot: keep it clear of any overlaying chrome,
     and give the focus flash a shape. */
  scroll-margin-top: 12px;
  border-radius: var(--pg-radius-control);
  transition: background var(--pg-dur-slow) var(--pg-ease);
}
.call-details { min-width: 0; }
/* Steps in the opened work are rows one under the other, 32 apart (board 02);
   what a row opens sits under its verb: 26 in, 4 below the row, 8 before the next. */
.call.layered, .call.one-row { margin: 0; }
.layered .body, .one-row .body { margin: 4px 0 8px 26px; }
.layered .running-empty, .layered .error-summary, .layered .waiting-result, .layered .empty-result, .layered .loading-full { margin-left: 26px; }
.running-empty, .error-summary, .waiting-result, .empty-result, .loading-full {
  margin: 3px 0 7px 22px;
  font-size: 0.75rem;
  color: var(--pg-activity-text, var(--el-text-color-regular));
  overflow-wrap: anywhere;
}
/* What a failed step said, under its row and on the quiet fill (board 17):
   the row above carries the red — its icon and "失败 · 退出码 2" — and
   nothing else does. Opened, the same words are there in full. */
.error-summary, .error-text {
  padding: 10px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-lighter);
  color: var(--el-text-color-regular);
  font-family: var(--pg-mono, monospace);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.error-summary { margin-top: 4px; margin-bottom: 4px; }
/* The rule that refused a step: the user's own choice, so not the red of a failure. */
.rule-refused { margin: 3px 0 7px 22px; font-size: 0.75rem; line-height: 1.125rem; color: var(--pg-activity-muted, var(--el-text-color-regular)); overflow-wrap: anywhere; }
.layered .rule-refused { margin-left: 26px; }
.rule-refused button { border: 0; border-radius: 3px; padding: 2px 0; background: transparent; color: var(--pg-activity-link, var(--pg-link-color)); font: inherit; cursor: pointer; }
.rule-refused button:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.load-full-retry { border: 0; border-radius: 3px; padding: 2px 0; background: transparent; color: var(--pg-activity-link, var(--pg-link-color)); font: inherit; cursor: pointer; }
.call.layered:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.retained-live-note { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-top: 5px; color: var(--pg-activity-muted, var(--el-text-color-regular)); font-size: 0.75rem; }
.retained-live-note button { border: 0; border-radius: 3px; padding: 2px 0; background: transparent; color: var(--pg-activity-link, var(--pg-link-color)); font: inherit; cursor: pointer; }
.retained-live-note button:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.live.tail { height: calc(5 * 1.7em); max-height: calc(5 * 1.7em); overflow: hidden; border-radius: var(--pg-radius-tag); font-size: 0.75rem; }
.live.tail :deep(pre) { margin: 0; }

/* Added by citeJump for 1.5s after a citation chip sends the reader here. */
.call.cite-focused {
  background: color-mix(in srgb, var(--el-color-primary) 18%, transparent);
}

/* "已允许": what the person answered, said once and quietly. */
.badge.allowed {
  flex: 0 0 auto;
  font-size: 0.75rem;
  line-height: 1.125rem;
  color: var(--el-text-color-secondary);
}

.badge.skill {
  font-size: var(--pg-font-note);
  padding: 1px 7px;
  border-radius: var(--pg-radius-full);
  background: var(--el-color-success-light-9);
  color: var(--pg-success-text);
  flex: 0 0 auto;
}

.corrects {
  margin: 2px 0 4px 14px;
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);
  border-left: 1px dashed var(--el-border-color);
  padding-left: 8px;
}

.body {
  margin: 6px 0 10px 14px;
}

.analyze-image-result {
  margin-top: 8px;
  padding: 12px 16px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-fill-color-lighter);
  overflow-wrap: anywhere;
}
.analyze-image-result :deep(.answer) {
  margin-top: 0;
  font-size: 0.8125rem;
  line-height: 1.75;
}

.argument-error {
  padding: 10px 12px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-lighter);
  font-size: 0.75rem;
  color: var(--el-text-color-regular);
  p { margin: 0; }
}

.argument-reason {
  margin-top: 6px;
  color: var(--el-text-color-secondary);
  overflow-wrap: anywhere;
}

.raw-arguments {
  margin-top: 8px;
  summary { cursor: pointer; color: var(--el-text-color-secondary); }
  pre {
    max-height: 240px;
    overflow: auto;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    font-family: var(--pg-mono);
    margin: 8px 0 0;
  }
}

/* Terminal styling, and deliberately not syntax highlighted: command output is
   not code, and colouring keywords in a stack trace is noise. Font and padding
   live in AnsiText; this box provides the dark shell. Colours match the settled
   CodeBlock terminal so the view does not change appearance when the call
   settles. */
/* The terminal surface is its own token, not a fill: every skin keeps command
   output on a dark block — that is the convention output is written for — and each
   one borrows its own family's dark surface for it. See theme/build.ts. */
.live {
  margin: 0;
  max-height: 300px;
  overflow: auto;
  border-radius: var(--pg-radius-card);
  background: var(--pg-term-bg);
  color: var(--pg-term-fg);
}

.error-text { margin-bottom: 6px; }
</style>
