import { afterEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { agentCardLine } from "./agentCardLine";

const now = new Date(2026, 10, 13, 20, 0).getTime();
const at = (day: number, hour: number, minute = 0) => new Date(2026, 10, day, hour, minute).toISOString();

describe("an Agent card's last line", () => {
  afterEach(() => setLocale("zh-CN"));

  it("says how many sessions and when it was last used", () => {
    setLocale("zh-CN");
    expect(agentCardLine({ status: "ready", conversation_count: 3, last_conversation_at: at(13, 18, 5), updated_at: at(1, 9) }, now)).toBe("3 个会话 · 上次用是今天 18:05");
    expect(agentCardLine({ status: "ready", conversation_count: 0, updated_at: at(1, 9) }, now)).toBe("还没有会话");
    expect(agentCardLine({ status: "ready", conversation_count: 2, last_conversation_at: new Date(now - 5 * 60_000).toISOString(), updated_at: at(1, 9) }, now)).toBe("2 个会话 · 上次用是 5 分钟前");
  });

  it("says a draft is not published and when it was last edited", () => {
    setLocale("zh-CN");
    expect(agentCardLine({ status: "draft", conversation_count: 0, updated_at: at(12, 18, 5) }, now)).toBe("还没发布 · 上次编辑是昨天 18:05");
  });

  it("counts in the reader's language", () => {
    setLocale("en");
    expect(agentCardLine({ status: "ready", conversation_count: 1, updated_at: at(1, 9) }, now)).toBe("1 session");
    expect(agentCardLine({ status: "ready", conversation_count: 2, last_conversation_at: at(13, 18, 5), updated_at: at(1, 9) }, now)).toMatch(/^2 sessions · last used /);
  });
});
