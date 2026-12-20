<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref } from "vue";
import { useI18n } from "vue-i18n";
import { PgButton } from "@/components/base";
import { announce } from "@/a11y/announce";
import AgentAvatar from "@/components/AgentAvatar.vue";
import PaletteRow from "@/components/palette/PaletteRow.vue";
import { homeSessionPath, leaveLocateOnOpen, type HomeSession, type HomeSessionHit } from "@/agent/homeSessions";
import { quoteAround } from "@/agent/commandPalette";
import { formatRelativeTime } from "@/agent/timeText";
import { navigateStudio } from "@/api/platform";

/**
 * The Agents page's conversations (walk of 2026-11-15, items 2 and 3), drawn
 * as the command palette draws a session (PaletteRow): with nothing typed in
 * the page's search, the recent ones across Agents; with something typed, the
 * ones it is found in. Each row links to its conversation in the matching
 * mode on the Agent's page. A result from the transcript opens on that sentence.
 *
 *   最近的会话
 *   [◇] 评估工作区                                   代码讲解 · 昨天 17:21
 *   [◇] 重构解析器                                   写作伙伴 · ● 运行中
 *
 *   会话
 *   [◇] 评估工作区   …说过的那句话里的**关键词**…      代码讲解 · 昨天 17:21
 */
const props = defineProps<{
  /** What the found list is for; "" draws the recent list. */
  query: string;
  recent: readonly HomeSession[];
  found: readonly HomeSessionHit[];
  /** A search for what is typed now is under way. */
  searching: boolean;
  /** What the found list on show was searched for ("" when none came back yet). */
  foundFor: string;
  tooLong: boolean;
  hasMore: boolean;
  loadingMore: boolean;
  moreError: string | null;
  /** True when the requested page was applied; false on failure or cancellation. */
  loadMore: () => Promise<boolean>;
}>();
const { t } = useI18n();
const list = ref<HTMLUListElement | null>(null);
let disposed = false;
onBeforeUnmount(() => { disposed = true; });

const searchingNow = computed(() => !!props.query.trim());
const rows = computed<readonly (HomeSession | HomeSessionHit)[]>(() => (searchingNow.value ? props.found : props.recent));
const headingId = "home-sessions-heading";
/** The line under the heading when there is no row to show. */
const status = computed(() => {
  if (!searchingNow.value || rows.value.length) return "";
  if (props.tooLong) return t("agentView.sidebar.searchTooLong");
  if (props.searching || props.foundFor !== props.query.trim()) return t("homeSessions.searching");
  return t("agentView.sidebar.searchStudioNoResults", { q: props.query.trim() });
});

const label = (row: HomeSession) => row.session.title || t("agentView.sidebar.emptySession");
const quote = (row: HomeSession | HomeSessionHit) => ("block" in row && row.block ? quoteAround(row.block.text, props.foundFor) : undefined);

function go(event: MouseEvent, row: HomeSession | HomeSessionHit) {
  // A new tab or window, the browser's own way: the link is a real one.
  if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
  event.preventDefault();
  if ("block" in row && row.block) leaveLocateOnOpen({ sid: row.session.id, anchor: row.block.anchor, query: props.foundFor });
  void navigateStudio(homeSessionPath(row));
}

async function showMore() {
  if (props.loadingMore || searchingNow.value) return;
  const before = new Set(props.recent.map(row => row.session.id));
  const applied = await props.loadMore();
  await nextTick();
  if (disposed || searchingNow.value) return;
  if (!applied) {
    if (props.moreError !== null) announce(t("homeSessions.loadFailed", { message: props.moreError }));
    return;
  }
  const added = props.recent.filter(row => !before.has(row.session.id));
  // On exhaustion with no eligible new row, keep focus on the last row
  // instead of letting the disappearing button drop it to the body.
  const first = added[0] ?? props.recent[props.recent.length - 1];
  const link = Array.from(list.value?.querySelectorAll<HTMLAnchorElement>("a[data-session]") ?? [])
    .find(row => row.dataset.session === first?.session.id);
  link?.focus();
  announce(added.length
    ? t("homeSessions.added", { n: added.length, total: props.recent.length }, added.length)
    : t("homeSessions.allShown"));
}
</script>

<template>
  <section v-if="searchingNow || recent.length" class="home-sessions" :aria-labelledby="headingId" data-testid="home-sessions">
    <h2 :id="headingId" class="home-heading">{{ searchingNow ? t("homeSessions.found") : t("homeSessions.recent") }}</h2>
    <ul v-if="rows.length" id="home-sessions-list" ref="list" class="home-list" role="list">
      <li v-for="row in rows" :key="row.session.id">
        <PaletteRow
          tag="a"
          :href="homeSessionPath(row)"
          :label="label(row)"
          :query="searchingNow ? foundFor : ''"
          :quote="quote(row)"
          :where="row.agent.name"
          :status="row.waiting ? 'waiting' : row.session.busy ? 'running' : undefined"
          :detail="formatRelativeTime(row.at)"
          stack
          :data-session="row.session.id"
          @click="go($event, row)"
        >
          <template #icon><AgentAvatar :icon="row.agent.icon" :color="row.agent.color" :size="20" :radius="6" :glyph="12" /></template>
          <template #end><span class="home-kind" :data-kind="row.kind">{{ t(`homeSessions.kind.${row.kind}`) }}</span></template>
        </PaletteRow>
      </li>
    </ul>
    <p v-if="status" class="home-status" role="status">{{ status }}</p>
    <div v-if="!searchingNow && (hasMore || loadingMore || moreError !== null)" class="home-more">
      <p v-if="moreError !== null" id="home-sessions-more-error" class="home-more-error">{{ t("homeSessions.loadFailed", { message: moreError }) }}</p>
      <PgButton
        variant="text"
        :loading="loadingMore"
        aria-controls="home-sessions-list"
        :aria-describedby="moreError !== null ? 'home-sessions-more-error' : undefined"
        @click="showMore"
      >{{ loadingMore ? t("homeSessions.loading") : moreError !== null ? t("homeSessions.retry") : t("homeSessions.viewAll") }}</PgButton>
    </div>
  </section>
</template>

<style scoped>
.home-sessions {
  margin: 0 0 24px;
  /* The rows' fill is mixed from the page under them. */
  --pal-surface: var(--el-bg-color);
}
.home-heading {
  margin: 0 0 6px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
}
.home-list {
  display: flex;
  flex-direction: column;
  margin: 0 -10px;
  padding: 0;
  list-style: none;
}
.home-kind {
  flex: none;
  padding: 1px 7px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
  white-space: nowrap;
}
.home-kind[data-kind="assistant"] {
  background: var(--pg-accent-wash);
  color: var(--pg-accent-text);
}
.home-status {
  margin: 0;
  padding: 10px 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.home-more {
  margin-block-start: var(--pg-line-note);
}
.home-more .pg-btn {
  min-inline-size: calc(var(--pg-line-ui) * 6);
}
.home-more-error {
  margin: 0;
  color: var(--pg-danger-text);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
@media (max-width: 720px) {
  .home-list :deep(.pal-row.stack) { grid-template-columns: 20px minmax(0, 1fr) auto; }
  .home-list :deep(.pal-row.stack :is(.pal-quote, .pal-meta)) { grid-column: 2 / -1; }
  .home-kind { grid-column: 3; grid-row: 1; }
}
</style>
