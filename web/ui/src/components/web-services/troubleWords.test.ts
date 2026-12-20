import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { SUPPORTED_LOCALES } from "@/i18n/locales";
import type { UnitNoticeWake } from "@/api/webUnits";
import { sentences, wakeBusy, wakeLine, wakeOffered } from "./troubleWords";

// What a service's recent events say of asking its Agent (ui-details 58, 61 F).

beforeEach(async () => { await setLocale("zh-CN"); });

const at = (stamp: string) => stamp.slice(11, 16);
const say = (wake: UnitNoticeWake | undefined, agent = "代码讲解") => wakeLine(wake, agent, at);

describe("what became of asking the Agent", () => {
  it("is at work, done, or why it was not asked", () => {
    expect([
      say({ state: "asking" }), say({ state: "asked", session: "s" }), say({ state: "looking", session: "s" }),
      say({ state: "done", session: "s" }), say({ state: "done", session: "s", requests: 2 }),
      say({ state: "capped", limit: 3 }), say({ state: "off" }), say({ state: "no-agent" }),
      say({ state: "skipped", at: "2026-11-27T03:20:00Z" }),
      say({ state: "failed", why: "agent-gone" }), say({ state: "failed", why: "busy" }), say({ state: "failed", why: "restarted" }), say({ state: "failed" }),
    ]).toEqual([
      { text: "正在叫代码讲解来排查", tone: "busy" },
      { text: "那场对话正忙，代码讲解等这一轮做完再排查", tone: "busy" },
      { text: "代码讲解正在排查", tone: "busy" },
      { text: "代码讲解排查完了：写了说明", tone: "done" },
      { text: "代码讲解排查完了：提了 2 个申请", tone: "done" },
      { text: "没有叫 Agent：今天的 3 次已经用完", tone: "not" },
      { text: "没有叫 Agent：“出问题时让 Agent 排查”关着", tone: "not" },
      { text: "没有叫 Agent：服务不在任何 Agent 名下", tone: "not" },
      { text: "没有叫 Agent：03:20 服务已经恢复，不用查了", tone: "not" },
      { text: "没有叫成：代码讲解已停用", tone: "failed" },
      { text: "没有叫成：那场对话一直在忙", tone: "failed" },
      { text: "没有叫成：Pogo 重启了", tone: "failed" },
      { text: "没有叫成", tone: "failed" },
    ]);
    expect(say({ state: "done", session: "s", why: "restarted" })).toEqual({ text: "代码讲解没排查完：Pogo 重启了", tone: "failed" });
    expect(["running", "newer", "seen", "off", "gone"].map(why => say({ state: "skipped", why, at: "2026-11-27T03:20:00Z" })?.text)).toEqual([
      "没有叫 Agent：03:20 服务已经恢复，不用查了", "没有叫 Agent：03:20 已经有了更新的一版", "没有叫 Agent：代码讲解已经看到了那次构建的结果",
      "没有叫 Agent：“出问题时让 Agent 排查”关着", "没有叫 Agent：服务已经不在这个 Agent 名下",
    ]);
    expect(say(undefined)).toBeNull();
    expect(say({ state: "from-later" })).toBeNull();
    expect(say({ state: "looking" }, "")?.text).toBe("Agent正在排查");
  });
  it("keeps what is at work from being put away, and offers asking where nothing asked", () => {
    expect(["asking", "asked", "looking", "done", "capped"].map(state => wakeBusy({ state }))).toEqual([true, true, true, false, false]);
    expect(["capped", "off", "skipped", "done", "looking", "no-agent"].map(state => wakeOffered({ state }))).toEqual([true, true, true, false, false, false]);
    expect(wakeOffered({ state: "failed", why: "busy" })).toBe(true);
    expect(wakeOffered({ state: "failed", why: "agent-gone" })).toBe(false);
  });
  it("is counted in English, and has words in every language", async () => {
    await setLocale("en");
    expect(say({ state: "done", requests: 1 })?.text).toBe("代码讲解 looked into it: made 1 request");
    expect(say({ state: "done", requests: 2 })?.text).toBe("代码讲解 looked into it: made 2 requests");
    for (const locale of SUPPORTED_LOCALES) {
      await setLocale(locale);
      for (const state of ["asking", "asked", "looking", "done", "capped", "off", "no-agent", "skipped", "failed"]) {
        expect(say({ state, requests: 1, limit: 3, at: "2026-11-27T03:20:00Z" })?.text, `${locale} ${state}`).not.toMatch(/webServicePanel\.|\{/);
      }
      for (const why of ["restarted", "newer", "seen", "gone"]) expect(say({ state: why === "restarted" ? "done" : "skipped", why, at: "2026-11-27T03:20:00Z" })?.text, `${locale} ${why}`).not.toMatch(/webServicePanel\.|\{/);
    }
  });
});

describe("sentences one after another", () => {
  it("take a space after a full stop that wants one", () => {
    expect(sentences(["内存不够，被停掉了。", "代码讲解正在排查。"])).toBe("内存不够，被停掉了。代码讲解正在排查。");
    expect(sentences(["Out of memory.", "It is being looked into."])).toBe("Out of memory. It is being looked into.");
    expect(sentences(["", "one."])).toBe("one.");
  });
});
