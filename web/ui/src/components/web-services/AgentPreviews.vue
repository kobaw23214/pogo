<script setup lang="ts">
import { onBeforeUnmount, ref, shallowRef, watch } from "vue";
import { observeActivityNudges } from "@/agent/activityNudges";
import { failureText, serviceReason } from "@/api/webServiceErrors";
import { webUnitsApi, type UnitPreview } from "@/api/webUnits";
import { PgButton } from "@/components/base";
import { OpenExternal } from "@/components/icons/lineIcons";
import { PREVIEW_DOT, previewPath, previewPhase, previewUntil } from "./previewModel";
import StatusDot from "./StatusDot.vue";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/**
 * The previews of this service's working copies that run (ui-details 57): above every tab of the
 * service's page while one runs, one row each — whose it is (an Agent's by the Agent's name), in which
 * conversation, and when it stops by itself — with "停止" (no asking: the Agent can open it again) and
 * "打开", which shows it in its tab of the right column. Nothing at all while none runs.
 */
const props = defineProps<{ unitId: string; name: string; active: boolean }>();
const { say, locale, named } = useServiceWords();
const panel = useWebServicesPanelState();
const previews = shallowRef<UnitPreview[]>([]);
const busy = ref(""), problem = ref("");
let timer: ReturnType<typeof setTimeout> | undefined, request: AbortController | undefined, ticket = 0;

async function load() {
  clearTimeout(timer); request?.abort();
  if (!props.active || typeof document !== "undefined" && document.hidden) return;
  const mine = ++ticket, ctrl = new AbortController(); request = ctrl;
  try {
    const answer = await webUnitsApi.previews(props.unitId, ctrl.signal);
    if (mine !== ticket) return;
    previews.value = answer.previews ?? [];
    if (!busy.value) problem.value = "";
  } catch (cause) {
    if (ctrl.signal.aborted || mine !== ticket) return;
    // A server without these routes, or a service that is not the person's to see: nothing to say.
    const status = Number((cause as { status?: number })?.status);
    if ([401, 403, 404, 405].includes(status)) { previews.value = []; return; }
    problem.value = failureText(cause);
  }
  if (mine !== ticket || !props.active) return;
  const building = previews.value.some(p => previewPhase(p) === "building");
  if (previews.value.length) timer = setTimeout(load, building ? 2000 : 15_000);
}

async function stop(preview: UnitPreview) {
  if (busy.value) return;
  busy.value = preview.preview_id; problem.value = "";
  try {
    await webUnitsApi.stopPreview(props.unitId, preview.preview_id);
    previews.value = previews.value.filter(p => p.preview_id !== preview.preview_id);
  } catch (cause) { problem.value = failureText(cause); }
  finally { busy.value = ""; void load(); }
}

/** "代码讲解的预览在运行", "你的预览正在更新". */
function title(p: UnitPreview): string {
  const phase = previewPhase(p), agent = panel.agentName.value;
  return p.agent && agent ? named(say(`agentPreview.of.${phase}`, { who: agent })) : say(`agentPreview.mine.${phase}`);
}
/** Where it is and when it stops: "在“修上传接口”里 · 16:44 自动停止". */
function line(p: UnitPreview): string {
  const until = previewPhase(p) === "stopped" ? "" : previewUntil(p.expires_at, locale.value);
  const where = p.session_id && p.session_id === panel.sessionId.value ? say("agentPreview.thisSession")
    : p.session_id ? (p.session_title ? named(say("agentPreview.inSession", { title: p.session_title })) : say("agentPreview.otherSession"))
      : p.project_root;
  return [where, until ? say("agentPreview.until", { time: until }) : ""].filter(Boolean).join(" · ");
}
/** The one this conversation shows in the bar is stopped there; the others from here. */
const ours = (p: UnitPreview) => !!p.session_id && p.session_id === panel.sessionId.value;
function open(p: UnitPreview) {
  if (p.session_id && panel.openPreview({ sid: p.session_id, serviceId: props.unitId, root: p.project_root, name: props.name, label: say("previewTab.label", { name: props.name }) })) return;
  const path = previewPath(p.preview_id);
  if (path) window.open(path, "_blank", "noopener,noreferrer");
}
const reason = (p: UnitPreview) => p.error && previewPhase(p) !== "running" ? serviceReason(p.error) : "";

watch([() => props.unitId, () => props.active], () => { previews.value = []; problem.value = ""; void load(); }, { immediate: true });
const stopNudges = observeActivityNudges(nudge => { if (nudge.kind === "web_unit" && (!nudge.unit_id || nudge.unit_id === props.unitId)) void load(); });
function visibility() { if (document.hidden) { clearTimeout(timer); request?.abort(); } else void load(); }
if (typeof document !== "undefined") document.addEventListener("visibilitychange", visibility);
onBeforeUnmount(() => { ticket++; stopNudges(); clearTimeout(timer); request?.abort(); if (typeof document !== "undefined") document.removeEventListener("visibilitychange", visibility); });
</script>

<template>
  <section v-if="previews.length" class="agent-previews" :aria-label="say('agentPreview.region')" data-testid="agent-previews">
    <div v-for="p in previews" :key="p.preview_id" class="agent-preview" :data-preview="p.preview_id">
      <StatusDot :tone="PREVIEW_DOT[previewPhase(p)]" />
      <span class="agent-preview-words">
        <span class="agent-preview-title">{{ title(p) }}</span>
        <span class="agent-preview-line" role="status">{{ line(p) }}</span>
        <span v-if="reason(p)" class="agent-preview-reason" :class="{ bad: previewPhase(p) === 'failed' }">{{ reason(p) }}</span>
      </span>
      <span class="agent-preview-acts">
        <PgButton v-if="!ours(p)" size="sm" :loading="busy === p.preview_id" :disabled="!!busy" data-testid="agent-preview-stop" @click="stop(p)">{{ say("agentPreview.stop") }}</PgButton>
        <!-- Not dark: on the overview only the block at the top has a dark button (ui-details 51), and this strip sits above it. -->
        <PgButton size="sm" :disabled="!p.ready" data-testid="agent-preview-open" @click="open(p)"><template #icon><OpenExternal /></template>{{ say("agentPreview.open") }}</PgButton>
      </span>
    </div>
    <p v-if="problem" class="agent-preview-problem" role="alert">{{ problem }}</p>
  </section>
</template>

<style scoped>
/* A strip under the page head, on the quiet fill: what runs beside the service, not the service. */
.agent-previews { flex: none; display: flex; flex-direction: column; gap: 6px; margin: 0; padding: 10px 16px; border-bottom: 1px solid var(--el-border-color-lighter); background: var(--el-fill-color-extra-light); }
.agent-preview { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 10px; min-width: 0; }
.agent-preview-words { display: flex; flex-direction: column; flex: 1 1 12rem; min-width: 0; }
.agent-preview-title { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; color: var(--el-text-color-primary); overflow-wrap: anywhere; }
.agent-preview-line, .agent-preview-reason { font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.agent-preview-reason.bad, .agent-preview-problem { color: var(--pg-danger-text); }
.agent-preview-problem { margin: 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.agent-preview-acts { display: flex; flex-wrap: wrap; align-items: center; justify-content: flex-end; gap: 8px; margin-left: auto; }
.agent-preview-acts :deep(.pg-btn) { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
</style>
