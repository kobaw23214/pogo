import { describe, expect, it } from "vitest";
import { createSSRApp, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import type { StarterCard } from "@/api/types";
import { tidy } from "./base/testing";
import FollowupChips from "./FollowupChips.vue";

// What the row and its preview card are made of. How the card opens, where it
// goes and when is the tip scheduler's and placeTip's (base/tip.test.ts) and,
// in a browser, the e2e walk's (scripts/trial/e2e/followups.cjs).

const chips: StarterCard[] = [
  { title: "按目录统计", prompt: "把工作区里每个目录的文件数和总大小列成一张表" },
  { title: "继续找照片", prompt: "继续找照片" },
  { title: "只有标题" },
];

async function render(list: StarterCard[] = chips) {
  setLocale("zh-CN");
  const context: { teleports?: Record<string, string> } = {};
  const html = await renderToString(createSSRApp({ render: () => h(FollowupChips as Component, { chips: list }) }).use(i18n), context);
  return { html: tidy(html), body: tidy(context.teleports?.body ?? "") };
}

describe("the follow-up chips", () => {
  it("are buttons named by the whole question they send", async () => {
    const { html } = await render();
    const buttons = html.match(/<button[^>]*>[^<]*<\/button>/g) ?? [];
    expect(buttons).toHaveLength(3);
    expect(buttons[0]).toContain('aria-label="把工作区里每个目录的文件数和总大小列成一张表"');
    expect(buttons[0]).toContain(">按目录统计</button>");
    expect(buttons[2]).toContain('aria-label="只有标题"');
    // Nothing describes a chip until its card is showing.
    expect(html).not.toContain("aria-describedby");
  });

  it("have one preview card for the whole row, out in <body>, closed", async () => {
    const { html, body } = await render();
    expect(html).not.toContain("followup-tip");
    const cards = body.match(/<div[^>]*class="[^"]*followup-tip[^"]*"[^>]*>/g) ?? [];
    expect(cards).toHaveLength(1);
    const [card] = cards;
    expect(card).toContain('role="tooltip"');
    expect(card).toMatch(/id="[^"]+-followup-tip"/);
    expect(card).toContain('class="el-popper followup-tip is-light"');
    expect(card).not.toContain("is-open");
    expect(card).toContain('data-popper-placement="top"');
    expect(body).toContain("追问建议 · 点击发送");
    expect(body).toContain('class="el-popper__arrow"');
  });

  it("place the card with left and top, and move it to a neighbour with translate, never with transform", async () => {
    const { body } = await render();
    const [card] = body.match(/<div[^>]*class="[^"]*followup-tip[^"]*"[^>]*>/g) ?? [];
    expect(card).toMatch(/style="left:0px;\s*top:0px;\s*translate:0px 0px;?"/);
    expect(card).not.toContain("transform");
  });
});
