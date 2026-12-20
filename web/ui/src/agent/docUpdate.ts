// Keeping a document current (docs/work-report.md, phase seven): a scheduled
// task of an Agent that updates one document of its workspace. The task's
// prompt opens with the line the server reads back (web/schedule_doc_update.go):
// the run writes the updated document to its draft, and the host puts it in
// unless a person changed the document while the run worked on it.
//
// The prompt's own words are the host's, in Chinese like the other words the
// host writes into a conversation; the person's request follows them as they
// wrote it.

import type { ScheduleJobCreate } from "@/api/types";
import { newScheduleTiming, timingPayload } from "./schedulePresentation";

/** The prompt's first line names the document after this; the server reads it back. */
export const DOC_UPDATE_MARKER = "定期更新文档：";
/** Where a run writes the updated document, before the host puts it in. */
export const DOC_UPDATE_DIR = ".pogo/doc-updates";
/** Documents written whole as text: an Office file is not one of them yet. */
export const DOC_UPDATE_EXTENSIONS: readonly string[] = [".md", ".markdown", ".txt", ".html", ".htm", ".csv", ".json", ".yaml", ".yml", ".xml"];

/**
 * The document's path as the task names it, or null when it is not one:
 * relative to the Agent's workspace, written with "/", not leaving the
 * workspace or going into its .pogo folder, and a text document.
 */
export function docUpdatePath(raw: string): string | null {
  const path = raw.trim().replace(/^\.\//, "");
  // eslint-disable-next-line no-control-regex
  if (!path || path.length > 300 || path.includes("\\") || path.startsWith("/") || /[\u0000-\u001f]/.test(path)) return null;
  const parts = path.split("/");
  if (parts.some((part) => part === "" || part === "." || part === "..") || parts[0] === ".pogo") return null;
  const dot = path.lastIndexOf(".");
  // A name before the extension: ".md" alone is a hidden file, not a document.
  if (dot <= path.lastIndexOf("/") + 1 || !DOC_UPDATE_EXTENSIONS.includes(path.slice(dot).toLowerCase())) return null;
  return path;
}

/** The task's prompt: the host's line and words, then the person's request. */
export function docUpdatePrompt(path: string, request: string): string {
  const draft = `${DOC_UPDATE_DIR}/${path}`;
  return [
    `${DOC_UPDATE_MARKER}${path}`,
    `（先读 ${path} 现在的内容，按下面的要求写出更新后的完整文档，写到 ${draft}；不要改 ${path} 本身。这一轮结束后，${path} 在这一轮里没被人改过，就用新的替换它；被人改过，就把新的放在它旁边，留给人看。）`,
    "更新要求：",
    request.trim(),
  ].join("\n");
}

export type DocUpdateFrequency = "daily" | "weekdays" | "weekly";
export type DocUpdateExpiry = "30" | "90" | "never";

export interface DocUpdateChoice {
  path: string;
  request: string;
  frequency: DocUpdateFrequency;
  /** 0 is Sunday, as cron has it; weekly only. */
  weekday: number;
  /** HH:MM, 24-hour. */
  time: string;
  expiry: DocUpdateExpiry;
  timezone: string;
}

/** What the dialog starts as: every Monday at nine, for 90 days. */
export function defaultDocUpdate(timezone: string): DocUpdateChoice {
  return { path: "", request: "", frequency: "weekly", weekday: 1, time: "09:00", expiry: "90", timezone };
}

type Translate = (key: string, values?: Record<string, unknown>) => string;

/** "每周一 09:00", in the schedule dialog's own words. */
export function describeDocUpdateTiming(choice: Pick<DocUpdateChoice, "frequency" | "weekday" | "time">, t: Translate): string {
  if (choice.frequency === "daily") return t("scheduleDialog.dailyAt", { time: choice.time });
  if (choice.frequency === "weekdays") return t("scheduleDialog.weekdaysAt", { time: choice.time });
  return t("scheduleDialog.weeklyDays", { days: t(`scheduleDialog.dow${choice.weekday}`), time: choice.time });
}

/**
 * The task the choice makes: a new conversation of the Agent each time, at
 * the time chosen, through the same request and checks as any other task.
 * Throws the key of what is missing.
 */
export function docUpdateBody(choice: DocUpdateChoice, target: { agentId: string; sessionId: string }, t: Translate, now = new Date()): ScheduleJobCreate {
  const path = docUpdatePath(choice.path);
  if (!path) throw new Error("tasks.docUpdatePathInvalid");
  if (!choice.request.trim()) throw new Error("tasks.docUpdateRequestMissing");
  const timing = { ...newScheduleTiming(), frequency: choice.frequency, time: choice.time, weekdays: [choice.weekday], timezone: choice.timezone };
  const when = timingPayload(timing, choice.timezone);
  return {
    agent_id: target.agentId,
    source_session_id: target.sessionId,
    continue_session: false,
    title: t("tasks.docUpdateTaskTitle", { name: path.slice(path.lastIndexOf("/") + 1), when: describeDocUpdateTiming(choice, t) }),
    prompt: docUpdatePrompt(path, choice.request),
    ...when,
    expires_at: choice.expiry === "never" ? "" : new Date(now.getTime() + Number(choice.expiry) * 86_400_000).toISOString(),
  };
}
