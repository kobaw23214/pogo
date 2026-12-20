import { describe, expect, it } from "vitest";
import { createSSRApp, h, withDirectives } from "vue";
import { renderToString } from "vue/server-renderer";
import { createTipScheduler, normalizeTip, placeTip, redundant, TIP_OPEN_DELAY, TIP_SKIP_WINDOW, tipHost, vTip, type TipClock } from "./tip";

/** A clock the test moves by hand. */
function fakeClock() {
  let now = 0;
  let next = 1;
  const timers = new Map<number, { at: number; run: () => void }>();
  const clock: TipClock = {
    set(run, ms) {
      timers.set(next, { at: now + ms, run });
      return next++;
    },
    clear: (handle) => void timers.delete(handle as number),
    now: () => now,
  };
  const advance = (ms: number) => {
    now += ms;
    for (const [id, timer] of [...timers]) {
      if (timer.at > now) continue;
      timers.delete(id);
      timer.run();
    }
  };
  return { clock, advance, pending: () => timers.size };
}

function harness() {
  const time = fakeClock();
  const log: string[] = [];
  const tips = createTipScheduler<string>({ show: (target) => log.push(`show ${target}`), hide: () => log.push("hide"), clock: time.clock });
  return { ...time, log, tips };
}

describe("when a tip appears", () => {
  it("waits half a second of hovering", () => {
    const { tips, advance, log } = harness();
    tips.hover("copy");
    advance(TIP_OPEN_DELAY - 1);
    expect(log).toEqual([]);
    advance(1);
    expect(log).toEqual(["show copy"]);
    expect(tips.current).toBe("copy");
    expect(TIP_OPEN_DELAY).toBe(500);
  });

  it("does not appear at all if the pointer leaves first", () => {
    const { tips, advance, log, pending } = harness();
    tips.hover("copy");
    advance(300);
    tips.leave();
    advance(1000);
    expect(log).toEqual([]);
    expect(pending()).toBe(0);
  });

  it("appears at once on keyboard focus", () => {
    const { tips, log } = harness();
    tips.focus("copy");
    expect(log).toEqual(["show copy"]);
  });

  it("keeps one wait going when the pointer crosses to another control before either opened", () => {
    const { tips, advance, log } = harness();
    tips.hover("copy");
    advance(400);
    tips.hover("edit");
    advance(400);
    expect(log).toEqual([]);
    advance(100);
    expect(log).toEqual(["show edit"]);
  });
});

describe("moving between neighbours", () => {
  it("opens the next one at once while one is showing", () => {
    const { tips, advance, log } = harness();
    tips.hover("copy");
    advance(TIP_OPEN_DELAY);
    tips.hover("edit");
    expect(log).toEqual(["show copy", "show edit"]);
  });

  it("opens the next one at once within 300ms of the last one closing", () => {
    const { tips, advance, log } = harness();
    tips.hover("copy");
    advance(TIP_OPEN_DELAY);
    tips.leave();
    advance(TIP_SKIP_WINDOW);
    tips.hover("edit");
    expect(log).toEqual(["show copy", "hide", "show edit"]);
    expect(TIP_SKIP_WINDOW).toBe(300);
  });

  it("waits in full again once that window has passed", () => {
    const { tips, advance, log } = harness();
    tips.hover("copy");
    advance(TIP_OPEN_DELAY);
    tips.leave();
    advance(TIP_SKIP_WINDOW + 1);
    tips.hover("edit");
    expect(log).toEqual(["show copy", "hide"]);
    advance(TIP_OPEN_DELAY);
    expect(log).toEqual(["show copy", "hide", "show edit"]);
  });
});

describe("when a tip goes", () => {
  it("hides on leave and on blur", () => {
    const { tips, log } = harness();
    tips.focus("copy");
    tips.blur();
    tips.focus("edit");
    tips.leave();
    expect(log).toEqual(["show copy", "hide", "show edit", "hide"]);
    expect(tips.current).toBeNull();
  });

  it("goes at once on a press, Escape or scroll — and the next hover waits in full", () => {
    const { tips, advance, log } = harness();
    tips.hover("copy");
    advance(TIP_OPEN_DELAY);
    tips.dismiss();
    tips.hover("edit");
    expect(log).toEqual(["show copy", "hide"]);
    advance(TIP_OPEN_DELAY);
    expect(log).toEqual(["show copy", "hide", "show edit"]);
  });

  it("cancels a pending tip when dismissed, and hides nothing that was not showing", () => {
    const { tips, advance, log } = harness();
    tips.hover("copy");
    tips.dismiss();
    tips.leave();
    advance(1000);
    expect(log).toEqual([]);
  });

  it("does not show the same target twice", () => {
    const { tips, advance, log } = harness();
    tips.focus("copy");
    tips.hover("copy");
    tips.focus("copy");
    advance(1000);
    expect(log).toEqual(["show copy"]);
  });
});

describe("what a template may pass", () => {
  it("takes a string, or an object with a shortcut and a side", () => {
    expect(normalizeTip("复制")).toEqual({ text: "复制", placement: "top" });
    expect(normalizeTip({ text: "停止", shortcut: "Esc", placement: "bottom" })).toEqual({ text: "停止", shortcut: "Esc", placement: "bottom" });
  });

  it("reads the side from a modifier, and lets the object's own side win", () => {
    expect(normalizeTip("复制", { bottom: true })?.placement).toBe("bottom");
    expect(normalizeTip({ text: "复制", placement: "left" }, { bottom: true })?.placement).toBe("left");
  });

  it("treats nothing, false and blank text as no tip", () => {
    for (const value of [null, undefined, false, "", "   ", { text: null }, { text: "" }, {}] as const) {
      expect(normalizeTip(value)).toBeNull();
    }
  });

  it("trims the text and drops an empty shortcut", () => {
    expect(normalizeTip({ text: "  复制 ", shortcut: " " })).toEqual({ text: "复制", placement: "top" });
  });

});

describe("where the bubble goes", () => {
  const viewport = { width: 1000, height: 800 };
  const bubble = { width: 80, height: 26 };

  it("sits 6px above the control, centred on it", () => {
    expect(placeTip({ left: 460, top: 400, width: 32, height: 32 }, bubble, viewport)).toEqual({ left: 436, top: 368, placement: "top" });
  });

  it("flips below when there is no room above", () => {
    expect(placeTip({ left: 460, top: 10, width: 32, height: 32 }, bubble, viewport)).toEqual({ left: 436, top: 48, placement: "bottom" });
  });

  it("flips above when asked for below at the bottom edge", () => {
    expect(placeTip({ left: 460, top: 760, width: 32, height: 32 }, bubble, viewport, "bottom").placement).toBe("top");
  });

  it("slides sideways to stay 8px inside the viewport", () => {
    expect(placeTip({ left: 4, top: 400, width: 28, height: 28 }, bubble, viewport).left).toBe(8);
    expect(placeTip({ left: 970, top: 400, width: 28, height: 28 }, bubble, viewport).left).toBe(1000 - 8 - 80);
  });

  it("goes to the side when asked, centred vertically, and flips if that side is full", () => {
    expect(placeTip({ left: 100, top: 400, width: 32, height: 32 }, bubble, viewport, "right")).toEqual({ left: 138, top: 403, placement: "right" });
    expect(placeTip({ left: 960, top: 400, width: 32, height: 32 }, bubble, viewport, "right").placement).toBe("left");
  });

  it("keeps the asked side when neither side has room", () => {
    const tall = { width: 80, height: 600 };
    expect(placeTip({ left: 460, top: 380, width: 32, height: 32 }, tall, viewport, "top").placement).toBe("top");
  });
});

describe("the directive on the server", () => {
  const render = (value: unknown, modifiers: Record<string, boolean> = {}) =>
    renderToString(
      createSSRApp({ render: () => withDirectives(h("button", { type: "button", class: "copy" }, "复制"), [[vTip, value, "", modifiers]]) }),
    );

  it("renders the element with the tip's text where a test can read it, and without warnings", async () => {
    expect(await render("复制到剪贴板")).toBe('<button type="button" class="copy" data-pg-tip="复制到剪贴板">复制</button>');
    expect(await render({ text: "停止", shortcut: "Esc" }, { bottom: true })).toContain('data-pg-tip="停止"');
  });

  it("adds nothing when there is no tip", async () => {
    for (const value of [null, false, "", { text: null }]) {
      expect(await render(value)).toBe('<button type="button" class="copy">复制</button>');
    }
  });

});

describe("a tip that repeats the button", () => {
  // A stand-in for a laid-out button: its text, and whether that text fits.
  const button = (text: string, fits: boolean) => ({
    textContent: text, children: [], clientWidth: 60, scrollWidth: fits ? 60 : 90, clientHeight: 20, scrollHeight: 20,
  }) as unknown as Element;

  it("is left out when the whole label is showing, and kept when the label is cut short", () => {
    expect(redundant(button("新会话", true), { text: "新会话", placement: "top" })).toBe(true);
    expect(redundant(button("新会话", false), { text: "新会话", placement: "top" })).toBe(false);
  });

  it("always shows when it carries a shortcut, since the keys are not on the button", () => {
    expect(redundant(button("新会话", true), { text: "新会话", shortcut: "⌘⇧O", placement: "top" })).toBe(false);
  });

});

// A modal <dialog> is in the browser's top layer: a bubble left in the page's
// body opens behind it, whatever its z-index (an Agent's colour names, 12-04).
describe("where the bubble goes", () => {
  const page = { id: "body" } as unknown as Element;
  const dialog = { id: "dialog" } as unknown as Element;
  const inside = (found: Element | null) => ({ closest: (selector: string) => (selector === "dialog[open]" ? found : null) });

  it("goes into the open dialog its target is in", () => {
    expect(tipHost(inside(dialog), page)).toBe(dialog);
  });

  it("stays in the page for everything else", () => {
    expect(tipHost(inside(null), page)).toBe(page);
  });
});
