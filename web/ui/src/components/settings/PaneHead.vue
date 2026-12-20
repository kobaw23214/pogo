<script setup lang="ts">
// The head of one settings page: its name, and one line on what it edits. The
// name is an h2: the Studio page's own title above it is the h1.
defineProps<{ title: string; desc?: string }>();
</script>

<template>
  <header class="pane-head">
    <h2>{{ title }}</h2>
    <p v-if="desc !== undefined">{{ desc }}</p>
  </header>
</template>
