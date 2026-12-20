import type { RuntimeEnvironmentItem } from "@/api/types";

// The server orders common commands first. Keep that order while making
// different installations of the same command easy to compare.
export function groupInstallations(entries: RuntimeEnvironmentItem[]) {
  const groups = new Map<string, RuntimeEnvironmentItem[]>();
  for (const entry of entries) {
    const key = entry.kind + ":" + entry.name;
    const group = groups.get(key);
    if (group) group.push(entry);
    else groups.set(key, [entry]);
  }
  return Array.from(groups.values()).flat();
}

export function installationStatus(item: RuntimeEnvironmentItem) {
  if (item.installed) return "installed";
  return item.available_version ? "available" : "missing";
}

export type RuntimeKind = "all" | RuntimeEnvironmentItem["kind"];
export type RuntimeStatus = "all" | ReturnType<typeof installationStatus>;

function normalize(text: string) {
  return text.toLowerCase().replace(/[-_.]+/g, "-");
}

export function searchInventory(entries: RuntimeEnvironmentItem[], query: string, kind: RuntimeKind,
  container: string, status: RuntimeStatus, translate: (key: string) => string) {
  const terms = normalize(query.trim()).split(/\s+/).filter(Boolean);
  return entries.filter(item => {
    if (kind !== "all" && kind !== item.kind) return false;
    if (container !== "all" && container !== item.container) return false;
    const state = installationStatus(item);
    if (status !== "all" && status !== state) return false;
    if (!terms.length) return true;
    const text = normalize([
      item.name, item.version, item.available_version, item.group, item.keywords, item.container,
      item.kind, item.mode, item.mode && translate(item.mode), translate(state), item.private && translate("private"),
    ].filter(Boolean).join(" "));
    return terms.every(term => text.includes(term));
  });
}
