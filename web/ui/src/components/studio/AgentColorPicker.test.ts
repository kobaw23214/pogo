import { beforeEach, describe, expect, it } from "vitest";
import { createSSRApp, defineComponent, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { attr } from "@/components/markupTesting";
import { AGENT_COLOR_IDS } from "@/theme/agentColors";
import AgentColorPicker from "./AgentColorPicker.vue";

beforeEach(() => { setLocale("zh-CN"); });

// The app registers Element Plus globally; the tick's el-icon gets a stub.
const ElIcon = defineComponent((_, { slots }) => () => h("i", slots.default?.()));
const render = (props: Record<string, unknown>) => renderToString(createSSRApp({ render: () => h(AgentColorPicker as Component, props) }).use(i18n).component("ElIcon", ElIcon));

describe("the colour row of an Agent's editor", () => {
  it("is a radio group of ten named swatches, the chosen one ticked and the one Tab stops on", async () => {
    const html = await render({ modelValue: "#2fa37c", labelledby: "agent-color-label" });
    const group = /<span[^>]*role="radiogroup"[^>]*>/.exec(html)?.[0];
    expect(attr(group, "aria-labelledby")).toBe("agent-color-label");
    const radios = [...html.matchAll(/<button[^>]*role="radio"[^>]*>/g)].map((match) => match[0]);
    expect(radios).toHaveLength(10);
    expect(radios.map((radio) => attr(radio, "data-color"))).toEqual([...AGENT_COLOR_IDS]);
    expect(radios.map((radio) => attr(radio, "aria-label"))).toEqual(["靛蓝", "绿", "橙", "天蓝", "红", "青", "琥珀", "石板灰", "玫红", "紫"]);
    // On hover the same name shows as a tip (v-tip, which draws nothing until the page runs): a colour is never told by its colour alone.
    expect(radios.every((radio) => attr(radio, "title") === undefined)).toBe(true);
    expect(radios.map((radio) => attr(radio, "aria-checked"))).toEqual(["false", "true", ...Array(8).fill("false")]);
    expect(radios.map((radio) => attr(radio, "tabindex"))).toEqual(["-1", "0", ...Array(8).fill("-1")]);
    // Painted with the skin's step of the colour, not the stored value.
    expect(attr(radios[1], "style")).toContain("var(--pg-agent-green)");
    expect(html.match(/<svg/g)).toHaveLength(1);
  });

  it("lets Tab stop on the first swatch while the Agent has a colour this page does not know", async () => {
    const html = await render({ modelValue: "#123456", labelledby: "x" });
    const radios = [...html.matchAll(/<button[^>]*role="radio"[^>]*>/g)].map((match) => match[0]);
    expect(radios.map((radio) => attr(radio, "tabindex"))).toEqual(["0", ...Array(9).fill("-1")]);
    expect(radios.every((radio) => attr(radio, "aria-checked") === "false")).toBe(true);
  });
});
