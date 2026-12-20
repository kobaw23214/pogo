/**
 * What kinds of file the message box takes (walkthrough 9, 2026-11-15).
 *
 * The + menu, the sentence a refused file gets and the server's own list used
 * to say three different things: the menu said "text", the refusal said
 * "common text and code files", and the server took neither unless an
 * administrator had turned the group on. Now all three come from the one
 * list the server enforces (GET /api/attachments/policy), and these are the
 * groups that list is made of — the same as web/attachments.go attachGroups,
 * which attachKinds.test.ts reads to keep the two equal.
 *
 * Vue-free and unit tested.
 */

export type AttachGroupId = "image" | "office" | "media" | "text" | "binary";

export interface AttachKindGroup {
  id: string;
  exts: readonly string[];
}

export const ATTACH_GROUPS: readonly AttachKindGroup[] = [
  { id: "image", exts: [".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp"] },
  { id: "office", exts: [".pdf", ".doc", ".docx", ".xlsx", ".csv", ".tsv"] },
  { id: "media", exts: [".mp3", ".wav", ".ogg", ".m4a", ".mp4", ".webm", ".mov"] },
  {
    id: "text",
    exts: [
      ".txt", ".md", ".markdown", ".rst", ".log",
      ".json", ".json5", ".xml", ".yaml", ".yml", ".toml",
      ".ini", ".conf", ".cfg", ".env", ".properties",
      ".html", ".htm", ".css", ".scss", ".less", ".vue", ".svelte",
      ".py", ".ipynb", ".go", ".rs", ".c", ".h", ".cpp", ".hpp", ".cc", ".cxx",
      ".java", ".kt", ".kts", ".scala", ".swift", ".m", ".mm",
      ".js", ".jsx", ".ts", ".tsx", ".php", ".rb", ".pl", ".pm",
      ".lua", ".r", ".jl", ".dart",
      ".sh", ".bash", ".zsh", ".fish", ".bat", ".cmd", ".ps1",
      ".sql", ".proto", ".graphql", ".tex", ".bib", ".diff", ".patch",
    ],
  },
  {
    id: "binary",
    exts: [
      ".exe", ".dll", ".sys", ".msi", ".bin", ".dat",
      ".zip", ".7z", ".rar", ".gz", ".tgz", ".bz2", ".xz", ".tar",
      ".iso", ".img", ".apk", ".jar",
      ".elf", ".so", ".dylib", ".o", ".a",
      ".pcap", ".pcapng", ".dmp", ".evtx",
      ".xls", ".ppt", ".pptx",
    ],
  },
];

/** With nothing saved the server takes every group but the binaries. */
export const DEFAULT_ATTACH_EXTS: readonly string[] = ATTACH_GROUPS.filter((g) => g.id !== "binary").flatMap((g) => g.exts);

/** One kind an allowlist takes: a whole group by its name, or part of one by its extensions. */
export interface AllowedKind {
  group: string;
  /** Present when only these of the group's extensions are allowed. */
  exts?: string[];
}

/** The kinds an allowlist takes, in the groups' order; an extension no group knows is listed on its own. */
export function allowedKinds(allowed: ReadonlySet<string>, groups: readonly AttachKindGroup[] = ATTACH_GROUPS): AllowedKind[] {
  const out: AllowedKind[] = [];
  const known = new Set<string>();
  for (const g of groups) {
    g.exts.forEach((e) => known.add(e));
    const taken = g.exts.filter((e) => allowed.has(e));
    if (!taken.length) continue;
    out.push(taken.length === g.exts.length ? { group: g.id } : { group: g.id, exts: taken });
  }
  const loose = [...allowed].filter((e) => !known.has(e)).sort();
  if (loose.length) out.push({ group: "", exts: loose });
  return out;
}

/** The group an extension belongs to; "" when no group knows it. */
export function groupOf(ext: string, groups: readonly AttachKindGroup[] = ATTACH_GROUPS): string {
  return groups.find((g) => g.exts.includes(ext.toLowerCase()))?.id ?? "";
}

/**
 * Why a file is refused, as data for the sentence: its group is one the list
 * does not take at all (an administrator turned it off, or never on), or it is
 * nothing the server takes.
 */
export function refusal(ext: string, allowed: ReadonlySet<string>, groups: readonly AttachKindGroup[] = ATTACH_GROUPS): { groupOff: string } | { unknown: true } {
  const group = groupOf(ext, groups);
  const owner = groups.find((g) => g.id === group);
  if (owner && !owner.exts.some((e) => allowed.has(e))) return { groupOff: group };
  return { unknown: true };
}
