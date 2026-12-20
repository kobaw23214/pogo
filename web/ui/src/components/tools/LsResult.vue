<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { LsDetails, ToolResult } from "@/api/types";

const props = defineProps<{ result: ToolResult; details: LsDetails }>();

const emit = defineEmits<{ suggest: [string] }>();

const { t } = useI18n();

// Both ls and a directory read can append a multi-line workspace note.
// Split at the paragraph boundary so its paths never become directory entries.
const workspaceMarker = "\n\n[工作区概览]";
const listing = computed(() => {
  const text = props.result.text;
  const start = text.indexOf(workspaceMarker);
  // Brackets are valid in filenames. Drop only the host's preamble and
  // limit note, leaving the original item lines (including [name].txt).
  const lines = (start < 0 ? text : text.slice(0, start)).split("\n\n", 1)[0].split("\n");
  if (lines[0]?.startsWith("[cite:")) lines.shift();
  if (props.details.directory && lines[0]?.startsWith("[A directory, not a file")) {
    lines.shift();
    if (lines[0]?.startsWith("[offset and limit count lines")) lines.shift();
  }
  const entries = lines.filter(Boolean)
    .map((name) => ({ name, dir: name.endsWith("/") }));
  return { entries, overview: start < 0 ? "" : text.slice(start + workspaceMarker.length).trim() };
});
</script>

<template>
  <div class="ls">
    <div class="meta">
      <span v-if="details.dirs">{{ t("lsResult.dirs", { n: details.dirs }) }}</span>
      <span v-if="details.files">{{ t("lsResult.files", { n: details.files }) }}</span>
      <span v-if="details.entry_limited" class="warn">{{ t("lsResult.entryLimited") }}</span>
      <span v-else-if="details.truncated" class="warn">{{ t("lsResult.truncated") }}</span>
    </div>
    <ul class="grid">
      <li v-for="e in listing.entries" :key="e.name" :class="{ dir: e.dir }">{{ e.name }}</li>
    </ul>
    <div v-if="listing.overview" class="workspace-overview">
      <strong>{{ t("toolCall.names.workspace_info") }}</strong>
      <div>{{ listing.overview }}</div>
    </div>
    <button
      v-if="details.entry_limited"
      class="more"
      @click="emit('suggest', t('lsResult.suggestMore', { path: details.path }))"
    >
      {{ t("lsResult.listMore") }}
    </button>
  </div>
</template>

<style scoped lang="scss">
.meta {
  display: flex;
  gap: 10px;
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);
  margin-bottom: 4px;
}

.warn {
  color: var(--pg-warning-text);
}

.grid {
  list-style: none;
  margin: 0;
  padding: 6px 8px;
  background: var(--el-fill-color-lighter);
  border-radius: 4px;
  /* A directory listing is a set of short names; columns keep a 40-entry
     directory from pushing the rest of the turn off the screen. */
  columns: 3 160px;
  column-gap: 16px;
  font-family: ui-monospace, monospace;
  font-size: 0.75rem;
  line-height: 1.55;
}

.grid li {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--el-text-color-regular);
}

.grid li.dir {
  /* A fixed sky blue, not --el-color-primary: the UI's primary is black by
     decision, but a directory wants the colour a terminal's ls gives it. */
  color: #0ea5e9;
  font-weight: 600;
}

.workspace-overview {
  margin-top: 8px;
  font-size: var(--pg-font-note);
  line-height: 1.6;
  overflow-wrap: anywhere;
  white-space: pre-wrap;
  color: var(--el-text-color-secondary);
}

.more {
  margin-top: 6px;
  border: 1px solid var(--el-border-color);
  background: transparent;
  color: var(--pg-accent-text);
  border-radius: 4px;
  font-size: var(--pg-font-note);
  padding: 3px 8px;
  cursor: pointer;
}
</style>
