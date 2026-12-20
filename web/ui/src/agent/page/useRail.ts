import { computed, nextTick, onBeforeUnmount, ref, watch } from "vue";
import { scrollMotion } from "@/agent/reducedMotion";
import { activityContainsSelection } from "@/agent/activityReading";
import { useResizeObserver } from "@vueuse/core";
import { followEnd, gapBelow, stillFollowing } from "@/agent/followEnd";
import { railCurrentEntry } from "@/agent/railTicks";
import { railMessages, railAnswerPreview, type RailMessage } from "@/agent/railContent";
import { composerDisplayText } from "@/agent/composerParts";
import { blocksComposerParts } from "@/agent/orderedInput";
import { skillMessageBlock } from "@/agent/composerTokens";
import { parseReportRequest } from "@/agent/workReport";
import { isAssistantConversation } from "@/agent/assistantMode";
import type { AssistantStatusSource } from "@/agent/assistantStatus";
import type { UserItem } from "@/agent/timeline";
import type { PageStateApi } from "./usePageState";
import type { StudioEntryApi } from "./useStudioEntry";

// ── Turn rail ─────────────────────────────────────────────────────────────
// One entry per person's question (ui-details 31): the rail draws them as a short
// stack of ticks and opens into the list of questions (ConversationRail.vue).
// Positions are measured from the rendered .ask elements rather than
// estimated from message counts, because a turn's height is whatever the
// tools made it. Membership comes from railMessages so host notices never
// enter either the ticks, the question list or its accessible count.
type RailMarker = "question" | "skill";

interface RailDot {
  id: string;
  index: number;
  /** Where the turn starts: topPx is its scroll offset, topPct the same as a share of the conversation. */
  topPct: number;
  topPx: number;
  question: string;
  /** The answers that followed the question: the card's preview, read only when shown (railAnswerOf). */
  turns: RailMessage["turns"];
  marker: RailMarker;
  /** Send time of the user message, epoch ms; absent on old transcripts. */
  ts?: number;
}

/** What this area reads from the ones before it. */
type Needs = Pick<PageStateApi,
    "scroller" | "stickToBottom" | "scrollIntentUntil" | "exchanges" | "managedChat" | "sessions" | "current"> &
  Pick<StudioEntryApi, "personalAssistant"> &
  { assistantStatus: Pick<AssistantStatusSource, "router"> };

// Scrolling the conversation: sticking to the bottom, jumping to the latest turn, and the rail
// of turn markers.
export function useRail(page: Needs) {
  const {
    scroller, stickToBottom, scrollIntentUntil, exchanges, managedChat, sessions, current, personalAssistant, assistantStatus
  } = page;

  function onScroll() {
    const el = scroller.value;
    if (!el) return;
    const selecting = activityContainsSelection(el);
    // The event of a move that following the end made, or of the browser's
    // own step down as the column changed (agent/followEnd.ts): nothing has
    // moved the scroller up from where following put it, so the reader has
    // gone nowhere, however far the end has moved on since. Content that grows
    // in two steps lands its second step before this event arrives; the end is
    // followed there too. A reader who is scrolling is never second-guessed.
    if (stickToBottom.value && !selecting && Date.now() > scrollIntentUntil.value && stillFollowing(el)) {
      if (gapBelow(el) > 1) followEnd(el);
      updateRail();
      return;
    }
    // Only a user scroll can resume following after reading or a disclosure.
    // Folding content can itself produce a scroll event near the bottom.
    if ((stickToBottom.value || Date.now() <= scrollIntentUntil.value) && !selecting) {
      stickToBottom.value = gapBelow(el) < 80;
    }
    updateRail();
  }
  function onConversationScrollIntent(event: Event) {
    if (typeof KeyboardEvent !== "undefined" && event instanceof KeyboardEvent && !["ArrowDown", "ArrowUp", "PageDown", "PageUp", "Home", "End", " "].includes(event.key)) return;
    if (typeof PointerEvent !== "undefined" && event instanceof PointerEvent && event.target !== scroller.value) return;
    scrollIntentUntil.value = Date.now() + 700;
  }

  // jumpToLatest is the pill's click: smooth rather than instant, because the
  // travel is what tells the reader where "the latest" sits relative to what
  // they were reading. Landing inside the 80px threshold re-arms stickToBottom
  // through the ordinary onScroll path — no separate flag to keep in sync.
  function jumpToLatest() {
    const el = scroller.value;
    if (!el) return;
    scrollIntentUntil.value = Date.now() + 700;
    el.scrollTo({ top: el.scrollHeight, behavior: scrollMotion() });
    // Turns that had never been drawn take their real height as the scroll
    // passes them (content-visibility), so the end may have moved by the time
    // the scroll stops: finish there, and following resumes.
    const finish = () => {
      clearTimeout(fallback);
      el.removeEventListener("scrollend", finish);
      if (el.scrollHeight - el.clientHeight - el.scrollTop <= 2) return;
      scrollIntentUntil.value = Date.now() + 700;
      el.scrollTop = el.scrollHeight;
    };
    el.addEventListener("scrollend", finish, { once: true });
    const fallback = setTimeout(finish, 1500);
  }

  // Which glyph an entry gets, from the same parsers the transcript uses — the
  // rail and the card above it must agree on what a message is.
  function railMarker(text: string): RailMarker {
    if (skillMessageBlock(text)) return "skill";
    return "question";
  }

  const convInner = ref<HTMLElement | null>(null);
  // The end of the conversation is below what can be seen (walkthrough 44):
  // the way back to it is offered only then. A reader who scrolled up and then
  // folded the steps away until it all fits has nothing to go back to.
  const endBelow = ref(false);
  // Membership follows the same projection as the transcript, not a layout observation.
  // The server replaces an optimistic id in place, which need not change either count or height.
  const messages = computed(() => railMessages(exchanges.value));
  const positions = ref(new Map<string, { topPx: number; topPct: number }>());
  const railDots = computed<RailDot[]>(() => messages.value.map(({ user, turns }, index) => {
    const { question, marker } = questionOf(user.id, user);
    return {
      id: user.id, index, question, marker, ts: user.ts,
      turns,
      topPx: positions.value.get(user.id)?.topPx ?? 0,
      topPct: positions.value.get(user.id)?.topPct ?? 0,
    };
  }));
  const railActive = ref(-1);
  const contentToViewport = ref(0);

  const railEntries = computed(() => railDots.value.map(dot => ({ dot })));
  const railQuestionCount = computed(() => railDots.value.length);
  // An assistant keeps one conversation going — "我的助理", and an Agent's own
  // in assistant mode — and its first question can already be a long answer,
  // or a hand-off whose replies come back under it. Offer the way back to the
  // question as soon as the conversation scrolls; a session's rail waits for
  // four questions (ui-details 31).
  const assistantConversation = computed(() => personalAssistant.value ||
    isAssistantConversation(managedChat, sessions.value, current.value, assistantStatus.router.value));
  const railVisible = computed(() => assistantConversation.value
    ? railQuestionCount.value > 0 && contentToViewport.value > 1
    : railQuestionCount.value >= 4 && contentToViewport.value > 1.2);

  /** The entry the viewport is in: its place in railEntries, -1 above the first. */
  const railActiveEntry = computed(() => railCurrentEntry(railEntries.value.length, railActive.value, !endBelow.value));

  let railRaf = 0;
  // rAF batching: streaming and card expansion change heights far more often
  // than the eye needs.
  function scheduleRailCompute() {
    if (railRaf) return;
    railRaf = requestAnimationFrame(() => {
      railRaf = 0;
      computeRail();
    });
  }

  function railQuestion(text: string): string {
    // A /skill invocation's raw text is the whole instruction sheet; the useful
    // preview is the invocation line.
    const skill = skillMessageBlock(text);
    // A /report request reads as the request it asks for, not its tag.
    const plain = skill ? `/skill:${skill.name} ${skill.trailing}` : parseReportRequest(text)?.text ?? text;
    return plain.replace(/\s+/g, " ").trim();
  }

  // A question's preview and marker, worked out once per message: the rail is
  // recomputed every time the conversation's height changes — while an answer
  // streams in, and while a long conversation's turns take their real height
  // as they are scrolled to — and parsing every question again each time was
  // most of what that cost on a slow machine.
  const questionCache = new Map<string, { text: string; content?: UserItem["orderedContent"]; question: string; marker: RailMarker }>();
  function questionOf(id: string, user: UserItem) {
    const text = user?.text ?? "";
    const cached = questionCache.get(id);
    if (cached && cached.text === text && cached.content === user?.orderedContent) return cached;
    const entry = {
      text,
      content: user?.orderedContent,
      question: railQuestion(user?.orderedContent ? composerDisplayText(blocksComposerParts(user.orderedContent)) : text),
      marker: railMarker(text),
    };
    questionCache.set(id, entry);
    return entry;
  }

  const answerCache = new Map<string, { texts: string[]; preview: string }>();
  function answerOf(id: string, turns: RailMessage["turns"]): string {
    const cached = answerCache.get(id);
    if (cached && cached.texts.length === turns.length && turns.every((turn, i) => turn.text === cached.texts[i])) return cached.preview;
    const preview = railAnswerPreview(turns);
    answerCache.set(id, { texts: turns.map(turn => turn.text), preview });
    return preview;
  }

  function computeRail() {
    const body = scroller.value;
    if (!body) return;
    const bodyRect = body.getBoundingClientRect();
    const total = body.scrollHeight || 1;
    contentToViewport.value = body.clientHeight > 0 ? body.scrollHeight / body.clientHeight : 0;
    const users = new Set(messages.value.map(item => item.user.id));
    // Another conversation, or messages gone: what was cached for them goes too.
    if (questionCache.size > users.size * 2) for (const id of questionCache.keys()) if (!users.has(id)) questionCache.delete(id);
    if (answerCache.size > users.size * 2) for (const id of answerCache.keys()) if (!users.has(id)) answerCache.delete(id);
    const anchors = new Map(Array.from(body.querySelectorAll<HTMLElement>(".ask, .ask-retry, [data-message-id]"), el => [el.dataset.mid, el]));
    const measured = new Map<string, { topPx: number; topPct: number }>();
    for (const { user } of messages.value) {
      const el = anchors.get(user.id);
      if (!el) continue;
      // The turn's box, not the question's: a turn off screen is skipped
      // (content-visibility), and asking where something inside it is makes
      // the browser lay that turn out again — for every turn, on every
      // change of height while an answer streams in. The turn starts with
      // its question, so the dot and the jump land the same.
      const anchor = el.matches(".ask, .ask-retry") ? el.closest<HTMLElement>(".turn") ?? el : el;
      const top = anchor.getBoundingClientRect().top - bodyRect.top + body.scrollTop;
      measured.set(user.id, {
        topPx: top,
        topPct: Math.min(100, Math.max(0, (top / total) * 100)),
      });
    }
    positions.value = measured;
    updateRail();
  }

  // The active dot is the last one at or above a line 80px below the viewport
  // top. This runs on every scroll event and writes one number, which changes
  // only when the reader crosses into another turn: nothing else on the rail
  // may follow the scroll position, or the rail is redrawn every frame.
  function updateRail() {
    const body = scroller.value;
    if (!body) return;
    endBelow.value = gapBelow(body) > 2;
    const st = body.scrollTop;
    let ai = -1;
    for (const d of railDots.value) {
      if (d.topPx <= st + 80) ai = d.index;
      else break;
    }
    railActive.value = ai;
  }

  function jumpToTurn(d: RailDot) {
    // Measure after any pending rendering; a live question can arrive before the observer fires.
    computeRail();
    stickToBottom.value = false;
    scrollIntentUntil.value = Date.now() + 700;
    const top = positions.value.get(d.id)?.topPx ?? d.topPx;
    scroller.value?.scrollTo({ top: Math.max(0, top - 12), behavior: scrollMotion() });
  }

  // New items move every dot below them; everything else (streaming text, card
  // folds, window resizes) shows up as a change in the inner content's height.
  watch(
    [() => messages.value.map(item => item.user.id).join("\0"), () => exchanges.value.map(item => item.id).join("\0"), convInner],
    () => nextTick(scheduleRailCompute),
  );
  useResizeObserver(convInner, scheduleRailCompute);
  // A changing viewport can make the transcript start or stop overflowing.
  useResizeObserver(scroller, scheduleRailCompute);
  onBeforeUnmount(() => {
    if (railRaf) cancelAnimationFrame(railRaf);
  });

  function activityReadingProtected(): boolean {
    return activityContainsSelection(scroller.value) || !!scroller.value?.querySelector("[data-reading-output='true']");
  }

  // The opening of a question's answer for its card. Asked for by the rows of the open
  // list alone, so a streaming answer is not read again on every delta while nobody looks.
  function railAnswerOf(dot: RailDot): string {
    return answerOf(dot.id, dot.turns);
  }

  return {
    onScroll, onConversationScrollIntent, jumpToLatest, convInner, endBelow, railVisible, railEntries, railActiveEntry,
    railQuestionCount, scheduleRailCompute, jumpToTurn, railAnswerOf, activityReadingProtected,
  };
}

export type RailApi = ReturnType<typeof useRail>;
