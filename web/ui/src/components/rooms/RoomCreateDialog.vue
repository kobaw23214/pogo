<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { ChatSquare, Close, Lock } from "@/components/icons/lineIcons";
import { api } from "@/api/client";
import type { AttachmentMeta, RoomView } from "@/api/types";
import { roomInitial } from "@/agent/rooms";
import { PgButton } from "@/components/base";
import AgentMentionIcon from "@/components/AgentMentionIcon.vue";
import MemberAvatar from "@/components/MemberAvatar.vue";
import RoomAccountPicker from "./RoomAccountPicker.vue";

/**
 * Starting a group conversation: its name and who is in it, picked from a
 * list of faces. No Agent is chosen: every member brings their own
 * ("<name>的Agent"), the creator's first.
 *
 * Opened from one of the person's own conversations (`from`), it also offers
 * to bring that conversation along: the words of its latest messages, and
 * files picked from what was uploaded there. Nothing else of it is shared.
 */
const props = defineProps<{
  modelValue: boolean;
  /** No longer chosen (every member brings their own Agent); accepted so
   * older callers need not change. */
  agents?: { id: string; name: string; status?: string }[];
  agentId?: string;
  /** Opened from one of the person's own conversations. */
  from?: { sessionId: string; title: string } | null;
}>();
const emit = defineEmits<{
  "update:modelValue": [boolean];
  created: [{ room: RoomView; session_id: string; agent_id: string }];
}>();
const { t } = useI18n();

const title = ref("");
const members = ref<string[]>([]);
const busy = ref(false);
const error = ref("");
// Bringing a conversation along: how many of its latest messages (at most
// ten, the server's limit too) and which of its uploads.
const ROOM_BRING_MAX = 10;
const bring = ref(ROOM_BRING_MAX);
const fromFiles = ref<AttachmentMeta[]>([]);
const pickedFiles = ref<string[]>([]);

// The person themself is in every room they make.
const me = ref("");
void api.authStatus().then((s) => { me.value = s.user ?? ""; }).catch(() => {});
const exclude = computed(() => (me.value ? [me.value] : []));

// Left unnamed, a room is named after the people in it (the first three, then
// how many more), not "群聊": that is what tells it from the next one in the
// list. The name field shows it in the placeholder's grey once someone is
// picked, so what the room will be called is on screen before it is made.
const ROOM_NAME_MAX = 80;
const fallbackTitle = computed(() => {
  const names = [me.value, ...members.value].filter(Boolean);
  if (names.length < 2) return "";
  const shown = names.slice(0, 3).join(t("rooms.nameJoin"));
  return (names.length > 3 ? `${shown} +${names.length - 3}` : shown).slice(0, ROOM_NAME_MAX);
});
// The room's face as the list will draw it: the first character of its name,
// "群" until it has one.
const face = computed(() => {
  const name = title.value.trim() || fallbackTitle.value;
  return name ? roomInitial(name) : t("rooms.groupBadge");
});
// The name is the first thing asked: typing goes there as soon as the dialog
// is up (it used to go nowhere until the field was clicked).
const nameInput = ref<{ focus(): void } | null>(null);
function focusName() { nameInput.value?.focus(); }

function unpick(name: string) {
  if (busy.value) return;
  members.value = members.value.filter((n) => n !== name);
}

watch(() => props.modelValue, (open) => {
  if (!open) return;
  title.value = props.from?.title ?? "";
  members.value = [];
  error.value = "";
  bring.value = ROOM_BRING_MAX;
  pickedFiles.value = [];
  fromFiles.value = [];
  const from = props.from;
  if (from) {
    void api.sessionAttachments(from.sessionId).then((list) => {
      if (props.from?.sessionId === from.sessionId) fromFiles.value = list;
    }).catch(() => {});
  }
});

async function create() {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  try {
    const from = props.from ? { from_session: props.from.sessionId, bring: Math.max(0, Math.min(ROOM_BRING_MAX, Math.round(bring.value || 0))), files: pickedFiles.value } : undefined;
    const out = await api.createMyRoom(title.value.trim() || fallbackTitle.value, members.value, from);
    emit("created", out);
    emit("update:modelValue", false);
  } catch (e) {
    error.value = t("rooms.createFailed", { error: e instanceof Error ? e.message : String(e) });
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <el-dialog
    :model-value="modelValue"
    width="min(640px, 94vw)"
    top="8vh"
    append-to-body
    class="room-create-dialog"
    :close-on-click-modal="!busy"
    @opened="focusName"
    @update:model-value="(v: boolean) => emit('update:modelValue', v)"
  >
    <template #header>
      <div class="rc-head">
        <span class="rc-head-icon" aria-hidden="true"><el-icon><ChatSquare /></el-icon></span>
        <div class="rc-head-text">
          <h2 class="rc-title">{{ from ? t('rooms.fromTitle') : t('rooms.createTitle') }}</h2>
          <p class="rc-sub">{{ t('rooms.createSubtitle') }}</p>
        </div>
      </div>
    </template>

    <form class="room-create" data-testid="room-create" @submit.prevent="create">
      <section class="rc-section">
        <label class="rc-label" for="room-create-title">{{ t('rooms.nameLabel') }}</label>
        <div class="rc-name">
          <span class="rc-face" aria-hidden="true" data-testid="room-create-face">{{ face }}</span>
          <el-input id="room-create-title" ref="nameInput" v-model="title" size="large" :placeholder="fallbackTitle || t('rooms.namePlaceholder')" :maxlength="ROOM_NAME_MAX" />
        </div>
      </section>

      <section class="rc-section">
        <div class="rc-label-row">
          <span class="rc-label">{{ t('rooms.membersLabel') }}</span>
          <span class="rc-count" data-testid="room-create-count">{{ t('rooms.pickedCount', { n: members.length }) }}</span>
        </div>
        <ul class="rc-chips">
          <li v-if="me" class="rc-chip me">
            <span class="rc-chip-face" aria-hidden="true"><MemberAvatar :name="me" /></span>{{ t('rooms.you') }} · {{ t('rooms.owner') }}
          </li>
          <li v-for="name in members" :key="name" class="rc-chip" :data-testid="`room-create-chip-${name}`">
            <span class="rc-chip-face" aria-hidden="true"><MemberAvatar :name="name" /></span>{{ name }}
            <button type="button" class="rc-chip-x" :aria-label="t('rooms.removeChip', { name })" :disabled="busy" @click="unpick(name)">
              <Close />
            </button>
          </li>
        </ul>
        <RoomAccountPicker v-model="members" class="rc-picker" :exclude="exclude" :disabled="busy" />
      </section>

      <template v-if="from">
        <section class="rc-section">
          <label class="rc-label" for="room-create-bring">{{ t('rooms.bringLabel') }}</label>
          <el-input-number id="room-create-bring" v-model="bring" :min="0" :max="ROOM_BRING_MAX" controls-position="right" data-testid="room-bring" />
          <span class="rc-hint">{{ t('rooms.bringHint') }}</span>
        </section>
        <section class="rc-section">
          <span class="rc-label">{{ t('rooms.bringFiles') }}</span>
          <el-checkbox-group v-if="fromFiles.length" v-model="pickedFiles" class="bring-files" data-testid="room-bring-files">
            <el-checkbox v-for="f in fromFiles" :key="f.path" :value="f.path">{{ f.name }}</el-checkbox>
          </el-checkbox-group>
          <span v-else class="rc-hint">{{ t('rooms.bringNoFiles') }}</span>
        </section>
      </template>

      <div class="rc-notes">
        <p class="rc-note"><span class="rc-note-icon spark" aria-hidden="true"><AgentMentionIcon /></span>{{ t('roomMembers.addHint') }}</p>
        <p class="rc-note"><span class="rc-note-icon" aria-hidden="true"><el-icon><Lock /></el-icon></span>{{ t('rooms.createHint') }}</p>
      </div>
      <p v-if="error" class="rc-error" role="alert">{{ error }}</p>
    </form>

    <template #footer>
      <div class="rc-foot">
        <PgButton :disabled="busy" @click="emit('update:modelValue', false)">{{ t('rooms.cancel') }}</PgButton>
        <PgButton variant="solid" :loading="busy" data-testid="room-create-submit" @click="create">
          {{ busy ? t('rooms.creating') : t('rooms.confirm') }}
        </PgButton>
      </div>
    </template>
  </el-dialog>
</template>

<style scoped>
.rc-head {
  display: flex;
  align-items: center;
  gap: 14px;
  min-width: 0;
}
.rc-head-icon {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 44px;
  height: 44px;
  border-radius: var(--pg-radius-card);
  background: color-mix(in srgb, var(--el-color-primary) 14%, transparent);
  color: var(--pg-accent-text);
  font-size: 1.375rem;
}
.rc-head-text {
  min-width: 0;
}
.rc-title {
  margin: 0;
  font-size: 1.125rem;
  font-weight: 600;
  line-height: 1.35;
  color: var(--el-text-color-primary);
}
.rc-sub {
  margin: 2px 0 0;
  font-size: 0.8125rem;
  line-height: 1.5;
  color: var(--el-text-color-secondary);
}
.room-create {
  display: grid;
  gap: 22px;
  padding-top: 4px;
}
.rc-section {
  display: grid;
  gap: 10px;
  min-width: 0;
}
.rc-label {
  font-size: 0.875rem;
  font-weight: 600;
  color: var(--el-text-color-primary);
}
.rc-label-row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
}
.rc-count {
  font-size: var(--pg-font-aux);
  color: var(--el-text-color-secondary);
}
/* The room's face beside its name: the tile the room list will show. */
.rc-name {
  display: flex;
  align-items: center;
  gap: 12px;
}
.rc-face {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 40px;
  height: 40px;
  border-radius: var(--pg-radius-card);
  background: var(--pg-accent-text);
  color: var(--el-bg-color);
  font-size: 1.0625rem;
  font-weight: 600;
}
.rc-name :deep(.el-input) {
  flex: 1;
  min-width: 0;
}
/* Who will be in it: the creator, fixed, then everyone picked. */
.rc-chips {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.rc-chip {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  height: 32px;
  padding: 0 6px 0 4px;
  border-radius: var(--pg-radius-full);
  background: var(--el-fill-color-light);
  border: 1px solid var(--el-border-color-lighter);
  color: var(--el-text-color-primary);
  font-size: 0.8125rem;
}
.rc-chip.me {
  padding-right: 12px;
  background: color-mix(in srgb, var(--el-color-primary) 10%, transparent);
  border-color: color-mix(in srgb, var(--el-color-primary) 24%, transparent);
}
.rc-chip-face {
  display: inline-flex;
  width: 24px;
  height: 24px;
  flex: none;
  border-radius: 50%;
  overflow: hidden;
  align-items: center;
  justify-content: center;
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  font-weight: 600;
}
.rc-chip-x {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--el-text-color-secondary);
  cursor: pointer;
}
.rc-chip-x svg {
  width: 10px;
  height: 10px;
}
.rc-chip-x:hover:not(:disabled) {
  background: var(--el-fill-color);
  color: var(--el-text-color-primary);
}
.rc-chip-x:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 1px;
}
/* The picker, roomier than in the members dialog: taller rows and faces. */
.rc-picker :deep(.ap-list) {
  max-height: 300px;
  padding: 6px;
  border-radius: var(--pg-radius-card);
}
.rc-picker :deep(.ap-row) {
  gap: 12px;
  padding: 9px 10px;
  border-radius: var(--pg-radius-card);
  font-size: 0.875rem;
}
.rc-picker :deep(.ap-face) {
  width: 36px;
  height: 36px;
  font-size: 0.875rem;
}
.rc-picker :deep(.ap-check) {
  width: 20px;
  height: 20px;
}
.rc-picker :deep(.el-input__wrapper) {
  min-height: 38px;
}
.bring-files {
  display: grid;
  gap: 2px;
}
.rc-hint {
  font-size: var(--pg-font-aux);
  line-height: 1.6;
  color: var(--el-text-color-secondary);
}
/* What the room is: two lines, each with its mark. */
.rc-notes {
  display: grid;
  gap: 10px;
  padding: 14px 16px;
  border-radius: var(--pg-radius-card);
  background: var(--el-fill-color-light);
  border: 1px solid var(--el-border-color-extra-light);
}
.rc-note {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  margin: 0;
  font-size: 0.8125rem;
  line-height: 1.6;
  color: var(--el-text-color-regular);
}
.rc-note-icon {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  margin-top: 1px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color);
  color: var(--el-text-color-secondary);
  font-size: 0.75rem;
}
.rc-note-icon.spark {
  background: var(--pg-accent-text);
  color: var(--el-bg-color);
}
.rc-note-icon.spark .agent-mention-icon {
  width: 12px;
  height: 12px;
}
.rc-error {
  margin: 0;
  font-size: 0.8125rem;
  color: var(--pg-danger-text);
}
/* The dialog's two buttons, the base ones at their usual 32. */
.rc-foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
@media (max-width: 520px) {
  .rc-head-icon {
    width: 38px;
    height: 38px;
    font-size: 1.1875rem;
  }
  .rc-title {
    font-size: 1rem;
  }
}
</style>

<style>
/* The dialog box itself is teleported out of this component's scope. */
.el-dialog.room-create-dialog {
  --el-dialog-border-radius: 16px;
  --el-dialog-padding-primary: 24px;
}
</style>
