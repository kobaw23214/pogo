/**
 * What the page says when a run ends, and how urgently (ui-details 46). One
 * sentence, said once, through the page's announcer (a11y/announce.ts):
 *
 *   ended normally         "已完成，用了 16 秒，改动 1 个文件"   waits its turn
 *   … in plan mode         "已完成，用了 5 秒，2 项计划档没有执行" waits its turn
 *   the person stopped it  "已停止"                             waits its turn
 *   stopped on an error    "出错停下了：模型连接断开。可以重试"   at once
 *   stopped at a limit     "停下了：达到轮数上限"                at once
 *   waiting for a person   nothing: the confirm or question card says it
 *
 * The reasons are the run's own end reasons (RunInfo.end_reason, worded by
 * activityRun.end.*); one this file does not know is a normal end, as the work
 * line treats it. The page says it (views/AgentView.vue), from the run info:
 * a run that failed before it wrote anything has no work log to say it.
 */

import type { Exchange } from "./exchanges";
import { planRefused } from "./planDecision";
import { formatDuration } from "./timeText";

export type RunEndKind = "done" | "stopped" | "error" | "limit" | "waiting";

const ERRORS = new Set(["transport_error", "computer_decision", "computer_control", "tool_protocol", "not_started"]);
const LIMITS = new Set(["max_tokens", "turn_limit", "time_budget", "token_budget", "cost_budget", "context_overflow", "stagnation"]);
/** Reasons whose own words already say the run stopped. */
const SAYS_STOPPED = new Set(["stagnation"]);

export function runEndKind(reason: string | undefined): RunEndKind {
  if (!reason) return "done";
  if (reason === "waiting_human") return "waiting";
  if (reason === "aborted") return "stopped";
  if (ERRORS.has(reason)) return "error";
  if (LIMITS.has(reason)) return "limit";
  return "done";
}

export interface RunEnd {
  reason?: string;
  /** How long it took, already written out ("16 秒"); empty under a second. */
  duration?: string;
  /** Files it changed. */
  files?: number;
  /** Steps plan mode turned away: not run, waiting on the plan. */
  held?: number;
}

/** A run's end from its reason and the exchange it answered: how long, what it changed, and what plan mode held back. */
export function runEndOf(
  reason: string | undefined,
  exchange: (Pick<Exchange, "startedAt" | "endedAt" | "stats"> & Partial<Pick<Exchange, "turns" | "user">>) | undefined,
  locale?: string,
): RunEnd {
  const started = exchange?.startedAt, ended = exchange?.endedAt;
  const duration = started !== undefined && ended !== undefined && ended >= started ? formatDuration(ended - started, locale) : "";
  const held = (exchange?.turns ?? []).reduce((n, turn) => n + turn.calls.filter((call) => planRefused(call.result)).length, 0);
  return { reason, duration, files: exchange?.user?.turnChangePartial ? undefined : exchange?.stats.files, ...(held ? { held } : {}) };
}

export interface RunVoice {
  text: string;
  /** Said at once, ahead of anything else being read. */
  now: boolean;
}

/** vue-i18n's t: a key, its values and, for a counted phrase, the count. */
export type Say = (key: string, values?: Record<string, unknown>, count?: number) => string;

export function runEndVoice(say: Say, end: RunEnd): RunVoice | null {
  const kind = runEndKind(end.reason);
  const reason = () => say(`activityRun.end.${end.reason}`);
  switch (kind) {
    case "waiting":
      return null;
    case "stopped":
      return { text: say("a11y.voiceStopped"), now: false };
    case "error":
      if (end.reason === "computer_decision" || end.reason === "computer_control") return { text: reason(), now: true };
      return { text: say("a11y.voiceError", { reason: reason() }), now: true };
    case "limit":
      return { text: SAYS_STOPPED.has(end.reason!) ? reason() : say("a11y.voiceLimit", { reason: reason() }), now: true };
    default: {
      let text = end.duration ? say("a11y.voiceDoneIn", { d: end.duration }) : say("a11y.voiceDone");
      if (end.files) text = say("a11y.voiceDoneWith", { done: text, files: say("workLog.files", { n: end.files }, end.files) });
      // A plan-mode answer can read as if the work were done: the end says
      // what was not run, as the work log's tag does (walkthrough 2026-11-14 #3).
      if (end.held) text = say("a11y.voiceDoneWith", { done: text, files: say("activityRun.planRefused", { n: end.held }) });
      return { text, now: false };
    }
  }
}
