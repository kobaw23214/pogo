import { describe, expect, it } from "vitest";
import type { BuildStepState, UnitVersionDetail } from "@/api/webUnits";
import { baseStatus, buildPrints, commandLine, comparedWith, languageName, newerBuild, outcomeRun, railMark, railMarks, runningCount, serviceOpens, serviceStatus, shortDigest, shortPath, siteItem, sortServices, standsAlone, startLine, stepSeconds, timeLeft, unitItem, upFor, versionAction, versionInUse, versionTrouble, type ServiceItem } from "./model";
import { aBuild, aSite, aUnit, aVersion, at, DAY, HOUR, MINUTE, NOW } from "./testing";

const unit = (extra: Parameters<typeof aUnit>[0] = {}) => unitItem(aUnit(extra));
const word = (item: ServiceItem) => [serviceStatus(item).key, serviceStatus(item).dot];

describe("how a service is, in one dot and one word", () => {
  it("is the table of board 56", () => {
    expect(word(unit())).toEqual(["running", "running"]);
    // Building a version: the dot keeps saying that the old one runs.
    expect(word(unit({ activation: { version: 8, state: "building", at: at(), build: aBuild(1) } }))).toEqual(["building", "running"]);
    expect(word(unit({ state: "degraded" }))).toEqual(["unresponsive", "attention"]);
    expect(word(unit({ state: "reconciling" }))).toEqual(["unresponsive", "attention"]);
    expect(word(unit({ state: "starting" }))).toEqual(["starting", "starting"]);
    expect(word(unit({ state: "stopped", running: false }))).toEqual(["stopped", "stopped"]);
    expect(word(unit({ state: "failed", running: false, last_error: { code: "SERVICE_OUT_OF_MEMORY", message: "" } }))).toEqual(["failed", "failed"]);
    expect(word(unit({ state: "failed", running: false, generation: 0, last_error: { code: "BUILD_FAILED", message: "" } }))).toEqual(["notBuilt", "stopped"]);
    expect(word(unit({ state: "stopped", running: false, generation: 0 }))).toEqual(["neverStarted", "stopped"]);
    expect(word(unit({ state: "deleting" }))).toEqual(["deleting", "stopped"]);
  });
  it("says a version is being put into use while the old one is stopped for it", () => {
    expect(baseStatus(unit({ state: "stopping", activation: { version: 8, state: "activating", at: at() } })).key).toBe("starting");
    expect(baseStatus(unit({ state: "stopping" })).key).toBe("stopping");
    // The build that puts it into use can be past building before the record says so (seen on a real runner).
    expect(baseStatus(unit({ state: "stopping", activation: { version: 8, state: "building", at: at(), build: aBuild(3) } })).key).toBe("starting");
    expect(baseStatus(unitItem(aUnit({ state: "stopping", activation: { version: 8, state: "building", at: at() } }), aBuild(3))).key).toBe("starting");
    // Not for a build that puts nothing into use, one that is over, or a stop with no version on its way.
    expect(baseStatus(unit({ state: "stopping", activation: { version: 8, state: "building", at: at(), build: aBuild(3, { activate: false }) } })).key).toBe("stopping");
    expect(baseStatus(unit({ state: "stopping", activation: { version: 8, state: "building", at: at(), build: aBuild(3, { state: "failed" }) } })).key).toBe("stopping");
    expect(baseStatus(unitItem(aUnit({ state: "stopping" }), aBuild(3))).key).toBe("stopping");
  });
  it("takes a push for newer than what the list said, and never an older one", () => {
    const listed = aBuild(1), pushed = aBuild(2, { updated_at: at(-1000) });
    expect(newerBuild(listed, pushed)).toBe(pushed);
    expect(newerBuild(pushed, listed)).toBe(pushed);
    const next = aBuild(0, { build_id: "build-2", created_at: at(-5000) });
    expect(newerBuild(next, pushed)).toBe(next);
    expect(newerBuild(undefined, undefined)).toBeUndefined();
  });
  it("does not go on saying 正在构建 for a build that is over", () => {
    expect(serviceStatus(unitItem(aUnit(), aBuild(3, { state: "failed" }))).key).toBe("running");
  });
  it("opens only what answers, while it has time", () => {
    expect(serviceOpens(unit(), NOW)).toBe(true);
    expect(serviceOpens(unit({ state: "degraded" }), NOW)).toBe(true);
    expect(serviceOpens(unit({ state: "stopped" }), NOW)).toBe(false);
    expect(serviceOpens(siteItem(aSite()), NOW)).toBe(true);
    expect(serviceOpens(siteItem(aSite({ lease_expires_at: at(1) })), NOW)).toBe(false);
    expect(serviceOpens(siteItem(aSite({ phase: "deleting" })), NOW)).toBe(false);
  });
});

describe("the list", () => {
  const items = [unit({ id: "a", name: "旧版接口", state: "stopped", running: false }), unit({ id: "b", name: "行情抓取", state: "failed", running: false }), unit({ id: "c", name: "工单看板" }), unit({ id: "d", name: "报表导出", state: "degraded" })];
  it("puts what is at rest last, by name in each", () => {
    expect(sortServices(items, "zh-CN").map(item => item.name)).toEqual(["报表导出", "工单看板", "行情抓取", "旧版接口"]);
  });
  it("counts as running what runs, answering or not", () => expect(runningCount(items)).toBe(2));
  it("marks the rail with what waits for the person before what is under way before what failed", () => {
    expect(railMarks(items)).toEqual({ running: 2, busy: 0, confirm: 0, failed: 1 });
    expect(railMark(railMarks(items))).toBe("failed");
    const building = [...items, unit({ id: "e", activation: { version: 8, state: "building", at: at(), build: aBuild(1) } })];
    expect(railMark(railMarks(building))).toBe("busy");
    expect(railMarks([{ ...unit(), awaiting: true }])).toEqual({ running: 1, busy: 0, confirm: 1, failed: 0 });
    // A version an Agent made waits for the owner: that is what the rail says first, and the row's last word.
    const waiting = unit({ pending_requests: 2 });
    expect(waiting.awaiting).toBe(true); expect(railMarks([waiting]).confirm).toBe(1); expect(serviceStatus(waiting).key).toBe("confirm"); expect(unit({ pending_requests: 0 }).awaiting).toBe(false);
    expect(railMark({ running: 0, busy: 1, confirm: 2, failed: 1 })).toBe("confirm");
    expect(railMark({ running: 3, busy: 0, confirm: 0, failed: 0 })).toBe("");
  });
});

describe("what is written", () => {
  it("names the language, never the platform's own name for the kind", () => {
    expect([languageName("java-web", "17"), languageName("go-web", "1.26"), languageName("node-web", "24"), languageName("python-web", "3.11"), languageName("rust-web")]).toEqual(["Java 17", "Go 1.26", "Node.js 24", "Python 3.11", "rust"]);
  });
  it("writes a command so that it can be read and typed", () => {
    expect(commandLine(["mvn", "-B", "-DskipTests", "package"])).toBe("mvn -B -DskipTests package");
    expect(commandLine(["sh", "-c", "echo 'a b'"])).toBe("sh -c 'echo '\\''a b'\\'''");
    // Where the manifest leaves a place for the file that is started, the file is named.
    expect(startLine({ start: ["java", "-jar", "{{ARTIFACT}}", "--port={{PORT}}"], artifact: { include: ["target/a.jar"], entry: "target/a.jar" } })).toBe("java -jar target/a.jar --port={{PORT}}");
    expect(startLine({ start: ["python3", "app.py"] })).toBe("python3 app.py");
  });
  it("shortens what is too long to read", () => {
    expect(shortDigest(`sha256:9f2c${"0".repeat(56)}a81d`)).toBe("9f2c…a81d");
    expect(shortPath("web/src/main/java/app/store/DataDir.java", 30)).toBe("web/…/store/DataDir.java");
    expect(shortPath("README.md")).toBe("README.md");
  });
  it("says how long is left, and that none is", () => {
    expect(timeLeft(at(-23 * HOUR - 20 * MINUTE), NOW)).toEqual({ unit: "hours", n: 23 });
    expect(timeLeft(at(-3 * DAY), NOW)).toEqual({ unit: "days", n: 3 });
    expect(timeLeft(at(-30_000), NOW)).toEqual({ unit: "minutes", n: 1 });
    expect(timeLeft(at(1), NOW)).toBeNull();
    expect(timeLeft("soon", NOW)).toBeNull();
  });
  it("says how long it has been up", () => {
    expect(upFor(at(3 * DAY), NOW)).toEqual({ unit: "days", n: 3 });
    expect(upFor(at(5000), NOW)).toEqual({ unit: "minutes", n: 1 });
    expect(upFor(undefined, NOW)).toBeNull();
  });
  it("times a step, also one that has not ended", () => {
    expect(stepSeconds({ started_at: at(9000), finished_at: at(0) }, NOW)).toBe(9);
    expect(stepSeconds({ started_at: at(12_000) }, NOW)).toBe(12);
    expect(stepSeconds({ started_at: "0001-01-01T00:00:00Z" }, NOW)).toBeNull();
  });
});

describe("versions", () => {
  it("offers the newer ones, the older ones that ran, and neither the current one nor one that never did", () => {
    expect(versionAction(aVersion(8), 7)).toBe("activate");
    expect(versionAction(aVersion(7), 7)).toBe("");
    expect(versionAction(aVersion(5), 7)).toBe("back");
    expect(versionAction(aVersion(4, { ready_at: undefined, outcome: { state: "failed", at: at() } }), 7)).toBe("");
    // Built, and never put into use: it can be.
    expect(versionAction(aVersion(4, { ready_at: undefined, outcome: { state: "failed", at: at() }, result: { build_id: "b", digest: "d" } }), 7)).toBe("back");
  });
  it("tells what went wrong apart", () => {
    expect(versionTrouble(aVersion(8))).toBe("");
    expect(versionTrouble(aVersion(8, { outcome: undefined }))).toBe("");
    expect(versionTrouble(aVersion(8, { outcome: { state: "failed", at: at(), error: { code: "TESTS_FAILED", message: "" } } }))).toBe("notBuilt");
    expect(versionTrouble(aVersion(8, { outcome: { state: "failed", at: at(), error: { code: "HEALTH_CHECK_FAILED", message: "" } } }))).toBe("failed");
    expect(versionTrouble(aVersion(8, { outcome: { state: "rolled-back", at: at(), restored: 7 } }))).toBe("rolledBack");
  });
  it("makes of a version that did not make it the build that says so", () => {
    expect(outcomeRun(aVersion(8))).toBeUndefined();
    const failed = outcomeRun(aVersion(8, { outcome: { state: "failed", at: at(), error: { code: "BUILD_FAILED", message: "" }, build_id: "b8", excerpt: "boom" } }))!;
    expect(failed).toMatchObject({ build_id: "b8", state: "failed", excerpt: "boom", steps: [] });
    const back = outcomeRun(aVersion(8, { outcome: { state: "rolled-back", at: at(), error: { code: "HEALTH_CHECK_FAILED", message: "" }, waited_seconds: 120, down_seconds: 124 } }))!;
    expect(back.rollback).toEqual({ state: "restored", reason: { code: "HEALTH_CHECK_FAILED", message: "" }, waited_seconds: 120, down_seconds: 124 });
    expect(back.steps.map(step => step.kind)).toEqual(["start"]);
  });
});

describe("the version in use", () => {
  it("is compared with the one it was made from, else the one before it; the first, and one whose other is gone, with none", () => {
    const detail = (extra: Partial<UnitVersionDetail>) => ({ base: 0, number: 1, files: 2, changes: [{ path: "a", status: "added" as const }, { path: "b", status: "added" as const }], ...extra });
    expect(comparedWith({ base: 3, number: 6 })).toBe(3); expect(comparedWith({ base: 0, number: 6 })).toBe(5); expect(comparedWith({ base: 0, number: 1 })).toBe(0);
    expect(standsAlone(detail({}))).toBe(true); expect(standsAlone(detail({ changes: [] }))).toBe(true);
    // A package made elsewhere says of no version that it was made from it.
    expect(standsAlone(detail({ number: 2, changes: [{ path: "a", status: "modified" }] }))).toBe(false); expect(standsAlone(detail({ number: 2, changes: [] }))).toBe(false);
    expect(standsAlone(detail({ base: 1, number: 2, changes: [{ path: "a", status: "added" }] }))).toBe(false);
    // Everything in it is new and nothing went: the one before is not kept any more.
    expect(standsAlone(detail({ base: 4, number: 25 }))).toBe(true); expect(standsAlone(detail({ number: 25 }))).toBe(true);
    expect(standsAlone(detail({ number: 25, changes: [{ path: "a", status: "added" }, { path: "c", status: "deleted" }] }))).toBe(false);
  });
  it("is the current one, once it has run", () => {
    const current = (extra: Parameters<typeof aVersion>[1] = {}) => aVersion(1, { current: true, ...extra });
    expect(versionInUse(current(), { activation: undefined })).toBe(true);
    expect(versionInUse(aVersion(2), { activation: undefined })).toBe(false);
    // It is started for the first time, and that went wrong.
    expect(versionInUse(current({ ready_at: undefined, outcome: undefined }), { activation: { version: 1, state: "building", at: at() } })).toBe(false);
    expect(versionInUse(current({ ready_at: undefined, outcome: { state: "failed", at: at(), error: { code: "BUILD_FAILED", message: "" } } }), { activation: undefined })).toBe(false);
    // It is started once more, or another is being built: it goes on being the one.
    expect(versionInUse(current(), { activation: { version: 1, state: "activating", at: at() } })).toBe(true);
    expect(versionInUse(current({ ready_at: undefined, outcome: undefined }), { activation: { version: 2, state: "building", at: at() } })).toBe(true);
  });
});

describe("between one start and the next", () => {
  const key = (item: ServiceItem) => baseStatus(item).key;
  it("a standing service that is put into another version, or back, is starting", () => {
    for (const state of ["stopping", "stopped", "failed"] as const) {
      for (const how of ["activating", "restoring"] as const) expect(key(unitItem(aUnit({ state, running: false, activation: { version: 8, state: how, at: at() } })))).toBe("starting");
      // While it is only being built, it is what it is.
      expect(key(unitItem(aUnit({ state, running: false, activation: { version: 8, state: "building", at: at() } })))).not.toBe("starting");
    }
    expect(key(unitItem(aUnit({ state: "stopping", running: false })))).toBe("stopping");
  });
  it("a conversation's own is starting, once this page asked for that", () => {
    for (const state of ["stopping", "stopped"] as const) {
      expect(key(siteItem(aSite({ state }), undefined, "restart"))).toBe("starting"); expect(key(siteItem(aSite({ state }), undefined, "start"))).toBe("starting");
      expect(key(siteItem(aSite({ state }), undefined, "stop"))).toBe(state); expect(key(siteItem(aSite({ state })))).toBe(state);
      expect(key(siteItem(aSite({ state }), aBuild(3)))).toBe("starting");
    }
    expect(key(siteItem(aSite({ state: "failed" }), undefined, "restart"))).toBe("failed");
  });
});

describe("a version that did not come to be", () => {
  const failed = (extra: object, version: object = {}) => versionTrouble(aVersion(8, { ready_at: undefined, outcome: { state: "failed", at: at(), error: { code: "PROFILE_UNAVAILABLE", message: "" }, ...extra }, ...version }));
  it("was not built when nothing of it was ever started", () => {
    expect(failed({ build_id: "b8" })).toBe("notBuilt"); expect(failed({ build_id: "b8", waited_seconds: 20 })).toBe("failed"); expect(failed({ build_id: "b8", down_seconds: 3 })).toBe("failed");
    // A plain one is not built at all, and without a build there is nothing to tell it by.
    expect(failed({ build_id: "b8" }, { builds: false })).toBe("failed"); expect(failed({})).toBe("failed");
    expect(outcomeRun(aVersion(8, { outcome: { state: "failed", at: at(), error: { code: "PROFILE_UNAVAILABLE", message: "" }, build_id: "b8" } }))?.steps).toEqual([]);
  });
  it("has something to read once a step of it printed", () => {
    const run = (...states: BuildStepState[]) => ({ ...aBuild(1), steps: (["source", "build", "test", "start"] as const).map((kind, index) => ({ kind, name: kind, state: states[index] })) });
    expect(buildPrints(run("running", "pending", "pending", "pending"))).toBe(false); expect(buildPrints(run("failed", "skipped", "skipped", "skipped"))).toBe(false);
    expect(buildPrints(run("succeeded", "running", "pending", "pending"))).toBe(true); expect(buildPrints(run("succeeded", "skipped", "failed", "skipped"))).toBe(true);
  });
});

describe("what is said first", () => {
  it("is that something waits for the person, before anything that is under way", () => {
    const waiting = { ...unitItem(aUnit({ activation: { version: 8, state: "building", at: at(), build: aBuild(1) } })), awaiting: true };
    expect(serviceStatus(waiting)).toEqual({ key: "confirm", dot: "running", tone: "accent" }); expect(serviceStatus({ ...waiting, awaiting: false }).key).toBe("building");
    expect(railMark(railMarks([waiting]))).toBe("confirm");
  });
  it("is not that it is built, of a version that is only started", () => {
    const plain = aBuild(0, { state: "preparing", steps: [{ kind: "start", name: "start", state: "running" }] });
    const item = unitItem(aUnit({ activation: { version: 8, state: "activating", at: at(), build: plain } }));
    expect(serviceStatus(item).key).toBe("running"); expect(railMark(railMarks([item]))).toBe("busy");
    // Nor while its files are being collected, which the server counts as building.
    const collected = aBuild(0, { state: "preparing", steps: [{ kind: "source", name: "source", state: "running" }, { kind: "start", name: "start", state: "pending" }] });
    const collecting = unitItem(aUnit({ activation: { version: 8, state: "building", at: at(), build: collected } }));
    expect(serviceStatus(collecting).key).toBe("running"); expect(railMark(railMarks([collecting]))).toBe("busy");
  });
});
