<script setup lang="ts">
import { nextTick, ref, unref, watch } from "vue";
import { vTip } from "@/components/base/tip";
import { vToolbar } from "@/a11y/toolbar";
import { focusWhenReady } from "@/a11y/regions";
import { rovingIndex, rovingMove } from "@/components/base/roving";
import RoomUnreadBadge from "@/components/rooms/RoomUnreadBadge.vue";
import { Archive, ChatSquare, ChevronLeft, Close, Compose, Copy, Delete, Download, Edit, Forward, Grid, Inbox, More, Search as SearchIcon, Sidebar, ToTop, Upload } from "@/components/icons/lineIcons";
import SessionPulse from "@/components/SessionPulse.vue";
import AssistantBridgeCard from "@/components/assistant/AssistantBridgeCard.vue";
import ThemePicker from "@/components/ThemePicker.vue";
import LanguagePicker from "@/components/LanguagePicker.vue";
import Logo from "@/components/Logo.vue";
import { formatMoment, formatRelativeShort } from "@/agent/timeText";
import { lastActive, type SidebarView } from "@/agent/sessionGroups";
import { sessionDisplayName } from "@/agent/superAssistantName";
import { isDelegatedEmbed } from "@/api/delegated";
import type { SessionHit, SessionInfo } from "@/api/types";
import { LOCALE_LABELS, SUPPORTED_LOCALES, setLocale } from "@/i18n";
import type { Locale } from "@/i18n";
import StudioEntrySkeleton from "@/components/studio/StudioEntrySkeleton.vue";
import { useAgentPageContext } from "@/agent/page/context";
import { PgMenu, type PgMenuEntry } from "@/components/base";
import { shortcutText } from "@/agent/keyboardShortcuts";
import { plainQuote } from "@/agent/commandPalette";
import { resumeCardTime, resumeWhen, rowTimeText } from "@/agent/sessionGroups";
import { resumeLineKey } from "@/agent/resumeLater";

// The sidebar: brand, a new-conversation row, search, the session list grouped by time
// (board 07), the footer, and the icon rail when collapsed.
const {
  studioAgentId, studioAgent, isStudio, managedChat, superAgent, t, locale, currentLocale, unavailableTip, current,
  roomsAvailable, creatingRoom, studioEntryLoading, collapsed, sidebarEl, sidebarFullEl, expandSidebar,
  collapseSidebar, roomBadge, isBusy, backToStudio, sessionGroups, groupLabel, statusOf, sessionQuery,
  sessionHits, roomHits, sessionSearching, sessionQueryTooLong, hitProject, hiParts, locateRoomHit, locateBlock, open, startNewSession, menuOpenFor,
  onSessionMenu, renamingId, commitRename, importSession, assistantLayout, assistantModeAvailable, switchMode, phone,
  sessions, currentRoom, typeInComposer, sidebarView, waitingCount, archivedCount, resumeAtOf, resumeKindOf
} = useAgentPageContext();
// Bound by ref="..." in the template, which the type checker does not count as a use.
void [sidebarEl, sidebarFullEl];
const displayTitle = (session: Pick<SessionInfo, "title">) => sessionDisplayName(studioAgent.value, session.title, t);

// Folding the sidebar takes the button that folded it off the page, and
// unfolding takes away the one that unfolded it: focus used to fall to the
// page body. It goes to the button that undoes what was just done. Only when
// focus was in the sidebar — folded from the keyboard shortcut while typing,
// focus stays in the composer. (Phone-wide it is a drawer; AgentView moves
// focus there.)
watch(collapsed, async (folded) => {
  if (phone.value) return;
  const from = document.activeElement;
  if (!from || !sidebarEl.value?.contains(from)) return;
  await nextTick();
  sidebarEl.value?.querySelector<HTMLElement>(folded ? ".rail-icons .rail-icon" : ".side-icon.collapse")?.focus({ preventScroll: true });
});

// ── The list is one stop in the tab order (board 45) ──
// Tab lands on the row you were last on (else the open conversation, else
// the first); the arrows, Home and End move inside, → reaches the row's
// "more" button and ← comes back. Enter opens, being a button.
const listEl = ref<HTMLElement | null>(null);
const lastRow = ref("");
// A search result's quoted sentences are stops of their own: ↓ from a result
// reaches the sentence under it, and Enter lands on it.
const rows = () => [...(listEl.value?.querySelectorAll<HTMLButtonElement>("button.srow-open, button.hit-open, button.s-block") ?? [])];
// From the search box, ↓ goes to the first row of whatever the list shows now.
function focusFirstRow() {
  const all = rows();
  (all.find((b) => b.tabIndex === 0) ?? all[0])?.focus();
}
function tabStop(id: string): number {
  const ids = sessionGroups.value.flatMap((g) => g.sessions.map((s) => s.id));
  const home = ids.includes(lastRow.value) ? lastRow.value : ids.includes(current.value ?? "") ? current.value : ids[0];
  return id === home ? 0 : -1;
}
function onListKey(e: KeyboardEvent) {
  const target = e.target as HTMLElement;
  if (target.closest("input")) return;
  // Esc in the results clears the search, and typing picks up in the box again.
  if (e.key === "Escape" && sessionQuery.value) {
    clearSearch();
    e.preventDefault();
    e.stopPropagation();
    return;
  }
  // Esc in a view goes back to the whole list.
  if (e.key === "Escape" && sidebarView.value !== "all") {
    setView("all");
    e.preventDefault();
    e.stopPropagation();
    return;
  }
  const row = target.closest<HTMLElement>("li.srow, li.hit");
  if (!row) return;
  if (e.key === "ArrowRight" && target.matches("button.srow-open")) {
    row.querySelector<HTMLButtonElement>("button.menu-btn")?.focus();
    e.preventDefault();
    return;
  }
  if (!target.matches("button.srow-open, button.hit-open, button.s-block, button.menu-btn")) return;
  if (e.key === "ArrowLeft" && target.matches("button.menu-btn")) {
    row.querySelector<HTMLButtonElement>("button.srow-open")?.focus();
    e.preventDefault();
    return;
  }
  const move = rovingMove(e.key, "vertical");
  if (!move) return;
  const all = rows();
  const at = all.includes(target as HTMLButtonElement) ? all.indexOf(target as HTMLButtonElement) : all.findIndex((b) => row.contains(b));
  const next = all[rovingIndex(all.length, at < 0 ? 0 : at, move)];
  if (next) { next.focus(); e.preventDefault(); }
}
// ── Search ──
const searchInput = ref<HTMLInputElement | null>(null);
void searchInput;
function clearSearch() {
  sessionQuery.value = "";
  void nextTick(() => searchInput.value?.focus());
}
function onSearchEsc(e: KeyboardEvent) {
  if (!sessionQuery.value) return;
  sessionQuery.value = "";
  // The box keeps the focus; the page's own Esc (closing the phone drawer) waits for the next press.
  e.preventDefault();
  e.stopPropagation();
}
// A conversation picked with a mouse or a pen was picked to say something in
// it: the cursor goes to the message box, as in every chat app (walkthrough
// 5). Picked from the keyboard (a click with no pointer behind it) focus stays
// in the list, where the arrows go on (board 45); tapped on a touch screen,
// the screen's keyboard stays down.
let lastPointer = "";
function onRowPointer(event: PointerEvent) {
  lastPointer = event.pointerType;
}
function openRow(id: string, event: MouseEvent) {
  open(id);
  if (event.detail > 0 && lastPointer !== "touch") typeInComposer(event.currentTarget as Element | null);
}
// A pick from the results, at a phone's width, closes the drawer over the conversation it opened.
function picked() {
  if (phone.value) collapseSidebar();
}
// A conversation found by what was said opens on the sentence that matched;
// one found by its name opens where it was left.
function openHit(h: SessionHit) {
  const q = sessionQuery.value.trim().toLocaleLowerCase();
  const byName = !!q && displayTitle(h).toLocaleLowerCase().includes(q);
  if (h.blocks?.length && !byName) locateBlock(h, h.blocks[0]);
  else open(h.id);
  picked();
}

function focusRow(id: string) {
  void nextTick(() => listEl.value?.querySelector<HTMLButtonElement>(`li.srow[data-session="${CSS.escape(id)}"] button.srow-open`)?.focus());
}
// Focus goes back to the row once the list has the new name: the reload can
// move the row, and a moved button loses focus.
async function finishRename(s: SessionInfo, value: string | null) {
  if (value === null) renamingId.value = "";
  else await commitRename(s, value);
  focusRow(s.id);
}
// Pinning moves the row to another group, and the "more" button that was
// focused goes with the old row: focus follows the row to where it is now.
// Archiving takes the row out of what the list shows: focus goes to the row
// that takes its place.
async function onRowMenu(cmd: string, s: SessionInfo) {
  const ids = sessionGroups.value.flatMap((g) => g.sessions.map((x) => x.id));
  const at = ids.indexOf(s.id);
  const neighbour = ids[at + 1] ?? ids[at - 1];
  const was = unref(current);
  await onSessionMenu(cmd, s);
  if (cmd === "pin") focusRow(s.id);
  else if ((cmd === "archive" || cmd === "unarchive") && neighbour) focusRow(neighbour);
  // A copy opens to go on in ("在这里接着说"): the keyboard goes with it, to
  // the new conversation's box — not left on the old row's "more".
  else if (cmd === "copy" && unref(current) !== was) focusWhenReady('[data-testid="composer-input"]', 3000);
}

// ── The views (parity 10) ──
// The entry under the search box shows only the conversations waiting for
// you, and pressed again the whole list; the line at the list's end opens the
// archive; the arrow at a view's head, or Esc, comes back. A search in
// progress gives way to the view asked for.
function setView(view: SidebarView) {
  const left = sidebarView.value;
  const from = document.activeElement;
  sessionQuery.value = "";
  sidebarView.value = view;
  // The button pressed may have gone with what it belonged to (the archive's
  // line, a view's arrow): focus goes to what stands in its place.
  void nextTick(() => {
    if (from && from !== document.body && from.isConnected) return;
    const where = view !== "all" ? ".view-back" : left === "archived" ? ".archived-line" : ".waiting-entry";
    (sidebarFullEl.value?.querySelector<HTMLElement>(where) ?? rows()[0])?.focus();
  });
}
const toggleWaiting = () => setView(sidebarView.value === "waiting" ? "all" : "waiting");
/** Esc on the entry itself comes back too, as it does from the view's rows and its arrow. */
function leaveWaiting(e: KeyboardEvent) {
  if (sidebarView.value !== "waiting") return;
  e.preventDefault();
  e.stopPropagation();
  setView("all");
}
// Deleting a conversation closes a dialog whose opener (the row's "more") is
// gone with the row, so focus fell to the page body. It goes to the row that
// is current now — the list is where the deleting was done. Waited for a
// moment: the dialog takes a few frames to leave.
watch(() => sessions.value.length, async (count, before) => {
  if (count >= before) return;
  for (let tries = 0; tries < 12; tries++) {
    await new Promise((resolve) => setTimeout(resolve, 50));
    const at = document.activeElement;
    if (at && at !== document.body && !at.closest("[role=dialog], .el-overlay")) return;
    if (document.querySelector(".el-overlay:not([style*='display: none']) [role=dialog]")) continue;
    listEl.value?.querySelector<HTMLButtonElement>("li.srow.active button.srow-open")?.focus({ preventScroll: true });
    return;
  }
});
// The field takes focus with its text selected, the way a rename does everywhere.
const vSelectOnMount = { mounted: (el: HTMLInputElement) => { el.focus(); el.select(); } };

// A session's "more" menu (ui-details 22): the base menu, plain actions of 36,
// the destructive one red behind a rule. A group conversation is dissolved,
// by its owner only: the room and every conversation in it go.
function sessionMenuItems(s: SessionInfo): PgMenuEntry[] {
  const unavailable = isDelegatedEmbed ? unavailableTip.value : undefined;
  const entries: PgMenuEntry[] = [
    // Where this connection does not offer it, the row says so instead of vanishing.
    { key: "pin", label: s.pinned ? t("agentView.sidebar.unpin") : t("agentView.sidebar.pin"), icon: ToTop, disabled: isDelegatedEmbed, hint: unavailable },
    { key: "rename", label: t("common.rename"), icon: Edit },
    { key: "export", label: t("agentView.sidebar.exportSession"), icon: Download, disabled: isDelegatedEmbed, hint: unavailable },
  ];
  // A copy goes on from the history as it stands: not of a group conversation
  // (several people's words), nor while a turn is still on its way.
  if (!s.room && statusOf(s) !== "running" && statusOf(s) !== "waiting") entries.push({ key: "copy", label: t("agentView.sidebar.copyToNew"), icon: Copy, disabled: isDelegatedEmbed, hint: unavailable });
  if (roomsAvailable.value && !s.room && statusOf(s) !== "running") entries.push({ key: "startRoom", label: t("rooms.startFromConversation"), icon: ChatSquare });
  // A finished conversation is put away; one running or waiting on you is not done.
  if (s.archived) entries.push({ key: "unarchive", label: t("agentView.sidebar.unarchive"), icon: Archive, disabled: isDelegatedEmbed, hint: unavailable });
  else if (statusOf(s) !== "running" && statusOf(s) !== "waiting") entries.push({ key: "archive", label: t("agentView.sidebar.archive"), icon: Archive, disabled: isDelegatedEmbed, hint: unavailable });
  if (!s.room || s.room.my_role === "owner") entries.push({ separator: true }, { key: "delete", label: s.room ? t("roomMembers.dissolve") : t("common.delete"), icon: Delete, danger: true });
  return entries;
}
// The menu's own key handling on its button, less ↑ and ↓: in the list those
// move between rows (board 45), and Enter or Space opens the menu.
function menuButtonProps(menu: Record<string, unknown>) {
  const { onKeydown, ...rest } = menu as { onKeydown?: (e: KeyboardEvent) => void };
  return { ...rest, onKeydown: (e: KeyboardEvent) => { if (e.key !== "ArrowDown" && e.key !== "ArrowUp") onKeydown?.(e); } };
}
const sidebarKeys = shortcutText("sidebar");

// Who opened the conversation to hand it work, when an assistant did
// (walkthrough of 2026-11-15, row 32): a small arrow before the title, the
// words in the row's tip and for a screen reader. The row is otherwise any
// row: no badge, no highlight (the right column of assistant mode stays as
// the user asked on 11-09).
function delegatedText(s: SessionInfo): string {
  if (s.delegated_by === "assistant") return t("agentView.sidebar.delegatedBy", { name: t("assistantMode.modeAssistant") });
  if (s.delegated_by === "account") return t("agentView.sidebar.delegatedBy", { name: t("superAssistant.title") });
  return "";
}

// A conversation stopped by a provider's limit that goes on by itself
// (core-finish): when, in the row's narrow column — the clock today, the day
// too on another. Its tip and a screen reader hear the conversation's own
// card word for word ("额度用完，15:45 自动继续"), so the row, its reader and
// the card agree on why (the 11-16 recheck, N6).
function resumeChip(s: SessionInfo): string {
  const at = resumeAtOf(s.id);
  return at === undefined ? "" : t("agentView.sidebar.resumesAt", { time: resumeWhen(at, Date.now(), unref(locale)) });
}
function resumeSentence(s: SessionInfo): string {
  const at = resumeAtOf(s.id);
  return at === undefined ? "" : t(resumeLineKey(resumeKindOf(s.id)), { time: resumeCardTime(at, Date.now(), unref(locale)) });
}

// A row's tip: for one stopped at a step nobody confirmed, the conversation
// page's own words for it first (conv-shell); when one stopped by a usage
// limit goes on by itself; who opened it to hand it work, when an assistant
// did (ui-rooms-assistant); when it was last active.
function rowTip(s: SessionInfo): string | undefined {
  const at = lastActive(s) ? formatMoment(lastActive(s), unref(locale)) : "";
  const stopped = statusOf(s) === "stopped" ? t("runNotice.reason.unconfirmed") : "";
  const resuming = statusOf(s) === "resuming" ? resumeSentence(s) : "";
  return [stopped, resuming, delegatedText(s), at].filter(Boolean).join(" · ") || undefined;
}

// The one thing a row says, also for a screen reader (the visible status is a chip or a dot).
function statusText(s: SessionInfo): string {
  const status = statusOf(s);
  if (status === "waiting") return t("agentView.sidebar.statusWaiting");
  if (status === "running") return t("agentView.sidebar.statusRunning");
  if (status === "stopped") return t("runNotice.reason.unconfirmed");
  if (status === "resuming") return resumeSentence(s);
  if (status === "fresh") return t("agentView.sidebar.statusFresh");
  return "";
}
</script>

<template>
  <!-- Phone-wide (board 13) it is a drawer over the page: the top bar's menu
       button opens it, Esc or a tap outside shuts it (AgentView listens for
       the key: a rename or the search box may want it first). -->
  <aside v-show="!assistantLayout" ref="sidebarEl" class="sidebar" :class="{ collapsed, drawer: phone }">
    <!-- Both states stay mounted and crossfade (opacity, in step with the
         slide) instead of a v-if swap on the first frame — the icon that
         was just clicked used to vanish instantly, which read as a cut.
         The hidden layer is inert via pointer-events: none. -->
    <div ref="sidebarFullEl" class="sidebar-full" :inert="collapsed || undefined">
      <!-- The area's heading for a screen reader; the groups' own (今天, 更早)
           are a level under it (ui-details 46). -->
      <h2 class="pg-sr-only">{{ t("a11y.regionSessions") }}</h2>
      <!-- A Studio agent page is furniture for someone else's product: no
           brand of ours there. -->
      <div v-if="!isStudio" class="brand">
        <Logo />
        <strong>pogo</strong>
      </div>
      <!-- Starting a conversation is the primary action, with import and the
           collapse switch beside it. -->
      <!-- One stop, ← → inside (ui-details 45; a11y/toolbar.ts). -->
      <div class="side-actions" role="toolbar" :aria-label="t('a11y.sessionActions')" v-toolbar>
        <button v-if="!superAgent" class="new-row" :disabled="studioEntryLoading" @click="startNewSession">
          <!-- The same mark as the folded rail's and the phone-wide top bar's: Compose is a new conversation, wherever it is started. -->
          <Compose width="16" height="16" />
          <span class="new-label">{{ t("agentView.sidebar.newSession") }}</span>
        </button>
        <!-- A group chat's page lists group chats, and a member's own Agent has
             no conversation to start: the row that stands where "新会话" does
             starts another group chat (it used to be empty, and making one
             meant going back to the home page). -->
        <button v-else-if="roomsAvailable && currentRoom" class="new-row" data-testid="sidebar-new-room" :disabled="studioEntryLoading" @click="creatingRoom = true">
          <el-icon :size="16"><ChatSquare /></el-icon>
          <span class="new-label">{{ t("rooms.create") }}</span>
        </button>
        <button v-if="!isStudio && !isDelegatedEmbed" class="side-icon" v-tip="t('agentView.sidebar.importSession')" :aria-label="t('agentView.sidebar.importSession')" @click="importSession">
          <el-icon><Upload /></el-icon>
        </button>
        <!-- The drawer is shut, not folded: a cross, and its own name. -->
        <button v-if="phone" class="side-icon collapse" :aria-label="t('agentView.topbar.closeMenu')" data-testid="drawer-close" @click="collapseSidebar">
          <el-icon><Close /></el-icon>
        </button>
        <button v-else class="side-icon collapse" v-tip="{ text: t('agentView.sidebar.collapse'), shortcut: sidebarKeys }" :aria-label="t('agentView.sidebar.collapse')" @click="collapseSidebar">
          <Sidebar width="16" height="16" />
        </button>
      </div>
      <!-- The search box: full-text across every saved transcript (the
           session index answers server-side), so "which session discussed
           X" is a query, not a scroll. While a query is active the results
           replace the project groups — search crosses projects, so the
           grouping would only chop up the answer. -->
      <div class="sess-search">
        <SearchIcon class="s-icon" width="16" height="16" />
        <input
          ref="searchInput"
          v-model="sessionQuery"
          class="s-input"
          :placeholder="isDelegatedEmbed ? t('uiCoverage.app.searchConversations') : isStudio ? t('agentView.sidebar.searchStudioPh') : t('agentView.sidebar.searchPh')"
          :disabled="studioEntryLoading"
          spellcheck="false"
          type="search"
          @keydown.down.prevent="focusFirstRow"
          @keydown.esc="onSearchEsc"
        />
        <button v-if="sessionQuery" class="s-clear" v-tip="t('common.close')" @click="clearSearch">
          <el-icon><Close /></el-icon>
        </button>
      </div>
      <!-- What waits on you, in one place (parity 10): always here, so the
           list below never moves when something starts or stops waiting;
           the count says whether there is anything. -->
      <button
        type="button"
        class="waiting-entry"
        :class="{ on: sidebarView === 'waiting', some: waitingCount > 0 }"
        :aria-pressed="sidebarView === 'waiting'"
        :disabled="studioEntryLoading"
        data-testid="sidebar-waiting"
        @click="toggleWaiting"
        @keydown.esc="leaveWaiting"
      >
        <el-icon><Inbox /></el-icon>
        <span class="we-label">{{ t("agentView.sidebar.waitingForMe") }}</span>
        <span v-if="waitingCount" class="we-count">{{ waitingCount }}</span>
      </button>
      <!-- Projects, ChatGPT-style: each workspace is a disclosure group —
           basename label, count, a "+" that starts a session inside it —
           and the sessions live under their project. The scroll stops at
           the recents strip: two independent regions, one column. -->
      <div ref="listEl" class="sessions-scroll" @keydown="onListKey">
        <StudioEntrySkeleton v-if="studioEntryLoading" area="sessions" />
        <template v-else-if="sessionHits !== null">
          <div v-if="!sessionHits.length && !roomHits.length && !sessionSearching" class="s-empty" role="status" data-testid="search-empty">
            {{ sessionQueryTooLong ? t("agentView.sidebar.searchTooLong") : t(isStudio ? "agentView.sidebar.searchStudioNoResults" : "agentView.sidebar.searchNoResults", { q: sessionQuery.trim() }) }}
          </div>
          <!-- A result is a row like any other in this list (board 07): a
               button, so the keyboard opens it — ↓ from the search box, the
               arrows between results, Enter. Under it, what matched. -->
          <ul v-if="sessionHits.length" class="hits">
            <li v-for="(h, hi) in sessionHits" :key="h.id" class="hit" :class="{ active: h.id === current }" :data-session="h.id">
              <button type="button" class="hit-open" :tabindex="hi === 0 ? 0 : -1" :aria-current="h.id === current ? 'page' : undefined" @click="openHit(h)">
                <span class="hit-title">
                  <SessionPulse v-if="isBusy(h.id)" />
                  <span class="title-text"><template v-for="(p, i) in hiParts(displayTitle(h) || t('agentView.sidebar.emptySession'))" :key="i"><mark v-if="p.m">{{ p.t }}</mark><template v-else>{{ p.t }}</template></template></span>
                </span>
                <span class="hit-sub">
                  <span v-if="h.archived" class="s-archived">{{ t("agentView.sidebar.archived") }}</span>
                  <span v-if="hitProject(h)" class="s-proj">{{ hitProject(h) }}</span>
                  <span v-if="h.updated" v-tip="formatMoment(h.updated, locale)">{{ formatRelativeShort(h.updated, Date.now(), locale) }}</span>
                </span>
              </button>
              <!-- What matched, not just which session: each block quotes
                   one cluster of hits — near matches share a block, distant
                   ones quote separately — and a click lands on the message
                   that said it. -->
              <div v-if="h.blocks?.length" class="s-blocks">
                <button
                  v-for="(b, bi) in h.blocks"
                  :key="bi"
                  type="button"
                  class="s-block"
                  tabindex="-1"
                  v-tip="t('agentView.sidebar.locateTip')"
                  @click.stop="locateBlock(h, b); picked()"
                >
                  <template v-for="(p, i) in hiParts(plainQuote(b.text))" :key="i"><mark v-if="p.m">{{ p.t }}</mark><template v-else>{{ p.t }}</template></template>
                </button>
              </div>
            </li>
          </ul>
          <!-- Lines members said in this Agent's rooms: a click opens the
               room on the line. -->
          <template v-if="roomHits.length">
            <div class="s-group" role="heading" aria-level="3">{{ t("rooms.searchGroup") }}</div>
            <ul class="hits" data-testid="room-search-hits">
              <li v-for="(h, hi) in roomHits" :key="`${h.session_id}:${h.seq}`" class="hit" :class="{ active: h.session_id === current }">
                <button type="button" class="hit-open" :tabindex="hi === 0 && !sessionHits.length ? 0 : -1" @click="locateRoomHit(h); picked()">
                  <span class="hit-title"><span class="title-text">{{ h.title }}</span></span>
                  <span class="hit-sub">
                    <span>{{ h.author }}</span>
                    <span v-tip="formatMoment(h.ts, locale)">{{ formatRelativeShort(h.ts, Date.now(), locale) }}</span>
                  </span>
                  <span class="s-blocks">
                    <span class="s-block">
                      <template v-for="(p, i) in hiParts(h.snippet ? plainQuote(h.snippet) : (h.files ?? []).join(' · '))" :key="i"><mark v-if="p.m">{{ p.t }}</mark><template v-else>{{ p.t }}</template></template>
                    </span>
                  </span>
                </button>
              </li>
            </ul>
        </template>
        </template>
        <template v-else>
          <!-- A view's head: the way back, and its name, which names its rows. -->
          <div v-if="sidebarView !== 'all'" class="view-head">
            <button type="button" class="view-back" v-tip="t('agentView.sidebar.backToAll')" :aria-label="t('agentView.sidebar.backToAll')" @click="setView('all')">
              <el-icon><ChevronLeft /></el-icon>
            </button>
            <h3 :id="`sgroup-${sidebarView}`" class="view-title">{{ groupLabel(sidebarView) }}</h3>
          </div>
          <div v-if="sidebarView !== 'all' && !sessionGroups.some((g) => g.sessions.length)" class="s-empty" role="status" data-testid="view-empty">
            {{ t(sidebarView === "waiting" ? "agentView.sidebar.waitingEmpty" : "agentView.sidebar.archivedEmpty") }}
          </div>
          <!-- Named groups, not landmarks: the sidebar is the landmark (ui-details 46). -->
          <template v-for="g in sessionGroups" :key="g.key">
          <section v-if="g.sessions.length" class="sgroup" role="group" :aria-labelledby="`sgroup-${g.key}`">
            <h3 v-if="sidebarView === 'all'" :id="`sgroup-${g.key}`" class="sgroup-head">{{ groupLabel(g.key) }}</h3>
            <ul class="srows">
              <li
                v-for="s in g.sessions"
                :key="s.id"
                class="srow"
                :data-session="s.id"
                :class="{ active: s.id === current, fresh: statusOf(s) === 'fresh', renaming: renamingId === s.id, 'menu-open': menuOpenFor === s.id }"
              >
                <input
                  v-if="renamingId === s.id"
                  v-select-on-mount
                  class="srow-rename"
                  :value="s.title"
                  :aria-label="t('common.rename')"
                  @keydown.enter.prevent="finishRename(s, ($event.target as HTMLInputElement).value)"
                  @keydown.esc.prevent="finishRename(s, null)"
                  @blur="commitRename(s, ($event.target as HTMLInputElement).value)"
                />
                <template v-else>
                  <button
                    class="srow-open"
                    :tabindex="tabStop(s.id)"
                    :aria-current="s.id === current ? 'page' : undefined"
                    v-tip="rowTip(s)"
                    @focus="lastRow = s.id"
                    @pointerdown="onRowPointer"
                    @click="openRow(s.id, $event)"
                  >
                    <span v-if="statusOf(s) === 'fresh'" class="fresh-dot" aria-hidden="true" />
                    <el-icon v-if="s.room" class="srow-room" aria-hidden="true"><ChatSquare /></el-icon>
                    <!-- The arrow the assistant's hand-off cards draw ("交给会话"). -->
                    <Forward v-else-if="delegatedText(s)" class="srow-delegated" data-testid="sidebar-delegated" width="14" height="14" />
                    <span class="title-text">{{ displayTitle(s) || t("agentView.sidebar.emptySession") }}</span>
                    <span v-if="delegatedText(s)" class="sr-only">{{ delegatedText(s) }}</span>
                    <span v-if="statusText(s)" class="sr-only">{{ statusText(s) }}</span>
                    <!-- One status, the most pressing (sessionGroups.ts rowStatus);
                         hovering or focusing the row swaps it for "more". -->
                    <span class="srow-status" aria-hidden="true">
                      <span v-if="statusOf(s) === 'waiting'" class="status-waiting">{{ t("agentView.sidebar.statusWaiting") }}</span>
                      <span v-else-if="statusOf(s) === 'running'" class="status-running"><SessionPulse />{{ t("agentView.sidebar.statusRunning") }}</span>
                      <span v-else-if="statusOf(s) === 'stopped'" class="status-stopped">{{ t("agentView.sidebar.statusStopped") }}</span>
                      <span v-else-if="statusOf(s) === 'resuming'" class="status-resuming" data-testid="sidebar-resumes">{{ resumeChip(s) }}</span>
                      <template v-else-if="statusOf(s) === 'unread'">
                        <template v-for="badge in [roomBadge(s)]" :key="`${s.id}:unread`">
                          <RoomUnreadBadge v-if="badge" :unread="badge.unread" :mentioned="badge.mentioned" />
                        </template>
                      </template>
                      <span v-else-if="lastActive(s)" class="srow-time">{{ rowTimeText(lastActive(s), g.key, Date.now(), locale) }}</span>
                    </span>
                  </button>
                  <span class="sess-menu">
                    <PgMenu
                      :open="menuOpenFor === s.id"
                      :items="sessionMenuItems(s)"
                      placement="bottom-end"
                      :label="t('agentView.sidebar.more')"
                      @update:open="(v: boolean) => (menuOpenFor = v ? s.id : menuOpenFor === s.id ? '' : menuOpenFor)"
                      @select="(cmd: string) => onRowMenu(cmd, s)"
                    >
                      <template #trigger="{ props: menu }">
                        <button
                          v-bind="menuButtonProps(menu)"
                          type="button"
                          class="menu-btn"
                          :class="{ open: menuOpenFor === s.id }"
                          tabindex="-1"
                          v-tip="t('agentView.sidebar.more')"
                          :aria-label="t('agentView.sidebar.more')"
                          @click.stop
                        >
                          <el-icon><More /></el-icon>
                        </button>
                      </template>
                    </PgMenu>
                  </span>
                </template>
              </li>
            </ul>
          </section>
          </template>
          <!-- The archive: what was put away, found again here (or by search). -->
          <button v-if="sidebarView === 'all' && archivedCount" type="button" class="archived-line" data-testid="sidebar-archived" @click="setView('archived')">
            <el-icon><Archive /></el-icon>
            <span class="we-label">{{ t("agentView.sidebar.archived") }}</span>
            <span class="al-count">{{ archivedCount }}</span>
          </button>
        </template>
      </div>
      <AssistantBridgeCard v-if="managedChat && studioAgentId && assistantModeAvailable" :agent-id="studioAgentId" :enabled="!studioEntryLoading" @switch="switchMode('assistant')" />
      <!-- Phone-wide the right-hand panels are opened from here (board 13):
           DockArea draws its rail's buttons into this place. -->
      <section v-show="phone" class="drawer-panels" aria-labelledby="pg-drawer-panels-title">
        <h3 id="pg-drawer-panels-title" class="sgroup-head">{{ t("agentView.topbar.panels") }}</h3>
        <div id="pg-drawer-panels" class="drawer-panels-list" />
      </section>
      <!-- Reader preferences stay local; administration lives in Studio. -->
      <!-- One stop, ← → inside (ui-details 45; a11y/toolbar.ts). -->
      <div class="side-foot" role="toolbar" :aria-label="t('a11y.sidebarFooter')" v-toolbar>
        <ThemePicker />
        <LanguagePicker :tabindex="-1" />
        <button v-if="!isStudio && !isDelegatedEmbed" class="lang-btn" v-tip="'Agent Studio'" @click="backToStudio">
          <el-icon><Grid /></el-icon><span>Studio</span>
        </button>
      </div>
    </div>
    <!-- Collapsed: Gemini's icon rail — just the two things you still want
         one click away: reopening the list and starting a new session. -->
    <div class="rail-icons" :inert="!collapsed || undefined">
      <Logo v-if="!isStudio" :size="24" class="rail-logo" />
      <!-- The same two drawings as in the unfolded sidebar: one icon for the
           sidebar itself, the pencil for a new conversation. -->
      <button class="rail-icon" v-tip="{ text: t('agentView.sidebar.expand'), shortcut: sidebarKeys }" :aria-label="t('agentView.sidebar.expand')" @click="expandSidebar">
        <Sidebar width="18" height="18" />
      </button>
      <button v-if="!superAgent" class="rail-icon" v-tip="t('agentView.sidebar.newSession')" :aria-label="t('agentView.sidebar.newSession')" :disabled="studioEntryLoading" @click="startNewSession">
        <Compose width="18" height="18" />
      </button>
      <ThemePicker class="rail-theme" icon placement="right-start" />
      <button v-if="!isStudio && !isDelegatedEmbed" class="rail-icon" v-tip="'Agent Studio'" @click="backToStudio">
        <el-icon><Grid /></el-icon>
      </button>
      <el-dropdown trigger="click" placement="right-start" @command="(l: Locale) => setLocale(l)">
        <button class="rail-icon" v-tip="t('agentView.lang.label')">
          <el-icon
            ><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10" /><path d="M2 12h20" /><path d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z" /></svg
          ></el-icon>
        </button>
        <template #dropdown>
          <el-dropdown-menu>
            <el-dropdown-item v-for="l in SUPPORTED_LOCALES" :key="l" :command="l" :aria-current="l === currentLocale || undefined">
              <!-- Ticked at the right, as LanguagePicker and every other menu do. -->
              <span class="rail-lang-name" :lang="l">{{ LOCALE_LABELS[l] }}</span>
              <svg v-if="l === currentLocale" class="rail-lang-tick" viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5" /></svg>
              <span v-else class="rail-lang-tick" aria-hidden="true" />
            </el-dropdown-item>
          </el-dropdown-menu>
        </template>
      </el-dropdown>
    </div>
  </aside>
</template>

<style scoped lang="scss">
/* The standard visually-hidden-but-announced clip, for the status region. */
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
  border: 0;
}

/* The two sidebar states are both mounted as absolute layers and crossfade
   with the slide (useDock: 240 ms opening, 180 closing — board 32); the
   inactive one is transparent and inert. */
.sidebar-full,
.rail-icons {
  position: absolute;
  inset: 0;
  transition: opacity var(--pg-dur-slow) var(--pg-ease);
}

.sidebar.collapsed :is(.sidebar-full, .rail-icons) {
  transition-duration: var(--pg-dur-mid);
}

.sidebar-full {
  display: flex;
  flex-direction: column;
  /* Fixed expanded width, never squashed by the collapsed 56px aside: on
     collapse this layer is the wide sidebar's ghost that slides off to the
     left. The border rides along, so the separator slides away with the
     sidebar instead of teleporting from 260px to 56px on the click frame.
     (Expanded it overlaps the aside's own border exactly — same 1px line.) */
  width: 260px;
  border-right: 1px solid var(--el-border-color-lighter);
}

.sidebar:not(.collapsed) .rail-icons,
.sidebar.collapsed .sidebar-full {
  opacity: 0;
  pointer-events: none;
}

/* Collapsed icon rail (Gemini pattern): expand + new session, nothing else. */
.rail-icons {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: 12px 0;
}

.rail-logo {
  margin-bottom: 6px;
}

.rail-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--el-text-color-primary);
  cursor: pointer;
  transition: background var(--pg-transition);
  position: relative;

  .el-icon {
    font-size: 1.125rem;
  }

  &:hover {
    background: var(--el-fill-color);
  }
}

/* The rail's language menu: the name, then the tick of the one in use at the
   right, where every menu ticks (base/PgMenu.vue). */
.rail-lang-name { flex: 1 1 auto; }
.rail-lang-tick { flex: none; width: 16px; height: 16px; margin-left: 12px; fill: none; stroke: var(--el-text-color-primary); stroke-width: 1.5px; stroke-linecap: round; stroke-linejoin: round; }
/* The family's line: 1.5 pixels at any size (styles/_icons.scss). */
.rail-lang-tick path { vector-effect: non-scaling-stroke; }

/* The schedule clock's attention dot: any job with consecutive failures
   lights it until the failures clear. Shared by the footer and the rail. */
/* Two controls on one row, the skin first: it is the one people go looking for,
   and the language is set once. Both shrink rather than wrap — the sidebar is
   250px and a wrapped preferences block reads as a second section. */
.side-foot {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 6px 8px;
  border-top: 1px solid var(--el-border-color-lighter);
  min-width: 0;

  // The gear is pushed to the row's right edge rather than merely ordered
  // last, so the everyday cluster (skin, language) stays visually grouped.
  // (The clock moved to the dock's rail, under the skills button.)
  > * {
    min-width: 0;
  }
}

.lang-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  padding: 6px 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-regular);
  font-size: 0.75rem;
  cursor: pointer;
  transition: background var(--pg-transition);
  overflow: hidden;
  position: relative;

  .el-icon {
    font-size: 0.875rem;
    flex: 0 0 auto;
  }

  span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &:hover {
    background: var(--el-fill-color-light);
  }
}

.brand {
  display: flex;
  align-items: center;
  padding: 14px 12px 10px;
  gap: 8px;

  strong {
    font-size: 0.9375rem;
    font-weight: 650;
    letter-spacing: -0.1px;
  }
}

/* The session search box: one quiet row between the brand and the projects.
   A plain input rather than a component — it has no state worth keeping
   beyond the query string, and the native search affordances (Esc clears,
   webkit's ×) fight our own clear button, so the webkit one is suppressed. */
.sess-search {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 8px 12px 0;
  padding: 0 10px;
  height: 34px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-secondary);
  transition: border-color var(--pg-transition), background var(--pg-transition), box-shadow var(--pg-transition);

  /* A field in focus (board 27): a darker line and the 3px ring, like the
     rename field below and the composer. */
  &:focus-within {
    border-color: var(--el-border-color-hover);
    background: var(--el-bg-color);
    box-shadow: var(--pg-ring);
  }

  .s-icon {
    flex: none;
  }

  .s-input {
    flex: 1;
    min-width: 0;
    border: 0;
    outline: none;
    background: transparent;
    font: inherit;
    font-size: 0.875rem;
    line-height: 1.375rem;
    color: var(--el-text-color-primary);
    /* A placeholder longer than the box ends in an ellipsis, not cut off
       mid-word (board 44). */
    text-overflow: ellipsis;

    &::placeholder {
      color: var(--el-text-color-secondary);
      opacity: 1;
    }

    &::-webkit-search-cancel-button {
      display: none;
    }
  }

  .s-clear {
    display: inline-flex;
    align-items: center;
    border: 0;
    background: transparent;
    color: var(--el-text-color-secondary);
    padding: 2px;
    border-radius: 4px;
    cursor: pointer;
    font-size: 0.75rem;

    &:hover {
      color: var(--el-text-color-primary);
      background: var(--el-fill-color);
    }
  }
}

/* The views (parity 10): the entry to what waits on you under the search
   box, and the archive's line at the list's end — rows like the list's own,
   in its quieter colour; a count on the right. Pressed, the entry wears the
   open row's ground. */
.waiting-entry,
.archived-line {
  display: flex;
  align-items: center;
  gap: 8px;
  width: calc(100% - 24px);
  height: 36px;
  margin: 4px 12px 0;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: 0.875rem;
  line-height: 1.375rem;
  text-align: left;
  cursor: pointer;
  transition: background var(--pg-transition), color var(--pg-transition);

  .el-icon {
    flex: none;
    font-size: 1rem;
  }

  &:hover:not(:disabled) {
    background: var(--pg-chrome-hover);
    color: var(--el-text-color-primary);
  }

  &:disabled {
    cursor: default;
    opacity: 0.6;
  }

  /* Drawn inside, like the rows'. */
  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: -2px;
  }
}

.waiting-entry.some {
  color: var(--el-text-color-primary);
}

.waiting-entry.on,
.waiting-entry.on:hover {
  background: var(--pg-chrome-active);
  color: var(--el-text-color-primary);
  font-weight: 500;
}

.we-label {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* The waiting chip's colours: the same news as "等你确认" on a row. */
.we-count {
  flex: none;
  min-width: 20px;
  padding: 1px 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--pg-accent-wash);
  color: var(--pg-accent-text);
  font-size: 0.75rem;
  line-height: 1.125rem;
  font-weight: 500;
  text-align: center;
}

.archived-line {
  margin: 12px 12px 8px;
}

.al-count {
  flex: none;
  font-size: 0.75rem;
  line-height: 1.125rem;
}

/* A view's head: the arrow back and the view's name, in the groups' heading
   style, at the groups' heading's place. */
.view-head {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 12px 12px 4px 14px;
}

.view-back {
  flex: none;
  display: inline-grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-secondary);
  cursor: pointer;

  &:hover {
    background: var(--el-fill-color-light);
    color: var(--el-text-color-primary);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: -2px;
  }
}

.view-title {
  margin: 0;
  font-size: 0.75rem;
  line-height: 1.125rem;
  font-weight: 600;
  color: var(--el-text-color-secondary);
}

/* A search hit that was put away says so. */
.s-archived {
  flex: none;
}

/* The search's two non-answer states, and the project tag on a hit row — a
   search crosses projects, so which workspace a hit lives in is the one
   piece of context its row owes the reader. */
.s-empty {
  padding: 18px 16px;
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
  text-align: center;
}

.s-proj {
  max-width: 40%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* The matched-text blocks under a search hit: one quiet quoted line per
   cluster of matches, keywords picked out with the accent tint rather than a
   shouty yellow. Each block is a button — the click jumps into the session at
   the message that said it. */
.s-blocks {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin: 2px 0 4px;
  padding: 0 8px;
}

.hit-open .s-blocks {
  margin-bottom: 0;
  padding: 0;
}

/* The second group's heading, in the list's own heading style. */
.s-group {
  margin: 0;
  padding: 16px 20px 0;
  font-size: 0.75rem;
  line-height: 1.125rem;
  font-weight: 600;
  color: var(--el-text-color-secondary);
}

.s-block {
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  word-break: break-all;
  padding: 1px 6px;
  border: 0;
  border-left: 2px solid var(--el-border-color);
  border-radius: 4px;
  background: transparent;
  font: inherit;
  font-size: var(--pg-font-note);
  line-height: 1.5;
  text-align: left;
  color: var(--el-text-color-secondary);
  cursor: pointer;

  &:hover {
    background: var(--el-fill-color);
    color: var(--el-text-color-regular);
  }
}

.hits mark {
  background: color-mix(in srgb, var(--el-color-primary) 28%, transparent);
  color: inherit;
  border-radius: 2px;
  padding: 0 1px;
}

/* Rows are pills inset from the sidebar's edge, rather than full-bleed bands with
   an accent stripe on the active one. Two reasons: a stripe against the panel
   border draws a second vertical line 2px from the first, and a full-bleed
   highlight makes the active session look like a section header rather than a
   selected item. */
/* The projects column scrolls; the recents strip below it does not — two
   independent regions in one column, the sidebar pattern from the research. */
.sessions-scroll {
  flex: 1 1 0;
  min-height: 0;
  overflow-y: auto;
  padding: 0 0 8px;
}

.recent:hover .recent-fold,

/* Search results (board 07's rows, two lines high): the list's own inset,
   eight under the search box; a result takes the chrome's hover and current
   grounds like any row. */
.hits {
  list-style: none;
  margin: 0;
  padding: 8px 12px 4px;
}

.hit {
  margin-bottom: 2px;
}

.hit-open {
  display: block;
  box-sizing: border-box;
  width: 100%;
  padding: 7px 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: background var(--pg-transition);

  &:hover {
    background: var(--pg-chrome-hover);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: -2px;
  }
}

.hit.active .hit-open {
  background: var(--pg-chrome-active);
}

.hit-title {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 0.875rem;
  line-height: 1.375rem;

  .hit.active & {
    font-weight: 500;
  }
}

// The pulse dot is fixed; the text does the shrinking. min-width is what lets
// a flex child ellipsize instead of pushing the row wider.
.title-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.hit-sub {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 2px;
  font-size: 0.75rem;
  line-height: 1.125rem;
  color: var(--el-text-color-secondary);
}

/* The primary action uses the shared solid palette so its contrast follows the skin. */
.side-actions {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 12px 12px 0;
}

.brand + .side-actions {
  padding-top: 2px;
}

.new-row {
  flex: 0 1 auto;
  min-width: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  height: 36px;
  padding: 0 12px;
  border: 1px solid var(--pg-solid);
  border-radius: var(--pg-radius-control);
  background: var(--pg-solid);
  color: var(--pg-on-solid);
  font: inherit;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  font-weight: 500;
  cursor: pointer;
  transition:
    background-color var(--pg-dur-fast) var(--pg-ease),
    border-color var(--pg-dur-fast) var(--pg-ease),
    transform var(--pg-dur-fast) var(--pg-ease);

  > svg,
  > .el-icon {
    flex: none;
  }

  .el-icon {
    font-size: 0.875rem;
  }

  &:hover:not(:disabled) {
    border-color: var(--pg-solid-hover);
    background: var(--pg-solid-hover);
    transition-duration: 0s;
  }

  &:active:not(:disabled) {
    transform: scale(0.97);
  }

  &:disabled {
    cursor: default;
    border-color: var(--el-fill-color-dark);
    background: var(--el-fill-color-dark);
    color: var(--el-bg-color);
  }
}

.new-label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  text-align: center;
}

.new-row + .side-icon {
  margin-inline-start: auto;
}

.side-icon {
  flex: 0 0 auto;
  display: inline-grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-secondary);
  cursor: pointer;

  .el-icon {
    font-size: 1rem;
  }

  &:hover:not(:disabled) {
    background: var(--el-fill-color-light);
    color: var(--el-text-color-primary);
  }

  &:disabled {
    cursor: default;
    opacity: 0.5;
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 1px;
  }
}

/* Shown while the pointer is over the sidebar, or while it has keyboard focus. */
.side-icon.collapse {
  opacity: 0;
  transition: opacity var(--pg-transition);

  .sidebar:hover &,
  &:focus-visible {
    opacity: 1;
  }
}

/* Grouped by time (board 07): a 12/18 heading, then 36px rows. */
/* 16 above, 4 under, the text 8 in from the rows' edge (boards 07 and 00). */
.sgroup-head {
  margin: 0;
  padding: 16px 20px 4px;
  font-size: 0.75rem;
  line-height: 1.125rem;
  font-weight: 600;
  color: var(--el-text-color-secondary);
}

.srows {
  list-style: none;
  margin: 0;
  padding: 0 12px;
}

.srow {
  position: relative;
}

/* The whole row is one button: a dot for a new result, the room mark, the
   title (one line, ellipsized) and one status. */
.srow-open {
  /* A row of what is there: an empty slot for a dot or a mark that is not
     drawn must not push the title in (a grid's empty columns did, by 12px). */
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  height: 36px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: 0.875rem;
  line-height: 1.375rem;
  text-align: left;
  cursor: pointer;
  transition: background var(--pg-transition);

  .title-text {
    flex: 1 1 auto;
  }

  &:hover {
    background: var(--pg-chrome-hover);
  }

  /* Drawn inside: the scrolling list would clip a ring outside the row. */
  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: -2px;
  }
}

.srow.active .srow-open {
  background: var(--pg-chrome-active);
  font-weight: 500;
}

.srow.fresh .srow-open {
  font-weight: 500;
}

/* The row keeps its hover ground while its "more" is hovered or open. */
.srow:hover .srow-open,
.srow.menu-open .srow-open {
  background: var(--pg-chrome-hover);
}

.srow.active:hover .srow-open,
.srow.active.menu-open .srow-open {
  background: var(--pg-chrome-active);
}

.fresh-dot {
  flex: none;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
}

.srow-room {
  flex: none;
  font-size: 0.875rem;
  color: var(--el-text-color-secondary);
}

.srow-delegated {
  flex: none;
  color: var(--el-text-color-secondary);
}

.srow-status {
  flex: none;
  display: inline-flex;
  align-items: center;
  /* Never against the title: the row's gap keeps them 8 apart and the title
     gives way first (acceptance 10). */
  font-size: 0.75rem;
  line-height: 1.125rem;
  font-weight: 400;
  white-space: nowrap;
}

.srow-time {
  color: var(--el-text-color-secondary);
}

.status-running {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--pg-accent-text);
}

.status-waiting {
  padding: 1px 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--pg-accent-wash);
  color: var(--pg-accent-text);
  font-weight: 500;
}

/* Stopped at a step nobody confirmed: it waits on you too, but holds no run
   up — the same chip, quieter. */
.status-stopped {
  padding: 1px 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
}

/* Goes on by itself at a time (a provider's usage limit): nothing to do but
   know when — plain text in the time's place, in the accent so it is not
   read as the last-active time. */
.status-resuming {
  color: var(--pg-accent-text);
}

/* Hovering a row, or reaching it with the keyboard, swaps its status for "more" (board 07). */
.srow:hover .srow-status,
.srow:has(:focus-visible) .srow-status,
.srow.menu-open .srow-status {
  visibility: hidden;
}

.sess-menu {
  position: absolute;
  right: 4px;
  top: 50%;
  transform: translateY(-50%);
}

/* Out of the tab order: → from its row reaches it (board 45). */
.menu-btn {
  display: inline-grid;
  place-items: center;
  width: 28px;
  height: 28px;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-secondary);
  cursor: pointer;
  opacity: 0;

  .el-icon {
    font-size: 1rem;
  }

  /* With the pointer on the row, or the keyboard in it: a row merely clicked
     keeps showing its status (board 07 swaps on hover and on keyboard focus). */
  .srow:hover &,
  .srow:has(:focus-visible) &,
  &.open {
    opacity: 1;
  }

  &:hover {
    background: var(--el-fill-color-darker);
    color: var(--el-text-color-primary);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: -2px;
  }
}

/* Phone-wide (board 13) the sidebar is a drawer (AgentView places it). One
   layer only — the icon rail has no place on a phone — and everything that
   can be tapped is 44 high. There is no pointer to hover with, so each row's
   "more" is always there, after its status. */
.sidebar.drawer {
  .rail-icons {
    display: none;
  }

  .sidebar-full {
    width: 100%;
    border-right: 0;
    transition: none;
  }

  .new-row,
  .sess-search {
    height: 44px;
  }

  .side-icon {
    width: 44px;
    height: 44px;
  }

  .side-icon.collapse {
    opacity: 1;
  }

  .srow-open {
    height: 44px;
    padding-right: 44px;
  }

  .srow:hover .srow-status,
  .srow:has(:focus-visible) .srow-status {
    visibility: visible;
  }

  .sess-menu {
    right: 0;
  }

  .menu-btn {
    width: 44px;
    height: 44px;
    opacity: 1;
  }

  .srow-rename {
    height: 44px;
  }

  /* The footer's two choices are tapped too. */
  .lang-btn,
  :deep(.theme-btn) {
    min-height: 44px;
  }
}

/* Where the right-hand panels are opened from, phone-wide: DockArea draws its
   rail's buttons into the list. */
.drawer-panels {
  flex: none;
  padding-bottom: 8px;
  border-top: 1px solid var(--el-border-color-lighter);

  .sgroup-head {
    padding-top: 12px;
  }
}

.drawer-panels-list {
  padding: 0 12px;
}

/* Renaming happens in the row: the field takes its place. */
.srow-rename {
  box-sizing: border-box;
  width: 100%;
  height: 36px;
  padding: 0 8px;
  border: 1px solid var(--el-border-color-hover);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: 0.875rem;
  line-height: 1.375rem;
  outline: none;
  box-shadow: var(--pg-ring);
}
</style>
