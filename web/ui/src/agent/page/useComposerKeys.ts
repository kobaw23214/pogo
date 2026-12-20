import { askHint } from "@/agent/webServiceAsks";
import { agentDisplayName } from "@/agent/superAssistantName";
import { computed, nextTick, ref, watch } from "vue";
import ApprovalBar from "@/components/ApprovalBar.vue";
import UserInputBar from "@/components/UserInputBar.vue";
import { composerHintKey, nextStepText } from "@/agent/composerText";
import { planIntent } from "@/agent/composerIntent";
import { trackFollowup } from "@/agent/followupTelemetry";
import { announce } from "@/agent/announcer";
import { isPlanRequest } from "@/agent/planDecision";
import { composerSuggestionAction, moveComposerSuggestion } from "@/agent/composerSuggestions";
import { completeComposerTextSkill, completeComposerTextMcp } from "@/agent/composerSlash";
import { mcpComposerPart, replaceComposerTypedText } from "@/agent/composerParts";
import { composerDraftWithToken } from "@/agent/composerTokens";
import { isDelegatedEmbed } from "@/api/delegated";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { ComposerTokensApi } from "./useComposerTokens";
import type { ComposerReferencesApi } from "./useComposerReferences";
import type { HubApi } from "./useHub";
import type { RoomChatApi } from "./useRoomChat";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "selectedSuggestionId" | "tokenPickerComposing" | "editingMcpID" | "composerParts" |
    "tokenPickerQuery" | "tokenPickerFocused" | "editingSkillID" | "composerLayout" | "inlineComposer" |
    "dismissedSuggestionInput" | "textareaSlashQuery" | "inputBox" | "input" | "tokenPickerSelection" |
    "composerFocused" | "composerCard" | "stream" | "studioAgent" | "current" | "elementPicks" |
    "attachments" | "t" | "busy" | "composerComposing" | "followupPick"> &
  Pick<RoomApi,
    "roomDecides" | "roomWaiting"> &
  Pick<ComposerTokensApi,
    "suggestionItems" | "suggestionQuery" | "updateInlineSelection" | "composerBody" | "composerToken" |
    "updateTextareaSelection" | "suggestionMenuVisible" | "measureSuggestionPopup" |
    "composerShortcuts" | "composerSkills" | "composerMcps" | "composerOffices"> &
  Pick<ComposerReferencesApi,
    "updateComposerParts" | "focusComposer"> &
  Pick<HubApi,
    "floatingConversationActive"> &
  Pick<RoomChatApi,
    "completeRoomMention">;

// Keys in the composer and on the waiting cards: suggestion keys, the placeholder and the hint
// under the composer, and the focus rules for the confirmation and question cards.
export function useComposerKeys(page: Needs) {
  const {
    selectedSuggestionId, tokenPickerComposing, editingMcpID, composerParts, tokenPickerQuery,
    tokenPickerFocused, editingSkillID, composerLayout, inlineComposer, dismissedSuggestionInput,
    textareaSlashQuery, inputBox, input, tokenPickerSelection, composerFocused, composerCard, stream,
    studioAgent, current, elementPicks, attachments, t, busy, composerComposing, followupPick, roomDecides,
    roomWaiting, suggestionItems, suggestionQuery, updateInlineSelection, composerBody, composerToken, updateTextareaSelection,
    suggestionMenuVisible, measureSuggestionPopup, composerShortcuts, composerSkills, composerMcps,
    composerOffices, updateComposerParts, focusComposer, floatingConversationActive, completeRoomMention
  } = page;

  function completeSuggestion(id = selectedSuggestionId.value, methods = false) {
    if (tokenPickerComposing.value) return;
    const selected = suggestionItems.value.find(item => item.id === id);
    if (!selected) return;
    if (methods && !selected.methodCount) return;
    if (methods && tokenPickerQuery.value !== null) {
      tokenPickerQuery.value = selected.mcp!.plugin_id + "/";
      return;
    }
    // Expand in place just like typing the package name and a slash, leaving
    // the surrounding prose, attachments and any edited token intact.
    const item = methods ? { ...selected, value: selected.value.trimEnd() + "/", mcp: undefined } : selected;
    if (item.kind === "mention") { completeRoomMention(item.value); return; }
    if (editingMcpID.value && item.mcp) {
      const id = editingMcpID.value, method = item.mcp;
      updateComposerParts(composerParts.value.map(part => part.type === "mcp" && part.id === id
        ? { ...mcpComposerPart(method.server, method.name, method.plugin_id), id } : part));
      editingMcpID.value = null; tokenPickerQuery.value = null; tokenPickerFocused.value = false;
      void nextTick(focusComposer); return;
    }
    if (editingSkillID.value && item.kind === "skill") {
      const id = editingSkillID.value, name = item.value.slice(7).trim();
      updateComposerParts(composerParts.value.map(part => part.type === "skill" && part.id === id ? { ...part, name, label: name } : part));
      editingSkillID.value = null; tokenPickerQuery.value = null; tokenPickerFocused.value = false;
      void nextTick(focusComposer); return;
    }
    // A command that becomes a chip replaces the whole box below. One that
    // stays words (/btw) is completed where it was typed, as a Skill's name
    // is: put back whole, the inline box would keep its caret where it was,
    // inside the command's name.
    const chip = item.kind === "command" && !item.noChip;
    if (composerLayout.value === "inline" && tokenPickerQuery.value === null && !chip) {
      if (inlineComposer.value?.completeSlash(item.value, item.kind === "skill" ? item.value.slice(7).trim() : undefined, item.mcp)) {
        dismissedSuggestionInput.value = null;
        void nextTick(updateInlineSelection);
        return;
      }
    }
    if (composerLayout.value === "top" && tokenPickerQuery.value === null && !chip) {
      const query = textareaSlashQuery.value;
      if (!query) return;
      let caret = query.from;
      if (item.kind === "skill" || item.mcp) {
        const parts = composerDraftWithToken(replaceComposerTypedText(composerParts.value, composerBody.value), composerToken.value);
        updateComposerParts(item.mcp ? completeComposerTextMcp(parts, query, item.mcp)
          : completeComposerTextSkill(parts, query, item.value.slice(7).trim()));
      } else {
        composerBody.value = composerBody.value.slice(0, query.from) + item.value + composerBody.value.slice(query.to);
        caret += item.value.length;
      }
      dismissedSuggestionInput.value = null;
      void nextTick(() => { focusComposer(); inputBox.value?.setSelectionRange(caret, caret); updateTextareaSelection(); });
      return;
    }
    const replacing = tokenPickerQuery.value !== null;
    const body = replacing ? composerBody.value : "";
    input.value = item.value + (replacing && (item.kind === "skill" || item.mcp) ? body : "");
    tokenPickerQuery.value = null;
    tokenPickerFocused.value = false;
    tokenPickerComposing.value = false;
    void nextTick(() => {
      focusComposer();
      const length = composerBody.value.length;
      inputBox.value?.setSelectionRange(replacing ? Math.min(tokenPickerSelection.value[0], length) : length, replacing ? Math.min(tokenPickerSelection.value[1], length) : length);
    });
  }
  function removeComposerToken() {
    const token = composerToken.value;
    if (!token) return;
    input.value = token.body;
    tokenPickerQuery.value = null;
    tokenPickerFocused.value = false;
    tokenPickerComposing.value = false;
    editingSkillID.value = null;
    editingMcpID.value = null;
    void nextTick(() => { focusComposer(); inputBox.value?.setSelectionRange(0, 0); });
  }
  function dismissSuggestions() {
    if (tokenPickerQuery.value !== null) {
      tokenPickerQuery.value = null;
      editingSkillID.value = null;
      editingMcpID.value = null;
      tokenPickerFocused.value = false;
      tokenPickerComposing.value = false;
      void nextTick(() => focusComposer());
    } else dismissedSuggestionInput.value = input.value;
  }
  watch([suggestionMenuVisible, input, tokenPickerQuery, floatingConversationActive], () => { void nextTick(measureSuggestionPopup); }, { flush: "post" });

  function handleSuggestionKey(e: KeyboardEvent): boolean {
    const suggestionAction = composerSuggestionAction(e, suggestionMenuVisible.value,
      suggestionItems.value.find(item => item.id === selectedSuggestionId.value), suggestionQuery.value, suggestionItems.value.length === 1);
    if (suggestionAction) {
      if (suggestionAction === "complete" && !suggestionItems.value.length && e.key === "Tab") return false;
      e.preventDefault();
      e.stopPropagation();
      if (suggestionAction === "next" || suggestionAction === "previous") selectedSuggestionId.value = moveComposerSuggestion(suggestionItems.value, selectedSuggestionId.value, suggestionAction === "next" ? 1 : -1);
      else if (suggestionAction === "complete") completeSuggestion();
      else if (suggestionAction === "methods") completeSuggestion(selectedSuggestionId.value, true);
      else if (suggestionAction === "dismiss") dismissSuggestions();
      return true;
    }
    return false;
  }
  function onTokenPickerKeydown(e: KeyboardEvent) {
    if (e.isComposing || tokenPickerComposing.value || e.keyCode === 229) return;
    handleSuggestionKey(e);
  }
  function composerHoldsFocus(): boolean {
    const active = typeof document === "undefined" ? null : document.activeElement;
    return composerFocused.value || !!active && !!composerCard.value?.contains(active);
  }
  // Give the composer focus back once it can take it: now, or when the stream
  // has finished switching sessions. Never from something else that has since
  // been focused on purpose.
  function returnFocusToComposer() {
    const stop = watch(() => stream.switching.value, switching => {
      if (switching) return;
      void nextTick(() => {
        stop();
        const active = document.activeElement;
        if (!active || active === document.body || composerCard.value?.contains(active)) focusComposer();
      });
    }, { immediate: true, flush: "post" });
  }
  // Who a message goes to, for the composer's one-line placeholder.
  const composerAgentName = computed(() => agentDisplayName(studioAgent.value, t) || "Pogo");
  // The confirmation card above the composer (ApprovalBar). With one waiting and
  // nothing drafted, Enter and Esc in the composer answer it: the composer is
  // where the keyboard already is, and Enter on an empty box does nothing else.
  // Any draft at all keeps the keys for the draft.
  const approvalBar = ref<InstanceType<typeof ApprovalBar> | null>(null);
  const userInputBar = ref<InstanceType<typeof UserInputBar> | null>(null);
  // The assistant conversation's card for a session it handed work to
  // (AssistantApprovals): the same card above the same composer, so the same
  // keys. The conversation's own card comes first when both are up.
  const assistantApprovals = ref<{ answer(key: "Enter" | "Escape"): boolean; focus(): boolean; readonly risky: boolean; readonly gates: number } | null>(null);
  const assistantGates = computed(() => (isDelegatedEmbed ? 0 : assistantApprovals.value?.gates ?? 0));
  // Whether each card is on show above the composer (the template's conditions).
  const questionShown = computed(() => !isDelegatedEmbed && !!current.value && !stream.switching.value && stream.live.value.pending_user_inputs.length > 0 && roomDecides.value);
  const approvalShown = computed(() => !isDelegatedEmbed && !!current.value && !stream.switching.value && stream.live.value.pending_gates.length > 0);
  const composerDraftEmpty = computed(() => !(input.value.trim() || composerToken.value || elementPicks.value.length || attachments.value.length ||
    composerShortcuts.value.length || composerSkills.value.length || composerMcps.value.length || composerOffices.value.length));
  // The box's name for a screen reader, said rather than shown: the box has no
  // placeholder of its own any more (an empty composer is empty).
  const composerLabel = computed(() => t("agentView.composer.placeholder", { name: composerAgentName.value }));
  // The likeliest next message, offered in the empty box in the placeholder's
  // grey: the one of this turn's follow-up chips that may be said unread
  // (FollowupPick.nextStep — for generated chips the server names it, and
  // names none when every chip carries an address nobody typed). Tab fills it in without
  // sending, and says so (the focus stays put, so nothing else would tell a
  // screen reader the box changed); Esc, typing, or sending something else
  // puts it away until the next turn brings another. Tab does this only while
  // the box is empty and the suggestion shows; otherwise it moves focus. Not →:
  // a screen reader exploring the empty box with the arrows would fill it.
  const nextStepDismissed = ref("");
  const nextStepKey = computed(() => {
    const pick = followupPick.value, chip = pick?.nextStep;
    return pick && chip ? `${current.value ?? ""}:${pick.messageId}:${chip.prompt || chip.title}` : "";
  });
  const composerNextStep = computed(() => isDelegatedEmbed ? "" : nextStepText({
    chip: followupPick.value?.nextStep,
    draftEmpty: composerDraftEmpty.value,
    busy: busy.value,
    waiting: approvalShown.value || questionShown.value,
    dismissed: !!nextStepKey.value && nextStepDismissed.value === nextStepKey.value,
  }));
  // Typing puts it away for the turn: clearing what was typed does not bring it back.
  watch(input, (value) => { if (value.trim() && nextStepKey.value) nextStepDismissed.value = nextStepKey.value; });
  function fillNextStep(): boolean {
    const plan = planIntent({ text: composerNextStep.value });
    if (plan.kind === "rejected") return false;
    const pick = followupPick.value;
    if (pick) trackFollowup("followup.pick", { source: pick.source, index: pick.nextStepIndex });
    nextStepDismissed.value = nextStepKey.value;
    input.value = plan.text;
    announce(t("agentView.composer.nextStepFilled", { text: plan.text }));
    void nextTick(() => {
      focusComposer();
      const box = inputBox.value;
      if (box && document.activeElement === box) box.setSelectionRange(box.value.length, box.value.length);
    });
    return true;
  }
  function acceptNextStepKey(e: KeyboardEvent): boolean {
    if (!composerNextStep.value || e.shiftKey || e.metaKey || e.ctrlKey || e.altKey) return false;
    if (e.key === "Tab") {
      if (!fillNextStep()) return false;
      e.preventDefault();
      return true;
    }
    if (e.key === "Escape") {
      nextStepDismissed.value = nextStepKey.value;
      e.preventDefault();
      return true;
    }
    return false;
  }
  // The line under the composer names the keys that do something right now
  // (board 45). With a card waiting that is the card's keys: Enter and Esc
  // answer a confirmation from the empty box, and Shift+Tab goes to either card.
  const composerHint = computed(() => {
    // In a group, a confirmation someone else answers is not this composer's to announce.
    const own = approvalShown.value && !roomWaiting.value ? stream.live.value.pending_gates.length : 0;
    const gates = own || assistantGates.value;
    // The card above the composer is a plan when the request it shows carries one (PlanCard); the line then says so.
    const plan = questionShown.value && isPlanRequest(stream.live.value.pending_user_inputs[0]);
    const risky = own ? !!approvalBar.value?.risky : !!assistantApprovals.value?.risky;
    const key = composerHintKey({ gates, risky, question: questionShown.value, plan, draftEmpty: composerDraftEmpty.value, busy: busy.value && !isDelegatedEmbed });
    // A swap of a Web service is answered with its own words (board 54).
    const swapKey = own && approvalBar.value?.swap && (key === "hintGate" || key === "hintGateRisky") ? `webServiceSteps.hint.${key === "hintGate" ? "swap" : "swapRisky"}` : "";
    // So is what an Agent asks of its owner: "Enter 重启 · Esc 先不重启" (board 60).
    const askArgs = own && (key === "hintGate" || key === "hintGateRisky") ? approvalBar.value?.askArgs : undefined;
    const line = askArgs ? askHint(askArgs, gates) : t(swapKey || `agentView.composer.${key}`, { n: gates }, Math.max(gates, 1));
    // With a next step on offer, its key comes first.
    return composerNextStep.value ? `${t("agentView.composer.hintNextStep")} · ${line}` : line;
  });
  // Shift+Tab from the composer goes straight to the card that is waiting — the
  // confirmation first, it is the nearer one — whatever else sits between them.
  // Leaving the card is ordinary Tab order, and answering it brings focus back.
  function focusWaitingCard(e: KeyboardEvent): boolean {
    if (e.key !== "Tab" || !e.shiftKey || e.metaKey || e.ctrlKey || e.altKey) return false;
    const moved = (approvalShown.value && approvalBar.value?.focus()) || (questionShown.value && userInputBar.value?.focus()) ||
      (assistantGates.value > 0 && assistantApprovals.value?.focus());
    if (!moved) return false;
    e.preventDefault();
    return true;
  }
  const lastSendAt = { value: 0 };
  function answerGateFromComposer(e: KeyboardEvent): boolean {
    if (e.key !== "Enter" && e.key !== "Escape") return false;
    const bar = approvalBar.value ?? (assistantGates.value > 0 ? assistantApprovals.value : null);
    if (e.shiftKey || e.metaKey || e.ctrlKey || e.altKey || e.repeat || !bar) return false;
    if (!composerDraftEmpty.value) return false;
    // "Send, Enter again" is a habit; the second press must not answer a card.
    if (Date.now() - lastSendAt.value < 800) { e.preventDefault(); return true; }
    if (!bar.answer(e.key)) return false;
    e.preventDefault();
    return true;
  }
  // Answered from inside the card — a click, or Tab and Enter: the card is gone
  // and focus with it, so it goes back to where typing continues. Not when
  // something else has been focused on purpose in the meantime.
  function onApprovalClosed(focused: boolean) {
    if (!focused) return;
    void nextTick(() => {
      const active = document.activeElement;
      if (!active || active === document.body || !active.isConnected) focusComposer();
    });
  }
  function onInlineKeydown(e: KeyboardEvent) {
    if (e.isComposing || composerComposing.value || e.keyCode === 229) return;
    if (acceptNextStepKey(e)) return;
    if (handleSuggestionKey(e)) return;
    if (focusWaitingCard(e)) return;
    answerGateFromComposer(e);
  }

  // A focused chip deletes itself — the keyboard path the × button already
  // covers, on the tag-input convention that Backspace/Delete remove the
  // focused chip. Focus then returns to the composer, where the next Backspace
  // would take the (new) last chip: deliberate presses, one chip each.
  function onChipKey(e: KeyboardEvent, i: number) {
    if (e.key !== "Backspace" && e.key !== "Delete") return;
    e.preventDefault();
    elementPicks.value.splice(i, 1);
    nextTick(() => focusComposer());
  }

  return {
    completeSuggestion, removeComposerToken, handleSuggestionKey, onTokenPickerKeydown, composerHoldsFocus,
    returnFocusToComposer, approvalBar, assistantApprovals, userInputBar, questionShown, approvalShown, composerLabel,
    composerNextStep, fillNextStep, acceptNextStepKey,
    composerHint, focusWaitingCard, lastSendAt, answerGateFromComposer, onApprovalClosed, onInlineKeydown,
    onChipKey,
  };
}

export type ComposerKeysApi = ReturnType<typeof useComposerKeys>;
