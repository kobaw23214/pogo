import { afterEach, describe, expect, it } from "vitest";
import { createSSRApp, defineComponent, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { WorkflowSettingsInfo } from "@/api/types";
import { openingTags, tidy } from "@/components/base/testing";
import { attr, textOf } from "@/components/markupTesting";
import { i18n, setLocale } from "@/i18n";
import WorkflowPage from "./WorkflowPage.vue";
import { useWorkflowSettings } from "./useWorkflowSettings";

const DEFAULT: WorkflowSettingsInfo = { time_limit_minutes: 0, default_minutes: 120, effective_minutes: 120, max_minutes: 1440 };

/** The page as the settings show it, with the store in the given state; its words come from the real catalogs. */
async function render(info: WorkflowSettingsInfo | null, error = "", locale = "zh-CN"): Promise<string> {
  await setLocale(locale);
  const Host = defineComponent({
    setup() {
      const store = useWorkflowSettings();
      store.workflow.value = info;
      if (info) store.workflowMinutes.value = info.effective_minutes;
      store.workflowError.value = error;
      return () => h(WorkflowPage, { store });
    },
  });
  return tidy(await renderToString(createSSRApp(Host).use(i18n)));
}

afterEach(async () => { await setLocale("zh-CN"); });

describe("the workflow page of the settings", () => {
  it("names the page, says the limit in force and offers the field in minutes", async () => {
    const html = await render(DEFAULT);
    expect(html).toContain(">工作流</h2>");
    const text = textOf(html);
    expect(text).toContain("Agent 工作流每次执行最长能跑多久。");
    expect(text).toContain("执行时限 现在：2 小时");
    expect(text).toContain("每次执行最长（分钟）");
    expect(text).toContain("默认 2 小时，可设为 1–1440 分钟（最长 24 小时）。");
    expect(text).toContain("只对之后开始的执行有效");
    expect(text).toContain("每次执行占用服务器两个后台执行位之一");
    const [field] = openingTags(html, "input");
    expect(attr(field, "type")).toBe("number");
    expect(attr(field, "min")).toBe("1");
    expect(attr(field, "max")).toBe("1440");
    expect(attr(field, "step")).toBe("1");
    expect(attr(field, "value")).toBe("120");
    expect(attr(field, "aria-label")).toBe("每次执行最长（分钟）");
    expect(html).not.toContain("note bad");
    expect(html).not.toMatch(/settingsDialog\./);
  });

  it("says a limit that is not whole hours in minutes", async () => {
    const html = await render({ ...DEFAULT, time_limit_minutes: 90, effective_minutes: 90 });
    expect(textOf(html)).toContain("执行时限 现在：90 分钟");
    expect(attr(openingTags(html, "input")[0], "value")).toBe("90");
  });

  it("counts hours and minutes in the languages that inflect", async () => {
    expect(textOf(await render({ ...DEFAULT, time_limit_minutes: 60, effective_minutes: 60 }, "", "en"))).toContain("Time limit Now: 1 hour");
    expect(textOf(await render({ ...DEFAULT, time_limit_minutes: 1, effective_minutes: 1 }, "", "en"))).toContain("Now: 1 minute");
    const english = textOf(await render(DEFAULT, "", "en"));
    expect(english).toContain("Now: 2 hours");
    expect(english).toContain("Default 2 hours; set 1–1440 minutes (at most 24 hours).");
    expect(textOf(await render({ ...DEFAULT, time_limit_minutes: 45, effective_minutes: 45 }, "", "de"))).toContain("Aktuell: 45 Minuten");
    expect(textOf(await render({ ...DEFAULT, time_limit_minutes: 60, effective_minutes: 60 }, "", "fr"))).toContain("Actuellement : 1 heure");
    // No language shows a key or the separator between the two forms.
    for (const locale of ["zh-CN", "zh-TW", "en", "ja", "ko", "de", "fr", "es"]) {
      for (const minutes of [1, 60, 90, 120]) {
        const html = await render({ ...DEFAULT, time_limit_minutes: minutes, effective_minutes: minutes }, "", locale);
        expect(html, `${locale} ${minutes}`).not.toMatch(/settingsDialog\.|\|/);
        expect(textOf(html), `${locale} ${minutes}`).toContain(minutes % 60 ? String(minutes) : String(minutes / 60));
      }
    }
  });

  it("shows a refused save under the field, the field still there", async () => {
    const html = await render(DEFAULT, "workflow time limit applied for this run but prefs.json would not load");
    expect(html).toContain('<p class="bad note">workflow time limit applied for this run but prefs.json would not load</p>');
    expect(openingTags(html, "input")).toHaveLength(1);
  });

  it("shows only the reason when nothing could be read", async () => {
    const html = await render(null, "admin only");
    expect(openingTags(html, "input")).toHaveLength(0);
    expect(textOf(html)).toContain("工作流 admin only");
  });
});
