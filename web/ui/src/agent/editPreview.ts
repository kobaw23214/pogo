import { diffLines, linesOf } from "@/components/code-editor/lineDiff";

type PreviewLine = { sign: "+" | "-" | " "; text: string };

/** Before execution only fragments are available. Share their alignment across
 * the streaming rows and the approval card. Keep preview work bounded since
 * the input can change every frame. The full file diff supersedes this. */
export function replacementLines(oldText: string, newText: string): PreviewLine[] {
  const before = linesOf(oldText), after = linesOf(newText);
  let head = 0;
  while (head < before.length && head < after.length && before[head] === after[head]) head++;
  let tail = 0;
  while (tail < before.length - head && tail < after.length - head && before[before.length - 1 - tail] === after[after.length - 1 - tail]) tail++;
  const a = before.slice(head, before.length - tail), b = after.slice(head, after.length - tail);
  const steps = diffLines(a, b, 256);
  const rows: PreviewLine[] = [];
  for (const text of before.slice(Math.max(0, head - 2), head)) rows.push({ sign: " ", text });
  if (steps) {
    for (const step of steps) {
      if (step.kind === "del") rows.push({ sign: "-", text: a[step.a] });
      else rows.push({ sign: step.kind === "add" ? "+" : " ", text: b[step.b] });
    }
  } else {
    for (const text of a) rows.push({ sign: "-", text });
    for (const text of b) rows.push({ sign: "+", text });
  }
  for (const text of before.slice(before.length - tail, before.length - tail + 2)) rows.push({ sign: " ", text });
  return rows;
}
