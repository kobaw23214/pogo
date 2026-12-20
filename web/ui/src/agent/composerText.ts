// Which words the composer shows, decided apart from the page so the rule can
// be read and tested on its own. The page supplies the facts and translates
// the key (agentView.composer.*).

/**
 * The box shows no placeholder of its own: an empty composer is empty. What it
 * may show, in the placeholder's grey, is the likeliest next message — the
 * first of this turn's follow-up chips — offered while there is nothing in
 * the box and nothing else is asking for it; Tab (or → at the end) fills it
 * in. "" when there is nothing to offer.
 */
export interface NextStepState {
  /** The first follow-up chip of the turn just answered, if there is one. */
  chip?: { prompt?: string | null; title?: string | null } | null;
  /** Nothing is drafted — no text, no attachment, no token. */
  draftEmpty: boolean;
  /** A run is going. */
  busy: boolean;
  /** A confirmation or a question is waiting above the composer. */
  waiting: boolean;
  /** This turn's suggestion was used, dismissed with Esc, or typed over. */
  dismissed: boolean;
}

export function nextStepText(state: NextStepState): string {
  if (!state.draftEmpty || state.busy || state.waiting || state.dismissed) return "";
  return (state.chip?.prompt || state.chip?.title || "").trim();
}

export interface ComposerHintState {
  /** Confirmations waiting above the composer that this viewer answers. */
  gates: number;
  /** The confirmation on show is a risky one: Enter declines it. */
  risky: boolean;
  /** A question is waiting above the composer for this viewer. */
  question: boolean;
  /** What is waiting there is a plan to decide on, not a question to answer. */
  plan?: boolean;
  /** Nothing is drafted — no text, no attachment, no token. */
  draftEmpty: boolean;
  busy: boolean;
}

/**
 * The line under the composer names the keys that do something right now
 * (board 45). A card waiting takes the line over, a confirmation before a
 * question because it is the one Enter and Esc act on:
 *
 *   hintGate / hintGateRisky  the box is empty, so Enter and Esc answer the card;
 *   hintGateDraft             something is drafted: Enter sends it, the card is a Shift+Tab away;
 *   hintQuestion / hintPlan   a question, or a plan to decide on: Shift+Tab goes to it;
 *   hintBusy / hint           otherwise, what Enter does with a message.
 */
export function composerHintKey(state: ComposerHintState): "hintGate" | "hintGateRisky" | "hintGateDraft" | "hintQuestion" | "hintPlan" | "hintBusy" | "hint" {
  if (state.gates > 0) {
    if (!state.draftEmpty) return "hintGateDraft";
    return state.risky ? "hintGateRisky" : "hintGate";
  }
  if (state.question) return state.plan ? "hintPlan" : "hintQuestion";
  return state.busy ? "hintBusy" : "hint";
}
