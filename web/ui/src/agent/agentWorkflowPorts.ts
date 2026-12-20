import type { AgentWorkflowEdge, AgentWorkflowEdgePorts, AgentWorkflowPortSide } from '@/api/agentWorkflows';
import { workflowEdgeKey } from './agentWorkflowDag';
import type { AgentWorkflowCanvasRect } from './agentWorkflowGraph';

type Port = 'in' | 'out' | 'true' | 'false';

export function workflowCanvasHandle(port: Port, side: AgentWorkflowPortSide): string {
  const defaultSide = port === 'in' ? 'left' : 'right';
  return side === defaultSide ? port : `${port}-${side}`;
}

export function readWorkflowHandle(handle: string | null | undefined, fallback: 'in' | 'out') {
  // Only the logical port and side are persisted. Slots change during a drag.
  const match = /^(in|out|true|false)(?:-(left|right|top|bottom))?(?:--[1-9]\d*)?$/.exec(handle || fallback);
  if (!match) return;
  const port = match[1] as Port;
  const side = (match[2] || (port === 'in' ? 'left' : 'right')) as AgentWorkflowPortSide;
  return { port, side };
}

// Prefer the gap between columns. Nodes stacked in the same column connect
// vertically, so their lines do not double back around the side of either card.
export function facingWorkflowPorts(a: AgentWorkflowCanvasRect, b: AgentWorkflowCanvasRect): { source: AgentWorkflowPortSide; target: AgentWorkflowPortSide } {
  const dx = b.x + b.width / 2 - a.x - a.width / 2;
  const dy = b.y + b.height / 2 - a.y - a.height / 2;
  const horizontalGap = Math.abs(dx) - (a.width + b.width) / 2;
  const verticalGap = Math.abs(dy) - (a.height + b.height) / 2;
  const stacked = verticalGap >= 16 && Math.abs(dy) > 1.25 * Math.abs(dx);
  if (!stacked && (horizontalGap >= 16 || horizontalGap >= verticalGap)) {
    return dx >= 0 ? { source: 'right', target: 'left' } : { source: 'left', target: 'right' };
  }
  return dy >= 0 ? { source: 'bottom', target: 'top' } : { source: 'top', target: 'bottom' };
}

export type WorkflowPortSlots = Record<string, { id: string; fraction: number }[]>;
export interface WorkflowPortLayout {
  routes: Map<string, { sourceHandle: string; targetHandle: string; bend: number; bridge: boolean }>;
  slots: Map<string, WorkflowPortSlots>;
}

interface Endpoint {
  handle: string;
  side: AgentWorkflowPortSide;
  along: number;
  across: number;
}
interface Route {
  source: Endpoint;
  target: Endpoint;
  bend: number;
  bridge: boolean;
}

interface FaceEntry {
  key: string;
  endpoint: Endpoint;
  peer: number;
  distance: number;
}
const horizontal = (side: AgentWorkflowPortSide) => side === 'left' || side === 'right';
const compareKey = (a: string, b: string) => a < b ? -1 : a > b ? 1 : 0;

// Work in the direction left -> right or top -> bottom. Only wires whose
// middle segments would share space need to be assigned separate tracks.
function separateBends(routes: Map<string, Route>) {
  const tracks = Array.from(routes, ([key, route]) => {
    const { source, target } = route;
    const forward = source.side === 'right' || source.side === 'bottom';
    const [a, b] = forward ? [source, target] : [target, source];
    if (!((a.side === 'right' && b.side === 'left') || (a.side === 'bottom' && b.side === 'top')) || a.along >= b.along) return;
    const from = a.across, to = b.across;
    if (Math.abs(from - to) < 1) return;
    return { key, route, forward, horizontal: horizontal(a.side), middle: (a.along + b.along) / 2,
      start: Math.min(from, to), end: Math.max(from, to), down: from < to };
  }).filter(t => t !== undefined);
  tracks.sort((a, b) => Number(a.horizontal) - Number(b.horizontal) || a.middle - b.middle);
  // Treat horizontal and vertical corridors alike. Keep unrelated groups
  // centered, even when they share the same columns on opposite ends of a DAG.
  for (let i = 0; i < tracks.length;) {
    const first = tracks[i];
    let j = i + 1;
    while (j < tracks.length && tracks[j].horizontal === first.horizontal && tracks[j].middle - first.middle < 26) j++;
    const corridor = tracks.slice(i, j).sort((a, b) => a.start - b.start || a.end - b.end || compareKey(a.key, b.key));
    i = j;
    for (let lo = 0; lo < corridor.length;) {
      let end = corridor[lo].end, hi = lo + 1;
      while (hi < corridor.length && corridor[hi].start < end) end = Math.max(end, corridor[hi++].end);
      if (hi - lo > 1) {
        const group = corridor.slice(lo, hi);
        const up = group.filter(t => !t.down), down = group.filter(t => t.down).reverse();
        // Outer wires turn nearer the common card. Opposing wires cross
        // transversely instead of sharing an entire span and an insert button.
        for (const set of [up, down]) {
          set.forEach((track, k) => {
            if (set.length > 1) track.route.bend = (track.forward ? 1 : -1) * (2 * k / (set.length - 1) - 1);
            if (set === up && down.length) track.route.bridge = true;
          });
        }
      }
      lo = hi;
    }
  }
}

/** Assign both ends together, including a shared face with inputs and outputs.
 * Keep IDs tied to places on the card rather than to peers: exchanging two
 * peers only needs to change their edges, not recreate the DOM handles. */
export function workflowPortLayout(
  edges: AgentWorkflowEdge[],
  bounds: Record<string, AgentWorkflowCanvasRect>,
  overrides: AgentWorkflowEdgePorts = {},
  previous?: WorkflowPortLayout,
): WorkflowPortLayout {
  const routes = new Map<string, Route>();
  const slots = new Map<string, WorkflowPortSlots>();
  const faces = new Map<string, { id: string; size: number; entries: FaceEntry[] }>();
  function add(id: string, side: AgentWorkflowPortSide, port: Port, peer: AgentWorkflowCanvasRect, key: string) {
    const node = bounds[id], acrossY = horizontal(side);
    const center = (r: AgentWorkflowCanvasRect) => acrossY ? r.y + r.height / 2 : r.x + r.width / 2;
    const faceKey = id + ':' + side;
    let face = faces.get(faceKey);
    if (!face) {
      face = { id, size: acrossY ? node.height : node.width, entries: [] };
      faces.set(faceKey, face);
    }
    const along = acrossY ? node.x + (side === 'right' ? node.width : 0) : node.y + (side === 'bottom' ? node.height : 0);
    const endpoint = { handle: workflowCanvasHandle(port, side), side, along, across: center(node) };
    face.entries.push({ key, endpoint, peer: center(peer), distance: Math.abs(acrossY ? peer.x - node.x : peer.y - node.y) });
    return endpoint;
  }
  for (const edge of edges) {
    const a = bounds[edge.source], b = bounds[edge.target];
    if (!a || !b) continue;
    const key = workflowEdgeKey(edge);
    const sides = overrides[key] ?? facingWorkflowPorts(a, b);
    routes.set(key, {
      source: add(edge.source, sides.source, edge.branch ?? 'out', b, key),
      target: add(edge.target, sides.target, 'in', a, key),
      bend: 0, bridge: false,
    });
  }
  for (const { id, size, entries } of faces.values()) {
    if (entries.length < 2) continue;
    entries.sort((a, b) => a.peer - b.peer || a.distance - b.distance || compareKey(a.key, b.key));
    const nodeSlots: WorkflowPortSlots = slots.get(id) ?? {};
    slots.set(id, nodeSlots);
    entries.forEach(({ endpoint }, i) => {
      const group = nodeSlots[endpoint.handle] ??= [];
      const fraction = (i + 1) / (entries.length + 1);
      if (group.length) endpoint.handle += '--' + group.length;
      group.push({ id: endpoint.handle, fraction });
      endpoint.across += size * (fraction - .5);
    });
  }
  separateBends(routes);
  // Vue Flow validates every edge when given a new array. Keep the same
  // assignments while a drag changes only coordinates, not sides or order.
  const bindings: WorkflowPortLayout['routes'] = new Map();
  let changed = previous?.routes.size !== routes.size;
  for (const [key, { source, target, bend, bridge }] of routes) {
    const old = previous?.routes.get(key);
    const sourceHandle = source.handle, targetHandle = target.handle;
    if (old?.sourceHandle !== sourceHandle || old.targetHandle !== targetHandle || old.bend !== bend || old.bridge !== bridge) changed = true;
    bindings.set(key, { sourceHandle, targetHandle, bend, bridge });
  }
  return { routes: previous && !changed ? previous.routes : bindings, slots };
}
