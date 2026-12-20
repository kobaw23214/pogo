/**
 * Puts plain text on the clipboard. The asynchronous clipboard first; where a
 * page is not allowed it (an http origin, an old browser), a hidden textarea
 * and the copy command, putting back what was selected and focused before.
 * Resolves false when neither worked, so the caller can say so.
 */
export async function copyPlainText(text: string, container?: HTMLElement | null): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    /* fall through to the copy command */
  }
  if (typeof document === "undefined") return false;
  const selection = document.getSelection();
  const saved = selection?.rangeCount ? selection.getRangeAt(0).cloneRange() : undefined;
  const active = document.activeElement as HTMLElement | null;
  const area = document.createElement("textarea");
  area.value = text;
  area.setAttribute("readonly", "");
  area.style.cssText = "position:fixed;left:-9999px;top:0;opacity:0";
  try {
    // A modal's focus trap can prevent selection outside the dialog.
    (container ?? document.body).append(area);
    area.focus({ preventScroll: true });
    area.select();
    return document.execCommand("copy");
  } catch {
    return false;
  } finally {
    area.remove();
    if (selection && saved) { selection.removeAllRanges(); selection.addRange(saved); }
    if (active?.isConnected) active.focus({ preventScroll: true });
  }
}
