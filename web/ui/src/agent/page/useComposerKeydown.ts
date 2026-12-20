import { nextTick } from "vue";
import type { PageStateApi } from "./usePageState";
import type { AttachmentsApi } from "./useAttachments";
import type { ComposerTokensApi } from "./useComposerTokens";
import type { ComposerReferencesApi } from "./useComposerReferences";
import type { ComposerKeysApi } from "./useComposerKeys";
import type { SendApi } from "./useSend";

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "composerComposing" | "inputBox" | "composerTokenControl" | "input" | "elementPicks" |
    "attachments"> &
  Pick<AttachmentsApi,
    "removeAttachment"> &
  Pick<ComposerTokensApi,
    "composerToken"> &
  Pick<ComposerReferencesApi,
    "focusComposer"> &
  Pick<ComposerKeysApi,
    "handleSuggestionKey" | "focusWaitingCard" | "answerGateFromComposer" | "acceptNextStepKey"> &
  Pick<SendApi,
    "send">;

// The composer's keydown: suggestions, the waiting cards, Enter to send, and Backspace into a
// token or the last attachment.
export function useComposerKeydown(page: Needs) {
  const {
    composerComposing, inputBox, composerTokenControl, input, elementPicks, attachments, removeAttachment,
    composerToken, focusComposer, handleSuggestionKey, focusWaitingCard, answerGateFromComposer, acceptNextStepKey, send
  } = page;

  function onKeydown(e: KeyboardEvent) {
    if (e.isComposing || composerComposing.value || e.keyCode === 229) return;
    if (acceptNextStepKey(e)) return;
    if (handleSuggestionKey(e)) return;
    if (focusWaitingCard(e)) return;
    if (answerGateFromComposer(e)) return;
    if (e.key === "Backspace" && !e.repeat && !e.ctrlKey && !e.metaKey && !e.altKey && composerToken.value && inputBox.value?.selectionStart === 0 && inputBox.value?.selectionEnd === 0) {
      e.preventDefault();
      composerTokenControl.value?.focus();
      return;
    }
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      void send();
    }
    // The chip convention: Backspace on an empty composer deletes the last chip
    // instead of doing nothing. One press, one chip — the Cursor backspace
    // incidents came from a shortcut that cleared them all at once, and a held
    // key (keydown repeats) would machine-gun the same way, so repeat is exempt.
    // Element picks go first (they predate attachments and stay the inner row),
    // then attachments.
    if (e.key === "Backspace" && !e.repeat && !input.value) {
      if (elementPicks.value.length) {
        e.preventDefault();
        elementPicks.value.pop();
        nextTick(() => focusComposer());
      } else if (attachments.value.length) {
        e.preventDefault();
        const last = attachments.value[attachments.value.length - 1];
        removeAttachment(last.key);
        nextTick(() => focusComposer());
      }
    }
  }

  return {
    onKeydown,
  };
}

export type ComposerKeydownApi = ReturnType<typeof useComposerKeydown>;
