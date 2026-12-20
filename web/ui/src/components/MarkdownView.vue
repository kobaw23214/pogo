<script setup lang="ts">
import { computed, defineAsyncComponent, inject, ref } from "vue";
import MarkdownIt from "markdown-it";
import { ElImageViewer } from "element-plus";
import CiteCard from "./CiteCard.vue";
import CodeBlock from "./CodeBlock.vue";
import EChartsDiagram from "./EChartsDiagram.vue";
import MermaidDiagram from "./MermaidDiagram.vue";
import { installMarkdownExtensions } from "./markdownExtensions";
import { installMarkdownMath, renderMath } from "./markdownMath";

import MarkdownTable from "./blocks/MarkdownTable.vue";
import BlockPlaceholder from "./blocks/BlockPlaceholder.vue";
import { blockRepairScopeKey } from "./blocks/blockRepair";
import { mermaidKind } from "./blocks/diagramKind";
import { createArrivals, freshText, STREAM_DOT, type FreshPiece } from "./blocks/streamTail";
import { markNumericColumns, tableSpan, type TableToken } from "./blocks/markdownTables";

const DataTable = defineAsyncComponent(() => import("./DataTable.vue"));
const MathBlock = defineAsyncComponent(() => import("./MathBlock.vue"));
const HTMLArtifact = defineAsyncComponent(() => import("./HTMLArtifact.vue"));
const HTMLCodeActions = defineAsyncComponent(() => import("./HTMLCodeActions.vue"));
const WebServiceArtifact = defineAsyncComponent(() => import("./WebServiceArtifact.vue"));
import { canonicalCiteLabel, planCitations, type CitePlanItem } from "@/agent/cite";
import { citePresentation } from "@/agent/citePresentation";
import { useCitePopover } from "@/agent/useCitePopover";
import { useInlineCiteFavicons } from "@/agent/useInlineCiteFavicons";
import { installMarkdownFileLinks, workspaceFileRenderScope, workspaceFileTargetFromButtonData, workspaceMarkdownImageURL } from "@/agent/markdownFileLinks";
import { workspaceFileNavigationKey } from "@/agent/workspaceFileNavigation";
import { useStayAtBottom } from "@/agent/stayAtBottom";
import { webArtifactNavigationKey } from "@/agent/webArtifactNavigation";
import { ownServiceLink } from "@/agent/webServiceLinks";
import { webServicesPanelKey } from "./web-services/panelKey";
import { gt } from "@/i18n";
import type { CiteSource } from "@/api/types";

// A fenced block is mounted as a component rather than left to markdown-it's
// <pre><code>: that is what gives an answer's code the same syntax colouring,
// language label and copy button as the file viewer, with the text still
// rendered as text nodes (never v-html).
//
// The source is therefore split into segments — runs of markdown rendered with
// v-html, and top-level fences rendered as components — instead of rendering one
// v-html blob and teleporting components into placeholder slots. A Teleport
// resolves its target once and only re-resolves when `to` changes, so with a
// single v-html blob every source update (i.e. every streamed token batch)
// replaced the placeholder divs and orphaned the already-mounted blocks: the new
// slots stayed empty and the diagram was never visible in the document.
interface Segment {
  id: string;
  kind: "html" | "mermaid" | "echarts" | "math" | "table" | "md-table" | "html-preview" | "web-preview" | "code";
  // Set for kinds "html" and "md-table"; empty otherwise.
  html: string;
  // Set for the fence kinds; empty otherwise.
  source: string;
  lang: string;
  // A Markdown table's cells as text, for its header count and its copy button.
  header?: string[];
  rows?: string[][];
  // A fence the text ends inside: markdown-it carries a fence that is never
  // closed on to the end of the text (fenceClosed).
  cut?: boolean;
}

type Token = ReturnType<InstanceType<typeof MarkdownIt>["parse"]>[number];

const props = defineProps<{
  source: string;
  streaming?: boolean;
  /**
   * The citation stamps this text's `[1](#cite:S3)` anchors resolve to.
   * Legacy contexts may lack metadata; their citations still open a clear
   * unavailable state instead of silently ignoring hover and click.
   */
  sources?: CiteSource[];
  /** Enable the containing conversation's file preview for answer prose. */
  fileLinks?: boolean;
  /** Saved material preview: formatting only, without diagrams, remote images,
   * citation interactions or conversation-file actions. Defaults to false. */
  passive?: boolean;
  /** Text the server does not keep — what a stopped run had written, which
   * only this page holds: its blocks are mended here and never sent to be
   * written again, which the server does only for a conversation's own. */
  unsaved?: boolean;
  /** Skill package preview only: emit internal document links instead of
   * resolving them against the application's current browser URL. */
  documentLinks?: boolean;
  /**
   * The level a "#" heading becomes (ui-details 46). An answer sits under its
   * turn's h2, so its own headings start at h3. Each keeps the look of what
   * was written through the class md-h1…md-h6.
   */
  headingBase?: number;
}>();
const emit = defineEmits<{ documentLink: [href: string] }>();

const md = new MarkdownIt({ html: false, linkify: true, breaks: true });
installMarkdownMath(md);
installMarkdownExtensions(md, {
  toc: () => gt("markdownRich.toc"),
  details: () => gt("markdownRich.details"),
  completed: () => gt("markdownRich.completed"),
  uncompleted: () => gt("markdownRich.uncompleted"),
  backToText: () => gt("markdownRich.backToText"),
  headingLink: () => gt("markdownRich.headingLink"),
  footnote: () => gt("markdownRich.footnote"),
  calloutNote: () => gt("markdownRich.calloutNote"),
  calloutTip: () => gt("markdownRich.calloutTip"),
  calloutImportant: () => gt("markdownRich.calloutImportant"),
  calloutWarning: () => gt("markdownRich.calloutWarning"),
  calloutCaution: () => gt("markdownRich.calloutCaution"),
});

// ── Inline citations ────────────────────────────────────────────────────────
// `[1](#cite:S3)` is an ordinary markdown link, so three renderer rules turn
// it into a readable source link — no text preprocessing, which is
// exactly why an anchor inside a code span stays literal: no link token is
// ever produced there. Source names and recorded locations are visible inline;
// display numbers remain in the accessible label, card and copy path. Adjacent
// anchors fold into one link with a "+M" tail using the shared citation plan.
interface CiteEnv {
  [key: string | symbol]: unknown;
  citeProvided: boolean;
  citeSources: Map<string, CiteSource>;
  citeNums: Map<string, number>;
  /** The anchors' plan for this render; link_open consumes it in order. */
  citePlan: CitePlanItem[];
  citeCursor: number;
  citeAnchorIndex: number;
  // One entry per open link: the kind of chip it became, or null for an
  // ordinary link. citePending swallows the model's literal "1" between
  // link_open and link_close — for folded members too, which emit no markup
  // but still own that text token.
  citeStack: ("known" | "unknown" | "member" | "document" | null)[];
  citePending: boolean;
}

const esc = md.utils.escapeHtml;
const defaultText = md.renderer.rules.text;
const defaultImage = md.renderer.rules.image;
md.renderer.rules.image = (tokens, idx, options, env, self) => {
  if (props.passive) return `<span class="markdown-image-alt">${esc(tokens[idx].content)}</span>`;
  const source = String(tokens[idx].attrGet("src") ?? "");
  const workspaceSource = workspaceMarkdownImageURL(source, fileScope());
  if (workspaceSource) tokens[idx].attrSet("src", workspaceSource);
  tokens[idx].attrSet("loading", "lazy");
  tokens[idx].attrSet("decoding", "async");
  tokens[idx].attrJoin("class", "markdown-image");
  tokens[idx].attrSet("data-markdown-image-preview", "true");
  tokens[idx].attrSet("tabindex", "0");
  return defaultImage ? defaultImage(tokens, idx, options, env, self) : self.renderToken(tokens, idx, options);
};

md.renderer.rules.link_open = (tokens, idx, options, env, self) => {
  const e = env as CiteEnv | undefined;
  const href = String(tokens[idx].attrGet("href") ?? "");
  if (props.documentLinks) {
    if (!/^https?:\/\//i.test(href)) {
      e?.citeStack?.push("document");
      return `<button type="button" class="markdown-document-link" data-document-href="${esc(href)}">`;
    }
    e?.citeStack?.push(null);
    tokens[idx].attrSet("target", "_blank");
    tokens[idx].attrSet("rel", "noopener noreferrer");
    return self.renderToken(tokens, idx, options);
  }
  if (props.passive) {
    e?.citeStack?.push(null);
    if (!href.startsWith("#")) { tokens[idx].attrSet("target", "_blank"); tokens[idx].attrSet("rel", "noopener noreferrer"); }
    return self.renderToken(tokens, idx, options);
  }
  if (!e?.citePlan || !href.startsWith("#cite:")) {
    e?.citeStack?.push(null);
    return self.renderToken(tokens, idx, options);
  }
  const label = canonicalCiteLabel(href.slice("#cite:".length));
  const anchorIndex = e.citeAnchorIndex++;
  const src = e.citeSources?.get(label);
  e.citePending = true;

  // The k-th cite link consumes the k-th plan entry: plan and parse walk the
  // same anchors in the same order. A disagreement (should never happen)
  // degrades the anchor to a lone chip rather than breaking the row.
  const peek = e.citeCursor < e.citePlan.length ? e.citePlan[e.citeCursor] : undefined;
  const item = peek !== undefined && peek.label === label ? peek : undefined;
  if (item) e.citeCursor += 1;

  // Each citation is its own marker (ui-details 19), so two sources cited
  // side by side read "2 3". The same source cited twice in a row is one
  // marker: the second renders nothing.
  if (item && !item.head) {
    const previous = e.citePlan[e.citeCursor - 2];
    if (previous && previous.group === item.group && previous.label === item.label) {
      e.citeStack!.push("member");
      return "";
    }
  }

  let n = item?.num;
  if (n === undefined) {
    n = e.citeNums.get(label);
    if (n === undefined) {
      n = e.citeNums.size + 1;
      e.citeNums.set(label, n);
    }
  }
  const presentation = src ? citePresentation(src) : undefined;
  const desc = presentation
    ? presentation.title + (presentation.location ?? "")
    : gt(props.streaming ? "cite.loadingTitle" : "cite.unavailableTitle");
  const aria = gt("cite.refLabel", { n: src ? n : "?", desc });
  e.citeStack!.push("known");
  // A number, not the source's name: the name is one hover away, in the card,
  // and a sentence with three names in it no longer reads as a sentence.
  return (
    `<span class="cite${src ? "" : " cite-unavailable"}" data-cite="${esc(label)}">` +
    `<a href="#cite:${esc(label)}" data-cite-anchor="${anchorIndex}" data-cite-members="${anchorIndex}" aria-label="${esc(aria)}" aria-keyshortcuts="ArrowDown" aria-description="${esc(gt('cite.keyboardPreview'))}" aria-haspopup="dialog" aria-controls="${esc(cardId)}" aria-expanded="false">` +
    `<span class="cite-num">${src ? n : props.streaming ? "…" : "?"}</span>`
  );
};

md.renderer.rules.text = (tokens, idx, options, env, self) => {
  const e = env as CiteEnv | undefined;
  if (e?.citePending) {
    e.citePending = false;
    return "";
  }
  const fresh = tokens[idx].meta?.pgFresh as FreshPiece[] | undefined;
  if (fresh?.length) return freshText(tokens[idx].content, fresh, esc);
  return defaultText ? defaultText(tokens, idx, options, env, self) : esc(tokens[idx].content);
};

// ── Streaming (ui-details 14) ───────────────────────────────────────────────
// An answer mounted mid-stream (a reload, a switch back) does not fade in
// whole; one that starts here does.
const arrivals = createArrivals(props.streaming && props.source.length < 200 ? 0 : props.source.length);

/** Mark the newest text and put the dot after it, when the answer ends in
 * text. One that ends in a block (a code fence, a table, a chart) has the
 * block's own frame to say it is being written. */
function markStreamTail(tokens: Token[], tables: Map<number, { end: number } | null>) {
  const fresh = arrivals.update(props.source.length, performance.now());

  let last = tokens.length - 1;
  while (last >= 0 && tokens[last]!.nesting === -1) last -= 1;
  const tail = tokens[last];
  if (!tail || tail.type !== "inline" || !tail.children) return;
  for (const [start, span] of tables) if (span && last > start && last <= span.end) return;
  const text = [...tail.children].reverse().find(child => child.type === "text" && child.content);
  if (text && fresh.length) text.meta = { ...(text.meta ?? {}), pgFresh: fresh };
  const dot = new MarkdownIt.Token("html_inline", "", 0);
  dot.content = STREAM_DOT;
  tail.children.push(dot);
}

md.renderer.rules.link_close = (tokens, idx, options, env, self) => {
  const e = env as CiteEnv | undefined;
  const kind = e?.citeStack?.pop() ?? null;
  if (e && e.citePending !== undefined) e.citePending = false;
  if (kind === "known") return "</a></span>";
  if (kind === "unknown") return "</span>";
  if (kind === "member") return "";
  if (kind === "document") return "</button>";
  return self.renderToken(tokens, idx, options);
};

const fileNavigation = inject(workspaceFileNavigationKey, null);
// The conversation whose answer this is, when it is one: a chart, a diagram,
// a formula or a table in it that does not draw may be written again by a
// model once the answer is complete (blocks/blockRepair.ts). Anything else
// drawn here only mends its blocks by itself.
const repairScope = inject(blockRepairScopeKey, null);
const repairConversation = computed(() => (props.passive || props.unsaved || !repairScope ? null : repairScope.sessionId()));
const webNavigation = inject(webArtifactNavigationKey, null);
const services = inject(webServicesPanelKey, null);
const markdownRoot = ref<HTMLElement | null>(null);
const previewImage = ref("");
function fileScope() {
  const element = markdownRoot.value;
  if (props.passive || !props.fileLinks || !element?.closest(".conv-inner") || element.closest(".subsheet, .share-page")) return null;
  return fileNavigation?.scope() ?? null;
}
function webScope() {
  const element = markdownRoot.value;
  if (props.passive || !element?.closest(".conv-inner") || element.closest(".subsheet, .share-page")) return null;
  return webNavigation?.scope() ?? null;
}
installMarkdownFileLinks(md, {
  scope: fileScope,
  openLabel: name => gt("workspaceFiles.openLabel", { name }),
  tooltip: path => gt("workspaceFiles.tooltip", { path }),
  cardKind: kind => gt(`workspaceFiles.cardKinds.${kind}`),
  cardAction: gt("workspaceFiles.openCard"),
});

function previewMarkdownImage(target: EventTarget | null): boolean {
  const image = (target as Element | null)?.closest?.("img[data-markdown-image-preview]");
  if (!(image instanceof HTMLImageElement) || image.closest("a, button") || !markdownRoot.value?.contains(image)) return false;
  const source = image.getAttribute("src");
  if (!source) return false;
  previewImage.value = source;
  return true;
}
function onMarkdownImageKeydown(event: KeyboardEvent) {
  if (event.key !== "Enter" && event.key !== " ") return;
  if (previewMarkdownImage(event.target)) event.preventDefault();
}
// A link to a service of this conversation shows it in the right column (ui-details 54);
// with a modifier, or a button of the mouse's own, the browser does what it does.
function showService(event: MouseEvent): boolean {
  if (!services || typeof location === "undefined" || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.defaultPrevented) return false;
  const anchor = (event.target as Element | null)?.closest?.("a[href]");
  if (!(anchor instanceof HTMLAnchorElement) || !markdownRoot.value?.contains(anchor)) return false;
  const link = ownServiceLink(anchor.getAttribute("href") ?? "", location, services.sessionId.value);
  if (!link) return false;
  event.preventDefault();
  void services.handle.reveal(link.serviceId, link.sessionId);
  return true;
}
function onMarkdownClick(event: MouseEvent) {
  if (previewMarkdownImage(event.target)) {
    event.preventDefault();
    return;
  }
  if (showService(event)) return;
  if (props.documentLinks) {
    const link = (event.target as Element | null)?.closest?.("button[data-document-href]");
    if (link instanceof HTMLButtonElement && markdownRoot.value?.contains(link)) {
      event.preventDefault();
      emit("documentLink", link.dataset.documentHref || "");
      return;
    }
  }
  const button = (event.target as Element | null)?.closest?.("button[data-workspace-file]");
  if (!(button instanceof HTMLButtonElement) || button.disabled || !markdownRoot.value?.contains(button)) return;
  const current = fileScope();
  if (!current || button.dataset.fileConversation !== current.conversationId || button.dataset.fileCwd !== current.cwd) return;
  event.preventDefault();
  const target = workspaceFileTargetFromButtonData(button.dataset, current);
  if (!target) return;
  const opened = fileNavigation?.open(target, { conversationId: current.conversationId, cwd: current.cwd });
  if (opened) {
    button.disabled = true;
    button.setAttribute("aria-busy", "true");
    button.classList.add("is-resolving");
    const settled = () => {
      button.disabled = false;
      button.removeAttribute("aria-busy");
      button.classList.remove("is-resolving");
    };
    void opened.then(settled, settled);
  }
}

// The plan is computed once per source version and shared two ways: the
// renderer above consumes it to fold adjacent citations into one pill, and
// the interaction layer below reads it to number a group member's card page.
const citePlan = computed(() =>
  props.passive ? [] : planCitations(props.source, props.sources === undefined ? null : new Set(props.sources.map((s) => s.label))),
);
const citeNums = computed(() => {
  const m = new Map<string, number>();
  for (const item of citePlan.value) {
    if (item.num !== undefined && !m.has(item.label)) m.set(item.label, item.num);
  }
  return m;
});

// Whether KaTeX refuses a displayed formula. Not known while KaTeX is on its
// way: renderMath reads the engine, so the segments are worked out again once
// it is in. A verdict, once there is one, is the same every time.
const formulaVerdicts = new Map<string, boolean>();
function displayedFormulaFails(source: string): boolean {
  const known = formulaVerdicts.get(source);
  if (known !== undefined) return known;
  let fails = false;
  try {
    if (renderMath(source, true) === null) return false;
  } catch {
    fails = true;
  }
  if (formulaVerdicts.size >= 200) formulaVerdicts.clear();
  formulaVerdicts.set(source, fails);
  return fails;
}

/** A closing fence as markdown-it reads one: at most three spaces in, a run of one marker, then blanks. */
const CLOSING_FENCE = /^ {0,3}(`+|~+)[ \t]*$/;

/**
 * Whether a top-level fence was closed. markdown-it carries a fence that is
 * never closed on to the end of the text, so an answer stopped inside a block
 * — by the person, or by the model's room to write running out — ends in a
 * block that is only a part of one. Its token's map ends after its closing
 * line when it has one, and at the text's end when it has not: the line
 * before the end is read the way markdown-it reads a closing fence — a longer
 * fence, trailing blanks and CRLF line ends count, a shorter fence, the other
 * marker or four spaces in do not. lines are the text's, split as markdown-it
 * splits it.
 */
function fenceClosed(token: Token, lines: () => string[]): boolean {
  const [start, end] = token.map ?? [0, 0];
  if (end - 1 <= start) return false;
  const closing = CLOSING_FENCE.exec(lines()[end - 1] ?? "");
  return !!closing && closing[1]![0] === token.markup[0] && closing[1]!.length >= token.markup.length;
}

// An old answer may have returned the whole document as code. Leave examples,
// incomplete fences, passive material and text still being written as code only.
function canPreviewDocument(segment: Segment) {
  return props.fileLinks && !props.passive && !props.streaming && !segment.cut
    && /^(?:html|htm|html5)$/.test(segment.lang)
    && /^\s*(?:<!doctype\s+html\b[^>]*>\s*)?<html(?:\s[^>]*)?>[\s\S]*<\/html>\s*$/i.test(segment.source);
}

const segments = computed<Segment[]>(() => {
  // Fresh per render, shared by every segment's render call below: an answer
  // is append-only while streaming, so a chip's number is stable across the
  // batches that add text after it.
  const environment: CiteEnv = {
    citeProvided: props.sources !== undefined,
    citeSources: new Map((props.sources ?? []).map((s) => [s.label, s])),
    citeNums: new Map(citeNums.value),
    citePlan: citePlan.value,
    citeCursor: 0,
    citeAnchorIndex: 0,
    citeStack: [],
    citePending: false,
    [workspaceFileRenderScope]: fileScope(),
  };
  const tokens = md.parse(props.source, environment);
  const out: Segment[] = [];
  let pending: Token[] = [];

  // Every table, nested ones too, has its numeric columns marked so they are
  // set flush right (ui-details 06). The marks are classes on the cell tokens;
  // the renderer below writes them out.
  const tables = new Map<number, ReturnType<typeof tableSpan>>();
  tokens.forEach((token, index) => {
    if (token.type !== "table_open") return;
    const span = tableSpan(tokens as unknown as TableToken[], index);
    if (!span) return;
    markNumericColumns(tokens as unknown as TableToken[], index, span);
    tables.set(index, span);
  });
  if (props.streaming && !props.passive) markStreamTail(tokens, tables);
  if (props.headingBase !== undefined) {
    // The answer's own top level lands on the base: most answers start at
    // "##", and moving every heading by a fixed two put an h4 straight under
    // the turn's h2, a level a screen reader's outline skipped (walkthrough #33).
    const written = tokens.filter((token) => token.type === "heading_open").map((token) => Number(token.tag.slice(1)));
    const top = written.length ? Math.min(...written) : 1;
    const shift = Math.max(0, Math.min(5, props.headingBase - top));
    for (const token of tokens) {
      if (token.type !== "heading_open" && token.type !== "heading_close") continue;
      const written = Number(token.tag.slice(1));
      if (token.type === "heading_open") token.attrJoin("class", `md-h${written}`);
      token.tag = `h${Math.min(6, written + shift)}`;
    }
  }
  else arrivals.reset(props.source.length);

  // Ids name the line a segment starts on, so a growing answer keeps the same
  // component instances: appending text does not rename the segments that
  // precede it, which is what lets a rendered diagram survive the next
  // streamed batch. Nor does a render that splits the prose ahead of a block:
  // a displayed formula is lifted out of it only once KaTeX is in, and the
  // blocks after it keep their names. A token without a line (none of the
  // top-level ones markdown-it makes) is named by its place.
  const named = new Set<string>();
  const idOf = (token: Token | undefined) => {
    let id = token?.map ? `l${token.map[0]}` : `p${out.length}`;
    while (named.has(id)) id += "'";
    named.add(id);
    return id;
  };
  let lines: string[] | undefined;
  const sourceLines = () => (lines ??= props.source.split(/\r\n?|\n/));
  const flush = () => {
    if (pending.length === 0) return;
    out.push({
      id: idOf(pending.find((token) => token.map)),
      kind: "html",
      html: md.renderer.render(pending, md.options, environment),
      source: "",
      lang: "",
    });
    pending = [];
  };

  for (let index = 0; index < tokens.length; index += 1) {
    const token = tokens[index]!;
    // A table at the top level gets the content-block frame, like a code
    // block: it is lifted out of the prose with its rows as text for the
    // header and the copy button. Its cells are rendered here, in order, so
    // a citation inside one takes its place in the answer's numbering.
    // Saved materials (passive) keep it as a plain table in the prose.
    const span = token.level === 0 && !props.passive ? tables.get(index) : undefined;
    if (span) {
      flush();
      out.push({
        id: idOf(token),
        kind: "md-table",
        html: md.renderer.render(tokens.slice(index, span.end + 1), md.options, environment),
        source: "",
        lang: "",
        header: span.header,
        rows: span.rows,
      });
      index = span.end;
      continue;
    }
    // A displayed formula KaTeX refuses, in an answer whose blocks can be
    // written again, is lifted out of the prose like a ```math block, to be
    // mended or written again as one (MathBlock). Anywhere else it stays in
    // the prose, shown as its source, as it always has.
    if (token.type === "math_block" && token.level === 0 && repairConversation.value && displayedFormulaFails(token.content)) {
      flush();
      out.push({ id: idOf(token), kind: "math", html: "", source: token.content, lang: "math" });
      continue;
    }
    // Nested fences (inside a list item or quote) keep markdown-it's own
    // <pre><code>: pulling them out of the segment would drop their container.
    if (token.type !== "fence" || token.level !== 0) {
      pending.push(token);
      continue;
    }
    flush();
    // A fence whose opening line is still being written ("```mer") would
    // show for a moment as a code block named "mer"; it waits for its name.
    if (props.streaming && index === tokens.length - 1 && !token.content && /^\s*(`{3,}|~{3,})[^\n]*$/.test(props.source.slice(props.source.lastIndexOf("\n") + 1))) continue;
    const lang = token.info.trim().split(/\s+/, 1)[0]?.toLowerCase() ?? "";
    let kind: Segment["kind"] = "code";
    if (!props.passive) {
      if (lang === "mermaid") kind = "mermaid";
      else if (lang === "echarts") kind = "echarts";
      else if (lang === "math") kind = "math";
      else if (lang === "csv" || lang === "table" || lang === "json-table") kind = "table";
      else if (lang === "html-preview") kind = "html-preview";
      else if (lang === "web-preview") kind = "web-preview";
    }
    out.push({
      id: idOf(token),
      kind,
      html: "",
      source: token.content.replace(/\n$/, ""),
      lang,
      cut: !fenceClosed(token, sourceLines),
    });
  }
  flush();
  return out;
});

// The popover owns transient interaction state; Markdown updates only replace
// its anchor, which is re-resolved by stable occurrence after each render.
const {
  bindRoot, card, cardId, dismissCard, cancelHide, scheduleHide, onCardBlur,
  onLocate, canLocate, canOpenFile, onOpenFile, positionCard,
} = useCitePopover(props, citeNums);
function bindMarkdownRoot(element: unknown) {
  bindRoot(props.passive ? null : element);
  markdownRoot.value = element instanceof HTMLElement ? element : null;
}
useInlineCiteFavicons(markdownRoot, () => props.passive ? undefined : props.sources, segments);
// A diagram, chart, table or formula drawn after the stream settled grows the
// answer with no new data to make the conversation follow it.
useStayAtBottom(markdownRoot);

// The block still being written is the last one of a streaming answer. A
// chart, a diagram, a formula, a table or a page drawn from half its source
// would thrash between drawing and a parse error, and its source tells the
// reader nothing, so it holds its place in its frame with grey bars until it
// is complete; then it is drawn in place. A code block is the exception: its
// text is what the reader is waiting for, so it streams in its own frame.
const openId = computed(() => props.streaming && !props.passive ? segments.value[segments.value.length - 1]?.id : undefined);
function placeholderLabel(segment: Segment): string {
  switch (segment.kind) {
    case "mermaid": return gt(`contentBlock.diagram.${mermaidKind(segment.source)}`);
    case "echarts": return gt("contentBlock.chart");
    case "math": return gt("contentBlock.formula");
    case "html-preview":
    case "web-preview": return gt("contentBlock.page");
    default: return gt("contentBlock.table");
  }
}
</script>

<template>
  <div :ref="bindMarkdownRoot" class="markdown-view" @click="onMarkdownClick" @keydown="onMarkdownImageKeydown">
    <template v-for="segment in segments" :key="segment.id">
      <!-- html:false escapes source HTML; fences never reach this branch. -->
      <div v-if="segment.kind === 'html'" class="markdown-content" v-html="segment.html" />
      <BlockPlaceholder v-else-if="segment.id === openId && segment.kind !== 'code'" class="block" :label="placeholderLabel(segment)" />
      <!-- The cells are markdown-it output with html:false, like the prose. -->
      <MarkdownTable v-else-if="segment.kind === 'md-table'" class="block" :html="segment.html" :header="segment.header!" :rows="segment.rows!" />
      <!-- A block that does not draw may be written again once the whole
           answer is: settled says when, conversation under which; never
           one the answer stopped inside (cut). -->
      <MermaidDiagram v-else-if="segment.kind === 'mermaid'" class="block" :source="segment.source" :settled="!streaming" :conversation="repairConversation" :cut="segment.cut" />
      <EChartsDiagram v-else-if="segment.kind === 'echarts'" class="block" :source="segment.source" :settled="!streaming" :conversation="repairConversation" :cut="segment.cut" />
      <MathBlock v-else-if="segment.kind === 'math'" class="block" :source="segment.source" :settled="!streaming" :conversation="repairConversation" :cut="segment.cut" />
      <DataTable
        v-else-if="segment.kind === 'table'"
        class="block"
        :source="segment.source"
        :format="segment.lang === 'csv' ? 'csv' : 'json'"
        :settled="!streaming"
        :conversation="repairConversation"
        :cut="segment.cut"
      />
      <HTMLArtifact
        v-else-if="segment.kind === 'html-preview'"
        class="block"
        :source="segment.source"
        :scope="fileScope()"
      />
      <WebServiceArtifact
        v-else-if="segment.kind === 'web-preview'"
        class="block"
        :source="segment.source"
        :scope="webScope()"
      />
      <CodeBlock
        v-else
        class="block"
        :code="segment.source"
        :lang="segment.lang"
        :line-numbers="!passive"
        :uncollapsed="passive"
        :collapsed-height="420"
        :expanded-height="4000"
      >
        <template #actions>
          <HTMLCodeActions v-if="canPreviewDocument(segment)" :source="segment.source" />
        </template>
      </CodeBlock>
    </template>

    <CiteCard
      v-if="!passive && card"
      :id="cardId"
      :items="card.items"
      :left="card.left"
      :top="card.top"
      :above="card.above"
      :pinned="card.pinned"
      :can-open-file="canOpenFile"
      :can-locate="canLocate"
      @enter="cancelHide"
      @leave="scheduleHide"
      @blur="onCardBlur"
      @close="dismissCard"
      @locate="onLocate"
      @open-file="onOpenFile"
      @resize="positionCard"
    />
    <ElImageViewer
      v-if="previewImage"
      :url-list="[previewImage]"
      :infinite="false"
      hide-on-click-modal
      teleported
      @close="previewImage = ''"
    />
  </div>
</template>

<style scoped lang="scss">
/* Streaming (ui-details 14): the newest text fades in, and a dot that
   breathes sits after the last word while the answer is being written. */
@keyframes pg-fresh {
  from { opacity: 0.25; }
  to { opacity: 1; }
}
:deep(.pg-fresh) {
  animation: pg-fresh var(--pg-dur-fast) var(--pg-ease) both;
}
/* The same 8px dot the status line wears, six after the last word. */
:deep(.pg-stream-dot) {
  display: inline-block;
  width: 8px;
  height: 8px;
  margin-left: 6px;
  border-radius: 50%;
  background: var(--el-color-primary);
  vertical-align: 1px;
  animation: var(--pg-breathe);
}

/* A citation is a small number after the claim it supports (ui-details 19):
   18 high, the figure at 12 on the light fill, dark while it is pointed at
   or its card is open. The hit area reaches a little past the tag without
   covering the line above or below. */
:deep(.cite) {
  display: inline-flex;
  margin-left: 3px;
  vertical-align: 2px;
  line-height: 1.125rem;
  white-space: nowrap;
}
:deep(.cite a) {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  font-weight: 500;
  line-height: 1.125rem;
  font-variant-numeric: tabular-nums;
  text-decoration: none;
  cursor: pointer;
  transition: background-color var(--pg-transition), color var(--pg-transition);

  &::after {
    content: "";
    position: absolute;
    inset: -5px -2px;
  }

  &:hover,
  &[aria-expanded="true"] {
    background: var(--pg-solid);
    color: var(--pg-on-solid);
    transition-duration: 0s;
  }
}
:deep(.cite-unavailable a) {
  color: var(--el-text-color-secondary);
}
:deep(.markdown-document-link) {
  display: inline;
  padding: 0;
  border: 0;
  background: none;
  color: var(--pg-link-color, var(--el-color-primary-dark-2));
  font: inherit;
  text-align: inherit;
  text-decoration: underline;
  text-underline-offset: 2px;
  cursor: pointer;
  &:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
}
/* A code block, table or diagram between paragraphs: twelve either side, and
   never wider than the reading column — each scrolls inside its own frame. */
.markdown-view > .block {
  min-width: 0;
  max-width: 100%;
  /* Twelve above a frame, sixteen under it (board 04): a frame ends on a hard
     edge, and the text after it needs a little more room than the text before. */
  margin: 12px 0 16px;
}
/* A frame straight under a heading sits eight below it, as a paragraph does. */
.markdown-view > :deep(.markdown-content:has(> :is(h1, h2, h3, h4, h5, h6):last-child)) + .block {
  margin-top: 0;
}

:deep(.workspace-file-link) {
  /* A file the answer names reads as the inline code it is (board 04): the
     same tile in the text's own ink. It opens the file, and says so with an
     underline on hover and focus, not with a link's colour or an icon. */
  display: inline;
  padding: 1px 5px;
  border: 0;
  border-radius: 4px;
  background: var(--el-fill-color-light);
  color: inherit;
  font: inherit;
  font-family: var(--pg-mono);
  font-size: 0.875em;
  /* A button is laid out as a box: kept shorter than the line, so a sentence
     with a file in it is no taller than one without. */
  line-height: 1.3;
  vertical-align: baseline;
  cursor: pointer;
  text-align: left;
  overflow-wrap: anywhere;

  &:hover {
    text-decoration: underline;
    text-underline-offset: 2px;
  }
  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 2px;
  }
  &.is-resolving {
    cursor: progress;
    opacity: 0.7;
  }
}
/* Written as a link, it is a link. */
:deep(.workspace-file-link[data-file-form="link"]) {
  padding: 0;
  border-radius: 2px;
  background: none;
  color: var(--pg-link-color, var(--el-color-primary-dark-2));
  font-family: inherit;
  font-size: inherit;
  line-height: inherit;
  text-decoration: underline;
  text-underline-offset: 2px;
}
:deep(.workspace-file-link > .workspace-file-icon) { display: none; }
:deep(.workspace-file-icon) { width: 1em; height: 1em; flex: 0 0 auto; }
:deep(.workspace-file-card) {
  display: flex;
  align-items: center;
  gap: 12px;
  width: min(100%, 520px);
  margin: 0.75em 0;
  padding: 13px 14px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: border-color var(--pg-dur-fast) var(--pg-ease), background var(--pg-dur-fast) var(--pg-ease), box-shadow var(--pg-dur-fast) var(--pg-ease);
}
:deep(.workspace-file-card:hover) {
  border-color: var(--el-color-primary);
  background: var(--pg-accent-wash);
  box-shadow: var(--el-box-shadow-lighter);
}
:deep(.workspace-file-card:focus-visible) { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
:deep(.workspace-file-card.is-resolving) { cursor: progress; opacity: 0.7; }
:deep(.workspace-file-card > .workspace-file-icon) { width: 28px; height: 28px; flex: 0 0 auto; color: var(--pg-accent-text); }
:deep(.workspace-file-card-text) { display: flex; flex: 1; flex-direction: column; gap: 3px; min-width: 0; }
:deep(.workspace-file-card-text strong) { font-size: 0.8125rem; font-weight: 600; line-height: 1.45; overflow-wrap: anywhere; }
:deep(.workspace-file-card-kind) { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); }
:deep(.workspace-file-card-action) { flex: 0 0 auto; margin-left: auto; color: var(--pg-accent-text); font-size: 0.75rem; white-space: nowrap; }

:deep(.markdown-content) {
  .markdown-image {
    max-width: 100%;
    max-height: 560px;
    object-fit: contain;
    border-radius: var(--pg-radius-control);
    cursor: zoom-in;
    &:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
  }
  h1, h2, h3, h4, h5, h6 { scroll-margin-top: 24px; }
  /* The link to a heading: shown when the heading is pointed at or the link is
     focused. An inline box with a line-height of its own and padding takes no
     room in the line — the heading stays 30 or 26 high — yet is about 24 by 26
     to hit (it was 8 by 15). */
  .heading-anchor {
    /* At least 24 across and high, the smallest thing to press (ui-details
       45): the glyph is small, the box around it is not. */
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: 24px;
    min-height: 24px;
    box-sizing: border-box;
    vertical-align: middle;
    padding: 6px 8px;
    color: var(--pg-accent-text);
    font-size: 0.72em;
    font-weight: 400;
    line-height: 1;
    opacity: 0;
    text-decoration: none;
    transition: opacity var(--pg-transition);
  }
  h1:hover .heading-anchor, h2:hover .heading-anchor, h3:hover .heading-anchor,
  h4:hover .heading-anchor, h5:hover .heading-anchor, h6:hover .heading-anchor,
  .heading-anchor:focus-visible { opacity: 1; }
  .markdown-toc {
    margin: 1em 0;
    padding: 14px 18px;
    border: 1px solid var(--el-border-color-lighter);
    border-radius: var(--pg-radius-card);
    background: var(--el-fill-color-lighter);
  }
  .markdown-toc > strong { display: block; margin-bottom: 7px; font-size: 0.75rem; }
  .markdown-toc ol { margin: 0; padding: 0; list-style: none; }
  .markdown-toc li { margin: 4px 0; line-height: 1.55; }
  .markdown-toc a { color: var(--el-text-color-regular); text-decoration: none; }
  .markdown-toc a:hover { color: var(--pg-accent-text); text-decoration: underline; text-underline-offset: 3px; }
  .markdown-toc .toc-level-3 { padding-left: 1.25em; }
  .markdown-toc .toc-level-4 { padding-left: 2.5em; font-size: 0.92em; }
  .task-list-item { list-style: none; }
  .task-list-checkbox {
    width: 1em;
    height: 1em;
    margin: 0 0.45em 0 0;
    accent-color: var(--el-color-primary);
    vertical-align: -0.12em;
  }
  .task-list-item:has(.task-list-checkbox:checked) > p { color: var(--el-text-color-secondary); }
  .callout {
    margin: 1em 0;
    padding: 10px 14px;
    border: 1px solid var(--callout-line);
    border-radius: var(--pg-radius-card);
    background: var(--callout-fill);
    color: var(--el-text-color-primary);
  }
  .callout > :first-child { margin-top: 0; }
  .callout > :last-child { margin-bottom: 0; }
  .callout-label {
    color: var(--callout-ink);
    font-weight: 600;
    margin-right: 0.4em;
    white-space: nowrap;
  }
  .callout-icon {
    display: inline-block;
    width: 1em;
    height: 1em;
    margin-right: 0.3em;
    vertical-align: -0.14em;
  }
  .callout-note {
    --callout-fill: var(--el-fill-color-lighter);
    --callout-line: var(--el-border-color-lighter);
    --callout-ink: var(--el-text-color-regular);
  }
  .callout-tip {
    --callout-fill: color-mix(in srgb, var(--el-color-success) 7%, var(--el-bg-color));
    --callout-line: color-mix(in srgb, var(--el-color-success) 24%, var(--el-bg-color));
    --callout-ink: var(--pg-success-text);
  }
  .callout-important {
    --callout-fill: color-mix(in srgb, var(--el-color-primary) 7%, var(--el-bg-color));
    --callout-line: color-mix(in srgb, var(--el-color-primary) 24%, var(--el-bg-color));
    --callout-ink: var(--pg-accent-text);
  }
  .callout-warning {
    --callout-fill: color-mix(in srgb, var(--el-color-warning) 7%, var(--el-bg-color));
    --callout-line: color-mix(in srgb, var(--el-color-warning) 24%, var(--el-bg-color));
    --callout-ink: var(--pg-warning-text);
  }
  .callout-caution {
    --callout-fill: color-mix(in srgb, var(--el-color-danger) 7%, var(--el-bg-color));
    --callout-line: color-mix(in srgb, var(--el-color-danger) 24%, var(--el-bg-color));
    --callout-ink: var(--pg-danger-text);
  }
  .markdown-details {
    margin: 1em 0;
    overflow: hidden;
    border: 1px solid var(--el-border-color-lighter);
    border-radius: var(--pg-radius-control);
    background: var(--el-bg-color);
  }
  .markdown-details > summary {
    padding: 10px 14px;
    background: var(--el-fill-color-lighter);
    color: var(--el-text-color-regular);
    cursor: pointer;
    font-weight: 550;
    user-select: none;
  }
  .markdown-details > summary:hover { color: var(--pg-accent-text); }
  .markdown-details > summary:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
  .markdown-details[open] > summary { border-bottom: 1px solid var(--el-border-color-lighter); }
  .markdown-details > :not(summary) { margin-left: 14px; margin-right: 14px; }
  .markdown-details > :last-child { margin-bottom: 14px; }
  .footnote-ref { margin-left: 0.12em; font-size: 0.78em; }
  .footnote-ref a { color: var(--pg-accent-text); text-decoration: none; }
  .footnotes { margin-top: 2em; color: var(--el-text-color-secondary); font-size: 0.75rem; }
  .footnotes hr { border: 0; border-top: 1px solid var(--el-border-color-lighter); }
  .footnotes ol { padding-left: 1.8em; }
  .footnotes li { margin: 6px 0; padding-left: 3px; overflow-wrap: anywhere; }
  .footnotes li:target { border-radius: var(--pg-radius-tag); background: var(--pg-accent-wash); }
  .footnote-backref { margin-left: 5px; color: var(--pg-accent-text); text-decoration: none; }
  .math-block { overflow-x: auto; padding: 10px 4px; }
  /* The formula's source, for the moment before KaTeX arrives. */
  .math-block-pending { white-space: pre-wrap; text-align: center; }
  .math-block-error { color: var(--pg-warning-text); white-space: pre-wrap; }
  .math-inline-error { color: var(--pg-warning-text); }
}
</style>
