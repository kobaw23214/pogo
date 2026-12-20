/** An empty name selects the whole plugin. Descriptions, available methods
 * and arguments always come from the live catalog. */
export interface MCPReference { server: string; name: string; plugin_id?: string }

// Keep only the method identity in a draft or a message. A plugin's public
// package ID is distinct from its (sometimes shortened) MCP server name.
export function methodReference({ server, name = "", plugin_id }: MCPReference): MCPReference {
  return plugin_id ? { server, name, plugin_id } : { server, name };
}

export function mcpReferenceLabel({ server, name, plugin_id }: MCPReference): string {
  return plugin_id && !name ? plugin_id : `${plugin_id ?? server}/${name}`;
}

export function availableMcpReference(reference: MCPReference, methods: readonly MCPReference[]): boolean {
  return methods.some(method => method.server === reference.server && !!method.name &&
    (!reference.plugin_id || method.plugin_id === reference.plugin_id) &&
    (method.name === reference.name || (!!reference.plugin_id && !reference.name)));
}

export function validMcpReference(value: unknown): value is MCPReference {
  if (!value || typeof value !== "object") return false;
  const reference = value as Record<string, unknown>;
  if (reference.plugin_id !== undefined && (typeof reference.plugin_id !== "string" || reference.plugin_id.length > 214 ||
    !/^(?:@[a-z0-9][a-z0-9._-]*\/)?[a-z0-9][a-z0-9._-]*$/.test(reference.plugin_id))) return false;
  if (typeof reference.server !== "string" || !/^[A-Za-z0-9_-]{1,32}$/.test(reference.server)) return false;
  // The Go input part can omit its empty name when saved in a shortcut.
  if (reference.plugin_id && (reference.name === "" || reference.name === undefined)) return true;
  const valid = typeof reference.name === "string" && reference.name.length > 0 && new TextEncoder().encode(reference.name).length <= 512
    && !/[\s\p{Cc}\p{Cf}"'`<>\\]/u.test(reference.name);
  if (!valid) return false;
  try { encodeURIComponent(reference.name as string); return true; } catch { return false; }
}

export function mcpInvocationText(server: string, name: string, pluginID?: string): string {
  if (pluginID) return `/plugin:${pluginID}${name ? "/" + encodeURIComponent(name) : ""}`;
  return `/mcp:${encodeURIComponent(server)}/${encodeURIComponent(name)}`;
}

export interface MCPInvocation extends MCPReference { body: string; completed: boolean }

/** Exact leading invocation only; filenames, embedded prose and frozen material
 * contents must never become executable references through substring matching. */
export const pluginPrefix = /^\/(?:plugin|dsh|插件):/;
/** The localized slash shortcut can open the picker without a colon. */
export const pluginPickerPrefix = /^\/(?:(?:plugin|dsh|插件):|插件$)/i;

export function parseMcpInvocation(text: string, methods: readonly MCPReference[] = []): MCPInvocation | null {
  const match = /^\/(mcp|plugin|dsh|插件):([^\s]+)(?:(\r\n|[ \t\n\r\f\v])([\s\S]*))?$/.exec(text);
  if (!match) return null;
  try {
    const target = match[2];
    if (target.endsWith("/")) return null;
    // Match the whole public ID first, since @scope/package contains a slash.
    const id = decodeURIComponent(target);
    const whole = match[1] !== "mcp" && methods.find(m => m.plugin_id === id && m.name);
    const rest = { body: match[4] ?? "", completed: !!match[3] };
    if (whole) return validMcpReference(whole) ? { plugin_id: id, server: whole.server, name: "", ...rest } : null;
    const slash = target.lastIndexOf("/");
    if (slash < 1) return null;
    const server = decodeURIComponent(target.slice(0, slash)), name = decodeURIComponent(target.slice(slash + 1));
    const reference = match[1] === "mcp" ? { server, name } : methods.find(m => m.plugin_id === server && m.name === name);
    return validMcpReference(reference) ? { ...methodReference(reference), ...rest } : null;
  } catch { return null; }
}
