// Messages the assistant delivers into a session on the user's behalf
// (docs/assistant-mode-p0.md): a work item's brief (inbox id brief-wN) and its
// follow-ups (followup-wN-k). The server marks them by inbox id, so the
// session view can sign them; their text is written for the model, so the view
// shows it without the notes meant for the model.

import type { Block } from "@/api/types";

export type FollowupKind = "addition" | "revision" | "retraction" | "question";
export type BriefSectionKey = "objective" | "criteria" | "context" | "constraints";

export interface BriefSection {
  /** A known heading, or null for one the view shows as written. */
  key: BriefSectionKey | null;
  heading: string;
  body: string;
}

export interface DelegatedMessage {
  kind: "brief" | "followup";
  workId: string;
  /** The task's name (brief only). */
  title: string;
  followup: FollowupKind | null;
  sections: BriefSection[];
  /** A follow-up's message, or brief text outside any section. */
  body: string;
}

// wN: assistant mode's items; sN: the account assistant's (web/super_assistant_work.go).
const BRIEF_ID = /^brief-([ws]\d{1,6})$/;
const FOLLOWUP_ID = /^followup-([ws]\d{1,6})-\d{1,6}$/;
const HEADINGS: Record<string, BriefSectionKey> = { 目标: "objective", 完成标准: "criteria", 相关上下文: "context", 上下文: "context", 约束: "constraints" };
const FOLLOWUP_LABELS: Record<string, FollowupKind> = { 补充要求: "addition", 修改已有要求: "revision", 撤回某项要求: "retraction", 提问: "question" };
// Model-facing lines: where the task came from (current and P1.1 wording).
const ORIGIN_NOTE = /^（助理转来的任务[^）]*）$/;
const OLD_ORIGIN_NOTE = /^这是协调助手交给你的一项工作/;
const OLD_TITLE = /^#\s*工作项\s*w\d{1,6}\s*[：:]\s*/;
const FOLLOWUP_HEAD = /^【(?:助理|协调助手)转来的(?:追问：)?([^】]+)】\s*/;
// The reminders appended to a follow-up, also model-facing.
const FOLLOWUP_TAIL = /\n+(?:这改变了任务要求。|回答后照常调用 work_report)[\s\S]*$/;

export function delegatedMessage(inboxId: string | undefined, text: string): DelegatedMessage | null {
  if (!inboxId) return null;
  const brief = BRIEF_ID.exec(inboxId);
  if (brief) return parseBrief(brief[1], text);
  const followup = FOLLOWUP_ID.exec(inboxId);
  if (followup) return parseFollowup(followup[1], text);
  return null;
}

const cache = new Map<string, DelegatedMessage | null>();

/** delegatedMessage, remembered: the chat view asks on every render. */
export function delegatedMessageCached(inboxId: string | undefined, text: string): DelegatedMessage | null {
  if (!inboxId) return null;
  const key = `${inboxId}\u0000${text}`;
  if (cache.has(key)) return cache.get(key)!;
  const parsed = delegatedMessage(inboxId, text);
  if (cache.size >= 200) cache.delete(cache.keys().next().value!);
  cache.set(key, parsed);
  return parsed;
}

function parseBrief(workId: string, text: string): DelegatedMessage {
  let title = "";
  const sections: BriefSection[] = [];
  const loose: string[] = [];
  let section: BriefSection | null = null;
  for (const raw of text.replace(/\r\n/g, "\n").split("\n")) {
    const line = raw.trimEnd();
    const heading = /^##\s+(.+)$/.exec(line.trim());
    if (heading) {
      const name = heading[1].trim();
      section = { key: HEADINGS[name] ?? null, heading: name, body: "" };
      sections.push(section);
      continue;
    }
    if (section) {
      section.body += `${section.body ? "\n" : ""}${line}`;
      continue;
    }
    const plain = line.trim();
    if (!plain || ORIGIN_NOTE.test(plain) || OLD_ORIGIN_NOTE.test(plain)) continue;
    if (!title) {
      title = plain.replace(OLD_TITLE, "").replace(/^#\s+/, "");
      continue;
    }
    loose.push(line);
  }
  return {
    kind: "brief", workId, title, followup: null,
    sections: sections.map(s => ({ ...s, body: s.body.trim() })).filter(s => s.body),
    body: loose.join("\n").trim(),
  };
}

function parseFollowup(workId: string, text: string): DelegatedMessage {
  const trimmed = text.trim();
  const head = FOLLOWUP_HEAD.exec(trimmed);
  if (!head) return { kind: "followup", workId, title: "", followup: null, sections: [], body: trimmed };
  return {
    kind: "followup", workId, title: "", followup: FOLLOWUP_LABELS[head[1].trim()] ?? null, sections: [],
    body: trimmed.slice(head[0].length).replace(FOLLOWUP_TAIL, "").trim(),
  };
}

// A hand-off can carry the references the user attached (shortcuts, files,
// Skills, page elements, Office selections) after its text, with host notes
// about them (web/assistant_refs.go). The line introducing them is left out;
// a note on what could not come is shown.
const REFS_INTRO = /^（下面是用户随这件事附上的引用，原样转给你。）$/;
const REFS_DROPPED = /^（(用户还附了.+，这个会话用不了，没有带过来。|用户附的引用没能带过来。)）$/;

export function handoffNotes(text: string): { text: string; notes: string[] } {
  const notes: string[] = [];
  const kept = text.replace(/\r\n/g, "\n").split("\n").filter(line => {
    const plain = line.trim();
    if (REFS_INTRO.test(plain)) return false;
    const dropped = REFS_DROPPED.exec(plain);
    if (dropped) {
      notes.push(dropped[1]);
      return false;
    }
    return true;
  });
  return { text: kept.join("\n").trim(), notes };
}

const isReference = (block: Block) => block.type === "file" || block.type === "image" ||
  (block.type === "text" && !!(block.input_shortcut || block.input_skill || block.input_mcp || block.input_office || block.input_element));

export interface DelegatedView {
  message: DelegatedMessage;
  /** The references that came with it, as the message blocks show them. */
  references: Block[];
  /** What could not come, in the host's words. */
  notes: string[];
}

/** A message the assistant delivered, as the session shows it: the brief or
 * follow-up, the references the user attached that came with it, and what
 * could not come. Null for any other message. */
export function delegatedView(user: { inboxId?: string; text: string; orderedContent?: Block[] }): DelegatedView | null {
  if (!user.inboxId) return null;
  let text = user.text;
  let references: Block[] = [];
  const blocks = user.orderedContent;
  if (blocks?.length) {
    const first = blocks.findIndex(isReference);
    const head = first < 0 ? blocks : blocks.slice(0, first);
    text = head.map(block => block.type === "text" ? block.text : "").join("");
    references = first < 0 ? [] : blocks.slice(first);
  }
  const clean = handoffNotes(text);
  const message = delegatedMessageCached(user.inboxId, clean.text);
  return message ? { message, references, notes: clean.notes } : null;
}
