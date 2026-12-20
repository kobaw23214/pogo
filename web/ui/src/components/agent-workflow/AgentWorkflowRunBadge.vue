<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { Check, Close, Hand } from "@/components/icons/lineIcons";
import { computed } from 'vue';
import { useI18n } from 'vue-i18n';

const props = withDefaults(defineProps<{ status: string; count?: number; stale?: boolean }>(), { count: 0, stale: false });
const { t } = useI18n();
const label = computed(() => props.status === 'cancelling' ? t('agentWorkflow.cancelling') : t(`agentWorkflow.status.${props.status}`));
const description = computed(() => `${label.value}${props.count > 1 ? ` · ${props.count}` : ''}${props.stale ? ` · ${t('agentWorkflow.activityReconnecting')}` : ''}`);
</script>

<template>
  <span class="aw-run-badge" :class="[status, { stale }]" v-tip="description" :aria-label="description" data-testid="workflow-run-badge">
    <span class="aw-run-badge-mark" aria-hidden="true"><Hand v-if="status === 'waiting_confirmation'" /><Check v-else-if="status === 'completed'" /><Close v-else-if="status === 'failed' || status === 'interrupted'" /><i v-else /></span>
    <span>{{ label }}</span><strong v-if="count > 1">{{ count }}</strong><span v-if="stale" class="aw-run-badge-stale" aria-hidden="true">↻</span>
  </span>
</template>

<style scoped>
.aw-run-badge{--aw-state-color:var(--el-color-info);display:inline-flex;align-items:center;gap:5px;max-width:100%;padding:4px 7px;border:1px solid color-mix(in srgb,var(--aw-state-color) 28%,transparent);border-radius:var(--pg-radius-tag);background:color-mix(in srgb,var(--aw-state-color) 8%,var(--el-bg-color));color:var(--aw-state-color);font-size:var(--pg-font-note);line-height:1.4;font-weight:550;white-space:nowrap;vertical-align:middle}
.aw-run-badge.running{--aw-state-color:var(--el-color-primary)}.aw-run-badge.waiting_confirmation{--aw-state-color:var(--el-color-warning)}.aw-run-badge.completed{--aw-state-color:var(--el-color-success)}.aw-run-badge.failed,.aw-run-badge.interrupted{--aw-state-color:var(--el-color-danger)}
.aw-run-badge-mark{display:grid;place-items:center;flex:none;width:12px;height:12px}.aw-run-badge-mark svg{width:14px;height:14px;fill:none;stroke:currentColor;stroke-width:1.5px;stroke-linecap:round;stroke-linejoin:round}.aw-run-badge-mark svg :is(path,circle,rect,line,polyline){vector-effect:non-scaling-stroke}.aw-run-badge-mark i{width:6px;height:6px;border-radius:50%;background:currentColor}.running:not(.stale) .aw-run-badge-mark i{animation:var(--pg-breathe)}
.aw-run-badge strong{font-size:var(--pg-font-note);line-height:1.2;padding:1px 4px;border-radius:4px;background:color-mix(in srgb,var(--aw-state-color) 12%,transparent);font-variant-numeric:tabular-nums}.aw-run-badge.stale{border-style:dashed}.aw-run-badge-stale{font-size:0.75rem;color:var(--pg-warning-text)}
@media(prefers-reduced-motion:reduce){.running .aw-run-badge-mark i{animation:none!important}}
</style>
