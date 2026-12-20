// Runs that end while the tab is hidden (ui-details 42).
//
// A tab out of sight lets go of its live streams after ten seconds
// (watchTabAway), so the page stops hearing about its runs exactly when a
// system notification is wanted. When the user leaves with notifications on,
// this keeps a list of the conversations that were running and, every fifteen
// seconds, asks the server how they are (GET /api/sessions/runs: memory only,
// one short request, no connection held). A run that stopped to ask is told
// as waiting; one that ended, as done or stopped on an error. When the user is
// back, the page's own streams take over and the list is dropped.
//
// Each event is named the way useRunNotices names it, so the one notifier
// tells it once whichever watcher saw it first.
import type { SessionRunBrief } from "@/api/types";
import { answerGist, approvalText, outcomeOf, runEndNotice, waitingNotice, type Notice } from "./notifications";

/** How often a hidden page asks. */
export const AWAY_POLL_MS = 15_000;

export interface AwayWatchDeps {
  /** The conversations running as far as the page knows. */
  running(): readonly string[];
  /** What the server says about them now. */
  ask(ids: string[], signal: AbortSignal): Promise<Record<string, SessionRunBrief>>;
  agentName(): string;
  title(sessionId: string): string;
  /** What the page saw of a run it watched start: when, and its id. */
  known?(sessionId: string): { startedAt?: number; runId?: string } | undefined;
  push(notice: Notice | null): void;
  /** Whether anything would be sent: notifications on, for ends or waits. */
  wanted(): boolean;
  now(): number;
  later(run: () => void, ms: number): unknown;
  cancel(handle: unknown): void;
}

export function createAwayWatch(deps: AwayWatchDeps) {
  /** Watched conversations: when their run started if known, and its id once seen. */
  const watched = new Map<string, { since?: number; runId?: string }>();
  let away = false;
  let timer: unknown;
  let asking: AbortController | null = null;

  function schedule() {
    if (timer === undefined && away && watched.size) timer = deps.later(tick, AWAY_POLL_MS);
  }

  /** The tab went out of sight. */
  function leave() {
    if (away) return;
    away = true;
    if (!deps.wanted()) return;
    for (const sid of deps.running()) {
      const seen = deps.known?.(sid);
      watched.set(sid, { since: seen?.startedAt, runId: seen?.runId });
    }
    schedule();
  }

  /** In sight again: the page's own streams take over. */
  function back() {
    away = false;
    if (timer !== undefined) deps.cancel(timer);
    timer = undefined;
    asking?.abort();
    asking = null;
    watched.clear();
  }

  async function tick() {
    timer = undefined;
    if (!away || !watched.size || !deps.wanted()) return;
    const ids = [...watched.keys()];
    const controller = new AbortController();
    asking = controller;
    let runs: Record<string, SessionRunBrief>;
    try {
      runs = await deps.ask(ids, controller.signal);
    } catch {
      if (asking === controller) asking = null;
      schedule(); // a failed poll is tried again on the next beat
      return;
    }
    if (asking !== controller || !away) return; // back while asking
    asking = null;
    const agentName = deps.agentName();
    for (const sid of ids) {
      const seen = watched.get(sid);
      const brief = runs[sid];
      if (!seen) continue;
      if (!brief) { watched.delete(sid); continue; } // not loaded any more, or not this account's
      const title = deps.title(sid);
      for (const gate of brief.gates ?? []) {
        deps.push(waitingNotice({ sessionId: sid, agentName, id: gate.gate_id, kind: "approval", detail: approvalText(gate.tool, gate.subject), title }, false));
      }
      for (const question of brief.questions ?? []) {
        deps.push(waitingNotice({ sessionId: sid, agentName, id: question.request_id, kind: "question", detail: question.question, title }, false));
      }
      if (brief.active) {
        if (brief.run_id) seen.runId = brief.run_id;
        continue;
      }
      watched.delete(sid);
      const outcome = outcomeOf(brief.end_reason, brief.error);
      if (outcome === "waiting") continue; // told above, as what it waits for
      // The server's own measure of the run when it has one: this page learns
      // of the end up to a beat late, and may never have seen the start.
      const endedAt = deps.now();
      deps.push(runEndNotice({
        sessionId: sid,
        agentName,
        title,
        startedAt: brief.took_ms && brief.took_ms > 0 ? endedAt - brief.took_ms : seen.since,
        endedAt,
        outcome,
        detail: outcome === "failed" ? brief.error : answerGist(brief.answer),
        runId: seen.runId,
      }, false));
    }
    schedule();
  }

  return { leave, back, dispose: back, watching: () => [...watched.keys()] };
}
