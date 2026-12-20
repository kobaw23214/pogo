import { gt } from "@/i18n";
import { formatDuration } from "./timeText";

// What the page says while a model request is being made again (board 17).
//
// The server names what is being recovered from (web/wire.go, retry_kind), so
// the sentence is chosen here instead of printing the provider's or the
// transport's own words. Two kinds of thing happen, and they read differently:
//
//   a request that failed before anything was shown — "正在重试", with which
//   attempt this is and how long until the next one;
//
//   a reply that was cut off after some of it had been shown, thrown away and
//   asked for again — "回复中断，正在重问".
//
// The raw reason is not part of the sentence; the page keeps it as the line's
// tip, for whoever needs the technical detail.

export interface RetryState {
  /** 1-based number of the attempt that just failed; 0 when the server did not say. */
  attempt: number;
  /** The wait before the next attempt. */
  delayMs: number;
  /** llm.RetryKind, or "" from a server that does not send it. */
  kind?: string;
  /** The provider's HTTP status when kind is "status". */
  status?: number;
  /** The wait was asked for by the provider (Retry-After), not chosen here. */
  serverDelay?: boolean;
}

/** Which sentence a retry gets: the message key under agentView.notice.retry. */
export function retrySentence(kind = "", status = 0): string {
  switch (kind) {
    case "connect": return "connect";
    case "status":
      if (status === 429) return "rateLimited";
      // 529 is the "overloaded" some providers answer with; 503 says the same.
      if (status === 529 || status === 503) return "overloaded";
      return status > 0 ? "serverError" : "failed";
    case "stream": return "stream";
    case "stalled": return "stalled";
    case "interrupted": return "interrupted";
    case "provider_error": return "providerError";
    case "repetition": return "repetition";
    default: return "failed";
  }
}

/** Whether the retry is a reply being asked for again, rather than a request that never got an answer. */
export function isReask(kind = ""): boolean {
  return kind === "interrupted" || kind === "provider_error" || kind === "repetition";
}

/**
 * The whole line: the sentence, then the attempt and the wait in brackets —
 * "模型暂时没有响应，正在重试（第 2 次，4 秒后）". A wait under a second has no
 * length worth saying (timeText), and an attempt the server did not number is
 * not numbered here.
 */
export function retryText(retry: RetryState, locale?: string): string {
  const text = gt(`agentView.notice.retry.${retrySentence(retry.kind, retry.status)}`, { status: retry.status ?? 0 });
  if (!(retry.attempt > 0)) return text;
  const delay = locale ? formatDuration(retry.delayMs, locale) : formatDuration(retry.delayMs);
  if (!delay) return gt("agentView.notice.retry.attempt", { text, attempt: retry.attempt });
  return gt(retry.serverDelay ? "agentView.notice.retry.attemptAsked" : "agentView.notice.retry.attemptIn", { text, attempt: retry.attempt, delay });
}
