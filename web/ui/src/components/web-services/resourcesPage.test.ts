import { beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h, ref, shallowRef, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { tidy } from "@/components/base/testing";
import { textOf } from "@/components/markupTesting";
import type { UsageHistory, UsagePoint } from "@/api/webUnits";
import LimitsTable, { type LimitRow } from "./LimitsTable.vue";
import UsageSummary from "./UsageSummary.vue";
import { askToRaise, takeRaise } from "./resourceAsk";
import { NOW } from "./testing";

// The readings as useUsageHistory has them once the server answered, and whether it is a phone. The mocks
// are hoisted above the imports, so what they hand out is filled in once those are there.
const held = vi.hoisted(() => ({ history: null as unknown, phone: null as unknown }));
vi.mock("./useUsageHistory", () => ({ useUsageHistory: () => held.history }));
vi.mock("@/agent/phoneLayout", async original => ({ ...await original<object>(), usePhoneLayout: () => held.phone }));
const history = {
  points: shallowRef<UsagePoint[]>([]), measured: ref(true), running: ref(true), interval: ref(5), error: ref(""), loaded: ref(true), poll: vi.fn(),
};
held.history = history;
const phone = ref(false);
held.phone = phone as Ref<boolean>;

beforeEach(async () => {
  await setLocale("zh-CN");
  phone.value = false;
  history.points.value = []; history.measured.value = true; history.running.value = true; history.interval.value = 5; history.error.value = ""; history.loaded.value = true;
});

/** The choices as the page draws them: what the test reads is the value each holds, and its words. */
const ElSelect = defineComponent({
  name: "ElSelect", inheritAttrs: false, props: { modelValue: { type: Number, default: 0 } },
  setup: (props, { attrs, slots }) => () => h("div", { ...attrs, role: "combobox", "data-value": props.modelValue }, slots.default?.()),
});
const ElOption = defineComponent({
  name: "ElOption", props: { value: { type: Number, default: 0 }, label: { type: String, default: "" } },
  setup: (props, { slots }) => () => h("div", { role: "option", "data-value": props.value }, slots.default?.() ?? props.label),
});
async function render(component: unknown, props: Record<string, unknown>): Promise<string> {
  const app = createSSRApp({ render: () => h(component as never, props) }).use(i18n);
  app.component("ElSelect", ElSelect); app.component("ElOption", ElOption);
  return tidy(await renderToString(app));
}

// ── the limits ──────────────────────────────────────────────────────────────
const rows: LimitRow[] = [
  { key: "cpus", label: "CPU", value: 0, standard: 1, limit: 4, choices: [0.5, 2, 4] },
  { key: "memory_mib", label: "内存", value: 1024, standard: 512, limit: 4096, choices: [256, 1024, 4096] },
  { key: "pids", label: "线程数", value: 0, standard: 128, limit: 1024, choices: [256, 1024] },
  { key: "start_timeout_seconds", label: "启动等待", value: 0, standard: 0, choices: [30, 60] },
];
const amount = (key: string, value: number) => key === "cpus" ? `${value} 核` : key === "memory_mib" ? value >= 1024 ? `${value / 1024} GB` : `${value} MB` : key === "start_timeout_seconds" ? `${value} 秒` : String(value);
const limits = (props: Record<string, unknown> = {}) => render(LimitsTable, { rows, amount, editable: true, restarts: true, save: async () => "", saved: () => "", uid: "t", ...props });
const buttonAt = (html: string, id: string) => html.indexOf(`data-testid="${id}"`);
const buttonText = (html: string, id: string) => textOf(new RegExp(`<button[^>]*data-testid="${id}"[^>]*>[\\s\\S]*?</button>`).exec(html)?.[0] ?? "");

describe("the limits of a 资源 page (the user's word on 11-27)", () => {
  it("are a table of words, read only, with what nobody set marked 默认, and 修改 at its head", async () => {
    const html = await limits(), words = textOf(html);
    expect(words).toBe("限额 修改 CPU 1 核 默认 内存 1 GB 线程数 128 默认 启动等待 默认");
    expect(html).toContain('data-testid="web-service-limits-edit"');
    expect(html).not.toContain('role="combobox"'); expect(html).not.toContain("web-service-limits-save");
    // Whoever may not change them sees the table alone.
    const theirs = await limits({ editable: false });
    expect(theirs).not.toContain("web-service-limits-edit"); expect(textOf(theirs)).toContain("内存 1 GB");
  });

  it("open as the choices, with 保存并重启 under a line that says it is down a few seconds, and 取消", async () => {
    const html = await limits({ editing: true }), words = textOf(html);
    expect(html).not.toContain("web-service-limits-edit");
    for (const row of rows) expect(html).toContain(`data-testid="web-service-resource-${row.key}"`);
    expect(html).toMatch(/data-testid="web-service-resource-memory_mib"[^>]*data-value="1024"|data-value="1024"[^>]*data-testid="web-service-resource-memory_mib"/);
    // The default is the first choice, said as what it comes to.
    expect(words).toContain("CPU 1 核 默认");
    expect(words).toContain("保存后会重启这个服务，中间会断几秒。");
    expect(buttonText(html, "web-service-limits-save")).toBe("保存并重启"); expect(buttonText(html, "web-service-limits-cancel")).toBe("取消");
    // On a wide page 取消 comes first, the way the panel's feet have it.
    expect(buttonAt(html, "web-service-limits-cancel")).toBeLessThan(buttonAt(html, "web-service-limits-save"));
  });

  it("say only 保存 where saving restarts nothing", async () => {
    const html = await limits({ editing: true, restarts: false });
    expect(textOf(html)).not.toContain("会重启");
    expect(buttonText(html, "web-service-limits-save")).toBe("保存");
  });

  it("stand one under another on a phone, the likeliest on top and 取消 at the foot (66)", async () => {
    phone.value = true;
    const html = await limits({ editing: true });
    expect(buttonAt(html, "web-service-limits-save")).toBeLessThan(buttonAt(html, "web-service-limits-cancel"));
  });
});

describe("a raise asked for elsewhere", () => {
  it("is taken by that service's page once", () => {
    askToRaise("unit:u1", "memory_mib");
    expect(takeRaise("unit:u2")).toBe("");
    expect(takeRaise("unit:u1")).toBe("memory_mib");
    expect(takeRaise("unit:u1")).toBe("");
  });
});

// ── the overview's line ─────────────────────────────────────────────────────
const MIB = 1 << 20;
const reading = (ago: number, memory: number, extra: Partial<UsagePoint> = {}): UsagePoint => ({
  at: NOW - ago * 1000, generation: 1, cpu_percent: 12, memory_bytes: memory * MIB, memory_limit_bytes: 512 * MIB, pids: 31, pids_limit: 128, ...extra,
});
/** Ten minutes of readings every five seconds, memory going from one figure to another. */
const minutes = (from: number, to: number) => Array.from({ length: 121 }, (_, i) => reading((120 - i) * 5, from + ((to - from) * i) / 120));
const load = () => new Promise<UsageHistory>(() => {});
const summary = (props: Record<string, unknown> = {}) => render(UsageSummary, { source: "unit:u1", load, cpuLimit: 1, ...props });

describe("what a service uses, in its overview", () => {
  it("is one line of figures, each now against its limit, and the way to the curves", async () => {
    history.points.value = minutes(200, 236);
    const html = await summary();
    expect(textOf(html)).toBe("用量 看曲线 CPU 0.12 / 1 核 内存 236 / 512 MB 线程数 31 / 128");
    expect(html.match(/class="spark"/g)).toHaveLength(3);
    // Not what the 资源 page has: no window, no table, no sentence near a limit.
    expect(html).not.toContain("aria-pressed"); expect(html).not.toContain("web-service-usage-table-toggle"); expect(html).not.toContain("web-service-usage-near");
  });

  it("is amber near a limit, and red where it was stopped at it", async () => {
    history.points.value = minutes(380, 440);
    let html = await summary();
    expect(html).toMatch(/class="cell near"[^>]*data-testid="web-service-usage-now-memory"/);
    expect(textOf(html)).toContain("内存 440 / 512 MB 接近上限");
    history.points.value = minutes(420, 511); history.running.value = false;
    html = await summary({ stoppedAtMemory: true });
    expect(html).toMatch(/class="cell stopped"[^>]*data-testid="web-service-usage-now-memory"/);
    expect(textOf(html)).toMatch(/服务已经停了，这是 \d\d:\d\d:\d\d 的读数。$/);
  });

  it("is a line of words where there are no figures", async () => {
    history.measured.value = false;
    expect(textOf(await summary())).toBe("用量 看曲线 这里的平台还给不出用量曲线，升级以后才有。");
    history.measured.value = true;
    expect(textOf(await summary())).toBe("用量 看曲线 正在等第一次读数（每 5 秒一次）。");
    history.running.value = false;
    expect(textOf(await summary())).toBe("用量 看曲线 服务没在运行，没有读数。");
  });
});
