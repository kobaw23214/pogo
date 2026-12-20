import { readFileSync, readdirSync, statSync } from "node:fs";
import { describe, expect, it } from "vitest";

/**
 * The choice controls have one look each, everywhere (ui-details 27). Their
 * shape lives in styles/_element.scss, over Element's own per-size rules; a
 * page that draws its own switch or its own dialog title is where the site
 * stops looking like one thing.
 */
const root = new URL("../", import.meta.url);
const element = readFileSync(new URL("styles/_element.scss", root), "utf8");

/** The declarations of the rule whose selector list includes `selector`. */
function declarations(selector: string): string {
  const at = element.indexOf(selector);
  expect(at, selector).toBeGreaterThanOrEqual(0);
  const open = element.indexOf("{", at);
  return element.slice(open + 1, element.indexOf("}", open));
}

function stylesheets(dir = ""): string[] {
  return readdirSync(new URL(dir, root)).flatMap((name) => {
    const path = dir + name;
    if (statSync(new URL(path, root)).isDirectory()) return stylesheets(`${path}/`);
    return /\.(vue|scss|css)$/.test(name) ? [path] : [];
  });
}

describe("the switch", () => {
  it("is 36 × 20 at every size Element has", () => {
    for (const size of [".el-switch ", ".el-switch--small ", ".el-switch--large "]) {
      const rule = declarations(`${size}.el-switch__core`);
      expect(rule, size).toContain("min-width: 36px");
      expect(rule, size).toContain("height: 20px");
    }
  });

  it("has a 16 knob that sits 2 in from either end", () => {
    expect(declarations(".el-switch--small .el-switch__core .el-switch__action")).toContain("width: 16px");
    expect(declarations(".el-switch--small.is-checked .el-switch__core .el-switch__action")).toContain("left: calc(100% - 17px)");
  });

  // Board 42: the browser refuses notifications, so the switch is off and
  // cannot be turned on. It is the border's grey, not the live "off" dimmed.
  it("that is off and out of reach is the border's grey, solid", () => {
    const rule = declarations(".el-switch.is-disabled:not(.is-checked)");
    expect(rule).toContain("opacity: 1");
    expect(rule).toContain("--el-switch-off-color: var(--el-border-color)");
  });

  it("is not redrawn by a page", () => {
    const offenders = stylesheets().filter((path) => path !== "styles/_element.scss" && /\.el-switch__(core|action)/.test(readFileSync(new URL(path, root), "utf8")));
    expect(offenders).toEqual([]);
  });
});

describe("a dialog's title", () => {
  it("is 16 on 24, semibold, for a dialog and for a message box", () => {
    expect(declarations(".el-dialog {")).toContain("--el-dialog-title-font-size: var(--pg-font-body)");
    expect(declarations(".el-message-box {")).toContain("--el-messagebox-font-size: var(--pg-font-body)");
    const title = declarations(".el-dialog__title,");
    expect(title).toContain("font-weight: 600");
    expect(title).toContain("line-height: 1.5rem"); // 24px at the default text size
  });
});
