import { describe, expect, it } from "vitest";
import { firstConversationAgent, firstSteps, firstStepsDismissedKey, readFirstStepsDismissed, writeFirstStepsDismissed, type FirstStepsInput } from "./firstSteps";

const model = (id: string, available = true) => ({ id, available });
const agent = (name: string, extra: Partial<FirstStepsInput["agents"][number]> = {}) => ({ id: `ag_${name}`, name, status: "ready", conversation_count: 0, user_message_count: 0, ...extra });
const base: FirstStepsInput = { isAdmin: true, canManage: true, models: [], agents: [], dismissed: false };
const view = (over: Partial<FirstStepsInput>) => firstSteps({ ...base, ...over });
const ids = (v: ReturnType<typeof firstSteps>) => (v.kind === "steps" ? v.steps.map((step) => `${step.id}:${step.done ? "done" : step.current ? "current" : "later"}`) : v.kind);

describe("an administrator in a new workspace", () => {
  it("is shown three steps, the model first", () => {
    const v = view({});
    expect(ids(v)).toEqual(["model:current", "agent:later", "message:later"]);
    expect(v).toMatchObject({ done: 0, total: 3 });
  });

  it("sees the model ticked, by name, once one is connected", () => {
    const v = view({ models: [model("off-model", false), model("demo-model")] });
    expect(ids(v)).toEqual(["model:done", "agent:current", "message:later"]);
    expect(v).toMatchObject({ done: 1, total: 3 });
    expect(v.kind === "steps" && v.steps[0].subject).toBe("demo-model");
  });

  it("does not take a model that is listed but not usable for a connected one", () => {
    expect(ids(view({ models: [model("off-model", false)] }))).toEqual(["model:current", "agent:later", "message:later"]);
  });

  it("names the default when it works, with its provider", () => {
    const v = view({ models: [{ id: "first", provider: "a", available: true }, { id: "chosen", provider: "corp", available: true, isDefault: true }] });
    expect(v.kind === "steps" && v.steps[0]).toMatchObject({ done: true, subject: "chosen", provider: "corp" });
  });

  it("says the installation's placeholder is why nothing is connected (board 65)", () => {
    const placeholder = { id: "company-model", provider: "company", available: false, placeholder: true, isDefault: true };
    const v = view({ models: [placeholder] });
    expect(ids(v)).toEqual(["model:current", "agent:later", "message:later"]);
    expect(v.kind === "steps" && v.steps[0].placeholder).toBe(true);
    expect(view({ isAdmin: false, models: [placeholder] }).kind).toBe("blocked");
  });

  it("moves on to the first message once an Agent exists", () => {
    const v = view({ models: [model("demo-model")], agents: [agent("代码讲解")] });
    expect(ids(v)).toEqual(["model:done", "agent:done", "message:current"]);
    expect(v.kind === "steps" && v.steps[1].subject).toBe("代码讲解");
  });

  it("is left alone once all three are done", () => {
    expect(view({ models: [model("demo-model")], agents: [agent("代码讲解", { user_message_count: 1 })] })).toEqual({ kind: "hidden" });
  });

  it("offers exactly one step a button at a time, even when an earlier one is undone again", () => {
    // The model was removed after an Agent had been made and used.
    const v = view({ agents: [agent("代码讲解", { user_message_count: 3 })] });
    expect(ids(v)).toEqual(["model:current", "agent:done", "message:done"]);
    expect(v).toMatchObject({ done: 2, total: 3 });
  });
});

describe("an ordinary account", () => {
  it("is not shown the step it cannot do", () => {
    const v = view({ isAdmin: false, models: [model("demo-model")] });
    expect(ids(v)).toEqual(["agent:current", "message:later"]);
    expect(v).toMatchObject({ done: 0, total: 2 });
  });

  it("is told whom to ask when no model is connected, whatever else is true", () => {
    expect(view({ isAdmin: false })).toEqual({ kind: "blocked" });
    expect(view({ isAdmin: false, dismissed: true })).toEqual({ kind: "blocked" });
    expect(view({ isAdmin: false, agents: [agent("代码讲解", { user_message_count: 2 })] })).toEqual({ kind: "blocked" });
    expect(view({ isAdmin: false, canManage: false })).toEqual({ kind: "blocked" });
  });

  it("with read-only access is shown no steps: none of them is its to take", () => {
    expect(view({ isAdmin: false, canManage: false, models: [model("demo-model")] })).toEqual({ kind: "hidden" });
  });
});

describe("going away", () => {
  it("stays away once dismissed", () => {
    expect(view({ dismissed: true })).toEqual({ kind: "hidden" });
    expect(view({ dismissed: true, models: [model("demo-model")] })).toEqual({ kind: "hidden" });
  });

  it("is not shown to someone who has been working here all along", () => {
    const agents = [agent("旧的", { user_message_count: 0 }), agent("常用的", { user_message_count: 41 })];
    expect(view({ models: [model("demo-model")], agents })).toEqual({ kind: "hidden" });
  });
});

describe("what counts as a first message", () => {
  it("is a message, not an opened conversation", () => {
    const v = view({ models: [model("m")], agents: [agent("a", { conversation_count: 2, user_message_count: 0 })] });
    expect(ids(v)).toEqual(["model:done", "agent:done", "message:current"]);
  });

  it("falls back to conversations for a server that does not count messages", () => {
    const { user_message_count: _dropped, ...older } = agent("a", { conversation_count: 2 });
    expect(view({ models: [model("m")], agents: [older] })).toEqual({ kind: "hidden" });
    const { user_message_count: _none, ...unused } = agent("b", { conversation_count: 0 });
    expect(ids(view({ models: [model("m")], agents: [unused] }))).toEqual(["model:done", "agent:done", "message:current"]);
  });
});

describe("where the first conversation starts", () => {
  it("is a published Agent when there is one, else the first", () => {
    const draft = agent("草稿", { status: "draft" }), ready = agent("已发布");
    expect(firstConversationAgent([draft, ready])).toBe(ready);
    expect(firstConversationAgent([draft])).toBe(draft);
    expect(firstConversationAgent([])).toBeUndefined();
  });
});

describe("remembering the dismissal", () => {
  it("is per account, in the browser", () => {
    const kept = new Map<string, string>();
    const storage = { getItem: (key: string) => kept.get(key) ?? null, setItem: (key: string, value: string) => { kept.set(key, value); } };
    expect(readFirstStepsDismissed("admin", storage)).toBe(false);
    writeFirstStepsDismissed("admin", storage);
    expect(readFirstStepsDismissed("admin", storage)).toBe(true);
    expect(readFirstStepsDismissed("test1", storage)).toBe(false);
    expect(firstStepsDismissedKey("  ")).toBe("pogo:first-steps:dismissed:-");
  });

  it("survives a browser that will not store anything", () => {
    const broken = { getItem: () => { throw new Error("denied"); }, setItem: () => { throw new Error("denied"); } };
    expect(readFirstStepsDismissed("admin", broken)).toBe(false);
    expect(() => writeFirstStepsDismissed("admin", broken)).not.toThrow();
  });
});
