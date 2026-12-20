import { ref } from "vue";
import { announce as say, type AnnounceOptions } from "@/a11y/announce";
export { forgetAnnounced } from "@/a11y/announce";

/**
 * What the conversation says to a screen reader.
 *
 * The transcript itself is deliberately not `role="log"`: a log announces
 * every addition, and a streaming answer adds text dozens of times a second —
 * a screen reader would read shreds of sentences forever. What a non-visual
 * reader needs is the milestones: a question or a card waiting for the user
 * (said at once, with the keys that answer it), the run finished and how long
 * it took (said when the reader is free). They go through the page's one
 * pair of live regions (a11y/announce.ts), which also drops a repeat.
 */

/** The last thing said, for a test or anything that wants to show it. */
export const announcement = ref("");

export function announce(message: string, options: AnnounceOptions = {}): void {
  announcement.value = message;
  say(message, options);
}
