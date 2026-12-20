<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { Author, RoomAgent, RoomUsage, RoomView } from "@/api/types";
import { roomBudgetState } from "@/agent/rooms";
import MemberAvatar from "@/components/MemberAvatar.vue";
import RoomMembersDialog from "./RoomMembersDialog.vue";

/**
 * The strip above a group conversation: the room's name and how its Agents
 * take messages, whether it is public or out of budget, who the Agent is
 * working for right now, and the faces of who is in it. The faces open the
 * room's members and settings (RoomMembersDialog): member management, the
 * Agents in the room, usage and budget, who can find it, leaving or
 * dissolving it.
 */
const props = defineProps<{
  room: RoomView;
  me: string;
  present: string[];
  driver?: Author;
  busy: boolean;
  /** The Agent whose conversation this page shows. */
  pageAgent?: string;
}>();
const emit = defineEmits<{ changed: [RoomView]; left: []; dissolved: []; "open-agent": [agent: RoomAgent] }>();
const { t } = useI18n();

const myRole = computed(() => props.room.my_role);
const isOwner = computed(() => myRole.value === "owner");
const online = computed(() => new Set(props.present));
const isPublic = computed(() => props.room.visibility === "public");
const requests = computed(() => (isOwner.value ? props.room.requests ?? [] : []));
const driverLine = computed(() => {
  if (!props.busy || !props.driver) return "";
  return props.driver.name === props.me ? t("rooms.driverYou") : t("rooms.driver", { name: props.driver.name });
});

// Usage and the monthly budget: everyone reads the room's total and their
// own share; the breakdown by member comes to the owner only (the server
// decides, not this page).
const usage = ref<RoomUsage | null>(null);
let usageSeq = 0;
async function loadUsage() {
  const mine = ++usageSeq;
  try {
    const fresh = await api.roomUsage(props.room.id);
    if (mine === usageSeq) usage.value = fresh;
  } catch {
    // The figures stay as they were; the next run's end asks again.
  }
}
const spent = computed(() => (usage.value ? usage.value.total.input + usage.value.total.output : 0));
const budgetState = computed(() => roomBudgetState(spent.value, props.room.budget_tokens ?? 0));
onMounted(loadUsage);
watch(() => props.busy, (now, before) => { if (before && !now) void loadUsage(); });
watch(() => props.room.id, () => { usage.value = null; void loadUsage(); });

const panelOpen = ref(false);
</script>

<template>
  <div class="room-bar" data-testid="room-bar">
    <span class="room-badge">{{ t('rooms.title') }}</span>
    <span class="room-name" v-tip="room.title">{{ room.title }}</span>
    <span v-if="isPublic" class="room-mode public" v-tip="t('rooms.publicMemberNote')" data-testid="room-public-tag">{{ t('rooms.publicTag') }}</span>
    <span v-if="budgetState.level === 'near'" class="room-mode viewing" v-tip="t('rooms.budgetHint')" data-testid="room-budget-tag">{{ t('rooms.budgetNear', { pct: budgetState.pct }) }}</span>
    <span v-else-if="budgetState.level === 'spent'" class="room-mode spent" v-tip="t('rooms.budgetHint')" data-testid="room-budget-tag">{{ t('rooms.budgetSpent') }}</span>
    <span v-if="driverLine" class="room-driver" role="status">{{ driverLine }}</span>
    <button type="button" class="room-members pg-tap" :aria-label="t('rooms.membersTitle')" data-testid="room-members-open" @click="panelOpen = true; loadUsage()">
      <span class="faces" aria-hidden="true">
        <span
          v-for="m in room.members.slice(0, 4)"
          :key="m.username"
          class="face"
          :class="{ on: online.has(m.username) }"
        ><MemberAvatar :name="m.username" /></span>
      </span>
      <span class="count">{{ t('rooms.barMembers', { n: room.members.length }) }}</span>
      <span v-if="requests.length" class="asking" v-tip="t('rooms.requestsBadge', { n: requests.length })" data-testid="room-requests-count">{{ requests.length }}</span>
    </button>
    <RoomMembersDialog
      v-model="panelOpen"
      :room="room"
      :me="me"
      :present="present"
      :page-agent="pageAgent"
      :usage="usage"
      @changed="(r: RoomView) => emit('changed', r)"
      @left="emit('left')"
      @dissolved="emit('dissolved')"
      @open-agent="(a: RoomAgent) => emit('open-agent', a)"
      @usage-changed="loadUsage"
    />
  </div>
</template>

<style scoped>
/* The room's head (ui-details 29): 48 high, a hairline under it; a quiet tag
   that says what this is, the room's name, and at the right who is in it. */
.room-bar {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  min-height: 48px;
  box-sizing: border-box;
  padding: 0 12px 0 16px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
  font-size: var(--pg-font-ui);
  line-height: 1.375rem;
}
.room-badge {
  flex: none;
  font-size: var(--pg-font-note);
  line-height: 1.125rem;
  font-weight: 500;
  padding: 1px 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
}
.room-name {
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}
.room-mode {
  flex: none;
  font-size: var(--pg-font-note);
  padding: 1px 6px;
  border-radius: 4px;
  border: 1px solid var(--el-border-color-lighter);
  color: var(--el-text-color-secondary);
  white-space: nowrap;
}
.room-mode.viewing {
  border-color: var(--el-color-warning-light-5);
  color: var(--el-color-warning-dark-2);
}
.room-mode.public {
  border-color: var(--el-color-success-light-5);
  color: var(--el-color-success-dark-2);
}
.room-mode.spent {
  border-color: var(--el-color-danger-light-5);
  color: var(--pg-danger-text);
}
.usage {
  display: grid;
  gap: 6px;
  margin: 4px 0;
}
.usage-line {
  margin: 0;
  font-size: 0.8125rem;
}
.usage-bar {
  height: 6px;
  border-radius: 3px;
  background: var(--el-fill-color);
  overflow: hidden;
}
.usage-bar i {
  display: block;
  height: 100%;
  border-radius: 3px;
  background: var(--el-color-primary);
}
.usage-bar.near i {
  background: var(--el-color-warning);
}
.usage-bar.spent i {
  background: var(--el-color-danger);
}
.usage-members {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 4px;
}
.usage-members li {
  display: flex;
  align-items: baseline;
  gap: 8px;
}
.usage-amount {
  flex: none;
  font-size: 0.75rem;
  font-variant-numeric: tabular-nums;
}
.budget-edit {
  display: flex;
  align-items: center;
  gap: 10px;
}
.budget-edit :deep(.el-input) {
  flex: 1;
  min-width: 0;
}
.audit-open {
  justify-self: start;
}
.asking {
  min-width: 16px;
  height: 16px;
  padding: 0 5px;
  border-radius: var(--pg-radius-control);
  display: inline-grid;
  place-items: center;
  font-size: var(--pg-font-note);
  font-weight: 600;
  background: var(--pg-warning-text);
  color: var(--el-bg-color);
}
.requests {
  display: grid;
  gap: 6px;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--el-border-color-lighter);
}
.request-note {
  margin: 2px 0 0 30px;
  font-size: 0.75rem;
  line-height: 1.6;
  color: var(--el-text-color-regular);
  word-break: break-word;
}
.request-actions {
  margin: 4px 0 2px 30px;
}
.visibility {
  display: grid;
  gap: 6px;
  margin: 4px 0;
}
.public-switch {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 0.8125rem;
  cursor: pointer;
}
.rules.described {
  color: var(--el-text-color-regular);
}
.participation,
.agents {
  margin: 10px 0 4px;
}
.agents .el-select {
  width: 100%;
  margin-top: 4px;
}
.face.agent-face {
  background: var(--el-color-primary-light-8);
  color: var(--pg-accent-text);
}
/* Who the Agent is working for. It gives way before the room's name does:
   on a phone it squeezed the name to four characters, and the log below
   says the same in its own line ("正在回答 alice", "等待 alice 决定"). */
.room-driver {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
}
.room-name {
  flex: 0 0 auto;
  max-width: 60%;
}
@media (max-width: 600px) {
  .room-driver {
    display: none;
  }
}
.room-members {
  margin-left: auto;
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  border: 0;
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: 1.25rem;
  cursor: pointer;
  padding: 2px 4px;
  border-radius: var(--pg-radius-tag);
  transition: background-color var(--pg-dur-fast) var(--pg-ease);
}
.room-members:hover {
  background: var(--el-fill-color-light);
}
.room-members:focus-visible,
.link:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 2px;
}
.faces {
  display: flex;
}
.face {
  position: relative;
  width: 24px;
  height: 24px;
  box-sizing: border-box;
  border-radius: 50%;
  display: grid;
  place-items: center;
  font-size: var(--pg-font-note);
  line-height: 1.125rem;
  font-weight: 600;
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
  border: 2px solid var(--el-bg-color);
  margin-left: -6px;
  flex: none;
}
.faces .face:first-child {
  margin-left: 0;
}
.face.on::after {
  content: "";
  position: absolute;
  right: -2px;
  bottom: -2px;
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--el-color-success);
  border: 2px solid var(--el-bg-color);
}
.room-panel {
  display: grid;
  gap: 10px;
  font-size: 0.8125rem;
  /* The panel holds a list per kind of thing the owner manages; on a short
     window it scrolls instead of running off the screen. */
  max-height: min(72vh, 640px);
  overflow-y: auto;
  padding-right: 2px;
}
.panel-title {
  margin: 0;
  font-weight: 600;
}
.member-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 6px;
}
.member {
  display: flex;
  align-items: center;
  gap: 8px;
}
.member .face {
  margin-left: 0;
}
.member-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.member-online,
.member-role {
  flex: none;
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);
}
.member-role.viewing {
  color: var(--el-color-warning-dark-2);
}
.member-actions {
  margin: 4px 0 2px 30px;
  padding: 6px 8px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
}
.member-actions p {
  margin: 0 0 6px;
  font-size: 0.75rem;
  line-height: 1.6;
}
.invite {
  display: grid;
  gap: 6px;
}
.invite-as {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
}
.invite :deep(.el-select) {
  width: 100%;
}
.rules {
  margin: 0;
  font-size: 0.75rem;
  line-height: 1.6;
  color: var(--el-text-color-secondary);
}
.link {
  border: 0;
  background: transparent;
  padding: 0;
  font: inherit;
  font-size: 0.75rem;
  color: var(--pg-accent-text);
  cursor: pointer;
}
.link.danger {
  color: var(--pg-danger-text);
}
.link + .link {
  margin-left: 12px;
}
.leave-confirm p {
  margin: 0 0 6px;
  font-size: 0.75rem;
}
.error {
  margin: 0;
  font-size: 0.75rem;
  color: var(--pg-danger-text);
}
</style>
