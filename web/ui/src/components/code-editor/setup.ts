// Everything the code editor is made of, apart from the Vue component that
// mounts it: kept here so it can be checked on an EditorState, without a DOM.
import { Compartment, EditorState, type Extension } from "@codemirror/state";
import { drawSelection, EditorView, highlightActiveLine, highlightActiveLineGutter, highlightSpecialChars, keymap, lineNumbers } from "@codemirror/view";
import { bracketMatching, HighlightStyle, indentOnInput, indentUnit, syntaxHighlighting } from "@codemirror/language";
import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { closeBrackets, closeBracketsKeymap } from "@codemirror/autocomplete";
import { highlightSelectionMatches, search, searchKeymap } from "@codemirror/search";
import { tags } from "@lezer/highlight";
import type { LineBreak } from "./fit";

/** CodeMirror's phrases this editor shows or announces, and the sourceEditor key of each. */
export const PHRASE_KEYS: Readonly<Record<string, string>> = {
  Find: "find",
  Replace: "replace",
  next: "next",
  previous: "previous",
  all: "all",
  "match case": "matchCase",
  regexp: "regexp",
  "by word": "byWord",
  replace: "replaceOne",
  "replace all": "replaceAll",
  close: "close",
  "Go to line": "gotoLine",
  go: "go",
  "current match": "currentMatch",
  "on line": "onLine",
  "replaced $ matches": "replacedMatches",
  "replaced match on line $": "replacedOnLine",
  "Control character": "controlCharacter",
  "Selection deleted": "selectionDeleted",
};

export function phrases(translate: (key: string) => string): Record<string, string> {
  return Object.fromEntries(Object.entries(PHRASE_KEYS).map(([phrase, key]) => [phrase, translate(`sourceEditor.${key}`)]));
}

/** The colours of the app's code blocks and of the workflow editor. */
export const highlight = HighlightStyle.define([
  { tag: [tags.keyword, tags.modifier, tags.operatorKeyword, tags.tagName], color: "var(--pg-syn-keyword)" },
  { tag: [tags.string, tags.regexp, tags.character, tags.escape, tags.special(tags.string)], color: "var(--pg-syn-string)" },
  { tag: [tags.number, tags.bool, tags.null, tags.atom, tags.unit], color: "var(--pg-syn-number)" },
  { tag: [tags.typeName, tags.className, tags.namespace, tags.meta, tags.annotation], color: "var(--pg-syn-type)" },
  { tag: [tags.function(tags.variableName), tags.function(tags.propertyName), tags.function(tags.definition(tags.variableName)), tags.macroName], color: "var(--pg-syn-func)" },
  { tag: tags.comment, color: "var(--pg-syn-comment)", fontStyle: "italic" },
  { tag: tags.invalid, color: "var(--el-color-danger)" },
]);

const MONO = "ui-monospace, SFMono-Regular, Menlo, monospace";

/**
 * Fills the panel's edit area like the text box it replaces. Being a text
 * field, it shows focus with its own inset ring whenever the caret is in it
 * (the app's rule for text fields, styles.scss); the search panel's controls
 * keep the app's ring and are at least 24 px tall.
 */
export const skin = EditorView.theme({
  "&": { height: "100%", color: "var(--el-text-color-primary)", backgroundColor: "var(--el-bg-color)", fontSize: "0.75rem" },
  "&.cm-focused": { outline: "none" },
  "&.cm-focused .cm-scroller": { outline: "2px solid var(--el-color-primary)", outlineOffset: "-2px" },
  ".cm-scroller": { fontFamily: MONO, lineHeight: "1.6", overflow: "auto" },
  ".cm-content": { padding: "10px 0", caretColor: "var(--el-color-primary)" },
  ".cm-line": { padding: "0 12px" },
  ".cm-gutters": { backgroundColor: "var(--el-fill-color-extra-light)", color: "var(--el-text-color-secondary)", borderRight: "1px solid var(--el-border-color-lighter)" },
  ".cm-lineNumbers .cm-gutterElement": { minWidth: "28px", padding: "0 8px" },
  // The lightest fill: on the caret's line, string and number colours still
  // keep 4.5:1 (a darker one took them under).
  ".cm-activeLine": { backgroundColor: "var(--el-fill-color-extra-light)" },
  ".cm-activeLineGutter": { backgroundColor: "var(--el-fill-color-lighter)", color: "var(--el-text-color-primary)" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection": { backgroundColor: "var(--el-color-primary-light-8)" },
  ".cm-cursor, .cm-dropCursor": { borderLeftColor: "var(--el-color-primary)" },
  ".cm-matchingBracket": { backgroundColor: "var(--el-color-primary-light-9)", outline: "1px solid var(--el-color-primary-light-5)" },
  ".cm-selectionMatch": { backgroundColor: "var(--el-fill-color)" },
  ".cm-searchMatch": { backgroundColor: "var(--el-color-warning-light-8)", outline: "1px solid var(--el-color-warning-light-3)" },
  ".cm-searchMatch.cm-searchMatch-selected": { backgroundColor: "var(--el-color-primary-light-7)" },
  ".cm-specialChar": { color: "var(--el-color-danger)" },
  ".cm-panels": { backgroundColor: "var(--el-fill-color-extra-light)", color: "var(--el-text-color-primary)" },
  ".cm-panels.cm-panels-top": { borderBottom: "1px solid var(--el-border-color-lighter)" },
  ".cm-panels.cm-panels-bottom": { borderTop: "1px solid var(--el-border-color-lighter)" },
  ".cm-panel.cm-search": { display: "flex", flexWrap: "wrap", alignItems: "center", gap: "6px 8px", padding: "8px 36px 8px 10px", fontSize: "0.75rem" },
  ".cm-panel.cm-search label": { display: "inline-flex", alignItems: "center", gap: "4px", minHeight: "24px", fontSize: "0.75rem", color: "var(--el-text-color-regular)" },
  ".cm-panel.cm-search input[type=checkbox]": { margin: 0, width: "14px", height: "14px", accentColor: "var(--el-color-primary)" },
  ".cm-textfield": { minHeight: "24px", margin: 0, padding: "2px 8px", border: "1px solid var(--el-border-color)", borderRadius: "var(--pg-radius-tag)", backgroundColor: "var(--el-bg-color)", color: "var(--el-text-color-primary)", font: `0.75rem ${MONO}` },
  ".cm-textfield:focus-visible": { outline: "2px solid var(--el-color-primary)", outlineOffset: "0" },
  ".cm-button": { minHeight: "24px", margin: 0, padding: "2px 10px", border: "1px solid var(--el-border-color)", borderRadius: "var(--pg-radius-tag)", backgroundColor: "var(--el-bg-color)", backgroundImage: "none", color: "var(--el-text-color-regular)", fontSize: "0.75rem", cursor: "pointer" },
  ".cm-button:hover": { borderColor: "var(--el-color-primary-light-5)", color: "var(--pg-accent-text)" },
  ".cm-button:active": { backgroundImage: "none", backgroundColor: "var(--el-fill-color)" },
  ".cm-panel.cm-search [name=close]": { position: "absolute", top: "8px", right: "8px", width: "24px", height: "24px", padding: 0, border: 0, borderRadius: "var(--pg-radius-tag)", background: "transparent", color: "var(--el-text-color-secondary)", fontSize: "16px", lineHeight: "24px", cursor: "pointer" },
  ".cm-panel.cm-search [name=close]:hover": { backgroundColor: "var(--el-fill-color)", color: "var(--el-text-color-primary)" },
  ".cm-panel.cm-gotoLine": { display: "flex", alignItems: "center", gap: "8px", padding: "8px 10px", fontSize: "0.75rem" },
});

export interface EditorSlots {
  language: Compartment;
  phrases: Compartment;
  attributes: Compartment;
  editable: Compartment;
}
export function createSlots(): EditorSlots {
  return { language: new Compartment(), phrases: new Compartment(), attributes: new Compartment(), editable: new Compartment() };
}

/** The editable element's name and the hints that keep browsers from "fixing" code. */
export function contentAttributes(label: string): Extension {
  return EditorView.contentAttributes.of({ "aria-label": label, spellcheck: "false", autocapitalize: "off", autocorrect: "off", translate: "no" });
}
export function editability(readonly: boolean): Extension {
  return [EditorState.readOnly.of(readonly), EditorView.editable.of(!readonly)];
}

export interface EditorSetup {
  label: string;
  /** What one indentation level inserts (indentOf). */
  indent: string;
  phrases: Record<string, string>;
  readonly: boolean;
  /** Cmd/Ctrl+S. Not while an input method is composing: the text is not settled yet. */
  onSave: () => void;
}

/**
 * Tab indents and Shift+Tab outdents. Pressing Esc first lets the next Tab
 * leave the editor (CodeMirror's own escape hatch, two seconds), and
 * Ctrl+M (Shift+Alt+M on a Mac) switches Tab to moving focus until pressed
 * again; spec 45 wants no keyboard trap.
 */
export function editorExtensions(setup: EditorSetup, slots: EditorSlots): Extension[] {
  return [
    lineNumbers(),
    highlightActiveLineGutter(),
    highlightSpecialChars(),
    history(),
    drawSelection(),
    indentOnInput(),
    bracketMatching(),
    closeBrackets(),
    highlightActiveLine(),
    highlightSelectionMatches(),
    search({ top: true }),
    EditorState.tabSize.of(4),
    indentUnit.of(setup.indent),
    keymap.of([
      { key: "Mod-s", preventDefault: true, run: view => { if (!view.composing) setup.onSave(); return true; } },
      ...closeBracketsKeymap,
      ...defaultKeymap,
      ...searchKeymap,
      ...historyKeymap,
      indentWithTab,
    ]),
    syntaxHighlighting(highlight),
    skin,
    slots.language.of([]),
    slots.phrases.of(EditorState.phrases.of(setup.phrases)),
    slots.attributes.of(contentAttributes(setup.label)),
    slots.editable.of(editability(setup.readonly)),
  ];
}

/** The document as the file holds it: its lines joined with the file's own line break. */
export function textOf(state: EditorState, lineBreak: LineBreak): string {
  return state.doc.sliceString(0, state.doc.length, lineBreak);
}
