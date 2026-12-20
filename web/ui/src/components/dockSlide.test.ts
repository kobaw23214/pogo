import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

/**
 * The right panel opens and closes by a transform, not by easing its width
 * (ui-details 33). A width that eases lays the conversation beside it out
 * again on every frame; on a 200-turn conversation at a quarter of the CPU
 * that was three or four frames of 35 to 79 ms in an opening. Now the layout
 * flips once and two things travel: the sheet (DockArea.vue) and what is in
 * the conversation's column (page/useDock.ts).
 *
 * There is no DOM in this project's test run, so this holds the two files to
 * the shape of it; what moves, for how long, is read off a trial instance by
 * scripts/trial/motion.cjs ("右侧面板 打开": script transform 240ms on the
 * sheet and the column's two parts, and no width transition).
 */
const read = (file: string) => readFileSync(new URL(file, import.meta.url), "utf8");
const dock = read("./DockArea.vue");
const page = read("../agent/page/useDock.ts");

describe("the right panel's opening and closing", () => {
  it("takes the width's transition away for that one change, and only for it", () => {
    const flip = /&\.flip \{\s*transition: none;/.exec(dock);
    expect(flip, "the .flip rule").not.toBeNull();
    // Maximizing and restoring still ease the width.
    expect(dock).toMatch(/\.dock \{[\s\S]*?transition: width var\(--pg-dur-mid\) var\(--pg-ease\);/);
    expect(dock).toContain("flip: flipping, leaving }");
  });

  it("slides the sheet in on the slow step and out one step faster, on the one curve", () => {
    expect(dock).toContain('import { MOTION_EASE, MOTION_MID_MS, MOTION_SLOW_MS } from "@/agent/motionTokens";');
    expect(dock).toContain("{ duration: now ? MOTION_SLOW_MS : MOTION_MID_MS, easing: MOTION_EASE }");
    expect(dock).not.toMatch(/duration:\s*\d/);
  });

  it("keeps the sheet that is leaving drawn, with what was in it, until it is out", () => {
    expect(dock).toContain('v-show="open || leaving" ref="innerEl" class="dock-inner" :inert="leaving || undefined"');
    expect(dock).toContain("const drawn = computed(() => props.active ?? (leaving.value ? lastActive.value : null));");
    // Every sheet is shown by what is drawn, not by what is active.
    expect(dock.match(/v-show="active === '/g)).toBeNull();
    expect(dock.match(/v-show="drawn === '/g)?.length).toBe(8);
  });

  it("slides nothing on a phone, in the immersive view, maximized, or with reduced motion", () => {
    expect(dock).toContain("if (!panelEl.value || props.immersive || canvasWorkspace.value || props.maximized || windowW.value <= PHONE_MAX || still) return;");
    expect(page).toMatch(/if \(!main \|\| phone\.value \|\| stillMotion\(\)\) return;/);
  });

  it("lets the conversation glide half of what its column changed by, cut to the column while it moves", () => {
    expect(page).toContain("const from = { transform: `translateX(${(before - after) / 2}px)` }, to = { transform: \"translateX(0)\" };");
    expect(page).toContain("part.animate([from, to], now ? SLIDE_IN : SLIDE_OUT)");
    expect(page).toContain('chat.style.overflow = "clip";');
    expect(page).toContain('if (run === dockGlide) chat.style.overflow = "";');
  });
});
