<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { listedView, webEgressApi, type EgressSaved, type EgressView } from "@/api/webEgress";
import { PgButton } from "@/components/base";
import { ChevronDown, ChevronRight, Globe, Lock, ShieldCheck, Warning } from "@/components/icons/lineIcons";
import EgressDialog from "./EgressDialog.vue";
import EgressLog from "./EgressLog.vue";
import { codeParts, hostPortsOf, reachOf, requestMarks, type EgressTarget } from "./egress";
import type { ServiceItem } from "./model";
import { useServiceWords } from "./useServiceWords";

/**
 * 连到外面, on a standing service's 配置 under its variables (docs/design/web-services-egress.md §5): what it may
 * reach now, and the ports of this machine with what they open (2026-12-12), what its manifest asks for and where each
 * of those stands, how to ask for more or, for an administrator, the dialog that decides; and what it reached lately,
 * read once that is opened. A platform that cannot reach outside says only that, beside what is asked for; one from
 * before says nothing at all.
 */
const props = defineProps<{ item: ServiceItem; view: EgressView; runs: boolean; busy: boolean }>();
const emit = defineEmits<{ restart: []; changed: [result: EgressSaved] }>();
const { say, day } = useServiceWords();
const uid = useId();

const view = computed(() => listedView(props.view));
const shown = computed(() => view.value.available || view.value.requested.length > 0);
const reach = computed(() => reachOf(view.value.approved, view.value.enabled));
const ICONS = { none: Lock, list: ShieldCheck, hostOnly: ShieldCheck, open: Globe, switchedOff: Lock } as const;
const status = computed(() => say(`reach.${reach.value.key}`, { n: reach.value.n }, reach.value.n));
/** "能连本机 2 个端口：9100、9200": anything on this machine listening on them is open to it, which is said under it. */
const hostPorts = computed(() => hostPortsOf(view.value.approved, view.value.enabled));
const hostLine = computed(() => say("reach.hostPorts", { n: hostPorts.value.length, ports: hostPorts.value.join(say("listSeparator")) }, hostPorts.value.length));
/** "张三 12 月 11 日批准". */
const approvedBy = computed(() => {
  const approved = view.value.approved;
  if (!approved) return "";
  const date = day(approved.at);
  if (!date) return "";
  return approved.by ? say("reach.approvedBy", { who: approved.by, date }) : say("reach.approvedOn", { date });
});
const marks = computed(() => requestMarks(view.value).map(row => view.value.available || row.mark === "unreadable" ? row : { ...row, mark: "" as const }));

/** How to ask for more: the manifest's field and a line of it as code, where the sentence puts them. */
const how = computed(() => codeParts(say("reach.how", { field: "\u0000", example: "\u0001" }), { "\u0000": "network.egress", "\u0001": "api.example.com:443" }));

const logOpen = ref(false);
const readLog = (signal: AbortSignal) => webEgressApi.unitLog(props.item.id, signal);

const editing = ref<EgressTarget | null>(null);
function edit() {
  const { service_id, requested, unreadable, approved } = view.value;
  editing.value = { service_id, name: props.item.name, running: props.runs, requested, unreadable, approved };
}
</script>

<template>
  <section v-if="shown" class="block" :aria-labelledby="`${uid}-title`" data-testid="web-service-config-reach">
    <h4>
      <span :id="`${uid}-title`">{{ say('reach.title') }}</span>
      <button v-if="view.can_approve && view.available && view.service_id" type="button" class="text-button accent" data-testid="web-service-reach-edit" @click="edit">{{ say(view.approved ? 'reach.change' : 'reach.approve') }}</button>
    </h4>

    <p v-if="!view.available" class="note" data-testid="web-service-reach-unsupported">{{ say('reach.unsupported') }}</p>
    <template v-else>
      <p class="status" :class="{ warn: reach.key === 'switchedOff' }" data-testid="web-service-reach-status">
        <component :is="ICONS[reach.key]" class="status-mark" />
        <span>{{ status }}</span>
      </p>
      <p v-if="approvedBy" class="note flat">{{ approvedBy }}</p>
      <div v-if="hostPorts.length" class="host" data-testid="web-service-reach-host">
        <p class="host-line"><Warning class="host-mark" /><span>{{ hostLine }}</span></p>
        <p class="host-note">{{ say('reach.hostPortsNote') }}</p>
      </div>
      <p v-if="view.restart_required" class="restart" data-testid="web-service-reach-restart-needed">
        <span>{{ say(runs ? 'reach.restartNeeded' : 'reach.startNeeded') }}</span>
        <PgButton v-if="runs" size="sm" :disabled="busy" data-testid="web-service-reach-restart" @click="emit('restart')">{{ say('reach.restartNow') }}</PgButton>
      </p>
      <!-- Open reaches anywhere: the list an open approval from before may carry adds nothing, and is not shown. -->
      <template v-if="view.approved?.mode === 'list' && view.approved.entries.length">
        <p class="sub">{{ say('reach.approvedList') }}</p>
        <ul class="entries" :aria-label="say('reach.approvedList')" data-testid="web-service-reach-approved">
          <li v-for="(entry, index) in view.approved.entries" :key="`${index}:${entry}`" class="row"><span class="entry">{{ entry }}</span></li>
        </ul>
      </template>
    </template>

    <template v-if="marks.length">
      <p class="sub">{{ say('reach.requested') }}</p>
      <ul class="entries" :aria-label="say('reach.requested')" data-testid="web-service-reach-requested">
        <li v-for="(row, index) in marks" :key="`${index}:${row.text}`" class="row">
          <span class="entry">{{ row.text }}</span>
          <span v-if="row.mark" class="tag" :class="`is-${row.mark}`">{{ say(`reach.mark.${row.mark}`) }}</span>
        </li>
      </ul>
    </template>

    <template v-if="view.available">
      <p v-if="!view.can_approve" class="note" data-testid="web-service-reach-how"><template v-for="(part, index) in how" :key="index"><code v-if="part.code">{{ part.text }}</code><template v-else>{{ part.text }}</template></template></p>
      <!-- One that never ran has no service yet: nothing is logged for it, and nothing can be approved for it. -->
      <button v-if="view.service_id" type="button" class="disclosure" :aria-expanded="logOpen" :aria-controls="logOpen ? `${uid}-log` : undefined" data-testid="web-service-reach-log-toggle" @click="logOpen = !logOpen">
        <component :is="logOpen ? ChevronDown : ChevronRight" class="chevron" />
        <span>{{ say('reach.log.title') }}</span>
      </button>
      <div v-if="logOpen" :id="`${uid}-log`" class="log">
        <EgressLog :read="readLog" />
      </div>
    </template>

    <EgressDialog :target="editing" @close="editing = null" @saved="emit('changed', $event)" />
  </section>
</template>

<style scoped>
.block { display: flex; flex-direction: column; min-width: 0; }
.block h4 { display: flex; align-items: center; justify-content: space-between; gap: 8px; min-height: 24px; margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.status { display: flex; align-items: center; gap: 8px; min-height: 40px; margin: 0; border-bottom: 1px solid var(--el-border-color-extra-light); color: var(--el-text-color-primary); }
.status.warn { color: var(--pg-warning-text); }
.status-mark { flex: none; width: 16px; height: 16px; }
.status span { min-width: 0; overflow-wrap: anywhere; }
.host { margin: 8px 0 0; padding: 8px 10px; border-radius: var(--pg-radius-control); background: var(--el-color-warning-light-9); color: var(--pg-warning-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.host p { margin: 0; overflow-wrap: anywhere; }
.host-line { display: flex; align-items: flex-start; gap: 6px; font-weight: 600; }
.host-mark { flex: none; width: 14px; height: 14px; margin-top: 2px; }
.host-note { padding-left: 20px; color: var(--el-text-color-regular); }
.restart { display: flex; align-items: center; gap: 8px; margin: 8px 0 0; padding: 6px 8px 6px 12px; border-radius: var(--pg-radius-control); background: var(--el-color-warning-light-9); color: var(--pg-warning-text); }
.restart span { flex: 1 1 auto; min-width: 0; }
.sub { margin: 12px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.entries { margin: 0; padding: 0; list-style: none; }
.row { display: flex; align-items: center; gap: 8px; min-height: 40px; border-bottom: 1px solid var(--el-border-color-extra-light); min-width: 0; }
.entry { flex: 1 1 auto; min-width: 0; padding: 6px 0; overflow-wrap: anywhere; font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-primary); }
.tag { flex: none; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 500; white-space: nowrap; }
.tag.is-approved { background: var(--el-color-success-light-9); color: var(--pg-success-text); }
.tag.is-pending { background: var(--el-color-warning-light-9); color: var(--pg-warning-text); }
.tag.is-unreadable { background: var(--el-color-danger-light-9); color: var(--pg-danger-text); }
.note { margin: 8px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.note.flat { margin: 4px 0 0; }
.note code { font-family: var(--pg-mono); color: var(--el-text-color-primary); }
.text-button { flex: none; min-height: 24px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 400; cursor: pointer; white-space: nowrap; }
.text-button:hover { background: var(--el-fill-color-light); color: var(--el-text-color-primary); }
.text-button:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.text-button.accent { color: var(--pg-accent-text); }
.disclosure { display: flex; align-items: center; gap: 4px; align-self: flex-start; min-height: 28px; margin: 8px 0 0 -6px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-note); line-height: var(--pg-line-note); cursor: pointer; }
.disclosure:hover { background: var(--el-fill-color-light); color: var(--el-text-color-primary); }
.disclosure:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.chevron { flex: none; width: 14px; height: 14px; }
.log { padding-left: 18px; }
@media (max-width: 599px) {
  .status { min-height: 48px; }
  .row { min-height: 48px; }
  .text-button, .disclosure { min-height: 44px; }
  .log { padding-left: 0; }
}
</style>
