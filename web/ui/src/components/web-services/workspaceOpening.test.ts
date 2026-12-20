import { describe, expect, it, vi } from "vitest";
import { openInWorkspace, openingOf, type WorkspaceOpener } from "./workspaceOpening";

// The Files tab's button and the service's 更多 take one way into the workspace (ui-details 57, 66).
// As a refused request comes: the answer's body is its details, and the body's details what is to choose.
const refused = (details: Record<string, unknown>) => Object.assign(new Error("refused"), { status: 409, code: "WORKSPACE_COPY", details: { details } });
function opener(open: WorkspaceOpener["open"], session = "s1", can = true): WorkspaceOpener {
  return { sessionId: () => session, can: () => can, open, say: (key) => `<${key}>` };
}

describe("opening a service's working copy", () => {
  it("opens it, and has nothing to say after", async () => {
    const open = vi.fn().mockResolvedValue({});
    expect(await openInWorkspace(opener(open), "u1")).toBe(true);
    expect(open).toHaveBeenCalledWith("u1", expect.any(String), undefined);
    expect(openingOf("s1", "u1")).toMatchObject({ busy: false, problem: "", choices: [] });
  });

  it("keeps what the server said and the folders to choose from, for whichever of the two shows it", async () => {
    const open = vi.fn().mockRejectedValueOnce(refused({ reason: "multiple-copies", project_roots: ["a", "b", 3] })).mockResolvedValue({});
    expect(await openInWorkspace(opener(open, "s2"), "u2")).toBe(false);
    expect(openingOf("s2", "u2")).toMatchObject({ busy: false, problem: "<workspace.chooseCopy>", choices: ["a", "b"] });
    // Another conversation, another service: nothing of it.
    expect(openingOf("s3", "u2").problem).toBe(""); expect(openingOf("s2", "u9").problem).toBe("");
    // Asked again for the same folder, the same order; a folder chosen is another order.
    expect(await openInWorkspace(opener(open, "s2"), "u2", "a")).toBe(true);
    const [first, second] = [open.mock.calls[0][1], open.mock.calls[1][1]];
    expect(second).not.toBe(first);
    expect(open.mock.calls[1]).toEqual(["u2", second, "a"]);
    expect(openingOf("s2", "u2")).toMatchObject({ problem: "", choices: [] });
  });

  it("says a shared copy is there, and offers it", async () => {
    const open = vi.fn().mockRejectedValue(refused({ reason: "shared-copy", project_root: "shared/x" }));
    expect(await openInWorkspace(opener(open, "s4"), "u4")).toBe(false);
    expect(openingOf("s4", "u4")).toMatchObject({ problem: "<workspace.existingCopy>", choices: ["shared/x"] });
    // The same order again, not a new one.
    await openInWorkspace(opener(open, "s4"), "u4");
    expect(open.mock.calls[1][1]).toBe(open.mock.calls[0][1]);
  });

  it("does nothing without a conversation, or where it may not", async () => {
    const open = vi.fn();
    expect(await openInWorkspace(opener(open, ""), "u5")).toBe(false);
    expect(await openInWorkspace(opener(open, "s5", false), "u5")).toBe(false);
    expect(open).not.toHaveBeenCalled();
  });
});
