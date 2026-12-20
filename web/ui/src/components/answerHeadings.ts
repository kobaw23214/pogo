import type { InjectionKey } from "vue";

/**
 * The level an answer's top heading becomes, whatever it was written as
 * (ui-details 46; MarkdownView moves the rest by as much). The conversation
 * gives each turn an h2, so its answers start at h3; a plan card's own name is
 * an h3, so its plan starts at h4. An answer shown anywhere else (a
 * shortcut's preview, a shared page) keeps its levels.
 */
export const answerHeadingBaseKey: InjectionKey<number> = Symbol("answerHeadingBase");
