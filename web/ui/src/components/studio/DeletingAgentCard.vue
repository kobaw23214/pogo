<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import AgentAvatar from "@/components/AgentAvatar.vue";
import { PgButton } from "@/components/base";
import { localizeHostError } from "@/api/hostErrorCopy";
import type { DeletingAgent } from "@/agent/platformTypes";

/**
 * An Agent of the viewer's that is being deleted, in "My Agents" until it
 * is gone (agent_purge.go): it looks like its card did, faded, with where
 * the deletion is. While the server is at it the card says so and how far
 * it got; one that stopped says why, and "接着删除" asks for it again — the
 * deletion goes on from the first step, skipping what is already gone.
 *
 *   [◇] 周报助手                                  没删完
 *   删除停在「删除会话」：有会话还在回答，请稍后…
 *   [接着删除]
 */
const props = withDefaults(
  defineProps<{
    agent: DeletingAgent;
    layout?: "grid" | "list";
    busy?: boolean;
  }>(),
  { layout: "grid", busy: false },
);
const emit = defineEmits<{ resume: [agent: DeletingAgent] }>();
const { t } = useI18n();

const running = computed(() => props.agent.running || props.busy);
const state = computed(() => running.value ? t("agentDelete.deleting") : t("agentDelete.stopped"));
const detail = computed(() => running.value || !props.agent.error
  ? t("agentDelete.progress", { done: props.agent.done, steps: props.agent.steps })
  : localizeHostError(props.agent.error));
</script>

<template>
  <article class="card gone" :class="[layout, { stopped: !running }]" :data-agent-id="agent.id" data-testid="deleting-agent"
    :aria-label="t('agentDelete.cardLabel', { name: agent.name, state })">
    <div class="card-head">
      <AgentAvatar class="card-avatar" :icon="agent.icon ?? ''" :color="agent.color ?? ''" :size="40" :radius="8" :glyph="20" />
      <span class="card-name">{{ agent.name }}</span>
      <span class="card-state" :class="{ live: running }">
        <span v-if="running" class="state-dot" aria-hidden="true" />{{ state }}
      </span>
    </div>
    <p class="card-desc" :role="running ? undefined : 'status'">{{ detail }}</p>
    <div v-if="!running" class="card-actions">
      <PgButton size="sm" danger data-testid="deleting-agent-resume" @click="emit('resume', agent)">{{ t("agentDelete.resume") }}</PgButton>
    </div>
  </article>
</template>

<style scoped>
.card {
  position: relative;
  display: flex;
  flex-direction: column;
  min-height: 164px;
  padding: 16px;
  /* Going away: the edge is dashed and the face faded, the way a card that is
     no longer there to open reads at a glance. */
  border: 1px dashed var(--el-border-color);
  border-radius: var(--pg-radius-bubble);
  background: var(--el-fill-color-lighter);
  color: var(--el-text-color-primary);
}
.card-head { display: flex; align-items: center; gap: 12px; min-width: 0; }
.card-avatar { flex: none; opacity: 0.5; filter: grayscale(0.6); }
.card-name {
  min-width: 0;
  overflow: hidden;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-body);
  line-height: 1.5rem;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
  text-decoration: line-through;
  text-decoration-color: color-mix(in srgb, currentColor 45%, transparent);
}
.card-state {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex: none;
  margin-left: auto;
  padding: 1px 8px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-color-danger-light-9);
  color: var(--pg-danger-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-weight: 500;
}
.card-state.live { background: var(--el-fill-color); color: var(--el-text-color-regular); }
/* The shared breathing dot (ui-details 31): "in progress". */
.state-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  animation: var(--pg-breathe);
}
@media (prefers-reduced-motion: reduce) { .state-dot { animation: none; } }
.card-desc {
  display: -webkit-box;
  min-height: calc(var(--pg-line-ui) * 2);
  margin: 12px 0 0;
  overflow: hidden;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  overflow-wrap: anywhere;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 3;
}
.card.stopped .card-desc { color: var(--el-text-color-regular); }
.card-actions { margin-top: auto; padding-top: 12px; }

.card.list { flex-direction: row; align-items: center; gap: 20px; min-height: 0; padding: 12px 16px; }
.card.list .card-head { flex: 0 1 30%; }
.card.list .card-desc { flex: 1; min-height: 0; margin: 0; -webkit-line-clamp: 1; }
.card.list .card-actions { margin: 0; padding: 0; }
@media (max-width: 720px) {
  .card.list { flex-wrap: wrap; gap: 8px; }
  .card.list .card-head { flex-basis: 100%; }
  .card.list .card-desc { flex-basis: 100%; }
}
</style>
