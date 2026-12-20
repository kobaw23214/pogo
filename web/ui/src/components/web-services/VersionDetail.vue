<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from "vue";
import { copyPlainText } from "@/agent/copyText";
import { failureCode, failureDetails, failureText, serviceReason } from "@/api/webServiceErrors";
import { buildOver, webUnitsApi, type BuildRun, type UnitVersionDetail } from "@/api/webUnits";
import { PgButton, PgIconButton, PgMenu, toast } from "@/components/base";
import { Copy, Fail, Info, More, Package, Warning } from "@/components/icons/lineIcons";
import { formatSize } from "@/agent/fileRows";
import BuildBlock from "./BuildBlock.vue";
import BuildSteps from "./BuildSteps.vue";
import RequestCard from "./RequestCard.vue";
import VersionDiff from "./VersionDiff.vue";
import { buildsSomething, commandLine, comparedWith, itemVersionName, keepsFiles, outcomeRun, serviceEnded, shortDigest, standsAlone, startLine, versionInUse, versionNamer, versionTrouble, type ServiceItem } from "./model";
import { useServiceDialogs } from "./useServiceActions";
import { useServiceWords } from "./useServiceWords";
import type { UnitBuilds } from "./useUnitBuilds";
import type { UnitRequests } from "./useUnitRequests";
import { useVersionActions } from "./useVersionActions";
import { useWebServicesPanelState } from "./useWebServicesPanel";
import { versionName } from "./versionLabel";
import { useI18n } from "vue-i18n";

/**
 * One version (ui-details 52): what it changed and in which files, how it is
 * built and tested, and what came of that. At the end: taking it along, and
 * putting it into use or going back to it.
 */
/** `against`: the version it is shown against, where that is not the one it was made from: the one in use, for a version that waits to replace it. */
const props = defineProps<{ item: ServiceItem; number: number; builds: UnitBuilds; against?: number; requests?: UnitRequests }>();
const panel = useWebServicesPanelState(), dialogs = useServiceDialogs();
const { say, versionTitle, versionBy, versionWord, versionFate, when, language } = useServiceWords();
const { locale } = useI18n();
const actions = useVersionActions(() => props.item);
const detail = shallowRef<UnitVersionDetail | null>(null), error = ref("");
/**
 * What it changes against `against` was refused because this one, or that one, keeps only its record, or its name
 * (VERSION_RECORD_ONLY, pogo/webunit/records.go): which one, what it is called, and what is kept of it. The page is
 * shown without it.
 */
type Uncompared = { number: number; label: string; kept: "record" | "name" };
const uncompared = ref<Uncompared | null>(null);
const now = ref(Date.now());
const clock = setInterval(() => { now.value = Date.now(); }, 1000);
let ticket = 0, controller: AbortController | undefined;
async function load() {
  const mine = ++ticket, abort = new AbortController();
  controller?.abort(); controller = abort;
  try {
    // Against another version, what differs is that one's to say. Where one of the two keeps only its record, or its name, it
    // cannot be told: the page is shown as it is, saying so, rather than not at all; anything else refused fails it as before.
    const compared = props.against ? webUnitsApi.changes(props.item.id, props.number, props.against, abort.signal).then(
      diff => ({ changes: Array.isArray(diff.changes) ? diff.changes : [], refused: null }),
      cause => { if (failureCode(cause) !== "VERSION_RECORD_ONLY") throw cause; return { changes: [], refused: recordOnly(cause) }; }) : undefined;
    const [answer, other] = await Promise.all([webUnitsApi.version(props.item.id, props.number, abort.signal), compared]);
    if (mine === ticket) { detail.value = other ? { ...answer, changes: other.changes } : answer; uncompared.value = other?.refused ?? null; error.value = ""; }
  }
  catch (cause) { if (mine === ticket && !abort.signal.aborted) error.value = failureText(cause); }
}
/** Which of the two keeps only its record, or its name, as the refusal of what differs between them says. */
function recordOnly(cause: unknown): Uncompared {
  const details = failureDetails(cause), n = typeof details.version === "number" ? details.version : props.against ?? 0;
  return { number: n, label: typeof details.version_label === "string" && details.version_label ? details.version_label : itemVersionName(props.item, n), kept: details.kept === "name" ? "name" : "record" };
}
// Whether it is the one in use, and how putting it into use went, can change while it is looked at.
watch(() => [props.item.id, props.number, props.item.version, props.item.activation?.state ?? ""].join("\n"), () => void load(), { immediate: true });
onBeforeUnmount(() => { ticket++; controller?.abort(); clearInterval(clock); });

const ended = computed(() => serviceEnded(props.item.state));
const running = computed(() => ended.value ? 0 : props.item.version);
const changes = computed(() => detail.value?.changes ?? []);
/** The version it is compared with, and whether there is any. */
const against = computed(() => props.against || (detail.value ? comparedWith(detail.value) : 0)), alone = computed(() => !detail.value || !props.against && standsAlone(detail.value));
/**
 * What this version, and any other the page names, is called (versionLabel.ts). The one a comparison was refused for
 * is called as the refusal calls it, everywhere on the page: the service may not know it any more.
 */
const label = computed(() => versionName(detail.value?.label, props.number));
const named = computed(() => versionNamer(props.item, [detail.value, uncompared.value]));
const againstLabel = computed(() => props.against ? named.value(props.against) : versionName(detail.value?.compared_label, against.value));
/** An Agent asks to have this one put into use. */
const request = computed(() => props.requests?.requestOf(props.number));
/** The one it is compared with keeps only its record, or its name: what changed is known by its counts alone. */
const baseKept = computed(() => !props.against && detail.value?.compared_keeps && detail.value.compared_keeps !== "files" ? detail.value.compared_keeps : "");
const heading = computed(() => {
  const version = detail.value;
  if (!version) return "";
  const counted = version.added + version.modified + version.deleted;
  // Nothing could be compared with the other one: how many files it has, and not against what, so that it does not read as what came of it.
  if (uncompared.value) return say("versions.files", { n: version.files }, version.files);
  if (baseKept.value && counted) return say("versions.changed", { n: counted }, counted);
  return changes.value.length && !alone.value ? say("versions.changed", { n: changes.value.length }, changes.value.length) : say("versions.files", { n: version.files }, version.files);
});
/** Few enough to ask for at once, for the counts at the end of each row. */
const eager = computed(() => changes.value.length <= 12);
const listed = ref(60);
const meta = computed(() => {
  const version = detail.value;
  if (!version) return "";
  return [versionBy(version, panel.me.value), when(version.created_at, now.value), version.base ? say("versions.basedOn", { n: versionName(version.base_label, version.base) }) : ""].filter(Boolean).join(" · ");
});
const building = computed<BuildRun | undefined>(() => props.item.activation?.version === props.number ? props.item.activation.build && props.item.build?.build_id === props.item.activation.build.build_id ? props.item.build : props.item.activation.build : undefined);
const trouble = computed(() => detail.value && !building.value && versionTrouble(detail.value) ? props.builds.runOf(detail.value.outcome?.build_id) ?? outcomeRun(detail.value) : undefined);
/** How it was built, where that is kept: its steps and how long each took. */
const made = computed(() => {
  const run = props.builds.runOf(detail.value?.build_id);
  return run && buildOver(run) && buildsSomething(run) && run.build_id !== trouble.value?.build_id ? run : undefined;
});
const output = (run: BuildRun) => panel.go({ kind: "unit", id: props.item.id, tab: "versions", version: props.number, output: run.build_id });
const cancel = async () => webUnitsApi.cancelBuild(props.item.id, building.value!.build_id);
function cancelled(run: BuildRun) { panel.acceptBuild(props.item.serviceId, run); panel.loadSoon(); }
// How it is built, tested and started: a version that keeps only its record, or its name, has no manifest.
const steps = computed(() => [
  ...(detail.value?.manifest?.build ?? []).map(step => ({ kind: "build", text: commandLine(step.argv), where: step.workdir && step.workdir !== "." ? step.workdir : "" })),
  ...(detail.value?.manifest?.test ?? []).map(step => ({ kind: "test", text: commandLine(step.argv), where: step.workdir && step.workdir !== "." ? step.workdir : "" })),
]);
const start = computed(() => detail.value?.manifest ? startLine(detail.value.manifest) : "");
const digest = computed(() => detail.value?.result?.digest ?? "");
async function copyDigest() {
  if (await copyPlainText(digest.value)) toast(say("versions.digestCopied"));
  else toast(say("action.copyFailed"), { tone: "error" });
}
const what = computed(() => detail.value ? actions.action(detail.value) : "");
/** Its files are kept; else only its record, or only what it was called. */
const whole = computed(() => !detail.value || keepsFiles(detail.value));
/** What its record says, row by row: where it came from, what it changed, how big, how putting it into use went. */
const record = computed(() => {
  const version = detail.value;
  if (!version || version.keeps !== "record") return [];
  const changed = version.added + version.modified + version.deleted;
  const fate = versionFate(version) || (version.ready_at ? say("versions.ranOnce") : say("versions.neverUsed"));
  return [
    { key: "source", value: say(`versions.source.${["new", "import", "keep", "edit", "agent", "copy"].includes(version.source) ? version.source : "other"}`) },
    { key: "changed", value: changed ? say("versions.changedParts", { changed: say("versions.changed", { n: changed }, changed), parts: (["added", "modified", "deleted"] as const).filter((kind) => version[kind]).map((kind) => `${say(`versions.${kind}`)} ${version[kind]}`).join(" · ") }) : say("versions.sameAsBase") },
    { key: "size", value: `${say("versions.files", { n: version.files }, version.files)} · ${formatSize(version.bytes, String(locale.value))}` },
    { key: "outcome", value: fate },
    ...(version.profile ? [{ key: "kind", value: language({ profile: version.profile, profileVersion: version.profile_version }), label: say("manifest.kind") }] : []),
    { key: "digest", value: `sha256 ${shortDigest(version.digest)}`, mono: true },
    ...(version.recorded_at ? [{ key: "recorded", value: say("versions.recordedSince", { time: when(version.recorded_at, now.value) }) }] : []),
  ];
});
/** Its "更多": what is not on the page already. */
const more = computed(() => detail.value ? actions.more(detail.value) : []);
async function activate() {
  if (detail.value && await actions.activate(detail.value)) panel.go({ kind: "unit", id: props.item.id, tab: "versions" });
}
</script>

<template>
  <div class="detail" data-testid="web-service-version-page">
    <div v-if="!detail" class="state" :role="error ? 'alert' : 'status'">
      <template v-if="error"><Fail class="state-fail" /><p class="state-body">{{ error }}</p><PgButton @click="load">{{ say('retry') }}</PgButton></template>
      <span v-else class="pg-sr-only">{{ say('loading') }}</span>
    </div>
    <template v-else>
      <div class="scroll" tabindex="-1">
        <header class="head">
          <h3><span>{{ detail.keeps === 'name' ? label : versionTitle(detail) }}</span><span v-if="versionInUse(detail, item)" class="chip">{{ say('versions.current') }}</span><span v-else-if="!whole" class="chip chip--kept">{{ say(detail.keeps === 'name' ? 'versions.nameOnly' : 'versions.recordOnly') }}</span></h3>
          <p v-if="detail.keeps !== 'name'">{{ meta }}</p>
        </header>
        <template v-if="!whole">
          <p class="kept" data-testid="web-service-version-kept"><Info aria-hidden="true" /><span>{{ say(detail.keeps === 'name' ? 'versions.nameNote' : 'versions.recordNote') }}</span></p>
          <p v-if="uncompared" class="note" data-testid="web-service-version-uncompared">{{ say(uncompared.kept === 'record' ? 'versions.baseRecord' : 'versions.baseGone', { n: uncompared.label }) }}</p>
          <section v-if="record.length" class="block">
            <h4>{{ say('versions.recordTitle') }}</h4>
            <dl class="facts">
              <div v-for="row in record" :key="row.key"><dt>{{ row.label ?? say(`versions.fact.${row.key}`) }}</dt><dd :class="{ mono: row.mono }">{{ row.value }}</dd></div>
            </dl>
          </section>
        </template>
        <template v-else>
        <BuildBlock :name="item.name" v-if="!item.shared && (building || trouble)" class="inset" :run="building ?? trouble!" :now="now" :version="number" :current="item.version" :running="running" :idle="!running" :named="named" :output="builds.prints(building ?? trouble)" :cancel="building && builds.known.value ? cancel : undefined" @output="output((building ?? trouble)!)" @logs="panel.go({ kind: 'unit', id: item.id, tab: 'logs' })" @changed="cancelled" />
        <RequestCard v-if="request && requests && !building" :item="item" :request="request" :requests="requests" />
        <p v-if="detail.run_problem" class="problem"><Warning /><span>{{ serviceReason(detail.run_problem) }}</span></p>

        <section class="block">
          <h4>{{ heading }}<span v-if="props.against && !uncompared" class="aside">{{ say('versions.against', { n: againstLabel }) }}</span></h4>
          <p v-if="alone" class="note">{{ !against ? say('versions.firstFiles') : baseKept === 'record' ? say('versions.baseRecord', { n: againstLabel }) : say('versions.baseGone', { n: againstLabel }) }}</p>
          <p v-else-if="uncompared" class="note" data-testid="web-service-version-uncompared">{{ say(uncompared.kept === 'record' ? 'versions.baseRecord' : 'versions.baseGone', { n: uncompared.label }) }}</p>
          <p v-else-if="!changes.length" class="note">{{ say('versions.sameFiles', { n: againstLabel }) }}</p>
          <template v-else>
            <VersionDiff v-for="change in changes.slice(0, listed)" :key="change.path" :unit-id="item.id" :version="number" :base="against" :path="change.path" :status="change.status" :eager="eager" />
            <PgButton v-if="changes.length > listed" variant="text" size="sm" @click="listed += 200">{{ say('versions.moreFiles', { n: changes.length - listed }, changes.length - listed) }}</PgButton>
          </template>
          <PgButton variant="text" size="sm" class="files" data-testid="web-service-version-files" @click="panel.go({ kind: 'unit', id: item.id, tab: 'files', version: number })">{{ say('versions.seeFiles') }}</PgButton>
        </section>

        <section class="block">
          <h4>{{ say('versions.how') }}</h4>
          <dl class="facts">
            <div><dt>{{ say('manifest.kind') }}</dt><dd>{{ language({ profile: detail.profile, profileVersion: detail.profile_version }) }}</dd></div>
            <div v-for="(step, index) in steps" :key="index"><dt>{{ say(step.kind === 'build' ? 'manifest.build' : 'manifest.test') }}</dt><dd><code>{{ step.text }}</code><span v-if="step.where" class="where">{{ say('manifest.inDirAfter', { dir: step.where }) }}</span></dd></div>
            <div><dt>{{ say('manifest.start') }}</dt><dd><code>{{ start }}</code></dd></div>
          </dl>
        </section>

        <section v-if="made" class="block" data-testid="web-service-version-build">
          <h4>{{ say('manifest.build') }}<span class="aside">{{ when(made.created_at, now) }}</span></h4>
          <BuildSteps :run="made" :now="now" />
          <p v-if="made.tests" class="note">{{ say('build.tests', { passed: made.tests.passed, failed: made.tests.failed, skipped: made.tests.skipped }) }}</p>
          <PgButton v-if="builds.prints(made)" variant="text" size="sm" class="files" data-testid="web-service-build-output" @click="output(made)">{{ say('build.seeOutput') }}</PgButton>
        </section>

        <section v-if="detail.result" class="block">
          <h4>{{ say('manifest.result') }}</h4>
          <p class="result"><Package aria-hidden="true" /><span v-if="detail.result.entry" class="entry">{{ detail.result.entry }}</span><span class="gap" /><span class="digest">sha256 {{ shortDigest(digest) }}</span><PgIconButton :size="28" :label="say('versions.copyDigest')" class="small" @click="copyDigest"><Copy /></PgIconButton></p>
        </section>
        </template>
      </div>
      <footer v-if="!item.shared && whole" class="foot">
        <PgButton data-testid="web-service-version-export" @click="item.unit && dialogs.exportUnit(item.unit, number)">{{ say('versions.export') }}</PgButton>
        <PgMenu v-if="more.length" :items="more" :label="say('moreNamed', { name: versionWord(label) })" :sheet="versionWord(label)" :cancel-label="say('cancel')" placement="top-start" @select="actions.choose(detail, $event)">
          <template #trigger="{ props: bind }"><PgIconButton v-bind="bind" :size="32" :icon-size="16" :label="say('moreNamed', { name: versionWord(label) })" :tip="say('more')" data-testid="web-service-version-more"><More /></PgIconButton></template>
        </PgMenu>
        <span class="gap" />
        <PgButton v-if="what" variant="solid" :loading="panel.unitBusy.value[item.id] === 'activate'" :disabled="!actions.free()" data-testid="web-service-version-activate" @click="activate">{{ actions.label(detail) }}</PgButton>
      </footer>
    </template>
  </div>
</template>

<style scoped>
.detail { display: flex; flex-direction: column; min-height: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.scroll { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; padding: 14px 16px; display: flex; flex-direction: column; gap: 18px; outline: none; }
.head h3 { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; margin: 0; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; overflow-wrap: anywhere; }
.head p { margin: 2px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.chip { flex: none; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-color-success-light-9); color: var(--pg-success-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 500; }
.chip--kept { background: transparent; box-shadow: inset 0 0 0 1px var(--el-border-color); color: var(--el-text-color-secondary); font-weight: 400; }
.kept { display: flex; gap: 8px; margin: 0; padding: 10px 12px; border-radius: var(--pg-radius-card); background: var(--el-fill-color-light); color: var(--el-text-color-regular); }
.kept svg { flex: none; width: 16px; height: 16px; margin-top: 2px; color: var(--el-text-color-secondary); }
.facts dd.mono { font: var(--pg-font-note)/var(--pg-line-aux) var(--pg-mono); }
.inset { border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card); background: var(--el-fill-color-extra-light); }
.problem { display: flex; gap: 8px; margin: 0; color: var(--pg-warning-text); }
.problem svg { flex: none; width: 16px; height: 16px; margin-top: 2px; }
.block { display: flex; flex-direction: column; min-width: 0; }
.block h4 { display: flex; align-items: center; justify-content: space-between; gap: 8px; min-height: 24px; margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.aside { flex: none; font-weight: 400; font-variant-numeric: tabular-nums; }
.note { margin: 2px 0 0; color: var(--el-text-color-regular); }
.files { align-self: flex-start; margin: 2px 0 0 -4px; }
.facts { margin: 0; }
.facts > div { display: flex; align-items: baseline; gap: 8px; min-height: 28px; padding: 4px 0; box-sizing: border-box; min-width: 0; }
.facts dt { flex: 0 0 76px; color: var(--el-text-color-secondary); }
.facts dd { flex: 1 1 auto; min-width: 0; margin: 0; overflow-wrap: anywhere; }
.facts code { font: var(--pg-font-note)/var(--pg-line-aux) var(--pg-mono); }
.where { color: var(--el-text-color-secondary); }
.result { display: flex; align-items: center; gap: 8px; min-height: 28px; margin: 2px 0 0; min-width: 0; }
.result svg { flex: none; width: 16px; height: 16px; color: var(--el-text-color-regular); }
.entry { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-aux); }
.digest { flex: none; color: var(--el-text-color-secondary); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-aux); }
.small { width: 24px; height: 24px; border-radius: var(--pg-radius-tag); color: var(--el-text-color-secondary); }
@media (max-width: 599px) { .small { width: 44px; height: 44px; } }
.gap { flex: 1 1 auto; }
.foot { flex: none; display: flex; align-items: center; gap: 8px; min-height: 52px; flex-wrap: wrap; row-gap: 8px; padding: 8px 12px 8px 16px; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); }
.state { flex: 1 1 auto; display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 200px; padding: 24px; text-align: center; }
.state-fail { width: 20px; height: 20px; color: var(--pg-danger-text); }
.state-body { max-width: 280px; margin: 8px 0 16px; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
</style>
