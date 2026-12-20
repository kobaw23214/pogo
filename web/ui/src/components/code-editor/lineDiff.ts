import type { DiffLine } from "@/agent/displayDiff";

/**
 * Lines compared, for the editor's marks of what changed since a version (ui-details 57) and for
 * showing what someone else changed in a file being edited. Myers' difference, on lines, with a limit
 * on how different two texts may be before it gives up: a file rewritten wholesale has nothing worth
 * marking line by line, and the editor must not stall on it.
 */
export type Step = { kind: "same" | "del" | "add"; a: number; b: number };

const MAX_LINES = 20_000;
const MAX_EDITS = 2_000;

/** The lines of a text, without the empty one after a last line break. */
export function linesOf(text: string): string[] {
  if (!text) return [];
  const lines = text.split(/\r\n|\n|\r/);
  if (lines[lines.length - 1] === "") lines.pop();
  return lines;
}

/** How to get from `a` to `b`, line by line; null where they are too long, or too different, to say. */
export function diffLines(a: readonly string[], b: readonly string[], maxEdits = MAX_EDITS): Step[] | null {
  if (a.length > MAX_LINES || b.length > MAX_LINES) return null;
  // The common start and end need no search.
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let endA = a.length, endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) { endA--; endB--; }
  const n = endA - start, m = endB - start, max = Math.min(n + m, maxEdits);
  const middle: Step[] = [];
  if (n === 0) for (let j = 0; j < m; j++) middle.push({ kind: "add", a: start, b: start + j });
  else if (m === 0) for (let i = 0; i < n; i++) middle.push({ kind: "del", a: start + i, b: start });
  else {
    const offset = max + 1, v = new Int32Array(2 * max + 3), trace: Int32Array[] = [];
    let found = -1;
    for (let d = 0; d <= max && found < 0; d++) {
      trace.push(v.slice());
      for (let k = -d; k <= d; k += 2) {
        let x = k === -d || k !== d && v[offset + k - 1] < v[offset + k + 1] ? v[offset + k + 1] : v[offset + k - 1] + 1;
        let y = x - k;
        while (x < n && y < m && a[start + x] === b[start + y]) { x++; y++; }
        v[offset + k] = x;
        if (x >= n && y >= m) { found = d; break; }
      }
    }
    if (found < 0) return null;
    let x = n, y = m;
    for (let d = found; d > 0; d--) {
      const prev = trace[d], k = x - y;
      const down = k === -d || k !== d && prev[offset + k - 1] < prev[offset + k + 1];
      const pk = down ? k + 1 : k - 1, px = prev[offset + pk], py = px - pk;
      while (x > px && y > py) { x--; y--; middle.push({ kind: "same", a: start + x, b: start + y }); }
      if (down) { y--; middle.push({ kind: "add", a: start + x, b: start + y }); }
      else { x--; middle.push({ kind: "del", a: start + x, b: start + y }); }
    }
    while (x > 0 && y > 0) { x--; y--; middle.push({ kind: "same", a: start + x, b: start + y }); }
    middle.reverse();
  }
  const steps: Step[] = [];
  for (let i = 0; i < start; i++) steps.push({ kind: "same", a: i, b: i });
  steps.push(...middle);
  for (let i = 0; i < a.length - endA; i++) steps.push({ kind: "same", a: endA + i, b: endB + i });
  return steps;
}

/**
 * Which lines of `now` are new since `base` (1-based). In each place that changed, as many of its new
 * lines as old ones were taken out are `modified` — they stand where those were — and the rest `added`.
 * Null where the two cannot be compared.
 */
export function changedLines(base: string, now: string): { added: number[]; modified: number[] } | null {
  const steps = diffLines(linesOf(base), linesOf(now));
  if (!steps) return null;
  const added: number[] = [], modified: number[] = [];
  for (let i = 0; i < steps.length;) {
    if (steps[i].kind === "same") { i++; continue; }
    let removed = 0;
    const run: number[] = [];
    for (; i < steps.length && steps[i].kind !== "same"; i++) {
      if (steps[i].kind === "del") removed++;
      else run.push(steps[i].b + 1);
    }
    modified.push(...run.slice(0, removed));
    added.push(...run.slice(removed));
  }
  return { added, modified };
}

/** What changed from `base` to `now`, as lines to draw, with `context` unchanged lines around each change. */
export function diffDisplay(base: string, now: string, context = 2): DiffLine[] | null {
  const steps = diffLines(linesOf(base), linesOf(now));
  if (!steps) return null;
  const a = linesOf(base), b = linesOf(now), out: DiffLine[] = [];
  const near = steps.map(() => false);
  steps.forEach((step, i) => {
    if (step.kind === "same") return;
    for (let j = Math.max(0, i - context); j <= Math.min(steps.length - 1, i + context); j++) near[j] = true;
  });
  let skipped = 0;
  steps.forEach((step, i) => {
    if (!near[i]) { skipped++; return; }
    if (skipped) { out.push({ kind: "gap", text: "", skipped }); skipped = 0; }
    if (step.kind === "same") out.push({ kind: "ctx", no: step.b + 1, text: b[step.b] });
    else if (step.kind === "del") out.push({ kind: "del", no: step.a + 1, text: a[step.a] });
    else out.push({ kind: "add", no: step.b + 1, text: b[step.b] });
  });
  if (skipped && out.length) out.push({ kind: "gap", text: "", skipped });
  return out;
}
