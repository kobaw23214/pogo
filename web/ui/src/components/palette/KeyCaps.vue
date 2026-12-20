<script setup lang="ts">
// A shortcut as key caps, one per key: ⌘ ⇧ O, or Ctrl Shift O.
defineProps<{ keys: string[] }>();
</script>

<template>
  <span class="keycaps"><kbd v-for="(key, i) in keys" :key="i">{{ key }}</kbd></span>
</template>

<style scoped>
.keycaps { display: inline-flex; flex: none; gap: 4px; }
kbd {
  min-width: 20px;
  box-sizing: border-box;
  padding: 0 5px;
  border: 1px solid var(--el-border-color-light);
  border-radius: 4px;
  background: var(--el-bg-color);
  color: var(--el-text-color-secondary);
  font-family: inherit;
  font-size: var(--pg-font-note);
  font-weight: 400;
  line-height: 1.125rem;
  text-align: center;
}
</style>
