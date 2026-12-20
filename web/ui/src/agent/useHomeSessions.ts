import { computed, onScopeDispose, ref, watch } from "vue";
import { api } from "@/api/client";
import type { SessionHit, SessionInfo } from "@/api/types";
import type { PlatformAgent } from "./platformTypes";
import { HOME_RECENT_MAX, HOME_RECENT_PAGE, foundConversations, reachedBack, recentConversationPage, recentConversations, recentSettled, type HomeSession } from "./homeSessions";

// The Agents page's conversations, read for it (agent/homeSessions.ts says
// what is listed): the recent ones when the page is shown and when the person
// comes back to its tab; the found ones a moment after typing stops; and
// which of those are running or wait on the person, while any is running.

/** One page of the account-wide list. Most accounts' recent five are in it. */
const PAGE = 30;
/** Pages read for one listing — the first one, or one 查看全部. Past this the
 *  list shows what it has and the button stays: older pages cost more than
 *  they give (an account whose newest rows are pinned or group conversations). */
const MAX_PAGES = 4;
/** Coming back to the tab reads again, but not more often than this. */
const REFRESH_GAP_MS = 5000;
/** While a listed conversation is running, how often its state is asked. */
const BUSY_POLL_MS = 4000;
/** Typing stops for this long before the search is sent (the palette's delay). */
const SEARCH_DELAY_MS = 250;
/** Asked of the search: more than is shown, since some hits are not listed here. */
const SEARCH_LIMIT = 30;

const tooLong = (issue: unknown) => (issue as { code?: unknown } | null)?.code === "search_query_too_long";

export function useHomeSessions(source: () => { agents: readonly PlatformAgent[]; active: boolean; query: string }) {
  /** What the list's pages gave; null until the first answer. */
  const rows = ref<SessionInfo[] | null>(null);
  const recentMax = ref(HOME_RECENT_MAX);
  const nextCursor = ref<string>();
  const loadingMore = ref(false);
  const moreError = ref<string | null>(null);
  /** The search's latest answer and what it was for; null when nothing is typed. */
  const answer = ref<{ query: string; hits: SessionHit[]; tooLong: boolean } | null>(null);
  const searching = ref(false);
  /** Which conversations run now and which wait on the person (the activity poll). */
  const activity = ref<{ busy: Set<string>; waiting: Set<string> } | null>(null);
  let disposed = false;

  // A row's state: the list's "busy" until the activity poll has answered,
  // then the poll's, which also says which ones wait on the person.
  function withState<T extends HomeSession>(row: T): T {
    const now = activity.value;
    if (!now) return row;
    return { ...row, session: { ...row.session, busy: now.busy.has(row.session.id) }, waiting: now.waiting.has(row.session.id) };
  }
  const recentPage = computed(() => recentConversationPage(rows.value ?? [], source().agents, !!nextCursor.value, recentMax.value));
  const recent = computed(() => recentPage.value.recent.map(withState));
  const hasMore = computed(() => recentPage.value.hasMore);
  const found = computed(() => (answer.value ? foundConversations(answer.value.hits, source().agents, answer.value.query).map(withState) : []));
  /** What the found list on show was searched for; "" when there is none. */
  const foundFor = computed(() => answer.value?.query ?? "");
  const foundTooLong = computed(() => !!answer.value?.tooLong);
  const anyBusy = computed(() => recent.value.some((row) => row.session.busy) || found.value.some((row) => row.session.busy));

  // ── The recent ones ──────────────────────────────────────────────────────

  let listSeq = 0;
  let listAbort: AbortController | undefined;
  let lastRead = 0;

  async function readRecent() {
    // A background refresh must not interrupt the page the person asked for.
    if (loadingMore.value) return;
    const mine = ++listSeq;
    listAbort?.abort();
    const abort = new AbortController();
    listAbort = abort;
    lastRead = Date.now();
    try {
      let all: SessionInfo[] = [];
      let cursor: string | undefined;
      // Read one extra eligible conversation so "more" is known even when
      // later server pages contain only rows this page does not list.
      const target = recentMax.value + 1;
      for (let page = 0; page < MAX_PAGES; page++) {
        const res = await api.sessionPage(PAGE, cursor, abort.signal);
        if (mine !== listSeq || disposed) return;
        all = all.concat(res.sessions);
        cursor = res.next;
        if (recentSettled(recentConversations(all, source().agents, target), !!cursor, reachedBack(all), target)) break;
      }
      rows.value = all;
      nextCursor.value = cursor;
      moreError.value = null;
      // Which of them run and wait: asked at once, not on the next round.
      followRuns(0);
    } catch {
      // The list is a convenience: without it the page is the Agents it
      // always was. A refresh that failed keeps what was shown.
      if (mine === listSeq && !disposed && rows.value === null) rows.value = [];
    }
  }

  async function loadMore(): Promise<boolean> {
    if (disposed || !source().active || source().query.trim() || loadingMore.value || !hasMore.value) return false;
    const mine = ++listSeq;
    listAbort?.abort();
    const abort = new AbortController();
    listAbort = abort;
    loadingMore.value = true;
    moreError.value = null;
    const max = recentMax.value + HOME_RECENT_PAGE;
    const target = max + 1;
    try {
      let all = rows.value ?? [];
      let cursor = nextCursor.value;
      for (let page = 0; page < MAX_PAGES && cursor && !recentSettled(recentConversations(all, source().agents, target), true, reachedBack(all), target); page++) {
        const res = await api.sessionPage(PAGE, cursor, abort.signal);
        if (mine !== listSeq || disposed) return false;
        all = all.concat(res.sessions);
        cursor = res.next;
        // Keep successful pages on a later failure. Retry starts at the
        // failed cursor, while the visible list keeps its previous length.
        rows.value = all;
        nextCursor.value = cursor;
      }
      recentMax.value = max;
      followRuns(0);
      return true;
    } catch (issue) {
      if (mine === listSeq && !disposed) moreError.value = issue instanceof Error ? issue.message : String(issue);
      return false;
    } finally {
      if (mine === listSeq) loadingMore.value = false;
    }
  }

  // ── Running and waiting ─────────────────────────────────────────────────
  //
  // The cheap poll (ids from memory), while something shown is running; when
  // a recent one has finished, the list is read once more, for its new time
  // and place.

  let runTimer: ReturnType<typeof setTimeout> | undefined;
  function followRuns(delay = BUSY_POLL_MS) {
    clearTimeout(runTimer);
    if (disposed || !source().active || !anyBusy.value) return;
    runTimer = setTimeout(async () => {
      if (disposed || !source().active) return;
      if (typeof document !== "undefined" && document.visibilityState === "hidden") return; // coming back reads again
      try {
        const now = await api.sessionsActivity();
        if (disposed) return;
        const busy = new Set(now.busy);
        const finished = recent.value.some((row) => row.session.busy && !busy.has(row.session.id));
        activity.value = { busy, waiting: new Set(now.waiting ?? []) };
        if (finished) void readRecent();
      } catch {
        // Asked again on the next round.
      }
      followRuns();
    }, delay);
  }
  // Something shown has started running: asked at once, for whether it waits.
  watch(anyBusy, (busy) => { if (busy) followRuns(0); });

  // ── Coming and going ────────────────────────────────────────────────────

  function cameBack() {
    if (disposed || !source().active) return;
    if (typeof document !== "undefined" && document.visibilityState === "hidden") return;
    if (Date.now() - lastRead >= REFRESH_GAP_MS) void readRecent();
    else followRuns(0);
  }
  watch(() => source().active, (active) => {
    if (active) void readRecent();
    else { ++listSeq; listAbort?.abort(); loadingMore.value = false; clearTimeout(runTimer); }
  }, { immediate: true });
  if (typeof window !== "undefined") {
    window.addEventListener("focus", cameBack);
    document.addEventListener("visibilitychange", cameBack);
  }

  // ── The search ──────────────────────────────────────────────────────────

  let searchSeq = 0;
  let searchAbort: AbortController | undefined;
  let searchTimer: ReturnType<typeof setTimeout> | undefined;
  watch(() => (source().active ? source().query.trim() : ""), (query) => {
    clearTimeout(searchTimer);
    searchAbort?.abort();
    const mine = ++searchSeq;
    if (!query) {
      answer.value = null;
      searching.value = false;
      return;
    }
    // The answer for what was typed before stays until this one's comes: the
    // list does not blink on every key.
    searching.value = true;
    searchTimer = setTimeout(() => {
      const abort = new AbortController();
      searchAbort = abort;
      void api.sessionSearch(query, SEARCH_LIMIT, abort.signal).then(
        (res) => { if (mine === searchSeq && !disposed) answer.value = { query, hits: res.hits, tooLong: false }; },
        (issue) => { if (mine === searchSeq && !disposed) answer.value = { query, hits: [], tooLong: tooLong(issue) }; },
      ).finally(() => { if (mine === searchSeq) searching.value = false; });
    }, SEARCH_DELAY_MS);
  }, { immediate: true });

  onScopeDispose(() => {
    disposed = true;
    listAbort?.abort();
    searchAbort?.abort();
    clearTimeout(runTimer);
    clearTimeout(searchTimer);
    if (typeof window !== "undefined") {
      window.removeEventListener("focus", cameBack);
      document.removeEventListener("visibilitychange", cameBack);
    }
  });

  return { recent, hasMore, loadingMore, moreError, loadMore, found, foundFor, foundTooLong, searching, refresh: readRecent };
}
