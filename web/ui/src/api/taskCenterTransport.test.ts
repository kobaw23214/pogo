import { afterEach, describe, expect, it, vi } from "vitest";
import { taskCenterRequest } from "./client";
afterEach(() => vi.unstubAllGlobals());

// The task center's requests go through one door (api/client.ts): the list,
// the controls, and the account's inbox of results (web/task_inbox.go).
describe("the task center's request boundary", () => {
  it("lets the inbox through, and nothing near it", async () => {
    const fetch = vi.fn().mockImplementation(async () => new Response(JSON.stringify({ created: 1, seen: {}, opened: [] }), { status: 200 }));
    vi.stubGlobal("fetch", fetch);
    await taskCenterRequest("GET", "/api/tasks/inbox");
    await taskCenterRequest("POST", "/api/tasks/inbox/opened", { run_id: "r1" });
    await taskCenterRequest("POST", "/api/tasks/inbox/seen", { agent_id: "ag_1" });
    expect(fetch.mock.calls.map((call) => `${call[1].method} ${call[0]}`)).toEqual([
      "GET /api/tasks/inbox", "POST /api/tasks/inbox/opened", "POST /api/tasks/inbox/seen",
    ]);
    fetch.mockClear();
    expect(() => taskCenterRequest("POST", "/api/tasks/inbox")).toThrow();
    expect(() => taskCenterRequest("GET", "/api/tasks/inbox/opened")).toThrow();
    expect(() => taskCenterRequest("POST", "/api/tasks/inbox/forget")).toThrow();
    expect(() => taskCenterRequest("GET", "/api/tasks/inbox?x=1")).toThrow();
    expect(fetch).not.toHaveBeenCalled();
  });
});
