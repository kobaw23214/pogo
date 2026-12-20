import { reactive, type ComputedRef, type InjectionKey } from "vue";

// Comments on a change, line by line (parity list #5, 11-15): written beside a
// line of a difference in the right panel, kept on the page, and sent together
// as one message of the user's — the file, the line, the line itself and what
// was said about it — so the Agent can work through them in order.
//
// They are this tab's: a reload keeps them (sessionStorage), another tab or
// device does not see them, and nothing reaches the server until they are sent.

export interface ReviewComment {
  id: string;
  /** Present for feedback on a frozen turn. Older drafts belong to the session. */
  turnId?: string;
  /** The file as the conversation names it: from its own workspace, the way the Agent wrote it. */
  path: string;
  /** "new": a line of the file as it is now (added or unchanged); "old": a removed line, numbered as it was. */
  side: "new" | "old";
  line: number;
  /** The line itself, so the message quotes what the comment is about even after the numbers move. */
  text: string;
  body: string;
}

/** What a comment is attached to. */
export type ReviewAnchor = Pick<ReviewComment, "turnId" | "path" | "side" | "line" | "text">;

/** The same line in two views of one file (the changes tab and a preview) carries the same comments. */
export function anchorKey(a: ReviewAnchor): string {
  return JSON.stringify([a.turnId ?? "", normalPath(a.path), a.side, a.line, a.text]);
}

function normalPath(path: string): string {
  return path.replace(/^\.\//, "");
}

/** A comment longer than this is cut when added: one message carries them all. */
export const COMMENT_MAX = 4000;
/** How many a conversation can hold before the oldest unsent ones would be crowded out; adding stops instead. */
export const COMMENTS_MAX = 100;
/** A quoted line longer than this is shortened in the message: the comment is about a place, not a dump of it. */
const QUOTE_MAX = 200;

const STORAGE_KEY = "pogo-review-comments";

function readStored(): Record<string, ReviewComment[]> {
  try {
    const raw = sessionStorage.getItem(STORAGE_KEY);
    const parsed = raw ? JSON.parse(raw) : null;
    if (!parsed || typeof parsed !== "object") return {};
    const out: Record<string, ReviewComment[]> = {};
    for (const [sid, list] of Object.entries(parsed)) {
      if (!Array.isArray(list)) continue;
      const kept = list.filter(isComment);
      if (kept.length) out[sid] = kept.slice(0, COMMENTS_MAX);
    }
    return out;
  } catch {
    return {};
  }
}

function isComment(value: unknown): value is ReviewComment {
  const c = value as ReviewComment | null;
  return !!c && (c.turnId === undefined || typeof c.turnId === "string") && typeof c.id === "string" && typeof c.path === "string" && (c.side === "new" || c.side === "old") &&
    Number.isInteger(c.line) && typeof c.text === "string" && typeof c.body === "string" && !!c.body.trim();
}

const store = reactive(new Map<string, ReviewComment[]>(Object.entries(readStored())));

function persist() {
  try {
    const out: Record<string, ReviewComment[]> = {};
    for (const [sid, list] of store) if (list.length) out[sid] = list;
    if (Object.keys(out).length) sessionStorage.setItem(STORAGE_KEY, JSON.stringify(out));
    else sessionStorage.removeItem(STORAGE_KEY);
  } catch {
    // A private window or a full store: they stay on the page until it closes.
  }
}

let seq = 0;
function newId(): string {
  seq += 1;
  return `rc-${Date.now().toString(36)}-${seq}`;
}

/** The comments waiting in a conversation, in the order they were written. */
export function reviewComments(sessionId: string | null | undefined): readonly ReviewComment[] {
  return (sessionId && store.get(sessionId)) || [];
}

/** Adds one; null when the text is blank or the conversation already holds as many as one message should. */
export function addReviewComment(sessionId: string, anchor: ReviewAnchor, body: string): ReviewComment | null {
  const text = body.trim().slice(0, COMMENT_MAX);
  if (!text) return null;
  const list = store.get(sessionId) ?? [];
  if (list.length >= COMMENTS_MAX) return null;
  const comment: ReviewComment = { ...anchor, id: newId(), path: normalPath(anchor.path), body: text };
  store.set(sessionId, [...list, comment]);
  persist();
  return comment;
}

/** Rewrites one; a blank text removes it, as clearing the box and saving would mean. */
export function updateReviewComment(sessionId: string, id: string, body: string) {
  const text = body.trim().slice(0, COMMENT_MAX);
  if (!text) return removeReviewComment(sessionId, id);
  const list = store.get(sessionId);
  if (!list) return;
  store.set(sessionId, list.map((c) => (c.id === id ? { ...c, body: text } : c)));
  persist();
}

export function removeReviewComment(sessionId: string, id: string) {
  const list = store.get(sessionId);
  if (!list) return;
  const kept = list.filter((c) => c.id !== id);
  if (kept.length) store.set(sessionId, kept);
  else store.delete(sessionId);
  persist();
}

export function clearReviewComments(sessionId: string) {
  if (!store.delete(sessionId)) return;
  persist();
}

// A turn card and the file panel can show the same draft at the same time.
export const sendingReview = reactive(new Set<string>());

/** Clear exactly the versions the user sent or confirmed discarding. */
export function removeReviewedDrafts(sessionId: string, drafts: readonly ReviewComment[]) {
  const selected = new Set(drafts);
  const list = store.get(sessionId);
  if (!list) return;
  const kept = list.filter(c => !selected.has(c));
  if (kept.length) store.set(sessionId, kept);
  else store.delete(sessionId);
  persist();
}

/** The words the message is made of, in the interface's language. */
export interface ReviewMessageWords {
  /** The first line: what the message asks for. */
  head: (n: number) => string;
  /** Where a comment is: the file and the line ("src/a.ts 第 12 行"), or the removed line. */
  at: (c: ReviewComment) => string;
  /** An empty line, quoted. */
  emptyLine: string;
}

/**
 * The comments as one message: a line saying what is asked, then each comment
 * numbered — where it is, the line it is on (quoted), and what was said. By
 * file in the order the files were first commented on, and down each file by
 * line, the order someone reading the change would meet them.
 */
export function reviewMessage(comments: readonly ReviewComment[], words: ReviewMessageWords): string {
  const files: string[] = [];
  for (const c of comments) if (!files.includes(c.path)) files.push(c.path);
  const ordered = files.flatMap((path) =>
    comments.filter((c) => c.path === path).sort((a, b) => a.line - b.line || (a.side === b.side ? 0 : a.side === "old" ? -1 : 1)),
  );
  const items = ordered.map((c, index) => {
    const quote = c.text.trim() ? `> ${shorten(c.text.replace(/\s+$/, ""))}` : `> ${words.emptyLine}`;
    const body = c.body.split("\n").map((line) => `   ${line}`.trimEnd()).join("\n");
    return `${index + 1}. ${words.at(c)}\n   ${quote}\n${body}`;
  });
  return [words.head(ordered.length), ...items].join("\n\n");
}

function shorten(text: string): string {
  return text.length > QUOTE_MAX ? `${text.slice(0, QUOTE_MAX)}…` : text;
}

/** What the page lets the right panel do with comments. Absent (a shared page, a test), no line offers one. */
export interface ReviewActions {
  /** A conversation of one's own on screen: not a room, not someone else's page. */
  canComment: ComputedRef<boolean>;
  /** Sends the text into the conversation as one message of the user's; false when it did not go. */
  submit(sessionId: string, text: string): Promise<boolean>;
}

export const reviewActionsKey: InjectionKey<ReviewActions> = Symbol("reviewActions");
