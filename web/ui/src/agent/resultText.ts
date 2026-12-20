/**
 * What a tool's result says to the reader.
 *
 * The host ends a stored result with a note for the model — where the full
 * observation is kept and how to read it back ("[Stored result: R…; kind=log;
 * … Use tool_result with result_id …]"). It is an instruction, not output: on
 * the page it read as noise at the end of every command, and twice under a
 * step that failed. The id itself travels in the result's own field.
 */
// On a line of its own at the end of the text; the same words inside a line of output are output.
const STORAGE_NOTE = /(?:^|\n{1,2})\[Stored result: [^\n]*\][^\n]*\s*$/;

export function withoutStorageNote(text: string): string {
  return text.includes("[Stored result: ") ? text.replace(STORAGE_NOTE, "") : text;
}

/**
 * The command tool ends a failed result with its status, for the model:
 * "Command exited with code 2", "Command timed out after 120 seconds"
 * (tools/bash.go withStatus), two lines under the output. The page says the
 * same in its own words on the step's row — "失败 · 退出码 2", "超时" — so
 * the line is dropped where the record says the same thing. A command with no
 * output is left with nothing, and the page says "no output".
 */
const EXITED = /(?:^|\n+)Command exited with code (-?\d+)\s*$/;
const TIMED_OUT = /(?:^|\n+)Command timed out after \d+ seconds\s*$/;

export function withoutCommandStatus(text: string, record: { exit_code?: number; timed_out?: boolean }): string {
  if (record.timed_out && TIMED_OUT.test(text)) return text.replace(TIMED_OUT, "");
  const exited = EXITED.exec(text);
  return exited && typeof record.exit_code === "number" && Number(exited[1]) === record.exit_code ? text.replace(EXITED, "") : text;
}

/**
 * A tool's message with the paths inside the conversation's own folder named
 * by their place in it: "open /srv/pogo/workspace/agents/ag_0f3…/src/app.py:
 * no such file or directory" is "open src/app.py: no such file or directory"
 * to the person who asked. The folder's own path says nothing to them, and it
 * is most of the line.
 *
 * Only where a path begins — after a space, a quote, a colon — and only the
 * whole folder: "/w" is not rewritten inside "/srv/w/x", nor "/w/app" inside
 * "/w/app-old/x".
 */
export function inFolder(text: string, workDir: string | undefined): string {
  const dir = (workDir ?? "").replace(/\/+$/, "");
  if (dir.length <= 1 || !text.includes(dir)) return text;
  const at = new RegExp(`(^|[\\s"'\`(=:,])${dir.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}(?:/|(?=[\\s"'\`):,]|$))`, "gm");
  return text.replace(at, (whole, before: string) => whole.endsWith("/") ? before : `${before}.`);
}

/**
 * What a failed step said, short enough to stand under its row (board 17).
 *
 * - Its last lines, because a command's error is where its output ends.
 * - Paths inside the conversation's folder by their place in it (inFolder).
 * - Of a line still too long, both ends, because the reason is the end: the
 *   same message cut at its head was a path and nothing else.
 *
 * The whole message is one click away.
 */
export function failureExcerpt(text: string, options: { lines?: number; width?: number; workDir?: string } = {}): string {
  const { lines = 3, width = 160 } = options;
  const kept = inFolder(text, options.workDir).split("\n").map(line => line.trimEnd()).filter(line => line.trim());
  const head = Math.floor(width * 0.3);
  return kept.slice(-lines).map(line => line.length > width ? `${line.slice(0, head).trimEnd()} … ${line.slice(head + 3 - width).trimStart()}` : line).join("\n");
}
