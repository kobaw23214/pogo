import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, ref, watch } from "vue";
import { useComputer, type ComputerChoice } from "./useComputer";
import { canControl, canObserve, computerLabel, pairingFields } from "@/agent/computers";
import { groupBaseTools, setToolGroup } from "@/agent/toolGroups";
import { defaultNativeTools, inheritedNativeTools } from "@/agent/skillToolBindings";

const api = vi.hoisted(() => ({ studioSessionCapabilities: vi.fn(), models: vi.fn(), select: vi.fn(), presence: vi.fn(), control: vi.fn(), stop: vi.fn() }));
vi.mock("@/api/client", () => ({ computerApi: api, api }));
vi.mock("@/api/delegated", () => ({ isDelegatedEmbed: false }));
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), onBeforeUnmount: () => {}, onMounted: () => {} }));

const choice: ComputerChoice = { name: "PC", fingerprint: "0123456789abcdef", model: "m1", device: "one", control: false, visual: false };
function setup(over: Record<string, unknown> = {}) {
  const page = {
    isStudio: true, computerUse: ref(true), entered: ref(true), embedded: false,
    studioAgent: ref({ can_edit: true, status: "ready", tools: ["computer"] }),
    current: ref<string | null>("s1"), sessions: ref([{ id: "s1" }, { id: "s2" }]),
    studioCapabilities: ref({ tools: ["computer"] }), studioCapabilitiesError: ref(""),
    viewClosed: ref(false), sending: ref(false), busy: ref(false), assistantLayout: ref(false),
    workflowCanvasActive: ref(false), policy: ref({ mode: "standard" }), drafting: ref(false), modelInEffect: ref("m1"),
    models: ref([{ id: "m1", sees_images: true }]), t: (key: string) => key, showFlash: vi.fn(), ...over,
  };
  const control = effectScope().run(() => useComputer(page as never))!;
  return { page, control };
}

beforeEach(() => {
  vi.useFakeTimers();
  api.models.mockReset().mockResolvedValue({ current: "m1", models: [{ id: "fast", provider: "test" }] });
  api.select.mockReset().mockResolvedValue({ ticket: "ephemeral", expires_in: 120 });
  api.presence.mockReset().mockResolvedValue({ device: "one", state: "active", revision: 1 });
  api.control.mockReset();
  api.stop.mockReset().mockResolvedValue({ state: "stopped" });
});
afterEach(() => { vi.clearAllTimers(); vi.useRealTimers(); });

describe("personal computer permissions", () => {
  it("narrows just the confirmation ticket, preserving the selected computer and later control", async () => {
    const { control } = setup();
    const selected = { ...choice, control: true, visual: true, realtime: true, continuous: true,
      desktop_fusion: true, full_desktop: true, displayID: "same-dive" };
    control.choice.value = selected;
    await control.submit("s1", selected, vi.fn(), true);
    expect(api.select).toHaveBeenCalledWith("s1", expect.objectContaining({
      control: false, snapshot_only: true, full_desktop: true, display_id: "same-dive", visual: true
    }));
    expect(control.choice.value).toBe(selected);
    expect(selected.control).toBe(true);
    await control.stop();
    control.choice.value = selected;
    await control.submit("s1", selected, vi.fn());
    expect(api.select.mock.calls[1][1].control).toBe(true);
    expect(api.select.mock.calls[1][1].snapshot_only).toBeUndefined();
    await control.stop();
  });
  it("preserves desktop vs window scope and rejects mixed grants", async () => {
    const { control } = setup();
    const desktop = { ...choice, control: true, visual: true, realtime: true, continuous: true, desktop_fusion: true, full_desktop: true };
    for (const wrong of [{ ...desktop, desktop_overview: true }, { ...desktop, apps: ["One","Two"] }, { ...desktop, continuous: false }]) {
      control.choice.value = wrong;
      await expect(control.submit("s1", wrong, vi.fn())).rejects.toThrow();
    }
    expect(api.select).not.toHaveBeenCalled();
    for (const full_desktop of [true, false]) {
      const next = { ...desktop, full_desktop };
      control.choice.value = next;
      await control.submit("s1", next, vi.fn());
      expect(api.select).toHaveBeenLastCalledWith("s1", expect.objectContaining({ full_desktop, realtime: true, visual: true }));
      await control.stop();
    }
    control.adopt("s1", { ...desktop, ticket: "ephemeral", vision_model: "fast" });
    expect(control.choice.value).toMatchObject({ full_desktop: true, realtime: true, continuous:true, vision_model:"fast" });
    await control.stop();
  });
  it("binds realtime mode only to a fresh explicit visual selection", async () => {
    const { control } = setup();
    const rt = { ...choice, realtime: true, visual: true };
    control.choice.value = rt;
    await control.submit("s1", rt, vi.fn());
    expect(api.select).toHaveBeenCalledWith("s1", { device: "one", control: false, visual: true, realtime: true });
    await control.stop();
    const denied = { ...rt, visual: false };
    control.choice.value = denied;
    await expect(control.submit("s1", denied, vi.fn())).rejects.toThrow();
    expect(api.select).toHaveBeenCalledOnce();
  });
  it("requires explicit live images for desktop fusion and sends it only for this choice", async () => {
    const { control } = setup();
    const chosen = { ...choice, realtime: true, visual: true, desktop_fusion: true };
    for (const invalid of [
      { ...chosen, realtime: false }, { ...chosen, visual: false },
      { ...choice, desktop_fusion: true }, { ...chosen, desktop_fusion: "true" as unknown as boolean },
    ]) {
      control.choice.value = invalid;
      await expect(control.submit("s1", invalid, vi.fn())).rejects.toThrow();
    }
    expect(api.select).not.toHaveBeenCalled();
    control.choice.value = chosen;
    await control.submit("s1", chosen, vi.fn());
    expect(api.select).toHaveBeenCalledWith("s1", {
      device: "one", control: false, visual: true, realtime: true, desktop_fusion: true,
    });
    await control.stop();
    expect(control.choice.value).toBeNull();
    const cross = { ...chosen, control: true, continuous: true, vision_model: "fast", apps: ["Start", "End"] };
    control.choice.value = cross;
    await control.submit("s1", cross, vi.fn());
    expect(api.select).toHaveBeenLastCalledWith("s1", {
      device: "one", control: true, visual: true, realtime: true, desktop_fusion: true,
      continuous: true, vision_model: "fast", apps: ["Start", "End"],
    });
    await control.stop();
    const next = { ...chosen, desktop_fusion: false };
    control.choice.value = next;
    await control.submit("s1", next, vi.fn());
    expect(api.select).toHaveBeenLastCalledWith("s1", { device: "one", control: false, visual: true, realtime: true });
    await control.stop();
  });
  it("does not allow desktop overviews without separate desktop fusion and live image consent", async () => {
    const { control } = setup();
    const overview = { ...choice, realtime: true, visual: true, desktop_overview: true };
    for (const invalid of [
      overview, { ...overview, desktop_fusion: false }, { ...overview, desktop_fusion: true, visual: false },
      { ...overview, desktop_fusion: true, realtime: false },
      { ...overview, desktop_fusion: true, desktop_overview: "true" as unknown as boolean },
    ]) {
      control.choice.value = invalid;
      await expect(control.submit("s1", invalid, vi.fn())).rejects.toThrow();
    }
    expect(api.select).not.toHaveBeenCalled();
    const selected = { ...overview, desktop_fusion: true, vision_model: "fast", apps: ["A", "B"], control: true };
    control.choice.value = selected;
    await control.submit("s1", selected, vi.fn());
    expect(api.select).toHaveBeenCalledWith("s1", {
      device: "one", visual: true, realtime: true, desktop_fusion: true, desktop_overview: true,
      vision_model: "fast", apps: ["A", "B"], control: true,
    });
    await control.stop();
  });
  it("uses the chosen receiver for a text-only chat after checking the new session policy", async () => {
    const { control, page } = setup({ current: ref(null), drafting: ref(true), sending: ref(true), models: ref([{ id: "m1" }]) });
    const explicit = { ...choice, realtime: true, visual: true, vision_model: "fast", continuous: true };
    control.choice.value = explicit;
    page.current.value = "s1";
    const send = vi.fn();
    await control.submit("s1", explicit, send);
    expect(api.models).toHaveBeenCalledWith("s1");
    expect(api.select).toHaveBeenCalledWith("s1", {
      device: "one", control: false, visual: true, realtime: true, vision_model: "fast", continuous: true,
    });
    expect(send).toHaveBeenCalledWith("ephemeral");
    await control.stop();
    expect(control.choice.value).toBeNull();
  });
  it("does not silently replace a denied model or permit continuous observation without live images", async () => {
    const { control } = setup();
    const rt = { ...choice, realtime: true, visual: true };
    for (const denied of [
      { ...choice, continuous: true }, { ...choice, visual: true, vision_model: "fast" },
      { ...rt, vision_model: "" }, { ...rt, vision_model: "other" }, { ...rt, visual: false, vision_model: "fast" },
    ]) {
      control.choice.value = denied;
      await expect(control.submit("s1", denied, vi.fn())).rejects.toThrow();
    }
    const explicit = { ...rt, vision_model: "fast" };
    api.models.mockResolvedValueOnce({ current: "changed", models: [{ id: "fast", provider: "test" }] });
    control.choice.value = explicit;
    await expect(control.submit("s1", explicit, vi.fn())).rejects.toThrow();
    expect(api.select).not.toHaveBeenCalled();
    const follow = { ...rt, continuous: true };
    control.choice.value = follow;
    await control.submit("s1", follow, vi.fn());
    expect(api.select).toHaveBeenCalledWith("s1", { device: "one", control: false, visual: true, realtime: true, continuous: true });
    await control.stop();
  });
  it("retires a pending vision-policy check on navigation", async () => {
    const { page, control } = setup();
    const selected = { ...choice, visual: true, realtime: true, vision_model: "fast" };
    control.choice.value = selected;
    const submitting = control.submit("s1", selected, vi.fn());
    page.current.value = "s2";
    await expect(submitting).rejects.toThrow();
    expect(api.select).not.toHaveBeenCalled();
  });
  it("never downgrades invalid cross-app consent into another control request", async () => {
    const { control } = setup();
    const cross = { ...choice, realtime: true, visual: true, control: true, apps: ["Front", "Target"] };
    for (const invalid of [{ control: false }, { visual: false }, { realtime: false }, { apps: [] },
      { apps: ["Front"] }, { apps: ["Front", "front"] }, { apps: ["Front", "A", "B", "C", "D"] }]) {
      const denied = { ...cross, ...invalid };
      control.choice.value = denied;
      await expect(control.submit("s1", denied, vi.fn())).rejects.toThrow();
    }
    expect(api.select).not.toHaveBeenCalled();
    control.choice.value = cross;
    await control.submit("s1", cross, vi.fn());
    expect(api.select).toHaveBeenCalledWith("s1", {
      device: "one", control: true, visual: true, realtime: true, apps: ["Front", "Target"],
    });
    await control.stop();
    expect(control.choice.value).toBeNull();
  });

  it("keeps a server-selected desktop alive only on the sending page", async () => {
    const { control, page } = setup();
    const target = { ...choice, ticket: "automatic", desktop_fusion: true, desktop_overview: true };
    control.adopt("s1", target);
    await nextTick();
    expect(api.select).not.toHaveBeenCalled();
    expect(api.presence).toHaveBeenCalledWith("s1", "automatic", expect.any(AbortSignal));
    expect(control.choice.value).toEqual(choice);
    expect(JSON.stringify(control.choice.value)).not.toContain("automatic");
    page.current.value = "s2";
    expect(api.stop).toHaveBeenCalledWith("s1", "automatic");
    control.adopt("s1", { ...target, ticket: "late" });
    expect(api.stop).toHaveBeenCalledWith("s1", "late");
    expect(control.choice.value).toBeNull();
    await vi.advanceTimersByTimeAsync(5000);
    expect(api.presence).toHaveBeenCalledTimes(1);
  });
  it("hides the control on an unconfigured, shared, embedded or delegated surface", () => {
    for (const over of [
      { computerUse: ref(false) }, { entered: ref(false) }, { embedded: true }, { isStudio: false },
      { studioAgent: ref({ can_edit: false, status: "ready" }) }, { studioAgent: ref({ can_edit: true, status: "draft" }) },
      { studioAgent: ref({ can_edit: true, status: "ready", super: true }) },
      { assistantLayout: ref(true) }, { workflowCanvasActive: ref(true) }, { policy: ref({ mode: "plan" }) },
      { sessions: ref([]) }, { sessions: ref([{ id: "s1", room: {} }]) },
      { sessions: ref([{ id: "s1", assistant: { role: "worker" } }]) },
      { sessions: ref([{ id: "s1", delegated_by: "account" }]) },
      { studioCapabilities: ref({ tools: [] }) }, { studioCapabilities: ref(null) },
    ]) expect(setup(over).control.enabled.value).toBe(false);
    expect(setup().control.enabled.value).toBe(true);
    expect(setup({ current: ref(null), drafting: ref(true) }).control.enabled.value).toBe(true);
    expect(setup({ models: ref([{ id: "m1" }]) }).control.visualModel.value).toBe(false);
  });

  it("sends once with the real session id, keeps only its own tab alive, and stops on a session change", async () => {
    const { control, page } = setup({ current: ref(null), drafting: ref(true), sending: ref(true) });
    control.choice.value = choice;
    page.current.value = "s1";
    const send = vi.fn().mockResolvedValue({ run_id: "r1" });
    await control.submit("s1", choice, send);
    expect(send).toHaveBeenCalledWith("ephemeral");
    expect(api.select).toHaveBeenCalledWith("s1", { device: "one", control: false, visual: false });
    expect(control.state.value).toBe("active");
    await vi.advanceTimersByTimeAsync(10_000);
    expect(api.presence).toHaveBeenCalledTimes(11);
    expect(api.presence).toHaveBeenCalledWith("s1", "ephemeral", expect.any(AbortSignal));
    page.current.value = "s2";
    expect(api.stop).toHaveBeenCalledWith("s1", "ephemeral");
    await vi.advanceTimersByTimeAsync(15_000);
    expect(api.presence).toHaveBeenCalledTimes(11);
    expect(control.choice.value).toBeNull();
    expect(send).toHaveBeenCalledOnce();
  });

  it("checks the actual new session’s model before requesting access", async () => {
    const { control } = setup({ studioCapabilities: ref(null) });
    control.choice.value = choice;
    api.studioSessionCapabilities.mockResolvedValueOnce({ tools: ["computer"], model: "other" });
    const send = vi.fn();
    await expect(control.submit("s1", choice, send)).rejects.toThrow();
    expect(api.select).not.toHaveBeenCalled();
    expect(send).not.toHaveBeenCalled();
  });

  it("retires a late ticket without granting control to a new conversation", async () => {
    const { control, page } = setup();
    control.choice.value = choice;
    const send = vi.fn();
    const submit = control.submit("s1", choice, send);
    page.current.value = "s2";
    await expect(submit).rejects.toThrow();
    expect(api.stop).toHaveBeenCalledWith("s1", "ephemeral");
    expect(send).not.toHaveBeenCalled();
    expect(control.state.value).toBeNull();
  });

  it("never claims successful stop until acknowledged, and never renews while stopping", async () => {
    const { control } = setup();
    control.choice.value = choice;
    await control.submit("s1", choice, vi.fn().mockResolvedValue({}));
    api.stop.mockResolvedValueOnce({ state: "stopping" }).mockRejectedValueOnce(new Error("offline"));
    await control.stop();
    expect(control.state.value).toBe("stopping");
    await vi.advanceTimersByTimeAsync(2000);
    expect(control.state.value).toBe("unconfirmed");
    await vi.advanceTimersByTimeAsync(15_000);
    expect(api.presence).toHaveBeenCalledOnce();
    await control.stop();
    expect(control.state.value).toBeNull();
    expect(control.choice.value).toBeNull();
  });

  it("stops on a revoked tool, peer mismatch or failed presence check", async () => {
    for (const reason of ["revoked", "wrong-device", "lost"]) {
      const { control, page } = setup();
      api.stop.mockClear();
      control.choice.value = choice;
      if (reason === "wrong-device") api.presence.mockResolvedValueOnce({ device: "other", state: "active" });
      if (reason === "lost") api.presence.mockRejectedValueOnce(new Error("offline"));
      await control.submit("s1", choice, vi.fn().mockResolvedValue({}));
      if (reason === "revoked") page.studioCapabilities.value = { tools: [] };
      await nextTick();
      expect(api.stop.mock.calls[0]?.slice(0, 2)).toEqual(["s1", "ephemeral"]);
      expect(control.choice.value).toBeNull();
    }
  });

  it("pins an explicit device and only the capabilities it advertises", () => {
    const pc = { ...choice, id: "one", state: "ready" as const, busy: false, capabilities: ["tree"] };
    expect(canObserve(pc)).toBe(true);
    expect(canControl(pc)).toBe(false);
    expect(canObserve({ ...pc, busy: true })).toBe(false);
    expect(canObserve({ ...pc, state: "locked" })).toBe(false);
    expect(canControl({ ...pc, capabilities: ["tree", "invoke"] })).toBe(true);
    expect(computerLabel(pc)).toBe("PC · 0123456789AB");
    expect(pairingFields(" abcd-1234 ", "AA BB CCDDEEFF", "  PC  ")).toEqual({ user_code: "ABCD1234", fingerprint: "aabbccddeeff", alias: "PC" });
    expect(pairingFields("abcd1234", "aabbccdd", "PC")).toBeNull();
    expect(pairingFields("abcd1234", "aabbccddeeff", "x".repeat(41))).toBeNull();
  });

  it("respects the receipt lock only on legacy clients", () => {
    const device = { ...choice, id: "one", state: "ready" as const, busy: false, capabilities: ["tree", "image", "invoke", "point"], pending_actions: 1 };
    expect(canObserve(device)).toBe(true);
    expect(canControl(device)).toBe(false);
    expect(canControl(device, true)).toBe(false);
    expect(canControl({ ...device, client_version: "pogo-win/9", managed: true }, true)).toBe(true);
    expect(canControl({ ...device, client_version: "pogo-win/9", managed: false }, true)).toBe(false);
    expect(canControl({ ...device, pending_actions: 0 })).toBe(true);
    expect(canControl({ ...device, pending_actions: 0, state: "offline" })).toBe(false);
  });

  it("keeps computer access an independent opt-in for old and new Agents", () => {
    const tool = { name: "computer", protected: false, read_only: false, opt_in: true, description: "" };
    const catalog = { builtin_tools: [tool], skills: [] };
    const groups = groupBaseTools([tool], () => false).groups;
    expect(groups.map(g => g.id)).toEqual(["computer"]);
    expect(defaultNativeTools(catalog, [])).not.toContain("computer");
    expect(inheritedNativeTools(catalog)).not.toContain("computer");
    expect(setToolGroup(groups[0], [], true)).toEqual(["computer"]);
  });
});

describe("live computer controls", () => {
  const response = (state: string, revision: number) => ({ device: "one", state, revision });

  async function begin(initial: object = response("active", 1)) {
    const ui = setup();
    api.presence.mockResolvedValue(initial);
    ui.control.choice.value = choice;
    await ui.control.submit("s1", choice, vi.fn().mockResolvedValue({}));
    return ui;
  }

  it("proves a stop only after an acknowledgement for the same paused lease", async () => {
    const { control } = await begin(response("paused", 1));
    api.stop.mockResolvedValueOnce({ state: "stopping" });
    expect(control.stopPaused({ ...choice })).toBeUndefined();
    const confirmed = control.stopPaused(choice)!;
    expect(confirmed()).toBe(false);
    await vi.advanceTimersByTimeAsync(2001);
    expect(control.state.value).toBeNull();
    expect(confirmed()).toBe(true);
  });

  it("never treats navigation, a missing grant or an uncertain action as release proof", async () => {
    const { control, page } = await begin(response("paused", 1));
    api.stop.mockResolvedValueOnce({ state: "stopping" });
    const confirmed = control.stopPaused(choice)!;
    page.current.value = "s2";
    await vi.advanceTimersByTimeAsync(3000);
    expect(control.state.value).toBeNull();
    expect(confirmed()).toBe(false);
    expect(control.stopPaused(choice)).toBeUndefined();
    const second = await begin({ ...response("paused", 1), last_action: "unknown" });
    expect(second.control.stopPaused(choice)).toBeUndefined();
    await second.control.stop();
  });

  it("polls live control promptly, keeps the reporting task alive and clears progress on stop", async () => {
    const { control, page } = setup();
    const live = { ...choice, control: true, visual: true, realtime: true };
    control.choice.value = live;
    await control.submit("s1", live, vi.fn());
    const finalAction = { device: "one", state: "active", last_action: "verified",
      realtime: { execution_ms: 5378, reporting: true, phase: "observe" } };
    api.presence.mockResolvedValue(finalAction);
    await vi.advanceTimersByTimeAsync(249);
    expect(api.presence).toHaveBeenCalledOnce();
    await vi.advanceTimersByTimeAsync(1);
    expect(control.progress.value?.realtime?.execution_ms).toBe(5378);
    expect(control.state.value).toBe("active");
    expect(control.choice.value).toBe(live);
    expect(api.stop).not.toHaveBeenCalled();
    api.presence.mockResolvedValue({ ...finalAction, realtime: { ...finalAction.realtime, phase: "review" } });
    await vi.advanceTimersByTimeAsync(250);
    expect(control.progress.value?.realtime?.phase).toBe("review");
    expect(control.canPause.value).toBe(false);
    api.presence.mockResolvedValue({ ...finalAction, state: "stopped", reason: "USER_TAKEOVER" });
    await vi.advanceTimersByTimeAsync(250);
    expect(control.progress.value).toBeUndefined();
    expect(control.state.value).toBeNull();
    expect(page.showFlash).toHaveBeenCalledWith("computer.takenOver", "info");
    await vi.advanceTimersByTimeAsync(3000);
    expect(api.presence).toHaveBeenCalledTimes(4);
  });

  it("never overlaps live control pulses, and Stop preempts a delayed status check", async () => {
    const { control } = setup();
    const live = { ...choice, control: true, visual: true, realtime: true };
    control.choice.value = live;
    await control.submit("s1", live, vi.fn());
    let release!: (result: unknown) => void;
    api.presence.mockReturnValueOnce(new Promise(resolve => { release = resolve; }));
    await vi.advanceTimersByTimeAsync(1500);
    expect(api.presence).toHaveBeenCalledTimes(2);
    const signal = api.presence.mock.calls[1][2];
    await control.stop();
    expect(signal.aborted).toBe(true);
    release({ device: "one", state: "active", last_action: "verified", realtime: { reporting: true, execution_ms: 8010 } });
    await vi.advanceTimersByTimeAsync(1000);
    expect(control.progress.value).toBeUndefined();
    expect(control.state.value).toBeNull();
    expect(api.presence).toHaveBeenCalledTimes(2);
  });

  it("waits for the pause receipt, updates the instructions once and stays paused until resumed", async () => {
    const { control } = await begin(response("connecting", 1));
    expect(control.canPause.value).toBe(true);
    api.control.mockResolvedValueOnce(response("pausing", 2));
    expect(await control.pause()).toBe(true);
    expect(control.state.value).toBe("pausing");
    expect(await control.steer("Quantity 5")).toBe(false);
    expect(await control.resume()).toBe(false);
    api.presence.mockResolvedValue({ ...response("paused", 3), last_action: "verified" });
    await vi.advanceTimersByTimeAsync(1000);
    expect(control.progress.value?.last_action).toBe("verified");
    expect(control.paused.value).toBe(true);
    for (const text of ["", "   ", "a\nb", "a\u0000b", "a\u0085b", "a\u2028b", "🌱".repeat(513)]) {
      expect(await control.steer(text)).toBe(false);
    }
    api.control.mockResolvedValueOnce({ ...response("paused", 4), edits: 1 });
    const text = "茶".repeat(511) + "🌱";
    expect(await control.steer(text)).toBe(true);
    expect(control.progress.value?.edits).toBe(1);
    expect(control.state.value).toBe("paused");
    expect(api.control).toHaveBeenCalledTimes(2);
    api.control.mockResolvedValueOnce(response("resuming", 5));
    expect(await control.resume()).toBe(true);
    expect(await control.resume()).toBe(false);
    expect(control.state.value).toBe("resuming");
    api.presence.mockResolvedValue(response("active", 6));
    await vi.advanceTimersByTimeAsync(1000);
    expect(control.state.value).toBe("active");
    expect(api.control.mock.calls.map(args => args.slice(0, 4))).toEqual([
      ["s1", "ephemeral", 1, { action: "pause" }],
      ["s1", "ephemeral", 3, { action: "steer", text }],
      ["s1", "ephemeral", 4, { action: "resume" }],
    ]);
  });

  it("retires a delayed heartbeat, even if it ignores the abort signal", async () => {
    const { control } = await begin();
    let old!: (result: object) => void;
    api.presence.mockReturnValueOnce(new Promise(resolve => { old = resolve; }));
    await vi.advanceTimersByTimeAsync(1000);
    const signal = api.presence.mock.calls[1][2];
    api.control.mockResolvedValueOnce(response("paused", 2));
    api.presence.mockResolvedValue(response("paused", 2));
    await control.pause();
    expect(signal.aborted).toBe(true);
    old(response("active", 1));
    await nextTick();
    expect(control.state.value).toBe("paused");
    expect(api.stop).not.toHaveBeenCalled();
  });

  it("gives stop priority over a pending resume, without reactivating a released task", async () => {
    const { control } = await begin(response("paused", 3));
    let reply!: (result: object) => void;
    api.control.mockReturnValueOnce(new Promise(resolve => { reply = resolve; }));
    const first = control.resume();
    expect(await control.resume()).toBe(false);
    expect(await control.steer("Change device")).toBe(false);
    expect(api.control).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1000);
    expect(api.presence).toHaveBeenCalledOnce();
    await control.stop();
    expect(api.control.mock.calls[0][4].aborted).toBe(true);
    reply(response("active", 4));
    expect(await first).toBe(false);
    expect(control.progress.value).toBeUndefined();
    expect(control.state.value).toBeNull();
    expect(control.choice.value).toBeNull();
  });

  it("refreshes on an explicit conflict, stops on missing acknowledgement and never retries", async () => {
    const { page, control } = await begin(response("paused", 3));
    api.control.mockRejectedValueOnce(Object.assign(new Error(), { status: 409 }));
    api.presence.mockResolvedValue(response("paused", 4));
    expect(await control.steer("Do not save")).toBe(false);
    expect(control.progress.value?.revision).toBe(4);
    expect(page.showFlash).toHaveBeenCalledWith("computer.conflict", "error");
    expect(api.stop).not.toHaveBeenCalled();
    api.control.mockRejectedValueOnce(new Error("offline"));
    expect(await control.resume()).toBe(false);
    expect(page.showFlash).toHaveBeenCalledWith("computer.controlFailed", "error");
    expect(api.stop).toHaveBeenCalledOnce();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(api.control).toHaveBeenCalledTimes(2);
    expect(control.state.value).toBeNull();
  });

  it("ends an unverified operation without replay and allows a new task", async () => {
    const { page, control } = await begin();
    const receipts: string[] = [];
    const unwatch = watch(control.progress, p => { if (p?.last_action) receipts.push(p.last_action); }, { flush: "sync" });
    api.presence.mockResolvedValueOnce({ ...response("stopped", 1), reason: "TARGET_CHANGED", last_action: "unknown" });
    await vi.advanceTimersByTimeAsync(1000);
    unwatch();
    expect(receipts).toEqual(["unknown"]);
    expect(control.progress.value).toBeUndefined();
    expect(page.showFlash).toHaveBeenCalledWith("computer.unverifiedStop", "info");
    expect(control.choice.value).toBeNull();
    expect(control.state.value).toBeNull();
    expect(api.control).not.toHaveBeenCalled();
    expect(api.select).toHaveBeenCalledOnce();
    control.choice.value = choice;
    await control.submit("s1", choice, vi.fn());
    expect(api.select).toHaveBeenCalledTimes(2);
    await control.stop();
  });

  it("shows approval timeout without attributing it to Windows taking control", async () => {
    const { page, control } = await begin(response("connecting", 1));
    api.presence.mockResolvedValue({ ...response("stopped", 1), reason: "APPROVAL_TIMEOUT" });
    await vi.advanceTimersByTimeAsync(1000);
    expect(page.showFlash).toHaveBeenCalledWith("computer.timeout", "error");
    expect(control.choice.value).toBeNull();
    expect(control.state.value).toBeNull();
  });

  it("only offers Stop for an older server without revision checking", async () => {
    const { control } = await begin({ state: "active", device: "one" });
    expect(control.canPause.value).toBe(false);
    expect(await control.pause()).toBe(false);
    expect(api.control).not.toHaveBeenCalled();
    await control.stop();
    expect(api.stop).toHaveBeenCalledOnce();
  });

  it("withdraws live control when a one-field task starts but keeps Stop available", async () => {
    const { control } = await begin(response("connecting", 1));
    expect(control.canPause.value).toBe(true);
    api.presence.mockResolvedValue({ device: "one", state: "active" });
    await vi.advanceTimersByTimeAsync(1000);
    expect(control.canPause.value).toBe(false);
    expect(control.canEdit.value).toBe(false);
    expect(control.state.value).toBe("active");
    await control.stop();
    expect(api.stop).toHaveBeenCalledOnce();
  });

  it("allows resume but no more revisions after the server's edit limit", async () => {
    const { control } = await begin({ ...response("paused", 19), edits: 16 });
    expect(control.canEdit.value).toBe(false);
    expect(control.paused.value).toBe(true);
    expect(await control.steer("New request")).toBe(false);
    expect(api.control).not.toHaveBeenCalled();
    api.control.mockResolvedValueOnce(response("resuming", 20));
    expect(await control.resume()).toBe(true);
  });
});

describe("live read-only question binding", () => {
  const selected = { ...choice, control: true, realtime: true, visual: true, continuous: true, desktop_fusion: true, full_desktop: true };
  it("binds a question to one active grant, target, model and session", async () => {
    const { page, control } = setup();
    control.choice.value = selected;
    await control.submit("s1", selected, vi.fn());
    const bound = control.bindDesktopView(selected);
    expect(bound("s1")).toBe("ephemeral");
    expect(bound("s2")).toBeUndefined();
    expect(control.bindDesktopView({ ...selected })("s1")).toBeUndefined();
    control.state.value = "paused";
    expect(bound("s1")).toBeUndefined();
    control.state.value = "active";
    await control.stop();
    control.choice.value = selected;
    await control.submit("s1", selected, vi.fn());
    expect(bound("s1")).toBeUndefined();
    const next = control.bindDesktopView(selected);
    page.current.value = "s2";
    expect(next("s1")).toBeUndefined();
  });
  it("cannot borrow an automatic control grant, even on the same device", async () => {
    const { control } = setup();
    control.adopt("s1", { ...selected, ticket: "automatic" });
    await nextTick();
    expect(control.state.value).toBe("active");
    expect(control.bindDesktopView(control.choice.value!)("s1")).toBeUndefined();
  });
});

describe("continuing within one Dive", () => {
  const desktop = { ...choice, control: true, visual: true, realtime: true, continuous: true, desktop_fusion: true, full_desktop: true };
  const entry = { kind: "desktop" as const, question: "Which one?", answer: "Example editor" };
  const grounding = { dive_context: [entry], dive_focus: "Example editor" };
  const extra = {
    ...grounding, dive_context: [{ ...entry, image: "stale-frame" }],
    device: "other", ticket: "not-a-ticket", action: "resume", revision: 999, control: true, text: "different",
  };
  it("sends only textual grounding on the selected read-only request and drops it on the next grant", async () => {
    const { control } = setup();
    control.choice.value = desktop;
    api.presence.mockResolvedValue({ device: "one", state: "paused", revision: 1 });
    await control.submit("s1", desktop, vi.fn(), true, extra);
    expect(api.select.mock.calls[0][1]).toEqual({
      device: "one", control: false, snapshot_only: true, visual: true, realtime: true,
      continuous: true, desktop_fusion: true, full_desktop: true, ...grounding,
    });
    expect(await control.steer("another one", "replace", extra)).toBe(false);
    expect(api.control).not.toHaveBeenCalled();
    await control.stop();
    control.choice.value = desktop;
    await control.submit("s1", desktop, vi.fn());
    expect(api.select.mock.calls[1][1]).not.toHaveProperty("dive_context");
    expect(api.select.mock.calls[1][1]).not.toHaveProperty("dive_focus");
    await control.stop();
  });
  it.each(["append", "replace", undefined] as const)("binds %s to the active pause receipt and uses exact user words", async amendment => {
    const { control } = setup();
    control.choice.value = desktop;
    api.presence.mockResolvedValue({ device: "one", state: "paused", revision: 3 });
    await control.submit("s1", desktop, vi.fn(), false, extra);
    api.control.mockResolvedValue({ device: "one", state: "paused", revision: 4 });
    expect(await control.steer("the smaller one", amendment, extra)).toBe(true);
    expect(api.control).toHaveBeenCalledExactlyOnceWith("s1", "ephemeral", 3,
      { action: "steer", text: "the smaller one", ...(amendment ? { amendment } : {}), ...grounding }, expect.any(AbortSignal));
    await control.stop();
  });
  it("rejects context on unrelated scopes and never amends automatic grants", async () => {
    const { control } = setup();
    const other = { ...desktop, full_desktop: false };
    control.choice.value = other;
    await expect(control.submit("s1", other, vi.fn(), false, grounding)).rejects.toThrow();
    expect(api.select).not.toHaveBeenCalled();
    api.presence.mockResolvedValue({ device: "one", state: "paused", revision: 1 });
    control.adopt("s1", { ...desktop, ticket: "automatic" });
    await nextTick();
    expect(control.paused.value).toBe(true);
    expect(await control.steer("another one", "append", grounding)).toBe(false);
    expect(api.control).not.toHaveBeenCalled();
    await control.stop();
  });
  it("limits the original click without claiming a previous reference and drops the scope on a new request", async () => {
    const { control } = setup();
    const selected = { ...choice, control: true, visual: true, realtime: true, continuous: true,
      desktop_fusion: true, full_desktop: true, displayID: "same-dive" };
    control.choice.value = selected;
    await control.submit("s1", selected, vi.fn(), "single_click");
    const req = api.select.mock.calls[0][1];
    expect(req).toMatchObject({ control:true, visual:true, single_click:true, display_id:"same-dive" });
    expect(req.reference_run).toBeUndefined();
    expect(req.clarified_click).toBeUndefined();
    expect(req.snapshot_only).toBeUndefined();
    await control.stop();
    control.choice.value = selected;
    await control.submit("s1", selected, vi.fn());
    expect(api.select.mock.calls[1][1].single_click).toBeUndefined();
    await control.stop();
  });
  it.each(["click", "inspect"] as const)("sends only the reference and requested %s scope", async action => {
    const { control } = setup();
    const selected = { ...choice, control: true, visual: true, realtime: true, continuous: true,
      desktop_fusion: true, full_desktop: true, displayID: "same-dive" };
    control.choice.value = selected;
    await control.submit("s1", selected, vi.fn(), { referenceRun: "first", action });
    const request = api.select.mock.calls[0][1];
    expect(request).toMatchObject({ display_id: "same-dive", reference_run: "first", control: action === "click", visual: true });
    expect(request.single_click).toBeUndefined();
    expect(request.clarified_click).toBe(action === "click" ? true : undefined);
    expect(request.snapshot_only).toBe(action === "inspect" ? true : undefined);
    await control.stop();
    control.choice.value = selected;
    delete (selected as ComputerChoice).displayID;
    await expect(control.submit("s1", selected, vi.fn(), {referenceRun: "first", action})).rejects.toThrow();
    expect(api.select).toHaveBeenCalledOnce();
  });
});
