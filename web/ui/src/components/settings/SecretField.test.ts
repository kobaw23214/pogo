import { describe, expect, it } from "vitest";
import { createSSRApp, defineComponent, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { openingTags, tidy } from "@/components/base/testing";
import SecretField from "./SecretField.vue";
import { SAVED_SECRET } from "./savedSecret";

// Element's input, reduced to the element it stands for: what reaches it is
// what the test reads.
const InputStub = defineComponent({
  inheritAttrs: false,
  props: { modelValue: String, type: String, placeholder: String, disabled: Boolean },
  setup(props, { attrs }) {
    return () => h("input", { ...attrs, value: props.modelValue, type: props.type, placeholder: props.placeholder, disabled: props.disabled || undefined });
  },
});

const words = { savedLabel: "已保存", replaceLabel: "更换", keepLabel: "不换了" };

async function render(props: Record<string, unknown>): Promise<string> {
  const app = createSSRApp({ render: () => h(SecretField as Component, { ...words, ...props }) });
  app.component("ElInput", InputStub);
  return tidy(await renderToString(app));
}

describe("a field holding a saved secret", () => {
  it("says it is saved and offers to replace it, with no input to mistake for the value", async () => {
    const html = await render({ modelValue: SAVED_SECRET, ariaLabel: "请求头的值" });
    expect(html).toContain("已保存");
    expect(html).not.toContain(SAVED_SECRET);
    expect(openingTags(html, "input")).toHaveLength(0);
    const buttons = openingTags(html, "button");
    expect(buttons).toHaveLength(1);
    expect(html).toContain(">更换</button>");
    // The group carries the name the input would have had.
    expect(openingTags(html, "div")[0]).toContain('role="group"');
    expect(openingTags(html, "div")[0]).toContain('aria-label="请求头的值"');
  });

  it("does not offer the way back before anything was replaced", async () => {
    expect(await render({ modelValue: SAVED_SECRET })).not.toContain("不换了");
  });

  it("cannot be replaced while the form is disabled", async () => {
    const html = await render({ modelValue: SAVED_SECRET, disabled: true });
    expect(openingTags(html, "button")[0]).toContain("disabled");
  });
});

describe("a field holding anything else", () => {
  it("is an ordinary input with its value, name and description", async () => {
    const html = await render({ modelValue: "enable", id: "f1", ariaLabel: "请求头的值", describedby: "f1-hint", placeholder: "enable" });
    const input = openingTags(html, "input")[0];
    expect(input).toContain('value="enable"');
    expect(input).toContain('id="f1"');
    expect(input).toContain('aria-label="请求头的值"');
    expect(input).toContain('aria-describedby="f1-hint"');
    expect(input).toContain('type="text"');
    expect(html).not.toContain("已保存");
    expect(openingTags(html, "button")).toHaveLength(0);
  });

  it("hides what is typed when the value is always a secret", async () => {
    const input = openingTags(await render({ modelValue: "", concealed: true }), "input")[0];
    expect(input).toContain('type="password"');
    expect(input).toContain('autocomplete="new-password"');
  });

  it("marks an invalid value for the eye and for a screen reader", async () => {
    const input = openingTags(await render({ modelValue: "$TOKEN", invalid: true }), "input")[0];
    expect(input).toContain("is-invalid");
    expect(input).toContain('aria-invalid="true"');
  });
});
