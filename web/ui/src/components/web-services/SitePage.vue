<script setup lang="ts">
import { computed, watch } from "vue";
import { buildOver, downloadSiteMissingList, webSitesApi } from "@/api/webUnits";
import OverviewTab from "./OverviewTab.vue";
import PageHead from "./PageHead.vue";
import { BuildDetail, LogsTab, SiteBuilds, SiteResources } from "./lazy";
import { serviceEnded, type ServiceItem } from "./model";
import { useServiceWords } from "./useServiceWords";
import { useSiteBuilds } from "./useSiteBuilds";
import { useWebServicesPanelState, type SiteTab } from "./useWebServicesPanel";

/**
 * The page of a service that goes with its conversation: the standing one's
 * without versions, files and settings, which come with keeping it.
 */
const props = defineProps<{ item: ServiceItem; phone: boolean }>();
const emit = defineEmits<{ close: [] }>();
const panel = useWebServicesPanelState();
const { say } = useServiceWords();
const uid = "web-site";
const builds = useSiteBuilds(() => props.item);
const place = computed(() => panel.place.value.kind === "site" && panel.place.value.id === props.item.id ? panel.place.value : { kind: "site" as const, id: props.item.id, tab: "overview" as SiteTab });
const hasBuilds = computed(() => builds.builds.value);
const building = computed(() => !!builds.runs.value[0] && !buildOver(builds.runs.value[0]));
const tabs = computed(() => [
  { value: "overview" as const, label: say("tab.overview") },
  ...(hasBuilds.value ? [{ value: "builds" as const, label: say("tab.builds"), dot: building.value }] : []),
  { value: "config" as const, label: say("tab.resources") },
  { value: "logs" as const, label: say("tab.logs") },
]);
const tab = computed<SiteTab>({ get: () => place.value.tab === "builds" && !hasBuilds.value ? "overview" : place.value.tab, set: value => panel.go({ kind: "site", id: props.item.id, tab: value }) });
const run = computed(() => place.value.output ? builds.runs.value.find(entry => entry.build_id === place.value.output) : undefined);
// A build that is not kept any more has no output to show.
watch([() => place.value.output, builds.loaded, run], ([output, loaded, found]) => { if (output && loaded && !found) panel.go({ kind: "site", id: props.item.id, tab: "builds" }); });
const crumbs = computed(() => run.value ? [say("tab.builds"), say("build.page")] : []);
const panelProps = (value: SiteTab) => ({ id: `${uid}-panel-${value}`, role: "tabpanel", "aria-labelledby": `${uid}-tab-${value}` });
</script>

<template>
  <section class="service-page" data-testid="web-service-page">
    <PageHead :id="uid" v-model="tab" :item="item" :phone="phone" :tabs="tabs" :crumbs="crumbs" @close="emit('close')" @back="panel.go({ kind: 'list' })" @up="panel.go({ kind: 'site', id: item.id, tab: 'builds' })"><template #tools><span :id="`${uid}-tools`" class="tools" /></template></PageHead>
    <BuildDetail v-if="run" :key="run.build_id" :run="run" :read="(step, cursor, signal) => webSitesApi.buildLogs(panel.sessionId.value!, item.id, run!.build_id, step, cursor, signal)" :tools="`#${uid}-tools`" :phone="phone"
      :name="item.name" :idle="serviceEnded(item.state)" :missing-list="() => downloadSiteMissingList(panel.sessionId.value!, item.id, run!.build_id)" @logs="panel.go({ kind: 'site', id: item.id, tab: 'logs' })" />
    <OverviewTab v-else-if="tab === 'overview'" v-bind="panelProps('overview')" :item="item" />
    <SiteBuilds v-else-if="tab === 'builds'" v-bind="panelProps('builds')" :item="item" :builds="builds" />
    <SiteResources v-else-if="tab === 'config'" v-bind="panelProps('config')" :item="item" />
    <LogsTab v-else v-bind="panelProps('logs')" :item="item" />
  </section>
</template>

<style scoped>
.service-page { display: flex; flex-direction: column; min-width: 0; min-height: 0; height: 100%; background: var(--el-bg-color); color: var(--el-text-color-primary); }
.service-page > :deep(:not(.page-head)) { flex: 1 1 auto; min-height: 0; }
.tools { display: contents; }
</style>
