import { afterEach, describe, expect, it, vi } from "vitest";
import { effectScope, ref, shallowRef } from "vue";
import type { ComputerChoice } from "../page/useComputer";
import { useDiveDisplay } from "./display";
import { computerApi } from "@/api/client";

vi.mock("@/api/client", () => ({ computerApi: { display: vi.fn() } }));
const display = vi.mocked(computerApi.display);

function fixture(capable = true, playbackCapable = false) {
  vi.useFakeTimers();
  const device: ComputerChoice = { device: "pc", name: "PC", fingerprint: "abc", control: true, visual: true,
    model: "vision", full_desktop: true, displayCapable: capable, playbackCapable };
  const target = shallowRef<ComputerChoice|undefined>();
  const phase = ref("loading");
  const talking = ref(false);
  const scope = effectScope();
  scope.run(() => useDiveDisplay({studioAgentId: "agent"}, target, phase, talking));
  target.value = device;
  return { device, target, phase, scope, talking };
}

afterEach(() => { vi.useRealTimers(); display.mockReset(); });

describe("desktop display presence", () => {
  it("reports only microphone state, drops intermediate updates and clears on exit", async () => {
    let finish!: () => void;
    display.mockImplementationOnce(() => new Promise(resolve => { finish = () => resolve({ok:true}); }))
      .mockResolvedValue({ ok:true });
    const { device, phase, scope } = fixture();
    expect(display).not.toHaveBeenCalled();
    phase.value = "listening";
    const id = device.displayID;
    expect(id).toMatch(/^[a-f0-9]{32}$/);
    expect(display.mock.calls[0][1]).toEqual({agent:"agent", display_id:id, sequence:1,phase:"listening"});
    phase.value = "speaking";
    phase.value = "muted";
    expect(display).toHaveBeenCalledOnce();
    finish();
    await vi.advanceTimersByTimeAsync(0);
    expect(display.mock.calls[1][1].phase).toBe("muted");
    await vi.advanceTimersByTimeAsync(4000);
    expect(display.mock.calls[2][1].phase).toBe("muted");
    scope.stop();
    expect(device.displayID).toBeUndefined();
    await vi.advanceTimersByTimeAsync(20000);
    expect(display.mock.calls[3][1]).toEqual({agent:"agent",display_id:id,sequence:4,phase:"off"});
    expect(display).toHaveBeenCalledTimes(4);
  });
  it("does not attach to a new connection or interrupt ASR after expiry",async () => {
    display.mockRejectedValueOnce(new Error("offline"));
    const { device, phase, scope } = fixture();
    phase.value="listening";
    await vi.advanceTimersByTimeAsync(15000);
    phase.value="speaking";
    expect(device.displayID).toBeUndefined();
    expect(display).toHaveBeenCalledOnce();
    scope.stop();
  });
  it("leaves earlier protocol versions alone", () => {
    const { phase, device, scope } = fixture(false);
    phase.value="listening";
    expect(device.displayID).toBeUndefined();
    scope.stop();
    expect(display).not.toHaveBeenCalled();
  });
});

it.each([true, false])("signals playback only on v14 and lets the microphone take priority (%s)", async supported => {
  display.mockResolvedValue({ok:true});
  const { talking, phase, scope } = fixture(true, supported);
  phase.value = "listening";
  await vi.advanceTimersByTimeAsync(0);
  talking.value = true;
  await vi.advanceTimersByTimeAsync(0);
  phase.value = "speaking";
  await vi.advanceTimersByTimeAsync(0);
  expect(display.mock.calls.map(([,body]) => body.phase))
    .toEqual(supported ? ["listening", "talking", "speaking"] : ["listening", "speaking"]);
  scope.stop();
});

it("retires an initial listening signal that completed after exit", async () => {
  let finish!: () => void;
  display.mockImplementationOnce(() => new Promise(resolve => { finish = () => resolve({ok:true}); }))
    .mockResolvedValue({ ok:true });
  const { phase, scope } = fixture();
  phase.value = "listening";
  scope.stop();
  finish();
  await vi.advanceTimersByTimeAsync(0);
  expect(display.mock.calls.map(([,q]) => [q.phase, q.sequence])).toEqual([["listening", 1], ["off", 2], ["off", 3]]);
});
