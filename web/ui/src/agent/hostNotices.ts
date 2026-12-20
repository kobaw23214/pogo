// What the host writes into a conversation for the model — a background
// command reaching its end, a late answer to an optional question — read back
// as one line a person can take in.
//
// These are user-role messages wearing an envelope (web/background.go's
// "<task-notification>"), and their words are the model's: "[SYSTEM
// NOTIFICATION - NOT USER INPUT] A managed background Bash command reached a
// terminal state. Use this observation to…", the task's id, the host's
// absolute path. Nothing here changes what the model is sent or what the
// transcript keeps; the page only draws it differently, and keeps the original
// behind "technical details".
import { computed, type ComputedRef } from "vue";
import { gt } from "@/i18n";
import { troubleHeadline } from "@/components/web-services/troubleWords";
import { parseTaskNotification, taskNotificationBody, taskNotificationEnvelopes, type ServiceTrouble, type TaskNotice } from "./timeline";

/** What became of a service, as its note in the conversation says it (ui-details 61). */
export function serviceTroubleWords(trouble: ServiceTrouble): string {
  return troubleHeadline({ event: trouble.event, version: trouble.version, running: trouble.running });
}

export interface HostNoticeLine {
  kind: "shell" | "task" | "work" | "service" | "answer" | "other";
  /** What happened, in the reader's language. */
  what: string;
  /** What it happened to: the command, the task's brief, the answer given. */
  target?: string;
  /** The target is a command, drawn in the code face. */
  code?: boolean;
  /** One short fact after the target: the exit code. */
  meta?: string;
  /** A background command's id, for opening it in the task panel. */
  taskId?: string;
  failed?: boolean;
  /** The original, for "technical details". */
  raw: string;
}

const SHELL_WHAT: Record<string, string> = {
  completed: "hostNotice.shellDone", failed: "hostNotice.shellFailed", cancelled: "hostNotice.shellStopped",
  timed_out: "hostNotice.shellTimedOut", interrupted: "hostNotice.shellInterrupted",
};

/** A command on one line: its first line, and a mark when there is more. */
function oneLine(command: string): string {
  const lines = command.split("\n").map(line => line.trim()).filter(Boolean);
  return lines.length > 1 ? `${lines[0]} …` : lines[0] ?? "";
}

/** The answers of a late reply to an optional question
 * (web/user_input_store.go userInputAnswerText): JSON, not lines. */
function lateAnswers(body: string): string[] | null {
  if (!body.startsWith("{")) return null;
  try {
    const payload = JSON.parse(body) as { kind?: unknown; answers?: unknown };
    if (payload.kind !== "user_input_answer" || !payload.answers || typeof payload.answers !== "object") return null;
    const said: string[] = [];
    for (const value of Object.values(payload.answers as Record<string, unknown>)) {
      for (const one of Array.isArray(value) ? value : []) if (typeof one === "string" && one.trim()) said.push(one.trim());
    }
    return said;
  } catch { return null; }
}

function lineOf(notice: TaskNotice): Omit<HostNoticeLine, "raw"> {
  if (notice.kind === "shell") {
    return {
      kind: "shell", what: gt(SHELL_WHAT[notice.status ?? ""] ?? "hostNotice.shellFailed"), failed: notice.failed,
      ...(notice.id ? { taskId: notice.id } : {}),
      ...(notice.command ? { target: oneLine(notice.command), code: true } : {}),
      ...(typeof notice.exitCode === "number" ? { meta: gt("cite.exitCode", { code: notice.exitCode }) } : {}),
    };
  }
  if (notice.kind === "service" && notice.service) {
    return { kind: "service", what: gt("webServicePanel.trouble.title"), target: `${notice.brief} · ${serviceTroubleWords(notice.service)}`, failed: true };
  }
  if (notice.kind === "work") {
    const what = notice.workStatus === "needs_user" ? "taskNotice.workNeedsUser" : notice.workStatus === "blocked" ? "taskNotice.workBlocked" : "taskNotice.workDone";
    return { kind: "work", what: gt(what), target: notice.brief, failed: notice.failed };
  }
  return { kind: "task", what: gt(notice.failed ? "taskNotice.failed" : "taskNotice.completed"), target: notice.brief, failed: notice.failed };
}

/** Only conversation surfaces that host the Bash panel provide an opener. */
export function taskViewer(open: ((taskId?: string) => boolean) | null): { can: ComputedRef<boolean>; view: (taskId: string) => void } {
  return { can: computed(() => !!open), view: taskId => { open?.(taskId); } };
}

/** One line per notice in a message: the host delivers notices that arrive
 * together as one message. A notice nothing here can read is still a line —
 * "internal notice" — with its text behind the details, never its text itself. */
export function hostNoticeLines(text: string): HostNoticeLine[] {
  return taskNotificationEnvelopes(text).map((raw) => {
    const notice = parseTaskNotification(raw);
    if (notice) return { ...lineOf(notice), raw };
    const said = lateAnswers(taskNotificationBody(raw).trim());
    if (said) return { kind: "answer", what: gt("hostNotice.answered"), ...(said.length ? { target: said.join(" / ") } : {}), raw };
    return { kind: "other", what: gt("hostNotice.other"), raw };
  });
}
