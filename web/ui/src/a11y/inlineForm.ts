import { nextTick, onBeforeUnmount, watch } from "vue";

/**
 * A form that opens in place (ui-details 45): a box of fields under the
 * button that opened it, with its own Cancel.
 *
 *   const box = ref<HTMLElement | null>(null);
 *   useInlineForm(() => createOpen.value, () => box.value, cancelCreate);
 *   <PgButton @click="beginCreate">新建账号</PgButton>
 *   <div v-if="createOpen" ref="box">…fields… <PgButton @click="cancelCreate">取消</PgButton></div>
 *
 * It behaves like the dialogs and menus do, so Esc means one thing
 * everywhere:
 *  - opened, focus goes to its first field;
 *  - Esc inside it is its Cancel — unless something inside took the key
 *    first (a select's open list closes on Esc and keeps the form);
 *  - closed, cancelled or done, focus goes back to the control that opened
 *    it, when focus would otherwise be left on the page.
 */

/** Whether an Esc pressed on this target belongs to something inside the form, not to the form. */
export function escapeIsTaken(target: { closest(selector: string): unknown; getAttribute(name: string): string | null } | null, defaultPrevented: boolean): boolean {
  if (defaultPrevented || !target) return true;
  // An open list (a select, a combobox) closes on Esc; the field keeps focus.
  if (target.getAttribute("aria-expanded") === "true") return true;
  return !!target.closest('[role=listbox], [role=menu], [role=dialog], .el-popper');
}

const FIELD = "input:not([type=hidden]):not([disabled]), textarea:not([disabled]), select:not([disabled]), [contenteditable=true]";

export function useInlineForm(open: () => boolean, box: () => HTMLElement | null, cancel: () => void): void {
  if (typeof document === "undefined") return;
  let opener: HTMLElement | null = null;

  function onKeydown(event: KeyboardEvent) {
    if (event.key !== "Escape" || event.altKey || event.ctrlKey || event.metaKey || event.isComposing) return;
    const form = box();
    const target = event.target instanceof HTMLElement ? event.target : null;
    if (!form || !target || !form.contains(target) || escapeIsTaken(target, event.defaultPrevented)) return;
    event.preventDefault();
    cancel();
  }

  watch(open, async (isOpen) => {
    if (isOpen) {
      // What has focus as the form opens is what opened it.
      const active = document.activeElement;
      opener = active instanceof HTMLElement && active !== document.body ? active : null;
      document.addEventListener("keydown", onKeydown);
      await nextTick();
      box()?.querySelector<HTMLElement>(FIELD)?.focus();
      return;
    }
    document.removeEventListener("keydown", onKeydown);
    const back = opener;
    opener = null;
    await nextTick();
    const active = document.activeElement;
    if (back?.isConnected && (!active || active === document.body)) back.focus();
  });

  onBeforeUnmount(() => document.removeEventListener("keydown", onKeydown));
}
