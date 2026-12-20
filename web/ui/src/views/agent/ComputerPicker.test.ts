import { afterEach, describe, expect, it, vi } from "vitest";
import { createRenderer, nextTick, ref, shallowRef, ssrContextKey, type Ref } from "vue";
import { computerApi, type ComputerDevice } from "@/api/client";
import type { ComputerChoice } from "@/agent/page/useComputer";
import ComputerPicker from "./ComputerPicker.vue";

vi.mock("@/api/client", async original => ({
  ...await original<typeof import("@/api/client")>(),
  computerApi: { models: vi.fn(), apps: vi.fn(async () => ({
    apps: [{ name: "Front", active: true }, { name: "Second", active: false }], truncated: false,
  })) },
}));

const context = vi.hoisted(() => ({ page: {}, directory: {} }));
vi.mock("@/agent/page/context", () => ({ useAgentPageContext: () => context.page }));
vi.mock("@/agent/computers", async original => ({
  ...await original<typeof import("@/agent/computers")>(),
  useComputerDirectory: () => context.directory,
}));

// Exercise the picker’s setup and watchers without browser polling or a live PC.
const renderer = createRenderer<object, object>({
  createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
  setText() {}, setElementText() {}, insert() {}, remove() {}, patchProp() {},
  parentNode: () => null, nextSibling: () => null,
});
interface Picker {
  show(): void;
  choose(id: string): void;
  apply(voice?: boolean): void;
  realtime: Ref<boolean>;
  visual: Ref<boolean>;
  desktopFusion: Ref<boolean>;
  supportsInventory: Ref<boolean>;
  desktopOverview: Ref<boolean>;
  visionModel: Ref<string>;
  compatibility: Ref<{ warning: boolean; hint: string } | undefined>;
  toggleApp(name: string): void;
  selected: Ref<string>;
  canSave: Ref<boolean>;
  canPreview: Ref<boolean>;
  selectable(device: ComputerDevice): boolean;
  preview: Ref<boolean>;
}
const cleanup: Array<() => void> = [];
afterEach(() => cleanup.splice(0).forEach(stop => stop()));
function picker(auto = false, session: string | null = null) {
  const pc: ComputerDevice = { id: "first", name: "Desk", fingerprint: "abcd", state: "ready", busy: false,
    managed: true, live_control: true, client_version: "pogo-win/9", desktop_fusion: true, desktop_overview: true, capabilities: ["tree", "image", "invoke"] };
  const choice = shallowRef<ComputerChoice | null>(null);
  const devices = [pc, { ...pc, id: "second" }];
  const data = ref({ devices });
  const visualModel = ref(true);
  context.directory = { data, failed: ref(false), loading: ref(false) };
  context.page = {
    dive: { start: vi.fn(), active: ref(false) },
    computer: { choice, enabled: ref(true), state: ref(null), visualModel },
    current: ref(session), modelInEffect: ref("model"), pickerModels: ref(["model","other"].map(id => ({ id, provider: "test", configured: true, sees_images: true }))), busy: ref(false),
    sending: ref(false), studioEntryLoading: ref(false),
  };
  const component = ComputerPicker as unknown as { setup(props: object, ctx: object): Picker };
  let ui!: Picker;
  const app = renderer.createApp({ setup(props, ctx) {
    ui = component.setup(props, ctx);
    return () => null;
  } });
  app.provide(ssrContextKey, { modules: new Set() });
  app.mount({});
  cleanup.push(() => app.unmount());
  ui.show();
  if (!auto) ui.choose(pc.id);
  return { ui, data, choice, visualModel };
}

describe("desktop control in the computer picker", () => {
  it.each([17, 18, 19, 20])("lets the viewer select a busy v%i PC without enabling another action lease", async version => {
    const { ui, data, choice } = picker(true);
    const pc = { ...data.value.devices[0], client_version: "pogo-win/" + version, full_desktop: true, preview_capable: true, busy: true };
    data.value = { devices: [pc] };
    await nextTick();
    expect(ui.selected.value).toBe(pc.id);
    expect(ui.selectable(pc)).toBe(true);
    expect(ui.selectable({ ...pc, preview_capable: false })).toBe(false);
    expect(ui.canPreview.value).toBe(true);
    expect(ui.canSave.value).toBe(false);
    ui.apply();
    ui.apply(true);
    expect(choice.value).toBeNull();
    ui.preview.value = true;
    data.value.devices[0].busy = false;
    data.value.devices[0].busy = true;
    expect(ui.preview.value).toBe(true);
    data.value.devices[0].state = "locked";
    expect(ui.preview.value).toBe(false);
  });

  it.each(["pogo-win/20", "pogo-win-test/20"])("discloses inventory only for a supported full desktop selection %s", async client_version => {
    const { ui, data, visualModel } = picker();
    const pc = data.value.devices[0];
    Object.assign(pc, { full_desktop: true, client_version: "pogo-win/19" });
    expect(ui.supportsInventory.value).toBe(false);
    pc.client_version = client_version;
    await nextTick();
    expect(ui.supportsInventory.value).toBe(true);
    visualModel.value = false;
    expect(ui.supportsInventory.value).toBe(false);
    visualModel.value = true;
    data.value.devices[0].full_desktop = false;
    expect(ui.supportsInventory.value).toBe(false);
  });

  it("never starts preview on selection or microphone startup and closes it on device change", async () => {
    const { ui, data, choice } = picker();
    expect(ui.canPreview.value).toBe(false);
    const pc = { ...data.value.devices[0], client_version: "pogo-win/17", full_desktop: true };
    Object.assign(data.value.devices[0], pc);
    expect(ui.canPreview.value).toBe(false);
    data.value.devices[0].preview_capable = true;
    expect(ui.canPreview.value).toBe(true);
    expect(ui.preview.value).toBe(false);
    ui.preview.value = true;
    ui.choose("second");
    expect(ui.preview.value).toBe(false);
    expect(choice.value).toBeNull();
    ui.choose("first");
    ui.preview.value = true;
    data.value.devices[0].state = "offline";
    data.value.devices[0].state = "ready";
    expect(ui.preview.value).toBe(false);
    await nextTick();
    ui.apply(true);
    expect(choice.value?.previewCapable).toBe(true);
    expect(ui.preview.value).toBe(false);
  });

  it("uses cached compatibility for both the primary and selected receiver without probing or switching automatically", async () => {
    const models = vi.mocked(computerApi.models);
    models.mockClear();
    models.mockResolvedValueOnce({ current: "model", models: [
      { id: "model", provider: "test", compatibility: "unsupported", reason: "model_vision" },
      { id: "other", provider: "test", compatibility: "adapted", reason: "model_schema" },
      { id: "ready", provider: "test", compatibility: "ready" },
    ] });
    const { ui, choice } = picker(false, "session");
    await vi.waitFor(() => expect(ui.compatibility.value?.hint).toBe("runNotice.reason.computerModelVision"));
    expect(ui.canSave.value).toBe(true);
    expect(ui.visionModel.value).toBe("");
    expect(choice.value).toBeNull();
    ui.visionModel.value = "ready";
    expect(ui.compatibility.value).toBeUndefined();
    ui.visionModel.value = "other";
    expect(ui.compatibility.value).toMatchObject({ warning: false, hint: "computer.adaptedHint" });
    ui.apply();
    expect(choice.value?.vision_model).toBe("other");
    expect(models).toHaveBeenCalledTimes(1);
  });
  it.each([11, 12, 13, 14, 15, 16, 17, 18, 19, 20])("enables supported overlay features for v%i", async version => {
    const { ui, data, choice } = picker(true);
    data.value = { devices: [{ ...data.value.devices[0], client_version: "pogo-win/" + version, full_desktop: true, preview_capable: true }] };
    await nextTick();
    ui.apply(true);
    expect(choice.value?.full_desktop).toBe(true);
    expect(!!choice.value?.displayCapable).toBe(version >= 12);
    expect(!!choice.value?.playbackCapable).toBe(version >= 14);
    expect(!!choice.value?.previewCapable).toBe(version >= 17);
  });
  it.each([10, 11, 12, 15, 16, 17, 18, 19, 20])("keeps v%i desktop-first across reopens without requesting an app list", async version => {
    const appList = vi.mocked(computerApi.apps);
    appList.mockClear();
    const { ui, data, choice } = picker(true);
    const pc = { ...data.value.devices[0], client_version: "pogo-win/" + version, full_desktop: true };
    data.value = { devices: [pc] };
    await nextTick();
    expect(ui.selected.value).toBe(pc.id);
    ui.visionModel.value = "other";
    for (let i = 0; i < 2; i++) {
      ui.apply();
      expect(choice.value).toMatchObject({ full_desktop: true, control: true, visual: true,
        continuous: true, desktop_fusion: true, realtime: true, vision_model: "other" });
      expect(choice.value?.desktop_overview).toBeUndefined();
      expect(choice.value?.apps).toBeUndefined();
      await nextTick();
      ui.show();
      await nextTick();
    }
    expect(appList).not.toHaveBeenCalled();
  });

  it("requires a visual recipient instead of downgrading desktop tasks or inventing control rights", async () => {
    const { ui, data, choice, visualModel } = picker(true);
    visualModel.value = false;
    data.value = { devices: [{ ...data.value.devices[0], client_version: "pogo-win/11", full_desktop: true,
      capabilities: ["tree", "image"] }] };
    await nextTick();
    expect(ui.canSave.value).toBe(false);
    ui.apply();
    expect(choice.value).toBeNull();
    ui.visionModel.value = "other";
    ui.apply();
    expect(choice.value).toMatchObject({ full_desktop: true, vision_model: "other", control: false });
  });

  it("drops a previous legacy app scope when the operator picks a desktop device", async () => {
    const { ui, data, choice } = picker();
    await nextTick();
    ui.toggleApp("Second");
    Object.assign(data.value.devices[1], { client_version: "pogo-win/11", full_desktop: true });
    ui.choose("second");
    await nextTick();
    ui.apply();
    expect(choice.value).toMatchObject({ device: "second", full_desktop: true });
    expect(choice.value).not.toHaveProperty("apps");
    expect(choice.value).not.toHaveProperty("desktop_overview");
  });

  it("selects the only ready PC on open with all connected capabilities, without permission switches", async () => {
    const { ui, choice, data } = picker(true);
    await nextTick();
    expect(ui.selected.value).toBe("");
    data.value = { devices: [data.value.devices[0], { ...data.value.devices[1], busy: true }] };
    await nextTick();
    expect(ui.selected.value).toBe("first");
    ui.apply();
    expect(choice.value).toMatchObject({ device: "first", control: true, visual: true, realtime: true,
      continuous: true, desktop_fusion: true, desktop_overview: true, vision_model: "model" });
    expect(choice.value).not.toHaveProperty("apps");
  });

  it("uses only the current device capabilities and keeps an explicitly selected model", () => {
    const { ui, data, choice } = picker();
    expect(ui.desktopOverview.value).toBe(true);
    data.value.devices[1].desktop_overview = undefined;
    ui.choose("second");
    expect(ui.desktopOverview.value).toBe(false);
    ui.visionModel.value = "other";
    ui.apply();
    expect(choice.value).toMatchObject({ device: "second", desktop_fusion: true, vision_model: "other" });
    expect(choice.value).not.toHaveProperty("desktop_overview");
  });

  it("does not enable desktop capture for v8 or older clients even if a cached flag is present", () => {
    const { ui, data, choice } = picker();
    for (const n of [8, 7, 5, 4]) {
      data.value.devices[0].client_version = "pogo-win/" + n;
      ui.show();
      ui.choose("first");
      ui.apply();
      expect(choice.value).toMatchObject({ device: "first", visual: true, realtime: n >= 5 });
      expect(choice.value).not.toHaveProperty("desktop_fusion");
      expect(choice.value).not.toHaveProperty("desktop_overview");
      expect(choice.value?.continuous).toBe(n >= 6 ? true : undefined);
    }
  });

  it("does not send overview without fusion or accept a stale model", () => {
    const { ui, data, choice } = picker();
    data.value.devices[0].desktop_fusion = false;
    expect(ui.desktopFusion.value).toBe(false);
    expect(ui.desktopOverview.value).toBe(false);
    ui.visionModel.value = "removed";
    ui.apply();
    expect(choice.value).toBeNull();
    ui.visionModel.value = "";
    data.value.devices[0].busy = true;
    expect(ui.canSave.value).toBe(false);
  });

  it("retains the UI control path for a text-only chat without switching models", () => {
    const { ui, visualModel, choice } = picker();
    visualModel.value = false;
    ui.apply();
    expect(choice.value).toMatchObject({ visual: false, realtime: false, control: true });
    expect(choice.value).not.toHaveProperty("vision_model");
    expect(choice.value).not.toHaveProperty("desktop_overview");
  });

  it("allows a new workspace on a connected PC even after an unverified receipt", async () => {
    const { ui, choice, data } = picker();
    data.value.devices[0].pending_actions = 1;
    await vi.waitFor(() => expect(vi.mocked(computerApi.apps)).toHaveBeenCalledWith("first", expect.anything()));
    await nextTick();
    ui.toggleApp("Second");
    ui.apply();
    expect(choice.value).toMatchObject({ device: "first", control: true, apps: ["Front", "Second"] });
  });
});
