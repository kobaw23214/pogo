// The lines of a comparison as the server renders it (diff.Display): a sign,
// the line's number, and the line; runs that are the same in both are left
// out, and a line says how many where they are between two changes.

export interface DiffLine {
  /** "-": only this side's; "+": only the import's; " ": both; "gap": left out. */
  kind: "-" | "+" | " " | "gap";
  number: number;
  text: string;
  /** Of a gap: how many lines are left out. */
  skipped?: number;
}

const LINE = /^([ +-])\s*(\d+) (.*)$/;
const GAP = /^\s*… (\d+) /;

export function diffLines(diff: string): DiffLine[] {
  const out: DiffLine[] = [];
  for (const line of diff ? diff.split("\n") : []) {
    const gap = GAP.exec(line);
    if (gap) {
      out.push({ kind: "gap", number: 0, text: "", skipped: Number(gap[1]) });
      continue;
    }
    const match = LINE.exec(line);
    if (match) out.push({ kind: match[1] as DiffLine["kind"], number: Number(match[2]), text: match[3] ?? "" });
    else if (/^[ +-]\s*\d+$/.test(line)) out.push({ kind: line[0] as DiffLine["kind"], number: Number(line.slice(1)), text: "" });
  }
  return out;
}

/** How many places are different: runs of changed lines. */
export function changePlaces(lines: readonly DiffLine[]): number {
  let places = 0;
  let inChange = false;
  for (const line of lines) {
    const changed = line.kind === "-" || line.kind === "+";
    if (changed && !inChange) places++;
    inChange = changed;
  }
  return places;
}
