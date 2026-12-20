// The usage page's three endpoints (web/usage_api.go; parity item 7). An
// ordinary account reads its own usage, and of the lines only how far each
// window with a quota is used; an administrator reads everyone's, with the
// amounts, and sets the quotas. On a server without accounts the one token
// holder is the administrator.
import { studioRequest } from "./platform";

/** The sums the ledger keeps. cache_read is the part of input that hit the
 *  cache and reasoning the part of output spent thinking: never add them again.
 *  cost covers only the calls whose model declared a price (priced_calls), in
 *  the unit the price was written in — the server names no currency. */
export interface UsageSum {
  calls: number;
  input: number;
  cache_read: number;
  output: number;
  reasoning: number;
  /** Model time in milliseconds, retries included; nothing for subagents. */
  ms: number;
  cost: number;
  priced_calls: number;
  /** The part of calls a subagent reported when it ended. */
  subagent_calls?: number;
}

/** One day's sums for one account, Agent, line and model. An empty agent is a
 *  conversation of no Agent, or a call made for no Agent; an empty account is a
 *  call nobody owns (only an administrator sees those). */
export interface UsageRow extends UsageSum {
  day: string;
  account?: string;
  agent?: string;
  line?: string;
  model?: string;
}

/** An id and its name. An empty name is an account or Agent deleted since. */
export interface UsageLabel {
  id: string;
  name: string;
}

export interface UsageReport {
  from: string;
  to: string;
  /** The server's own date: days are its local days. */
  today: string;
  timezone: string;
  zone: string;
  admin: boolean;
  accounts_enabled: boolean;
  self: string;
  accounts: UsageLabel[];
  agents: UsageLabel[];
  /** Newest day first. */
  rows: UsageRow[];
  total: UsageSum;
}

export type UsageMetric = "requests" | "tokens" | "cost";
export type UsageState = "ok" | "warn" | "over";

/** One window an administrator set on a line: at most limit of metric in any
 *  hours hours. */
export interface UsageQuota {
  line: string;
  hours: number;
  metric: UsageMetric;
  limit: number;
}

/** A window as it stands now, counted back from this moment. An account that
 *  is not an administrator gets no limit, used or since: an amount would tell
 *  it what the other accounts on the line spent. */
export interface UsageWindow {
  id: string;
  line: string;
  hours: number;
  metric: UsageMetric;
  percent: number;
  state: UsageState;
  limit?: number;
  used?: number;
  /** When the window went past the warning line (ms), while it has not fallen
   *  back below the re-arm line. */
  since?: number;
}

export interface UsageLine {
  line: string;
  /** False for a line no longer in the configuration (only its records are left). */
  configured?: boolean;
  windows: UsageWindow[];
}

export interface UsageLines {
  admin: boolean;
  warn_percent: number;
  rearm_percent: number;
  max_window_hours: number;
  metrics: UsageMetric[];
  lines: UsageLine[];
}

/** One account's numbers for a period (web/usage_activity.go): no titles, messages or file names. */
export interface UsageActivityRow {
  /** The usage page's account id: "" on a server without accounts. */
  account: string;
  name?: string;
  conversations: number;
  started: number;
  agents: number;
  task_runs: number;
  task_failed: number;
  web_versions: number;
  web_failed: number;
  calls: number;
  tokens: number;
  cost: number;
  priced_calls: number;
}

export interface UsageActivity {
  from: string;
  to: string;
  accounts_enabled: boolean;
  rows: UsageActivityRow[];
}

export const usageApi = {
  read: (from: string, to: string, signal?: AbortSignal) =>
    studioRequest<UsageReport>("GET", `/api/usage?${new URLSearchParams({ from, to })}`, undefined, signal),
  /** What each account did, for an administrator. */
  activity: (from: string, to: string, signal?: AbortSignal) =>
    studioRequest<UsageActivity>("GET", `/api/usage/activity?${new URLSearchParams({ from, to })}`, undefined, signal),
  lines: (signal?: AbortSignal) => studioRequest<UsageLines>("GET", "/api/usage/lines", undefined, signal),
  /** The whole table, replacing the one before; answers like lines(). */
  setQuotas: (quotas: UsageQuota[]) => studioRequest<UsageLines>("PUT", "/api/usage/quotas", { quotas }),
};
