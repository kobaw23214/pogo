<script setup lang="ts">
import { ref, watchPostEffect } from "vue";
import { useI18n } from "vue-i18n";
import PgButton from "./base/PgButton.vue";

const props = defineProps<{ name: string; source: Blob | string }>();
const { t } = useI18n();
const player = ref<HTMLVideoElement | null>(null);
const failed = ref(false);

// Each mounted player borrows either a local Blob or an authenticated
// workspace URL. Release the decoder and any in-flight range requests on
// source replacement as well as unmount, even if playback is paused.
watchPostEffect(onCleanup => {
  const video = player.value;
  if (!video) return;
  const source = props.source;
  const url = typeof source === "string" ? source : URL.createObjectURL(source);
  failed.value = false;
  video.src = url;
  onCleanup(() => {
    video.pause();
    video.removeAttribute("src");
    video.load();
    if (typeof source !== "string") URL.revokeObjectURL(url);
  });
});

function retry() {
  failed.value = false;
  player.value?.load();
}
</script>

<template>
  <video v-show="!failed" ref="player" class="chip-video" data-testid="chip-preview-video"
    controls playsinline preload="metadata" :aria-label="t('filePreview.videoLabel', { name })" @error="failed = true" />
  <div v-if="failed" class="chip-video-error" role="alert">
    <span>{{ t("filePreview.mediaFailed") }}</span>
    <PgButton size="sm" @click="retry">{{ t("filePreview.retry") }}</PgButton>
  </div>
</template>

<style scoped>
.chip-video {
  width: 100%;
  height: 100%;
  min-height: 0;
  object-fit: contain;
  border-radius: var(--pg-radius-tag);
  background: var(--el-color-black);
}

.chip-video-error {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 12px;
  margin: auto;
  text-align: center;
  font-size: var(--pg-font-ui);
  color: var(--el-text-color-secondary);
}
</style>
