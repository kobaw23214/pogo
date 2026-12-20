import { reactive } from "vue";
import { failureDetails, failureText } from "@/api/webServiceErrors";
import { randomUUID } from "@/utils/uuid";

/**
 * Opening a standing service's working copy in the conversation's workspace, the one way the Files
 * tab's button and the service's 更多 both take (ui-details 57, 66), with one answer to it. Where the
 * server says there is more to choose — several copies, or one that is shared — that is kept per
 * conversation and service, so the Files tab shows it and offers the folders whichever of the two asked.
 */
export interface Opening { busy: boolean; problem: string; choices: string[] }
interface Kept extends Opening { operation: string; target: string }

/** What the page that asks gives: where it is, whether it may, the order itself and its words. */
export interface WorkspaceOpener {
  sessionId: () => string | null | undefined;
  can: () => boolean;
  open: (unit: string, operation: string, folder?: string) => Promise<unknown>;
  say: (key: string) => string;
}

const IDLE: Opening = Object.freeze({ busy: false, problem: "", choices: [] });
const kept = reactive(new Map<string, Kept>());
const keyOf = (session: string, unit: string) => `${session}\n${unit}`;

/** How opening it stands in this conversation. */
export function openingOf(session: string | null | undefined, unit: string): Opening {
  return kept.get(keyOf(session ?? "", unit)) ?? IDLE;
}

/** Opens its working copy, in `folder` where one was chosen; true when it was opened. */
export async function openInWorkspace(opener: WorkspaceOpener, unit: string, folder?: string): Promise<boolean> {
  const session = opener.sessionId() ?? "";
  if (!session || !opener.can()) return false;
  const key = keyOf(session, unit);
  if (!kept.has(key)) kept.set(key, { busy: false, problem: "", choices: [], operation: "", target: "" });
  const state = kept.get(key)!;
  if (state.busy) return false;
  // Asked again for the same folder, it is the same order: the server carries it out once.
  if (!state.operation || state.target !== (folder ?? "")) { state.operation = randomUUID(); state.target = folder ?? ""; }
  state.busy = true; state.problem = "";
  try {
    await opener.open(unit, state.operation, folder);
    state.operation = ""; state.choices = [];
    return true;
  } catch (cause) {
    const details = failureDetails(cause);
    state.problem = details.reason === "multiple-copies" ? opener.say("workspace.chooseCopy")
      : details.reason === "shared-copy" ? opener.say("workspace.existingCopy")
        : details.reason === "base-unavailable" ? opener.say("workspace.baseMissing")
          : failureText(cause);
    const paths = details.reason === "shared-copy" ? [details.project_root] : details.project_roots;
    state.choices = Array.isArray(paths) ? paths.filter((path): path is string => typeof path === "string") : [];
    return false;
  } finally {
    state.busy = false;
  }
}
