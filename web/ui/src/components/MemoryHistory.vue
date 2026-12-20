<script setup lang="ts">
import { ref } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { MemoryNoteVersion } from "@/api/types";
import ConfirmDialog from "./ConfirmDialog.vue";

// The kept versions of one note (memory/history.go): every replaced or
// deleted version stays 30 days; restoring one keeps the current in turn.
const props = defineProps<{ scopeId: string; path: string; writable: boolean }>();
const emit = defineEmits<{ restored: [] }>();
const { t, locale } = useI18n();
const versions = ref<MemoryNoteVersion[] | null>(null);
const error = ref("");
const busy = ref(false);
const confirm = ref<InstanceType<typeof ConfirmDialog> | null>(null);

async function load() {
  try {
    versions.value = (await api.memoryHistory(props.scopeId, props.path)).versions;
    error.value = "";
  } catch (issue) {
    error.value = issue instanceof Error ? issue.message : String(issue);
  }
}
function onToggle(event: Event) {
  if ((event.target as HTMLDetailsElement).open && versions.value === null) void load();
}
async function restore(version: MemoryNoteVersion) {
  if (busy.value || !props.writable) return;
  const ok = await confirm.value?.ask({
    title: t("memoryPanel.historyRestoreTitle"), body: t("memoryPanel.historyRestoreBody"),
    confirmText: t("memoryPanel.historyRestore"), cancelText: t("memoryPanel.cancel"),
  });
  if (!ok) return;
  busy.value = true;
  try {
    await api.restoreMemoryVersion(props.scopeId, { path: props.path, version: version.id });
    versions.value = null;
    emit("restored");
  } catch (issue) {
    const budgetExceeded = (issue as { status?: number; details?: { error?: string } })?.status === 413
      && (issue as { details?: { error?: string } }).details?.error === "memory_budget_exceeded";
    error.value = budgetExceeded ? t("memoryPanel.budgetExceeded") : issue instanceof Error ? issue.message : String(issue);
  } finally {
    busy.value = false;
  }
}
const when = (iso: string) => new Intl.DateTimeFormat(locale.value, { year: "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }).format(new Date(iso));
const preview = (text: string) => text.length > 240 ? `${text.slice(0, 240)}…` : text;
</script>

<template>
  <details class="history" data-testid="memory-history" @toggle="onToggle">
    <summary>{{ t("memoryPanel.historyTitle") }}</summary>
    <p v-if="error" class="history-error" role="alert">{{ error }}</p>
    <p v-else-if="versions && !versions.length" class="history-empty">{{ t("memoryPanel.historyEmpty") }}</p>
    <ul v-else-if="versions" class="history-list">
      <li v-for="version in versions" :key="version.id">
        <div class="history-head">
          <span>{{ when(version.saved_at) }}</span>
          <span v-if="version.description" class="history-description">{{ version.description }}</span>
          <span class="history-spacer" />
          <button v-if="writable" type="button" class="link-button" :disabled="busy" @click="restore(version)">{{ t("memoryPanel.historyRestore") }}</button>
        </div>
        <pre>{{ preview(version.content) }}</pre>
      </li>
    </ul>
    <ConfirmDialog ref="confirm" />
  </details>
</template>

<style scoped>
.history{margin-top:16px;padding-top:12px;border-top:1px solid var(--el-border-color-lighter);font-size:var(--pg-font-note);color:var(--el-text-color-secondary)}
.history summary{cursor:pointer}
.history-list{display:flex;flex-direction:column;gap:8px;margin:10px 0 0;padding:0;list-style:none}
.history-head{display:flex;align-items:center;gap:8px;flex-wrap:wrap}.history-description{color:var(--el-text-color-regular)}.history-spacer{flex:1}
.history pre{margin:4px 0 0;padding:8px;border-radius:var(--pg-radius-tag);background:var(--el-fill-color-light);white-space:pre-wrap;overflow-wrap:anywhere;font-size:var(--pg-font-note);line-height:1.6;color:var(--el-text-color-regular)}
.history-empty,.history-error{margin:10px 0 0}.history-error{color:var(--pg-danger-text)}
.link-button{padding:0;border:0;background:none;color:var(--pg-accent-text);font:inherit;font-size:var(--pg-font-note);cursor:pointer}.link-button:hover{text-decoration:underline}.link-button:disabled{opacity:.5;cursor:default}
</style>
