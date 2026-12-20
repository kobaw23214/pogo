import type { InjectionKey } from "vue";
import type { ShellJobRecord } from "@/api/types";
import { shellJobActive } from "./shellTasks";

/** Current-session background commands ordered by recency within each state group. */
export function panelCommands(records: Record<string, ShellJobRecord>): ShellJobRecord[] {
  return Object.values(records)
    .filter(task => task.background)
    .sort((a, b) => Number(shellJobActive(b.status)) - Number(shellJobActive(a.status)) ||
      b.started_at - a.started_at || a.task_id.localeCompare(b.task_id));
}

/** Open the conversation’s Bash panel, optionally focused on a specific job. */
export const openTaskCommandsKey: InjectionKey<(taskId?: string) => boolean> = Symbol("openTaskCommands");
