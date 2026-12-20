<script setup lang="ts">
/** The mark of an @Agent mention — in the @ menu, on the pill in the composer
 *  and on the pill in a sent request — so "this goes to the Agent" reads the
 *  same everywhere. The path is AGENT_MENTION_PATH, which the inline
 *  composer's decorations draw too. */
import { AGENT_MENTION_PATH } from "@/agent/mentionGlyph";
</script>

<template>
  <svg class="agent-mention-icon" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path :d="AGENT_MENTION_PATH" fill="currentColor" /></svg>
</template>

<style scoped>
.agent-mention-icon {
  display: block;
  width: 1em;
  height: 1em;
}
</style>
