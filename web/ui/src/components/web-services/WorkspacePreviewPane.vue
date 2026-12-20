<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, watch } from "vue";
import { Check, More, OpenExternal, Refresh, Stop, View } from "@/components/icons/lineIcons";
import { PgButton, PgIconButton, PgMenu, type PgMenuEntry } from "@/components/base";
import { vTip } from "@/components/base/tip";
import StatusDot from "./StatusDot.vue";
import { askAgentKey } from "./panelKey";
import { previewPath } from "./previewModel";
import { excerptTail, usePreviewWords } from "./previewWords";
import { useWorkspacePreview } from "./workspacePreviews";

/**
 * A working copy's private preview, as a tab of the right column's "浏览器与终端" (ui-details 57): beside
 * the files, not over them. The address row says it is a preview; the line under it who sees it and when
 * it stops. A save has it built again: the last one stays on show meanwhile, and the page is loaded
 * again once the new one is up, with a word at the bottom. One that did not start says why in its place.
 */
const props = defineProps<{ sid: string; serviceId: string; root: string; label: string; active: boolean }>();
/** Words for the Agent, into the input box unsent, the way the rest of the right column puts them (ui-details 59). */
const ask = inject(askAgentKey, null);
const state = useWorkspacePreview(() => ({ sid: props.sid, serviceId: props.serviceId, root: props.root }));
const now = ref(Date.now());
const tick = setInterval(() => { now.value = Date.now(); }, 1000);
const words = usePreviewWords(() => state.preview.value, () => state.since.value, () => now.value);
const path = computed(() => {
  const p = state.preview.value;
  const at = previewPath(p?.preview_id);
  return p?.ready && at && p.preview_url === at ? at : "";
});
/** Where the page in the frame is, below the preview's own path: what the address row shows. */
const where = ref("");
const frame = ref<HTMLIFrameElement | null>(null);
const reloads = ref(0), why = ref(false), toast = ref(false), problem = ref("");
let toastTimer: ReturnType<typeof setTimeout> | undefined;
const frameKey = computed(() => `${state.preview.value?.preview_id}:${state.preview.value?.generation ?? 0}:${reloads.value}`);
function framed() {
  try { where.value = frame.value?.contentWindow?.location.pathname ?? ""; } catch { where.value = ""; }
}
const address = computed(() => where.value.startsWith(path.value) ? where.value : path.value);
watch(state.updated, (at) => {
  if (!at || !props.active) return;
  toast.value = true; clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { toast.value = false; }, 2600);
});
watch(() => props.active, (active) => { if (active) state.refresh(); });
onBeforeUnmount(() => { clearInterval(tick); clearTimeout(toastTimer); });

const empty = computed(() => !path.value);
const preparing = computed(() => words.phase.value === "building" && empty.value);
const failedOutright = computed(() => words.phase.value === "failed");
const stopped = computed(() => !state.preview.value || words.phase.value === "stopped");
const menu = computed<PgMenuEntry[]>(() => [
  { key: "reload", label: words.say("reload"), icon: Refresh, disabled: empty.value },
  { key: "stop", label: words.say("stop"), icon: Stop, disabled: stopped.value || state.busy.value },
]);
async function choose(key: string) {
  if (key === "reload") reloads.value++;
  else if (key === "stop") await act(() => state.stop());
}
async function act(run: () => Promise<unknown>) {
  problem.value = "";
  try { await run(); } catch { problem.value = state.problem.value; }
}
function askFix() {
  const text = words.say("fixText", { name: props.label, reason: words.reason.value || words.say("failedPlain"), excerpt: excerptTail(words.excerpt.value) });
  ask?.(text.replace(/\n{2,}/g, "\n"));
}
</script>

<template>
  <section class="ws-preview" :aria-label="words.say('label', { name: label })" data-testid="workspace-preview-pane">
    <header class="address">
      <span class="chip">{{ words.say("chip") }}</span>
      <span class="path" :aria-label="words.say('address')" v-tip="address || undefined">{{ address || root }}</span>
      <PgIconButton :size="28" :icon-size="16" :label="words.say('reload')" :tip="words.say('reload')" :disabled="empty" data-testid="workspace-preview-reload" @click="reloads++"><Refresh /></PgIconButton>
      <a v-if="path" class="new-tab" :href="address" target="_blank" rel="noopener noreferrer" v-tip="words.say('openTab')" :aria-label="words.say('openTab')"><OpenExternal /></a>
      <PgMenu :items="menu" :label="words.say('more')" placement="bottom-end" @select="choose">
        <template #trigger="{ props: bind }">
          <PgIconButton v-bind="bind" :size="28" :icon-size="16" :label="words.say('more')" :tip="words.say('more')"><More /></PgIconButton>
        </template>
      </PgMenu>
    </header>
    <p v-if="words.phase.value === 'building' && !empty" class="line" role="status">
      <StatusDot tone="starting" /><span>{{ words.say("updating", { time: words.took.value || "…" }) }}</span>
    </p>
    <div v-else-if="words.phase.value === 'stale'" class="line stale" role="status">
      <span class="stale-text">{{ words.say("stale") }}</span>
      <button v-if="words.excerpt.value" type="button" class="link" :aria-expanded="why" @click="why = !why">{{ words.say(why ? "hideWhy" : "why") }}</button>
    </div>
    <p v-else-if="words.phase.value === 'running'" class="line">
      <StatusDot tone="running" /><span>{{ words.say("who") }}<template v-if="words.until.value"> · {{ words.say("until", { time: words.until.value }) }}</template></span>
    </p>
    <pre v-if="why && words.phase.value === 'stale'" class="excerpt in-line">{{ words.excerpt.value }}</pre>
    <p v-if="problem || state.problem.value" class="problem" role="alert">{{ problem || state.problem.value }}</p>

    <div class="body">
      <iframe v-if="path" ref="frame" :key="frameKey" :src="path" :title="words.say('label', { name: label })" referrerpolicy="no-referrer" data-testid="workspace-preview-frame" @load="framed" />
      <div v-else-if="state.gone.value" class="center" role="status">
        <p class="title">{{ words.say("stopped") }}</p>
        <p class="note">{{ words.say("gone") }}</p>
      </div>
      <div v-else-if="preparing" class="center" role="status">
        <StatusDot tone="starting" />
        <p class="title">{{ words.say("preparing") }}</p>
        <p class="note">{{ words.say("preparingNote") }}</p>
      </div>
      <div v-else-if="failedOutright" class="center failed">
        <p class="title" role="alert">{{ words.reason.value ? words.say("failed", { reason: words.reason.value }) : words.say("failedPlain") }}</p>
        <pre v-if="words.excerpt.value" class="excerpt">{{ excerptTail(words.excerpt.value, 12) }}</pre>
        <div class="acts">
          <PgButton v-if="ask" size="sm" data-testid="workspace-preview-fix" @click="askFix">{{ words.say("askFix") }}</PgButton>
          <PgButton size="sm" variant="text" :loading="state.busy.value" @click="act(() => state.start())">{{ words.say("restart") }}</PgButton>
        </div>
      </div>
      <div v-else-if="stopped" class="center">
        <span class="eye" aria-hidden="true"><View /></span>
        <p class="title">{{ words.say("stopped") }}</p>
        <p class="note">{{ words.say("stoppedNote") }}</p>
        <PgButton size="sm" :loading="state.busy.value" data-testid="workspace-preview-restart" @click="act(() => state.start())">{{ words.say("restart") }}</PgButton>
      </div>
      <p v-if="toast" class="toast" role="status" data-testid="workspace-preview-updated">
        <Check />{{ words.say("updated") }}
      </p>
    </div>
  </section>
</template>

<style scoped>
.ws-preview { display: flex; flex-direction: column; width: 100%; height: 100%; min-height: 0; background: var(--el-bg-color); color: var(--el-text-color-primary); container-type: inline-size; }
.address { flex: none; display: flex; align-items: center; gap: 4px; height: 40px; padding: 0 6px 0 10px; border-bottom: 1px solid var(--el-border-color-lighter); min-width: 0; }
.chip { flex: none; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--pg-accent-wash); color: var(--pg-accent-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 500; }
.path { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; margin-left: 4px; color: var(--el-text-color-regular); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.new-tab { flex: none; display: inline-flex; align-items: center; justify-content: center; width: 28px; height: 28px; border-radius: var(--pg-radius-tag); color: var(--el-text-color-regular); }
.new-tab:hover { background: var(--el-fill-color-light); }
.new-tab:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.new-tab svg { width: 16px; height: 16px; }
.line { flex: none; display: flex; align-items: center; gap: 8px; min-height: 30px; margin: 0; padding: 4px 12px; border-bottom: 1px solid var(--el-border-color-lighter); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.line > span:last-child { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.stale { background: var(--el-color-warning-light-9); }
.stale-text { flex: 1 1 auto; min-width: 0; color: var(--pg-warning-text); }
.link { flex: none; padding: 2px 4px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--pg-warning-text); font: inherit; cursor: pointer; }
.link:hover { background: var(--el-fill-color-light); }
.link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.problem { margin: 0; padding: 6px 12px; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.body { position: relative; flex: 1 1 auto; min-height: 0; display: flex; flex-direction: column; }
iframe { flex: 1 1 auto; display: block; width: 100%; min-height: 0; border: 0; background: #ffffff; }
.center { flex: 1 1 auto; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 6px; padding: 24px; text-align: center; }
.title { margin: 0; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; }
.note { margin: 0 0 6px; max-width: 34em; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.failed { align-items: stretch; justify-content: flex-start; text-align: left; }
.failed .title { color: var(--pg-danger-text); }
.acts { display: flex; flex-wrap: wrap; gap: 8px; }
.excerpt { margin: 0 0 4px; padding: 8px 10px; max-height: 18em; overflow: auto; border-radius: var(--pg-radius-control); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: 1.55; white-space: pre-wrap; overflow-wrap: anywhere; text-align: left; }
.excerpt.in-line { flex: none; margin: 6px 12px; max-height: 10em; }
.eye { display: inline-flex; align-items: center; justify-content: center; width: 32px; height: 32px; margin-bottom: 4px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-light); color: var(--el-text-color-secondary); }
.eye svg { width: 18px; height: 18px; }
.toast { position: absolute; left: 50%; bottom: 16px; transform: translateX(-50%); display: inline-flex; align-items: center; gap: 6px; margin: 0; padding: 6px 12px; border-radius: var(--pg-radius-control); background: var(--pg-tooltip-bg); color: var(--pg-tooltip-fg); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); white-space: nowrap; box-shadow: var(--el-box-shadow-light); }
.toast svg { width: 14px; height: 14px; }
@container (max-width: 420px) {
  .path { visibility: hidden; }
}
</style>
