import { describe, expect, it } from "vitest";
import { modelOutputRate, modelOutputRateLabel, summarizeModelCalls } from "./callTiming";

describe("modelOutputRate", () => {
  it("uses output tokens and the final attempt's first-to-last content window", () => {
    expect(modelOutputRate({ ttft_ms: 4800, first_text_ms: 5200, last_content_ms: 6800, total_ms: 15000,
      usage: { input: 12000, output: 60, reasoning: 20 } })).toBe(30);
  });

  it("omits missing historical measurements, unreported usage, and single-instant content", () => {
    expect(modelOutputRate()).toBeUndefined();
    expect(modelOutputRate({ ttft_ms: 100, total_ms: 2000, usage: { input: 10, output: 10 } })).toBeUndefined();
    expect(modelOutputRate({ ttft_ms: 100, last_content_ms: 100 })).toBeUndefined();
    expect(modelOutputRate({ ttft_ms: 100, last_content_ms: 1000, usage: { input: 10, output: 0 } })).toBeUndefined();
    expect(modelOutputRate({ ttft_ms: 100, last_content_ms: 100, usage: { input: 10, output: 10 } })).toBeUndefined();
  });
});

describe("modelOutputRateLabel", () => {
  it("marks historical stream rates as approximate when last-content timing is unavailable", () => {
    expect(modelOutputRateLabel({ ttft_ms: 100, total_ms: 4100, usage: { input: 10, output: 80 } }, "en")).toBe("≈20 token/s");
    expect(modelOutputRateLabel({ ttft_ms: 100, total_ms: 4100, last_content_ms: 100, usage: { input: 10, output: 80 } }, "en")).toBe("");
    expect(modelOutputRateLabel({ total_ms: 4100, usage: { input: 10, output: 80 } }, "en")).toBe("");
  });

  it("renders the same exact rate from per-call timings or room-log measurements", () => {
    const call = { ttft_ms: 100, last_content_ms: 2100, usage: { input: 10, output: 80 } };
    expect(modelOutputRateLabel(call, "en")).toBe("40 token/s");
    expect(modelOutputRateLabel({ output_tokens: 80, generation_ms: 2000 }, "en")).toBe("40 token/s");
  });
});

describe("summarizeModelCalls", () => {
  it("sums the wait before first content and the whole model time across a reply's calls", () => {
    const summary = summarizeModelCalls([
      { call: { ttft_ms: 4800, total_ms: 5200, usage: { input: 12000, output: 40, cache_read: 11000 } } },
      {},
      { call: { ttft_ms: 1500, first_text_ms: 1900, total_ms: 2900, usage: { input: 20000, output: 90, cache_read: 2000 } } },
    ]);
    expect(summary).toEqual({ calls: 2, totalMs: 8100, waitMs: 6300, cachePercent: 41 });
  });

  it("says nothing was measured instead of reporting a zero wait", () => {
    expect(summarizeModelCalls([{}, {}])).toBeUndefined();
    expect(summarizeModelCalls([])).toBeUndefined();
  });

  it("leaves the cache share out when no call reported usage, and ignores bad numbers", () => {
    const summary = summarizeModelCalls([{ call: { ttft_ms: Number.NaN, total_ms: -5 } }, { call: { ttft_ms: 700, total_ms: 900 } }]);
    expect(summary).toEqual({ calls: 2, totalMs: 900, waitMs: 700 });
  });
});
