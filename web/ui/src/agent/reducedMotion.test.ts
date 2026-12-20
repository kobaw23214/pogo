import { afterEach, describe, expect, it, vi } from "vitest";
import { prefersReducedMotion, scrollMotion } from "./reducedMotion";

function media(matches: boolean) {
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: matches && query.includes("prefers-reduced-motion"), media: query, addEventListener() {}, removeEventListener() {} }));
}

describe("scripted motion asks whether less motion was asked for", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("scrolls smoothly by default", () => {
    media(false);
    expect(prefersReducedMotion()).toBe(false);
    expect(scrollMotion()).toBe("smooth");
  });

  it("scrolls at once under reduced motion", () => {
    media(true);
    expect(prefersReducedMotion()).toBe(true);
    expect(scrollMotion()).toBe("auto");
  });

  it("treats a missing matchMedia as no preference", () => {
    vi.stubGlobal("matchMedia", undefined);
    expect(prefersReducedMotion()).toBe(false);
  });
});
