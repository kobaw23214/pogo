<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { formatClock, formatMoment } from "@/agent/timeText";
import { modelOutputRateLabel } from "@/agent/callTiming";
import type { CallStats, RoomModelOutput } from "@/api/types";
import { vTip } from "@/components/base/tip";
import AgentMentionIcon from "../AgentMentionIcon.vue";
import MemberAgentLabel from "../MemberAgentLabel.vue";

/**
 * The line above an Agent's answer in a group conversation (ui-details 29):
 * whose Agent it is, whom it is answering, and when. An answer has no bubble
 * — it reads like the answer in a conversation of one's own — so this line is
 * what tells the room's several Agents apart. Every member brings their own,
 * so "whose" alone is not enough: the line says whom it answers too.
 *
 *   ✦ (A) 的 Agent  回答 alice · 11:36
 */
const props = defineProps<{
  /** The Agent's name in the room ("<member>的Agent", or a shared Agent's own). */
  agent: string;
  /** Whose own Agent it is: their face stands in for their name. */
  member?: string;
  /** Who asked: the member this answer is for. */
  answering?: string;
  /** The viewer: "you" in place of their own name. */
  me?: string;
  /** Epoch ms. */
  ts?: number;
  /** A line the Agent said on its own, unasked. */
  unprompted?: boolean;
  modelOutput?: CallStats | RoomModelOutput;
}>();
const { t, locale } = useI18n();
const whom = computed(() => !props.answering ? "" : props.answering === props.me ? t("rooms.answeringYou") : t("rooms.answering", { name: props.answering }));
const clock = computed(() => props.ts ? formatClock(props.ts) : "");
const outputRate = computed(() => modelOutputRateLabel(props.modelOutput, locale.value));
</script>

<template>
  <div class="room-byline" data-testid="room-agent-byline">
    <span class="rb-spark" aria-hidden="true"><AgentMentionIcon /></span>
    <span class="rb-agent"><MemberAgentLabel v-if="member" :name="agent" :member="member" /><template v-else>{{ agent }}</template></span>
    <span v-if="unprompted" class="rb-rest">{{ t("rooms.autoTag") }}</span>
    <span v-else-if="whom" class="rb-rest">{{ whom }}</span>
    <time v-if="clock" class="rb-rest" :datetime="new Date(ts!).toISOString()" v-tip="formatMoment(ts!)">· {{ clock }}</time>
    <span v-if="outputRate" class="rb-rest rb-rate">· {{ outputRate }}</span>
  </div>
</template>

<style scoped>
.room-byline { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 8px; min-width: 0; font-size: var(--pg-font-aux); line-height: 1.25rem; color: var(--el-text-color-secondary); }
.rb-spark { flex: none; display: inline-flex; align-items: center; justify-content: center; width: 22px; height: 22px; border-radius: var(--pg-radius-tag); background: var(--el-color-primary-light-9); color: var(--pg-accent-text); font-size: 0.8125rem; }
.rb-agent { min-width: 0; color: var(--el-text-color-primary); font-weight: 500; --mal-face-size: 18px; }
.rb-rest { white-space: nowrap; }
.rb-rate { font-variant-numeric: tabular-nums; }
</style>
