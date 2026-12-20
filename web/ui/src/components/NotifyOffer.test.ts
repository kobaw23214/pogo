import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setLocale } from "@/i18n";
import { openingTags } from "@/components/base/testing";
import { answerNotifyOffer, notifyOffer, notifyPrefs, DEFAULT_PREFS } from "@/agent/notifications";
import NotifyOffer from "./NotifyOffer.vue";
import { attr, renderWithWords, textOf } from "./markupTesting";

beforeEach(() => { setLocale("zh-CN"); });
afterEach(() => { notifyOffer.value = null; vi.unstubAllGlobals(); notifyPrefs.value = { ...DEFAULT_PREFS, kinds: { ...DEFAULT_PREFS.kinds } }; });

describe("the one question about notifications", () => {
  it("sits under the conversation it is about, with its two answers", async () => {
    notifyOffer.value = { sessionId: "s1", tookMs: 120_000 };
    const html = await renderWithWords(NotifyOffer, { sessionId: "s1" });
    const group = openingTags(html, "div").find((tag) => attr(tag, "role") === "group");
    expect(attr(group, "aria-labelledby")).toBe("notify-offer-text");
    expect(textOf(html)).toBe("这次用了 2 分钟。下次跑完的时候通知你？ 开启通知 不用");
    // Said through the page's announcer, not a live region of its own (a third).
    expect(openingTags(html, "div")[0]).not.toContain("aria-live");
  });

  it("is nowhere else", async () => {
    notifyOffer.value = { sessionId: "s1", tookMs: 120_000 };
    expect(textOf(await renderWithWords(NotifyOffer, { sessionId: "s2" }))).toBe("");
    expect(textOf(await renderWithWords(NotifyOffer, { sessionId: null }))).toBe("");
  });

  it("goes either way it is answered, is never asked again, and only asks the browser on yes", async () => {
    const store = new Map<string, string>();
    const Notification = Object.assign(function Notification() {}, { permission: "default", requestPermission: vi.fn(async () => { Notification.permission = "granted"; return "granted"; }) });
    vi.stubGlobal("window", { Notification });
    vi.stubGlobal("Notification", Notification);
    vi.stubGlobal("localStorage", { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => { store.set(k, v); } });

    notifyOffer.value = { sessionId: "s1", tookMs: 120_000 };
    answerNotifyOffer(false);
    expect(notifyOffer.value).toBeNull();
    expect(store.get("pogo:notify-offered")).toBe("1");
    expect(Notification.requestPermission).not.toHaveBeenCalled();

    notifyOffer.value = { sessionId: "s1", tookMs: 120_000 };
    answerNotifyOffer(true);
    expect(Notification.requestPermission).toHaveBeenCalledTimes(1); // within the click, before any await
    await vi.waitFor(() => expect(notifyPrefs.value.on).toBe(true));
    expect(JSON.parse(store.get("pogo:notify")!)).toMatchObject({ on: true });
  });
});
