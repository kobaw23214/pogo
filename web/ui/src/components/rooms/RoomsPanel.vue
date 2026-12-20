<script setup lang="ts">
import { PgButton, PgTabs, confirmAction, toast, vTip } from "@/components/base";
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Search } from "@/components/icons/lineIcons";
import { api } from "@/api/client";
import { navigateStudio } from "@/api/platform";
import type { RoomCard, RoomView } from "@/api/types";
import { studioPath } from "@/agent/studioContext";
import { roomCardState, roomFirstPage, roomInitial, roomListMeta, roomRetryText, roomRoleKey } from "@/agent/rooms";
import { formatDay, formatRelativeShort, spaced } from "@/agent/timeText";
import { ACTIVITY_POLL_WHEN_PUSHED_MS, startActivityStream } from "@/agent/activityStream";
import RoomCreateDialog from "./RoomCreateDialog.vue";
import RoomUnreadBadge from "./RoomUnreadBadge.vue";
import MemberAvatar from "@/components/MemberAvatar.vue";

/**
 * The platform's group chat module, in two pages. "Mine" is every room the
 * account is in, across Agents, newest activity first; opening one goes to
 * that conversation in the Studio, whose header leads back here. Starting
 * one (the page header's button, through startCreate) picks the Agent.
 * "Discover" is the public rooms: a card each, with the way to ask to join.
 * An outsider's card carries nothing from inside the room.
 */
// agents: the account's own Agents, from before a room was made around its
// creator's own Agent; kept so the page that mounts this panel need not change.
defineProps<{ agents?: { id: string; name: string; status?: string }[] }>();
const { t, locale } = useI18n();
// When a room was made and last talked in, written the one way the product
// writes a time: "11 月 13 日", "5 分钟前" (ui-details 34). The sentence
// around it has no space of its own ("上次对话是刚刚"); Chinese gets one
// where a number follows ("上次对话是 5 分钟前"), as on an Agent's card.
const ago = (ms: number) => formatRelativeShort(ms, now.value, locale.value);
const roomMeta = (room: RoomView) => spaced(roomListMeta(room, t, { day: (ms) => formatDay(ms, now.value, locale.value), ago }), locale.value);

const tab = ref<"mine" | "discover">("mine");
// The page's two parts are tabs (ui-details 36): the arrows move between them.
const tabList = computed(() => [
  { value: "mine" as const, label: t("rooms.tabMine") },
  { value: "discover" as const, label: t("rooms.tabDiscover") },
]);
const rooms = ref<RoomView[]>([]);
const loading = ref(true);
const failed = ref(false);
const creating = ref(false);
const me = ref("");

async function load(quiet = false) {
  if (!quiet) loading.value = true;
  try {
    rooms.value = await api.rooms();
    failed.value = false;
  } catch {
    // A refresh in the background keeps what is on screen.
    if (!quiet) failed.value = true;
  } finally {
    loading.value = false;
  }
}

// A room opens where an Agent card on the same page opens its chat: the
// Studio's own conversation page, whose header leads back here. The
// published page (/a/…) is for people outside the Studio and has no way back.
async function open(room: { id?: string; agent_id?: string; session_id?: string; my_agent_id?: string; my_session_id?: string }) {
  // On one's own Agent's page in the room ("<name>的Agent"), where a message
  // that names no Agent goes to one's own. That page is on the plain chat
  // surface: the account's own Agent has no editor.
  if (room.my_agent_id && room.my_session_id) {
    navigateStudio(studioPath(room.my_agent_id, room.my_session_id));
    return;
  }
  // A room made before members brought their own Agents has none yet:
  // reading it once adds them (GET /api/rooms/{rid}), and the room opens on
  // one's own page rather than on the Agent it was made with.
  if (room.id) {
    try {
      const detail = await api.room(room.id);
      if (detail.my_agent_id && detail.my_session_id) {
        navigateStudio(studioPath(detail.my_agent_id, detail.my_session_id));
        return;
      }
    } catch {
      // Not readable (not a member yet): the room's first page, as before.
    }
  }
  const first = roomFirstPage(room);
  if (first) navigateStudio(studioPath(first.agentId, first.sessionId, { managedChat: true }));
}

function created(out: { session_id: string; agent_id: string }) {
  // A new room is made around its creator's own Agent.
  navigateStudio(studioPath(out.agent_id, out.session_id));
}

// Dissolving a room is its owner's: the room and every conversation in it go.
const dissolving = ref("");
async function dissolve(room: RoomView) {
  // The one confirm box (ui-details 27): it cannot be taken back, so focus
  // starts on "cancel".
  const sure = await confirmAction({
    title: t("roomMembers.dissolveTitle"), body: t("roomMembers.dissolveConfirm"),
    confirm: t("roomMembers.dissolveDo"), cancel: t("roomMembers.cancel"), danger: true,
  });
  if (!sure) return;
  dissolving.value = room.id;
  try {
    await api.deleteSession(room.session_id);
    toast(t("roomMembers.dissolved"));
    await load(true);
  } catch (e) {
    toast(t("roomMembers.dissolveFailed", { error: e instanceof Error ? e.message : String(e) }), { tone: "error" });
  } finally {
    dissolving.value = "";
  }
}

// The page header's "new room" button opens the same dialog.
function startCreate() {
  creating.value = true;
}
defineExpose({ startCreate });

// ── Discover ────────────────────────────────────────────────────────────────
const cards = ref<RoomCard[]>([]);
const next = ref("");
const query = ref("");
const discoverLoading = ref(false);
const discoverFailed = ref(false);
const discovered = ref(false);
// The card whose request form is open, the note being written, and the card
// a request is in flight for.
const asking = ref("");
const note = ref("");
const working = ref("");
const error = ref("");
const now = ref(Date.now());

let discoverSeq = 0;
async function loadDiscover(quiet = false) {
  const mine = ++discoverSeq;
  if (!quiet) discoverLoading.value = true;
  try {
    const first = await api.publicRooms(query.value.trim());
    if (mine !== discoverSeq) return;
    cards.value = first.rooms;
    next.value = first.next;
    discoverFailed.value = false;
    discovered.value = true;
  } catch {
    if (mine === discoverSeq && !quiet) discoverFailed.value = true;
  } finally {
    if (mine === discoverSeq) discoverLoading.value = false;
  }
}
async function loadMore() {
  if (!next.value || discoverLoading.value) return;
  const mine = ++discoverSeq;
  discoverLoading.value = true;
  try {
    const page = await api.publicRooms(query.value.trim(), next.value);
    if (mine !== discoverSeq) return;
    const seen = new Set(cards.value.map((c) => c.id));
    cards.value = [...cards.value, ...page.rooms.filter((c) => !seen.has(c.id))];
    next.value = page.next;
  } catch {
    if (mine === discoverSeq) discoverFailed.value = true;
  } finally {
    if (mine === discoverSeq) discoverLoading.value = false;
  }
}

let searchTimer: ReturnType<typeof setTimeout> | undefined;
watch(query, () => {
  clearTimeout(searchTimer);
  searchTimer = setTimeout(() => void loadDiscover(), 250);
});
watch(tab, (value) => {
  error.value = "";
  if (value === "discover") void loadDiscover(discovered.value);
  else void load(true);
});

function replaceCard(card: RoomCard) {
  cards.value = cards.value.map((c) => (c.id === card.id ? { ...c, ...card, updated: c.updated } : c));
}
function startAsking(card: RoomCard) {
  asking.value = card.id;
  note.value = "";
  error.value = "";
}
async function sendRequest(card: RoomCard) {
  if (working.value) return;
  working.value = card.id;
  error.value = "";
  try {
    replaceCard(await api.requestRoom(card.id, note.value));
    asking.value = "";
  } catch (e) {
    error.value = t("rooms.requestFailed", { error: e instanceof Error ? e.message : String(e) });
    // The room may have filled up or gone private meanwhile.
    void loadDiscover(true);
  } finally {
    working.value = "";
  }
}
async function withdraw(card: RoomCard) {
  if (working.value || !me.value) return;
  working.value = card.id;
  error.value = "";
  try {
    await api.withdrawRoomRequest(card.id, me.value);
  } catch {
    // Already answered or gone: the refresh below shows which.
  } finally {
    working.value = "";
    void loadDiscover(true);
  }
}

// What changes without the person doing anything: a request is approved or
// declined, a room fills up, someone asks to join theirs. Read both pages
// again now and then while the module is on screen.
let timer: ReturnType<typeof setInterval> | undefined;
let lastRefresh = 0;
let nudgeTimer: ReturnType<typeof setTimeout> | undefined;
let stream: ReturnType<typeof startActivityStream> | null = null;
function refresh(force = false) {
  if (document.hidden) return;
  if (!force && stream?.connected.value && Date.now() - lastRefresh < ACTIVITY_POLL_WHEN_PUSHED_MS) return;
  lastRefresh = Date.now();
  now.value = Date.now();
  if (tab.value === "mine") void load(true);
  else if (!asking.value && !working.value && cards.value.length <= 50) void loadDiscover(true);
}
onMounted(() => {
  void load();
  void api.authStatus().then((status) => { me.value = status.user ?? ""; }).catch(() => {});
  timer = setInterval(() => refresh(), 10_000);
  document.addEventListener("visibilitychange", onVisible);
  // Something happened in one of the account's rooms, or to a request it
  // made or received: look now rather than on the next tick.
  stream = startActivityStream((nudge) => {
    // One of the account's own conversations started or stopped running:
    // nothing this list shows.
    if (nudge.kind === "session") return;
    clearTimeout(nudgeTimer);
    nudgeTimer = setTimeout(() => refresh(true), 150);
  });
});
function onVisible() {
  refresh(true);
}
onBeforeUnmount(() => {
  stream?.stop();
  clearTimeout(nudgeTimer);
  clearInterval(timer);
  clearTimeout(searchTimer);
  document.removeEventListener("visibilitychange", onVisible);
});
</script>

<template>
  <div class="rooms-panel">
    <PgTabs id="rooms" v-model="tab" :tabs="tabList" :label="t('rooms.title')" />

    <div v-show="tab === 'mine'" id="rooms-panel-mine" role="tabpanel" aria-labelledby="rooms-tab-mine" class="rooms-page">
      <p v-if="failed" class="rooms-note" role="alert">{{ t('rooms.loadFailed') }}</p>
      <div v-else-if="!loading && rooms.length === 0" class="rooms-empty">
        <p class="rooms-empty-title">{{ t('rooms.empty') }}</p>
        <p class="rooms-note">{{ t('rooms.emptyHint') }}</p>
      </div>

      <ul v-else class="rooms-list" :aria-busy="loading">
        <li v-for="room in rooms" :key="room.id" class="room-li" :class="{ owned: room.my_role === 'owner' }">
          <button type="button" class="room-row" :aria-label="t('rooms.open', { name: room.title })" @click="open(room)">
            <span class="room-faces" aria-hidden="true">
              <span v-for="m in room.members.slice(0, 3)" :key="m.username" class="room-face"><MemberAvatar :name="m.username" /></span>
            </span>
            <span class="room-main">
              <span class="room-title">
                {{ room.title }}
                <span v-if="room.my_role === 'owner'" class="room-tag">{{ t('rooms.owner') }}</span>
                <span v-if="room.visibility === 'public'" class="room-tag public">{{ t('rooms.publicTag') }}</span>
              </span>
              <span class="room-meta" data-testid="room-meta">{{ roomMeta(room) }}</span>
            </span>
            <span v-if="room.requests?.length" class="room-requests" data-testid="room-requests-badge">{{ t('rooms.requestsBadge', { n: room.requests.length }) }}</span>
            <span v-if="room.busy" class="room-busy">{{ t('rooms.busy') }}</span>
            <RoomUnreadBadge v-if="room.unread" :unread="room.unread" :mentioned="room.mentioned" />
          </button>
          <PgButton
            v-if="room.my_role === 'owner'"
            class="room-dissolve"
            size="sm"
            danger
            :disabled="dissolving === room.id || room.busy"
            v-tip="room.busy ? t('rooms.busyNoDissolve') : null"
            :data-testid="`room-dissolve-${room.id}`"
            @click.stop="dissolve(room)"
          >{{ t('roomMembers.dissolve') }}</PgButton>
        </li>
      </ul>
    </div>

    <div v-show="tab === 'discover'" id="rooms-panel-discover" role="tabpanel" aria-labelledby="rooms-tab-discover" class="rooms-page">
      <el-input v-model="query" :prefix-icon="Search" clearable :placeholder="t('rooms.discoverSearch')" :aria-label="t('rooms.discoverSearch')" data-testid="rooms-discover-search" />
      <p class="rooms-note">{{ t('rooms.discoverHint') }}</p>
      <p v-if="error" class="rooms-note bad" role="alert">{{ error }}</p>

      <p v-if="discoverFailed" class="rooms-note" role="alert">{{ t('rooms.discoverFailed') }}</p>
      <div v-else-if="discovered && cards.length === 0" class="rooms-empty">
        <p class="rooms-empty-title">{{ query.trim() ? t('rooms.discoverNoMatch') : t('rooms.discoverEmpty') }}</p>
      </div>

      <ul v-else class="rooms-list" :aria-busy="discoverLoading">
        <li v-for="card in cards" :key="card.id" class="room-card" :data-testid="`room-card-${card.id}`">
          <div class="card-top">
            <span class="room-face group" aria-hidden="true">{{ roomInitial(card.title) }}</span>
            <span class="room-main">
              <span class="room-title">{{ card.title }}</span>
              <span class="room-meta">
                {{ t('rooms.cardOwner', { name: card.owner }) }} · {{ t('rooms.cardMembers', { n: card.members, max: card.max }) }}
                <template v-if="card.updated"> · {{ ago(card.updated) }}</template>
              </span>
            </span>
            <span class="card-action" :data-state="roomCardState(card)">
              <template v-if="roomCardState(card) === 'joined'">
                <span class="room-tag">{{ t(roomRoleKey(card.my_role ?? '')) }}</span>
                <PgButton size="sm" @click="open(card)">{{ t('rooms.openRoom') }}</PgButton>
              </template>
              <template v-else-if="roomCardState(card) === 'pending'">
                <span class="card-state">{{ t('rooms.requestPending') }}</span>
                <PgButton variant="text" size="sm" :disabled="working === card.id" data-testid="room-request-withdraw" @click="withdraw(card)">{{ t('rooms.requestWithdraw') }}</PgButton>
              </template>
              <span v-else-if="roomCardState(card) === 'declined'" class="card-state">{{ t('rooms.requestDeclined') }} · {{ roomRetryText(card.retry_at, t, now) }}</span>
              <span v-else-if="roomCardState(card) === 'full'" class="card-state">{{ t('rooms.roomFull') }}</span>
              <PgButton v-else-if="asking !== card.id" size="sm" data-testid="room-request-open" @click="startAsking(card)">{{ t('rooms.requestJoin') }}</PgButton>
            </span>
          </div>
          <p v-if="card.description" class="card-description">{{ card.description }}</p>
          <form v-if="asking === card.id && roomCardState(card) === 'open'" class="card-ask" @submit.prevent="sendRequest(card)">
            <el-input v-model="note" maxlength="200" :placeholder="t('rooms.requestNote')" :aria-label="t('rooms.requestNote')" :disabled="working === card.id" data-testid="room-request-note" />
            <PgButton variant="text" size="sm" :disabled="working === card.id" @click="asking = ''">{{ t('rooms.cancel') }}</PgButton>
            <PgButton type="submit" size="sm" :loading="working === card.id" data-testid="room-request-send">{{ t('rooms.requestSend') }}</PgButton>
          </form>
        </li>
      </ul>
      <PgButton v-if="next && !discoverFailed" class="more" :loading="discoverLoading" @click="loadMore">{{ t('rooms.loadMore') }}</PgButton>
    </div>

    <RoomCreateDialog v-model="creating" @created="created" />
  </div>
</template>

<style scoped>
/* The page gives the margins (ManageView's .page-body), and the panel takes
   the full width, as the Agents page does. */
.rooms-panel {
  display: grid;
  gap: 16px;
  align-content: start;
}
.rooms-page {
  display: grid;
  gap: 12px;
  align-content: start;
}
/* "Load more" sits in the middle under the cards. */
.more {
  justify-self: center;
}
.room-row:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 2px;
}
.rooms-note {
  margin: 0;
  font-size: 0.8125rem;
  color: var(--el-text-color-secondary);
}
.rooms-note.bad {
  color: var(--pg-danger-text);
}
.rooms-empty {
  display: grid;
  gap: 6px;
  padding: 32px 0;
  text-align: center;
}
.rooms-empty-title {
  margin: 0;
  font-size: 0.9375rem;
  font-weight: 600;
}
.rooms-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 8px;
}
.room-row,
.room-card {
  width: 100%;
  padding: 12px 14px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  text-align: left;
}
.room-row {
  display: flex;
  align-items: center;
  gap: 12px;
  cursor: pointer;
  transition: border-color var(--pg-dur-fast) var(--pg-ease);
}
.room-row:hover {
  border-color: var(--el-border-color);
}
.room-card {
  display: grid;
  gap: 8px;
}
.card-top {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}
.card-action {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 10px;
}
.card-state {
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
}
.card-description {
  margin: 0;
  font-size: 0.8125rem;
  line-height: 1.6;
  color: var(--el-text-color-regular);
  word-break: break-word;
}
.card-ask {
  display: flex;
  align-items: center;
  gap: 10px;
}
.card-ask :deep(.el-input) {
  flex: 1;
  min-width: 0;
}
.room-faces {
  display: flex;
  flex: none;
}
.room-face {
  width: 26px;
  height: 26px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  font-size: 0.75rem;
  font-weight: 600;
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
  border: 2px solid var(--el-bg-color);
  margin-left: -6px;
}
.room-face:first-child {
  margin-left: 0;
}
.room-face.group {
  flex: none;
  width: 34px;
  height: 34px;
  border-radius: var(--pg-radius-control);
  font-size: 0.9375rem;
  border: 0;
  background: var(--el-color-primary-light-9);
  color: var(--pg-accent-text);
}
.room-main {
  display: grid;
  gap: 2px;
  min-width: 0;
  flex: 1;
}
.room-title {
  font-size: 0.875rem;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.room-tag {
  margin-left: 6px;
  font-size: var(--pg-font-note);
  font-weight: 500;
  padding: 0 6px;
  border-radius: 4px;
  background: var(--el-fill-color-light);
  color: var(--el-text-color-secondary);
}
.card-action .room-tag {
  margin-left: 0;
}
.room-tag.public {
  background: var(--el-color-success-light-9);
  color: var(--el-color-success-dark-2);
}
.room-meta {
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.room-requests {
  flex: none;
  font-size: 0.75rem;
  padding: 1px 8px;
  border-radius: var(--pg-radius-control);
  background: var(--el-color-warning-light-9);
  color: var(--el-color-warning-dark-2);
}
.room-busy {
  flex: none;
  font-size: 0.75rem;
  color: var(--pg-accent-text);
}
/* The owner's way to dissolve a room sits at the right end of its row,
   outside the row's own button. */
.room-li {
  position: relative;
}
.room-li.owned .room-row {
  padding-right: 96px;
}
/* The button draws itself (PgButton, 28 high); here is only where it sits.
   Placed with a margin, not a transform: the button's own press scales it. */
.room-dissolve {
  position: absolute;
  top: 50%;
  right: 14px;
  margin-top: -14px;
}
@media (max-width: 560px) {
  .card-top {
    flex-wrap: wrap;
  }
  .card-action {
    width: 100%;
    justify-content: flex-end;
  }
  /* A phone (ui-details 13): beside the title there is no room for the
     owner's button — the title and the line under it were cut to a few
     characters. It goes under them, at the right of the card's foot. */
  .room-li.owned .room-row {
    padding-right: 14px;
    padding-bottom: 52px;
  }
  .room-dissolve {
    top: auto;
    bottom: 12px;
    margin-top: 0;
  }
}
</style>
