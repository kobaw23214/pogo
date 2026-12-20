import { useMediaQuery } from "@vueuse/core";

// Under 600 wide the conversation page is one column (ui-details 13): the
// session list and the right-hand panels' entries are in a drawer the top
// bar's menu button opens; the top bar keeps the menu, the name and "new
// conversation"; the composer keeps "add" and "send". The stylesheets write
// the same number in their media queries.
export const PHONE_QUERY = "(max-width: 599px)";

/** True while the window is phone-wide. */
export function usePhoneLayout() {
  return useMediaQuery(PHONE_QUERY);
}
