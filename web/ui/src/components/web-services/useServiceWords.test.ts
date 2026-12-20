import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import type { BuildRun, UnitVersion } from "@/api/webUnits";
import { siteItem, unitItem, type ServiceItem } from "./model";
import { aBuild, aSite, aUnit, aVersion, at, DAY, HOUR, MINUTE, NOW } from "./testing";
import { useServiceWords } from "./useServiceWords";

let words: ReturnType<typeof useServiceWords>;
beforeEach(async () => {
  vi.useFakeTimers(); vi.setSystemTime(NOW); await setLocale("zh-CN");
  await renderToString(createSSRApp({ setup() { words = useServiceWords(); return () => h("i"); } }).use(i18n));
});
afterEach(() => vi.useRealTimers());
const unit = (extra: Parameters<typeof aUnit>[0] = {}): ServiceItem => unitItem(aUnit(extra));

describe("the line under a service's name", () => {
  it("is what it is written in, which version, and the last thing that happened", () => {
    expect(words.subLine(unit({ started_at: at(2 * HOUR) }), NOW)).toBe("Java 17 · v7.0.0 · 2 小时前启动");
    expect(words.subLine(unit({ activation: { version: 8, state: "building", at: at(), build: aBuild(1) } }), NOW)).toBe("Java 17 · v7.0.0 · 正在构建 v8.0.0：构建");
    expect(words.subLine(unit({ activation: { version: 8, state: "restoring", at: at() } }), NOW)).toBe("Java 17 · v7.0.0 · v8.0.0 没启动起来，正在退回");
    expect(words.subLine(unit({ latest_version: 8 }), NOW)).toBe("Java 17 · v7.0.0 · 最新是 v8.0.0");
    expect(words.subLine(unit({ state: "failed", running: false, current_version: 2, latest_version: 2, last_error: { code: "SERVICE_OUT_OF_MEMORY", message: "" } }), NOW)).toBe("Java 17 · v2.0.0 · 内存不够，被停掉了");
    expect(words.subLine(unit({ state: "stopped", running: false }), NOW)).toBe("Java 17 · v7.0.0");
  });
  it("is shorter on a phone", () => {
    expect(words.subLine(unit(), NOW, true)).toBe("Java 17 · v7.0.0");
    expect(words.subLine(unit({ activation: { version: 8, state: "building", at: at(), build: aBuild(1) } }), NOW, true)).toBe("Java 17 · 正在构建 v8.0.0");
    expect(words.subLine(siteItem(aSite()), NOW, true)).toBe("Python 3.11 · 还剩 23 小时");
  });
  it("says of a conversation's own that it goes with it, and how long is left", () => {
    expect(words.subLine(siteItem(aSite()), NOW)).toBe("Python 3.11 · 随会话删除 · 还剩 23 小时");
    expect(words.subLine(siteItem(aSite({ lease_expires_at: at(1) })), NOW)).toBe("Python 3.11 · 随会话删除 · 时间到了");
  });
  it("reads as one sentence to a screen reader", () => {
    expect(words.rowLabel(unit({ started_at: at(2 * HOUR) }), NOW)).toBe("Orders，正在运行，Java 17 · v7.0.0 · 2 小时前启动");
  });
});

describe("the top of a service's page", () => {
  it("says how it is, which version, and for how long", () => {
    expect([words.headline(unit()), words.statusLine(unit(), NOW)]).toEqual(["正在运行", "v7.0.0 · 已连续运行 3 天"]);
    expect(words.statusLine(unit({ started_at: at(20_000) }), NOW)).toBe("v7.0.0 · 刚刚启动"); expect(words.statusLine(unit({ started_at: at(61_000) }), NOW)).toBe("v7.0.0 · 已连续运行 1 分钟");
    // Not answering: after three checks in a row, at the path it is asked at (58).
    const unhealthy = (extra: Parameters<typeof unit>[0] = {}) => unit({ state: "degraded", last_error: { code: "HEALTH_CHECK_FAILED", message: "" }, ...extra });
    expect([words.headline(unhealthy()), words.statusLine(unhealthy({ last_health_check: { checked_at: at(4000), relative_path: "/health" } }), NOW)]).toEqual(["没有响应", "v7.0.0 · 健康检查 /health 连续 3 次没过"]);
    expect(words.statusLine(unhealthy(), NOW)).toBe("v7.0.0 · 健康检查 / 连续 3 次没过");
    // Being looked at again after Pogo started, or brought back after it exited, it says why in its own words.
    expect(words.statusLine(unhealthy({ state: "reconciling" }), NOW)).toBe("v7.0.0 · 健康检查没过");
    expect(words.headline(unit({ state: "failed", last_error: { code: "SERVICE_OUT_OF_MEMORY", message: "" } }))).toBe("出错了：内存不够，被停掉了");
    // That it was not built is not said twice; why is, where there is more to it.
    const notBuilt = (code: string) => unit({ state: "failed", running: false, current_version: 1, latest_version: 1, last_error: { code, message: "" } });
    expect([words.headline(notBuilt("BUILD_FAILED")), words.subLine(notBuilt("BUILD_FAILED"), NOW)]).toEqual(["没构建成功", "Java 17 · v1.0.0"]);
    expect([words.headline(notBuilt("BUILD_TIMEOUT")), words.subLine(notBuilt("BUILD_TIMEOUT"), NOW)]).toEqual(["没构建成功：构建超过了时间上限", "Java 17 · v1.0.0 · 构建超过了时间上限"]);
    const swapping = unit({ state: "stopping", latest_version: 8, activation: { version: 8, state: "activating", at: at(12_000) } });
    // While another version is put in its place, the one that runs says so first (58).
    expect([words.headline(swapping), words.statusLine(swapping, NOW)]).toEqual(["正在启动", "v7.0.0 · 正在换上 v8.0.0，已等 12 秒"]);
    expect(words.statusLine(unit({ state: "starting", activation: { version: 7, state: "activating", at: at(12_000) } }), NOW)).toBe("v7.0.0 · 已等 12 秒");
    // Starting: since the start was asked for, and how long it may take where that is known.
    expect(words.statusLine(unit({ state: "starting", activation: { version: 7, state: "activating", at: at(12_000) } }), NOW, 120)).toBe("v7.0.0 · 已等 12 秒，最多等 120 秒");
    expect(words.statusLine(unit({ state: "starting", started_at: at(5_000) }), NOW, 60)).toBe("v7.0.0 · 已等 5 秒，最多等 60 秒");
    expect(words.statusLine(unit({ state: "starting", started_at: undefined }), NOW, 60)).toBe("v7.0.0");
  });
});

describe("a version", () => {
  it("is called what its author wrote, or where it came from", () => {
    expect(words.versionTitle(aVersion(7, { note: "给富化接口加上超时" }))).toBe("给富化接口加上超时");
    expect((["new", "import", "keep", "edit", "agent", "copy", "later"] as UnitVersion["source"][]).map(source => words.versionTitle(aVersion(1, { source })))).toEqual(["新建", "导入的服务包", "从会话里留下来的", "在面板里改的", "Agent 提交的", "以旧的一版为准存的", "新的一版"]);
    // An Agent's is stored under its owner's name, and is the Agent's.
    expect(words.versionBy(aVersion(1, { source: "agent", created_by: "alice" }), "alice")).toBe("Agent");
  });
  it("says whose it is and what it changed", () => {
    expect([words.versionBy(aVersion(1), "alice"), words.versionBy(aVersion(1, { created_by: "alice" }), "alice"), words.versionBy(aVersion(1, { created_by: "bob" }), "alice")]).toEqual(["你", "你", "bob"]);
    expect(words.versionSize(aVersion(1, { base: 0, modified: 58, files: 58 }))).toBe("58 个文件");
    expect(words.versionSize(aVersion(5, { added: 1, modified: 2, deleted: 1 }))).toBe("改了 4 个文件");
  });
  it("says what became of one that did not make it", () => {
    expect(words.versionFate(aVersion(7))).toBe("");
    expect(words.versionFate(aVersion(8, { outcome: { state: "failed", at: at(), error: { code: "BUILD_FAILED", message: "" } } }))).toBe("没构建成功，没有换上");
    expect(words.versionFate(aVersion(8, { outcome: { state: "failed", at: at(), error: { code: "HEALTH_CHECK_FAILED", message: "" } } }))).toBe("没启动起来");
    // How it was built is there where a build of it is kept, and went well.
    const run = (extra: Partial<BuildRun> = {}) => ({ ...aBuild(3, { state: "succeeded", tests: { passed: 14, failed: 0, skipped: 1 }, ...extra }) });
    const built = run(); built.steps[1].started_at = at(20_000); built.steps[1].finished_at = at(6000);
    expect(words.versionMade(aVersion(7), built)).toEqual(["构建 14 秒", "测试 14 / 14"]); expect(words.versionMade(aVersion(7), { ...built, tests: undefined })).toEqual(["构建 14 秒"]);
    // One with nothing to build was still tested.
    expect(words.versionMade(aVersion(7), { ...built, steps: built.steps.filter(step => step.kind !== "build") })).toEqual(["测试 14 / 14"]);
    expect(words.versionMade(aVersion(7), undefined)).toEqual([]); expect(words.versionMade(aVersion(7), { ...built, reused: true })).toEqual([]); expect(words.versionMade(aVersion(7), { ...built, state: "failed" })).toEqual([]);
    expect(words.versionMade(aVersion(8, { outcome: { state: "rolled-back", at: at() } }), built)).toEqual([]);
    expect(words.versionFate(aVersion(8, { outcome: { state: "rolled-back", at: at(), restored: 7 } }))).toBe("没启动起来，已退回 v7.0.0");
  });
});

describe("a build's steps", () => {
  it("have their own words, and a number where there are several of a kind", () => {
    const run = aBuild(1);
    expect(run.steps.map(step => words.stepName(step, run.steps))).toEqual(["取源码", "构建", "测试", "启动并检查"]);
    const two = [run.steps[0], run.steps[1], { ...run.steps[1] }, run.steps[3]];
    expect(two.map(step => words.stepName(step, two))).toEqual(["取源码", "构建 1", "构建 2", "启动并检查"]);
  });
  it("say how long they took in the app's own way", () => {
    expect([words.seconds(0.4), words.seconds(13), words.seconds(124), words.seconds(undefined)]).toEqual(["不到 1 秒", "13 秒", "2 分 4 秒", ""]);
  });
  it("is said in the languages that count differently, too", async () => {
    await setLocale("en");
    expect(words.subLine(siteItem(aSite({ lease_expires_at: at(-HOUR - 2 * MINUTE) })), NOW)).toBe("Python 3.11 · Deleted with the conversation · 1 hour left");
    expect(words.versionSize(aVersion(5, { modified: 1 }))).toBe("1 file changed");
    expect(words.statusLine(unit({ started_at: at(DAY * 3) }), NOW)).toBe("v7.0.0 · up for 3 days");
  });
});
