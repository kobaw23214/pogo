import { describe, expect, it } from 'vitest';
import { readWorkflowHandle, workflowPortLayout } from './agentWorkflowPorts';

const card = (x: number, y: number) => ({ x, y, width: 248, height: 100 });
const join = { source: 'a', target: 'join' };
const upper = { source: 'b', target: 'join' };
const bounds = { a: card(0, 300), b: card(0, 0), join: card(336, 150) };

describe('workflow port allocation', () => {
  it('orders by peer position, not edge serialization, and changes assignments after a drag', () => {
    const edges = [join, upper];
    const first = workflowPortLayout(edges, bounds);
    expect(first.routes.get('b::join')?.targetHandle).toBe('in');
    expect(first.routes.get('a::join')?.targetHandle).toBe('in--1');
    expect(first.slots.get('join')?.in.map(s => s.fraction)).toEqual([1 / 3, 2 / 3]);
    expect(workflowPortLayout([upper, join], bounds)).toEqual(first);
    const moved = workflowPortLayout(edges, { ...bounds, b: card(0, 40) }, {}, first);
    expect(moved.routes).toBe(first.routes);
    const swapped = workflowPortLayout(edges, { ...bounds, b: card(0, 450) }, {}, first);
    expect(swapped.routes.get('a::join')?.targetHandle).toBe('in');
    expect(swapped.routes.get('b::join')?.targetHandle).toBe('in--1');
    expect(workflowPortLayout([join], bounds).slots.size).toBe(0);
  });

  it.each([2, 3, 4, 5])('spreads %i horizontal branches evenly and turns outer branches first', count => {
    const peers = Array.from({ length: count }, (_, i) => 'step' + i);
    const nodes = { split: card(0, 0), ...Object.fromEntries(peers.map((id, i) => [id, card(600, 120 * (i + 1))])) };
    const { slots, routes } = workflowPortLayout(peers.map(target => ({ source: 'split', target })), nodes);
    expect(slots.get('split')?.out.map(p => p.fraction)).toEqual(peers.map((_, i) => (i + 1) / (count + 1)));
    const turns = peers.map(id => routes.get('split::' + id)!.bend);
    // Targets are all below the source. The last (outermost) branch has
    // the shortest horizontal lead, so it doesn't cross the nearer ones.
    expect(turns[0]).toBe(1);
    expect(turns[turns.length - 1]).toBe(-1);
    expect(turns).toEqual([...turns].sort((a, b) => b - a));
  });

  it('distributes vertical links left to right, including a manually pinned direction', () => {
    const nodes = { a: card(310, 0), b: card(0, 0), join: card(155, 300) };
    const layout = workflowPortLayout([join, upper], nodes);
    expect(layout.routes.get('a::join')).toMatchObject({ sourceHandle: 'out-bottom', targetHandle: 'in-top--1' });
    expect(layout.routes.get('b::join')?.targetHandle).toBe('in-top');
    const manual = workflowPortLayout([join, upper], bounds, { 'b::join': { source: 'right', target: 'top' } });
    expect(manual.routes.get('b::join')?.targetHandle).toBe('in-top');
    expect(manual.routes.get('a::join')?.targetHandle).toBe('in');
    expect(manual.slots.size).toBe(0);
  });

  it('keeps branch identities when lower and upper destinations reverse', () => {
    const edges = [{ source: 'gate', target: 'a', branch: 'true' }, { source: 'gate', target: 'b', branch: 'false' }] as const;
    const { slots } = workflowPortLayout([...edges], { gate: card(-350, 150), ...bounds });
    expect(slots.get('gate')?.true[0]?.fraction).toBeCloseTo(2 / 3);
    expect(slots.get('gate')?.false[0]?.fraction).toBeCloseTo(1 / 3);
    expect(readWorkflowHandle('false-bottom--2', 'out')).toEqual({ port: 'false', side: 'bottom' });
    expect(readWorkflowHandle('in--1', 'in')).toEqual({ port: 'in', side: 'left' });
    expect(readWorkflowHandle('in-bottom--x', 'in')).toBeUndefined();
  });

  it('separates crossing wires and does not reroute unrelated cards in the same column', () => {
    const edges = [{ source: 'a', target: 'c' }, { source: 'b', target: 'd' }, { source: 'e', target: 'f' }];
    const nodes = { ...bounds, c: card(336, 0), d: card(336, 300), e: card(0, 500), f: card(336, 540) };
    const { routes } = workflowPortLayout(edges, nodes);
    expect(routes.get('a::c')?.bridge).toBe(true);
    expect(routes.get('b::d')?.bridge).toBe(false);
    expect(routes.get('e::f')).toMatchObject({ bend: 0, bridge: false });
  });
});
