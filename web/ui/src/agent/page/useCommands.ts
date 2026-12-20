import { computed, watch } from "vue";
import { api } from "@/api/client";
import { isDelegatedEmbed } from "@/api/delegated";
import type { ConversationPolicyMode, RuleSpec } from "@/api/types";
import { platformApi } from "@/api/platform";
import { canSelectStudioModel } from "@/agent/studioSessionCapabilities";
import { submitQuestionAnswer, type QuestionAnswer } from "@/agent/sessionQuestion";
import { SIDE_QUESTION_COMMAND, commandsHere } from "@/agent/sideQuestion";
import { isReportCommand, reportHere, withReport } from "@/agent/workReport";
import type { CompactionView } from "@/agent/page/usePageState";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { StudioEntryApi } from "./useStudioEntry";
import type { ComposerReferencesApi } from "./useComposerReferences";
import type { HubApi } from "./useHub";
import type { AssistantModeApi } from "./useAssistantMode";
import type { ComposerKeysApi } from "./useComposerKeys";
import type { SideQuestionApi } from "./useSideQuestion";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "current" | "pendingWorkspace" | "draftPolicyMode" | "draftModel" | "pickerModels" | "stream" | "immersiveAttention" |
    "unsupported" | "resolveCommand" | "showFlash" | "COMMANDS" | "t" | "compacting" | "compaction" |
    "stickToBottom" | "draftPolicyChosen" | "isStudio" | "studioAgentId" | "viewClosed" |
    "studioCapabilities" | "canUse" | "userInputScope" | "userInputPending" |
    "userInputErrors" | "approvalScope" | "approvalPending" | "approvalGateIds" | "approvalErrors" |
    "input" | "superAgent"> &
  Pick<RoomApi,
    "currentRoomBrief" | "roomViewer"> &
  Pick<StudioEntryApi,
    "studioEntryLoading"> &
  Pick<ComposerReferencesApi,
    "focusComposer"> &
  Pick<HubApi,
    "restoreFloatingConversation"> &
  Pick<AssistantModeApi,
    "assistantStatus"> &
  Pick<ComposerKeysApi,
    "onApprovalClosed"> &
  Pick<SideQuestionApi,
    "sideQuestionAvailable" | "askSideFromSlash">;

// Slash commands and run controls: compaction, the side question, when to ask (policy), the
// model, stop, and answering questions and confirmations.
/** Resolves once `ready()` holds, or after `ms` whatever it says. */
function settled(ready: () => boolean, ms: number): Promise<void> {
  if (ready()) return Promise.resolve();
  return new Promise((resolve) => {
    let stop = () => {};
    const timer = setTimeout(done, ms);
    stop = watch(ready, (ok) => { if (ok) done(); });
    function done() { clearTimeout(timer); stop(); resolve(); }
  });
}

export function useCommands(page: Needs) {
  const {
    current, pendingWorkspace, draftPolicyMode, draftModel, pickerModels, stream, immersiveAttention, unsupported, resolveCommand,
    showFlash, COMMANDS, t, compacting, compaction, stickToBottom, draftPolicyChosen, isStudio, studioAgentId,
    viewClosed, studioCapabilities, canUse, userInputScope, userInputPending,
    userInputErrors, approvalScope, approvalPending, approvalGateIds, approvalErrors, input, studioEntryLoading,
    focusComposer, restoreFloatingConversation, assistantStatus, onApprovalClosed, sideQuestionAvailable, askSideFromSlash,
    superAgent, currentRoomBrief, roomViewer
  } = page;
  const reportAvailable = () => reportHere({ superAgent: superAgent.value, room: !!currentRoomBrief.value || roomViewer.value });

  // Only first entry needs a skeleton. Later switches keep the settled view,
  // including an intentional empty welcome, until the new snapshot replaces it.
  const conversationLoading = computed(() => studioEntryLoading.value);

  const policy = computed(() => !current.value && pendingWorkspace.value !== null
    ? { mode: draftPolicyMode.value }
    : stream.policy.value);
  watch(immersiveAttention, (waiting) => {
    // A collapsed transcript must not hide the decision that is holding up a run.
    if (waiting) restoreFloatingConversation(false);
  });

  async function runCommand(line: string) {
    if (isDelegatedEmbed) return unsupported();
    const [word] = line.split(/\s+/);
    // /report is sent as a request where it is offered (useSend); it lands
    // here only elsewhere.
    if (isReportCommand(word ?? "")) {
      showFlash(t(reportAvailable() ? "superAssistant.reportAlone" : "superAssistant.reportElsewhere"), "error");
      return;
    }
    const name = resolveCommand(word);
    if (!name) {
      showFlash(
        word === "/"
          ? withReport(commandsHere(COMMANDS, sideQuestionAvailable.value), reportAvailable()).map((c) => c.name).join("  ")
          : t("agentView.flash.unknownCommand", { cmd: word }),
        "error",
      );
      return;
    }

    try {
      switch (name) {
        case "/compact":
          return void (await compactSession(line.slice(word.length).trim()));
        case SIDE_QUESTION_COMMAND:
          // The words after it are the question; a group conversation has no side question.
          if (!askSideFromSlash(line.slice(word.length).trim())) showFlash(t("sideQuestion.slashElsewhere"), "error");
          return;
      }
    } catch (err) {
      showFlash(t("agentView.flash.commandFailed", { msg: (err as Error).message ?? err }), "error");
    }
  }

  async function compactSession(instructions = "") {
    if (isDelegatedEmbed) return unsupported();
    if (!current.value || compacting.value) return;
    const sessionId = current.value;
    const focus = instructions.trim();
    const transcriptLength = stream.messages.value.length;
    const card: CompactionView = { sessionId, state: "running", startedAt: Date.now(), instructions: focus || undefined };
    compaction.value = card;
    compacting.value = true;
    stickToBottom.value = true;
    try {
      const res = await api.compact(sessionId, focus);
      const persisted = stream.compactions.value.some(c => !c.id.startsWith("local-") && c.after === transcriptLength && c.summary === res.summary);
      if (!persisted) {
        const finishedAt = Date.now();
        stream.acceptCompaction({
          id: `local-${card.startedAt}`,
          after: transcriptLength,
          ts: finishedAt,
          summary: res.summary,
          instructions: card.instructions,
          before: res.before,
          before_tokens: res.before_tokens,
          after_tokens: res.after_tokens,
          started_at: card.startedAt,
          finished_at: finishedAt,
        });
      }
      // The stream says this same compaction ended a moment later
      // (compact_end). Until it does, its own "running" card, for a compaction
      // this page did not start (AgentConversation.vue), would come up in this
      // card's place and say "正在压缩上下文" a second time, as a busy machine
      // once showed. Wait for it, a few seconds at most.
      await settled(() => !stream.compactRun.value, 3000);
      compaction.value = null;
    } catch (err) {
      const e = err as Error & { status?: number };
      compaction.value = {
        ...card,
        state: e.status === 422 ? "info" : "error",
        finishedAt: Date.now(),
        // 422 is the host saying there is nothing to gain yet, in English
        // ("nothing to compact yet: …"): the card's own title, 当前无需压缩,
        // already says so in the reader's language, and is what is read out.
        message: e.status === 409
          ? t("agentView.compact.busy")
          : e.status === 422
            ? undefined
            : t("agentView.compact.failed", { msg: e.message }),
      };
    } finally {
      compacting.value = false;
    }
  }

  async function applyPolicy(mode: ConversationPolicyMode, turns?: number) {
    if (isDelegatedEmbed) return unsupported();
    if (!current.value) {
      if (pendingWorkspace.value !== null) {
        draftPolicyMode.value = mode;
        draftPolicyChosen.value = true;
        // A draft has no conversation to set the mode on, so the choice is
        // remembered for the Agent directly. Kept by the page alone it was lost
        // when the page was left before the first message, and the next draft
        // opened on the old mode. The status names the new default from here on.
        // Plan is this conversation's alone (the server refuses it as a default).
        if (isStudio && turns === undefined && mode !== "plan") {
          await platformApi.assistant.rememberApprovalMode(studioAgentId, mode);
          void assistantStatus.refresh();
        }
      }
      return;
    }
    // No success feedback of its own: the picker button already says which mode
    // is on (完全访问 in orange), which is exactly where the user is looking.
    await api.setPolicy(current.value, mode, turns);
  }

  async function pickPolicy(mode: ConversationPolicyMode) {
    if (mode === policy.value.mode) return;
    try {
      await applyPolicy(mode);
    } catch (err) {
      showFlash(t("agentView.flash.switchFailed", { msg: (err as Error).message }), "error");
    }
  }

  // Switching models keeps the conversation: every provider here speaks the same
  // wire format and thinking is not replayed, so there is nothing model-specific in
  // the transcript to translate.
  async function switchModel(id: string) {
    if (viewClosed.value) return;
    // An empty draft has no conversation to switch yet: the choice is kept and
    // sent with the first message, like the ask mode (walkthrough 8). Only one
    // of the models the picker offers; the server checks it again.
    if (!current.value) {
      if (pendingWorkspace.value === null || !canUse("model_selection")) return;
      if (pickerModels.value.some((m) => m.id === id && m.configured)) draftModel.value = id;
      return;
    }
    // The server validates the conversation's effective model policy. Other
    // tool permissions remain tied to the conversation's own capability binding.
    if (isStudio && !canSelectStudioModel(studioCapabilities.value, id)) {
      showFlash(
        t("uiCoverage.app.modelNotSelected"),
        "error",
      );
      return;
    }
    if (!canUse("model_selection")) return unsupported();
    try {
      const sid = current.value!;
      await api.setModel(sid, id);
      if (isStudio && current.value === sid && studioCapabilities.value) {
        studioCapabilities.value = { ...studioCapabilities.value, model: id };
      }
      // No success toast: the picker button shows the new model id.
    } catch (err) {
      const e = err as Error & { status?: number };
      showFlash(
        e.status === 409
          ? t("agentView.flash.modelBusy")
          : t("agentView.flash.switchFailed", { msg: e.message }),
        "error",
      );
    }
  }

  // The question card takes focus when it comes up — its options are answered
  // with the keyboard — so when the last one goes, focus is left on the page
  // body. Answered or skipped from this page, it goes back to where typing
  // continues; answered elsewhere (another tab, another member), focus is not
  // touched.
  let questionAnsweredHere = false;
  watch(() => stream.live.value.pending_user_inputs.length, (waiting, before) => {
    if (waiting || !before || !questionAnsweredHere) return;
    questionAnsweredHere = false;
    onApprovalClosed(true);
  });
  async function answerUserInput(e: QuestionAnswer) {
    if (isDelegatedEmbed) return unsupported();
    const sid = current.value;
    const scope = userInputScope.value;
    if (!sid || stream.switching.value || userInputPending.value[e.requestId] ||
      !stream.live.value.pending_user_inputs.some(q => q.request_id === e.requestId && q.revision === e.revision)) return;
    questionAnsweredHere = true;
    userInputPending.value = { ...userInputPending.value, [e.requestId]: true };
    userInputErrors.value = { ...userInputErrors.value, [e.requestId]: "" };
    try {
      await submitQuestionAnswer(sid, e);
    } catch (err) {
      if (current.value === sid && scope === userInputScope.value) {
        userInputErrors.value = { ...userInputErrors.value, [e.requestId]: t("userInput.failed", { msg: (err as Error).message }) };
      }
    } finally {
      if (current.value === sid && scope === userInputScope.value) userInputPending.value = { ...userInputPending.value, [e.requestId]: false };
    }
  }

  async function decide(e: { gateId: string; allow: boolean; args?: unknown; remember?: "tool" | "command" | "rule"; rule?: RuleSpec; reason?: string }) {
    if (isDelegatedEmbed) return unsupported();
    const sid = current.value;
    const scope = approvalScope.value;
    if (!sid || stream.switching.value || approvalPending.value[e.gateId] || !approvalGateIds.value.has(e.gateId)) return;
    approvalPending.value = { ...approvalPending.value, [e.gateId]: true };
    approvalErrors.value = { ...approvalErrors.value, [e.gateId]: "" };
    try {
      await api.decideGate(sid, e.gateId, e.allow, { args: e.args, remember: e.remember, ...(e.remember === "rule" && e.rule ? { rule: e.rule } : {}), ...(e.reason ? { reason: e.reason } : {}) });
    } catch (err) {
      if (current.value === sid && scope === approvalScope.value) {
        approvalErrors.value = { ...approvalErrors.value, [e.gateId]: t("gateCard.decisionFailed", { msg: (err as Error).message }) };
      }
    } finally {
      if (current.value === sid && scope === approvalScope.value) approvalPending.value = { ...approvalPending.value, [e.gateId]: false };
    }
  }

  async function updateGateClock(gateId: string, frozen: boolean) {
    if (isDelegatedEmbed) return unsupported();
    const sid = current.value;
    const scope = approvalScope.value;
    if (!sid || stream.switching.value || approvalPending.value[gateId] || !approvalGateIds.value.has(gateId)) return;
    approvalPending.value = { ...approvalPending.value, [gateId]: true };
    approvalErrors.value = { ...approvalErrors.value, [gateId]: "" };
    try {
      if (frozen) await api.freezeGate(sid, gateId);
      else await api.thawGate(sid, gateId);
    } catch (err) {
      if (current.value === sid && scope === approvalScope.value) approvalErrors.value = { ...approvalErrors.value, [gateId]: (err as Error).message };
    } finally {
      if (current.value === sid && scope === approvalScope.value) approvalPending.value = { ...approvalPending.value, [gateId]: false };
    }
  }

  // A steering message the run accepted but ended before delivering. Rather than
  // let it vanish, put the text back in the composer and say why it is there.
  watch(
    () => stream.undelivered.value,
    (texts) => {
      if (texts.length === 0) return;
      input.value = [input.value, ...texts].filter(Boolean).join("\n");
      stream.undelivered.value = [];
      showFlash(t("agentView.flash.steerUndelivered"));
      focusComposer();
    },
  );

  return {
    conversationLoading, policy, runCommand, compactSession, pickPolicy, switchModel, answerUserInput, decide,
    updateGateClock,
  };
}

export type CommandsApi = ReturnType<typeof useCommands>;
