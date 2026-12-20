<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import type { ProjectGitDiff } from "@/api/projectGit";
import { parseUnifiedPatch } from "@/agent/displayDiff";
import ChangeDiff from "../ChangeDiff.vue";

const props = defineProps<{ path: string; detail: ProjectGitDiff | null; error: string }>();
const { t } = useI18n();
const lines = computed(() => props.detail?.patch ? parseUnifiedPatch(props.detail.patch) : []);
</script>

<template>
  <div class="git-patch">
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div v-else-if="!detail" class="pending" role="status" :aria-label="t('common.loading')"><span /><span /></div>
    <template v-else>
      <ChangeDiff v-if="lines.length" :lines="lines" :label="path" :path="path" />
      <pre v-else-if="detail.patch" tabindex="0">{{ detail.patch }}</pre>
      <p v-else-if="!detail.truncated">{{ t(detail.binary ? 'projectGit.binary' : 'projectGit.noDiff') }}</p>
      <p v-if="detail.truncated">{{ t(detail.patch ? 'projectGit.truncated' : 'projectGit.diffLimit') }}</p>
    </template>
  </div>
</template>

<style scoped>
.git-patch { min-width: 0; }
p { margin: 0; padding: 7px 12px; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.error { color: var(--pg-danger-text); }
pre { margin: 0; padding: 8px; overflow: auto; max-height: 22rem; font-family: var(--el-font-family-mono, monospace); }
.pending { display: grid; gap: 8px; padding: 10px; }
.pending span { height: 10px; width: 64%; background: var(--el-fill-color); border-radius: 4px; animation: var(--pg-skeleton); }
.pending span + span { width: 80%; }
@media (prefers-reduced-motion: reduce) { .pending span { animation: none; } }
</style>
