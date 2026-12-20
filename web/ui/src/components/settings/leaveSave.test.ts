import { describe, expect, it, vi } from "vitest";
import { savePagesAtStake } from "./leaveSave";

// The leave box's "保存配置": the user was switching to another page with edits
// not saved on this one (and perhaps others the settings hold).
describe("saving on the way out of the settings", () => {
  function pages(unsaved: Record<string, number>, refusing: string[] = []) {
    const left = { ...unsaved };
    const save = vi.fn(async (page: string) => { if (!refusing.includes(page)) left[page] = 0; });
    const show = vi.fn();
    const settle = vi.fn(async () => {});
    const leave = () => savePagesAtStake({ pages: Object.keys(unsaved), changes: page => left[page] ?? 0, save, settle, show });
    return { leave, save, show, settle, left };
  }

  it("saves every page that holds changes, and only those, then lets the leave go on", async () => {
    const { leave, save, show, settle } = pages({ service: 1, storage: 0, attach: 3 });
    expect(await leave()).toBe(true);
    expect(save.mock.calls.map(call => call[0])).toEqual(["service", "attach"]);
    expect(settle).toHaveBeenCalledTimes(2);
    expect(show).not.toHaveBeenCalled();
  });

  it("stays on the page that did not save, shown to the user, and saves nothing after it", async () => {
    const { leave, save, show } = pages({ service: 1, mcpServe: 2 }, ["service"]);
    expect(await leave()).toBe(false);
    expect(show).toHaveBeenCalledExactlyOnceWith("service");
    expect(save).toHaveBeenCalledTimes(1);
  });

  it("has nothing to save when no page holds changes", async () => {
    const { leave, save } = pages({ service: 0 });
    expect(await leave()).toBe(true);
    expect(save).not.toHaveBeenCalled();
  });

  it("waits for what a save reports by event before it counts again", async () => {
    let dirty = true;
    const changes = () => (dirty ? 1 : 0);
    const show = vi.fn();
    // The icon library reports its saved state on the next tick, not in the save.
    const done = await savePagesAtStake({ pages: ["icons"], changes, save: async () => {}, settle: async () => { dirty = false; }, show });
    expect(done).toBe(true);
    expect(show).not.toHaveBeenCalled();
  });
});
