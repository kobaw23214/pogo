<script setup lang="ts">
import { computed } from "vue";
import { vTip } from "@/components/base/tip";
import { Icon } from "@iconify/vue/offline";
import { baseName, fileIcon } from "../fileIcons";

const props = defineProps<{ path: string; hideIcon?: boolean }>();
const name = computed(() => baseName(props.path));
const directory = computed(() => props.path.slice(0, props.path.length - name.value.length));
</script>

<template>
  <span v-tip="path" class="review-file-label">
    <Icon v-if="!hideIcon" :icon="fileIcon(name)" class="file-icon" aria-hidden="true" />
    <span class="path"><span v-if="directory" class="directory"><bdi dir="auto">{{ directory }}</bdi></span><bdi class="name">{{ name }}</bdi></span>
  </span>
</template>

<style scoped>
.review-file-label, .path { display: inline-flex; align-items: center; min-width: 0; max-width: 100%; }
.review-file-label { gap: 6px; }
.path { flex: 1 1 auto; }
.file-icon { width: 16px; height: 16px; flex: none; }
.directory, .name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.directory { direction: rtl; text-align: left; color: var(--el-text-color-secondary); flex: 0 1 auto; }
.name { flex: 0 0 auto; max-width: 100%; color: var(--el-text-color-primary); font-weight: 550; }
</style>
