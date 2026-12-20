import { cssLanguage } from "@codemirror/lang-css";
import { htmlLanguage } from "@codemirror/lang-html";
import { javascriptLanguage, jsxLanguage, tsxLanguage, typescriptLanguage } from "@codemirror/lang-javascript";
import { highlightCode, tagHighlighter, tags, type Tag } from "@lezer/highlight";
import type { Token, TokenKind } from "./highlight";

const languages = {
  html: htmlLanguage,
  js: javascriptLanguage,
  jsx: jsxLanguage,
  ts: typescriptLanguage,
  tsx: tsxLanguage,
  css: cssLanguage,
};

export type WebPreviewLanguage = keyof typeof languages;

const palette = tagHighlighter([
  { tag: tags.comment, class: "comment" },
  { tag: [tags.string, tags.regexp, tags.escape, tags.url], class: "string" },
  { tag: [tags.number, tags.color], class: "number" },
  { tag: [tags.tagName, tags.keyword, tags.bool, tags.meta], class: "keyword" },
  { tag: [tags.attributeName, tags.typeName, tags.className], class: "type" },
  { tag: [tags.propertyName, tags.function(tags.variableName)], class: "func" },
] satisfies { tag: Tag | Tag[]; class: TokenKind }[]);

/** Standalone and embedded code share the same grammars and palette. */
export function highlightWebLines(code: string, language: WebPreviewLanguage): Token[][] {
  const lines: Token[][] = [[]];
  highlightCode(code, languages[language].parser.parse(code), palette, (text, classes) => {
    // The classes come solely from the palette. The source stays literal text.
    const kind = (classes.split(" ", 1)[0] || "plain") as TokenKind;
    lines[lines.length - 1].push({ text, kind });
  }, () => {
    lines.push([]);
  });
  return lines;
}
