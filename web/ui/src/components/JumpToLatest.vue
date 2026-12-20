<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import PgBreathingDot from "./base/PgBreathingDot.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import { formatDuration } from "@/agent/timeText";

/**
 * The way back to the newest words, shown while the reader has scrolled away
 * from them (board 02): a small pill at the bottom centre of the reading
 * column. While a run is going it says so and for how long — the reader who
 * went up to check something can see the work has not stopped:
 *
 *   ● 仍在工作 · 12 秒 ↓        while a run is going
 *   ↓ 回到底部                   otherwise
 *
 * One click scrolls home, and following resumes.
 */
const props = defineProps<{
  /** A run is going. */
  working: boolean;
  /** When that run started, on the server's clock. */
  startedAt?: number;
  /** Estimated server−browser clock difference (see useAgentStream). */
  serverOffset?: number | null;
}>();
const emit = defineEmits<{ jump: [] }>();
const { t } = useI18n();
const now = ref(Date.now());
let ticker: ReturnType<typeof setInterval> | undefined;
watch(() => props.working, working => {
  clearInterval(ticker);
  ticker = undefined;
  now.value = Date.now();
  if (working && typeof window !== "undefined") ticker = setInterval(() => { now.value = Date.now(); }, 1000);
}, { immediate: true });
onBeforeUnmount(() => clearInterval(ticker));
const elapsed = computed(() => props.working && props.startedAt ? formatDuration(now.value + (props.serverOffset ?? 0) - props.startedAt) : "");
</script>

<template>
  <button type="button" class="jump-bottom" :class="{ working }" data-testid="jump-bottom" @click="emit('jump')">
    <template v-if="working">
      <PgBreathingDot :size="8" />
      <span class="words">{{ elapsed ? t("agentView.conversation.stillWorking", { time: elapsed }) : t("agentView.conversation.stillWorkingBare") }}</span>
      <BlockGlyph name="arrow-down" />
    </template>
    <template v-else>
      <BlockGlyph name="arrow-down" />
      <span class="words">{{ t("agentView.conversation.jumpToBottom") }}</span>
    </template>
  </button>
</template>

<style scoped lang="scss">
.jump-bottom {
  position: absolute;
  /* The containing conversation column already leaves room for either side panel. */
  left: 50%;
  transform: translateX(-50%);
  bottom: 12px;
  z-index: 20;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  height: 32px;
  padding: 0 12px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-full);
  background: var(--el-bg-color);
  box-shadow: var(--el-box-shadow-light);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  cursor: pointer;
  transition: border-color var(--pg-transition), background-color var(--pg-transition);
  animation: jump-bottom-in var(--pg-dur-mid) var(--pg-ease);

  .block-glyph { font-size: 0.875rem; color: var(--el-text-color-secondary); }

  &:hover { border-color: var(--el-border-color); background: var(--el-fill-color-extra-light); }
  &:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
}

@keyframes jump-bottom-in {
  from { opacity: 0; transform: translate(-50%, 6px); }
  to { opacity: 1; transform: translate(-50%, 0); }
}
</style>
