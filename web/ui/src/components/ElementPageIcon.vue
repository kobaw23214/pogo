<script setup lang="ts">
import { computed, inject, ref } from "vue";
import { citeFaviconKey } from "@/agent/citeFavicon";
import { elementPageFavicon } from "@/agent/elementPageIcon";
import { Globe } from "@/components/icons/lineIcons";

const props = defineProps<{ url?: string; icon?: string }>();
const archive = inject(citeFaviconKey, null);
const image = computed(() => elementPageFavicon(props.url, props.icon, archive));
const failed = ref<string>();
function imageFailed(event: Event) {
  const source = (event.target as HTMLImageElement).getAttribute("src");
  if (source && source === image.value) failed.value = source;
}
</script>

<template>
  <img v-if="image && image !== failed" :key="image" class="element-page-icon" :src="image" alt="" @error="imageFailed" />
  <Globe v-else class="element-page-icon" width="14" height="14" />
</template>

<style scoped>
.element-page-icon { width: 14px; height: 14px; flex: 0 0 auto; object-fit: contain; color: var(--el-text-color-secondary); }
</style>
