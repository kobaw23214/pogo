import type { Block, InboxItem, Message, MessageInputPart } from "@/api/types";
import { randomUUID } from "@/utils/uuid";
import { blocksComposerParts, inputPartsBlocks, composerInputParts } from "./orderedInput";
import { composerOrderedText, type ComposerPart } from "./composerParts";
import { messageAttachmentIds } from "./attachmentRefs";

export function inboxMessageBlocks(item: InboxItem): Block[] {
  return item.parts ? inputPartsBlocks(item.parts) : [{ type: "text", text: item.text }];
}

/** Queue edits must retain both file placement and the sender's image mode. */
export function inboxDraftParts(item: InboxItem): ComposerPart[] {
  const parts = blocksComposerParts(inboxMessageBlocks(item));
  const files = item.parts?.filter((part) => part.type === "file") ?? [];
  let fileIndex = 0;
  return parts.map((part) => {
    if (part.type !== "file") return part;
    const file = files[fileIndex++];
    return { ...part, asFile: file?.as_file };
  });
}

export function inboxDraftSubmission(parts: readonly ComposerPart[], original?: InboxItem): { text: string; parts: MessageInputPart[] } {
  const ids = original ? messageAttachmentIds(inboxMessageBlocks(original)) : undefined;
  return {
    text: composerOrderedText(parts, () => ""),
    parts: composerInputParts(parts, key => {
      const part = parts.find(value => value.type === "file" && value.key === key);
      if (!part || part.type !== "file" || !part.path || part.status === "uploading" || part.status === "error") throw new Error("File is not ready");
      const id = ids?.get(part.path);
      return [id ? { path: part.path, attachment_id: id } : part.path];
    }),
  };
}


/** HTTP acknowledgements and SSE updates can arrive in either order. */
export function mergeInboxItem(items: readonly InboxItem[], incoming: InboxItem): InboxItem[] {
  const existing = items.find(item => item.id === incoming.id);
  if (existing && existing.revision >= incoming.revision) return [...items];
  return [...items.filter(item => item.id !== incoming.id), incoming]
    .sort((a, b) => a.created_at - b.created_at || a.id.localeCompare(b.id));
}

export function pendingInboxItems(items: readonly InboxItem[]): InboxItem[] {
  return items.filter(item => item.status === "queued" || item.status === "steering");
}

/**
 * The items the list above the box has to show: not the ones the conversation
 * already shows, as a question on its way (the page's own bubble, which carries
 * the inbox id it went out under) or as the server's copy, before the item says
 * it was delivered. An idle conversation starts a sent message at once, and the
 * server says queued and steering a checkpoint before the message itself:
 * the list showed it for that moment beside the question.
 */
export function queueOutsideConversation(items: InboxItem[], ...conversation: readonly (readonly Pick<Message, "inbox_id">[])[]): InboxItem[] {
  // Nothing waiting, nothing to leave out: the conversation is not read at all.
  if (!items.some(item => item.status === "queued" || item.status === "steering")) return items;
  const shown = new Set<string>();
  for (const messages of conversation) for (const message of messages) if (message.inbox_id) shown.add(message.inbox_id);
  return items.some(item => shown.has(item.id)) ? items.filter(item => !shown.has(item.id)) : items;
}

/**
 * The bubbles a read-only view of a session drew for what was sent from it
 * (the assistant window's peek), less the ones the conversation already shows:
 * the session's own copy says the inbox id the bubble went out under.
 */
export function bubblesNotYetShown<T extends Pick<Message, "inbox_id">>(bubbles: readonly T[], shown: readonly Pick<Message, "inbox_id">[]): T[] {
  if (!bubbles.length) return [];
  const ids = new Set<string>();
  for (const message of shown) if (message.inbox_id) ids.add(message.inbox_id);
  return bubbles.filter(bubble => !bubble.inbox_id || !ids.has(bubble.inbox_id));
}

export function inboxId(): string {
  return `inbox-${randomUUID()}`;
}

/** Local transport receipts survive chat switches, without mixing their drafts. */
export function createInboxDraftLedger(nextId: () => string = inboxId) {
  const sends = new Map<string, string>();
  const withdrawals = new Map<string, InboxItem>();
  const restoredMessages = (session: string, items: readonly InboxItem[]): InboxItem[] => {
    const restored: InboxItem[] = [];
    for (const item of items) {
      const k = key(session, item.id), pending = withdrawals.get(k);
      if (!pending) continue;
      if (item.status === "withdrawn") { restored.push(pending); withdrawals.delete(k); }
      else if (item.status === "delivered") withdrawals.delete(k);
    }
    return restored;
  };
  const key = (session: string, value: string) => JSON.stringify([session, value]);
  return {
    submission(session: string, signature: string): string {
      const k = key(session, signature);
      let id = sends.get(k);
      if (!id) { id = nextId(); sends.set(k, id); }
      return id;
    },
    acknowledge(session: string, signature: string, id: string): void {
      const k = key(session, signature);
      if (sends.get(k) === id) sends.delete(k);
    },
    withdrawing(session: string, item: InboxItem): void {
      withdrawals.set(key(session, item.id), { ...item, ...(item.parts ? { parts: JSON.parse(JSON.stringify(item.parts)) } : {}) });
    },
    restoredMessages,
    restoredDrafts(session: string, items: readonly InboxItem[]): string[] {
      return restoredMessages(session, items).map((item) => item.text);
    },
  };
}
