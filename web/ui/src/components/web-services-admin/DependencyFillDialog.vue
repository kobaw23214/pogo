<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, triggerRef, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import { usePhoneLayout } from "@/agent/phoneLayout";
import type { FillFile, FillPlan, FillTarget } from "@/api/webDependencies";
import type { CapabilityView } from "@/api/webServicesAdmin";
import { PgButton, PgSegmented } from "@/components/base";
import { Clock, Upload, Warning } from "@/components/icons/lineIcons";
import DialogSteps from "./DialogSteps.vue";
import FillFiles, { type FillRow } from "./FillFiles.vue";
import FillOutcome from "./FillOutcome.vue";
import { adminProblem, dependencyReason } from "./adminProblem";
import { sayBytes, sayNames } from "./amounts";
import { sayMachine } from "./fillMachine";
import type { DependencyFillStore } from "./useDependencyFill";
import "./depsDialog.scss";

/**
 * Filling in (ui-details 64): four steps. ① the files (a list of misses, lock
 * files, Maven projects); ② what each was read as, said back before anything
 * is got, and for which machine, which a list of misses chooses; ③ what is
 * got while it comes, which goes on when the dialog is closed; ④ what it came
 * to, why what was not got was not, and the file to take back.
 */
const props = defineProps<{ open: boolean; view: boolean; store: DependencyFillStore; types?: CapabilityView | null }>();
const emit = defineEmits<{ close: []; download: [] }>();
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}, n = 1) => t(`webServiceSettings.fill.dialog.${key}`, params, n);
const size = (bytes: number) => sayBytes(t, String(locale.value), bytes);
const count = (n: number) => new Intl.NumberFormat(String(locale.value)).format(n);
const kindName = (kind: string) => t(`webServiceSettings.repos.name.${kind}`);
const uid = useId();
const phone = usePhoneLayout();

const MAX_BYTES = 32 * 1024 * 1024;
const PYTHONS = ["3.9", "3.10", "3.11", "3.12", "3.13"];

interface Chosen {
  key: string;
  file: File;
  content: string | null;
}

const chosen = shallowRef<Chosen[]>([]);
const over = ref(false);
const input = ref<HTMLInputElement | null>(null);
const body = ref<HTMLElement | null>(null);
const tooLarge = ref(false);
/** The Python of the runner's own images, where it says. */
const runnerPython = computed(() => /^(\d+\.\d+)/.exec(props.types?.profiles.find((row) => row.profile === "python-web")?.version ?? "")?.[1] ?? "");
const arch = ref<FillTarget["arch"]>("amd64");
const python = ref("");
/** The target as a list of misses says it, until it is changed by hand. */
const byList = ref("");
const plan = shallowRef<FillPlan | null>(null);
const planning = ref(false);
const planError = ref("");
const starting = ref(false);
const startError = ref("");
/** After a fill was begun here, or when it was asked to be shown: the fill, not the choice. */
const showing = ref<"choose" | "fill">("choose");

const fill = computed(() => props.store.fill.value);
const stage = computed<"choose" | "running" | "done">(() => {
  if (fill.value?.state === "running") return "running";
  return showing.value === "fill" && fill.value ? "done" : "choose";
});
const step = computed(() => (stage.value === "running" ? 2 : stage.value === "done" ? 3 : chosen.value.length ? 1 : 0));
const steps = computed(() => [say("step.files"), say("step.read"), say("step.running"), say("step.done")]);
const shown = computed({ get: () => props.open, set: (on) => { if (!on && props.open && !starting.value) emit("close"); } });

watch(() => props.open, (now) => {
  if (!now) return;
  showing.value = props.view ? "fill" : "choose";
  python.value ||= runnerPython.value;
  planError.value = startError.value = "";
}, { immediate: true });
// What is said first in each part is where the keyboard is.
watch(stage, () => void nextTick(() => body.value?.focus?.()));

// ── choosing ────────────────────────────────────────────────────────────────
const target = computed<FillTarget>(() => ({ os: "linux", arch: arch.value, ...(python.value ? { python: python.value } : {}) }));
const archOptions = computed(() => (["amd64", "arm64"] as const).map((value) => ({ value, label: say(`arch.${value}`) })));
const pythonOptions = computed(() => ["", ...new Set([...PYTHONS, runnerPython.value, python.value].filter(Boolean))].sort().map((value) => ({ value, label: value || say("pythonAny") })));
const rows = computed<FillRow[]>(() => {
  const read = chosen.value.filter((row) => row.content !== null);
  return chosen.value.map((row) => ({ key: row.key, name: row.file.name, source: row.content === null ? undefined : plan.value?.sources[read.indexOf(row)] }));
});
const wantsPython = computed(() => rows.value.some((row) => row.source?.form === "requirements" || row.source?.target?.python) || !!plan.value?.things.some((thing) => thing.kind === "pypi" && thing.count));
const usable = computed(() => rows.value.some((row) => row.source && (row.source.things > 0 || row.source.form === "pom")));
const unreachable = computed(() => sayNames((plan.value?.unreachable ?? []).map(kindName), String(locale.value), 4));
const total = computed(() => (plan.value?.things ?? []).reduce((sum, thing) => sum + thing.count, 0));
/** A list of misses says what machine it is of: the target is that, until it is changed by hand. */
const listTarget = computed(() => rows.value.find((row) => row.source?.target)?.source?.target);
watch(listTarget, (said) => {
  if (!said) return;
  arch.value = said.arch;
  python.value = said.python ?? "";
  byList.value = sayMachine(t, String(locale.value), said);
});
watch([arch, python], () => {
  const said = listTarget.value;
  if (said && (said.arch !== arch.value || (said.python ?? "") !== python.value)) byList.value = "";
});

async function add(list: FileList | File[] | null | undefined) {
  const files = [...(list ?? [])];
  if (!files.length) return;
  tooLarge.value = false;
  const next = chosen.value.filter((row) => !files.some((file) => file.name === row.file.name));
  const sum = next.reduce((all, row) => all + row.file.size, 0) + files.reduce((all, file) => all + file.size, 0);
  if (sum > MAX_BYTES) {
    tooLarge.value = true;
    return;
  }
  const added = files.map((file) => ({ key: `${file.name}:${file.size}:${file.lastModified}`, file, content: null as string | null }));
  chosen.value = [...next, ...added];
  await Promise.all(added.map(async (row) => {
    try {
      row.content = await row.file.text();
    } catch {
      row.content = "";
    }
  }));
  triggerRef(chosen);
}
function onPicked(event: Event) {
  const target = event.target as HTMLInputElement;
  void add(target.files);
  target.value = "";
}
function onDrop(event: DragEvent) {
  over.value = false;
  void add(event.dataTransfer?.files);
}
function remove(row: FillRow) {
  chosen.value = chosen.value.filter((other) => other.key !== row.key);
  tooLarge.value = false;
}

const requestFiles = (): FillFile[] => chosen.value.filter((row) => row.content !== null).map((row) => ({ name: row.file.name, content: row.content! }));
let planTimer: ReturnType<typeof setTimeout> | undefined;
let planAbort: AbortController | null = null;
watch([chosen, target], () => {
  clearTimeout(planTimer);
  planAbort?.abort();
  planError.value = "";
  const files = requestFiles();
  if (!files.length) {
    plan.value = null;
    planning.value = false;
    return;
  }
  planning.value = true;
  planTimer = setTimeout(async () => {
    const mine = new AbortController();
    planAbort = mine;
    try {
      const next = await props.store.api.planFill(files, target.value, mine.signal);
      if (!mine.signal.aborted) plan.value = next;
    } catch (cause) {
      if (!mine.signal.aborted) {
        plan.value = null;
        planError.value = say("planFailed", { reason: reasonOf(cause) });
      }
    } finally {
      if (planAbort === mine) planning.value = false;
    }
  }, 200);
});
onBeforeUnmount(() => {
  clearTimeout(planTimer);
  planAbort?.abort();
});

function reasonOf(cause: unknown): string {
  const problem = adminProblem(cause);
  switch (problem.code) {
    case "BUSY":
      return say("busy");
    case "NOTHING_TO_FILL":
      return say("nothing");
    case "PROXY_TOO_OLD":
      return t("webServiceSettings.fill.tooOld");
    default:
      return dependencyReason(problem);
  }
}

async function start() {
  if (starting.value || !usable.value || planning.value) return;
  starting.value = true;
  startError.value = "";
  try {
    await props.store.start(requestFiles(), target.value);
    showing.value = "fill";
  } catch (cause) {
    startError.value = say("failedToStart", { reason: reasonOf(cause) });
  } finally {
    starting.value = false;
  }
}

// ── a fill ──────────────────────────────────────────────────────────────────
const share = computed(() => (fill.value && fill.value.found ? Math.min(1, fill.value.done / fill.value.found) : 0));
const current = computed(() => (fill.value?.current ?? []).map((id) => {
  const [kind, ...rest] = id.split("/");
  return { kind: kindName(kind ?? ""), thing: rest.join("/") };
}));
const tiles = computed(() => {
  const now = fill.value;
  if (!now) return [];
  return [
    { key: "fetched", n: count(now.fetched), label: say("tile.fetched") },
    { key: "present", n: count(now.present), label: say("tile.present") },
    { key: "failed", n: count(now.failed), label: say("tile.failed"), warn: now.failed > 0 },
    { key: "bytes", n: size(now.bytes), label: say("tile.bytes") },
  ];
});
const stopping = ref(false);
async function stop() {
  stopping.value = true;
  try {
    await props.store.stop();
  } catch {
    // It ends by itself as well; the card says how it stands.
  } finally {
    stopping.value = false;
  }
}

function again() {
  showing.value = "choose";
}
</script>

<template>
  <el-dialog v-model="shown" :title="say('title')" width="min(560px, calc(100vw - 32px))" class="deps-dialog" append-to-body :show-close="false" :close-on-click-modal="stage !== 'choose' || !chosen.length" :close-on-press-escape="!starting" data-testid="ws-admin-fill-dialog">
    <div ref="body" class="fill" tabindex="-1">
      <DialogSteps :steps="steps" :current="step" />
      <template v-if="stage === 'choose'">
        <PgButton v-if="phone" block data-testid="ws-admin-fill-pick" @click="input?.click()">{{ say(chosen.length ? "chooseMore" : "choose") }}</PgButton>
        <div v-else class="zone" :class="{ 'is-over': over, 'is-compact': chosen.length }" @dragenter.prevent="over = true" @dragover.prevent="over = true" @dragleave="over = false" @drop.prevent="onDrop">
          <Upload class="zone__icon" aria-hidden="true" />
          <span class="zone__title">{{ say("drop") }}</span>
          <span class="zone__or">{{ say("or") }}<PgButton size="sm" data-testid="ws-admin-fill-pick" @click="input?.click()">{{ say(chosen.length ? "chooseMore" : "choose") }}</PgButton></span>
        </div>
        <p v-if="!chosen.length" class="hint">{{ say("accepts") }}</p>
        <p v-if="tooLarge" class="error" role="alert">{{ say("tooLarge", { size: size(MAX_BYTES) }) }}</p>

        <template v-if="chosen.length">
          <FillFiles :rows="rows" @remove="remove" />

          <div class="target">
            <span class="target__label">{{ say("target") }}</span>
            <div class="target__row">
              <PgSegmented v-model="arch" :options="archOptions" :label="say('target')" size="sm" data-testid="ws-admin-fill-arch" />
              <template v-if="wantsPython">
                <label :for="`${uid}-python`" class="target__label is-inline">{{ say("python") }}</label>
                <el-select :id="`${uid}-python`" v-model="python" class="target__select" data-testid="ws-admin-fill-python">
                  <el-option v-for="option in pythonOptions" :key="option.value" :value="option.value" :label="option.label" />
                </el-select>
              </template>
            </div>
            <p class="hint" data-testid="ws-admin-fill-target-hint">{{ byList ? say("byList", { machine: byList }) : say("targetHint") }}</p>
          </div>
          <p v-if="unreachable" class="warn" data-testid="ws-admin-fill-unreachable"><Warning class="warn__mark" aria-hidden="true" /><span>{{ say("unreachable", { kinds: unreachable }) }}</span></p>
        </template>
        <p v-if="planError || startError" class="error" role="alert">{{ startError || planError }}</p>
      </template>

      <template v-else-if="stage === 'running' && fill">
        <p class="headline" role="status"><span>{{ say("runningTitle") }}</span><span class="headline__count" data-testid="ws-admin-fill-progress">{{ say("progressOf", { done: count(fill.done), found: count(fill.found) }) }}</span></p>
        <div class="bar" role="progressbar" :aria-valuenow="Math.round(share * 100)" aria-valuemin="0" aria-valuemax="100" :aria-label="say('runningTitle')" :aria-valuetext="say('progressOf', { done: count(fill.done), found: count(fill.found) })"><span :style="{ width: `${share * 100}%` }" /></div>
        <ul class="tiles">
          <li v-for="tile in tiles" :key="tile.key" class="tile" :class="{ 'is-warn': tile.warn }" :data-tile="tile.key"><span class="tile__n">{{ tile.n }}</span><span class="tile__label">{{ tile.label }}</span></li>
        </ul>
        <div v-if="current.length" class="now">
          <span class="now__label">{{ say("now") }}</span>
          <ul class="now__list">
            <li v-for="(row, i) in current" :key="i"><span class="now__kind">{{ row.kind }}</span><span class="now__thing">{{ row.thing }}</span></li>
          </ul>
        </div>
        <p class="background"><Clock class="background__mark" aria-hidden="true" />{{ say("background") }}</p>
      </template>

      <FillOutcome v-else-if="fill" :fill="fill" />
    </div>
    <input ref="input" type="file" multiple hidden data-testid="ws-admin-fill-file" @change="onPicked" />
    <template #footer>
      <div class="foot">
        <template v-if="stage === 'choose'">
          <span v-if="total && chosen.length" class="foot__total">{{ say("total", { n: count(total) }, total) }}</span>
          <PgButton :disabled="starting" @click="emit('close')">{{ t("common.cancel") }}</PgButton>
          <PgButton variant="solid" :loading="starting" :disabled="!usable || planning" data-testid="ws-admin-fill-start" @click="start">{{ phone && total ? say("startWith", { n: count(total) }, total) : say("start") }}</PgButton>
        </template>
        <template v-else-if="stage === 'running'">
          <PgButton danger :loading="stopping" data-testid="ws-admin-fill-stop" @click="stop">{{ say("stop") }}</PgButton>
          <PgButton variant="solid" @click="emit('close')">{{ say("hideDialog") }}</PgButton>
        </template>
        <template v-else>
          <PgButton class="foot__again" data-testid="ws-admin-fill-again" @click="again">{{ say("again") }}</PgButton>
          <PgButton @click="emit('close')">{{ say("close") }}</PgButton>
          <PgButton variant="solid" :disabled="!fill?.entries" data-testid="ws-admin-fill-download" @click="emit('download')">{{ say("package") }}</PgButton>
        </template>
      </div>
    </template>
  </el-dialog>
</template>

<style scoped>
.fill {
  display: flex;
  flex-direction: column;
  outline: none;
  color: var(--el-text-color-primary);
}

.zone {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: 22px 16px;
  border: 1px dashed var(--el-border-color-darker);
  border-radius: var(--pg-radius-card);
  background: var(--el-fill-color-extra-light);
  text-align: center;
}

.zone.is-compact {
  flex-direction: row;
  justify-content: center;
  gap: 10px;
  padding: 10px 16px;
}

.zone.is-over {
  border-color: var(--el-color-primary);
  background: var(--pg-accent-wash);
}

.zone__icon {
  width: 18px;
  height: 18px;
  color: var(--el-text-color-secondary);
}

.zone__title {
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
}

.zone__or {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.hint,
.error {
  margin: 8px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.error {
  color: var(--pg-danger-text);
}

.warn {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  margin: 12px 0 0;
  padding: 10px 12px;
  border: 1px solid var(--el-color-warning-light-7);
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
  color: var(--pg-warning-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.warn__mark {
  flex: none;
  width: 14px;
  height: 14px;
  margin-top: 2px;
}

.target {
  margin-top: 16px;
}

.target__label {
  display: block;
  margin-bottom: 6px;
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
}

.target__label.is-inline {
  display: inline;
  margin: 0 0 0 12px;
}

.target__row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.target__select {
  width: 120px;
}

.headline {
  display: flex;
  align-items: baseline;
  gap: 10px;
  margin: 0 0 8px;
  font-size: var(--pg-font-ui);
  font-weight: 600;
  line-height: var(--pg-line-ui);
}

.headline__count {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-weight: 400;
  font-variant-numeric: tabular-nums;
}

.bar {
  height: 4px;
  overflow: hidden;
  border-radius: 2px;
  background: var(--el-fill-color);
}

.bar span {
  display: block;
  height: 4px;
  border-radius: 2px;
  background: var(--pg-solid);
  transition: width var(--pg-dur-mid) var(--pg-ease);
}

.tiles {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
  margin: 14px 0 0;
  padding: 0;
  list-style: none;
}

.tile {
  display: flex;
  flex-direction: column;
  padding: 10px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
}

.tile__n {
  font-size: var(--pg-font-body);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  line-height: var(--pg-line-ui);
}

.tile__label {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.tile.is-warn .tile__n {
  color: var(--pg-warning-text);
}

.now {
  margin-top: 14px;
}

.now__label {
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
}

.now__list {
  margin: 4px 0 0;
  padding: 0;
  list-style: none;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.now__list li {
  display: flex;
  gap: 10px;
  min-width: 0;
}

.now__kind {
  flex: none;
  min-width: 48px;
  color: var(--el-text-color-secondary);
}

.now__thing {
  min-width: 0;
  overflow: hidden;
  font-family: var(--pg-mono);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.background {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  margin: 14px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.background__mark {
  flex: none;
  width: 13px;
  height: 13px;
  margin-top: 2px;
}

.foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

.foot__total {
  align-self: center;
  margin-inline-end: auto;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-variant-numeric: tabular-nums;
}

.foot__again {
  margin-inline-end: auto;
}

@media (prefers-reduced-motion: reduce) {
  .bar span {
    transition: none;
  }
}

@media (max-width: 599px) {
  .tiles {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .target__row :deep(.pg-seg) {
    width: 100%;
  }

  .target__label.is-inline {
    margin-left: 0;
  }

  .foot__total {
    display: none;
  }
}
</style>
