import { createApp } from "vue";
import PgToastHost from "./PgToastHost.vue";
import { toastStore, type ToastOptions } from "./toastStore";

/**
 * toast — one line of feedback at the bottom of the page.
 *
 *   toast(t("copied"));
 *   toast(t("sessionDeleted"), { action: { label: t("undo"), run: restore } });
 *   toast(t("saveFailed"), { tone: "error", action: { label: t("retry"), run: save } });
 *
 * One at a time, four seconds, one action at most (ui-details 27). For a
 * success that has nowhere better to be said; an error that belongs to a field
 * or a turn is written there instead.
 *
 * WHY NOT ElMessage. It drops from the top, stacks as many as are raised, and
 * has no action — three of the four things the design asks for. The existing
 * ElMessage calls still work; they move over as their pages are redone.
 *
 * The host mounts itself on first use, as its own small app: a toast has to
 * work from a plain module with no component in reach, and a host each page
 * must remember to place is a host some page forgets.
 */
let mounted = false;

function ensureHost(): void {
  if (mounted || typeof document === "undefined") return;
  mounted = true;
  const container = document.createElement("div");
  container.dataset.pgToastHost = "";
  document.body.appendChild(container);
  createApp(PgToastHost).mount(container);
}

export function toast(message: string, options?: ToastOptions): number {
  ensureHost();
  return toastStore.show(message, options);
}

/** Close the toast — only the one with this id, when an id is given. */
export function dismissToast(id?: number): void {
  toastStore.dismiss(id);
}
