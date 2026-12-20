// What went wrong with a standing service by itself, in words (ui-details 58,
// 61): what happened, why and the numbers, and what became of asking its
// Agent to look into it (web/web_units_wake.go). The note in the conversation,
// the service's recent events and the system notification all say it so.
import type { Composer } from "vue-i18n";
import { gt, i18n } from "@/i18n";
import { memorySize, serviceReason } from "@/api/webServiceErrors";
import type { ServiceError, UnitNoticeWake } from "@/api/webUnits";

/** What happened: a notice's kind. */
export type TroubleEvent = "gave-up" | "rolled-back" | "not-used" | "restore-interrupted" | string;

export interface TroubleFacts {
  event: TroubleEvent;
  /** The version it is about, by what it is called (versionLabel.ts). */
  version?: string;
  /** The version that runs instead, or still. */
  running?: string;
  reason?: ServiceError;
}

/** A counted phrase: the form follows the number. */
function counted(key: string, params: Record<string, unknown>, n: number): string {
  return (i18n.global as unknown as Composer).t(key, params, { plural: n });
}

/** A sentence, with its full stop where it has none. */
export function sentence(text: string): string {
  return !text || /[。．.!?！？]$/.test(text) ? text : gt("webServicePanel.trouble.sentence", { text });
}

/** Sentences one after the other: a space after a full stop that wants one ("." but not "。"). */
export function sentences(list: readonly string[]): string {
  return list.filter(Boolean).reduce((all, next) => !all ? next : /[。．！？]$/.test(all) ? all + next : `${all} ${next}`, "");
}

/** What happened, without the service's name: "停了，没有再拉起", "v8.0.0 没启动起来，已退回 v7.0.0". */
export function troubleHeadline(f: TroubleFacts): string {
  switch (f.event) {
    case "rolled-back": return f.version && f.running ? gt("webServicePanel.trouble.rolledBack", { n: f.version, back: f.running }) : gt("webServicePanel.trouble.rolledBackPlain");
    case "not-used": return f.version ? gt("webServicePanel.trouble.notUsed", { n: f.version }) : gt("webServicePanel.trouble.notUsedPlain");
    case "restore-interrupted": return gt("webServicePanel.trouble.restoreInterrupted");
    default: return gt("webServicePanel.trouble.gaveUp");
  }
}

/** Why, then the numbers (17), a sentence each: "内存不够，被停掉了（上限 512 MB）。" "v7.0.0，自动重启了 5 次都没起来。" */
export function troubleLines(f: TroubleFacts): string[] {
  if (f.event === "restore-interrupted") return [gt("webServicePanel.trouble.restoreBody")];
  const details = f.reason?.details ?? {};
  let why = f.reason ? serviceReason(f.reason) : "";
  if (why && f.reason?.code === "SERVICE_OUT_OF_MEMORY" && typeof details.memory_mib === "number") why = gt("webServicePanel.trouble.limit", { reason: why, limit: memorySize(details.memory_mib) });
  const lines = [sentence(why)];
  if (f.event === "gave-up") {
    const restarts = Number(details.restarts);
    if (f.version) lines.push(sentence(restarts > 0 ? gt("webServicePanel.trouble.versionRestarts", { n: f.version, restarts }) : gt("webServicePanel.trouble.versionOnly", { n: f.version })));
  } else if (f.running) {
    lines.push(sentence(gt("webServicePanel.trouble.stillRunning", { n: f.running })));
  }
  return lines.filter(Boolean);
}

/** Its Agent is being asked, or at work on it: a notice that cannot be put away yet. */
export function wakeBusy(wake: UnitNoticeWake | undefined): boolean {
  return wake?.state === "asking" || wake?.state === "asked" || wake?.state === "looking";
}

/** Nothing asked the Agent about it, and its owner may: the day's were used up, asking is off, or it was not needed then. */
export function wakeOffered(wake: UnitNoticeWake | undefined): boolean {
  return wake?.state === "capped" || wake?.state === "off" || wake?.state === "skipped" || wake?.state === "failed" && wake.why !== "agent-gone";
}

export interface WakeLine {
  text: string;
  /** busy: at work; done: over; not: it was not asked; failed: it could not be. */
  tone: "busy" | "done" | "not" | "failed";
}

/** What became of asking the Agent about a notice (58, 61), null where nothing was decided. at is how a time is shown. */
export function wakeLine(wake: UnitNoticeWake | undefined, agent: string, at: (iso: string) => string): WakeLine | null {
  if (!wake) return null;
  const name = agent || "Agent";
  const recent = (key: string, params: Record<string, unknown> = {}) => gt(`webServicePanel.recent.${key}`, { agent: name, ...params });
  switch (wake.state) {
    case "asking": return { text: recent("asking"), tone: "busy" };
    case "asked": return { text: recent("waiting"), tone: "busy" };
    case "looking": return { text: recent("looking"), tone: "busy" };
    case "done":
      // A restart of Pogo cut it short: what it found may be half of it.
      if (wake.why === "restarted") return { text: recent("doneCut"), tone: "failed" };
      return { text: wake.requests ? counted("webServicePanel.recent.doneRequests", { agent: name, n: wake.requests }, wake.requests) : recent("done"), tone: "done" };
    case "capped": return { text: recent("capped", { n: wake.limit ?? "" }), tone: "not" };
    case "off": return { text: recent("off"), tone: "not" };
    case "no-agent": return { text: recent("noAgent"), tone: "not" };
    case "skipped": {
      // Why it was not needed by then: the service ran again, a version was made since, the Agent knew.
      const time = wake.at ? at(wake.at) : "";
      const key = wake.why === "newer" ? "skippedNewer" : wake.why === "seen" ? "skippedSeen" : wake.why === "off" ? "off" : wake.why === "gone" ? "skippedGone" : "skipped";
      return { text: recent(key, { time }), tone: "not" };
    }
    case "failed": return { text: recent(wake.why === "agent-gone" ? "agentGone" : wake.why === "busy" ? "busy" : wake.why === "restarted" ? "restarted" : "failed"), tone: "failed" };
  }
  return null;
}
