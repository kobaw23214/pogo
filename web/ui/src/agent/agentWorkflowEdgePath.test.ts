import { describe, expect, it } from 'vitest';
import { workflowEdgeDetour } from './agentWorkflowEdgePath';

const source = { x: 0, y: 0 }, target = { x: 600, y: 0 };
const card = { x: 180, y: -40, width: 230, height: 140 };

describe('workflow edge detours', () => {
  it('leaves the other insert button clear even between closely spaced columns', () => {
    for (const gap of [23, 33, 56, 160]) {
      const [path, x, y] = workflowEdgeDetour({ x: 0, y: 240 }, { x: gap, y: 0 }, 'right', 'left',
        [{ x: -253, y: -50, width: 248, height: 100 }, { x: gap + 5, y: 190, width: 248, height: 100 }],
        { bridge: true })!;
      expect(path.startsWith('M0,240')).toBe(true);
      expect(Math.max(Math.abs(x - gap / 2), Math.abs(y - 120))).toBeGreaterThan(21);
    }
  });

  it('shortens the lead when an obstacle is just in front of the handle', () => {
    const [path, , y] = workflowEdgeDetour(source, target, 'right', 'left', [{ ...card, x: 12 }])!;
    expect(path).toMatch(/Q\s*6,0/);
    expect(y).toBeLessThan(card.y);
  });

  it('keeps ordinary Vue Flow paths when their elbows are clear', () => {
    expect(workflowEdgeDetour(source, target, 'right', 'left', [])).toBeUndefined();
    expect(workflowEdgeDetour(source, target, 'right', 'left', [{ ...card, y: 80 }])).toBeUndefined();
    expect(workflowEdgeDetour(source, target, 'top', 'left', [card])).toBeUndefined();
  });

  it('routes a long edge along the nearest free lane and keeps its insertion point on the line', () => {
    const [path, x, y] = workflowEdgeDetour(source, target, 'right', 'left', [card])!;
    expect(path.startsWith('M0,0')).toBe(true);
    expect(path.endsWith('L600,0')).toBe(true);
    expect(path).toContain('Q');
    expect(x).toBe(300);
    expect(y).toBeLessThan(card.y);
    // A second card along the upper lane leaves the lower lane free.
    const upper = { x: 420, y: -115, width: 100, height: 90 };
    const [, , nextY] = workflowEdgeDetour(source, target, 'right', 'left', [card, upper])!;
    expect(nextY).toBeGreaterThan(card.y + card.height);
  });

  it('shifts a single elbow into the gap before adding more bends', () => {
    const [path] = workflowEdgeDetour(source, { x: 600, y: 260 }, 'right', 'left', [{ x: 270, y: 65, width: 80, height: 110 }])!;
    expect(path.match(/Q/g)).toHaveLength(2);
  });

  it('preserves the actual direction of leftward and upward connections', () => {
    const [west, wx, wy] = workflowEdgeDetour(target, source, 'left', 'right', [card])!;
    expect(west.startsWith('M600,0')).toBe(true);
    expect(west.endsWith('L0,0')).toBe(true);
    expect([wx, wy]).toEqual([300, -60]);
    const [north, nx, ny] = workflowEdgeDetour({ x: 0, y: 600 }, source, 'top', 'bottom',
      [{ x: -40, y: 180, width: 140, height: 230 }])!;
    expect(north.startsWith('M0,600')).toBe(true);
    expect(north.endsWith('L0,0')).toBe(true);
    expect([nx, ny]).toEqual([-60, 300]);
  });
});
