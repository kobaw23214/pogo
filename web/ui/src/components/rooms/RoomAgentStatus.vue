<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { Live } from "@/api/types";
import { formatDuration } from "@/agent/timeText";
import { PgBreathingDot, PgButton } from "@/components/base";
import MemberAgentLabel from "../MemberAgentLabel.vue";
import { useNow } from "../assistant/useNow";
import { ChevronRight, Shield } from "@/components/icons/lineIcons";

/**
 * Another member's Agent at work, in one line (ui-details 29). Its whole
 * course is one click away — the line is the toggle — but a room shows the
 * talk first, so the steps do not unroll on everyone's page.
 *
 *   ● (B) 的 Agent  正在回答 bob                    第 2 步 · 12 秒  ›
 *
 * Held up by a person, it says whom it waits for and that nobody else can
 * answer for them; it offers no buttons, since the decision is not the
 * viewer's to make here.
 *
 *   ◇ 在等 bob 确认一条命令                              只有 bob 能确认
 */
//
// When the viewer is the one it waits for, the confirmation or the question
// is answered right below the line (RoomPeerGate, RoomPeerQuestion); the
// line keeps the way to that Agent's conversation only if neither is there.
const props = defineProps<{
  agent: string;
  member?: string;
  /** Who asked: whom the Agent works for, and who decides for it. */
  answering?: string;
  me?: string;
  live?: Live | null;
  /** When the request arrived, epoch ms. */
  startedAt?: number;
  /** The step in flight: the calls already settled, plus one. */
  step?: number;
  /** The steps are shown below. */
  open?: boolean;
  /** The id of what the line opens. */
  controls?: string;
  /** The viewer's confirmation or answer is asked right below this line. */
  decidingHere?: boolean;
}>();
const emit = defineEmits<{ toggle: []; open: [] }>();
const { t } = useI18n();

const mine = computed(() => !!props.answering && props.answering === props.me);
const who = computed(() => !props.answering || mine.value ? "" : props.answering);
const gate = computed(() => props.live?.pending_gates?.[0] ?? null);
const question = computed(() => props.live?.pending_user_inputs?.find(request => !request.async) ?? null);
const waiting = computed(() => !!gate.value || !!question.value);
/** The key of what it waits for: a command, a file, another tool, or an answer. */
const waitKind = computed(() => {
  if (question.value && !gate.value) return "Question";
  const tool = gate.value?.tool;
  return tool === "bash" ? "Command" : tool === "write" || tool === "edit" ? "File" : "Tool";
});
/** An MCP server's form or link the run waits on, rather than the model's question. */
const asked = computed(() => waitKind.value === "Question" && question.value?.source?.kind === "mcp" ? question.value.source : null);
const waitLine = computed(() => {
  if (asked.value) return mine.value
    ? t("mcpElicit.roomWaitYou", { server: asked.value.server })
    : t("mcpElicit.roomWait", { name: who.value || props.member || "", server: asked.value.server });
  return mine.value
    ? t(`rooms.peerWait${waitKind.value}You`)
    : t(`rooms.peerWait${waitKind.value}`, { name: who.value || props.member || "" });
});
const onlyLine = computed(() => {
  const name = who.value || props.member || "";
  if (asked.value) return t("mcpElicit.roomOnly", { name });
  return waitKind.value === "Question" ? t("rooms.peerOnlyAnswer", { name }) : t("rooms.peerOnlyConfirm", { name });
});
const workingLine = computed(() => mine.value ? t("rooms.peerWorkingYou") : who.value ? t("rooms.peerWorking", { name: who.value }) : "");
const now = useNow(() => !waiting.value);
const meta = computed(() => {
  const elapsed = props.startedAt ? formatDuration(now.value - props.startedAt) : "";
  const stepping = !!props.live && (props.live.pending_tools?.length ?? 0) > 0;
  return [stepping && props.step ? t("workLog.stepNumber", { n: props.step }) : "", elapsed].filter(Boolean).join(" · ");
});
</script>

<template>
  <div v-if="waiting" class="room-agent-status is-waiting" role="status" data-testid="room-agent-waiting">
    <Shield class="ras-icon" width="16" height="16" />
    <span class="ras-main">{{ waitLine }}</span>
    <PgButton v-if="mine && !decidingHere" class="ras-go" variant="text" size="sm" data-testid="room-agent-waiting-open" @click="emit('open')">{{ waitKind === "Question" ? t("rooms.peerAnswerThere") : t("rooms.peerConfirmThere") }}</PgButton>
    <span v-else-if="!mine" class="ras-meta">{{ onlyLine }}</span>
  </div>
  <button v-else type="button" class="room-agent-status" :aria-expanded="open" :aria-controls="controls" data-testid="room-agent-working" @click="emit('toggle')">
    <PgBreathingDot :size="8" />
    <span class="ras-main">
      <span class="ras-agent"><MemberAgentLabel v-if="member" :name="agent" :member="member" /><template v-else>{{ agent }}</template></span>
      <span v-if="workingLine" class="ras-rest">{{ workingLine }}</span>
    </span>
    <span v-if="meta" class="ras-meta">{{ meta }}</span>
    <ChevronRight class="ras-chevron" width="14" height="14" />
  </button>
</template>

<style scoped>
/* One line of 36 on the lightest fill (ui-details 29): 20 under what came
   before when an Agent is at work, 8 when it is the line that says who it waits for. */
.room-agent-status { display: flex; align-items: center; gap: 10px; width: 100%; min-height: 36px; box-sizing: border-box; margin: 20px 0 0; padding: 0 10px; border: 0; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-aux); line-height: 1.25rem; text-align: left; }
.room-agent-status.is-waiting { margin-top: 8px; }
button.room-agent-status { cursor: pointer; transition: background var(--pg-dur-fast) var(--pg-ease); }
button.room-agent-status:hover { background: var(--el-fill-color-light); transition-duration: 0s; }
button.room-agent-status:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.ras-icon { flex: none; color: var(--el-text-color-secondary); }
.room-agent-status.is-waiting { padding-right: 6px; }
.ras-go { flex: none; margin: -4px 0; }
.ras-main { flex: 1; display: flex; align-items: center; gap: 6px; min-width: 0; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.ras-agent { flex: none; color: var(--el-text-color-primary); font-weight: 500; --mal-face-size: 18px; }
.ras-rest { min-width: 0; overflow: hidden; text-overflow: ellipsis; color: var(--el-text-color-regular); }
.ras-meta { flex: none; font-size: var(--pg-font-note); line-height: 1.125rem; color: var(--el-text-color-secondary); font-variant-numeric: tabular-nums; white-space: nowrap; }
.ras-chevron { flex: none; color: var(--el-text-color-secondary); transition: transform var(--pg-dur-fast) var(--pg-ease); }
button[aria-expanded="true"] .ras-chevron { transform: rotate(90deg); }
@media (max-width: 480px) {
  .room-agent-status { flex-wrap: wrap; row-gap: 0; }
  .ras-main { flex-basis: calc(100% - 40px); }
  .ras-meta { margin-left: 26px; }
  /* "到它的对话里确认" on a line of its own: its words under the line's
     words (a text button's own 10px of padding taken off), not under the icon. */
  .ras-go { margin: -6px 0 4px 16px; }
}
</style>
