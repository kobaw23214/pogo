import { normalizeComposerParts, skillComposerPart, mcpComposerPart, type ComposerPart, type ComposerReferencePart } from "./composerParts";
import { mcpInvocationText, type MCPReference } from "./mcpInvocation";

export interface ComposerSlashQuery { text: string; from: number; to: number; refinePlugin?: string }

/** A slash immediately after a selected package narrows that same chip.
 * A space first starts an independent slash command. */
export function pluginMethodQuery(query: ComposerSlashQuery, previous?: ComposerPart): ComposerSlashQuery {
  if (previous?.type !== "mcp" || !previous.plugin_id || previous.name || /^\/(?:skill|mcp|plugin|dsh|插件):/.test(query.text)) return query;
  return { ...query, text: mcpInvocationText(previous.server, "", previous.plugin_id) + query.text, refinePlugin: previous.id };
}

/** Match the slash token at a collapsed caret, including after a reference atom.
 * Positions are UTF-16 offsets, like textarea selections and ProseMirror text. */
export function composerSlashQuery(text: string, from: number, to = from, parts?: readonly ComposerPart[]): ComposerSlashQuery | null {
  if (!Number.isInteger(from) || from < 0 || from > text.length || from !== to) return null;
  const match = /(?:^|[\s\ufffc])(\/[^\s\ufffc]*)$/.exec(text.slice(0, from));
  if (!match) return null;
  const suffix = /^[^\s\ufffc]*/.exec(text.slice(from))![0];
  const query = { text: match[1], from: from - match[1].length, to: from + suffix.length };
  if (parts) {
    let offset = 0;
    for (let i = 0; i < parts.length; i++) {
      const part = parts[i];
      if (part.type !== "text") continue;
      if (offset === query.from) return pluginMethodQuery(query, parts[i - 1]);
      offset += part.text.length;
      if (offset > query.from) break;
    }
  }
  return query;
}

/** Match the `@name` being typed at a collapsed caret, for a group
 * conversation's member picker. The `@` must not continue a word, so an email
 * address does not open the picker; CJK text may run straight into it. */
export function composerMentionQuery(text: string, from: number, to = from): ComposerSlashQuery | null {
  if (!Number.isInteger(from) || from < 0 || from > text.length || from !== to) return null;
  const match = /(?:^|[^A-Za-z0-9._%+\-])(@[^\s\ufffc@]*)$/.exec(text.slice(0, from));
  if (!match) return null;
  if (/\/(?:plugin|dsh|插件):$/i.test(text.slice(0, from - match[1].length))) return null;
  const suffix = /^[^\s\ufffc@]*/.exec(text.slice(from))![0];
  return { text: match[1]!, from: from - match[1]!.length, to: from + suffix.length };
}

/** Replace only the selected query with an explicit Skill card. Existing
 * references keep their identity and order, even in a textarea's prose view. */
export function completeComposerTextSkill(parts: readonly ComposerPart[], query: ComposerSlashQuery, name: string): ComposerPart[] {
  return completeComposerTextReference(parts, query, skillComposerPart(name));
}

export function completeComposerTextMcp(parts: readonly ComposerPart[], query: ComposerSlashQuery, reference: MCPReference): ComposerPart[] {
  const part = mcpComposerPart(reference.server, reference.name, reference.plugin_id);
  if (query.refinePlugin) {
    const prior = parts.find(p => p.type === "mcp" && p.id === query.refinePlugin);
    if (prior?.type === "mcp" && prior.plugin_id === reference.plugin_id && prior.server === reference.server) {
      return completeComposerTextReference(parts.filter(p => p !== prior), query, { ...part, id: prior.id });
    }
  }
  return completeComposerTextReference(parts, query, part);
}

function completeComposerTextReference(parts: readonly ComposerPart[], query: ComposerSlashQuery, reference: ComposerReferencePart): ComposerPart[] {
  const textLength = parts.reduce((length, part) => length + (part.type === "text" ? part.text.length : 0), 0);
  if (query.from < 0 || query.to < query.from || query.to > textLength) return normalizeComposerParts(parts);
  const result: ComposerPart[] = [];
  let offset = 0, inserted = false;
  for (const part of parts) {
    if (part.type !== "text") { result.push(part); continue; }
    const end = offset + part.text.length;
    if (offset < query.from) result.push({ type: "text", text: part.text.slice(0, Math.min(part.text.length, query.from - offset)) });
    if (!inserted && query.from < end) {
      result.push(reference);
      inserted = true;
    }
    if (end > query.to) result.push({ type: "text", text: part.text.slice(Math.max(0, query.to - offset)) });
    offset = end;
  }
  if (!inserted) result.push(reference);
  return normalizeComposerParts(result);
}
