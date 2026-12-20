<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { PolicyField, ServiceLimits } from "@/api/webServicesAdmin";
import AdminCard from "./AdminCard.vue";
import LimitSelect from "./LimitSelect.vue";
import { sayAmount } from "./amounts";
import type { WebServicesAdminStore } from "./useWebServicesAdmin";

/** What one service gets and may ask for, how many there may be and for how
 *  long (ui-details 55). */
const props = defineProps<{ store: WebServicesAdminStore }>();
const { t, locale } = useI18n();
const { state } = props.store;

/** How long a start may take where neither the service nor its manifest says
 *  (webservice.Options.StartTimeout); it is not a setting. */
const START_WAIT_SECONDS = 60;

interface Row {
  id: string;
  /** The field of a column, or words where it is not a setting. */
  usual?: PolicyField | { text: string };
  most?: PolicyField;
  /** Not a setting: what is so for every service, said in its note. */
  fixed?: boolean;
  note?: string;
}

/** A ceiling this server resolves; one it does not know is not offered. */
const ceiling = (field: keyof ServiceLimits): PolicyField | undefined => (state.value?.limits?.[field] === undefined ? undefined : field);

interface Group {
  id: "each" | "standing" | "session" | "platform";
  rows: Row[];
}

const groups = computed<Group[]>(() => {
  const running = state.value?.usage.total ?? 0;
  const all: Group[] = [
    {
      id: "each",
      rows: [
        { id: "cpu", usual: "cpus", most: ceiling("max_cpus") },
        { id: "memory", usual: "memory_mib", most: ceiling("max_memory_mib") },
        { id: "pids", usual: { text: t("webServiceSettings.limits.byType") }, most: ceiling("max_pids_limit") },
        { id: "wait", usual: { text: sayAmount(t, String(locale.value), "start_timeout_seconds", START_WAIT_SECONDS) }, most: ceiling("max_start_timeout_seconds") },
        { id: "port", usual: "internal_port", note: t("webServiceSettings.limits.portNote") },
      ],
    },
    {
      id: "standing",
      rows: [
        { id: "standingCount", most: ceiling("max_services_per_user") },
        { id: "previewCount", most: ceiling("max_previews_per_user") },
        { id: "standingLifetime", most: ceiling("max_service_lease_seconds") },
        // What of a service's versions keeps its files is not set here (pogo/webunit/records.go).
        { id: "versions", fixed: true, note: t("webServiceSettings.limits.versionsRule") },
      ],
    },
    {
      id: "session",
      rows: [
        { id: "sessionLifetime", usual: "default_lease_seconds" },
        { id: "perSession", most: "max_per_session" },
        { id: "perUser", most: "max_per_user" },
      ],
    },
    { id: "platform", rows: [{ id: "total", most: "max_total", note: t("webServiceSettings.limits.runningNow", { n: running }, running) }] },
  ];
  // A row that has nothing to choose is not a row.
  return all
    .map((group) => ({ ...group, rows: group.rows.filter((row) => typeof row.usual === "string" || row.most || row.fixed) }))
    .filter((group) => group.rows.length);
});

const rowName = (row: Row) => t(`webServiceSettings.limits.${row.id}`);
const controlName = (group: string, row: Row, column: "usual" | "most") => t(`webServiceSettings.limits.${column}Of`, {
  what: group === "each" || group === "platform" ? rowName(row) : `${t(`webServiceSettings.limits.group_${group}`)} · ${rowName(row)}`,
});
</script>

<template>
  <AdminCard :title="t('webServiceSettings.limits.title')" :hint="t('webServiceSettings.limits.hint')" data-testid="ws-admin-limits">
    <div class="limits" role="table" :aria-label="t('webServiceSettings.limits.title')">
      <div v-for="group in groups" :key="group.id" class="limits__group" role="rowgroup">
        <div v-if="group.id === 'each'" class="limits__row limits__heads" role="row">
          <span class="limits__name" role="columnheader"><span class="limits__sr">{{ t("webServiceSettings.limits.what") }}</span></span>
          <span class="limits__cell" role="columnheader">{{ t("webServiceSettings.limits.usual") }}</span>
          <span class="limits__cell" role="columnheader">{{ t("webServiceSettings.limits.most") }}</span>
        </div>
        <div v-else class="limits__row limits__heads" role="row">
          <span class="limits__name" role="rowheader">{{ t(`webServiceSettings.limits.group_${group.id}`) }}</span>
        </div>
        <div v-for="row in group.rows" :key="row.id" class="limits__row" role="row">
          <span class="limits__name" role="rowheader">{{ rowName(row) }}<template v-if="row.note">{{ " " }}<span class="limits__note">{{ row.note }}</span></template></span>
          <span class="limits__cell" :class="{ 'is-empty': !row.usual }" role="cell">
            <template v-if="row.usual">
              <span class="limits__cap" aria-hidden="true">{{ t("webServiceSettings.limits.usual") }}</span>
              <span v-if="typeof row.usual === 'object'" class="limits__text">{{ row.usual.text }}</span>
              <LimitSelect v-else in-row :store="store" :field="row.usual" :label="controlName(group.id, row, 'usual')" />
            </template>
          </span>
          <span class="limits__cell" :class="{ 'is-empty': !row.most }" role="cell">
            <template v-if="row.most">
              <span class="limits__cap" aria-hidden="true">{{ t("webServiceSettings.limits.most") }}</span>
              <LimitSelect in-row :store="store" :field="row.most" :label="controlName(group.id, row, 'most')" />
            </template>
          </span>
        </div>
      </div>
    </div>
  </AdminCard>
</template>

<style scoped>
.limits {
  padding: 0 16px 6px;
}

.limits__row {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 44px;
  border-bottom: 1px solid var(--el-border-color-extra-light);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.limits__group:last-child .limits__row:last-child {
  border-bottom: 0;
}

.limits__heads {
  min-height: 32px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
}

/* A group's name stands apart from the rows above it. */
.limits__group + .limits__group .limits__heads {
  min-height: 40px;
  padding-top: 8px;
}

.limits__name {
  flex: 1 1 0;
  min-width: 0;
}

.limits__note {
  margin-left: 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.limits__cell {
  flex: 0 0 150px;
  min-width: 0;
}

/* Where the select beside it would draw its value. */
.limits__text {
  padding: 0 10px;
  color: var(--el-text-color-secondary);
}

.limits__cap {
  display: none;
}

.limits__sr {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
}

@media (max-width: 720px) {
  .limits__row {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 6px 12px;
    padding: 10px 0;
  }

  .limits__heads {
    padding: 8px 0;
  }

  .limits__group:first-child .limits__heads {
    display: none;
  }

  .limits__name {
    grid-column: 1 / -1;
  }

  .limits__cell {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .limits__cell.is-empty {
    display: none;
  }

  .limits__cap {
    display: inline;
    flex: none;
    color: var(--el-text-color-secondary);
    font-size: var(--pg-font-note);
  }

  .limits__text {
    padding: 0;
  }

  .limits__cell :deep(.limit-select.is-in-row) {
    flex: 1 1 0;
    width: auto;
  }

  /* The longer words of these languages need the width the column's name takes. */
  .limits__cell:not(.is-empty, :lang(zh), :lang(ja), :lang(ko)) {
    flex-direction: column;
    align-items: stretch;
    gap: 2px;
  }

  .limits__cell:not(:lang(zh), :lang(ja), :lang(ko)) :deep(.limit-select.is-in-row) {
    flex: none;
    width: 100%;
  }

  .limits__cell:not(:lang(zh), :lang(ja), :lang(ko)) .limits__text {
    padding: 8px 10px;
  }
}
</style>
