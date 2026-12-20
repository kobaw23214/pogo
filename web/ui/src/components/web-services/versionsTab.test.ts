import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { tidy } from "@/components/base/testing";
import { attr, textOf } from "@/components/markupTesting";
import type { UnitVersion } from "@/api/webUnits";

// The list as the server has it (pogo/webunit/records.go): whole, a record, or only a name.
const listed = vi.hoisted(() => ({ versions: [] as UnitVersion[] }));
vi.mock("./useVersions", async () => {
  const { ref: vref } = await import("vue");
  return { useVersions: () => ({ versions: vref(listed.versions), loaded: vref(true), loading: vref(false), error: vref(""), load: () => {} }) };
});
import VersionsTab from "./VersionsTab.vue";
import { unitItem } from "./model";
import { webServicesPanelKey } from "./panelKey";
import { serviceDialogsKey } from "./useServiceActions";
import type { UnitBuilds } from "./useUnitBuilds";
import type { WebServicesPanel } from "./useWebServicesPanel";
import { aUnit, aVersion, at, DAY, NOW } from "./testing";

beforeEach(async () => { vi.useFakeTimers(); vi.setSystemTime(NOW); await setLocale("zh-CN"); });
afterEach(() => vi.useRealTimers());

const builds = { runOf: () => undefined, prints: () => false, known: ref(false) } as unknown as UnitBuilds;
async function render(versions: UnitVersion[], unit = aUnit({ current_version: 7, latest_version: 9, previous_version: 6 })): Promise<string> {
  listed.versions = versions;
  const panel = { me: ref(""), place: ref({ kind: "unit", id: "unit-1", tab: "versions" }), unitBusy: ref({}), unitProblems: ref({}), go: vi.fn(), activate: vi.fn(), loadSoon: vi.fn(), acceptBuild: vi.fn() } as unknown as WebServicesPanel;
  const app = createSSRApp({ render: () => h(VersionsTab, { item: unitItem(unit), builds }) }).use(i18n);
  app.provide(webServicesPanelKey, panel); app.provide(serviceDialogsKey, { exportUnit: vi.fn(), copyVersion: vi.fn() } as never);
  return tidy(await renderToString(app));
}
const rows = (html: string) => [...html.matchAll(/<li [^>]*data-version="(\d+)"[^>]*>[\s\S]*?<\/li>/g)].map(match => ({ number: Number(match[1]), html: match[0], text: textOf(match[0]) }));
const record = (number: number) => aVersion(number, { keeps: "record", recorded_at: at(DAY), result: undefined });
const name = (number: number): UnitVersion => ({ number, label: `v26.11.28-rc.${number}`, keeps: "name", base: 0, source: "", note: "", digest: "", files: 0, bytes: 0, added: 0, modified: 0, deleted: 0, created_at: "", created_by: "", current: false, profile: "", profile_version: "", builds: false });

describe("a service's versions, as far as they are kept", () => {
  it("are listed all, newest first: what keeps only its record, or its name, said so and offered nothing to switch to", async () => {
    const html = await render([aVersion(9, { keeps: "files", outcome: undefined, ready_at: undefined }), record(8), aVersion(7, { keeps: "files", current: true }), aVersion(6, { keeps: "files" }), record(5), name(4)]);
    const list = rows(html);
    expect(list.map(row => row.number)).toEqual([9, 8, 7, 6, 5, 4]);
    expect(list.map(row => attr(/<li [^>]*>/.exec(row.html)?.[0], "data-keeps"))).toEqual(["files", "record", "files", "files", "record", "name"]);
    expect(list[1]!.text).toMatch(/^v8\.0\.0 只留记录/); expect(list[1]!.html).toContain("faded");
    expect(list[2]!.text).toMatch(/^v7\.0\.0 当前/); expect(list[3]!.text).toMatch(/^v6\.0\.0 可退回/);
    expect(list[5]!.text).toBe("v26.11.28-rc.4 只记得版本号 这一版在开始记录之前就删了");
    // To switch to: the newest, and the one before, to go back to; nothing that keeps only its record.
    expect(list.map(row => row.html.includes('data-testid="web-service-version-activate"'))).toEqual([true, false, false, true, false, false]);
    expect(attr(/<button[^>]*class="main"[^>]*>/.exec(list[4]!.html)?.[0], "aria-label")).toContain("只留记录");
    expect(textOf(/<footer[\s\S]*?<\/footer>/.exec(html)?.[0] ?? "")).toBe("共 6 版 · 3 版留着文件，其余只留记录");
  });
  it("say all of them are whole where the server says nothing of it", async () => {
    const html = await render([aVersion(7, { current: true }), aVersion(6)], aUnit({ current_version: 7, latest_version: 7, previous_version: 6 }));
    expect(textOf(/<footer[\s\S]*?<\/footer>/.exec(html)?.[0] ?? "")).toBe("共 2 版 · 都留着文件");
    expect(html).not.toContain("faded");
  });
});
