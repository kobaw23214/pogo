<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { ElImageViewer } from "element-plus";
import { api } from "@/api/client";
import PgButton from "../base/PgButton.vue";

const props = defineProps<{
  sessionId: string; messageId: string; path: string;
  side: "before" | "after"; compare: boolean;
}>();
const { t } = useI18n();
const src = ref("");
const failed = ref(false);
const enlarged = ref(false);
const attempt = ref(0);
const label = computed(() => t(props.side === "before" ? "officeVersions.before" : "officeVersions.after"));

watch(() => [props.sessionId, props.messageId, props.path, props.side, attempt.value], async (_, __, onCleanup) => {
  const controller = new AbortController();
  src.value = "";
  failed.value = false;
  enlarged.value = false;
  let url = "";
  onCleanup(() => {
    controller.abort();
    if (url) URL.revokeObjectURL(url);
  });
  try {
    const blob = await api.turnChangeImage(props.sessionId, props.messageId, props.path, props.side, controller.signal);
    if (controller.signal.aborted) return;
    url = URL.createObjectURL(blob);
    src.value = url;
  } catch {
    if (!controller.signal.aborted) failed.value = true;
  }
}, { immediate: true });
</script>

<template>
  <figure class="snapshot" data-testid="turn-change-image" :data-side="side">
    <figcaption v-if="compare">{{ label }}</figcaption>
    <div v-if="failed" class="unavailable" role="alert">
      {{ t("filePreview.mediaFailed") }}
      <PgButton size="sm" @click="attempt++">{{ t("filePreview.retry") }}</PgButton>
    </div>
    <button v-else-if="src" class="enlarge" type="button" :aria-label="[t('turnResults.openPreview'), compare && label, path].filter(Boolean).join(' ')" @click="enlarged = true">
      <img :src="src" :alt="path" @error="failed = true" />
    </button>
    <div v-else class="loading" role="status" :aria-label="t('common.loading')" />
    <ElImageViewer v-if="enlarged && src" :url-list="[src]" :infinite="false" hide-on-click-modal teleported @close="enlarged = false" />
  </figure>
</template>

<style scoped>
.snapshot { margin: 0; min-width: 0; font-size: var(--pg-font-note); color: var(--el-text-color-secondary); }
figcaption { margin-block-end: 6px; }
.enlarge { display: block; width: 100%; padding: 0; border: 0; background: var(--el-fill-color-extra-light); border-radius: var(--pg-radius-card); cursor: zoom-in; overflow: hidden; }
.enlarge:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
img { display: block; max-width: 100%; max-height: min(48vh, 30rem); margin: auto; object-fit: contain; }
.unavailable { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.loading { height: min(24vh, 10rem); border-radius: var(--pg-radius-card); background: var(--el-fill-color); animation: var(--pg-skeleton); }
@media (prefers-reduced-motion: reduce) {
  .loading { animation: none; }
}
</style>
