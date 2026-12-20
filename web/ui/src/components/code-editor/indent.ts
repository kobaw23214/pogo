import type { CodeLanguage } from "./languages";

/** What a new indentation level inserts when the file itself does not say. */
const DEFAULT_UNIT: Readonly<Record<CodeLanguage, string>> = {
  go: "\t",
  java: "    ",
  python: "    ",
  javascript: "  ",
  jsx: "  ",
  typescript: "  ",
  tsx: "  ",
  html: "  ",
  css: "  ",
};

/** How many leading lines are looked at: enough to see a file's habit, cheap on a big one. */
const SAMPLE_LINES = 2000;

/**
 * The indentation a file already uses, so Enter and Tab continue it: a tab
 * when more lines start with a tab than with spaces, else two or four spaces
 * by what its space-indented lines are multiples of. A file with no
 * indentation yet takes its language's usual one.
 */
export function indentOf(text: string, language: CodeLanguage | null): string {
  let tabs = 0, spaced = 0, oddTwo = 0;
  const lines = text.split(/\r\n|\r|\n/, SAMPLE_LINES);
  for (const line of lines) {
    if (line.startsWith("\t")) { tabs++; continue; }
    const match = /^( +)\S/.exec(line);
    if (!match) continue;
    const width = match[1]!.length;
    // Continuation lines and doc comments (" * ") sit one space in.
    if (width < 2) continue;
    spaced++;
    if (width % 4 !== 0 && width % 2 === 0) oddTwo++;
  }
  if (tabs > spaced) return "\t";
  if (spaced) return oddTwo ? "  " : "    ";
  return language ? DEFAULT_UNIT[language] : "    ";
}
