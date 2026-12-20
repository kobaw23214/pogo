<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { PendingUserInput } from "@/api/types";
import UserInputBar from "../UserInputBar.vue";

/**
 * Another member's Agent asks the viewer something (the viewer asked it): the
 * question card, on the group chat page itself, as a confirmation already is
 * (RoomPeerGate). Answered or skipped on that Agent's session with the calls
 * its own page makes; the host lets the run's driver and the owner answer.
 * The card's keys work while it has focus; it does not take focus.
 */
const props = defineProps<{
  sessionId: string;
  request: PendingUserInput;
  /** The other Agent's name, for the screen reader's label of the region. */
  agent: string;
}>();
const { t } = useI18n();

const pending = ref<Record<string, boolean>>({});
const errors = ref<Record<string, string>>({});
const requests = computed(() => [props.request]);

async function reply(e: { requestId: string; revision: number; answers?: Record<string, string[]>; decline?: boolean }) {
  if (pending.value[e.requestId]) return;
  pending.value = { ...pending.value, [e.requestId]: true };
  errors.value = { ...errors.value, [e.requestId]: "" };
  try {
    if (e.answers) await api.answerUserInput(props.sessionId, e.requestId, e.revision, e.answers);
    else if (e.decline) await api.declineUserInput(props.sessionId, e.requestId, e.revision);
    else await api.skipUserInput(props.sessionId, e.requestId, e.revision);
  } catch (err) {
    errors.value = { ...errors.value, [e.requestId]: t("userInput.failed", { msg: err instanceof Error ? err.message : String(err) }) };
  } finally {
    pending.value = { ...pending.value, [e.requestId]: false };
  }
}
const label = computed(() => t("rooms.peerQuestionRegion", { agent: props.agent }));
// Said as "<名字> 在问你：<问题>", without the keys the composer's own card
// names: here Shift+Tab from the box does not lead to this card (#37).
const voice = (question: string) => t("rooms.peerQuestionVoice", { agent: props.agent, question });
</script>

<template>
  <section class="room-peer-question" role="region" :aria-label="label" data-testid="room-peer-question">
    <UserInputBar :requests="requests" :pending="pending" :errors="errors" :voice="voice" @answer="reply" @skip="reply" />
  </section>
</template>

<style scoped>
/* Eight under the line that says it waits for the viewer, as the confirmation. */
.room-peer-question {
  margin: 8px 0 0;
}
</style>
