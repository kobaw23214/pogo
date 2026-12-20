import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, effectScope, h, nextTick, reactive, type Ref } from "vue";
import { renderToString } from "vue/server-renderer";
const host = vi.hoisted(() => ({ content: vi.fn(), cleanup: [] as (() => void)[] }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), onBeforeUnmount: (cleanup: () => void) => host.cleanup.push(cleanup), useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", async original => { const { ref } = await import("vue"); return { ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: (key: string) => key, d: () => "", locale: ref("zh-CN") }) }; });
vi.mock("@/api/client", () => ({ api: { fileContent: host.content }, authHeaders: () => ({}), fileDownloadURL: (path: string) => `/download/${path}`, fileRawURL: (path: string) => `/raw/${path}` }));
vi.mock("@/agent/officeTransport", () => ({ officeApi: {}, officePathMounted: () => false }));
vi.mock("./MarkdownView.vue", () => ({ default: defineComponent({ setup: () => () => h("div") }) }));
vi.mock("./MermaidDiagram.vue", () => ({ default: defineComponent({ setup: () => () => h("div") }) }));
import FilePreview from "./FilePreview.vue";

interface Props { path: string; sessionId: string | null; citation: boolean }
type Controller = { failed: Ref<string>; isFolder: Ref<boolean> };
const scopes: ReturnType<typeof effectScope>[] = [];
async function flush() { for (let i = 0; i < 30; i++) await Promise.resolve(); await nextTick(); }
function mount(path: string) {
  const props = reactive<Props>({ path, sessionId: "conversation-a", citation: false });
  const scope = effectScope(); scopes.push(scope);
  const controller = scope.run(() => (FilePreview as unknown as { setup(p: unknown, ctx: unknown): Controller }).setup(props, { emit: vi.fn(), expose() {} }))!;
  return { c: controller, props };
}
async function render(c: Controller, props: Props) {
  const app = createSSRApp({ render: () => h({ ...FilePreview, setup: () => c } as Parameters<typeof h>[0], props) });
  app.component("el-icon", defineComponent({ setup: (_, { slots }) => () => h("span", slots.default?.()) }));
  return (await renderToString(app)).replace(/<!--[\s\S]*?-->/g, "");
}
beforeEach(() => {
  host.content.mockReset();
  vi.stubGlobal("window", { setTimeout: vi.fn() });
});
afterEach(() => { for (const fn of host.cleanup.splice(0)) fn(); for (const scope of scopes.splice(0)) scope.stop(); vi.unstubAllGlobals(); });

describe("a preview whose path is a folder", () => {
  it("says it is a folder and offers the files tree, not the server's words in red", async () => {
    host.content.mockRejectedValue(Object.assign(new Error("is a directory: use /api/files"), { status: 400 }));
    const { c, props } = mount("/home/pogo/users/u/agents/a/expand-mcp/world");
    await flush();
    expect(c.isFolder.value).toBe(true);
    expect(c.failed.value).toBe("filePreview.isDirectory");
    const html = await render(c, props);
    expect(html).toContain("filePreview.isDirectory");
    expect(html).toMatch(/data-testid="preview-open-folder"[^>]*>filePreview.openInTree</);
    expect(html).not.toContain("use /api/files");
    expect(html).not.toMatch(/class="(?=[^"]*\bnote\b)(?=[^"]*\bbad\b)[^"]*"/);
  });

  it("still shows any other failure as one", async () => {
    host.content.mockRejectedValue(Object.assign(new Error("permission denied"), { status: 403 }));
    const { c, props } = mount("notes/a.md");
    await flush();
    expect(c.isFolder.value).toBe(false);
    const html = await render(c, props);
    const note = html.match(/<div[^>]*>\s*permission denied/)?.[0] ?? html;
    expect(note).toMatch(/class="(?=[^"]*\bnote\b)(?=[^"]*\bbad\b)[^"]*"/);
    expect(note).toContain('role="alert"');
    expect(html).not.toContain("preview-open-folder");
  });
});
