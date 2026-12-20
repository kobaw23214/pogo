<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, useId, watch } from "vue";
import { failureText, memorySize, serviceReason } from "@/api/webServiceErrors";
import { webSitesApi, type SiteConfig, type SiteResources } from "@/api/webUnits";
import { PgButton } from "@/components/base";
import { Fail } from "@/components/icons/lineIcons";
import { resourceChoices } from "./configModel";
import LimitsTable, { type LimitRow } from "./LimitsTable.vue";
import { serviceRuns, type ServiceItem } from "./model";
import { takeRaise } from "./resourceAsk";
import UsageMonitor from "./UsageMonitor.vue";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/**
 * A conversation's own service's 资源 page: what it uses, as curves, and what
 * it may use, read as a table and changed after 修改 (the user's word on 11-27).
 * It has no variables or secrets of its own: those come with being kept.
 */
const props = defineProps<{ item: ServiceItem }>();
const panel = useWebServicesPanelState();
const { say, locale } = useServiceWords();
const uid = useId();
type Field = keyof SiteResources;
const FIELDS = ["cpus", "memory_mib", "pids_limit", "start_timeout_seconds"] as const;
const WORDS: Record<Field, string> = { cpus: "cpu", memory_mib: "memory", pids_limit: "pids", start_timeout_seconds: "startWait" };
const LIMITS = { cpus: "max_cpus", memory_mib: "max_memory_mib", pids_limit: "max_pids_limit", start_timeout_seconds: "max_start_timeout_seconds" } as const;
const ladder = (field: Field) => field === "pids_limit" ? "pids" as const : field;
const config = shallowRef<SiteConfig | null>(null), error = ref(""), notice = ref("");
let ticket = 0, controller: AbortController | undefined;
async function load() {
  const sid = panel.sessionId.value;
  if (!sid) return;
  const mine = ++ticket, abort = new AbortController();
  controller?.abort(); controller = abort;
  try { const answer = await webSitesApi.config(sid, props.item.id, abort.signal); if (mine === ticket) { config.value = answer; error.value = ""; } }
  catch (cause) { if (mine === ticket && !abort.signal.aborted) error.value = failureText(cause); }
}
watch(() => [props.item.key, props.item.generation, props.item.state].join("\n"), () => void load(), { immediate: true });
onBeforeUnmount(() => { ticket++; controller?.abort(); });
const runs = computed(() => serviceRuns(props.item));
const number = computed(() => new Intl.NumberFormat(locale.value, { maximumFractionDigits: 2 }));
const amount = (field: string, value: number) => field === "cpus" ? say("overview.cores", { n: number.value.format(value) }, value === 1 ? 1 : 2) : field === "memory_mib" ? memorySize(value) : field === "start_timeout_seconds" ? say("config.seconds", { n: value }, value) : String(value);
/** An older platform has no limit on processes to set: it would refuse all of it. */
const fields = computed(() => FIELDS.filter(field => field !== "pids_limit" || !panel.olderPlatform.value || !!config.value?.config.pids_limit));
const rows = computed<LimitRow[]>(() => fields.value.map(field => {
  const found = config.value!, own = found.config[field] || 0, standard = found.defaults[field] || 0, limit = found.limits[LIMITS[field]];
  return { key: field, label: say(`config.${WORDS[field]}`), value: own, standard, limit, choices: resourceChoices(ladder(field), limit, own, standard).filter(choice => choice !== standard) };
}));

// ── its usage, against the processors it runs with ──────────────────────────
const usage = (since: number, signal: AbortSignal) => webSitesApi.usage(panel.sessionId.value ?? "", props.item.id, since, signal);
const cpuLimit = computed(() => config.value?.running?.cpus || config.value?.effective?.cpus || undefined);
const limits = ref<InstanceType<typeof LimitsTable> | null>(null);
const FIELD_OF = { cpu: "cpus", memory: "memory_mib", pids: "pids_limit" } as const;
/** 调高… under a curve, or from the overview: the limits open with focus on that one. */
function raise(measure: keyof typeof FIELD_OF) { void limits.value?.edit(FIELD_OF[measure]); }
watch([config, limits], ([found, table]) => {
  if (!found || !table) return;
  const field = takeRaise(props.item.key);
  if (field) void table.edit(field);
}, { flush: "post" });

// ── saving ──────────────────────────────────────────────────────────────────
let restarted = false;
async function save(changes: Record<string, number>): Promise<string> {
  const sid = panel.sessionId.value, found = config.value;
  if (!sid || !found) return "";
  notice.value = "";
  // The four are saved together: one left out would go back to the default.
  const next: SiteResources = {};
  for (const field of FIELDS) { const value = changes[field] ?? found.config[field]; if (value) next[field] = value; }
  try {
    const update = await webSitesApi.setConfig(sid, props.item.id, next);
    config.value = update; restarted = update.restarted;
    // Saved, but not started again: said under the table, where it stays.
    if (update.error) notice.value = say("config.savedNotRestarted", { reason: serviceReason(update.error) });
    return "";
  } catch (cause) { return failureText(cause); }
  finally { void panel.sites.refresh(); }
}
const saved = () => notice.value ? "" : say(restarted ? "config.savedRestarting" : "config.saved");
</script>

<template>
  <div class="resources" data-testid="web-service-resources">
    <div v-if="!config" class="state" :role="error ? 'alert' : 'status'">
      <template v-if="error"><Fail class="state-fail" /><p class="state-body">{{ error }}</p><PgButton @click="load">{{ say('retry') }}</PgButton></template>
      <span v-else class="pg-sr-only">{{ say('loading') }}</span>
    </div>
    <div v-else class="scroll" tabindex="-1">
      <UsageMonitor class="block" :source="item.key" :load="usage" :title="say('overview.usage')" :cpu-limit="cpuLimit" raisable @raise="raise" />
      <LimitsTable ref="limits" class="block" :rows="rows" :amount="amount" editable :restarts="runs" :save="save" :saved="saved" :uid="uid" />
      <p v-if="notice" class="note bad" role="alert">{{ notice }}</p>
      <p class="note">{{ say(panel.canKeep.value ? 'config.siteNote' : 'config.siteOnly') }}</p>
    </div>
  </div>
</template>

<style scoped>
.resources { display: flex; flex-direction: column; min-height: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.scroll { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; padding: 16px; outline: none; }
.block { display: flex; flex-direction: column; min-width: 0; }
.block + .block { margin-top: 24px; }
.note { margin: 8px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.note.bad { color: var(--pg-danger-text); }
.state { flex: 1 1 auto; display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 200px; padding: 24px; text-align: center; }
.state-fail { width: 20px; height: 20px; color: var(--pg-danger-text); }
.state-body { max-width: 280px; margin: 8px 0 16px; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
</style>
