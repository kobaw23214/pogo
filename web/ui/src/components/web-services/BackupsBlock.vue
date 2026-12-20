<script setup lang="ts">
import { computed, ref } from "vue";
import { formatSize } from "@/agent/fileRows";
import type { UnitBackup } from "@/api/webUnits";
import { PgButton, PgIconButton, PgMenu, type PgMenuEntry } from "@/components/base";
import { Delete, Download, More, Refresh } from "@/components/icons/lineIcons";
import type { ServiceItem } from "./model";
import { useServiceWords } from "./useServiceWords";
import { useUnitBackups } from "./useUnitBackups";

/**
 * A standing service's backups, under its data on the overview (the unit
 * line's 2.2): at most a few, newest first, each to take out, put back or
 * delete; one made now, or a tar brought in.
 */
const props = defineProps<{ item: ServiceItem; active: boolean }>();
const { say, when, locale } = useServiceWords();
const backups = useUnitBackups(() => props.item, () => props.active);
const file = ref<HTMLInputElement | null>(null);
const kindWord = (backup: UnitBackup) => say(`backups.kind.${["made", "uploaded", "replaced"].includes(backup.kind) ? backup.kind : "made"}`);
const meta = (backup: UnitBackup) => [when(backup.created_at), say("backups.files", { n: backup.files }, backup.files), formatSize(backup.bytes, locale.value), backup.skipped ? say("backups.skipped", { n: backup.skipped }, backup.skipped) : ""].filter(Boolean).join(" · ");
const titled = (backup: UnitBackup) => `${kindWord(backup)} ${when(backup.created_at)}`;
const named = (backup: UnitBackup) => say("moreNamed", { name: titled(backup) });
function menu(backup: UnitBackup): PgMenuEntry[] {
  return [
    { key: "save", label: say("backups.download"), icon: Download },
    { key: "restore", label: say("backups.restore"), icon: Refresh, disabled: backups.held.value },
    { separator: true },
    { key: "remove", label: say("backups.delete"), icon: Delete, danger: true, disabled: backups.deleting.value === backup.id },
  ];
}
function choose(backup: UnitBackup, key: string) {
  if (key === "save") void backups.save(backup);
  else if (key === "restore") void backups.restore(backup);
  else if (key === "remove") void backups.remove(backup);
}
function picked(event: Event) {
  const input = event.target as HTMLInputElement, chosen = input.files?.[0];
  input.value = "";
  if (chosen) void backups.upload(chosen);
}
const count = computed(() => backups.limit.value ? say(backups.full.value ? "backups.full" : "backups.count", { n: backups.backups.value.length, limit: backups.limit.value }) : "");
</script>

<template>
  <div class="backups" data-testid="web-service-backups">
    <p v-if="backups.unsupported.value" class="note">{{ say('backups.unsupported') }}</p>
    <template v-else>
      <h5>{{ say('backups.title') }}<span v-if="count" class="aside">{{ count }}</span></h5>
      <p v-if="backups.restoreLine.value" class="line" :class="backups.restoreLine.value.tone" role="status">{{ backups.restoreLine.value.text }}</p>
      <ul v-if="backups.backups.value.length" class="rows">
        <li v-for="backup in backups.backups.value" :key="backup.id" class="row" data-testid="web-service-backup">
          <span class="what"><span class="kind">{{ kindWord(backup) }}</span><span class="meta">{{ meta(backup) }}</span></span>
          <PgMenu :items="menu(backup)" :label="named(backup)" :sheet="titled(backup)" :cancel-label="say('cancel')" placement="bottom-end" @select="choose(backup, $event)">
            <template #trigger="{ props: bind }"><PgIconButton v-bind="bind" :size="28" :icon-size="16" :label="named(backup)" :tip="say('more')" data-testid="web-service-backup-more"><More /></PgIconButton></template>
          </PgMenu>
        </li>
      </ul>
      <p v-else-if="backups.list.value" class="note">{{ say(backups.empty.value ? 'backups.never' : 'backups.none') }}</p>
      <p v-if="backups.failure.value" class="note bad" role="alert">{{ backups.failure.value }}</p>
      <div class="acts">
        <PgButton size="sm" :loading="backups.making.value" :disabled="backups.empty.value || backups.full.value || backups.held.value" data-testid="web-service-backup-make" @click="backups.backUp()">{{ say(backups.making.value ? 'backups.making' : 'backups.make') }}</PgButton>
        <PgButton size="sm" :loading="backups.uploading.value !== null" :disabled="backups.full.value || backups.held.value" data-testid="web-service-backup-upload" @click="file?.click()">{{ backups.uploading.value !== null ? say('backups.uploading', { percent: backups.uploading.value }) : say('backups.upload') }}</PgButton>
        <input ref="file" type="file" accept=".tar,application/x-tar" class="pg-sr-only" tabindex="-1" aria-hidden="true" data-testid="web-service-backup-file" @change="picked" />
      </div>
    </template>
  </div>
</template>

<style scoped>
.backups { display: flex; flex-direction: column; min-width: 0; margin-top: 10px; }
h5 { display: flex; align-items: center; justify-content: space-between; gap: 8px; min-height: 24px; margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.aside { flex: none; color: var(--el-text-color-secondary); font-weight: 400; font-variant-numeric: tabular-nums; }
.line { margin: 4px 0 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.line.busy { color: var(--el-text-color-regular); }
.line.good { color: var(--pg-success-text); }
.line.bad { color: var(--pg-danger-text); }
.rows { margin: 4px 0 0; padding: 0; list-style: none; }
.row { display: flex; align-items: center; gap: 8px; min-height: 44px; padding: 4px 0; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); }
.row:first-child { border-top: 0; }
.what { flex: 1 1 auto; min-width: 0; display: flex; flex-direction: column; }
.kind { color: var(--el-text-color-primary); }
.meta { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.note { margin: 4px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.note.bad { color: var(--pg-danger-text); }
.acts { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 8px; }
</style>
