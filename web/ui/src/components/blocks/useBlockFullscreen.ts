import { nextTick, onBeforeUnmount, onMounted, ref, watch, type Ref } from "vue";

/** The controls inside a fullscreen block that Tab moves between. */
const FOCUSABLE = 'button:not(:disabled), input:not(:disabled), select:not(:disabled), a[href], [tabindex="0"]';

/**
 * A content block that can fill the window: a diagram, a chart, a table.
 *
 * The native Fullscreen API when the browser allows it, and an in-page
 * overlay when it does not (a permissions policy can refuse it inside a
 * frame), so the button always does something. Either way the block behaves
 * like a dialog while it is up: Escape closes it, Tab stays inside it, and
 * focus goes back to where it was when it closes.
 *
 * `shell` is the element that fills the window — the block's frame.
 */
export function useBlockFullscreen(shell: Ref<HTMLElement | null>) {
  const fullscreen = ref(false);
  let previousFocus: HTMLElement | null = null;

  async function toggle() {
    const element = shell.value;
    if (!element) return;
    try {
      if (document.fullscreenElement) await document.exitFullscreen();
      else if (element.requestFullscreen) await element.requestFullscreen();
      else fullscreen.value = !fullscreen.value;
    } catch {
      fullscreen.value = !fullscreen.value;
    }
  }

  function close() {
    if (document.fullscreenElement === shell.value) void document.exitFullscreen().catch(() => { fullscreen.value = false; });
    else fullscreen.value = false;
  }

  // Only the native API fires this. The in-page fallback never does, so it
  // keeps the state its own toggle set.
  function onFullscreenChange() {
    fullscreen.value = document.fullscreenElement === shell.value;
  }

  function onKeydown(event: KeyboardEvent) {
    if (!fullscreen.value || !shell.value) return;
    if (event.key === "Escape") {
      // A popover open inside the block closes first, on its own handler.
      if (event.defaultPrevented) return;
      event.preventDefault();
      close();
      return;
    }
    if (event.key !== "Tab") return;
    const focusable = Array.from(shell.value.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(element => element.offsetParent !== null);
    if (!focusable.length) {
      event.preventDefault();
      return;
    }
    const first = focusable[0]!;
    const last = focusable[focusable.length - 1]!;
    const current = document.activeElement;
    if (!shell.value.contains(current)) {
      event.preventDefault();
      first.focus();
    } else if (event.shiftKey && current === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && current === last) {
      event.preventDefault();
      first.focus();
    }
  }

  watch(fullscreen, async value => {
    if (value) {
      previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      await nextTick();
      if (shell.value && !shell.value.contains(document.activeElement)) shell.value.querySelector<HTMLElement>(FOCUSABLE)?.focus();
    } else {
      const target = previousFocus;
      previousFocus = null;
      if (target?.isConnected) target.focus({ preventScroll: true });
    }
  });

  onMounted(() => {
    document.addEventListener("fullscreenchange", onFullscreenChange);
    document.addEventListener("keydown", onKeydown);
  });
  onBeforeUnmount(() => {
    document.removeEventListener("fullscreenchange", onFullscreenChange);
    document.removeEventListener("keydown", onKeydown);
  });

  return { fullscreen, toggle, close };
}
