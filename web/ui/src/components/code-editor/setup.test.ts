import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { describe, expect, it } from "vitest";
import { EditorState } from "@codemirror/state";
import { EditorView, keymap } from "@codemirror/view";
import { indentUnit } from "@codemirror/language";
import { SUPPORTED_LOCALES } from "@/i18n/locales";
import sourceEditor from "@/i18n/messages/sourceEditor";
import { createSlots, editorExtensions, PHRASE_KEYS, phrases, textOf, type EditorSetup } from "./setup";

const zh = sourceEditor.messages["zh-CN"] as Record<string, string>;
function setup(overrides: Partial<EditorSetup> = {}): EditorSetup {
  return { label: "编辑 main.go", indent: "\t", phrases: phrases(key => zh[key.replace("sourceEditor.", "")] ?? key), readonly: false, onSave: () => {}, ...overrides };
}
function stateOf(doc: string, overrides: Partial<EditorSetup> = {}) {
  return EditorState.create({ doc, extensions: editorExtensions(setup(overrides), createSlots()) });
}

describe("phrases", () => {
  it("every language has every key, and every phrase has a key", () => {
    const keys = Object.keys(zh).sort();
    for (const locale of SUPPORTED_LOCALES) {
      const table = sourceEditor.messages[locale] as Record<string, string> | undefined;
      expect(table, locale).toBeDefined();
      expect(Object.keys(table!).sort(), locale).toEqual(keys);
      for (const [key, text] of Object.entries(table!)) expect(text.trim(), `${locale}.${key}`).not.toBe("");
    }
    for (const key of Object.values(PHRASE_KEYS)) expect(keys).toContain(key);
  });

  it("a number goes where CodeMirror puts it", () => {
    for (const locale of SUPPORTED_LOCALES) {
      const table = sourceEditor.messages[locale] as Record<string, string>;
      expect(table.replacedMatches, locale).toContain("$");
      expect(table.replacedOnLine, locale).toContain("$");
    }
  });

  // A newer @codemirror/search with a phrase this table lacks would show it
  // in English: the panel's words are read from the package itself.
  it("covers every phrase of the search panel", () => {
    const require = createRequire(import.meta.url);
    const source = readFileSync(require.resolve("@codemirror/search"), "utf8");
    const used = new Set([...source.matchAll(/phrase\((?:[\w.]+,\s*)?"([^"]+)"/g)].map(match => match[1]!));
    expect(used.size).toBeGreaterThan(10);
    for (const phrase of used) expect(Object.keys(PHRASE_KEYS), phrase).toContain(phrase);
  });

  it("translates the panel's words on the editor's state", () => {
    const state = stateOf("");
    expect(state.phrase("Find")).toBe("查找");
    expect(state.phrase("replace all")).toBe("全部替换");
    expect(state.phrase("replaced $ matches", 3)).toBe("已替换 3 处");
  });
});

describe("editorExtensions", () => {
  it("indents with the unit it is given and shows a tab as four columns", () => {
    expect(stateOf("", { indent: "  " }).facet(indentUnit)).toBe("  ");
    expect(stateOf("").tabSize).toBe(4);
  });

  it("binds Cmd/Ctrl+S to saving, and does not save while an input method is composing", () => {
    let saved = 0;
    const state = stateOf("", { onSave: () => { saved++; } });
    const save = state.facet(keymap).flat().find(binding => binding.key === "Mod-s");
    expect(save?.preventDefault).toBe(true);
    expect(save?.run?.({ composing: false } as EditorView)).toBe(true);
    expect(save?.run?.({ composing: true } as EditorView)).toBe(true);
    expect(saved).toBe(1);
  });

  it("binds Tab to indent and keeps find and replace", () => {
    const keys = stateOf("").facet(keymap).flat().map(binding => binding.key);
    expect(keys).toContain("Tab");
    expect(keys).toContain("Mod-f");
    expect(keys).toContain("Escape");
  });

  it("can be made read-only", () => {
    expect(stateOf("").readOnly).toBe(false);
    expect(stateOf("", { readonly: true }).readOnly).toBe(true);
  });

  it("names the editable element", () => {
    const attributes = stateOf("").facet(EditorView.contentAttributes);
    expect(attributes).toContainEqual(expect.objectContaining({ "aria-label": "编辑 main.go", spellcheck: "false" }));
  });
});

describe("textOf", () => {
  it("gives a CRLF file back with CRLF, also for lines typed or pasted with LF", () => {
    let state = stateOf("a\r\nb\r\n");
    expect(state.doc.lines).toBe(3);
    expect(textOf(state, "\r\n")).toBe("a\r\nb\r\n");
    state = state.update({ changes: { from: 1, insert: "x\ny" } }).state;
    expect(textOf(state, "\r\n")).toBe("ax\r\ny\r\nb\r\n");
  });

  it("keeps a missing or present last line break, and a byte order mark", () => {
    expect(textOf(stateOf("a\nb"), "\n")).toBe("a\nb");
    expect(textOf(stateOf("a\nb\n"), "\n")).toBe("a\nb\n");
    expect(textOf(stateOf("﻿a\n"), "\n")).toBe("﻿a\n");
  });

  it("gives an old Mac file back with CR", () => {
    expect(textOf(stateOf("a\rb\r"), "\r")).toBe("a\rb\r");
  });
});
