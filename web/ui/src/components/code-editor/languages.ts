import type { Extension } from "@codemirror/state";

/** The languages the code editor highlights. Any other file opens as plain text. */
export type CodeLanguage = "go" | "java" | "javascript" | "jsx" | "typescript" | "tsx" | "python" | "html" | "css";

const BY_EXTENSION: Readonly<Record<string, CodeLanguage>> = {
  go: "go",
  java: "java",
  js: "javascript",
  mjs: "javascript",
  cjs: "javascript",
  jsx: "jsx",
  ts: "typescript",
  mts: "typescript",
  cts: "typescript",
  tsx: "tsx",
  py: "python",
  pyw: "python",
  html: "html",
  htm: "html",
  css: "css",
};

/** A file's language by the last extension of its name; null for plain text (no extension, a dotfile, or one not listed). */
export function languageOf(path: string): CodeLanguage | null {
  const name = path.split("/").pop() ?? path;
  const dot = name.lastIndexOf(".");
  if (dot <= 0) return null;
  return BY_EXTENSION[name.slice(dot + 1).toLowerCase()] ?? null;
}

export type LanguageLoaders = Readonly<Record<CodeLanguage, () => Promise<Extension>>>;

/** Each language is its own chunk, fetched the first time a file of it is edited. */
export const LANGUAGE_LOADERS: LanguageLoaders = {
  go: async () => (await import("@codemirror/lang-go")).go(),
  java: async () => (await import("@codemirror/lang-java")).java(),
  javascript: async () => (await import("@codemirror/lang-javascript")).javascript(),
  jsx: async () => (await import("@codemirror/lang-javascript")).javascript({ jsx: true }),
  typescript: async () => (await import("@codemirror/lang-javascript")).javascript({ typescript: true }),
  tsx: async () => (await import("@codemirror/lang-javascript")).javascript({ jsx: true, typescript: true }),
  python: async () => (await import("@codemirror/lang-python")).python(),
  html: async () => (await import("@codemirror/lang-html")).html(),
  css: async () => (await import("@codemirror/lang-css")).css(),
};

/**
 * A language's extension, or null for plain text. A chunk that will not load
 * (a deployment replaced under an open page, a dropped connection) leaves the
 * file in plain text rather than the editor unusable.
 */
export async function loadLanguage(language: CodeLanguage | null, loaders: LanguageLoaders = LANGUAGE_LOADERS): Promise<Extension | null> {
  if (!language) return null;
  try {
    return await loaders[language]();
  } catch {
    return null;
  }
}
