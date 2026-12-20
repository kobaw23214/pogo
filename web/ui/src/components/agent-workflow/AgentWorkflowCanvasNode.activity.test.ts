import { describe, expect, it, vi } from 'vitest';
import { createSSRApp, h } from 'vue';
import { renderToString } from 'vue/server-renderer';
import type { AgentWorkflowCanvasNodeData } from '@/agent/agentWorkflowGraph';

const gesture = vi.hoisted(() => ({
  connectionStartHandle: { value: null as null | { type: string; nodeId: string; id?: string } },
  connectionClickStartHandle: { value: null as null | { type: string; nodeId: string; id?: string } },
  connectionPosition: { value: { x: Number.NaN, y: Number.NaN } },
  connectionRadius: { value: 20 },
  viewport: { value: { x: -40, y: 15, zoom: 0.5 } },
  findNode: () => ({ computedPosition: { x: 100, y: 80 }, dimensions: { width: 240, height: 120 } }),
}));
vi.mock('@vue-flow/core', () => ({
  Handle: { render: () => h('i') },
  Position: { Left: 'left', Right: 'right', Top: 'top', Bottom: 'bottom' },
  useVueFlow: () => gesture,
}));
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string, args?: Record<string, unknown>) => key + (args ? ' ' + JSON.stringify(args) : ''), locale: { value: 'zh-CN' } }) }));
import AgentWorkflowCanvasNode from './AgentWorkflowCanvasNode.vue';

const data = (): AgentWorkflowCanvasNodeData => ({ id: 'node-a', kind: 'agent', title: 'Actual node', description: 'The fixed node instruction', status: 'running', active: false, editable: false, inspectable: true });
const render = (node: AgentWorkflowCanvasNodeData) => renderToString(createSSRApp({ render: () => h(AgentWorkflowCanvasNode, { data: node }) }));

describe('workflow node connection handles', () => {
  it('exposes inputs and outputs on each side while keeping start and end directional', async () => {
    const step = await render(data());
    const start = await render({ ...data(), kind: 'input' });
    const end = await render({ ...data(), kind: 'output' });
    for (const side of ['left', 'top', 'right', 'bottom']) {
      const input = side === 'left' ? 'in' : 'in-' + side;
      const output = side === 'right' ? 'out' : 'out-' + side;
      for (const markup of [step, start]) expect(markup).toContain(`id="${output}" type="source" position="${side}"`);
      for (const markup of [step, end]) expect(markup).toContain(`id="${input}" type="target" position="${side}"`);
    }
    expect(start).not.toContain('type="target"');
    expect(end).not.toContain('type="source"');
  });

  it('distinguishes true and false sources from the input on every side of a condition', async () => {
    const html = await render({ ...data(), editable: true, kind: 'condition', ports: [{ id: 'true', label: 'true' }, { id: 'false', label: 'false' }] });
    expect(html.match(/type="source"[^>]+aw-port-offered/g)).toHaveLength(8);
    expect(html.match(/type="target"[^>]+aw-port-offered/g)).toBeNull();
    for (const side of ['left', 'right', 'top', 'bottom']) {
      for (const branch of ['true', 'false']) {
        const id = side === 'right' ? branch : branch + '-' + side;
        expect(html).toContain(`id="${id}" type="source" position="${side}"`);
        expect(html).toContain(`aria-label="agentWorkflowGraph.branch_${branch} · agentWorkflowGraph.outputPortHint"`);
      }
    }
  });

  it.each(['connectionStartHandle', 'connectionClickStartHandle'] as const)('offers only matching ports during %s', async key => {
    const node = { ...data(), editable: true };
    try {
      gesture[key].value = { type: 'source', nodeId: 'other-node' };
      const receiving = await render(node);
      expect(receiving.match(/type="target"[^>]+aw-port-offered/g)).toHaveLength(4);
      expect(receiving.match(/type="source"[^>]+aw-port-offered/g)).toBeNull();
      expect(await render(data())).not.toContain('aw-port-offered');
      gesture[key].value = { type: 'target', nodeId: 'other-node' };
      const sending = await render(node);
      expect(sending.match(/type="source"[^>]+aw-port-offered/g)).toHaveLength(4);
      expect(sending.match(/type="target"[^>]+aw-port-offered/g)).toBeNull();
      gesture[key].value = { type: 'source', nodeId: node.id, id: 'out' };
      const origin = await render(node);
      expect(origin.match(/aw-port-origin/g)).toHaveLength(1);
      expect(origin).not.toContain('aw-port-offered');
    } finally {
      gesture[key].value = null;
    }
  });

  it('reveals a nearby node before the dragging pointer crosses its edge at the current zoom', async () => {
    try {
      gesture.connectionStartHandle.value = { type: 'source', nodeId: 'other-node' };
      gesture.connectionPosition.value = { x: -10, y: 85 };
      expect(await render({ ...data(), editable: true })).toContain('aw-port-near');
      gesture.connectionPosition.value = { x: -45, y: 85 };
      expect(await render({ ...data(), editable: true })).not.toContain('aw-port-near');
    } finally {
      gesture.connectionStartHandle.value = null;
      gesture.connectionPosition.value = { x: Number.NaN, y: Number.NaN };
    }
  });
});

describe('runtime Agent node activity', () => {
  it('renders the server countdown on the step card until the wait clears', async () => {
    const node = data();
    node.activity = { step_id: node.id, status: 'running', phase: 'rate_limited', observed: true, retry_in_seconds: 72, updated_at: 1000 };
    expect(await render(node)).toContain('rateLimited {&quot;n&quot;:72}');
    node.activity.retry_in_seconds = 71;
    expect(await render(node)).toContain('rateLimited {&quot;n&quot;:71}');
    node.activity.connected = false;
    expect(await render(node)).not.toContain('rateLimited');
    node.activity.connected = true; node.status = 'failed';
    expect(await render(node)).not.toContain('rateLimited');
    node.kind = 'iteration'; node.status = 'running'; node.inspectable = false;
    node.activity.rate_limited_items = [{ index: 0, session_id: 'sid', active_run_id: 'attempt', retry_in_seconds: 71 }];
    expect(await render(node)).toContain('itemsRateLimited {&quot;count&quot;:1,&quot;n&quot;:71}');
  });

  it('does not invent turns, tool counts or an observation timestamp without session evidence', async () => {
    const node = data(); node.activity = { step_id: node.id, status: 'running', phase: 'model', observed: false, turn: 0, tool_count: 0, updated_at: 1000 };
    const html = await render(node);
    expect(html).toContain('activityAwaiting'); expect(html).toContain('workflow-node-inspect');
    expect(html).not.toContain('activityTurn'); expect(html).not.toContain('activityToolCount'); expect(html).not.toContain('activityUpdatedAt');
  });

  it('shows recorded work and marks a disconnected feed while retaining its last activity', async () => {
    const node = data(); node.activity = { step_id: node.id, status: 'running', phase: 'tool', observed: true, turn: 3, tool_name: 'read', tool_count: 2, pending_tool_count: 1, updated_at: 1000, connected: false };
    const html = await render(node);
    expect(html).toContain('activityDoingTools.read'); expect(html).toContain('activityTurn'); expect(html).toContain('activityToolCount'); expect(html).toContain('activityDisconnected');
    expect(html).not.toContain('aw-node-description');
  });

  it('distinguishes real pending tool approval and retains the execution entry after completion', async () => {
    const node = data(); node.activity = { step_id: node.id, status: 'running', phase: 'approval', observed: true, approval_count: 2, updated_at: 1000 };
    expect(await render(node)).toContain('activityApprovals');
    node.status = 'completed'; node.activity = { ...node.activity, status: 'completed', phase: 'completed', tool_count: 4 };
    const html = await render(node); expect(html).toContain('activityPhases.completed'); expect(html).toContain('workflow-node-inspect'); expect(html).toContain('activityUpdatedAt');
  });
});
