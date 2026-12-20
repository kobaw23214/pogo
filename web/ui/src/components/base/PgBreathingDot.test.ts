import { describe, expect, it } from "vitest";
import type { Component } from "vue";
import PgBreathingDot from "./PgBreathingDot.vue";
import { renderBase } from "./testing";

const render = async (props: Record<string, unknown> = {}) => (await renderBase(PgBreathingDot as Component, props)).html;

describe("the breathing dot", () => {
  it("is 8px, the accent, and decorative beside its text", async () => {
    const html = await render();
    expect(html).toContain('class="is-accent pg-dot"');
    expect(html).toContain("width:8px;height:8px");
    expect(html).toContain('aria-hidden="true"');
    expect(html).not.toContain("role=");
  });

  it("is announced by name when it stands alone", async () => {
    const html = await render({ label: "正在运行" });
    expect(html).toContain('role="img"');
    expect(html).toContain('aria-label="正在运行"');
    expect(html).not.toContain("aria-hidden");
  });

  it("takes a size, a tone and a halo", async () => {
    const html = await render({ size: 6, tone: "muted", halo: true });
    expect(html).toContain("width:6px;height:6px");
    expect(html).toContain("is-muted");
    expect(html).toContain("has-halo");
  });

  it("breathes with the shared animation and nothing of its own", async () => {
    const source = (await import("./PgBreathingDot.vue?raw")).default as string;
    expect(source).toContain("animation: var(--pg-breathe);");
    expect(source).not.toContain("@keyframes");
    expect(source.match(/animation:/g)).toHaveLength(1);
  });
});
