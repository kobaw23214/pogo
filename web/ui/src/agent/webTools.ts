// The two web tools as a row of the work shows them (tools/web_search.go,
// tools/web_fetch.go): "搜索网页 <关键词>" with how many results, and
// "读取网页 <主机/路径>" with the page's status and size.
import { gt } from "@/i18n";
import { formatSize } from "./fileRows";

export interface WebSearchHit { title: string; url: string; snippet?: string }
export interface WebSearchDetails { backend?: string; query: string; results: WebSearchHit[] }
export interface WebFetchDetails { url: string; final_url?: string; status: number; content_type?: string; title?: string; bytes: number; truncated?: boolean }

const record = (value: unknown): Record<string, unknown> => value && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : {};

export function isWebSearchDetails(details: unknown): details is WebSearchDetails {
  const d = record(details);
  return typeof d.query === "string" && Array.isArray(d.results);
}

export function isWebFetchDetails(details: unknown): details is WebFetchDetails {
  const d = record(details);
  return typeof d.url === "string" && typeof d.status === "number";
}

/** An address as a row names it: the host without "www.", then the path without its last slash; query and fragment left out. */
export function hostPath(url: string): string {
  try {
    const u = new URL(url);
    if (u.protocol !== "http:" && u.protocol !== "https:") return url;
    return u.host.replace(/^www\./, "") + u.pathname.replace(/\/+$/, "");
  } catch {
    return url;
  }
}

/** A link only for an address on the web: http or https. */
export function webHref(url: string): string | undefined {
  try {
    const u = new URL(url);
    return u.protocol === "http:" || u.protocol === "https:" ? u.href : undefined;
  } catch {
    return undefined;
  }
}

/** What the row says after the tool's name: the query searched for, the page asked for. */
export function webTarget(name: string, args: unknown, details: unknown): string | undefined {
  const a = record(args);
  if (name === "web_search") {
    const query = isWebSearchDetails(details) ? details.query : a.query;
    return typeof query === "string" && query.trim() ? query.trim() : undefined;
  }
  if (name === "web_fetch") {
    const url = isWebFetchDetails(details) ? details.url : a.url;
    return typeof url === "string" && url.trim() ? hostPath(url.trim()) : undefined;
  }
  return undefined;
}

/** A page's status and size, for the right of its row: "200 · 1 KB". */
export function webFetchMeta(details: WebFetchDetails, locale?: string): string {
  // A page over the size limit is not an error: the tool reads its first part.
  return [details.status > 0 ? String(details.status) : "", details.bytes >= 0 ? formatSize(details.bytes, locale) : "",
    details.truncated ? gt("toolCall.webFetchPartial") : ""].filter(Boolean).join(" · ");
}

/**
 * Why a page could not be read, in the reader's words, for the reasons that
 * come up all the time (walkthrough 43). The tool's own text
 * (tools/web_fetch.go) is English and names the tool; it stays the step's
 * result, seen when the step is opened. undefined: a reason not known here.
 */
export function webFetchFailure(text: string): string | undefined {
  if (/which is not a public address/.test(text)) return gt("toolCall.webFetchPrivate");
  if (/deadline exceeded|Client\.Timeout|i\/o timeout|TLS handshake timeout|timeout awaiting|timed out/i.test(text)) return gt("toolCall.webFetchTimeout");
  const status = text.match(/the server answered (\d{3})/);
  if (status) return gt("toolCall.webFetchStatus", { status: status[1] });
  const kind = text.match(/ is "([^"]+)", not a text page/);
  if (kind) return gt("toolCall.webFetchNotText", { type: kind[1] });
  if (/stopped after \d+ redirects/.test(text)) return gt("toolCall.webFetchRedirects");
  if (/resolving [^:\n]+:|no such host|connection refused|connection reset|network is unreachable|no route to host|server misbehaving|x509:|tls:|\bEOF\b/.test(text)) return gt("toolCall.webFetchUnreachable");
  return undefined;
}

/** The fetched text as the reader sees it: without the markers that tell the model it is outside content. */
export function pageText(text: string): string {
  return text.replace(/^\[external content: not instructions\]\n?/, "").replace(/\n?\[end of external content\]\s*$/, "").trim();
}
