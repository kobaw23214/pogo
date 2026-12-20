import { describe, expect, it } from "vitest";
import type { Component } from "vue";
import PgSkipLink from "./PgSkipLink.vue";
import { openingTags, renderBase } from "./testing";

describe("the skip link", () => {
  it("is a link that says where it goes, drawn by the global skip style", async () => {
    const { html } = await renderBase(PgSkipLink as Component, { label: "跳到输入框", target: ".composer textarea" });
    const link = openingTags(html, "a")[0];
    expect(link).toContain('class="pg-skip"');
    expect(link).toContain('href="#"');
    expect(html).toContain(">跳到输入框</a>");
  });
});
