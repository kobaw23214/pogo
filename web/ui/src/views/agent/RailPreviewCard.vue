<script setup lang="ts">
defineProps<{ question: string; time?: string; answer?: string }>();
</script>

<template>
  <div class="rail-preview-card" role="tooltip" data-testid="rail-preview-card">
    <div class="rail-preview-question">{{ question }}</div>
    <div v-if="time" class="rail-preview-time">{{ time }}</div>
    <template v-if="answer?.trim()">
      <hr class="rail-preview-divider">
      <p class="rail-preview-answer">{{ answer }}</p>
    </template>
  </div>
</template>

<style scoped>
.rail-preview-card {
  box-sizing: border-box;
  width: 300px;
  max-width: calc(100vw - 16px);
  max-height: calc(100dvh - 16px);
  overflow-y: auto;
  padding: 12px 14px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color-overlay);
  box-shadow: var(--el-box-shadow);
  color: var(--el-text-color-primary);
  text-align: left;
  overflow-wrap: anywhere;
}
.rail-preview-question,
.rail-preview-answer {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.rail-preview-question {
  -webkit-line-clamp: 2;
  line-clamp: 2;
  font-size: var(--pg-font-ui);
  font-weight: 600;
  line-height: var(--pg-line-ui);
}
.rail-preview-time {
  margin-top: 4px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.rail-preview-divider {
  margin: 10px 0;
  border: 0;
  border-top: 1px solid var(--el-border-color-light);
}
.rail-preview-answer {
  margin: 0;
  -webkit-line-clamp: 3;
  line-clamp: 3;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
</style>
