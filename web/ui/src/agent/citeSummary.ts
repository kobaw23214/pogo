import type { CiteSource } from "@/api/types";
import { i18n } from "@/i18n";
import type { BlockGlyphName } from "@/components/blocks/blockGlyphs";
import { planCitations } from "./cite";
import { dispatchStatusLabel } from "./shellTasks";
import { citationFileTarget } from "./citeNavigation";
import { citePresentation } from "./citePresentation";
import { safeSourceURL } from "./citePreview";

/**
 * A source as one row of the list at the end of an answer, and as the head of
 * a citation's hover card (ui-details 19):
 *
 *   ① 📄 report.md                                  文件 · 第 4 行
 *   ③ >_ uname -sm && sleep 2 && ls -la             命令输出 · 3 行
 *
 * and, on the card, the sentence that says where it came from: "读取文件时得到".
 *
 * Built from the stamp alone — what the tool recorded when it ran — never from
 * the answer, so a row cannot claim a place in a file the tool did not read.
 */
export interface SourceSummary {
  /** What it is called: a file's name, a command, a page's title. */
  title: string;
  /** A command is code, and is set in the mono face. */
  mono: boolean;
  glyph: BlockGlyphName;
  /** What kind of thing it is, and how much of it: "文件 · 第 4 行". */
  meta: string;
  /** The place on its own, for the hover card's header: "第 4 行". */
  place: string;
  /** How it was obtained: "读取文件时得到". */
  via: string;
  /** A command that failed: "没有成功（退出码 1）". */
  failure?: string;
}

const t = (key: string, named: Record<string, unknown> = {}, plural?: number): string =>
  plural === undefined ? i18n.global.t(key, named) : i18n.global.t(key, named, { plural });

/** How many lines a tool's output has, not counting a trailing newline. */
function lineCount(text: string | undefined): number {
  const body = (text ?? "").replace(/\s+$/, "");
  return body ? body.split("\n").length : 0;
}

/** A folder listing is a search stamp whose title is the folder it listed (agent/source.go). */
function isFolderListing(src: CiteSource): boolean {
  return src.type === "search_result" && src.locator === `file://${src.title}`;
}

/**
 * callTitle is what the call behind a tool source did, when the stamp only
 * names its tool (agent/sourceCalls.ts): "读取会话 20261118T…".
 */
export function summarizeSource(src: CiteSource, callTitle?: string): SourceSummary {
  const presentation = citePresentation(src);
  const join = (...parts: string[]) => parts.filter(Boolean).join(" · ");
  const via = (key: string) => t(`sourceList.via.${key}`);

  const file = citationFileTarget(src);
  if (file) {
    const place = file.lineStart === undefined ? ""
      : file.lineEnd !== undefined && file.lineEnd !== file.lineStart
        ? t("sourceList.lines", { start: file.lineStart, end: file.lineEnd })
        : t("sourceList.line", { n: file.lineStart });
    return { title: file.name, mono: false, glyph: "file", meta: join(t("sourceList.kind.file"), place), place, via: via(src.type) };
  }

  if (isFolderListing(src)) {
    const entries = lineCount(src.content ?? src.excerpt);
    const title = src.title === "." || src.title === "./" ? t("sourceList.root") : src.title;
    return {
      title, mono: false, glyph: "folder",
      meta: join(t("sourceList.kind.folder"), entries ? t("sourceList.entries", { n: entries }, entries) : ""),
      place: "", via: via("folder"),
    };
  }

  switch (src.type) {
    case "command_exec": {
      const lines = lineCount(src.content ?? src.excerpt);
      const failure = src.exit_code !== undefined && src.exit_code !== 0 ? t("sourceList.failed", { code: src.exit_code }) : undefined;
      return {
        title: presentation.label, mono: true, glyph: "terminal",
        meta: src.command_status ? join(t("sourceList.dispatchReceipt"), t(dispatchStatusLabel(src.command_status))) : join(t("sourceList.kind.output"), lines ? t("sourceList.outputLines", { n: lines }, lines) : ""),
        place: "", via: via("command_exec"), ...(failure ? { failure } : {}),
      };
    }
    case "web_page": {
      const url = safeSourceURL(src);
      const host = url ? new URL(url).host.replace(/^www\./i, "") : "";
      const named = src.title.trim() && src.title.trim() !== src.locator.trim() && src.title.trim() !== url;
      return { title: named ? src.title.trim() : host || presentation.label, mono: false, glyph: "globe", meta: host, place: "", via: via("web_page") };
    }
    case "file_read":
    case "file_write":
      // Several files at once, or a path the stamp could not pin down: still a file, with no place to point at.
      return { title: presentation.label, mono: false, glyph: "file", meta: t("sourceList.kind.file"), place: "", via: via(src.type) };
    case "search_result":
      return { title: presentation.label, mono: false, glyph: "search", meta: t("sourceList.kind.search"), place: "", via: via("search_result") };
    case "information":
      return { title: presentation.label, mono: false, glyph: "book", meta: t("sourceList.kind.information"), place: "", via: via("information") };
    case "subagent":
      return { title: presentation.label, mono: false, glyph: "branch", meta: t("sourceList.kind.agent"), place: "", via: via("subagent") };
    case "mcp_tool":
      return { title: callTitle ?? presentation.label, mono: false, glyph: "tool", meta: t("sourceList.kind.connected"), place: "", via: via("mcp_tool") };
    default:
      return { title: callTitle ?? presentation.label, mono: false, glyph: "tool", meta: t("sourceList.kind.tool"), place: "", via: via("tool") };
  }
}

/**
 * How many citation markers an answer shows: one per citation of a source the
 * answer actually had, a source cited twice in a row counted once — the way
 * MarkdownView draws them. For "已核对 4 处引用".
 */
export function citedPlaces(text: string, sources: readonly CiteSource[] | undefined): number {
  const plan = planCitations(text, sources ? new Set(sources.map(source => source.label)) : null);
  return plan.filter((item, index) => {
    if (item.unknown || item.num === undefined) return false;
    const previous = plan[index - 1];
    return item.head || !previous || previous.group !== item.group || previous.label !== item.label;
  }).length;
}
