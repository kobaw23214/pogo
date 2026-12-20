<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { Arrange, ChevronDown, FitScreen, List, MiniMap as MiniMapIcon, Plus } from "@/components/icons/lineIcons";
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, useId, watch } from "vue";
import { ConnectionMode, MarkerType, VueFlow, useVueFlow, type Connection } from "@vue-flow/core";
import { Background } from "@vue-flow/background";
import { MiniMap } from "@vue-flow/minimap";
import { useI18n } from "vue-i18n";
import type { AgentWorkflowDAG, AgentWorkflowDefinition, AgentWorkflowEdge, AgentWorkflowEdgePorts, AgentWorkflowRun } from "@/api/agentWorkflows";
import type { AgentWorkflowNodeActivity } from '@/agent/agentWorkflowActivity';
import { connectWorkflowGraph, disconnectWorkflowGraphEdge, workflowEdges, workflowEdgeKey } from '@/agent/agentWorkflowDag';
import { AGENT_WORKFLOW_INPUT, agentWorkflowNodeIds, buildAgentWorkflowGraph, arrangeAgentWorkflow, mergeAgentWorkflowPositions, validWorkflowPosition, validWorkflowViewport, workflowCanvasBoundsViewport, workflowCanvasVisibleRect, type AgentWorkflowCanvasInsets, type AgentWorkflowCanvasRect, type AgentWorkflowPositions, type AgentWorkflowViewport } from "@/agent/agentWorkflowGraph";
import { readWorkflowHandle, workflowPortLayout, type WorkflowPortLayout } from '@/agent/agentWorkflowPorts';
import { prefersReducedMotion } from '@/agent/reducedMotion';
import { workflowNodeCount } from '@/agent/agentWorkflowRepeat';
import { AGENT_WORKFLOW_MAX_STEPS } from '@/agent/agentWorkflowLimits';
import AgentWorkflowCanvasNode from "./AgentWorkflowCanvasNode.vue";
import AgentWorkflowSequenceEdge from "./AgentWorkflowSequenceEdge.vue";
import "@vue-flow/core/dist/style.css";
import "@vue-flow/core/dist/theme-default.css";
import "@vue-flow/minimap/dist/style.css";

const props = withDefaults(defineProps<{
  definition: AgentWorkflowDefinition;
  run?: AgentWorkflowRun | null;
  positions?: AgentWorkflowPositions;
  edgePorts?: AgentWorkflowEdgePorts;
  viewport?: AgentWorkflowViewport;
  selectedId?: string;
  editable?: boolean;
  visible?: boolean;
  insets?: AgentWorkflowCanvasInsets;
  updatedIds?: string[];
  activities?: Record<string, AgentWorkflowNodeActivity>;
}>(), { run: null, positions: () => ({}), selectedId: "", editable: false, visible: true });
const emit = defineEmits<{
  select: [id: string]; navigate: [id: string]; insert: [afterId: string | null, edge?: AgentWorkflowEdge]; duplicate: [id: string]; remove: [id: string]; graph: [AgentWorkflowDAG];
  reorder: [move: { stepId: string; index: number }]; positions: [positions: AgentWorkflowPositions]; edgePorts: [ports: AgentWorkflowEdgePorts]; viewport: [viewport: AgentWorkflowViewport];
}>();
const { t, locale } = useI18n();
const canvasId = "agent-workflow-canvas-" + useId();
const { onConnect, onNodeClick, onEdgeClick, onPaneClick, onNodeDragStart, onNodeDragStop, onNodesInitialized, onMoveEnd, findNode, setViewport, getViewport } = useVueFlow(canvasId);
// Start the transformation pane at the saved view, before the first node paint.
// Subsequent changes (including layout conflict resolution) use applyPropViewport.
const startViewport = !props.run && validWorkflowViewport(props.viewport) ? { ...props.viewport } : undefined;
const displayed = computed(() => props.run?.definition ?? props.definition);
const canEdit = computed(() => props.editable && !props.run && !props.definition.archived && !props.definition.deleted);
const canAdd = computed(() => canEdit.value && workflowNodeCount(displayed.value) < AGENT_WORKFLOW_MAX_STEPS);
const frame = ref<HTMLElement | null>(null);
const frameSize = ref({ width: 1, height: 1 }), viewZoom = ref(1);
const safeInsets = computed(() => ({ top: 88, left: 72, right: 16, bottom: 64, ...props.insets }));
const visibleArea = computed(() => workflowCanvasVisibleRect(frameSize.value.width, frameSize.value.height, safeInsets.value));
const viewControlsStyle = computed(() => ({
  "--aw-view-top": Math.max(12, visibleArea.value.y + 6) + "px",
  "--aw-view-right": Math.max(12, frameSize.value.width - visibleArea.value.x - visibleArea.value.width + 12) + "px",
  "--aw-view-bottom": Math.max(12, frameSize.value.height - visibleArea.value.y - visibleArea.value.height + 12) + "px",
}));
const showMiniMap = ref(false), notice = ref("");
const selectedConnectionKey = ref('');
const selectedConnection = computed(() => canEdit.value ? workflowEdges(displayed.value).find(edge => workflowEdgeKey(edge) === selectedConnectionKey.value) : undefined);
// Vue Flow augments these nodes with measurement/interaction state. The pure
// builder enforces our payload type without recursive VueFlow generic expansion.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const flowNodes = ref<any[]>([]);
const graphEdges = shallowRef<ReturnType<typeof buildAgentWorkflowGraph>['edges']>([]);
let localPositions: AgentWorkflowPositions = {};
let transientArrangement = false, arrangementRequest = 0;
let dragging = false, initialViewportApplied = false, userViewport = false, applyingViewport = false, pendingViewport = false, disposed = false;
let observer: ResizeObserver | undefined, resizeTimer: ReturnType<typeof setTimeout> | undefined;
const viewKey = computed(() => [props.definition.agent_id || "", props.definition.id, props.run?.id || "draft"].join(":"));
const edgeBounds = computed<Record<string, AgentWorkflowCanvasRect>>(() => Object.fromEntries(flowNodes.value.map(node => {
  const measured = nodeBounds(node.id);
  return [node.id, { ...node.position, width: measured?.width || 248, height: measured?.height || 168 }];
})));

function color(status: string) {
  if (status === "completed") return "var(--el-color-success)";
  if (status === "running") return "var(--el-color-primary)";
  if (status === "waiting_confirmation" || status === "waiting") return "var(--el-color-warning)";
  if (status === "failed" || status === "interrupted") return "var(--el-color-danger)";
  return "var(--el-border-color-darker)";
}
function syncGraph() {
  if (dragging || disposed) return;
  // A conversation may add or reorder nodes while this canvas is open. Keep
  // the rendered coordinates of existing nodes; only new nodes need placement.
  const retained = props.run ? {} : Object.fromEntries(flowNodes.value.map(node => [node.id, node.position]));
  const graph = buildAgentWorkflowGraph({ definition: props.definition, run: props.run, positions: { ...retained, ...props.positions, ...localPositions }, selectedId: props.selectedId, updatedIds: props.updatedIds, activities: props.activities, editable: canEdit.value });
  flowNodes.value = transientArrangement ? graph.nodes.map(node => ({ ...node, position: localPositions[node.id] ?? node.position })) : graph.nodes;
  graphEdges.value = graph.edges;
}

// Positions and measured card sizes keep changing during a drag even while
// syncGraph is paused. Re-route without replacing nodes or saving derived slots.
const portLayout = computed<WorkflowPortLayout>(previous => workflowPortLayout(
  graphEdges.value.map(edgeWithBranch), edgeBounds.value, props.run ? undefined : props.edgePorts, previous,
));
const routes = computed(() => portLayout.value.routes);
const flowEdges = computed(() => {
  return graphEdges.value.flatMap(edge => {
    const route = routes.value.get(workflowEdgeKey(edgeWithBranch(edge)));
    if (!route) return [];
    const stroke = color(edge.data.status);
    return { ...edge, sourceHandle: route.sourceHandle, targetHandle: route.targetHandle,
      data: { ...edge.data, bend: route.bend, bridge: route.bridge },
      markerEnd: { type: MarkerType.ArrowClosed, color: stroke }, style: { stroke, strokeWidth: 1.8, ...(edge.data.status === 'skipped' ? { strokeDasharray: '5 4', opacity: .55 } : {}) } };
  });
});
function rendered() { return !disposed && props.visible && !!frame.value?.clientWidth && !!frame.value?.clientHeight; }
function nodeBounds(id: string) {
  const node = findNode(id);
  if (!node) return undefined;
  return { x: node.position.x, y: node.position.y, width: node.dimensions.width || 248, height: node.dimensions.height || 168 };
}
function measureFrame() {
  if (frame.value) frameSize.value = { width: frame.value.clientWidth, height: frame.value.clientHeight };
}
function currentVisibleArea() {
  const element = frame.value;
  return workflowCanvasVisibleRect(element?.clientWidth || 1, element?.clientHeight || 1, safeInsets.value);
}
function readableViewport(id: string, center = false): AgentWorkflowViewport | undefined {
  const bounds = nodeBounds(id);
  if (!bounds || !frame.value) return undefined;
  return workflowCanvasBoundsViewport(bounds, currentVisibleArea(), { padding: 24, maxZoom: 0.85, alignStart: !center });
}
function graphBounds(): AgentWorkflowCanvasRect | undefined {
  const bounds = flowNodes.value.map(node => nodeBounds(node.id)).filter((value): value is AgentWorkflowCanvasRect => !!value);
  if (!bounds.length) return undefined;
  const x = Math.min(...bounds.map(value => value.x)), y = Math.min(...bounds.map(value => value.y));
  return { x, y, width: Math.max(...bounds.map(value => value.x + value.width)) - x, height: Math.max(...bounds.map(value => value.y + value.height)) - y };
}
function navigateToStep(event: Event) {
  const select = event.target as HTMLSelectElement;
  if (select.value) emit("navigate", select.value);
  select.value = "";
}
function syncZoom() { viewZoom.value = getViewport().zoom; }
async function focusNode(id: string, force = true) {
  await nextTick();
  if (!rendered() || !id) return;
  const bounds = nodeBounds(id), area = currentVisibleArea(), current = getViewport();
  if (!bounds) return;
  const left = bounds.x * current.zoom + current.x, top = bounds.y * current.zoom + current.y;
  const visible = left >= area.x + 12 && top >= area.y + 12 && left + bounds.width * current.zoom <= area.x + area.width - 12 && top + bounds.height * current.zoom <= area.y + area.height - 12;
  if (!force && visible && current.zoom >= 0.65) return;
  const next = readableViewport(id, true);
  if (!next) return;
  userViewport = true; applyingViewport = true;
  try { await setViewport(next, { duration: prefersReducedMotion() ? 0 : 150 }); initialViewportApplied = true; }
  finally { applyingViewport = false; syncZoom(); }
  emitViewport();
}
async function initialView() {
  await nextTick();
  if (!rendered() || userViewport || applyingViewport || initialViewportApplied) return;
  applyingViewport = true;
  try {
    if (!props.run && validWorkflowViewport(props.viewport)) {
      if (!initialViewportApplied) await setViewport({ ...props.viewport });
    } else {
      const selected = props.selectedId && props.selectedId !== AGENT_WORKFLOW_INPUT ? props.selectedId : AGENT_WORKFLOW_INPUT;
      const next = readableViewport(selected, selected !== AGENT_WORKFLOW_INPUT);
      if (!next) return;
      await setViewport(next);
    }
    initialViewportApplied = true;
  } finally { applyingViewport = false; syncZoom(); }
}
function scheduleInitialView() {
  clearTimeout(resizeTimer);
  if (userViewport) return;
  resizeTimer = setTimeout(() => void initialView(), 80);
}
async function applyPropViewport() {
  if (props.run || !validWorkflowViewport(props.viewport)) return;
  if (!rendered()) { pendingViewport = true; return; }
  pendingViewport = false;
  const next = { ...props.viewport }, current = getViewport();
  // Parent echoes our own gestures and can also explicitly accept a remote
  // layout. Apply the latter even after panning, without saving it back again.
  if (Math.abs(next.x - current.x) < 0.01 && Math.abs(next.y - current.y) < 0.01 && Math.abs(next.zoom - current.zoom) < 0.0001) return;
  applyingViewport = true;
  try { await setViewport(next); initialViewportApplied = true; }
  finally { applyingViewport = false; syncZoom(); }
}
function emitViewport() {
  if (!canEdit.value || !rendered()) return;
  const value = getViewport();
  if (validWorkflowViewport(value)) emit("viewport", { x: value.x, y: value.y, zoom: value.zoom });
}
async function changeView(action: "fit" | "in" | "out") {
  if (!rendered()) return;
  userViewport = true; applyingViewport = true;
  try {
    const area = currentVisibleArea();
    if (action === "fit") {
      const bounds = graphBounds();
      if (bounds) await setViewport(workflowCanvasBoundsViewport(bounds, area), { duration: prefersReducedMotion() ? 0 : 150 });
    } else {
      const current = getViewport(), zoom = Math.max(0.1, Math.min(2, current.zoom * (action === "in" ? 1.2 : 1 / 1.2)));
      const x = area.x + area.width / 2, y = area.y + area.height / 2;
      await setViewport({ x: x - (x - current.x) / current.zoom * zoom, y: y - (y - current.y) / current.zoom * zoom, zoom }, { duration: prefersReducedMotion() ? 0 : 120 });
    }
  } finally { applyingViewport = false; syncZoom(); }
  emitViewport();
}
async function arrange() {
  const request = ++arrangementRequest, definition = displayed.value;
  const measurements = Object.fromEntries(flowNodes.value.map(node => [node.id, findNode(node.id)?.dimensions]));
  try {
    const positions = await arrangeAgentWorkflow(definition, measurements);
    if (disposed || request !== arrangementRequest || definition !== displayed.value || !props.visible) return;
    localPositions = positions;
  } catch {
    if (!disposed && request === arrangementRequest) notice.value = t('agentWorkflow.failed');
    return;
  }
  transientArrangement = !canEdit.value;
  if (canEdit.value) emit("positions", { ...localPositions });
  syncGraph();
  await nextTick(); await changeView("fit");
}
function insertOnEdge(source: string, target: string, branch?: AgentWorkflowEdge['branch']) {
  if (!canAdd.value) return;
  const edge = workflowEdges(displayed.value).find(item => item.source === source && item.target === target && item.branch === branch);
  if (edge) emit('insert', source === AGENT_WORKFLOW_INPUT ? null : source, displayed.value.graph ? { ...edge } : undefined);
}
function edgeWithBranch(edge: { source: string; target: string; data?: { branch?: AgentWorkflowEdge['branch'] } }): AgentWorkflowEdge {
  return { source: edge.source, target: edge.target, branch: edge.data?.branch };
}
function connectionRoute(connection: Connection) {
  const source = readWorkflowHandle(connection.sourceHandle, 'out'), target = readWorkflowHandle(connection.targetHandle, 'in');
  if (!source || source.port === 'in' || !target || target.port !== 'in') return;
  const branch = source.port === 'out' ? undefined : source.port;
  const conditional = displayed.value.steps.find(step => step.id === connection.source)?.kind === 'condition';
  if (conditional !== !!branch) return;
  const edge = { source: connection.source, target: connection.target, branch };
  const key = workflowEdgeKey(edge);
  const existing = workflowEdges(displayed.value).some(item => workflowEdgeKey(item) === key);
  const graph = !existing && canEdit.value ? connectWorkflowGraph(displayed.value, edge.source, edge.target, source.port) : undefined;
  if (existing || graph) return { key, graph, ports: { source: source.side, target: target.side } };
}
function validConnection(connection: Connection) { return !!connectionRoute(connection); }
function edgeLabel(source: string) { return source === AGENT_WORKFLOW_INPUT ? t("agentWorkflowGraph.input") : source === '__output' ? t('agentWorkflowGraph.output') : displayed.value.steps.find(step => step.id === source)?.title || source; }
function insertEdgeLabel(edge: AgentWorkflowEdge) {
  const name = edgeLabel(edge.source);
  return edge.branch ? t('agentWorkflowGraph.insertBranch', { name, branch: t('agentWorkflowGraph.branch_' + edge.branch) }) : t('agentWorkflowGraph.insertAfter', { name });
}
function selectConnection(source: string, target: string, branch?: 'true' | 'false') {
  if (!canEdit.value) return;
  selectedConnectionKey.value = workflowEdgeKey({ source, target, ...(branch ? { branch } : {}) }); notice.value = ''; emit('select', '');
  frame.value?.parentElement?.focus({ preventScroll: true });
}
function removeConnection() {
  const edge = selectedConnection.value;
  if (!edge || !canEdit.value) return;
  const graph = disconnectWorkflowGraphEdge(displayed.value, edge);
  if (graph) { emit('graph', graph); selectedConnectionKey.value = ''; notice.value = t('agentWorkflowGraph.connectionRemoved'); }
}
function connectionKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') { if (selectedConnectionKey.value) { selectedConnectionKey.value = ''; event.preventDefault(); event.stopPropagation(); } return; }
  const target = event.target as HTMLElement | null;
  if (!selectedConnection.value || !canEdit.value || !['Delete', 'Backspace'].includes(event.key) || target?.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(target?.tagName || '')) return;
  event.preventDefault(); event.stopPropagation(); removeConnection();
}

onNodeClick(({ node }) => { selectedConnectionKey.value = ''; notice.value = ""; emit("select", node.id); });
onEdgeClick(({ edge }) => { selectConnection(edge.source, edge.target, edge.data?.branch); });
onPaneClick(() => { selectedConnectionKey.value = ''; notice.value = ""; emit("select", ""); });
onConnect(connection => {
  if (!canEdit.value) return;
  const route = connectionRoute(connection);
  if (!route) { notice.value = t('agentWorkflowGraph.invalidConnection'); return; }
  if (route.graph) emit('graph', route.graph);
  emit('edgePorts', { ...props.edgePorts, [route.key]: route.ports });
  selectedConnectionKey.value = '';
  notice.value = route.graph ? t('agentWorkflowGraph.connectionAdded') : '';
});
onNodeDragStart(() => { ++arrangementRequest; dragging = true; userViewport = true; });
onNodeDragStop(() => {
  dragging = false;
  if (!canEdit.value) { syncGraph(); return; }
  const ids = new Set(agentWorkflowNodeIds(displayed.value));
  const positions: AgentWorkflowPositions = {};
  for (const node of flowNodes.value) if (ids.has(node.id) && validWorkflowPosition(node.position)) positions[node.id] = { x: node.position.x, y: node.position.y };
  localPositions = mergeAgentWorkflowPositions(displayed.value, positions);
  emit("positions", { ...localPositions });
  syncGraph();
});
onNodesInitialized(() => { if (!initialViewportApplied) void initialView(); });
onMoveEnd(({ event }) => {
  if (!rendered()) return;
  syncZoom();
  if (applyingViewport) return;
  const source = event && "sourceEvent" in event ? event.sourceEvent : event;
  if (!source) return;
  userViewport = true; emitViewport();
});

watch(viewKey, () => {
  ++arrangementRequest; transientArrangement = false;
  localPositions = {}; flowNodes.value = []; selectedConnectionKey.value = ''; dragging = false; initialViewportApplied = false; userViewport = false; pendingViewport = false; notice.value = "";
  syncGraph(); scheduleInitialView();
});
watch(canEdit, editable => {
  if (editable && transientArrangement) {
    transientArrangement = false; localPositions = {}; flowNodes.value = [];
    syncGraph();
  }
});
watch([displayed, () => props.edgePorts, () => props.run?.steps, () => props.run?.status, () => props.selectedId, () => props.updatedIds, () => props.activities, canEdit, locale], syncGraph, { deep: true, immediate: true });
watch(() => props.positions, () => {
  if (dragging || transientArrangement) return;
  localPositions = {}; syncGraph();
  if (!userViewport && !validWorkflowViewport(props.viewport)) { initialViewportApplied = false; scheduleInitialView(); }
}, { deep: true });
watch(() => props.viewport, async () => { await nextTick(); await applyPropViewport(); }, { deep: true });
watch(() => props.selectedId, id => { if (initialViewportApplied && id) void focusNode(id, false); });
watch(() => props.visible, async visible => { if (!visible) return; syncGraph(); await nextTick(); if (pendingViewport) await applyPropViewport(); scheduleInitialView(); });
onMounted(() => {
  measureFrame();
  if (frame.value && typeof ResizeObserver !== "undefined") {
    observer = new ResizeObserver(() => {
      measureFrame();
      if (!userViewport && (props.run || !validWorkflowViewport(props.viewport))) initialViewportApplied = false;
      scheduleInitialView();
    });
    observer.observe(frame.value);
  }
  scheduleInitialView();
});
onBeforeUnmount(() => {
  disposed = true; clearTimeout(resizeTimer); observer?.disconnect();
});
defineExpose({ fit: () => changeView("fit"), focus: (id: string) => focusNode(id), arrange });
</script>

<template>
  <section class="aw-graph" :style="viewControlsStyle" tabindex="0" :aria-label="t('agentWorkflowGraph.canvas')" data-testid="agent-workflow-canvas" @keydown="connectionKeydown">
    <div ref="frame" class="aw-graph-frame">
      <VueFlow :id="canvasId" v-model:nodes="flowNodes" :edges="flowEdges" :default-viewport="startViewport" :connection-mode="ConnectionMode.Strict" :delete-key-code="null" :nodes-draggable="canEdit" :nodes-connectable="canEdit" :edges-updatable="false" :is-valid-connection="validConnection" :min-zoom="0.1" :max-zoom="2" class="aw-flow">
        <Background :gap="22" :size="1.1" pattern-color="var(--el-border-color)" />
        <MiniMap v-if="showMiniMap" pannable zoomable node-color="var(--el-fill-color-dark)" node-stroke-color="var(--el-text-color-secondary)" mask-color="var(--el-fill-color-light)" />
        <template #node-procedure="node"><AgentWorkflowCanvasNode :data="node.data" :port-slots="portLayout.slots.get(node.id)" @inspect="id => emit('select', id)" /></template>
        <template #edge-sequence="edge">
          <!-- Vue Flow reuses its slot attributes. Snapshot them so the post-layout
               endpoint update also invalidates the path and its insert label. -->
          <AgentWorkflowSequenceEdge
            v-if="edge.sourceNode.dimensions.width && edge.sourceNode.dimensions.height && edge.targetNode.dimensions.width && edge.targetNode.dimensions.height"
            :edge="{ ...edge }" :bounds="edgeBounds"
            :selected="!!selectedConnection && selectedConnectionKey === workflowEdgeKey(edgeWithBranch(edge))"
            :branch-label="edge.data?.branch && t('agentWorkflowGraph.branch_' + edge.data.branch)"
            :insert-label="canAdd ? insertEdgeLabel(edgeWithBranch(edge)) : undefined"
            @insert="insertOnEdge(edge.source, edge.target, edge.data?.branch)" />
        </template>
      </VueFlow>
    </div>
    <div class="aw-view-controls" role="group" :aria-label="t('agentWorkflowGraph.viewControls')" @pointerdown.stop @wheel.stop>
      <label class="aw-step-picker" v-tip="t('agentWorkflowGraph.goToStep')">
        <List />
        <span>{{ t('agentWorkflowGraph.stepCount', { count: displayed.steps.length }) }}</span>
        <ChevronDown class="aw-picker-arrow" />
        <select :aria-label="t('agentWorkflowGraph.goToStep')" data-testid="workflow-step-picker" @change="navigateToStep">
          <option value="" selected disabled>{{ t('agentWorkflowGraph.goToStep') }}</option>
          <option v-for="node in flowNodes" :key="node.id" :value="node.id">{{ node.data.index ? node.data.index + ' · ' : '' }}{{ node.data.title || t('agentWorkflowGraph.' + node.data.kind) }}{{ node.data.status ? ' · ' + t('agentWorkflow.status.' + node.data.status) : '' }}</option>
        </select>
      </label>
      <span class="aw-view-divider" aria-hidden="true" />
      <button type="button" class="icon" v-tip="t('agentWorkflowGraph.zoomOut')" :aria-label="t('agentWorkflowGraph.zoomOut')" :disabled="viewZoom <= 0.1" @click="changeView('out')">−</button>
      <span class="aw-view-zoom">{{ Math.round(viewZoom * 100) }}%</span>
      <button type="button" class="icon" v-tip="t('agentWorkflowGraph.zoomIn')" :aria-label="t('agentWorkflowGraph.zoomIn')" :disabled="viewZoom >= 2" @click="changeView('in')"><Plus /></button>
      <button type="button" class="icon" v-tip="t('agentWorkflowGraph.fit')" :aria-label="t('agentWorkflowGraph.fit')" @click="changeView('fit')">
        <FitScreen />
      </button>
      <button type="button" class="aw-arrange" v-tip="t('agentWorkflowGraph.arrange')" :aria-label="t('agentWorkflowGraph.arrange')" data-testid="workflow-arrange" @click="arrange">
        <Arrange />
        <span>{{ t('agentWorkflowGraph.arrange') }}</span>
      </button>
      <button type="button" class="icon" v-tip="t('agentWorkflowGraph.miniMap')" :aria-label="t('agentWorkflowGraph.miniMap')" :aria-pressed="showMiniMap" @click="showMiniMap = !showMiniMap">
        <MiniMapIcon />
      </button>
    </div>
    <div class="aw-canvas-feedback" data-testid="workflow-canvas-feedback" @pointerdown.stop @wheel.stop>
      <slot name="feedback" />
      <div v-if="selectedConnection" class="aw-connection-toolbar" role="group" :aria-label="t('agentWorkflowGraph.connectionActions')" data-testid="workflow-connection-actions" @pointerdown.stop @wheel.stop><span>{{ edgeLabel(selectedConnection.source) }} → {{ edgeLabel(selectedConnection.target) }}<small v-if="selectedConnection.branch"> · {{ t('agentWorkflowGraph.branch_' + selectedConnection.branch) }}</small></span><button type="button" class="aw-disconnect" @click="removeConnection">{{ t('agentWorkflowGraph.removeConnection') }}</button><button type="button" :aria-label="t('agentWorkflowGraph.closeConnectionActions')" @click="selectedConnectionKey = ''">×</button></div>
      <p v-if="notice" class="aw-graph-hint" role="status">{{ notice }}</p>
    </div>
  </section>
</template>

<style scoped>
.aw-graph { position: absolute; inset: 0; min-width: 0; min-height: 0; overflow: hidden; background: var(--el-fill-color-extra-light); container-type: inline-size; }
.aw-graph-frame { position: absolute; inset: 0; min-width: 0; min-height: 0; }
.aw-flow { width: 100%; height: 100%; min-height: 0; }
.aw-view-controls { position: absolute; z-index: 4; right: var(--aw-view-right); top: var(--aw-view-top); display: flex; align-items: center; gap: 4px; max-width: calc(100% - 24px); padding: 6px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card); background: var(--el-bg-color); color: var(--el-text-color-primary); box-shadow: 0 5px 22px rgb(0 0 0 / 10%); pointer-events: auto; }
.aw-view-controls button { appearance: none; border: 0; border-radius: var(--pg-radius-tag); padding: 5px 8px; background: transparent; color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-note); white-space: nowrap; cursor: pointer; }
.aw-view-controls button:hover:not(:disabled), .aw-view-controls button[aria-pressed="true"] { color: var(--pg-accent-text); background: var(--el-color-primary-light-9); }
.aw-view-controls button:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.aw-view-controls button:disabled { opacity: .42; cursor: not-allowed; }
.aw-view-controls button.icon { display: grid; place-items: center; width: 30px; height: 30px; padding: 0; font-size: 1rem; }
.aw-arrange { display: inline-flex; align-items: center; justify-content: center; gap: 5px; height: 30px; }
.aw-view-controls svg { width: 1rem; height: 1rem; flex: none; }
.aw-step-picker { position: relative; display: flex; align-items: center; justify-content: center; gap: 6px; height: 30px; min-width: 34px; padding-inline: 7px; border-radius: var(--pg-radius-tag); font-size: var(--pg-font-note); color: var(--el-text-color-regular); white-space: nowrap; }
.aw-step-picker:hover { background: var(--el-fill-color-light); }
.aw-step-picker:focus-within { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.aw-step-picker svg.aw-picker-arrow { width: .7rem; height: .7rem; }
.aw-step-picker select { position: absolute; inset: 0; width: 100%; height: 100%; opacity: 0; cursor: pointer; }
.aw-step-picker select option { color: var(--el-text-color-primary); background: var(--el-bg-color); }
.aw-view-divider { width: 1px; height: 17px; background: var(--el-border-color-lighter); }
.aw-view-zoom { min-width: 36px; text-align: center; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); font-variant-numeric: tabular-nums; }
.aw-canvas-feedback{position:absolute;z-index:14;left:76px;bottom:var(--aw-view-bottom);display:flex;flex-direction:column;align-items:flex-start;gap:7px;max-width:min(540px,calc(100% - 100px));max-height:45%;overflow:auto;pointer-events:none}.aw-canvas-feedback>*{pointer-events:auto}.aw-graph-hint { box-sizing:border-box;max-width:100%; margin: 0; padding: 9px 12px; border: 1px solid var(--el-color-primary-light-5); border-radius: var(--pg-radius-control); background: var(--el-bg-color); color: var(--pg-accent-text); font-size: var(--pg-font-note); line-height: 1.5; box-shadow: 0 4px 18px rgb(0 0 0 / 8%); pointer-events: none; }
.aw-connection-toolbar{box-sizing:border-box;display:flex;align-items:center;gap:9px;max-width:100%;padding:8px 10px;border:1px solid var(--el-border-color);border-radius:var(--pg-radius-control);background:var(--el-bg-color);box-shadow:var(--el-box-shadow-light);font-size:var(--pg-font-note);color:var(--el-text-color-primary)}.aw-connection-toolbar>span{overflow:hidden;white-space:nowrap;text-overflow:ellipsis}.aw-connection-toolbar button{flex:none;border:1px solid var(--el-border-color);border-radius:var(--pg-radius-tag);background:var(--el-bg-color);color:var(--el-text-color-regular);font:inherit;padding:4px 7px;cursor:pointer}.aw-connection-toolbar .aw-disconnect{color:var(--pg-danger-text)}.aw-connection-toolbar button:focus-visible{outline:2px solid var(--el-color-primary);outline-offset:2px}
.aw-flow :deep(.vue-flow__minimap) { right: var(--aw-view-right); top: calc(var(--aw-view-top) + 52px); bottom: auto; width: 145px; height: 92px; border-radius: var(--pg-radius-control); overflow: hidden; border: 1px solid var(--el-border-color); background: var(--el-bg-color); box-shadow: none; }
.aw-flow :deep(.vue-flow__node-procedure) { border-radius: var(--pg-radius-card); }
.aw-flow :deep(.vue-flow__node-procedure:focus-visible) { outline: 2px solid var(--el-color-primary); outline-offset: 4px; }
@container (max-width: 600px) {
  .aw-view-controls { gap: 1px; padding: 3px; right: 8px; }
  .aw-step-picker span { display: none; }
  .aw-view-controls .aw-arrange { width: 30px; padding: 0; }
  .aw-arrange span { display: none; }
  .aw-view-zoom { min-width: 31px; }
}
</style>
