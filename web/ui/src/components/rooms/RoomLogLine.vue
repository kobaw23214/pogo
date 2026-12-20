<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { ElImage } from "element-plus";
import { Icon } from "@iconify/vue/offline";
import type { RoomLogEntry } from "@/api/types";
import { roomFileSize, roomLineSegments, roomPlainText, roomSystemText } from "@/agent/rooms";
import { formatSentTime } from "@/agent/timeText";
import { fileIcon } from "@/components/fileIcons";
import MemberAvatar from "@/components/MemberAvatar.vue";
import MessageSentTime from "@/components/MessageSentTime.vue";
import AssistantReplyText from "../assistant/AssistantReplyText.vue";
import RoomAgentByline from "./RoomAgentByline.vue";

/**
 * One line of a group conversation's room log, drawn among the exchanges:
 * a member's chat message (the viewer's own on the right, IM style), a
 * recalled message's placeholder, or a centred line recording what happened
 * to the room.
 *
 * ui-details 29: a member's words and a request to an Agent are the same
 * bubble with the send time centred above it. Other members keep their names
 * and faces beside their bubbles. An Agent's answer uses its own byline.
 *
 * A line may carry images and files. They live in the room's workspace, so
 * fileUrl (the conversation view's, which knows that workspace) turns a path
 * into bytes for thumbnails, and opening a file is the view's business too.
 */
const props = defineProps<{
  entry: RoomLogEntry;
  me: string;
  /** The viewer's own line, still within the recall window: taking it back
   *  is offered on the line itself. */
  canRecall?: boolean;
  fileUrl?: (path: string) => string;
  /** A member's own Agent, by its id: whose it is ("<name>的Agent" shows the
   *  member's face in place of the name). */
  owners?: Readonly<Record<string, string>>;
  /** The send time is not drawn above this line (agent/roomTimes.ts): the
   *  message shows it to a pointer resting on it. */
  quietTime?: boolean;
}>();
const emit = defineEmits<{ recall: [id: string]; "open-file": [file: { path: string; name: string }]; "open-agent": [agentId: string] }>();
const { t, locale } = useI18n();
const answerAt = computed(() => props.entry.ts);
const sentTip = computed(() => (props.quietTime && props.entry.ts !== undefined ? formatSentTime(props.entry.ts, Date.now(), locale.value) || null : null));

const name = computed(() => props.entry.author?.name ?? "");
// A line the Agent said on its own, unasked: never the viewer's, whatever
// the names.
const byAgent = computed(() => props.entry.kind === "auto");
const mine = computed(() => !byAgent.value && !!props.me && name.value === props.me);
const mentionsMe = computed(() => !mine.value && !!props.me && !!props.entry.mentions?.includes(props.me));
const segments = computed(() => roomLineSegments(props.entry.text ?? "", props.entry.mentions ?? []));
const images = computed(() => (props.fileUrl ? (props.entry.files ?? []).filter((f) => f.kind === "image") : []));
// Without a way to load bytes an image is listed like any other file.
const documents = computed(() => (props.entry.files ?? []).filter((f) => !props.fileUrl || f.kind !== "image"));
const imageUrls = computed(() => images.value.map((f) => props.fileUrl!(f.path)));
// A context line: what the room was started with, folded to its first lines
// until opened.
const broughtOpen = ref(false);
const brought = computed(() => props.entry.imported ?? []);
// Another of the room's Agents answered someone: how its answer began, folded
// to its first lines, and the way to its conversation.
const answerAgent = computed(() => props.entry.agent ? { name: props.entry.agent.name, member: props.owners?.[props.entry.agent.id] } : null);
</script>

<template>
  <div v-if="entry.kind === 'system'" class="room-note" role="note" data-testid="room-system-line">{{ roomSystemText(entry, t) }}</div>
  <section v-else-if="entry.kind === 'context'" class="room-brought" :class="{ open: broughtOpen }" :data-room-seq="entry.seq" data-testid="room-context-line">
    <header>
      <span>{{ t('rooms.broughtBy', { name: mine ? t('rooms.you') : name, n: brought.length }) }}</span>
      <button v-if="brought.length" type="button" class="brought-toggle" :aria-expanded="broughtOpen" @click="broughtOpen = !broughtOpen">{{ broughtOpen ? t('rooms.broughtHide') : t('rooms.broughtShow') }}</button>
    </header>
    <ol v-if="brought.length" class="brought-list">
      <li v-for="(m, i) in brought" :key="i" :class="m.role">
        <span class="brought-who">{{ m.role === 'user' ? name : t('rooms.broughtAgent') }}</span>
        <span class="brought-text">{{ m.role === 'assistant' ? roomPlainText(m.text) : m.text }}</span>
      </li>
    </ol>
    <div v-if="entry.files?.length" class="shared-files">
      <button v-for="f in entry.files" :key="f.path" type="button" class="shared-file" v-tip="t('rooms.open', { name: f.name })" @click="emit('open-file', { path: f.path, name: f.name })">
        <Icon class="shared-file-icon" :icon="fileIcon(f.name)" aria-hidden="true" />
        <span class="shared-file-name">{{ f.name }}</span>
        <span v-if="roomFileSize(f.size)" class="shared-file-size">{{ roomFileSize(f.size) }}</span>
      </button>
    </div>
  </section>
  <section v-else-if="entry.kind === 'answer' && !entry.recalled" class="room-answer" :data-room-seq="entry.seq" data-testid="room-agent-answer">
    <RoomAgentByline :agent="answerAgent?.name ?? ''" :member="answerAgent?.member" :answering="entry.author?.name" :me="me" :ts="answerAt" :model-output="entry.model_output" />
    <AssistantReplyText class="answer-text" :source="entry.text ?? ''" />
    <button v-if="entry.agent" type="button" class="answer-open" data-testid="room-agent-answer-open" @click="emit('open-agent', entry.agent.id)">{{ t('rooms.forwardOpen', { agent: entry.agent.name }) }}</button>
  </section>
  <!-- The answer mark of a request taken back: the taken-back line says it. -->
  <template v-else-if="entry.kind === 'answer'" />
  <div v-else-if="entry.recalled" class="room-note" role="note" data-testid="room-recalled-line">
    {{ mine ? t('rooms.recalledYou') : t('rooms.recalledBy', { name }) }}
  </div>
  <!-- What an Agent said on its own: like an answer, no bubble. -->
  <section v-else-if="byAgent" class="room-auto" :data-room-seq="entry.seq" data-testid="room-auto-line">
    <RoomAgentByline :agent="name" :member="entry.agent ? owners?.[entry.agent.id] : undefined" unprompted :ts="entry.ts" :model-output="entry.model_output" />
    <div v-if="entry.text" class="auto-text"><template v-for="(seg, i) in segments" :key="i"><span v-if="seg.mention" class="mention" :class="{ me: seg.mention === me }">{{ seg.text }}</span><template v-else>{{ seg.text }}</template></template></div>
  </section>
  <div v-else class="room-chat-message" :data-room-seq="entry.seq">
    <MessageSentTime :ts="entry.ts" :quiet="quietTime" />
    <div class="room-line" :class="{ mine, 'mentions-me': mentionsMe }" data-testid="room-chat-line">
      <span v-if="!mine" class="face" aria-hidden="true"><MemberAvatar :name="name" /></span>
      <div class="body" v-tip="sentTip">
        <div v-if="!mine" class="meta">
          <span class="name">{{ name }}</span>
          <span v-if="mentionsMe" class="at-me">{{ t('rooms.mentionedYou') }}</span>
        </div>
        <div v-if="images.length" class="shared-images" data-testid="room-line-images">
          <ElImage
            v-for="(f, i) in images"
            :key="f.path"
            class="shared-image"
            :src="imageUrls[i]"
            :preview-src-list="imageUrls"
            :initial-index="i"
            :alt="f.name"
            fit="cover"
            loading="lazy"
            preview-teleported
            hide-on-click-modal
          />
        </div>
        <div v-if="documents.length" class="shared-files" data-testid="room-line-files">
          <button
            v-for="f in documents"
            :key="f.path"
            type="button"
            class="shared-file"
            v-tip="t('rooms.open', { name: f.name })"
            @click="emit('open-file', { path: f.path, name: f.name })"
          >
            <Icon class="shared-file-icon" :icon="fileIcon(f.name)" aria-hidden="true" />
            <span class="shared-file-name">{{ f.name }}</span>
            <span v-if="roomFileSize(f.size)" class="shared-file-size">{{ roomFileSize(f.size) }}</span>
          </button>
        </div>
        <div v-if="entry.text" class="bubble"><template v-for="(seg, i) in segments" :key="i"><span v-if="seg.mention" class="mention" :class="{ me: seg.mention === me }">{{ seg.text }}</span><template v-else>{{ seg.text }}</template></template></div>
        <button v-if="canRecall" type="button" class="recall pg-tap" data-testid="room-recall" @click="emit('recall', entry.id)">{{ t('rooms.recall') }}</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.room-brought {
  margin: 12px auto;
  max-width: 88%;
  padding: 10px 12px;
  border: 1px dashed var(--el-border-color);
  border-radius: var(--pg-radius-card);
  font-size: 0.8125rem;
  color: var(--el-text-color-regular);
}
.room-brought header {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 6px;
  font-size: 0.75rem;
  color: var(--el-text-color-secondary);
}
.brought-toggle {
  border: 0;
  background: transparent;
  padding: 0;
  font: inherit;
  color: var(--pg-accent-text);
  cursor: pointer;
}
.brought-toggle:hover {
  text-decoration: underline;
}
.brought-toggle:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 2px;
  border-radius: 2px;
}
.brought-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 6px;
  max-height: 7.5em;
  overflow: hidden;
}
.room-brought.open .brought-list {
  max-height: none;
}
.brought-list li {
  display: grid;
  grid-template-columns: 4.5em minmax(0, 1fr);
  gap: 8px;
  line-height: 1.6;
}
.brought-who {
  font-weight: 600;
  color: var(--el-text-color-secondary);
}
.brought-text {
  white-space: pre-wrap;
  word-break: break-word;
}
.room-brought .shared-files {
  margin-top: 8px;
}
/* An Agent's answer, and a line an Agent said unasked: no bubble, the same
   column as the conversation's answers, under a line saying whose it is. */
.room-answer,
.room-auto {
  margin: 20px 0 0;
}
.answer-text {
  margin-top: 6px;
}
.answer-open {
  margin-top: 4px;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  font-size: var(--pg-font-aux);
  color: var(--pg-accent-text);
  cursor: pointer;
}
.answer-open:hover {
  text-decoration: underline;
}
.answer-open:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 2px;
  border-radius: 2px;
}
.auto-text {
  margin-top: 6px;
  font-size: 1rem;
  line-height: 1.625rem;
  color: var(--el-text-color-primary);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
/* What happened to the room, a message taken back: centred small print. */
.room-note {
  margin: 16px auto 0;
  max-width: 80%;
  text-align: center;
  font-size: var(--pg-font-note);
  line-height: 1.125rem;
  color: var(--el-text-color-secondary);
}
.room-chat-message {
  margin: 16px 0 0;
}
.room-line {
  display: flex;
  align-items: flex-start;
  gap: 10px;
}
.room-line.mine {
  flex-direction: row-reverse;
}
/* Beside the bubble, below the name line. */
.face {
  flex: none;
  width: 28px;
  height: 28px;
  margin-top: 20px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  font-size: var(--pg-font-note);
  font-weight: 600;
  background: var(--el-fill-color);
  color: var(--el-text-color-regular);
}
.body {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  min-width: 0;
  max-width: min(520px, calc(100% - 38px));
}
.mine .body {
  align-items: flex-end;
}
.meta {
  display: flex;
  align-items: baseline;
  gap: 4px;
  margin: 0 0 2px;
  font-size: var(--pg-font-note);
  line-height: 1.125rem;
  color: var(--el-text-color-secondary);
}
.name {
  font-weight: 500;
  color: var(--el-text-color-regular);
}
.at-me {
  margin-left: 4px;
  color: var(--pg-warning-text);
  font-weight: 600;
}
.bubble {
  max-width: 100%;
  padding: 10px 16px;
  border-radius: var(--pg-radius-bubble);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-primary);
  font-size: 1rem;
  line-height: 1.625rem;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
/* Someone else's words sit on the lighter fill; your own on the one a step
   down, as your own messages do in a conversation of one. */
.room-line:not(.mine) .bubble {
  background: var(--el-fill-color-lighter);
}
.mentions-me .bubble {
  box-shadow: inset 0 0 0 1px var(--el-color-warning-light-5);
}

/* What a member shares is drawn as in any conversation (ui-details 21): a
   picture is a 96 thumbnail on the card's corner, a file is the small white
   card, 28 high, and both sit 6 above the words. */
.shared-images {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 6px;
  max-width: 100%;
}
.mine .shared-images,
.mine .shared-files {
  justify-content: flex-end;
}
.shared-image {
  width: 96px;
  height: 96px;
  border-radius: var(--pg-radius-card);
  border: 1px solid var(--el-border-color-extra-light);
  overflow: hidden;
  cursor: zoom-in;
}
.shared-files {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-bottom: 6px;
  max-width: 100%;
}
.mine .shared-files {
  align-items: flex-end;
}
.shared-file {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  height: 28px;
  box-sizing: border-box;
  padding: 0 10px 0 8px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  cursor: pointer;
  transition: border-color var(--pg-dur-fast) var(--pg-ease);
}
.shared-file:hover {
  border-color: var(--el-border-color);
}
.shared-file:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 2px;
}
.shared-file-icon {
  flex: none;
  font-size: 1rem;
}
.shared-file-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.shared-file-size {
  flex: none;
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);
}
.mention {
  color: var(--pg-accent-text);
  font-weight: 500;
}
.mention.me {
  color: var(--el-color-warning-dark-2);
  font-weight: 600;
}
.recall {
  margin-top: 0;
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
.room-line:hover .recall,
.recall:focus-visible {
  opacity: 1;
}
.recall:hover {
  color: var(--pg-accent-text);
}
.recall:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 2px;
}
@media (hover: none) {
  .recall {
    opacity: 1;
  }
}
</style>
