import { beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h, type Component, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { gt, i18n, setLocale } from "@/i18n";
import { tidy } from "@/components/base/testing";
import type { WorkspaceCopy } from "@/api/webUnits";

// A phone's width is a switch here: the dialog reads it as the page does (agent/phoneLayout).
vi.mock("@/agent/phoneLayout", async () => {
  const { ref } = await import("vue");
  const phone = ref(false);
  return { PHONE_QUERY: "(max-width: 599px)", usePhoneLayout: () => phone, phoneForTests: phone };
});
const { phoneForTests } = await import("@/agent/phoneLayout") as unknown as { phoneForTests: Ref<boolean> };
const { default: SaveCopyDialog } = await import("./SaveCopyDialog.vue");
const { failedChecksAsk } = await import("./copyAsk");

beforeEach(async () => { await setLocale("zh-CN"); phoneForTests.value = false; });

async function render(props: Record<string, unknown>) {
  const app = createSSRApp({ render: () => h(SaveCopyDialog as Component, props) }).use(i18n);
  app.component("el-dialog", defineComponent({
    inheritAttrs: false,
    props: { modelValue: Boolean, title: String, modalClass: String },
    setup: (p, { slots, attrs }) => () => p.modelValue ? h("div", { role: "dialog", "aria-label": p.title, class: attrs.class, "data-modal": p.modalClass }, [slots.default?.(), h("footer", slots.footer?.())]) : null,
  }));
  app.component("el-input", defineComponent({ setup: () => () => h("input") }));
  return tidy(await renderToString(app));
}
const copy: WorkspaceCopy = { found: true, service_id: "wu_1", name: "扩线原料", project_root: "expand", panel_path: "expand", based_on: 7, latest_version: 7, changed_count: 1, can_activate: true, next_version_label: "v26.11.30-rc.2", changes: [{ path: "README.md", status: "modified" }] };
const footer = (html: string) => (html.match(/<footer>(.*)<\/footer>/s)?.[1] ?? "").replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();

describe("storing a working copy on a phone (ui-details 66, after 57)", () => {
  it("rises from the bottom, the action on top and 取消 at the foot", async () => {
    const wide = await render({ open: true, copy, resolve: false, busy: false });
    expect(wide).toContain('class="pg-sheet"'); expect(wide).toContain('data-modal="pg-sheet-modal"');
    expect(footer(wide)).toBe("取消 存成 v26.11.30-rc.2");
    phoneForTests.value = true;
    const phone = await render({ open: true, copy, resolve: false, busy: false });
    expect(footer(phone)).toBe("存成 v26.11.30-rc.2 取消");
    expect(phone).toContain('data-testid="workspace-save-cancel"');
  });
});

describe("a version whose build or tests did not pass, asked once more (ui-details 57, 66)", () => {
  const words = (key: string, params: Record<string, unknown> = {}) => gt(`webServicePanel.copy.${key}`, params);
  it("keeps what runs by default, and rises from the bottom on a phone", () => {
    expect(failedChecksAsk({ version: 8, version_label: "v7.1.0", current_version: 7, current_version_label: "v7.0.0", activation_state: "needs_confirmation", failed_checks: ["UploadTest.keepsName", "EnrichTest.skipsPrivate"] }, "v7.0.0", words, "、")).toEqual({
      title: "v7.1.0 的构建或测试没过，仍然换上吗？",
      body: "已经存成 v7.1.0。换上以后没过的地方可能出错，v7.0.0 照常跑。没过的：UploadTest.keepsName、EnrichTest.skipsPrivate。",
      confirm: "仍然换上 v7.1.0", cancel: "先不换", danger: true, sheet: true,
    });
    // An answer from before labels names versions by number: they are called after it.
    expect(failedChecksAsk({ version: 3, current_version: 0 }, "v2.0.0", words, "、").body).toBe("已经存成 v3.0.0。换上以后没过的地方可能出错，v2.0.0 照常跑。");
  });
});
