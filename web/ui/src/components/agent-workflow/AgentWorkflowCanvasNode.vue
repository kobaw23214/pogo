<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, watch } from "vue";
import { Handle, Position, useVueFlow } from "@vue-flow/core";
import { useI18n } from "vue-i18n";
import type { AgentWorkflowCanvasNodeData } from "@/agent/agentWorkflowGraph";
import { workflowCanvasHandle, type WorkflowPortSlots } from "@/agent/agentWorkflowPorts";
import { Branch, ChevronRight, Close, Code, Decision, Document, Hand, Input, Iteration, Join, Refresh, Sparkles, UserCheck } from "@/components/icons/lineIcons";

import { workflowRateLimitSeconds } from '@/agent/agentWorkflowActivity';

const props = defineProps<{ data: AgentWorkflowCanvasNodeData; portSlots?: WorkflowPortSlots }>();
const emit = defineEmits<{ inspect: [id: string] }>();
const { t, locale } = useI18n();
const sides = [Position.Left, Position.Top, Position.Right, Position.Bottom];
const { connectionStartHandle, connectionClickStartHandle, connectionPosition, connectionRadius, viewport, findNode, updateNodeInternals } = useVueFlow();
const startHandle = computed(() => connectionClickStartHandle.value ?? connectionStartHandle.value);
const offeredPortType = computed(() => {
  if (!props.data.editable) return;
  const start = startHandle.value;
  if (!start) return props.data.kind === 'output' ? 'target' : 'source';
  if (start.nodeId !== props.data.id) return start.type === 'source' ? 'target' : 'source';
});
const nearDraggedConnection = computed(() => {
  if (!connectionStartHandle.value || !offeredPortType.value) return false;
  const node = findNode(props.data.id);
  if (!node?.dimensions.width || !node.dimensions.height) return false;
  const { x, y, zoom } = viewport.value;
  const left = node.computedPosition.x * zoom + x, top = node.computedPosition.y * zoom + y;
  const pointer = connectionPosition.value;
  const dx = Math.max(left - pointer.x, 0, pointer.x - left - node.dimensions.width * zoom);
  const dy = Math.max(top - pointer.y, 0, pointer.y - top - node.dimensions.height * zoom);
  return Math.hypot(dx, dy) <= Math.max(28, connectionRadius.value * zoom);
});
function portClasses(type: 'source' | 'target', id: string) {
  const start = startHandle.value;
  return {
    'aw-port-offered': offeredPortType.value === type,
    'aw-port-origin': props.data.editable && start?.nodeId === props.data.id && start.type === type && start.id === id,
  };
}
const outputs = computed(() => props.data.ports ?? (props.data.kind === 'output' ? [] : [{ id: 'out' as const, label: '' }]));
// The other condition branch must still be draggable when every assigned
// slot on this side belongs to the same branch.
function spareFraction(port: 'in' | 'out' | 'true' | 'false', side: Position) {
  if (port !== 'true' && port !== 'false') return;
  const paired = props.portSlots?.[workflowCanvasHandle(port === 'true' ? 'false' : 'true', side)];
  if (!paired?.length) return;
  return port === 'true' ? paired[0].fraction / 2 : (1 + paired[paired.length - 1].fraction) / 2;
}
const handles = computed(() => {
  const ports = outputs.value.map(port => port.id);
  const offered = props.data.kind === 'input' ? ports : ['in' as const, ...ports];
  return sides.flatMap(side => offered.flatMap(port => {
    const base = workflowCanvasHandle(port, side);
    const slots = props.portSlots?.[base] ?? [{ id: base, fraction: spareFraction(port, side) }];
    return slots.map(({ id, fraction }) => ({
      id, side, port, type: port === 'in' ? 'target' as const : 'source' as const,
      branch: port === 'true' || port === 'false' ? port : undefined,
      fraction,
      style: fraction === undefined ? undefined : {
        [side === Position.Left || side === Position.Right ? 'top' : 'left']: (fraction * 100) + '%',
      },
    }));
  }));
});
// A change in port count can move an existing handle without resizing the
// card. Refresh Vue Flow's hit targets after the new handles are in the DOM.
watch(() => handles.value.map(p => p.id + ':' + p.fraction).join(','), () => {
  updateNodeInternals([props.data.id]);
}, { flush: 'post' });
function outputHint(port: string) {
  const hint = t('agentWorkflowGraph.outputPortHint');
  return port === 'true' || port === 'false' ? t('agentWorkflowGraph.branch_' + port) + ' · ' + hint : hint;
}
const title = computed(() => props.data.kind === "input"
  ? t("mcpEvents.startNode." + (props.data.startMode ?? "manual"))
  : props.data.title || t("agentWorkflowGraph." + props.data.kind));
const kind = computed(() => t("agentWorkflowGraph." + props.data.kind));
const description = computed(() => props.data.repeatProgress ? t(props.data.kind === 'loop' ? 'agentWorkflowGraph.loopProgress' : 'agentWorkflowGraph.iterationProgress', {completed:props.data.repeatProgress.completed,total:props.data.repeatProgress.total,failed:props.data.repeatProgress.failed}) : (props.data.kind === 'code' && props.data.status === 'running' ? t('agentWorkflowGraph.codeRunning', { language:props.data.codeLanguage === 'javascript' ? 'JavaScript' : 'Python' }) : props.data.description) || t("agentWorkflowGraph." + (['input', 'output', 'condition', 'parallel', 'join', 'iteration', 'loop'].includes(props.data.kind) ? props.data.kind + 'Hint' : "emptyTask")));
const duration = computed(() => {
  if (props.data.elapsedMs == null) return "";
  const seconds = Math.round(props.data.elapsedMs / 1000);
  return seconds < 60 ? seconds + "s" : Math.floor(seconds / 60) + "m " + seconds % 60 + "s";
});
const activity = computed(() => props.data.activity);
const retrySeconds = computed(() => workflowRateLimitSeconds(props.data.status, activity.value));
const needsAction = computed(() => props.data.status === 'waiting_confirmation' || props.data.status === 'running' && activity.value?.phase === 'approval');
const stateLabel = computed(() => props.data.status === 'running' && activity.value?.phase === 'approval' ? t('agentWorkflowGraph.activityPhases.approval') : props.data.status ? t(`agentWorkflow.status.${props.data.status}`) : '');
const activityToolKey = computed(() => {
  const name = activity.value?.tool_name;
  if (!name) return '';
  return ['read', 'write', 'edit', 'bash', 'browser'].includes(name) ? name : name.startsWith('docs_') || name === 'office' ? 'office' : name.startsWith('mcp') ? 'mcp' : '';
});
const activityTool = computed(() => activityToolKey.value ? t(`agentWorkflowGraph.activityTools.${activityToolKey.value}`) : activity.value?.tool_name || '');
const activityLabel = computed(() => {
  const current = activity.value;
  if (retrySeconds.value) {
    const count = current?.rate_limited_items?.length;
    return count ? t('agentWorkflowGraph.itemsRateLimited', { count, n: retrySeconds.value }) : t('agentWorkflowGraph.rateLimited', { n: retrySeconds.value });
  }
  if (!current) return t('agentWorkflowGraph.activityAwaiting');
  if (!current.observed && !['queued', 'preparing', 'completed', 'failed', 'interrupted', 'cancelled', 'skipped'].includes(current.phase)) return t('agentWorkflowGraph.activityAwaiting');
  if (current.phase === 'tool' && activityToolKey.value) return t(`agentWorkflowGraph.activityDoingTools.${activityToolKey.value}`);
  if (current.phase === 'tool' && activityTool.value) return t('agentWorkflowGraph.activityUsingTool', { tool: activityTool.value });
  if (current.phase === 'tool_input' && activityTool.value) return t('agentWorkflowGraph.activityPreparingTool', { tool: activityTool.value });
  if (current.phase === 'approval' && current.approval_count) return t('agentWorkflowGraph.activityApprovals', { n: current.approval_count });
  const known = ['queued', 'preparing', 'model', 'thinking', 'answer', 'tool_input', 'tool', 'approval', 'completed', 'failed', 'interrupted', 'cancelled', 'skipped'];
  return known.includes(current.phase) ? t(`agentWorkflowGraph.activityPhases.${current.phase}`) : t('agentWorkflowGraph.activityAwaiting');
});
const activityMetrics = computed(() => {
  const current = activity.value;
  if (!current?.observed) return [];
  const result: string[] = [];
  if (current.turn && current.turn > 0) result.push(t('agentWorkflowGraph.activityTurn', { n: current.turn }));
  if (current.tool_count !== undefined) result.push(t('agentWorkflowGraph.activityToolCount', { n: current.tool_count }));
  if (current.pending_tool_count) result.push(t('agentWorkflowGraph.activityToolsPending', { n: current.pending_tool_count }));
  return result;
});
const activityTime = computed(() => {
  const value = activity.value;
  if (!value?.observed || !value.updated_at || !Number.isFinite(value.updated_at)) return '';
  return new Intl.DateTimeFormat(locale.value, { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' }).format(new Date(value.updated_at));
});
</script>

<template>
  <article class="aw-canvas-node" :class="[data.kind, data.status, { selected: data.active, updated: data.updated, 'aw-node-needs-action': needsAction, 'aw-node-stale': activity?.connected === false, 'aw-port-near': nearDraggedConnection, 'aw-port-touch': data.active && !connectionStartHandle }]" :data-step-id="data.id" :aria-label="stateLabel ? `${title} · ${stateLabel}` : title">
    <div class="aw-node-top">
      <span class="aw-node-icon" aria-hidden="true">
        <UserCheck v-if="data.kind === 'confirm'" />
        <Sparkles v-else-if="data.kind === 'agent'" />
        <Code v-else-if="data.kind === 'code'" />
        <Iteration v-else-if="data.kind === 'iteration'" />
        <Refresh v-else-if="data.kind === 'loop'" />
        <Decision v-else-if="data.kind === 'condition'" />
        <Branch v-else-if="data.kind === 'parallel'" />
        <Join v-else-if="data.kind === 'join'" />
        <Input v-else-if="data.kind === 'input'" />
        <Document v-else />
        <span v-if="data.status === 'running' || needsAction || data.status === 'failed' || data.status === 'interrupted'" class="aw-node-icon-status" :class="{ spinning: data.status === 'running' && !needsAction && activity?.connected !== false }" v-tip="stateLabel"><Hand v-if="needsAction" /><Close v-else-if="data.status === 'failed' || data.status === 'interrupted'" /><i v-else /></span>
      </span>
      <div class="aw-node-heading">
        <span v-if="data.index" class="aw-node-kind"><span class="aw-node-index">{{ data.index }}</span>{{ kind }}</span>
        <strong class="aw-node-title" v-tip="title">{{ title }}</strong>
      </div>
      <span v-if="data.updated" class="aw-node-update">{{ t('agentWorkflowGraph.updated') }}</span>
      <span v-if="data.status" class="aw-node-state"><i aria-hidden="true" />{{ stateLabel }}</span>
    </div>
    <div v-if="data.inspectable || retrySeconds" class="aw-node-activity" :class="{ approval: activity?.phase === 'approval', disconnected: activity?.connected === false }" v-tip="description" data-testid="workflow-node-activity">
      <span class="aw-activity-phase" v-tip="activityLabel">{{ activityLabel }}</span>
      <span v-if="activityMetrics.length" class="aw-activity-metrics">{{ activityMetrics.join(' · ') }}</span>
      <span v-if="activity?.connected === false" class="aw-activity-disconnected">{{ t('agentWorkflowGraph.activityDisconnected') }}</span>
      <time v-else-if="activityTime" class="aw-activity-time">{{ t('agentWorkflowGraph.activityUpdatedAt', { time: activityTime }) }}</time>
    </div>
    <p v-else class="aw-node-description" v-tip="description">{{ description }}</p>
    <div v-if="(data.incomingCount || 0) > 1 || (data.outgoingCount || 0) > 1" class="aw-node-connections" data-testid="workflow-node-connections"><span v-if="(data.incomingCount || 0) > 1" v-tip="t('agentWorkflowGraph.mergeHint')">{{ t('agentWorkflowGraph.incomingCount', { count: data.incomingCount! }) }}</span><span v-if="(data.outgoingCount || 0) > 1" v-tip="t(data.kind === 'condition' ? 'agentWorkflowGraph.conditionHint' : 'agentWorkflowGraph.fanoutHint')">{{ t(data.kind === 'condition' ? 'agentWorkflowGraph.conditionOutputs' : 'agentWorkflowGraph.outgoingCount', { count: data.outgoingCount! }) }}</span></div>
    <small v-if="data.branch" class="aw-branch-result">{{ t('agentWorkflowGraph.selectedBranch', { branch: t('agentWorkflowGraph.branch_' + data.branch) }) }}</small>
    <div v-if="data.outputFile || duration" class="aw-node-detail">
      <span v-if="data.outputFile" class="aw-node-file" v-tip="data.outputFile">{{ data.outputFile }}</span>
      <span v-if="duration" class="aw-node-duration" v-tip="t('agentWorkflowGraph.duration', { value: duration })">{{ duration }}</span>
    </div>
    <button v-if="data.inspectable" type="button" class="aw-node-inspect nodrag nopan" :aria-label="t('agentWorkflowGraph.inspectNodeProcess', { name: title })" data-testid="workflow-node-inspect" @click.stop="emit('inspect', data.id)">{{ t('agentWorkflowGraph.inspectProcess') }}<ChevronRight /></button>
    <Handle v-for="p in handles" :key="p.id" :id="p.id" :type="p.type" :position="p.side"
      :connectable="data.editable" class="aw-port" :class="[portClasses(p.type, p.id), { 'aw-branch-port': p.branch }]"
      :style="p.style" :data-aw-slot="p.fraction" :data-branch="p.branch"
      v-tip="p.type === 'target' ? t('agentWorkflowGraph.inputPortHint') : outputHint(p.port)"
      :aria-label="p.type === 'target' ? t('agentWorkflowGraph.inputPortHint') : outputHint(p.port)" />
  </article>
</template>

<style scoped>
.aw-canvas-node { --aw-node-accent: var(--el-color-primary); width: 248px; min-height: 0; box-sizing: border-box; padding: 14px 15px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-card); background: var(--el-bg-color); color: var(--el-text-color-primary); box-shadow: 0 2px 6px rgb(0 0 0 / 6%); transition: border-color var(--pg-dur-fast) var(--pg-ease), box-shadow var(--pg-dur-fast) var(--pg-ease); }
.aw-canvas-node.selected { border-color: var(--el-color-primary); box-shadow: 0 0 0 3px color-mix(in srgb, var(--el-color-primary) 18%, transparent), 0 5px 16px rgb(0 0 0 / 8%); }
.aw-canvas-node.updated { border-color: var(--el-color-success); box-shadow: 0 0 0 3px color-mix(in srgb, var(--el-color-success) 22%, transparent), 0 5px 16px rgb(0 0 0 / 8%); }
.aw-node-update { margin-left: auto; color: var(--pg-success-text); font-size: var(--pg-font-note); white-space: nowrap; }
.aw-canvas-node.input, .aw-canvas-node.output { --aw-node-accent: var(--el-color-info); }
.aw-canvas-node.confirm { --aw-node-accent: var(--el-color-warning); }
.aw-canvas-node.iteration { --aw-node-accent: #438c9c; }
.aw-canvas-node.loop { --aw-node-accent: #9673bc; }
.aw-canvas-node.code { --aw-node-accent: #6e85cf; }
.aw-canvas-node.condition { --aw-node-accent: #9d72d1; } .aw-canvas-node.parallel, .aw-canvas-node.join { --aw-node-accent: #4b9fbd; }
.aw-branch-result { display: block; margin-top: 5px; font-size: var(--pg-font-note); color: var(--pg-accent-text); }
.aw-canvas-node.completed { --aw-node-accent: var(--el-color-success); }
.aw-canvas-node.failed, .aw-canvas-node.interrupted { --aw-node-accent: var(--el-color-danger); }
.aw-canvas-node.waiting_confirmation, .aw-canvas-node.waiting { --aw-node-accent: var(--el-color-warning); }
.aw-canvas-node.cancelled, .aw-canvas-node.skipped { --aw-node-accent: var(--el-color-info); }
.aw-canvas-node.running{--aw-node-accent:var(--el-color-primary);border-color:var(--el-color-primary-light-5);box-shadow:0 0 0 2px color-mix(in srgb,var(--el-color-primary) 12%,transparent),0 5px 18px rgb(0 0 0 / 9%)}.aw-canvas-node.queued{border-style:dashed}.aw-canvas-node.failed,.aw-canvas-node.interrupted{border-color:var(--el-color-danger-light-5)}.aw-canvas-node.aw-node-needs-action{--aw-node-accent:var(--el-color-warning);border-color:var(--el-color-warning-light-5);box-shadow:0 0 0 2px color-mix(in srgb,var(--el-color-warning) 15%,transparent),0 5px 18px rgb(0 0 0 / 9%)}
.aw-node-top { display: flex; align-items: center; gap: 7px; min-width: 0; }
.aw-node-icon { position:relative;display: flex; flex: none; width: 30px; height: 30px; align-items: center; justify-content: center; border-radius: var(--pg-radius-tag); background: color-mix(in srgb, var(--aw-node-accent) 12%, transparent); color: var(--aw-node-accent); }
.aw-node-icon svg { width: 16px; height: 16px; fill: none; stroke: currentColor; stroke-width: 1.5px; stroke-linecap: round; stroke-linejoin: round; }
/* The family's line: 1.5 pixels at any size (styles/_icons.scss). */
.aw-node-icon svg :is(path, circle, rect, line, polyline) { vector-effect: non-scaling-stroke; }
.aw-node-icon-status{position:absolute;right:-5px;bottom:-4px;display:grid;place-items:center;box-sizing:border-box;width:14px;height:14px;border:2px solid var(--el-bg-color);border-radius:50%;background:var(--aw-node-accent);color:var(--el-bg-color)}.aw-node-icon-status svg{width:10px;height:10px;stroke-width:1.2}.aw-node-icon-status i{display:block;box-sizing:border-box;width:7px;height:7px;border:1.3px solid currentColor;border-right-color:transparent;border-radius:50%}.aw-node-icon-status.spinning i{width:6px;height:6px;border:0;background:currentColor;animation:var(--pg-breathe)}
.aw-node-heading { flex: 1; min-width: 0; display: grid; gap: 2px; }
.aw-node-kind { display: flex; align-items: center; gap: 5px; font-size: var(--pg-font-note); color: var(--el-text-color-secondary); }
.aw-node-index { font-variant-numeric: tabular-nums; font-weight: 700; }
.aw-node-state { margin-left: auto; display: inline-flex; align-items: center; gap: 4px; font-size: var(--pg-font-note); white-space: nowrap; color: var(--aw-node-accent); }
.aw-node-state i { width: 5px; height: 5px; border-radius: 50%; background: currentColor; }
.running .aw-node-state i { animation: var(--pg-breathe); }
.aw-node-needs-action .aw-node-state i{animation:none}.aw-node-needs-action .aw-node-state{font-weight:650}
.aw-node-stale .aw-node-state i{animation:none}.aw-canvas-node.aw-node-stale.running{border-style:dashed}
.aw-node-title { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 0.875rem; line-height: 1.4; font-weight: 650; }
.aw-node-description { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; margin: 7px 0 0; font-size: var(--pg-font-note); line-height: 1.55; color: var(--el-text-color-secondary); white-space: pre-wrap; }
.aw-node-connections{display:flex;flex-wrap:wrap;gap:4px;margin-top:7px;font-size:var(--pg-font-note);line-height:1.4;color:var(--el-text-color-secondary)}.aw-node-connections span{padding:2px 4px;border-radius:4px;background:var(--el-fill-color-light)}
.aw-node-activity { display: flex; flex-direction: column; gap: 3px; margin-top: 7px; min-height: 34px; min-width: 0; }
.aw-activity-phase { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--pg-accent-text); font-size: var(--pg-font-note); line-height: 1.4; }
.completed .aw-activity-phase { color: var(--pg-success-text); }.failed .aw-activity-phase,.interrupted .aw-activity-phase { color: var(--pg-danger-text); }.aw-node-activity.approval .aw-activity-phase { color: var(--pg-warning-text); }
.aw-activity-metrics,.aw-activity-time,.aw-activity-disconnected { font-size: var(--pg-font-note); color: var(--el-text-color-secondary); line-height: 1.4; }.aw-activity-time { color: var(--el-text-color-placeholder); }.aw-activity-disconnected { color: var(--pg-warning-text); }
.aw-node-detail { display: flex; align-items: center; gap: 8px; margin-top: 8px; min-width: 0; font-size: var(--pg-font-note); color: var(--el-text-color-secondary); }
.aw-node-file { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; border-radius: 4px; background: var(--el-fill-color-light); padding: 3px 5px; }
.aw-node-duration { margin-left: auto; font-variant-numeric: tabular-nums; }
.aw-node-inspect { display: flex; align-items: center; justify-content: flex-end; gap: 3px; width: 100%; margin-top: 8px; padding: 6px 0 0; border: 0; border-top: 1px solid var(--el-border-color-lighter); background: transparent; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-note); cursor: pointer; }.aw-node-inspect svg { width: 12px; height: 12px; fill: none; stroke: currentColor; stroke-width: 1.7; stroke-linecap: round; stroke-linejoin: round; }.aw-node-inspect:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 3px; }
.aw-port { visibility: hidden; width: 9px; height: 9px; border: 2px solid var(--el-bg-color); background: var(--aw-node-accent); }
.aw-port.connectable::before { content: ''; position: absolute; inset: -4px; border-radius: 50%; }
/* Hidden handles retain their bounds so existing edges keep their endpoints. */
.aw-canvas-node:hover .aw-port-offered, .aw-port-near .aw-port-offered, .aw-port-origin { visibility: visible; }
@media (hover: none) { .aw-port-touch .aw-port-offered { visibility: visible; } }
.aw-branch-port { display: grid; place-items: center; width: 16px; height: 16px; font-size: var(--pg-font-note); line-height: 1; font-weight: bold; }
.aw-branch-port[data-branch="true"] { --aw-port-position: 27%; }
.aw-branch-port[data-branch="false"] { --aw-port-position: 73%; }
.aw-branch-port.vue-flow__handle-left, .aw-branch-port.vue-flow__handle-right { top: var(--aw-port-position); }
.aw-branch-port.vue-flow__handle-top, .aw-branch-port.vue-flow__handle-bottom { left: var(--aw-port-position); }
.aw-branch-port::after { color: var(--el-bg-color); pointer-events: none; }
.aw-branch-port[data-branch="true"]::after { content: '✓'; }
.aw-branch-port[data-branch="false"]::after { content: '×'; }
@media (prefers-reduced-motion: reduce) { .running .aw-node-state i,.aw-node-icon-status.spinning i { animation: none; } .aw-canvas-node { transition: none; } }
</style>
