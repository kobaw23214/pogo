import type { RetryNotice } from "./useAgentStream";
import { computerEndReason, computerFailureKey, safeComputerDetail } from "./computerFailure";

/**
 * What the end of a turn says about how its run went (board 17), decided from
 * the run's state alone:
 *
 *   retrying   a model request is being made again — one line, which attempt
 *              and how long until the next, with Stop;
 *   stopped    a person stopped it — "Stopped", with Continue (board 14);
 *              or the server stopping did (a release): the same line saying
 *              the restart interrupted it, so it does not read as the
 *              person's own stop;
 *   failed     it ended without finishing — a card saying what happened, why,
 *              and that the person's message and saved results are still
 *              there, with Retry and Retry with another model;
 *   nothing    it finished, or is running normally.
 *
 * The sentence is chosen from what the server says happened (end_reason,
 * abort_reason, the retry_kind of the last retry), never from the provider's
 * own words: those are the card's technical details.
 */
export type RunOutcome =
  | { kind: "retrying"; retry: RetryNotice }
  | { kind: "stopped"; byRestart?: boolean }
  | { kind: "failed"; reason: FailureReason; detail: string };

export interface FailureReason {
  /** Message key under runNotice.reason. */
  key: string;
  params?: Record<string, string | number>;
  /** How many attempts were made before giving up, when the page saw them. */
  attempts?: number;
}

export interface RunState {
  active: boolean;
  retry: RetryNotice | null;
  lastRetry: RetryNotice | null;
  endReason?: string;
  abortReason?: string;
  error?: string;
  /** The provider's HTTP status when it refused the request (run_end's http_status). */
  endStatus?: number;
  /** The provider's limit the run stopped at (run_end's limit, web/wire.go RunLimit). */
  limit?: { kind: string; resume_at?: number };
  /** An error the stream reported while connected, outside a run's own end. */
  streamError?: string | null;
}

/** Ends that are not failures: the run finished, or is waiting for a person. */
const FINISHED = new Set(["", "end_turn", "stop", "completed", "waiting_human", "tool_use"]);
/** Limits a run reached; the card names which one. */
const LIMITS = new Set(["turn_limit", "time_budget", "token_budget", "cost_budget"]);

/** Why the model could not be reached, from the kind of the last retry. */
export function transportCause(retry: RetryNotice | null): FailureReason {
  if (!retry) return { key: "transport" };
  const attempts = retry.attempt > 0 ? retry.attempt : undefined;
  switch (retry.kind) {
    case "connect": return { key: "connect", attempts };
    case "no_response": return { key: "noResponse", attempts };
    case "status":
      if (retry.status === 429) return { key: "busy", attempts };
      if (retry.status === 503 || retry.status === 529) return { key: "overloaded", attempts };
      return retry.status > 0 ? { key: "serverError", params: { status: retry.status }, attempts } : { key: "transport", attempts };
    case "stream": case "stalled": case "interrupted": return { key: "interrupted", attempts };
    case "provider_error": return { key: "providerError", attempts };
    case "repetition": return { key: "repetition", attempts };
    default: return { key: "transport", attempts };
  }
}

/** Which of the provider's limits, in words a person can act on: pay, wait until when, or try another model. */
function limitReason(limit: { kind: string; resume_at?: number }): FailureReason {
  const at = limit.resume_at && limit.resume_at > 0 ? limit.resume_at : 0;
  switch (limit.kind) {
    case "balance": return { key: "balance" };
    case "usage": return at ? { key: "usageLimitUntil", params: { at } } : { key: "usageLimit" };
    case "wait": return at ? { key: "providerWait", params: { at } } : { key: "busy" };
  }
  return { key: "busy" };
}

export function runOutcome(state: RunState): RunOutcome | null {
  if (state.active) return state.retry ? { kind: "retrying", retry: state.retry } : null;
  const end = state.endReason ?? "";
  const detail = state.error ?? "";
  if (end === "aborted") {
    if (state.abortReason === "idle") return { kind: "failed", reason: { key: "idle" }, detail };
    if (state.abortReason === "time_limit") return { kind: "failed", reason: { key: "timeLimit" }, detail };
    if (state.abortReason === "restart") return { kind: "stopped", byRestart: true };
    return { kind: "stopped" };
  }
  // The provider will not serve the account for a while: say which limit it
  // is, and when it lifts when the provider said (llm/limit.go).
  if (end === "transport_error" && state.limit) return { kind: "failed", reason: limitReason(state.limit), detail };
  // A request the provider answered with an error status is not a connection
  // problem: say what the service answered.
  if (end === "transport_error" && state.endStatus) return { kind: "failed", reason: { key: "serverError", params: { status: state.endStatus } }, detail };
  const computerKey = computerFailureKey(computerEndReason(end, detail), detail);
  if (computerKey) return { kind: "failed", reason: { key: computerKey }, detail: safeComputerDetail(end, detail) };
  if (end === "transport_error") return { kind: "failed", reason: transportCause(state.lastRetry), detail };
  if (end === "empty_reply") return { kind: "failed", reason: { key: "emptyReply" }, detail };
  // The server stopped while a confirmation card waited: the step was not run,
  // and the person goes on from there (web/gate.go, endUnconfirmed).
  if (end === "unconfirmed") return { kind: "failed", reason: { key: "unconfirmed" }, detail };
  if (end === "max_tokens") return { kind: "failed", reason: { key: "outputLimit" }, detail };
  if (end === "stagnation") return { kind: "failed", reason: { key: "stagnation" }, detail };
  if (end === "context_overflow") return { kind: "failed", reason: { key: "contextOverflow" }, detail };
  if (end === "tool_protocol") return { kind: "failed", reason: { key: "toolProtocol" }, detail };
  if (end === "not_started") return { kind: "failed", reason: { key: "notStarted" }, detail };
  if (LIMITS.has(end)) return { kind: "failed", reason: { key: "limit", params: { limit: end } }, detail };
  if (!FINISHED.has(end)) return { kind: "failed", reason: { key: "other" }, detail };
  if (detail) return { kind: "failed", reason: { key: "other" }, detail };
  if (state.streamError) return { kind: "failed", reason: { key: "other" }, detail: state.streamError };
  return null;
}

/** Statuses a model service answers when the address or the key is wrong:
 *  401 and 403 the key, 404 the path or the model's name. */
const SETTINGS_STATUSES = new Set([401, 403, 404]);

/**
 * Whether a failure is one the model settings can do something about (board
 * 65): the service could not be reached at all, never answered, or answered
 * that the key or the address is wrong. Not a busy or broken service, a
 * provider's limit, or anything the conversation itself ran into.
 */
export function reachesSettings(reason: FailureReason): boolean {
  if (reason.key.startsWith("computerModel")) return true;
  if (reason.key === "transport" || reason.key === "connect" || reason.key === "noResponse") return true;
  return reason.key === "serverError" && SETTINGS_STATUSES.has(Number(reason.params?.status));
}
