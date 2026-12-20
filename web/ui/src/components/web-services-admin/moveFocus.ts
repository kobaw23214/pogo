import { nextTick } from "vue";

/**
 * Moves focus to the first that is found of what a change has put on the page:
 * a control that goes away with what it did would leave focus on the page's
 * body. There is nothing to find in a test without a document.
 */
export function moveFocus(within: () => HTMLElement | null | undefined, ...selectors: string[]): void {
  void nextTick(() => {
    for (const selector of selectors) {
      const found = within()?.querySelector?.<HTMLElement>(selector);
      if (!found) continue;
      found.focus();
      found.scrollIntoView?.({ block: "nearest" });
      return;
    }
  });
}
