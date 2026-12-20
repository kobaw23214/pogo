import { describe, expect, it } from "vitest";
import { h, type Component } from "vue";
import PgField from "./PgField.vue";
import { openingTags, renderBase } from "./testing";

type SlotProps = { id: string; describedby?: string; invalid: boolean };

/** A field around a plain input that takes what the slot hands it. */
const render = async (props: Record<string, unknown>) =>
  (
    await renderBase(PgField as Component, props, {
      default: (slot: SlotProps) =>
        h("input", { id: slot.id, "aria-describedby": slot.describedby, "aria-invalid": slot.invalid ? "true" : undefined }),
    })
  ).html;

const attr = (tag: string, name: string) => new RegExp(` ${name}="([^"]*)"`).exec(tag)?.[1];

describe("a row of a form", () => {
  it("labels its control with a real label", async () => {
    const html = await render({ label: "接口地址" });
    const label = openingTags(html, "label")[0];
    const input = openingTags(html, "input")[0];
    expect(html).toContain(">接口地址</label>");
    expect(attr(label, "for")).toBe(attr(input, "id"));
    expect(attr(input, "id")).toBeTruthy();
  });

  it("writes the hint under the label and ties it to the control", async () => {
    const html = await render({ label: "接口地址", hint: "通常以 /v1 结尾" });
    expect(html.indexOf("通常以 /v1 结尾")).toBeGreaterThan(html.indexOf("</label>"));
    expect(html.indexOf("通常以 /v1 结尾")).toBeLessThan(html.indexOf("<input"));
    const hint = openingTags(html, "span").find((tag) => tag.includes("pg-field__hint"))!;
    expect(attr(openingTags(html, "input")[0], "aria-describedby")).toBe(attr(hint, "id"));
  });

  it("describes nothing when there is no hint", async () => {
    const input = openingTags(await render({ label: "名称" }), "input")[0];
    expect(attr(input, "aria-describedby")).toBeUndefined();
  });
});

describe("a line about the value", () => {
  it("announces an error, marks the row, and tells the control", async () => {
    const html = await render({ label: "额外的请求参数", hint: "JSON", error: "不是合法的 JSON" });
    const message = openingTags(html, "span").find((tag) => tag.includes("pg-field__message"))!;
    expect(message).toContain('role="alert"');
    expect(message).toContain("is-error");
    expect(openingTags(html, "div")[0]).toContain("is-invalid");
    const input = openingTags(html, "input")[0];
    expect(attr(input, "aria-invalid")).toBe("true");
    // Described by the hint and by the error, in that order.
    const hint = openingTags(html, "span").find((tag) => tag.includes("pg-field__hint"))!;
    expect(attr(input, "aria-describedby")).toBe(`${attr(hint, "id")} ${attr(message, "id")}`);
  });

  it("confirms quietly that a value parses, without an alert", async () => {
    const html = await render({ label: "额外的请求参数", ok: "格式正确" });
    expect(html).toContain("格式正确");
    expect(html).toContain("is-ok");
    expect(html).not.toContain('role="alert"');
    expect(openingTags(html, "div")[0]).not.toContain("is-invalid");
  });

  it("shows the error and not the confirmation when given both", async () => {
    const html = await render({ label: "x", error: "不对", ok: "格式正确" });
    expect(html).toContain("不对");
    expect(html).not.toContain("格式正确");
  });
});

describe("a control made of several elements", () => {
  it("names the group instead of pointing a label at one input", async () => {
    const html = await render({ label: "请求头", hint: "有些网关需要", group: true });
    expect(openingTags(html, "label")).toEqual([]);
    const root = openingTags(html, "div")[0];
    expect(root).toContain('role="group"');
    const label = openingTags(html, "span").find((tag) => tag.includes("pg-field__label"))!;
    const hint = openingTags(html, "span").find((tag) => tag.includes("pg-field__hint"))!;
    expect(attr(root, "aria-labelledby")).toBe(attr(label, "id"));
    expect(attr(root, "aria-describedby")).toBe(attr(hint, "id"));
  });
});
