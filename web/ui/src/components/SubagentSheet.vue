<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Info } from "@/components/icons/lineIcons";
import RollingLine from "./RollingLine.vue";
import TurnCard from "./TurnCard.vue";
import SteeringMessage from "./SteeringMessage.vue";
import OrderedMessageContent from "./OrderedMessageContent.vue";
import { api } from "@/api/client";
import { normalizeMessages } from "@/api/messageContent";
import { buildTimeline, transcriptAction, transcriptSettled, withSubagentProgress } from "@/agent/timeline";
import { buildExchanges } from "@/agent/exchanges";
import { visibleNotices, noticeText } from "@/agent/activityRuns";
import { provideCardDisclosure } from "@/agent/cardDisclosure";
import { provideToolIdentityCatalog } from "@/agent/toolIdentity";
import { emptyLive, type Message, type SubagentFrame, type ToolResult } from "@/api/types";

/** A read-only view. The parent's own stream supplies in-flight work. The
 * authenticated transcript reader reconciles full turns and keeps following
 * the child when the user switches away from its parent conversation. */
const props = defineProps<{
  childSession: string;
  parentSession?: string;
  agentId?: string;
  live: boolean;
  frames?: SubagentFrame[];
}>();

const { t } = useI18n();

const messages = ref<Message[]>([]);
const displaySessionId = ref<string | undefined>();
// This dock lives inside the parent AgentView, but reads another transcript.
// Shadow its provider even before the authenticated response gives us an id.
provideCardDisclosure(() => displaySessionId.value ? `subagent:${displaySessionId.value}` : undefined);
provideToolIdentityCatalog(() => displaySessionId.value);
const results = ref<Record<string, ToolResult>>({});
/** missing distinguishes "never answered" (404: gone or not yet created) from
 * an empty transcript. */
const missing = ref(false);
const loaded = ref(false);

// A continued child can still have the previous answer at the end of its
// file. Prefer the registry state over guessing from that last message.
const running = ref<boolean>();
const settled = computed(() => running.value === undefined
  ? !props.live && transcriptSettled(messages.value)
  : !running.value);
const history = computed(() => buildTimeline(messages.value, results.value, emptyLive(), {}));
const timeline = computed(() => props.live ? withSubagentProgress(history.value, props.frames) : history.value);
const exchanges = computed(() => buildExchanges(timeline.value, !settled.value));
const action = computed(() => {
  if (settled.value || (missing.value && !props.live)) return null;
  const tail = props.live && props.frames?.[props.frames.length - 1];
  if (tail && (tail.type === "thinking" || tail.type === "token")) {
    return t(tail.type === "token" ? "subagentResult.recent.answer" : "subagentResult.thinking");
  }
  if (tail && tail.type === "tool_start") return tail.name || t("subagentResult.running");
  return transcriptAction(messages.value, results.value) ?? t("subagentResult.running");
});

let request: AbortController | undefined;
let timer: ReturnType<typeof setTimeout> | undefined;
function stopPolling() {
  clearTimeout(timer);
  request?.abort();
}
async function fetchTranscript() {
  stopPolling();
  const read = request = new AbortController();
  try {
    if (props.agentId && !props.parentSession) throw new Error("Retained child has no parent binding");
    const res = props.agentId && props.parentSession
      ? await api.retainedSubagentTranscript(props.parentSession, props.agentId, read.signal)
      : await api.transcript(props.childSession, read.signal);
    if (read.signal.aborted) return;
    if (res.session_id !== props.childSession) throw new Error("Mismatched child session");
    displaySessionId.value = res.session_id;
    messages.value = normalizeMessages(res.snapshot.messages);
    results.value = res.snapshot.results ?? {};
    running.value = "running" in res && typeof res.running === "boolean" ? res.running : undefined;
    missing.value = false;
  } catch {
    // The child may have just started or be writing. Its live frames are
    // still usable even when this read fails.
    if (!read.signal.aborted) missing.value = true;
  }
  if (read.signal.aborted) return;
  loaded.value = true;
  if (props.live || (!settled.value && !missing.value)) {
    timer = setTimeout(fetchTranscript, props.live || running.value ? 2000 : 10_000);
  }
}

onMounted(fetchTranscript);
// A new dispatch and the trailing read at completion both supersede any
// outstanding poll. The aborted response must never overwrite newer data.
watch(() => props.live, () => {
  running.value = undefined;
  void fetchTranscript();
});
watch(() => [props.childSession, props.parentSession, props.agentId], () => {
  messages.value = []; results.value = {}; displaySessionId.value = undefined;
  running.value = undefined; loaded.value = false; missing.value = false;
  void fetchTranscript();
});
onBeforeUnmount(stopPolling);

// The terminal rule: follow the tail while the reader is at it; never undo a
// scroll-up on a poll tick.
const bodyEl = ref<HTMLElement | null>(null);
watch(
  [() => messages.value.length, () => props.frames?.[props.frames.length - 1]],
  async () => {
    const el = bodyEl.value;
    if (!el) return;
    if (el.scrollHeight - el.scrollTop - el.clientHeight >= 120) return;
    await nextTick();
    el.scrollTop = el.scrollHeight;
  },
);
</script>

<template>
  <div class="subwrap">
    <div class="subsheet" ref="bodyEl">
      <div v-if="missing && !live" class="state">{{ t("subagentSheet.unavailable") }}</div>
      <div v-else-if="!exchanges.length" class="state">
        {{ live ? t("subagentSheet.starting") : t(loaded ? "subagentSheet.empty" : "subagentSheet.loading") }}
      </div>
      <template v-else v-for="ex in exchanges" :key="`${displaySessionId ?? 'unbound'}:${ex.id}`">
        <!-- The brief the parent delegated, as the first message of the child's
             own conversation — which is exactly what it is. -->
        <div v-if="ex.user" class="brief"><OrderedMessageContent v-if="ex.user.orderedContent" :blocks="ex.user.orderedContent" /><template v-else>{{ ex.user.text }}</template></div>
        <SteeringMessage v-for="item in (ex.steering ?? []).filter(item => !item.afterTurnId)" :key="item.id" :message="item" />
        <template v-for="turn in ex.turns" :key="turn.id">
        <TurnCard
          :turn="turn"
          :run-active="!ex.finished"
          :skills="[]"
          cwd=""
        />
        <SteeringMessage v-for="item in (ex.steering ?? []).filter(item => item.afterTurnId === turn.id)" :key="item.id" :message="item" />
        </template>
        <!-- Harness nudges (the soft-cap checkpoint, the todo nudge): one quiet
             system line each, never a bubble, and they no longer split the
             exchange — the turn numbering runs straight through them. -->
        <div v-for="n in visibleNotices(ex)" :key="n.id" class="notice" v-tip="noticeText(n.text)">
          <el-icon class="nico"><Info /></el-icon>
          <span class="ntext">{{ noticeText(n.text) }}</span>
        </div>
      </template>
    </div>
    <!-- The run's present tense, pinned under the transcript: the reader
         scrolling a long history still sees what the child is doing. Goes away
         when the run settles rather than freezing on its last act. -->
    <div v-if="action" class="subfoot">
      <span class="dotlive" aria-hidden="true" />
      <RollingLine class="foot-line" :text="action" />
    </div>
  </div>
</template>

<style scoped lang="scss">
.subwrap {
  height: 100%;
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.subsheet {
  flex: 1 1 0;
  min-height: 0;
  overflow: auto;
  padding: 12px 16px;
  background: var(--el-bg-color);
}

/* The footer mirrors the subagent card's own live strip: same pulsing dot,
   same monospace line, so the two views agree on what "running" looks like. */
.subfoot {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 7px 16px;
  border-top: 1px solid var(--el-border-color-extra-light);
  background: var(--el-bg-color-page);
}

.foot-line {
  flex: 1 1 0;
  min-width: 0;
  font-family: ui-monospace, monospace;
  font-size: 0.75rem;
  color: var(--el-text-color-primary);
}

.dotlive {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: var(--el-color-primary);
  flex: 0 0 auto;
  animation: var(--pg-breathe);
}

@media (prefers-reduced-motion: reduce) {
  .dotlive {
    animation: none;
  }
}

.state {
  padding: 24px 0;
  text-align: center;
  color: var(--el-text-color-secondary);
  font-size: 0.75rem;
}

/* The delegated brief, set off from the turns it produced: this is the one
   message the parent wrote into this conversation. */
.brief {
  margin: 4px 0 10px;
  padding: 8px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  font-size: 0.8125rem;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
}

/* A harness nudge: one quiet system line, icon + muted small text — it must
   not read as something anyone typed. */
.notice {
  display: flex;
  align-items: baseline;
  gap: 6px;
  margin: 6px 0;
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);

  .nico {
    font-size: var(--pg-font-note);
    flex: 0 0 auto;
    position: relative;
    top: 1px;
  }

  .ntext {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
}
</style>
