import { gt } from "@/i18n";
import { resolveToolIdentity, type ToolIdentityCatalog } from "./toolIdentity";
import { incomingWorkItemArgs } from "./argsPreview";
import type { Live } from "@/api/types";

// Vue-free, like the other projections: one line saying what the run is doing
// right now, unit tested without a component.

/**
 * liveActivity is the text of the live status line — "正在读取 report.md" next
 * to the breathing dot and the clock (LiveWorkHeader).
 *
 * The order is a priority list, not a sequence: a confirmation outranks the
 * tool it is waiting on, because the run is blocked on the person, not on the
 * call. A tool reads the way its row in the work log does — the verb and what
 * it is acting on, said as it happens ("正在读取 report.md", board 02) — so the
 * line and the list it summarises use one vocabulary; it used to say "正在执行"
 * for everything, a file read included. A tool with no such form keeps its name.
 * Plain states come last and are allowed to be vague, because by the time
 * nothing else is on screen, vague is the truth.
 */
export function liveActivity(live: Live, waitingFor = "", catalog?: ToolIdentityCatalog): string {
  // In a group conversation another member may be the one who decides; the
  // line then names them instead of addressing the viewer.
  if (live.pending_gates.length > 0) return waitingFor || gt("workLog.live.awaitingApproval");
  // A question that holds the run up is the same kind of wait. One asked in
  // passing (async) does not stop the work, so the line stays with the step.
  // A plan waits for a decision, a question for a choice.
  if (live.pending_user_inputs.some(request => !request.async && request.plan)) return waitingFor || gt("workLog.live.awaitingPlan");
  if (live.pending_user_inputs.some(request => !request.async && request.source?.kind === "dsh")) return waitingFor || gt("mcpElicit.dshAwaiting");
  // An MCP server asking during a call: a form to fill in, or a link to open.
  const asked = live.pending_user_inputs.find(request => !request.async && request.source?.kind === "mcp");
  if (asked) return waitingFor || gt(asked.source!.mode === "url" ? "mcpElicit.awaitingLink" : "mcpElicit.awaitingForm");
  if (live.pending_user_inputs.some(request => !request.async)) return waitingFor || gt("workLog.live.awaitingAnswer");

  const tool = live.pending_tools[live.pending_tools.length - 1];
  if (tool) {
    const identity = resolveToolIdentity(tool.name, tool.args, undefined, catalog);
    // One line: a command or a path that runs on is cut by the row's ellipsis,
    // a multi-line one is flattened first.
    return [identity.doing ?? identity.verb ?? identity.name, identity.target?.replace(/\s+/g, " ").trim()].filter(Boolean).join(" ");
  }

  const incoming = live.incoming?.[live.incoming.length - 1];
  if (incoming) {
    return incoming.name
      ? gt("workLog.live.preparing", { name: resolveToolIdentity(incoming.name, incomingWorkItemArgs(incoming), undefined, catalog).name })
      : gt("workLog.live.drafting");
  }

  // Thinking remains accumulated after prose begins; output is the newer
  // observable phase rather than a reason to keep displaying "thinking".
  if ((live.text ?? "") !== "") return gt("workLog.live.answering");
  if ((live.thinking ?? "") !== "") return gt("workLog.live.thinking");
  return gt("workLog.live.waiting");
}
