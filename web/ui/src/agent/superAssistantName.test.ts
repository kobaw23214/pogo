import { describe, expect, it } from "vitest";
import { agentDisplayName, sessionDisplayName, SUPER_ASSISTANT_NAME } from "./superAssistantName";

const t = (key: string) => (key === "superAssistant.title" ? "My assistant" : key);

describe("the account assistant's name on its own page", () => {
  it("is said in the reader's language while it carries the server's name", () => {
    expect(agentDisplayName({ name: SUPER_ASSISTANT_NAME, super_mine: true }, t)).toBe("My assistant");
  });
  it("is left alone for any other Agent, and for someone else's assistant", () => {
    expect(agentDisplayName({ name: "代码讲解" }, t)).toBe("代码讲解");
    expect(agentDisplayName({ name: SUPER_ASSISTANT_NAME }, t)).toBe(SUPER_ASSISTANT_NAME);
    expect(agentDisplayName({ name: "  周报助手 ", super_mine: true }, t)).toBe("周报助手");
    expect(agentDisplayName(null, t)).toBe("");
  });
});

describe("the account assistant's session title", () => {
  it("translates the server's exact title only for the account's own assistant", () => {
    expect(sessionDisplayName({ super_mine: true }, SUPER_ASSISTANT_NAME, t)).toBe("My assistant");
    expect(sessionDisplayName({ super_mine: false }, SUPER_ASSISTANT_NAME, t)).toBe(SUPER_ASSISTANT_NAME);
    expect(sessionDisplayName({}, SUPER_ASSISTANT_NAME, t)).toBe(SUPER_ASSISTANT_NAME);
    expect(sessionDisplayName(null, SUPER_ASSISTANT_NAME, t)).toBe(SUPER_ASSISTANT_NAME);
    expect(sessionDisplayName(undefined, SUPER_ASSISTANT_NAME, t)).toBe(SUPER_ASSISTANT_NAME);
  });

  it("keeps a person's edited title exactly as stored", () => {
    for (const title of ["周报助手", "My own assistant", " 我的助理 ", ""]) {
      expect(sessionDisplayName({ super_mine: true }, title, t)).toBe(title);
    }
  });
});
