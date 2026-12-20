import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { tidy } from "@/components/base/testing";
import { textOf } from "@/components/markupTesting";
import type { WebUnit, WorkspaceCopy } from "@/api/webUnits";
import { reasonOf } from "@/api/webServiceErrors";
import { itemVersionName, sharedUnitItem, siteItem, unitItem, versionNamer } from "./model";
import { webServicesPanelKey } from "./panelKey";
import type { WebServicesPanel } from "./useWebServicesPanel";
import { aSite, aUnit, aVersion } from "./testing";
import { compareLabels, datedLabel, dayLabel, labelProblem, labelToSend, nextLabel, normalLabel, versionName, versionOf } from "./versionLabel";

// A phone's width is a switch here: the dialogs read it as the page does (agent/phoneLayout).
vi.mock("@/agent/phoneLayout", async () => {
  const { ref } = await import("vue");
  return { PHONE_QUERY: "(max-width: 599px)", usePhoneLayout: () => ref(false) };
});
const { default: VersionLabelField } = await import("./VersionLabelField.vue");
const { default: SaveCopyDialog } = await import("./SaveCopyDialog.vue");
const { default: SaveVersionDialog } = await import("./SaveVersionDialog.vue");
const { default: NewServiceDialog } = await import("./NewServiceDialog.vue");

// Noon on 30 November 2026, Beijing time: what the page calls today's versions after.
const NOON = new Date("2026-11-30T04:00:00Z");
beforeEach(async () => { await setLocale("zh-CN"); vi.useFakeTimers({ toFake: ["Date"] }); vi.setSystemTime(NOON); });
afterEach(() => { vi.useRealTimers(); });

/** What a version is called (versionLabel.ts): the day it was stored and the count of the day. */
describe("a version's label", () => {
  it("is written v, the day and after -rc. the count of the day; the v, leading zeros and the dot may be left out, and come back", () => {
    expect(["v26.11.30-rc.2", "26.11.30-rc.2", " V26.12.01-RC.1 ", "v26.11.30-rc2", "v2.1.0", "2.10.0", "v01.0.0"].map(normalLabel))
      .toEqual(["v26.11.30-rc.2", "v26.11.30-rc.2", "v26.12.1-rc.1", "v26.11.30-rc.2", "v2.1.0", "v2.10.0", "v1.0.0"]);
    for (const text of ["", "v", "v1", "v1.2", "1.2.3.4", "v1.2.3-beta", "v1.2.3+7", "vv1.2.3", "v-1.0.0", "v1234567890.0.0", "第 3 版", "3", "v26.11.30-rc.0", "v26.11.30-rc", "v26.11.30rc.1"])
      expect(normalLabel(text), text).toBe("");
  });
  it("is compared by its day and then the count of the day, not as text", () => {
    expect(compareLabels("v26.11.30-rc.9", "v26.11.30-rc.10")).toBeLessThan(0);
    expect(compareLabels("v26.12.1-rc.1", "v26.11.30-rc.3")).toBeGreaterThan(0);
    expect(compareLabels("v26.9.30-rc.1", "v26.10.1-rc.1")).toBeLessThan(0);
    expect(compareLabels("v9.0.0", "v26.11.30-rc.1")).toBeLessThan(0);
    expect(compareLabels("v26.11.30", "v26.11.30-rc.4")).toBeGreaterThan(0);
    expect(compareLabels("v26.11.30-rc.1", "26.11.30-rc1")).toBe(0);
  });
  it("is called after a day there is", () => {
    expect(["v26.2.28-rc.1", "v24.2.29-rc.1", "v26.2.29-rc.1", "v26.13.1-rc.1", "v26.4.31-rc.1", "v26.11.30", "v2.0.0"].map(datedLabel))
      .toEqual([true, true, false, false, false, false, false]);
  });
  it("of the next version is the first of the day, Beijing time, or the next one of the day", () => {
    expect([nextLabel(), nextLabel(""), nextLabel("v26.11.29-rc.4"), nextLabel("v26.11.30-rc.1"), nextLabel("v26.11.30-rc.9"), nextLabel("v26.12.25-rc.1"), nextLabel("v3.0.0")])
      .toEqual(["v26.11.30-rc.1", "v26.11.30-rc.1", "v26.11.30-rc.1", "v26.11.30-rc.2", "v26.11.30-rc.10", "v26.12.25-rc.2", "v26.11.30-rc.1"]);
    // 00:30 on 1 December in Beijing is still 30 November in UTC.
    expect(nextLabel("v26.11.30-rc.3", new Date("2026-11-30T16:30:00Z"))).toBe("v26.12.1-rc.1");
    expect(dayLabel(new Date("2026-11-30T15:59:00Z"), 4)).toBe("v26.11.30-rc.4");
  });
  it("will not do when it is not one, is not after a day, is taken, or is not higher than the highest there is", () => {
    expect(labelProblem("v26.11.30-rc.1")).toBe("");
    expect(labelProblem("v26.11.30-rc.2", "v26.11.30-rc.1")).toBe("");
    expect(labelProblem("26.12.1-rc.1", "v26.11.30-rc.1")).toBe("");
    expect(labelProblem("v26.11.30-rc.1", "v26.11.30-rc.1")).toBe("taken");
    expect(labelProblem("v26.11.29-rc.1", "v26.11.30-rc.2", ["v26.11.29-rc.1", "v26.11.30-rc.2"])).toBe("taken");
    expect(labelProblem("v26.11.29-rc.5", "v26.11.30-rc.2")).toBe("notHigher");
    expect(labelProblem("v2.1.0", "v26.11.30-rc.1")).toBe("invalid");
    expect(labelProblem("v26.2.30-rc.1")).toBe("invalid");
    expect(labelProblem("v2", "v2.0.0")).toBe("invalid");
    expect(labelProblem("")).toBe("invalid");
  });
  it("is sent only where it was written over: else the server calls it after the day it is stored", () => {
    expect([labelToSend("v26.11.30-rc.2", "v26.11.30-rc.2"), labelToSend(" 26.11.30-rc2 ", "v26.11.30-rc.2"), labelToSend("26.12.1-rc.1", "v26.11.30-rc.2")])
      .toEqual(["", "", "v26.12.1-rc.1"]);
  });
  it("of a version stored before versions had labels is after its number, which old conversations give", () => {
    expect([versionName("v26.11.30-rc.2", 4), versionName(undefined, 3), versionName("", 7), versionName(undefined, 0), versionName(null, null)]).toEqual(["v26.11.30-rc.2", "v3.0.0", "v7.0.0", "", ""]);
    expect([versionOf("v26.11.30-rc.2"), versionOf("26.11.30-rc.2"), versionOf("v2.1.0"), versionOf(3), versionOf("第二版"), versionOf(undefined), versionOf(0)])
      .toEqual(["v26.11.30-rc.2", "v26.11.30-rc.2", "v2.1.0", "v3.0.0", "", "", ""]);
  });
});

describe("what the page calls a service's versions", () => {
  it("is what the server says of the one in use, the newest and the next; a server from before labels gives numbers", () => {
    const labelled = unitItem(aUnit({ current_version: 3, latest_version: 4, current_version_label: "v26.11.29-rc.1", latest_version_label: "v26.11.30-rc.1", next_version_label: "v26.11.30-rc.2" }));
    expect([labelled.versionLabel, labelled.latestLabel, labelled.nextLabel]).toEqual(["v26.11.29-rc.1", "v26.11.30-rc.1", "v26.11.30-rc.2"]);
    const old = unitItem(aUnit({ current_version: 3, latest_version: 4 }));
    expect([old.versionLabel, old.latestLabel, old.nextLabel]).toEqual(["v3.0.0", "v4.0.0", "v26.11.30-rc.1"]);
    expect([siteItem(aSite()).versionLabel, siteItem(aSite()).nextLabel]).toEqual(["", ""]);
    const shared = sharedUnitItem({ id: "wu_9", name: "共享", profile: "python-web", current_version: 2, latest_version: 5, current_version_label: "v26.11.28-rc.1", latest_version_label: "v26.11.30-rc.3", role: "editor" });
    expect([shared.versionLabel, shared.latestLabel, shared.nextLabel]).toEqual(["v26.11.28-rc.1", "v26.11.30-rc.3", "v26.11.30-rc.4"]);
  });
  it("names any version: as the list has it, as the view does, else after its number", () => {
    const item = unitItem(aUnit({ current_version: 3, current_version_label: "v26.11.29-rc.2", activation: { version: 5, version_label: "v26.11.30-rc.1", state: "building", at: "2026-11-30T00:00:00Z" } }));
    expect([itemVersionName(item, 3), itemVersionName(item, 5), itemVersionName(item, 2), itemVersionName(item, 0)]).toEqual(["v26.11.29-rc.2", "v26.11.30-rc.1", "v2.0.0", ""]);
    const named = versionNamer(item, [aVersion(2, { label: "v26.11.29-rc.1" })]);
    expect([named(2), named(3), named(9)]).toEqual(["v26.11.29-rc.1", "v26.11.29-rc.2", "v9.0.0"]);
  });
  it("is said in the server's refusals of a label", () => {
    expect(reasonOf("VERSION_LABEL_INVALID")).toBe("版本号要写成 v26.11.30-rc.1 这样：v、年份后两位、月、日，rc 后面是当天第几个");
    expect(reasonOf("VERSION_LABEL_TAKEN", { label: "v26.11.30-rc.1", latest: "v26.11.30-rc.2" })).toBe("已经有 v26.11.30-rc.1 了");
    expect(reasonOf("VERSION_LABEL_NOT_HIGHER", { label: "v26.11.29-rc.3", latest: "v26.11.30-rc.2" })).toBe("v26.11.29-rc.3 不比最新的 v26.11.30-rc.2 高");
    expect(reasonOf("VERSION_STALE", { latest: 4, latest_label: "v26.11.30-rc.2" })).toBe("已经有 v26.11.30-rc.2 了");
    expect(reasonOf("VERSION_STALE", { latest: 4 })).toBe("已经有 v4.0.0 了");
  });
});

async function render(component: Component, props: Record<string, unknown>, panel?: Partial<WebServicesPanel>) {
  const app = createSSRApp({ render: () => h(component, props) }).use(i18n);
  if (panel) app.provide(webServicesPanelKey, panel as WebServicesPanel);
  app.component("el-dialog", defineComponent({
    props: { modelValue: Boolean, title: String },
    setup: (p, { slots }) => () => p.modelValue ? h("div", { role: "dialog", "aria-label": p.title }, [slots.default?.(), h("footer", slots.footer?.())]) : null,
  }));
  app.component("el-input", defineComponent({ props: { modelValue: String, placeholder: String }, setup: p => () => h("input", { value: p.modelValue, placeholder: p.placeholder }) }));
  return tidy(await renderToString(app));
}
const footer = (html: string) => (html.match(/<footer>(.*)<\/footer>/s)?.[1] ?? "").replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();

describe("the field a version's label is written in", () => {
  it("says how versions are called, or why what was written will not do", async () => {
    const hint = await render(VersionLabelField as Component, { modelValue: "v26.11.30-rc.2", latest: "v26.11.30-rc.1" });
    expect(hint).toContain('value="v26.11.30-rc.2"');
    expect(textOf(hint)).toContain("版本号");
    expect(textOf(hint)).toContain("按存的那天起名，同一天第几个就是 rc 几");
    expect(hint).not.toContain('aria-invalid="true"');
    const said = async (modelValue: string, latest?: string) => textOf(await render(VersionLabelField as Component, { modelValue, latest }));
    expect(await said("v2.1.0", "v26.11.30-rc.1")).toContain("写成 v26.11.30-rc.1 这样：v、年份后两位、月、日，rc 后面是当天第几个");
    expect(await said("26.11.30-rc.1", "v26.11.30-rc.1")).toContain("已经有 v26.11.30-rc.1 了，换一个更高的");
    expect(await said("v26.11.29-rc.9", "v26.11.30-rc.1")).toContain("要比最新的 v26.11.30-rc.1 高");
    expect(await render(VersionLabelField as Component, { modelValue: "x", latest: "v26.11.30-rc.1" })).toContain('aria-invalid="true"');
    // Empty, it shows today's first as an example.
    expect(await render(VersionLabelField as Component, { modelValue: "" })).toContain('placeholder="v26.11.30-rc.1"');
    await setLocale("en");
    expect(await said("v2.1", "v26.11.30-rc.1")).toContain("Write it like v26.11.30-rc.1: v, the year’s last two digits, the month and the day, then rc and which of that day’s versions it is");
    expect(await said("v26.11.30-rc.2", "v26.11.30-rc.1")).toContain("Named after the day it is stored; the number after rc counts that day’s versions");
  });
});

describe("storing a working copy as a version (ui-details 57)", () => {
  const copy: WorkspaceCopy = { found: true, service_id: "wu_1", name: "扩线原料", project_root: "expand", panel_path: "expand", based_on: 2, latest_version: 2, changed_count: 1, can_activate: true,
    based_on_label: "v26.11.29-rc.1", latest_version_label: "v26.11.29-rc.1", next_version_label: "v26.11.30-rc.1", changes: [{ path: "README.md", status: "modified" }] };
  it("is called the next one of the day unless written over, and says so on its button", async () => {
    const html = await render(SaveCopyDialog as Component, { open: true, copy, resolve: false, busy: false });
    expect(html).toContain('value="v26.11.30-rc.1"');
    expect(html).toContain('aria-label="把改动存成 v26.11.30-rc.1"');
    expect(footer(html)).toBe("取消 存成 v26.11.30-rc.1");
    expect(textOf(html)).toContain("不然 v26.11.29-rc.1 照常跑");
  });
  it("of a service with no version yet is today's first; a server from before labels names versions by number", async () => {
    const first = await render(SaveCopyDialog as Component, { open: true, copy: { ...copy, based_on: 0, latest_version: 0, based_on_label: undefined, latest_version_label: undefined, next_version_label: undefined }, resolve: false, busy: false });
    expect(first).toContain('value="v26.11.30-rc.1"');
    const old = await render(SaveCopyDialog as Component, { open: true, copy: { ...copy, based_on: 3, latest_version: 3, based_on_label: undefined, latest_version_label: undefined, next_version_label: undefined }, resolve: false, busy: false });
    expect(old).toContain('value="v26.11.30-rc.1"'); expect(footer(old)).toBe("取消 存成 v26.11.30-rc.1");
  });
});

describe("storing a version in the panel, or a new service", () => {
  const panel = { unitBusy: { value: {} }, platform: { value: { ready: true, profiles: [{ profile: "python-web", version: "3.11", build: false }], limits: {} } }, agentId: { value: "ag_1" } } as unknown as Partial<WebServicesPanel>;
  it("calls a service's next version the next one of the day, after the highest there is", async () => {
    const after = (extra: Partial<WebUnit>) => render(SaveVersionDialog as Component, { item: unitItem(aUnit(extra)), open: true, base: extra.latest_version, files: { "app.py": "print(2)" }, builds: false }, panel);
    const first = await after({ current_version: 1, latest_version: 1, current_version_label: "v26.11.30-rc.1", latest_version_label: "v26.11.30-rc.1", next_version_label: "v26.11.30-rc.2" });
    expect(first).toContain('value="v26.11.30-rc.2"'); expect(first).toContain('aria-label="把改动存成 v26.11.30-rc.2"');
    // After one called after a later day, the next one of that day.
    const later = await after({ current_version: 1, latest_version: 3, current_version_label: "v26.11.30-rc.1", latest_version_label: "v26.12.25-rc.1", next_version_label: undefined });
    expect(later).toContain('value="v26.12.25-rc.2"'); expect(textOf(later)).toContain("保存后停下 v26.11.30-rc.1");
    // A server from before labels: its versions are called after their numbers, and the next after today.
    expect(await after({ current_version: 4, latest_version: 4 })).toContain('value="v26.11.30-rc.1"');
  });
  it("calls a new service's first version today's first", async () => {
    const html = await render(NewServiceDialog as Component, { modelValue: true }, panel);
    expect(html).toContain('value="v26.11.30-rc.1"');
    expect(textOf(html)).toContain("版本号");
  });
});
