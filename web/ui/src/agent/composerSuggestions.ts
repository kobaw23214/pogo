import { mcpInvocationText, methodReference, pluginPickerPrefix, type MCPReference } from "./mcpInvocation";

export interface ComposerSuggestion {
  id: string;
  /** "mention" is a group conversation's `@` picker: the Agent or a member. */
  kind: "command" | "skill-entry" | "skill" | "mcp-entry" | "mcp" | "plugin-entry" | "plugin" | "mention";
  label: string;
  description: string;
  value: string;
  origin?: "builtin" | "external";
  shortcut?: string;
  mcp?: MCPReference;
  /** A plugin row can be selected as-is or expanded to its methods. */
  methodCount?: number;
  /** A command that stays the words typed in the box rather than a chip
   *  (/btw: its question follows it), so it is completed where it was typed. */
  noChip?: boolean;
  /** A mention's side: an Agent of the room or one of its members; the menu
   *  lists the two apart, as it lists Skills and MCP apart. */
  mentionKind?: "agent" | "member";
  /** An Agent mention for a member's own Agent: whose ("<name>的Agent"). */
  mentionMember?: string;
  /** An Agent mention of the viewer's own Agent: the menu lists it first,
   *  apart from other people's Agents. */
  mentionMine?: boolean;
}

export interface ComposerMcpMethod extends MCPReference { description: string }

/** aliases: other words a command is found by ("/报表" for /report); the row still writes its name. */
interface SuggestionCommand { name: string; label: string; description: string; noChip?: boolean; aliases?: readonly string[] }
interface SuggestionSkill { name: string; aliases?: string[]; description: string; source: string }
interface SkillEntry { label: string; description: string }

/** Suggestions only fill the composer. Execution remains an explicit send. */
export function composerSuggestions(line: string, commands: SuggestionCommand[], skills: SuggestionSkill[], entry: SkillEntry, mcps: readonly ComposerMcpMethod[] = [], mcpEntry?: SkillEntry, pluginEntry?: SkillEntry): ComposerSuggestion[] {
  if (!/^\/[^\s]*$/.test(line)) return [];
  const query = line.toLowerCase();
  const plugins = mcps.filter(m => m.plugin_id);
  const servers = mcps.filter(m => !m.plugin_id);
  if (query.startsWith("/mcp:")) return methodSuggestions(line.slice(5), servers);
  if (pluginPickerPrefix.test(line)) return pluginSuggestions(line.replace(pluginPickerPrefix, ""), plugins);
  const skillSyntax = query.startsWith("/skill:") || query === "/skill";
  const prefix = skillSyntax ? query.slice(query.startsWith("/skill:") ? 7 : 6) : query.slice(1);
  const seen = new Set<string>();
  const matchingSkills: ComposerSuggestion[] = skills.filter(skill => {
    if (seen.has(skill.name) || ![skill.name, ...(skill.aliases ?? [])].some(name => name.toLowerCase().startsWith(prefix))) return false;
    seen.add(skill.name);
    return true;
  }).map(skill => ({ id: `skill-${encodeURIComponent(skill.name)}`, kind: "skill", label: skill.name, description: skill.description,
    value: `/skill:${skill.name} `, origin: skill.source === "embedded" ? "builtin" : "external" }));
  if (skillSyntax) return matchingSkills;
  const result: ComposerSuggestion[] = commands.filter(command => [command.name, ...(command.aliases ?? [])].some(name => name.toLowerCase().startsWith(query))).map(command => ({
    id: `command-${command.name.slice(1)}`, kind: "command", label: command.label, description: command.description,
    value: `${command.name} `, shortcut: command.name, ...(command.noChip ? { noChip: true } : {}),
  }));
  if ("/skill:".startsWith(query)) result.push({ id: "skill-entry", kind: "skill-entry", label: entry.label, description: entry.description, value: "/skill:", shortcut: "/skill:" });
  // A group with nothing in it is not listed (ui-details 23): the way to the
  // MCP methods is offered when this conversation has any. The page loads the
  // list as a conversation opens, so by the time a "/" is typed it knows.
  const mcpEntries: ComposerSuggestion[] = mcpEntry && servers.length > 0 && "/mcp:".startsWith(query)
    ? [{ id: "mcp-entry", kind: "mcp-entry", label: mcpEntry.label, description: mcpEntry.description, value: "/mcp:", shortcut: "/mcp:" }] : [];
  const pluginEntries: ComposerSuggestion[] = [];
  if (plugins.length && pluginEntry && ("/plugin:".startsWith(query) || "/dsh:".startsWith(query) || pluginEntry.label.toLowerCase().includes(prefix))) {
    pluginEntries.push({ id: "plugin-entry", kind: "plugin-entry", ...pluginEntry, value: "/plugin:", shortcut: "/plugin:" });
  } else if (prefix && query !== "/mcp") {
    // Like a Skill, a plugin tool can be picked directly by its name.
    pluginEntries.push(...methodSuggestions(prefix, plugins.filter(m =>
      m.name.toLowerCase().startsWith(prefix) || m.plugin_id?.toLowerCase().startsWith(prefix))));
  }
  return [...result, ...(query === "/mcp" ? [] : matchingSkills), ...mcpEntries, ...pluginEntries];
}

// Decode only the search text. A partially typed escape remains searchable,
// while the selected reference retains the catalog's exact identity.
function lower(value: string): string {
  try { return decodeURIComponent(value).toLowerCase(); }
  catch { return value.toLowerCase(); }
}

function pluginSuggestions(query: string, plugins: readonly ComposerMcpMethod[]): ComposerSuggestion[] {
  const search = lower(query);
  // The first slash of @scope/package is part of its ID. Drill down only
  // after an exact ID, never into another plugin with a similar name.
  const slash = search.indexOf("/", search.startsWith("@") ? search.indexOf("/") + 1 : 0);
  if (slash >= 0) {
    const id = search.slice(0, slash);
    const fragment = search.slice(slash + 1);
    return methodSuggestions("", plugins.filter(method => method.plugin_id === id &&
      [method.name, method.description].some(text => text.toLowerCase().includes(fragment))));
  }
  const packages = new Map<string, { reference: MCPReference; names: Set<string> }>();
  for (const { server, plugin_id, name } of plugins) {
    if (!server || !name || !plugin_id?.includes(search)) continue;
    const group = packages.get(plugin_id) ?? { reference: { server, name: "", plugin_id }, names: new Set<string>() };
    group.names.add(name);
    packages.set(plugin_id, group);
  }
  // Retain direct method/description search if no package matches.
  if (!packages.size && search) return methodSuggestions(query, plugins);
  return Array.from(packages, ([id, { reference, names }]) => ({
    id: `plugin-package-${encodeURIComponent(id)}`, kind: "plugin", label: id, description: "",
    methodCount: names.size, value: mcpInvocationText(reference.server, "", id) + " ", mcp: reference,
  }));
}

function methodSuggestions(query: string, methods: readonly ComposerMcpMethod[]): ComposerSuggestion[] {
  const search = lower(query);
  const seen = new Set<string>();
  return methods.flatMap((method): ComposerSuggestion[] => {
    if (!method.server || !method.name) return [];
    const identity = JSON.stringify([method.server, method.name]);
    if (seen.has(identity)) return [];
    seen.add(identity);
    const plugin = method.plugin_id;
    const source = plugin ?? method.server;
    const slash = plugin ? query.lastIndexOf("/") : query.indexOf("/");
    const encoded = `${encodeURIComponent(source)}/${encodeURIComponent(method.name)}`;
    const matches = slash < 0
      ? [source, method.name, method.description, encoded].some(value => value.toLowerCase().includes(search))
      : (source.toLowerCase().includes(lower(query.slice(0, slash))) && method.name.toLowerCase().includes(lower(query.slice(slash + 1))))
        || (!!plugin && plugin.toLowerCase().includes(search));
    if (!matches) return [];
    const kind = plugin ? "plugin" : "mcp";
    return [{ id: `${kind}-${encoded}`, kind, label: plugin ? method.name : `${source}/${method.name}`, description: method.description,
      value: mcpInvocationText(method.server, method.name, plugin) + " ", mcp: methodReference(method) }];
  });
}

export function moveComposerSuggestion(items: ComposerSuggestion[], currentId: string | null, direction: 1 | -1): string | null {
  if (!items.length) return null;
  const index = items.findIndex(item => item.id === currentId);
  const start = index < 0 ? (direction === 1 ? -1 : 0) : index;
  return items[(start + direction + items.length) % items.length].id;
}

interface SuggestionKey { key: string; isComposing?: boolean; keyCode?: number; repeat?: boolean; shiftKey?: boolean; altKey?: boolean; ctrlKey?: boolean; metaKey?: boolean }
export function composerSuggestionAction(event: SuggestionKey, menuOpen: boolean, selected?: ComposerSuggestion, query = "", onlyMatch = false): "next" | "previous" | "complete" | "methods" | "dismiss" | "ignore" | null {
  if (event.isComposing || event.keyCode === 229) return null;
  if (event.key === "Enter" && event.repeat && !event.shiftKey) return "ignore";
  if (!menuOpen || event.shiftKey || event.altKey || event.ctrlKey || event.metaKey) return null;
  if (selected?.methodCount) {
    if (event.key === "ArrowRight") return "methods";
    // Complete an unambiguous partial name, leaving the first slash of
    // @scope/package and ambiguous typed names to the editor.
    const typed = lower(query.replace(pluginPickerPrefix, ""));
    if (event.key === "/" && (!typed || (onlyMatch && !/^@[^/]*$/.test(typed)))) return "methods";
  }
  if (event.key === "ArrowDown") return "next";
  if (event.key === "ArrowUp") return "previous";
  if (event.key === "Tab" || event.key === "Enter") return "complete";
  if (event.key === "Escape") return "dismiss";
  return null;
}
