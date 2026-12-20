<script setup lang="ts">
import { computed } from 'vue';
import { BaseEdge, EdgeLabelRenderer, getSmoothStepPath, type EdgeProps } from '@vue-flow/core';
import type { AgentWorkflowCanvasRect } from '@/agent/agentWorkflowGraph';
import { workflowEdgeDetour } from '@/agent/agentWorkflowEdgePath';

const props = defineProps<{
  edge: EdgeProps;
  bounds: Record<string, AgentWorkflowCanvasRect>;
  selected: boolean;
  branchLabel?: string;
  insertLabel?: string;
}>();
defineEmits<{ insert: [] }>();

const path = computed(() => {
  const { source, target, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition } = props.edge;
  const obstacles = Object.entries(props.bounds).filter(([id]) => id !== source && id !== target).map(([, rect]) => rect);
  const gap = sourcePosition === 'top' ? sourceY - targetY : sourcePosition === 'bottom' ? targetY - sourceY
    : sourcePosition === 'left' ? sourceX - targetX : targetX - sourceX;
  return workflowEdgeDetour({ x: sourceX, y: sourceY }, { x: targetX, y: targetY }, sourcePosition, targetPosition, obstacles, props.edge.data)
    ?? getSmoothStepPath({ sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, borderRadius: 12, offset: gap > 0 && sourcePosition !== targetPosition ? Math.min(24, gap / 4) : 24 });
});
</script>

<template>
  <BaseEdge :id="edge.id" :path="path[0]" :marker-end="edge.markerEnd" :style="selected ? { ...edge.style, stroke: 'var(--el-color-primary)', strokeWidth: 3 } : edge.style" />
  <EdgeLabelRenderer v-if="branchLabel || insertLabel">
    <div class="aw-edge-label nodrag nopan" :style="{ transform: 'translate(-50%, -50%) translate(' + path[1] + 'px, ' + path[2] + 'px)' }">
      <span v-if="branchLabel">{{ branchLabel }}</span>
      <button v-if="insertLabel" type="button" class="aw-edge-insert" :aria-label="insertLabel" @click.stop="$emit('insert')">＋</button>
    </div>
  </EdgeLabelRenderer>
</template>

<style scoped>
.aw-edge-label { position: absolute; display: flex; align-items: center; gap: 4px; pointer-events: all; }
.aw-edge-label > span { border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-tag); padding: 2px 5px; background: var(--el-bg-color); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); white-space: nowrap; }
.aw-edge-insert { position: relative; display: flex; align-items: center; justify-content: center; width: 21px; height: 21px; border: 1px solid var(--el-border-color-darker); border-radius: 50%; background: var(--el-bg-color); color: var(--el-text-color-secondary); pointer-events: all; cursor: pointer; font: inherit; font-size: 0.875rem; padding: 0; box-shadow: 0 1px 4px rgb(0 0 0 / 5%); }
.aw-edge-insert:hover, .aw-edge-insert:focus-visible { border-color: var(--el-color-primary); color: var(--pg-accent-text); }
</style>
