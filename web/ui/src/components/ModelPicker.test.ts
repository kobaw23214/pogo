import { describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { ModelInfo } from "@/api/types";
import type { PgMenuEntry } from "@/components/base";

// The base menu opens into a teleport the server render cannot show; this
// stand-in prints the rows it is given, which is what the picker decides.
vi.mock("@/components/base", async (original) => ({
  ...(await original<typeof import("@/components/base")>()),
  PgMenu: defineComponent({
    props: ["items", "label", "placement"],
    setup: (p, { slots }) => () => h("div", { class: "menu-stub", "data-label": p.label }, [
      slots.trigger?.({ props: { "aria-haspopup": "menu" }, open: false }),
      ...(p.items as PgMenuEntry[]).map((entry) => "key" in entry
        ? h("div", { class: "row", "data-key": entry.key, "data-checked": String(entry.checked), "data-disabled": String(!!entry.disabled) }, `${entry.label} | ${entry.hint ?? ""}`)
        : h("hr")),
    ]),
  }),
}));
import { i18n, setLocale } from "@/i18n";
import ModelPicker from "./ModelPicker.vue";

setLocale("zh-CN");
const model = (id: string, extra: Partial<ModelInfo> = {}): ModelInfo =>
  ({ id, provider: "mock", context_window: 200_000, max_tokens: 8192, configured: true, ...extra } as ModelInfo);
const render = (props: { models: ModelInfo[]; current?: string }) => renderToString(createSSRApp({ render: () => h(ModelPicker, props) }).use(i18n));

describe("the model menu", () => {
  it("is the base menu: one row per model, its provider and context at the right, the current one ticked", async () => {
    const html = await render({ models: [model("demo-model"), model("demo-long", { context_window: 1_000_000 }), model("demo-power", { context_window: 262_144 })], current: "demo-model" });
    expect(html).toContain('data-label="模型"');
    expect(html).toMatch(/<button[^>]*aria-haspopup="menu"[^>]*class="picker-btn"[^>]*data-testid="model-picker"/);
    expect(html).toMatch(/data-key="demo-model" data-checked="true"[^>]*>demo-model \| mock · 上下文 200K</);
    expect(html).toMatch(/data-key="demo-long" data-checked="false"[^>]*>demo-long \| mock · 上下文 1M</);
    // As the Models page writes it: 262144 is 256K, not 262K.
    expect(html).toMatch(/data-key="demo-power" data-checked="false"[^>]*>demo-power \| mock · 上下文 256K</);
  });

  it("says that a context is not set instead of 0K", async () => {
    const html = await render({ models: [model("demo-model", { context_window: 0 })], current: "demo-model" });
    expect(html).toMatch(/data-key="demo-model"[^>]*>demo-model \| mock · 没填上下文</);
    expect(html).not.toContain("0K");
  });

  it("lists a model without its key but does not let it be chosen, and says what is missing", async () => {
    const html = await render({ models: [model("demo-model"), model("other", { configured: false, key_env: "OTHER_KEY" })], current: "demo-model" });
    expect(html).toMatch(/data-key="other" data-checked="false" data-disabled="true"[^>]*>other \| 需要 OTHER_KEY</);
  });
});
