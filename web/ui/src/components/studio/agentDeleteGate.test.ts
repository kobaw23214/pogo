import { describe, expect, it } from "vitest";
import { agentDeleteGate, type AgentDeleteCount } from "./agentDeleteGate";

const count = (more: Partial<AgentDeleteCount> = {}): AgentDeleteCount => ({ ready: true, blocked: false, unreachable: false, services: false, ...more });

// The delete dialog's "删除" and the sentence under the count (StudioShell.vue).
describe("whether an Agent can be deleted from its dialog", () => {
  it("requires a deletion key even after the count finishes", () => {
    expect(agentDeleteGate(count(), false, false).disabled).toBe(true);
  });

  it("can once counted, with services or without", () => {
    expect(agentDeleteGate(count(), false, true)).toEqual({ disabled: false, reason: "" });
    expect(agentDeleteGate(count({ services: true }), false, true)).toEqual({ disabled: false, reason: "" });
  });

  it("waits for the count, and for a deletion already asked for", () => {
    expect(agentDeleteGate(count({ ready: false }), false, true)).toEqual({ disabled: true, reason: "" });
    expect(agentDeleteGate(count(), true, true)).toEqual({ disabled: true, reason: "" });
  });

  it("cannot while a Web service is busy, and says so", () => {
    expect(agentDeleteGate(count({ blocked: true, services: true }), false, true)).toEqual({ disabled: true, reason: "blocked" });
  });

  it("cannot while the Web services' store is unreadable, and says so", () => {
    expect(agentDeleteGate(count({ unreachable: true }), false, true)).toEqual({ disabled: true, reason: "unreachable" });
  });

  it("says a busy service first when both are said", () => {
    expect(agentDeleteGate(count({ blocked: true, unreachable: true }), false, true)).toEqual({ disabled: true, reason: "blocked" });
  });
});
