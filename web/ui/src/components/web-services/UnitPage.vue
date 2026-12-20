<script setup lang="ts">
import { computed, shallowRef, watch } from "vue";
import AgentPreviews from "./AgentPreviews.vue";
import OverviewTab from "./OverviewTab.vue";
import PageHead from "./PageHead.vue";
import { downloadMissingList, webUnitsApi, type UnitBuild, type UnitVersion } from "@/api/webUnits";
import { BuildDetail, ConfigTab, FilesTab, LogsTab, UnitResources, VersionDetail, VersionsTab } from "./lazy";
import { serviceBuilding, serviceEnded, versionNamer, type ServiceItem } from "./model";
import { markNewsSeen } from "./seenNews";
import { useServiceWords } from "./useServiceWords";
import { useUnitBuilds } from "./useUnitBuilds";
import { useUnitRequests } from "./useUnitRequests";
import { useWebServicesPanelState, type UnitTab } from "./useWebServicesPanel";

/** A standing service's page (ui-details 51, 52): six tabs, and what a version or a file opens into. */
const props = defineProps<{ item: ServiceItem; phone: boolean }>();
const emit = defineEmits<{ close: [] }>();
const panel = useWebServicesPanelState();
const { say, versionWord, versionBy } = useServiceWords();
const uid = "web-service";
const place = computed(() => panel.place.value.kind === "unit" && panel.place.value.id === props.item.id ? panel.place.value : { kind: "unit" as const, id: props.item.id, tab: "overview" as UnitTab });
const tabs = computed(() => [
  { value: "overview" as const, label: say("tab.overview") },
  { value: "versions" as const, label: say("tab.versions"), dot: props.item.awaiting || serviceBuilding(props.item) },
  { value: "files" as const, label: say("tab.files") },
  // What it uses and what it may use (the user's word on 11-27), between its files and its settings.
  { value: "resources" as const, label: say("tab.resources") },
  { value: "config" as const, label: say("tab.config") },
  { value: "logs" as const, label: say("tab.logs") },
].filter(entry => !props.item.shared || entry.value === "versions" || entry.value === "files"));
const tab = computed<UnitTab>({ get: () => props.item.shared && place.value.tab !== "versions" ? "files" : place.value.tab, set: value => panel.go({ kind: "unit", id: props.item.id, tab: value }) });
/** A view inside a tab: a build's output, one version, one file. */
const inside = computed(() => place.value.output ? "output" : place.value.tab === "versions" && place.value.version ? "version" : place.value.tab === "files" && place.value.file ? "file" : "");
const crumbs = computed(() => {
  switch (inside.value) {
    case "output": return [say("tab.versions"), ...(builtNumber.value ? [versionWord(named.value(builtNumber.value))] : []), say("build.page")];
    case "version": return [say("tab.versions"), versionWord(named.value(place.value.version!))];
    case "file": return [say("tab.files"), place.value.file!.split("/").pop() || place.value.file!];
    default: return [];
  }
});
const builds = useUnitBuilds(() => props.item, () => place.value.tab === "versions" && panel.shown.value);
const build = computed(() => builds.runOf(place.value.output));
/** The version a build is of: where it was opened from, or what the build says. */
const builtNumber = computed(() => place.value.version ?? (build.value as UnitBuild | undefined)?.service_version);
const requests = useUnitRequests(() => props.item);
/** The service's versions, where a page inside a tab names one: who stored the one a build is of, and what versions are called. */
const known = shallowRef<{ id: string; versions: UnitVersion[] }>({ id: "", versions: [] });
const wanted = computed(() => inside.value === "output" ? builtNumber.value ?? 0 : inside.value === "version" ? place.value.version ?? 0 : 0);
watch(() => wanted.value ? `${props.item.id}\n${wanted.value}` : "", async key => {
  if (!key) return;
  const id = props.item.id;
  try { known.value = { id, versions: (await webUnitsApi.versions(id)).versions ?? [] }; }
  catch { /* the line goes without who, and a version is called after its number */ }
}, { immediate: true });
const versionsKnown = computed(() => known.value.id === props.item.id ? known.value.versions : []);
/** The version a build's page is about, for who stored it. */
const built = computed(() => inside.value === "output" ? versionsKnown.value.find(version => version.number === builtNumber.value) ?? null : null);
/** What a version is called (versionLabel.ts). */
const named = computed(() => versionNamer(props.item, versionsKnown.value));
const by = computed(() => !built.value ? "" : built.value.source === "agent" ? panel.agentName.value || versionBy(built.value, panel.me.value) : versionBy(built.value, panel.me.value));
const running = computed(() => serviceEnded(props.item.state) ? 0 : props.item.version);
// The output of a build that is not kept any more has nothing to show.
watch([() => place.value.output, builds.loaded, build], ([output, loaded, found]) => { if (output && loaded && !found) up(); });
function up() {
  const { version } = place.value;
  if (inside.value === "output") panel.go({ kind: "unit", id: props.item.id, tab: "versions", ...(version ? { version } : {}) });
  // A file was looked at in a version, and its folder is that version's.
  else panel.go({ kind: "unit", id: props.item.id, tab: tab.value, ...(inside.value === "file" && version ? { version } : {}) });
}
// What became of it is on its overview: the list need not say it again (ui-details 50).
watch(() => [tab.value === "overview" && !inside.value && panel.shown.value, props.item.unit?.lately?.id] as const, ([shown, id]) => { if (shown) markNewsSeen(id); }, { immediate: true });
const panelProps = (value: UnitTab) => ({ id: `${uid}-panel-${value}`, role: "tabpanel", "aria-labelledby": `${uid}-tab-${value}` });
</script>

<template>
  <section class="service-page" data-testid="web-service-page">
    <PageHead :id="uid" v-model="tab" :item="item" :phone="phone" :tabs="tabs" :crumbs="crumbs" @close="emit('close')" @back="panel.go({ kind: 'list' })" @up="up"><template #tools><span :id="`${uid}-tools`" class="tools" /></template></PageHead>
    <AgentPreviews :unit-id="item.id" :name="item.name" :active="panel.shown.value" />
    <BuildDetail v-if="inside === 'output' && build" :key="build.build_id" :run="build" :read="(step, cursor, signal) => webUnitsApi.buildLogs(item.id, build!.build_id, step, cursor, signal)" :tools="`#${uid}-tools`" :phone="phone"
      :name="item.name" :version="builtNumber" :running="running" :current="item.version" :idle="!running" :named="named" :by="by" :missing-list="() => downloadMissingList(item.id, build!.build_id)" @logs="panel.go({ kind: 'unit', id: item.id, tab: 'logs' })" />
    <VersionDetail v-else-if="inside === 'version'" :key="`${place.version} ${place.against ?? ''}`" :item="item" :number="place.version!" :against="place.against" :builds="builds" :requests="requests" />
    <OverviewTab v-else-if="tab === 'overview'" v-bind="panelProps('overview')" :item="item" :requests="requests" />
    <VersionsTab v-else-if="tab === 'versions'" v-bind="panelProps('versions')" :item="item" :builds="builds" :requests="requests" />
    <FilesTab v-else-if="tab === 'files'" v-bind="panelProps('files')" :item="item" :file="place.file" :tools="`#${uid}-tools`" />
    <UnitResources v-else-if="tab === 'resources'" v-bind="panelProps('resources')" :item="item" />
    <ConfigTab v-else-if="tab === 'config'" v-bind="panelProps('config')" :item="item" />
    <LogsTab v-else v-bind="panelProps('logs')" :item="item" />
  </section>
</template>

<style scoped>
.service-page { display: flex; flex-direction: column; min-width: 0; min-height: 0; height: 100%; background: var(--el-bg-color); color: var(--el-text-color-primary); }
.service-page > :deep(:not(.page-head):not(.agent-previews)) { flex: 1 1 auto; min-height: 0; }
.tools { display: contents; }
</style>
