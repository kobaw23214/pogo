import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { defineComponent, h, reactive, ref, type App, type Component } from "vue";
import { i18n, setLocale } from "@/i18n";
import type { UnitFile, UnitVersion, UnitVersionDetail, WebUnit, WorkspaceCopy } from "@/api/webUnits";
import { click, deferred, find, flat, flush, input, mountComponent, type HostNode } from "../websiteComponentTestHarness";
import ExportDialog from "./ExportDialog.vue";
import FilesTab from "./FilesTab.vue";
import SaveVersionDialog from "./SaveVersionDialog.vue";
import VersionDetail from "./VersionDetail.vue";
import WorkspaceLatest from "./WorkspaceLatest.vue";
import { unitItem } from "./model";
import { webServicesPanelKey } from "./panelKey";
import { serviceDialogsKey } from "./useServiceActions";
import type { UnitBuilds } from "./useUnitBuilds";
import type { WebServicesPanel } from "./useWebServicesPanel";
import { aUnit, aVersion, at, DAY, NOW } from "./testing";

// Since versions keep only their record, or their name, once their files are let go (pogo/webunit/records.go,
// pogo/docs/design/web-services.md 3.12), GET …/versions lists every version there was; what needs a version's
// files is refused for the others with 410 VERSION_RECORD_ONLY. The server here answers as that one does.
const host = vi.hoisted(() => ({ versions: vi.fn(), files: vi.fn(), version: vi.fn(), diff: vi.fn(), changes: vi.fn(), edit: vi.fn(), download: vi.fn(), toast: vi.fn() }));
vi.mock("@/api/webUnits", async original => ({ ...await original<object>(), webUnitsApi: { versions: host.versions, files: host.files, version: host.version, diff: host.diff, changes: host.changes, edit: host.edit }, downloadPackage: host.download }));
vi.mock("@/components/base/toast", () => ({ toast: host.toast, dismissToast: vi.fn() }));

const apps: App[] = [];
beforeEach(async () => {
  vi.useFakeTimers(); vi.setSystemTime(NOW); await setLocale("zh-CN");
  for (const fn of Object.values(host)) fn.mockReset();
});
afterEach(async () => { apps.splice(0).forEach(app => app.unmount()); vi.useRealTimers(); await setLocale("zh-CN"); });

/** A refusal as the transport hands it on (api/webUnits.ts): the body, with its details, under `details`. */
const refused = (status: number, code: string, details: Record<string, unknown> = {}) => Object.assign(new Error(`${code}: in English`), { status, code, details: { error: "in English", code, details } });
/** A version of which only the record is kept, as GET …/versions and …/versions/{n} have it (web/web_units.go webUnitRecord). */
const record = (number: number, extra: Partial<UnitVersion> = {}): UnitVersion => aVersion(number, { keeps: "record", recorded_at: at(DAY), current: false, build_id: undefined, result: undefined, ...extra });
/** One dropped before records were kept: only what it was called. */
const nameOnly = (number: number): UnitVersion => ({ number, label: `v26.11.28-rc.${number}`, keeps: "name", base: 0, base_label: "", source: "", note: "", digest: "", files: 0, bytes: 0, added: 0, modified: 0, deleted: 0, created_at: "", created_by: "", current: false, profile: "", profile_version: "", builds: false });
/** 9 is the newest, 7 the one in use, 6 the one before it; 8 and 5 keep only their records, 4 only its name. */
const history = (): UnitVersion[] => [aVersion(9, { keeps: "files", outcome: undefined, ready_at: undefined }), record(8), aVersion(7, { keeps: "files", current: true }), aVersion(6, { keeps: "files" }), record(5), nameOnly(4)];
const unit = (extra: Partial<WebUnit> = {}) => aUnit({ current_version: 7, latest_version: 9, previous_version: 6, ...extra });
const aFile = (path: string): UnitFile => ({ path, size: 120, executable: false, text: true, sha256: "sha256:00", modified_at: at() });
/** The server's versions, and what it answers for a version's files: those of one that keeps them, else why not. Answers with the list. */
function serve(listed = history()) {
  const answer = { versions: listed, with_files: listed.filter(version => !version.keeps || version.keeps === "files").length, total: listed.length, current_version: 7, latest_version: 9 };
  host.versions.mockResolvedValue(answer);
  host.files.mockImplementation(async (_id: string, number: number) => {
    const version = listed.find(one => one.number === number);
    if (!version) throw refused(404, "NOT_FOUND");
    if (version.keeps && version.keeps !== "files") throw refused(410, "VERSION_RECORD_ONLY", { version: number, version_label: version.label ?? `v${number}.0.0`, kept: version.keeps, versions: ["v9.0.0", "v7.0.0", "v6.0.0"] });
    return { version: number, digest: "sha256:ab", files: [aFile("pogo-web.json"), aFile(`notes-v${number}.md`)] };
  });
  return answer;
}

// Element's controls and the panel's own buttons are the app's in a browser; plain ones stand in (the
// harness has el-select and el-option draw a <select> and its <option>s).
const Nothing = defineComponent({ render: () => null });
const Button = defineComponent({ props: ["disabled", "loading", "size", "variant"], setup: (p, { attrs, slots }) => () => h("button", { ...attrs, disabled: p.disabled }, slots.default?.()) });
const IconButton = defineComponent({ props: ["label", "disabled", "size", "active", "iconSize", "tip"], setup: (p, { attrs }) => () => h("button", { ...attrs, disabled: p.disabled, "aria-label": p.label }) });
const Dialog = defineComponent({ props: ["modelValue", "title"], setup: (p, { attrs, slots }) => () => (p.modelValue ? h("dialog", attrs, [h("h2", p.title), slots.default?.(), h("footer", slots.footer?.())]) : null) });
const TextInput = defineComponent({ props: ["modelValue", "placeholder", "disabled"], setup: (p, { attrs }) => () => h("input", { ...attrs, value: p.modelValue, placeholder: p.placeholder, disabled: p.disabled }) });
const STUBS: Record<string, Component> = {
  "el-dialog": Dialog, "el-input": TextInput, PgButton: Button, PgIconButton: IconButton, PgMenu: Nothing, VersionLabelField: Nothing,
  FileView: Nothing, WorkspaceOpen: Nothing, SaveVersionDialog: Nothing, VersionDiff: Nothing, BuildBlock: Nothing, BuildSteps: Nothing, RequestCard: Nothing,
  Search: Nothing, Close: Nothing, Fail: Nothing, Document: Nothing, ChevronRight: Nothing, Info: Nothing, Warning: Nothing, Copy: Nothing, Package: Nothing, More: Nothing,
};
const builds = { runOf: () => undefined, prints: () => false, known: ref(false) } as unknown as UnitBuilds;
function panelAt(version?: number, extra: Record<string, unknown> = {}) {
  return {
    place: ref({ kind: "unit", id: "unit-1", tab: "files", ...(version ? { version } : {}) }), go: vi.fn(), drafts: ref({}), sessionId: ref("s1"), canOpenWorkspace: ref(true), openWorkspace: vi.fn(),
    me: ref(""), unitBusy: ref({}), unitProblems: ref({}), activate: vi.fn(), loadSoon: vi.fn(), acceptBuild: vi.fn(), ...extra,
  } as unknown as WebServicesPanel;
}
async function mount(component: Component, file: string, props: Record<string, unknown>, panel = panelAt()): Promise<HostNode> {
  const { app, root } = mountComponent(component, `./web-services/${file}`, props, configured => {
    configured.use(i18n);
    configured.provide(webServicesPanelKey, panel);
    configured.provide(serviceDialogsKey, { exportUnit: vi.fn(), copyVersion: vi.fn() } as never);
    for (const [name, stub] of Object.entries(STUBS)) configured.component(name, stub);
  });
  apps.push(app);
  await flush();
  return root;
}
/** What is on the page to read: a comment the renderer keeps for a v-if is not. */
const shown = (node: HostNode): string => node.tag === "comment" ? "" : node.text + node.children.map(shown).join("");
const byTestId = (root: HostNode, id: string) => find(root, node => node.props["data-testid"] === id);
const has = (root: HostNode, id: string) => flat(root).some(node => node.props["data-testid"] === id);
/** A picker's choices: the value of each, and what it says. */
const choices = (select: HostNode) => flat(select).filter(node => node.tag === "option").map(node => ({ value: node.props.value, label: shown(node) }));
const alerts = (root: HostNode) => flat(root).filter(node => node.props.role === "alert").map(shown);
/** Which versions' files were asked for, in order. */
const filesAsked = () => host.files.mock.calls.map(call => call[1] as number);

describe("the Files tab, of a service whose older versions keep only their record or their name", () => {
  it("offers only the versions that keep their files", async () => {
    serve();
    const root = await mount(FilesTab, "FilesTab.vue", { item: unitItem(unit()), tools: "#tools" });
    const select = byTestId(root, "web-service-files-version");
    expect(choices(select)).toEqual([{ value: 9, label: "v9.0.0" }, { value: 7, label: "v7.0.0（当前）" }, { value: 6, label: "v6.0.0" }]);
    expect(select.props.value).toBe(7); expect(select.props.disabled).toBe(false);
    expect(flat(root).filter(node => node.props["data-testid"] === "web-service-file-row").map(node => node.props["data-path"])).toEqual(["pogo-web.json", "notes-v7.md"]);
    expect(filesAsked()).toEqual([7]);
  });

  it("puts what is chosen there in the address, a version that keeps its files", async () => {
    serve();
    const panel = panelAt();
    const root = await mount(FilesTab, "FilesTab.vue", { item: unitItem(unit()), tools: "#tools" }, panel);
    await input(byTestId(root, "web-service-files-version"), 6, true);
    expect(panel.go).toHaveBeenLastCalledWith({ kind: "unit", id: "unit-1", tab: "files", version: 6 });
  });

  it("shows a version named in the address that keeps its files", async () => {
    serve();
    const root = await mount(FilesTab, "FilesTab.vue", { item: unitItem(unit()), tools: "#tools" }, panelAt(6));
    expect(byTestId(root, "web-service-files-version").props.value).toBe(6);
    expect(flat(root).some(node => node.props["data-path"] === "notes-v6.md")).toBe(true);
    expect(filesAsked()).toEqual([6]); expect(alerts(root)).toEqual([]);
  });

  it("falls back from one that keeps only its record, or its name, as from one that is not there: to the one in use, without a word of what was refused", async () => {
    const ends: unknown[] = [];
    // 8 keeps only its record, 4 only its name, 3 was never there; 9 is the newest, 7 the one in use.
    for (const asked of [8, 4, 3]) {
      serve(); host.files.mockClear();
      const root = await mount(FilesTab, "FilesTab.vue", { item: unitItem(unit()), tools: "#tools" }, panelAt(asked));
      const select = byTestId(root, "web-service-files-version");
      ends.push({ asked: filesAsked(), on: select.props.value, choices: choices(select).map(choice => choice.value), rows: flat(root).filter(node => node.props["data-testid"] === "web-service-file-row").map(node => node.props["data-path"]), alerts: alerts(root) });
    }
    // Before the list is there, what the address names is asked for, as it always was; once it is, the one in use is shown.
    expect(ends).toEqual([8, 4, 3].map(asked => ({ asked: [asked, 7], on: 7, choices: [9, 7, 6], rows: ["pogo-web.json", "notes-v7.md"], alerts: [] })));
  });

  it("never says what was refused of one the address names that keeps only its record, or its name, while the versions are on their way: it goes to the one in use", async () => {
    // Back from a file of 8 (only its record) or of 4 (only its name): its files are refused (410 VERSION_RECORD_ONLY) before the list is there.
    for (const asked of [8, 4]) {
      const answer = serve(); host.files.mockClear();
      const later = deferred<typeof answer>();
      host.versions.mockReturnValue(later.promise);
      const root = await mount(FilesTab, "FilesTab.vue", { item: unitItem(unit()), tools: "#tools" }, panelAt(asked));
      const rows = () => flat(root).filter(node => node.props["data-testid"] === "web-service-file-row").map(node => node.props["data-path"]);
      expect({ asked, alerts: alerts(root), files: filesAsked(), on: byTestId(root, "web-service-files-version").props.value, rows: rows() })
        .toEqual({ asked, alerts: [], files: [asked, 7], on: 7, rows: ["pogo-web.json", "notes-v7.md"] });
      later.resolve(answer); await flush();
      const select = byTestId(root, "web-service-files-version");
      expect({ asked, alerts: alerts(root), files: filesAsked(), on: select.props.value, choices: choices(select).map(choice => choice.value), rows: rows() })
        .toEqual({ asked, alerts: [], files: [asked, 7], on: 7, choices: [9, 7, 6], rows: ["pogo-web.json", "notes-v7.md"] });
    }
  });

  it("still says it where the one in use is what was refused: there is nothing to go to", async () => {
    serve();
    host.files.mockRejectedValue(refused(410, "VERSION_RECORD_ONLY", { version: 7, version_label: "v7.0.0", kept: "record", versions: ["v9.0.0"] }));
    const later = deferred<never>();
    host.versions.mockReturnValue(later.promise);
    const root = await mount(FilesTab, "FilesTab.vue", { item: unitItem(unit()), tools: "#tools" }, panelAt(7));
    expect(filesAsked()).toEqual([7]);
    expect(alerts(root)).toEqual(["v7.0.0 只留了记录，文件已经删了重试"]);
  });

  // 6 was the one to go back to when the list came; another one was put into use since, and 6's files were let go.
  /** The server once 6 keeps only its record. GET …/versions answers `lists` in turn, the first as the list was before; then as it is now. */
  function letGo(...lists: (UnitVersion[] | Error)[]) {
    const now = serve(history().map(version => version.number === 6 ? record(6) : version));
    host.versions.mockReset();
    for (const list of lists) {
      if (list instanceof Error) host.versions.mockRejectedValueOnce(list);
      else host.versions.mockResolvedValueOnce({ ...now, versions: list });
    }
    host.versions.mockResolvedValue(now);
    return now;
  }
  /** The panel, going where it is told to, as the address does. */
  const going = (version?: number) => { const panel = panelAt(version); vi.mocked(panel.go).mockImplementation(next => { panel.place.value = next; }); return panel; };
  const rows = (root: HostNode) => flat(root).filter(node => node.props["data-testid"] === "web-service-file-row").map(node => node.props["data-path"]);
  const state = (root: HostNode) => {
    const select = byTestId(root, "web-service-files-version");
    return { files: filesAsked(), lists: host.versions.mock.calls.length, on: select.props.value, choices: choices(select).map(choice => choice.value), rows: rows(root), alerts: alerts(root) };
  };

  it("asks for the list again where the one chosen from it keeps only its record by now: it is offered no more, and the one in use is shown", async () => {
    letGo(history());
    const root = await mount(FilesTab, "FilesTab.vue", { item: unitItem(unit()), tools: "#tools" }, going());
    expect(choices(byTestId(root, "web-service-files-version")).map(choice => choice.value)).toEqual([9, 7, 6]);
    await input(byTestId(root, "web-service-files-version"), 6, true);
    expect(state(root)).toEqual({ files: [7, 6, 7], lists: 2, on: 7, choices: [9, 7], rows: ["pogo-web.json", "notes-v7.md"], alerts: [] });
  });

  it("says what was refused where the list asked for again still offers it, or cannot be had", async () => {
    const ends: unknown[] = [];
    // The list is behind the files once more; or it is not there to say.
    for (const again of [history(), refused(503, "RUNNER_UNAVAILABLE")]) {
      letGo(history(), again); host.files.mockClear();
      const root = await mount(FilesTab, "FilesTab.vue", { item: unitItem(unit()), tools: "#tools" }, going());
      await input(byTestId(root, "web-service-files-version"), 6, true);
      const { files, lists, on, alerts } = state(root);
      ends.push({ files, lists, on, alerts });
    }
    expect(ends).toEqual([0, 1].map(() => ({ files: [7, 6], lists: 2, on: 6, alerts: ["v6.0.0 只留了记录，文件已经删了重试"] })));
  });

  it("waits for the list the panel asks for meanwhile before it says anything: that one decides", async () => {
    const ends: unknown[] = [];
    // What the panel's own asking brings: the list as it is now, without 6's files; or the list as it was, offering them still.
    for (const theirs of [undefined, history()]) {
      const now = letGo(), later = deferred<unknown>();
      host.versions.mockReset()
        .mockResolvedValueOnce({ ...now, versions: history() })
        // The Files tab's own asking: a fetch, which the panel's asking ends.
        .mockImplementationOnce((_id: string, signal?: AbortSignal) => new Promise((_, reject) => signal?.addEventListener("abort", () => reject(Object.assign(new Error("aborted"), { name: "AbortError" })))))
        .mockReturnValueOnce(later.promise)
        .mockResolvedValue(now);
      host.files.mockClear();
      const props = reactive({ item: unitItem(unit()), tools: "#tools" });
      const root = await mount(FilesTab, "FilesTab.vue", props, going());
      await input(byTestId(root, "web-service-files-version"), 6, true);
      // The panel hears that the service changed (6's files were let go), and asks for the list itself.
      props.item = unitItem(unit({ updated_at: "2026-12-07T10:00:00Z" })); await flush();
      const meanwhile = alerts(root);
      later.resolve(theirs ? { ...now, versions: theirs } : now); await flush();
      const { files, lists, on, alerts: said } = state(root);
      ends.push({ meanwhile, files, lists, on, said });
    }
    expect(ends).toEqual([
      { meanwhile: [], files: [7, 6, 7], lists: 3, on: 7, said: [] },
      { meanwhile: [], files: [7, 6], lists: 3, on: 6, said: ["v6.0.0 只留了记录，文件已经删了重试"] },
    ]);
  });

  it("asks for the files of one the address names again once the list is there and offers it, though they were refused before it came", async () => {
    // Refused while the list was on its way; the list had been made before the files were let go. Once it is there, it counts.
    const now = letGo(), first = deferred<unknown>();
    host.versions.mockReset().mockReturnValueOnce(first.promise).mockResolvedValue(now);
    const root = await mount(FilesTab, "FilesTab.vue", { item: unitItem(unit()), tools: "#tools" }, going(6));
    expect({ files: filesAsked(), on: byTestId(root, "web-service-files-version").props.value, alerts: alerts(root) }).toEqual({ files: [6, 7], on: 7, alerts: [] });
    first.resolve({ ...now, versions: history() }); await flush();
    expect(state(root)).toEqual({ files: [6, 7, 6, 7], lists: 2, on: 7, choices: [9, 7], rows: ["pogo-web.json", "notes-v7.md"], alerts: [] });
  });

  it("goes to the newest where none is in use", async () => {
    serve(history().map(version => ({ ...version, current: false })));
    const root = await mount(FilesTab, "FilesTab.vue", { item: unitItem(unit({ current_version: 0, state: "stopped", running: false })), tools: "#tools" }, panelAt(5));
    expect(byTestId(root, "web-service-files-version").props.value).toBe(9);
    expect(filesAsked()).toEqual([5, 9]);
  });
});

describe("taking a service out as a package, when older versions keep only their record or their name", () => {
  const exporting = (version?: number) => ({ request: { unit: unit(), ...(version ? { version } : {}) } });
  it("offers only the versions that keep their files, the one in use first chosen", async () => {
    serve();
    const root = await mount(ExportDialog, "ExportDialog.vue", exporting());
    const select = byTestId(root, "web-service-export-version");
    expect(choices(select)).toEqual([{ value: 9, label: "v9.0.0" }, { value: 7, label: "v7.0.0（当前）" }, { value: 6, label: "v6.0.0" }]);
    expect(select.props.value).toBe(7);
    expect(has(root, "web-service-export-notice")).toBe(false);
  });

  it("keeps a version asked for that keeps its files", async () => {
    serve();
    const root = await mount(ExportDialog, "ExportDialog.vue", exporting(6));
    expect(byTestId(root, "web-service-export-version").props.value).toBe(6);
    expect(has(root, "web-service-export-notice")).toBe(false);
    await click(byTestId(root, "web-service-export-yes"));
    expect(host.download).toHaveBeenCalledExactlyOnceWith("unit-1", 6, expect.anything(), "source");
  });

  it("takes the one in use where the one asked for has only its record, or its name, left by now, and says so in a line of its own", async () => {
    // 8 keeps only its record, 4 only its name; 3 is not on the list at all (the page that asked was older than that).
    const said = { 8: "v8.0.0 只留了记录，导不出来，已改选 v7.0.0。", 4: "v26.11.28-rc.4 已经不在了，导不出来，已改选 v7.0.0。", 3: "v3.0.0 已经不在了，导不出来，已改选 v7.0.0。" };
    for (const asked of [8, 4, 3] as const) {
      serve(); host.download.mockReset().mockResolvedValue("Orders-v7.0.0-source.zip");
      const root = await mount(ExportDialog, "ExportDialog.vue", exporting(asked));
      const select = byTestId(root, "web-service-export-version");
      expect(select.props.value).toBe(7); expect(choices(select).map(choice => choice.value)).toEqual([9, 7, 6]);
      const notice = byTestId(root, "web-service-export-notice");
      expect(shown(notice)).toBe(said[asked]); expect(notice.props.role).toBe("status");
      await click(byTestId(root, "web-service-export-yes"));
      expect(host.download).toHaveBeenCalledExactlyOnceWith("unit-1", 7, expect.anything(), "source");
      expect(alerts(root)).toEqual([]);
    }
  });

  it("says it in the reader's language, and no more once another version is chosen, till the one chosen instead is again", async () => {
    await setLocale("en");
    serve();
    const root = await mount(ExportDialog, "ExportDialog.vue", exporting(8));
    const said = "Only the record of v8.0.0 is kept, so it cannot be exported; v7.0.0 is chosen instead.";
    expect(shown(byTestId(root, "web-service-export-notice"))).toBe(said);
    await input(byTestId(root, "web-service-export-version"), 6, true);
    expect(byTestId(root, "web-service-export-version").props.value).toBe(6);
    expect(has(root, "web-service-export-notice")).toBe(false);
    // Back on 7 it is said again (pogo/docs/design/web-services.md 3.12): 8 itself is not there to choose.
    await input(byTestId(root, "web-service-export-version"), 7, true);
    expect(shown(byTestId(root, "web-service-export-notice"))).toBe(said);
  });
});

describe("a version of which only the record is kept, on its own page", () => {
  // As GET …/versions/{n} answers for a record (web/web_units.go webUnitRecord): no manifest, no changes, the counts.
  const recorded: UnitVersionDetail = {
    number: 5, label: "v26.12.4-rc.2", base: 4, base_label: "v26.12.4-rc.1", source: "agent", note: "加了重试", digest: "sha256:0123456789abcdef0123", files: 63, bytes: 1_887_437,
    added: 2, modified: 1, deleted: 0, created_at: at(3 * DAY), created_by: "", current: false, profile: "java-web", profile_version: "17", builds: true,
    ready_at: at(2 * DAY), outcome: { state: "ready", at: at(2 * DAY) }, keeps: "record", recorded_at: at(DAY),
  };
  /** The record's rows: what each says, after what it is. */
  const facts = (root: HostNode) => flat(root).filter(node => node.tag === "dt").map(dt => [shown(dt), shown(dt.parent!.children.find(node => node.tag === "dd")!)]);
  const page = async () => {
    host.version.mockResolvedValue(recorded);
    const root = await mount(VersionDetail, "VersionDetail.vue", { item: unitItem(unit({ current_version: 7, latest_version: 7 })), number: 5, builds }, panelAt(5, { place: ref({ kind: "unit", id: "unit-1", tab: "versions", version: 5 }) }));
    expect(host.version).toHaveBeenCalledWith("unit-1", 5, expect.anything());
    return root;
  };

  it("says what it changed in the reader's own punctuation: full-width brackets in Chinese", async () => {
    const root = await page();
    const changed = facts(root).find(([what]) => what === "改动");
    expect(changed).toEqual(["改动", "改了 3 个文件（新增 2 · 修改 1）"]);
    expect(shown(root)).toContain("只留记录");
  });

  it("and plain ones in English", async () => {
    await setLocale("en");
    const root = await page();
    const changed = facts(root).find(([what]) => what === "Changes");
    expect(changed).toEqual(["Changes", "3 files changed (Added 2 · Changed 1)"]);
    expect(changed![1]).not.toMatch(/[（）]/);
    expect(shown(root)).toContain("Record only");
  });

  it("offers neither its files, nor to take it out, nor to put it into use", async () => {
    const root = await page();
    for (const id of ["web-service-version-files", "web-service-version-export", "web-service-version-activate", "web-service-version-more"]) expect(has(root, id)).toBe(false);
    expect(has(root, "web-service-version-kept")).toBe(true);
  });

  it("is shown as such against another version as well, with why what changed cannot be compared", async () => {
    // RequestCard's 看改动: against the version that was in use when an Agent asked. GET …/diff is refused for this one first.
    host.version.mockResolvedValue(recorded);
    host.changes.mockRejectedValue(refused(410, "VERSION_RECORD_ONLY", { version: 5, version_label: "v26.12.4-rc.2", kept: "record", versions: ["v7.0.0"] }));
    const root = await mount(VersionDetail, "VersionDetail.vue", { item: unitItem(unit({ current_version: 7, latest_version: 7 })), number: 5, against: 7, builds }, panelAt(5, { place: ref({ kind: "unit", id: "unit-1", tab: "versions", version: 5, against: 7 }) }));
    expect(host.changes).toHaveBeenCalledWith("unit-1", 5, 7, expect.anything());
    expect(alerts(root)).toEqual([]);
    expect(has(root, "web-service-version-kept")).toBe(true);
    expect(facts(root).find(([what]) => what === "改动")).toEqual(["改动", "改了 3 个文件（新增 2 · 修改 1）"]);
    expect(shown(byTestId(root, "web-service-version-uncompared"))).toBe("v26.12.4-rc.2 只留了记录，比不出具体改了哪些文件。");
  });
});

describe("a version's page against another one that keeps only its record, or its name, by now", () => {
  // 9 keeps its files; what it changes against 7, the one that was in use when an Agent asked for 9 (RequestCard's 看改动), is refused once 7 keeps only its record.
  const detail: UnitVersionDetail = { ...aVersion(9, { keeps: "files", label: "v26.12.5-rc.1" }), changes: [{ path: "src/Orders.java", status: "modified" }] };
  const page = async (problem: unknown) => {
    host.version.mockResolvedValue(detail);
    host.changes.mockRejectedValue(problem);
    const root = await mount(VersionDetail, "VersionDetail.vue", { item: unitItem(unit({ current_version: 6, latest_version: 9 })), number: 9, against: 7, builds }, panelAt(9, { place: ref({ kind: "unit", id: "unit-1", tab: "versions", version: 9, against: 7 }) }));
    expect(host.version).toHaveBeenCalledWith("unit-1", 9, expect.anything());
    expect(host.changes).toHaveBeenCalledWith("unit-1", 9, 7, expect.anything());
    return root;
  };

  it("shows the version as usual, and says what changed cannot be compared, in the version page's words", async () => {
    const root = await page(refused(410, "VERSION_RECORD_ONLY", { version: 7, version_label: "v26.12.3-rc.1", kept: "record", versions: ["v26.12.5-rc.1", "v6.0.0"] }));
    expect(alerts(root)).toEqual([]);
    expect(has(root, "web-service-version-page")).toBe(true); expect(has(root, "web-service-version-kept")).toBe(false);
    expect(shown(byTestId(root, "web-service-version-uncompared"))).toBe("v26.12.3-rc.1 只留了记录，比不出具体改了哪些文件。");
    // Not what 9 changed against the one it was made from, as if against 7; nor that the two are the same.
    expect(shown(root)).not.toContain("的文件一样"); expect(shown(root)).not.toContain("改了 1 个文件");
    // What can be done with 9 is all there.
    for (const id of ["web-service-version-files", "web-service-version-export"]) expect(has(root, id)).toBe(true);
  });

  it("calls the other one what the refusal calls it, and heads the files with how many there are, not as compared with it", async () => {
    // Versions called after their day. 7 was in use when an Agent asked for 9; since then 11 is in use, 10 is the one to go
    // back to, and 7 keeps only its record: the service knows what 10 and 11 are called, not 7. Only the refusal says it.
    const item = unitItem(unit({ current_version: 11, current_version_label: "v26.12.6-rc.2", previous_version: 10, previous_version_label: "v26.12.6-rc.1", latest_version: 11, latest_version_label: "v26.12.6-rc.2" }));
    const said: Record<string, unknown>[] = [];
    for (const locale of ["zh-CN", "en"] as const) {
      await setLocale(locale);
      host.version.mockResolvedValue({ ...detail, base_label: "v26.12.4-rc.1" });
      host.changes.mockRejectedValue(refused(410, "VERSION_RECORD_ONLY", { version: 7, version_label: "v26.12.3-rc.1", kept: "record", versions: ["v26.12.6-rc.2", "v26.12.6-rc.1", "v26.12.5-rc.1"] }));
      const root = await mount(VersionDetail, "VersionDetail.vue", { item, number: 9, against: 7, builds }, panelAt(9, { place: ref({ kind: "unit", id: "unit-1", tab: "versions", version: 9, against: 7 }) }));
      said.push({ locale, alerts: alerts(root), title: shown(flat(root).find(node => node.tag === "h4")!), note: shown(byTestId(root, "web-service-version-uncompared")), numbered: shown(root).match(/v\d+\.0\.0/g) });
    }
    // One name for it on the whole page, and no "against" where nothing was compared.
    expect(said).toEqual([
      { locale: "zh-CN", alerts: [], title: "62 个文件", note: "v26.12.3-rc.1 只留了记录，比不出具体改了哪些文件。", numbered: null },
      { locale: "en", alerts: [], title: "62 files", note: "Only the record of v26.12.3-rc.1 is kept, so which files changed cannot be shown.", numbered: null },
    ]);
  });

  it("says it is gone where only its name is kept", async () => {
    const root = await page(refused(410, "VERSION_RECORD_ONLY", { version: 7, version_label: "v26.11.28-rc.7", kept: "name", versions: ["v26.12.5-rc.1"] }));
    expect(alerts(root)).toEqual([]);
    expect(shown(byTestId(root, "web-service-version-uncompared"))).toBe("v26.11.28-rc.7 已经不在了，比不出改了什么。");
  });

  it("fails as a whole for anything else, as it did", async () => {
    const root = await page(refused(503, "RUNNER_UNAVAILABLE"));
    expect(alerts(root)).toEqual(["连不上运行服务的那一部分重试"]);
    expect(has(root, "web-service-version-uncompared")).toBe(false);
  });

  it("compares as it did where both keep their files", async () => {
    host.version.mockResolvedValue(detail);
    host.changes.mockResolvedValue({ version: 9, base: 7, changes: [{ path: "src/Orders.java", status: "modified" }, { path: "README.md", status: "added" }] });
    const root = await mount(VersionDetail, "VersionDetail.vue", { item: unitItem(unit({ current_version: 6, latest_version: 9 })), number: 9, against: 7, builds }, panelAt(9));
    expect(alerts(root)).toEqual([]); expect(has(root, "web-service-version-uncompared")).toBe(false);
    expect(shown(root)).toContain("改了 2 个文件");
  });
});

describe("the newest version of a working copy that fell behind", () => {
  const copy: WorkspaceCopy = { found: true, service_id: "unit-1", name: "Orders", project_root: "orders", panel_path: "orders", based_on: 5, based_on_label: "v26.12.4-rc.2", latest_version: 7, latest_version_label: "v26.12.5-rc.1", changed_count: 0, can_activate: true };
  const latest = async (problem: unknown) => {
    host.files.mockResolvedValue({ version: 7, digest: "sha256:ab", files: [aFile("pogo-web.json")] });
    host.diff.mockRejectedValue(problem);
    const root = await mount(WorkspaceLatest, "WorkspaceLatest.vue", { copy });
    expect(host.diff).toHaveBeenCalledWith("unit-1", 7, 5, "", expect.anything());
    return flat(root).filter(node => node.props.role === "status").map(shown).join(" ");
  };
  it("says the copy's version keeps only its record, in the version page's words, where that is what the comparison was refused for", async () => {
    expect(await latest(refused(410, "VERSION_RECORD_ONLY", { version: 5, version_label: "v26.12.4-rc.2", kept: "record", versions: ["v26.12.5-rc.1"] }))).toBe("v26.12.4-rc.2 只留了记录，比不出具体改了哪些文件。");
  });
  it("says it is gone where only its name is kept, as where it is not there at all", async () => {
    expect(await latest(refused(410, "VERSION_RECORD_ONLY", { version: 5, version_label: "v26.12.4-rc.2", kept: "name", versions: ["v26.12.5-rc.1"] }))).toBe("基于的版本已移除，无法比较改动。");
    expect(await latest(refused(404, "NOT_FOUND"))).toBe("基于的版本已移除，无法比较改动。");
  });
  it("says anything else as it is", async () => {
    expect(await latest(refused(503, "RUNNER_UNAVAILABLE"))).toBe("连不上运行服务的那一部分");
  });
});

describe("storing what was changed in the panel, when somebody stored a version meanwhile", () => {
  // Two people began with 9, the newest; the other one stored 10 first. POST …/versions refuses this one with what changed since 9
  // (pogo/webunit/edit.go stale): of a 9 that keeps only its record by now no files are known, and base_kept says so.
  const store = async (details: Record<string, unknown>) => {
    host.edit.mockRejectedValue(refused(409, "VERSION_STALE", { base: 9, base_label: "v9.0.0", latest: 10, latest_label: "v10.0.0", ...details }));
    const panel = panelAt();
    const root = await mount(SaveVersionDialog, "SaveVersionDialog.vue", { item: unitItem(unit()), open: true, base: 9, files: { "app.py": "print('mine')\n" }, builds: false }, panel);
    await click(byTestId(root, "web-service-save-yes"));
    expect(host.edit).toHaveBeenCalledOnce(); expect(panel.loadSoon).toHaveBeenCalled();
    return alerts(root);
  };

  it("says which files changed cannot be told where the version it began with keeps only its record, not that they were other files", async () => {
    expect(await store({ changed: [], base_kept: "record" })).toEqual(["你改的时候，有人存了 v10.0.0；你是从 v9.0.0 改起的。v9.0.0 只留了记录，比不出具体改了哪些文件。"]);
  });

  it("says it is gone where only its name is kept", async () => {
    expect(await store({ changed: [], base_kept: "name" })).toEqual(["你改的时候，有人存了 v10.0.0；你是从 v9.0.0 改起的。v9.0.0 已经不在了，比不出改了什么。"]);
  });

  it("calls the version it began with what the refusal calls it, also once the panel has heard of the newer one", async () => {
    // Versions called after their day. The panel knew 9 as the newest; once it hears of 10 (loadSoon), it knows 9 by no name of its own.
    host.edit.mockRejectedValue(refused(409, "VERSION_STALE", { base: 9, base_label: "v26.12.5-rc.2", latest: 10, latest_label: "v26.12.5-rc.3", changed: [], base_kept: "record" }));
    const dated = (latest: number, label: string) => unitItem(unit({ current_version: 7, current_version_label: "v26.12.4-rc.1", latest_version: latest, latest_version_label: label }));
    const props = reactive({ item: dated(9, "v26.12.5-rc.2"), open: true, base: 9, files: { "app.py": "print('mine')\n" }, builds: false });
    const root = await mount(SaveVersionDialog, "SaveVersionDialog.vue", props);
    await click(byTestId(root, "web-service-save-yes"));
    const said = ["你改的时候，有人存了 v26.12.5-rc.3；你是从 v26.12.5-rc.2 改起的。v26.12.5-rc.2 只留了记录，比不出具体改了哪些文件。"];
    expect(alerts(root)).toEqual(said);
    props.item = dated(10, "v26.12.5-rc.3"); await flush();
    expect(alerts(root)).toEqual(said);
  });

  it("names the files both changed, or says they were others, where the version it began with keeps its files", async () => {
    expect(await store({ changed: ["app.py", "README.md"] })).toEqual(["你改的时候，有人存了 v10.0.0；你是从 v9.0.0 改起的。v10.0.0 也改了：app.py。接着存会盖掉那几处。"]);
    host.edit.mockReset();
    expect(await store({ changed: ["README.md"] })).toEqual(["你改的时候，有人存了 v10.0.0；你是从 v9.0.0 改起的。改的不是同一些文件，可以接着存。"]);
  });
});
