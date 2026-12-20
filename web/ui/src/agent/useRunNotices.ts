// The conversation on screen, for notifications (ui-details 42). While the
// page is not in front, it tells the user when a run that took a while has
// ended, when one stopped on an error, and when the Agent waits for a
// confirmation or an answer — from the conversation's live stream. A hidden
// tab lets go of that stream after ten seconds; from then on awayWatch.ts asks
// the server instead, naming each event the same way, so nothing is told twice.
//
// It also asks the one question: after the first run that took more than
// thirty seconds and ended while the user was elsewhere, it offers — under
// the answer, once they are back — to tell them next time.
//
// It only reads: the run's state, its end reason and error, the pending cards.
// What is said and whether it is sent is decided in notifications.ts.
import { getCurrentScope, onScopeDispose, watch } from "vue";
import {
  answerGist, approvalText, gateSubject, markOffered, notifier, notifyOffer, onNotificationOpen, outcomeOf, pageInFront,
  runEndNotice, shouldOffer, waitingNotice,
} from "./notifications";
import { swapNotice } from "./webServiceSteps";
import { askNotice } from "./webServiceAsks";

export interface RunNoticeSource {
  /** The conversation on screen; null on a draft. */
  sessionId: () => string | null | undefined;
  /** True while the page swaps one conversation for another. */
  switching: () => boolean;
  active: () => boolean;
  /** The run in flight, to name its end the way awayWatch does. */
  runId?: () => string | undefined;
  endReason: () => string | undefined;
  error: () => string | null | undefined;
  agentName: () => string;
  title: () => string;
  /** The last answer, for the body of "已完成". */
  lastAnswer?: () => string | undefined;
  /**
   * How long the run that just ended took by the conversation's own clock,
   * when it can be told. A page that was hidden only hears of the end when it
   * is shown again, so its own clock would count the time it was away.
   */
  took?: () => number | undefined;
  approvals: () => readonly { id: string; tool?: string; args?: unknown }[];
  questions: () => readonly { id: string; detail?: string }[];
  /** Opens a conversation, for a click on its notification. */
  open?: (sessionId: string, service?: string) => void;
}

export function useRunNotices(source: RunNoticeSource, clock: () => number = Date.now) {
  let session: string | null = null;
  /** When the run on screen started, as far as this page knows; null when none is running. */
  let startedAt: number | null = null;
  let runId: string | undefined;
  /** The page was out of sight at some point while this run went. */
  let awayDuringRun = false;
  let pendingOffer: { sessionId: string; tookMs: number } | null = null;
  const seenWaits = new Set<string>();

  // Asked when the user is looking, never while they are gone.
  function offerNow() {
    if (!pendingOffer || !pageInFront()) return;
    notifyOffer.value = pendingOffer;
    pendingOffer = null;
    markOffered();
  }
  const onPresence = () => {
    if (!pageInFront()) {
      if (startedAt !== null) awayDuringRun = true;
      return;
    }
    offerNow();
  };
  if (typeof document !== "undefined") document.addEventListener("visibilitychange", onPresence);
  if (typeof window !== "undefined") {
    window.addEventListener("focus", onPresence);
    window.addEventListener("blur", onPresence);
  }

  // A conversation newly on screen starts from what it already shows: nothing
  // that was waiting before the page saw it is news.
  function adopt(sid: string | null) {
    session = sid;
    const active = source.active();
    startedAt = active ? clock() : null;
    runId = active ? source.runId?.() : undefined;
    awayDuringRun = active && !pageInFront();
    seenWaits.clear();
    for (const wait of [...source.approvals(), ...source.questions()]) seenWaits.add(wait.id);
  }
  adopt(source.sessionId() ?? null);

  const onScreen = () => {
    const sid = source.sessionId() ?? null;
    return !source.switching() && sid === session && sid ? sid : null;
  };

  watch(() => [source.sessionId() ?? null, source.switching()] as const, ([sid, switching]) => {
    if (!switching && sid !== session) adopt(sid);
  });

  watch(() => source.runId?.(), (id) => {
    if (id && startedAt !== null) runId = id;
  });

  watch(() => source.active(), (active, was) => {
    const sid = onScreen();
    if (!sid) return;
    if (active && !was) {
      startedAt = clock();
      runId = source.runId?.();
      awayDuringRun = !pageInFront();
      return;
    }
    if (active || !was || startedAt === null) return;
    const outcome = outcomeOf(source.endReason(), source.error());
    const endedAt = clock(), measured = source.took?.(), id = runId;
    const tookMs = measured !== undefined && measured > 0 ? measured : endedAt - startedAt;
    const missed = awayDuringRun || !pageInFront();
    startedAt = null;
    runId = undefined;
    awayDuringRun = false;
    if (outcome === "waiting") return;
    notifier.push(runEndNotice({
      sessionId: sid,
      agentName: source.agentName(),
      title: source.title(),
      startedAt: endedAt - tookMs,
      endedAt,
      outcome,
      detail: outcome === "failed" ? source.error() ?? undefined : answerGist(source.lastAnswer?.()),
      runId: id,
    }, pageInFront()));
    if (outcome === "done" && shouldOffer({ tookMs, endedHidden: missed })) {
      pendingOffer = { sessionId: sid, tookMs };
      offerNow();
    }
  });

  watch(() => [...source.approvals().map((w) => `a:${w.id}`), ...source.questions().map((w) => `q:${w.id}`)].join(","), () => {
    const sid = onScreen();
    if (!sid) return;
    const inFront = pageInFront();
    const agentName = source.agentName(), title = source.title();
    for (const wait of source.approvals()) {
      if (seenWaits.has(wait.id)) continue;
      seenWaits.add(wait.id);
      notifier.push(waitingNotice({ sessionId: sid, agentName, id: wait.id, kind: "approval", detail: swapNotice(wait.tool, wait.args) ?? askNotice(wait.tool, wait.args) ?? approvalText(wait.tool ?? "", gateSubject(wait.args)), title }, inFront));
    }
    for (const wait of source.questions()) {
      if (seenWaits.has(wait.id)) continue;
      seenWaits.add(wait.id);
      notifier.push(waitingNotice({ sessionId: sid, agentName, id: wait.id, kind: "question", detail: wait.detail, title }, inFront));
    }
  });

  if (source.open) onNotificationOpen(source.open);
  function dispose() {
    if (typeof document !== "undefined") document.removeEventListener("visibilitychange", onPresence);
    if (typeof window !== "undefined") {
      window.removeEventListener("focus", onPresence);
      window.removeEventListener("blur", onPresence);
    }
    onNotificationOpen(null);
  }
  if (getCurrentScope()) onScopeDispose(dispose);
  return {
    dispose,
    offerNow,
    /** What this page knows of the run on screen, for awayWatch. */
    known: (sid: string) => (sid === session && startedAt !== null ? { startedAt, runId } : undefined),
  };
}
