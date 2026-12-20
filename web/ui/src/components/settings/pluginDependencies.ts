export type Registry = "npm" | "npmmirror" | "offline";

export interface Dependency {
  name: string;
  kind: "system" | "sdk" | "npm";
  range: string;
  version: string;
  status: "ready" | "download" | "missing" | "bundled" | "install";
  detail?: string;
}

export interface ZipInspection {
  id: string;
  version: string;
  offline: boolean;
  dependencies: Dependency[];
}

export interface DependencyInventory {
  plugins: { id: string; version: string; dependencies: Dependency[]; error?: string }[];
  system: Dependency[];
}

export interface DependencyRow extends Dependency {
  users?: string[];
}

const registryKey = "pogo:plugins:registry";

export function preferredRegistry(): Registry {
  try {
    const registry = localStorage.getItem(registryKey);
    if (registry === "offline" || registry === "npmmirror") return registry;
  } catch { /* Storage is optional. */ }
  return "npm";
}

export function saveRegistry(registry: Registry) {
  try { localStorage.setItem(registryKey, registry); } catch { /* Session-only preference. */ }
}

// Offline bundles may include optional system tools. Installing those still
// needs consent, even though no downloads are allowed.
export function installPlan(info: ZipInspection, registry: Registry, approved: boolean) {
  const tools = info.dependencies.filter(dep => dep.status === "install").map(dep => dep.name);
  const download = info.dependencies.some(dep => dep.status === "download") || (!info.offline && tools.length > 0);
  const offline = info.offline || registry === "offline";
  const missing = info.dependencies.some(dep => dep.status === "missing");
  const blocked = missing || (download && offline) || (!!tools.length && !approved);
  return {
    tools, download, missing, blocked,
    options: { registry: info.offline ? "offline" : registry, install_system: !!tools.length && approved },
  };
}

// Match actual resolved versions. Two plugins may declare different ranges or
// one may depend on several versions through its transitive dependencies.
export function inventoryRows(inventory: DependencyInventory): DependencyRow[] {
  const rows = new Map<string, Dependency & { users: string[] }>();
  function include(dep: Dependency, id?: string) {
    // The catalogue offers tools on demand even after one or more plugins
    // installed their own copy. Keep unmet constraints on a separate row.
    const installed = dep.kind === "system" && dep.status === "install" ? "ready" : dep.status;
    const key = JSON.stringify([dep.kind, dep.name, dep.version || dep.range, installed, dep.detail || ""]);
    let row = rows.get(key);
    if (!row) {
      row = { ...dep, range: dep.version && dep.status !== "missing" ? "" : dep.range, users: [] };
      rows.set(key, row);
    }
    if (dep.status === "ready") row.status = "ready";
    if (id && !row.users.includes(id)) row.users.push(id);
  }
  for (const dep of inventory.system) include(dep);
  for (const plugin of inventory.plugins) {
    for (const dep of plugin.dependencies ?? []) include(dep, plugin.id);
  }
  return [...rows.values()].sort((a, b) => a.name.localeCompare(b.name) || a.version.localeCompare(b.version));
}

export function exportName(plugin: { id: string; version: string }) {
  return `${plugin.id}-${plugin.version}`.replace(/[^a-zA-Z0-9_.-]/g, "_").slice(0, 210) + ".pogo.zip";
}

// Decode in aligned pieces to avoid another 48 MiB string in memory.
export function zipBlob(base64: string): Blob {
  const parts: BlobPart[] = [];
  const chunk = 256 * 1024;
  for (let i = 0; i < base64.length; i += chunk) {
    const text = atob(base64.slice(i, i + chunk));
    const bytes = new Uint8Array(text.length);
    for (let j = 0; j < text.length; j++) bytes[j] = text.charCodeAt(j);
    parts.push(bytes);
  }
  return new Blob(parts, { type: "application/zip" });
}
