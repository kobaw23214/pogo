<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { isTaskNotice, type UserItem } from "@/agent/timeline";
import { delegatedView } from "@/agent/assistantDelegated";
import AssistantDelegatedMessage from "./assistant/AssistantDelegatedMessage.vue";
import HostNotice from "./HostNotice.vue";
import OrderedMessageContent from "./OrderedMessageContent.vue";
const props = defineProps<{ message: UserItem }>();
const emit = defineEmits<{ openFile: [file: { path: string; name: string }] }>();
const { t } = useI18n();
// A follow-up the assistant forwarded mid-run is signed like its brief.
const delegated = computed(() => delegatedView(props.message));
// A note the host wrote for the model — a background command reaching its end,
// a late answer to an optional question — joins a run the same way a person's
// follow-up does, and is not one: it is drawn as one line, its words for the
// model behind "technical details" (agent/hostNotices.ts).
const hostNote = computed(() => isTaskNotice(props.message));
</script>

<template>
  <AssistantDelegatedMessage v-if="delegated" compact :message="delegated.message" :references="delegated.references" :notes="delegated.notes" :data-mid="message.id" :data-message-id="message.id" @open-file="emit('openFile', $event)" />
  <div v-else-if="hostNote" class="steering-host-notice" :data-mid="message.id" :data-message-id="message.id"><HostNotice :text="message.text" /></div>
  <div v-else class="steering-message" :data-mid="message.id" :data-message-id="message.id" data-testid="steering-message">
    <div class="steering-label">{{ t('conversationInbox.adopted') }}<template v-if="message.author"> · {{ message.author.name }}</template></div>
    <div class="steering-text"><OrderedMessageContent v-if="message.orderedContent" :blocks="message.orderedContent" @open-file="emit('openFile', $event)" /><template v-else>{{ message.text }}</template></div>
  </div>
</template>

<style scoped>
.steering-message { margin: 20px 0 16px; padding: 4px 0 4px 13px; border-left: 2px solid var(--el-border-color); }
.steering-label { margin-bottom: 5px; color: var(--el-text-color-secondary); font-size: 0.75rem; }
.steering-text { white-space: pre-wrap; overflow-wrap: anywhere; color: var(--el-text-color-primary); line-height: 1.65; }
</style>
