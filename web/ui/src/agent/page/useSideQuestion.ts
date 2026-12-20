import { computed, nextTick, ref, watch } from "vue";
import { isDelegatedEmbed } from "@/api/delegated";
import { sideQuestionPossible } from "@/agent/sideQuestion";
import type { PageStateApi } from "./usePageState";
import type { RoomApi } from "./useRoom";
import type { ComposerTokensApi } from "./useComposerTokens";
import type { ComposerReferencesApi } from "./useComposerReferences";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "current" | "input" | "elementPicks" | "attachments" | "stream"> &
  Pick<RoomApi,
    "currentRoomBrief" | "roomViewer"> &
  Pick<ComposerTokensApi,
    "composerToken" | "composerShortcuts" | "composerSkills" | "composerMcps" | "composerOffices"> &
  Pick<ComposerReferencesApi,
    "focusComposer">;

/** The panel, as the page reaches it (SideQuestionPanel.vue's defineExpose). */
export interface SideQuestionPanelHandle {
  ask(question: string): void;
  /** Leaves words in the panel's field, to be asked with one Enter. */
  fill(question: string): void;
  focus(): void;
}

// The side question (parity 4): a question about the open conversation,
// answered in a panel above the message box and kept out of the
// conversation. Opened from the plus menu, the command palette, ⌘⇧Enter —
// which asks what is typed in the message box on the side instead of sending
// it into the run — or /btw and a question, typed in the box.
export function useSideQuestion(page: Needs) {
  const {
    current, input, elementPicks, attachments, stream, currentRoomBrief, roomViewer, composerToken, composerShortcuts,
    composerSkills, composerMcps, composerOffices, focusComposer,
  } = page;

  const sideQuestionOpen = ref(false);
  const sideQuestionPanel = ref<SideQuestionPanelHandle | null>(null);

  // The owner's own conversation, and nobody else's (sideQuestionPossible).
  const sideQuestionAvailable = computed(() => sideQuestionPossible({
    conversation: current.value, room: !!currentRoomBrief.value || roomViewer.value, embedded: isDelegatedEmbed,
  }));
  // Nothing said yet: nothing to ask about (the server would say "empty").
  const sideQuestionEmpty = computed(() => stream.messages.value.length === 0);

  // Another conversation: the thread belonged to the one left, and goes.
  watch(current, () => { sideQuestionOpen.value = false; });
  // Closed: the keyboard goes back to the message box.
  watch(sideQuestionOpen, (now, before) => { if (before && !now) void nextTick(() => focusComposer()); });

  /**
   * Opens the panel. A question is asked at once, or, with `ask` false, left
   * in the panel's field to be asked with one Enter.
   */
  async function openSideQuestion(question = "", ask = true): Promise<boolean> {
    if (!sideQuestionAvailable.value) return false;
    sideQuestionOpen.value = true;
    await nextTick();
    const panel = sideQuestionPanel.value;
    if (question.trim()) {
      if (ask) panel?.ask(question);
      else panel?.fill(question);
    }
    panel?.focus();
    return true;
  }

  // Nothing in the message box but words: no file, pick, reference or token.
  function boxHoldsOnlyWords(): boolean {
    return !composerToken.value && !elementPicks.value.length && !attachments.value.length && !composerShortcuts.value.length
      && !composerSkills.value.length && !composerMcps.value.length && !composerOffices.value.length;
  }

  /**
   * ⌘⇧Enter: what is typed in the message box, asked on the side instead of
   * sent into the conversation. Only plain words move: a draft holding a
   * file, a pick or a token stays where it is, and the panel opens empty —
   * as it does with nothing typed. So do the words of a conversation with
   * nothing said in it yet: there is nothing to ask about, and they are more
   * likely its first message.
   */
  function askSideFromComposer(): boolean {
    if (!sideQuestionAvailable.value) return false;
    const text = input.value.trim();
    if (text && boxHoldsOnlyWords() && !text.startsWith("/") && !sideQuestionEmpty.value) {
      input.value = "";
      void openSideQuestion(text);
    } else {
      void openSideQuestion();
    }
    return true;
  }

  /**
   * /btw: the words after it are asked on the side, and "/btw" alone opens
   * the side question (useCommands runs it). ⌘⇧Enter's rules hold: the
   * question is asked only when the box held nothing else and something has
   * been said in the conversation. Otherwise it waits in the panel's field,
   * one Enter away. The command's own words have left the message box by
   * now, as every command's do; whatever else the box held stays there.
   */
  function askSideFromSlash(question: string): boolean {
    if (!sideQuestionAvailable.value) return false;
    void openSideQuestion(question, boxHoldsOnlyWords() && !sideQuestionEmpty.value);
    return true;
  }

  return {
    sideQuestionOpen, sideQuestionPanel, sideQuestionAvailable, sideQuestionEmpty, openSideQuestion, askSideFromComposer,
    askSideFromSlash,
  };
}

export type SideQuestionApi = ReturnType<typeof useSideQuestion>;
