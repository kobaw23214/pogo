import type { MCPElicitation, McpInputField, PendingUserInput } from "@/api/types";
import { getLocale } from "@/i18n";

// An MCP server's form or link on the question card (ElicitationCard.vue,
// web/mcp_elicit.go): what the card starts with, what it checks before
// sending, how it sends the values, and what it says about a link before the
// person opens it. The server checks every value again; this is so the
// person learns what is wrong where they typed it, not from a refusal.

/** Host-mediated forms bypass the model question and draft flow. */
export function isElicitRequest(request: PendingUserInput | null | undefined): request is PendingUserInput & { source: NonNullable<PendingUserInput["source"]> } {
  return request?.source?.kind === "mcp" || request?.source?.kind === "dsh";
}

/** A field's value while it is being filled in: text for most, a list for several choices. */
export type ElicitValue = string | string[];
export type ElicitDraft = Record<string, ElicitValue>;

/** The card's first draft: each field's default, or empty. */
export function initialElicitDraft(fields: McpInputField[]): ElicitDraft {
  const draft: ElicitDraft = {};
  for (const f of fields) {
    const d = f.default;
    if (f.kind === "choices") draft[f.name] = Array.isArray(d) ? [...d] : [];
    else if (f.kind === "boolean") draft[f.name] = typeof d === "boolean" ? String(d) : "";
    else if (f.kind === "number" || f.kind === "integer") draft[f.name] = typeof d === "number" ? String(d) : "";
    else if (f.format === "date-time" && typeof d === "string") draft[f.name] = isoToLocalInput(d);
    else draft[f.name] = typeof d === "string" ? d : "";
  }
  return draft;
}

/** What is wrong with a field: a message key under mcpElicit, and its number. */
export interface ElicitProblem { key: string; n?: number }

const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

/** The problems of a draft, by field name; empty when it can be sent. */
export function checkElicitDraft(fields: McpInputField[], draft: ElicitDraft): Record<string, ElicitProblem> {
  const problems: Record<string, ElicitProblem> = {};
  for (const f of fields) {
    const value = draft[f.name];
    if (f.kind === "choices") {
      const picked = Array.isArray(value) ? value : [];
      if (!picked.length) {
        if (f.required) problems[f.name] = { key: "errRequired" };
        continue;
      }
      if (f.min_items != null && picked.length < f.min_items) problems[f.name] = { key: "errFewItems", n: f.min_items };
      else if (f.max_items != null && picked.length > f.max_items) problems[f.name] = { key: "errManyItems", n: f.max_items };
      continue;
    }
    const text = typeof value === "string" ? value.trim() : "";
    if (!text) {
      if (f.required) problems[f.name] = { key: "errRequired" };
      continue;
    }
    if (f.kind === "number" || f.kind === "integer") {
      const n = Number(text);
      if (!Number.isFinite(n)) problems[f.name] = { key: "errNumber" };
      else if (f.kind === "integer" && !Number.isInteger(n)) problems[f.name] = { key: "errInteger" };
      else if (f.minimum != null && n < f.minimum) problems[f.name] = { key: "errMin", n: f.minimum };
      else if (f.maximum != null && n > f.maximum) problems[f.name] = { key: "errMax", n: f.maximum };
      continue;
    }
    if (f.kind !== "text") continue;
    const length = [...text].length;
    if (f.min_length != null && length < f.min_length) problems[f.name] = { key: "errTooShort", n: f.min_length };
    else if (f.max_length != null && length > f.max_length) problems[f.name] = { key: "errTooLong", n: f.max_length };
    else if (f.format === "email" && !EMAIL.test(text)) problems[f.name] = { key: "errEmail" };
    else if (f.format === "uri" && !isAbsoluteUrl(text)) problems[f.name] = { key: "errUrl" };
    else if (f.format === "date" && !/^\d{4}-\d{2}-\d{2}$/.test(text)) problems[f.name] = { key: "errDate" };
    else if (f.format === "date-time" && Number.isNaN(new Date(text).getTime())) problems[f.name] = { key: "errDate" };
  }
  return problems;
}

function isAbsoluteUrl(text: string): boolean {
  try {
    const u = new URL(text);
    return !!u.protocol && (!!u.host || u.protocol === "mailto:" || u.protocol === "urn:");
  } catch {
    return false;
  }
}

/** The values as the server is sent them: text, one or several per field; empty fields left out. */
export function collectElicitAnswers(fields: McpInputField[], draft: ElicitDraft): Record<string, string[]> {
  const answers: Record<string, string[]> = {};
  for (const f of fields) {
    const value = draft[f.name];
    if (f.kind === "choices") {
      if (Array.isArray(value) && value.length) answers[f.name] = [...value];
      continue;
    }
    const text = typeof value === "string" ? value.trim() : "";
    if (!text) continue;
    answers[f.name] = [f.format === "date-time" ? localInputToIso(text) : text];
  }
  return answers;
}

const pad = (n: number) => String(n).padStart(2, "0");

/** An RFC 3339 time as a datetime-local input's value, in the browser's zone. */
export function isoToLocalInput(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** A datetime-local input's value as RFC 3339, with the browser's offset. */
export function localInputToIso(value: string): string {
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  const offset = -d.getTimezoneOffset();
  const sign = offset >= 0 ? "+" : "-";
  const abs = Math.abs(offset);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}${sign}${pad(Math.floor(abs / 60))}:${pad(abs % 60)}`;
}

/** What could make a link not what it looks like. */
export type LinkWarning = "punycode" | "ip" | "http" | "otherHost";

/**
 * A link, as the card shows it before anyone opens it: the whole address,
 * cut where its registrable domain is so that part can be drawn heavier, and
 * what about it deserves a second look.
 */
export interface LinkFacts { before: string; domain: string; after: string; host: string; warnings: LinkWarning[] }

const IPV4 = /^\d{1,3}(\.\d{1,3}){3}$/;

function isIp(hostname: string): boolean {
  return IPV4.test(hostname) || hostname.startsWith("[") || hostname.includes(":");
}

/** The part of a host name a person would recognize the site by. */
export function registrableDomain(hostname: string): string {
  const host = hostname.toLowerCase().replace(/\.$/, "");
  if (isIp(host) || host === "localhost") return host;
  const labels = host.split(".");
  if (labels.length <= 2) return host;
  const last = labels[labels.length - 1]!, second = labels[labels.length - 2]!;
  // co.uk, com.cn, org.au: a two-letter country under a short generic word.
  const take = last.length === 2 && second.length <= 3 ? 3 : 2;
  return labels.slice(-take).join(".");
}

export function linkFacts(url: string, serverHost?: string): LinkFacts {
  let parsed: URL | null = null;
  try {
    parsed = new URL(url);
  } catch {
    parsed = null;
  }
  if (!parsed) return { before: url, domain: "", after: "", host: "", warnings: [] };
  const hostname = parsed.hostname;
  const domain = registrableDomain(hostname);
  const warnings: LinkWarning[] = [];
  if (hostname.split(".").some(label => label.startsWith("xn--"))) warnings.push("punycode");
  if (isIp(hostname)) warnings.push("ip");
  if (parsed.protocol === "http:") warnings.push("http");
  if (serverHost) {
    const serverName = serverHost.replace(/:\d+$/, "").replace(/^\[|\]$/g, "");
    if (registrableDomain(serverName) !== domain) warnings.push("otherHost");
  }
  // Cut the address where the domain sits in the host, so it can be drawn heavier.
  const at = url.toLowerCase().indexOf(domain, url.indexOf("//") + 2);
  if (!domain || at < 0) return { before: url, domain: "", after: "", host: parsed.host, warnings };
  return { before: url.slice(0, at), domain: url.slice(at, at + domain.length), after: url.slice(at + domain.length), host: parsed.host, warnings };
}

type Translate = (key: string, named?: Record<string, unknown>) => string;

const OUTCOMES: Record<MCPElicitation["outcome"], string> = {
  accepted: "outcomeAccepted", declined: "outcomeDeclined", cancelled: "outcomeCancelled", timed_out: "outcomeTimedOut",
  refused_secret: "outcomeRefusedSecret", no_one: "outcomeNoOne", invalid: "outcomeInvalid", shared: "outcomeCancelled",
};

/** The line a call's card keeps about one request: who asked, for what, and how it ended. */
export function elicitationLine(e: MCPElicitation, server: string, t: Translate): string {
  if (e.outcome === "shared") return t(e.mode === "url" ? "mcpElicit.noteSharedLink" : "mcpElicit.noteSharedForm", { server });
  const outcomeKey = e.mode === "url" && e.outcome === "accepted" ? "outcomeAcceptedLink" : OUTCOMES[e.outcome] ?? "outcomeCancelled";
  const outcome = t(`mcpElicit.${outcomeKey}`);
  if (e.mode === "url") return t("mcpElicit.noteLink", { server, host: e.host ?? "", outcome });
  if (e.fields?.length) {
    let fields = e.fields.join(", ");
    try {
      fields = new Intl.ListFormat(getLocale(), { style: "long", type: "conjunction" }).format(e.fields);
    } catch {
      // A browser without ListFormat keeps the commas.
    }
    return t("mcpElicit.noteFormFields", { server, fields, outcome });
  }
  return t("mcpElicit.noteForm", { server, outcome });
}
