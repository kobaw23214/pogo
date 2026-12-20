// The sidebar's relative time used to live here; it is written in one place now
// (agent/timeText.ts: formatRelativeShort for a list row, formatRelativeTime in
// full). What remains is the project label.

/** baseName is a project group's label: the directory's own name, with the
 * full path left to the tooltip — the switcher research was unanimous that
 * users identify projects by basename and disambiguate only on demand. */
export function baseName(path: string): string {
  const p = path.replace(/\/+$/, "");
  const at = p.lastIndexOf("/");
  return at >= 0 ? p.slice(at + 1) : p || "/";
}
