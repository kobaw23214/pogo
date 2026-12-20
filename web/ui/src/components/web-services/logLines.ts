import { plainLog } from "./logHighlight";

/**
 * A build's excerpt, as the lines that say what went wrong. How lines are
 * coloured, and an output read as it grows, is logHighlight.ts.
 */

export function logLines(text: string): string[] {
  if (!text) return [];
  return text.replace(/\n$/, "").split("\n");
}

/** A line that says where or what: "[ERROR] …", "main.go:15:9: …", "ModuleNotFoundError: …". */
const SAYS_WHAT = /\[ERROR\]|\berror(\[\w+\])?:|错误[:：]|\b\w*(Error|Exception):|^\s*\S+\.\w+:\d+(:\d+)?:/i;
/** The lines of an excerpt worth showing first: from the first that names an error, at most `max`. */
export function errorLines(excerpt: string, max = 8): string[] {
  const lines = logLines(plainLog(excerpt)).map(line => line.replace(/\s+$/, "")).filter(Boolean);
  const what = lines.findIndex(line => SAYS_WHAT.test(line));
  const first = what >= 0 ? what : lines.findIndex(line => /\b(error|错误|failed|failure|exception|panic)\b|错误[:：]|\[ERROR\]/i.test(line));
  return lines.slice(first < 0 ? Math.max(0, lines.length - max) : first).slice(0, max);
}
