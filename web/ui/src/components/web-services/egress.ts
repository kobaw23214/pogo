import type { EgressApproval, EgressLogEntry, EgressMode, EgressProblem } from "@/api/webEgress";

// What a service may reach outside the platform, as the pages say it
// (docs/design/web-services-egress.md §5): its own page's part of 配置, the
// dialog an administrator approves in, and the card on the settings page.
// The words are 连到外面 (ui-details 56): the pages never say 出站 or 白名单.

/**
 * What it may reach, as one line says it. open: anywhere, the internet and local networks alike (since 2026-12-12).
 * hostOnly: a list of no address, only ports of this machine. switchedOff: approved, but the administrator's main
 * switch is off.
 */
export type ReachKey = "none" | "list" | "hostOnly" | "open" | "switchedOff";
export interface Reach { key: ReachKey; n: number }

/**
 * What an approval lets a service reach while the main switch is as it is. An open approval from before
 * 2026-12-12 may still carry a list of local addresses: it adds nothing now, and is not counted. The ports of this
 * machine are said apart (hostPortsOf).
 */
export function reachOf(approved: Pick<EgressApproval, "mode" | "entries" | "host_ports"> | null, enabled: boolean): Reach {
  if (!approved) return { key: "none", n: 0 };
  if (!enabled) return { key: "switchedOff", n: 0 };
  if (approved.mode === "open") return { key: "open", n: 0 };
  if (!approved.entries.length && approved.host_ports?.length) return { key: "hostOnly", n: approved.host_ports.length };
  return { key: "list", n: approved.entries.length };
}

/**
 * The ports of this machine that an approval lets a service reach while the main switch is as it is, in order: a
 * program on this machine listening on one of them is open to the service, whichever program that is (the user's
 * request of 2026-12-12). None without an approval, or with the switch off.
 */
export function hostPortsOf(approved: Pick<EgressApproval, "host_ports"> | null, enabled: boolean): number[] {
  if (!approved || !enabled) return [];
  return [...(approved.host_ports ?? [])].sort((a, b) => a - b);
}

/** The ports of this machine that no service ever reaches, whatever is approved (webegress/host.go). */
export const PLATFORM_PORTS = [19770, 19771, 2375, 2376] as const;

/** Where a request of the manifest stands: covered by the approval, waiting for an administrator, or written so that it cannot be read. */
export type RequestMark = "approved" | "pending" | "unreadable";
export function requestMarks(of: { requested: readonly string[]; unreadable: readonly string[]; pending: readonly string[] }): { text: string; mark: RequestMark }[] {
  return of.requested.map(text => ({ text, mark: of.unreadable.includes(text) ? "unreadable" : of.pending.includes(text) ? "pending" : "approved" }));
}

/** The requests that can be put on a list as they are. */
export const readableRequests = (requested: readonly string[], unreadable: readonly string[]) => requested.filter(text => !unreadable.includes(text) && !!text.trim());

/**
 * A sentence with names in it that are code, as its parts in the sentence's order: each stand-in of `marks`
 * (put in its place when the sentence was said) is the code it stands for. A language may name them in any order.
 */
export function codeParts(sentence: string, marks: Record<string, string>): { text: string; code: boolean }[] {
  const parts: { text: string; code: boolean }[] = [], stands = Object.keys(marks).filter(Boolean);
  let rest = sentence;
  while (rest) {
    let at = -1, which = "";
    for (const stand of stands) {
      const found = rest.indexOf(stand);
      if (found >= 0 && (at < 0 || found < at)) { at = found; which = stand; }
    }
    if (at < 0) { parts.push({ text: rest, code: false }); break; }
    if (at > 0) parts.push({ text: rest.slice(0, at), code: false });
    parts.push({ text: marks[which] ?? "", code: true });
    rest = rest.slice(at + which.length);
  }
  return parts;
}

/** The states in which a service runs, or is on its way to running (webservice/usage_history.go). */
const UP = ["ready", "degraded", "reconciling", "starting", "preparing", "restarting"];
/** A service in one of them can be restarted for what it reaches to change now. */
export const serviceUp = (state: string) => UP.includes(state);

// ── the list as it is typed ──────────────────────────────────────────────────

/** The entries of a list as typed, a line each, blank lines left out; and the line of the text each is on, from 1. */
export function entriesOf(text: string): { entries: string[]; lines: number[] } {
  const entries: string[] = [], lines: number[] = [];
  text.split("\n").forEach((line, index) => {
    const entry = line.trim();
    if (entry) { entries.push(entry); lines.push(index + 1); }
  });
  return { entries, lines };
}

/** Names are the same whatever their case. */
const sameKey = (entry: string) => entry.trim().toLowerCase();

/** The text with the requests not on it yet added under it, each once. */
export function withRequests(text: string, requests: readonly string[]): string {
  const have = new Set(entriesOf(text).entries.map(sameKey));
  const added: string[] = [];
  for (const request of requests) {
    const entry = request.trim();
    if (!entry || have.has(sameKey(entry))) continue;
    have.add(sameKey(entry));
    added.push(entry);
  }
  if (!added.length) return text;
  const kept = text.replace(/\s+$/, "");
  return (kept ? [kept, ...added] : added).join("\n");
}

/** A refused line where it is in the text: `line` 0 is the list as a whole. `text` is what the line said when it was sent. */
export interface LineProblem { key: string; line: number; text: string; code: string; message: string; suggestion: string }

/** The server counts the entries it was sent; the page shows the line of the text each came from. */
export function problemsOnLines(problems: readonly EgressProblem[], sent: { entries: readonly string[]; lines: readonly number[] }): LineProblem[] {
  return problems.map((problem, index) => {
    const at = problem.line > 0 ? sent.lines[problem.line - 1] ?? 0 : 0;
    return {
      key: `${index}:${problem.line}:${problem.code}`, line: at, text: at ? sent.entries[problem.line - 1] ?? problem.text ?? "" : "",
      code: problem.code, message: problem.message, suggestion: problem.suggestion?.trim() ?? "",
    };
  });
}

/**
 * Those that are still about the text: once a refused line is changed, what was said of it no
 * longer holds; what was said of the list as a whole holds while nothing of it is changed.
 */
export function problemsStill(problems: readonly LineProblem[], text: string, unchanged: boolean): LineProblem[] {
  const lines = text.split("\n");
  return problems.filter(problem => problem.line ? lines[problem.line - 1]?.trim() === problem.text : unchanged);
}

/** The text with line `line` (from 1) written as `replacement`. */
export function replaceLine(text: string, line: number, replacement: string): string {
  const lines = text.split("\n");
  if (line < 1 || line > lines.length) return text;
  lines[line - 1] = replacement;
  return lines.join("\n");
}

/** Where line `line` (from 1) starts and ends in the text, for a selection; the end of the text for line 0. */
export function lineRange(text: string, line: number): [number, number] {
  const lines = text.split("\n");
  if (line < 1 || line > lines.length) return [text.length, text.length];
  const start = lines.slice(0, line - 1).reduce((sum, one) => sum + one.length + 1, 0);
  return [start, start + lines[line - 1]!.length];
}

/** The service the dialog decides for: what its page or the settings' card knows of it. */
export interface EgressTarget {
  service_id: string;
  name: string;
  /** It runs now, so a restart puts what is saved into use at once. */
  running: boolean;
  requested: readonly string[];
  unreadable: readonly string[];
  approved: EgressApproval | null;
}

/**
 * What a dialog starts from: the approval as it is, or, where there is none, the requests that can be read, on a list;
 * and the ports of this machine, a line each, none where nothing is approved.
 */
export function draftOf(approved: Pick<EgressApproval, "mode" | "entries" | "host_ports"> | null, requests: readonly string[]): { mode: "off" | EgressMode; text: string; ports: string } {
  if (approved) return { mode: approved.mode, text: approved.entries.join("\n"), ports: [...(approved.host_ports ?? [])].sort((a, b) => a - b).join("\n") };
  return { mode: "list", text: requests.join("\n"), ports: "" };
}

/** The problems a refusal names for the ports of this machine, or for the list (and the whole), apart. */
export const HOST_PORTS_FIELD = "host_ports";
export function problemsFor(problems: readonly EgressProblem[], field: "list" | "host_ports"): EgressProblem[] {
  return problems.filter(problem => (problem.field === HOST_PORTS_FIELD) === (field === HOST_PORTS_FIELD));
}

// ── what was logged ──────────────────────────────────────────────────────────

/** Why a line was turned away (webegress/api.go); another reason is shown as it came. */
export const LOG_REASONS = ["nowhere", "host_port", "platform_port", "inside", "not_listed", "name_not_listed", "sni", "no_address", "unknown_source", "limit"] as const;
/** Why a line that was allowed did not get through: the other end did not take it, or the name was not found. It was not turned away. */
export const NOT_THROUGH = ["unreachable", "resolve_failed"] as const;

/**
 * How a line went: through; still going (a connection kept open, which in a later minute only moved bytes,
 * logged with a count of 0); allowed but not through; or turned away, and why.
 */
export type LogResult = { kind: "allowed" } | { kind: "ongoing" } | { kind: "notThrough"; reason: (typeof NOT_THROUGH)[number] } | { kind: "denied"; reason: string };
export function logResult(entry: EgressLogEntry): LogResult {
  if (!entry.allowed) return { kind: "denied", reason: entry.reason ?? "" };
  const failed = NOT_THROUGH.find(reason => reason === entry.reason);
  if (failed) return { kind: "notThrough", reason: failed };
  return { kind: entry.count === 0 ? "ongoing" : "allowed" };
}

/** Where a line went: the name, where there is one, and the address with its port. */
export function logTarget(entry: EgressLogEntry): { name: string; address: string } {
  const address = entry.address ? (entry.port ? `${entry.address}:${entry.port}` : entry.address) : "";
  return { name: entry.name ?? "", address };
}

/** The colour a line is said in: only what was turned away is red; allowed but not through is amber. */
export function logTone(entry: EgressLogEntry): "ok" | "warn" | "bad" {
  const result = logResult(entry);
  return result.kind === "denied" ? "bad" : result.kind === "notThrough" ? "warn" : "ok";
}
