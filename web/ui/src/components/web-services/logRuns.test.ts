import { afterEach, describe, expect, it } from "vitest";
import { effectScope, nextTick, reactive } from "vue";
import { runFileName, runStart, useLogRun } from "./logRuns";

const scopes: ReturnType<typeof effectScope>[] = [];
afterEach(() => { for (const scope of scopes.splice(0)) scope.stop(); });
function mount() {
  const scope = effectScope(); scopes.push(scope);
  const item = reactive({ key: "unit:u1", generation: 3 });
  const run = scope.run(() => useLogRun(() => item))!;
  return { item, run };
}
const current = (has_previous?: boolean) => ({ generation: 3, from_cursor: "", next_cursor: "c", truncated: false, eof: false, run: "current" as const, ...(has_previous === undefined ? {} : { has_previous }) });

describe("which run of a log is on show", () => {
  it("offers the run before once the current run's pages say it is kept, and not before", async () => {
    const { run } = mount();
    expect(run.which.value).toBe("current"); expect(run.offered.value).toBe(false);
    run.seen(current()); expect(run.offered.value).toBe(false);
    run.seen(current(true)); expect(run.offered.value).toBe(true);
    // A page of the run before says nothing of whether there is one before that.
    run.which.value = "previous"; run.seen({ ...current(), run: "previous" }); expect(run.offered.value).toBe(true);
    run.which.value = "current"; run.seen(current(false)); expect(run.offered.value).toBe(false);
  });
  it("never offers it where the server does not tell runs apart", () => {
    const { run } = mount();
    run.seen({ generation: 3, from_cursor: "", next_cursor: "c", truncated: false, eof: false }); run.seen(null);
    expect(run.offered.value).toBe(false);
  });
  it("shows the current run of another start, and of another service, forgetting what it knew of the one before", async () => {
    const { item, run } = mount();
    run.seen(current(true)); run.which.value = "previous";
    item.generation = 4; await nextTick();
    expect(run.which.value).toBe("current"); expect(run.offered.value).toBe(true);
    run.which.value = "previous"; item.key = "unit:u2"; await nextTick();
    expect(run.which.value).toBe("current"); expect(run.offered.value).toBe(false);
  });
});

describe("what is said of a run", () => {
  it("knows when it began where its page says", () => {
    expect(runStart({ started_at: "2026-12-04T09:00:00Z" })).toBe(Date.parse("2026-12-04T09:00:00Z"));
    expect(runStart({})).toBeUndefined(); expect(runStart({ started_at: "nonsense" })).toBeUndefined(); expect(runStart(null)).toBeUndefined();
  });
  it("is saved under the service's name, its start, and whether it is the one before", () => {
    expect(runFileName("订单/服务:1", 7, "current")).toBe("订单-服务-1-7.log");
    expect(runFileName("orders", 6, "previous")).toBe("orders-6-previous.log");
  });
});
