/**
 * What kind of diagram a Mermaid source draws, for the name in its header
 * (ui-details 06 shows "流程图" over a flowchart). Read off the first line
 * that is neither front matter, a directive nor a comment; anything not on
 * the list is simply "a diagram".
 */
export type DiagramKind = "flowchart" | "sequence" | "class" | "state" | "er" | "gantt" | "pie" | "mindmap" | "timeline" | "journey" | "git" | "other";

const KINDS: readonly [RegExp, DiagramKind][] = [
  [/^(?:flowchart|graph)\b/i, "flowchart"],
  [/^sequenceDiagram\b/i, "sequence"],
  [/^classDiagram(?:-v2)?\b/i, "class"],
  [/^stateDiagram(?:-v2)?\b/i, "state"],
  [/^erDiagram\b/i, "er"],
  [/^gantt\b/i, "gantt"],
  [/^pie\b/i, "pie"],
  [/^mindmap\b/i, "mindmap"],
  [/^timeline\b/i, "timeline"],
  [/^journey\b/i, "journey"],
  [/^gitGraph\b/i, "git"],
];

export function mermaidKind(source: string): DiagramKind {
  let inFrontMatter = false;
  let first = true;
  for (const raw of source.split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    // YAML front matter can only open the document.
    if (line === "---" && (first || inFrontMatter)) {
      inFrontMatter = !inFrontMatter;
      first = false;
      continue;
    }
    first = false;
    if (inFrontMatter || line.startsWith("%%")) continue;
    return KINDS.find(([pattern]) => pattern.test(line))?.[1] ?? "other";
  }
  return "other";
}
