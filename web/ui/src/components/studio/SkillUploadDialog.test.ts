import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, effectScope, h, reactive, type Component, type Ref } from "vue";
import { renderToString } from "@vue/server-renderer";
import { getLocale, gt, setLocale, SUPPORTED_LOCALES } from "@/i18n";
import { localizeHostError } from "@/api/hostErrorCopy";
import type { SkillUploadResult } from "@/api/types";
import { textOf } from "@/components/markupTesting";

const host = vi.hoisted(() => ({ upload: vi.fn(), resolve: vi.fn(), cleanup: [] as (() => void)[] }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), onBeforeUnmount: (fn: () => void) => host.cleanup.push(fn), useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", async original => ({ ...await original<typeof import("vue-i18n")>(), useI18n: () => ({ t: gt, locale: { value: getLocale() } }) }));
vi.mock("@/api/client", () => ({ api: { uploadSkill: host.upload, resolveSkillUpload: host.resolve } }));
vi.mock("@/agent/studioNavigation", () => ({ registerStudioNavigationGuard: () => () => {} }));
vi.mock("@/components/ConfirmDialog.vue", () => ({ default: { render: () => null } }));
import SkillUploadDialog from "./SkillUploadDialog.vue";

const issues = [
  { code: "BROWSER_UNAVAILABLE", message: "服务器未配置浏览器，无法使用需要浏览器的技能" },
  { code: "SKILLS_DISABLED", message: "服务器已通过 -no-skills 关闭技能，无法添加技能" },
];
const failure = Object.assign(new Error(issues[0]!.message), { status: 400, code: "skill_unusable", details: { issues } });
interface Controller {
  rejectedReasons: Ref<string[]>;
  phase: Ref<string>;
  pending: Ref<SkillUploadResult | null>;
  showError(cause: unknown): void;
  upload(file: File): Promise<void>;
  resolve(action: "replace" | "keep-old"): Promise<void>;
}
const dialog = SkillUploadDialog as unknown as { setup(props: unknown, context: unknown): Controller };
const scopes: ReturnType<typeof effectScope>[] = [];
function mount() {
  const scope = effectScope(); scopes.push(scope);
  const emit = vi.fn();
  const c = scope.run(() => dialog.setup(reactive({ maxBytes: 0 }), { emit, expose() {} }))!;
  return { c, emit };
}
beforeEach(() => {
  setLocale("zh-CN"); host.upload.mockReset().mockRejectedValue(failure); host.resolve.mockReset().mockRejectedValue(failure);
  vi.stubGlobal("window", { addEventListener: vi.fn(), removeEventListener: vi.fn() });
});
afterEach(() => { for (const cleanup of host.cleanup.splice(0)) cleanup(); for (const scope of scopes.splice(0)) scope.stop(); vi.unstubAllGlobals(); setLocale("zh-CN"); });

describe("unusable skill uploads", () => {
  it("keeps every rejection reason and never emits an installation", async () => {
    const { c, emit } = mount();
    await c.upload(new File(["zip"], "demo.zip"));
    expect(c.phase.value).toBe("error");
    expect(c.rejectedReasons.value).toEqual(issues.map(issue => issue.message));
    expect(emit).not.toHaveBeenCalled();
  });
  it("shows the same rejection after a replacement is resolved", async () => {
    const { c, emit } = mount();
    c.pending.value = { name: "demo", status: "confirm_replace", confirm_token: "a" };
    await c.resolve("replace");
    expect(host.resolve).toHaveBeenCalledWith("a", "replace");
    expect(c.phase.value).toBe("error");
    expect(c.rejectedReasons.value).toEqual(issues.map(issue => issue.message));
    expect(emit).not.toHaveBeenCalled();
  });
  it.each(SUPPORTED_LOCALES)("renders the rejection sentence and each localized reason in %s", async locale => {
    setLocale(locale);
    const component = { ...SkillUploadDialog, setup(props: unknown, context: unknown) {
      const c = dialog.setup(props, context); c.showError(failure); return c;
    } } as Component;
    const app = createSSRApp(component, { maxBytes: 0 });
    app.component("el-dialog", defineComponent({ setup(_props, { slots }) { return () => h("section", slots.default?.()); } }));
    app.component("el-icon", defineComponent({ setup(_props, { slots }) { return () => h("span", slots.default?.()); } }));
    const html = await renderToString(app);
    const text = textOf(html);
    expect(text).toContain(gt("skillLibrary.upload.rejected"));
    expect(html.match(/<li\b/g)).toHaveLength(issues.length);
    for (const issue of issues) expect(text).toContain(localizeHostError(issue.message));
    if (locale === "zh-CN") expect(text).toContain("没有添加，这个技能在这里用不了");
    else if (locale !== "zh-TW" && locale !== "ja") expect(text).not.toMatch(/\p{Script=Han}/u);
  });
});
