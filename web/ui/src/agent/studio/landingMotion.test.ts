import { createLandingScenes } from "../../components/studio/landingScenes";
import { describe, expect, it } from "vitest";
import {
  cinemaPlanes,
  easeScene,
  landingMotionPreference,
  landingMotionPreferenceKey,
} from "../../components/studio/landingMotionConfig";

describe("landing motion preference", () => {
  it("keeps the existing opt-out and defaults to motion for new visitors", () => {
    expect(landingMotionPreferenceKey).toBe("pogo:landing-motion:v1");
    expect(landingMotionPreference("off")).toBe(false);
    for (const saved of [null, "on", "legacy"]) expect(landingMotionPreference(saved)).toBe(true);
  });
});

function scene(width: number, height: number) {
  const nodes = new Map<string, HTMLElement>();
  function find(selector: string) {
    if (!nodes.has(selector)) {
      nodes.set(selector, {
        style: {},
        offsetLeft: 0,
        offsetTop: 0,
        offsetWidth: 100,
        offsetHeight: 100,
        getBoundingClientRect: () => ({ left: 0 }),
      } as unknown as HTMLElement);
    }
    return nodes.get(selector)!;
  }
  Object.assign(find(".opening-stage"), {
    offsetWidth: width,
    offsetHeight: height,
    parentElement: { offsetHeight: height + 650 },
  });
  for (const id of [".anatomy-front", ".demo-window", ".example-group", ".bp5"]) {
    Object.assign(find(id), { offsetTop: 2500 });
  }
  // The mobile board is centred using CSS translate. offsetLeft alone
  // would shift every paper by 200px and crop the right side of the spread.
  Object.assign(find(".opening-art"), { offsetLeft: -200 });
  const root = { querySelector: find, clientHeight: height + 76 } as unknown as HTMLElement;
  const handler = createLandingScenes(root)!;
  handler.measure(height, 4600);
  return { ...handler, find };
}

describe("landing chapter animation", () => {
  it.each([
    [1440, 824],
    [375, 640],
    [820, 1024],
    [2560, 1004],
  ])("unfolds all eleven layers at %i x %i and reverses to the original collage", (width, height) => {
    const s = scene(width, height);
    s.paint(0);
    const positions = () => cinemaPlanes.map((plane) => s.find(".atlas-" + plane.id).style.transform);
    const closed = positions();
    expect(s.find(".opening-copy").style.opacity).toBe("1");
    s.paint(650);
    expect(s.find(".opening-copy").style.visibility).toBe("hidden");
    expect(s.find(".atlas-center").style.opacity).toBe("1");
    const open = positions();
    for (const [i, plane] of cinemaPlanes.entries()) {
      expect(open[i]).not.toBe(closed[i]);
      const zoom = (pose: string) => Number(pose.match(/scale\(([^)]+)\)/)![1]);
      expect(zoom(closed[i])).toBe(1);
      expect(zoom(open[i])).toBeGreaterThan(1.2);
      expect(zoom(open[i])).toBeLessThanOrEqual(1.4);
      const [x, y] = width <= height ? plane.tall : plane.wide;
      const [dx, dy] = open[i]
        .match(/translate\(([^,]+),([^)]+)/)!
        .slice(1)
        .map(parseFloat);
      expect(dx + 50).toBeCloseTo((width * x) / 100);
      expect(dy + 50).toBeCloseTo((height * y) / 100);
    }
    s.paint(0);
    expect(positions()).toEqual(closed);
    expect(s.find(".opening-copy").style.visibility).toBe("");
  });

  it("seeks the collage, workspace, examples and end papers without waiting for timers", () => {
    const s = scene(1280, 800);
    for (const id of [".anatomy-front", ".demo-window", ".example-group", ".bp5"]) {
      const style = s.find(id).style;
      s.paint(0);
      expect(style.translate).not.toBe("");
      s.paint(2500);
      expect(style.translate).toBe("");
      s.paint(1950);
      expect(style.translate).not.toBe("");
    }
    s.reset();
    expect(s.find(".opening-copy").style.opacity).toBe("1");
    expect(s.find(".demo-window").style.translate).toBe("");
  });

  it("eases only inside each paper's staggered time range", () => {
    expect([-1, 0, 0.5, 1, 2].map(easeScene)).toEqual([0, 0, 0.5, 1, 1]);
  });
});
