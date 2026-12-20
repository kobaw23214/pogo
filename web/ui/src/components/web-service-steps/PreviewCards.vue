<script setup lang="ts">
import { computed, inject } from "vue";
import { serviceNameOf, type PreviewRef } from "@/agent/webServiceSteps";
import { webServicesPanelKey } from "@/components/web-services/panelKey";
import PreviewCard from "./PreviewCard.vue";

/**
 * The previews a turn started or opened, each as a card under its answer (ui-details 60, F1). A group
 * conversation, or a viewer whose copy it is not, has no card: the preview is the owner's alone.
 */
const props = defineProps<{ previews: PreviewRef[] }>();
const panel = inject(webServicesPanelKey, null);
const sid = computed(() => panel && !panel.room.value ? panel.sessionId.value : null);
const nameOf = (ref: PreviewRef) => panel?.itemOf(`unit:${ref.serviceId}`)?.name || serviceNameOf(ref.serviceId) || ref.projectRoot;
</script>

<template>
  <ul v-if="sid && previews.length" class="preview-cards" data-testid="preview-cards">
    <PreviewCard v-for="ref in previews" :key="ref.previewId" :preview="ref" :sid="sid" :name="nameOf(ref)" />
  </ul>
</template>

<style scoped>
.preview-cards { display: flex; flex-direction: column; gap: 8px; margin: 12px 0 0; padding: 0; list-style: none; }
.preview-cards:not(:has(li)) { display: none; }
</style>
