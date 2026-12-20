import { describe, expect, it } from "vitest";
import { EditorState } from "@codemirror/state";
import { ensureSyntaxTree, language } from "@codemirror/language";
import { LANGUAGE_LOADERS, languageOf, loadLanguage, type CodeLanguage } from "./languages";

describe("languageOf", () => {
  it.each([
    ["cmd/server/main.go", "go"],
    ["src/main/java/demo/App.java", "java"],
    ["web/app.js", "javascript"],
    ["web/app.mjs", "javascript"],
    ["web/app.cjs", "javascript"],
    ["web/App.jsx", "jsx"],
    ["web/app.ts", "typescript"],
    ["web/App.tsx", "tsx"],
    ["app.py", "python"],
    ["static/index.HTML", "html"],
    ["static/site.css", "css"],
  ])("%s is %s", (path, expected) => {
    expect(languageOf(path)).toBe(expected);
  });

  it.each(["Dockerfile", ".env", ".gitignore", "pogo-web.json", "README.md", "notes", "archive.tar.gz", "dir.go/README"])("%s is plain text", path => {
    expect(languageOf(path)).toBeNull();
  });
});

describe("loadLanguage", () => {
  it("is null for plain text without loading anything", async () => {
    expect(await loadLanguage(null)).toBeNull();
  });

  it("falls back to plain text when a language's chunk will not load", async () => {
    const broken = Object.fromEntries(Object.keys(LANGUAGE_LOADERS).map(name => [name, () => Promise.reject(new Error("chunk"))])) as unknown as typeof LANGUAGE_LOADERS;
    expect(await loadLanguage("go", broken)).toBeNull();
  });

  const samples: Record<CodeLanguage, [string, string]> = {
    go: ["package main\n\nfunc main() {}\n", "go"],
    java: ["class App { void run() {} }\n", "java"],
    javascript: ["export const a = 1;\n", "javascript"],
    jsx: ["const a = <b/>;\n", "javascript"],
    typescript: ["const a: number = 1;\n", "typescript"],
    // lang-javascript names its TSX dialect "typescript".
    tsx: ["const a: JSX.Element = <b/>;\n", "typescript"],
    python: ["def main():\n    return 1\n", "python"],
    html: ["<p>hi</p>\n", "html"],
    css: ["a { color: red }\n", "css"],
  };
  it.each(Object.entries(samples))("parses %s", async (name, [doc, parser]) => {
    const extension = await loadLanguage(name as CodeLanguage);
    expect(extension).not.toBeNull();
    const state = EditorState.create({ doc, extensions: extension! });
    expect(state.facet(language)?.name).toBe(parser);
    const tree = ensureSyntaxTree(state, state.doc.length, 5000);
    expect(tree?.length).toBe(doc.length);
  });
});
