import { describe, expect, it } from "vitest";
import { workspaceFromRoot, workspaceRelativePath } from "./workspaceReference";

describe("workspaceRelativePath", () => {
  it("drops the workspace from a path the files panel gave", () => {
    expect(workspaceRelativePath("agents/ag_1/docs/report.md", "agents/ag_1")).toBe("docs/report.md");
    expect(workspaceRelativePath("agents/ag_1/report.md", "agents/ag_1/")).toBe("report.md");
  });

  it("keeps the path when the conversation works in the root itself", () => {
    expect(workspaceRelativePath("docs/report.md", "")).toBe("docs/report.md");
    expect(workspaceRelativePath("./docs//report.md", "")).toBe("docs/report.md");
  });

  it("refuses a file outside the workspace, and the workspace folder itself", () => {
    expect(workspaceRelativePath("agents/ag_2/report.md", "agents/ag_1")).toBeNull();
    expect(workspaceRelativePath("agents/ag_10/report.md", "agents/ag_1")).toBeNull();
    expect(workspaceRelativePath("agents/ag_1", "agents/ag_1")).toBeNull();
    expect(workspaceRelativePath("agents/ag_1/../ag_2/secret.md", "agents/ag_1")).toBeNull();
    expect(workspaceRelativePath("../outside.md", "")).toBeNull();
    expect(workspaceRelativePath("", "agents/ag_1")).toBeNull();
  });
});

describe("workspaceFromRoot", () => {
  it("names a workspace folder from the server's root", () => {
    expect(workspaceFromRoot("/srv/pogo/agents/ag_1", "/srv/pogo")).toBe("agents/ag_1");
    expect(workspaceFromRoot("/srv/pogo/agents/ag_1/", "/srv/pogo/")).toBe("agents/ag_1");
  });

  it("is empty for the root itself and for a folder not under it", () => {
    expect(workspaceFromRoot("/srv/pogo", "/srv/pogo")).toBe("");
    expect(workspaceFromRoot("/elsewhere/x", "/srv/pogo")).toBe("");
    expect(workspaceFromRoot("/srv/pogo-other/x", "/srv/pogo")).toBe("");
    expect(workspaceFromRoot("", "")).toBe("");
  });
});
