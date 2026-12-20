import { describe, expect, it } from "vitest";
import { buildTokens, contrast, TEXT_CONTRAST } from "./build";
import { mix } from "./color";
import { THEME_SEEDS } from "./themes";

/**
 * An @Agent in a group conversation is an accent pill: accent words on the
 * lightest accent wash, and under the pointer the wash deepens (the pill opens
 * a card, so it answers a hover). The words are 14px, so they have to read at
 * 4.5:1 on both washes, on every skin.
 *
 * The hover wash is the one MentionText.vue mixes: half way from light-9 to
 * light-8. The whole step failed on one of the skins shipped when it was
 * chosen, and on Paper it clears the threshold by six hundredths, which is no
 * room at all — the second test keeps that reason true, so the mix is not
 * "simplified" back.
 */
describe("the @Agent pill's words", () => {
  it.each(THEME_SEEDS)("$id: read at 4.5:1 at rest and under the pointer", (seed) => {
    const tokens = buildTokens(seed);
    const words = tokens["--pg-accent-text"];
    const rest = tokens["--el-color-primary-light-9"];
    // Keep in sync with .mention-pill.agent:hover in MentionText.vue.
    const hover = mix(tokens["--el-color-primary-light-8"], tokens["--el-color-primary-light-9"], 0.5);
    expect(contrast(words, rest), `${seed.id} at rest`).toBeGreaterThanOrEqual(TEXT_CONTRAST);
    expect(contrast(words, hover), `${seed.id} under the pointer`).toBeGreaterThanOrEqual(TEXT_CONTRAST);
  });

  it("would have no room on the whole step", () => {
    const whole = THEME_SEEDS.map((seed) => {
      const tokens = buildTokens(seed);
      return contrast(tokens["--pg-accent-text"], tokens["--el-color-primary-light-8"]);
    });
    expect(Math.min(...whole)).toBeLessThan(TEXT_CONTRAST + 0.1);
  });
});
