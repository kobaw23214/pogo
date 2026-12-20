<script setup lang="ts">
import { computed } from "vue";
import { contextRingPercent } from "@/agent/contextUsage";
import { Document, Plug, Skill } from "@/components/icons/lineIcons";
const props = defineProps<{ kind: "skill" | "mcp" | "command" | "report"; contextPercent?: number | null }>();
const progress = computed(() => contextRingPercent(props.contextPercent));
</script>

<template>
  <!-- A command's mark is a meter of its context: a ring, not a line icon (its width is part of its reading). -->
  <svg v-if="kind === 'command'" class="command-token-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.3" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
    <circle cx="12" cy="12" r="8.5" opacity=".3" />
    <circle v-if="progress !== null && progress > 0" cx="12" cy="12" r="8.5" pathLength="100" :stroke-dasharray="`${progress} 100`" stroke-linecap="butt" transform="rotate(-90 12 12)" />
  </svg>
  <!-- An MCP tool, the report and a skill wear the marks the slash menu lists them under. -->
  <Plug v-else-if="kind === 'mcp'" class="command-token-icon" />
  <Document v-else-if="kind === 'report'" class="command-token-icon" />
  <Skill v-else class="command-token-icon" />
</template>

<style scoped>
.command-token-icon { flex: 0 0 18px; display: block; width: 18px; height: 18px; }
/* The ring is a meter: its width is part of its reading and its dashes are measured along the path, so it stays out of the line icons' rule (styles/_icons.scss). */
.command-token-icon circle { vector-effect: none; stroke-width: 2.3; }
</style>
