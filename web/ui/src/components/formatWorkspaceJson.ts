const MAX_FORMATTED_LENGTH = 1024 * 1024;

export function formatWorkspaceJson(source: string): string {
  const bom = source.startsWith("\uFEFF") ? "\uFEFF" : "";
  const json = source.slice(bom.length);
  // Validate the grammar, then format the source tokens to retain number
  // precision, duplicate keys, member order and the original string escapes.
  JSON.parse(json);

  const parts = [bom];
  let length = bom.length;
  let depth = 0;
  let previous = "";

  function append(part: string) {
    length += part.length;
    if (length > MAX_FORMATTED_LENGTH) throw new RangeError("Formatted JSON is too large");
    parts.push(part);
  }

  for (const [token] of json.matchAll(/"(?:[^"\\]|\\[\s\S])*"|[{}\[\],:]|[^ \t\r\n{}\[\],:"]+/g)) {
    const closes = token === "}" || token === "]";
    const followsOpen = previous === "{" || previous === "[";
    const emptyContainer = closes && followsOpen;
    if (closes) depth--;
    if (!emptyContainer && (closes || followsOpen || previous === ",")) append(`\n${"  ".repeat(depth)}`);
    append(token === ":" ? ": " : token);
    if (token === "{" || token === "[") depth++;
    previous = token;
  }

  if (/[\r\n]/.test(json.slice(json.trimEnd().length))) append("\n");
  return parts.join("");
}
