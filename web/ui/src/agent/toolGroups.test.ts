import { describe, expect, it } from "vitest";
import { groupBaseTools, setToolGroup, toolGroupState, type ToolGroup } from "./toolGroups";

// The native tool catalog.
const PROTECTED = ["read", "ls", "find", "grep", "tool_result", "shortcut_query", "skill_search", "skill_read", "todo", "subagent", "analyze_image"];
const WITH_SKILL = ["agent_workflow_read", "agent_workflow_edit", "agent_workflow_enable", "agent_workflow_run", "browser", "skill_save"];
const CATALOG = [
  "web_service", "read", "ls", "find", "grep", "tool_result", "shortcut_query", "shortcut_manage", "shortcut_delete", "shortcut_merge",
  "skill_search", "skill_read", "skill_save", "agent_workflow_read", "agent_workflow_edit", "agent_workflow_enable", "agent_workflow_run",
  "write", "edit", "bash", "browser", "todo", "subagent", "analyze_image",
].map(name => ({ name, protected: PROTECTED.includes(name) }));
const comesWithSkill = (name: string) => WITH_SKILL.includes(name);
const group = (id: string): ToolGroup => groupBaseTools(CATALOG, comesWithSkill).groups.find(g => g.id === id)!;

describe("the base tools in four groups", () => {
  it("puts every base tool of today's catalog in exactly one group", () => {
    const { groups, other } = groupBaseTools(CATALOG, comesWithSkill);
    expect(groups.map(g => g.id)).toEqual(["read", "write", "run", "web"]);
    expect(other).toEqual([]);
    const grouped = groups.flatMap(g => g.tools);
    expect(grouped).toHaveLength(18);
    expect(new Set(grouped).size).toBe(18);
    expect([...grouped].sort()).toEqual(CATALOG.map(t => t.name).filter(name => !comesWithSkill(name)).sort());
  });

  it("names what each switch grants", () => {
    expect(group("read").tools).toEqual(["read", "ls", "find", "grep", "tool_result", "shortcut_query", "skill_search", "skill_read", "todo", "subagent", "analyze_image"]);
    expect(group("write").tools).toEqual(["shortcut_manage", "shortcut_delete", "shortcut_merge", "write", "edit"]);
    expect(group("run").tools).toEqual(["bash"]);
    expect(group("web").tools).toEqual(["web_service"]);
  });

  it("leaves the tools a skill brings to that skill", () => {
    const grouped = groupBaseTools(CATALOG, comesWithSkill).groups.flatMap(g => g.tools);
    for (const name of WITH_SKILL) expect(grouped, name).not.toContain(name);
  });

  it("keeps a tool it has never heard of out of the groups, where it can still be ticked by name", () => {
    const { groups, other } = groupBaseTools([...CATALOG, { name: "web_fetch", protected: false }, { name: "clock", protected: true }], comesWithSkill);
    expect(other).toEqual(["web_fetch"]);
    // A protected newcomer is always on like the rest of them.
    expect(groups.find(g => g.id === "read")!.tools).toContain("clock");
  });

  it("drops a group the catalog has no tools for", () => {
    const { groups } = groupBaseTools(CATALOG.filter(t => t.name !== "web_service"), comesWithSkill);
    expect(groups.map(g => g.id)).toEqual(["read", "write", "run"]);
  });
});

describe("a group against an Agent's saved tool list", () => {
  it("is on, off, or partly on", () => {
    expect(toolGroupState(group("write"), ["write", "edit", "shortcut_manage", "shortcut_delete", "shortcut_merge", "bash"])).toBe("on");
    expect(toolGroupState(group("write"), ["bash"])).toBe("off");
    // An Agent saved before the groups existed, with write but not edit.
    expect(toolGroupState(group("write"), ["write"])).toBe("partial");
    expect(toolGroupState(group("run"), [])).toBe("off");
  });

  it("is always on for reading, whatever the list says", () => {
    expect(toolGroupState(group("read"), [])).toBe("on");
    expect(setToolGroup(group("read"), ["bash"], false)).toEqual(["bash"]);
  });

  it("switches a whole group and leaves the rest of the list alone", () => {
    const saved = ["bash", "write", "browser", "some_future_tool"];
    expect(setToolGroup(group("write"), saved, false)).toEqual(["bash", "browser", "some_future_tool"]);
    const on = setToolGroup(group("write"), saved, true);
    expect(on.filter(name => group("write").tools.includes(name)).sort()).toEqual([...group("write").tools].sort());
    expect(on).toEqual(expect.arrayContaining(["bash", "browser", "some_future_tool"]));
    expect(new Set(on).size).toBe(on.length);
    expect(toolGroupState(group("write"), on)).toBe("on");
  });
});
