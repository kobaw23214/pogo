<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, useId, watch } from "vue";
import { formatSize } from "@/agent/fileRows";
import { failureCode, failureDetails, failureText, limitSize, problemText, serviceReason, warningText } from "@/api/webServiceErrors";
import { checkPackage, webUnitsApi, type ImportCheck, type ImportProblem, type WebUnit } from "@/api/webUnits";
import { Check, Fail, Import, Warning } from "@/components/icons/lineIcons";
import { PgButton, toast } from "@/components/base";
import VersionDiff from "./VersionDiff.vue";
import { languageName, shortPath, startLine } from "./model";
import VersionLabelField from "./VersionLabelField.vue";
import { labelProblem, labelToSend, nextLabel, normalLabel, versionName } from "./versionLabel";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";
import { usePhoneLayout } from "@/agent/phoneLayout";

/**
 * Importing a package (ui-details 53). It is sent and looked at first; what
 * would come of it is shown — a new service, the next version of the one it
 * was exported from, or why it cannot be taken — and only the button at the
 * end stores anything. Leaving before that forgets it.
 */
const props = defineProps<{ request: { file?: File; unit?: WebUnit } | null }>();
const emit = defineEmits<{ close: [] }>();
const panel = useWebServicesPanelState();
const { say, locale } = useServiceWords();
/** Phone-wide the dialog rises from the bottom, its buttons one under another, 取消 last (ui-details 66). */
const phone = usePhoneLayout();
const uid = useId();

type Stage = "pick" | "sending" | "found" | "refused";
const stage = ref<Stage>("pick"), file = shallowRef<File | null>(null), sent = ref(0), error = ref(""), busy = ref(false);
const check = shallowRef<ImportCheck | null>(null), refusals = shallowRef<{ text: string; about: string }[]>([]);
const mode = ref<"new" | "update">("new"), name = ref(""), health = ref(""), comparing = ref(false), over = ref(false);
/** What was written for what the version stored is called (versionLabel.ts), and whether anything was: till then it follows the choice of new or update. */
const typed = ref(""), labelWritten = ref(false);
const input = ref<HTMLInputElement | null>(null), pick = ref<InstanceType<typeof PgButton> | null>(null);
let controller: AbortController | undefined, ticket = 0;

const open = computed({ get: () => !!props.request, set: value => { if (!value && !busy.value) close(); } });
const limit = computed(() => panel.platform.value?.limits.package_bytes ?? 200 * 2 ** 20);
const fileName = computed(() => file.value?.name ?? "");
const updating = computed(() => stage.value === "found" && check.value?.mode === "update");
const title = computed(() => {
  if (stage.value === "refused") return say("importing.refused");
  if (updating.value && mode.value === "update") return say("importing.update", { name: check.value?.unit?.name ?? "" });
  if (stage.value === "found") return say("importing.found", { file: fileName.value });
  return props.request?.unit ? say("importing.into", { name: props.request.unit.name }) : say("importPackage");
});
watch(() => props.request, request => {
  reset();
  if (request?.file) void send(request.file);
}, { immediate: true });
function reset() {
  ticket++; controller?.abort(); discard();
  stage.value = "pick"; file.value = null; sent.value = 0; error.value = ""; busy.value = false; check.value = null; refusals.value = []; comparing.value = false; over.value = false; labelWritten.value = false;
}
/** What was looked at and not taken is forgotten on the server too. */
function discard() {
  const token = check.value?.token;
  check.value = null;
  if (token) webUnitsApi.discardImport(token).catch(() => {});
}
function close() { reset(); emit("close"); }
onBeforeUnmount(() => { ticket++; controller?.abort(); discard(); });

function choose() { input.value?.click(); }
function onPicked(event: Event) {
  const target = event.target as HTMLInputElement, chosen = target.files?.[0];
  target.value = "";
  if (chosen) void send(chosen);
}
function onDrop(event: DragEvent) {
  over.value = false;
  const dropped = event.dataTransfer?.files?.[0];
  if (dropped) void send(dropped);
}
async function send(chosen: File) {
  discard();
  const mine = ++ticket;
  file.value = chosen; error.value = ""; sent.value = 0; stage.value = "sending";
  controller?.abort();
  if (chosen.size > limit.value) { refuse([{ code: "PACKAGE_TOO_LARGE", message: "", limit: limit.value }]); return; }
  const abort = new AbortController(); controller = abort;
  try {
    const found = await checkPackage(chosen, { agent: panel.agentId.value, unit: props.request?.unit?.id, signal: abort.signal, onProgress: (loaded, total) => { if (mine === ticket && total) sent.value = loaded / total; } });
    if (mine !== ticket) { webUnitsApi.discardImport(found.token).catch(() => {}); return; }
    check.value = found; mode.value = found.mode; name.value = found.name; health.value = found.health ?? "";
    stage.value = "found";
  } catch (cause) {
    if (mine !== ticket || abort.signal.aborted) return;
    const code = failureCode(cause), details = failureDetails(cause);
    if (code === "PACKAGE_REJECTED" && Array.isArray(details.problems)) refuse(details.problems as ImportProblem[]);
    else if (code === "PACKAGE_TOO_LARGE") refuse([{ code, message: "", limit: typeof details.limit === "number" ? details.limit : limit.value }]);
    else { error.value = failureText(cause); stage.value = "pick"; }
  }
}
function refuse(problems: ImportProblem[]) {
  refusals.value = problems.map(problem => problem.code === "PACKAGE_TOO_LARGE" ? { text: say("reason.packageTooLarge", { limit: limitSize(problem.limit ?? limit.value) }), about: fileName.value } : problemText(problem));
  stage.value = "refused";
}

// ── what was found ──────────────────────────────────────────────────────────
interface Line { kind: "ok" | "warn" | "dot"; text: string; about?: string }
const language = computed(() => check.value ? languageName(check.value.profile, check.value.profile_version) : "");
const buildsIt = computed(() => !!check.value?.manifest.build?.length);
const skipped = computed(() => {
  const list = check.value?.skipped ?? [];
  if (!list.length) return null;
  const files = list.reduce((sum, entry) => sum + entry.files, 0);
  return { text: say("importing.skipped", { n: list.length, files: new Intl.NumberFormat(locale.value).format(files) }, list.length), about: list.slice(0, 6).map(entry => entry.path).join(say("listSeparator")) + (list.length > 6 ? " …" : "") };
});
const lines = computed<Line[]>(() => {
  const found = check.value;
  if (!found) return [];
  const out: Line[] = [{ kind: "ok", text: say(found.guessed ? "importing.guessedKind" : "importing.kind", { kind: language.value }), about: say("importing.size", { n: found.files, size: formatSize(found.bytes, locale.value) }, found.files) }];
  if (found.guessed) out.push({ kind: "warn", text: say("importing.guessed"), about: say("importing.guessedHint") });
  if (!found.runnable) out.push({ kind: "warn", text: say("importing.cannotStart"), about: serviceReason(found.run_problem) });
  if (found.secrets.length) out.push({ kind: "dot", text: say("importing.secrets", { n: found.secrets.length }, found.secrets.length), about: found.secrets.join(say("listSeparator")) });
  // Which version it came from is said above, where it is compared.
  for (const warning of found.warnings) if (warning.code !== "BASE_UNKNOWN") { const { text, about } = warningText(warning); out.push({ kind: "warn", text, about }); }
  if (skipped.value) out.push({ kind: "dot", ...skipped.value });
  return out;
});
const behind = computed(() => check.value?.behind ?? []);
/** What the service's newest version is called, of an update; none for a new service. */
const latest = computed(() => {
  const found = check.value;
  if (!found?.unit || mode.value !== "update") return "";
  return versionName(found.latest_label ?? found.unit.latest_version_label, found.latest ?? found.unit.latest_version);
});
/** What it is called unless written over: the next one of the day after the service it updates, the first of the day for a new one. */
const proposed = computed(() => mode.value === "update" ? check.value?.unit?.next_version_label || nextLabel(latest.value) : check.value?.next_version_label || nextLabel());
const label = computed(() => labelWritten.value ? typed.value : proposed.value);
const writeLabel = (value: string) => { typed.value = value; labelWritten.value = true; };
/** What it will be called, as the choices and the button say it: what is written where it will do. */
const next = computed(() => labelProblem(label.value, latest.value || undefined) ? proposed.value : normalLabel(label.value));
const origin = computed(() => {
  const found = check.value;
  if (!found?.unit) return "";
  return found.base ? say("importing.origin", { base: versionName(found.base_label, found.base), current: versionName(found.unit.current_version_label, found.unit.current_version) })
    : say("importing.originUnknown", { latest: versionName(found.latest_label ?? found.unit.latest_version_label, found.latest ?? found.unit.latest_version) });
});
const nameValid = computed(() => !!name.value.trim() && [...name.value.trim()].length <= 80);
const healthValid = computed(() => !health.value || /^\/(?!\/)[^\s\\]*$/.test(health.value));
const starts = computed(() => !!check.value?.runnable);
const canConfirm = computed(() => !!check.value && healthValid.value && !labelProblem(label.value, latest.value || undefined) && (mode.value === "update" ? !check.value.unchanged : nameValid.value));
const confirmLabel = computed(() => {
  if (mode.value === "update") return say("importing.storeAs", { n: next.value });
  return say(!starts.value ? "importing.only" : buildsIt.value ? "importing.andBuild" : "importing.andStart");
});
async function confirm() {
  const found = check.value;
  if (!found || !canConfirm.value || busy.value) return;
  busy.value = true; error.value = "";
  const mine = ticket;
  try {
    const result = await webUnitsApi.confirmImport(found.token, { mode: mode.value, start: starts.value, label: labelToSend(label.value, proposed.value), ...(mode.value === "new" ? { name: name.value.trim() } : {}), ...(health.value !== found.health ? { health: health.value } : {}) });
    if (mine !== ticket) { panel.imported(result); return; }
    check.value = null; // it is stored: nothing to forget
    panel.imported(result);
    if (result.unchanged) toast(say("importing.unchanged", { n: versionName(result.latest_version_label, result.latest_version) }));
    else if (result.start_error) toast(`${result.name}${say("colon")}${serviceReason(result.start_error)}`, { tone: "error" });
    busy.value = false;
    emit("close");
    panel.go({ kind: "unit", id: result.id, tab: "versions" });
  } catch (cause) {
    if (mine !== ticket) return;
    error.value = failureText(cause);
    if (failureCode(cause) === "IMPORT_EXPIRED") { check.value = null; stage.value = "pick"; }
  } finally { if (mine === ticket) busy.value = false; }
}
</script>

<template>
  <el-dialog v-model="open" :title="title" width="min(456px, calc(100vw - 32px))" append-to-body :show-close="false" :close-on-click-modal="false" :close-on-press-escape="!busy" class="web-service-import pg-sheet" modal-class="pg-sheet-modal" data-testid="web-service-import" @opened="pick?.$el?.focus()">
    <!-- 选文件 -->
    <template v-if="stage === 'pick'">
      <div class="zone" :class="{ over }" @dragenter.prevent="over = true" @dragover.prevent="over = true" @dragleave="over = false" @drop.prevent="onDrop">
        <Import class="zone-icon" />
        <span class="zone-title">{{ say('importing.dropHere') }}</span>
        <span class="zone-or">{{ say('importing.or') }}<PgButton ref="pick" size="sm" data-testid="web-service-import-pick" @click="choose">{{ say('importing.choose') }}</PgButton></span>
      </div>
      <p class="hint">{{ say('importing.hint', { size: limitSize(limit) }) }}</p>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
    </template>

    <!-- 正在看 -->
    <div v-else-if="stage === 'sending'" class="sending" role="status">
      <span class="sending-name">{{ fileName }}</span>
      <div class="bar" role="progressbar" :aria-valuenow="Math.round(sent * 100)" aria-valuemin="0" aria-valuemax="100" :aria-label="say('importing.sending')"><span :style="{ width: `${Math.round(sent * 100)}%` }" /></div>
      <p class="hint">{{ say(sent < 1 ? 'importing.sending' : 'importing.checking') }}</p>
    </div>

    <!-- 不能导入 -->
    <template v-else-if="stage === 'refused'">
      <ul class="lines" data-testid="web-service-import-problems">
        <li v-for="(problem, index) in refusals" :key="index" class="check"><Fail class="mark bad" /><span class="check-text">{{ problem.text }}<span v-if="problem.about" class="about mono">{{ problem.about }}</span></span></li>
      </ul>
      <p class="hint">{{ say('importing.nothingChanged') }}</p>
    </template>

    <!-- 看结果 -->
    <form v-else-if="check" novalidate @submit.prevent="confirm">
      <template v-if="updating">
        <p class="origin">{{ origin }}</p>
        <p v-if="check.unchanged" class="hint">{{ say('importing.same', { n: versionName(check.latest_label, check.latest ?? 0) }) }}</p>
        <ul v-else-if="check.changes?.length" class="changes" data-testid="web-service-import-changes">
          <li v-for="change in check.changes" :key="change.path"><span class="change-kind" :class="`is-${change.status}`">{{ say(`versions.${change.status}`) }}</span><span class="change-path">{{ shortPath(change.path, 44) }}</span></li>
        </ul>
        <div v-if="behind.length && mode === 'update'" class="behind" role="status">
          <Warning class="mark warn" />
          <span class="behind-text">{{ say('importing.behind', { base: versionName(check.base_label, check.base ?? 0), files: behind.slice(0, 3).map(path => shortPath(path, 30)).join(say('listSeparator')) + (behind.length > 3 ? ' …' : '') }) }}</span>
          <button v-if="check.base" type="button" class="behind-link" :aria-expanded="comparing" @click="comparing = !comparing">{{ say(comparing ? 'importing.hideDiff' : 'importing.showDiff') }}</button>
        </div>
        <div v-if="comparing && check.unit && check.latest" class="compare">
          <VersionDiff v-for="(path, index) in behind.slice(0, 20)" :key="path" :start-open="index === 0" :eager="behind.length <= 5" :unit-id="check.unit.id" :version="check.latest" :base="check.base" :path="path" status="modified" />
        </div>
      </template>
      <ul v-if="lines.length" class="lines" :class="{ after: updating }">
        <li v-for="(line, index) in lines" :key="index" class="check">
          <Check v-if="line.kind === 'ok'" class="mark ok" aria-hidden="true" />
          <Warning v-else-if="line.kind === 'warn'" class="mark warn" aria-hidden="true" />
          <span v-else class="mark dot" aria-hidden="true" />
          <span class="check-text">{{ line.text }}<span v-if="line.about" class="about">{{ line.about }}</span></span>
        </li>
      </ul>
      <fieldset v-if="updating && !request?.unit" class="modes">
        <legend class="pg-sr-only">{{ say('importing.modes') }}</legend>
        <label class="mode"><input v-model="mode" type="radio" :name="`${uid}-mode`" value="update" :disabled="check.unchanged" /><span>{{ say(!starts ? 'importing.storeOnly' : buildsIt ? 'importing.storeAndBuild' : 'importing.storeAndSwap', { n: next }) }}</span></label>
        <label class="mode"><input v-model="mode" type="radio" :name="`${uid}-mode`" value="new" /><span>{{ say('importing.asNew') }}</span></label>
      </fieldset>
      <template v-if="mode === 'new'">
        <label class="label" :for="`${uid}-name`">{{ say('newService.name') }}</label>
        <el-input :id="`${uid}-name`" v-model="name" maxlength="80" :disabled="busy" data-testid="web-service-import-name" />
        <span class="label" :id="`${uid}-start`">{{ say('importing.start') }}</span>
        <p class="fixed mono" :aria-labelledby="`${uid}-start`">{{ startLine(check.manifest) }}</p>
      </template>
      <template v-if="mode === 'new' || check.guessed">
        <label class="label" :for="`${uid}-health`">{{ say('importing.health') }}</label>
        <span class="label-hint">{{ say('importing.healthHint') }}</span>
        <el-input :id="`${uid}-health`" v-model="health" class="mono" :disabled="busy" :aria-invalid="!healthValid || undefined" data-testid="web-service-import-health" />
        <p v-if="!healthValid" class="error" role="alert">{{ say('importing.healthInvalid') }}</p>
      </template>
      <VersionLabelField v-if="mode === 'new' || !check.unchanged" :model-value="label" :latest="latest || undefined" :disabled="busy" @update:model-value="writeLabel" />
      <p v-if="error" class="error" role="alert">{{ error }}</p>
    </form>

    <input ref="input" type="file" accept=".zip,application/zip" hidden @change="onPicked" />
    <template #footer>
      <template v-if="stage === 'refused'">
        <PgButton v-if="!phone" @click="close">{{ say('closeIt') }}</PgButton>
        <PgButton variant="solid" data-testid="web-service-import-other" @click="choose">{{ say('importing.other') }}</PgButton>
        <PgButton v-if="phone" variant="text" @click="close">{{ say('closeIt') }}</PgButton>
      </template>
      <template v-else>
        <PgButton v-if="!phone" :disabled="busy" @click="close">{{ say('cancel') }}</PgButton>
        <PgButton v-if="stage === 'found'" variant="solid" :loading="busy" :disabled="!canConfirm" data-testid="web-service-import-yes" @click="confirm">{{ confirmLabel }}</PgButton>
        <PgButton v-if="phone" variant="text" :disabled="busy" @click="close">{{ say('cancel') }}</PgButton>
      </template>
    </template>
  </el-dialog>
</template>

<style scoped>
.zone { display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 6px; height: 148px; border: 1.5px dashed var(--el-border-color-hover); border-radius: var(--pg-radius-card); background: var(--el-fill-color-extra-light); }
.zone.over { border-color: var(--el-color-primary); background: var(--pg-accent-wash); }
.zone-icon { width: 20px; height: 20px; color: var(--el-text-color-regular); }
.zone-title { color: var(--el-text-color-primary); font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 500; }
.zone-or { display: flex; align-items: center; gap: 8px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.hint { margin: 10px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.error { margin: 8px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.sending { display: flex; flex-direction: column; gap: 8px; }
.sending-name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.bar { height: 4px; border-radius: 2px; background: var(--el-fill-color); overflow: hidden; }
.bar span { display: block; height: 4px; border-radius: 2px; background: var(--pg-solid); transition: width var(--pg-dur-fast) var(--pg-ease); }
.sending .hint { margin: 0; }
.lines { display: flex; flex-direction: column; gap: 8px; margin: 0; padding: 0; list-style: none; }
.lines.after { margin-top: 14px; }
.check { display: flex; align-items: flex-start; gap: 8px; color: var(--el-text-color-primary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.check-text { flex: 1 1 auto; min-width: 0; overflow-wrap: anywhere; }
.about { display: block; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.mono { font-family: var(--pg-mono); }
.mark { flex: none; width: 16px; height: 16px; margin-top: 2px; }
.mark.ok { color: var(--pg-success-text); }
.mark.warn { color: var(--pg-warning-text); }
.mark.bad { color: var(--pg-danger-text); }
.mark.dot { position: relative; }
.mark.dot::after { content: ""; position: absolute; left: 6px; top: 6px; width: 4px; height: 4px; border-radius: 50%; background: var(--el-text-color-secondary); }
.origin { margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.changes { max-height: 164px; overflow: auto; margin: 12px 0 0; padding: 0 12px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-control); list-style: none; }
.changes li { display: flex; align-items: center; gap: 8px; min-height: 32px; border-bottom: 1px solid var(--el-border-color-extra-light); }
.changes li:last-child { border-bottom: 0; }
.change-kind { flex: 0 0 auto; min-width: 32px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.change-kind.is-added { color: var(--pg-success-text); }
.change-kind.is-deleted { color: var(--pg-danger-text); }
.change-path { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.behind { display: flex; align-items: flex-start; gap: 8px; margin-top: 10px; padding: 8px 10px; border-radius: var(--pg-radius-control); background: var(--el-color-warning-light-9); color: var(--pg-warning-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.behind .mark { margin-top: 1px; }
.behind-text { flex: 1 1 auto; min-width: 0; overflow-wrap: anywhere; }
.behind-link { flex: none; min-height: 24px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: inherit; font: inherit; text-decoration: underline; text-underline-offset: 3px; cursor: pointer; }
.behind-link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.compare { max-height: 260px; overflow: auto; margin-top: 8px; }
.modes { display: flex; flex-direction: column; gap: 10px; margin: 14px 0 0; padding: 0; border: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.mode { display: flex; align-items: center; gap: 10px; color: var(--el-text-color-primary); cursor: pointer; }
.mode input { flex: none; width: 16px; height: 16px; margin: 0; accent-color: var(--pg-solid); }
.mode:has(:disabled) { color: var(--el-text-color-disabled); cursor: default; }
.label { display: block; margin: 16px 0 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; color: var(--el-text-color-primary); }
.label + :deep(.el-input) { margin-top: 6px; }
.label-hint { display: block; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.label-hint + :deep(.el-input) { margin-top: 6px; }
.fixed { margin: 6px 0 0; padding: 7px 10px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.mono :deep(.el-input__inner) { font-family: var(--pg-mono); }
</style>
