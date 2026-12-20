import { describe, expect, it } from "vitest";
import { i18n, SUPPORTED_LOCALES } from "@/i18n";

// Counted phrases of the assistant window and of group conversations. The
// session list used to read "1 messages" in English. The languages that
// inflect for number carry both forms; a caller only passes the count as `n`,
// which is what picks the form.
const say = (key: string, n: number, locale: string, more: Record<string, unknown> = {}) => i18n.global.t(key, { n, ...more }, { locale });
const COUNTED = ["assistantMode.sessionMessages", "assistantMode.bridgeWorking", "rooms.members", "rooms.talks", "rooms.barMembers", "rooms.autoJudged", "rooms.usageRuns"];

describe("counted phrases of the assistant and of group conversations", () => {
  it("are singular for one and plural for more in English", () => {
    expect([1, 2, 12].map(n => say("assistantMode.sessionMessages", n, "en"))).toEqual(["1 message", "2 messages", "12 messages"]);
    expect([1, 3].map(n => say("assistantMode.bridgeWorking", n, "en"))).toEqual(["The assistant is working in 1 session", "The assistant is working in 3 sessions"]);
    expect([1, 2].map(n => say("rooms.members", n, "en"))).toEqual(["1 person", "2 people"]);
    expect([1, 4].map(n => say("rooms.barMembers", n, "en"))).toEqual(["1 member", "4 members"]);
    expect([1, 2].map(n => say("rooms.talks", n, "en"))).toEqual(["1 conversation", "2 conversations"]);
    expect([1, 2].map(n => say("rooms.usageRuns", n, "en"))).toEqual(["1 run", "2 runs"]);
    expect([1, 2].map(n => say("rooms.autoJudged", n, "en"))).toEqual(["1 decision", "2 decisions"]);
    expect([1, 3].map(n => say("rooms.broughtBy", n, "en", { name: "alice" }))).toEqual([
      "alice brought 1 message from a private conversation", "alice brought 3 messages from a private conversation",
    ]);
  });

  it("are inflected in German, French and Spanish too", () => {
    expect([1, 2].map(n => say("assistantMode.sessionMessages", n, "de"))).toEqual(["1 Nachricht", "2 Nachrichten"]);
    expect([1, 2].map(n => say("rooms.members", n, "de"))).toEqual(["1 Person", "2 Personen"]);
    expect([1, 2].map(n => say("rooms.barMembers", n, "fr"))).toEqual(["1 membre", "2 membres"]);
    expect([1, 2].map(n => say("assistantMode.sessionMessages", n, "es"))).toEqual(["1 mensaje", "2 mensajes"]);
    expect([1, 2].map(n => say("rooms.talks", n, "es"))).toEqual(["1 conversación", "2 conversaciones"]);
  });

  it("never show the separator between the two forms, in any language", () => {
    for (const locale of SUPPORTED_LOCALES) for (const key of COUNTED) for (const n of [1, 2, 11]) {
      const text = say(key, n, locale);
      expect(text, `${locale} ${key} ${n}`).not.toContain("|");
      expect(text, `${locale} ${key} ${n}`).toContain(String(n));
    }
  });

  it("keep the one form of the languages that have one", () => {
    expect([1, 6].map(n => say("assistantMode.sessionMessages", n, "zh-CN"))).toEqual(["1 条消息", "6 条消息"]);
    expect([1, 6].map(n => say("rooms.members", n, "zh-CN"))).toEqual(["1 人", "6 人"]);
  });
});
