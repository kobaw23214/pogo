import { onBeforeUnmount, onMounted, ref, shallowRef, watch, type Ref } from "vue";
import { computerApi, type ComputerCatalog, type ComputerDevice } from "@/api/client";

export function pairingFields(code: string, fingerprint: string, name: string) {
  const user_code = code.trim().replace(/[ -]/g, "").toUpperCase();
  const pin = fingerprint.trim().replace(/[ :\-]/g, "").toLowerCase();
  const alias = name.trim();
  if (!/^[A-Z0-9]{8}$/.test(user_code) || !/^[a-f0-9]{12}$/.test(pin) ||
      !alias || [...alias].length > 40 || /[<>\u0000-\u001f\u007f]/.test(alias)) return null;
  return { user_code, fingerprint: pin, alias };
}

export function computerLabel(device: Pick<ComputerDevice, "name" | "fingerprint">) {
  return `${device.name} · ${device.fingerprint.slice(0, 12).toUpperCase()}`;
}

export function canObserve(device?: ComputerDevice) {
  return !!device && !device.busy && device.state === "ready" && device.capabilities?.includes("tree") === true;
}

export function canControl(device?: ComputerDevice, visual = false) {
  if (!device || !canObserve(device) || requiresReceiptCheck(device)) return false;
  return device.capabilities.some(cap => ["invoke", "set_value", "scroll"].includes(cap) || (visual && cap === "point"));
}

export function computerState(device: ComputerDevice) {
  return device.state !== "ready" ? device.state : device.busy ? "busy" : "ready";
}

// Protocol version establishes compatibility, never whether this Windows
// user has chosen foreground access. The client checks that on each request.
export function applicationSupport(device?: ComputerDevice) {
  if (!device || device.state === "offline") return;
  if (device.managed && (device.client_version === "pogo-win/4" || device.client_version === "pogo-win/5" || supportsLiveDecisions(device))) return "supported";
  if (/^pogo-win\/[1-3]$/.test(device.client_version ?? "")) return "upgrade";
  return "unavailable";
}

// No background device discovery. Poll only while the signed-in user has a
// device list on screen, and never let an older response restore a revoked row.
export function useComputerDirectory(visible: Ref<boolean>) {
  const data = shallowRef<ComputerCatalog>();
  const failed = ref(false);
  const loading = ref(false);
  let request: AbortController | undefined;
  let timer: ReturnType<typeof setInterval> | undefined;
  async function refresh() {
    if (!visible.value) return;
    request?.abort();
    const active = request = new AbortController();
    loading.value = true;
    try {
      const result = await computerApi.list(active.signal);
      if (!active.signal.aborted) {
        failed.value = !result.enabled;
        data.value = result.enabled ? result : undefined;
      }
    } catch {
      if (!active.signal.aborted) failed.value = true;
    } finally {
      if (!active.signal.aborted) loading.value = false;
    }
  }
  function close() {
    request?.abort();
    clearInterval(timer);
    data.value = undefined;
    loading.value = failed.value = false;
  }
  function visibility() {
    if (!document.hidden && visible.value && !loading.value) void refresh();
  }
  onMounted(() => {
    document.addEventListener("visibilitychange", visibility);
    watch(visible, on => {
      close();
      if (!on) return;
      void refresh();
      timer = setInterval(visibility, 5000);
    }, { immediate: true });
  });
  onBeforeUnmount(() => {
    document.removeEventListener("visibilitychange", visibility);
    close();
  });
  return { data, failed, loading, refresh };
}

// Only versions tested against this gateway can enable desktop features.
// Keep the voice overlay, live decisions and desktop checks in sync.
export function desktopProtocolLevel(device?: ComputerDevice) {
  const match = /^pogo-win(?:-test)?\/([6-9]|1[0-9]|20)$/.exec(device?.client_version ?? "");
  return match ? Number(match[1]) : 0;
}

export function supportsDesktopPreview(device?: ComputerDevice) {
  return desktopProtocolLevel(device) >= 17 && device?.preview_capable === true;
}

export function supportsLiveDecisions(device?: ComputerDevice) {
  return desktopProtocolLevel(device) >= 6;
}

export function canStreamWindow(device?: ComputerDevice) {
  return !!device?.managed && (device.client_version === "pogo-win/5" || supportsLiveDecisions(device)) && device.live_control === true &&
    canObserve(device) && device.capabilities.includes("image");
}

// Older clients treat pending receipts as a write lock. Dive v9 keeps
// those receipts as history and never replays them on a new task.
export function supportsConnectedControl(device?: ComputerDevice) {
  return device?.managed === true && (device.client_version === "pogo-win/9" || device.client_version === "pogo-win-test/9" || isDesktopClient(device));
}

export function requiresReceiptCheck(device: ComputerDevice) {
  return (device.pending_actions ?? 0) > 0 && !supportsConnectedControl(device);
}

export function isDesktopClient(device?: ComputerDevice) {
  return device?.managed === true && desktopProtocolLevel(device) >= 10;
}

export function canUseFullDesktop(device?: ComputerDevice) {
  return isDesktopClient(device) && canUseDesktopFusion(device) && device?.full_desktop === true;
}

// v8 advertises support even on connections without desktop capture.
export function canUseDesktopFusion(device?: ComputerDevice) {
  return supportsConnectedControl(device) && device?.desktop_fusion === true && canStreamWindow(device);
}

// A switch is a verified invocation on a named target. Image + text editing
// alone cannot grant it, even if the selected client supports switching.
export function canSwitchApps(device?: ComputerDevice) {
  return !!device && supportsLiveDecisions(device) && canStreamWindow(device) &&
    canControl(device, true) && device.capabilities.includes("invoke");
}
