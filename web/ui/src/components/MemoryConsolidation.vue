<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { MemoryConsolidationView, MemoryProposalItem } from "@/api/types";
import ConfirmDialog from "./ConfirmDialog.vue";

// Memory consolidation of one Agent scope (web/memory_consolidate.go): what
// the last run changed, for looking into how an Agent's memory got the way it
// is. A run writes what it finds; nothing here waits for anyone.
const props = defineProps<{ scopeId: string; writable: boolean }>();
const emit = defineEmits<{ applied: [] }>();
const { t, locale } = useI18n();
const view = ref<MemoryConsolidationView | null>(null);
const error = ref("");
const busy = ref(false);
const open = reactive(new Set<string>());
const confirm = ref<InstanceType<typeof ConfirmDialog> | null>(null);
let timer: ReturnType<typeof setTimeout> | undefined;
let generation = 0;
let alive = true;

const proposal = computed(() => view.value?.proposal ?? null);
const running = computed(() => view.value?.running === true);

function schedule() {
  clearTimeout(timer);
  timer = undefined;
  if (alive && running.value) timer = setTimeout(() => { void load(); }, 2500);
}
async function load() {
  const request = ++generation;
  try {
    const result = await api.memoryConsolidation(props.scopeId);
    if (!alive || request !== generation) return;
    const wasRunning = running.value;
    view.value = result;
    error.value = "";
    if (wasRunning && !result.running) emit("applied");
  } catch (issue) {
    if (alive && request === generation) error.value = issue instanceof Error ? issue.message : String(issue);
  } finally {
    if (alive && request === generation) schedule();
  }
}
async function start() {
  if (busy.value || running.value || !props.writable) return;
  const ok = await confirm.value?.ask({
    title: t("memoryPanel.reviewStartTitle"), body: t("memoryPanel.reviewStartBody"),
    confirmText: t("memoryPanel.reviewStart"), cancelText: t("memoryPanel.cancel"),
  });
  if (!ok || !alive) return;
  busy.value = true;
  try {
    view.value = await api.consolidateMemory(props.scopeId);
    error.value = "";
  } catch (issue) {
    error.value = issue instanceof Error ? issue.message : String(issue);
  } finally {
    busy.value = false;
    schedule();
  }
}
function toggle(id: string) {
  if (open.has(id)) open.delete(id);
  else open.add(id);
}
function when(iso?: string): string {
  const at = iso ? new Date(iso) : null;
  if (!at || !Number.isFinite(at.getTime())) return "";
  return new Intl.DateTimeFormat(locale.value, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }).format(at);
}
const hasDiff = (item: MemoryProposalItem) => item.kind !== "describe";
// What the consolidations of this Agent have cost and written. `written`
// counts what runs wrote themselves and what a person accepted when changes
// still waited for one.
const stats = computed(() => {
  const s = view.value?.stats;
  if (!s || !(s.runs > 0)) return null;
  return {
    runs: s.runs, sessions: s.sessions_read, k: Math.max(1, Math.round((s.input_tokens + s.output_tokens) / 1000)),
    written: (s.applied ?? 0) + s.accepted, unapplied: (s.skipped ?? 0) + s.rejected + s.stale + s.not_written,
  };
});

watch(() => props.scopeId, () => { open.clear(); view.value = null; void load(); }, { immediate: true });
onBeforeUnmount(() => { alive = false; clearTimeout(timer); });
</script>

<template>
  <section class="consolidation" data-testid="memory-consolidation">
    <div class="cs-head">
      <strong>{{ t("memoryPanel.reviewTitle") }}</strong>
      <span v-if="running" class="cs-running" role="status">{{ t("memoryPanel.reviewRunning") }}</span>
      <span v-else-if="proposal?.items.length" class="cs-meta">
        {{ t("memoryPanel.reviewIntro", { sessions: proposal.sessions, n: proposal.items.length }) }} · {{ t("memoryPanel.reviewUsage", { k: Math.max(1, Math.round((proposal.input_tokens + proposal.output_tokens) / 1000)) }) }} · {{ when(proposal.created_at) }}
      </span>
      <span v-else-if="view?.last_run_at" class="cs-meta">{{ t("memoryPanel.reviewLast", { time: when(view.last_run_at) }) }}</span>
      <span v-else-if="view" class="cs-meta">{{ t("memoryPanel.reviewNever") }}</span>
      <span class="cs-spacer" />
      <button v-if="writable" type="button" class="plain-button" :disabled="busy || running" data-testid="memory-consolidate-now" @click="start">{{ t("memoryPanel.reviewStart") }}</button>
    </div>
    <p v-if="stats" class="cs-stats" data-testid="memory-review-stats">
      {{ t("memoryPanel.reviewStats", stats) }}<template v-if="stats.unapplied">{{ t("memoryPanel.reviewStatsUnapplied", { n: stats.unapplied }) }}</template>
    </p>
    <p v-if="error || view?.last_error" class="cs-error" role="alert">{{ t("memoryPanel.reviewError", { error: error || view?.last_error }) }}</p>
    <ul v-if="proposal?.items.length" class="cs-items">
      <li v-for="item in proposal.items" :key="item.id" class="cs-item" :class="[`kind-${item.kind}`, `status-${item.status}`]" :data-item="item.id">
        <div class="cs-item-head">
          <span class="cs-kind">{{ t(`memoryPanel.kind_${item.kind}`) }}</span>
          <code class="cs-path">{{ item.path }}</code>
          <span class="cs-status">{{ t(`memoryPanel.status_${item.status}`) }}</span>
          <span class="cs-spacer" />
          <button v-if="hasDiff(item)" type="button" class="link-button" :aria-expanded="open.has(item.id)" @click="toggle(item.id)">{{ open.has(item.id) ? t("memoryPanel.reviewHide") : t("memoryPanel.reviewShow") }}</button>
        </div>
        <p v-if="item.description" class="cs-description">{{ item.description }}<span v-if="item.before_description && item.before_description !== item.description" class="cs-was">（{{ item.before_description }}）</span></p>
        <p v-if="item.reason" class="cs-reason">{{ t("memoryPanel.reviewReason") }}：{{ item.reason }}</p>
        <div v-if="open.has(item.id)" class="cs-diff">
          <div v-if="item.before" class="cs-side"><span>{{ t("memoryPanel.reviewBefore") }}</span><pre>{{ item.before }}</pre></div>
          <div v-if="item.content && item.kind !== 'retire'" class="cs-side after"><span>{{ t("memoryPanel.reviewAfter") }}</span><pre>{{ item.content }}</pre></div>
        </div>
      </li>
    </ul>
    <p v-else-if="view && !running" class="cs-hint">{{ t("memoryPanel.reviewHint") }}</p>
    <ConfirmDialog ref="confirm" />
  </section>
</template>

<style scoped>
.consolidation{display:flex;flex-direction:column;gap:10px;padding:14px 16px;border:1px solid var(--el-border-color-lighter);border-radius:var(--pg-radius-card)}
.cs-head{display:flex;align-items:center;flex-wrap:wrap;gap:8px}.cs-head strong{font-size:0.8125rem}
.cs-meta,.cs-running{font-size:0.75rem;color:var(--el-text-color-secondary)}.cs-running{color:var(--pg-accent-text)}
.cs-spacer{flex:1}
.cs-error{margin:0;padding:8px 10px;border-radius:var(--pg-radius-control);background:var(--el-color-danger-light-9);color:var(--pg-danger-text);font-size:0.75rem}.cs-stats{margin:0;color:var(--el-text-color-secondary);font-size:var(--pg-font-note);line-height:1.6}
.cs-hint{margin:0;font-size:0.75rem;line-height:1.7;color:var(--el-text-color-secondary)}
.cs-items{display:flex;flex-direction:column;gap:6px;margin:0;padding:0;list-style:none;max-height:420px;overflow-y:auto}
.cs-item{display:flex;flex-direction:column;gap:4px;padding:9px 11px;border:1px solid var(--el-border-color-lighter);border-radius:var(--pg-radius-control);background:var(--el-bg-color);font-size:0.75rem}
.cs-item.status-accepted,.cs-item.status-rejected,.cs-item.status-stale{opacity:.6}
.cs-item-head{display:flex;align-items:center;flex-wrap:wrap;gap:8px}
.cs-kind{padding:1px 7px;border-radius:var(--pg-radius-tag);background:var(--el-fill-color);font-size:var(--pg-font-note);font-weight:600;color:var(--el-text-color-regular)}
.kind-conflict .cs-kind{background:var(--el-color-warning-light-8);color:var(--el-color-warning-dark-2)}
.kind-retire .cs-kind{background:var(--el-color-danger-light-9);color:var(--pg-danger-text)}
.kind-add .cs-kind{background:var(--el-color-success-light-9);color:var(--pg-success-text)}
.cs-path{font-size:var(--pg-font-note);overflow-wrap:anywhere}
.cs-status{font-size:var(--pg-font-note);color:var(--el-text-color-secondary)}
.cs-description{margin:0;color:var(--el-text-color-primary);line-height:1.6}.cs-was{color:var(--el-text-color-secondary)}
.cs-reason{margin:0;color:var(--el-text-color-secondary);line-height:1.6;overflow-wrap:anywhere}
.cs-diff{display:grid;grid-template-columns:repeat(auto-fit,minmax(200px,1fr));gap:8px}
.cs-side{display:flex;flex-direction:column;gap:4px;min-width:0}.cs-side>span{font-size:var(--pg-font-note);color:var(--el-text-color-secondary)}
.cs-side pre{margin:0;padding:8px;border-radius:var(--pg-radius-tag);background:var(--el-fill-color-light);white-space:pre-wrap;overflow-wrap:anywhere;font-size:var(--pg-font-note);line-height:1.6;max-height:220px;overflow-y:auto}
.cs-side.after pre{background:var(--el-color-success-light-9)}
button{font:inherit;font-size:0.75rem;cursor:pointer}button:disabled{opacity:.5;cursor:default}
.solid-button,.plain-button{display:inline-flex;align-items:center;justify-content:center;min-height:30px;padding:4px 11px;border:1px solid var(--el-border-color);border-radius:var(--pg-radius-control);background:var(--el-bg-color);color:var(--el-text-color-primary)}
.solid-button{background:var(--pg-solid);border-color:var(--pg-solid);color:var(--pg-on-solid)}.plain-button:hover{background:var(--el-fill-color-light)}
.link-button{padding:0;border:0;background:none;color:var(--pg-accent-text)}.link-button.strong{font-weight:600}.link-button:hover{text-decoration:underline}
button:focus-visible{outline:2px solid var(--el-color-primary);outline-offset:2px}
</style>
