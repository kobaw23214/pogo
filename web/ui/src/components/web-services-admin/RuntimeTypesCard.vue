<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import { Check, Warning } from "@/components/icons/lineIcons";
import AdminCard from "./AdminCard.vue";
import { isStale, typeRows, upgradeNeeded, type TypeReason, type TypeRow } from "./runtimeTypes";
import type { WebServicesAdminStore } from "./useWebServicesAdmin";

/** Which types of service this platform has (ui-details 55). To be read, not
 *  changed: what is installed decides. */
const props = defineProps<{ store: WebServicesAdminStore }>();
const { t } = useI18n();
const { types, typesLoading, typesProblem, readTypes } = props.store;

const rows = computed(() => (types.value ? typeRows(types.value) : []));
const upgrade = computed(() => (types.value ? upgradeNeeded(types.value) : ""));
const stale = computed(() => !!types.value && isStale(types.value));
const lacking = computed(() => rows.value.some((row) => !row.usable || row.build === "no"));

function reasonText(reason: TypeReason): string {
  return reason.key === "other" ? reason.params.reason! : t(`webServiceSettings.reason.${reason.key}`, reason.params);
}
/** The reason, in the column it is about. */
function reasonOf(row: TypeRow, about: TypeReason["about"]): string {
  return row.reason?.about === about ? reasonText(row.reason) : "";
}
</script>

<template>
  <AdminCard :title="t('webServiceSettings.types.title')" :hint="t('webServiceSettings.types.hint')" data-testid="ws-admin-types">
    <p v-if="!types && typesLoading" class="types__line" role="status">{{ t("common.loading") }}</p>
    <div v-else-if="!types" class="types__line">
      <span class="types__bad" role="alert">{{ t("webServiceSettings.types.failed", { reason: typesProblem?.message ?? "" }) }}</span>
      <PgButton size="sm" @click="readTypes">{{ t("common.retry") }}</PgButton>
    </div>
    <template v-else>
      <p v-if="!rows.length" class="types__line">{{ t("webServiceSettings.types.none") }}</p>
      <div v-else class="types" role="table" :aria-label="t('webServiceSettings.types.title')">
        <div class="types__row types__heads" role="row">
          <span class="types__name" role="columnheader">{{ t("webServiceSettings.types.type") }}</span>
          <span class="types__build" role="columnheader">{{ t("webServiceSettings.types.build") }}</span>
          <span class="types__run" role="columnheader">{{ t("webServiceSettings.types.run") }}</span>
          <span class="types__now" role="columnheader">{{ t("webServiceSettings.types.now") }}</span>
        </div>
        <div v-for="row in rows" :key="row.id" class="types__row" role="row" :data-type="row.id">
          <span class="types__name" role="rowheader">{{ row.name }}</span>
          <span class="types__build" role="cell">
            <span class="types__cap" aria-hidden="true">{{ t("webServiceSettings.types.build") }}</span>
            <span class="types__state" :class="{ 'is-missing': row.build !== 'yes' }">
              <Check v-if="row.build === 'yes'" class="types__tick" />{{ t(`webServiceSettings.types.build_${row.build}`) }}
            </span>
            <span v-if="reasonOf(row, 'build')" class="types__reason">{{ reasonOf(row, "build") }}</span>
          </span>
          <span class="types__run" role="cell">
            <span class="types__cap" aria-hidden="true">{{ t("webServiceSettings.types.run") }}</span>
            <span class="types__state" :class="{ 'is-missing': !row.run }">
              <Check v-if="row.run" class="types__tick" />{{ t(row.run ? "webServiceSettings.types.has" : "webServiceSettings.types.missing") }}
            </span>
            <span v-if="reasonOf(row, 'run')" class="types__reason">{{ reasonOf(row, "run") }}</span>
          </span>
          <span class="types__now" role="cell">
            <span class="types__tag" :class="{ 'is-ok': row.usable }">{{ t(row.usable ? "webServiceSettings.types.usable" : "webServiceSettings.types.unusable") }}</span>
          </span>
        </div>
      </div>
      <p v-if="upgrade" class="types__line types__warn" data-testid="ws-admin-upgrade"><Warning class="types__mark" /><span>{{ t(`webServiceSettings.types.upgrade_${upgrade}`) }}</span></p>
      <p v-else-if="lacking" class="types__line">{{ t("webServiceSettings.types.howTo") }}</p>
      <p v-if="stale" class="types__line">{{ t("webServiceSettings.types.stale") }}</p>
    </template>
  </AdminCard>
</template>

<style scoped>
.types {
  padding: 0 16px 6px;
}

.types__row {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 48px;
  padding: 6px 0;
  border-bottom: 1px solid var(--el-border-color-extra-light);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.types__row:last-child {
  border-bottom: 0;
}

.types__heads {
  min-height: 32px;
  padding: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
}

.types__name {
  flex: 0 0 140px;
}

.types__build {
  flex: 0 0 220px;
}

.types__run {
  flex: 1 1 0;
}

.types__now {
  flex: 0 0 112px;
}

.types__name,
.types__build,
.types__run {
  min-width: 0;
  overflow-wrap: anywhere;
}

.types__state {
  display: flex;
  align-items: center;
  gap: 6px;
}

.types__state.is-missing {
  color: var(--el-text-color-secondary);
}

.types__tick {
  flex: none;
  width: 16px;
  height: 16px;
  color: var(--pg-success-text);
}

.types__reason {
  display: block;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  user-select: text;
}

.types__tag {
  display: inline-block;
  padding: 1px 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  font-weight: 500;
  line-height: var(--pg-line-note);
  white-space: nowrap;
}

.types__tag.is-ok {
  background: var(--el-color-success-light-9);
  color: var(--pg-success-text);
}

/* The column's name, said in the row where there is no room for columns. */
.types__cap {
  display: none;
}

.types__line {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  margin: 0;
  padding: 0 16px 14px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.types__line > span {
  min-width: 0;
  overflow-wrap: anywhere;
}

.types__warn {
  flex-wrap: nowrap;
  align-items: flex-start;
  gap: 6px;
  color: var(--el-text-color-regular);
}

.types__mark {
  flex: none;
  width: 14px;
  height: 14px;
  margin-top: 2px;
  color: var(--pg-warning-text);
}

.types__bad {
  color: var(--pg-danger-text);
}

@media (max-width: 720px) {
  .types__row.types__heads {
    display: none;
  }

  .types__row {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    gap: 2px 12px;
    padding: 10px 0;
  }

  .types__name {
    grid-area: 1 / 1;
    font-weight: 500;
  }

  .types__now {
    grid-area: 1 / 2;
  }

  .types__build,
  .types__run {
    grid-column: 1 / -1;
    display: flex;
    flex-wrap: wrap;
    column-gap: 8px;
  }

  .types__cap {
    display: inline;
    color: var(--el-text-color-secondary);
  }

  .types__reason {
    flex: 1 0 100%;
  }
}
</style>
