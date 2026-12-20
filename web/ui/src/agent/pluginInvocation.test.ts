import { describe, expect, it } from "vitest";
import { EditorState, TextSelection } from "prosemirror-state";
import { composerSuggestions, composerSuggestionAction, type ComposerMcpMethod } from "./composerSuggestions";
import { composerDocument, composerDocumentParts, inlineComposerSchema } from "./inlineComposerModel";
import { completeInlineComposerSlash, inlineComposerSlashQuery } from "./inlineComposerSuggestions";
import { composerMentionQuery, composerSlashQuery, completeComposerTextMcp } from "./composerSlash";
import { readComposerToken } from "./composerTokens";
import { availableMcpReference, mcpInvocationText, parseMcpInvocation, validMcpReference } from "./mcpInvocation";
import { fileComposerPart, composerOrderedText, readComposerReference, mcpComposerPart, replaceComposerTypedText } from "./composerParts";
import { blocksComposerParts, composerInputParts, inputPartsBlocks } from "./orderedInput";

const entry = { label: "使用 DSH 插件", description: "Pick a tool" };
const plugin = { plugin_id: "dsh-video-lens", server: "plugin-dsh-video-lens", name: "video_probe" };
const whole = { ...plugin, name: "" };
const ordinary = { server: "plugin-lookalike", name: "video_probe", description: "Regular MCP" };
const catalog = [{ ...plugin, description: "Read metadata" }, ordinary];
const suggestions = (query: string, list: ComposerMcpMethod[] = catalog) =>
  composerSuggestions(query, [], [], entry, list, { ...entry, label: "MCP" }, entry);

describe("DSH tool selection", () => {
  it("offers a separate entry based only on authorized plugin metadata", () => {
    expect(suggestions("/").map(item => item.kind)).toEqual(["skill-entry", "mcp-entry", "plugin-entry"]);
    expect(suggestions("/", [ordinary])).toHaveLength(2);
    expect(suggestions("/plugin:", [ordinary])).toEqual([]);
    expect(suggestions("/mcp:").map(item => item.mcp?.server)).toEqual([ordinary.server]);
    expect(suggestions("/plugin")[0].value).toBe("/plugin:");
    expect(suggestions("/dsh")[0].value).toBe("/plugin:");
  });
  it.each(["/插件", "/插件:", "/plugin:", "/plugin:dsh-video", "/dsh:"])("lists each authorized package once for %s", query => {
    const list = [...catalog, catalog[0], { ...catalog[0], name: "summarize" }];
    const items = suggestions(query, list);
    expect(items).toMatchObject([{ kind: "plugin", mcp: whole, label: plugin.plugin_id, value: "/plugin:dsh-video-lens ", methodCount: 2 }]);
    expect(composerSuggestionAction({ key: "Enter" }, true, items[0], query)).toBe("complete");
    expect(composerSuggestionAction({ key: "ArrowRight" }, true, items[0], query)).toBe("methods");
    expect(composerSuggestionAction({ key: "/" }, true, items[0], query)).toBe(query === "/plugin:dsh-video" ? null : "methods");
    expect(composerSuggestionAction({ key: "/" }, true, items[0], query, true)).toBe("methods");
    expect(composerSuggestionAction({ key: "ArrowRight", isComposing: true }, true, items[0], query)).toBeNull();
    expect(suggestions("/plugin:dsh-video-lens/", list).map(m => m.label)).toEqual(["video_probe", "summarize"]);
    expect(suggestions("/plugin:dsh-video-lens/video", list).map(m => m.label)).toEqual(["video_probe"]);
    expect(suggestions("/plugin:dsh-video/", list)).toEqual([]);
  });
  it.each(["/video", "/plugin:probe", "/dsh:metadata", "/plugin:dsh-video-lens/video_pro"])("offers the qualified method for %s", query => {
    expect(suggestions(query)).toMatchObject([{ kind: "plugin", mcp: plugin, value: "/plugin:dsh-video-lens/video_probe " }]);
  });
  it("expands only the chosen package, including scopes, without confusing a room mention", () => {
    const scoped = { ...catalog[0], plugin_id: "@team/lens", server: "plugin-short" };
    const list = [scoped, ...catalog];
    const prefix = "/plugin:@team";
    expect(composerMentionQuery(prefix, prefix.length)).toBeNull();
    expect(composerSuggestionAction({ key: "/" }, true, suggestions(prefix, list)[0], prefix, true)).toBeNull();
    expect(suggestions(prefix + "/", list)).toMatchObject([{ label: scoped.plugin_id, methodCount: 1 }]);
    for (const id of ["@team/lens", "%40team%2Flens"]) {
      const line = "/plugin:" + id;
      expect(suggestions(line + "/", list)).toMatchObject([{ label: plugin.name, mcp: { plugin_id: scoped.plugin_id } }]);
      expect(parseMcpInvocation(line, list)).toEqual({ ...whole, server: scoped.server, plugin_id: scoped.plugin_id, completed: false, body: "" });
      expect(parseMcpInvocation(line + "/", list)).toBeNull();
      expect(readComposerToken(line + " test", [], [], list)?.prefix).toBe("/plugin:@team/lens ");
    }
  });
  it("accepts whole plugins only with an exact live package and server binding", () => {
    expect(validMcpReference(whole)).toBe(true);
    expect(validMcpReference({ ...ordinary, name: "" })).toBe(false);
    expect(availableMcpReference(whole, catalog)).toBe(true);
    expect(availableMcpReference(whole, [ordinary])).toBe(false);
    expect(availableMcpReference({ ...whole, server: ordinary.server }, catalog)).toBe(false);
    expect(availableMcpReference({ ...whole, plugin_id: "forged" }, catalog)).toBe(false);
    expect(mcpInvocationText(whole.server, "", whole.plugin_id)).toBe("/plugin:dsh-video-lens");
    for (const prefix of ["/dsh:", "/plugin:", "/插件:"]) {
      expect(readComposerToken(prefix + whole.plugin_id + " request", [], [], catalog)).toMatchObject({
        kind: "mcp", mcp: whole, name: whole.plugin_id, prefix: "/plugin:dsh-video-lens ", body: "request",
      });
      expect(parseMcpInvocation(prefix + whole.plugin_id, [ordinary])).toBeNull();
    }
    expect(readComposerReference({ type: "mcp", server: whole.server, plugin_id: whole.plugin_id, label: "fake" }))
      .toMatchObject({ type: "mcp", ...whole, label: whole.plugin_id });
  });
  it("keeps package identity for scoped names and rejects unavailable references", () => {
    const item = { ...catalog[0], plugin_id: "@team/video-lens", server: "plugin-short-hash" };
    for (const id of ["@team/video-lens", "%40team%2Fvideo-lens"]) {
      const line = `/plugin:${id}/video_probe`;
      expect(suggestions(line, [item])[0].mcp?.plugin_id).toBe(item.plugin_id);
      expect(parseMcpInvocation(line, [item])).toMatchObject({ server: item.server, plugin_id: item.plugin_id });
    }
    expect(parseMcpInvocation("/plugin:dsh-video-lens/video_probe", [ordinary])).toBeNull();
    expect(parseMcpInvocation("/dsh:dsh-video-lens/video_probe test", catalog)?.body).toBe("test");
    expect(readComposerToken("/plugin:dsh-video-lens/video_probe test", [], [], catalog)?.mcp).toEqual(plugin);
    expect(validMcpReference({ ...plugin, plugin_id: "../test" })).toBe(false);
    expect(readComposerReference({ type: "mcp", ...plugin, label: "not trusted" })?.label).toBe("dsh-video-lens/video_probe");
  });
  it.each(["/video", "/插件"])("keeps files and prose ordered through both layouts, drafts and history replay for %s", input => {
    const file = fileComposerPart({ key: "f", path: "uploads/demo.mp4", label: "demo.mp4", asFile: true });
    const item = suggestions(input)[0];
    const reference = input === "/video" ? plugin : whole;
    const text = "check " + input + " now";
    const query = composerSlashQuery(text, ("check " + input).length)!;
    const parts = completeComposerTextMcp([file, { type: "text", text }], query, item.mcp!);
    const wire = composerInputParts(parts, () => ["uploads/demo.mp4"]);
    expect(wire).toEqual([{ type: "file", path: "uploads/demo.mp4", as_file: true }, { type: "text", text: "check " },
      { type: "mcp", ...reference }, { type: "text", text: " now" }]);
    const restored = blocksComposerParts(inputPartsBlocks(wire));
    expect(composerOrderedText(restored)).toContain(input === "/video" ? "/plugin:dsh-video-lens/video_probe " : "/plugin:dsh-video-lens ");
    expect(composerInputParts(restored, () => ["uploads/demo.mp4"])).toEqual(wire);
    let editor = EditorState.create({ schema: inlineComposerSchema, doc: composerDocument([file, { type: "text", text: "/" }]) });
    editor = editor.apply(editor.tr.setSelection(TextSelection.atEnd(editor.doc)));
    editor = editor.apply(completeInlineComposerSlash(editor, "/plugin:")!);
    editor = editor.apply(completeInlineComposerSlash(editor, item.value, undefined, item.mcp)!);
    expect(composerInputParts(composerDocumentParts(editor.doc), () => ["uploads/demo.mp4"])).toEqual([
      { type: "file", path: "uploads/demo.mp4", as_file: true }, { type: "mcp", ...reference },
    ]);
  });
  it("typing / after a selected package replaces that one chip in both layouts", () => {
    const file = fileComposerPart({ key: "f", path: "uploads/demo.mp4", label: "demo.mp4", asFile: true });
    const pkg = mcpComposerPart(plugin.server, "", plugin.plugin_id);
    const parts = replaceComposerTypedText([file, pkg], "/probe now");
    const query = composerSlashQuery("/probe now", 6, 6, parts)!;
    expect(query.text).toBe("/plugin:dsh-video-lens/probe");
    const item = suggestions(query.text)[0];
    const expected = [file, { ...pkg, name: plugin.name, label: "dsh-video-lens/video_probe" }, { type: "text", text: " now" }];
    expect(completeComposerTextMcp(parts, query, item.mcp!)).toEqual(expected);
    let editor = EditorState.create({ schema: inlineComposerSchema, doc: composerDocument(parts) });
    editor = editor.apply(editor.tr.setSelection(TextSelection.create(editor.doc, 1 + 2 + 6)));
    expect(inlineComposerSlashQuery(editor)?.text).toBe(query.text);
    editor = editor.apply(completeInlineComposerSlash(editor, item.value, undefined, item.mcp)!);
    expect(composerDocumentParts(editor.doc)).toEqual(expected);
    const separate = replaceComposerTypedText([pkg], " /");
    expect(composerSlashQuery(" /", 2, 2, separate)?.text).toBe("/");
  });
});
