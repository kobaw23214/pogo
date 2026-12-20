<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { formatRelativeTime } from "@/agent/timeText";
import type { CapabilityView } from "@/api/webServicesAdmin";
import { PgButton } from "@/components/base";
import { Warning } from "@/components/icons/lineIcons";
import { IconClose } from "../settings/icons";
import { dependencyReason } from "./adminProblem";
import { sayNames } from "./amounts";
import type { DependenciesStore } from "./useDependencies";

/**
 * What is said of the dependency proxy above the three cards of dependencies
 * (ui-details 62): that it never answered, in place of the cards; that it did
 * not answer just now, over what was read before, which nothing can change
 * meanwhile; that it is older and cannot do some things; that the runner is not
 * connected to it.
 */
const props = defineProps<{ store: DependenciesStore; types: CapabilityView | null }>();
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}) => t(`webServiceSettings.deps.${key}`, params);

const { state, loadProblem, loading, load, stale, readAt } = props.store;
const down = computed(() => loadProblem.value?.code === "DEPENDENCIES_UNAVAILABLE");
/** What an older proxy cannot do, by what it does not say that it can. */
const missing = computed(() => {
  const has = state.value?.features ?? [];
  const lacks: string[] = [];
  if (!has.includes("base-library")) lacks.push("base");
  if (!has.includes("import-review")) lacks.push("review");
  if (!has.includes("import-summary")) lacks.push(has.includes("local-repositories") ? "summary" : "local");
  if (!has.includes("fill")) lacks.push("fill");
  return sayNames(lacks.map((what) => say(`lacks.${what}`)), String(locale.value), 5);
});
/** The runner builds, but without the proxy: an older one, or one that was not told of it. */
const notConnected = computed(() => !!props.types?.negotiated && props.types.features.includes("build") && !props.types.features.includes("dependencies"));
const LOGS = "docker logs --tail 100 pogo-web-deps";
</script>

<template>
  <section v-if="!state && loadProblem" class="down" role="alert" data-testid="ws-admin-deps-down">
    <IconClose class="down__mark" aria-hidden="true" />
    <div class="down__words">
      <h4 class="down__title">{{ say(down ? "down.title" : "failed.title") }}</h4>
      <p class="down__text">{{ down ? say("down.text") : say("failed.text", { reason: dependencyReason(loadProblem) }) }}</p>
      <p v-if="down" class="down__logs">{{ say("down.logs") }}<code>{{ LOGS }}</code></p>
    </div>
    <PgButton size="sm" :loading="loading" data-testid="ws-admin-deps-retry" @click="load">{{ t("common.retry") }}</PgButton>
  </section>
  <template v-else-if="state">
    <p v-if="stale" class="notice" role="status" data-testid="ws-admin-deps-stale">
      <Warning class="notice__mark" aria-hidden="true" />
      <span class="notice__text">{{ say("stale", { when: formatRelativeTime(readAt) }) }}</span>
      <PgButton size="sm" :loading="loading" data-testid="ws-admin-deps-retry" @click="load">{{ t("common.retry") }}</PgButton>
    </p>
    <p v-if="missing" class="notice" data-testid="ws-admin-deps-old">
      <Warning class="notice__mark" aria-hidden="true" />
      <span class="notice__text">{{ say("old", { list: missing }) }}</span>
    </p>
    <p v-if="notConnected" class="notice" data-testid="ws-admin-repos-unconnected">
      <Warning class="notice__mark" aria-hidden="true" />
      <span class="notice__text">{{ say("notConnected") }}</span>
    </p>
  </template>
</template>

<style scoped>
/* It never answered: one block in place of the three cards, in red. */
.down {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 16px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
}

.down__mark {
  flex: none;
  width: 16px;
  height: 16px;
  margin-top: 3px;
  padding: 1px;
  border: 1.5px solid var(--pg-danger-text);
  border-radius: 50%;
  color: var(--pg-danger-text);
}

.down__words {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.down__title {
  margin: 0;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  font-weight: 600;
  line-height: var(--pg-line-ui);
}

.down__text {
  margin: 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.down__logs {
  margin: 6px 0 0;
  padding: 8px 10px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  overflow-wrap: anywhere;
}

.down__logs code {
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
  user-select: all;
}

/* What was read, the proxy's version, the runner: amber lines over the cards. */
.notice {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  margin: 0;
  padding: 10px 12px;
  border: 1px solid var(--el-color-warning-light-7);
  border-radius: var(--pg-radius-card);
  background: var(--el-color-warning-light-9);
  color: var(--pg-warning-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.notice__mark {
  flex: none;
  width: 14px;
  height: 14px;
  margin-top: 3px;
}

.notice__text {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
}

.notice :deep(.pg-btn) {
  flex: none;
  margin: -3px 0;
}

@media (max-width: 600px) {
  .down {
    flex-wrap: wrap;
  }

  .down > :deep(.pg-btn) {
    margin-left: 28px;
  }
}
</style>
