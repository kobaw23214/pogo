import { beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h, ref, shallowRef } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import type { UsageHistory, UsagePoint } from "@/api/webUnits";
import UsageMonitor from "./UsageMonitor.vue";
import { NOW } from "./testing";

// The readings, as useUsageHistory would have them once the server answered. The mock is
// hoisted above the imports, so what it hands out is filled in once they are there.
const held = vi.hoisted(() => ({ history: null as unknown }));
vi.mock("./useUsageHistory", () => ({ useUsageHistory: () => held.history }));
const history = {
  points: shallowRef<UsagePoint[]>([]), measured: ref(true), running: ref(true), interval: ref(5), error: ref(""), loaded: ref(true), poll: vi.fn(),
};
held.history = history;

const MIB = 1 << 20;
/** A reading a number of seconds before the last one; memory and processes in their own units. */
const reading = (ago: number, memory: number, pids = 31, cpu = 12, extra: Partial<UsagePoint> = {}): UsagePoint => ({
  at: NOW - ago * 1000, generation: 1, cpu_percent: cpu, memory_bytes: memory * MIB, memory_limit_bytes: 512 * MIB, pids, pids_limit: 128, ...extra,
});
/** Ten minutes of readings every five seconds, memory going from one figure to another. */
const minutes = (from: number, to: number, extra: Partial<UsagePoint> = {}) =>
  Array.from({ length: 121 }, (_, i) => reading((120 - i) * 5, from + ((to - from) * i) / 120, 31, 12, extra));
const load = () => new Promise<UsageHistory>(() => {});
const render = (props: Record<string, unknown> = {}) =>
  renderToString(createSSRApp({ render: () => h(UsageMonitor, { source: "unit:u1", title: "用量", load, cpuLimit: 1, raisable: true, ...props }) }).use(i18n));
const text = (html: string) => html.replace(/<!--[\s\S]*?-->/g, "").replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();

beforeEach(async () => {
  await setLocale("zh-CN");
  history.points.value = []; history.measured.value = true; history.running.value = true; history.interval.value = 5; history.error.value = ""; history.loaded.value = true;
  try { localStorage.removeItem("pogo.webServices.usageRange"); } catch { /* none in this environment */ }
});

describe("the usage curves of a 资源 page (ui-details 58, the user's word on 11-27)", () => {
  it("draws three charts on one time axis, each against its limit", async () => {
    history.points.value = minutes(200, 236);
    const html = await render(), words = text(html);
    expect(html).toMatch(/aria-pressed="true"[^>]*>15 分钟</);
    expect(words).toContain("最近 15 分钟 · 每 5 秒读一次");
    expect(words).toContain("CPU 0.12 / 1 核");
    expect(words).toContain("内存 236 / 512 MB");
    expect(words).toContain("线程数 31 / 128");
    // The run data is the overview's, under 运行数据: not here a second time.
    expect(words).not.toContain("运行数据");
    // Times only under the last chart; no limit drawn while far from it, no amber.
    expect(html.match(/height="96"/g)).toHaveLength(1);
    expect(html.match(/height="82"/g)).toHaveLength(2);
    expect(html).not.toContain('class="limit-line"');
    expect(html).not.toContain("web-service-usage-near");
    // The table is a button that says what it opens; restarting is said under the table, not here.
    expect(html).toMatch(/aria-label="数据表"/);
    expect(words).not.toContain("重启后从头记");
  });

  it("draws the limit once the readings come to half of it", async () => {
    history.points.value = minutes(240, 300);
    const html = await render();
    expect(html.match(/class="limit-line"/g)).toHaveLength(1);
    expect(html).toContain("上限 512 MB");
    expect(html).not.toContain('class="band"');
  });

  it("is amber near a limit, says what happens there, and offers to raise it", async () => {
    history.points.value = minutes(380, 440);
    const html = await render(), words = text(html);
    expect(html).toContain('class="band"');
    expect(words).toContain("内存 接近上限 440 / 512 MB");
    expect(words).toContain("内存用到八成了，还在涨。到上限会被停掉。");
    expect(html).toMatch(/<button[^>]*class="warning-act"[^>]*>调高内存<\/button>/);
    // Where the limits are not this person's to change, it only says so.
    expect(await render({ raisable: false })).not.toContain("warning-act");
    // Steady, it does not say it is still going up.
    history.points.value = minutes(440, 441);
    expect(text(await render())).toContain("内存用到八成了。到上限会被停掉。");
  });

  it("ends at the limit in a red dot when the service was stopped there", async () => {
    history.points.value = minutes(420, 511);
    history.running.value = false;
    const html = await render({ stoppedAtMemory: true }), words = text(html);
    expect(html).toContain('class="chart stopped"');
    expect(html).toContain('class="end"');
    expect(words).toContain("被停掉了");
    expect(words).toMatch(/\d\d:\d\d 内存到了上限，被停掉了。/);
    expect(words).not.toContain("接近上限");
  });

  it("is one line of words when there is nothing to draw", async () => {
    history.measured.value = false;
    let words = text(await render());
    expect(words).toBe("用量 这里的平台还给不出用量曲线，升级以后才有。");
    history.measured.value = true; history.running.value = false;
    const html = await render();
    words = text(html);
    expect(words).toBe("用量 服务没在运行，没有读数。");
    expect(html).not.toContain("aria-pressed");
    history.running.value = true; history.error.value = "连不上运行服务的那一部分";
    expect(text(await render())).toContain("读不到用量：连不上运行服务的那一部分");
  });
});
