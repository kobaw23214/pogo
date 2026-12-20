<script setup lang="ts">
import { computed, defineAsyncComponent, inject, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { webUnitsApi, buildOver } from "@/api/webUnits";
import { confirmAction, PgButton, PgIconButton, PgMenu, type PgMenuEntry } from "@/components/base";
import { vTip } from "@/components/base/tip";
import { More, Server, Stop, View } from "@/components/icons/lineIcons";
import StatusDot from "./StatusDot.vue";
import { failedChecksAsk } from "./copyAsk";
import { askAgentKey, webServicesPanelKey } from "./panelKey";
import { excerptTail } from "./previewWords";
import { useServiceWords } from "./useServiceWords";
import { useWorkspaceCopy, type WorkspaceCopyContext } from "./useWorkspaceCopy";
import { useWorkspacePreview } from "./workspacePreviews";
import { nextLabel, versionName } from "./versionLabel";

const BuildOutput = defineAsyncComponent(() => import("./BuildOutput.vue"));
const MissingDeps = defineAsyncComponent(() => import("./MissingDeps.vue"));
const SaveCopyDialog = defineAsyncComponent(() => import("./SaveCopyDialog.vue"));
const WorkspaceLatest = defineAsyncComponent(() => import("./WorkspaceLatest.vue"));
const WorkspacePreviewRow = defineAsyncComponent(() => import("./WorkspacePreviewRow.vue"));

/**
 * The service bar at the top of the files panel inside a working copy (ui-details 57): the service's
 * name and "工作副本" (a collaborator's says so), where the copy started and what changed, and on the
 * right only "预览" and "存成第 N 版…" — building and testing, which storing a version does anyway, are
 * under "更多". While the preview is on, a last row says how it is; the latest build or test stays in
 * the bar until it is folded. While a file is open the bar is one row, and gives the height to it.
 */
const props = defineProps<WorkspaceCopyContext & { compact?: boolean; unsavedName?: string }>();
const emit = defineEmits<{ saved: []; changed: []; copy: [copy: import("@/api/webUnits").WorkspaceCopy | null] }>();
const { t } = useI18n();
const { say, stepName, stepTime, runningStep } = useServiceWords();
const words = (key: string, params: Record<string, unknown> = {}, count?: number) => count === undefined ? t(`webServicePanel.copy.${key}`, params) : t(`webServicePanel.copy.${key}`, params, count);
const panel = inject(webServicesPanelKey, null);
/** Words for the Agent, into the input box unsent, the way the rest of the right column puts them (ui-details 59). */
const ask = inject(askAgentKey, null);
const { copy, run, output, latestOpen, stale, unresolved, confirmation, busy, notice, problem, disabled, retryAction, refresh, build, save, confirmActivation, cancelBuild } =
  useWorkspaceCopy(props, say, () => emit("saved"), () => emit("changed"));
watch(copy, value => emit("copy", value), { immediate: true });

const preview = useWorkspacePreview(() => copy.value?.can_preview && props.active ? { sid: props.sid, serviceId: copy.value.service_id, root: copy.value.project_root } : null);
const previewOn = computed(() => preview.started.value || preview.preview.value?.state === "failed");
const now = ref(Date.now());
const tick = setInterval(() => { now.value = Date.now(); }, 1000);
onBeforeUnmount(() => clearInterval(tick));

/** What the versions are called (versionLabel.ts): the newest, the one the copy was made from, and the next one stored unless it is called otherwise. */
const latestLabel = computed(() => copy.value ? versionName(copy.value.latest_version_label, copy.value.latest_version) : "");
const basedLabel = computed(() => copy.value ? versionName(copy.value.based_on_label, copy.value.based_on) : "");
const next = computed(() => copy.value?.next_version_label || nextLabel(latestLabel.value));
const unchanged = computed(() => !!copy.value && !copy.value.changed_count);
/** Why the main button cannot store a version now, "" where it can. */
const notYet = computed(() => {
  const c = copy.value;
  if (!c) return "";
  if (props.unsaved) return props.unsavedName ? words("unsaved", { name: props.unsavedName }) : say("workspace.unsavedFile");
  if (stale.value) return words("behindPlain", { n: latestLabel.value });
  if (unchanged.value) return words("same", { n: basedLabel.value });
  return "";
});
const saveOff = computed(() => !!notYet.value || disabled.value);
/** The line under the name: where the copy started, and what is to be done before it can be stored. */
const second = computed(() => {
  const c = copy.value!;
  if (props.unsaved) return { text: notYet.value, warn: true };
  if (stale.value) return { text: [words("from", { n: basedLabel.value }), words("latest", { n: latestLabel.value })].join(" · "), warn: true };
  if (unchanged.value) return { text: words("same", { n: basedLabel.value }), warn: false };
  const parts = [words("from", { n: basedLabel.value }), words("changed", { n: c.changed_count }, c.changed_count)];
  if (!c.can_activate) parts.push(words("editorNote"));
  return { text: parts.join(" · "), warn: false };
});
/** "UploadController.java、EnrichService.java" — the files both sides changed, by name. */
const bothChanged = computed(() => {
  const c = copy.value;
  const paths = unresolved.value.length ? unresolved.value : c?.conflicts ?? [];
  const names = paths.slice(0, 3).map(path => path.split("/").pop() || path).join(say("listSeparator"));
  const total = unresolved.value.length || paths.length + (c?.conflicts_omitted ?? 0);
  return !names ? "" : total > 3 ? words("filesAndMore", { list: names, n: total }) : names;
});
const menu = computed<PgMenuEntry[]>(() => [
  { key: "build", label: words("build"), disabled: disabled.value },
  { key: "test", label: words("test"), disabled: disabled.value },
  ...(previewOn.value ? [{ separator: true as const }, { key: "stopPreview", label: words("previewStop"), icon: Stop, disabled: preview.busy.value }] : []),
]);
function choose(key: string) {
  if (key === "build" || key === "test") void build(key);
  else if (key === "stopPreview") void preview.stop().catch(() => undefined);
}

// ── storing ─────────────────────────────────────────────────────────────────
const dialog = ref<"" | "save" | "resolve">("");
function openSave(resolve: boolean) {
  if (resolve ? disabled.value : saveOff.value) return;
  dialog.value = resolve ? "resolve" : "save";
}
async function stored(request: { note: string; activate: boolean; label: string }) {
  const resolve = dialog.value === "resolve";
  await save(request.activate, resolve, request.note, request.label);
  if (!problem.value) dialog.value = "";
}
/**
 * Stored, to be put in use, and its build or tests did not pass: asked once more (ui-details 57, as 54).
 * Focus starts on 先不换, so Enter keeps what runs; on a phone the box rises from the bottom (66).
 */
watch(confirmation, async (asked) => {
  if (!asked) return;
  const yes = await confirmAction(failedChecksAsk(asked.result, basedLabel.value, words, say("listSeparator")));
  if (confirmation.value !== asked) return;
  if (yes) confirmActivation(); else confirmation.value = null;
});

// ── the preview ─────────────────────────────────────────────────────────────
const previewProblem = ref("");
function openTab() {
  const c = copy.value;
  if (!c || !panel) return;
  panel.openPreview({ sid: props.sid, serviceId: c.service_id, root: c.project_root, name: c.name, label: t("webServicePanel.previewTab.label", { name: c.name }) });
}
async function previewNow() {
  const c = copy.value;
  if (!c || preview.busy.value) return;
  previewProblem.value = "";
  try {
    if (!preview.started.value) await preview.start();
    openTab();
  } catch { previewProblem.value = preview.problem.value; }
}

// ── the latest build or test ────────────────────────────────────────────────
const folded = ref(false);
watch(() => run.value?.build_id, () => { folded.value = false; output.value = false; });
const running = computed(() => !!run.value && !buildOver(run.value));
const failedStep = computed(() => run.value?.steps.find(step => step.state === "failed"));
const result = computed(() => {
  const r = run.value;
  if (!r) return { text: "", dot: "stopped" as const, tone: "" };
  if (!buildOver(r)) {
    const step = runningStep(r);
    return { text: [words(r.purpose === "test" ? "testing" : "building"), step ? stepName(step, r.steps) : "", step ? stepTime(step, now.value) : ""].filter(Boolean).join(" · "), dot: "starting" as const, tone: "" };
  }
  if (r.state === "succeeded") {
    const tests = r.tests, all = tests ? tests.passed + tests.failed : 0;
    return { text: all ? words("tested", { passed: tests!.passed, all }) : words("built"), dot: "running" as const, tone: "" };
  }
  if (r.state === "cancelled") return { text: words("cancelled"), dot: "stopped" as const, tone: "" };
  const step = failedStep.value;
  const key = step?.kind === "test" ? "testFailedAt" : "failedAt";
  return { text: step ? words(key, { step: stepName(step, r.steps) }) : words("failedPlain"), dot: "failed" as const, tone: "red" };
});
const excerpt = computed(() => excerptTail(run.value?.excerpt ?? "", 12));
function askFix() {
  const c = copy.value, r = run.value;
  if (!c || !r) return;
  const step = failedStep.value;
  ask?.(words("fixBuild", { name: c.name, step: step ? stepName(step, r.steps) : words("build"), excerpt: excerptTail(r.excerpt ?? "", 8) }).replace(/\n{2,}/g, "\n"));
}
</script>

<template>
  <section v-if="copy" class="service-bar" :class="{ compact }" role="region" :aria-label="words('region', { name: copy.name })" data-testid="web-service-workspace-bar">
    <div class="head">
      <span class="glyph" aria-hidden="true"><Server /></span>
      <div class="names">
        <div class="first">
          <strong class="name">{{ copy.name }}</strong>
          <span class="tag" data-testid="workspace-tag">{{ words(copy.can_activate ? "tag" : "tagEditor") }}</span>
          <span v-if="compact" class="sub inline">{{ unchanged ? words("same", { n: basedLabel }) : words("changed", { n: copy.changed_count }, copy.changed_count) }}</span>
        </div>
        <p v-if="!compact" class="sub" :class="{ warn: second.warn }" data-testid="workspace-line">{{ second.text }}</p>
      </div>
      <div class="acts">
        <PgButton size="sm" :loading="preview.busy.value" :disabled="!copy.can_preview || (!preview.started.value && unsaved)" data-testid="workspace-preview-open" @click="previewNow"><template #icon><View /></template>{{ words("preview") }}</PgButton>
        <template v-if="!compact">
          <PgButton size="sm" variant="solid" class="save" :aria-disabled="saveOff ? 'true' : undefined" :loading="busy === 'version'" v-tip="notYet || undefined" data-testid="workspace-save" @click="openSave(false)">{{ words("saveAs", { n: next }) }}</PgButton>
          <PgMenu :items="menu" :label="words('moreNamed', { name: copy.name })" placement="bottom-end" @select="choose">
            <template #trigger="{ props: bind }">
              <PgIconButton v-bind="bind" :size="28" :icon-size="16" :label="words('moreNamed', { name: copy.name })" :tip="words('more')" data-testid="workspace-more"><More /></PgIconButton>
            </template>
          </PgMenu>
        </template>
      </div>
    </div>

    <div v-if="stale && !compact" class="behind" role="status">
      <p>{{ bothChanged ? words("behind", { n: latestLabel, files: bothChanged }) : words("behindPlain", { n: latestLabel }) }}</p>
      <div class="behind-acts">
        <PgButton size="sm" data-testid="workspace-inspect-latest" @click="latestOpen = true">{{ words("inspect", { n: latestLabel }) }}</PgButton>
        <PgButton size="sm" :disabled="disabled" data-testid="workspace-save-resolved" @click="openSave(true)">{{ words("resolve", { n: next }) }}</PgButton>
      </div>
    </div>

    <WorkspacePreviewRow v-if="previewOn && preview.preview.value" :preview="preview.preview.value" :since="preview.since.value" :problem="previewProblem" @open="openTab" />
    <p v-else-if="previewProblem" class="problem" role="alert">{{ previewProblem }}</p>

    <div v-if="run && !compact" class="result" :class="result.tone && `is-${result.tone}`" data-testid="workspace-build-result">
      <div class="result-line">
        <StatusDot :tone="result.dot" />
        <span class="what" role="status">{{ result.text }}</span>
        <PgButton v-if="running" size="sm" variant="text" :loading="busy === 'cancel'" data-testid="workspace-build-cancel" @click="cancelBuild">{{ words("cancel") }}</PgButton>
        <PgButton v-else size="sm" variant="text" :aria-expanded="!folded" @click="folded = !folded">{{ words(folded ? "unfold" : "fold") }}</PgButton>
      </div>
      <template v-if="!running && !folded">
        <MissingDeps v-if="run.missing?.length" :run="run" :admin="panel?.admin.value" />
        <pre v-if="run.state !== 'succeeded' && excerpt" class="excerpt">{{ excerpt }}</pre>
        <div v-if="run.state === 'failed' || run.state === 'timed-out' || run.steps.length" class="result-acts">
          <PgButton v-if="(run.state === 'failed' || run.state === 'timed-out') && ask" size="sm" data-testid="workspace-ask-fix" @click="askFix">{{ words("askFix") }}</PgButton>
          <PgButton v-if="run.steps.length" size="sm" variant="text" :aria-expanded="output" @click="output = !output">{{ words("output") }}</PgButton>
        </div>
        <BuildOutput v-if="output" :key="run.build_id" :run="run" :read="(step, cursor, signal) => webUnitsApi.buildLogs(copy!.service_id, run!.build_id, step, cursor, signal)" />
      </template>
    </div>

    <p v-if="notice && !compact" class="notice" role="status">{{ notice }}</p>
    <p v-if="problem" role="alert" class="problem">{{ problem }} <PgButton v-if="retryAction" size="sm" @click="retryAction()">{{ say("retry") }}</PgButton></p>

    <SaveCopyDialog v-if="dialog" :open="!!dialog" :copy="copy" :resolve="dialog === 'resolve'" :busy="busy === 'version'" @close="dialog = ''" @save="stored" />
    <WorkspaceLatest v-if="latestOpen && stale" :copy="copy" @close="latestOpen = false" />
  </section>
  <p v-else-if="insideOpenedCopy && active && problem" class="service-bar problem" role="alert">{{ problem }} <PgButton size="sm" @click="refresh">{{ say("retry") }}</PgButton></p>
</template>

<style scoped>
.service-bar { flex: none; max-height: 60%; overflow: auto; border-bottom: 1px solid var(--el-border-color-light); background: var(--el-bg-color); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); container-type: inline-size; }
.head { display: flex; align-items: center; gap: 10px; min-height: 66px; padding: 8px 10px 8px 14px; box-sizing: border-box; min-width: 0; }
.compact .head { min-height: 40px; padding-top: 4px; padding-bottom: 4px; }
.glyph { flex: none; display: inline-flex; width: 16px; height: 16px; color: var(--el-text-color-secondary); }
.glyph :deep(svg) { width: 16px; height: 16px; }
.names { flex: 1 1 auto; min-width: 0; }
.first { display: flex; align-items: center; gap: 8px; min-width: 0; }
.name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; color: var(--el-text-color-primary); }
.tag { flex: none; padding: 0 6px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.sub { margin: 2px 0 0; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.sub.inline { margin: 0; }
.sub.warn { color: var(--pg-warning-text); white-space: normal; }
.acts { flex: none; display: flex; align-items: center; gap: 6px; }
.save[aria-disabled="true"], .save[aria-disabled="true"]:hover { border-color: var(--el-fill-color-dark); background: var(--el-fill-color-dark); color: var(--el-bg-color); cursor: default; }
.behind { margin: 0 12px 10px 14px; padding: 8px 10px; border-radius: var(--pg-radius-control); background: var(--el-color-warning-light-9); color: var(--pg-warning-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.behind p { margin: 0; }
.behind-acts { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 8px; }
.result { border-top: 1px solid var(--el-border-color-lighter); padding: 0 12px 0 14px; font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.result-line { display: flex; align-items: center; gap: 8px; min-height: 36px; min-width: 0; }
.result-line .what { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-primary); }
.is-red .result-line .what { color: var(--pg-danger-text); font-weight: 500; }
.excerpt { margin: 0 0 8px; padding: 8px 10px; max-height: 12em; overflow: auto; border-radius: var(--pg-radius-control); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: 1.55; white-space: pre-wrap; overflow-wrap: anywhere; }
.result-acts { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-bottom: 10px; }
.notice { margin: 0; padding: 0 12px 8px 14px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.problem { margin: 0; padding: 0 12px 8px 14px; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
p.service-bar.problem { padding: 8px 12px; }
/* A phone's width (13, 66): the name, where it started, then the two buttons side by side, 44 high, the main one two thirds. */
@container (max-width: 430px) {
  .service-bar:not(.compact) .head { flex-wrap: wrap; row-gap: 10px; }
  .service-bar:not(.compact) .acts { flex: 1 1 100%; }
  .service-bar:not(.compact) .acts > .pg-btn { flex: 1 1 0; min-height: 44px; }
  .service-bar:not(.compact) .acts > .save { flex: 2 1 0; }
}
</style>
