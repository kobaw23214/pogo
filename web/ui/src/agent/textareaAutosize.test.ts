import { describe, expect, it } from "vitest";
import { fitTextarea } from "./textareaAutosize";

// A stand-in for a textarea: its scrollHeight is the height of its text, but
// never less than the height it has been given — which is how a real one
// behaves, and why the fit has to let go of the height before reading it.
function box(textHeight: number, height: string) {
  const style = { height } as CSSStyleDeclaration;
  return {
    style,
    get scrollHeight() {
      const given = style.height === "auto" || style.height === "" ? 0 : parseFloat(style.height);
      return Math.max(textHeight, given);
    },
  };
}

describe("fitTextarea", () => {
  it("grows the box to its text", () => {
    const el = box(78, "26px");
    fitTextarea(el);
    expect(el.style.height).toBe("78px");
  });

  it("comes back down when the text gets shorter", () => {
    const el = box(26, "104px");
    fitTextarea(el);
    expect(el.style.height).toBe("26px");
  });
});
