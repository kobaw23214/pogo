import type { AgentWorkflowPortSide } from '@/api/agentWorkflows';
import type { AgentWorkflowCanvasRect, AgentWorkflowPosition as Point } from './agentWorkflowGraph';

const stub = 24;
const clearance = 20;
const length = (a: Point, b: Point) => Math.abs(a.x - b.x) + Math.abs(a.y - b.y);
const between = (a: Point, b: Point, distance: number): Point => ({
  x: a.x + Math.sign(b.x - a.x) * distance,
  y: a.y + Math.sign(b.y - a.y) * distance,
});

function roundedPath(corners: Point[]): [string, number, number] {
  const points: Point[] = [];
  for (const next of corners) {
    const last = points[points.length - 1], prev = points[points.length - 2];
    if (last && next.x === last.x && next.y === last.y) continue;
    if (prev && last && (prev.x === last.x && last.x === next.x || prev.y === last.y && last.y === next.y)) points.pop();
    points.push(next);
  }
  const lengths = points.slice(1).map((p, i) => length(points[i]!, p));
  const radius = points.map((_, i) => Math.min(12, (lengths[i - 1] ?? 0) / 2, (lengths[i] ?? 0) / 2));
  let path = `M${points[0]!.x},${points[0]!.y}`;
  let remaining = lengths.reduce((a, b) => a + b, 0) / 2;
  let label: Point | undefined;
  for (const [i, distance] of lengths.entries()) {
    const start = points[i]!, end = points[i + 1]!;
    if (!label && remaining <= distance) {
      label = between(start, end, Math.max(radius[i]!, Math.min(remaining, distance - radius[i + 1]!)));
    }
    remaining -= distance;
    const entry = between(end, start, radius[i + 1]!);
    path += ` L${entry.x},${entry.y}`;
    if (radius[i + 1]) {
      const exit = between(end, points[i + 2]!, radius[i + 1]!);
      path += ` Q${end.x},${end.y} ${exit.x},${exit.y}`;
    }
  }
  return [path, label!.x, label!.y];
}

/** Offset nested elbows and prefer a single clear turn before routing around a
 * card. Work left-to-right so vertical and mirrored flows use the same lanes. */
export function workflowEdgeDetour(
  source: Point, target: Point, sourceSide: AgentWorkflowPortSide, targetSide: AgentWorkflowPortSide,
  obstacles: AgentWorkflowCanvasRect[], { bend = 0, bridge = false }: { bend?: number; bridge?: boolean } = {},
): [string, number, number] | undefined {
  const vertical = sourceSide === 'top' || sourceSide === 'bottom';
  const reverse = sourceSide === 'left' || sourceSide === 'top';
  const opposite = { top: 'bottom', bottom: 'top', left: 'right', right: 'left' } as const;
  if (targetSide !== opposite[sourceSide] || (!obstacles.length && !bend && !bridge)) return;
  const orient = (p: Point) => vertical ? { x: p.y, y: p.x } : p;
  const a = orient(reverse ? target : source), b = orient(reverse ? source : target);
  const gap = b.x - a.x;
  const lead = Math.min(stub, gap / 4);
  let firstBend = a.x + lead, lastBend = b.x - lead;
  if (firstBend >= lastBend) return;
  // Adjacent columns can be only 53px apart after accounting for handles.
  // Preserve room for two distinct turns within that gap.
  const margin = Math.min(clearance, gap / 4);
  const boxes = obstacles.map(rect => {
    const start = orient(rect), end = orient({ x: rect.x + rect.width, y: rect.y + rect.height });
    // When a card is close to a port, turn within the remaining space
    // instead of expanding that card over the port and giving up.
    const left = start.x - (start.x > a.x ? Math.min(margin, (start.x - a.x) / 2) : margin);
    const right = end.x + (end.x < b.x ? Math.min(margin, (b.x - end.x) / 2) : margin);
    return { left, right, top: start.y - clearance, bottom: end.y + clearance };
  }).filter(rect => rect.left < b.x && rect.right > a.x);
  const freeAcross = (y: number, x1: number, x2: number) =>
    !boxes.some(rect => rect.top < y && y < rect.bottom && x1 < rect.right && x2 > rect.left);
  const freeDown = (x: number, y1: number, y2: number) =>
    !boxes.some(rect => rect.left < x && x < rect.right && Math.min(y1, y2) < rect.bottom && Math.max(y1, y2) > rect.top);
  const clearElbow = (x: number) => freeAcross(a.y, a.x, x) && freeDown(x, a.y, b.y) && freeAcross(b.y, x, b.x);
  const middle = (a.x + b.x) / 2;
  // When opposite diagonals must cross, give one a short transverse segment.
  // Leave the middle free for the other wire's label. Never trade a collision
  // with another wire for a path through a card.
  if (bridge && gap >= 28 && Math.abs(b.y - a.y) >= 64) {
    const inset = Math.min(lead, gap / 5);
    const x1 = a.x + inset, x2 = b.x - inset;
    const y = a.y + (b.y - a.y) * .24;
    if (freeAcross(a.y, a.x, x1) && freeDown(x1, a.y, y) && freeAcross(y, x1, x2) &&
        freeDown(x2, y, b.y) && freeAcross(b.y, x2, b.x)) {
      const turns = [a, { x: x1, y: a.y }, { x: x1, y }, { x: x2, y }, { x: x2, y: b.y }, b];
      // In a narrow gap separate the buttons lengthwise, leaving the other
      // wire's midpoint clickable even with very little horizontal clearance.
      const label = orient({ x: x2, y: x2 - middle < 24 ? b.y + (a.y - b.y) * .17 : (y + b.y) / 2 });
      return [roundedPath((reverse ? turns.reverse() : turns).map(orient))[0], label.x, label.y];
    }
  }
  const offset = Math.max(-1, Math.min(1, reverse ? -bend : bend)) * Math.min(44, gap / 4);
  const preferred = middle + offset;
  if (clearElbow(preferred)) {
    if (a.y === b.y || (!offset && !bridge)) return;
    const elbow = [a, { x: preferred, y: a.y }, { x: preferred, y: b.y }, b];
    const [path] = roundedPath((reverse ? elbow.reverse() : elbow).map(orient));
    const label = orient({ x: preferred, y: bridge ? a.y + (b.y - a.y) * .2 : (a.y + b.y) / 2 });
    return [path, label.x, label.y];
  }
  for (const box of boxes) {
    if (box.left > a.x && box.top < a.y && a.y < box.bottom) firstBend = Math.min(firstBend, box.left);
    if (box.right < b.x && box.top < b.y && b.y < box.bottom) lastBend = Math.max(lastBend, box.right);
  }

  // Moving only the original elbow keeps a clear path short and uses the
  // fewest bends. Otherwise use the nearest clear lane along a card boundary.
  const nearest = (values: number[], center: number) =>
    [...new Set(values)].sort((x, y) => Math.abs(x - center) - Math.abs(y - center) || x - y);
  const shift = a.y === b.y ? undefined : nearest([middle, ...boxes.flatMap(rect => [rect.left, rect.right])], preferred)
    .find(x => x >= firstBend && x <= lastBend && clearElbow(x));
  let route: Point[];
  if (shift !== undefined) {
    route = [a, { x: shift, y: a.y }, { x: shift, y: b.y }, b];
  } else {
    if (!freeAcross(a.y, a.x, firstBend) || !freeAcross(b.y, lastBend, b.x)) return;
    const lane = nearest(boxes.flatMap(rect => [rect.top, rect.bottom]), (a.y + b.y) / 2)
      .find(y => freeDown(firstBend, a.y, y) && freeAcross(y, firstBend, lastBend) && freeDown(lastBend, y, b.y));
    if (lane === undefined) return;
    route = [a, { x: firstBend, y: a.y }, { x: firstBend, y: lane }, { x: lastBend, y: lane }, { x: lastBend, y: b.y }, b];
  }
  return roundedPath((reverse ? route.reverse() : route).map(orient));
}
