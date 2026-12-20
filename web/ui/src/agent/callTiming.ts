import type { CallStats, RoomModelOutput } from "@/api/types";

// Vue-free, like the other projections: what the model calls behind one reply
// cost in time, summed from the per-call records the server keeps with each
// assistant message.

export interface ModelCallSummary {
  /** Calls that carried a record. */
  calls: number;
  /** Whole model time: every call from request to its last token. */
  totalMs: number;
  /** Silent time: each call's wait before its first content of any kind. */
  waitMs: number;
  /** Share of prompt tokens served from the provider's cache, 0-100; absent when no call reported usage. */
  cachePercent?: number;
}

/**
 * summarizeModelCalls answers "how much of this reply was waiting on the
 * model". Turns without a record (older transcripts, a turn still in flight)
 * are skipped; with none at all the answer is undefined rather than zero, so
 * a header never claims a reply waited no time when nothing was measured.
 */
export function summarizeModelCalls(turns: ReadonlyArray<{ call?: CallStats }>): ModelCallSummary | undefined {
  let calls = 0, totalMs = 0, waitMs = 0, input = 0, cached = 0;
  for (const turn of turns) {
    const call = turn.call;
    if (!call) continue;
    calls++;
    totalMs += positive(call.total_ms);
    waitMs += positive(call.ttft_ms);
    input += positive(call.usage?.input);
    cached += positive(call.usage?.cache_read);
  }
  if (calls === 0) return undefined;
  return {
    calls, totalMs, waitMs,
    ...(input > 0 ? { cachePercent: Math.round(100 * Math.min(cached, input) / input) } : {}),
  };
}

/** Provider-reported output tokens per second between the first and last content deltas. */
export function modelOutputRate(call?: CallStats): number | undefined {
  const first = positive(call?.ttft_ms);
  return first ? ratePerSecond(call?.usage?.output, positive(call?.last_content_ms) - first) : undefined;
}

export function modelOutputRateLabel(source: CallStats | RoomModelOutput | undefined, locale: string): string {
  if (!source) return "";
  if ("output_tokens" in source) return formatRate(ratePerSecond(source.output_tokens, source.generation_ms), locale);

  const rate = modelOutputRate(source);
  if (source.last_content_ms !== undefined) return formatRate(rate, locale);
  // Older records have the whole request instead of the last chunk's time.
  // Retries and stream closing can increase that duration, so mark the estimate.
  const first = positive(source.ttft_ms);
  const estimate = first && positive(source.usage?.output) > 1
    ? ratePerSecond(source.usage?.output, positive(source.total_ms) - first)
    : undefined;
  return formatRate(estimate, locale, "≈");
}

const rateFormats = new Map<string, Intl.NumberFormat>();

function formatRate(rate: number | undefined, locale: string, prefix = ""): string {
  if (rate === undefined) return "";
  let format = rateFormats.get(locale);
  if (!format) {
    format = new Intl.NumberFormat(locale, { maximumSignificantDigits: 3 });
    rateFormats.set(locale, format);
  }
  return `${prefix}${format.format(rate)} token/s`;
}

function ratePerSecond(tokens: number | undefined, durationMs: number): number | undefined {
  const output = positive(tokens);
  if (!output || !positive(durationMs)) return undefined;
  const rate = output / (durationMs / 1000);
  return Number.isFinite(rate) ? rate : undefined;
}

function positive(value: number | undefined): number {
  return typeof value === "number" && Number.isFinite(value) && value > 0 ? value : 0;
}
