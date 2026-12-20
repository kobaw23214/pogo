<script setup lang="ts">
// The sent bubble's waiting state while its attachments upload (ui-details
// 21): each attachment as the card it was in the input, with a percentage and
// a line along its bottom edge until it has landed. A folder is one card —
// 200 files get one calm count, not 200 twitchy lines — and a message with
// many loose files shows the first few and how many more. Once everything is
// up, a line says the message itself is being sent.
//
// A failed upload never shows here: the bubble leaves the timeline and the
// draft returns to the input with the reason on its card.
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import AttachChip from "@/components/AttachChip.vue";
import { shownUploads, uploadCount, uploadLanded, uploadPercent, type UploadCardFile, type UploadCardState } from "@/agent/uploadCard";

const props = defineProps<{ state: UploadCardState }>();
const { t } = useI18n();

// A card made without its attachments listed is drawn as one line for all of them.
const files = computed<UploadCardFile[]>(() => props.state.files?.length
  ? props.state.files
  : [{ key: "all", name: t("agentView.attach.uploading", { done: props.state.done, count: props.state.count }), kind: "folder", total: props.state.total, loaded: props.state.loaded, count: props.state.count, done: props.state.done }]);
const view = computed(() => shownUploads(files.value));
</script>

<template>
  <div class="ask-upload" role="group" :aria-label="t('attach.uploadingAll', { done: state.done, count: state.count })" data-testid="ask-upload">
    <AttachChip
      v-for="file in view.shown"
      :key="file.key"
      :name="file.name"
      :kind="file.kind"
      :status="uploadLanded(file) ? 'ready' : 'uploading'"
      :percent="uploadLanded(file) ? undefined : uploadPercent(file)"
      :count="state.files?.length ? uploadCount(file) : undefined"
    />
    <span v-if="view.more" class="more">{{ t("attach.more", { n: view.more }, view.more) }}</span>
    <span v-if="state.phase === 'sending'" class="sending" role="status">{{ t("attach.sending") }}</span>
  </div>
</template>

<style scoped>
.ask-upload {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  margin-bottom: 6px;
  /* The bubble keeps the words' line breaks; the cards are not words. */
  white-space: normal;
}
.more,
.sending {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.sending { flex-basis: 100%; }
</style>
