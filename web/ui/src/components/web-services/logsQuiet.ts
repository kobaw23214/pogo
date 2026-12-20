import { upFor, type ServiceItem } from "./model";

/** What an empty log page says, as a message key; why: whether the line about where the log comes from follows. */
export interface QuietLog {
  key: string;
  params?: Record<string, unknown>;
  plural?: number;
  why: boolean;
}

/**
 * What a log page with nothing on it says (11-28). A program that never prints, or that turned its access log
 * off, leaves the log empty however long it runs; "还没有输出" read as if the page were broken. So it says how
 * long this start has been up ("这次启动已经运行 42 小时，程序还没有写过任何输出。") and, beside, where a log
 * comes from. Only the first minute of a start is "just started": it may yet print something. The page is
 * about this start alone; there is no second view of the start before it.
 */
export function quietLog(item: Pick<ServiceItem, "generation" | "startedAt">, runs: boolean, now: number): QuietLog {
  if (!item.generation) return { key: "logs.neverStarted", why: false };
  if (!runs) return { key: "logs.quietStopped", why: true };
  const since = Date.parse(item.startedAt ?? "");
  if (!Number.isFinite(since)) return { key: "logs.none", why: true };
  if (now - since < 60_000) return { key: "logs.quietJustStarted", why: false };
  const up = upFor(item.startedAt, now);
  return up ? { key: `logs.quiet.${up.unit}`, params: { n: up.n }, plural: up.n, why: true } : { key: "logs.none", why: true };
}
