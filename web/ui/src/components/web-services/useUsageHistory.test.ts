import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, effectScope, h, nextTick, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import type { UsageHistory, UsagePoint } from "@/api/webUnits";
import UsageChart from "./UsageChart.vue";
import UsageMonitor from "./UsageMonitor.vue";
import { useUsageHistory } from "./useUsageHistory";
import { NOW } from "./testing";

beforeEach(async () => { vi.useFakeTimers(); vi.setSystemTime(NOW); await setLocale("zh-CN"); });
afterEach(() => vi.useRealTimers());
const flush = async () => { for (let i = 0; i < 20; i++) await Promise.resolve(); await nextTick(); };
const point = (seconds: number, extra: Partial<UsagePoint> = {}): UsagePoint => ({ at: NOW + seconds * 1000, generation: 1, cpu_percent: 35, memory_bytes: 180 << 20, memory_limit_bytes: 512 << 20, pids: 48, pids_limit: 128, ...extra });
const answer = (points: UsagePoint[], extra: Partial<UsageHistory> = {}): UsageHistory => ({ service_id: "ws_1", measured: true, running: true, interval_seconds: 5, keep_seconds: 3600, points, ...extra });

function start(load: ReturnType<typeof vi.fn>, source = ref("site:ws_1")) {
  const scope = effectScope();
  const history = scope.run(() => useUsageHistory(() => source.value, () => load as never))!;
  return { history, scope, source };
}

describe("a service's usage readings", () => {
  it("are all read at first, then only the newer ones every interval", async () => {
    const load = vi.fn().mockResolvedValueOnce(answer([point(0), point(5)])).mockResolvedValueOnce(answer([point(10)])).mockResolvedValue(answer([]));
    const { history, scope } = start(load);
    await flush();
    expect(load).toHaveBeenNthCalledWith(1, 0, expect.any(AbortSignal));
    expect(history.points.value.map(p => p.at)).toEqual([NOW, NOW + 5000]);
    expect(history.loaded.value).toBe(true); expect(history.running.value).toBe(true); expect(history.interval.value).toBe(5);
    await vi.advanceTimersByTimeAsync(4999);
    expect(load).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1); await flush();
    expect(load).toHaveBeenNthCalledWith(2, NOW + 5000, expect.any(AbortSignal));
    expect(history.points.value.map(p => p.at)).toEqual([NOW, NOW + 5000, NOW + 10000]);
    // Not shown any more: nothing more is asked.
    scope.stop();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("asks again at once when an answer stopped at its bound, and never more often than every two seconds", async () => {
    const load = vi.fn().mockResolvedValueOnce(answer([point(0)], { more: true, interval_seconds: 0.5 })).mockResolvedValue(answer([point(1)], { interval_seconds: 0.5 }));
    const { scope } = start(load);
    await flush();
    await vi.advanceTimersByTimeAsync(0); await flush();
    expect(load).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1999);
    expect(load).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1); await flush();
    expect(load).toHaveBeenCalledTimes(3);
    scope.stop();
  });

  it("keeps what it has when a reading fails, says why, and starts over for another service", async () => {
    const load = vi.fn().mockResolvedValueOnce(answer([point(0)])).mockRejectedValueOnce(Object.assign(new Error("RUNNER_UNAVAILABLE: no"), { status: 503, code: "RUNNER_UNAVAILABLE" })).mockResolvedValue(answer([point(5)]));
    const { history, scope, source } = start(load);
    await flush();
    await vi.advanceTimersByTimeAsync(5000); await flush();
    expect(history.error.value).not.toBe("");
    expect(history.points.value).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(5000); await flush();
    expect(history.error.value).toBe(""); expect(history.points.value).toHaveLength(2);
    load.mockResolvedValue(answer([point(30, { pids: 3 })], { running: false }));
    source.value = "site:ws_2"; await flush();
    expect(load).toHaveBeenLastCalledWith(0, expect.any(AbortSignal));
    expect(history.points.value.map(p => p.pids)).toEqual([3]); expect(history.running.value).toBe(false);
    scope.stop();
  });
});

describe("a usage chart", () => {
  const render = async (props: Record<string, unknown>) => renderToString(createSSRApp({ render: () => h(UsageChart, props as never) }).use(i18n));
  const base = { label: "内存", value: "180 / 512 MB", top: 512, limitAt: 512, limitLabel: "上限 512 MB", from: NOW, to: NOW + 60_000, tick: (v: number) => `${v} MB`, time: () => "10:00", hover: null, summary: "内存，最近 15 分钟" };

  it("draws each stretch of readings as its own line, the limit dashed, and says what it shows", async () => {
    const html = await render({ ...base, lines: [[{ t: NOW, v: 100 }, { t: NOW + 30_000, v: 400 }], [{ t: NOW + 60_000, v: 200 }]] });
    expect(html.match(/class="line"/g)).toHaveLength(2);
    expect(html.match(/class="area"/g)).toHaveLength(2);
    expect(html).toContain('class="lone"'); // a stretch of one reading is a dot
    expect(html).toContain('class="limit-line"');
    expect(html).toContain("上限 512 MB");
    expect(html).toContain("180 / 512 MB");
    expect(html).toContain('aria-label="内存，最近 15 分钟"');
    expect(html).toContain('tabindex="0"');
    expect(html).not.toContain('class="cross"');
    // Against the limit there is no hairline of its own, and only the last chart writes the times.
    expect(html).not.toContain('class="grid"');
    expect(html).not.toContain(">10:00<");
    expect(html).toContain('height="82"');
  });

  it("draws one hairline where no limit is drawn, and the times under the last chart", async () => {
    const html = await render({ ...base, top: 250, limitAt: undefined, limitLabel: undefined, axis: true, lines: [[{ t: NOW, v: 100 }, { t: NOW + 60_000, v: 180 }]] });
    expect(html.match(/class="grid"/g)).toHaveLength(1);
    expect(html).toContain(">100 MB<");
    expect(html.match(/>10:00</g)).toHaveLength(3);
    expect(html).toContain('height="96"');
  });

  it("turns amber near the limit, and ends in a red dot where it was stopped there", async () => {
    const near = await render({ ...base, tone: "near", status: "接近上限", near: true, lines: [[{ t: NOW, v: 380 }, { t: NOW + 60_000, v: 440 }]] });
    expect(near).toContain('class="chart near"');
    expect(near).toContain("接近上限");
    expect(near).toContain('class="band"');
    expect(near).toMatch(/class="line near-line"[^>]*clip-path="url\(#usage-near-/);
    const stopped = await render({ ...base, tone: "stopped", status: "被停掉了", near: true, end: { t: NOW + 60_000, v: 511 }, lines: [[{ t: NOW, v: 480 }, { t: NOW + 60_000, v: 511 }]] });
    expect(stopped).toContain('class="chart stopped"');
    expect(stopped).toContain("被停掉了");
    expect(stopped).not.toContain("180 / 512 MB");
    expect(stopped).toContain('class="end"');
  });

  it("shows the reading pointed at with a hairline and a ringed dot", async () => {
    const html = await render({ ...base, lines: [[{ t: NOW, v: 100 }, { t: NOW + 30_000, v: 400 }]], hover: NOW + 30_000, hoverValue: 400, limitAt: undefined, limitLabel: undefined });
    expect(html).toContain('class="cross"');
    expect(html).toContain('class="dot"');
    expect(html).not.toContain('class="limit-line"');
  });
});

describe("the usage monitor", () => {
  it("has its heading and nothing else before the first answer", async () => {
    const html = await renderToString(createSSRApp({ render: () => h(UsageMonitor, { source: "site:ws_1", title: "用量", load: () => new Promise<UsageHistory>(() => {}) }) }).use(i18n));
    expect(html).toContain('data-testid="web-service-usage"');
    expect(html).toMatch(/<h4 class="title"[^>]*>用量<\/h4>/);
    expect(html).not.toContain("aria-pressed");
    expect(html).not.toContain('data-testid="web-service-usage-cpu"');
  });
});
