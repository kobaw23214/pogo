<script setup lang="ts">
import { computed, inject, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import { copyPlainText } from "@/agent/copyText";
import { failureText } from "@/api/webServiceErrors";
import type { AvailableVersion, BuildRun, MissingDependency } from "@/api/webUnits";
import { PgButton, toast, vTip } from "@/components/base";
import { ChatSquare, Copy, Download } from "@/components/icons/lineIcons";
import { canSwitch, openDependencyFill, shortName, SHOWN_MISSING, SHOWN_VERSIONS, switchDraft } from "./missingDeps";
import { askAgentKey } from "./panelKey";
import { useServiceWords } from "./useServiceWords";

/**
 * What a build that failed did not get (ui-details 59): a line each, with what
 * it asked for, why it is not here and the versions that builds here do get;
 * then the two ways on. A, the quick one: the Agent takes a version that is
 * here, and what it is told goes into the input box for the person to read
 * first. B: the version asked for is brought in with "补齐依赖", by an
 * administrator, from a Pogo that reaches the repositories. Anybody who sees
 * the build may download the list for that.
 */
const props = defineProps<{
  run: BuildRun;
  admin?: boolean;
  /** The service, and the version that was built, for what the Agent is told. */
  name?: string;
  /** What it is called (versionLabel.ts). */
  version?: string;
  /** Downloads the build's list of misses; none where it cannot be had. */
  download?: () => Promise<unknown>;
}>();
const { t } = useI18n();
const { say } = useServiceWords();
const ask = inject(askAgentKey, null);
const headId = useId(), nextId = useId();

const items = computed<MissingDependency[]>(() => props.run.missing ?? []);
const all = ref(false);
const listed = computed(() => (all.value ? items.value : items.value.slice(0, SHOWN_MISSING)));
const hidden = computed(() => items.value.length - listed.value.length);
const dot = computed(() => say("build.missing.dot"));
const kindName = (kind: string) => (["maven", "go", "pypi", "npm"].includes(kind) ? t(`webServiceSettings.repos.name.${kind}`) : kind);
/** Why it was not got: the two of a library that has not got it, or what the repository did. */
const FAILURES = ["unauthorized", "timeout", "unreachable", "dns", "tls", "error", "file-host", "busy", "too-large", "disk", "address", "bad-answer", "mismatch"];
function reason(item: MissingDependency): string {
  // That there is no version of it at all says more than that the one asked for is not here.
  if ((item.reason === "absent" || item.reason === "no-match") && item.available?.length === 0) return say("build.missing.none");
  if (item.reason === "absent" || item.reason === "no-match") return say(`build.missing.why.${item.reason}`);
  return FAILURES.includes(item.reason) ? t(`webServiceSettings.fill.why.${item.reason}`) : say("build.missing.why.other");
}
const shown = (item: MissingDependency) => (item.available ?? []).slice(0, SHOWN_VERSIONS);
const more = (item: MissingDependency) => Math.max(0, (item.available?.length ?? 0) - SHOWN_VERSIONS) + (item.more_available ?? 0);
const where = (version: AvailableVersion) => say(version.elsewhere ? "build.missing.whereElsewhere" : version.base ? "build.missing.whereBase" : "build.missing.whereCache");
/** On hover: where it is kept, and what a click does. */
function tip(version: AvailableVersion): string {
  if (version.elsewhere) return say("build.missing.tipElsewhere");
  const kept = say(version.base ? "build.missing.tipBase" : "build.missing.tipCache");
  return ask ? say("build.missing.tipTake", { version: version.version, kept }) : kept;
}
/** One a screen reader reads as a sentence; its versions follow as buttons. */
const sentence = (item: MissingDependency) =>
  [kindName(item.kind), item.name, item.version ? say("build.missing.wants", { version: item.version }) : "", reason(item)].filter(Boolean).join(say("build.missing.srComma")) + say("build.missing.srStop");

/** Something that a build here could take in its place. */
const switchable = computed(() => canSwitch(items.value));
function askToSwitch() {
  ask?.(switchDraft(items.value, { name: props.name ?? "", version: props.version }, say));
}
function take(item: MissingDependency, version: AvailableVersion) {
  ask?.(say("build.missing.draft.one", { name: shortName(item), version: version.version }));
}

const saving = ref(false);
async function download() {
  if (!props.download || saving.value) return;
  saving.value = true;
  try {
    await props.download();
  } catch (cause) {
    toast(failureText(cause), { tone: "error" });
  } finally {
    saving.value = false;
  }
}
/** For an administrator, as a message: what, which version, and why not. */
async function copy() {
  const lines = items.value.map(item => [kindName(item.kind), item.name, item.version ?? ""].filter(Boolean).join(" ") + say("build.missing.copyWhy", { reason: reason(item) }));
  const head = props.version ? say("build.missing.copyHeadN", { name: props.name ?? "", n: props.version }) : say("build.missing.copyHead", { name: props.name ?? "" });
  if (await copyPlainText([head, ...lines].join("\n"))) toast(say("build.missing.copiedN", { n: items.value.length }, items.value.length));
  else toast(say("action.copyFailed"), { tone: "error" });
}
</script>

<template>
  <section v-if="items.length" class="missing" data-testid="web-service-build-missing" :aria-labelledby="headId">
    <div class="head">
      <h5 :id="headId" class="title">{{ say("build.missing.title") }}<span class="count">{{ say("build.missing.count", { n: items.length }, items.length) }}</span></h5>
      <button v-if="download" type="button" class="link" :disabled="saving" data-testid="web-service-build-missing-download" @click="download"><Download class="link-icon" />{{ say("build.missing.download") }}</button>
    </div>
    <ul class="list">
      <li v-for="(item, index) in listed" :key="`${item.kind} ${item.name} ${item.version ?? ''} ${index}`" class="item" data-testid="web-service-build-missing-item">
        <span class="pg-sr-only">{{ sentence(item) }}</span>
        <p class="name-line" aria-hidden="true"><span class="kind">{{ kindName(item.kind) }}</span><span class="name">{{ item.name }}</span></p>
        <p class="wants" aria-hidden="true"><template v-if="item.version">{{ say("build.missing.wantsPrefix") }}<span class="mono">{{ item.version }}</span>{{ dot }}</template>{{ reason(item) }}</p>
        <p v-if="item.available?.length" class="have">
          <span class="label">{{ say("build.missing.available") }}</span>
          <template v-for="version in shown(item)" :key="version.version">
            <span v-if="version.elsewhere" v-tip="tip(version)" class="version elsewhere"
              ><span aria-hidden="true">{{ version.version }}<span class="where">{{ dot }}{{ where(version) }}</span></span
              ><span class="pg-sr-only">{{ say("build.missing.srElsewhere", { version: version.version }) }}</span></span
            >
            <button v-else-if="ask" v-tip="tip(version)" type="button" class="version" :class="{ cache: !version.base }" :aria-label="say('build.missing.takeNamed', { version: version.version, where: where(version) })" data-testid="web-service-build-missing-take" @click="take(item, version)"
              >{{ version.version }}<span class="where">{{ dot }}{{ where(version) }}</span></button
            >
            <span v-else v-tip="tip(version)" class="version" :class="{ cache: !version.base }">{{ version.version }}<span class="where">{{ dot }}{{ where(version) }}</span></span>
          </template>
          <span v-if="more(item)" class="more">{{ say("build.missing.moreVersions", { n: more(item) }, more(item)) }}</span>
        </p>
        <p v-else-if="item.available" class="have none">{{ say("build.missing.noneAvailable") }}</p>
      </li>
    </ul>
    <button v-if="hidden" type="button" class="link accent all" data-testid="web-service-build-missing-all" @click="all = true">{{ say("build.missing.more", { n: hidden }, hidden) }}</button>

    <section class="next" role="region" :aria-labelledby="nextId">
      <h6 :id="nextId" class="next-title">{{ say("build.missing.next.title") }}</h6>
      <div class="path" :class="{ off: !switchable }" role="group" :aria-labelledby="`${nextId}-a`" data-testid="web-service-build-missing-switch">
        <span class="letter" aria-hidden="true">A</span>
        <div class="path-body">
          <p :id="`${nextId}-a`" class="path-title">{{ say("build.missing.next.switchTitle") }}</p>
          <p class="path-note">{{ say(switchable ? "build.missing.next.switchNote" : "build.missing.next.switchNone") }}</p>
          <div v-if="switchable && ask" class="path-acts">
            <PgButton variant="solid" size="sm" class="path-btn" data-testid="web-service-build-missing-ask" @click="askToSwitch"><template #icon><ChatSquare /></template>{{ say("build.missing.next.switchAsk") }}</PgButton>
          </div>
        </div>
      </div>
      <div class="path" role="group" :aria-labelledby="`${nextId}-b`" data-testid="web-service-build-missing-fill">
        <span class="letter" aria-hidden="true">B</span>
        <div class="path-body">
          <p :id="`${nextId}-b`" class="path-title">{{ say(admin ? "build.missing.next.fillTitleAdmin" : "build.missing.next.fillTitle") }}</p>
          <p class="path-note">{{ say(admin ? "build.missing.next.fillNoteAdmin" : "build.missing.next.fillNote") }}</p>
          <div class="path-acts">
            <PgButton v-if="admin" size="sm" class="path-btn" data-testid="web-service-build-missing-go-fill" @click="openDependencyFill">{{ say("build.missing.goFill") }}</PgButton>
            <PgButton v-else size="sm" class="path-btn" data-testid="web-service-build-missing-copy" @click="copy"><template #icon><Copy /></template>{{ say("build.missing.copy") }}</PgButton>
            <PgButton v-if="download" size="sm" variant="text" class="path-btn" :disabled="saving" @click="download"><template #icon><Download /></template>{{ say("build.missing.download") }}</PgButton>
          </div>
        </div>
      </div>
    </section>
  </section>
</template>

<style scoped>
.missing { display: flex; flex-direction: column; min-width: 0; }
.head { display: flex; align-items: center; gap: 8px; min-height: 24px; }
.title { flex: 1 1 auto; display: flex; align-items: baseline; gap: 6px; min-width: 0; margin: 0; color: var(--el-text-color-primary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; }
.count { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 400; font-variant-numeric: tabular-nums; }
.link { flex: none; display: inline-flex; align-items: center; gap: 4px; min-height: 24px; margin-inline-end: -6px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; cursor: pointer; }
.link:hover:not(:disabled) { background: var(--el-fill-color-light); color: var(--el-text-color-primary); }
.link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.link:disabled { cursor: default; opacity: 0.6; }
.link-icon { width: 14px; height: 14px; }
.accent { color: var(--pg-accent-text); }
.all { align-self: flex-start; margin: 2px 0 0 -6px; }
.list { display: flex; flex-direction: column; margin: 2px 0 0; padding: 0; list-style: none; }
.item { display: flex; flex-direction: column; min-width: 0; padding: 10px 0; border-bottom: 1px solid var(--el-border-color-extra-light); }
.item:last-child { border-bottom: 0; }
.item p { margin: 0; min-width: 0; }
.name-line { display: flex; align-items: center; gap: 8px; min-width: 0; }
.kind { flex: none; display: inline-flex; align-items: center; height: 20px; padding: 0 6px; box-sizing: border-box; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-tag); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; }
.name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-primary); font-family: var(--pg-mono); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.wants { margin-top: 2px !important; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.mono { font-family: var(--pg-mono); }
.have { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-top: 6px !important; }
.have.none { margin-top: 4px !important; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.label { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.version { flex: none; display: inline-flex; align-items: center; height: 24px; max-width: 100%; padding: 0 7px; box-sizing: border-box; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-tag); background: var(--el-bg-color); color: var(--el-text-color-primary); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; }
.version.cache { border-style: dashed; border-color: var(--el-border-color-darker); }
.version.elsewhere { border-color: transparent; background: transparent; padding: 0 2px; color: var(--el-text-color-secondary); }
button.version { cursor: pointer; font-family: var(--pg-mono); }
button.version:hover { border-color: var(--el-text-color-secondary); background: var(--el-fill-color-lighter); }
button.version:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
/* A flex item drops the space at its start: " · 基础库" keeps it. */
.where { color: var(--el-text-color-secondary); font-family: var(--el-font-family, inherit); white-space: pre; }
.more { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.next { display: flex; flex-direction: column; gap: 8px; margin-top: 12px; }
.next-title { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.next-title + .path { margin-top: -2px; }
.path { display: flex; gap: 10px; min-width: 0; padding: 10px 12px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-control); background: var(--el-fill-color-extra-light); }
.letter { flex: 0 0 20px; display: flex; align-items: center; justify-content: center; width: 20px; height: 20px; border-radius: 50%; background: var(--el-fill-color); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.path-body { flex: 1 1 auto; display: flex; flex-direction: column; min-width: 0; }
.path-title { margin: 0; color: var(--el-text-color-primary); font-weight: 600; overflow-wrap: anywhere; }
.path-note { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.off .path-title { color: var(--el-text-color-secondary); }
.path-acts { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-top: 8px; }
/* A phone's two ways on are thumb-high (ui-details 13, 59). */
@media (max-width: 599px) {
  .path-acts .path-btn { height: 44px; }
  .head .link { min-height: 44px; }
}
@media (forced-colors: active) { .version { forced-color-adjust: none; border-color: CanvasText; color: CanvasText; } .version.elsewhere { border-color: transparent; color: GrayText; } }
</style>
