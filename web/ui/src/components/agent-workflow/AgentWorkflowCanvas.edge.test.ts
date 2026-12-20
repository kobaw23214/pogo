import { BaseEdge, Position } from '@vue-flow/core';
import { defineComponent, h, nextTick, reactive, ref, watch } from 'vue';
import { expect, it, vi } from 'vitest';
import { clientComponent, find, mountComponent } from '../websiteComponentTestHarness';
import AgentWorkflowCanvas from './AgentWorkflowCanvas.vue';
import AgentWorkflowSequenceEdge from './AgentWorkflowSequenceEdge.vue';

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: ref('zh-CN') }) }));

// Like Vue Flow, render the slot as a functional component (Vue reuses its
// attributes) and apply measured node positions after updating the graph.
const dimensions = reactive({ width: 0, height: 0 });
const Flow = defineComponent({
  inheritAttrs: false,
  props: ['nodes', 'edges'],
  setup(props, { slots }) {
    const measured = ref(props.nodes);
    watch(() => props.nodes, nodes => { measured.value = nodes; }, { flush: 'post' });
    return () => {
      const [source, target] = measured.value;
      return h(slots['edge-sequence']!, {
        ...props.edges[0], sourceNode: { dimensions }, targetNode: { dimensions },
        sourcePosition: Position.Right, targetPosition: Position.Left,
        sourceX: source.position.x + 248, sourceY: source.position.y + 52,
        targetX: target.position.x, targetY: target.position.y + 52,
      });
    };
  },
});

it('moves the wire and insert button as soon as the saved layout reaches Vue Flow', async () => {
  const props = reactive({
    definition: { id: 'flow', name: 'Flow', steps: [{ id: 'parse', kind: 'agent', task: 'Parse' }] },
    editable: true, positions: {},
  });
  const { app, root } = mountComponent(AgentWorkflowCanvas, './agent-workflow/AgentWorkflowCanvas.vue', props, app => {
    app.component('VueFlow', Flow);
    app.component('AgentWorkflowSequenceEdge', clientComponent(AgentWorkflowSequenceEdge, './agent-workflow/AgentWorkflowSequenceEdge.vue'));
    app.component('BaseEdge', BaseEdge);
    app.component('EdgeLabelRenderer', (_, { slots }) => slots.default?.());
    for (const name of ['AgentWorkflowCanvasNode', 'Background', 'MiniMap', 'List', 'ChevronDown', 'Plus', 'FitScreen', 'Arrange', 'MiniMapIcon']) app.component(name, () => null);
  });
  try {
    const wire = () => find(root, node => node.props.class === 'vue-flow__edge-path').props.d;
    const label = () => find(root, node => String(node.props.class).includes('aw-edge-label')).props.style;
    expect(wire).toThrow();
    expect(label).toThrow();
    Object.assign(dimensions, { width: 248, height: 104 });
    await nextTick();
    expect(wire()).toContain('358 144');
    expect(label()).toMatchObject({ transform: expect.stringContaining('327px, 144px') });
    props.positions = { __input: { x: 48, y: 164 }, parse: { x: 384, y: 164 } };
    await nextTick();
    expect(wire()).toMatch(/^M296 216.*L384 216$/);
    expect(label()).toMatchObject({ transform: expect.stringContaining('340px, 216px') });
  } finally {
    app.unmount();
  }
});
