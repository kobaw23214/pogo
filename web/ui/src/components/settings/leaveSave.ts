/**
 * Saving on the way out of the settings pages (SettingsDialog.tryClose): the
 * leave box's own answer saves what every page at stake holds, one page after
 * another, and leaving follows only when all of them saved.
 */
export interface LeavePages<Page> {
  /** The pages a leave would take the user away from. */
  pages: readonly Page[];
  /** How many unsaved changes a page holds now. */
  changes(page: Page): number;
  /** Saves a page; a refusal leaves its changes and shows why on that page. */
  save(page: Page): Promise<unknown> | unknown;
  /** Lets events and computed values from a save settle before the count is read. */
  settle(): Promise<unknown>;
  /** Puts a page on screen: the first that did not save, where it says why. */
  show(page: Page): void;
}

/** True when nothing is left to lose: every page that held changes saved them. */
export async function savePagesAtStake<Page>({ pages, changes, save, settle, show }: LeavePages<Page>): Promise<boolean> {
  for (const page of pages) {
    if (!changes(page)) continue;
    await save(page);
    await settle();
    if (changes(page)) {
      show(page);
      return false;
    }
  }
  return true;
}
