<script setup lang="ts">
import { computed, provide, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import type { Exchange } from "@/agent/exchanges";
import type { RoomPeer } from "@/agent/roomPeers";
import { approvalUiKey } from "@/agent/approvalState";
import { provideCardDisclosure } from "@/agent/cardDisclosure";
import { provideToolIdentityCatalog } from "@/agent/toolIdentity";
import { provideActivityReading } from "@/agent/activityReading";
import { provideActivityExecution } from "@/agent/activityExecutionContext";
import { workspaceFileNavigationKey } from "@/agent/workspaceFileNavigation";
import { blockRepairScopeKey } from "@/components/blocks/blockRepair";
import { isDelegatedEmbed } from "@/api/delegated";
import { provideFullContent } from "@/agent/fullContent";
import { delegatedView } from "@/agent/assistantDelegated";
import { isTaskNotice } from "@/agent/timeline";
import { formatSentTime } from "@/agent/timeText";
import { vTip } from "@/components/base/tip";
import MessageSentTime from "@/components/MessageSentTime.vue";
import WorkLog from "../WorkLog.vue";
import OrderedMessageContent from "../OrderedMessageContent.vue";
import MentionText from "../MentionText.vue";
import MemberAvatar from "../MemberAvatar.vue";
import AssistantDelegatedMessage from "../assistant/AssistantDelegatedMessage.vue";
import { navigateStudio } from "@/api/platform";
import { studioPath } from "@/agent/studioContext";
import RoomAgentByline from "./RoomAgentByline.vue";
import RoomAgentStatus from "./RoomAgentStatus.vue";
import RoomPeerGate from "./RoomPeerGate.vue";
import RoomPeerQuestion from "./RoomPeerQuestion.vue";

// One exchange of another of the room's Agents, drawn on this page — the
// request, the work log with its thinking and calls, the answer — as the
// member who asked sees it, and live while it runs. Read-only, but for one
// thing: when it waits for the viewer (the viewer asked it) — to confirm a
// call or to answer a question — the card is here, answered on that Agent's
// session.
//
// ui-details 29: the request is a member's words like any other, the same
// bubble, opening with the Agent's mark. While the Agent works, its course is
// one line (who it answers, which step, how long) that opens to the steps;
// held up by a person, the line says whom it waits for. Once answered, the
// answer has no bubble and a line above it says whose Agent answered whom.
const props = defineProps<{
  peer: RoomPeer;
  exchange: Exchange;
  /** The viewer's account name: their own requests sit on the right. */
  me: string;
  mentions: { agents: string[]; members: string[]; owners?: Record<string, string> } | null;
  /** The viewer's own request, newest of this Agent's, within the window:
   *  taking it back is offered under it. */
  canRecall?: boolean;
  /** The request's send time is not drawn above it (agent/roomTimes.ts): the
   *  bubble shows it to a pointer resting on it. */
  quietTime?: boolean;
}>();
const emit = defineEmits<{ recall: [] }>();
const { t, locale } = useI18n();

const snapshot = computed(() => props.peer.stream.snapshot.value);
const active = computed(() => props.peer.active.value);
const running = computed(() => active.value && !props.exchange.finished);
const user = computed(() => props.exchange.user);
const sentTip = computed(() => (props.quietTime && user.value?.ts !== undefined ? formatSentTime(user.value.ts, Date.now(), locale.value) || null : null));
const fromOther = computed(() => !!user.value?.author && !!props.me && user.value.author.name !== props.me);
const delegated = computed(() => (user.value ? delegatedView(user.value) : null));
/** Who asked: whom the Agent works for, and who decides for it. The run's own
 * driver only while this exchange is the one running: a later request by
 * someone else must not rename whom an earlier answer was for. */
const asker = computed(() => (running.value ? snapshot.value?.run?.driver?.name : "") || user.value?.author?.name || "");
/** The request names its Agent itself; otherwise the bubble opens with its mark. */
const named = computed(() => (user.value?.text ?? "").includes(`@${props.peer.name}`));
const markText = computed(() => `@${props.peer.name}`);
const markOwners = computed(() => (props.peer.member ? { [props.peer.name]: props.peer.member } : {}));
/** What this Agent waits for the viewer to confirm, if it does: the viewer asked it. */
const myGate = computed(() => (running.value && !!props.me && asker.value === props.me ? snapshot.value?.live?.pending_gates?.[0] ?? null : null));
/** What this Agent asks the viewer, if it does (a confirmation comes first). */
const myQuestion = computed(() => (running.value && !!props.me && asker.value === props.me && !myGate.value ? snapshot.value?.live?.pending_user_inputs?.find((request) => !request.async) ?? null : null));
/** The step in flight: the calls already settled, plus one. */
const step = computed(() => props.exchange.turns.reduce((n, turn) => n + turn.calls.filter((call) => !!call.result).length, 0) + 1);
const answeredAt = computed(() => props.exchange.answer?.ts ?? props.exchange.endedAt ?? user.value?.ts);
/** That Agent's own conversation, where its confirmations are answered. A
 * member's own Agent has its page on the plain chat surface. */
function openPeer() {
  void navigateStudio(studioPath(props.peer.agentId, props.peer.sessionId));
}
// The steps of a run in progress: folded into the one line until opened.
const open = ref(false);
const stepsId = `peer-steps-${useId()}`;

// The work log's own context, for this peer's conversation: its disclosure
// memory, tool names, and the parts its lite snapshot shortened.
provideCardDisclosure(() => `room-peer:${props.peer.agentId}:${props.peer.sessionId}`);
provideToolIdentityCatalog(() => props.peer.sessionId);
provideActivityReading({ following: computed(() => false), pause: () => {} });
provideActivityExecution(ref({ callOrigins: new Map(), endReasons: new Map() }));
provide(workspaceFileNavigationKey, { scope: () => null, open: () => {} });
// That Agent's answers are its own conversation's, which a member of the room
// may read: a block in them that does not draw is written again under it.
provide(blockRepairScopeKey, isDelegatedEmbed ? null : { sessionId: () => props.peer.sessionId });
provide(approvalUiKey, {
  pending: ref<Record<string, boolean>>({}), errors: ref<Record<string, string>>({}), canDecide: false,
  activeGateIds: computed(() => new Set<string>()), sessionId: computed(() => props.peer.sessionId), serverOffset: computed(() => null),
});
provideFullContent(props.peer.stream.fullContent);
</script>

<template>
  <section class="peer-exchange" data-testid="room-peer-exchange" :data-agent-id="peer.agentId" :data-running="running || undefined">
    <div v-if="user" class="ask" :class="{ 'ask--other': fromOther }">
      <AssistantDelegatedMessage v-if="delegated" :message="delegated.message" :references="delegated.references" :notes="delegated.notes" />
      <template v-else>
        <MessageSentTime v-if="!user.retry && !isTaskNotice(user)" :ts="user.ts" :quiet="quietTime" />
        <div class="ask-line">
          <span v-if="fromOther" class="ask-face" aria-hidden="true"><MemberAvatar :name="user.author!.name" /></span>
          <div class="ask-body">
            <div v-if="fromOther" class="ask-meta-line">
              <span class="ask-name">{{ user.author!.name }}</span>
            </div>
            <div class="ask-bubble" v-tip="sentTip">
              <span v-if="!named" class="ask-mark"><MentionText :text="markText" :agents="[peer.name]" :members="[]" :owners="markOwners" /></span>
              <OrderedMessageContent v-if="user.orderedContent" :blocks="user.orderedContent" :mentions="mentions" />
              <MentionText v-else :text="user.text" :agents="mentions?.agents ?? []" :members="mentions?.members ?? []" :owners="mentions?.owners" />
            </div>
            <div v-if="canRecall" class="ask-meta">
              <button type="button" class="ask-recall pg-tap" data-testid="room-request-recall" @click="emit('recall')">{{ t("rooms.recall") }}</button>
            </div>
          </div>
        </div>
      </template>
    </div>
    <template v-if="running">
      <RoomAgentStatus :agent="peer.name" :member="peer.member" :answering="asker" :me="me" :live="snapshot?.live" :started-at="exchange.startedAt ?? user?.ts"
        :step="step" :open="open" :controls="stepsId" :deciding-here="!!myGate || !!myQuestion" @toggle="open = !open" @open="openPeer" />
      <RoomPeerGate v-if="myGate" :key="myGate.gate_id" :session-id="peer.sessionId" :gate="myGate" :agent="peer.name" />
      <RoomPeerQuestion v-else-if="myQuestion" :key="myQuestion.request_id" :session-id="peer.sessionId" :request="myQuestion" :agent="peer.name" />
      <div v-show="open" :id="stepsId" class="peer-steps">
        <WorkLog :exchange="exchange" :run-active="active" :active="running" :live="snapshot?.live" :skills="[]" />
      </div>
    </template>
    <template v-else>
      <RoomAgentByline class="peer-byline" :agent="peer.name" :member="peer.member" :answering="asker" :me="me" :ts="answeredAt"
        :model-output="exchange.finished ? exchange.answer?.call : undefined" />
      <WorkLog :exchange="exchange" :run-active="active" :active="false" :skills="[]" />
    </template>
  </section>
</template>

<style scoped>
/* A member's words: the same bubble as every other line of the room, the
   page's own request bubble (ui-details 04) — 16/26 on the light fill, radius
   16. The time is centred above the message. Another member's name and face
   sit with their bubble on the left. */
.ask {
  margin: 16px 0 0;
}
.ask-line {
  display: flex;
  align-items: flex-start;
  justify-content: flex-end;
  gap: 10px;
}
.ask--other .ask-line {
  justify-content: flex-start;
}
.ask-face {
  flex: none;
  width: 28px;
  height: 28px;
  margin-top: 20px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  font-weight: 600;
}
.ask-face :deep(img) {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.ask-body {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  min-width: 0;
  max-width: min(520px, calc(100% - 38px));
}
.ask--other .ask-body {
  align-items: flex-start;
}
.ask-meta-line {
  display: flex;
  align-items: baseline;
  gap: 4px;
  margin: 0 0 2px;
  font-size: var(--pg-font-note);
  line-height: 1.125rem;
  color: var(--el-text-color-secondary);
}
.ask-name {
  font-weight: 500;
  color: var(--el-text-color-regular);
}
.ask-bubble {
  max-width: 100%;
  padding: 10px 16px;
  background: var(--el-fill-color-light);
  color: var(--el-text-color-primary);
  border-radius: var(--pg-radius-bubble);
  font-size: 1rem;
  line-height: 1.625rem;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.ask--other .ask-bubble {
  background: var(--el-fill-color-lighter);
}
/* The Agent's mark opens the bubble: the room's own @Agent pill. */
.ask-mark {
  margin-right: 4px;
  font-size: var(--pg-font-ui);
}
.ask-meta {
  display: flex;
  justify-content: flex-end;
  margin-top: 4px;
}
/* Revealed on hover, as the page's own request actions are. */
.ask-recall {
  min-height: 24px;
  padding: 0 6px;
  border: 0;
  background: transparent;
  font: inherit;
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);
  cursor: pointer;
  opacity: 0;
  border-radius: var(--pg-radius-tag);
  transition: opacity var(--pg-dur-fast) var(--pg-ease), color var(--pg-dur-fast) var(--pg-ease);
}
.ask:hover .ask-recall,
.ask-recall:focus-visible {
  opacity: 1;
}
.ask-recall:hover {
  color: var(--pg-accent-text);
}
.ask-recall:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 2px;
}
@media (hover: none) {
  .ask-recall {
    opacity: 1;
  }
}
.peer-byline {
  margin: 20px 0 0;
}
.peer-steps {
  margin: 0 0 8px;
}
</style>
