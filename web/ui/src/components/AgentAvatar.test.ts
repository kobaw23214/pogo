import { describe, expect, it } from "vitest";
import { createSSRApp, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import AgentAvatar, { AVATAR_COLORS, AVATAR_ICONS } from "./AgentAvatar.vue";
import { AGENT_COLOR_IDS } from "@/theme/agentColors";
import { AGENT_ICONS, agentIconDrawing } from "./agentIcons";

const render = (props: Record<string, unknown>) => renderToString(createSSRApp({ render: () => h(AgentAvatar as Component, props) }));
const drawing = (name: string) => renderToString(createSSRApp({ render: () => h(agentIconDrawing(name)) }));
// The drawing alone: without its size and the tile's scope id.
const inner = (markup: string) => /<svg[\s\S]*<\/svg>/.exec(markup)?.[0].replace(/ (width|height)="\d+"/g, "").replace(/\sdata-v-[\w-]+(?:="")?/g, "") ?? "";

describe("an Agent's tile", () => {
  it("offers the editor the thirty marks and the ten colours", () => {
    expect(AVATAR_ICONS).toBe(AGENT_ICONS);
    expect(AVATAR_COLORS).toBe(AGENT_COLOR_IDS);
    expect(AVATAR_COLORS[0]).toBe("#5965e8");
  });

  it("paints the mark in the skin's step of its colour, on 8% of it", async () => {
    const html = await render({ icon: "mail", color: "#9061d8", size: 40, radius: 8, glyph: 20 });
    expect(html).toContain("color:var(--pg-agent-violet)");
    expect(html).toContain("background:color-mix(in srgb, currentColor 8%, transparent)");
    expect(html).toContain("width:40px");
    expect(html).toContain("border-radius:8px");
    expect(html).toMatch(/<svg[^>]*width="20"[^>]*height="20"/);
    expect(inner(html)).toBe(inner(await drawing("mail")));
  });

  it("draws an icon or a colour it does not know as the spark in indigo, as it always did", async () => {
    const html = await render({ icon: "robot", color: "#123456" });
    expect(html).toContain("color:var(--pg-agent-indigo)");
    expect(inner(html)).toBe(inner(await drawing("spark")));
    // The six colours from before keep their names, whatever the case they were stored in.
    expect(await render({ icon: "spark", color: "#D9A036" })).toContain("var(--pg-agent-amber)");
  });

  it("is hidden from a screen reader: the Agent's name beside it says who it is", async () => {
    expect(await render({ icon: "spark", color: "#5965e8" })).toMatch(/^<span[^>]*aria-hidden="true"/);
  });
});
