import { onScopeDispose, ref, watch, type Ref } from "vue";
import { computerApi } from "@/api/client";
import type { ComputerChoice } from "@/agent/page/useComputer";
import type { PageStateApi } from "@/agent/page/usePageState";

type Signal = Parameters<typeof computerApi.display>[1]["phase"];

// Only microphone and playback presence crosses this boundary. The server supplies settled
// text from the chosen run. Neither audio nor local drafts are sent here.
export function useDiveDisplay(host: Pick<PageStateApi, "studioAgentId">,
  target: Readonly<Ref<ComputerChoice | undefined>>, phase: Readonly<Ref<string>>,
  talking: Readonly<Ref<boolean>> = ref(false)) {
  let current: ReturnType<typeof open> | undefined;

  function open(device: ComputerChoice, initial: Signal) {
    const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), v => v.toString(16).padStart(2, "0")).join("");
    let latest = initial, sequence = 0;
    let sending = false, dirty = false, closed = false, repeatOff = false;
    const timer = setInterval(refresh, 4000);
    device.displayID = id;

    function retire() {
      clearInterval(timer);
      if (device.displayID === id) delete device.displayID;
      closed = true;
    }
    function post(value: Signal, signal?: AbortSignal) {
      return computerApi.display(device.device, { display_id: id, agent: host.studioAgentId, phase: value, sequence: ++sequence }, signal);
    }
    function refresh() {
      if (closed) return;
      if (sending) { dirty = true; return; }
      sending = true;
      dirty = false;
      const request = new AbortController();
      const timeout = setTimeout(() => request.abort(), 3000);
      // A retired manager cannot be reattached by a stale heartbeat. Display
      // errors never interrupt ASR, a task request or a stop command.
      void post(latest, request.signal).catch(retire).finally(() => {
        clearTimeout(timeout);
        sending = false;
        // An early off can beat the first listening packet to the gateway.
        if (repeatOff) void post("off").catch(() => {});
        if (dirty && !closed) refresh();
      });
    }
    refresh();
    return {
      device,
      update(value: Signal) { if (latest !== value) { latest = value; refresh(); } },
      close() {
        if (closed) return;
        repeatOff = sending && sequence === 1;
        retire();
        void post("off").catch(() => {});
      },
    };
  }

  watch([target, phase, talking], ([device, value, playing]) => {
    const showing = value === "listening" || value === "muted" || value === "speaking";
    if (current && (device !== current.device || !showing)) {
      current.close();
      current = undefined;
    }
    if (!showing || !device?.displayCapable || !host.studioAgentId) return;
    const next = playing && device.playbackCapable && value !== "speaking" ? "talking" : value;
    if (!current) current = open(device, next);
    else current.update(next);
  }, { flush: "sync" });
  onScopeDispose(() => current?.close());
}
