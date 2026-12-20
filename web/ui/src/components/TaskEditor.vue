<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { ChevronLeft, ChevronRight, Close } from "@/components/icons/lineIcons";
import { api } from "@/api/client";
import { informationApi } from "@/api/information";
import { shortcutsApi, shortcutEntries, resolveStarterShortcut, type ShortcutSnapshot, type ShortcutsView } from "@/api/shortcuts";
import type { ModelInfo, ScheduleJob, ScheduleJobUpdate, SkillInfo, MessageInputPart } from "@/api/types";
import { timingFromJob, timingPayload } from "@/agent/schedulePresentation";
import { browserTimeZone, localDateTimeInput } from "@/agent/scheduleDateTime";
import { composerInputParts, snapshotComposerElementIcons } from "@/agent/orderedInput";
import { composerTypedText, fileComposerPart, type ComposerPart } from "@/agent/composerParts";
import { informationComposerParts } from "@/agent/informationComposer";
import { cloneInputParts, inputPartsText, validateInputParts } from "@/agent/shortcutStructure";
import { registerStudioNavigationGuard } from "@/agent/studioNavigation";
import { useInformationFilePicker } from "@/agent/useInformationFilePicker";
import { cadenceOf, withCadence, type Cadence } from "@/agent/taskRows";
import { WEEK_ORDER, formatPickedDate, scheduleSummaryParts, scheduleWords, weekdayName, zoneLabel, zoneName } from "@/agent/taskWords";
import { PgButton, PgIconButton, PgSegmented } from "@/components/base";
import LinkButton from "./LinkButton.vue";
import ClockField from "./ClockField.vue";
import InlineComposer from "./InlineComposer.vue";
import ShortcutEditorDialog from "./ShortcutEditorDialog.vue";
import InformationPickerDialog from "./InformationPickerDialog.vue";
import ConfirmDialog from "./ConfirmDialog.vue";

export interface ScheduleAgentOption { id: string; name: string; model?: string }

const props = withDefaults(defineProps<{
  item: ScheduleJob;
  agentId: string;
  sessionId?: string | null;
  agentName?: string;
  agents?: ScheduleAgentOption[];
  models?: ModelInfo[];
  serverTimezone?: string;
  serverTimezoneLabel?: string;
}>(), { sessionId: "", serverTimezone: "" });
const emit = defineEmits<{ saved: [job: ScheduleJob]; close: []; dismiss: [] }>();
const { t, locale } = useI18n();
const uid = useId();

const title = ref(""), parts = ref<ComposerPart[]>([]), timing = ref(timingFromJob(props.item));
const turnLimitMode = ref<"unlimited" | "limited" | "legacy">("legacy"), maxTurns = ref(300), approvalMode = ref<"auto" | "standard" | "strict">("standard");
type Expiry = "never" | "keep" | "7" | "30" | "90";
const expiry = ref<Expiry>("never"), moreOpen = ref(false), onceDate = ref(""), onceTime = ref("09:00");
const nextRun = ref<number | null>(null), noUpcoming = ref(false), previewLoading = ref(false), previewError = ref(""), previewSignature = ref("");
let previewSequence = 0, previewTimer: ReturnType<typeof setTimeout> | undefined;
const saving = ref(false), error = ref(""), uploading = ref(false);
const catalog = ref<ShortcutsView | null>(null), skills = ref<SkillInfo[]>([]), catalogError = ref("");
const contentEditorOpen = ref(false), contentId = ref("");
const nameInput = ref<HTMLInputElement | null>(null), composer = ref<InstanceType<typeof InlineComposer> | null>(null), fileInput = ref<HTMLInputElement | null>(null);
const confirm = ref<InstanceType<typeof ConfirmDialog> | null>(null);
let catalogSequence = 0, initial = "", epoch = 0, disposed = false, originalExpiry = "", originalZone = "", originalAt = "", originalAtInput = "", openedContext = "";
const sourceSession = ref("");
const runLocation = ref<"new" | "continue">("new");
const continuing = computed(() => !!sourceSession.value && runLocation.value === "continue");
const runLocationOptions = computed(() => [
  { value: "new" as const, label: t("tasks.newConversation"), disabled: busy.value },
  { value: "continue" as const, label: t("tasks.continueConversation"), disabled: busy.value },
]);

const busy = computed(() => saving.value || uploading.value);
const cadence = computed(() => cadenceOf(timing.value));
const cadenceOptions = computed(() => [
  { value: "daily" as const, label: t("tasks.daily") },
  { value: "weekly" as const, label: t("tasks.weekly") },
  { value: "monthly" as const, label: t("tasks.monthly") },
  { value: "once" as const, label: t("tasks.once") },
  ...(cadence.value === "other" ? [{ value: "other" as const, label: t("tasks.other") }] : []),
]);
const zone = computed(() => timing.value.timezone || props.item.effective_timezone || props.serverTimezone || browserTimeZone());
const zones = computed(() => [...new Set([timing.value.timezone, browserTimeZone(), props.item.effective_timezone, props.serverTimezone, "Asia/Shanghai", "Asia/Singapore", "Asia/Tokyo", "Europe/London", "Europe/Berlin", "America/New_York", "America/Los_Angeles", "UTC"].filter((value): value is string => !!value))]);
const wireParts = computed(() => composerInputParts(parts.value, key => { const file = parts.value.find(part => part.type === "file" && part.key === key); if (!file || file.type !== "file" || !file.path || file.status !== "ready") throw new Error(t("scheduleDialog.fileNotReady")); return [file.path]; }));
const state = () => JSON.stringify([title.value, parts.value, timing.value, runLocation.value, turnLimitMode.value, maxTurns.value, approvalMode.value, expiry.value]);
const dirty = computed(() => state() !== initial);
const context = () => JSON.stringify([props.agentId, props.sessionId, props.item.id, props.item.revision, props.item.agent_id, props.item.workflow_id]);
const validContext = computed(() => openedContext === context() && !!props.item.id && !!props.agentId && props.item.agent_id === props.agentId && !props.item.workflow_id);
const referenceChoices = computed(() => shortcutEntries(catalog.value));
const contentItem = computed<ShortcutSnapshot>(() => ({ id: contentId.value, title: title.value, content: composerTypedText(parts.value), parts: cloneInputParts(safeWire()), input_layout: "inline" }));
const ask = computed(() => (["auto", "standard", "strict"] as const).map(mode => ({ value: mode, label: t(`policyPicker.modes.${mode}.label`) })));
/** A background run's cap when it goes by its Agent (schedule.MaxJobTurns on the server). */
const AGENT_TURNS = 50;
/** A task saved before the limit had a mode keeps its own cap, one to fifty; going by the Agent is otherwise the Agent's. */
const keptTurns = computed(() => ((!props.item.turn_limit_mode || props.item.turn_limit_mode === "legacy") ? props.item.max_turns || 0 : 0));
const agentTurnsLabel = computed(() => (keptTurns.value ? t("tasks.turnsKept", { n: keptTurns.value }, keptTurns.value) : t("tasks.turnsAgent", { n: AGENT_TURNS })));
const dayOptions = Array.from({ length: 31 }, (_, i) => i + 1);
// The summary's two sentences: how often it runs, and when it runs next.
const summary = computed(() => {
  if (cadence.value === "other") return { rule: t("tasks.otherKept", { rule: scheduleWords(timing.value, locale.value) }), next: "", spaced: false };
  return scheduleSummaryParts(timing.value, noUpcoming.value || previewError.value ? null : nextRun.value, Date.now(), locale.value);
});

function safeWire(): MessageInputPart[] { try { return wireParts.value; } catch { return []; } }
function message(value: unknown) { const raw = value instanceof Error ? value.message : String(value); return /^(scheduleDialog|tasks|uiCoverage)\./.test(raw) ? t(raw) : raw; }
const tomorrow = () => { const d = new Date(Date.now() + 86_400_000); return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`; };

function initialize() {
  epoch++; error.value = ""; saving.value = false; contentId.value = `task_content_${epoch}`;
  const item = props.item;
  title.value = item.title || "";
  parts.value = informationComposerParts(cloneInputParts(item.parts?.length ? item.parts : [{ type: "text", text: item.prompt }]), []);
  if (timing.value.frequency === "weekdays") timing.value = withCadence(timing.value, "weekly");
  turnLimitMode.value = item.turn_limit_mode || "legacy";
  maxTurns.value = item.max_turns || 300;
  approvalMode.value = item.approval_mode || "standard";
  sourceSession.value = item.continue_session_id || item.source_session_id || props.sessionId || "";
  runLocation.value = item.continue_session_id ? "continue" : "new";
  originalExpiry = item.expires_at || ""; originalZone = timing.value.timezone; originalAt = item.at || ""; originalAtInput = timing.value.at;
  expiry.value = originalExpiry ? "keep" : "never";
  const [date = "", time = ""] = timing.value.at.split("T");
  onceDate.value = date || tomorrow(); onceTime.value = time || timing.value.time || "09:00";
  openedContext = context(); initial = state();
}
initialize();

async function loadSources() {
  const ticket = ++catalogSequence, origin = context(); catalog.value = null; skills.value = []; catalogError.value = "";
  if (!validContext.value) return;
  const sid = sourceSession.value || props.sessionId;
  const results = await Promise.allSettled([shortcutsApi.list(props.agentId), sid ? api.skills(sid) : Promise.resolve({ skills: [] as SkillInfo[] })]);
  if (disposed || ticket !== catalogSequence || origin !== context()) return;
  const [shortcuts, catalogSkills] = results;
  if (shortcuts.status === "fulfilled" && shortcuts.value.agent_id === props.agentId) catalog.value = shortcuts.value;
  else catalogError.value = message(shortcuts.status === "rejected" ? shortcuts.reason : new Error(t("shortcuts.scopeChanged")));
  if (catalogSkills.status === "fulfilled") skills.value = catalogSkills.value.skills;
}
void loadSources();

async function resolveReference(id: string) {
  const item = referenceChoices.value.find(entry => entry.id === id); if (!item) throw new Error(t("shortcuts.itemDeleted"));
  if (item.source !== "starter") return JSON.parse(JSON.stringify(item));
  const sid = sourceSession.value || props.sessionId, origin = context(); if (!sid || !validContext.value) throw new Error(t("nestedShortcuts.sessionRequired"));
  const result = await resolveStarterShortcut(sid, item); if (disposed || origin !== context()) throw new Error(t("shortcuts.scopeChanged")); return result;
}
const uploadFile = computed(() => (sourceSession.value || props.sessionId) && validContext.value ? async (file: File) => {
  const sid = sourceSession.value || props.sessionId!, origin = context(), ticket = epoch;
  const result = await api.uploadAttachment(sid, file, file.name);
  if (disposed || ticket !== epoch || origin !== context()) throw new Error(t("shortcuts.scopeChanged")); return result;
} : undefined);
const informationPicker = useInformationFilePicker({ allowedKinds: ["file", "shortcut"], scope: () => JSON.stringify([context(), contentId.value]),
  resolve: async entry => { const full = await informationApi.entry(entry.id, entry.version);
    if (full.kind === "file" && full.file) return [fileComposerPart({ key: full.file.asset, path: full.file.asset, label: full.file.name, status: "ready", asFile: true, mime: full.file.mime, size: full.file.size })];
    if (full.kind === "shortcut" && full.shortcut) return informationComposerParts([{ type: "shortcut", shortcut_id: `${full.id}_v${full.version}`, title: full.shortcut.title, text: full.shortcut.content, icon: full.shortcut.icon, language: full.shortcut.language, ...(full.shortcut.parts ? { parts: cloneInputParts(full.shortcut.parts) } : {}) }], []);
    throw new Error(t("scheduleDialog.referenceUnavailable")); }, errorText: message });
const { open: pickerOpen, busy: pickerBusy, error: pickerError } = informationPicker;

function insert(added: ComposerPart[]) {
  if (!added.length) return;
  if (composer.value) composer.value.insertParts(JSON.parse(JSON.stringify(added)));
  else parts.value = [...parts.value, ...added];
}
async function addInformation() {
  if (busy.value) return;
  error.value = "";
  try { const chosen = await informationPicker.choose(); if (chosen?.length && !disposed) insert(chosen); }
  catch (value) { error.value = message(value); }
}
async function uploadFiles(files: File[]) {
  const upload = uploadFile.value;
  if (!upload || busy.value || !files.length) return;
  uploading.value = true; error.value = "";
  try {
    const added: ComposerPart[] = [];
    for (const file of files) {
      const result = await upload(file);
      added.push(fileComposerPart({ key: result.path, path: result.path, label: result.name, mime: result.mime, size: result.size, status: "ready", asFile: true }));
    }
    if (!disposed) insert(added);
  } catch (value) { if (!disposed) error.value = message(value); }
  finally { if (!disposed) uploading.value = false; }
}
function onFiles(event: Event) { const input = event.target as HTMLInputElement; const files = Array.from(input.files ?? []); input.value = ""; void uploadFiles(files); }
/** The full editor — references, skills, shortcuts — for content that needs more than words. */
async function applyContent(item: ShortcutSnapshot) {
  if (!validContext.value) throw new Error(t("shortcuts.scopeChanged"));
  if (item.title.trim()) title.value = item.title;
  parts.value = informationComposerParts(item.parts?.length ? item.parts : [{ type: "text", text: item.content }], []);
  contentEditorOpen.value = false;
}

function setCadence(next: Cadence | "other") {
  if (next === "other" || busy.value) return;
  timing.value = withCadence(timing.value, next);
  if (next === "once") timing.value.at = `${onceDate.value}T${onceTime.value}`;
}
function toggleDay(day: number) {
  const days = timing.value.weekdays.includes(day) ? timing.value.weekdays.filter(value => value !== day) : [...timing.value.weekdays, day];
  timing.value = { ...timing.value, weekdays: days };
}
watch([onceDate, onceTime], () => { if (timing.value.frequency === "once") timing.value = { ...timing.value, at: onceDate.value && onceTime.value ? `${onceDate.value}T${onceTime.value}` : "" }; });

/** A name for a task saved without one: the first line of what it does. */
function derivedTitle(): string {
  const text = (composerTypedText(parts.value) || inputPartsText(safeWire())).split(/\r?\n/).map(line => line.trim()).find(Boolean) ?? "";
  const chars = [...text];
  return chars.length > 24 ? `${chars.slice(0, 23).join("")}…` : text;
}
function workspacePaths(parts: readonly MessageInputPart[]): string[] {
  return parts.flatMap(part => {
    if (part.type === "file" && !part.path.startsWith("information-assets/")) return [part.path];
    if (part.type === "shortcut" && part.parts) return workspacePaths(part.parts);
    return [];
  });
}
const savedPaths = new Set(workspacePaths(props.item.parts ?? []));
function expiryISO(): string {
  if (expiry.value === "never") return "";
  if (expiry.value === "keep") return originalExpiry;
  return new Date(Date.now() + Number(expiry.value) * 86_400_000).toISOString();
}
function timingBody() {
  const unchangedInstant = timing.value.frequency === "once" && timing.value.at === originalAtInput && timing.value.timezone === originalZone && originalAt;
  return unchangedInstant ? { kind: "at" as const, at: originalAt, timezone: timing.value.timezone } : timingPayload(timing.value, props.item.effective_timezone || props.serverTimezone || browserTimeZone());
}
function buildBody(): ScheduleJobUpdate {
  if (!validContext.value) throw new Error("scheduleDialog.contextChanged");
  if (!inputPartsText(wireParts.value).trim()) throw new Error("tasks.whatRequired");
  const name = title.value.trim() || derivedTitle();
  if (!name) throw new Error("tasks.whatRequired");
  if (!continuing.value && turnLimitMode.value === "limited" && (!Number.isSafeInteger(maxTurns.value) || maxTurns.value < 1)) throw new Error("scheduleDialog.turnsInvalid");
  const wire = wireParts.value; if (validateInputParts(wire)) throw new Error("scheduleDialog.referencesInvalid");
  // Existing references still belong to the stored job workspace when edited from another session.
  const addedWorkspaceFile = workspacePaths(wire).some(path => !savedPaths.has(path));
  if (addedWorkspaceFile && !sourceSession.value) throw new Error("nestedShortcuts.sessionRequired");
  if (timing.value.frequency === "weekly" && !timing.value.weekdays.length) throw new Error("tasks.weekdaysRequired");
  if (timing.value.frequency === "once" && !timing.value.at) throw new Error("tasks.onceRequired");
  const payload = timingBody();
  const expires = expiryISO();
  if (expires && new Date(expires).getTime() <= Date.now()) throw new Error("scheduleDialog.expiryPast");
  const runOptions = continuing.value ? {} : { turn_limit_mode: turnLimitMode.value, max_turns: turnLimitMode.value === "limited" ? maxTurns.value : turnLimitMode.value === "legacy" ? keptTurns.value : 0, approval_mode: approvalMode.value };
  return {
    revision: props.item.revision ?? 0,
    title: name,
    agent_id: props.agentId,
    prompt: composerTypedText(parts.value) || inputPartsText(wire),
    parts: wire,
    input_layout: props.item.input_layout || "inline",
    ...((continuing.value || addedWorkspaceFile) && sourceSession.value ? { source_session_id: sourceSession.value } : {}),
    continue_session: continuing.value,
    ...payload, ...runOptions, expires_at: expires,
  };
}

async function loadPreview() {
  clearTimeout(previewTimer); if (!validContext.value) return;
  const ticket = ++previewSequence, openedEpoch = epoch; let payload: ReturnType<typeof timingBody>;
  previewError.value = ""; noUpcoming.value = false; previewSignature.value = "";
  try { payload = timingBody(); } catch (value) { previewError.value = message(value); previewLoading.value = false; return; }
  const signature = JSON.stringify(payload); previewLoading.value = true;
  try {
    const result = await api.schedulePreview(payload);
    if (disposed || ticket !== previewSequence || openedEpoch !== epoch || signature !== JSON.stringify(timingBody())) return;
    const first = result.next_runs?.[0];
    nextRun.value = first ? Date.parse(first) : null; noUpcoming.value = !first; previewSignature.value = signature;
  } catch (value) { if (!disposed && ticket === previewSequence && openedEpoch === epoch) { previewError.value = message(value); nextRun.value = null; previewSignature.value = ""; } }
  finally { if (!disposed && ticket === previewSequence && openedEpoch === epoch) previewLoading.value = false; }
}
watch(() => timing.value, () => { clearTimeout(previewTimer); previewSequence++; previewSignature.value = ""; previewLoading.value = true; previewTimer = setTimeout(() => void loadPreview(), 300); }, { deep: true, immediate: true });
const previewReady = computed(() => { try { return previewSignature.value === JSON.stringify(timingBody()) && !previewLoading.value && !previewError.value && !noUpcoming.value; } catch { return false; } });

async function save() {
  if (busy.value || !validContext.value) return;
  try { buildBody(); } catch (value) { error.value = message(value); return; }
  if (!previewReady.value) { error.value = noUpcoming.value ? t("tasks.noUpcoming") : previewError.value || t("tasks.checking"); return; }
  const ticket = epoch, currentContext = context(); saving.value = true; error.value = "";
  try {
    const frozenParts = await snapshotComposerElementIcons(parts.value); if (disposed || ticket !== epoch || currentContext !== context()) return; parts.value = frozenParts;
    const result = await api.scheduleUpdateJob(props.item.id, buildBody());
    if (disposed || ticket !== epoch || currentContext !== context()) return; initial = state(); emit("saved", result.job);
  } catch (value) { if (!disposed && ticket === epoch) error.value = message(value); } finally { if (!disposed && ticket === epoch) saving.value = false; }
}
async function confirmLeave() {
  if (saving.value || pickerBusy.value) return false;
  if (!dirty.value) return true;
  return await confirm.value?.ask({ title: t("tasks.discardTitle"), body: t("tasks.discardBody"), confirmText: t("tasks.discard"), cancelText: t("tasks.keepEditing"), danger: true }) ?? false;
}
async function back() { if (await confirmLeave()) emit("close"); }
async function dismiss() { if (await confirmLeave()) { initial = state(); emit("dismiss"); } }
function keydown(event: KeyboardEvent) {
  if (event.defaultPrevented) return;
  if ((event.metaKey || event.ctrlKey) && event.key === "Enter") { event.preventDefault(); void save(); }
  else if (event.key === "Escape" && !contentEditorOpen.value && !pickerOpen.value) { event.preventDefault(); event.stopPropagation(); void back(); }
}
const unregister = registerStudioNavigationGuard(async () => await confirmLeave());
function beforeUnload(event: BeforeUnloadEvent) { if (dirty.value || saving.value) { event.preventDefault(); event.returnValue = ""; } }
if (typeof window !== "undefined") window.addEventListener("beforeunload", beforeUnload);
onMounted(() => { void nextTick(() => nameInput.value?.focus()); });
onBeforeUnmount(() => { disposed = true; epoch++; catalogSequence++; previewSequence++; clearTimeout(previewTimer); unregister(); if (typeof window !== "undefined") window.removeEventListener("beforeunload", beforeUnload); });
defineExpose({ confirmLeave, busy, dirty, save, buildBody, loadPreview, title, parts, timing, sourceSession, runLocation, continuing, turnLimitMode, maxTurns, approvalMode, expiry, previewReady, previewError, nextRun, error, applyContent, setCadence, toggleDay, catalog, skills });
</script>

<template>
  <form class="te" novalidate :aria-busy="saving" data-testid="task-editor" @submit.prevent="save" @keydown="keydown">
    <header class="te-bar">
      <PgIconButton :size="28" :label="t('tasks.backToList')" :disabled="saving" data-testid="task-editor-back" @click="back"><ChevronLeft /></PgIconButton>
      <h2 class="te-title">{{ t('tasks.editTitle') }}</h2>
      <PgIconButton :size="28" :label="t('tasks.close')" :disabled="saving" @click="dismiss"><Close /></PgIconButton>
    </header>

    <div class="te-body pg-form">
      <div class="te-field">
        <label class="te-label" :for="`${uid}-name`">{{ t('tasks.name') }}</label>
        <input :id="`${uid}-name`" ref="nameInput" v-model="title" class="te-input" type="text" maxlength="80" :placeholder="t('tasks.namePlaceholder')" :disabled="busy" data-testid="schedule-title" />
      </div>

      <div class="te-field">
        <span :id="`${uid}-what`" class="te-label">{{ t('tasks.what') }}</span>
        <div class="te-what" :class="{ 'is-disabled': busy }">
          <InlineComposer
            ref="composer"
            v-model="parts"
            class="te-composer"
            :disabled="busy"
            :submit-on-enter="false"
            :placeholder="t('tasks.whatPlaceholder')"
            :aria-label="t('tasks.what')"
            data-testid="schedule-instructions"
            @paste-files="uploadFiles"
            @drop-files="uploadFiles"
          />
          <div class="te-what-foot">
            <LinkButton :disabled="busy" @click="addInformation">{{ t('tasks.addInformation') }}</LinkButton>
            <LinkButton v-if="uploadFile" :disabled="busy" @click="fileInput?.click()">{{ t('tasks.addFile') }}</LinkButton>
            <LinkButton :disabled="busy" data-testid="schedule-full-editor" @click="contentEditorOpen = true">{{ t('tasks.fullEditor') }}</LinkButton>
            <span v-if="uploading" class="te-quiet" role="status">{{ t('tasks.uploading') }}</span>
          </div>
          <input ref="fileInput" type="file" multiple hidden @change="onFiles" />
        </div>
      </div>

      <div class="te-field" role="group" :aria-labelledby="`${uid}-when`">
        <span :id="`${uid}-when`" class="te-label">{{ t('tasks.when') }}</span>
        <PgSegmented :model-value="cadence" class="te-cadence" :options="cadenceOptions" :label="t('tasks.cadenceLabel')" data-testid="schedule-frequency" @update:model-value="setCadence" />

        <div v-if="cadence === 'weekly'" class="te-days" role="group" :aria-label="t('tasks.weekdaysLabel')">
          <button
            v-for="day in WEEK_ORDER"
            :key="day"
            type="button"
            class="te-day"
            :class="{ 'is-on': timing.weekdays.includes(day) }"
            :aria-pressed="timing.weekdays.includes(day)"
            :aria-label="weekdayName(day, 'long', locale)"
            :disabled="busy"
            :data-day="day"
            @click="toggleDay(day)"
          >{{ weekdayName(day, 'button', locale) }}</button>
        </div>

        <div v-if="cadence !== 'other'" class="te-at">
          <el-select v-if="cadence === 'monthly'" v-model="timing.monthDay" class="te-day-of-month" :disabled="busy" :aria-label="t('tasks.dayOfMonth')" data-testid="schedule-month-day">
            <el-option v-for="day in dayOptions" :key="day" :value="day" :label="t('tasks.dayN', { n: day })" />
          </el-select>
          <input v-if="cadence === 'once'" v-model="onceDate" class="te-input te-date" type="date" :aria-label="t('tasks.date')" :disabled="busy" data-testid="schedule-at" />
          <ClockField v-if="cadence === 'once'" v-model="onceTime" :label="t('tasks.time')" :disabled="busy" :invalid-text="t('tasks.timeInvalid')" />
          <ClockField v-else v-model="timing.time" :label="t('tasks.time')" :disabled="busy" :invalid-text="t('tasks.timeInvalid')" data-testid="schedule-time" />
          <!-- Beside the time the zone goes by its name alone; its offset is in "更多选项". -->
          <span class="te-zone">{{ zoneName(zone, locale) || zoneLabel(zone, locale) }}</span>
        </div>
        <p v-if="cadence === 'monthly' && timing.monthDay > 28" class="te-quiet">{{ t('tasks.monthEndHint') }}</p>

        <p class="te-summary" role="status" data-testid="schedule-time-preview">
          <span v-if="previewLoading && cadence !== 'other'" class="te-quiet">{{ t('tasks.checking') }}</span>
          <span v-else class="te-summary-text"><span class="te-sentence">{{ summary.rule }}</span><span v-if="summary.next" class="te-sentence" :class="{ 'is-spaced': summary.spaced }">{{ summary.next }}</span></span>
          <span v-if="noUpcoming" class="te-warn">{{ t('tasks.noUpcoming') }}</span>
          <span v-else-if="previewError && cadence !== 'other'" class="te-warn">{{ previewError }} <LinkButton @click="loadPreview">{{ t('tasks.retryLoad') }}</LinkButton></span>
        </p>
      </div>

      <div v-if="sourceSession" class="te-field" role="group" :aria-labelledby="`${uid}-where`" data-testid="schedule-location">
        <span :id="`${uid}-where`" class="te-label">{{ t('tasks.where') }}</span>
        <PgSegmented v-model="runLocation" :options="runLocationOptions" :label="t('tasks.where')" :aria-describedby="continuing ? `${uid}-inherit` : undefined" />
        <p v-if="continuing" :id="`${uid}-inherit`" class="te-quiet te-inherit" data-testid="schedule-inherited-options">{{ t('tasks.continueSettings') }}</p>
      </div>

      <div class="te-more">
        <button type="button" class="te-more-toggle" :aria-expanded="moreOpen" :aria-controls="`${uid}-more`" data-testid="schedule-more" @click="moreOpen = !moreOpen">
          <ChevronRight class="te-chevron" width="16" height="16" />
          <span class="te-more-name">{{ t('tasks.more') }}</span>
          <span v-if="!moreOpen" class="te-quiet">{{ t(continuing ? 'tasks.moreSummaryContinue' : 'tasks.moreSummary') }}</span>
        </button>
        <div v-show="moreOpen" :id="`${uid}-more`" class="te-grid">
          <label :for="`${uid}-expiry`">{{ t('tasks.expires') }}</label>
          <el-select :id="`${uid}-expiry`" v-model="expiry" :disabled="busy" data-testid="schedule-expiry">
            <el-option value="never" :label="t('tasks.neverExpires')" />
            <el-option v-if="originalExpiry" value="keep" :label="t('tasks.expiresKept', { date: formatPickedDate(localDateTimeInput(originalExpiry, zone).slice(0, 10), locale) })" />
            <el-option v-for="days in ['7', '30', '90'] as const" :key="days" :value="days" :label="t('tasks.expiresIn', { n: Number(days) }, Number(days))" />
          </el-select>
          <label :for="`${uid}-zone`">{{ t('tasks.timeZone') }}</label>
          <el-select :id="`${uid}-zone`" v-model="timing.timezone" :disabled="busy" filterable data-testid="schedule-timezone">
            <el-option v-for="option in zones" :key="option" :value="option" :label="zoneLabel(option, locale)" />
          </el-select>
          <template v-if="!continuing">
            <label :for="`${uid}-ask`">{{ t('tasks.askLabel') }}</label>
            <el-select :id="`${uid}-ask`" v-model="approvalMode" :disabled="busy" data-testid="schedule-approval">
              <el-option v-for="option in ask" :key="option.value" :value="option.value" :label="option.label" />
            </el-select>
            <label :for="`${uid}-turns`">{{ t('tasks.turnsLabel') }}</label>
            <div class="te-turns">
              <el-select :id="`${uid}-turns`" v-model="turnLimitMode" :disabled="busy" data-testid="schedule-turn-limit-mode">
                <el-option value="legacy" :label="agentTurnsLabel" />
                <el-option value="unlimited" :label="t('tasks.turnsUnlimited')" />
                <el-option value="limited" :label="t('tasks.turnsCustom')" />
              </el-select>
              <el-input-number v-if="turnLimitMode === 'limited'" v-model="maxTurns" :min="1" :max="10000" :disabled="busy" :aria-label="t('tasks.turnsCount')" controls-position="right" data-testid="schedule-turns" />
            </div>
          </template>
        </div>
      </div>
      <p v-if="!item.enabled" class="te-quiet">{{ t('tasks.stillPaused') }}</p>
    </div>

    <footer class="te-foot">
      <p v-if="error || !validContext" class="te-error" role="alert">{{ !validContext ? t('scheduleDialog.contextChanged') : error }}</p>
      <span class="te-foot-gap" />
      <PgButton :disabled="saving" @click="back">{{ t('tasks.cancel') }}</PgButton>
      <PgButton variant="solid" type="submit" :loading="saving" :disabled="!validContext || busy" data-testid="schedule-save">{{ saving ? t('tasks.saving') : t('tasks.save') }}</PgButton>
    </footer>
  </form>
  <ShortcutEditorDialog :model-value="contentEditorOpen" purpose="schedule" :item="contentItem" :scope-key="agentId" :session-id="sourceSession || sessionId" :library="catalog?.shortcuts || []" :reference-choices="referenceChoices" :resolve-reference="resolveReference" :skills="skills" :disabled="busy || !validContext" :save="applyContent" :upload-file="uploadFile" :pick-information="informationPicker.choose" @update:model-value="(open: boolean) => { if (!open) contentEditorOpen = false; }" />
  <InformationPickerDialog v-model="pickerOpen" :disabled="pickerBusy" :error="pickerError" :allowed-kinds="['file','shortcut']" @select="informationPicker.select" @update:model-value="(value: boolean) => { if (!value) informationPicker.cancel(); }" />
  <ConfirmDialog ref="confirm" />
</template>

<style scoped>
.te {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}
.te-bar {
  flex: none;
  display: flex;
  align-items: center;
  gap: 6px;
  height: 44px;
  padding: 0 8px 0 6px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
}
/* The bar's two icon buttons are in the quiet ink until they are pointed at. */
.te-bar :deep(.pg-iconbtn:not(:hover)) { color: var(--el-text-color-secondary); }
.te-title {
  flex: 1 1 auto;
  min-width: 0;
  margin: 0;
  overflow: hidden;
  font-size: var(--pg-font-ui);
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.te-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  padding: 16px 16px 20px;
  overscroll-behavior: contain;
}
.te-field + .te-field { margin-top: 16px; }
.te-label {
  display: block;
  margin-bottom: 6px;
  font-size: var(--pg-font-aux);
  font-weight: 500;
  line-height: var(--pg-line-aux);
}
.te-input {
  box-sizing: border-box;
  width: 100%;
  height: 36px;
  padding: 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  transition: border-color var(--pg-dur-fast) var(--pg-ease), box-shadow var(--pg-dur-fast) var(--pg-ease);
}
.te-input::placeholder { color: var(--el-text-color-placeholder); }
.te-input:focus,
.te-what:focus-within {
  outline: none;
  border-color: var(--el-border-color-hover);
  box-shadow: var(--pg-ring);
}
.te-input:disabled { background: var(--el-fill-color-light); color: var(--el-text-color-secondary); }
.te-what {
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  transition: border-color var(--pg-dur-fast) var(--pg-ease), box-shadow var(--pg-dur-fast) var(--pg-ease);
}
.te-what.is-disabled { background: var(--el-fill-color-light); }
/* 88 high when empty (board 40): the words, and under them one quiet line of
   what can be added — where the board writes its hint. */
.te-composer {
  min-height: 60px;
  max-height: 240px;
  overflow: auto;
  padding: 8px 10px 2px;
}
/* The editor's own floor is 90; here the words start at two lines and grow. */
.te-composer :deep(.inline-composer-document) { min-height: 50px; }
.te-what-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0 12px;
  padding: 0 10px 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.te-what-foot :deep(.link-btn) {
  height: var(--pg-line-note);
  padding: 0;
  font-size: inherit;
  line-height: inherit;
}
.te-what-foot :deep(.link-btn:not(:hover, :disabled)) { color: var(--el-text-color-secondary); }
.te-cadence { margin-bottom: 10px; }
.te-days {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 10px;
}
.te-day {
  display: flex;
  align-items: center;
  justify-content: center;
  min-width: 32px;
  height: 32px;
  padding: 0 6px;
  box-sizing: border-box;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-full);
  background: var(--el-bg-color);
  color: var(--el-text-color-regular);
  font: inherit;
  font-size: var(--pg-font-aux);
  cursor: pointer;
  transition: background-color var(--pg-dur-fast) var(--pg-ease), color var(--pg-dur-fast) var(--pg-ease), border-color var(--pg-dur-fast) var(--pg-ease);
}
.te-day:hover { border-color: var(--el-border-color-hover); }
.te-day.is-on {
  border-color: var(--pg-solid);
  background: var(--pg-solid);
  color: var(--pg-on-solid);
  font-weight: 500;
}
.te-at {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 10px;
}
.te-day-of-month { width: 112px; }
.te-date { width: 160px; }
.te-zone,
.te-quiet {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
p.te-quiet { margin: 12px 0 0; }
.te-summary {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin: 12px 0 0;
  padding: 10px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-lighter);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  overflow-wrap: anywhere;
}
/* Each sentence stays whole: when both do not fit, the line breaks between them. */
.te-sentence { display: inline-block; max-width: 100%; }
.te-sentence.is-spaced { margin-left: 0.3em; }
.te-warn {
  color: var(--pg-warning-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.te-more { margin-top: 16px; }
.te-more-toggle {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 32px;
  margin-left: -4px;
  padding: 0 4px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: none;
  color: var(--el-text-color-primary);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.te-more-toggle:hover { background: var(--el-fill-color-lighter); }
.te-chevron {
  flex: none;
  color: var(--el-text-color-secondary);
  transition: transform var(--pg-dur-fast) var(--pg-ease);
}
.te-more-toggle[aria-expanded="true"] .te-chevron { transform: rotate(90deg); color: var(--el-text-color-primary); }
.te-more-name { flex: none; font-weight: 500; }
.te-more-toggle .te-quiet { min-width: 0; overflow: hidden; font-size: var(--pg-font-note); line-height: var(--pg-line-note); text-overflow: ellipsis; white-space: nowrap; }
/* The labels' column is the board's 96, and as wide as its longest label when
   a language needs more ("When to ask me" broke over two lines). */
.te-grid {
  display: grid;
  grid-template-columns: minmax(96px, max-content) minmax(0, 1fr);
  align-items: center;
  gap: 8px 10px;
  margin-top: 8px;
}
.te-grid label {
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
}
.te-inherit { grid-column: 1 / -1; }
.te-turns { display: flex; gap: 8px; min-width: 0; }
.te-turns :deep(.el-select) { flex: 1 1 auto; min-width: 0; }
.te-foot {
  flex: none;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  min-height: 56px;
  padding: 0 16px;
  border-top: 1px solid var(--el-border-color-extra-light);
}
/* With something to say above the buttons, the bar grows and keeps its air. */
.te-foot:has(.te-error) { padding-block: 10px; }
.te-foot-gap { flex: 1 1 auto; }
.te-error {
  flex: 1 0 100%;
  margin: 0;
  color: var(--pg-danger-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  overflow-wrap: anywhere;
}
@media (max-width: 600px) {
  .te-input { height: 44px; font-size: var(--pg-font-body); }
  .te-day { min-width: 40px; height: 40px; }
  .te-grid { grid-template-columns: minmax(0, 1fr); gap: 6px; }
  .te-grid label:not(:first-child) { margin-top: 8px; }
  .te-foot :deep(.pg-btn) { flex: 1 1 0; height: 44px; }
}
</style>
