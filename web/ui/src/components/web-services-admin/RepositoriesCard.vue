<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { Clock } from "@/components/icons/lineIcons";
import AdminCard from "./AdminCard.vue";
import RepositoryRow from "./RepositoryRow.vue";
import type { DependenciesStore } from "./useDependencies";

/** Where the dependencies of builds come from (ui-details 55, 62). Whether the
 *  proxy answers is said above the cards (DependencyNotices). A machine that
 *  has none of the four is one without a network: that is said plainly, not
 *  as something to fix. */
const props = defineProps<{ store: DependenciesStore }>();
const { t } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}) => t(`webServiceSettings.repos.${key}`, params);

const { repositories, noRepositories } = props.store;
const base = computed(() => props.store.state.value?.cache.base_entries ?? 0);
</script>

<template>
  <AdminCard :title="say('title')" :hint="say('hint')" :level="4" data-testid="ws-admin-repos">
    <p v-if="noRepositories" class="repos__none" data-testid="ws-admin-repos-none">
      <Clock class="repos__mark" aria-hidden="true" />
      <span>{{ base ? t("webServiceSettings.repos.noneBase", { n: base }, base) : say("none") }}</span>
    </p>
    <ul class="repos">
      <RepositoryRow v-for="row in repositories" :key="row.kind" :store="store" :kind="row.kind" />
    </ul>
  </AdminCard>
</template>

<style scoped>
.repos {
  margin: 0;
  padding: 0 16px 6px;
  list-style: none;
}

/* Nothing to fix: a plain line set into the card, not amber. */
.repos__none {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  margin: 0 16px 4px;
  padding: 8px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.repos__none > span {
  min-width: 0;
  overflow-wrap: anywhere;
}

.repos__mark {
  flex: none;
  width: 14px;
  height: 14px;
  margin-top: 3px;
  color: var(--el-text-color-secondary);
}
</style>
