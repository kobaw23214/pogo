import type { ComputedRef, InjectionKey } from "vue";

/**
 * The folder the conversation on the page works in, as the server names it
 * (an absolute path). Provided by the conversation page; a step uses it to
 * name files by their place in that folder when it says why it failed
 * (agent/resultText.ts failureExcerpt). Absent anywhere else — a side panel,
 * another member's Agent — where paths are shown as the tool gave them.
 */
export const workDirKey: InjectionKey<ComputedRef<string>> = Symbol("workDir");
