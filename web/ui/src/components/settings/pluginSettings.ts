export type PluginSource = "video" | "zip" | "npm" | "github";
type Value = string | number | boolean;

export interface PluginInfo {
  id: string;
  version: string;
  description?: string;
  source: PluginSource;
  spec?: string;
  fields: { name: string; label?: string; type: "string" | "number" | "boolean" | "secret"; default?: Value; required?: boolean }[];
  tools: { name: string; description: string; inputSchema: Record<string, unknown> }[];
  config: Record<string, Value>;
  secrets: string[];
  enabled: boolean;
  agent_ids: string[];
  allow_file: boolean;
  hosts: string[];
  revision: number;
}

export interface PluginState {
  available: boolean;
  version?: string;
  error?: string;
  agents: { id: string; name: string }[];
  plugins: PluginInfo[];
  calls: { at: string; plugin: string; agent: string; tool: string; ok: boolean; duration_ms: number; error?: string }[];
}

export function newDraft(plugin: PluginInfo) {
  const config: Record<string, Value> = Object.create(null);
  for (const field of plugin.fields ?? []) {
    const current = Object.prototype.hasOwnProperty.call(plugin.config ?? {}, field.name) ? plugin.config[field.name] : undefined;
    config[field.name] = field.type === "secret" ? "" : current ?? field.default ?? (field.type === "boolean" ? false : "");
  }
  return {
    config, clear: [] as string[], enabled: plugin.enabled, allowFile: plugin.allow_file,
    agents: [...(plugin.agent_ids ?? [])], hosts: (plugin.hosts ?? []).join("\n"),
  };
}
export type PluginDraft = ReturnType<typeof newDraft>;

function hostLines(text: string) {
  return new Set(text.split("\n").map(s => s.trim().toLowerCase()).filter(Boolean));
}

// Endpoint suggestions never grant access. Show the exact destination and
// port, without copying URL paths, query parameters or credentials.
export function suggestedHosts(plugin: PluginInfo, draft: PluginDraft) {
  const allowed = hostLines(draft.hosts);
  const suggestions = new Set<string>();
  for (const field of plugin.fields ?? []) {
    const value = draft.config[field.name];
    if (field.type !== "string" || typeof value !== "string" || !/^https?:\/\//i.test(value)) continue;
    try {
      const url = new URL(value);
      if (url.username || url.password || /(^|\.)localhost$|^127\.|:/.test(url.hostname)) continue;
      const host = url.hostname + ":" + (url.port || (url.protocol === "https:" ? "443" : "80"));
      if (!allowed.has(host) && (url.port || !allowed.has(url.hostname))) suggestions.add(host);
    } catch { /* Leave incomplete addresses to the editor. */ }
  }
  return [...suggestions];
}

// Blank secret inputs keep their old values. Only a deliberate clear sends "".
export function configuration(plugin: PluginInfo, draft: PluginDraft) {
  const config: Record<string, Value> = Object.create(null);
  for (const field of plugin.fields ?? []) {
    const key = field.name;
    const value = draft.config[key];
    if (field.type === "secret") {
      if (draft.clear.includes(key)) config[key] = "";
      else if (value) config[key] = value;
    } else if (field.type === "number") {
      if (value !== "") config[key] = Number(value);
    } else {
      config[key] = value;
    }
  }
  return {
    id: plugin.id, revision: plugin.revision, config, enabled: draft.enabled, agent_ids: draft.agents,
    allow_file: draft.allowFile, hosts: [...hostLines(draft.hosts)],
  };
}

export function installSpec(zip: string, replace?: PluginInfo) {
  return {
    source: "zip",
    zip,
    ...(replace ? { replace: replace.id, revision: replace.revision } : {}),
  };
}

export const zipAllowed = (file: File | null) =>
  !!file && /\.zip$/i.test(file.name) && file.size > 0 && file.size <= 48 * 1024 * 1024;

export function zipData(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result).split(",")[1]);
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(file);
  });
}
