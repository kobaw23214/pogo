import { ref, type ComputedRef, type InjectionKey, type Ref } from "vue";
import type { CodeReview, CodeReviewFinding } from "@/api/types";

// A review of the conversation's changes, asked for by hand ("评审这次改动",
// web/code_review.go): a read-only reviewer lists what is wrong, each with
// its file and line; the changes panel walks through the list, and each
// finding can be sent back to the conversation as a message or dismissed.

/** Whether a review is waiting for its turn's end or under way. */
export function reviewActive(review: CodeReview | null | undefined): boolean {
  return !!review && (review.state === "queued" || review.state === "running");
}

/** The findings still to look at, in the list's order: those not dismissed. */
export function openFindings(review: CodeReview | null | undefined): CodeReviewFinding[] {
  return (review?.findings ?? []).filter((f) => f.state !== "dismissed");
}

export function dismissedFindings(review: CodeReview | null | undefined): CodeReviewFinding[] {
  return (review?.findings ?? []).filter((f) => f.state === "dismissed");
}

/** A path as the panel and the reviewer both may write it: without "./". */
export function samePath(a: string, b: string): boolean {
  return a.replace(/^\.\//, "") === b.replace(/^\.\//, "");
}

/** The words a finding's message is made of, in the interface's language. */
export interface FindingWords {
  /** The first line: what is asked, where, how serious, and the finding. */
  head: (at: string, severity: string, title: string) => string;
  evidence: (text: string) => string;
  at: (f: CodeReviewFinding) => string;
  severity: (f: CodeReviewFinding) => string;
}

/**
 * A finding as one message of the person's: what is asked and where, how
 * serious, the finding, and what it rests on. The conversation's model reads
 * it like any other message: it was the person's choice to send it.
 */
export function findingMessage(f: CodeReviewFinding, words: FindingWords): string {
  const parts = [words.head(words.at(f), words.severity(f), f.title.trim())];
  if (f.evidence?.trim()) parts.push(words.evidence(f.evidence.trim()));
  return parts.join("\n");
}

/** What the page lets the changes panel do with a review. Absent (a shared page, a test), the panel offers none. */
export interface CodeReviewContext {
  /** A conversation of one's own on screen: not a room, not an embedded page, not someone else's. */
  available: ComputedRef<boolean>;
  review: ComputedRef<CodeReview | null>;
  sessionId: ComputedRef<string | null>;
  /** Why the last start was refused, in the reader's words; "" when it was not. */
  refusal: Ref<string>;
  start(): Promise<boolean>;
  cancel(): Promise<void>;
  /**
   * Changes a finding of the review in `sessionId`: the conversation the
   * click was in, read at the click. "修这一条" marks its finding sent only
   * once the message has gone, and the page may be on another conversation
   * by then: the mark still belongs to the one the finding came from.
   */
  setFinding(sessionId: string, id: string, state: "dismissed" | "sent" | "open"): Promise<boolean>;
}

export const codeReviewKey: InjectionKey<CodeReviewContext> = Symbol("codeReview");

/** A session-scoped request from the command palette, consumed when its files panel mounts. */
export const reviewPanelRequest = ref<string | null>(null);
