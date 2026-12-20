import { beforeEach, describe, expect, it, vi } from "vitest";
import { setLocale } from "@/i18n";
import type { UnitNotice } from "@/api/webUnits";
import { NEWS_POLL_MS } from "@/agent/awayNews";
import { mergedNotice, type Notice } from "@/agent/notifications";
import { createServiceWatch, serviceNotice, type ServiceWatchDeps } from "./serviceNews";

// The unit line's 2.3: what becomes of a standing service by itself, told by a
// system notification while the page is not being looked at.

beforeEach(async () => { await setLocale("zh-CN"); });

const notice = (id: string, extra: Partial<UnitNotice> = {}): UnitNotice => ({ id, unit_id: "wu_1", name: "订单接口", agent: "ag_1", kind: "gave-up", version: 4, at: "2026-11-26T08:00:00Z", ...extra });

describe("what is said of a service (58, 61)", () => {
  it("is the service and what became of it, then its version and why", () => {
    expect(serviceNotice(notice("n1", { reason: { code: "SERVICE_OUT_OF_MEMORY", message: "" } }), "finished")).toEqual({
      key: "service:n1", kind: "finished", what: "停了，没有再拉起", count: "停了", family: "webServicePanel.notice.tally",
      title: "订单接口 · 停了，没有再拉起", body: "v4.0.0 · 内存不够，被停掉了。", sessionId: "", service: "wu_1",
    });
    const back = serviceNotice(notice("n3", { kind: "rolled-back", version: 8, restored_version: 7, reason: { code: "HEALTH_CHECK_FAILED", message: "" } }), "finished");
    expect(back).toMatchObject({ title: "订单接口 · 新的一版没启动起来，已退回", body: "v8.0.0 健康检查没过，现在是 v7.0.0。" });
    expect(serviceNotice(notice("n4", { kind: "rolled-back", version: undefined }), "finished")).toMatchObject({ title: "订单接口 · 新的一版没启动起来，已退回", body: "" });
    const unused = serviceNotice(notice("n9", { kind: "not-used", version: 8, restored_version: 7, reason: { code: "BUILD_FAILED", message: "" } }), "finished");
    expect(unused).toMatchObject({ title: "订单接口 · 新的一版没换上", body: "v8.0.0 构建没过，v7.0.0 照常运行。", count: "没换上新的一版" });
    expect(serviceNotice(notice("n5", { kind: "renamed" }), "finished")).toBeNull();
  });
  it("is not told of a service whose time ran out: its page says so", () => {
    expect(serviceNotice(notice("n2", { kind: "expired", version: undefined }), "waiting")).toBeNull();
  });
  it("says when putting its data back was cut off, and what to do, whatever the kind is called", () => {
    const said = { title: "订单接口 · 恢复数据被打断，服务停着", body: "再恢复一次，或者直接启动。", service: "wu_1" };
    expect(serviceNotice(notice("n6", { kind: "restore-interrupted" }), "finished")).toMatchObject(said);
    expect(serviceNotice(notice("n7", { kind: "gave-up", reason: { code: "RESTORE_INTERRUPTED", message: "" } }), "finished")).toMatchObject(said);
    expect(serviceNotice(notice("n8", { kind: "stopped-somehow", reason: { code: "RESTORE_INTERRUPTED", message: "" } }), "finished")).toMatchObject(said);
  });
  it("says that the Agent on it looks into it, and leads to that conversation; else to the service", () => {
    const oom = { reason: { code: "SERVICE_OUT_OF_MEMORY", message: "" } };
    expect(serviceNotice(notice("w1", { ...oom, wake: { state: "asked", session: "s_9" } }), "finished", "代码讲解")).toMatchObject({ body: "v4.0.0 · 内存不够，被停掉了。代码讲解正在排查。", sessionId: "s_9", service: undefined });
    expect(serviceNotice(notice("w2", { ...oom, wake: { state: "asking" } }), "finished", "代码讲解")).toMatchObject({ body: "v4.0.0 · 内存不够，被停掉了。代码讲解正在排查。", sessionId: "", service: "wu_1" });
    expect(serviceNotice(notice("w5", { ...oom, wake: { state: "done", session: "s_9", requests: 1 } }), "finished", "代码讲解")).toMatchObject({ body: "v4.0.0 · 内存不够，被停掉了。代码讲解排查完了。", sessionId: "s_9" });
    expect(serviceNotice(notice("w3", { ...oom, wake: { state: "capped", limit: 3 } }), "finished")).toMatchObject({ body: "v4.0.0 · 内存不够，被停掉了。今天的 3 次已经用完，没有叫 Agent。", sessionId: "", service: "wu_1" });
    // Switched off: as if there were no asking at all.
    expect(serviceNotice(notice("w6", { ...oom, wake: { state: "off" } }), "finished")).toMatchObject({ body: "v4.0.0 · 内存不够，被停掉了。", service: "wu_1" });
    expect(serviceNotice(notice("w4", { wake: { state: "later-kind", session: "s_9" } }), "finished")).toMatchObject({ body: "v4.0.0。", sessionId: "" });
  });
  it("leaves its owner's proposed versions as they were told", () => {
    const proposed = serviceNotice(notice("p1", { kind: "proposed", version: 5 }), "waiting");
    expect(proposed).toMatchObject({ body: "Web 服务 · v5.0.0", sessionId: "", service: "wu_1" });
    expect(proposed?.title).toMatch(/^订单接口 · /);
  });
  it("goes out as one with others of its kind, under the services' title, to their list", async () => {
    const told = [serviceNotice(notice("n1"), "finished")!, serviceNotice(notice("n2", { name: "报表导出" }), "finished")!, serviceNotice(notice("n3", { kind: "rolled-back", version: 5, restored_version: 4 }), "finished")!];
    expect(mergedNotice(told)).toEqual({ title: "3 个 Web 服务有新情况", body: "2 个停了，1 个退回了上一版。", sessionId: "", service: "list" });
    await setLocale("en");
    const english = [serviceNotice(notice("n1"), "finished")!, serviceNotice(notice("n3", { kind: "rolled-back", version: 5, restored_version: 4 }), "finished")!];
    expect(mergedNotice(english)).toEqual({ title: "News of 2 Web services", body: "1 stopped, 1 went back a version.", sessionId: "", service: "list" });
  });
});

function harness() {
  let now = 0;
  const timers: { at: number; run: () => void }[] = [];
  const answers: (readonly UnitNotice[] | Error)[] = [], pushed: (Notice | null)[] = [];
  let wanted = true;
  const deps: ServiceWatchDeps = {
    notices: vi.fn(async () => { const next = answers.shift() ?? []; if (next instanceof Error) throw next; return next; }),
    push: (one) => { pushed.push(one); },
    wanted: () => wanted,
    kind: () => "finished",
    later: (run, ms) => { const timer = { at: now + ms, run }; timers.push(timer); return timer; },
    cancel: (handle) => { const at = timers.indexOf(handle as never); if (at >= 0) timers.splice(at, 1); },
  };
  async function pass(ms = NEWS_POLL_MS) {
    now += ms;
    const due = timers.filter((timer) => timer.at <= now);
    for (const timer of due) timers.splice(timers.indexOf(timer), 1);
    for (const timer of due) timer.run();
    for (let i = 0; i < 6; i += 1) await new Promise((resolve) => setTimeout(resolve, 0));
  }
  return { watch: createServiceWatch(deps), deps, answers, pushed, pass, timers, want: (on: boolean) => { wanted = on; } };
}

describe("a service's notices while the page is not being looked at", () => {
  it("are what came after it was left, each told once", async () => {
    const h = harness();
    h.answers.push([notice("old")], [notice("new"), notice("old")], [notice("new"), notice("old")]);
    h.watch.leave();
    await h.pass(0);
    expect(h.deps.notices).toHaveBeenCalledTimes(1); expect(h.pushed).toEqual([]);
    await h.pass();
    expect(h.pushed.map((one) => one?.key)).toEqual(["service:new"]);
    await h.pass();
    expect(h.deps.notices).toHaveBeenCalledTimes(3); expect(h.pushed).toHaveLength(1);
  });
  it("are not asked for while the page is looked at, or with notifications off", async () => {
    const h = harness();
    h.watch.leave(); await h.pass(0);
    h.watch.back(); await h.pass(); await h.pass();
    expect(h.deps.notices).toHaveBeenCalledTimes(1); expect(h.timers).toEqual([]);
    h.want(false); h.watch.leave(); await h.pass(0); await h.pass();
    expect(h.deps.notices).toHaveBeenCalledTimes(1);
  });
  it("are asked for again after a failed look, and no more where there are none to ask for", async () => {
    const h = harness();
    h.answers.push(Object.assign(new Error("x"), { status: 502 }), [notice("old")], Object.assign(new Error("FEATURE_DISABLED"), { status: 503 }));
    h.watch.leave(); await h.pass(0); await h.pass(); await h.pass();
    expect(h.deps.notices).toHaveBeenCalledTimes(3);
    await h.pass(); await h.pass();
    expect(h.deps.notices).toHaveBeenCalledTimes(3); expect(h.pushed).toEqual([]);
  });
  it("wait a moment for the conversation the Agent is asked in, and no longer", async () => {
    const at = "2026-11-27T08:00:00Z", asked = Date.parse(at);
    const h = harness();
    h.deps.now = () => asked + 5_000;
    h.answers.push([], [notice("w", { at, wake: { state: "asking" } })], [notice("w", { at, wake: { state: "asked", session: "s_1" } })]);
    h.watch.leave(); await h.pass(0);
    await h.pass();
    expect(h.pushed).toEqual([]);
    await h.pass();
    expect(h.pushed.map((one) => [one?.key, one?.sessionId])).toEqual([["service:w", "s_1"]]);
    // One whose conversation never comes is told all the same.
    const late = harness();
    late.deps.now = () => asked + 31_000;
    late.answers.push([], [notice("v", { at, wake: { state: "asking" } })]);
    late.watch.leave(); await late.pass(0); await late.pass();
    expect(late.pushed.map((one) => [one?.key, one?.sessionId])).toEqual([["service:v", ""]]);
  });
  it("take what is there afresh each time it is left: what came while it was looked at was seen", async () => {
    const h = harness();
    h.answers.push([], [notice("while-looked-at")], [notice("while-looked-at")], [notice("later"), notice("while-looked-at")]);
    h.watch.leave(); await h.pass(0);
    h.watch.back();
    h.watch.leave(); await h.pass(0); await h.pass(); await h.pass();
    expect(h.pushed.map((one) => one?.key)).toEqual(["service:later"]);
  });
});
