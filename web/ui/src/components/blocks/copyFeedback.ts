import { ref, type Ref } from "vue";

/** How long "copied" stays up before the button goes back (ui-details 06). */
export const COPIED_MS = 1500;

export interface CopyFeedback {
  /** True from a successful copy until COPIED_MS later. */
  copied: Ref<boolean>;
  /** Say "copied". A second copy inside the window starts the wait again. */
  flash(): void;
  /** Stop the clock, for an unmounting owner. */
  dispose(): void;
}

/**
 * The "copied" state of a copy button, by itself: the tick and the word stay
 * for a second and a half, then the button is a copy button again. Pressing
 * it once more in that time keeps them up for another full wait rather than
 * cutting the second confirmation short.
 */
export function createCopyFeedback(ms = COPIED_MS): CopyFeedback {
  const copied = ref(false);
  let timer: ReturnType<typeof setTimeout> | undefined;
  return {
    copied,
    flash() {
      copied.value = true;
      clearTimeout(timer);
      timer = setTimeout(() => {
        copied.value = false;
        timer = undefined;
      }, ms);
    },
    dispose() {
      clearTimeout(timer);
      timer = undefined;
      copied.value = false;
    },
  };
}

/** What a copy button puts on the clipboard: text, and optionally the same thing as markup. */
export interface CopyPayload {
  text: string;
  /** A rich form for targets that take one — a table pasted into a spreadsheet. */
  html?: string;
}

/**
 * Write to the clipboard, falling back from the richest form to the oldest
 * one that still works: both flavours, then plain text, then a selected
 * off-screen textarea for a page the async API refuses (an insecure origin,
 * a frame without the permission). Resolves to whether anything was copied.
 */
export async function writeClipboard(payload: CopyPayload): Promise<boolean> {
  const clipboard = typeof navigator === "undefined" ? undefined : navigator.clipboard;
  if (payload.html && clipboard?.write && typeof ClipboardItem !== "undefined") {
    try {
      await clipboard.write([
        new ClipboardItem({
          "text/plain": new Blob([payload.text], { type: "text/plain" }),
          "text/html": new Blob([payload.html], { type: "text/html" }),
        }),
      ]);
      return true;
    } catch {
      // Fall through to plain text.
    }
  }
  if (clipboard?.writeText) {
    try {
      await clipboard.writeText(payload.text);
      return true;
    } catch {
      // Fall through to the selection fallback.
    }
  }
  if (typeof document === "undefined") return false;
  const previous = document.activeElement;
  const field = document.createElement("textarea");
  field.value = payload.text;
  field.tabIndex = -1;
  field.setAttribute("aria-hidden", "true");
  field.style.cssText = "position:fixed;top:0;left:0;width:1px;height:1px;opacity:0;pointer-events:none;";
  try {
    document.body.appendChild(field);
    field.select();
    return document.execCommand("copy");
  } catch {
    return false;
  } finally {
    field.remove();
    if (previous instanceof HTMLElement && previous.isConnected) previous.focus({ preventScroll: true });
  }
}
