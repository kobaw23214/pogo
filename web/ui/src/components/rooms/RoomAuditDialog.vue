<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { RoomAuditEntry, RoomView } from "@/api/types";
import { ROOM_AUDIT_GROUPS, ROOM_AUTO_ACTOR, roomAuditText, roomTokensExact } from "@/agent/rooms";
import { formatMoment } from "@/agent/timeText";
import { PgButton } from "@/components/base";

/**
 * The owner's view of a room's audit ledger: who asked the Agent for what,
 * who approved which tool call, who changed the room or its files, and what
 * each run spent, newest first. It can be narrowed to one account and one
 * group of kinds, read further back, and taken away as a CSV file. The ledger
 * says that things happened; what was said is in the conversation.
 */
const props = defineProps<{ modelValue: boolean; room: RoomView }>();
const emit = defineEmits<{ "update:modelValue": [boolean] }>();
const { t, locale } = useI18n();

type Group = keyof typeof ROOM_AUDIT_GROUPS;
const groups = Object.keys(ROOM_AUDIT_GROUPS) as Group[];

const entries = ref<RoomAuditEntry[]>([]);
const next = ref(0);
const loading = ref(false);
const failed = ref("");
const actor = ref("");
const group = ref<Group | "">("");
const exporting = ref(false);

const filter = computed(() => ({ actor: actor.value || undefined, kinds: group.value ? ROOM_AUDIT_GROUPS[group.value] : undefined }));

let seq = 0;
async function load(more = false) {
  const mine = ++seq;
  loading.value = true;
  failed.value = "";
  try {
    const page = await api.roomAudit(props.room.id, { ...filter.value, before: more ? next.value : undefined });
    if (mine !== seq) return;
    entries.value = more ? [...entries.value, ...page.entries] : page.entries;
    next.value = page.next;
  } catch (e) {
    if (mine === seq) failed.value = t("rooms.auditFailed", { error: e instanceof Error ? e.message : String(e) });
  } finally {
    if (mine === seq) loading.value = false;
  }
}

watch(() => props.modelValue, (open) => { if (open) void load(); });
watch([actor, group], () => { if (props.modelValue) void load(); });

async function exportCsv() {
  if (exporting.value) return;
  exporting.value = true;
  failed.value = "";
  try {
    const blob = await api.roomAuditExport(props.room.id, filter.value);
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = `room-audit-${props.room.id}.csv`;
    document.body.appendChild(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 10_000);
  } catch (e) {
    failed.value = t("rooms.auditFailed", { error: e instanceof Error ? e.message : String(e) });
  } finally {
    exporting.value = false;
  }
}
</script>

<template>
  <el-dialog
    :model-value="modelValue"
    :title="t('rooms.auditTitle')"
    width="min(720px, calc(100vw - 32px))"
    append-to-body
    @update:model-value="emit('update:modelValue', $event)"
  >
    <p class="audit-hint">{{ t('rooms.auditHint') }}</p>
    <div class="audit-filters">
      <el-select v-model="actor" clearable size="small" :placeholder="t('rooms.auditAllMembers')" :aria-label="t('rooms.auditAllMembers')" data-testid="room-audit-actor">
        <el-option v-for="m in room.members" :key="m.username" :label="m.username" :value="m.username" />
        <el-option v-if="room.participation === 'auto'" :label="t('rooms.autoActor')" :value="ROOM_AUTO_ACTOR" />
      </el-select>
      <el-select v-model="group" clearable size="small" :placeholder="t('rooms.auditAllKinds')" :aria-label="t('rooms.auditAllKinds')" data-testid="room-audit-kind">
        <el-option v-for="g in groups" :key="g" :label="t(`rooms.auditGroup_${g}`)" :value="g" />
      </el-select>
      <PgButton class="export" size="sm" :loading="exporting" :disabled="!entries.length" data-testid="room-audit-export" @click="exportCsv">{{ t('rooms.auditExport') }}</PgButton>
    </div>
    <p v-if="failed" class="audit-note bad" role="alert">{{ failed }}</p>
    <p v-else-if="!loading && !entries.length" class="audit-note">{{ t('rooms.auditEmpty') }}</p>
    <ol v-else class="audit-list" :aria-busy="loading" data-testid="room-audit-list">
      <li v-for="e in entries" :key="e.seq" class="audit-line" :data-kind="e.kind">
        <time :datetime="new Date(e.ts).toISOString()">{{ formatMoment(e.ts, locale) }}</time>
        <span class="audit-text">
          {{ roomAuditText(e, t) }}
          <span v-if="e.usage" class="audit-extra">{{ t('rooms.auditTokens', { input: roomTokensExact(e.usage.input), output: roomTokensExact(e.usage.output) }) }}</span>
        </span>
      </li>
    </ol>
    <PgButton v-if="next && !failed" class="more" size="sm" :loading="loading" data-testid="room-audit-more" @click="load(true)">{{ t('rooms.auditLoadMore') }}</PgButton>
  </el-dialog>
</template>

<style scoped>
.audit-hint,
.audit-note {
  margin: 0 0 12px;
  font-size: 0.8125rem;
  line-height: 1.6;
  color: var(--el-text-color-secondary);
}
.audit-note.bad {
  color: var(--pg-danger-text);
}
.audit-filters {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 12px;
}
.audit-filters :deep(.el-select) {
  width: 170px;
}
.export {
  margin-left: auto;
}
/* Two columns shared by every line: the moment, as wide as the longest one
   in this language ("2026 年 11 月 14 日 02:31" is half as long again as
   "Nov 14, 2026, 02:31"), and what happened. A fixed width broke the Chinese
   date over two lines. */
.audit-list {
  list-style: none;
  margin: 0;
  padding: 0;
  max-height: min(56vh, 520px);
  overflow-y: auto;
  border-top: 1px solid var(--el-border-color-lighter);
  display: grid;
  grid-template-columns: max-content minmax(0, 1fr);
  column-gap: 12px;
  align-content: start;
}
.audit-line {
  display: grid;
  grid-column: 1 / -1;
  grid-template-columns: subgrid;
  padding: 7px 2px;
  border-bottom: 1px solid var(--el-border-color-lighter);
  font-size: 0.8125rem;
  line-height: 1.6;
}
.audit-line time {
  white-space: nowrap;
  color: var(--el-text-color-secondary);
  font-variant-numeric: tabular-nums;
}
/* A phone: the moment over what happened. */
@media (max-width: 560px) {
  .audit-list {
    grid-template-columns: minmax(0, 1fr);
  }
}
.audit-text {
  min-width: 0;
  word-break: break-word;
  color: var(--el-text-color-primary);
}
.audit-extra {
  margin-left: 6px;
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
}
/* "Load more" in the middle under the list. */
.more {
  display: flex;
  width: fit-content;
  margin: 12px auto 0;
}
@media (max-width: 560px) {
  .audit-filters {
    flex-wrap: wrap;
  }
}
</style>
