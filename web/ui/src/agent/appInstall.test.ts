import { describe, expect, it, vi } from "vitest";
import { addToHomeByHand, appInstalled, canInstall, installApp, keepInstallOffer, openedAsApp } from "./appInstall";

// Putting Pogo on a home screen (parity list #2): when the page can offer it,
// when it has to say the way by hand, and when it is installed already.

const IPHONE = "Mozilla/5.0 (iPhone; CPU iPhone OS 19_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.1 Mobile/15E148 Safari/604.1";
const IPHONE_CHROME = "Mozilla/5.0 (iPhone; CPU iPhone OS 19_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/142.0 Mobile/15E148 Safari/604.1";
const IPAD_AS_MAC = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.1 Safari/605.1.15";
const ANDROID = "Mozilla/5.0 (Linux; Android 16; Pixel 10) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0 Mobile Safari/537.36";

describe("whether the page was opened as the installed app", () => {
  const media = (modes: string[]) => (query: string) => ({ matches: modes.some((m) => query === `(display-mode: ${m})`) });
  it("is so in an app window of its own, or from an iPhone's home screen", () => {
    expect(openedAsApp(media(["standalone"]), {})).toBe(true);
    expect(openedAsApp(media(["window-controls-overlay"]), {})).toBe(true);
    expect(openedAsApp(media([]), { standalone: true })).toBe(true);
  });
  it("is not in a browser tab", () => {
    expect(openedAsApp(media(["browser"]), {})).toBe(false);
    expect(openedAsApp(undefined, undefined)).toBe(false);
  });
});

describe("where the way onto the home screen is said in words", () => {
  it("is Safari on an iPhone, and on an iPad that calls itself a Mac", () => {
    expect(addToHomeByHand(IPHONE, 5, false)).toBe(true);
    expect(addToHomeByHand(IPAD_AS_MAC, 5, false)).toBe(true);
  });
  it("is not another browser on iOS, a Mac, Android, or a page opened from the home screen already", () => {
    expect(addToHomeByHand(IPHONE_CHROME, 5, false)).toBe(false);
    expect(addToHomeByHand(IPAD_AS_MAC, 0, false)).toBe(false);
    expect(addToHomeByHand(ANDROID, 5, false)).toBe(false);
    expect(addToHomeByHand(IPHONE, 5, true)).toBe(false);
  });
});

describe("the browser's install offer", () => {
  it("is kept until used, shown once, and an acceptance counts as installed", async () => {
    expect(canInstall.value).toBe(false);
    expect(await installApp()).toBe(false);
    keepInstallOffer(new Event("beforeinstallprompt"));
    expect(canInstall.value).toBe(false); // not an offer: nothing to show
    const prompt = vi.fn(async () => {});
    keepInstallOffer(Object.assign(new Event("beforeinstallprompt"), { prompt, userChoice: Promise.resolve({ outcome: "accepted" as const }) }));
    expect(canInstall.value).toBe(true);
    expect(await installApp()).toBe(true);
    expect(prompt).toHaveBeenCalledTimes(1);
    expect(canInstall.value).toBe(false);
    expect(appInstalled.value).toBe(true);
    appInstalled.value = false;
  });
});
