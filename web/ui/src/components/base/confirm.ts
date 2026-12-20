import { ElMessageBox } from "element-plus";
import type { VNode } from "vue";

/**
 * The confirm box (ui-details 27): one for every "are you sure", so deleting a
 * connection, an account or a session asks the same way.
 *
 *   if (await confirmAction({ title: "删除这个会话？", body: "…会被删除，无法恢复。工作区里的文件不受影响。",
 *                             confirm: "删除", cancel: "取消", danger: true })) remove();
 *
 * - The title is the question; the body says what is lost and what is not.
 *   When it names several things, the body can be nodes: paragraphs with a
 *   <ul class="pg-confirm__list"> of them (styles/_element.scss).
 * - No icon: the words say it.
 * - `danger`: the action cannot be taken back. Its button is the red outline,
 *   and focus starts on Cancel, so Enter pressed out of habit loses nothing.
 * - Cancel, Esc and a click outside all answer no.
 * - `sheet`: on a phone the box rises from the bottom, its buttons one under
 *   another, the action on top (ui-details 66; styles/_sheet.scss).
 */
export interface ConfirmOptions {
  title: string;
  body: string | VNode;
  confirm: string;
  cancel: string;
  danger?: boolean;
  sheet?: boolean;
}

/** Marks the box, its cancel button and a dangerous confirm button for styles/_element.scss. */
export const CONFIRM_CLASS = "pg-confirm";
/** A box, and the overlay under it, that rise from the bottom of a phone (styles/_sheet.scss). */
export const SHEET_CLASS = "pg-sheet";
export const SHEET_MODAL_CLASS = "pg-sheet-modal";
const CANCEL_CLASS = `${CONFIRM_CLASS}__cancel`;
const DANGER_CLASS = `${CONFIRM_CLASS}__danger`;

/** Resolves true when the action was confirmed. */
export async function confirmAction(options: ConfirmOptions): Promise<boolean> {
  const answer = ElMessageBox.confirm(options.body, options.title, {
    type: "",
    customClass: options.sheet ? `${CONFIRM_CLASS} ${SHEET_CLASS}` : CONFIRM_CLASS,
    modalClass: options.sheet ? SHEET_MODAL_CLASS : "",
    confirmButtonText: options.confirm,
    cancelButtonText: options.cancel,
    confirmButtonClass: options.danger ? DANGER_CLASS : "",
    cancelButtonClass: CANCEL_CLASS,
    showClose: false,
    // Element starts focus on the confirm button when this is on; off, on the
    // box, and focusCancel moves it the rest of the way.
    autofocus: !options.danger,
    closeOnClickModal: true,
  });
  if (options.danger) focusCancel();
  try {
    await answer;
    return true;
  } catch {
    return false;
  }
}

/** Focus the newest confirm box's Cancel as soon as it is in the page. */
function focusCancel(tries = 20) {
  if (typeof document === "undefined") return;
  const boxes = document.querySelectorAll<HTMLElement>(`.${CONFIRM_CLASS} .${CANCEL_CLASS}`);
  const cancel = boxes[boxes.length - 1];
  if (cancel) {
    cancel.focus();
    return;
  }
  if (tries > 0) requestAnimationFrame(() => focusCancel(tries - 1));
}
