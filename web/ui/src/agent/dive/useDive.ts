import { computed, onBeforeUnmount, ref, shallowRef, watch } from "vue";
import { validInstruction, type ComputerChoice, type ComputerControls, type DiveScope } from "@/agent/page/useComputer";
import type { PageStateApi } from "@/agent/page/usePageState";
import type { ModelConnectionApi } from "@/agent/page/useModelConnection";
import type { SendApi } from "@/agent/page/useSend";
import { runOutcome } from "../runOutcome";
import { runFailureSentence } from "../runFailureSentence";
import { useDiveOutput } from "./output";
import { classifySession, sessionIntent } from "./lifecycle";
import { diveRoute, localDiveIntent, needsDesktopView, openTargetReply, viewConfirmation, viewFollowup, type DiveRoute } from "./routing";
import { windowCommands, windowPlan, type WindowAction, type WindowPlan } from "./windowCommands";
import { useDiveConversation } from "./conversation";
import { clickAndInspectGoal, singleClickBudget, targetClarification } from "./clarification";
import { isOpeningGoal, openingCheck } from "./openRequest";
import { createDiveContext, resolveDive } from "./context";
import type { DiveTiming } from "@/api/types";
import type { SessionsApi } from "../page/useSessions";
import { useDiveDialogue, type DiveLine } from "./dialogue";
import { diveHistory } from "./history";
import { useDiveDisplay } from "./display";

type Host = Pick<PageStateApi, "exchanges" | "t" | "currentLocale" | "stream" | "studioAgentId" | "current" | "busy" | "sending" | "studioCapabilities" | "studioCapabilitiesError"> &
  Pick<ModelConnectionApi, "modelInEffect"> & Pick<SendApi, "sendDive"> & Pick<SessionsApi, "createSessionForFirstMessage"> & { computer: ComputerControls };
type Phase = "off" | "loading" | "requesting" | "listening" | "speaking" | "muted" | "error";
type Turn = { id: number; task: number; duringReply: boolean; inTask: boolean; closed: boolean; awaitingView?: boolean; released?: boolean; interrupt: AbortController };
type DesktopTopic = {
  run: string; sid: string; display: string; device: ComputerChoice; click: boolean; prompt: number;
  opening: boolean;
};
type WindowChange = {
  stage: "pausing" | "paused" | "choose" | "releasing" | "pauseFailed" | "releaseFailed" | "uncertain";
  options: WindowAction[];
  epoch: number;
};

// Reference only a run that could retain a goal on the host. If there
// was no observation after the last input, still inspect a fresh frame.
function observedAfterInput(steps: DiveTiming["steps"]) {
  let observed = false;
  for (const step of steps) {
    if (step.kind === "pause" || (step.kind === "act" && step.status === "failed")) return false;
    if (step.kind === "act") observed = false;
    if (step.kind === "observe") observed = step.status !== "failed";
  }
  return observed;
}

function until(check: () => boolean, signal: AbortSignal, ms = 7000) {
  if (signal.aborted) return Promise.resolve(false);
  if (check()) return Promise.resolve(true);
  return new Promise<boolean>(resolve => {
    const timeout = setTimeout(cancel, ms);
    const unwatch = watch(check, done => { if (done) finish(true); });
    function cancel() { finish(false); }
    function finish(ok: boolean) {
      clearTimeout(timeout);
      unwatch();
      signal.removeEventListener("abort", cancel);
      resolve(ok);
    }
    signal.addEventListener("abort", cancel, { once: true });
  });
}

export function useDive(host: Host) {
  const { computer, current, modelInEffect } = host;
  const { choice, state, progress } = computer;
  const target = shallowRef<ComputerChoice>();
  const history = shallowRef<DiveLine[]>([]);
  let awaitingHistory: string | null = null;
  function snapshotHistory() {
    const { stream } = host;
    if (!awaitingHistory || awaitingHistory !== current.value || stream.switching.value ||
        stream.displaySessionId.value !== awaitingHistory) return;
    awaitingHistory = null;
    history.value = diveHistory(host.exchanges.value);
  }
  // During a session switch the stream still contains the old transcript
  // until the new snapshot arrives. Never show that text in the new Dive.
  watch([host.stream.displaySessionId, host.stream.switching], snapshotHistory);
  const phase = ref<Phase>("off");
  const standby = ref(false);
  let wakeId: number | undefined;
  const canRead = () => !standby.value && (phase.value === "listening" || phase.value === "muted");
  const output = useDiveOutput();
  // Conversation can outlive an individual control grant. Keep only its
  // identity and intent here, never the old action, image or ticket.
  let topic: DesktopTopic | undefined;
  // Only an owned Studio conversation has an authenticated Dive model.
  // Never import the displayed transcript from earlier Dives.
  const thread = host.studioAgentId ? createDiveContext() : undefined;
  const dialogue = useDiveDialogue(host.stream, (prompt, text, failed) => {
    thread?.finish(prompt, text, failed);
    output.settled(prompt, text, canRead(), failed);
  }, (prompt, text) => {
    if (canRead()) output.draft(prompt, text);
  }, run => {
    if (run.limit?.fallback) return "";
    const outcome = runOutcome({
      active: false, retry: null, lastRetry: host.stream.lastRetry?.value ?? null,
      endReason: run.end_reason, abortReason: run.abort_reason, error: run.error,
      endStatus: run.http_status, limit: run.limit,
    });
    if (outcome?.kind === "failed") return runFailureSentence(host.t, outcome.reason);
    if (outcome?.kind === "stopped" && outcome.byRestart) return host.t("runNotice.restarted");
    return "";
  });
  watch(progress, value => {
    // A pulse describes only this live ticket. Never associate it with a
    // later goal, or treat a delivery receipt as proof of a visible change.
    if (value && topic && value.device === topic.device.device && current.value === topic.sid &&
        topic.device === target.value && topic.display === topic.device.displayID) {
      thread?.receipt(topic.prompt, value.last_action);
    }
  }, { flush: "sync" });
  watch(() => progress.value?.dive_reply, (next, previous) => {
    if (next) dialogue.draft(next.run, next.text);
    else if (previous && state.value) dialogue.draft(previous.run, "");
  });
  useDiveDisplay(host, target, computed(() => standby.value ? "muted" : phase.value), output.speakingNow);
  const subtitle = ref("");
  const notice = ref("");
  const percent = ref(0);
  const active = computed(() => !!target.value);
  const listening = computed(() => !standby.value && (phase.value === "listening" || phase.value === "speaking"));
  const sessionError = ref("");
  let controller: AbortController | undefined;
  let capture: Awaited<ReturnType<typeof import("./capture").startCapture>> | undefined;
  let turn: Turn | undefined;
  let task = 0;
  const windowChange = shallowRef<WindowChange>();
  let replacement: AbortController | undefined;
  function clearWindowChange() {
    replacement?.abort();
    replacement = undefined;
    windowChange.value = undefined;
  }
  function cancelWindowChange() {
    clearWindowChange();
    notice.value = computer.paused.value ? "dive.taskHeld" : "dive.cancelled";
  }
  let opening = false;
  let needsTarget = false;
  // Only the next explicit name in this Dive can complete a missing
  // object. No previous screenshot, model reply or selection is used.
  let pendingOpen: { device: ComputerChoice; sid: string | null; display?: string; task: number; verb: string; until: number } | undefined;
  // A short-lived indication of a desktop turn, never its instructions,
  // screenshot, observation ID, ticket, or the model's earlier answer.
  let lastViewUntil = 0;
  const recentView = () => !!topic || lastViewUntil > Date.now();
  async function getSession() {
    if (current.value) return current.value;
    if (opening || host.sending.value) return null;
    opening = true;
    try { return await host.createSessionForFirstMessage(); }
    finally { opening = false; }
  }
  // The host publishes the verdict on the original user message at run_end.
  // Reply drafts, final wording and side answers must never grant a click.
  // Recheck the identity at dispatch even if a previous UI hint was shown.
  function outcomeFor(previous: DesktopTopic, requireObservation = false): DiveTiming["outcome"] {
    const { stream } = host;
    const result = stream.run.value;
    if (current.value !== previous.sid || target.value !== previous.device ||
        previous.device.displayID !== previous.display || stream.switching.value ||
        stream.displaySessionId.value !== previous.sid || stream.endedRunId.value !== previous.run ||
        result.active || result.unconfirmed || result.abort_reason) return;
    const messages = stream.messages.value;
    for (let i = messages.length - 1; i >= 0; i--) {
      const m = messages[i];
      if (m.run_id !== previous.run || m.role !== "user") continue;
      const timing = m.dive_timing;
      if (m.origin === "loop" || m.steering || m.retry || !timing || timing.run_id !== previous.run ||
          timing.partial || timing.legacy) return;
      if (requireObservation && !observedAfterInput(timing.steps ?? [])) return;
      if (timing.outcome === "uncertain") return "uncertain";
      if (timing.outcome === "failed" && result.end_reason === "computer_decision") return "failed";
      if (result.end_reason !== "completed" || result.error) return;
      // Ordinary read-only and multi-step runs have no click verdict.
      if (!previous.click && timing.outcome === undefined) return "completed";
      return timing.outcome;
    }
  }

  function targetHint() {
    if (!topic) return "";
    const verdict = outcomeFor(topic);
    if (verdict === "uncertain") return "computer.uncertain";
    return verdict === "needs_target" || (topic.click && verdict === "failed") ? "dive.targetLocation" : "";
  }

  function showOutcome() {
    if (!state.value && canRead() && !windowChange.value &&
        ["", "dive.sending", "dive.sent", "dive.ended"].includes(notice.value)) {
      const hint = targetHint();
      if (hint) notice.value = hint;
    }
  }
  watch([host.stream.endedRunId, host.stream.run, host.stream.messages], showOutcome);

  const conversation = useDiveConversation(dialogue, output, getSession, host.t, thread);
  watch(output.speakingNow, value => capture?.playback(value), { flush: "sync" });

  function discard() {
    dialogue.preview("");
    turn?.interrupt.abort();
    turn = undefined;
    wakeId = undefined;
  }

  function closeAudio() {
    topic = undefined;
    pendingOpen = undefined;
    lastViewUntil = 0;
    needsTarget = false;
    clearWindowChange();
    discard();
    conversation.clear();
    thread?.clear();
    output.close();
    controller?.abort();
    controller = undefined;
    capture?.close();
    capture = undefined;
    standby.value = false;
    subtitle.value = notice.value = "";
  }

  function exit() {
    const selected = target.value;
    target.value = undefined;
    awaitingHistory = null;
    history.value = [];
    closeAudio();
    dialogue.clear();
    phase.value = "off";
    sessionError.value = "";
    if (selected && choice.value === selected) {
      if (state.value === "unconfirmed") return;
      if (state.value) void computer.stop();
      else choice.value = null;
    }
  }

  function fail(key: string) {
    closeAudio();
    sessionError.value = key;
    phase.value = "error";
    if (state.value && state.value !== "unconfirmed" && choice.value === target.value) void computer.stop();
  }

  function mute() {
    if (!capture) return;
    pendingOpen = undefined;
    const muted = phase.value !== "muted";
    discard();
    capture.mute(muted);
    subtitle.value = notice.value = "";
    phase.value = muted ? "muted" : "listening";
  }

  // The first response to pause can still be "pausing" while an action
  // drains. Only an acknowledged pause permits steering and resuming.
  async function pauseAtBoundary(signal: AbortSignal): Promise<boolean> {
    if (!computer.paused.value && !computer.canPause.value && state.value !== "pausing") {
      if (!await until(() => computer.canPause.value || computer.paused.value || state.value === "pausing", signal)) return false;
    }
    if (signal.aborted) return false;
    if (computer.canPause.value && !await computer.pause()) return false;
    return until(() => computer.paused.value, signal);
  }

  // Local speech can always take the speaker. No microphone event alone
  // changes the desktop lease. A final command or an explicit button is
  // required to pause, steer, resume or stop it.
  function interrupt() {
    output.barge();
    conversation.interrupt();
  }

  // Standby keeps the local recognizer available for explicit wake/exit
  // phrases only. No partials, conversation requests, or delayed speech.
  async function pauseDialogue() {
    if (standby.value || !capture || !controller) return;
    pendingOpen = undefined;
    const session = controller;
    const epoch = task;
    standby.value = true;
    clearWindowChange();
    if (phase.value === "speaking") phase.value = "listening";
    discard();
    interrupt();
    output.forgetReply();
    subtitle.value = notice.value = "";
    if (!state.value || state.value === "stopping" || computer.paused.value) return;
    const ok = await pauseAtBoundary(session.signal);
    if (!ok && controller === session && epoch === task && state.value) notice.value = "dive.pauseFailed";
  }

  function wake() {
    if (!standby.value) return;
    discard();
    standby.value = false;
    notice.value = computer.paused.value ? "dive.taskHeld" : "";
    // Waking conversation never re-enables a muted microphone or a desktop task.
  }

  function localCommand(raw: string) {
    const command = sessionIntent(raw, !!state.value);
    if (command === "exit") { exit(); return true; }
    if (command === "mute") { if (phase.value !== "muted") mute(); return true; }
    if (command === "wake" || /^(?:继续|繼續|恢复|恢復|resume|continue)[。.!！]*$/i.test(raw.trim())) {
      wake();
      return true;
    }
    // Stop is always available even while the conversation is on hold.
    if (state.value && diveRoute(raw, true).kind === "stop") {
      void computer.stop();
      return true;
    }
    return false;
  }

  function speech(id: number) {
    if (!listening.value || (turn && id <= turn.id)) return;
    if (windowChange.value?.stage === "releasing") clearWindowChange();
    const barge = output.barge();
    discard();
    phase.value = "speaking";
    subtitle.value = notice.value = "";
    turn = { ...barge, id, task, inTask: !!state.value, closed: false, interrupt: new AbortController() };
  }

  // A second window operation is never a steer on the old lease. Hold
  // the old task at its action boundary, then wait for an explicit choice.
  async function proposeWindows(plan: WindowPlan, raw: string, activeTurn: Turn, device: ComputerChoice) {
    if (activeTurn.released || task !== activeTurn.task || !!state.value !== activeTurn.inTask) {
      notice.value = "diveWindows.ended";
      return false;
    }
    if (!state.value && (host.busy.value || host.sending.value || !plan.options.length)) {
      notice.value = !plan.options.length ? "dive.noTask" : "dive.waiting";
      return false;
    }
    needsTarget = false;
    interrupt();
    const prompt = dialogue.say(raw.trim());
    if (!state.value && !plan.correction && plan.options.length === 1) {
      const signal = activeTurn.interrupt.signal;
      return submit(windowCommands[plan.options[0]], device, prompt, signal,
        () => !signal.aborted && activeTurn === turn && choice.value === device, false);
    }
    output.forgetReply();
    const request = replacement = new AbortController();
    const initial: WindowChange = { stage: state.value ? "pausing" : "choose", options: plan.options, epoch: task };
    windowChange.value = initial;
    if (!state.value) return true;
    const paused = await pauseAtBoundary(request.signal).catch(() => false);
    if (request.signal.aborted || windowChange.value !== initial || task !== initial.epoch || target.value !== device) return false;
    const uncertain = ["unknown", "dispatched"].includes(progress.value?.last_action ?? "");
    windowChange.value = { ...initial, stage: !paused || !computer.paused.value ? "pauseFailed" : uncertain ? "uncertain" : "paused" };
    return true;
  }

  async function confirmWindowChange(action: WindowAction) {
    const change = windowChange.value, request = replacement, device = target.value;
    if (!change || !request || !device || !change.options.includes(action) ||
        (change.stage !== "choose" && change.stage !== "paused") ||
        task !== change.epoch || !controller || standby.value || !canRead() || choice.value !== device) return false;
    const sid = current.value;
    const { signal } = request;
    const valid = () => !signal.aborted && request === replacement && current.value === sid &&
      target.value === device && choice.value === device && computer.enabled.value && !standby.value && canRead();
    const failed = () => {
      if (request === replacement) windowChange.value = { ...change, stage: "releaseFailed" };
      return false;
    };
    discard();
    interrupt();
    windowChange.value = { ...change, stage: "releasing" };
    if (change.stage === "paused") {
      const confirmed = computer.stopPaused(device);
      if (!confirmed || !await until(() => !state.value, signal, 10_000) || !confirmed() ||
          !valid() || task !== change.epoch + 1) return failed();
    }
    const epoch = task;
    if (!await until(() => !host.busy.value && !host.sending.value, signal, 5000) ||
        !valid() || state.value || task !== epoch) return failed();
    // Consume the choice once. A new utterance or exit cancels a pending
    // submit just as it would a normal spoken instruction.
    clearWindowChange();
    const next: Turn = { id: 0, task, duringReply: false, inTask: false, closed: true, interrupt: new AbortController() };
    turn = next;
    return submit(windowCommands[action], device, dialogue.say(host.t("diveWindows." + action)),
      next.interrupt.signal, () => turn === next && choice.value === device, false);
  }

  async function submit(text: string, device: ComputerChoice, prompt: number, signal: AbortSignal, live: () => boolean, scope: DiveScope, focus?: string) {
    const openingGoal = typeof scope === "object" ? !!topic?.opening :
      scope === false && isOpeningGoal(text);
    pendingOpen = undefined;
    topic = undefined;
    conversation.interrupt();
    output.expect(prompt);
    notice.value = "dive.sending";
    opening = !current.value;
    let sent = false;
    let accepted = false;
    let issue = "dive.notSubmitted";
    const owner = controller;
    const grounding = thread?.grounding(device, focus, prompt);
    try {
      sent = await host.sendDive(text, device, signal, run => {
        if (!owner || owner !== controller || owner.signal.aborted || target.value !== device) return;
        accepted = true;
        lastViewUntil = Date.now() + 120_000;
        if (current.value && device.displayID) {
          topic = { run, prompt, sid: current.value, display: device.displayID, device, opening: openingGoal,
            click: (scope === "single_click" && clickAndInspectGoal(text)) || (typeof scope === "object" && scope.action === "click") };
          showOutcome();
        }
        // Anchor before accept: it may synchronously deliver the final answer.
        const readOnly = scope === true || (typeof scope === "object" && scope.action === "inspect");
        thread?.record(prompt, "desktop", text, "", readOnly ? "inspect" : "act");
        dialogue.accept(prompt, run);
        const draft = progress.value?.dive_reply;
        if (draft?.run === run) dialogue.draft(run, draft.text);
      }, key => { issue = key; }, scope, ...(grounding ? [grounding] as const : []));
    }
    catch { /* Session creation can fail before a computer ticket exists. */ }
    finally { opening = false; }
    // A rejection can reset computer.state (and discard this turn) before
    // submit returns. Keep it in the matching panel, never one reopened later.
    if (!accepted && owner && owner === controller && !owner.signal.aborted && target.value === device) {
      dialogue.failure(prompt, host.t(sent ? "dive.receiptUnknown" : issue));
    }
    if (live() && notice.value === "dive.sending") notice.value = accepted ? "dive.sent" : "";
    return accepted;
  }

  // A clarification can arrive during narration, before run_end, or just
  // before the final control heartbeat. Do not transfer it to another run.
  async function clarify(raw: string, previous: DesktopTopic, utterance: Turn) {
    const { signal } = utterance.interrupt;
    const device = previous.device;
    const live = () => !signal.aborted && utterance === turn && current.value === previous.sid &&
      choice.value === device && target.value === device && device.displayID === previous.display && canRead();
    const ready = () => !state.value && !host.busy.value && !host.sending.value && !host.stream.run.value.active &&
      host.stream.endedRunId.value === previous.run;
    const generation = utterance.task + Number(utterance.inTask);
    if (!ready() && (!state.value || state.value === "active")) {
      utterance.awaitingView = true;
      await until(() => ready() || !!state.value && state.value !== "active", signal, 2500);
      utterance.awaitingView = false;
    }
    if (!live() || previous !== topic || task !== generation) return false;
    const outcome = outcomeFor(previous);
    if (!ready() || !outcome || outcome === "uncertain") {
      notice.value = outcome === "uncertain" ? "computer.uncertain" : "dive.viewUnavailable";
      return false;
    }
    // A confirmed success permits inspection only. The host can explicitly
    // retain a safe failed decision even without a final assistant message.
    const click = previous.click && (outcome === "needs_target" || outcome === "failed");
    interrupt();
    return submit(raw.trim(), device, dialogue.say(raw.trim()), signal, live,
      { referenceRun: previous.run, action: click ? "click" : "inspect" });
  }

  // Voice and keyboard share one router. A live visual question can
  // reference an active grant, never reserve or redeem another ticket.
  async function dispatch(raw: string, currentTurn: Turn, typed: boolean) {
    const device = target.value;
    if (!device || currentTurn !== turn || currentTurn.interrupt.signal.aborted) return false;
    const signal = currentTurn.interrupt.signal;
    const live = () => !signal.aborted && currentTurn === turn && choice.value === device;
    const pending = pendingOpen;
    pendingOpen = undefined;
    if (!validInstruction(raw) || raw.trimStart().startsWith("/")) {
      dialogue.preview("");
      notice.value = raw.trim() ? "dive.invalid" : "dive.uncertain";
      return false;
    }
    let action = sessionIntent(raw, currentTurn.inTask);
    if (action === "classify") {
      const sid = current.value ?? await getSession();
      if (!live() || sid !== current.value || task !== currentTurn.task) return false;
      const result = sid && await classifySession(sid, raw.trim(), signal);
      if (!live() || sid !== current.value || task !== currentTurn.task) return false;
      if (!result) { notice.value = "dive.clarify"; return false; }
      action = result;
    }
    if (action === "exit") { exit(); return true; }
    if (action === "mute") { if (phase.value !== "muted") mute(); return true; }
    if (action === "standby") { await pauseDialogue(); return true; }
    if (action === "wake") { wake(); return true; }
    if (!live()) return false;
    const windows = !action ? windowPlan(raw) : undefined;
    if (windows && !windowChange.value) return proposeWindows(windows, raw, currentTurn, device);
    if (!action && !windowChange.value && topic && (!thread || topic.click) && topic.device === device && topic.sid === current.value &&
        topic.display === device.displayID && targetClarification(raw) &&
        (topic.click || !state.value || progress.value?.dive_reply || progress.value?.realtime?.reporting)) {
      return clarify(raw, topic, currentTurn);
    }
    let intent: DiveRoute = action === "holdTask" ? { kind: "pause" }
      : action === "discuss" ? { kind: "ask", text: raw.trim() }
      : thread && !windowChange.value ? localDiveIntent(raw, thread.hasTarget())
      : diveRoute(raw, currentTurn.inTask, !!pending || conversation.hasContext(), recentView());
    if (intent.kind === "exit") { exit(); return true; }
    if (windowChange.value) {
      if (/^(?:取消|取消更改|算了|cancel)[。.!！\s]*$/i.test(raw.trim())) { cancelWindowChange(); return true; }
      if (intent.kind === "stop") clearWindowChange();
      else if (intent.kind !== "ask" && intent.kind !== "quiet") {
        notice.value = "diveWindows.chooseFirst";
        return false;
      }
    }
    if (intent.kind === "stop") topic = undefined;
    if (intent.kind === "quiet") {
      interrupt();
      dialogue.preview("");
      notice.value = "dive.interrupted";
      return true;
    }
    const canComplete = pending && !action && !currentTurn.inTask && !state.value && !windowChange.value &&
      pending.device === device && pending.display === device.displayID && pending.sid === current.value &&
      pending.task === task && pending.until > Date.now();
    if (canComplete && (intent.kind === "stop" || /^(?:算了|不用了|先不打开|不要打开|别打开|never mind|cancel)[了吧。.!！\s]*$/i.test(raw.trim()))) {
      interrupt();
      const id = dialogue.say(raw.trim());
      thread?.record(id, "local", raw, host.t("dive.cancelled"));
      notice.value = "dive.cancelled";
      return true;
    }
    if (intent.kind === "openTarget" || (canComplete && openingCheck(raw))) {
      if (state.value || currentTurn.inTask || host.sending.value || host.busy.value) {
        notice.value = state.value ? "dive.editHint" : "dive.waiting";
        return false;
      }
      interrupt();
      needsTarget = false;
      topic = undefined;
      lastViewUntil = 0;
      pendingOpen = intent.kind === "openTarget"
        ? { device, sid: current.value, display: device.displayID, task, verb: intent.verb, until: Date.now() + 120_000 }
        : pending;
      notice.value = "";
      const line = host.t("dive.openTarget");
      const id = dialogue.say(raw.trim());
      thread?.record(id, "local", raw, line);
      dialogue.localReply(line);
      output.say(line, true);
      return true;
    }
    let promptId: number | undefined;
    const say = () => promptId ??= dialogue.say(raw.trim());
    let resolution: Awaited<ReturnType<typeof resolveDive>>;
    // Local lifecycle and constrained batch controls are already settled.
    // The conversational model sees the same committed thread for every
    // other request, even if an earlier answer came from the desktop.
    if (thread && !action && !windowChange.value && (intent.kind === "ask" || intent.kind === "start" || intent.kind === "edit")) {
      interrupt();
      // Preserve the speaker's words even when a quick follow-up cancels
      // intent resolution. This is not a submitted goal or a model reply.
      thread.record(say(), "local", raw);
      notice.value = "dive.understanding";
      const display = device.displayID;
      // A read-only check cannot accept an edit. If it is returning its
      // answer, let it finish before classifying the next utterance. No
      // decision to act can cross the release of the previous grant.
      if (currentTurn.inTask && state.value === "active" &&
          (computer.inspecting(device) || progress.value?.dive_reply || progress.value?.realtime?.reporting)) {
        currentTurn.awaitingView = true;
        await until(() => state.value !== "active", signal, 2000);
        currentTurn.awaitingView = false;
        if (!live() || device.displayID !== display) return false;
        if (!state.value && task === currentTurn.task + 1 && !host.stream.run.value.unconfirmed &&
            !host.stream.run.value.abort_reason && !host.stream.run.value.error) {
          currentTurn.inTask = false;
          currentTurn.task = task;
        }
      }
      const before = state.value;
      const sid = current.value ?? await getSession();
      if (!live() || sid !== current.value) return false;
      const status = !before ? "idle" : before === "paused" ? "paused" : "active";
      // A normal question must survive the last heartbeat. Only a chat or
      // a read-only inspection may cross that boundary, never an amendment.
      currentTurn.awaitingView = true;
      if (sid) resolution = await resolveDive(sid, raw.trim(), status, thread.snapshot(device, false, promptId), signal);
      currentTurn.awaitingView = false;
      if (!live() || current.value !== sid || device.displayID !== display) return false;
      notice.value = "";
      if (!resolution || resolution.intent === "clarify") {
        const line = host.t(resolution ? "dive.whichTarget" : "dive.interpretFailed");
        if (resolution) thread.record(say(), "local", raw, line);
        dialogue.localReply(line);
        output.say(line, true);
        return !!resolution;
      }
      const { intent: role } = resolution;
      if (role === "chat") {
        intent = { kind: "ask", text: raw.trim() };
      } else if (role === "inspect") {
        intent = currentTurn.inTask ? { kind: "ask", text: raw.trim() } : { kind: "start", text: raw.trim() };
      } else {
        if (task !== currentTurn.task || currentTurn.released || state.value !== before || computer.inspecting(device) ||
            (role === "act" ? !!before || currentTurn.inTask : !currentTurn.inTask || (before !== "active" && before !== "paused"))) {
          notice.value = "dive.waiting";
          return false;
        }
        intent = role === "act" ? { kind: "start", text: raw.trim() }
          : { kind: "edit", text: raw.trim(), resume: before === "active" };
      }
    }
    // ASR may finish just after the desktop lease closes. Only a fresh
    // inspection can cross that boundary, never a pending edit/control.
    const confirmation = resolution ? resolution.intent === "inspect"
      : !action && viewConfirmation(raw, currentTurn.inTask || recentView());
    const inspection = confirmation || (!resolution && recentView() && viewFollowup(raw));
    if (inspection && currentTurn.inTask && state.value === "active" &&
        (progress.value?.dive_reply || progress.value?.realtime?.reporting)) {
      // Users can already see the answer while the final heartbeat is in
      // flight. Only bridge the release of this lease; never queue behind
      // subsequent work, a pause, an explicit stop or another utterance.
      currentTurn.awaitingView = true;
      await until(() => state.value !== "active", signal, 1500);
      currentTurn.awaitingView = false;
      if (!live() || state.value || task !== currentTurn.task + 1) {
        if (live()) notice.value = "dive.waiting";
        return false;
      }
    }
    const justEnded = currentTurn.inTask && !state.value && task === currentTurn.task + 1;
    if (justEnded && inspection) {
      currentTurn.inTask = false;
      currentTurn.task = task;
      intent = resolution ? { kind: "start", text: raw.trim() }
        : diveRoute(raw, false, conversation.hasContext(), recentView());
    }
    if (canComplete && (!resolution || resolution.intent === "act") &&
        (intent.kind === "ask" || intent.kind === "start") && !confirmation) {
      const name = openTargetReply(raw);
      if (name && !host.sending.value && !host.busy.value && live()) {
        return submit(pending.verb + name, device, say(), signal, live, false, resolution?.focus);
      }
    }
    // A short ASR break may split "can you check" from the actual object.
    // If its name is still unclear, ask locally instead of guessing a target.
    const missing = !resolution && needsTarget && !currentTurn.inTask &&
      intent.kind === "ask" && /(?:里|裡|里面|内|中)有(?:什么|什麼|啥|哪些)/.test(raw);
    needsTarget = false;
    if (intent.kind === "target" || missing) {
      needsTarget = true;
      interrupt();
      const id = say();
      thread?.record(id, "local", raw, host.t("dive.targetPrompt"));
      notice.value = "dive.targetPrompt";
      return true;
    }
    if (intent.kind === "ask") {
      if (!live() || (!current.value && host.sending.value)) return false;
      const visual = action !== "discuss" && currentTurn.inTask && (resolution ? confirmation : needsDesktopView(raw, true));
      if (visual && currentTurn.task !== task) { notice.value = "dive.viewUnavailable"; return false; }
      const prompt = say();
      notice.value = "";
      void conversation.ask(prompt, intent.text, visual ? computer.bindDesktopView(device) : undefined, device);
      return true;
    }
    if (!live() || task !== currentTurn.task) {
      dialogue.preview("");
      notice.value = "dive.waiting";
      return false;
    }
    if (intent.kind === "unclear") {
      dialogue.preview("");
      notice.value = "dive.uncertain";
      return false;
    }
    if (!currentTurn.inTask) {
      // The desktop grant, run and send request can finish in any order.
      // Bridge only this inspection, never a command behind unrelated work.
      const settling = () => host.busy.value || (confirmation && host.sending.value);
      if (intent.kind === "start" && inspection && !state.value && settling()) {
        const sid = current.value;
        await until(() => !settling(), signal, 1500);
        if (!live() || sid !== current.value || task !== currentTurn.task) return false;
      }
      if (state.value || host.busy.value || host.sending.value) { notice.value = "dive.waiting"; return false; }
      if (currentTurn.duringReply && (intent.kind === "stop" || intent.kind === "pause")) {
        interrupt();
        notice.value = "dive.interrupted";
        return true;
      }
      if (intent.kind !== "start" && !(currentTurn.duringReply && intent.kind === "edit")) {
        notice.value = "dive.noTask";
        return false;
      }
      // The exact question (including its punctuation) belongs on a new
      // observation-only ticket, never on the preceding write grant.
      const single = intent.kind === "start" && !confirmation && singleClickBudget(raw);
      const text = (typed || confirmation || single) && intent.kind === "start" ? raw.trim() : intent.text;
      const inspectOpen = confirmation && openingCheck(raw) && topic?.opening && topic.device === device &&
        topic.sid === current.value && topic.display === device.displayID && outcomeFor(topic, true) === "completed";
      const scope: DiveScope = inspectOpen && topic ? {referenceRun: topic.run, action: "inspect"} :
        single ? "single_click" : confirmation;
      return submit(text, device, say(), signal, live, scope, resolution?.focus);
    }
    if (!state.value) { notice.value = "dive.ended"; return false; }
    if (intent.kind === "start") {
      notice.value = "dive.editHint";
      return false;
    }
    conversation.interrupt();
    const prompt = say();
    const amendment = resolution?.intent === "append" || resolution?.intent === "replace" ? resolution.intent : undefined;
    await control(intent, currentTurn, live, prompt, amendment, resolution?.focus);
    return true;
  }

  async function control(intent: Exclude<DiveRoute, { kind: "start" | "ask" }>, currentTurn: Turn, live: () => boolean,
    prompt: number, amendment?: "append" | "replace", focus?: string) {
    if (intent.kind === "stop") {
      const session = controller;
      await computer.stop();
      if (session && session === controller && !state.value && task === currentTurn.task + 1 &&
          !turn && (phase.value === "listening" || phase.value === "muted")) output.say(host.t("dive.sayStopped"));
      return;
    }
    if (intent.kind !== "pause" && intent.kind !== "edit" && intent.kind !== "resume") return;
    if (intent.kind === "resume" && !computer.paused.value) {
      notice.value = "dive.alreadyRunning";
      return;
    }
    const ok = await pauseAtBoundary(currentTurn.interrupt.signal);
    if (!live() || currentTurn.task !== task) return;
    if (!ok || !computer.paused.value) { notice.value = "dive.pauseFailed"; return; }
    if (intent.kind === "pause") {
      notice.value = "computer.paused";
      output.say(host.t("dive.sayPaused"));
      return;
    }
    const safe = () => live() && currentTurn.task === task && computer.paused.value &&
      !["dispatched", "unknown"].includes(progress.value?.last_action ?? "");
    if (!safe()) { notice.value = "computer.uncertain"; return; }
    if (intent.kind === "edit") {
      const edited = amendment && target.value
        ? await computer.steer(intent.text, amendment, thread?.grounding(target.value, focus, prompt))
        : await computer.steer(intent.text);
      if (!live()) return;
      if (!edited || !safe()) { notice.value = "dive.failed"; return; }
      thread?.record(prompt, "edit", intent.text, "", amendment);
      notice.value = "dive.changed";
      if (!intent.resume) {
        output.say(host.t("dive.sayEdited"));
        return;
      }
    }
    const resumed = await computer.resume();
    if (live() && currentTurn.task === task) {
      notice.value = resumed ? "computer.resumed" : "dive.failed";
      if (resumed) output.say(host.t("dive.sayResumed"));
    }
  }

  async function typeTask(value: string) {
    // An explicit local exit also works while speech recognition, startup
    // or a previous send is in flight. It never waits for a model or ticket.
    if (target.value && sessionIntent(value, !!state.value) === "exit") {
      exit();
      return true;
    }
    if (!controller || controller.signal.aborted || (phase.value !== "listening" && phase.value !== "muted")) return false;
    if (standby.value) return localCommand(value.trim());
    if (windowChange.value?.stage === "releasing") clearWindowChange();
    discard();
    notice.value = "";
    turn = { ...output.barge(), id: 0, task, inTask: !!state.value, closed: true, interrupt: new AbortController() };
    return dispatch(value.trim(), turn, true);
  }

  async function final(raw: string, id: number) {
    if (!turn || turn.closed || id !== turn.id || !listening.value) return;
    turn.closed = true;
    phase.value = "listening";
    subtitle.value = raw.trim();
    dialogue.preview("");
    await dispatch(raw, turn, false);
  }

  async function start(device: ComputerChoice) {
    if (state.value || host.busy.value || host.sending.value || !computer.enabled.value ||
        !device.control || !device.full_desktop || !device.continuous || device.model !== modelInEffect.value) return;
    closeAudio();
    if (device !== target.value) {
      dialogue.clear();
      history.value = [];
      awaitingHistory = current.value;
      snapshotHistory();
    }
    target.value = choice.value = device;
    sessionError.value = "";
    phase.value = "loading";
    percent.value = 0;
    if (!window.isSecureContext || !navigator.mediaDevices?.getUserMedia) { fail("dive.insecure"); return; }
    output.open(host.currentLocale?.value ?? "zh-CN");
    const session = controller = new AbortController();
    const { signal } = session;
    const valid = () => controller === session && !signal.aborted;
    // An open tab can still point at a previous build's hashed chunks.
    // A failed import precedes model loading. Never reload a draft silently.
    const modules = await Promise.all([import("./recognizer"), import("./capture")]).catch(() => null);
    if (!valid()) return;
    if (!modules) { fail("dive.components"); return; }
    const [{ createRecognizer }, { startCapture }] = modules;
    try {
      const recognizer = await createRecognizer(signal, ratio => {
        if (valid()) percent.value = Math.min(100, Math.round(100 * ratio));
      });
      if (!valid()) { recognizer.close(); return; }
      signal.addEventListener("abort", () => recognizer.close(), { once: true });
      phase.value = "requesting";
      const audio = await startCapture(signal, {
        recognize: samples => recognizer.recognize(samples),
        onSpeech(id) {
          if (!valid()) return;
          if (standby.value) { if (phase.value === "listening") wakeId = id; return; }
          speech(id);
        },
        onPartial(text, id) {
          if (!valid() || standby.value || turn?.id !== id || turn.closed) return;
          subtitle.value = text;
          dialogue.preview(text);
        },
        onFinal(text, id) {
          if (!valid()) return;
          if (standby.value) {
            if (wakeId !== id || phase.value !== "listening") return;
            wakeId = undefined;
            localCommand(text);
            return;
          }
          void final(text, id).catch(() => { if (valid() && turn?.id === id) notice.value = "dive.failed"; });
        },
        onError() { if (valid()) fail("dive.audio"); },
      }, { references: output.references, task: () => task });
      if (!valid()) { audio.close(); return; }
      capture = audio;
      phase.value = "listening";
    } catch (error) {
      if (!valid()) return;
      if (error instanceof Error && ["ASR_WORKER", "vad-failed", "worklet-load"].includes(error.message)) {
        fail("dive.components");
        return;
      }
      fail(phase.value === "loading" ? "dive.model" :
        error instanceof Error && error.name === "NotAllowedError" ? "dive.denied" : "dive.microphone");
    }
  }

  watch(state, (now, before) => {
    if (!target.value) return;
    if (now === "stopping" || now === "unconfirmed") topic = undefined;
    if (!before && now) {
      pendingOpen = undefined;
      task++;
      clearWindowChange();
    }
    if (now === "unconfirmed") { fail("computer.unconfirmed"); return; }
    if (!now && before) {
      task++;
      const expired = !!windowChange.value && windowChange.value.stage !== "releasing";
      if (expired) clearWindowChange();
      if (lastViewUntil) lastViewUntil = Date.now() + 120_000;
      if (turn?.awaitingView) {
        // Dispatch will verify the task generation and device after reset.
        turn.awaitingView = false;
      } else if (turn && !turn.closed) {
        turn.released = true;
        // A question may finish recognition after the last heartbeat. Retain
        // it, but never transfer an old command to a new desktop task.
        if (turn.duringReply) {
          turn.inTask = false;
          turn.task = task;
        }
      } else {
        discard();
        if (phase.value === "speaking") phase.value = "listening";
      }
      notice.value = expired ? "diveWindows.ended" : targetHint() || "dive.ended";
      // Retain the explicit device, never a ticket, between voice turns.
      if (computer.enabled.value && !choice.value) choice.value = target.value;
    }
  }, { flush: "sync" });
  watch(current, (sid, old) => {
    if (active.value && !(sid && !old && (opening || host.sending.value))) exit();
  }, { flush: "sync" });
  watch([computer.enabled, modelInEffect, host.studioCapabilitiesError, choice, host.studioCapabilities], ([enabled, model, error, selected]) => {
    if (!target.value) return;
    if (error || selected !== target.value || ((!enabled || model !== target.value.model) &&
        !(current.value && !host.studioCapabilities.value && !error))) exit();
  });
  function offline() { if (active.value) fail("dive.offline"); }
  if (typeof window !== "undefined") {
    window.addEventListener("offline", offline);
    window.addEventListener("pagehide", exit);
    window.addEventListener("pogo:auth-changed", exit);
  }
  onBeforeUnmount(() => {
    window.removeEventListener("offline", offline);
    window.removeEventListener("pagehide", exit);
    window.removeEventListener("pogo:auth-changed", exit);
    exit();
  });
  function recordEdit(text: string) {
    const id = dialogue.say(text);
    thread?.record(id, "edit", text);
    return id;
  }
  const { playbackState, voiceEnabled, toggleVoice, speakingNow, interrupted, silence } = output;
  return { speech: output.speech, playbackState, voiceEnabled, toggleVoice, speakingNow, interrupted, silence, interrupt,
    windowChange, cancelWindowChange, confirmWindowChange,
    standby, pauseDialogue, wake, answering: conversation.answering, active, target, phase, subtitle, history, lines: dialogue.lines, notice, percent, sessionError, listening, start, mute, exit, typeTask, recordEdit };
}
