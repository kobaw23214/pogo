/**
 * The base components: the handful of controls every page is built from, each
 * drawn once, against the tokens, with its keyboard rules written down and
 * tested. A page that needs one of these imports it from here rather than
 * styling a <button> of its own.
 *
 *   PgButton        three levels — solid, outline, text; `danger` is a red outline
 *   PgIconButton    an icon with a required name and a 28–32px target
 *   v-tip           the tooltip, as a directive; what title= should have been
 *   PgMenu          a menu from a trigger: arrows, Enter, Esc, focus returns
 *   PgSegmented     a few options on one track (a filter, a view switch)
 *   PgTabs          underlined tabs for the parts of a page
 *   PgField         one row of a form: label, hint, control, a line about the value
 *   toast()         one line of feedback at the bottom, with one action at most
 *   PgBreathingDot  "in progress", the one way the app draws it
 *   PgEmpty         an empty place: a mark, a title, a sentence, one action
 *
 * dev/base-components.html shows them all, in any skin.
 */
export { default as PgButton } from "./PgButton.vue";
export { default as PgIconButton } from "./PgIconButton.vue";
export { default as PgMenu } from "./PgMenu.vue";
export { default as PgSegmented } from "./PgSegmented.vue";
export { default as PgTabs } from "./PgTabs.vue";
export { default as PgField } from "./PgField.vue";
export { default as PgBreathingDot } from "./PgBreathingDot.vue";
export { default as PgEmpty } from "./PgEmpty.vue";
export { default as PgToastHost } from "./PgToastHost.vue";
export { default as PgSkipLink } from "./PgSkipLink.vue";
export { vTip } from "./tip";
export { toast, dismissToast } from "./toast";
export { confirmAction } from "./confirm";
export type { TipPlacement, TipValue } from "./tip";
export type { ToastAction, ToastOptions, ToastTone } from "./toastStore";
export type { ConfirmOptions } from "./confirm";
export type { MenuPlacement, PgMenuEntry, PgMenuItem } from "./menu";
export type { PgSegmentedOption } from "./PgSegmented.vue";
export type { PgTab } from "./PgTabs.vue";
