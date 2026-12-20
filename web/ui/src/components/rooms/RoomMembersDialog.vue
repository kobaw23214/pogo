<script setup lang="ts">
import { PgButton, PgTabs, vTip } from "@/components/base";
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { RoomAgent, RoomAgentMention, RoomMember, RoomParticipation, RoomUsage, RoomView } from "@/api/types";
import { parseRoomBudget, roomActorName, roomBudgetState, roomInitial, roomMemberActions, roomRoleKey, roomTokens, roomTokensExact, ROOM_AUTO_ACTOR, type RoomMemberAction } from "@/agent/rooms";
import { formatRelativeShort } from "@/agent/timeText";
import RoomAuditDialog from "./RoomAuditDialog.vue";
import RoomAccountPicker from "./RoomAccountPicker.vue";
import MemberAvatar from "@/components/MemberAvatar.vue";
import AgentMentionIcon from "@/components/AgentMentionIcon.vue";
import MemberAgentLabel from "@/components/MemberAgentLabel.vue";

/**
 * A room's members and settings, in one dialog opened from the room bar:
 * who is in it (with the owner's member management and the requests to
 * join), adding people from a list of faces, the Agents in the room (each
 * member's own, "<name>的Agent", and any the room was made with), which
 * messages they handle, what the room has spent against its budget, who can
 * find the room, and leaving or — for the owner — dissolving it. Every change
 * goes through the room endpoints; the server's room_changed event refreshes
 * the other members' pages.
 */
const props = defineProps<{
  modelValue: boolean;
  room: RoomView;
  me: string;
  present: string[];
  /** The Agent whose conversation the page shows. */
  pageAgent?: string;
  /** The room's spend this month, as the bar last read it. */
  usage: RoomUsage | null;
}>();
const emit = defineEmits<{
  "update:modelValue": [boolean];
  changed: [RoomView];
  left: [];
  dissolved: [];
  "open-agent": [agent: RoomAgent];
  "usage-changed": [];
}>();
const { t, locale } = useI18n();

type Tab = "members" | "agents" | "usage" | "settings";
const tab = ref<Tab>("members");
const working = ref(false);
const error = ref("");

const myRole = computed(() => props.room.my_role);
const isOwner = computed(() => myRole.value === "owner");
const online = computed(() => new Set(props.present));
const memberNames = computed(() => props.room.members.map((m) => m.username));
const requests = computed(() => (isOwner.value ? props.room.requests ?? [] : []));

watch(() => props.modelValue, (open) => {
  if (!open) return;
  error.value = "";
  picked.value = [];
  managing.value = "";
  confirmTransfer.value = "";
  confirmEnd.value = false;
  emit("usage-changed");
});

async function run(action: () => Promise<RoomView | void>, failed = "rooms.actionFailed") {
  if (working.value) return;
  working.value = true;
  error.value = "";
  try {
    const next = await action();
    if (next) emit("changed", next);
  } catch (e) {
    error.value = t(failed, { error: e instanceof Error ? e.message : String(e) });
  } finally {
    working.value = false;
  }
}

// ── Members ─────────────────────────────────────────────────────────────────
const picked = ref<string[]>([]);
async function addPicked() {
  const names = [...picked.value];
  if (!names.length) return;
  await run(async () => {
    let last: RoomView | undefined;
    for (const name of names) {
      last = await api.addRoomMember(props.room.id, name);
      picked.value = picked.value.filter((n) => n !== name);
    }
    return last;
  }, "roomMembers.addFailed");
}
const managing = ref("");
const confirmTransfer = ref("");
const actionLabel: Record<RoomMemberAction, string> = { transfer: "rooms.transferOwner", remove: "rooms.removeMember" };
function toggleManage(name: string) {
  managing.value = managing.value === name ? "" : name;
  confirmTransfer.value = "";
  error.value = "";
}
function act(member: RoomMember, action: RoomMemberAction) {
  if (action === "transfer") confirmTransfer.value = member.username;
  else void removeMember(member.username);
}
async function transfer(name: string) {
  await run(async () => {
    const next = await api.setRoomMemberRole(props.room.id, name, "owner");
    managing.value = "";
    confirmTransfer.value = "";
    return next;
  });
}
async function removeMember(name: string) {
  await run(async () => {
    const out = await api.removeRoomMember(props.room.id, name);
    managing.value = "";
    return out?.room;
  });
}
async function answer(name: string, how: "member" | "decline") {
  await run(async () => {
    try {
      return how === "decline" ? await api.declineRoomRequest(props.room.id, name) : await api.approveRoomRequest(props.room.id, name, "member");
    } catch (e) {
      // Withdrawn, or the room filled up: show what is true now.
      try { emit("changed", await api.room(props.room.id)); } catch { /* the next room event brings it */ }
      throw e;
    }
  });
}

// ── Agents and what they handle ─────────────────────────────────────────────
const agents = computed<RoomAgent[]>(() => props.room.agents ?? []);
const participation = computed<RoomParticipation>(() => props.room.participation ?? "every");
const confirmRemoveAgent = ref("");
async function removeAgent(a: RoomAgent) {
  if (confirmRemoveAgent.value !== a.agent_id) {
    confirmRemoveAgent.value = a.agent_id;
    return;
  }
  confirmRemoveAgent.value = "";
  await run(() => api.removeRoomAgent(props.room.id, a.agent_id), "rooms.agentRemoveFailed");
}
async function setParticipation(value: RoomParticipation) {
  if (value === participation.value) return;
  await run(() => api.setRoomParticipation(props.room.id, value));
}

// ── Who may hand my own Agent work ──────────────────────────────────────────
// Every member sets it for their own Agent: every member, only them, or them
// and the members they tick. The server holds the line; this only says it.
const asksAgents = computed(() => myRole.value === "owner" || myRole.value === "member");
const myMention = computed<RoomAgentMention>(() => props.room.my_agent_mention ?? "all");
const myAllow = computed(() => props.room.my_agent_mention_allow ?? []);
const otherMembers = computed(() => memberNames.value.filter((name) => name !== props.me));
async function setMyMention(value: RoomAgentMention) {
  if (value === myMention.value) return;
  await run(() => api.setMyAgentMention(props.room.id, value, value === "some" ? myAllow.value : []));
}
async function setAllowed(name: string, on: boolean) {
  const next = on ? [...new Set([...myAllow.value, name])] : myAllow.value.filter((n) => n !== name);
  await run(() => api.setMyAgentMention(props.room.id, "some", next));
}
function openAgent(a: RoomAgent) {
  emit("open-agent", a);
  emit("update:modelValue", false);
}

// ── Usage and the monthly budget ────────────────────────────────────────────
const spent = computed(() => (props.usage ? props.usage.total.input + props.usage.total.output : 0));
const budget = computed(() => props.room.budget_tokens ?? 0);
const budgetState = computed(() => roomBudgetState(spent.value, budget.value));
const budgetDraft = ref(budget.value ? roomTokensExact(budget.value) : "");
watch(budget, (value) => { budgetDraft.value = value ? roomTokensExact(value) : ""; });
const budgetParsed = computed(() => parseRoomBudget(budgetDraft.value));
const budgetChanged = computed(() => budgetParsed.value !== null && budgetParsed.value !== budget.value);
async function saveBudget() {
  const tokens = budgetParsed.value;
  if (tokens === null || tokens === budget.value) return;
  await run(() => api.setRoomBudget(props.room.id, tokens));
}
// No cap unless the owner turns one on: the amount is asked for only then.
// Turning it off again clears the cap at once.
const budgetOn = ref(budget.value > 0);
watch(budget, (value) => { if (value > 0) budgetOn.value = true; });
async function setBudgetOn(on: boolean) {
  budgetOn.value = on;
  if (!on && budget.value > 0) await run(() => api.setRoomBudget(props.room.id, 0));
}
const auditOpen = ref(false);

// ── Who can find the room ───────────────────────────────────────────────────
const isPublic = computed(() => props.room.visibility === "public");
const description = ref(props.room.description ?? "");
watch(() => props.room.description ?? "", (value) => { description.value = value; });
const descriptionChanged = computed(() => description.value.trim() !== (props.room.description ?? ""));
async function setPublic(value: boolean) {
  if (value === isPublic.value) return;
  await run(() => api.setRoomPublic(props.room.id, { visibility: value ? "public" : "private" }));
}
async function saveDescription() {
  if (!descriptionChanged.value) return;
  await run(() => api.setRoomPublic(props.room.id, { description: description.value }));
}

// ── Leaving, or dissolving the room ─────────────────────────────────────────
const confirmEnd = ref(false);
async function leave() {
  await run(async () => {
    await api.removeRoomMember(props.room.id, props.me);
    emit("update:modelValue", false);
    emit("left");
  });
}
async function dissolve() {
  await run(async () => {
    await api.deleteSession(props.room.session_id);
    emit("update:modelValue", false);
    emit("dissolved");
  }, "roomMembers.dissolveFailed");
}

// The dialog's four parts are the base tabs (one tab stop, arrows between
// them). Requests to join are at the top of the first part, which opens.
const tabs = computed<{ value: Tab; label: string }[]>(() => [
  { value: "members", label: t("roomMembers.tabMembers") },
  { value: "agents", label: t("roomMembers.tabAgents") },
  { value: "usage", label: t("roomMembers.tabUsage") },
  { value: "settings", label: t("roomMembers.tabSettings") },
]);
</script>

<template>
  <el-dialog
    :model-value="modelValue"
    width="min(860px, 96vw)"
    top="6vh"
    append-to-body
    class="room-members-dialog"
    :close-on-click-modal="!working"
    @update:model-value="(v: boolean) => emit('update:modelValue', v)"
  >
    <template #header>
      <div class="rmd-head">
        <span class="rmd-badge">{{ t('rooms.title') }}</span>
        <span class="rmd-title" v-tip="room.title">{{ room.title }}</span>
        <span class="rmd-sub">{{ t('roomMembers.title') }}</span>
      </div>
    </template>

    <div class="rmd" data-testid="room-members-dialog">
      <PgTabs id="room-members" v-model="tab" :tabs="tabs" :label="t('roomMembers.title')" data-testid="room-tabs" />

      <!-- Members: who is in the room, and adding people -->
      <section v-if="tab === 'members'" id="room-members-panel-members" role="tabpanel" aria-labelledby="room-members-tab-members" class="rmd-members">
        <div class="rmd-col">
          <div v-if="requests.length" class="rmd-requests" data-testid="room-requests">
            <h4>{{ t('rooms.requestsTitle') }}</h4>
            <ul class="rmd-list">
              <li v-for="q in requests" :key="q.username" class="rmd-row" :data-testid="`room-request-${q.username}`">
                <span class="rmd-face" aria-hidden="true"><MemberAvatar :name="q.username" /></span>
                <div class="rmd-main">
                  <span class="rmd-name">{{ q.username }}</span>
                  <span class="rmd-meta">{{ formatRelativeShort(q.at, Date.now(), locale) }}<template v-if="q.note"> · {{ q.note }}</template></span>
                </div>
                <div class="rmd-actions">
                  <PgButton size="sm" :disabled="working" data-testid="room-request-approve" @click="answer(q.username, 'member')">{{ t('rooms.approve') }}</PgButton>
                  <PgButton variant="text" size="sm" danger :disabled="working" data-testid="room-request-decline" @click="answer(q.username, 'decline')">{{ t('rooms.decline') }}</PgButton>
                </div>
              </li>
            </ul>
          </div>
          <h4>{{ t('roomMembers.membersCount', { n: room.members.length }) }}</h4>
          <ul class="rmd-list">
            <li v-for="m in room.members" :key="m.username" class="rmd-row" :class="{ open: managing === m.username }" :data-testid="`room-member-${m.username}`">
              <span class="rmd-face" :class="{ on: online.has(m.username) }" aria-hidden="true"><MemberAvatar :name="m.username" /></span>
              <div class="rmd-main">
                <span class="rmd-name">{{ m.username }}<template v-if="m.username === me"> ({{ t('rooms.you') }})</template></span>
                <span class="rmd-meta">{{ online.has(m.username) ? t('rooms.online') : t('rooms.memberJoined', { ago: formatRelativeShort(m.added_at, Date.now(), locale) }) }}</span>
              </div>
              <span class="rmd-role" :class="{ owner: m.role === 'owner' }">{{ t(roomRoleKey(m.role)) }}</span>
              <PgButton
                v-if="roomMemberActions(myRole, m, me).length"
                variant="text"
                size="sm"
                :aria-expanded="managing === m.username"
                :aria-label="t('rooms.manageMember', { name: m.username })"
                :data-testid="`room-manage-${m.username}`"
                @click="toggleManage(m.username)"
              >{{ t('rooms.manage') }}</PgButton>
              <div v-if="managing === m.username" class="rmd-manage">
                <template v-if="confirmTransfer === m.username">
                  <p>{{ t('rooms.transferConfirm', { name: m.username }) }}</p>
                  <PgButton variant="text" size="sm" @click="confirmTransfer = ''">{{ t('rooms.cancel') }}</PgButton>
                  <PgButton size="sm" danger :disabled="working" data-testid="room-transfer-confirm" @click="transfer(m.username)">{{ t('rooms.transferDo') }}</PgButton>
                </template>
                <template v-else>
                  <PgButton
                    v-for="a in roomMemberActions(myRole, m, me)"
                    :key="a"
                    variant="text"
                    size="sm"
                    :danger="a === 'remove'"
                    :disabled="working"
                    :data-testid="`room-action-${a}`"
                    @click="act(m, a)"
                  >{{ t(actionLabel[a]) }}</PgButton>
                </template>
              </div>
            </li>
          </ul>
        </div>
        <div class="rmd-col rmd-add" data-testid="room-add-members">
          <h4>{{ t('roomMembers.addTitle') }}</h4>
          <template v-if="isOwner">
            <RoomAccountPicker v-model="picked" :exclude="memberNames" :disabled="working" />
            <div class="rmd-add-foot">
              <span class="rmd-hint">{{ t('roomMembers.addHint') }}</span>
              <PgButton variant="solid" size="sm" :disabled="working || !picked.length" data-testid="room-add-picked" @click="addPicked">
                {{ picked.length ? t('roomMembers.addSelected', { n: picked.length }) : t('roomMembers.add') }}
              </PgButton>
            </div>
          </template>
          <p v-else class="rmd-hint">{{ t('roomMembers.ownerOnlyAdd') }}</p>
        </div>
      </section>

      <!-- The room's Agents and which messages they handle -->
      <section v-else-if="tab === 'agents'" id="room-members-panel-agents" role="tabpanel" aria-labelledby="room-members-tab-agents" class="rmd-agents" data-testid="room-agents">
        <h4>{{ t('roomMembers.agentsTitle') }}</h4>
        <p class="rmd-hint">{{ t('roomMembers.agentsHint') }}</p>
        <ul class="rmd-cards">
          <li v-for="a in agents" :key="a.agent_id" class="rmd-card" :data-testid="`room-agent-${a.agent_id}`">
            <span v-if="a.member" class="rmd-face big" aria-hidden="true">
              <MemberAvatar :name="a.member" />
              <span class="rmd-spark"><AgentMentionIcon /></span>
            </span>
            <span v-else class="rmd-face big agent" aria-hidden="true">{{ roomInitial(a.name) }}</span>
            <div class="rmd-main">
              <span class="rmd-name"><MemberAgentLabel v-if="a.member" :name="a.name" :member="a.member" /><template v-else>{{ a.name }}</template></span>
              <span class="rmd-meta">{{ a.member ? t('roomMembers.memberAgentOf', { name: a.member }) : t('roomMembers.chosenAgent') }}<template v-if="a.no_mention"> · <span class="rmd-closed" data-testid="room-agent-closed">{{ t('rooms.agentClosed') }}</span></template></span>
            </div>
            <span v-if="a.busy" class="rmd-busy" aria-hidden="true" />
            <span v-if="a.agent_id === pageAgent" class="rmd-role">{{ t('roomMembers.here') }}</span>
            <PgButton v-else variant="text" size="sm" data-testid="room-agent-open" @click="openAgent(a)">{{ t('roomMembers.open') }}</PgButton>
            <PgButton
              v-if="isOwner && !a.first && !a.member"
              variant="text"
              size="sm"
              danger
              :disabled="working"
              data-testid="room-agent-remove"
              @click="removeAgent(a)"
            >{{ confirmRemoveAgent === a.agent_id ? t('rooms.agentRemove') + '?' : t('rooms.agentRemove') }}</PgButton>
          </li>
        </ul>
        <h4>{{ t('rooms.participation') }}</h4>
        <el-radio-group
          v-if="isOwner"
          :model-value="participation"
          :disabled="working"
          data-testid="room-participation"
          @change="(v: string | number | boolean | undefined) => setParticipation(v as RoomParticipation)"
        >
          <el-radio-button value="mention">{{ t('rooms.modeMention') }}</el-radio-button>
          <el-radio-button value="auto" data-testid="room-participation-auto">{{ t('rooms.modeAuto') }}</el-radio-button>
          <el-radio-button value="every">{{ t('rooms.modeEvery') }}</el-radio-button>
        </el-radio-group>
        <p v-else class="rmd-current">{{ participation === 'mention' ? t('rooms.modeMention') : participation === 'auto' ? t('rooms.modeAuto') : t('rooms.modeEvery') }}</p>
        <p class="rmd-hint">{{ t('rooms.participationHint') }}</p>
        <p class="rmd-hint">{{ t('rooms.participationAutoHint') }}</p>
      </section>

      <!-- What the room has spent -->
      <section v-else-if="tab === 'usage'" id="room-members-panel-usage" role="tabpanel" aria-labelledby="room-members-tab-usage" class="rmd-usage" data-testid="room-usage">
        <p class="rmd-big">{{ budget ? t('rooms.usageOfBudget', { used: roomTokens(spent, locale), budget: roomTokens(budget, locale) }) : t('rooms.usageMonth', { used: roomTokens(spent, locale) }) }}</p>
        <div v-if="budget" class="rmd-bar" :class="budgetState.level" role="progressbar" aria-valuemin="0" aria-valuemax="100" :aria-valuenow="Math.min(100, budgetState.pct)">
          <i :style="{ width: `${Math.min(100, budgetState.pct)}%` }" />
        </div>
        <p v-if="usage" class="rmd-hint" data-testid="room-usage-mine">{{ t('rooms.usageMine', { used: roomTokens(usage.mine.input + usage.mine.output, locale) }) }}</p>
        <ul v-if="isOwner && usage?.members?.length" class="rmd-list" data-testid="room-usage-members">
          <li v-for="m in usage.members" :key="m.username" class="rmd-row">
            <span class="rmd-face" aria-hidden="true"><MemberAvatar v-if="m.username && m.username !== ROOM_AUTO_ACTOR" :name="m.username" /></span>
            <div class="rmd-main">
              <span class="rmd-name">{{ m.username ? roomActorName(m.username, t) : t('rooms.usageUnknown') }}</span>
              <span class="rmd-meta">{{ m.username === ROOM_AUTO_ACTOR ? t('rooms.autoJudged', { n: m.runs }) : t('rooms.usageRuns', { n: m.runs }) }}</span>
            </div>
            <span class="rmd-amount">{{ roomTokens(m.input + m.output, locale) }}</span>
          </li>
        </ul>
        <template v-if="isOwner">
          <h4>{{ t('rooms.budgetLabel') }}</h4>
          <label class="rmd-switch">
            <el-switch :model-value="budgetOn" :disabled="working" :aria-label="t('roomMembers.budgetLimit')" data-testid="room-budget-switch" @change="(v: string | number | boolean) => setBudgetOn(!!v)" />
            <span>{{ budgetOn ? t('roomMembers.budgetLimit') : t('roomMembers.budgetUnlimited') }}</span>
          </label>
          <template v-if="budgetOn">
            <div class="rmd-inline">
              <el-input v-model="budgetDraft" :placeholder="t('rooms.budgetPlaceholder')" :aria-label="t('rooms.budgetLabel')" :disabled="working" data-testid="room-budget" @keydown.enter.prevent="saveBudget" />
              <PgButton v-if="budgetChanged" variant="solid" :disabled="working" data-testid="room-budget-save" @click="saveBudget">{{ t('rooms.budgetSave') }}</PgButton>
            </div>
            <p v-if="budgetParsed === null" class="rmd-error">{{ t('rooms.budgetInvalid') }}</p>
          </template>
        </template>
        <p v-if="isOwner || budget" class="rmd-hint">{{ t('rooms.budgetHint') }}</p>
        <PgButton v-if="isOwner" class="rmd-audit" size="sm" data-testid="room-audit-open" @click="auditOpen = true">{{ t('rooms.auditOpen') }}</PgButton>
      </section>

      <!-- Who may hand my own Agent work; who can find the room -->
      <section v-else id="room-members-panel-settings" role="tabpanel" aria-labelledby="room-members-tab-settings" class="rmd-settings">
        <template v-if="asksAgents">
          <h4>{{ t('rooms.myAgentTitle') }}</h4>
          <p class="rmd-label">{{ t('rooms.mentionWho') }}</p>
          <el-radio-group
            :model-value="myMention"
            :disabled="working"
            data-testid="room-my-agent-mention"
            @change="(v: string | number | boolean | undefined) => setMyMention(v as RoomAgentMention)"
          >
            <el-radio-button value="all">{{ t('rooms.mentionAll') }}</el-radio-button>
            <el-radio-button value="self">{{ t('rooms.mentionSelf') }}</el-radio-button>
            <el-radio-button value="some">{{ t('rooms.mentionSome') }}</el-radio-button>
          </el-radio-group>
          <ul v-if="myMention === 'some'" class="rmd-list rmd-allow" data-testid="room-my-agent-allow">
            <li v-for="name in otherMembers" :key="name">
              <label class="rmd-row rmd-allow-row">
                <el-checkbox :model-value="myAllow.includes(name)" :disabled="working" :data-testid="`room-my-agent-allow-${name}`" @change="(v: string | number | boolean) => setAllowed(name, !!v)" />
                <span class="rmd-face" aria-hidden="true"><MemberAvatar :name="name" /></span>
                <span class="rmd-name">{{ name }}</span>
              </label>
            </li>
          </ul>
          <p v-if="myMention === 'some' && !myAllow.length" class="rmd-hint">{{ t('rooms.mentionSomeEmpty') }}</p>
          <p class="rmd-hint">{{ t('rooms.mentionHint') }}</p>
        </template>
        <h4>{{ t('rooms.publicSettings') }}</h4>
        <template v-if="isOwner">
          <label class="rmd-switch">
            <el-switch :model-value="isPublic" :disabled="working" :aria-label="t('rooms.publicSwitch')" data-testid="room-public-switch" @change="(v: string | number | boolean) => setPublic(!!v)" />
            <span>{{ t('rooms.publicSwitch') }}</span>
          </label>
          <p class="rmd-hint">{{ t('rooms.publicHint') }}</p>
          <template v-if="isPublic">
            <el-input
              v-model="description"
              type="textarea"
              :rows="3"
              maxlength="200"
              show-word-limit
              resize="none"
              :placeholder="t('rooms.descriptionPlaceholder')"
              :aria-label="t('rooms.descriptionLabel')"
              :disabled="working"
              data-testid="room-description"
            />
            <PgButton v-if="descriptionChanged" class="rmd-save" variant="solid" size="sm" :disabled="working" data-testid="room-description-save" @click="saveDescription">{{ t('rooms.descriptionSave') }}</PgButton>
          </template>
        </template>
        <template v-else>
          <p class="rmd-hint">{{ isPublic ? t('rooms.publicMemberNote') : t('rooms.privateMemberNote') }}</p>
          <p v-if="isPublic && room.description" class="rmd-hint">{{ room.description }}</p>
        </template>
        <p class="rmd-hint">{{ t('rooms.rules') }}</p>
      </section>

      <p v-if="error" class="rmd-error" role="alert">{{ error }}</p>
    </div>

    <template #footer>
      <div class="rmd-foot">
        <template v-if="!confirmEnd">
          <PgButton v-if="isOwner" variant="text" danger data-testid="room-dissolve-open" @click="confirmEnd = true">{{ t('roomMembers.dissolve') }}</PgButton>
          <PgButton v-else variant="text" danger data-testid="room-leave-open" @click="confirmEnd = true">{{ t('rooms.leave') }}</PgButton>
          <span class="rmd-spacer" />
          <PgButton @click="emit('update:modelValue', false)">{{ t('roomMembers.cancel') }}</PgButton>
        </template>
        <template v-else>
          <p class="rmd-confirm">{{ isOwner ? t('roomMembers.dissolveConfirm') : t('rooms.leaveConfirm') }}</p>
          <PgButton :disabled="working" @click="confirmEnd = false">{{ t('roomMembers.cancel') }}</PgButton>
          <PgButton
            danger
            :loading="working"
            :data-testid="isOwner ? 'room-dissolve-confirm' : 'room-leave-confirm'"
            @click="isOwner ? dissolve() : leave()"
          >{{ isOwner ? t('roomMembers.dissolveDo') : t('rooms.leave') }}</PgButton>
        </template>
      </div>
    </template>
  </el-dialog>
  <RoomAuditDialog v-if="isOwner" v-model="auditOpen" :room="room" />
</template>

<style scoped>
.rmd-head {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
/* The quiet tag the room's own bar carries (ui-details 29). */
.rmd-badge {
  flex: none;
  font-size: var(--pg-font-note);
  line-height: 1.125rem;
  font-weight: 500;
  padding: 1px 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
}
.rmd-title {
  font-size: 1rem;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.rmd-sub {
  flex: none;
  font-size: var(--pg-font-aux);
  color: var(--el-text-color-secondary);
}
.rmd {
  display: grid;
  gap: 16px;
  min-height: 420px;
  align-content: start;
}
h4 {
  margin: 4px 0 8px;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--el-text-color-primary);
}
.rmd-members {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  gap: 24px;
}
@media (max-width: 720px) {
  .rmd-members {
    grid-template-columns: minmax(0, 1fr);
  }
}
.rmd-col {
  min-width: 0;
}
.rmd-add {
  padding-left: 24px;
  border-left: 1px solid var(--el-border-color-lighter);
}
@media (max-width: 720px) {
  .rmd-add {
    padding-left: 0;
    border-left: 0;
  }
}
.rmd-add-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-top: 10px;
}
.rmd-requests {
  margin-bottom: 14px;
  padding-bottom: 12px;
  border-bottom: 1px solid var(--el-border-color-lighter);
}
.rmd-list,
.rmd-cards {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 4px;
}
.rmd-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
  padding: 7px 8px;
  border-radius: var(--pg-radius-card);
  transition: background-color var(--pg-dur-fast) var(--pg-ease);
}
/* A row lights at once and fades out, so sweeping down the list leaves no trail. */
.rmd-row:hover,
.rmd-row.open {
  background: var(--el-fill-color-light);
  transition-duration: 0s;
}
.rmd-card {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 12px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
}
.rmd-face {
  position: relative;
  display: inline-flex;
  width: 34px;
  height: 34px;
  flex: none;
  border-radius: 50%;
  align-items: center;
  justify-content: center;
  background: var(--el-fill-color);
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--el-text-color-regular);
}
.rmd-face :deep(img) {
  border-radius: 50%;
}
.rmd-face.big {
  width: 40px;
  height: 40px;
}
.rmd-face.agent {
  border-radius: var(--pg-radius-card);
  background: var(--el-color-primary-light-9);
  color: var(--pg-accent-text);
}
.rmd-face.on::after {
  content: "";
  position: absolute;
  right: -1px;
  bottom: -1px;
  width: 9px;
  height: 9px;
  border-radius: 50%;
  background: var(--el-color-success);
  box-shadow: 0 0 0 2px var(--el-bg-color);
}
.rmd-spark {
  position: absolute;
  right: -3px;
  bottom: -3px;
  display: inline-flex;
  width: 18px;
  height: 18px;
  border-radius: 50%;
  align-items: center;
  justify-content: center;
  background: var(--pg-accent-text);
  color: var(--el-bg-color);
  font-size: var(--pg-font-note);
  box-shadow: 0 0 0 2px var(--el-bg-color);
}
.rmd-main {
  display: grid;
  flex: 1;
  min-width: 0;
}
.rmd-name {
  font-size: var(--pg-font-ui);
  font-weight: 500;
  color: var(--el-text-color-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.rmd-meta {
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.rmd-role {
  flex: none;
  font-size: var(--pg-font-note);
  padding: 1px 8px;
  border-radius: var(--pg-radius-full);
  background: var(--el-fill-color);
  color: var(--el-text-color-secondary);
}
.rmd-role.owner {
  background: var(--el-color-primary-light-9);
  color: var(--pg-accent-text);
}
.rmd-busy {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--el-color-primary);
}
.rmd-manage {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding-left: 44px;
}
.rmd-manage p {
  margin: 0;
  width: 100%;
  font-size: var(--pg-font-aux);
  color: var(--el-text-color-regular);
}
.rmd-actions {
  display: flex;
  gap: 6px;
}
/* Buttons are the base ones. In a section laid out as a grid one would
   stretch across it; these two stay their own width, at the left. */
.rmd-audit,
.rmd-save {
  justify-self: start;
}
.rmd-hint {
  margin: 0 0 8px;
  font-size: var(--pg-font-aux);
  line-height: 1.7;
  color: var(--el-text-color-secondary);
}
.rmd-current {
  margin: 0 0 6px;
  font-size: 0.8125rem;
}
.rmd-label {
  margin: 0;
  font-size: 0.8125rem;
  color: var(--el-text-color-regular);
}
/* The members ticked to ask my own Agent: a face per row, like the list of
   members. */
.rmd-allow {
  max-height: 220px;
  overflow-y: auto;
  padding: 4px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
}
.rmd-allow-row {
  cursor: pointer;
  flex-wrap: nowrap;
}
.rmd-closed {
  color: var(--pg-warning-text);
}
.rmd-agents,
.rmd-usage,
.rmd-settings {
  display: grid;
  gap: 8px;
  align-content: start;
}
.rmd-agents .rmd-cards {
  grid-template-columns: repeat(auto-fill, minmax(260px, 1fr));
  gap: 8px;
  margin-bottom: 10px;
}
.rmd-big {
  margin: 0;
  font-size: 0.9375rem;
  font-weight: 600;
}
.rmd-bar {
  height: 8px;
  border-radius: 4px;
  background: var(--el-fill-color);
  overflow: hidden;
}
.rmd-bar i {
  display: block;
  height: 100%;
  border-radius: 4px;
  background: var(--el-color-primary);
}
.rmd-bar.near i {
  background: var(--el-color-warning);
}
.rmd-bar.spent i {
  background: var(--el-color-danger);
}
.rmd-amount {
  flex: none;
  font-size: var(--pg-font-aux);
  font-variant-numeric: tabular-nums;
}
.rmd-inline {
  display: flex;
  align-items: center;
  gap: 10px;
}
.rmd-inline :deep(.el-input) {
  flex: 1;
  min-width: 0;
}
.rmd-switch {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 0.8125rem;
}
.rmd-error {
  margin: 0;
  font-size: var(--pg-font-aux);
  color: var(--pg-danger-text);
}
.rmd-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.rmd-spacer {
  flex: 1;
}
.rmd-confirm {
  flex: 1 1 100%;
  margin: 0 0 4px;
  font-size: var(--pg-font-aux);
  line-height: 1.6;
  color: var(--pg-danger-text);
  text-align: left;
}
</style>
