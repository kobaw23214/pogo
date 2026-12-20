import { describe, expect, it } from "vitest";
import { escapeIsTaken } from "./inlineForm";

const el = (attrs: Record<string, string> = {}, inside = "") => ({
  getAttribute: (name: string) => attrs[name] ?? null,
  closest: (selector: string) => (inside && selector.includes(inside) ? {} : null),
});

describe("Esc in a form that opened in place", () => {
  it("is the form's Cancel from a plain field", () => {
    expect(escapeIsTaken(el(), false)).toBe(false);
  });

  it("belongs to a list that is open on the field: it closes, the form stays", () => {
    expect(escapeIsTaken(el({ "aria-expanded": "true" }), false)).toBe(true);
    expect(escapeIsTaken(el({ "aria-expanded": "false" }), false)).toBe(false);
  });

  it("belongs to a menu, a list or a dialog opened from inside the form", () => {
    expect(escapeIsTaken(el({}, "[role=menu]"), false)).toBe(true);
    expect(escapeIsTaken(el({}, ".el-popper"), false)).toBe(true);
  });

  it("is left alone when something already handled it", () => {
    expect(escapeIsTaken(el(), true)).toBe(true);
    expect(escapeIsTaken(null, false)).toBe(true);
  });
});
