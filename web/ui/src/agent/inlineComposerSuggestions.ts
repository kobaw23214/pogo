import type { EditorState, Transaction } from "prosemirror-state";
import { composerMentionQuery, composerSlashQuery, pluginMethodQuery, type ComposerSlashQuery } from "./composerSlash";
import { skillComposerPart, mcpComposerPart } from "./composerParts";
import type { MCPReference } from "./mcpInvocation";
import { inlineComposerSchema } from "./inlineComposerModel";

export function inlineComposerSlashQuery(state: EditorState): ComposerSlashQuery | null {
  const query = inlineComposerQuery(state, composerSlashQuery);
  return query && pluginMethodQuery(query, state.doc.resolve(query.from).nodeBefore?.attrs.part);
}

/** The `@name` being typed at the caret, for a group conversation's picker. */
export function inlineComposerMentionQuery(state: EditorState): ComposerSlashQuery | null {
  return inlineComposerQuery(state, composerMentionQuery);
}

function inlineComposerQuery(state: EditorState, match: (text: string, from: number) => ComposerSlashQuery | null): ComposerSlashQuery | null {
  if (!state.selection.empty) return null;
  const { $from, from } = state.selection;
  const text = $from.parent.textBetween(0, $from.parent.content.size, "", "\ufffc");
  const query = match(text, $from.parentOffset);
  const parentStart = from - $from.parentOffset;
  return query ? { ...query, from: parentStart + query.from, to: parentStart + query.to } : null;
}

/** Replace the `@name` being typed with the picked name and a space. */
export function completeInlineComposerMention(state: EditorState, value: string): Transaction | null {
  const query = inlineComposerMentionQuery(state);
  return query ? state.tr.insertText(value, query.from, query.to) : null;
}

/** A reference is a real token boundary; no extra user-written space is needed. */
export function completeInlineComposerSlash(state: EditorState, value: string, skillName?: string, mcp?: MCPReference): Transaction | null {
  const query = inlineComposerSlashQuery(state);
  if (!query) return null;
  const part = mcp ? mcpComposerPart(mcp.server, mcp.name, mcp.plugin_id) : skillName ? skillComposerPart(skillName) : null;
  if (query.refinePlugin && part?.type === "mcp") part.id = query.refinePlugin;
  return part
    ? state.tr.replaceWith(query.refinePlugin ? query.from - 1 : query.from, query.to, inlineComposerSchema.nodes.reference.create({ part }))
    : state.tr.insertText(value, query.from, query.to);
}
