import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
const fetchResponse = vi.fn();
let units: typeof import("./webUnits");
beforeEach(async () => {
  vi.resetModules(); fetchResponse.mockReset().mockImplementation(async () => new Response("{}", { status: 200 }));
  vi.stubGlobal("location", { origin: "http://pogo.test", href: "http://pogo.test/", search: "", pathname: "/" });
  vi.stubGlobal("sessionStorage", { getItem: () => "test-host-token", setItem() {} });
  vi.stubGlobal("fetch", fetchResponse); units = await import("./webUnits");
});
afterEach(() => vi.unstubAllGlobals());
const asked = (n = 0) => ({ path: fetchResponse.mock.calls[n]![0] as string, method: fetchResponse.mock.calls[n]![1].method as string, body: fetchResponse.mock.calls[n]![1].body as string | undefined });

describe("the routes of standing services", () => {
  it("starts, reads and stops a preview using the same session-relative copy", async () => {
    const api = units.webUnitsApi, root = "work/site", id = "u/1";
    await api.startWorkspacePreview(id, "s1", root, "open");
    await api.workspacePreview(id, "s1", root);
    await api.stopWorkspacePreview(id, "s1", root, "close");
    const path = "/api/web-units/u%2F1/workspace/preview";
    expect(asked()).toEqual({path, method:"POST", body:JSON.stringify({session_id:"s1",project_root:root,operation_id:"open"})});
    expect(asked(1)).toEqual({path:path+"?session_id=s1&project_root=work%2Fsite", method:"GET", body:undefined});
    expect(asked(2)).toEqual({path, method:"DELETE", body:JSON.stringify({session_id:"s1",project_root:root,operation_id:"close"})});
  });

  it("asks for all of the account's, and encodes what goes into a path", async () => {
    await units.webUnitsApi.list();
    expect(asked()).toEqual({ path: "/api/web-units", method: "GET", body: undefined });
    await units.webUnitsApi.setSecret("unit/1", "A B", "value");
    expect(asked(1)).toEqual({ path: "/api/web-units/unit%2F1/secrets/A%20B", method: "PUT", body: JSON.stringify({ value: "value" }) });
    await units.webUnitsApi.file("u", 7, "web/a b.txt");
    expect(asked(2).path).toBe("/api/web-units/u/versions/7/files?path=web%2Fa+b.txt");
    await units.webUnitsApi.diff("u", 8, 5, "x");
    expect(asked(3).path).toBe("/api/web-units/u/versions/8/diff?base=5&path=x");
    await units.webUnitsApi.logs("u", "previous", "");
    expect(asked(4).path).toBe("/api/web-units/u/logs?start=previous&limit_bytes=65536");
  });
  it("opens a copy in the real session, writes its candidates and preserves editor revisions", async () => {
    const host = units.webUnitsApi, folder = "web/Orders Board";
    await host.workspaceOpen("u/1", "s/1", "open");
    expect(asked()).toEqual({ path: "/api/web-units/u%2F1/workspace/open", method: "POST", body: JSON.stringify({ session_id: "s/1", operation_id: "open" }) });
    await host.workspaceOpen("u/1", "s/1", "choose", folder);
    expect(JSON.parse(asked(1).body!)).toMatchObject({ project_root: folder, operation_id: "choose" });
    await host.workspaceCopy("s/1", folder);
    expect(asked(2).path).toBe("/api/sessions/s%2F1/web-service-copy?panel_path=web%2FOrders+Board");
    await host.workspaceBuild("u/1", "s/1", folder, "check", "test");
    expect(asked(3).path).toBe("/api/web-units/u%2F1/workspace/builds");
    expect(JSON.parse(asked(3).body!)).toEqual({ session_id: "s/1", project_root: folder, operation_id: "check", purpose: "test" });
    const body = { session_id: "s/1", project_root: folder, operation_id: "save", based_on: 2, resolved_against: 3, note: "merged" };
    await host.workspaceVersion("u/1", body);
    expect(asked(4)).toEqual({ path: "/api/web-units/u%2F1/workspace/versions", method: "POST", body: JSON.stringify(body) });
    await host.editors("u/1"); await host.setEditors("u/1", 5, ["id-02"]);
    expect(asked(5)).toEqual({ path: "/api/web-units/u%2F1/editors", method: "GET", body: undefined });
    expect(asked(6)).toEqual({ path: "/api/web-units/u%2F1/editors", method: "PUT", body: JSON.stringify({ revision: 5, editors: ["id-02"] }) });
  });
  it("sends what the server reads, and no field it does not know", async () => {
    await units.webUnitsApi.create({ name: "看板", profile: "node-web", version: "24", agent: "ag_1" });
    expect(asked()).toEqual({ path: "/api/web-units", method: "POST", body: JSON.stringify({ name: "看板", profile: "node-web", version: "24", agent: "ag_1" }) });
    await units.webUnitsApi.edit("u", { base: 7, note: "n", files: [{ path: "a", content: "b" }], deleted: [] });
    expect(JSON.parse(asked(1).body!)).toEqual({ base: 7, note: "n", files: [{ path: "a", content: "b" }], deleted: [] });
    await units.webUnitsApi.setConfig("u", { env: { A: null }, resources: { cpus: 2 } });
    expect(asked(2)).toMatchObject({ method: "PATCH", body: JSON.stringify({ env: { A: null }, resources: { cpus: 2 } }) });
    await units.webUnitsApi.keep("s1", "ws_1");
    expect(asked(3)).toEqual({ path: "/api/sessions/s1/web-services/ws_1/keep", method: "POST", body: "{}" });
    await units.webUnitsApi.activate("u", 5);
    expect(asked(4)).toEqual({ path: "/api/web-units/u/versions/5/activate", method: "POST", body: "{}" });
    await units.webUnitsApi.copy("u", 5, 7, "以第 5 版为准");
    expect(asked(5)).toEqual({ path: "/api/web-units/u/versions/5/copy", method: "POST", body: JSON.stringify({ base: 7, note: "以第 5 版为准" }) });
    expect(units.webUnitsApi.exportPath("u/1", 7)).toBe("/api/web-units/u%2F1/export?kind=source&version=7");
    expect(units.webUnitsApi.exportPath("u", 7, "delivery")).toBe("/api/web-units/u/export?kind=delivery&version=7");
    await units.webUnitsApi.backups("u");
    expect(asked(6)).toEqual({ path: "/api/web-units/u/data/backups", method: "GET", body: undefined });
    await units.webUnitsApi.backUp("u", "backup-1");
    expect(asked(7)).toEqual({ path: "/api/web-units/u/data/backup", method: "POST", body: JSON.stringify({ operation_id: "backup-1" }) });
    await units.webUnitsApi.restoreData("u", "bak_1", "restore-1");
    expect(asked(8)).toEqual({ path: "/api/web-units/u/data/restore", method: "POST", body: JSON.stringify({ backup_id: "bak_1", operation_id: "restore-1" }) });
    fetchResponse.mockImplementationOnce(async () => new Response(null, { status: 204 }));
    await units.webUnitsApi.deleteBackup("u", "bak/1");
    expect(asked(9)).toEqual({ path: "/api/web-units/u/data/backups/bak%2F1", method: "DELETE", body: undefined });
    await units.webUnitsApi.notices("ag 1");
    expect(asked(10)).toEqual({ path: "/api/web-units/notices?agent=ag+1&notify=1", method: "GET", body: undefined });
    // A version an Agent proposed: the panel asks for those that wait, the conversation's card for its own whatever became of it.
    await units.webUnitsApi.requests("u", undefined, "pending");
    expect(asked(11).path).toBe("/api/web-units/u/requests?state=pending");
    await units.webUnitsApi.requests("u");
    expect(asked(12).path).toBe("/api/web-units/u/requests");
    await units.webUnitsApi.decide("u", "wr/1", false, "  先等等测试  ");
    expect(asked(13)).toEqual({ path: "/api/web-units/u/requests/wr%2F1/decline", method: "POST", body: JSON.stringify({ reason: "先等等测试" }) });
    await units.webUnitsApi.decide("u", "wr_1", false, " ");
    await units.webUnitsApi.decide("u", "wr_1", true, "ignored");
    expect([asked(14).body, asked(15)]).toEqual(["{}", { path: "/api/web-units/u/requests/wr_1/accept", method: "POST", body: "{}" }]);
  });
  it("reads a service's builds under it, and puts it on another Agent", async () => {
    await units.webUnitsApi.builds("u/1"); expect(asked().path).toBe("/api/web-units/u%2F1/builds");
    await units.webUnitsApi.build("u", "b/1"); expect(asked(1).path).toBe("/api/web-units/u/builds/b%2F1");
    await units.webUnitsApi.buildLogs("u", "b1", 2, "cur"); expect(asked(2).path).toBe("/api/web-units/u/builds/b1/logs?step=2&cursor=cur&limit_bytes=65536");
    await units.webUnitsApi.cancelBuild("u", "b1"); expect(asked(3)).toMatchObject({ path: "/api/web-units/u/builds/b1/cancel", method: "POST" });
    await units.webUnitsApi.move("u", "ag_2"); expect(asked(4)).toEqual({ path: "/api/web-units/u", method: "PATCH", body: JSON.stringify({ agent: "ag_2" }) });
  });
  it("reads a conversation's builds and settings under that conversation", async () => {
    await units.webSitesApi.builds("s/1", "ws_1");
    expect(asked().path).toBe("/api/sessions/s%2F1/web-services/ws_1/builds");
    await units.webSitesApi.buildLogs("s1", "ws_1", "b1", 2, "cur");
    expect(asked(1).path).toBe("/api/sessions/s1/web-services/ws_1/builds/b1/logs?step=2&cursor=cur&limit_bytes=65536");
    await units.webSitesApi.cancelBuild("s1", "ws_1", "b1");
    expect(asked(2)).toMatchObject({ path: "/api/sessions/s1/web-services/ws_1/builds/b1/cancel", method: "POST" });
    await units.webSitesApi.logs("s1", "ws_1", 4, "");
    expect(asked(3).path).toBe("/api/sessions/s1/web-services/ws_1/logs?generation=4&limit_bytes=65536");
    await units.webSitesApi.setConfig("s1", "ws_1", { cpus: 2 });
    expect(asked(4)).toEqual({ path: "/api/sessions/s1/web-services/ws_1/config", method: "PUT", body: JSON.stringify({ cpus: 2 }) });
    // The run before the current one is asked for by name, without the generation the page shows.
    await units.webSitesApi.logs("s1", "ws_1", 4, "c1", undefined, true);
    expect(asked(5).path).toBe("/api/sessions/s1/web-services/ws_1/logs?cursor=c1&previous=true&limit_bytes=65536");
    await units.webUnitsApi.logs("u", "previous", "");
    expect(asked(6).path).toBe("/api/web-units/u/logs?start=previous&limit_bytes=65536");
  });
  it("hands the code and the whole answer on when it is refused", async () => {
    fetchResponse.mockResolvedValueOnce(new Response(JSON.stringify({ error: "VERSION_STALE: newer", code: "VERSION_STALE", details: { latest: 9 } }), { status: 409 }));
    await expect(units.webUnitsApi.edit("u", { base: 7, note: "", files: [], deleted: [] })).rejects.toMatchObject({ status: 409, code: "VERSION_STALE", details: { details: { latest: 9 } } });
  });
});

describe("what a page hears of a build", () => {
  const build = { build_id: "b1", purpose: "deploy", state: "building", steps: [{ kind: "build", name: "x", state: "running" }], created_at: "", updated_at: "" };
  it("takes a build with the service it is for, and the unit if it is one's", () => {
    expect(units.buildChangeOf("s1", { service_id: "ws_1", build })).toEqual({ sessionId: "s1", serviceId: "ws_1", build });
    expect(units.buildChangeOf("s1", { service_id: "ws_1", unit: "unit-1", build })).toMatchObject({ unitId: "unit-1" });
  });
  it("takes nothing else", () => {
    for (const value of [null, "x", {}, { service_id: "ws_1" }, { service_id: "a/b", build }, { service_id: "ws_1", build: { ...build, state: "odd" } }, { service_id: "ws_1", build: { ...build, steps: "x" } }, { service_id: "ws_1", build: { ...build, build_id: "" } }]) expect(units.buildChangeOf("s1", value)).toBeNull();
  });
  it("knows when one is over", () => {
    expect((["preparing", "queued", "building", "testing", "activating", "succeeded", "failed", "timed-out", "cancelled"] as const).filter(state => units.buildOver({ state }))).toEqual(["succeeded", "failed", "timed-out", "cancelled"]);
  });
});

describe("packages", () => {
  class Request {
    static last: Request;
    upload: { onprogress?: (event: { lengthComputable: boolean; loaded: number; total: number }) => void } = {};
    status = 0; responseText = ""; headers: Record<string, string> = {}; sent: unknown; opened: string[] = [];
    onload?: () => void; onerror?: () => void; onabort?: () => void;
    constructor() { Request.last = this; }
    open(method: string, path: string) { this.opened = [method, path]; }
    setRequestHeader(name: string, value: string) { this.headers[name.toLowerCase()] = value; }
    send(body: unknown) { this.sent = body; }
    abort() { this.onabort?.(); }
    answer(status: number, body: unknown) { this.status = status; this.responseText = typeof body === "string" ? body : JSON.stringify(body); this.onload?.(); }
  }
  beforeEach(() => { vi.stubGlobal("XMLHttpRequest", Request); });
  const zip = { name: "a.zip", size: 10 } as File;
  it("sends the file itself to be looked at, says how far it is, and makes the empty lists lists", async () => {
    const onProgress = vi.fn(), found = units.checkPackage(zip, { agent: "ag_1", unit: "unit-1", onProgress });
    expect(Request.last.opened).toEqual(["POST", "/api/web-units/import?agent=ag_1&unit=unit-1"]);
    expect(Request.last.headers).toMatchObject({ "content-type": "application/zip", authorization: "Bearer test-host-token" });
    expect(Request.last.sent).toBe(zip);
    Request.last.upload.onprogress!({ lengthComputable: true, loaded: 5, total: 10 });
    expect(onProgress).toHaveBeenCalledExactlyOnceWith(5, 10);
    // The server writes a list with nothing in it as null.
    Request.last.answer(200, { token: "t1", skipped: null, warnings: null, secrets: null, changes: null, behind: null, conflicts: null });
    expect(await found).toEqual({ token: "t1", skipped: [], warnings: [], secrets: [], changes: [], behind: [], conflicts: [] });
  });
  it("says why a package was not taken", async () => {
    const found = units.checkPackage(zip, { agent: "ag_1" });
    Request.last.answer(422, { error: "PACKAGE_REJECTED: x", code: "PACKAGE_REJECTED", details: { problems: [{ code: "LINK", message: "x" }] } });
    await expect(found).rejects.toMatchObject({ status: 422, code: "PACKAGE_REJECTED", details: { details: { problems: [{ code: "LINK" }] } } });
  });
  it("tells a lost connection and a request given up apart", async () => {
    const lost = units.checkPackage(zip, { agent: "ag_1" });
    Request.last.onerror!();
    await expect(lost).rejects.toMatchObject({ code: "NETWORK" });
    const abort = new AbortController(), given = units.checkPackage(zip, { agent: "ag_1", signal: abort.signal });
    abort.abort();
    await expect(given).rejects.toMatchObject({ name: "AbortError" });
  });
  it("takes a file's name from the answer, also one in Chinese", () => {
    expect(units.downloadName(`attachment; filename="service-v7-source.zip"; filename*=UTF-8''${encodeURIComponent("Orders-v7.zip")}`)).toBe("Orders-v7.zip");
    expect(units.downloadName('attachment; filename="a.zip"')).toBe("a.zip");
    expect(units.downloadName("")).toBe("");
  });
});

describe("a unit for the pane that shows a page", () => {
  it("is a record that does not end", async () => {
    const { isWebServiceRecord } = await import("./webServices");
    const unit = { id: "unit-1", name: "看板", agent: "", slot_name: "", origin: "new", profile: "node-web", profile_version: "24", builds: false, service_id: "ws_1", state: "ready", running: true, generation: 3, current_version: 1, latest_version: 1, created_at: "", updated_at: "" };
    const record = units.unitRecord(unit);
    expect(isWebServiceRecord(record)).toBe(true);
    expect(Date.parse(record.lease_expires_at)).toBeGreaterThan(Date.now() + 100 * 365 * 86400000);
    expect(units.unitRecord({ ...unit, state: "deleting" })).toMatchObject({ phase: "deleting" });
    // An administrator's bound is a time after all.
    expect(units.unitRecord({ ...unit, expires_at: "2026-12-01T00:00:00Z" }).lease_expires_at).toBe("2026-12-01T00:00:00Z");
  });
});
