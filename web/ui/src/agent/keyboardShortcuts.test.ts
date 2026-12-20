import { describe, expect, it } from "vitest";
import { SHORTCUTS, isMacPlatform, lastAnswered, lastAsked, matchShortcut, shortcutKeys, shortcutText, shortcutTip } from "./keyboardShortcuts";

const press = (key: string, mods: { meta?: boolean; ctrl?: boolean; shift?: boolean; alt?: boolean; code?: string } = {}) =>
  ({ key, code: mods.code ?? "", metaKey: !!mods.meta, ctrlKey: !!mods.ctrl, shiftKey: !!mods.shift, altKey: !!mods.alt });

describe("the shortcut list", () => {
  it("has the ten keys of ui-details 24 and the side question's, in its order", () => {
    expect(SHORTCUTS.map((s) => s.id)).toEqual(["palette", "newSession", "send", "newline", "sideQuestion", "stop", "editLast", "rightPanel", "sidebar", "copyLast", "shortcutList"]);
  });

  // Parity 4: Enter sends the box's words, ⌘⇧Enter asks them on the side.
  it("asks on the side with ⌘⇧Enter, and leaves Enter and Shift+Enter to the box", () => {
    expect(shortcutText("sideQuestion", true)).toBe("⌘⇧Enter");
    expect(shortcutText("sideQuestion", false)).toBe("Ctrl+Shift+Enter");
    expect(matchShortcut(press("Enter", { meta: true, shift: true }), true)).toBe("sideQuestion");
    expect(matchShortcut(press("Enter", { ctrl: true, shift: true }), false)).toBe("sideQuestion");
    expect(matchShortcut(press("Enter", { meta: true }), true)).toBeNull();
    expect(matchShortcut(press("Enter", { shift: true }), true)).toBeNull();
    expect(matchShortcut(press("Enter", { meta: true, shift: true, alt: true }), true)).toBeNull();
  });

  it("writes ⌘ on a Mac and Ctrl elsewhere", () => {
    expect(shortcutKeys("newSession", true)).toEqual(["⌘", "⇧", "O"]);
    expect(shortcutKeys("newSession", false)).toEqual(["Ctrl", "Shift", "O"]);
    expect(shortcutText("palette", true)).toBe("⌘K");
    expect(shortcutText("palette", false)).toBe("Ctrl+K");
    expect(shortcutText("newline", true)).toBe("Shift+Enter");
    expect(shortcutText("stop", false)).toBe("Esc");
    expect(shortcutText("rightPanel", true)).toBe("⌘\\");
  });

  it("knows a Mac by its platform", () => {
    expect(isMacPlatform({ platform: "MacIntel" })).toBe(true);
    expect(isMacPlatform({ userAgentData: { platform: "macOS" } })).toBe(true);
    expect(isMacPlatform({ platform: "Win32" })).toBe(false);
    expect(isMacPlatform({ platform: "Linux x86_64" })).toBe(false);
    expect(isMacPlatform({})).toBe(false);
  });

  it.each([[true, "⌘⇧O"], [false, "Ctrl+Shift+O"]] as const)("puts the new conversation's keys in its tip (Mac: %s)", (mac, keys) => {
    expect(shortcutTip("newSession", "新会话", mac)).toEqual({ text: "新会话", shortcut: keys });
  });

  it("uses the same platform spelling for shortcuts local to a control", () => {
    expect(shortcutText({ mod: true, label: "P" }, true)).toBe("⌘P");
    expect(shortcutText({ mod: true, label: "P" }, false)).toBe("Ctrl+P");
    expect(shortcutText({ mod: true, label: "Enter" }, true)).toBe("⌘Enter");
    expect(shortcutText({ mod: true, label: "Enter" }, false)).toBe("Ctrl+Enter");
  });
});

describe("matching a key press", () => {
  it("takes ⌘ on a Mac and Ctrl elsewhere, and not the other one", () => {
    expect(matchShortcut(press("k", { meta: true }), true)).toBe("palette");
    expect(matchShortcut(press("k", { ctrl: true }), true)).toBeNull();
    expect(matchShortcut(press("k", { ctrl: true }), false)).toBe("palette");
    expect(matchShortcut(press("k", { meta: true }), false)).toBeNull();
  });

  it("tells ⌘O from ⌘⇧O, and ignores Alt", () => {
    expect(matchShortcut(press("O", { meta: true, shift: true }), true)).toBe("newSession");
    expect(matchShortcut(press("o", { meta: true }), true)).toBeNull();
    expect(matchShortcut(press("k", { meta: true, alt: true }), true)).toBeNull();
    expect(matchShortcut(press("C", { ctrl: true, shift: true }), false)).toBe("copyLast");
    expect(matchShortcut(press("S", { ctrl: true, shift: true }), false)).toBe("sidebar");
  });

  it("matches the panel and list keys by the character they type", () => {
    expect(matchShortcut(press("\\", { meta: true, code: "Backslash" }), true)).toBe("rightPanel");
    expect(matchShortcut(press("/", { meta: true, code: "Slash" }), true)).toBe("shortcutList");
    // On a German keyboard the key where "/" sits in English types "-": ⌘- is zoom.
    expect(matchShortcut(press("-", { meta: true, code: "Slash" }), true)).toBeNull();
  });

  it("finds a letter by its place on a layout without Latin letters", () => {
    expect(matchShortcut(press("л", { meta: true, code: "KeyK" }), true)).toBe("palette");
    // …but not where the layout puts another Latin letter there (Dvorak).
    expect(matchShortcut(press("t", { meta: true, code: "KeyK" }), true)).toBeNull();
  });

  it("leaves Enter, Esc and ↑ to the control that has focus", () => {
    expect(matchShortcut(press("Escape"), true)).toBeNull();
    expect(matchShortcut(press("Enter", { meta: true }), true)).toBeNull();
    expect(matchShortcut(press("ArrowUp", { meta: true }), true)).toBeNull();
  });
});

describe("the last answer and the last question", () => {
  const ex = (text: string | null, finished = true, answer = true) => ({ finished, answer: answer ? {} : undefined, user: text === null ? undefined : { text } });
  it("copies the last finished answer someone asked for, not a task notice or one still running", () => {
    const list = [ex("first"), ex("second"), ex("<task-notification>done</task-notification>"), ex("third", false)];
    expect(lastAnswered(list)).toBe(list[1]);
    expect(lastAnswered([ex("only", true, false)])).toBeUndefined();
  });
  it("brings back the last question, even while its answer is still coming", () => {
    const list = [ex("first"), ex("second", false), ex(null)];
    expect(lastAsked(list)).toBe(list[1]);
  });
});
