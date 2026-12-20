import { beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h, type Component, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { tidy } from "@/components/base/testing";

// A phone's width is a switch here: the dialog reads it as the page does (agent/phoneLayout).
vi.mock("@/agent/phoneLayout", async () => {
  const { ref } = await import("vue");
  const phone = ref(false);
  return { PHONE_QUERY: "(max-width: 599px)", usePhoneLayout: () => phone, phoneForTests: phone };
});
const { phoneForTests } = await import("@/agent/phoneLayout") as unknown as { phoneForTests: Ref<boolean> };
const { default: WorkflowDeleteDialog } = await import("./WorkflowDeleteDialog.vue");

beforeEach(async () => { await setLocale("zh-CN"); phoneForTests.value = false; });

async function render(props: Record<string, unknown>) {
  const app = createSSRApp({ render: () => h(WorkflowDeleteDialog as Component, props) }).use(i18n);
  app.component("el-dialog", defineComponent({
    inheritAttrs: false,
    props: { modelValue: Boolean, title: String, modalClass: String },
    setup: (p, { slots, attrs }) => () => p.modelValue ? h("div", { role: "dialog", "aria-label": p.title, class: attrs.class, "data-modal": p.modalClass, "data-testid": attrs["data-testid"] }, [slots.default?.(), h("footer", slots.footer?.())]) : null,
  }));
  return tidy(await renderToString(app));
}
const words = (html: string) => html.replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();
const footer = (html: string) => words(html.match(/<footer>(.*)<\/footer>/s)?.[1] ?? "");

describe("the workflow delete dialog", () => {
  it("names the workflow and says what each way of deleting does", async () => {
    const html = await render({ name: "资料整理与报告" });
    expect(html).toContain('aria-label="删除「资料整理与报告」"');
    expect(html).toContain('data-testid="workflow-delete-dialog"');
    const said = words(html);
    expect(said).toContain("删除并保留历史 移到「已移除」，运行记录和产物都还在");
    expect(said).toContain("彻底删除 连同定义、各版本、运行记录、产物和运行目录里的文件、事件绑定一起删除，无法恢复。用量和账单记录不受影响。");
    expect(await render({ name: null })).not.toContain("dialog");
  });

  it("puts 取消 first on a desk, and last under the two answers on a phone; 彻底删除 is never the solid one", async () => {
    const wide = await render({ name: "日报" });
    expect(wide).toContain('class="pg-sheet"'); expect(wide).toContain('data-modal="pg-sheet-modal"');
    expect(footer(wide)).toBe("取消 彻底删除 删除并保留历史");
    const classOf = (id: string) => wide.match(new RegExp(`<button[^>]*class="([^"]*)"[^>]*data-testid="${id}"`))?.[1].split(" ") ?? [];
    expect(classOf("workflow-delete-purge")).toEqual(expect.arrayContaining(["is-danger", "pg-btn--outline"]));
    expect(classOf("workflow-delete-purge")).not.toContain("pg-btn--solid");
    expect(classOf("workflow-delete-keep")).toContain("pg-btn--solid");
    phoneForTests.value = true;
    expect(footer(await render({ name: "日报" }))).toBe("删除并保留历史 彻底删除 取消");
  });

  it("answers with the way chosen, or closes", async () => {
    const emitted: string[] = [];
    const app = createSSRApp({ render: () => h(WorkflowDeleteDialog as Component, { name: "日报", onKeep: () => emitted.push("keep"), onPurge: () => emitted.push("purge"), onClose: () => emitted.push("close") }) }).use(i18n);
    const buttons: Record<string, () => void> = {};
    app.component("el-dialog", defineComponent({
      props: { modelValue: Boolean },
      emits: ["update:modelValue"],
      setup: (p, { slots, emit }) => () => {
        const footer = slots.footer?.() ?? [];
        const walk = (nodes: unknown[]): void => nodes.forEach(node => {
          const vnode = node as { props?: Record<string, unknown>; children?: unknown };
          const id = vnode.props?.["data-testid"] as string | undefined;
          if (id && typeof vnode.props?.onClick === "function") buttons[id] = vnode.props.onClick as () => void;
          if (Array.isArray(vnode.children)) walk(vnode.children);
        });
        walk(footer);
        buttons.esc = () => emit("update:modelValue", false);
        return p.modelValue ? h("div", footer) : null;
      },
    }));
    await renderToString(app);
    buttons["workflow-delete-keep"]!(); buttons["workflow-delete-purge"]!(); buttons.esc!();
    expect(emitted).toEqual(["keep", "purge", "close"]);
  });
});
